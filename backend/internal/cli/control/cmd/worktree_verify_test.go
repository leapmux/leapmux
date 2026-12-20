package cmd

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

const (
	verifyTestSource     = "worker-A"
	verifyTestRunID      = "r_abcdefghijklmnopqrstuvwxyz"
	verifyTestSnapshotID = "s_abcdefghijklmnopqrstuvwxyz"
)

type verifyTestRPC struct {
	inspect func(context.Context, *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code)
	verify  func(context.Context, *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code)
}

func (d verifyTestRPC) DispatchWith(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	var response proto.Message
	var code codes.Code
	switch req.Method {
	case rpc.WorkerDevelopmentServiceInspectIntegrationProcedure:
		in := &pb.InspectIntegrationRequest{}
		if d.inspect == nil || proto.Unmarshal(req.Payload, in) != nil {
			_ = w.SendError(int32(codes.Unimplemented), "unexpected inspection")
			return
		}
		response, code = d.inspect(ctx, in)
	case rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure:
		in := &pb.VerifyIntegrationRequest{}
		if d.verify == nil || proto.Unmarshal(req.Payload, in) != nil {
			_ = w.SendError(int32(codes.Unimplemented), "unexpected verification")
			return
		}
		response, code = d.verify(ctx, in)
	default:
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method")
		return
	}
	if code != codes.OK {
		_ = w.SendError(int32(code), code.String())
		return
	}
	writeProtoResponse(w, response)
}

func startVerifyTestIPC(t *testing.T, dispatcher verifyTestRPC, workers ...string) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{workers: workerRows(append([]string{verifyTestSource}, workers...)...)}, dispatcher, func(r *controlipc.Router) {
		r.CrossWorker = &terminalPSCrossWorker{call: func(context.Context, string, userid.UserID, *pb.InnerRpcRequest) ([]byte, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "target Worker is offline")
		}}
	})
	t.Setenv(controlenv.WorkerIDVariable, verifyTestSource)
}

func verifyRunInspection(run *pb.VerificationRun, freshness string) func(context.Context, *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code) {
	return func(_ context.Context, _ *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code) {
		return &pb.InspectIntegrationResponse{Run: proto.CloneOf(run), Freshness: freshness}, codes.OK
	}
}

func verifyTestRun(targets ...string) *pb.VerificationRun {
	dispatch := make(map[string]*pb.TargetResult)
	for _, worker := range targets {
		dispatch[worker] = &pb.TargetResult{State: "pending"}
	}
	return &pb.VerificationRun{Id: verifyTestRunID, SnapshotId: verifyTestSnapshotID, Source: verifyTestSource, Targets: targets, Dispatch: dispatch}
}

func TestVerifyLogAvailability(t *testing.T) {
	for _, tc := range []struct {
		name             string
		state            string
		pageError        codes.Code
		firstPage        bool
		wantLog          string
		wantAvailability string
	}{
		{"running", "running", codes.OK, false, "live output", "available"},
		{"unavailable", "passed", codes.Unavailable, false, "", "unavailable"},
		{"partial", "passed", codes.Unavailable, true, "first page", "partial"},
		{"short page", "passed", codes.OK, true, "first page", "partial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := verifyTestRun(verifyTestSource)
			startVerifyTestIPC(t, verifyTestRPC{
				inspect: verifyRunInspection(run, "current"),
				verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
					switch {
					case in.Action == "record":
						run.Dispatch[in.Target] = in.Observation
						return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
					case in.Action == "status" && in.Offset == -1:
						return &pb.VerifyIntegrationResponse{State: tc.state, Directory: "/var/verify/checkout"}, codes.OK
					case tc.firstPage && in.Offset == 0:
						return &pb.VerifyIntegrationResponse{Logs: []byte("first page")}, codes.OK
					case tc.state == "running":
						return &pb.VerifyIntegrationResponse{Logs: []byte("live output"), Eof: true}, codes.OK
					default:
						return &pb.VerifyIntegrationResponse{}, tc.pageError
					}
				},
			})
			out := runControl(t, "wt", "status", verifyTestRunID, "--logs")
			data := out.Data(t)
			require.Equal(t, "complete", data["coverage"])
			require.Equal(t, tc.state, data["outcome"])
			row := data["results"].(map[string]any)[verifyTestSource].(map[string]any)
			require.Equal(t, "/var/verify/checkout", row["directory"])
			if tc.wantLog != "" {
				require.Equal(t, tc.wantLog, data["logs"].(map[string]any)[verifyTestSource])
			}
			require.Equal(t, tc.wantAvailability, data["log_availability"].(map[string]any)[verifyTestSource])
		})
	}
}

