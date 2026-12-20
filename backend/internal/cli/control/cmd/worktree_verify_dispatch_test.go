package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/development"
)

const (
	verifyWorkerB = "worker-B"
	verifyWorkerC = "worker-C"
	verifyBudget  = 1 << 20
)

type verifyDispatchFixture struct {
	repo, snapshot, marker string
	managers               map[string]*development.Manager
	verifyHook             func(context.Context, string, *pb.VerifyIntegrationRequest, func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error)
	inspectHook            func(context.Context, *pb.InspectIntegrationRequest, *pb.InspectIntegrationResponse) error
}

func newVerifyDispatchFixture(t *testing.T, targets ...string) *verifyDispatchFixture {
	t.Helper()
	repo, err := filepath.EvalSymlinks(testutil.NewGitRepo(t))
	require.NoError(t, err)
	f := &verifyDispatchFixture{
		repo: repo, marker: filepath.Join(t.TempDir(), "child-count"),
		managers: make(map[string]*development.Manager),
	}
	for _, target := range append([]string{verifyTestSource}, targets...) {
		m := development.New(t.TempDir(), t.TempDir(), quartz.NewReal())
		t.Cleanup(m.Close)
		f.managers[target] = m
	}
	require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked"), []byte("original"), 0600))
	for _, args := range [][]string{{"add", "tracked"}, {"-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "tracked"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	res, err := f.managers[verifyTestSource].PreviewIntegration(t.Context(), verifyFixtureCaller(), &pb.PreviewIntegrationRequest{
		Inputs: &pb.WorktreeInputs{Dir: repo, Base: "main", Selectors: []string{"branch:main"}, Working: true},
	}, verifyBudget)
	require.NoError(t, err)
	require.NotEmpty(t, res.Id)
	f.snapshot = res.Id
	return f
}

func verifyFixtureCaller() channel.Caller {
	return channel.LocalAgentCaller(userid.MustNew("u-spawn"))
}

func (f *verifyDispatchFixture) call(ctx context.Context, worker string, req *pb.InnerRpcRequest) (proto.Message, error) {
	manager := f.managers[worker]
	caller := verifyFixtureCaller()
	switch req.Method {
	case rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure:
		in := &pb.VerifyIntegrationRequest{}
		if err := proto.Unmarshal(req.Payload, in); err != nil {
			return nil, err
		}
		next := func() (*pb.VerifyIntegrationResponse, error) {
			return manager.VerifyIntegration(ctx, caller, in, verifyBudget)
		}
		if f.verifyHook != nil {
			return f.verifyHook(ctx, worker, in, next)
		}
		return next()
	case rpc.WorkerDevelopmentServiceInspectIntegrationProcedure:
		in := &pb.InspectIntegrationRequest{}
		if err := proto.Unmarshal(req.Payload, in); err != nil {
			return nil, err
		}
		res, err := manager.InspectIntegration(ctx, caller, in, verifyBudget)
		if err == nil && f.inspectHook != nil {
			err = f.inspectHook(ctx, in, res)
		}
		return res, err
	case rpc.WorkerDevelopmentServicePreviewIntegrationProcedure:
		in := &pb.PreviewIntegrationRequest{}
		if err := proto.Unmarshal(req.Payload, in); err != nil {
			return nil, err
		}
		return manager.PreviewIntegration(ctx, caller, in, verifyBudget)
	default:
		return nil, &channelwire.RPCError{Code: int32(codes.Unimplemented), Message: "unexpected method " + req.Method}
	}
}

func (f *verifyDispatchFixture) DispatchWith(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	resp, err := f.call(ctx, verifyTestSource, req)
	if err == nil {
		writeProtoResponse(w, resp)
		return
	}
	var refusal *channelwire.RPCError
	if errors.As(err, &refusal) {
		_ = w.SendErrorWithDetails(refusal.Code, refusal.Message, refusal.Domain, refusal.Reason)
		return
	}
	_ = w.SendError(int32(codes.InvalidArgument), err.Error())
}

