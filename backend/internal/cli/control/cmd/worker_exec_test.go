package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/internal/worker/development"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

type execResultFixture struct {
	result  *pb.ExecuteProcessResponse
	readErr codes.Code
}

func (f execResultFixture) DispatchWith(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	var input pb.ExecuteProcessRequest
	if err := proto.Unmarshal(req.Payload, &input); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	output := f.result
	switch {
	case input.Start != nil:
		output = &pb.ExecuteProcessResponse{Id: "session", ChunkLimit: 8192}
	case input.Cancel:
		output = &pb.ExecuteProcessResponse{}
	case f.readErr != codes.OK:
		_ = w.SendError(int32(f.readErr), "Lost contact with the Worker.")
		return
	}
	data, err := proto.Marshal(output)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(data))
}

func TestWorkerExecExplicitTarget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"self", "--", "uname"}, true},
		{[]string{"--ssh", "build", "--", "uname"}, true},
		{[]string{"--ssh", "build", "--"}, false},
		{[]string{"--ssh", "", "--", "uname"}, false},
		{[]string{"--", "uname"}, false},
		{[]string{"--", "uname", "-m"}, false},
		{[]string{"self", "other", "--", "uname"}, false},
		{[]string{"", "--", "uname"}, false},
	} {
		cmd, _, err := NewCommand().Find([]string{"worker", "exec"})
		require.NoError(t, err)
		require.NoError(t, cmd.ParseFlags(tc.args))
		err = cmd.ValidateArgs(cmd.Flags().Args())
		if tc.valid {
			require.NoError(t, err, "%q", tc.args)
		} else {
			require.Error(t, err, "%q", tc.args)
		}
	}
}

func TestWorkerExecStructuredResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture execResultFixture
		code    int
		origin  string
		outcome string
	}{
		{"child", execResultFixture{result: &pb.ExecuteProcessResponse{ExitCode: proto.Int32(7)}}, cli.ExitFailure, "child", "exited"},
		{"timeout", execResultFixture{result: &pb.ExecuteProcessResponse{TimedOut: true, Failure: "process cleanup unconfirmed"}}, cli.ExitWaitEnded, "leapmux", "timed_out"},
		{"worker failure", execResultFixture{result: &pb.ExecuteProcessResponse{Failure: "process output did not drain"}}, cli.ExitFailure, "leapmux", "failed"},
		{"transport failure", execResultFixture{readErr: codes.Unavailable}, cli.ExitUnavailable, "leapmux", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, tc.fixture)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")
			for _, flags := range [][]string{{"--json"}, {"--format", "ndjson"}} {
				args := append([]string{"worker", "exec", "self"}, flags...)
				args = append(args, "--", os.Args[0])
				result := runControlText(t, args...)
				require.Equal(t, tc.code, result.Code, result.Stderr)
				lines := result.lines()
				require.Len(t, lines, 2, result.Stdout)
				var started, final map[string]any
				if flags[0] == "--json" {
					events := result.Events(t)
					require.Len(t, events, 2, result.Stdout)
					started, final = events[0], events[1]
				} else {
					require.NoError(t, json.Unmarshal([]byte(lines[0]), &started))
					require.NoError(t, json.Unmarshal([]byte(lines[1]), &final))
				}
				require.Equal(t, "started", started["kind"])
				require.Equal(t, "result", final["kind"])
				require.Equal(t, tc.origin, final["origin"])
				require.Equal(t, tc.outcome, final["outcome"])
				switch tc.name {
				case "child":
					require.EqualValues(t, 7, final["exit_code"])
				case "timeout", "worker failure":
					require.Contains(t, final["message"], tc.fixture.result.Failure)
				case "transport failure":
					require.Equal(t, "unavailable", final["code"])
					require.Equal(t, "outcome_unknown", final["disposition"])
				}
			}
		})
	}
}

func TestWorkerExecUnavailableReceipt(t *testing.T) {
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, execResultFixture{readErr: codes.Unavailable})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	receipt := filepath.Join(t.TempDir(), "exec.json")
	result := runControlText(t, "worker", "exec", "self", "--status-file", receipt, "--", os.Args[0])
	require.Equal(t, 7, result.Code, result.Stderr)
	require.Empty(t, result.Stdout)
	require.Empty(t, result.Stderr)
	data, err := os.ReadFile(receipt)
	require.NoError(t, err)
	require.JSONEq(t, `{"error":{"origin":"leapmux","code":"unavailable","disposition":"outcome_unknown","message":"Lost contact with the Worker."}}`, string(data))
}

