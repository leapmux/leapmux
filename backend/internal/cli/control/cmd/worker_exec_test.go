package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/internal/worker/development"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/tunnel"
)

func sendExecEvent(w channel.ResponseWriter, ev *pb.ExecuteProcessEvent, end bool) error {
	payload, err := proto.Marshal(ev)
	if err != nil {
		return err
	}
	return w.SendStream(&pb.InnerStreamMessage{Payload: payload, End: end})
}

type noopStreamCtrl struct{}

func (noopStreamCtrl) OnClientFrame([]byte) {}
func (noopStreamCtrl) OnCancel()            {}

type execResultFixture struct {
	result  *pb.ProcessExited
	readErr codes.Code
}

func (f execResultFixture) DispatchWith(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	var input pb.ExecuteProcessRequest
	if err := proto.Unmarshal(req.Payload, &input); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	release, _ := w.BindStream(noopStreamCtrl{})
	if release != nil {
		defer release()
	}
	var initialInput uint32
	if input.GetSpec().GetStdin() {
		initialInput = channelwire.ExecInitialInputCredit
	}
	if err := sendExecEvent(w, &pb.ExecuteProcessEvent{
		Event: &pb.ExecuteProcessEvent_Started{
			Started: &pb.ProcessStarted{
				Id:                  "session",
				ChunkLimit:          8192,
				InitialOutputCredit: channelwire.ExecInitialOutputCredit,
				InitialInputCredit:  initialInput,
			},
		},
	}, false); err != nil {
		return
	}
	if f.readErr != codes.OK {
		_ = w.SendError(int32(f.readErr), "Lost contact with the Worker.")
		return
	}
	res := f.result
	if res == nil {
		res = &pb.ProcessExited{ExitCode: proto.Int32(0)}
	}
	_ = sendExecEvent(w, &pb.ExecuteProcessEvent{
		Event: &pb.ExecuteProcessEvent_Exited{Exited: res},
	}, true)
}

func TestWorkerExecTargetsAndShellArgs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args    []string
		valid   bool
		wantMsg string
	}{
		{[]string{"--", "uname"}, true, ""},
		{[]string{"self", "--", "uname"}, true, ""},
		{[]string{"--ssh", "build", "--", "uname"}, true, ""},
		{[]string{"--shell", "--", "echo hi"}, true, ""},
		{[]string{"--shell=sh", "--", "echo hi"}, true, ""},
		{[]string{"--ssh", "build", "--", " "}, true, ""},
		{[]string{"--", ""}, false, "put -- before the program"},
		{[]string{"", "--", "uname"}, false, "the worker is empty"},
		{[]string{"--ssh", "", "--", "uname"}, false, "--ssh is empty"},
		{[]string{"--shell=", "--", "echo"}, false, "--shell is empty"},
		{[]string{"--shell", "--", "echo", "hi"}, false, "pass one shell command string"},
		{[]string{"a", "b", "--", "uname"}, false, "at most one Worker"},
		{[]string{"--ssh", "build", "--"}, false, "put -- before the program"},
	} {
		cmd, _, err := NewCommand().Find([]string{"worker", "exec"})
		require.NoError(t, err)
		require.NoError(t, cmd.ParseFlags(tc.args), "%q", tc.args)
		err = cmd.ValidateArgs(cmd.Flags().Args())
		if tc.valid {
			require.NoError(t, err, "%q", tc.args)
		} else {
			require.Error(t, err, "%q", tc.args)
			if tc.wantMsg != "" {
				assert.Contains(t, err.Error(), tc.wantMsg, "%q", tc.args)
			}
		}
	}
}