func (f *verifyDispatchFixture) ipc(t *testing.T, targets ...string) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{workers: workerRows(append([]string{verifyTestSource}, targets...)...)}, f, func(r *controlipc.Router) {
		r.CrossWorker = &terminalPSCrossWorker{call: func(ctx context.Context, worker string, _ userid.UserID, req *pb.InnerRpcRequest) ([]byte, error) {
			resp, err := f.call(ctx, worker, req)
			if err != nil {
				return nil, err
			}
			return proto.Marshal(resp)
		}}
	})
	t.Setenv(controlenv.WorkerIDVariable, verifyTestSource)
}

func (f *verifyDispatchFixture) args(flags ...string) []string {
	args := []string{"wt", "verify", "--snapshot", f.snapshot, "--request-id", "dispatch-retry"}
	args = append(args, flags...)
	return append(args, "--", os.Args[0], "-test.run=^TestVerifyMarkerFixture$", "--", "verify-marker", f.marker)
}

func (f *verifyDispatchFixture) completed(ctx context.Context, worker, id string) (*pb.VerifyIntegrationResponse, error) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		res, err := f.managers[worker].VerifyIntegration(ctx, verifyFixtureCaller(), &pb.VerifyIntegrationRequest{Action: "status", Id: id, Offset: -1}, verifyBudget)
		if err != nil || res.GetState() != "running" {
			return res, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func TestVerifyDispatchFreshnessBeforeStart(t *testing.T) {
	for _, freshness := range []string{"stale", "unknown"} {
		t.Run(freshness, func(t *testing.T) {
			f := newVerifyDispatchFixture(t, verifyWorkerB)
			ctx := testutil.DeadlineContext(t)
			ready, resume := make(chan string, 1), make(chan struct{})
			var starts atomic.Int32
			f.verifyHook = func(ctx context.Context, worker string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
				if in.Action == "start" {
					starts.Add(1)
				}
				res, err := next()
				if worker == verifyWorkerB && in.Action == "ready" && err == nil {
					ready <- in.Id
					select {
					case <-resume:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return res, err
			}
			f.ipc(t, verifyWorkerB)
			live := runControlLive(t, f.args("--json", "--detach", "--require-current", "--allow-transfer", "--on", "id:"+verifyTestSource, "--on", "id:"+verifyWorkerB)...)
			id := receive(t, ctx, ready)
			if freshness == "stale" {
				require.NoError(t, os.WriteFile(filepath.Join(f.repo, "tracked"), []byte("changed after reserve"), 0600))
			} else {
				require.NoError(t, os.Rename(filepath.Join(f.repo, ".git"), filepath.Join(f.repo, "moved-git")))
			}
			close(resume)
			require.Equal(t, cli.ExitRefused, receive(t, ctx, live.code))
			require.Zero(t, starts.Load(), "a stale or unverifiable source reached start")
			require.NoFileExists(t, f.marker)
			for _, worker := range []string{verifyTestSource, verifyWorkerB} {
				result, err := f.completed(ctx, worker, id)
				require.NoError(t, err)
				require.Equal(t, "cancelled", result.State)
				require.Equal(t, "complete", result.Cleanup)
				require.NoDirExists(t, result.Directory)
			}
		})
	}
}

func TestVerifyDispatchInterruptedUploadCleansStaging(t *testing.T) {
	f := newVerifyDispatchFixture(t, verifyWorkerB, verifyWorkerC)
	ctx := testutil.DeadlineContext(t)
	uploaded := make(chan string, 1)
	f.verifyHook = func(ctx context.Context, worker string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
		res, err := next()
		if worker == verifyWorkerB && in.Action == "append" && err == nil {
			uploaded <- in.Id
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return res, err
	}
	f.ipc(t, verifyWorkerB, verifyWorkerC)
	interruptCtx, interrupt := context.WithCancelCause(ctx)
	defer interrupt(nil)
	done := make(chan int, 1)
	go func() {
		done <- cli.Execute(interruptCtx, leapmuxRoot(NewCommand()), f.args("--detach", "--allow-transfer", "--on", "id:"+verifyTestSource, "--on", "id:"+verifyWorkerB, "--on", "id:"+verifyWorkerC), strings.NewReader(""), io.Discard, io.Discard)
	}()
	id := receive(t, ctx, uploaded)
	interrupt(cli.ErrInterrupted)
	require.Equal(t, cli.ExitInterrupted, receive(t, ctx, done))
	for _, worker := range []string{verifyTestSource, verifyWorkerB} {
		result, err := f.completed(ctx, worker, id)
		require.NoError(t, err)
		require.Equal(t, "cancelled", result.State, worker)
		require.Equal(t, "complete", result.Cleanup)
		require.NoDirExists(t, result.Directory)
	}
	third, err := f.completed(ctx, verifyWorkerC, id)
	if !errors.Is(err, fs.ErrNotExist) {
		require.NoError(t, err)
		require.Equal(t, "cancelled", third.State)
		require.Equal(t, "complete", third.Cleanup)
	}
	require.NoFileExists(t, f.marker)
}

func TestVerifyDispatchLostStartAndPartialReport(t *testing.T) {
	for _, lostReply := range []bool{true, false} {
		name := "later Worker disconnected"
		if lostReply {
			name = "first start reply lost"
		}
		t.Run(name, func(t *testing.T) {
			f := newVerifyDispatchFixture(t, verifyWorkerB, verifyWorkerC)
			ctx := testutil.DeadlineContext(t)
			var started, ready atomic.Int32
			var acceptedID atomic.Pointer[string]
			var offline, acceptedCancelled atomic.Bool
			first := verifyTestSource
			if lostReply {
				first = verifyWorkerB
			}
			second := verifyWorkerB
			if lostReply {
				second = verifyTestSource
			}
			f.verifyHook = func(ctx context.Context, worker string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
				if in.Action == "ready" {
					res, err := next()
					if err == nil {
						ready.Add(1)
					}
					return res, err
				}
				if worker == second && offline.Load() {
					return nil, connect.NewError(connect.CodeUnavailable, "Worker disconnected after the first child completed")
				}
				if worker == first && in.Action == "cancel" {
					acceptedCancelled.Store(true)
				}
				if in.Action != "start" {
					return next()
				}
				started.Add(1)
				if worker != first || ready.Load() != 3 {
					return nil, errors.New("unexpected start before preparation or replay started a target again")
				}
				acceptedID.Store(&in.Id)
				if _, err := next(); err != nil {
					return nil, err
				}
				result, err := f.completed(ctx, worker, in.Id)
				if err != nil {
					return nil, err
				}
				if lostReply {
					return nil, connect.NewError(connect.CodeUnavailable, "start reply lost after the child finished")
				}
				offline.Store(true)
				return result, nil
			}
			f.ipc(t, verifyWorkerB, verifyWorkerC)
			args := f.args("--json", "--allow-transfer", "--on", "id:"+first, "--on", "id:"+second, "--on", "id:"+verifyWorkerC)
			out := runControlIn(t, "", args...)
			require.Equal(t, cli.ExitUnavailable, out.Code, out.Stderr)
			require.Len(t, out.lines(), 1, "keep one final stdout envelope")
			require.NotNil(t, out.Failure(t).Receipt)
			id := acceptedID.Load()
			require.NotNil(t, id)
			var partial map[string]any
			for line := range strings.SplitSeq(out.Stderr, "\n") {
				var envelope decodedEnvelope
				if json.Unmarshal([]byte(line), &envelope) == nil && envelope.Data["coverage"] == "partial" {
					partial = envelope.Data
				}
			}
			assert.NotNil(t, partial, "missing partial dispatch notice: %s", out.Stderr)
			// Replay after the missing reply or connection loss. It observes the
			// original run and leaves the accepted child and unreachable job alone.
			replay := runControlIn(t, "", args...)
			saved := replay.envelope(t).Data
			require.Equal(t, *id, saved["run_id"])
			require.Equal(t, int32(1), started.Load())
			require.False(t, acceptedCancelled.Load(), "cleanup sent cancel to the accepted target")
			savedResults := saved["results"].(map[string]any)
			require.Equal(t, "failed", savedResults[first].(map[string]any)["state"])
			require.Equal(t, "cancelled", savedResults[verifyWorkerC].(map[string]any)["state"])
			if lostReply {
				require.Equal(t, "complete", saved["coverage"])
				require.Equal(t, "cancelled", savedResults[second].(map[string]any)["state"])
			} else {
				require.Equal(t, cli.ExitUnavailable, replay.Code)
				require.Equal(t, "partial", saved["coverage"])
				require.Equal(t, "unknown", savedResults[second].(map[string]any)["state"])
			}
			log, err := os.ReadFile(f.marker)
			require.NoError(t, err)
			require.Equal(t, "child\n", string(log))
			cleaned, err := f.completed(ctx, verifyWorkerC, *id)
			require.NoError(t, err)
			require.Equal(t, "cancelled", cleaned.State, "the Worker never received a start")
			require.Equal(t, "complete", cleaned.Cleanup)
			require.NoDirExists(t, cleaned.Directory)
			if partial == nil {
				return
			}
			require.Equal(t, *id, partial["run_id"])
			require.Equal(t, []any{first, second, verifyWorkerC}, partial["targets"])
			results := partial["results"].(map[string]any)
			if lostReply {
				require.Equal(t, "unknown", results[first].(map[string]any)["state"])
				require.Equal(t, "cancelled", results[second].(map[string]any)["state"])
			} else {
				require.Equal(t, "failed", results[first].(map[string]any)["state"])
				require.EqualValues(t, 9, results[first].(map[string]any)["exit_code"])
				require.Equal(t, "unknown", results[second].(map[string]any)["state"])
			}
			require.Equal(t, "cancelled", results[verifyWorkerC].(map[string]any)["state"])
		})
	}
}

func TestVerifyDispatchCorruptSecondPack(t *testing.T) {
	f := newVerifyDispatchFixture(t, verifyWorkerB)
	var starts atomic.Int32
	var firstReady, corruptRefused atomic.Bool
	f.verifyHook = func(_ context.Context, worker string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
		if in.Action == "start" {
			starts.Add(1)
		}
		if worker == verifyWorkerB && in.Action == "append" && in.Offset == 0 {
			in.Chunk[0] ^= 1
		}
		res, err := next()
		if in.Action == "ready" {
			if worker == verifyTestSource {
				firstReady.Store(err == nil && res.GetState() == "ready")
			} else {
				corruptRefused.Store(err != nil)
			}
		}
		return res, err
	}
	f.ipc(t, verifyWorkerB)
	out := runControlIn(t, "", f.args("--json", "--allow-transfer", "--on", "id:"+verifyTestSource, "--on", "id:"+verifyWorkerB)...)
	require.NotEqual(t, cli.ExitOK, out.Code, out.Stderr)
	require.True(t, firstReady.Load())
	require.True(t, corruptRefused.Load(), "the second target rejected a corrupt pack")
	require.Zero(t, starts.Load())
	require.NoFileExists(t, f.marker)
}

func TestVerifyDispatchPackEOF(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		mutate        func(*pb.InspectIntegrationResponse)
	}{
		{"early EOF", "unexpected EOF", func(res *pb.InspectIntegrationResponse) { res.Chunk = res.Chunk[:len(res.Chunk)-1] }},
		{"missing EOF", "unexpected EOF", func(res *pb.InspectIntegrationResponse) { res.Eof = false }},
		{"excess bytes", "beyond the candidate size", func(res *pb.InspectIntegrationResponse) { res.Chunk = append(res.Chunk, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerifyDispatchFixture(t)
			var ready atomic.Bool
			f.inspectHook = func(_ context.Context, in *pb.InspectIntegrationRequest, res *pb.InspectIntegrationResponse) error {
				if in.ExportPack {
					tc.mutate(res)
				}
				return nil
			}
			f.verifyHook = func(_ context.Context, _ string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
				if in.Action == "ready" {
					ready.Store(true)
				}
				return next()
			}
			f.ipc(t)
			out := runControlIn(t, "", f.args("--json", "--detach")...)
			require.False(t, ready.Load(), "the client accepted an inconsistent pack page")
			require.Contains(t, out.Failure(t).Message, tc.message)
			require.NoFileExists(t, f.marker)
		})
	}
}

func TestVerifyLogDeadlinePreservesVerdict(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	run.Dispatch[verifyTestSource] = &pb.TargetResult{State: "failed", ExitCode: proto.Int32(9)}
	pageEntered := make(chan struct{}, 1)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(ctx context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			switch in.Offset {
			case -1:
				return &pb.VerifyIntegrationResponse{State: "failed", ExitCode: proto.Int32(9)}, codes.OK
			case 0:
				return &pb.VerifyIntegrationResponse{Logs: []byte("retained log prefix")}, codes.OK
			default:
				pageEntered <- struct{}{}
				<-ctx.Done()
				return nil, codes.DeadlineExceeded
			}
		},
	})
	out := runControl(t, "wt", "status", verifyTestRunID, "--follow", "--timeout", "350ms", "--logs")
	require.Len(t, pageEntered, 1, "the wait expired during log paging")
	require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
	data := out.envelope(t).Data
	require.Equal(t, "failed", data["outcome"])
	require.Equal(t, "partial", data["log_availability"].(map[string]any)[verifyTestSource])
	require.Equal(t, "retained log prefix", data["logs"].(map[string]any)[verifyTestSource])
}

func TestVerifyDispatchReserveRefusal(t *testing.T) {
	f := newVerifyDispatchFixture(t)
	f.verifyHook = func(_ context.Context, _ string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
		if in.Action == "reserve" {
			return nil, &channelwire.RPCError{
				Code: int32(codes.FailedPrecondition), Message: "snapshot is no longer current",
				Reason: pb.RpcErrorReason_RPC_ERROR_REASON_INTEGRATION_REFUSED,
			}
		}
		return next()
	}
	f.ipc(t)
	out := runControlIn(t, "", f.args("--json", "--require-current")...)
	require.Equal(t, cli.ExitRefused, out.Code, out.Stderr)
	require.Equal(t, cli.CodeConflict, out.Failure(t).Code)
}

func TestVerifyRecoveryUsesExplicitHub(t *testing.T) {
	f := newVerifyDispatchFixture(t)
	h := startHubChannelHarness(t, &recordingHub{workers: workerRows(verifyTestSource)}, f)
	for _, method := range []string{rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure} {
		h.dispatcher.Handle(method, channel.Registration{}, f.DispatchWith)
	}
	route := "leapmux --hub " + h.url + " worktree "
	worker := "--worker id:" + verifyTestSource
	preview := runControlText(t, "--hub", h.url, "wt", "preview", "--dir", f.repo, "--base", "main", "--worker", "id:"+verifyTestSource, "branch:main")
	assert.Contains(t, string(preview.ok(t)), route+"verify "+worker+" --snapshot")

	args := append([]string{"--hub", h.url}, f.args("--worker", "id:"+verifyTestSource)...)
	out := runControlText(t, args...)
	require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
	assert.Contains(t, out.Stderr, "resume with "+route+"status "+worker)
	assert.Contains(t, out.Stdout, "Logs  "+route+"status "+worker)
	assert.Contains(t, out.Stdout, "--on id:"+verifyTestSource+" --logs")
	require.False(t, slices.Contains(strings.Fields(out.Stdout), "Resume"), "a completed failure should offer its retained logs")
}

func TestVerifyMixedChannelBudgets(t *testing.T) {
	for _, small := range []string{verifyTestSource, verifyWorkerC} {
		t.Run(small, func(t *testing.T) {
			f := newVerifyDispatchFixture(t, verifyWorkerB, verifyWorkerC)
			f.ipc(t, verifyWorkerB, verifyWorkerC)
			var oversized, seen atomic.Bool
			f.verifyHook = func(ctx context.Context, worker string, req *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
				if worker == small && (proto.Size(req)+128 > 65519 || req.Action == "start" && len(req.Run.Dispatch) != 0) {
					oversized.Store(true)
					return nil, connect.NewError(connect.CodeResourceExhausted, "metadata too large")
				}
				if req.Action == "start" && worker == verifyWorkerB {
					seen.Store(true)
					return &pb.VerifyIntegrationResponse{State: "failed", Detail: strings.Repeat("x", 90000), Cleanup: "complete"}, nil
				}
				if req.Action == "start" && worker == verifyWorkerC {
					return &pb.VerifyIntegrationResponse{State: "passed", Cleanup: "complete"}, nil
				}
				return next()
			}
			args := f.args("--allow-transfer", "--on", verifyWorkerB, "--on", verifyWorkerC, "--detach")
			out := runControlIn(t, "", append([]string{"--json"}, args...)...)
			require.True(t, seen.Load(), out.Stderr)
			require.False(t, oversized.Load(), "a prior target's diagnostics exceeded the channel budget")
			require.Equal(t, 0, out.Code, out.Stderr)
			rows := out.Data(t)["results"].(map[string]any)
			require.Equal(t, "failed", rows[verifyWorkerB].(map[string]any)["state"])
			require.Equal(t, "passed", rows[verifyWorkerC].(map[string]any)["state"])
		})
	}
}

func TestVerifyWindowsIPCHint(t *testing.T) {
	t.Parallel()
	route := commandRoute{socketURL: "npipe://./pipe/leapmux"}
	for _, verb := range []string{"status", "cancel"} {
		cmd := verificationCommand(verb, "worker-A", verifyTestRunID)
		require.Contains(t, route.routeCommand(cmd), route.socketURL)
		require.Contains(t, route.routeCommand(cmd), cmd)
	}
}

func TestVerifyMarkerFixture(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "verify-marker" {
		return
	}
	file, err := os.OpenFile(os.Args[len(os.Args)-1], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	_, err = file.WriteString("child\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	os.Exit(9)
}

func TestVerifyTargetPrivacy(t *testing.T) {
	t.Parallel()
	run := verifyTestRun(verifyWorkerB, verifyWorkerC)
	run.CaptureInputs = &pb.WorktreeInputs{Dir: "/private"}
	run.TargetSelectors = []string{"name:private"}
	run.SnapshotSelector = "private"
	run.RequestId = "private"
	sent := targetLaunch(run)
	require.Empty(t, sent.Targets)
	require.Empty(t, sent.TargetSelectors)
	require.Nil(t, sent.CaptureInputs)
	require.Empty(t, sent.SnapshotSelector)
	require.Empty(t, sent.RequestId)
	require.Equal(t, run.Command, sent.Command)
	require.Len(t, run.Targets, 2)
}

func TestVerifyDispatchEachStart(t *testing.T) {
	f := newVerifyDispatchFixture(t, verifyWorkerB)
	var starts atomic.Int32
	f.verifyHook = func(_ context.Context, _ string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
		res, err := next()
		if in.Action == "start" && starts.Add(1) == 1 {
			err = os.WriteFile(filepath.Join(f.repo, "tracked"), []byte("after start"), 0600)
		}
		return res, err
	}
	f.ipc(t, verifyWorkerB)
	result := runControlIn(t, "", f.args("--json", "--detach", "--require-current", "--allow-transfer", "--on", "id:"+verifyTestSource, "--on", "id:"+verifyWorkerB)...)
	require.Equal(t, cli.ExitRefused, result.Code, result.Stderr)
	require.Equal(t, int32(1), starts.Load())
}

func TestVerifyPreparing(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	var calls atomic.Int32
	startVerifyTestIPC(t, verifyTestRPC{inspect: verifyRunInspection(run, "current"), verify: func(_ context.Context, r *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
		if r.Action == "record" {
			run.Dispatch[r.Target] = r.Observation
			return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
		}
		if calls.Add(1) == 1 {
			return &pb.VerifyIntegrationResponse{State: "ready"}, codes.OK
		}
		return &pb.VerifyIntegrationResponse{State: "passed"}, codes.OK
	}})
	result := runControl(t, "wt", "status", run.Id, "--follow", "--timeout", "10s")
	require.Equal(t, 0, result.Code, result.Stderr)
	require.Equal(t, "passed", result.envelope(t).Data["outcome"])
}
func TestVerifyPendingReplay(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	startVerifyTestIPC(t, verifyTestRPC{verify: func(_ context.Context, r *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
		if r.Action != "lookup" {
			return nil, codes.InvalidArgument
		}
		return &pb.VerifyIntegrationResponse{Run: run, State: "existing"}, codes.OK
	}})
	result := runControlIn(t, "", "--json", "wt", "verify", "--detach", "--snapshot", verifyTestSnapshotID, "--request-id", "retry", "--", "task")
	require.Equal(t, "reserved", result.envelope(t).Data["outcome"])
}

func TestVerifyForgetExpired(t *testing.T) {
	startVerifyTestIPC(t, verifyTestRPC{inspect: func(_ context.Context, r *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code) {
		if r.Forget {
			return &pb.InspectIntegrationResponse{}, codes.OK
		}
		return nil, codes.NotFound
	}})
	out := runControl(t, "wt", "forget", verifyTestSnapshotID)
	require.Equal(t, 0, out.Code, out.Stderr)
}
func TestVerifyPreflightAdmission(t *testing.T) {
	f := newVerifyDispatchFixture(t, verifyWorkerB)
	f.ipc(t, verifyWorkerB)
	f.verifyHook = func(ctx context.Context, worker string, req *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
		if worker == verifyWorkerB {
			return f.managers[worker].VerifyIntegration(ctx, verifyFixtureCaller(), req, 1024)
		}
		return next()
	}
	args := append(f.args("--dry-run", "--on", verifyWorkerB), strings.Repeat("x", 2048))
	out := runControlIn(t, "", args...)
	require.NotZero(t, out.Code)
	require.NoFileExists(t, f.marker)
}

func TestVerifyLogTail(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	run.Dispatch[verifyTestSource] = &pb.TargetResult{State: "failed"}
	var fetched atomic.Int64
	startVerifyTestIPC(t, verifyTestRPC{inspect: verifyRunInspection(run, "current"), verify: func(_ context.Context, r *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
		res := &pb.VerifyIntegrationResponse{State: "failed"}
		if r.Offset >= 0 {
			count := 8192
			if r.LogTail {
				count = 2048
			}
			res.Logs = []byte(strings.Repeat("a", count))
			res.Eof = true
			fetched.Add(int64(count))
		}
		return res, codes.OK
	}})
	out := runControl(t, "wt", "status", run.Id)
	require.Contains(t, out.Stdout, strings.Repeat("a", 2048))
	require.Equal(t, int64(2048), fetched.Load())
}

func TestVerifyParallel(t *testing.T) {
	for _, action := range []string{"prepare", "status"} {
		t.Run(action, func(t *testing.T) {
			f := newVerifyDispatchFixture(t, verifyWorkerB, verifyWorkerC)
			f.ipc(t, verifyWorkerB, verifyWorkerC)
			var arrivals atomic.Int32
			var timedOut atomic.Bool
			both := make(chan struct{})
			f.verifyHook = func(ctx context.Context, _ string, r *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
				if r.Action == action && (action != "status" || r.Offset == -1) {
					switch arrivals.Add(1) {
					case 1:
						select {
						case <-both:
						case <-ctx.Done():
							return nil, ctx.Err()
						case <-time.After(2 * time.Second):
							timedOut.Store(true)
						}
					case 2:
						close(both)
					}
				}
				return next()
			}
			args := f.args("--json", "--allow-transfer", "--on", "id:"+verifyWorkerB, "--on", "id:"+verifyWorkerC)
			out := runControlIn(t, "", args...)
			require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
			require.GreaterOrEqual(t, arrivals.Load(), int32(2))
			require.False(t, timedOut.Load())
		})
	}
}

func TestVerifyLostReservationReply(t *testing.T) {
	f := newVerifyDispatchFixture(t, verifyWorkerB)
	f.ipc(t, verifyWorkerB)
	var savedID atomic.Pointer[string]
	var replayed atomic.Bool
	f.verifyHook = func(_ context.Context, _ string, in *pb.VerifyIntegrationRequest, next func() (*pb.VerifyIntegrationResponse, error)) (*pb.VerifyIntegrationResponse, error) {
		if savedID.Load() != nil {
			if in.Action != "lookup" {
				return nil, errors.New("retry must only retrieve the original reservation")
			}
			replayed.Store(true)
		}
		reply, err := next()
		if err == nil && in.Action == "reserve" {
			savedID.Store(&reply.Run.Id)
			return nil, &channelwire.RPCError{Code: int32(codes.Unavailable), Message: "lost reservation acknowledgement"}
		}
		return reply, err
	}
	args := f.args("--json", "--allow-transfer", "--detach", "--on", "id:"+verifyWorkerB)
	initial := runControlIn(t, "", args...)
	require.Equal(t, cli.ExitUnavailable, initial.Code, initial.Stderr)
	require.NotNil(t, savedID.Load())
	retry := runControlIn(t, "", args...)
	require.Equal(t, cli.ExitOK, retry.Code, retry.Stderr)
	data := retry.Data(t)
	require.True(t, replayed.Load())
	require.Equal(t, *savedID.Load(), data["run_id"])
	require.Equal(t, "reserved", data["outcome"])
	_, err := f.managers[verifyWorkerB].VerifyIntegration(t.Context(), verifyFixtureCaller(), &pb.VerifyIntegrationRequest{Action: "status", Id: *savedID.Load(), Offset: -1}, verifyBudget)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NoFileExists(t, f.marker)
}
