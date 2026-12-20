package cmd

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

type overlapTestIPC func(*pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code)

func (dispatch overlapTestIPC) DispatchWith(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	var inputs pb.CompareWorktreesRequest
	if err := proto.Unmarshal(req.Payload, &inputs); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	res, code := dispatch(&inputs)
	if code == codes.NotFound {
		_ = w.SendErrorWithDetails(int32(code), "multiple checkouts", pb.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, pb.RpcErrorReason_RPC_ERROR_REASON_AMBIGUOUS_WORKTREE)
		return
	}
	if code != codes.OK {
		_ = w.SendError(int32(code), code.String())
		return
	}
	b, err := proto.Marshal(res)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(b))
}

func TestDevelopmentOverlapAmbiguousCLI(t *testing.T) {
	dispatch := overlapTestIPC(func(_ *pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code) {
		return nil, codes.NotFound
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControl(t, "wt", "overlap", "--dir", t.TempDir(), "branch:ambiguous")
	require.Equal(t, cli.ExitNotFound, out.Code)
	out.requireFailure(t, cli.CodeAmbiguousTarget)
}

func TestDevelopmentOverlapExcludedCLI(t *testing.T) {
	dispatch := overlapTestIPC(func(_ *pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code) {
		return &pb.CompareWorktreesResponse{
			Revision: "one", Base: "1234567890", ObservedBase: "1234567890", BaseRef: "main",
			Checkouts: []*pb.CheckoutChanges{{Path: "/topic", ExcludedUntracked: 1}},
			Merges:    []*pb.MergeCheck{{State: "clean"}},
		}, codes.OK
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControlText(t, "wt", "overlap", "--dir", t.TempDir(), "--path", "src/**", "--fail-on", "conflict")
	require.Equal(t, cli.ExitRefused, out.Code)
	require.Contains(t, out.Stdout, "1 untracked")
	require.Contains(t, out.Stdout, "0 skipped")
	require.NotContains(t, out.Stdout, "1234567890")
	out = runControlText(t, "wt", "overlap", "--wide", "--dir", t.TempDir(), "--check-merge")
	require.Equal(t, 0, out.Code)
	require.Contains(t, out.Stdout, "1234567890")
}

func TestDevelopmentOverlapFollowGapAndConflictDetail(t *testing.T) {
	for _, transport := range []string{"in-band refusal", "channel notification"} {
		t.Run(transport, func(t *testing.T) {
			var calls atomic.Int32
			dispatch := overlapTestIPC(func(req *pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code) {
				first := &pb.CompareWorktreesResponse{
					Revision: "one", Base: "original-base", ObservedBase: "original-base", BaseRef: "main",
					Merges: []*pb.MergeCheck{{State: "pending", Detail: "first explanation"}},
				}
				switch calls.Add(1) {
				case 1:
					return first, codes.OK
				case 2:
					return nil, codes.Unavailable
				case 3:
					if req.PinnedBase != "original-base" || req.Previous != "" {
						return nil, codes.InvalidArgument
					}
					first.Revision, first.ObservedBase = "reconciled", "new-base"
					return first, codes.OK
				case 4:
					first.Revision, first.ObservedBase = "detail", "new-base"
					first.Merges[0].Detail = "second explanation"
					return first, codes.OK
				default:
					first.Revision, first.ObservedBase = "conflict", "new-base"
					first.Merges[0].State = "conflict"
					return first, codes.OK
				}
			})
			hub := &recordingHub{workers: workerRows("worker-A")}
			args := []string{"wt", "overlap", "--dir", t.TempDir(), "--follow", "--fail-on", "conflict"}
			if transport == "in-band refusal" {
				startSpawnIPC(t, hub, dispatch)
				t.Setenv(controlenv.WorkerIDVariable, "worker-A")
			} else {
				var h *hubChannelHarness
				wrapped := funcDispatcher(func(ctx context.Context, caller channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
					if calls.Load() == 1 {
						calls.Add(1)
						if err := h.notifyLatestChannelClosed(); err != nil {
							t.Error(err)
						}
						return
					}
					dispatch.DispatchWith(ctx, caller, req, w)
				})
				h = startHubChannelHarness(t, hub, wrapped)
				args = append(args, "--hub", h.url, "--worker", "worker-A")
			}
			out := runControl(t, args...)
			require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
			require.Len(t, out.Events(t), 6, out.Stdout)
			require.Contains(t, out.Stdout, "stream.unavailable")
			require.Contains(t, out.Stdout, "stream.gap")
			require.Contains(t, out.Stdout, `"reconciled":true`)
			require.Contains(t, out.Stdout, "new-base")
		})
	}
}

func TestDevelopmentOverlapCompletion(t *testing.T) {
	dispatch := funcDispatcher(func(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		if req.Method != rpc.WorkerGitServiceListGitWorktreesProcedure {
			_ = w.SendError(int32(codes.InvalidArgument), "unexpected method")
			return
		}
		writeProtoResponse(w, &pb.ListGitWorktreesResponse{Worktrees: []*pb.GitWorktreeEntry{
			{Path: "/repo", Branch: "main"}, {Path: "/space ", Branch: "topic"}, {Path: "/second", Branch: "duplicate"}, {Path: "/third", Branch: "duplicate"},
		}})
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControlText(t, "__complete", "wt", "overlap", "--dir", "/repo", "branch:")
	require.Equal(t, 0, out.Code, out.Stderr)
	require.Contains(t, out.Stdout, "branch:main")
	require.NotContains(t, out.Stdout, "branch:duplicate")
	out = runControlText(t, "__complete", "wt", "preview", "--dir", "/repo", "path:/se")
	require.Equal(t, 0, out.Code, out.Stderr)
	require.Contains(t, out.Stdout, "path:/second")
	out = runControlText(t, "__complete", "wt", "overlap", "--dir", "/repo", "/space")
	require.Contains(t, out.Stdout, "/space \t")
	for _, command := range []string{"verify", "status"} {
		tree := NewCommand()
		leaf, _, err := tree.Find([]string{"worktree", command})
		require.NoError(t, err)
		_, ok := leaf.GetFlagCompletionFunc("on")
		require.True(t, ok, command)
	}
}

func TestDevelopmentOverlapRestartKeepsOptions(t *testing.T) {
	for _, observed := range []string{"new-base", ""} {
		dispatch := overlapTestIPC(func(req *pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code) {
			return &pb.CompareWorktreesResponse{
				Revision: "moved", Base: "original-base", ObservedBase: observed, BaseRef: "main",
				Merges: []*pb.MergeCheck{{State: "conflict"}},
			}, codes.OK
		})
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		out := runControlText(t, "wt", "overlap", "--worker", "id:worker-A", "--dir", "/repo with spaces", "--path", "src/**", "--check-merge", "--follow", "--fail-on", "conflict", "path:/another checkout", "branch:topic")
		require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
		for _, part := range []string{"--worker id:worker-A", "--dir '/repo with spaces'", "--path 'src/**'", "--check-merge", "--follow", "--fail-on conflict", "'path:/another checkout'", "branch:topic"} {
			require.Contains(t, out.Stdout, part)
		}
		if observed == "" {
			require.Contains(t, out.Stdout, "--base '<ref>'")
		} else {
			require.Contains(t, out.Stdout, "--base new-base")
		}
	}
}

func TestDevelopmentOverlapDistinguishesDuplicateBranches(t *testing.T) {
	dispatch := overlapTestIPC(func(_ *pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code) {
		return &pb.CompareWorktreesResponse{
			Revision: "one", Base: "base", ObservedBase: "base", BaseRef: "main",
			Checkouts: []*pb.CheckoutChanges{
				{Path: "/first", Branch: "topic", Committed: []string{"shared"}},
				{Path: "/second", Branch: "topic", Staged: []string{"shared"}},
				{Path: "/detached", Unstaged: []string{"shared"}},
			},
		}, codes.OK
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControlText(t, "wt", "overlap", "--dir", "/repo", "path:/first", "path:/second", "path:/detached")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	require.Contains(t, out.Stdout, "topic /first (committed) · topic /second (staged) · /detached (unstaged)")
}

func TestDevelopmentRecordCompletion(t *testing.T) {
	dispatch := funcDispatcher(func(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var r pb.InspectIntegrationRequest
		if req.Method != rpc.WorkerDevelopmentServiceInspectIntegrationProcedure || proto.Unmarshal(req.Payload, &r) != nil || !r.CompleteId || r.Forget {
			_ = w.SendError(int32(codes.InvalidArgument), "unexpected command")
			return
		}
		writeProtoResponse(w, &pb.InspectIntegrationResponse{MatchingIds: []string{r.Id + "abcde"}})
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	for _, tc := range []struct {
		args               []string
		included, excluded string
	}{
		{[]string{"verify", "--snapshot", ""}, "s_abcde", "r_abcde"},
		{[]string{"cancel", ""}, "r_abcde", "s_abcde"},
		{[]string{"status", "s_a"}, "s_aabcde", "r_abcde"},
		{[]string{"forget", "r_a"}, "r_aabcde", "s_abcde"},
	} {
		out := runControlText(t, append([]string{"__complete", "wt"}, tc.args...)...)
		require.Equal(t, 0, out.Code, out.Stderr)
		require.Contains(t, out.Stdout, tc.included)
		require.NotContains(t, out.Stdout, tc.excluded)
	}
}

func TestDevelopmentOverlapHeartbeat(t *testing.T) {
	var calls atomic.Int32
	dispatch := overlapTestIPC(func(*pb.CompareWorktreesRequest) (*pb.CompareWorktreesResponse, codes.Code) {
		row := &pb.CheckoutChanges{Path: "/a"}
		res := &pb.CompareWorktreesResponse{Revision: "one", Base: "base", ObservedBase: "base", Checkouts: []*pb.CheckoutChanges{row}}
		switch calls.Add(1) {
		case 1:
		case 2:
			row.Agents = []string{"new-agent"}
		case 3:
			row.Error = "temporary"
			res.Revision = "partial"
		case 4:
		default:
			return nil, codes.InvalidArgument
		}
		return res, codes.OK
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControl(t, "wt", "overlap", "--dir", t.TempDir(), "--follow")
	require.Contains(t, out.Stdout, "new-agent")
	require.Contains(t, out.Stdout, "temporary")
	require.Equal(t, int32(5), calls.Load())
}
