package cmd

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestGlobalSsh_FlagConflictsAndPrecedence(t *testing.T) {
	gw := newDefaultGateway("wrk-local-1", "Local GW", true, &leapmuxv1.SshHost{
		Id:       "ssh-1",
		WorkerId: "wrk-ssh-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	})
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-ssh-1", Online: true})
	h.tabs = []*leapmuxv1.WorkspaceTab{
		{
			WorkspaceId: "ws-1",
			WorkerId:    "wrk-local-1",
			Tab:         &leapmuxv1.TabIdent{TabId: "tab-local", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		},
		{
			WorkspaceId: "ws-1",
			WorkerId:    "wrk-ssh-1",
			Tab:         &leapmuxv1.TabIdent{TabId: "tab-ssh", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		},
	}
	h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}
	hubURL := h.url

	t.Run("rejects empty --ssh and conflicting --ssh with --worker", func(t *testing.T) {
		runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "  ").requireFailure(t, cli.CodeUsage)
		runControl(t, "tab", "list", "--hub", hubURL, "--worker", "ssh:").requireFailure(t, cli.CodeUsage)
		runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-box", "--worker", "wrk-local-1").requireFailure(t, cli.CodeUsage)
		runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-box", "--worker", "ssh:other-box").requireFailure(t, cli.CodeUsage)
	})

	t.Run("accepts matching --ssh and --worker ssh:<target> and filters tab list", func(t *testing.T) {
		data := runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-box", "--worker", "ssh:gpu-box").Data(t)
		tabs := data["tabs"].([]any)
		require.Len(t, tabs, 1)
		assert.Equal(t, "tab-ssh", tabs[0].(map[string]any)["id"])
	})

	t.Run("filters tab list and terminal list with --ssh alone and with --via-worker", func(t *testing.T) {
		tabData := runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-box").Data(t)
		tabs := tabData["tabs"].([]any)
		require.Len(t, tabs, 1)
		assert.Equal(t, "tab-ssh", tabs[0].(map[string]any)["id"])

		viaTabData := runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-box", "--via-worker", "wrk-local-1").Data(t)
		viaTabs := viaTabData["tabs"].([]any)
		require.Len(t, viaTabs, 1)
		assert.Equal(t, "tab-ssh", viaTabs[0].(map[string]any)["id"])

		termData := runControl(t, "terminal", "list", "--hub", hubURL, "--ssh", "gpu-box").Data(t)
		terms := termData["terminals"].([]any)
		require.Len(t, terms, 1)
		assert.Equal(t, "tab-ssh", terms[0].(map[string]any)["id"])
	})

	t.Run("explicit --worker overrides ambient context.json ssh and LEAPMUX_SSH", func(t *testing.T) {
		require.NoError(t, control.SaveContext(control.ContextConfig{SSH: "gpu-box"}))
		t.Cleanup(func() { _ = control.ClearContext() })
		t.Setenv("LEAPMUX_SSH", "gpu-box")

		data := runControl(t, "tab", "list", "--hub", hubURL, "--worker", "wrk-local-1").Data(t)
		tabs := data["tabs"].([]any)
		require.Len(t, tabs, 1)
		assert.Equal(t, "tab-local", tabs[0].(map[string]any)["id"])
	})

	t.Run("git status requires --dir before dialing when --ssh or LEAPMUX_SSH is active", func(t *testing.T) {
		gw.mu.Lock()
		gw.ensureCalls = 0
		gw.mu.Unlock()
		f := runControl(t, "git", "status", "--hub", hubURL, "--ssh", "brand-new-box").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--dir is required")
		gw.mu.Lock()
		assert.Zero(t, gw.ensureCalls, "missing --dir must fail before bootstrapping SSH")
		gw.mu.Unlock()
	})

	t.Run("rpc worker procedure accepts --ssh without requiring --worker", func(t *testing.T) {
		// Worker procedure without --worker or --ssh still fails with usage.
		f := runControl(t, "rpc", "WorkerSystemService/Ping", "--hub", hubURL).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "needs --worker")

		// Passing --ssh passes rpcWorkerInput validation and reaches worker preflight.
		out := runControl(t, "rpc", "WorkerSystemService/Ping", "--hub", hubURL, "--ssh", "gpu-box")
		assert.NotEqual(t, cli.ExitUsage, out.Code, "rpc with --ssh must not fail with usage error")
	})
}

func TestGlobalSsh_SessionTimedDoesNotCopyCleanupAndDefaultWorkspaceUsesEphemeral(t *testing.T) {
	isolateCLIEnv(t)
	require.NoError(t, control.SaveContext(control.ContextConfig{Workspace: "ws-persistent-saved"}))

	var cleaned atomic.Int32
	parentCtx, parentCancel := context.WithCancel(t.Context())
	parent := &session{
		ctx:                  parentCtx,
		cancel:               parentCancel,
		located:              newLocatedTabCache(),
		sshWorkerID:          "wrk-ephem-1",
		targetIntent:         workerTargetIntent{source: targetSourceExplicitSshFlag, value: "gpu-box"},
		targetIntentSet:      true,
		ephemeral:            true,
		ephemeralWorkspaceID: "ws-ephem-42",
		cleanup:              wrapCleanupOnce(func() error { cleaned.Add(1); return nil }),
	}

	child := parent.timed()
	assert.Equal(t, "wrk-ephem-1", child.sshWorkerID)
	assert.True(t, child.ephemeral)
	assert.Equal(t, "ws-ephem-42", child.ephemeralWorkspaceID)
	assert.Nil(t, child.cleanup, "session.timed must not copy cleanup")

	// Closing child must not run parent's cleanup.
	child.Close()
	assert.Zero(t, cleaned.Load())

	// defaultWorkspaceID must return ephemeralWorkspaceID and ignore persistent context.json.
	wsID, err := parent.defaultWorkspaceID()
	require.NoError(t, err)
	assert.Equal(t, "ws-ephem-42", wsID)

	// Closing parent runs cleanup exactly once.
	parent.Close()
	parent.Close()
	assert.Equal(t, int32(1), cleaned.Load())
}

func TestGlobalSsh_StandaloneRefusalsAndDistributedFailFast(t *testing.T) {
	t.Run("no hub refuses persistent-only commands with actionable hint", func(t *testing.T) {
		isolateCLIEnv(t)

		fAgent := runControl(t, "agent", "open", "--ssh", "gpu-box").requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, fAgent.Message, "requires a running Hub")
		require.NotEmpty(t, fAgent.Hints)
		assert.Contains(t, fAgent.Hints[0], "--wait")
		assert.Contains(t, fAgent.Hints[0], "leapmux up")

		fTerm := runControl(t, "terminal", "open", "--ssh", "gpu-box").requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, fTerm.Message, "requires a running Hub")
		require.NotEmpty(t, fTerm.Hints)
		assert.Contains(t, fTerm.Hints[0], "--wait")

		fFileOpen := runControl(t, "file", "open", "/etc/hosts", "--ssh", "gpu-box").requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, fFileOpen.Message, "requires a running Hub")
		require.NotEmpty(t, fFileOpen.Hints)
		assert.Contains(t, fFileOpen.Hints[0], "leapmux up")
	})

	t.Run("zero-gateway hub fails fast for stateful non-wait command when host is offline", func(t *testing.T) {
		h := startSshGatewayHarness(t, nil, &leapmuxv1.Worker{Id: "wrk-dist-offline", Online: false})

		f := runControl(t, "agent", "open", "--hub", h.url, "--ssh", "gpu-box").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "no online SSH-capable gateway Worker is available")
		require.NotEmpty(t, f.Hints)
		assert.Contains(t, f.Hints[0], "leapmux ssh bridge gpu-box")
		assert.Contains(t, f.Hints[0], "--wait")
		assert.Contains(t, f.Hints[0], "--transport direct")
	})

	t.Run("zero-gateway hub reuses already-online linked worker from local ssh-hosts.json", func(t *testing.T) {
		h := startSshGatewayHarness(t, nil, &leapmuxv1.Worker{Id: "wrk-dist-online", Online: true})
		h.tabs = []*leapmuxv1.WorkspaceTab{
			{
				WorkspaceId: "ws-1",
				WorkerId:    "wrk-dist-online",
				Tab:         &leapmuxv1.TabIdent{TabId: "tab-dist", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
		}
		h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}

		st, err := control.DefaultLocalSshHostStore()
		require.NoError(t, err)
		saved, err := st.Upsert(h.url, hubChannelUser, &leapmuxv1.SshHostConfig{Target: "gpu-dist"})
		require.NoError(t, err)
		require.NoError(t, st.SetWorkerID(h.url, hubChannelUser, saved.GetId(), "wrk-dist-online"))

		data := runControl(t, "tab", "list", "--hub", h.url, "--ssh", "gpu-dist").Data(t)
		tabs := data["tabs"].([]any)
		require.Len(t, tabs, 1)
		assert.Equal(t, "tab-dist", tabs[0].(map[string]any)["id"])
	})
}

