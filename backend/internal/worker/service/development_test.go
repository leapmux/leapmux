package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

var developmentProbes = []ownerGuardedProbe{
	{"ExecuteProcess", rpc.WorkerDevelopmentServiceExecuteProcessProcedure, func() proto.Message { return &pb.ExecuteProcessRequest{} }},
	{"UploadFiles", rpc.WorkerDevelopmentServiceUploadFilesProcedure, func() proto.Message { return &pb.UploadFilesRequest{} }},
	{"DownloadFiles", rpc.WorkerDevelopmentServiceDownloadFilesProcedure, func() proto.Message { return &pb.DownloadFilesRequest{} }},
	{"InspectWorktreeActivity", rpc.WorkerDevelopmentServiceInspectWorktreeActivityProcedure, func() proto.Message { return &pb.InspectWorktreeActivityRequest{} }},
	{"CompareWorktrees", rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, func() proto.Message { return &pb.CompareWorktreesRequest{} }},
	{"PreviewIntegration", rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, func() proto.Message { return &pb.PreviewIntegrationRequest{} }},
	{"InspectIntegration", rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, func() proto.Message { return &pb.InspectIntegrationRequest{} }},
	{"VerifyIntegration", rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, func() proto.Message { return &pb.VerifyIntegrationRequest{} }},
}

func TestDevelopmentAccess(t *testing.T) {
	_, d, _ := setupTestService(t)
	logs := testutil.CaptureDefaultLogger(t)
	for _, probe := range developmentProbes {
		require.True(t, rpcaccess.MetadataOnlyLogging(probe.method))
		for _, caller := range []channel.Caller{{}, channel.LocalAgentCaller(userid.MustNew("other"))} {
			w := newTestWriter()
			dispatchTestRequest(d, t.Context(), caller, &pb.InnerRpcRequest{Method: probe.method}, w)
			require.Len(t, w.rejections(), 1)
		}
	}
	user := userid.MustNew("user-1")
	w := newTestWriter()
	dispatchTestRequest(d, t.Context(), channel.NewCaller(user, authscope.MustNew(pb.Scope_SCOPE_GIT_READ)), &pb.InnerRpcRequest{Method: rpc.WorkerDevelopmentServicePreviewIntegrationProcedure}, w)
	require.Len(t, w.errors, 1)
	require.Equal(t, codePermissionDenied, w.errors[0].code)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "private-filename")
	require.NoError(t, os.WriteFile(path, []byte("private-content"), 0600))
	open := &pb.DownloadFilesRequest{Open: &pb.TransferOptions{Path: path}}
	w = newTestWriter()
	dispatch(d, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, open, w)
	requireOK(t, w)
	var res pb.DownloadFilesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &res))
	w = newTestWriter()
	dispatch(d, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, &pb.DownloadFilesRequest{Id: res.Id}, w)
	requireOK(t, w)
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &res))
	require.Equal(t, "private-content", string(res.Chunk))
	open.Open.Path += "missing"
	w = newTestWriter()
	dispatch(d, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, open, w)
	require.Len(t, w.errors, 1)
	require.Contains(t, logs.String(), "private request")
	require.NotContains(t, logs.String(), "private-content")
	require.NotContains(t, logs.String(), "private-filename")
}
