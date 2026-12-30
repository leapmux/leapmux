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
			hub, dispatcher := &recordingHub{workers: workerRows("worker-A"), layout: state}, &creationPublicationDispatcher{}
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
			require.Equal(t, []string{"/one,two", "/three four "}, firstOpen.GetLaunch().GetAdditionalDirs())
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
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, worker)
	const branch = "\u2003topic\u00a0"
	runControl(t, "agent", "open", "--provider", "claude", "--workspace", "ws-1", "--tile", "root-1",
		"--worker", "worker-A", "--dir", "/src/app", "--checkout", branch).Data(t)
	calls := worker.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, branch, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetGitSetup().GetCheckoutBranch())
}

func TestAgentOpenDirectories(t *testing.T) {
	for _, args := range [][]string{{"--dir", " "}, {"--scratch", "--dir", "/app"}, {"--scratch", "--worktree", "new"}, {"--scratch", "--add-dir", "/other"}, {"--scratch", "--resume", "saved"}, {"--dir", "/app", "--add-dir", ""}, {"--add-dir", "/other"}, {"--dir", "/app", "--add-dir", "/app"}} {
		runControl(t, append([]string{"agent", "open"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	hub, worker := &recordingHub{workers: workerRows("worker-A"), layout: state}, &creationPublicationDispatcher{}
	startSpawnIPC(t, hub, worker)
	runControl(t, "agent", "open", "--scratch", "--provider", "claude", "--workspace", "ws-1", "--worker", "worker-A").Data(t)
	require.Len(t, worker.recorded(), 1)
	req := worker.recorded()[0].in.(*leapmuxv1.OpenAgentRequest)
	require.True(t, req.GetLaunch().GetScratch())
	require.Empty(t, req.GetLaunch().GetWorkingDir())
}

func TestAgentOpenRejectsAnExplicitlyBlankMessage(t *testing.T) {
	for _, value := range []string{"", " \t\n"} {
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		hub, worker := &recordingHub{workers: workerRows("worker-A"), layout: state}, &creationPublicationDispatcher{}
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
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, conflictingOpenDispatcher{&creationPublicationDispatcher{}})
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
		hub, dispatcher := &recordingHub{workers: workerRows("worker-A"), layout: state}, &creationPublicationDispatcher{}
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
		hub, dispatcher := &recordingHub{workers: workerRows("worker-A"), layout: state}, &creationPublicationDispatcher{}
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
	hub := &recordingHub{workers: workerRows("worker-A"), layout: state}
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

type launchDefaultsOpenDispatcher struct {
	*creationPublicationDispatcher
	providers         []*leapmuxv1.AvailableAgentProvider
	defaults          *leapmuxv1.LaunchDefaults
	roles             []*leapmuxv1.MemoryRoleView
	callerIsAgent     bool
	failAccountStore  bool
	accountStoreCalls atomic.Int32
	providerCalls     atomic.Int32
}

func (d *launchDefaultsOpenDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
		d.providerCalls.Add(1)
		writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{Providers: d.providers})
	case leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure:
		d.accountStoreCalls.Add(1)
		if d.failAccountStore {
			_ = w.SendError(int32(codes.Unavailable), "account store unavailable")
			return
		}
		writeProtoResponse(w, &leapmuxv1.GetAccountStoreResponse{
			Level: &leapmuxv1.AccountStoreLevel{
				Status:         leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY,
				LaunchDefaults: proto.CloneOf(d.defaults),
			},
			CallerIsAgent: d.callerIsAgent,
		})
	case leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure:
		writeProtoResponse(w, &leapmuxv1.ListMemoryRolesResponse{Roles: d.roles})
	default:
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, req, w)
	}
}

func TestAgentOpen_ResolvesLaunchDefaultProvider(t *testing.T) {
	both := []*leapmuxv1.AvailableAgentProvider{
		{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true},
		{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAdditionalDirs: true},
	}
	claudeOnly := []*leapmuxv1.AvailableAgentProvider{
		{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true},
	}
	defaults := &leapmuxv1.LaunchDefaults{
		NewTabs:        &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		OpenedByAgents: &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		NewAutomations: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
	}

	openWith := func(t *testing.T, disp *launchDefaultsOpenDispatcher, extra ...string) *leapmuxv1.OpenAgentRequest {
		t.Helper()
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		args := append([]string{"agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app"}, extra...)
		runControl(t, args...).Data(t)
		calls := disp.recorded()
		require.Len(t, calls, 1)
		return calls[0].in.(*leapmuxv1.OpenAgentRequest)
	}

	t.Run("agent tab prefers opened_by_agents over parent provider when installed", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: both, defaults: defaults}
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
		t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "claude-code")
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app").Data(t)
		require.Len(t, disp.recorded(), 1)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, disp.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
		assert.EqualValues(t, 1, disp.providerCalls.Load())
	})

	t.Run("agent tab falls back to parent provider when opened_by_agents provider is absent", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: claudeOnly, defaults: defaults}
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
		t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "claude-code")
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app").Data(t)
		require.Len(t, disp.recorded(), 1)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, disp.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
	})

	t.Run("human terminal tab uses new_tabs and explicit env beats new_tabs", func(t *testing.T) {
		terminalDefaults := &leapmuxv1.LaunchDefaults{
			NewTabs:        &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
			OpenedByAgents: &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		}
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: both, defaults: terminalDefaults}
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "t1")
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "terminal")
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app").Data(t)
		require.Len(t, disp.recorded(), 1)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, disp.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())

		// Exported LEAPMUX_CONTROL_AGENT_PROVIDER in a terminal tab beats new_tabs.
		disp2 := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: both, defaults: terminalDefaults}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp2)
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "t1")
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "terminal")
		t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "claude-code")
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app").Data(t)
		require.Len(t, disp2.recorded(), 1)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, disp2.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
	})

	t.Run("resume skips launch default provider", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: claudeOnly, defaults: defaults}
		req := openWith(t, disp, "--resume", "sess-1")
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, req.GetLaunch().GetAgentProvider())
		assert.Zero(t, disp.accountStoreCalls.Load(), "resume must not consult GetAccountStore")
	})

	t.Run("GetAccountStore error degrades gracefully", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: claudeOnly, defaults: defaults, failAccountStore: true}
		req := openWith(t, disp)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, req.GetLaunch().GetAgentProvider())
		assert.EqualValues(t, 1, disp.accountStoreCalls.Load())
	})

	t.Run("explicit provider, role provider, and --add-dir work with resolved provider", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: both, defaults: defaults}
		req := openWith(t, disp, "--add-dir", "/extra")
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, req.GetLaunch().GetAgentProvider())
		assert.Equal(t, []string{"/extra"}, req.GetLaunch().GetAdditionalDirs())
		assert.EqualValues(t, 1, disp.providerCalls.Load(), "providers list must be fetched at most once")

		dispExplicit := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: both, defaults: defaults}
		reqExplicit := openWith(t, dispExplicit, "--provider", "claude")
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, reqExplicit.GetLaunch().GetAgentProvider())
		assert.Zero(t, dispExplicit.accountStoreCalls.Load())

		dispRole := &launchDefaultsOpenDispatcher{
			creationPublicationDispatcher: &creationPublicationDispatcher{},
			providers:                     both,
			defaults:                      defaults,
			roles: []*leapmuxv1.MemoryRoleView{{
				RoleId: "reviewer",
				Role: &leapmuxv1.MemoryRole{
					Name:   "Reviewer",
					Agents: []*leapmuxv1.RoleAgent{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}},
				},
			}},
		}
		reqRole := openWith(t, dispRole, "--role", "Reviewer")
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, reqRole.GetLaunch().GetAgentProvider(), "role picks its own provider on Worker")
		assert.Equal(t, "reviewer", reqRole.GetLaunch().GetRoleId())
		assert.Zero(t, dispRole.providerCalls.Load(), "role with provider must not list providers or resolve launch default provider")
	})

	t.Run("agent-opened terminal tab uses opened_by_agents via CallerIsAgent", func(t *testing.T) {
		splitDefaults := &leapmuxv1.LaunchDefaults{
			NewTabs:        &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
			OpenedByAgents: &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
		}
		disp := &launchDefaultsOpenDispatcher{
			creationPublicationDispatcher: &creationPublicationDispatcher{},
			providers:                     both,
			defaults:                      splitDefaults,
			callerIsAgent:                 true,
		}
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "t-agent-term")
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "terminal")
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app").Data(t)
		require.Len(t, disp.recorded(), 1)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, disp.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
	})

	t.Run("explicit empty --provider suppresses env and launch defaults", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: claudeOnly, defaults: defaults}
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "codex")
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app", "--provider", "").Data(t)
		require.Len(t, disp.recorded(), 1)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, disp.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
		assert.Zero(t, disp.accountStoreCalls.Load())
	})

	t.Run("zero installed providers lists once and skips GetAccountStore", func(t *testing.T) {
		disp := &launchDefaultsOpenDispatcher{creationPublicationDispatcher: &creationPublicationDispatcher{}, providers: nil, defaults: defaults}
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), layout: state}, disp)
		runControl(t, "agent", "open", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", "/src/app").requireFailure(t, cli.CodeConflict)
		assert.EqualValues(t, 1, disp.providerCalls.Load(), "zero providers must not invoke ListAvailableProviders twice")
		assert.Zero(t, disp.accountStoreCalls.Load(), "zero providers must skip GetAccountStore")
	})
}