func TestGlobalSsh_CommandAllowsTemporarySshMatrix(t *testing.T) {
	root := NewCommand()
	check := func(args []string, wantAllowed, wantWaitHint bool) {
		t.Helper()
		cmd, posArgs, err := root.Find(args)
		require.NoError(t, err, "args=%v", args)
		// Parse flags so --wait is reflected on cmd.Flags().
		var cleanArgs []string
		for _, a := range posArgs {
			if a == "--wait" {
				require.NoError(t, cmd.Flags().Set("wait", "true"))
				continue
			}
			cleanArgs = append(cleanArgs, a)
		}
		inv := &cli.Invocation{Command: cmd, Args: cleanArgs}
		allowed, waitHint := commandAllowsTemporarySsh(inv)
		assert.Equal(t, wantAllowed, allowed, "allowed mismatch for %v", args)
		assert.Equal(t, wantWaitHint, waitHint, "waitHint mismatch for %v", args)
		if f := cmd.Flags().Lookup("wait"); f != nil {
			_ = f.Value.Set("false")
			f.Changed = false
		}
	}

	check([]string{"file", "list"}, true, false)
	check([]string{"file", "read", "/etc/hosts"}, true, false)
	check([]string{"file", "open", "/etc/hosts"}, false, false)
	check([]string{"git", "status"}, true, false)
	check([]string{"worktree", "list"}, true, false)
	for _, verb := range []string{"preview", "verify", "status", "cancel", "forget"} {
		check([]string{"worktree", verb}, false, false)
	}
	check([]string{"tunnel", "forward", "8080:127.0.0.1:8080"}, true, false)
	check([]string{"skill", "list"}, true, false)
	check([]string{"worker", "info"}, true, false)
	check([]string{"worker", "ping"}, true, false)
	check([]string{"worker", "deregister", "w1"}, false, false)
	check([]string{"rpc", "WorkerSystemService/Ping"}, true, false)
	check([]string{"rpc", "WorkspaceService/ListWorkspaces"}, false, false)
	check([]string{"agent", "providers"}, true, false)
	check([]string{"agent", "search", "needle"}, true, false)
	check([]string{"agent", "open"}, false, true)
	check([]string{"agent", "open", "--wait"}, true, false)
	check([]string{"terminal", "shells"}, true, false)
	check([]string{"terminal", "open"}, false, true)
	check([]string{"terminal", "open", "--wait"}, true, false)
	check([]string{"workspace", "create", "demo"}, false, false)
}

