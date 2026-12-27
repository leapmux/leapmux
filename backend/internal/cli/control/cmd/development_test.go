package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/development"
)

type developmentIPC struct{ manager *development.Manager }

func (d developmentIPC) DispatchWith(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	if req.Method != rpc.WorkerDevelopmentServiceExecuteProcessProcedure {
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method")
		return
	}
	var r pb.ExecuteProcessRequest
	if err := proto.Unmarshal(req.Payload, &r); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	if err := d.manager.ExecuteProcess(ctx, c, &r, 16384, w); err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			_ = w.SendError(int32(codes.NotFound), err.Error())
		case errors.Is(err, development.ErrRefused):
			_ = w.SendError(int32(codes.FailedPrecondition), err.Error())
		default:
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		}
	}
}

func TestDevelopmentCLI(t *testing.T) {
	for _, args := range [][]string{
		{"worker", "exec", "self", "git"},
		{"worker", "exec", "--shell", "--", "a", "b"},
		{"worker", "exec", "a", "b", "--", "git"},
		{"file", "put", "a", "b"},
		{"wt", "preview", "branch:a"}, {"wt", "preview", "branch:a", "--base", "main", "--committed", "--working"},
		{"wt", "verify", "--snapshot", "s_abcdef", "--base", "main", "--", "git"},
		{"wt", "verify", "--base", "main", "branch:a", "--on", "remote", "--", "git"},
	} {
		result := runControlText(t, args...)
		require.Equal(t, cli.ExitUsage, result.Code, "%v %s", args, result.Stderr)
	}
	m := development.New(t.TempDir(), t.TempDir(), quartz.NewReal())
	defer m.Close()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, developmentIPC{m})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	receipt := filepath.Join(t.TempDir(), "status")
	out := runControlText(t, "wk", "exec", "self", "--status-file", receipt, "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "child-7", "--json")
	require.Equal(t, 7, out.Code, out.Stderr)
	require.Equal(t, "--json", out.Stdout)
	require.Equal(t, "err", out.Stderr)
	saved, err := os.ReadFile(receipt)
	require.NoError(t, err)
	require.Contains(t, string(saved), `"origin":"child"`)
	require.Contains(t, string(saved), "observed descendants")
	out = runControlText(t, "wk", "exec", "self", "--status-file", receipt, "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "mark", receipt+".marker")
	require.Equal(t, cli.ExitRefused, out.Code)
	require.NoFileExists(t, receipt+".marker")
	after, err := os.ReadFile(receipt)
	require.NoError(t, err)
	require.Equal(t, saved, after)
	out = runControlIn(t, "input", "wk", "exec", "self", "--json", "--stdin", "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "copy")
	require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
	events := out.Events(t)
	require.Len(t, events, 3, out.Stdout)
	require.Equal(t, "aW5wdXQ=", events[1]["bytes"])
	require.EqualValues(t, 7, events[2]["exit_code"])
	require.Contains(t, events[2]["message"], "observed descendants")
}

func TestDevelopmentCLIOverlap(t *testing.T) {
	t.Parallel()
	r := &pb.CompareWorktreesResponse{Checkouts: []*pb.CheckoutChanges{{Branch: "a", Staged: []string{"f"}, Unstaged: []string{"f"}}, {Branch: "b", Committed: []string{"g"}}}}
	require.Empty(t, overlapOf("w", r, false).Paths)
	require.Equal(t, 1, overlapOf("w", r, true).exit("overlap"))
	r.Checkouts[1].Committed = []string{"f"}
	require.Len(t, overlapOf("w", r, false).Paths["f"], 2)
	r.Checkouts[1].Error = "missing"
	require.Equal(t, 7, overlapOf("w", r, true).exit("overlap"))
}

type creditRecordingCtrl struct {
	mu      sync.Mutex
	credits []uint32
	gotCh   chan uint32
}

func (c *creditRecordingCtrl) OnClientFrame(payload []byte) {
	var in pb.ExecuteProcessInput
	if proto.Unmarshal(payload, &in) == nil && in.GetOutputCredit() > 0 {
		credit := in.GetOutputCredit()
		c.mu.Lock()
		c.credits = append(c.credits, credit)
		c.mu.Unlock()
		select {
		case c.gotCh <- credit:
		default:
		}
	}
}

func (*creditRecordingCtrl) OnCancel() {}

func TestDevelopmentCLIExecCreditReplenishment(t *testing.T) {
	ctrl := &creditRecordingCtrl{gotCh: make(chan uint32, 8)}
	disp := funcDispatcher(func(ctx context.Context, _ channel.Caller, _ *pb.InnerRpcRequest, w channel.ResponseWriter) {
		release, _ := w.BindStream(ctrl)
		if release != nil {
			defer release()
		}
		if err := sendExecEvent(w, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Started{
				Started: &pb.ProcessStarted{
					Id:                  "session",
					ChunkLimit:          8192,
					InitialOutputCredit: channelwire.ExecInitialOutputCredit,
				},
			},
		}, false); err != nil {
			return
		}
		for range channelwire.ExecOutputCreditBatch + 2 {
			if err := sendExecEvent(w, &pb.ExecuteProcessEvent{
				Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("x")},
			}, false); err != nil {
				return
			}
		}
		// Wait until the client sends its OutputCredit replenishment before finishing.
		select {
		case <-ctrl.gotCh:
		case <-ctx.Done():
			return
		}
		_ = sendExecEvent(w, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}},
		}, true)
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControlText(t, "worker", "exec", "self", "--", "program")
	require.Equal(t, 0, out.Code, out.Stderr)
	require.Equal(t, strings.Repeat("x", channelwire.ExecOutputCreditBatch+2), out.Stdout)
	ctrl.mu.Lock()
	require.NotEmpty(t, ctrl.credits)
	require.EqualValues(t, channelwire.ExecOutputCreditBatch, ctrl.credits[0])
	ctrl.mu.Unlock()
}

