package service

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestArtifactAndFileRPCLogsOmitDistinctPrivateData(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	reader := artifactTestCaller(t, svc)

	const titleMarker = "PrivatePublicationTitleMarker"
	const sourceMarker = "PrivatePublicationSourceMarker"
	const reportFieldMarker = "privateReportDiagnosticMarker"
	publish := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	var initial leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, publish, &leapmuxv1.PublishArtifactRequest{
		RequestId: "private-request", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: titleMarker, Source: []byte("<p>" + sourceMarker + "</p>"),
	}, &initial)
	bad := callArtifactRPC(t, dispatcher, publisher, publish, &leapmuxv1.PublishArtifactRequest{
		RequestId: "bad-chart", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART,
		Title: "Refused source", Source: []byte(`{"shape":1,"` + reportFieldMarker + `":true}`),
	}, nil)
	require.Len(t, bad.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, bad.errors[0].code)
	assert.Contains(t, bad.errors[0].message, reportFieldMarker)
	const malformedMarker = "MalformedBinaryRPCMarker"
	malformed := newTestWriter()
	dispatcher.DispatchWith(t.Context(), publisher, &leapmuxv1.InnerRpcRequest{
		Method: publish, Payload: append([]byte{0x0a, 0xff, 0x02}, malformedMarker...),
	}, malformed)
	require.Len(t, malformed.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, malformed.errors[0].code)
	assert.NotContains(t, malformed.errors[0].message, malformedMarker)
	assert.Contains(t, malformed.errors[0].message, "invalid request")
	fetched := readArtifactTestSource(t, dispatcher, reader, testArtifactAddress(&initial))
	assert.Contains(t, string(fetched.GetChunk()), sourceMarker)
	viewerID := "PrivateArtifactViewerMarker"
	address := pinArtifactForTest(t, svc, dispatcher, reader, viewerID, testArtifactAddress(&initial))
	var replay leapmuxv1.RegisterTabPayloadResponse
	registerViewer := leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	callArtifactRPC(t, dispatcher, reader, registerViewer,
		artifactViewerTestRequest(viewerID, testArtifactAddress(&initial)), &replay)
	require.Equal(t, viewerID, replay.GetPublication().GetTab().GetTabId())
	var viewer leapmuxv1.GetTabPayloadResponse
	getViewer := leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure
	callArtifactRPC(t, dispatcher, reader, getViewer, &leapmuxv1.GetTabPayloadRequest{TabId: viewerID}, &viewer)
	require.True(t, proto.Equal(address, viewer.GetPayload().GetArtifact()))

	row := seedArtifactMessage(t, svc, publisher.SourceTabID, "discovery-source")
	const blockMarker = "DirectDiscoveryDataMarker"
	direct := discoverArtifactRequest(row, testDiscoveryCSV("md:v1:0:0:24", "Name\n"+blockMarker))
	var discovered leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, reader, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure, direct, &discovered)
	require.Len(t, discovered.GetBlocks(), 1)
	require.NotNil(t, discovered.GetBlocks()[0].GetView())
	const stageMarker = "StagedArtifactChunkMarker"
	staged := discoverArtifactRequest(row, testDiscoveryCSV("md:v1:0:26:50", "Name\n"+stageMarker))
	transfer, err := proto.Marshal(staged.GetBatch())
	require.NoError(t, err)
	digest := sha256.Sum256(transfer)
	staging := leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure
	var progress leapmuxv1.ArtifactDiscoveryProgress
	callArtifactRPC(t, dispatcher, reader, staging, &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{
		Start: &leapmuxv1.StartArtifactDiscovery{MessageId: row.ID, Sha256: digest[:], Size: uint64(len(transfer))},
	}}, &progress)
	transferID := progress.GetTransferId()
	progress.Reset()
	callArtifactRPC(t, dispatcher, reader, staging, &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{
		Append: &leapmuxv1.AppendArtifactDiscovery{TransferId: transferID, Data: transfer},
	}}, &progress)
	assert.EqualValues(t, len(transfer), progress.GetReceived())
	const refusedStageMarker = "RefusedStagedChunkMarker"
	stagingRefusal := callArtifactRPC(t, dispatcher, reader, staging, &leapmuxv1.StageArtifactDiscoveryRequest{
		Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{Append: &leapmuxv1.AppendArtifactDiscovery{
			TransferId: transferID, Data: []byte(refusedStageMarker),
		}},
	}, nil)
	require.Len(t, stagingRefusal.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, stagingRefusal.errors[0].code)

	const fileMarker = "PrivateVersionedFileNameMarker"
	const headMarker = "PrivateHEADFileContentMarker"
	const workingMarker = "PrivateWorkingFileContentMarker"
	repo := canonicalRepoDir(t)
	path := filepath.Join(repo, fileMarker+".txt")
	require.NoError(t, os.WriteFile(path, []byte(headMarker), 0o600))
	run(t, repo, "git", "add", filepath.Base(path))
	run(t, repo, "git", "commit", "-m", "Add preview fixture")
	require.NoError(t, os.WriteFile(path, []byte(workingMarker), 0o600))
	var working leapmuxv1.ReadFileResponse
	fileRead := leapmuxv1connect.WorkerFileServiceReadFileProcedure
	callArtifactRPC(t, dispatcher, reader, fileRead, &leapmuxv1.ReadFileRequest{Path: path}, &working)
	assert.Equal(t, workingMarker, string(working.GetContent()))
	var metadata leapmuxv1.GetGitFileMetadataResponse
	callArtifactRPC(t, dispatcher, reader, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, &leapmuxv1.GetGitFileMetadataRequest{Path: path}, &metadata)
	assert.True(t, metadata.GetHead().GetExists())
	var head leapmuxv1.ReadGitFileResponse
	gitRead := leapmuxv1connect.WorkerGitServiceReadGitFileProcedure
	gitReq := &leapmuxv1.ReadGitFileRequest{Path: path, Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD}
	callArtifactRPC(t, dispatcher, reader, gitRead, gitReq, &head)
	assert.Equal(t, headMarker, string(head.GetContent()))

	const errorPathMarker = "PrivateFailedFilePathMarker"
	missing := callArtifactRPC(t, dispatcher, reader, fileRead,
		&leapmuxv1.ReadFileRequest{Path: filepath.Join(repo, strings.Repeat(errorPathMarker, 16))}, nil)
	require.Len(t, missing.errors, 1)
	assert.Contains(t, []codes.Code{codes.Internal, codes.NotFound}, codes.Code(missing.errors[0].code))
	assert.NotContains(t, missing.errors[0].message, errorPathMarker)

	tree := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD^{tree}"))
	require.Greater(t, len(tree), 2)
	treePath := filepath.Join(repo, ".git", "objects", tree[:2], tree[2:])
	require.NoError(t, os.Chmod(treePath, 0o600))
	require.NoError(t, os.WriteFile(treePath, []byte("corrupt fixture"), 0o600))
	_, err = readGitBlobRange(t.Context(), repo, "HEAD:"+filepath.Base(path), gitBlobRange{limit: 64})
	require.ErrorContains(t, err, fileMarker)
	gitFailure := callArtifactRPC(t, dispatcher, reader, gitRead, gitReq, nil)
	require.Len(t, gitFailure.errors, 1)
	assert.EqualValues(t, codes.Internal, gitFailure.errors[0].code)
	assert.NotContains(t, gitFailure.errors[0].message, fileMarker)
	output := logs.String()
	for _, method := range []string{publish, staging, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		registerViewer, getViewer, fileRead, gitRead, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure} {
		assert.Contains(t, output, "method="+method)
	}
	assert.Contains(t, output, "private request")
	assert.Contains(t, output, "private response")
	assert.Contains(t, output, "read git file failed")
	for _, marker := range []string{titleMarker, sourceMarker, reportFieldMarker, malformedMarker, blockMarker, stageMarker,
		refusedStageMarker, fileMarker, headMarker, workingMarker, errorPathMarker, viewerID,
		address.GetRef().GetArtifactId(), address.GetRef().GetRevisionId(), initial.GetOrigin().GetMessageId()} {
		require.NotEmpty(t, marker)
		assert.NotContains(t, output, marker)
	}
}
