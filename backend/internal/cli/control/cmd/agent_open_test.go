package cmd

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// The initial message travels in the creation request on both transports.
// A retry with the same request ID sends the same creation request.
func TestAgentOpenOverIPC_ARetryWithTheRequestIDRepeatsTheFirstRequest(t *testing.T) {
	for _, transport := range tabOpenTransports {
		t.Run(transport.name, func(t *testing.T) {
			state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
			hub, dispatcher := &recordingHub{workers: workerRows("worker-A"), materialized: state}, &creationPublicationDispatcher{}
			hubFlag := transport.start(t, hub, dispatcher)
			open := func(extra ...string) map[string]any {
				args := []string{
					"agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
					"--worker", "worker-A", "--dir", "/src/app", "--add-dir", "/one,two", "--add-dir", "/three four ", "--message", "Review the diff",
				}
				args = append(args, testHubArgs(hubFlag)...)
				return runControl(t, append(args, extra...)...).Data(t)
			}

			first := open("--request-id", "review-1")
			again := open("--request-id", "review-1")
			wantTab := requestScopedID("review-1", requestScopeAgentOpen, "worker-A")
			assert.Equal(t, wantTab, first["id"])
			assert.Equal(t, first, again, "the retry prints the agent of the first run")

			calls := dispatcher.recorded()
			require.Len(t, calls, 2)
			firstOpen, retriedOpen := calls[0].in.(*leapmuxv1.OpenAgentRequest), calls[1].in.(*leapmuxv1.OpenAgentRequest)
			assert.Equal(t, wantTab, firstOpen.GetCreation().GetTabId())
			require.Equal(t, []string{"/one,two", "/three four "}, firstOpen.GetAdditionalDirs())
			assert.True(t, proto.Equal(firstOpen, retriedOpen), "the retry repeats the creation exactly:\nfirst %v\nretry %v", firstOpen, retriedOpen)
			require.NotNil(t, firstOpen.InitialMessage)
			assert.Equal(t, "Review the diff", firstOpen.GetInitialMessage())
			require.NotNil(t, firstOpen.InitialMessageId)
			assert.Equal(t, requestScopedID("review-1", requestScopeAgentSend, wantTab), firstOpen.GetInitialMessageId())

			other := open("--request-id", "review-2")
			plain := open()
			again = open()
			distinct := map[any]bool{first["id"]: true, other["id"]: true, plain["id"]: true, again["id"]: true}
			assert.Len(t, distinct, 4, "another request id, or none, opens another agent")
		})
	}
}

func TestAgentOpenPreservesUnicodeCheckout(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	worker := &creationPublicationDispatcher{}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), materialized: state}, worker)
	const branch = "\u2003topic\u00a0"
	runControl(t, "agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
		"--worker", "worker-A", "--dir", "/src/app", "--checkout", branch).Data(t)
	calls := worker.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, branch, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetGitSetup().GetCheckoutBranch())
}

