package cmd

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

type globalSshTestHub struct {
	leapmuxv1connect.UnimplementedSystemServiceHandler
	leapmuxv1connect.UnimplementedSshHostServiceHandler
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler
	leapmuxv1connect.UnimplementedWorkspaceServiceHandler
	leapmuxv1connect.UnimplementedAuthServiceHandler
	leapmuxv1connect.UnimplementedSectionServiceHandler

	sshEnabled  bool
	hosts       []*leapmuxv1.SshHost
	workers     []*leapmuxv1.Worker
	tabs        []*leapmuxv1.WorkspaceTab
	workspaces  []*leapmuxv1.Workspace
	ensureCalls atomic.Int32
}

func (h *globalSshTestHub) GetSystemInfo(_ context.Context, _ *leapmuxv1.GetSystemInfoRequest) (*leapmuxv1.GetSystemInfoResponse, error) {
	resp := &leapmuxv1.GetSystemInfoResponse{SshHostsEnabled: h.sshEnabled}
	if h.sshEnabled {
		resp.SoloAccess = leapmuxv1.SoloAccess_SOLO_ACCESS_CREDENTIAL_FREE
	}
	return resp, nil
}

func (h *globalSshTestHub) GetCurrentUser(_ context.Context, _ *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	return &leapmuxv1.GetCurrentUserResponse{
		SessionReport: &leapmuxv1.SessionReport{
			User:              &leapmuxv1.User{Id: "u-ssh-test", Username: "alice", IsAdmin: h.sshEnabled},
			CanManageSshHosts: h.sshEnabled,
		},
	}, nil
}

func (h *globalSshTestHub) ListSshHosts(_ context.Context, _ *leapmuxv1.ListSshHostsRequest) (*leapmuxv1.ListSshHostsResponse, error) {
	return &leapmuxv1.ListSshHostsResponse{Hosts: h.hosts}, nil
}

func (h *globalSshTestHub) EnsureSshHost(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
	h.ensureCalls.Add(1)
	for _, host := range h.hosts {
		if host.GetConfig().GetTarget() == req.GetConfig().GetTarget() {
			return &leapmuxv1.EnsureSshHostResponse{Host: host}, nil
		}
	}
	return &leapmuxv1.EnsureSshHostResponse{
		Host: &leapmuxv1.SshHost{
			Id:       "ssh-created",
			WorkerId: "wrk-ssh-new",
			Config:   req.GetConfig(),
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		},
		Created: true,
	}, nil
}

func (h *globalSshTestHub) ListWorkers(_ context.Context, _ *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	return &leapmuxv1.ListWorkersResponse{Workers: h.workers}, nil
}

func (h *globalSshTestHub) GetWorker(_ context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
	for _, w := range h.workers {
		if w.GetId() == req.GetWorkerId() {
			return &leapmuxv1.GetWorkerResponse{Worker: w}, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "worker not found")
}

func (h *globalSshTestHub) ListWorkspaces(_ context.Context, _ *leapmuxv1.ListWorkspacesRequest) (*leapmuxv1.ListWorkspacesResponse, error) {
	return &leapmuxv1.ListWorkspacesResponse{Workspaces: h.workspaces}, nil
}

func (h *globalSshTestHub) ListTabs(_ context.Context, _ *leapmuxv1.ListTabsRequest) (*leapmuxv1.ListTabsResponse, error) {
	return &leapmuxv1.ListTabsResponse{Tabs: h.tabs}, nil
}

func (h *globalSshTestHub) ListSections(_ context.Context, _ *leapmuxv1.ListSectionsRequest) (*leapmuxv1.ListSectionsResponse, error) {
	return &leapmuxv1.ListSectionsResponse{}, nil
}

func startGlobalSshTestHub(t *testing.T, h *globalSshTestHub) string {
	t.Helper()
	mux := http.NewServeMux()
	cs := connect.NewServer()
	leapmuxv1connect.RegisterSystemServiceHandler(cs, h)
	leapmuxv1connect.RegisterSshHostServiceHandler(cs, h)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(cs, h)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(cs, h)
	leapmuxv1connect.RegisterAuthServiceHandler(cs, h)
	leapmuxv1connect.RegisterSectionServiceHandler(cs, h)
	connecthttp.Mount(mux, cs, connecthttp.WithReadMaxBytes(0))
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)
	liveCredentialFor(t, srv.URL)
	return srv.URL
}

