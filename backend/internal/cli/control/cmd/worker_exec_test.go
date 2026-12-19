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
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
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
				code = cli.CodeWorkerOffline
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
			require.Equal(t, 7, out.Code, out.Stderr)
			require.Equal(t, []byte{255, 0, 'a'}, []byte(out.Stdout))
			require.Equal(t, []byte{0, 255, 'b'}, []byte(out.Stderr))
			data, err := os.ReadFile(status)
			require.NoError(t, err)
			require.Contains(t, string(data), notice)
		})
	}
}