func TestGlobalSsh_InsideTabResolvesReadOnlyAndNeverCallsEnsure(t *testing.T) {
	isolateCLIEnv(t)
	h := &recordingHub{
		tabs: []*leapmuxv1.WorkspaceTab{
			{
				WorkspaceId: "ws-1",
				WorkerId:    "wrk-local",
				Tab:         &leapmuxv1.TabIdent{TabId: "tab-local", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
			{
				WorkspaceId: "ws-1",
				WorkerId:    "wrk-ssh-connected",
				Tab:         &leapmuxv1.TabIdent{TabId: "tab-ssh", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
		},
	}
	startSpawnIPC(t, h, nil)

	// Without ListSshHosts support on the tab's Hub relay, --ssh inside a tab
	// fails cleanly and never calls EnsureSshHost or starts local SSH.
	out := runControl(t, "tab", "list", "--ssh", "gpu-box")
	assert.NotEqual(t, cli.ExitOK, out.Code)
	for _, proc := range h.called() {
		assert.NotEqual(t, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, proc)
	}
}

func TestGlobalSsh_AmbientEnvIsolationRpcPolicyAndFileOpenDir(t *testing.T) {
	t.Run("ambient LEAPMUX_SSH does not hijack tab list, skill list, or worker rpc", func(t *testing.T) {
		gw := newDefaultGateway("wrk-local-1", "Local GW", true, &leapmuxv1.SshHost{
			Id:       "ssh-1",
			WorkerId: "wrk-ssh-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-ssh-1", Online: true})
		h.tabs = []*leapmuxv1.WorkspaceTab{
			{
				WorkspaceId: "ws-1",
				WorkerId:    "wrk-local-1",
				Tab:         &leapmuxv1.TabIdent{TabId: "tab-local", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
			{
				WorkspaceId: "ws-1",
				WorkerId:    "wrk-ssh-1",
				Tab:         &leapmuxv1.TabIdent{TabId: "tab-ssh", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
		}
		h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}
		hubURL := h.url
		t.Setenv("LEAPMUX_SSH", "gpu-box")

		// RIPPLE-6: ambient LEAPMUX_SSH must not filter pure Hub tab list or call EnsureSshHost.
		tabData := runControl(t, "tab", "list", "--hub", hubURL).Data(t)
		assert.Len(t, tabData["tabs"].([]any), 2)
		gw.mu.Lock()
		assert.Zero(t, gw.ensureCalls)
		gw.mu.Unlock()

		// REMOVALS-1: ambient LEAPMUX_SSH must not switch skill commands into remote mode.
		root := NewCommand()
		skillCmd, _, err := root.Find([]string{"skill", "list"})
		require.NoError(t, err)
		remoteSkill, err := skillRemoteMode(&cli.Invocation{Command: skillCmd})
		require.NoError(t, err)
		assert.False(t, remoteSkill)

		// REMOVALS-2: ambient LEAPMUX_SSH must not satisfy Worker RPC target requirement.
		runControl(t, "rpc", "WorkerSystemService/Ping", "--hub", hubURL).requireFailure(t, cli.CodeUsage)

		// RIPPLE-7: --ssh is rejected on Hub procedures.
		hubRPCFail := runControl(t, "rpc", "WorkspaceService/ListWorkspaces", "--hub", hubURL, "--ssh", "gpu-box").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, hubRPCFail.Message, "runs on the Hub")
	})

	t.Run("ambient LEAPMUX_SSH with no Hub does not start ephemeral Hub for tab list", func(t *testing.T) {
		isolateCLIEnv(t)
		t.Setenv("LEAPMUX_SSH", "gpu-box")
		// REMOVALS-4: tab list does not use ambient workers so it returns NoHubError (not_logged_in), not standalone SSH error.
		f := runControl(t, "tab", "list").requireFailure(t, cli.CodeNotLoggedIn)
		assert.NotContains(t, f.Message, "requires a running Hub when targeting SSH host")
	})

	t.Run("extractWorkerTargetIntent enforces unified worker and SSH precedence", func(t *testing.T) {
		isolateCLIEnv(t)
		require.NoError(t, control.SaveContext(control.ContextConfig{Worker: "ssh:ctx-box"}))
		root := NewCommand()
		cmd, _, err := root.Find([]string{"git", "status"})
		require.NoError(t, err)

		// 1. context.json worker ssh:<target> yields ambient context SSH.
		intent, err := extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceContextSsh, intent.source)
		assert.Equal(t, "ctx-box", intent.sshTarget())
		assert.False(t, intent.isExplicit())

		// 2. Tab worker env beats context.json SSH.
		t.Setenv(controlenv.WorkerIDVariable, "wrk-tab-1")
		intent, err = extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceTabWorkerEnv, intent.source)
		assert.Equal(t, "wrk-tab-1", intent.value)
		assert.False(t, intent.isSSH())

		// 3. $LEAPMUX_SSH beats tab worker env while staying ambient (non-explicit).
		t.Setenv("LEAPMUX_SSH", "env-box")
		intent, err = extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceEnvSsh, intent.source)
		assert.Equal(t, "env-box", intent.sshTarget())
		assert.False(t, intent.isExplicit())

		// 4. Explicit --worker beats $LEAPMUX_SSH.
		require.NoError(t, cmd.Flags().Set("worker", "wrk-explicit"))
		intent, err = extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceExplicitWorkerFlag, intent.source)
		assert.Equal(t, "wrk-explicit", intent.value)
		assert.True(t, intent.isExplicit())
		assert.False(t, intent.isSSH())
	})

	t.Run("worker deregister ssh:<target> resolves read-only without calling EnsureSshHost", func(t *testing.T) {
		gw := newDefaultGateway("gw-dereg", "Gateway Dereg", true, &leapmuxv1.SshHost{
			Id:       "ssh-1",
			WorkerId: "wrk-ssh-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
		data := runControl(t, "worker", "deregister", "ssh:gpu-box", "--hub", h.url).Data(t)
		assert.Equal(t, "wrk-ssh-1", data["id"])
		assert.Equal(t, true, data["deregistered"])
		assert.Equal(t, []string{"wrk-ssh-1"}, h.deregistered)
		gw.mu.Lock()
		assert.Zero(t, gw.ensureCalls, "worker deregister must never call EnsureSshHost")
		gw.mu.Unlock()
	})

	t.Run("commandUsesAmbientWorker and commandAllowsTemporarySsh cover agent sessions and recoveries", func(t *testing.T) {
		root := NewCommand()
		for _, path := range [][]string{{"agent", "sessions"}, {"agent", "recoveries"}} {
			cmd, _, err := root.Find(path)
			require.NoError(t, err)
			assert.True(t, commandUsesAmbientWorker(cmd), "ambient worker for %v", path)
			allowed, _ := commandAllowsTemporarySsh(&cli.Invocation{Command: cmd})
			assert.True(t, allowed, "temporary SSH for %v", path)
		}
		openTabCmd, _, err := root.Find([]string{"agent", "open-tab"})
		require.NoError(t, err)
		assert.True(t, commandUsesAmbientWorker(openTabCmd))
	})

	t.Run("lazy addCleanup on timed child runs on parent Close, not child Close", func(t *testing.T) {
		var lazyCleaned atomic.Int32
		parentCtx, parentCancel := context.WithCancel(t.Context())
		parent := &session{ctx: parentCtx, cancel: parentCancel, located: newLocatedTabCache()}
		child := parent.timed()
		child.addCleanup(func() { lazyCleaned.Add(1) })
		child.Close()
		assert.Zero(t, lazyCleaned.Load(), "child.Close must not run lazy bridge cleanup")
		parent.Close()
		assert.Equal(t, int32(1), lazyCleaned.Load(), "parent.Close must run lazy bridge cleanup once")
	})

	t.Run("file open does not leak local tab LEAPMUX_CONTROL_WORKING_DIR onto another or SSH Worker", func(t *testing.T) {
		isolateCLIEnv(t)
		dispatcher := &creationPublicationDispatcher{}
		hub := &recordingHub{
			workers: workerRows("worker-A", "worker-B"),
			layout:  newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
		}
		hubURL := startHubChannelHarness(t, hub, dispatcher).url

		// Targeting another Worker via --worker must not inherit calling tab's working dir.
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
		t.Setenv("LEAPMUX_CONTROL_WORKING_DIR", "/local/secret/tab/dir")
		_ = runControl(t, "file", "open", "/remote/app/main.go", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-B", "--hub", hubURL).Data(t)
		calls := dispatcher.recorded()
		require.Len(t, calls, 1)
		req := calls[0].in.(*leapmuxv1.RegisterTabPayloadRequest)
		assert.Empty(t, req.GetPayload().GetWorkingDir(), "local LEAPMUX_CONTROL_WORKING_DIR must not leak to another Worker")

		// An active SSH session must never inherit LEAPMUX_CONTROL_WORKING_DIR even for the same Worker ID.
		sshSess := &session{sshWorkerID: "worker-A"}
		assert.Empty(t, sshSess.tabWorkingDir("worker-A"))
	})

	t.Run("workspace apply consumes ambient worker and every addWorkerFlag leaf declares policy or opt-out", func(t *testing.T) {
		root := NewCommand()
		applyCmd, _, err := root.Find([]string{"workspace", "apply"})
		require.NoError(t, err)
		assert.True(t, commandUsesAmbientWorker(applyCmd), "workspace apply must consume ambient worker")

		// Leaves that register --worker via addWorkerFlag (carrying leapmux_env_default)
		// but intentionally do NOT consume an ambient SSH worker target.
		explicitOptOut := map[string]bool{
			"agent fork":     true,
			"agent search":   true,
			"tab open-image": true,
		}

		var walk func(cmd *cobra.Command)
		walk = func(cmd *cobra.Command) {
			for _, sub := range cmd.Commands() {
				if sub.HasSubCommands() {
					walk(sub)
					continue
				}
				if !sub.Runnable() {
					continue
				}
				wf := sub.Flags().Lookup(workerFlag)
				if wf == nil {
					continue
				}
				if _, hasEnvDefault := wf.Annotations["leapmux_env_default"]; !hasEnvDefault {
					continue
				}
				path := strings.Join(commandPathSegments(sub), " ")
				if explicitOptOut[path] {
					assert.False(t, commandUsesAmbientWorker(sub), "opt-out leaf %q must not consume ambient worker", path)
				} else {
					assert.True(t, commandUsesAmbientWorker(sub), "addWorkerFlag leaf %q must declare ambientWorker policy or explicit opt-out", path)
				}
			}
		}
		walk(root)
	})
}

func TestGlobalSsh_DirectModeStaleConnectedHostTriggersGetWorkerAndResetRecovery(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "via --ssh flag", args: []string{"tab", "list", "--ssh", "direct-box"}},
		{name: "via --worker ssh: selector", args: []string{"tab", "list", "--worker", "ssh:direct-box"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := &leapmuxv1.SshHost{
				Id:       "ssh-direct-stale",
				WorkerId: "wrk-deregistered",
				Config: &leapmuxv1.SshHostConfig{
					Target:        "direct-box",
					TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
				},
				Status: &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
			}
			gw := newDefaultGateway("gw-direct-1", "Direct GW", true, saved)
			gw.onEnsure = func(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
				assert.NotEmpty(t, req.GetOptions().GetRegistrationKey(), "absent worker_id must speculatively mint a registration key")
				assert.False(t, req.GetOptions().GetResetStaleRegistration(), "initial EnsureSshHost must not set reset_stale_registration before authoritative GetWorker")
				return &leapmuxv1.EnsureSshHostResponse{
					Host: &leapmuxv1.SshHost{
						Id:       saved.GetId(),
						WorkerId: "wrk-deregistered",
						Config:   saved.GetConfig(),
						Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
					},
				}, nil
			}
			gw.onConnect = func(_ context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error) {
				assert.True(t, req.GetOptions().GetResetStaleRegistration(), "stale recovery retry must pass reset_stale_registration=true")
				assert.NotEmpty(t, req.GetOptions().GetRegistrationKey(), "stale recovery retry must carry a registration key")
				return &leapmuxv1.ConnectSshHostResponse{
					Host: &leapmuxv1.SshHost{
						Id:       req.GetId(),
						WorkerId: "wrk-direct-fresh",
						Config:   saved.GetConfig(),
						Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
					},
				}, nil
			}

			// Do not register wrk-deregistered in Hub ListWorkers: it was deregistered on Hub
			// while the direct-mode gateway entry remained CONNECTED.
			h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
			var (
				getMu          sync.Mutex
				getWorkerCalls []string
			)
			h.onGetWorker = func(_ context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
				getMu.Lock()
				getWorkerCalls = append(getWorkerCalls, req.GetWorkerId())
				getMu.Unlock()
				if req.GetWorkerId() == "wrk-deregistered" {
					return nil, connect.NewError(connect.CodeNotFound, "worker deregistered")
				}
				return &leapmuxv1.GetWorkerResponse{
					Worker: &leapmuxv1.Worker{Id: req.GetWorkerId(), Online: true},
				}, nil
			}
			h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}
			h.tabs = []*leapmuxv1.WorkspaceTab{
				{
					WorkspaceId: "ws-1",
					WorkerId:    "wrk-direct-fresh",
					Tab:         &leapmuxv1.TabIdent{TabId: "tab-direct-fresh", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
				},
			}

			cmdArgs := append(append([]string(nil), tc.args...), "--hub", h.url)
			data := runControl(t, cmdArgs...).Data(t)
			tabs := data["tabs"].([]any)
			require.Len(t, tabs, 1, "global SSH session must recover stale direct-mode worker and resolve tabs on fresh worker")
			assert.Equal(t, "tab-direct-fresh", tabs[0].(map[string]any)["id"])

			gw.mu.Lock()
			assert.Equal(t, 1, gw.ensureCalls)
			assert.Equal(t, 1, gw.connectCalls)
			require.NotNil(t, gw.lastConnectReq)
			assert.True(t, gw.lastConnectReq.GetOptions().GetResetStaleRegistration())
			gw.mu.Unlock()

			h.mu.Lock()
			assert.Len(t, h.mintedKeys, 1, "speculatively minted key must be reused by stale-reset retry without minting a second key")
			h.mu.Unlock()

			getMu.Lock()
			assert.Equal(t, []string{"wrk-deregistered", "wrk-direct-fresh"}, getWorkerCalls)
			getMu.Unlock()
		})
	}

	t.Run("known connected direct-mode host returns fast without calling EnsureSshHost", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-direct-live",
			WorkerId: "wrk-direct-live",
			Config: &leapmuxv1.SshHostConfig{
				Target:        "direct-live-box",
				TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
			},
			Status: &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		}
		gw := newDefaultGateway("gw-direct-2", "Direct GW 2", true, saved)
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-direct-live", Online: true})
		h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}
		h.tabs = []*leapmuxv1.WorkspaceTab{
			{
				WorkspaceId: "ws-1",
				WorkerId:    "wrk-direct-live",
				Tab:         &leapmuxv1.TabIdent{TabId: "tab-direct-live", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
		}

		data := runControl(t, "tab", "list", "--ssh", "direct-live-box", "--hub", h.url).Data(t)
		tabs := data["tabs"].([]any)
		require.Len(t, tabs, 1)
		assert.Equal(t, "tab-direct-live", tabs[0].(map[string]any)["id"])

		gw.mu.Lock()
		assert.Zero(t, gw.ensureCalls)
		assert.Zero(t, gw.connectCalls)
		gw.mu.Unlock()
	})
}

func TestGlobalSsh_ReviewRegressionTests(t *testing.T) {
	t.Run("SCAN-13 preserves ssh:// URI scheme across --worker, positional arg, context, and deregister", func(t *testing.T) {
		isolateCLIEnv(t)
		root := NewCommand()
		cmd, _, err := root.Find([]string{"tab", "list"})
		require.NoError(t, err)
		require.NoError(t, cmd.Flags().Set("worker", "ssh://alice@gpu-box:2222"))

		intent, err := extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceExplicitSshFlag, intent.source)
		assert.Equal(t, "ssh://alice@gpu-box:2222", intent.sshTarget())

		// ssh:ssh://... strips only the outer selector prefix and preserves ssh://...
		require.NoError(t, cmd.Flags().Set("worker", "ssh:ssh://alice@gpu-box:2222"))
		intent, err = extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, "ssh://alice@gpu-box:2222", intent.sshTarget())

		// Positional worker argument preserves ssh://...
		getCmd, _, err := root.Find([]string{"worker", "get"})
		require.NoError(t, err)
		posIntent, err := extractWorkerTargetIntent(&cli.Invocation{Command: getCmd, Args: []string{"ssh://alice@gpu-box"}})
		require.NoError(t, err)
		assert.Equal(t, targetSourceExplicitSshArg, posIntent.source)
		assert.Equal(t, "ssh://alice@gpu-box", posIntent.sshTarget())

		// context.json worker preserves ssh://...
		require.NoError(t, control.SaveContext(control.ContextConfig{Worker: "ssh://alice@gpu-box"}))
		ctxCmd, _, err := root.Find([]string{"git", "status"})
		require.NoError(t, err)
		ctxIntent, err := extractWorkerTargetIntent(&cli.Invocation{Command: ctxCmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceContextSsh, ctxIntent.source)
		assert.Equal(t, "ssh://alice@gpu-box", ctxIntent.sshTarget())

		// worker deregister ssh://alice@gpu-box resolves saved host without corrupting target to //alice@gpu-box.
		gw := newDefaultGateway("gw-uri-dereg", "URI Dereg GW", true, &leapmuxv1.SshHost{
			Id:       "ssh-uri-1",
			WorkerId: "wrk-uri-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "alice@gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
		deregData := runControl(t, "worker", "deregister", "ssh://alice@gpu-box", "--hub", h.url).Data(t)
		assert.Equal(t, "wrk-uri-1", deregData["id"])
	})

	t.Run("SCAN-14 one-off --ssh creates unsaved gateway host with AutoConnect=false", func(t *testing.T) {
		gw := newDefaultGateway("gw-auto", "Auto GW", true)
		gw.ensureResp = &leapmuxv1.SshHost{
			Id:       "ssh-oneoff",
			WorkerId: "wrk-oneoff",
			Config:   &leapmuxv1.SshHostConfig{Target: "oneoff-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-oneoff", Online: true})
		h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}

		_ = runControl(t, "tab", "list", "--ssh", "oneoff-box", "--hub", h.url).Data(t)
		gw.mu.Lock()
		req := gw.lastEnsureReq
		gw.mu.Unlock()
		require.NotNil(t, req)
		assert.False(t, req.GetConfig().GetAutoConnect(), "one-off --ssh must not persist auto_connect=true")
	})

	t.Run("REMOVALS-1 workerScope and completionWorkerID fall back to context.json when tab is unlocatable or sock is set alone", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-ctx", Online: true},
				{Id: "worker-other", Online: true},
			},
			// locateTab is nil, so LocateTab returns ErrTabNotLocatable.
		}
		h := startHubChannelHarness(t, hub, &systemInfoDispatcher{info: sampleWorkerSystemInfo()})
		// Save context AFTER startHubChannelHarness because it calls isolateCLIEnv.
		require.NoError(t, control.SaveContext(control.ContextConfig{Worker: "worker-ctx"}))
		c, err := control.NewClient(h.url)
		require.NoError(t, err)
		root := NewCommand()
		cmd, _, err := root.Find([]string{"git", "status"})
		require.NoError(t, err)

		// Case A: LEAPMUX_CONTROL_TAB_ID set, LocateTab returns NotFound -> falls back to context.json.
		t.Setenv(controlenv.TabIDVariable, "quake-tab-unlocatable")
		s := &session{inv: &cli.Invocation{Command: cmd, Context: t.Context()}, c: c, ctx: t.Context(), cancel: func() {}, located: newLocatedTabCache()}
		wid, err := s.workerScope()
		require.NoError(t, err)
		assert.Equal(t, "worker-ctx", wid, "unlocatable tab id must fall back to context.json worker")

		compWID, err := completionWorkerID(t.Context(), cmd, c)
		require.NoError(t, err)
		assert.Equal(t, "worker-ctx", compWID, "completion with unlocatable tab id must fall back to context.json worker")

		// Case B: LEAPMUX_CONTROL_SOCK set alone (no WORKER_ID, no TAB_ID) -> falls back to context.json.
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.SocketVariable, "unix:/tmp/sock-only.sock")
		s2 := &session{inv: &cli.Invocation{Command: cmd, Context: t.Context()}, c: c, ctx: t.Context(), cancel: func() {}, located: newLocatedTabCache()}
		wid2, err := s2.workerScope()
		require.NoError(t, err)
		assert.Equal(t, "worker-ctx", wid2, "LEAPMUX_CONTROL_SOCK alone must fall back to context.json worker")

		compWID2, err := completionWorkerID(t.Context(), cmd, c)
		require.NoError(t, err)
		assert.Equal(t, "worker-ctx", compWID2, "completion with LEAPMUX_CONTROL_SOCK alone must fall back to context.json worker")
	})

	t.Run("REMOVALS-3 file open preserves literal leading and trailing whitespace in explicit --dir", func(t *testing.T) {
		isolateCLIEnv(t)
		dispatcher := &creationPublicationDispatcher{}
		hub := &recordingHub{
			workers: workerRows("worker-A"),
			layout:  newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
		}
		hubURL := startHubChannelHarness(t, hub, dispatcher).url

		const paddedDir = "  /tmp/dir with spaces  "
		_ = runControl(t, "file", "open", "/tmp/a.txt", "--workspace", "ws-1", "--tile", "root-1", "--worker", "worker-A", "--dir", paddedDir, "--hub", hubURL).Data(t)
		calls := dispatcher.recorded()
		require.Len(t, calls, 1)
		req := calls[0].in.(*leapmuxv1.RegisterTabPayloadRequest)
		assert.Equal(t, paddedDir, req.GetPayload().GetWorkingDir(), "explicit --dir whitespace must be preserved verbatim")
	})

	t.Run("RIPPLE-4 offline registered direct-mode SSH Worker triggers reconnect instead of short-circuiting", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-direct-dead",
			WorkerId: "wrk-direct-dead",
			Config: &leapmuxv1.SshHostConfig{
				Target:        "dead-direct-box",
				TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
			},
			Status: &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		}
		gw := newDefaultGateway("gw-direct-dead", "Direct Dead GW", true, saved)
		reconnected := false
		gw.onEnsure = func(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
			assert.Empty(t, req.GetOptions().GetRegistrationKey(), "registered offline worker must reconnect keyless first")
			reconnected = true
			return &leapmuxv1.EnsureSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       saved.GetId(),
					WorkerId: "wrk-direct-dead",
					Config:   saved.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		// Worker IS registered on Hub, but currently Online: false.
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-direct-dead", Online: false})
		h.onGetWorker = func(_ context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
			return &leapmuxv1.GetWorkerResponse{
				Worker: &leapmuxv1.Worker{Id: req.GetWorkerId(), Online: reconnected},
			}, nil
		}
		h.workspaces = []*leapmuxv1.Workspace{{Id: "ws-1", SealedMeta: fakeSealedTitle("Main")}}

		_ = runControl(t, "tab", "list", "--ssh", "dead-direct-box", "--hub", h.url).Data(t)
		gw.mu.Lock()
		ensureCalls := gw.ensureCalls
		gw.mu.Unlock()
		assert.Equal(t, 1, ensureCalls, "offline linked Worker must trigger EnsureSshHost reconnect instead of short-circuiting")
	})

	t.Run("WRAPPERS-13 session.resolveSshWorker caches lazy resolution and uses sshBootstrapTimeout", func(t *testing.T) {
		parentCtx, parentCancel := context.WithTimeout(t.Context(), 10*time.Minute)
		defer parentCancel()
		rpcCtx, rpcCancel := context.WithCancel(parentCtx)
		defer rpcCancel()

		gw := newDefaultGateway("gw-lazy", "Lazy GW", true)
		gw.onEnsure = func(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
			// Cancel the caller's per-RPC context mid-bootstrap to prove lazy
			// SSH bootstrap derives its deadline from root inv.Context rather
			// than being aborted by the 30s rpcDeadline.
			rpcCancel()
			<-rpcCtx.Done()
			return &leapmuxv1.EnsureSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       "ssh-lazy-1",
					WorkerId: "wrk-lazy-1",
					Config:   req.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-lazy-1", Online: true})

		root := NewCommand()
		cmd, _, err := root.Find([]string{"tab", "list"})
		require.NoError(t, err)
		require.NoError(t, root.PersistentFlags().Set("hub", h.url))

		inv := &cli.Invocation{Command: cmd, Context: parentCtx}
		s, err := openSession(inv)
		require.NoError(t, err)
		defer s.Close()

		wid1, err := s.resolveSshWorker(rpcCtx, "lazy-box")
		require.NoError(t, err, "canceling per-RPC context mid-bootstrap must not abort lazy SSH bootstrap")
		assert.Equal(t, "wrk-lazy-1", wid1)

		// Repeated call for the same target (including canonical equivalent) must hit cache.
		wid2, err := s.resolveSshWorker(s.ctx, "LAZY-BOX")
		require.NoError(t, err)
		assert.Equal(t, "wrk-lazy-1", wid2)

		gw.mu.Lock()
		assert.Equal(t, 1, gw.ensureCalls, "cached lazy SSH target must not re-run EnsureSshHost")
		gw.mu.Unlock()
	})

	// --timeout limits the wait of a command, as its help states. The SSH
	// bootstrap of the target comes before that wait and keeps its own
	// limit, so a short wait cannot end the bootstrap with "the call timed
	// out" before the wait begins.
	t.Run("WRAPPERS-14 a --timeout that limits a wait leaves the SSH bootstrap its own limit", func(t *testing.T) {
		gw := newDefaultGateway("gw-wait", "Wait GW", true)
		gw.onEnsure = func(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
			return &leapmuxv1.EnsureSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       "ssh-wait-1",
					WorkerId: "wrk-wait-1",
					Config:   req.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-wait-1", Online: true})

		root := NewCommand()
		cmd, _, err := root.Find([]string{"agent", "wait"})
		require.NoError(t, err)
		require.NoError(t, root.PersistentFlags().Set("hub", h.url))
		// Far shorter than any bootstrap: the E2EE handshake alone takes longer.
		require.NoError(t, cmd.Flags().Set("timeout", "1ms"))

		inv := &cli.Invocation{Command: cmd, Context: t.Context()}
		s, err := openSession(inv)
		require.NoError(t, err)
		defer s.Close()

		wid, err := s.resolveSshWorker(s.ctx, "wait-box")
		require.NoError(t, err, "the --timeout of the wait must not limit the SSH bootstrap")
		assert.Equal(t, "wrk-wait-1", wid)
	})
}

func TestResolveWorkerTargetCtx_PrecedenceAndTabIDFallback(t *testing.T) {
	h := startSshGatewayHarness(t, nil, &leapmuxv1.Worker{Id: "wrk-sole", Online: true})
	h.tabs = []*leapmuxv1.WorkspaceTab{
		{
			WorkspaceId: "ws-1",
			WorkerId:    "wrk-tab",
			Tab:         &leapmuxv1.TabIdent{TabId: "tab-known", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		},
	}

	openBareSession := func(t *testing.T, intent workerTargetIntent, sshWorkerID string) *session {
		t.Helper()
		root := NewCommand()
		cmd, _, err := root.Find([]string{"tab", "list"})
		require.NoError(t, err)
		require.NoError(t, root.PersistentFlags().Set("hub", h.url))
		inv := &cli.Invocation{Command: cmd, Context: t.Context()}
		s, err := openSession(inv)
		require.NoError(t, err)
		t.Cleanup(s.Close)
		s.targetIntent = intent
		s.targetIntentSet = true
		s.sshWorkerID = sshWorkerID
		return s
	}

	t.Run("targetSourceTabIDEnv falls back to sole online Worker without reading s.sshWorkerID", func(t *testing.T) {
		require.NoError(t, control.ClearContext())
		s := openBareSession(t, workerTargetIntent{source: targetSourceTabIDEnv, value: "tab-missing"}, "wrk-ssh-pinned")

		wid, err := s.resolveWorkerTargetCtx(s.ctx, workerTargetScope)
		require.NoError(t, err)
		assert.Equal(t, "wrk-sole", wid, "unlocatable tab ID fallback must not pick s.sshWorkerID")

		// Contrast: targetSourceNone DOES return s.sshWorkerID.
		sNone := openBareSession(t, workerTargetIntent{source: targetSourceNone}, "wrk-ssh-pinned")
		widNone, err := sNone.resolveWorkerTargetCtx(sNone.ctx, workerTargetScope)
		require.NoError(t, err)
		assert.Equal(t, "wrk-ssh-pinned", widNone)
	})

	t.Run("targetSourceTabIDEnv resolves locatable tab and falls back to context worker", func(t *testing.T) {
		require.NoError(t, control.SaveContext(control.ContextConfig{Worker: "wrk-sole"}))
		t.Cleanup(func() { _ = control.ClearContext() })

		sKnown := openBareSession(t, workerTargetIntent{source: targetSourceTabIDEnv, value: "tab-known"}, "")
		wid, err := sKnown.resolveWorkerTargetCtx(sKnown.ctx, workerTargetScope)
		require.NoError(t, err)
		assert.Equal(t, "wrk-tab", wid)

		// ExplicitOrTab returns empty string when tab is not locatable, without reading context.json.
		sMissing := openBareSession(t, workerTargetIntent{source: targetSourceTabIDEnv, value: "tab-missing"}, "")
		widOrTab, err := sMissing.resolveWorkerTargetCtx(sMissing.ctx, workerTargetExplicitOrTab)
		require.NoError(t, err)
		assert.Empty(t, widOrTab)

		// Scope falls back to context.json worker when tab is not locatable.
		widScope, err := sMissing.resolveWorkerTargetCtx(sMissing.ctx, workerTargetScope)
		require.NoError(t, err)
		assert.Equal(t, "wrk-sole", widScope)
	})

	t.Run("workerTargetExplicitStrict rejects non-explicit sources and unknown mode fails", func(t *testing.T) {
		s := openBareSession(t, workerTargetIntent{source: targetSourceTabWorkerEnv, value: "wrk-env"}, "")
		_, err := s.resolveWorkerTargetCtx(s.ctx, workerTargetExplicitStrict)
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

		_, err = s.resolveWorkerTargetCtx(s.ctx, workerTargetMode(99))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown Worker target mode")
	})

	t.Run("workerTargetCompletion falls back to sole online Worker when context worker is stale", func(t *testing.T) {
		s := openBareSession(t, workerTargetIntent{source: targetSourceContextWorker, value: "wrk-deleted"}, "")
		wid, err := s.resolveWorkerTargetCtx(s.ctx, workerTargetCompletion)
		require.NoError(t, err)
		assert.Equal(t, "wrk-sole", wid)
	})
}