func TestVerifyWorkerTimeoutIsIndependentOfViewer(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	deadlines := make(chan time.Time, 1)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(ctx context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			if in.Action != "status" {
				return nil, codes.Unimplemented
			}
			deadline, _ := ctx.Deadline()
			deadlines <- deadline
			return nil, codes.DeadlineExceeded
		},
	})
	out := runControl(t, "wt", "status", verifyTestRunID, "--follow", "--timeout", "1m")
	require.Equal(t, cli.ExitUnavailable, out.Code, out.Stdout)
	// The Worker keeps its RPC budget even when the viewer stops earlier.
	deadline := receive(t, testutil.DeadlineContext(t), deadlines)
	require.True(t, deadline.After(time.Now().Add(time.Minute)), "viewer timeout reached the Worker: %s", deadline)
}

// Expire the viewer only after the Worker starts the request under test.
func expireVerificationWait(t *testing.T, entered <-chan struct{}, args ...string) cliOutcome {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	previous := verificationWaitClock
	verificationWaitClock = clock
	t.Cleanup(func() { verificationWaitClock = previous })
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, append([]string{"wt", "status", verifyTestRunID, "--follow", "--timeout", "1m", "--json"}, args...)...)
	receive(t, ctx, entered)
	clock.Advance(time.Minute).MustWait(ctx)
	return finishLiveRun(t, ctx, run)
}

func TestVerifyWaitDeadline(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	entered := make(chan struct{}, 1)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(ctx context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			if in.Action != "status" {
				return nil, codes.Unimplemented
			}
			entered <- struct{}{}
			<-ctx.Done()
			return nil, codes.DeadlineExceeded
		},
	})
	out := expireVerificationWait(t, entered)
	require.Equal(t, cli.ExitWaitEnded, out.Code, out.Stderr)
	require.Equal(t, cli.CodeTimeout, out.Failure(t).Code)
	out = runControl(t, "wt", "status", verifyTestRunID, "--timeout", "0s")
	require.Equal(t, cli.ExitUsage, out.Code, out.Stderr)
}

func TestVerifyReplayPrecedesSnapshotInspection(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: func(context.Context, *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code) {
			return nil, codes.NotFound
		},
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			got := in.GetRun()
			if in.Action != "lookup" || got.GetSource() != verifyTestSource || got.GetRequestId() != "retry" ||
				got.GetSnapshotSelector() != verifyTestSnapshotID || !got.GetRequireCurrent() || got.GetCommand().GetArgv()[0] != "task" {
				return nil, codes.InvalidArgument
			}
			return &pb.VerifyIntegrationResponse{State: "existing", Run: run}, codes.OK
		},
	})
	out := runControlText(t, "wt", "verify", "-q", "--detach", "--snapshot", verifyTestSnapshotID, "--request-id", "retry", "--require-current", "--", "task")
	require.Equal(t, verifyTestRunID+"\n", string(out.ok(t)))
}

func TestVerifySavedVerdict(t *testing.T) {
	for _, tc := range []struct {
		state, outcome string
		code           int
	}{
		{"timed_out", "timed_out", cli.ExitWaitEnded},
		{"skipped", "skipped", cli.ExitFailure},
		{"failed", "failed", cli.ExitFailure},
	} {
		t.Run(tc.state, func(t *testing.T) {
			run := verifyTestRun(verifyTestSource)
			run.Dispatch[verifyTestSource] = &pb.TargetResult{State: tc.state, Cleanup: "complete"}
			startVerifyTestIPC(t, verifyTestRPC{
				inspect: verifyRunInspection(run, "current"),
				verify: func(context.Context, *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
					return nil, codes.Unavailable
				},
			})
			out := runControl(t, "wt", "status", verifyTestRunID, "--follow")
			require.Equal(t, tc.code, out.Code, out.Stderr)
			require.Equal(t, tc.outcome, out.envelope(t).Data["outcome"])
			require.Equal(t, "complete", out.envelope(t).Data["coverage"])
		})
	}
}

