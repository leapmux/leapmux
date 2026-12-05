package service

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func seedArtifactAgent(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
}

func artifactTestCaller(t *testing.T, svc *Service) channel.Caller {
	t.Helper()
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.EveryGrantableScope())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	return caller
}

func artifactPublicationFixture(t *testing.T) (*Service, *testServiceDispatcher, channel.Caller, agent.ProviderServices) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t)
	const agentID, launchID = "artifact-publisher", "ipc-launch"
	seedArtifactAgent(t, svc, agentID)
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.UpdateSessionID("artifact-session")
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
	require.True(t, svc.agentCleanups.registerResource(agentID, controlIPCResource{launchID: launchID}))
	caller := channel.LocalIPCCaller(svc.RegisteredBy())
	caller.SourceTabID, caller.ControlLaunchID = agentID, launchID
	return svc, dispatcher, caller, sink
}

func callArtifactRPC(t *testing.T, dispatcher *testServiceDispatcher, caller channel.Caller, procedure string, req, response proto.Message) *testResponseWriter {
	t.Helper()
	data, err := proto.Marshal(req)
	require.NoError(t, err)
	writer := newTestWriter()
	dispatcher.DispatchWith(t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: data}, writer)
	if response != nil {
		require.Empty(t, writer.rejections())
		require.Len(t, writer.responses, 1)
		require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), response))
	}
	return writer
}

func TestArtifactPublicationCommitsOneMessageAndReturnsExactRetry(t *testing.T) {
	t.Parallel()
	svc, dispatcher, caller, sink := artifactPublicationFixture(t)
	viewer := newTestWriter()
	registerAgentWatch(svc, viewer.ChannelID(), caller.SourceTabID, leapmuxv1.WatchMode_WATCH_MODE_FULL, viewer)
	source := bytes.Repeat([]byte{0, 255}, 8192)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "results-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Title: "Raw results", Source: source,
		FileName: "results.bin",
	}
	var receipt leapmuxv1.ArtifactPublication
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &receipt)
	assert.Equal(t, uint64(1), receipt.GetRevision().GetOrdinal())
	assert.Equal(t, caller.SourceTabID, receipt.GetRevision().GetOriginAgentId())
	origin := receipt.GetRevision().GetOriginMessageId()
	message, err := svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{AgentID: caller.SourceTabID, ID: origin})
	require.NoError(t, err)
	content, err := msgcodec.Decompress(message.Content, message.ContentCompression)
	require.NoError(t, err)
	assert.Contains(t, string(content), `"artifactPublication":`)
	assert.Equal(t, receipt.GetMessageSeq(), message.Seq)
	var liveMessages int
	viewer.mu.Lock()
	for _, stream := range viewer.streams {
		var event leapmuxv1.WatchEventsResponse
		if proto.Unmarshal(stream.GetPayload(), &event) == nil && event.GetAgentEvent().GetAgentMessage().GetId() == origin {
			liveMessages++
		}
	}
	viewer.mu.Unlock()
	assert.Equal(t, 1, liveMessages)

	sink.SetTurnState(agent.TurnState{}, 2)
	var retry leapmuxv1.ArtifactPublication
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &retry)
	assert.True(t, proto.Equal(&receipt, &retry))
	var count int
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM artifact_revisions").Scan(&count))
	assert.Equal(t, 1, count)
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM messages WHERE id = ?", origin).Scan(&count))
	assert.Equal(t, 1, count)

	request.Source = []byte{1, 2}
	conflict := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, nil)
	require.Len(t, conflict.errors, 1)
	assert.EqualValues(t, codes.AlreadyExists, conflict.errors[0].code)

	var fetched leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, &leapmuxv1.GetArtifactRequest{
		Address:        receipt.GetRevision().GetAddress(),
		Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, &fetched)
	sum := sha256.Sum256(source)
	assert.Equal(t, sum[:], fetched.GetRepresentationSha256())
	assert.Equal(t, source, fetched.GetChunk())
}

