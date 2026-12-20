package service

import (
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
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
		require.Len(t, w.errors, 1, probe.method)
		require.Equal(t, codeInvalidArgument, w.errors[0].code, probe.method)
		require.Equal(t, "invalid request", w.errors[0].message, probe.method)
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
		RequestId: "development-access", Command: &pb.ProcessSpec{Argv: []string{"git", "--version"}},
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
			&pb.ExecuteProcessRequest{Start: run.Command}, readOnly, "worker:exec"},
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
			require.Len(t, w.errors, 1)
			require.Equal(t, codePermissionDenied, w.errors[0].code)
			require.Contains(t, w.errors[0].message, test.missing)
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

type blockedProcessResponse struct {
	*testResponseWriter
	started chan struct{}
	release <-chan struct{}
}

func (w blockedProcessResponse) SendResponse(response *pb.InnerRpcResponse) error {
	close(w.started)
	<-w.release
	return w.testResponseWriter.SendResponse(response)
}

func TestDevelopmentRejectsOverlappingProcessReads(t *testing.T) {
	t.Parallel()
	_, dispatcher, _ := setupTestService(t)
	owner := userid.MustNew("user-1")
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
			const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
			request := func(r *pb.ExecuteProcessRequest) *pb.InnerRpcRequest {
				body, err := proto.Marshal(r)
				require.NoError(t, err)
				return &pb.InnerRpcRequest{Method: method, Payload: body}
			}
			call := func(r *pb.InnerRpcRequest, writer channel.ResponseWriter) {
				dispatchTestRequest(dispatcher, ctx, caller, r, writer)
			}
			response := func(writer *testResponseWriter) *pb.ExecuteProcessResponse {
				requireOK(t, writer)
				out := new(pb.ExecuteProcessResponse)
				require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), out))
				return out
			}
			start := newTestWriter()
			call(request(&pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
				Argv: []string{os.Args[0], "-test.run=^TestDevelopmentProcessReadFixture$"},
				Env:  []string{"LEAPMUX_PROCESS_READ_FIXTURE=1"}, Stdin: true,
			}}), start)
			id := response(start).Id
			read := request(&pb.ExecuteProcessRequest{Id: id})
			release := make(chan struct{})
			done := make(chan struct{})
			first := blockedProcessResponse{testResponseWriter: newTestWriter(), started: make(chan struct{}), release: release}
			defer func() {
				if release != nil {
					close(release)
				}
			}()
			go func() {
				defer close(done)
				call(read, first)
			}()
			select {
			case <-first.started:
			case <-ctx.Done():
				t.Fatal("first output response did not reach the sender")
			}
			eof := newTestWriter()
			call(request(&pb.ExecuteProcessRequest{Id: id, Eof: true}), eof)
			require.Empty(t, response(eof).Failure)

			second := newTestWriter()
			call(read, second)
			require.Len(t, second.errors, 1, "a concurrent reader consumed a process response")
			require.EqualValues(t, codes.FailedPrecondition, second.errors[0].code)
			require.Contains(t, second.errors[0].message, "invalid process output token")
			close(release)
			release = nil
			<-done
			tail := response(first.testResponseWriter)
			require.Equal(t, "output tail", string(tail.Stdout))
			require.NotEmpty(t, tail.NextReadToken)

			last := newTestWriter()
			call(request(&pb.ExecuteProcessRequest{Id: id, ReadToken: tail.NextReadToken}), last)
			exit := response(last)
			require.Empty(t, exit.NextReadToken)
			require.Empty(t, exit.Failure)
			require.NotNil(t, exit.ExitCode)
			require.Zero(t, exit.GetExitCode())
		})
	}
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
			dispatchScoped(d, grant, rpc.WorkerDevelopmentServiceExecuteProcessProcedure, &pb.ExecuteProcessRequest{Id: "missing"}, w)
			require.Len(t, w.errors, 1)
			if tc.exec {
				require.EqualValues(t, codes.NotFound, w.errors[0].code)
			} else {
				require.Equal(t, codePermissionDenied, w.errors[0].code)
			}
			w = newTestWriter()
			dispatchScoped(d, grant, rpc.WorkerTerminalServiceSendInputProcedure, &pb.SendInputRequest{TerminalId: "missing", Data: []byte("ls")}, w)
			require.Len(t, w.errors, 1)
			require.Equal(t, tc.control, w.errors[0].code != codePermissionDenied)
		})
	}
}
