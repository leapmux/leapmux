package service

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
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
	t.Parallel()
	svc, d, _ := setupTestService(t)
	owner := userid.MustNew("user-1")
	for _, probe := range developmentProbes {
		require.True(t, rpcaccess.MetadataOnlyLogging(probe.method))
		for _, caller := range []channel.Caller{{}, channel.LocalAgentCaller(userid.MustNew("other"))} {
			w := newTestWriter()
			dispatchTestRequest(d, t.Context(), caller, &pb.InnerRpcRequest{Method: probe.method}, w)
			require.Len(t, w.rejections(), 1)
		}
		w := newTestWriter()
		dispatchTestRequest(d, t.Context(), channel.LocalAgentCaller(owner), &pb.InnerRpcRequest{
			Method: probe.method, Payload: []byte{0xff},
		}, w)
		rejections := w.rejections()
		require.Len(t, rejections, 1, probe.method)
		require.Equal(t, codeInvalidArgument, rejections[0].code, probe.method)
		require.Equal(t, "invalid request", rejections[0].message, probe.method)
	}

	repo, err := filepath.EvalSymlinks(testutil.NewGitRepo(t))
	require.NoError(t, err)
	commitTrackedFile(t, repo, "tracked content")
	const agentID = "development-agent"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: agentID, WorkingDir: repo, AgentProvider: pb.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	const untracked = "private-input"
	require.NoError(t, os.WriteFile(filepath.Join(repo, untracked), []byte("candidate input"), 0600))
	inputs := &pb.WorktreeInputs{
		Dir: repo, Selectors: []string{"branch:main"}, Base: "main",
		Working: true, IncludeUntracked: []string{untracked},
	}
	preview := &pb.PreviewIntegrationRequest{Inputs: inputs}
	const (
		gitRead  = pb.Scope_SCOPE_GIT_READ
		fileRead = pb.Scope_SCOPE_FILE_READ
		exec     = pb.Scope_SCOPE_WORKER_EXEC
	)
	readOnly := authscope.MustNew(gitRead, fileRead, pb.Scope_SCOPE_AGENT_READ)
	previewWriter := newTestWriter()
	dispatchScoped(d, readOnly, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, preview, previewWriter)
	requireOK(t, previewWriter)
	var snapshot pb.PreviewIntegrationResponse
	require.NoError(t, proto.Unmarshal(previewWriter.responses[0].GetPayload(), &snapshot))
	require.NotEmpty(t, snapshot.Id)

	run := &pb.VerificationRun{
		Source: svc.WorkerID, Targets: []string{svc.WorkerID}, SnapshotId: snapshot.Id, SnapshotSelector: snapshot.Id,
		RequestId: "development-access", Command: &pb.VerifyCommand{Argv: []string{"git", "--version"}},
	}
	reserve := &pb.VerifyIntegrationRequest{Action: "reserve", Run: run}
	reserveWriter := newTestWriter()
	dispatchScoped(d, authscope.MustNew(gitRead, fileRead, exec), rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, reserve, reserveWriter)
	requireOK(t, reserveWriter)
	var reservation pb.VerifyIntegrationResponse
	require.NoError(t, proto.Unmarshal(reserveWriter.responses[0].GetPayload(), &reservation))
	runID := reservation.GetRun().GetId()
	require.NotEmpty(t, runID)
	record := &pb.VerifyIntegrationRequest{
		Action: "record", Id: runID, Target: svc.WorkerID, Observation: &pb.TargetResult{State: "submitting"},
	}
	lookup := &pb.VerifyIntegrationRequest{
		Action: "lookup", Run: &pb.VerificationRun{
			Source: svc.WorkerID, SnapshotSelector: snapshot.Id, RequestId: run.RequestId, Command: run.Command,
		},
	}
	export := &pb.InspectIntegrationRequest{Id: snapshot.Id, ExportPack: true}
	exportWriter := newTestWriter()
	dispatchScoped(d, readOnly, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, export, exportWriter)
	requireOK(t, exportWriter)
	var pack pb.InspectIntegrationResponse
	require.NoError(t, proto.Unmarshal(exportWriter.responses[0].GetPayload(), &pack))
	require.NotEmpty(t, pack.Chunk)
	inspectRun := &pb.InspectIntegrationRequest{Id: runID}
	inspectWriter := newTestWriter()
	dispatchScoped(d, authscope.MustNew(gitRead, fileRead, exec), rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, inspectRun, inspectWriter)
	requireOK(t, inspectWriter)
	var inspection pb.InspectIntegrationResponse
	require.NoError(t, proto.Unmarshal(inspectWriter.responses[0].GetPayload(), &inspection))
	require.Equal(t, runID, inspection.GetRun().GetId())

	for _, test := range []struct {
		name, method string
		request      proto.Message
		grant        authscope.ScopeSet
		missing      string
	}{
		{"read-only execute", rpc.WorkerDevelopmentServiceExecuteProcessProcedure,
			&pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{Launch: &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: []string{"git", "--version"}}}}}, readOnly, "worker:exec"},
		{"read-only upload", rpc.WorkerDevelopmentServiceUploadFilesProcedure,
			&pb.UploadFilesRequest{Open: &pb.TransferOptions{Path: filepath.Join(repo, "upload"), DryRun: true}}, readOnly, "file:write"},
		{"capture without file read", rpc.WorkerDevelopmentServicePreviewIntegrationProcedure,
			preview, authscope.MustNew(gitRead), "file:read"},
		{"compare included files without file read", rpc.WorkerDevelopmentServiceCompareWorktreesProcedure,
			&pb.CompareWorktreesRequest{Inputs: inputs}, authscope.MustNew(gitRead), "file:read"},
		{"export without file read", rpc.WorkerDevelopmentServiceInspectIntegrationProcedure,
			export, authscope.MustNew(gitRead), "file:read"},
		{"inspect run without execution", rpc.WorkerDevelopmentServiceInspectIntegrationProcedure,
			inspectRun, readOnly, "worker:exec"},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newTestWriter()
			dispatchScoped(d, test.grant, test.method, test.request, w)
			rejections := w.rejections()
			require.Len(t, rejections, 1)
			require.Equal(t, codePermissionDenied, rejections[0].code)
			require.Contains(t, rejections[0].message, test.missing)
		})
	}
	for _, req := range []*pb.VerifyIntegrationRequest{reserve, record, lookup} {
		for _, grant := range []struct {
			scope   pb.Scope
			missing string
		}{{gitRead, "file:read"}, {fileRead, "git:read"}} {
			t.Run(req.Action+" without "+grant.missing, func(t *testing.T) {
				w := newTestWriter()
				dispatchScoped(d, authscope.MustNew(exec, grant.scope), rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, req, w)
				require.Len(t, w.errors, 1)
				require.Equal(t, codePermissionDenied, w.errors[0].code)
				require.Contains(t, w.errors[0].message, grant.missing)
			})
		}
	}

	for _, test := range []struct {
		name  string
		grant authscope.ScopeSet
		want  []string
	}{
		{"redacts agent IDs without agent read", authscope.MustNew(gitRead, fileRead), nil},
		{"includes agent IDs with agent read", readOnly, []string{agentID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newTestWriter()
			dispatchScoped(d, test.grant, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: repo, Base: "main", Selectors: []string{"branch:main"}}}, w)
			requireOK(t, w)
			var comparison pb.CompareWorktreesResponse
			require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &comparison))
			require.Len(t, comparison.Checkouts, 1)
			require.Equal(t, test.want, comparison.Checkouts[0].Agents)
		})
	}
}