func TestWorkerExecChildFixture(t *testing.T) {
	for i, arg := range os.Args {
		if arg != "--" || len(os.Args) <= i+1 {
			continue
		}
		switch os.Args[i+1] {
		case "child-7":
			_, _ = os.Stdout.WriteString(os.Args[i+2])
			_, _ = os.Stderr.WriteString("err")
			os.Exit(7)
		case "mark":
			if err := os.WriteFile(os.Args[i+2], nil, 0600); err != nil {
				os.Exit(10)
			}
			os.Exit(0)
		case "copy":
			if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
				os.Exit(11)
			}
			os.Exit(7)
		case "close-stdin":
			_ = os.Stdin.Close()
			_, _ = os.Stdout.Write([]byte{255, 0, 'a'})
			_, _ = os.Stderr.Write([]byte{0, 255, 'b'})
			os.Exit(7)
		}
	}
}

func TestWorkerExecDrainsWhenInputCloses(t *testing.T) {
	manager := development.New(t.TempDir(), t.TempDir(), quartz.NewReal())
	defer manager.Close()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, developmentIPC{manager})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	result := runControlIn(t, strings.Repeat("x", 1<<20), "worker", "exec", "self", "--stdin", "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "close-stdin")
	require.Equal(t, 7, result.Code, result.Stderr)
	require.Equal(t, []byte{255, 0, 'a'}, []byte(result.Stdout))
	require.Equal(t, []byte{0, 255, 'b'}, []byte(result.Stderr))
}

type execInputTransportFailure struct {
	execResultFixture
}

func (f execInputTransportFailure) DispatchWith(ctx context.Context, caller channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	var input pb.ExecuteProcessRequest
	if err := proto.Unmarshal(req.Payload, &input); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	switch {
	case input.Start != nil || input.Cancel:
		f.execResultFixture.DispatchWith(ctx, caller, req, w)
	case len(input.Input) > 0 || input.Eof:
		_ = w.SendError(int32(codes.Unavailable), "Lost contact while sending stdin.")
	default:
		<-ctx.Done()
	}
}

func TestWorkerExecPreservesInputTransportFailure(t *testing.T) {
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, execInputTransportFailure{})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	result := runControlIn(t, "input", "worker", "exec", "self", "--json", "--stdin", "--", os.Args[0])
	require.Equal(t, cli.ExitUnavailable, result.Code, result.Stderr)
	events := result.Events(t)
	require.Len(t, events, 2)
	require.Equal(t, "result", events[1]["kind"])
	require.Equal(t, "unknown", events[1]["outcome"])
	require.Equal(t, "Lost contact while sending stdin.", events[1]["message"])
}

// execTestDelegation supplies the bearer that the Hub fixture accepts for a relay.
type execTestDelegation struct{}

func (execTestDelegation) GetBearer(context.Context, userid.UserID) (string, error) {
	return "delegation-test", nil
}

func (execTestDelegation) DropBearer(context.Context, userid.UserID, string) error {
	return nil
}

func TestWorkerExecChannelCloseReceipt(t *testing.T) {
	for _, transport := range []string{"direct", "sibling relay"} {
		t.Run(transport, func(t *testing.T) {
			var h *hubChannelHarness
			dispatch := funcDispatcher(func(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
				var input pb.ExecuteProcessRequest
				if err := proto.Unmarshal(req.Payload, &input); err != nil {
					_ = w.SendError(int32(codes.InvalidArgument), err.Error())
					return
				}
				if input.Start != nil {
					writeProtoResponse(w, &pb.ExecuteProcessResponse{Id: "session", ChunkLimit: 8192})
					return
				}
				if !input.Cancel {
					if err := h.notifyLatestChannelClosed(); err != nil {
						t.Error(err)
					}
				}
			})
			hub := &recordingHub{workers: workerRows("worker-A", "worker-B")}
			h = startHubChannelHarness(t, hub, dispatch)
			receipt := filepath.Join(t.TempDir(), "exec.json")
			args := []string{"worker", "exec", "worker-B", "--status-file", receipt}
			code := cli.CodeUnavailable
			if transport == "sibling relay" {
				h.relayFromWorkerA.Store(true)
				endpoint, err := hubtransport.New(h.url)
				require.NoError(t, err)
				defer endpoint.CloseIdleConnections()
				relay := crossworker.New(t.Context(), endpoint, nil, execTestDelegation{})
				defer relay.Close()
				startSpawnIPC(t, hub, dispatch, func(router *controlipc.Router) {
					router.UserID = userid.MustNew(hubChannelUser)
					router.CrossWorker = relay
				})
			} else {
				args = append(args, "--hub", h.url)
			}
			result := runControlText(t, append(args, "--", "program")...)
			data, err := os.ReadFile(receipt)
			require.NoError(t, err)
			require.Equal(t, cli.ExitUnavailable, result.Code, "%s\n%s", result.Stderr, data)
			require.Empty(t, result.Stderr)
			var saved struct{ Error workerExecResult }
			require.NoError(t, json.Unmarshal(data, &saved))
			require.Equal(t, code, saved.Error.Code)
			require.Equal(t, "outcome_unknown", saved.Error.Disposition)
		})
	}
}

