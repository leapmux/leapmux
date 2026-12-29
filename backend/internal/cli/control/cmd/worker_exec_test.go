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
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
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
	"github.com/leapmux/leapmux/util/version"
)

func sendExecEvent(w channel.ResponseWriter, ev *pb.ExecuteProcessEvent, end bool) error {
	payload, err := proto.Marshal(ev)
	if err != nil {
		return err
	}
	return w.SendStream(context.Background(), &pb.InnerStreamMessage{Payload: payload, End: end})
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
		{[]string{"a", "b", "--", "uname"}, false, `unexpected argument "b"`},
		{[]string{"--ssh", "build", "--"}, false, "missing argument <program>"},
		{[]string{"self"}, false, "missing -- and <program>"},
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
	// Use the direct Hub E2EE harness rather than Unix-only local IPC so the
	// Windows --shell=cmd.exe branch runs on Windows too.
	h := startHubChannelHarness(t, &recordingHub{workers: workerRows("worker-A")}, developmentIPC{manager})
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

	out := runControlText(t, "wk", "exec", "--hub", h.url, "--shell", "--dir", "~/sub", "--", defaultCmd)
	require.Equal(t, 0, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "default-ok")
	assert.Contains(t, out.Stdout, filepath.Base(realSub))

	explicitFlag := "--shell=sh"
	explicitCmd := "pwd && printf err >&2"
	if runtime.GOOS == "windows" {
		explicitFlag = "--shell=cmd.exe"
		explicitCmd = "cd && echo err 1>&2"
	}
	out = runControlText(t, "wk", "exec", "--hub", h.url, explicitFlag, "--dir", "~/sub", "--", explicitCmd)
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
	clearRemoteEnv(t)
	connectServer := connect.NewServer()
	rpc.RegisterControlIPCServiceHandler(connectServer, handler)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	sockURL := hubtransporttest.NewSocketServer(t, "exec-control", mux)
	t.Setenv("LEAPMUX_CONTROL_SOCK", sockURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "test-token")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
}

func newScriptedControlIPCClient(t *testing.T, handler rpc.ControlIPCServiceHandler) (rpc.ControlIPCServiceClient, *httptest.Server) {
	t.Helper()
	srv := connect.NewServer()
	rpc.RegisterControlIPCServiceHandler(srv, handler)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv, connecthttp.WithReadMaxBytes(0))
	httpSrv := httptest.NewServer(mux)
	t.Cleanup(httpSrv.Close)
	client := rpc.NewControlIPCServiceClient(connect.NewClient(connecthttp.NewTransport(httpSrv.Client(), httpSrv.URL, connecthttp.WithReadMaxBytes(0))))
	return client, httpSrv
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
				args, _ = startExecRelay(t, dispatch, h)
				args = append(args, "--status-file", receipt)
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

// startExecTransport serves dispatch over one transport of worker exec, and
// returns the arguments that run a program over that transport.
func startExecTransport(t *testing.T, transport string, dispatch controlipc.LocalDispatcher) []string {
	t.Helper()
	hub := &recordingHub{workers: workerRows("worker-A", "worker-B")}
	switch transport {
	case "local IPC":
		startSpawnIPC(t, hub, dispatch)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		return []string{"worker", "exec", "self"}
	case "direct":
		h := startHubChannelHarness(t, hub, dispatch)
		return []string{"worker", "exec", "worker-B", "--hub", h.url}
	case "sibling relay":
		args, _ := startExecRelay(t, dispatch, startHubChannelHarness(t, hub, dispatch))
		return args
	}
	t.Fatalf("unknown transport %q", transport)
	return nil
}

// startExecRelay relays worker exec from worker-A, which serves local, to the
// sibling worker-B of the harness. It returns the arguments as startExecTransport does.
func startExecRelay(t *testing.T, local controlipc.LocalDispatcher, h *hubChannelHarness) ([]string, *crossworker.Client) {
	t.Helper()
	h.relayFromWorkerA.Store(true)
	endpoint, err := hubtransport.New(h.url)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	relay := crossworker.New(t.Context(), endpoint, nil, execTestDelegation{})
	t.Cleanup(relay.Close)
	startSpawnIPC(t, h.hub, local, func(router *controlipc.Router) {
		router.UserID = userid.MustNew(hubChannelUser)
		router.CrossWorker = relay
	})
	return []string{"worker", "exec", "worker-B"}, relay
}