func TestDevelopmentPayloadLogs(t *testing.T) {
	_, d, _ := setupTestService(t)
	logs := testutil.CaptureDefaultLogger(t)
	const fileName = "private-filename"
	const content = "private-content"
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, fileName)
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	const method = rpc.WorkerDevelopmentServiceDownloadFilesProcedure
	open := &pb.DownloadFilesRequest{Open: &pb.TransferOptions{Path: path}}
	w := newTestWriter()
	dispatch(d, method, open, w)
	requireOK(t, w)
	var res pb.DownloadFilesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &res))
	w = newTestWriter()
	dispatch(d, method, &pb.DownloadFilesRequest{Id: res.Id}, w)
	requireOK(t, w)
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &res))
	require.Equal(t, content, string(res.Chunk))

	open.Open.Path += "-missing"
	w = newTestWriter()
	dispatch(d, method, open, w)
	require.Len(t, w.errors, 1)
	require.Equal(t, codeNotFound, w.errors[0].code)
	require.Contains(t, w.errors[0].message, fileName+"-missing")

	log := logs.String()
	require.Contains(t, log, `msg="private request" method=`+method)
	require.Equal(t, 2, strings.Count(log, `msg="private response" method=`+method+" status=OK bytes="))
	require.NotContains(t, log, content)
	require.NotContains(t, log, base64.StdEncoding.EncodeToString([]byte(content)))
	require.NotContains(t, log, fileName)
}