func TestWorkerExecDefaultWorkerAndShell(t *testing.T) {
	home := t.TempDir()
	sub := filepath.Join(home, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	realSub, err := filepath.EvalSymlinks(sub)
	require.NoError(t, err)

	manager := development.New(t.TempDir(), home, quartz.NewReal())
	defer manager.Close()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, developmentIPC{manager})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	defShell := terminal.ResolveDefaultShell()
	require.NotEmpty(t, defShell)
	defaultCmd := "echo default-ok && pwd"
	switch terminal.ShellBaseName(defShell) {
	case "cmd":
		defaultCmd = "echo default-ok && cd"
	case "pwsh", "powershell":
		defaultCmd = "Write-Output default-ok; (Get-Location).Path"
	case "nu":
		defaultCmd = "print default-ok; pwd"
	}

	out := runControlText(t, "wk", "exec", "--shell", "--dir", "~/sub", "--", defaultCmd)
	require.Equal(t, 0, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "default-ok")
	assert.Contains(t, out.Stdout, filepath.Base(realSub))

	explicitFlag := "--shell=sh"
	explicitCmd := "pwd && printf err >&2"
	if runtime.GOOS == "windows" {
		explicitFlag = "--shell=cmd.exe"
		explicitCmd = "cd && echo err 1>&2"
	}
	out = runControlText(t, "wk", "exec", explicitFlag, "--dir", "~/sub", "--", explicitCmd)
	require.Equal(t, 0, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, filepath.Base(realSub))
	assert.Contains(t, out.Stderr, "err")
}

func TestWorkerExecStructuredResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture execResultFixture
		code    int
		origin  string
		outcome string
	}{
		{"child", execResultFixture{result: &pb.ProcessExited{ExitCode: proto.Int32(7)}}, cli.ExitFailure, "child", "exited"},
		{"timeout", execResultFixture{result: &pb.ProcessExited{TimedOut: true, Failure: "process cleanup unconfirmed"}}, cli.ExitWaitEnded, "leapmux", "timed_out"},
		{"worker failure", execResultFixture{result: &pb.ProcessExited{Failure: "process output did not drain"}}, cli.ExitFailure, "leapmux", "failed"},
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
		case "copy-zero":
			if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
				os.Exit(11)
			}
			os.Exit(0)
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

type failingUpdateStreamIPCHandler struct {
	rpc.UnimplementedControlIPCServiceHandler
	updateErr error
}

func (h *failingUpdateStreamIPCHandler) Whoami(context.Context, *pb.WhoamiRequest) (*pb.WhoamiResponse, error) {
	return &pb.WhoamiResponse{WorkerId: "worker-A", UserId: "u-spawn"}, nil
}

func (h *failingUpdateStreamIPCHandler) CallInner(_ context.Context, req *pb.CallInnerRequest) (*pb.InnerRpcResponse, error) {
	if req.GetMethod() == "hub."+rpc.WorkerManagementServiceListWorkersProcedure {
		payload, err := proto.Marshal(&pb.ListWorkersResponse{Workers: workerRows("worker-A")})
		if err != nil {
			return nil, err
		}
		return channelwire.NewPayloadResponse(payload), nil
	}
	return channelwire.NewPayloadResponse(nil), nil
}

func (h *failingUpdateStreamIPCHandler) StreamInner(ctx context.Context, _ *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error {
	payload, err := proto.Marshal(&pb.ExecuteProcessEvent{
		Event: &pb.ExecuteProcessEvent_Started{
			Started: &pb.ProcessStarted{
				Id:                  "session",
				ChunkLimit:          8192,
				InitialOutputCredit: channelwire.ExecInitialOutputCredit,
				InitialInputCredit:  channelwire.ExecInitialInputCredit,
			},
		},
	})
	if err != nil {
		return err
	}
	if err := stream.Send(&pb.InnerStreamMessage{Payload: payload}); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func (h *failingUpdateStreamIPCHandler) UpdateStream(_ context.Context, req *pb.UpdateStreamRequest) (*pb.UpdateStreamResponse, error) {
	if req.GetCancel() != nil {
		return &pb.UpdateStreamResponse{}, nil
	}
	return nil, h.updateErr
}

func startCustomControlIPC(t *testing.T, handler rpc.ControlIPCServiceHandler) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses unix sockets")
	}
	clearRemoteEnv(t)
	sockURL := shortIPCSocket(t)
	ln, err := locallisten.Listen(sockURL)
	require.NoError(t, err)
	connectServer := connect.NewServer()
	rpc.RegisterControlIPCServiceHandler(connectServer, handler)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(ln) }()
	require.NoError(t, locallisten.WaitReady(t.Context(), sockURL))
	t.Setenv("LEAPMUX_CONTROL_SOCK", sockURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "test-token")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
}