func TestWorkerExecInterruptReceipt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport string
		// chunks is the number of output chunks that the CLI writes before the
		// interrupt. Zero interrupts the command before ProcessStarted.
		chunks int
	}{
		{"before the start", "local IPC", 0},
		{"after the start", "local IPC", 1},
		{"before an output credit", "local IPC", channelwire.ExecOutputCreditBatch},
		{"after the start over a channel", "direct", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			dispatch := funcDispatcher(func(streamCtx context.Context, _ channel.Caller, _ *pb.InnerRpcRequest, w channel.ResponseWriter) {
				release, _ := w.BindStream(noopStreamCtrl{})
				if release != nil {
					defer release()
				}
				if tc.chunks == 0 {
					cancel(cli.ErrInterrupted)
					<-streamCtx.Done()
					return
				}
				events := []*pb.ExecuteProcessEvent{{
					Event: &pb.ExecuteProcessEvent_Started{
						Started: &pb.ProcessStarted{
							Id:                  "session",
							ChunkLimit:          8192,
							InitialOutputCredit: channelwire.ExecInitialOutputCredit,
						},
					},
				}}
				for range tc.chunks {
					events = append(events, &pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("x")}})
				}
				for _, event := range events {
					if err := sendExecEvent(w, event, false); err != nil {
						t.Error(err)
						return
					}
				}
				<-streamCtx.Done()
			})
			args := startExecTransport(t, tc.transport, dispatch)
			receipt := filepath.Join(t.TempDir(), "exec.json")
			written := 0
			stdout := writerFunc(func(p []byte) (int, error) {
				if written++; written == tc.chunks {
					cancel(cli.ErrInterrupted)
				}
				return len(p), nil
			})
			var stderr bytes.Buffer
			code := cli.Execute(ctx, leapmuxRoot(NewCommand()), append(args, "--status-file", receipt, "--", "program"), strings.NewReader(""), stdout, &stderr)
			require.Equal(t, cli.ExitInterrupted, code, stderr.String())
			require.Equal(t, tc.chunks, written)
			data, err := os.ReadFile(receipt)
			require.NoError(t, err)
			require.JSONEq(t, `{"error":{"origin":"leapmux","code":"internal","message":"interrupted","disposition":"outcome_unknown"}}`, string(data))
		})
	}
}