func TestDevelopmentProcessReadFixture(t *testing.T) {
	if os.Getenv("LEAPMUX_PROCESS_READ_FIXTURE") != "1" {
		return
	}
	if _, err := os.Stdout.WriteString("output tail"); err != nil {
		os.Exit(1)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

type refuseBindStreamWriter struct {
	*testResponseWriter
}

func (w *refuseBindStreamWriter) BindStream(channel.StreamController) (func(), bool) {
	return nil, false
}

// backpressuredExecWriter accepts the first frame, then holds each later frame
// until its context ends, as a transport with a full send gate does.
type backpressuredExecWriter struct {
	*testResponseWriter
	accepted atomic.Bool
	waiting  chan struct{}
	unblock  chan struct{}
}

func (w *backpressuredExecWriter) SendStream(ctx context.Context, msg *pb.InnerStreamMessage) error {
	if w.accepted.CompareAndSwap(false, true) || msg.GetEnd() {
		return w.testResponseWriter.SendStream(ctx, msg)
	}
	select {
	case w.waiting <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.unblock:
		return errors.New("the test ended before the send was withdrawn")
	}
}

func TestDevelopmentExecuteProcessStream(t *testing.T) {
	t.Parallel()
	_, dispatcher, _ := setupTestService(t)
	owner := userid.MustNew("user-1")
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure

	for _, route := range []string{"direct", "local IPC", "relay"} {
		t.Run(route, func(t *testing.T) {
			ctx := testutil.WallClockContext(t)
			caller := channel.LocalIPCCaller(owner)
			switch route {
			case "direct":
				caller = channel.LocalAgentCaller(owner)
				caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
			case "relay":
				caller.Origin = channel.CallerOriginRelay
				caller.RelayWorkerID = "relay-worker"
				caller.SourceTabID = "source-tab"
			}
			body, err := proto.Marshal(&pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
				Launch: &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: []string{os.Args[0], "-test.run=^TestDevelopmentProcessReadFixture$"}}},
				Env:    []string{"LEAPMUX_PROCESS_READ_FIXTURE=1"},
				Stdin:  true,
			}})
			require.NoError(t, err)

			w := newTestWriter()
			done := make(chan struct{})
			go func() {
				defer close(done)
				dispatchTestRequest(dispatcher, ctx, caller, &pb.InnerRpcRequest{Method: method, Payload: body}, w)
			}()

			// Wait for ProcessStarted and Stdout ("output tail"), then close stdin with Eof: true.
			testutil.RequireEventually(t, func() bool {
				for _, m := range w.streamsSnapshot() {
					var ev pb.ExecuteProcessEvent
					if proto.Unmarshal(m.GetPayload(), &ev) == nil && string(ev.GetStdout()) == "output tail" {
						return true
					}
				}
				return false
			})

			eofPayload, err := proto.Marshal(&pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Eof: true}},
			})
			require.NoError(t, err)
			w.deliverStreamRequest(eofPayload, false)

			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("streaming ExecuteProcess handler did not finish")
			}

			frames := w.streamsSnapshot()
			require.GreaterOrEqual(t, len(frames), 3)
			var first pb.ExecuteProcessEvent
			require.NoError(t, proto.Unmarshal(frames[0].GetPayload(), &first))
			require.NotNil(t, first.GetStarted())

			var stdout strings.Builder
			var exited *pb.ProcessExited
			for _, m := range frames {
				require.Nil(t, m.GetError())
				if len(m.GetPayload()) == 0 {
					continue
				}
				var ev pb.ExecuteProcessEvent
				require.NoError(t, proto.Unmarshal(m.GetPayload(), &ev))
				stdout.Write(ev.GetStdout())
				if ex := ev.GetExited(); ex != nil {
					require.True(t, m.GetEnd())
					exited = ex
				}
			}
			require.Equal(t, "output tail", stdout.String())
			require.NotNil(t, exited)
			require.Empty(t, exited.Failure)
			require.NotNil(t, exited.ExitCode)
			require.Zero(t, exited.GetExitCode())
		})
	}

	t.Run("a cancellation withdraws a blocked output frame", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		body, err := proto.Marshal(&pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
			Launch: &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: []string{os.Args[0], "-test.run=^TestDevelopmentProcessReadFixture$"}}},
			Env:    []string{"LEAPMUX_PROCESS_READ_FIXTURE=1"},
			Stdin:  true,
		}})
		require.NoError(t, err)
		w := &backpressuredExecWriter{
			testResponseWriter: newTestWriter(),
			waiting:            make(chan struct{}, 1),
			unblock:            make(chan struct{}),
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			dispatchTestRequest(dispatcher, ctx, channel.LocalIPCCaller(owner), &pb.InnerRpcRequest{Method: method, Payload: body}, w)
		}()
		// Release the handler even when the send ignores the cancellation.
		defer func() { close(w.unblock); <-done }()
		testutil.Receive(t, w.waiting, "a blocked output frame")
		w.deliverStreamRequest(nil, true)
		testutil.Receive(t, done, "the handler to return after the cancellation")
	})

	t.Run("BindStream refusal fails cleanly", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		body, err := proto.Marshal(&pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
			Launch: &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: []string{os.Args[0], "-test.run=^TestDevelopmentProcessReadFixture$"}}},
			Env:    []string{"LEAPMUX_PROCESS_READ_FIXTURE=1"},
		}})
		require.NoError(t, err)
		w := &refuseBindStreamWriter{testResponseWriter: newTestWriter()}
		dispatchTestRequest(dispatcher, ctx, channel.LocalIPCCaller(owner), &pb.InnerRpcRequest{Method: method, Payload: body}, w)
		rejections := w.rejections()
		require.Len(t, rejections, 1)
		require.EqualValues(t, codes.FailedPrecondition, rejections[0].code)
		require.Contains(t, rejections[0].message, "stream binding unavailable")
	})
}