func TestAgentOpenDirectories(t *testing.T) {
	for _, args := range [][]string{{"--dir", " "}, {"--scratch", "--dir", "/app"}, {"--scratch", "--worktree", "new"}, {"--scratch", "--add-dir", "/other"}, {"--scratch", "--resume", "saved"}, {"--dir", "/app", "--add-dir", ""}, {"--add-dir", "/other"}, {"--dir", "/app", "--add-dir", "/app"}} {
		runControl(t, append([]string{"agent", "open"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	hub, worker := &recordingHub{workers: workerRows("worker-A"), materialized: state}, &creationPublicationDispatcher{}
	startSpawnIPC(t, hub, worker)
	runControl(t, "agent", "open", "--scratch", "--provider", "claude", "--workspace", "ws-1", "--worker", "worker-A").Data(t)
	require.Len(t, worker.recorded(), 1)
	req := worker.recorded()[0].in.(*leapmuxv1.OpenAgentRequest)
	require.True(t, req.GetScratch())
	require.Empty(t, req.GetWorkingDir())
}

func TestAgentOpenRejectsAnExplicitlyBlankMessage(t *testing.T) {
	for _, value := range []string{"", " \t\n"} {
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		hub, worker := &recordingHub{workers: workerRows("worker-A"), materialized: state}, &creationPublicationDispatcher{}
		startSpawnIPC(t, hub, worker)
		out := runControl(t, "agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
			"--worker", "worker-A", "--dir", "/src/app", "--message", value)
		failure := out.requireFailure(t, cli.CodeUsage)
		assert.Equal(t, "--message is empty", failure.Message)
		assert.Empty(t, hub.called())
		assert.Empty(t, worker.recorded())
	}
}

// conflictingOpenDispatcher refuses every OpenAgent as the Worker refuses a
// tab id that an earlier creation with other arguments took, and serves every
// other call as creationPublicationDispatcher does.
type conflictingOpenDispatcher struct {
	*creationPublicationDispatcher
}

func (d conflictingOpenDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	if r.GetMethod() == leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure {
		_ = w.SendError(int32(codes.AlreadyExists), "tab creation conflicts with an earlier creation")
		return
	}
	d.creationPublicationDispatcher.DispatchWith(ctx, caller, r, w)
}

// A conflict of `agent open --request-id` states that the request id may
// belong to a request with other arguments. A conflict without a request id
// states no such cause.
func TestAgentOpenOverIPC_AConflictStatesTheCauseThatTheRequestIDGives(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), materialized: state}, conflictingOpenDispatcher{&creationPublicationDispatcher{}})
	open := func(extra ...string) cliFailure {
		return runControl(t, append([]string{
			"agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
			"--worker", "worker-A", "--dir", "/src/app",
		}, extra...)...).requireFailure(t, cli.CodeConflict)
	}

	f := open("--request-id", "review-1")
	assert.Contains(t, f.Message, "conflicts with an earlier creation")
	require.NotEmpty(t, f.Hints)
	assert.Contains(t, f.Hints[len(f.Hints)-1], `--request-id "review-1"`)

	for _, hint := range open().Hints {
		assert.NotContains(t, hint, "--request-id", "without a request id the conflict has another cause")
	}
}

func TestAgentOpenOverIPC_SetsDeterministicInitialMessageID(t *testing.T) {
	t.Run("with initial message and request-id sets deterministic initial_message_id", func(t *testing.T) {
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		hub, dispatcher := &recordingHub{workers: workerRows("worker-A"), materialized: state}, &creationPublicationDispatcher{}
		startSpawnIPC(t, hub, dispatcher)

		data := runControl(t,
			"agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
			"--worker", "worker-A", "--dir", "/src/app", "--message", "Run tests", "--request-id", "open-msg-1",
		).Data(t)

		wantTab := requestScopedID("open-msg-1", requestScopeAgentOpen, "worker-A")
		assert.Equal(t, wantTab, data["id"])

		calls := dispatcher.recorded()
		require.Len(t, calls, 1)
		req := calls[0].in.(*leapmuxv1.OpenAgentRequest)
		require.NotNil(t, req.InitialMessage)
		assert.Equal(t, "Run tests", req.GetInitialMessage())
		require.NotNil(t, req.InitialMessageId)
		assert.Equal(t, requestScopedID("open-msg-1", requestScopeAgentSend, wantTab), req.GetInitialMessageId())
	})

	t.Run("without initial message leaves initial_message_id nil even when request-id is set", func(t *testing.T) {
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		hub, dispatcher := &recordingHub{workers: workerRows("worker-A"), materialized: state}, &creationPublicationDispatcher{}
		startSpawnIPC(t, hub, dispatcher)

		data := runControl(t,
			"agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
			"--worker", "worker-A", "--dir", "/src/app", "--request-id", "open-nomsg-1",
		).Data(t)

		wantTab := requestScopedID("open-nomsg-1", requestScopeAgentOpen, "worker-A")
		assert.Equal(t, wantTab, data["id"])

		calls := dispatcher.recorded()
		require.Len(t, calls, 1)
		req := calls[0].in.(*leapmuxv1.OpenAgentRequest)
		assert.Nil(t, req.InitialMessage)
		assert.Nil(t, req.InitialMessageId)
	})
}

type directoryStartupDispatcher struct {
	*creationPublicationDispatcher
	statusReads atomic.Int32
	inputCalls  atomic.Int32
	startupErr  string
}

func (d *directoryStartupDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var list leapmuxv1.ListAgentsRequest
		if err := proto.Unmarshal(req.GetPayload(), &list); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		reads := d.statusReads.Add(1)
		info := &leapmuxv1.AgentInfo{Id: list.GetTabIds()[0], Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTING}
		if reads > 1 {
			info.Status = leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED
			info.StartupError = d.startupErr
		}
		writeProtoResponse(w, &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{info}})
	case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
		d.inputCalls.Add(1)
		writeProtoResponse(w, &leapmuxv1.EnqueueAgentInputResponse{})
	default:
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, req, w)
	}
}

func TestAgentOpenReportsDirectoryStartupRefusalWithoutWait(t *testing.T) {
	const refusal = "the provider did not negotiate additional directories"
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{workers: workerRows("worker-A"), materialized: state}
	worker := &directoryStartupDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, startupErr: refusal}
	startSpawnIPC(t, hub, worker)
	attachment := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(attachment, []byte("attachment"), 0o600))

	failure := runControl(t, "agent", "open", "--provider", "claude", "--workspace", "ws-1",
		"--worker", "worker-A", "--dir", "/work", "--add-dir", "/other", "--request-id", "refused",
		"--message", "Do not send this", "--attach", attachment).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, failure.Message, refusal)
	require.NotNil(t, failure.Receipt)
	assert.Contains(t, failure.Receipt.QueryCommand, requestScopedID("refused", requestScopeAgentOpen, "worker-A"))
	assert.EqualValues(t, 2, worker.statusReads.Load())
	assert.Zero(t, worker.inputCalls.Load())
	require.Len(t, worker.recorded(), 1)
	assert.Nil(t, worker.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).InitialMessage)
}