func TestVerifyReconciliationUsesCanonicalObservation(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	run.Dispatch[verifyTestSource] = &pb.TargetResult{State: "passed", Cleanup: "complete", Directory: "/canonical"}
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			if in.Action == "record" {
				return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
			}
			return &pb.VerifyIntegrationResponse{State: "running", Cleanup: "pending"}, codes.OK
		},
	})
	out := runControl(t, "wt", "status", verifyTestRunID)
	data := out.Data(t)
	row := data["results"].(map[string]any)[verifyTestSource].(map[string]any)
	require.Equal(t, "passed", row["state"])
	require.Equal(t, "complete", row["cleanup"])
	require.Equal(t, "/canonical", row["directory"])
}

func TestVerifyForgetChecksEntireRunFirst(t *testing.T) {
	run := verifyTestRun(verifyTestSource, "worker-B")
	run.Dispatch[verifyTestSource] = &pb.TargetResult{State: "passed", Cleanup: "complete"}
	localForget := make(chan struct{}, 1)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			switch in.Action {
			case "status":
				return &pb.VerifyIntegrationResponse{State: "passed", Cleanup: "complete"}, codes.OK
			case "record":
				return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
			case "forget":
				localForget <- struct{}{}
				return &pb.VerifyIntegrationResponse{}, codes.OK
			default:
				return nil, codes.Unimplemented
			}
		},
	}, "worker-B")
	out := runControl(t, "wt", "forget", verifyTestRunID)
	require.NotEqual(t, cli.ExitOK, out.Code, out.Stderr)
	require.Empty(t, localForget, "a target's record was removed before all targets were confirmed inactive")
}

func TestVerifyCancelPreservesPartialAcknowledgements(t *testing.T) {
	run := verifyTestRun(verifyTestSource, "worker-B")
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			switch in.Action {
			case "cancel":
				return &pb.VerifyIntegrationResponse{State: "running"}, codes.OK
			case "record":
				run.Dispatch[in.Target] = in.Observation
				return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
			default:
				return nil, codes.Unimplemented
			}
		},
	}, "worker-B")
	out := runControl(t, "wt", "cancel", verifyTestRunID)
	require.Equal(t, cli.ExitUnavailable, out.Code, out.Stderr)
	rows := out.Events(t)
	require.Len(t, rows, 1)
	require.Equal(t, "partial", rows[0]["coverage"])
	cancel := rows[0]["cancellation"].(map[string]any)
	require.Equal(t, "requested", cancel[verifyTestSource])
	require.Equal(t, "unconfirmed", cancel["worker-B"])
}

func verifySnapshotInspection(_ context.Context, _ *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code) {
	return &pb.InspectIntegrationResponse{
		Snapshot: &pb.PreviewIntegrationResponse{
			Id: verifyTestSnapshotID, Size: 1024, Candidate: "abcdef0123456789",
			Inputs: &pb.WorktreeInputs{Working: true, IncludeUntracked: []string{"tests/extra.go"}},
		},
		Freshness: "current",
	}, codes.OK
}