func TestTerminalExecutionGrants(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	for _, tc := range []struct {
		scope         pb.Scope
		exec, control bool
	}{
		{pb.Scope_SCOPE_TERMINAL_WRITE, true, true},
		{pb.Scope_SCOPE_TERMINAL_READ, false, false},
		{pb.Scope_SCOPE_WORKER_EXEC, true, false},
	} {
		t.Run(tc.scope.String(), func(t *testing.T) {
			grant := authscope.MustNew(tc.scope).Close()
			w := newTestWriter()
			dispatchScoped(d, grant, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, &pb.VerifyIntegrationRequest{Action: "preflight"}, w)
			if tc.exec {
				requireOK(t, w)
			} else {
				require.Len(t, w.errors, 1)
				require.Equal(t, codePermissionDenied, w.errors[0].code)
			}
			w = newTestWriter()
			dispatchScoped(d, grant, rpc.WorkerDevelopmentServiceExecuteProcessProcedure, &pb.ExecuteProcessRequest{}, w)
			rejections := w.rejections()
			require.Len(t, rejections, 1)
			if tc.exec {
				require.EqualValues(t, codes.InvalidArgument, rejections[0].code)
			} else {
				require.Equal(t, codePermissionDenied, rejections[0].code)
			}
			w = newTestWriter()
			dispatchScoped(d, grant, rpc.WorkerTerminalServiceSendInputProcedure, &pb.SendInputRequest{TerminalId: "missing", Data: []byte("ls")}, w)
			require.Len(t, w.errors, 1)
			require.Equal(t, tc.control, w.errors[0].code != codePermissionDenied)
		})
	}
}

func TestSendDevelopmentErrorMapsContextCanceled(t *testing.T) {
	t.Parallel()
	w := newTestWriter()
	sendDevelopmentError(w, "execute process", context.Canceled)
	require.Len(t, w.errors, 1)
	require.EqualValues(t, codes.Canceled, w.errors[0].code)
}