func TestWorkerExecVersionMismatchHints(t *testing.T) {
	build := &pb.BuildInfo{Version: "4.5.6"}
	for _, tc := range []struct {
		name  string
		start func(t *testing.T) []string
		peer  string
	}{
		// The tab socket reports a refusal of its own Worker as a Connect error,
		// so the hints identify the socket and not the Worker id.
		{"tab socket", func(t *testing.T) []string {
			return startExecTransport(t, "local IPC", versionMismatchWorker{build: build})
		}, "Worker IPC"},
		// The sibling does not register the procedure, so its dispatcher refuses
		// it with a unary error. The local Worker has another build, so the hints
		// show which Worker they describe.
		{"sibling Worker", func(t *testing.T) []string {
			h := startHubChannelHarness(t, &recordingHub{workers: workerRows("worker-A", "worker-B")}, versionMismatchWorker{build: build})
			h.dispatcher = channel.NewDispatcher()
			h.dispatcher.Handle(rpc.WorkerSystemServicePingProcedure, channel.Registration{}, func(_ context.Context, _ channel.Caller, _ *pb.InnerRpcRequest, w channel.ResponseWriter) {
				_ = w.SendResponse(channelwire.NewPayloadResponse(nil))
			})
			h.dispatcher.Handle(rpc.WorkerSystemServiceGetWorkerSystemInfoProcedure, channel.Registration{}, versionMismatchWorker{build: build}.DispatchWith)
			args, relay := startExecRelay(t, versionMismatchWorker{build: &pb.BuildInfo{Version: "9.9.9"}}, h)
			// The CLI limits the time to read the build. Open the channel of that
			// read now, so that a slow handshake cannot use up the limit.
			_, err := relay.AcquireChannelForTest(testutil.WallClockContext(t), "worker-B", userid.MustNew(hubChannelUser))
			require.NoError(t, err)
			return args
		}, "Worker worker-B"},
		{"direct channel", func(t *testing.T) []string {
			return startExecTransport(t, "direct", versionMismatchWorker{build: build})
		}, "Worker worker-B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := runControlText(t, append(tc.start(t), "--format", "ndjson", "--", "program")...)
			require.Equal(t, cli.ExitCode(cli.CodeVersionMismatch), result.Code, result.Stderr)
			lines := result.lines()
			require.Len(t, lines, 1, result.Stdout)
			var final workerExecResult
			require.NoError(t, json.Unmarshal([]byte(lines[0]), &final))
			require.Equal(t, cli.CodeVersionMismatch, final.Code)
			require.Equal(t, []string{
				"CLI build " + version.Format(),
				tc.peer + " build 4.5.6",
				"upgrade the CLI or the " + tc.peer + " to a build that supports this command",
			}, final.Hints)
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
	ctx := testutil.WallClockContext(t)
	var stderr bytes.Buffer
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"wk", "exec", "self", "--stdin", "--", "cat"}, &unusualInput{}, io.Discard, &stderr)
	require.Equal(t, cli.ExitFailure, code, stderr.String())
	require.Contains(t, stderr.String(), io.ErrUnexpectedEOF.Error())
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

// execFrameCounter counts the output frames that the Worker sends.
type execFrameCounter struct {
	developmentIPC
	frames atomic.Int64
}

func (c *execFrameCounter) DispatchWith(ctx context.Context, caller channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	c.developmentIPC.DispatchWith(ctx, caller, req, execFrameCountingWriter{ResponseWriter: w, frames: &c.frames})
}

type execFrameCountingWriter struct {
	channel.ResponseWriter
	frames *atomic.Int64
}

func (w execFrameCountingWriter) count(msg *pb.InnerStreamMessage) {
	var event pb.ExecuteProcessEvent
	if proto.Unmarshal(msg.GetPayload(), &event) != nil {
		return
	}
	switch event.Event.(type) {
	case *pb.ExecuteProcessEvent_Stdout, *pb.ExecuteProcessEvent_Stderr:
		w.frames.Add(1)
	}
}

func (w execFrameCountingWriter) SendStream(ctx context.Context, msg *pb.InnerStreamMessage) error {
	w.count(msg)
	return w.ResponseWriter.SendStream(ctx, msg)
}

// blockingWriter blocks its first write until the test calls unblock.
type blockingWriter struct {
	buf         bytes.Buffer
	blocked     chan struct{}
	released    chan struct{}
	blockOnce   sync.Once
	releaseOnce sync.Once
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{blocked: make(chan struct{}), released: make(chan struct{})}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.blockOnce.Do(func() {
		close(w.blocked)
		<-w.released
	})
	return w.buf.Write(p)
}

func (w *blockingWriter) unblock() { w.releaseOnce.Do(func() { close(w.released) }) }

// workerWaitsForOutputCredit reports whether a Worker goroutine that sends
// process output is parked in its output window. Window.Acquire parks only when
// the window holds no credit, so the goroutine already sent a frame for each
// credit that the client granted.
func workerWaitsForOutputCredit() bool {
	for goroutine := range strings.SplitSeq(testutil.AllGoroutineStacks(), "\n\n") {
		state, _, _ := strings.Cut(goroutine, "\n")
		if strings.Contains(state, " [select") &&
			strings.Contains(goroutine, "tunnelflow.(*Window).Acquire(") &&
			strings.Contains(goroutine, "development.processWriter.Write(") {
			return true
		}
	}
	return false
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
			dispatch := &execFrameCounter{developmentIPC: developmentIPC{manager}}
			args := startExecTransport(t, transport, dispatch)
			args = append(args, "--stdin", "--", os.Args[0], "-test.run=^TestWorkerExecChildFixture$", "--", "copy-zero")

			stdout := newBlockingWriter()
			defer stdout.unblock()
			var stderr bytes.Buffer
			_, exit := executeLive(t, strings.NewReader(want), stdout, &stderr, args...)
			select {
			case <-stdout.blocked:
			case code := <-exit:
				t.Fatalf("the command exited with %d before it wrote output: %s", code, stderr.String())
			}

			// The client grants no credit while the first write blocks. The Worker
			// then either waits for credit or sends more frames than its window permits.
			require.Eventually(t, func() bool {
				return dispatch.frames.Load() > channelwire.ExecInitialOutputCredit || workerWaitsForOutputCredit()
			}, 30*time.Second, 10*time.Millisecond, "the Worker neither used its output credit nor waited for more")
			require.EqualValues(t, channelwire.ExecInitialOutputCredit, dispatch.frames.Load(), "output frames that the Worker sent before the client granted credit")

			stdout.unblock()
			code := <-exit
			require.Equal(t, 0, code, stderr.String())
			got := stdout.buf.String()
			require.Len(t, got, len(want))
			require.Equal(t, want, got)
		})
	}
}

