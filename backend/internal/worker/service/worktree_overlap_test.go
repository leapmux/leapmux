package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

func TestDevelopmentComparisonSelectors(t *testing.T) {
	t.Parallel()
	_, dispatcher, _ := setupTestService(t)
	root := initRepo(t)
	path := filepath.Join(t.TempDir(), "checkout")
	run(t, root, "git", "worktree", "add", "-b", "topic", path)
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD", Selectors: []string{"branch:refs/heads/topic"}}}
	writer := newTestWriter()
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, req, writer)
	requireOK(t, writer)
	var res pb.CompareWorktreesResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &res))
	require.Len(t, res.Checkouts, 1)
	require.Equal(t, "topic", res.Checkouts[0].Branch)
	duplicate := filepath.Join(t.TempDir(), "duplicate")
	run(t, root, "git", "worktree", "add", "--force", duplicate, "topic")
	writer = newTestWriter()
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, req, writer)
	require.Len(t, writer.errors, 1)
	require.EqualValues(t, codes.NotFound, writer.errors[0].code)
	require.Contains(t, writer.errors[0].message, "path:")
	require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_AMBIGUOUS_WORKTREE, writer.errors[0].reason)
	require.NoError(t, os.RemoveAll(duplicate))
	writer = newTestWriter()
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, req, writer)
	requireOK(t, writer)
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &res))
	require.Len(t, res.Checkouts, 1)
	want := pathutil.Canonicalize(path)
	require.True(t, pathutil.SamePath(want, res.Checkouts[0].Path), "expected %q, got %q", want, res.Checkouts[0].Path)
	require.Equal(t, "topic", res.Checkouts[0].Branch)
	require.Empty(t, res.Checkouts[0].Error)
	preview := newTestWriter()
	dispatch(dispatcher, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, &pb.PreviewIntegrationRequest{Inputs: req.Inputs}, preview)
	requireOK(t, preview)
	var candidate pb.PreviewIntegrationResponse
	require.NoError(t, proto.Unmarshal(preview.responses[0].GetPayload(), &candidate))
	require.NotEmpty(t, candidate.Id)
	require.Len(t, candidate.Checkouts, 1)
	require.True(t, pathutil.SamePath(want, candidate.Checkouts[0].Path), "expected %q, got %q", want, candidate.Checkouts[0].Path)
}

func TestDevelopmentComparisonKeepsExcludedCountsAfterFiltering(t *testing.T) {
	t.Parallel()
	_, dispatcher, writer := setupTestService(t)
	root := initRepo(t)
	path := filepath.Join(t.TempDir(), "checkout")
	run(t, root, "git", "worktree", "add", "-b", "topic", path)
	require.NoError(t, os.WriteFile(filepath.Join(path, "untracked"), nil, 0600))
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD", Selectors: []string{"branch:main", "branch:topic"}}, Paths: []string{"src/**"}, CheckMerge: true}
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, req, writer)
	requireOK(t, writer)
	var res pb.CompareWorktreesResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &res))
	require.Len(t, res.Checkouts, 2)
	require.Empty(t, res.Checkouts[1].Error, "%v", res.Checkouts)
	require.Empty(t, res.Checkouts[1].Untracked)
	require.EqualValues(t, 1, res.Checkouts[1].ExcludedUntracked)
	require.Equal(t, "clean", res.Merges[0].State)
}

type comparisonBudgetWriter struct {
	*testResponseWriter
	budget int
}

func (w comparisonBudgetWriter) MaxPayloadBudget() int { return w.budget }

func TestDevelopmentComparisonChecksDecoratedBudget(t *testing.T) {
	t.Parallel()
	svc, dispatcher, initial := setupTestService(t)
	root := initRepo(t)
	request := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD"}}
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, request, initial)
	requireOK(t, initial)
	agentID := strings.Repeat("fixture-agent-", 128)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: agentID, WorkingDir: pathutil.Canonicalize(root), AgentProvider: pb.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	complete := newTestWriter()
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, request, complete)
	requireOK(t, complete)
	require.Greater(t, len(complete.responses[0].GetPayload()), len(initial.responses[0].GetPayload())+100)
	data, err := proto.Marshal(request)
	require.NoError(t, err)
	writer := comparisonBudgetWriter{testResponseWriter: newTestWriter(), budget: len(initial.responses[0].GetPayload()) + 100}
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))
	dispatchTestRequest(dispatcher, t.Context(), caller, &pb.InnerRpcRequest{Method: rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, Payload: data}, writer)
	require.Empty(t, writer.responses)
	require.Len(t, writer.errors, 1)
	require.Contains(t, writer.errors[0].message, "attached tabs exceeds channel budget")
}

func TestDevelopmentComparisonPreservesLiteralPaths(t *testing.T) {
	t.Parallel()
	_, dispatcher, writer := setupTestService(t)
	root := initRepo(t)
	literal := "notes "
	if runtime.GOOS == "windows" {
		literal = " notes"
	}
	for _, name := range []string{"notes", literal, "draft"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), nil, 0600))
	}
	r := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD"}, Paths: []string{literal}}
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, r, writer)
	requireOK(t, writer)
	var res pb.CompareWorktreesResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &res))
	require.Len(t, res.Checkouts, 1)
	require.Equal(t, []string{literal}, res.Checkouts[0].Untracked)
}

func TestDevelopmentComparisonChecksRequestBudget(t *testing.T) {
	t.Parallel()
	svc, dispatcher, initial := setupTestService(t)
	root := initRepo(t)
	r := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD"}}
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, r, initial)
	requireOK(t, initial)
	svc.MaxMessageSize = len(initial.responses[0].GetPayload()) + 128
	r.Paths = []string{strings.Repeat("src/", svc.MaxMessageSize) + "**"}
	require.Greater(t, proto.Size(r), svc.MaxMessageSize)
	writer := newTestWriter()
	dispatch(dispatcher, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, r, writer)
	require.Empty(t, writer.responses)
	require.Len(t, writer.errors, 1)
	require.EqualValues(t, codes.FailedPrecondition, writer.errors[0].code)
	require.Contains(t, writer.errors[0].message, "request exceeds")
}

func TestDevelopmentComparisonMode(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	root := initRepo(t)
	r := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD", Working: true}}
	w := newTestWriter()
	dispatch(d, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, r, w)
	require.Len(t, w.errors, 1)
	require.EqualValues(t, codes.InvalidArgument, w.errors[0].code)
}
func TestDevelopmentComparisonModeBudget(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	root := initRepo(t)
	for i := range 50 {
		require.NoError(t, os.WriteFile(filepath.Join(root, strings.Repeat("a", i+1)), nil, 0600))
	}
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "HEAD"}, Paths: []string{"a"}}
	data, err := proto.Marshal(req)
	require.NoError(t, err)
	writer := comparisonBudgetWriter{testResponseWriter: newTestWriter(), budget: 1024}
	dispatchTestRequest(d, t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &pb.InnerRpcRequest{Method: rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, Payload: data}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
}