func TestWorkerExecStatusDestinationPreflight(t *testing.T) {
	manager := development.New(t.TempDir(), t.TempDir(), quartz.NewReal())
	defer manager.Close()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, developmentIPC{manager})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	root := t.TempDir()
	marker := filepath.Join(root, "marker")
	receipt := filepath.Join(root, "missing", "exec.json")
	result := runControlText(t, "worker", "exec", "self", "--status-file", receipt, "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "mark", marker)
	require.NotEqual(t, cli.ExitOK, result.Code)
	require.NoFileExists(t, marker)
	require.NoFileExists(t, receipt)
}

type deliveredProcessResponse struct {
	channel.ResponseWriter
	release <-chan struct{}
}

func (w deliveredProcessResponse) SendResponse(res *pb.InnerRpcResponse) error {
	err := w.ResponseWriter.SendResponse(res)
	<-w.release
	return err
}

func TestWorkerExecStatusSeparatesConnectionNotices(t *testing.T) {
	for _, transport := range []string{"discovered Hub", "tab socket"} {
		t.Run(transport, func(t *testing.T) {
			manager := development.New(t.TempDir(), t.TempDir(), quartz.NewReal())
			defer manager.Close()
			dispatch := developmentIPC{manager}
			hub := &recordingHub{workers: workerRows("worker-A")}
			notice := "ignoring LEAPMUX_HUB"
			switch transport {
			case "discovered Hub":
				if runtime.GOOS == "windows" {
					t.Skip("uses Unix domain socket discovery")
				}
				notice = "using discovered local Hub"
				// The client can receive a reply before the Worker's send returns.
				// Keep the sends open until the client has read the exit status.
				release := make(chan struct{})
				defer close(release)
				delayed := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
					dispatch.DispatchWith(ctx, c, req, deliveredProcessResponse{w, release})
				})
				startHubChannelHarnessWithMode(t, hub, delayed, true, func(handler http.Handler) string {
					root := controltest.IsolateLocalDataRoot(t)
					path := locallisten.DefaultHubSocketPath(filepath.Join(root, "solo", "hub"))
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
					url := "unix:" + path
					ln, err := locallisten.Listen(url)
					require.NoError(t, err)
					srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
					t.Cleanup(func() { _ = srv.Close() })
					go func() { _ = srv.Serve(ln) }()
					require.NoError(t, locallisten.WaitReady(t.Context(), url))
					return url
				})
			case "tab socket":
				startSpawnIPC(t, hub, dispatch)
				t.Setenv(controlenv.WorkerIDVariable, "worker-A")
				t.Setenv("LEAPMUX_HUB", "https://ignored.example.test")
			}
			status := filepath.Join(t.TempDir(), "exec.json")
			out := runControlText(t, "worker", "exec", "worker-A", "--status-file", status, "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "close-stdin")
			data, err := os.ReadFile(status)
			require.NoError(t, err, out.Stderr)
			require.Equal(t, 7, out.Code, "%s\n%s", out.Stderr, data)
			require.Equal(t, []byte{255, 0, 'a'}, []byte(out.Stdout))
			require.Equal(t, []byte{0, 255, 'b'}, []byte(out.Stderr))
			require.Contains(t, string(data), notice)
		})
	}
}

func TestWorkerExecTimeoutReceipt(t *testing.T) {
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, execResultFixture{result: &pb.ExecuteProcessResponse{TimedOut: true}})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	receipt := filepath.Join(t.TempDir(), "status")
	result := runControlText(t, "wk", "exec", "self", "--status-file", receipt, "--", "program")
	require.Equal(t, cli.ExitWaitEnded, result.Code)
	data, err := os.ReadFile(receipt)
	require.NoError(t, err)
	var saved struct{ Error workerExecResult }
	require.NoError(t, json.Unmarshal(data, &saved))
	require.Equal(t, "timed_out", saved.Error.Outcome)
	require.Empty(t, saved.Error.Disposition)
}

type unusualInput struct{ empty bool }

func (r *unusualInput) Read(p []byte) (int, error) {
	if !r.empty {
		r.empty = true
		return 0, nil
	}
	return copy(p, "last"), io.ErrUnexpectedEOF
}