type fakeExecChannel struct {
	ctx       context.Context
	closedErr error

	mu          sync.Mutex
	handlers    tunnel.RPCHandlers
	sendErr     error
	onSend      func([]byte) error
	canceled    bool
	cancelCount int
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
	onSend := f.onSend
	sendErr := f.sendErr
	f.mu.Unlock()
	if onSend != nil {
		return onSend(payload)
	}
	return sendErr
}
func (f *fakeExecChannel) CancelStream(context.Context, uint64) error {
	f.mu.Lock()
	f.canceled = true
	f.cancelCount++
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
			{"output credit above client event buffer", false, &pb.ProcessStarted{Id: "s", ChunkLimit: 64, InitialOutputCredit: channelwire.ExecClientEventBuf - 1}},
			{"zero input credit with stdin", true, &pb.ProcessStarted{Id: "s", ChunkLimit: 64, InitialOutputCredit: 8, InitialInputCredit: 0}},
			{"input credit above relay cap", true, &pb.ProcessStarted{Id: "s", ChunkLimit: 64, InitialOutputCredit: 8, InitialInputCredit: channelwire.ExecMaxOrderedRelayFrames + 1}},
		}
		for _, tc := range badStarts {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.DeadlineContext(t)
				s := newExecProcessStream(tc.stdin, nil)
				s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{
					Event: &pb.ExecuteProcessEvent_Started{Started: tc.started},
				}))
				_, err := s.Next(ctx)
				require.ErrorContains(t, err, "invalid process session")
			})
		}
	})

	t.Run("duplicate Started, empty Exited, and events before Started rejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		for _, ev := range []*pb.ExecuteProcessEvent{
			{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("early")}},
			{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 1}},
			{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: &pb.ProcessInputClosed{}}},
			{Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}}},
		} {
			s := newExecProcessStream(true, nil)
			s.handleFrame(marshalEvent(ev))
			_, err := s.Next(ctx)
			require.ErrorContains(t, err, "process event received before started", "%T", ev.Event)
		}

		s := newExecProcessStream(false, nil)
		s.handleFrame(marshalEvent(validStarted(false)))
		s.handleFrame(marshalEvent(validStarted(false)))
		ev, err := s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		_, err = s.Next(ctx)
		require.ErrorContains(t, err, "duplicate")

		// Empty ProcessExited (no ExitCode, TimedOut=false, Failure="") must be rejected.
		for _, badExit := range []*pb.ProcessExited{nil, {}} {
			sEmpty := newExecProcessStream(false, nil)
			sEmpty.handleFrame(marshalEvent(validStarted(false)))
			sEmpty.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{
				Event: &pb.ExecuteProcessEvent_Exited{Exited: badExit},
			}))
			_, err := sEmpty.Next(ctx)
			require.NoError(t, err)
			_, err = sEmpty.Next(ctx)
			require.ErrorContains(t, err, "invalid process exit event")
		}
	})

	t.Run("InputCredit and InputClosed validation when stdin disabled", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		for _, tc := range []struct {
			name    string
			stdin   bool
			event   *pb.ExecuteProcessEvent
			wantMsg string
		}{
			{"InputCredit without stdin", false, &pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 1}}, "invalid process input credit"},
			{"InputClosed without stdin", false, &pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: &pb.ProcessInputClosed{}}}, "invalid process input closed event"},
			{"zero InputCredit", true, &pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 0}}, "invalid process input credit"},
		} {
			s := newExecProcessStream(tc.stdin, nil)
			s.handleFrame(marshalEvent(validStarted(tc.stdin)))
			s.handleFrame(marshalEvent(tc.event))
			_, err := s.Next(ctx)
			require.NoError(t, err, tc.name)
			_, err = s.Next(ctx)
			require.ErrorContains(t, err, tc.wantMsg, tc.name)
		}
	})

	t.Run("InputCredit and InputClosed bypass full events queue", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		s := newExecProcessStream(true, nil)
		s.handleFrame(marshalEvent(validStarted(true)))
		// Exhaust all 4 input credits via SendInput.
		for range 4 {
			require.NoError(t, s.SendInput(ctx, []byte("x"), false))
		}
		// Fill remaining 255 slots of events (total 256 = cap).
		for range channelwire.ExecClientEventBuf - 1 {
			s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("a")}}))
		}
		require.Len(t, s.events, channelwire.ExecClientEventBuf)

		// InputCredit must still wake SendInput even while events is full.
		s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: 1}}))
		require.NoError(t, s.SendInput(ctx, []byte("y"), false))

		// InputClosed must still unblock while events is full.
		s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: &pb.ProcessInputClosed{}}}))
		assert.True(t, s.InputEnded(), "InputClosed was not recorded while events queue was full")
	})

	t.Run("SendInput short-circuits after InputClosed, stream end, or stream failure with unused tokens", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		sendCalls := 0
		newForbidChannel := func() *fakeExecChannel {
			return &fakeExecChannel{
				ctx: ctx,
				onSend: func([]byte) error {
					sendCalls++
					return errors.New("must not send")
				},
			}
		}

		ch1 := newForbidChannel()
		s, err := openChannelExecStream(ctx, ch1, true, nil)
		require.NoError(t, err)
		t.Cleanup(s.Cancel)
		ch1.handlers.Stream(marshalEvent(validStarted(true)))
		// Still 4 unused tokens in inputWindow.
		ch1.handlers.Stream(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: &pb.ProcessInputClosed{}}}))
		require.ErrorIs(t, s.SendInput(ctx, []byte("x"), true), errExecInputClosed)
		assert.Zero(t, sendCalls)

		ch2 := newForbidChannel()
		s2, err := openChannelExecStream(ctx, ch2, true, nil)
		require.NoError(t, err)
		t.Cleanup(s2.Cancel)
		ch2.handlers.Stream(marshalEvent(validStarted(true)))
		s2.closeStream()
		require.ErrorIs(t, s2.SendInput(ctx, []byte("x"), true), errExecInputClosed)
		assert.Zero(t, sendCalls)

		// A protocol error fails the stream, and Next still reports that error.
		ch3 := newForbidChannel()
		s3, err := openChannelExecStream(ctx, ch3, true, nil)
		require.NoError(t, err)
		t.Cleanup(s3.Cancel)
		ch3.handlers.Stream(marshalEvent(validStarted(true)))
		ch3.handlers.Stream(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: make([]byte, 65)}}))
		require.ErrorIs(t, s3.SendInput(ctx, []byte("x"), true), errExecInputClosed)
		assert.Zero(t, sendCalls)
		ev, err := s3.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		_, err = s3.Next(ctx)
		require.ErrorContains(t, err, "process output chunk exceeds limit")
	})

	t.Run("AckOutput short-circuits after End:true so buffered ProcessExited drains cleanly", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		chEnded := &fakeExecChannel{
			ctx:     ctx,
			sendErr: errors.New("transport closed after End"),
		}
		s, err := openChannelExecStream(ctx, chEnded, false, nil)
		require.NoError(t, err)
		chEnded.handlers.Stream(marshalEvent(validStarted(false)))
		batch := s.outputCreditBatch
		for range batch {
			chEnded.handlers.Stream(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("o")}}))
		}
		exitMsg := marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}}})
		exitMsg.End = true
		chEnded.handlers.Stream(exitMsg)

		// Drain Started + batch stdout frames, call AckOutput, then drain ProcessExited.
		ev, err := s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		for range batch {
			ev, err = s.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, []byte("o"), ev.GetStdout())
			require.NoError(t, s.AckOutput(ctx))
		}
		ev, err = s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetExited())
		require.EqualValues(t, 0, ev.GetExited().GetExitCode())

		// While the stream is live, AckOutput must send OutputCredit exactly on the batch threshold.
		var sentCredits []uint32
		chLive := &fakeExecChannel{
			ctx: ctx,
			onSend: func(payload []byte) error {
				var in pb.ExecuteProcessInput
				require.NoError(t, proto.Unmarshal(payload, &in))
				sentCredits = append(sentCredits, in.GetOutputCredit())
				return nil
			},
		}
		sLive, err := openChannelExecStream(ctx, chLive, false, nil)
		require.NoError(t, err)
		t.Cleanup(sLive.Cancel)
		chLive.handlers.Stream(marshalEvent(validStarted(false)))
		liveBatch := sLive.outputCreditBatch
		for range liveBatch - 1 {
			require.NoError(t, sLive.AckOutput(ctx))
		}
		assert.Empty(t, sentCredits)
		require.NoError(t, sLive.AckOutput(ctx))
		assert.Equal(t, []uint32{uint32(liveBatch)}, sentCredits)
	})

	t.Run("Next checks canceled ctx before returning buffered events", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		s := newExecProcessStream(false, nil)
		s.handleFrame(marshalEvent(validStarted(false)))
		exitMsg := marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}}})
		exitMsg.End = true
		s.handleFrame(exitMsg)

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := s.Next(canceledCtx)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Cancel skips remote cancel RPC when stream is already remotely closed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)

		// After End: true, Cancel must not call CancelStream.
		ch1 := &fakeExecChannel{ctx: ctx}
		s1, err := openChannelExecStream(ctx, ch1, false, nil)
		require.NoError(t, err)
		ch1.handlers.Stream(&pb.InnerStreamMessage{End: true})
		s1.Cancel()
		assert.Zero(t, ch1.cancelCount)

		// After in-band error, Cancel must not call CancelStream.
		ch2 := &fakeExecChannel{ctx: ctx}
		s2, err := openChannelExecStream(ctx, ch2, false, nil)
		require.NoError(t, err)
		ch2.handlers.Stream(channelwire.NewStreamError(int32(codes.InvalidArgument), "bad spec"))
		s2.Cancel()
		assert.Zero(t, ch2.cancelCount)

		// On local abort while remote is still running, Cancel must call CancelStream once.
		ch3 := &fakeExecChannel{ctx: ctx}
		s3, err := openChannelExecStream(ctx, ch3, false, nil)
		require.NoError(t, err)
		ch3.handlers.Stream(marshalEvent(validStarted(false)))
		s3.Cancel()
		s3.Cancel()
		assert.Equal(t, 1, ch3.cancelCount)
	})

	t.Run("oversized stdout chunk, events overflow, and clean End without Exited", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		// Oversized stdout chunk (> chunkLimit=64)
		s1 := newExecProcessStream(false, nil)
		s1.handleFrame(marshalEvent(validStarted(false)))
		s1.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Stdout{Stdout: make([]byte, 65)}}))
		_, err := s1.Next(ctx)
		require.NoError(t, err)
		_, err = s1.Next(ctx)
		require.ErrorContains(t, err, "exceeds limit")

		// Events overflow (> 256 unread frames) must not block handleFrame
		s2 := newExecProcessStream(false, nil)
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
		s3 := newExecProcessStream(false, nil)
		s3.handleFrame(marshalEvent(validStarted(false)))
		s3.handleFrame(&pb.InnerStreamMessage{End: true})
		_, err = s3.Next(ctx)
		require.NoError(t, err)
		_, err = s3.Next(ctx)
		require.ErrorIs(t, err, io.EOF)
	})

	t.Run("direct channel in-band error, StreamRejected, StreamClosed, and SendInput failure", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		// openChannelExecStream must omit Response so tunnel.Channel routes unary refusals through Stream.
		fc1 := &fakeExecChannel{ctx: t.Context()}
		s1, err := openChannelExecStream(ctx, fc1, false, nil)
		require.NoError(t, err)
		assert.Nil(t, fc1.handlers.Response)
		fc1.handlers.Stream(channelwire.NewStreamError(int32(codes.Unimplemented), "unknown method"))
		_, err = s1.Next(ctx)
		var coded *codedRPCError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCError, coded.Code)

		// StreamRejected with *channelwire.RPCError (e.g. deliverTooLarge) must stay stageRPCFailed.
		fc2 := &fakeExecChannel{ctx: t.Context()}
		s2, err := openChannelExecStream(ctx, fc2, false, nil)
		require.NoError(t, err)
		fc2.handlers.StreamRejected(&channelwire.RPCError{Code: int32(connect.CodeResourceExhausted), Message: "frame too large"})
		_, err = s2.Next(ctx)
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))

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
		fc3.mu.Lock()
		assert.True(t, fc3.canceled, "Cancel must send the cancel frame")
		fc3.mu.Unlock()

		// StreamClosed after ProcessStarted fails with the channel close error
		fc4 := &fakeExecChannel{ctx: t.Context(), closedErr: errors.New("peer websocket closed")}
		s4, err := openChannelExecStream(ctx, fc4, false, nil)
		require.NoError(t, err)
		fc4.handlers.Stream(marshalEvent(validStarted(false)))
		fc4.handlers.StreamClosed(fc4.closedErr)
		ev, err := s4.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		_, err = s4.Next(ctx)
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
		assert.ErrorContains(t, err, "peer websocket closed")

		// StreamClosed after ProcessExited+End:true must preserve the clean exit.
		fc5 := &fakeExecChannel{ctx: t.Context(), closedErr: errors.New("peer websocket closed")}
		s5, err := openChannelExecStream(ctx, fc5, false, nil)
		require.NoError(t, err)
		fc5.handlers.Stream(marshalEvent(validStarted(false)))
		exitFrame := marshalEvent(&pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}}})
		exitFrame.End = true
		fc5.handlers.Stream(exitFrame)
		fc5.handlers.StreamClosed(fc5.closedErr)
		ev, err = s5.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		ev, err = s5.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetExited())
		assert.EqualValues(t, 0, ev.GetExited().GetExitCode())
	})

	t.Run("local IPC pre-start offline error vs post-start abrupt socket close", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		// Pre-start offline error arriving on first stream.Receive() -> stageChannelOpenFailed
		preStartErr := connect.NewError(connect.CodeUnavailable, "worker is offline")
		ipcClient1, _ := newScriptedControlIPCClient(t, &scriptedExecIPCHandler{
			streamFn: func(context.Context, *pb.StreamInnerRequest, rpc.ControlIPCServiceStreamInnerServerStream) error {
				return preStartErr
			},
		})
		s1, err := openLocalIPCClientExecStream(ctx, ipcClient1, "worker-A", false, nil)
		require.NoError(t, err)
		_, err = s1.Next(ctx)
		var coded *codedRPCError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageChannelOpenFailed, coded.Code)

		// A post-start disconnect reports CodeUnavailable while an explicit server CodeInternal stays CodeInternal.
		startedPayload, err := proto.Marshal(validStarted(false))
		require.NoError(t, err)
		for _, tc := range []struct {
			name string
			// end ends the stream after the client received ProcessStarted.
			end func(closeConnections func()) error
			// wantCode is the Connect code expected by the CLI.
			wantCode connect.Code
			// wantErr is the transport error that the client keeps in the chain.
			wantErr error
		}{
			{"abrupt socket close", func(closeConnections func()) error {
				closeConnections()
				return nil
			}, connect.CodeUnavailable, io.ErrUnexpectedEOF},
			{"unavailable error that the server reports", func(func()) error {
				return connect.NewError(connect.CodeUnavailable, "relay transport closed")
			}, connect.CodeUnavailable, nil},
			{"internal error that the server reports", func(func()) error {
				return connect.NewError(connect.CodeInternal, "handler panicked")
			}, connect.CodeInternal, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.DeadlineContext(t)
				startedReceived := make(chan struct{})
				var closeConnections func()
				ipcClient2, httpSrv2 := newScriptedControlIPCClient(t, &scriptedExecIPCHandler{
					streamFn: func(streamCtx context.Context, _ *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error {
						if err := stream.Send(&pb.InnerStreamMessage{Payload: startedPayload}); err != nil {
							return err
						}
						// A close before the client reads the frame can discard the frame.
						select {
						case <-startedReceived:
						case <-streamCtx.Done():
							return streamCtx.Err()
						}
						return tc.end(closeConnections)
					},
				})
				closeConnections = httpSrv2.CloseClientConnections
				s2, err := openLocalIPCClientExecStream(ctx, ipcClient2, "worker-A", false, nil)
				require.NoError(t, err)
				ev, err := s2.Next(ctx)
				require.NoError(t, err)
				require.NotNil(t, ev.GetStarted())
				close(startedReceived)
				_, err = s2.Next(ctx)
				var coded *codedRPCError
				require.ErrorAs(t, err, &coded)
				assert.Equal(t, stageRPCFailed, coded.Code)
				assert.Equal(t, tc.wantCode, connect.CodeOf(err))
				if tc.wantErr != nil {
					assert.ErrorIs(t, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("OutputCreditBatch clamping and in-band RELAY_DISCONNECTED precedence", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		for _, tc := range []struct {
			initial uint32
			want    int
		}{
			{1, 1},
			{8, 4},
			{channelwire.ExecInitialOutputCredit, channelwire.ExecOutputCreditBatch},
		} {
			s := newExecProcessStream(false, nil)
			s.handleFrame(marshalEvent(&pb.ExecuteProcessEvent{
				Event: &pb.ExecuteProcessEvent_Started{
					Started: &pb.ProcessStarted{
						Id:                  "s",
						ChunkLimit:          64,
						InitialOutputCredit: tc.initial,
					},
				},
			}))
			assert.Equal(t, tc.want, s.outputCreditBatch, "initial=%d", tc.initial)
		}

		// In-band RELAY_DISCONNECTED must stay stageRPCFailed even when Connect trails with a different error.
		ipcClient, _ := newScriptedControlIPCClient(t, &scriptedExecIPCHandler{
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
		s, err := openLocalIPCClientExecStream(ctx, ipcClient, "worker-A", false, nil)
		require.NoError(t, err)
		_, err = s.Next(ctx)
		var coded *codedRPCError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, stageRPCFailed, coded.Code)
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "relay dropped mid-stream")
	})

	t.Run("openExecProcessStream uses untimed StreamHTTPClient lane", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		startedPayload, err := proto.Marshal(validStarted(false))
		require.NoError(t, err)
		exitPayload, err := proto.Marshal(&pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Exited{Exited: &pb.ProcessExited{ExitCode: proto.Int32(0)}},
		})
		require.NoError(t, err)
		srv := connect.NewServer()
		rpc.RegisterControlIPCServiceHandler(srv, &scriptedExecIPCHandler{
			streamFn: func(streamCtx context.Context, _ *pb.StreamInnerRequest, stream rpc.ControlIPCServiceStreamInnerServerStream) error {
				if err := stream.Send(&pb.InnerStreamMessage{Payload: startedPayload}); err != nil {
					return err
				}
				select {
				case <-time.After(120 * time.Millisecond):
				case <-streamCtx.Done():
					return streamCtx.Err()
				}
				return stream.Send(&pb.InnerStreamMessage{Payload: exitPayload, End: true})
			},
		})
		mux := http.NewServeMux()
		connecthttp.Mount(mux, srv, connecthttp.WithReadMaxBytes(0))
		sockURL := hubtransporttest.NewSocketServer(t, "exec-untimed", mux)
		ipcClient, err := control.NewLocalClient(sockURL, "tok")
		require.NoError(t, err)
		// Cap the unary HTTPClient well below the 120ms stream duration; ExecuteProcess
		// must ride StreamHTTPClient and complete without timing out.
		ipcClient.HTTPClient.Timeout = 40 * time.Millisecond

		s, err := openExecProcessStream(ctx, workerCall{ipc: ipcClient, workerID: "worker-A"}, &pb.ExecuteProcessRequest{
			Spec: &pb.ProcessSpec{Launch: &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: []string{"true"}}}},
		})
		require.NoError(t, err)
		ev, err := s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetStarted())
		ev, err = s.Next(ctx)
		require.NoError(t, err)
		require.NotNil(t, ev.GetExited())
		assert.EqualValues(t, 0, ev.GetExited().GetExitCode())
	})
}