func TestVerifyDryRunReportsManifestAndPlatform(t *testing.T) {
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifySnapshotInspection,
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			if in.Action != "preflight" {
				return nil, codes.Unimplemented
			}
			return &pb.VerifyIntegrationResponse{Platform: "linux/arm64"}, codes.OK
		},
	})
	out := runControlIn(t, "", "wt", "verify", "--json", "--snapshot", verifyTestSnapshotID, "--dry-run", "--", "task")
	require.Len(t, out.lines(), 1)
	data := out.Data(t)
	require.Equal(t, "dry_run", data["outcome"])
	require.Equal(t, "working copies", data["input_mode"])
	require.Equal(t, []any{"tests/extra.go"}, data["included_untracked"])
	require.Contains(t, data["manifest_command"], "worktree status --worker id:worker-A "+verifyTestSnapshotID+" --files")
	require.Equal(t, "linux/arm64", data["results"].(map[string]any)[verifyTestSource].(map[string]any)["platform"])
	for _, wide := range []bool{false, true} {
		args := []string{"wt", "verify", "--snapshot", verifyTestSnapshotID, "--dry-run"}
		displayID := cli.ShortID(verifyTestSnapshotID)
		if wide {
			args = append(args, "--wide")
			displayID = verifyTestSnapshotID
		}
		out := runControlText(t, append(args, "--", "task")...)
		require.Contains(t, string(out.ok(t)), "Snapshot "+displayID+" ·")
	}
}

func TestVerifyAcceptanceAndRetryReceipt(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	enteredPrepare := make(chan struct{})
	releasePrepare := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releasePrepare) }) }
	t.Cleanup(release)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifySnapshotInspection,
		verify: func(ctx context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			switch in.Action {
			case "lookup":
				return &pb.VerifyIntegrationResponse{State: "missing"}, codes.OK
			case "preflight":
				return &pb.VerifyIntegrationResponse{Platform: "linux/amd64"}, codes.OK
			case "reserve":
				run := proto.CloneOf(in.Run)
				run.Id = verifyTestRunID
				return &pb.VerifyIntegrationResponse{Run: run, State: "reserved"}, codes.OK
			case "prepare":
				close(enteredPrepare)
				select {
				case <-releasePrepare:
				case <-ctx.Done():
				}
				return nil, codes.Unavailable
			case "cancel":
				return nil, codes.Unavailable
			default:
				return nil, codes.Unimplemented
			}
		},
	})
	run := runControlLive(t, "wt", "verify", "--json", "--snapshot", verifyTestSnapshotID, "--request-id", "recover-me", "--", "task")
	defer release()
	receive(t, ctx, enteredPrepare)
	for _, outcome := range []string{"preflight", "accepted"} {
		var envelope decodedEnvelope
		require.NoError(t, json.Unmarshal([]byte(receive(t, ctx, run.errOut.lines)), &envelope))
		require.Equal(t, outcome, envelope.Data["outcome"])
		if outcome == "accepted" {
			require.Equal(t, verifyTestRunID, envelope.Data["run_id"])
			require.Equal(t, "recover-me", envelope.Data["request_id"])
		}
	}
	require.Empty(t, run.out.lines, "acceptance must leave stdout available for the final result")
	release()
	require.Equal(t, cli.ExitUnavailable, receive(t, ctx, run.code))
	out := cliOutcome{Code: cli.ExitUnavailable, Stdout: receive(t, ctx, run.out.lines)}
	failure := out.Failure(t)
	require.Equal(t, cli.CodeUnavailable, failure.Code)
	require.NotNil(t, failure.Receipt)
	require.Equal(t, "recover-me", failure.Receipt.RequestID)
	require.Equal(t, dispositionInProgress, failure.Receipt.Disposition)
	require.Contains(t, failure.Receipt.QueryCommand, "worktree status --worker id:worker-A "+verifyTestRunID)
	require.Contains(t, failure.Receipt.RetryCommand, "worktree verify --worker id:worker-A --request-id recover-me --snapshot "+verifyTestSnapshotID+" -- task")
	require.Empty(t, run.out.lines)
}

func TestVerifyTransferRefusalAndAmbiguousTarget(t *testing.T) {
	shortID := "worker-"
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifySnapshotInspection,
		verify: func(context.Context, *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			return nil, codes.Internal
		},
	}, "worker-B")
	for _, tc := range []struct {
		selector string
		code     int
		category cli.Code
	}{
		{"id:worker-B", cli.ExitRefused, cli.CodeConflict},
		{"id:" + shortID, cli.ExitNotFound, cli.CodeAmbiguousTarget},
		{"id:absent", cli.ExitNotFound, cli.CodeNotFound},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			out := runControlIn(t, "", "wt", "verify", "--json", "--snapshot", verifyTestSnapshotID, "--on", tc.selector, "--", "task")
			require.Equal(t, tc.code, out.Code, out.Stderr)
			require.Equal(t, tc.category, out.Failure(t).Code)
		})
	}
}

func TestVerifyFollowVerdictPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		targets   []string
		state     string
		freshness string
		outcome   string
		coverage  string
		code      int
	}{
		{"stale", []string{verifyTestSource}, "passed", "stale", "stale", "complete", cli.ExitRefused},
		{"unknown", []string{verifyTestSource}, "passed", "unknown", "unverifiable", "complete", cli.ExitRefused},
		{"partial", []string{verifyTestSource, "worker-B"}, "failed", "current", "unknown", "partial", cli.ExitUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := verifyTestRun(tc.targets...)
			run.RequireCurrent = true
			startVerifyTestIPC(t, verifyTestRPC{
				inspect: verifyRunInspection(run, tc.freshness),
				verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
					switch in.Action {
					case "status":
						return &pb.VerifyIntegrationResponse{State: tc.state, ExitCode: proto.Int32(7), Eof: true}, codes.OK
					case "record":
						run.Dispatch[in.Target] = in.Observation
						return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
					default:
						return nil, codes.Unimplemented
					}
				},
			}, tc.targets[1:]...)
			out := runControl(t, "wt", "status", verifyTestRunID, "--follow")
			require.Equal(t, tc.code, out.Code, out.Stderr)
			require.Len(t, out.lines(), 1)
			data := out.envelope(t).Data
			require.Equal(t, tc.outcome, data["outcome"])
			require.Equal(t, tc.coverage, data["coverage"])
			require.Equal(t, tc.freshness, data["freshness"])
			if tc.coverage == "partial" {
				results := data["results"].(map[string]any)
				require.Equal(t, float64(7), results[verifyTestSource].(map[string]any)["exit_code"])
				require.Equal(t, "unknown", results["worker-B"].(map[string]any)["state"])
			}
		})
	}
}

func TestVerifyFollowPrintsProgressAndRecoveryOnInterrupt(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifyRunInspection(run, "current"),
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			switch in.Action {
			case "status":
				return &pb.VerifyIntegrationResponse{State: "running", Directory: "/checkout"}, codes.OK
			case "record":
				run.Dispatch[in.Target] = in.Observation
				return &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}, codes.OK
			default:
				return nil, codes.Unimplemented
			}
		},
	})
	ctx := testutil.DeadlineContext(t)
	interruptCtx, interrupt := context.WithCancelCause(ctx)
	defer interrupt(nil)
	stderr := newLineSink()
	done := make(chan int, 1)
	go func() {
		done <- cli.Execute(interruptCtx, leapmuxRoot(NewCommand()), []string{"wt", "status", verifyTestRunID, "--follow"}, strings.NewReader(""), io.Discard, stderr)
	}()
	require.Contains(t, receive(t, ctx, stderr.lines), "worker-A  running")
	interrupt(cli.ErrInterrupted)
	require.Equal(t, cli.ExitInterrupted, receive(t, ctx, done))
	require.Contains(t, receive(t, ctx, stderr.lines), "worktree status --worker id:worker-A "+verifyTestRunID+" --follow")
	require.Contains(t, receive(t, ctx, stderr.lines), "worktree cancel --worker id:worker-A "+verifyTestRunID)
}

func TestVerifySnapshotTextExplainsConflictAndWorkingEdits(t *testing.T) {
	t.Parallel()
	report := snapshotReport{Worker: verifyTestSource, PreviewIntegrationResponse: &pb.PreviewIntegrationResponse{
		Inputs:    &pb.WorktreeInputs{Dir: "/tmp/work tree", Base: "main", Selectors: []string{"branch:feature", "branch:tests"}, Working: true},
		Checkouts: []*pb.CheckoutChanges{{Path: "/tmp/work tree", Staged: []string{"test.go"}, Unstaged: []string{"test.go"}}},
		Steps:     []*pb.MergeCheck{{State: "conflict", Paths: []string{"test.go"}}},
	}}
	var out strings.Builder
	require.NoError(t, report.RenderText(&out))
	require.Contains(t, out.String(), "working copies")
	require.Contains(t, out.String(), "Unstaged edits supersede staged content in test.go")
	require.Contains(t, out.String(), "No candidate created. No checkouts changed.")
	require.Contains(t, out.String(), "worktree overlap --worker id:worker-A --base main --dir '/tmp/work tree' --check-merge -- branch:feature branch:tests")
	out.Reset()
	report.Inputs.Working, report.Inputs.Committed = false, true
	require.NoError(t, report.RenderText(&out))
	require.NotContains(t, out.String(), "worktree overlap")
}