func TestDevelopmentCLIExecMalformedEvents(t *testing.T) {
	disp := funcDispatcher(func(_ context.Context, _ channel.Caller, _ *pb.InnerRpcRequest, w channel.ResponseWriter) {
		release, _ := w.BindStream(noopStreamCtrl{})
		if release != nil {
			defer release()
		}
		if err := sendExecEvent(w, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Started{
				Started: &pb.ProcessStarted{
					Id:                  "session",
					ChunkLimit:          8192,
					InitialOutputCredit: channelwire.ExecInitialOutputCredit,
				},
			},
		}, false); err != nil {
			return
		}
		if err := sendExecEvent(w, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("once")},
		}, false); err != nil {
			return
		}
		_ = w.SendStream(context.Background(), &pb.InnerStreamMessage{Payload: []byte{0xff, 0xff}})
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControlText(t, "worker", "exec", "self", "--", "program")
	require.Equal(t, cli.ExitFailure, out.Code)
	require.Contains(t, out.Stderr, "malformed process event")
	require.Equal(t, "once", out.Stdout)
}

type overlapSequence struct {
	replies []*pb.CompareWorktreesResponse
}

func (d *overlapSequence) DispatchWith(_ context.Context, _ channel.Caller, _ *pb.InnerRpcRequest, w channel.ResponseWriter) {
	if len(d.replies) == 0 {
		_ = w.SendError(int32(codes.InvalidArgument), "sequence exhausted")
		return
	}
	next := d.replies[0]
	d.replies = d.replies[1:]
	writeProtoResponse(w, next)
}

func TestDevelopmentCLIFollowOnlyMeaningfulChanges(t *testing.T) {
	first := &pb.CompareWorktreesResponse{Revision: "one", Base: "main", ObservedBase: "main", Checkouts: []*pb.CheckoutChanges{{Branch: "a", Tree: "1", Staged: []string{"shared"}}, {Branch: "b", Staged: []string{"shared"}}}}
	repeated := proto.CloneOf(first)
	repeated.Revision = "two"
	repeated.Checkouts[0].Tree = "2"
	conflict := proto.CloneOf(repeated)
	conflict.Revision = "three"
	conflict.Merges = []*pb.MergeCheck{{State: "conflict", Paths: []string{"shared"}}}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, &overlapSequence{[]*pb.CompareWorktreesResponse{first, repeated, conflict}})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControl(t, "wt", "overlap", "--dir", t.TempDir(), "--follow", "--fail-on", "conflict")
	require.Equal(t, cli.ExitFailure, out.Code, out.Stderr)
	require.Len(t, out.Events(t), 2, out.Stdout)
}

func TestDevelopmentCommandDiscovery(t *testing.T) {
	t.Parallel()
	root := NewCommand()
	for _, pair := range [][]string{{"worker", "exec"}, {"worktree", "verify"}, {"worktree", "status"}, {"worktree", "preview"}} {
		leaf, _, err := root.Find(pair)
		require.NoError(t, err)
		infos := cli.DescribeFiltered(root, cli.DescribeOptions{Prefix: strings.Join(pair, " ")}).Commands
		require.Len(t, infos, 1)
		if pair[0] == "worktree" {
			require.NotEmpty(t, cli.NextOf(leaf))
			b, err := json.Marshal(infos[0])
			require.NoError(t, err)
			require.Contains(t, string(b), `"next":`)
		}
		if pair[1] == "verify" || pair[1] == "exec" {
			require.Contains(t, infos[0].Usage, "[flags] -- <program>")
			for _, arg := range infos[0].Args {
				require.NotEqual(t, "flags", arg.Name)
			}
		}
	}
}

func TestDevelopmentOperatorHelp(t *testing.T) {
	for _, tc := range []struct {
		group, verb string
		terms       []string
	}{
		{"worker", "exec", []string{"observed descendants", "--shell"}},
		{"worktree", "verify", []string{"15 minutes", "64 KiB", "same request ID"}},
		{"worktree", "status", []string{"observed descendants", "unconfirmed"}},
		{"file", "put", []string{"2 GiB", "100,000"}},
		{"file", "get", []string{"2 GiB", "100,000"}},
	} {
		t.Run(tc.group+" "+tc.verb, func(t *testing.T) {
			out := runControlText(t, tc.group, tc.verb, "--help")
			require.Zero(t, out.Code, out.Stderr)
			for _, term := range tc.terms {
				require.Contains(t, out.Stdout, term)
			}
			if tc.group == "worker" && tc.verb == "exec" {
				require.NotContains(t, out.Stdout, "60 seconds")
			}
		})
	}
}