func TestWorkerExecPreservesInputTransportFailure(t *testing.T) {
	startCustomControlIPC(t, &failingUpdateStreamIPCHandler{
		updateErr: connect.NewError(connect.CodeUnavailable, "Lost contact while sending stdin."),
	})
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
			dispatch := funcDispatcher(func(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
				var input pb.ExecuteProcessRequest
				if err := proto.Unmarshal(req.Payload, &input); err != nil {
					_ = w.SendError(int32(codes.InvalidArgument), err.Error())
					return
				}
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
				if err := h.notifyLatestChannelClosed(); err != nil {
					t.Error(err)
				}
				<-ctx.Done()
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
				startHubChannelHarnessWithMode(t, hub, dispatch, true, func(handler http.Handler) string {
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
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, execResultFixture{result: &pb.ProcessExited{TimedOut: true}})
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

type captureStdinCtrl struct {
	written  chan string
	canceled chan struct{}
	once     sync.Once
}

func (c *captureStdinCtrl) OnClientFrame(payload []byte) {
	var in pb.ExecuteProcessInput
	if proto.Unmarshal(payload, &in) == nil {
		if chunk := in.GetStdin(); chunk != nil && len(chunk.GetData()) > 0 {
			select {
			case c.written <- string(chunk.GetData()):
			default:
			}
		}
	}
}

func (c *captureStdinCtrl) OnCancel() {
	c.once.Do(func() { close(c.canceled) })
}

func TestWorkerExecInputContract(t *testing.T) {
	written := make(chan string, 1)
	disp := funcDispatcher(func(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var in pb.ExecuteProcessRequest
		if err := proto.Unmarshal(req.Payload, &in); err != nil {
			t.Error(err)
			return
		}
		ctrl := &captureStdinCtrl{written: written, canceled: make(chan struct{})}
		release, _ := w.BindStream(ctrl)
		if release != nil {
			defer release()
		}
		if err := sendExecEvent(w, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Started{
				Started: &pb.ProcessStarted{
					Id:                  "process",
					ChunkLimit:          128,
					InitialOutputCredit: channelwire.ExecInitialOutputCredit,
					InitialInputCredit:  channelwire.ExecInitialInputCredit,
				},
			},
		}, false); err != nil {
			return
		}
		select {
		case <-ctrl.canceled:
		case <-ctx.Done():
		}
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"wk", "exec", "self", "--stdin", "--", "cat"}, &unusualInput{}, io.Discard, io.Discard)
	require.NotZero(t, code)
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
		if in.Spec != nil && calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		execResultFixture{result: &pb.ProcessExited{ExitCode: proto.Int32(17)}}.DispatchWith(ctx, channel.Caller{}, req, w)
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
	dispatcher := funcDispatcher(func(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, writer channel.ResponseWriter) {
		var frame pb.ExecuteProcessRequest
		if err := proto.Unmarshal(req.Payload, &frame); err != nil {
			t.Error(err)
			return
		}
		release, _ := writer.BindStream(noopStreamCtrl{})
		if release != nil {
			defer release()
		}
		if err := sendExecEvent(writer, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Started{
				Started: &pb.ProcessStarted{
					Id:                  "session",
					ChunkLimit:          8192,
					InitialOutputCredit: channelwire.ExecInitialOutputCredit,
					InitialInputCredit:  channelwire.ExecInitialInputCredit,
				},
			},
		}, false); err != nil {
			return
		}
		select {
		case <-input.entered:
		case <-ctx.Done():
			return
		}
		_ = sendExecEvent(writer, &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}},
		}, true)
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

func TestWorkerExecLargeStreamBackpressure(t *testing.T) {
	// Payload exceeds both ExecInitialInputCredit and ExecInitialOutputCredit at budget=16384 (chunkLimit=8192):
	// 150 * 8192 = 1,228,800 bytes > 128 * 8192 output and > 64 * 8192 input.
	var payload bytes.Buffer
	for i := range 150 {
		payload.Write(bytes.Repeat([]byte{byte(i), byte(255 - i)}, 4096))
	}
	want := payload.String()

	for _, transport := range []string{"local IPC", "direct", "sibling relay"} {
		t.Run(transport, func(t *testing.T) {
			manager := development.New(t.TempDir(), t.TempDir(), quartz.NewReal())
			defer manager.Close()
			dispatch := developmentIPC{manager}
			hub := &recordingHub{workers: workerRows("worker-A", "worker-B")}
			args := []string{"worker", "exec"}
			switch transport {
			case "local IPC":
				startSpawnIPC(t, hub, dispatch)
				t.Setenv(controlenv.WorkerIDVariable, "worker-A")
				args = append(args, "self")
			case "direct":
				h := startHubChannelHarness(t, hub, dispatch)
				args = append(args, "worker-B", "--hub", h.url)
			case "sibling relay":
				h := startHubChannelHarness(t, hub, dispatch)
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
				args = append(args, "worker-B")
			}
			args = append(args, "--stdin", "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "copy-zero")
			result := runControlIn(t, want, args...)
			require.Equal(t, 0, result.Code, result.Stderr)
			require.Len(t, result.Stdout, len(want))
			require.Equal(t, want, result.Stdout)
		})
	}
}

type fakeExecChannel struct {
	ctx       context.Context
	closedErr error

	mu         sync.Mutex
	handlers   tunnel.RPCHandlers
	sendErr    error
	sentFrames [][]byte
	canceled   bool
}

func (f *fakeExecChannel) Context() context.Context { return f.ctx }
func (f *fakeExecChannel) ClosedErr() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closedErr != nil {
		return f.closedErr
	}
	return f.ctx.Err()
}
func (f *fakeExecChannel) SendRPCNoWait(_ context.Context, _ string, _ []byte, handlers tunnel.RPCHandlers) (uint64, error) {
	f.mu.Lock()
	f.handlers = handlers
	f.mu.Unlock()
	return 1, nil
}
func (f *fakeExecChannel) SendStreamRequest(_ context.Context, _ uint64, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sentFrames = append(f.sentFrames, append([]byte(nil), payload...))
	return nil
}
func (f *fakeExecChannel) CancelStream(context.Context, uint64) error {
	f.mu.Lock()
	f.canceled = true
	f.mu.Unlock()
	return nil
}
func (*fakeExecChannel) UnregisterPending(uint64) {}
func (*fakeExecChannel) UnregisterStream(uint64)  {}

type scriptedExecIPCHandler struct {
	rpc.UnimplementedControlIPCServiceHandler
	streamFn func(ctx context.Context, req *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error
}

func (h *scriptedExecIPCHandler) StreamInner(ctx context.Context, req *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error {
	return h.streamFn(ctx, req, stream)
}

func (*scriptedExecIPCHandler) UpdateStream(context.Context, *pb.UpdateStreamRequest) (*pb.UpdateStreamResponse, error) {
	return &pb.UpdateStreamResponse{}, nil
}

func TestExecProcessStreamProtocolValidation(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)

	marshalEvent := func(ev *pb.ExecuteProcessEvent) *pb.InnerStreamMessage {
		b, err := proto.Marshal(ev)
		require.NoError(t, err)
		return &pb.InnerStreamMessage{Payload: b}
	}
	validStarted := func(stdin bool) *pb.ExecuteProcessEvent {
		var inCredit uint32
		if stdin {
			inCredit = 4
		}
		return &pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Started{
				Started: &pb.ProcessStarted{
					Id:                  "s1",
					ChunkLimit:          64,
					InitialOutputCredit: 8,
					InitialInputCredit:  inCredit,
				},
			},
		}
	}

	t.Run("invalid ProcessStarted variants rejected", func(t *testing.T) {
		t.Parallel()
		badStarts := []struct {
			name    string
			stdin   bool
			started *pb.ProcessStarted
		}{
			{"empty id", false, &pb.ProcessStarted{ChunkLimit: 64, InitialOutputCredit: 8}},
			{"zero chunk limit", false, &pb.ProcessStarted{Id: "s", ChunkLimit: 0, InitialOutputCredit: 8}},
			{"oversized chunk limit", false, &pb.ProcessStarted{Id: "s", ChunkLimit: channelwire.ExecMaxChunkBytes + 1, InitialOutputCredit: 8}},
			{"zero output credit", false, &pb.ProcessStarted{Id: "s", ChunkLimit: 64, InitialOutputCredit: 0}},
			{"zero input credit with stdin", true, &pb.ProcessStarted{Id: "s", ChunkLimit: 64, InitialOutputCredit: 8, InitialInputCredit: 0}},
			{"input credit above relay cap", true, &pb.ProcessStarted{Id: "s", ChunkLimit: 64, InitialOutputCredit: 8, InitialInputCredit: channelwire.ExecMaxOrderedRelayFrames + 1}},
		}
		for _, tc := range badStarts {
			t.Run(tc.name, func(t *testing.T) {
				s := newExecProcessStream(tc.stdin)
				s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{
					Event: &pb.ExecuteProcessEvent_Started{Started: tc.started},
				}))
				_, err := s.Next(ctx)
				require.Error(t, err)
			})
		}
	})

	t.Run("duplicate Started and events before Started rejected", func(t *testing.T) {
		t.Parallel()
		for _, ev := range []*pb.ExecuteProcessEvent{
			{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("early")}},
			{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 1}},
			{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: true}},
			{Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}}},
		} {
			s := newExecProcessStream(true)
			s.handleFrame(marshalEvent(ev))
			_, err := s.Next(ctx)
			require.Error(t, err)
		}

		s := newExecProcessStream(false)
		s.handleFrame(marshalEvent(validStarted(false)))
		s.handleFrame(marshalEvent(validStarted(false)))
		ev, err := s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		_, err = s.Next(ctx)
		require.ErrorContains(t, err, "duplicate")
	})

	t.Run("InputCredit and InputClosed validation when stdin disabled or false", func(t *testing.T) {
		t.Parallel()
		for _, ev := range []*pb.ExecuteProcessEvent{
			{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 1}},
			{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: true}},
		} {
			s := newExecProcessStream(false)
			s.handleFrame(marshalEvent(validStarted(false)))
			s.handleFrame(marshalEvent(ev))
			_, err := s.Next(ctx)
			require.NoError(t, err)
			_, err = s.Next(ctx)
			require.Error(t, err)
		}

		s := newExecProcessStream(true)
		s.handleFrame(marshalEvent(validStarted(true)))
		s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: false}}))
		_, err := s.Next(ctx)
		require.NoError(t, err)
		_, err = s.Next(ctx)
		require.Error(t, err)
	})

	t.Run("InputCredit and InputClosed bypass full events queue", func(t *testing.T) {
		t.Parallel()
		s := newExecProcessStream(true)
		s.handleFrame(marshalEvent(validStarted(true)))
		// Exhaust all 4 input credits.
		for range 4 {
			require.NoError(t, s.AcquireInputCredit(ctx))
		}
		// Fill remaining 255 slots of events (total 256 = cap).
		for range channelwire.ExecClientEventBuf - 1 {
			s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("a")}}))
		}
		require.Len(t, s.events, channelwire.ExecClientEventBuf)

		// InputCredit must still wake AcquireInputCredit even while events is full.
		s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 1}}))
		require.NoError(t, s.AcquireInputCredit(ctx))

		// InputClosed must still unblock while events is full.
		s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: true}}))
		select {
		case <-s.InputClosed():
		default:
			t.Fatal("InputClosed was not closed while events queue was full")
		}
	})

	t.Run("AcquireInputCredit and SendInput short-circuit after InputClosed or stream end with unused tokens", func(t *testing.T) {
		t.Parallel()
		s := newExecProcessStream(true)
		sendCalls := 0
		s.sendFrameFn = func(context.Context, []byte) error {
			sendCalls++
			return errors.New("must not send")
		}
		s.handleFrame(marshalEvent(validStarted(true)))
		// Still 4 unused tokens in inputWindow.
		s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: true}}))
		require.ErrorIs(t, s.AcquireInputCredit(ctx), tunnelflow.ErrWindowClosed)
		require.NoError(t, s.SendInput(ctx, []byte("x"), true))
		assert.Zero(t, sendCalls)

		s2 := newExecProcessStream(true)
		s2.sendFrameFn = s.sendFrameFn
		s2.handleFrame(marshalEvent(validStarted(true)))
		s2.closeLocal()
		require.ErrorIs(t, s2.AcquireInputCredit(ctx), tunnelflow.ErrWindowClosed)
		require.NoError(t, s2.SendInput(ctx, []byte("x"), true))
		assert.Zero(t, sendCalls)
	})

	t.Run("SendOutputCredit short-circuits after End:true so buffered ProcessExited drains cleanly", func(t *testing.T) {
		t.Parallel()
		s := newExecProcessStream(false)
		s.sendFrameFn = func(context.Context, []byte) error {
			return errors.New("transport closed after End")
		}
		s.handleFrame(marshalEvent(validStarted(false)))
		for range s.OutputCreditBatch() {
			s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("o")}}))
		}
		exitMsg := marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}}})
		exitMsg.End = true
		s.handleFrame(exitMsg)

		// Drain Started + OutputCreditBatch stdout frames, call SendOutputCredit, then drain ProcessExited.
		ev, err := s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		for range s.OutputCreditBatch() {
			ev, err = s.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, []byte("o"), ev.GetStdout())
		}
		require.NoError(t, s.SendOutputCredit(ctx, s.OutputCreditBatch()))
		ev, err = s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetExited())
		require.EqualValues(t, 0, ev.GetExited().GetExitCode())
	})

	t.Run("oversized stdout chunk, events overflow, and clean End without Exited", func(t *testing.T) {
		t.Parallel()
		// Oversized stdout chunk (> chunkLimit=64)
		s1 := newExecProcessStream(false)
		s1.handleFrame(marshalEvent(validStarted(false)))
		s1.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: make([]byte, 65)}}))
		_, err := s1.Next(ctx)
		require.NoError(t, err)
		_, err = s1.Next(ctx)
		require.ErrorContains(t, err, "exceeds limit")

		// Events overflow (> 256 unread frames) must not block handleFrame
		s2 := newExecProcessStream(false)
		s2.handleFrame(marshalEvent(validStarted(false)))
		for range channelwire.ExecClientEventBuf {
			s2.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("a")}}))
		}
		for range channelwire.ExecClientEventBuf {
			_, err = s2.Next(ctx)
			require.NoError(t, err)
		}
		_, err = s2.Next(ctx)
		require.ErrorContains(t, err, "output credit exceeded")

		// Clean End: true without ProcessExited returns io.EOF
		s3 := newExecProcessStream(false)
		s3.handleFrame(marshalEvent(validStarted(false)))
		s3.handleFrame(&pb.InnerStreamMessage{End: true})
		_, err = s3.Next(ctx)
		require.NoError(t, err)
		_, err = s3.Next(ctx)
		require.ErrorIs(t, err, io.EOF)
	})

	t.Run("direct channel unary respCh error, StreamRejected, and SendInput failure", func(t *testing.T) {
		t.Parallel()
		// Unary respCh error
		fc1 := &fakeExecChannel{ctx: t.Context()}
		s1, err := openChannelExecStream(ctx, fc1, false, nil)
		require.NoError(t, err)
		fc1.handlers.Response <- channelwire.NewErrorResponse(int32(codes.Unimplemented), "unknown method")
		_, err = s1.Next(ctx)
		var coded *codedRPCError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCError, coded.Code)

		// StreamRejected
		fc2 := &fakeExecChannel{ctx: t.Context()}
		s2, err := openChannelExecStream(ctx, fc2, false, nil)
		require.NoError(t, err)
		fc2.handlers.StreamRejected(errors.New("frame too large"))
		_, err = s2.Next(ctx)
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)

		// Direct SendInput error on closed channel maps to stageRPCFailed + CodeUnavailable
		fc3 := &fakeExecChannel{
			ctx:     t.Context(),
			sendErr: errors.New("channel closed"),
		}
		s3, err := openChannelExecStream(ctx, fc3, true, nil)
		require.NoError(t, err)
		fc3.handlers.Stream(marshalEvent(validStarted(true)))
		err = s3.SendInput(ctx, []byte("hi"), false)
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
		s3.Cancel()
	})

	t.Run("local IPC pre-start offline error vs post-start abrupt socket close", func(t *testing.T) {
		t.Parallel()
		// Pre-start offline error arriving on first stream.Receive() -> stageChannelOpenFailed
		preStartErr := connect.NewError(connect.CodeUnavailable, "worker is offline")
		srv1 := connect.NewServer()
		rpc.RegisterControlIPCServiceHandler(srv1, &scriptedExecIPCHandler{
			streamFn: func(context.Context, *pb.StreamInnerRequest, rpc.ControlIPCServiceStreamInnerServerStream) error {
				return preStartErr
			},
		})
		mux1 := http.NewServeMux()
		connecthttp.Mount(mux1, srv1, connecthttp.WithReadMaxBytes(0))
		httpSrv1 := httptest.NewServer(mux1)
		t.Cleanup(httpSrv1.Close)
		ipcClient1 := rpc.NewControlIPCServiceClient(connect.NewClient(connecthttp.NewTransport(httpSrv1.Client(), httpSrv1.URL, connecthttp.WithReadMaxBytes(0))))
		s1, err := openLocalIPCClientExecStream(ctx, ipcClient1, "worker-A", false, nil)
		require.NoError(t, err)
		_, err = s1.Next(ctx)
		var coded *codedRPCError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageChannelOpenFailed, coded.Code)

		// Post-start abrupt socket close (io.ErrUnexpectedEOF) -> stageRPCFailed + CodeUnavailable
		startedPayload, err := proto.Marshal(validStarted(false))
		require.NoError(t, err)
		srv2 := connect.NewServer()
		rpc.RegisterControlIPCServiceHandler(srv2, &scriptedExecIPCHandler{
			streamFn: func(streamCtx context.Context, _ *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error {
				if err := stream.Send(&pb.InnerStreamMessage{Payload: startedPayload}); err != nil {
					return err
				}
				// Return an abrupt internal error matching unexpected EOF on broken pipe.
				return connect.NewError(connect.CodeInternal, io.ErrUnexpectedEOF.Error()).WithCause(io.ErrUnexpectedEOF)
			},
		})
		mux2 := http.NewServeMux()
		connecthttp.Mount(mux2, srv2, connecthttp.WithReadMaxBytes(0))
		httpSrv2 := httptest.NewServer(mux2)
		t.Cleanup(httpSrv2.Close)
		ipcClient2 := rpc.NewControlIPCServiceClient(connect.NewClient(connecthttp.NewTransport(httpSrv2.Client(), httpSrv2.URL, connecthttp.WithReadMaxBytes(0))))
		s2, err := openLocalIPCClientExecStream(ctx, ipcClient2, "worker-A", false, nil)
		require.NoError(t, err)
		ev, err := s2.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		_, err = s2.Next(ctx)
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	})

	t.Run("OutputCreditBatch clamping and in-band RELAY_DISCONNECTED precedence", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			initial uint32
			want    int
		}{
			{1, 1},
			{8, 4},
			{channelwire.ExecInitialOutputCredit, channelwire.ExecOutputCreditBatch},
		} {
			s := newExecProcessStream(false)
			s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{
				Event: &pb.ExecuteProcessEvent_Started{
					Started: &pb.ProcessStarted{
						Id:                  "s",
						ChunkLimit:          64,
						InitialOutputCredit: tc.initial,
					},
				},
			}))
			assert.Equal(t, tc.want, s.OutputCreditBatch(), "initial=%d", tc.initial)
		}

		// In-band RELAY_DISCONNECTED must stay stageRPCFailed even when Connect trails with a different error.
		srv := connect.NewServer()
		rpc.RegisterControlIPCServiceHandler(srv, &scriptedExecIPCHandler{
			streamFn: func(_ context.Context, _ *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error {
				errFrame := channelwire.NewStreamErrorWithDetails(
					int32(connect.CodeUnavailable),
					"relay dropped mid-stream",
					pb.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED,
					pb.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED,
				)
				if err := stream.Send(errFrame); err != nil {
					return err
				}
				return connect.NewError(connect.CodeInternal, "trailing server error")
			},
		})
		mux := http.NewServeMux()
		connecthttp.Mount(mux, srv, connecthttp.WithReadMaxBytes(0))
		httpSrv := httptest.NewServer(mux)
		t.Cleanup(httpSrv.Close)
		ipcClient := rpc.NewControlIPCServiceClient(connect.NewClient(connecthttp.NewTransport(httpSrv.Client(), httpSrv.URL, connecthttp.WithReadMaxBytes(0))))
		s, err := openLocalIPCClientExecStream(ctx, ipcClient, "worker-A", false, nil)
		require.NoError(t, err)
		_, err = s.Next(ctx)
		var coded *codedRPCError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "relay dropped mid-stream")
	})
}