func TestWorkerExecStartTimeout(t *testing.T) {
	prev := execStartTimeout
	execStartTimeout = 40 * time.Millisecond
	t.Cleanup(func() { execStartTimeout = prev })

	startCustomControlIPC(t, &scriptedExecIPCHandler{
		streamFn: func(ctx context.Context, _ *pb.StreamInnerRequest, _ rpc.ControlIPCServiceStreamInnerServerStream) error {
			<-ctx.Done()
			return ctx.Err()
		},
	})
	result := runControlText(t, "worker", "exec", "self", "--json", "--", "program")
	require.Equal(t, cli.ExitWaitEnded, result.Code, result.Stderr)
	events := result.Events(t)
	require.Len(t, events, 1)
	assert.Equal(t, string(cli.CodeTimeout), events[0]["code"])
	assert.Contains(t, events[0]["message"], "timed out waiting for process to start")
}

func TestWorkerExecInterruptBeforeStreamReportsInterrupted(t *testing.T) {
	// Cancel inv.Context with cli.ErrInterrupted before executeWorkerProcess opens
	// the session so openStreamSession/resolveOptionalWorker/withWorkerChannel fails
	// with a canceled context. The result must report "interrupted" and ExitInterrupted.
	isolateCLIEnv(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cli.ErrInterrupted)
	root := NewCommand()
	cmd, _, err := root.Find([]string{"worker", "exec"})
	require.NoError(t, err)
	inv := &cli.Invocation{
		Context: ctx,
		Command: cmd,
		Printer: &cli.Printer{Format: cli.FormatJSON, Out: io.Discard, Err: io.Discard},
	}
	res, code, runErr := executeWorkerProcess(inv, "worker-A", &pb.ProcessSpec{Launch: &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: []string{"true"}}}})
	require.Error(t, runErr)
	assert.Equal(t, cli.ExitInterrupted, code)
	assert.Equal(t, "interrupted", res.Message)
}