func TestVerifyReplayDirectCaptureUsesResolvedInputs(t *testing.T) {
	dir := t.TempDir()
	run := verifyTestRun(verifyTestSource)
	startVerifyTestIPC(t, verifyTestRPC{
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			got := in.GetRun()
			want := &pb.WorktreeInputs{Dir: dir, Base: "main", Selectors: []string{"self", "branch:tests"}, Working: true, IncludeUntracked: []string{"tests/extra.go"}}
			if in.Action != "lookup" || got.GetSnapshotSelector() != "" || !proto.Equal(want, got.GetCaptureInputs()) {
				return nil, codes.InvalidArgument
			}
			return &pb.VerifyIntegrationResponse{State: "existing", Run: run}, codes.OK
		},
	})
	out := runControlText(t, "wt", "verify", "-q", "--detach", "--request-id", "retry", "--dir", dir, "--base", "main", "--working", "--include-untracked", "tests/extra.go", "self", "branch:tests", "--", "task")
	require.Equal(t, verifyTestRunID+"\n", string(out.ok(t)))
	require.Empty(t, out.Stderr)
}

func TestVerifyNDJSONDryRunRetainsReport(t *testing.T) {
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: verifySnapshotInspection,
		verify: func(context.Context, *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			return &pb.VerifyIntegrationResponse{Platform: "linux/arm64"}, codes.OK
		},
	})
	out := runControlText(t, "wt", "verify", "--format", "ndjson", "--snapshot", verifyTestSnapshotID, "--dry-run", "--", "task")
	var data map[string]any
	require.NoError(t, json.Unmarshal(out.ok(t), &data))
	require.Equal(t, "dry_run", data["outcome"])
	require.Equal(t, []any{verifyTestSource}, data["targets"])
}

func TestVerifyForgetAcceptsAlreadyRemovedTarget(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	run.Dispatch[verifyTestSource] = &pb.TargetResult{State: "passed", Cleanup: "complete"}
	calls := make(chan string, 5)
	startVerifyTestIPC(t, verifyTestRPC{
		inspect: func(_ context.Context, in *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, codes.Code) {
			calls <- "inspect"
			if in.Forget {
				calls <- "forget source"
				return &pb.InspectIntegrationResponse{}, codes.OK
			}
			return &pb.InspectIntegrationResponse{Run: run, Freshness: "current"}, codes.OK
		},
		verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
			calls <- in.Action
			return nil, codes.NotFound
		},
	})
	out := runControl(t, "wt", "forget", verifyTestRunID)
	require.Equal(t, verifyTestRunID, out.Data(t)["forgotten"])
	require.Len(t, calls, 5)
	require.Equal(t, "inspect", <-calls)
	require.Equal(t, "status", <-calls)
	require.Equal(t, "forget", <-calls)
	require.Equal(t, "inspect", <-calls)
	require.Equal(t, "forget source", <-calls)
}

func TestVerifyForgetUnconfirmed(t *testing.T) {
	run := verifyTestRun(verifyTestSource)
	run.Dispatch[verifyTestSource] = &pb.TargetResult{State: "failed", Cleanup: "unconfirmed"}
	startVerifyTestIPC(t, verifyTestRPC{inspect: verifyRunInspection(run, "current"), verify: func(_ context.Context, in *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, codes.Code) {
		return &pb.VerifyIntegrationResponse{State: "failed", Cleanup: "unconfirmed", Run: run}, codes.OK
	}})
	out := runControl(t, "wt", "forget", run.Id)
	require.Equal(t, cli.ExitRefused, out.Code)
}