func TestWorkerExecInputContract(t *testing.T) {
	var reads atomic.Int32
	written := make(chan string, 1)
	disp := funcDispatcher(func(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var in pb.ExecuteProcessRequest
		if err := proto.Unmarshal(req.Payload, &in); err != nil {
			t.Error(err)
			return
		}
		switch {
		case in.Start != nil:
			writeProtoResponse(w, &pb.ExecuteProcessResponse{Id: "process", ChunkLimit: 128})
		case in.Cancel:
			writeProtoResponse(w, &pb.ExecuteProcessResponse{})
		case len(in.Input) > 0:
			written <- string(in.Input)
			writeProtoResponse(w, &pb.ExecuteProcessResponse{})
		default:
			if reads.Add(1) > 1 {
				writeProtoResponse(w, &pb.ExecuteProcessResponse{Failure: "duplicate reader"})
				return
			}
			<-ctx.Done()
		}
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"wk", "exec", "self", "--stdin", "--", "cat"}, &unusualInput{}, io.Discard, io.Discard)
	require.NotZero(t, code)
	require.LessOrEqual(t, reads.Load(), int32(1))
	select {
	case data := <-written:
		require.Equal(t, "last", data)
	default:
		t.Fatal("lost final bytes")
	}
}

func TestWorkerExecStatusCollision(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	disp := funcDispatcher(func(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var in pb.ExecuteProcessRequest
		if err := proto.Unmarshal(req.Payload, &in); err != nil {
			t.Error(err)
			return
		}
		if in.Start != nil && calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		execResultFixture{result: &pb.ExecuteProcessResponse{ExitCode: proto.Int32(17)}}.DispatchWith(ctx, channel.Caller{}, req, w)
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	dest := filepath.Join(t.TempDir(), "status")
	args := []string{"wk", "exec", "self", "--status-file", dest, "--", "program"}
	live := runControlLive(t, args...)
	ctx := testutil.DeadlineContext(t)
	receive(t, ctx, entered)
	second := runControlText(t, args...)
	err := os.WriteFile(dest, []byte("external"), 0600)
	close(release)
	first := receive(t, ctx, live.code)
	require.NoError(t, err)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, cli.ExitRefused, second.Code)
	require.NotZero(t, first)
	require.Contains(t, receive(t, ctx, live.errOut.lines), "17")
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "external", string(data))
}

type stalledInput struct {
	File    *os.File
	entered chan struct{}
}

func (s *stalledInput) Read(b []byte) (int, error) { close(s.entered); return s.File.Read(b) }
func TestFileTransferInputCancel(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	defer func() { _ = w.Close() }()
	stalled := &stalledInput{File: r, entered: make(chan struct{})}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, execResultFixture{})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	finished := make(chan int, 1)
	go func() {
		finished <- cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"file", "put", "--worker", "self", "-", "/dest"}, stalled, io.Discard, io.Discard)
	}()
	receive(t, testutil.DeadlineContext(t), stalled.entered)
	cancel(cli.ErrInterrupted)
	select {
	case code := <-finished:
		require.Equal(t, cli.ExitInterrupted, code)
	case <-time.After(2 * time.Second):
		_ = w.Close()
		<-finished
		t.Fatal("stdin read did not stop")
	}
}
func (s *stalledInput) SetReadDeadline(d time.Time) error { return s.File.SetReadDeadline(d) }

func TestWorkerExecJoinsInput(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close(); _ = w.Close() }()
	if err := r.SetReadDeadline(time.Time{}); err != nil {
		t.Skipf("this pipe does not support read cancellation: %v", err)
	}
	input := &stalledInput{File: r, entered: make(chan struct{})}
	dispatcher := funcDispatcher(func(ctx context.Context, caller channel.Caller, req *pb.InnerRpcRequest, writer channel.ResponseWriter) {
		var frame pb.ExecuteProcessRequest
		if err := proto.Unmarshal(req.Payload, &frame); err != nil {
			t.Error(err)
			return
		}
		if frame.Start == nil {
			select {
			case <-input.entered:
			case <-ctx.Done():
				return
			}
		}
		execResultFixture{result: &pb.ExecuteProcessResponse{ExitCode: proto.Int32(0)}}.DispatchWith(ctx, caller, req, writer)
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatcher)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	ctx := testutil.DeadlineContext(t)
	done := make(chan int, 1)
	go func() {
		done <- cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"wk", "exec", "self", "--stdin", "--", "program"}, input, io.Discard, io.Discard)
	}()
	require.Equal(t, cli.ExitOK, receive(t, ctx, done))
	_, err = w.WriteString("z")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	require.Equal(t, "z", string(data), "a completed exec must not consume another command's input")
}