func TestGlobalSsh_FlagConflictsAndPrecedence(t *testing.T) {
	isolateCLIEnv(t)
	h := &globalSshTestHub{
		sshEnabled: true,
		workers: []*leapmuxv1.Worker{
			{Id: "wrk-local-1", Online: false},
			{Id: "wrk-ssh-1", Online: false},
		},
		hosts: []*leapmuxv1.SshHost{
			{
				Id:       "ssh-1",
				WorkerId: "wrk-ssh-1",
				Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
				Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
			},
		},
		tabs: []*leapmuxv1.WorkspaceTab{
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
		},
		workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "Main"}},
	}
	hubURL := startGlobalSshTestHub(t, h)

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

	t.Run("filters tab list and terminal list with --ssh alone", func(t *testing.T) {
		tabData := runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-box").Data(t)
		tabs := tabData["tabs"].([]any)
		require.Len(t, tabs, 1)
		assert.Equal(t, "tab-ssh", tabs[0].(map[string]any)["id"])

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
		h.ensureCalls.Store(0)
		f := runControl(t, "git", "status", "--hub", hubURL, "--ssh", "brand-new-box").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--dir is required")
		assert.Zero(t, h.ensureCalls.Load(), "missing --dir must fail before bootstrapping SSH")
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
		targetIntent:         workerTargetIntent{source: targetSourceExplicitSshFlag, value: "gpu-box", explicitSshFlag: true},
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

	t.Run("distributed hub fails fast for stateful non-wait command when host is offline", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &globalSshTestHub{
			sshEnabled: false,
			workers:    []*leapmuxv1.Worker{{Id: "wrk-dist-offline", Online: false}},
		}
		hubURL := startGlobalSshTestHub(t, h)

		f := runControl(t, "agent", "open", "--hub", hubURL, "--ssh", "gpu-box").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "Hub has SSH disabled")
		require.NotEmpty(t, f.Hints)
		assert.Contains(t, f.Hints[0], "leapmux ssh bridge gpu-box")
		assert.Contains(t, f.Hints[0], "--wait")
		assert.Contains(t, f.Hints[0], "--transport direct")
	})

	t.Run("distributed hub reuses already-online linked worker from local ssh-hosts.json", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &globalSshTestHub{
			sshEnabled: false,
			workers:    []*leapmuxv1.Worker{{Id: "wrk-dist-online", Online: true}},
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					WorkspaceId: "ws-1",
					WorkerId:    "wrk-dist-online",
					Tab:         &leapmuxv1.TabIdent{TabId: "tab-dist", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
				},
			},
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "Main"}},
		}
		hubURL := startGlobalSshTestHub(t, h)

		st, err := control.DefaultLocalSshHostStore()
		require.NoError(t, err)
		saved, err := st.Upsert(hubURL, "u-local", &leapmuxv1.SshHostConfig{Target: "gpu-dist"})
		require.NoError(t, err)
		require.NoError(t, st.SetWorkerID(hubURL, "u-local", saved.GetId(), "wrk-dist-online"))

		data := runControl(t, "tab", "list", "--hub", hubURL, "--ssh", "gpu-dist").Data(t)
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
	check([]string{"tunnel", "forward", "8080:127.0.0.1:8080"}, true, false)
	check([]string{"skill", "list"}, true, false)
	check([]string{"worker", "info"}, true, false)
	check([]string{"worker", "ping"}, true, false)
	check([]string{"worker", "deregister", "w1"}, false, false)
	check([]string{"rpc", "WorkerSystemService/Ping"}, true, false)
	check([]string{"rpc", "WorkspaceService/ListWorkspaces"}, false, false)
	check([]string{"agent", "providers"}, true, false)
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
		isolateCLIEnv(t)
		h := &globalSshTestHub{
			sshEnabled: true,
			workers: []*leapmuxv1.Worker{
				{Id: "wrk-local-1", Online: true},
				{Id: "wrk-ssh-1", Online: true},
			},
			hosts: []*leapmuxv1.SshHost{
				{
					Id:       "ssh-1",
					WorkerId: "wrk-ssh-1",
					Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			},
			tabs: []*leapmuxv1.WorkspaceTab{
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
			},
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-1", Title: "Main"}},
		}
		hubURL := startGlobalSshTestHub(t, h)
		t.Setenv("LEAPMUX_SSH", "gpu-box")

		// RIPPLE-6: ambient LEAPMUX_SSH must not filter pure Hub tab list or call EnsureSshHost.
		tabData := runControl(t, "tab", "list", "--hub", hubURL).Data(t)
		assert.Len(t, tabData["tabs"].([]any), 2)
		assert.Zero(t, h.ensureCalls.Load())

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
		assert.Contains(t, hubRPCFail.Message, "runs on the hub")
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

		// 1. context.json worker ssh:<target> yields ambient context SSH without overriding tab.
		intent, err := extractWorkerTargetIntent(&cli.Invocation{Command: cmd})
		require.NoError(t, err)
		assert.Equal(t, targetSourceContextSsh, intent.source)
		assert.Equal(t, "ctx-box", intent.sshTarget())
		assert.False(t, intent.isExplicit())
		assert.False(t, intent.overridesTab())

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
		assert.True(t, intent.overridesTab())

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
		isolateCLIEnv(t)
		h := &globalSshTestHub{
			sshEnabled: true,
			hosts: []*leapmuxv1.SshHost{
				{
					Id:       "ssh-1",
					WorkerId: "wrk-ssh-1",
					Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
				},
			},
		}
		hubURL := startGlobalSshTestHub(t, h)
		// RIPPLE-8: DeregisterWorker is unimplemented on stub, so we reach DeregisterWorker (not EnsureSshHost).
		_ = runControl(t, "worker", "deregister", "ssh:gpu-box", "--hub", hubURL)
		assert.Zero(t, h.ensureCalls.Load(), "worker deregister must never call EnsureSshHost")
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
			workers:      workerRows("worker-A", "worker-B"),
			materialized: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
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