func TestArtifactPublicationRejectsTurnChangeAndRollsBackFailedReceipt(t *testing.T) {
	t.Parallel()
	svc, _, caller, sink := artifactPublicationFixture(t)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "report-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<h1>Report</h1>"),
	}
	digest, err := artifactPublicationDigest(request)
	require.NoError(t, err)
	turn := svc.Output.captureArtifactTurn(caller.SourceTabID)
	require.NotNil(t, turn)
	prepared, err := svc.prepareArtifactPublication(t.Context(), caller, request, digest, turn)
	require.NoError(t, err)
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 2)
	_, committed, err := svc.commitArtifactPublication(t.Context(), caller, turn, prepared)
	require.ErrorContains(t, err, "same active agent turn")
	assert.False(t, committed)

	_, err = svc.DB.ExecContext(t.Context(), `
		CREATE TRIGGER refuse_artifact_receipt BEFORE INSERT ON artifact_publication_receipts
		BEGIN SELECT RAISE(ABORT, 'refused test receipt'); END`)
	require.NoError(t, err)
	_, err = svc.publishArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorContains(t, err, "refused test receipt")
	for _, table := range []string{"artifact_families", "artifact_snapshots", "artifact_revisions", "artifact_publication_receipts", "artifact_message_refs", "messages"} {
		var count int
		err := svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&count)
		require.NoError(t, err, table)
		assert.Zero(t, count, table)
	}
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_artifact_receipt")
	require.NoError(t, err)
	svc.agentCleanups.replace(caller.SourceTabID)
	_, err = svc.publishArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	_, err = svc.Queries.GetArtifactPublicationReceipt(t.Context(), db.GetArtifactPublicationReceiptParams{
		AgentID: caller.SourceTabID, RequestID: request.GetRequestId(),
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestArtifactPublicationRevisionInheritsItsBaseKind(t *testing.T) {
	t.Parallel()
	svc, _, caller, _ := artifactPublicationFixture(t)
	first, err := svc.publishArtifactRevision(t.Context(), caller, &leapmuxv1.PublishArtifactRequest{
		RequestId: "initial", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Title: "Build times", Source: []byte("seconds\n01"),
	}, nil)
	require.NoError(t, err)
	base := first.GetRevision().GetAddress()
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "revision", Base: base, Title: "Build times", Source: []byte("seconds\n02"),
	}
	second, err := svc.publishArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, second.GetRevision().GetKind())
	assert.EqualValues(t, 2, second.GetRevision().GetOrdinal())
	assert.Equal(t, base.GetRef().GetArtifactId(), second.GetRevision().GetAddress().GetRef().GetArtifactId())
	assert.NotEqual(t, base.GetRef().GetRevisionId(), second.GetRevision().GetAddress().GetRef().GetRevisionId())
}

func TestArtifactPublicationRefusesAnArchivedTurn(t *testing.T) {
	t.Parallel()
	svc, _, caller, _ := artifactPublicationFixture(t)
	turn := svc.Output.captureArtifactTurn(caller.SourceTabID)
	require.NotNil(t, turn)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "archived", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<p>Report</p>"),
	}
	digest, err := artifactPublicationDigest(request)
	require.NoError(t, err)
	prepared, err := svc.prepareArtifactPublication(t.Context(), caller, request, digest, turn)
	require.NoError(t, err)
	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{
		ID: caller.SourceTabID, WorkspaceArchived: true,
	})
	require.NoError(t, err)
	result, committed, err := svc.commitArtifactPublication(t.Context(), caller, turn, prepared)
	require.Error(t, err)
	var status *artifactRequestError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, codes.FailedPrecondition, status.code)
	assert.False(t, committed)
	assert.Nil(t, result)
}

func TestArtifactPublicationLogsMetadataForAnAuthorizedParserRefusal(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	_, dispatcher, caller, _ := artifactPublicationFixture(t)
	const marker = "privateReportFieldMarker"
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "invalid-source", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT,
		Title: "Invalid", Source: []byte(`{"version":1,"privateReportFieldMarker":true}`),
	}
	result := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, nil)
	require.Len(t, result.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, result.errors[0].code)
	assert.Contains(t, result.errors[0].message, marker)
	assert.Contains(t, logs.String(), "private request")
	assert.NotContains(t, logs.String(), marker)
}
