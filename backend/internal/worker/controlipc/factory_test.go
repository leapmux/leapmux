package controlipc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// fakeDelegationLifecycle records every Acquire/Release call so the
// factory tests can assert the lifetime contract: every spawn pairs
// one Acquire on construction with exactly one Release at cleanup.
type fakeDelegationLifecycle struct {
	mu       sync.Mutex
	acquires []scopedKey
	releases []scopedKey
}

// scopedKey records who a lifecycle call named. It is user-only: the mint
// reads its tab from the worker's live inventory, so Acquire/Release carry no
// tab and only balance a per-user refcount.
type scopedKey struct {
	UserID string
}

func (f *fakeDelegationLifecycle) Acquire(userID userid.UserID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires = append(f.acquires, scopedKey{UserID: userID.String()})
}

func (f *fakeDelegationLifecycle) Release(_ context.Context, caller userid.UserID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append(f.releases, scopedKey{UserID: caller.String()})
	return nil
}

func (f *fakeDelegationLifecycle) snapshot() (acq, rel []scopedKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scopedKey(nil), f.acquires...), append([]scopedKey(nil), f.releases...)
}

// socketDirectory gives a test a short private directory on Unix.
// Windows uses named pipes and needs no directory.
func socketDirectory(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return ""
	}
	return testutil.ShortTempDir(t, "leapmux-")
}

// TestFactory_AgentSpawnAcquiresAndCleanupReleases pins the lifecycle
// contract: AgentSpawning must Acquire the user's delegation slot
// before the listener is in service, and the returned cleanup must
// Release it on close. Without this pairing, agent close wouldn't
// trigger the hub-side delegation revoke that the plan requires.
func TestFactory_AgentSpawnAcquiresAndCleanupReleases(t *testing.T) {
	lifecycle := &fakeDelegationLifecycle{}
	f := &controlipc.Factory{
		SocketDir:  socketDirectory(t),
		WorkerID:   "worker-A",
		Delegation: lifecycle,
	}

	envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)

	acq, rel := lifecycle.snapshot()
	require.Len(t, acq, 1)
	assert.Equal(t, scopedKey{UserID: "user-1"}, acq[0],
		"agent spawn must take a reference on its user's delegation slot")
	require.Len(t, rel, 0, "Release must not run before cleanup is invoked")
	assert.NotEmpty(t, envs, "spawn must produce LEAPMUX_CONTROL_* env vars")

	cleanup()
	_, rel = lifecycle.snapshot()
	require.Len(t, rel, 1)
	assert.Equal(t, scopedKey{UserID: "user-1"}, rel[0],
		"cleanup must drop this spawn's reference; the mint's tab comes from the live inventory, not from here")
}

// envValue reads one LEAPMUX_CONTROL_* value out of a spawn's env slice.
func envValue(t *testing.T, envs []string, key string) string {
	t.Helper()
	values := envutil.ValuesFor(envs, key)
	if len(values) == 0 {
		return ""
	}
	require.Len(t, values, 1, "expected at most one %s entry", key)
	return values[0]
}

// A QUAKE terminal advertises NO TAB, and an ordinary terminal advertises
// itself.
//
// Two reasons the panel advertises none, and the second is what decides it. Its own
// id has no CRDT tab, so LocateTab answers `not_found`. And no OTHER tab is
// honestly "the tab you are in": a shell keyed on a working directory is
// reachable from every tab in that directory, so advertising one of them would
// hand every `leapmux control` command in the panel a target the user never
// chose -- a bare `agent send` reaching whichever agent happened to be oldest.
//
// What the panel keeps is its own identity, under TERMINAL_ID, plus the worker
// and working dir that `terminal quake ...` runs on.
func TestFactory_QuakeTerminalAdvertisesNoTab(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	quakeEnvs, quakeCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:     userid.MustNew("user-1"),
		WorkerID:   "worker-A",
		TabID:      "quake-1",
		IsQuake:    true,
		WorkingDir: "/repo",
	})
	require.NoError(t, err)
	t.Cleanup(quakeCleanup)
	assert.Empty(t, envValue(t, quakeEnvs, "LEAPMUX_CONTROL_TAB_ID"),
		"no tab is better than one the user did not choose")
	assert.Empty(t, envValue(t, quakeEnvs, "LEAPMUX_CONTROL_TAB_TYPE"),
		"a type with no id would only make the tab-scoped defaults miss twice")
	// The shell the user IS typing in still has to be nameable, or
	// `terminal send` / `terminal get` inside the panel would have no target.
	assert.Equal(t, "quake-1", envValue(t, quakeEnvs, "LEAPMUX_CONTROL_TERMINAL_ID"),
		"the panel's own shell is what TERMINAL_ID identifies")
	// The pair `terminal quake ...` resolves from, which is what keeps toggling
	// and closing the panel working with no flags and no tab.
	assert.Equal(t, "worker-A", envValue(t, quakeEnvs, "LEAPMUX_CONTROL_WORKER_ID"))
	assert.Equal(t, "/repo", envValue(t, quakeEnvs, "LEAPMUX_CONTROL_WORKING_DIR"))

	tabEnvs, tabCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.NoError(t, err)
	t.Cleanup(tabCleanup)
	assert.Equal(t, "term-1", envValue(t, tabEnvs, "LEAPMUX_CONTROL_TAB_ID"),
		"a terminal TAB is its own ambient tab and must be unaffected")
	assert.Equal(t, "terminal", envValue(t, tabEnvs, "LEAPMUX_CONTROL_TAB_TYPE"))
	assert.Equal(t, "term-1", envValue(t, tabEnvs, "LEAPMUX_CONTROL_TERMINAL_ID"),
		"a terminal tab gives the same id twice, which is what makes one command line work in both")
}

// The SOCKET is keyed on the terminal's own id, never on anything else. A quake
// terminal and a terminal tab in the same directory are two live shells, and
// two live shells must not fight over one listener.
func TestFactory_QuakeTerminalSocketIsKeyedOnItsOwnID(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	tabEnvs, tabCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.NoError(t, err)
	t.Cleanup(tabCleanup)

	quakeEnvs, quakeCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "quake-1",
		IsQuake:  true,
	})
	require.NoError(t, err)
	t.Cleanup(quakeCleanup)

	assert.NotEqual(t,
		envValue(t, tabEnvs, "LEAPMUX_CONTROL_SOCK"),
		envValue(t, quakeEnvs, "LEAPMUX_CONTROL_SOCK"),
		"two live shells must not share one socket")
}

// An AGENT spawn is not inside a terminal, so it carries none. Without this the
// `terminal ...` subgroup would default its --tab-id to the agent's own id and
// send keystrokes to a tab that has no PTY.
func TestFactory_AgentSpawnNamesNoTerminal(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)

	assert.Equal(t, "agent-1", envValue(t, envs, "LEAPMUX_CONTROL_TAB_ID"))
	assert.Empty(t, envValue(t, envs, "LEAPMUX_CONTROL_TERMINAL_ID"))
}

// TestFactory_TerminalSpawnAcquiresAndCleanupReleases pins the lifecycle
// contract for terminal spawns: every terminal Acquires the user's
// delegation slot on construction and Releases it on cleanup. Mirrors the
// agent-side TestFactory_AgentSpawnAcquiresAndCleanupReleases.
func TestFactory_TerminalSpawnAcquiresAndCleanupReleases(t *testing.T) {
	lifecycle := &fakeDelegationLifecycle{}
	f := &controlipc.Factory{
		SocketDir:  socketDirectory(t),
		WorkerID:   "worker-A",
		Delegation: lifecycle,
	}

	envs, cleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)
	require.NotEmpty(t, envs, "terminal spawn must produce LEAPMUX_CONTROL_* env vars")

	acq, rel := lifecycle.snapshot()
	require.Len(t, acq, 1)
	assert.Equal(t, scopedKey{UserID: "user-1"}, acq[0],
		"terminal spawn must take a reference on its user's delegation slot")
	require.Len(t, rel, 0, "Release must not run before cleanup is invoked")

	cleanup()
	_, rel = lifecycle.snapshot()
	require.Len(t, rel, 1)
	assert.Equal(t, scopedKey{UserID: "user-1"}, rel[0],
		"cleanup must release THIS spawn's tab, mirroring the agent side")
}

// TestFactory_AgentSpawnAdvertisesItsTabContext pins what the bearer reports
// about itself. There is no workspace and no scope list: the tab id is the
// anchor everything else is derived from (a single hub LocateTab call), so it
// stays correct across a cross-workspace move where a baked-in workspace id
// would have gone stale.
func TestFactory_AgentSpawnAdvertisesItsTabContext(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
	envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)
	who := dialAndWhoami(t, envs)
	assert.Equal(t, "user-1", who.GetUserId())
	assert.Equal(t, "worker-A", who.GetWorkerId())
	assert.Equal(t, "agent-1", who.GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, who.GetTabType())
	assert.Empty(t, who.GetUsername(), "a factory with no username lookup reports none")
}

// Every socket the factory spawns answers Whoami with the username that the
// factory's lookup gives for the spawn's user. The lookup runs at each call,
// so a rename of the owner reaches a process that is already running.
func TestFactory_SpawnReportsTheOwnerUsernameThroughWhoami(t *testing.T) {
	var username atomic.Pointer[string]
	alice := "alice"
	username.Store(&alice)
	f := &controlipc.Factory{
		SocketDir: socketDirectory(t),
		WorkerID:  "worker-A",
		OwnerUsername: func(user userid.UserID) string {
			if !user.Matches("user-1") {
				return ""
			}
			return *username.Load()
		},
	}

	agentEnvs, agentCleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	t.Cleanup(agentCleanup)
	terminalEnvs, terminalCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.NoError(t, err)
	t.Cleanup(terminalCleanup)

	assert.Equal(t, "alice", dialAndWhoami(t, agentEnvs).GetUsername(), "an agent's socket reports the owner")
	assert.Equal(t, "alice", dialAndWhoami(t, terminalEnvs).GetUsername(), "a terminal's socket reports the owner")

	renamed := "alice2"
	username.Store(&renamed)
	assert.Equal(t, "alice2", dialAndWhoami(t, agentEnvs).GetUsername(), "a running process sees the rename")
}

// TestFactory_NilDelegationIsTolerated documents that the Delegation
// field is optional. Tests / minimal configurations that don't wire a
// crossworker.DelegationStore must still get a working spawn.
func TestFactory_NilDelegationIsTolerated(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	require.NotEmpty(t, envs)
	cleanup() // must not panic
}

// dialAndWhoami parses LEAPMUX_CONTROL_SOCK / LEAPMUX_CONTROL_TOKEN
// from a freshly-spawned envs slice, dials the per-agent IPC server,
// and returns the Whoami response -- the spawn context the bearer
// carries. Going through the socket rather than peeking at the in-memory
// TokenStore keeps the assertion on the observable contract.
func dialAndWhoami(t *testing.T, envs []string) *leapmuxv1.WhoamiResponse {
	t.Helper()
	var sock, token string
	for _, e := range envs {
		switch {
		case strings.HasPrefix(e, "LEAPMUX_CONTROL_SOCK="):
			sock = strings.TrimPrefix(e, "LEAPMUX_CONTROL_SOCK=")
		case strings.HasPrefix(e, "LEAPMUX_CONTROL_TOKEN="):
			token = strings.TrimPrefix(e, "LEAPMUX_CONTROL_TOKEN=")
		}
	}
	require.NotEmpty(t, sock, "factory must emit LEAPMUX_CONTROL_SOCK")
	require.NotEmpty(t, token, "factory must emit LEAPMUX_CONTROL_TOKEN")

	client := ipcServiceClient(t, sock, token, unaryTestClient)

	resp, err := client.Whoami(context.Background(), &leapmuxv1.WhoamiRequest{})
	require.NoError(t, err)
	return resp
}

// TestFactory_ConcurrentSpawnsRefcountCorrectly exercises the case
// where two agent spawns and a terminal spawn share one user: every
// Acquire must pair with exactly one
// Release after each cleanup runs. Without the lifecycle wiring, a
// stray Release / missing Acquire would corrupt the refcount and
// either leak the delegation row or revoke it prematurely.
func TestFactory_ConcurrentSpawnsRefcountCorrectly(t *testing.T) {
	lifecycle := &fakeDelegationLifecycle{}
	f := &controlipc.Factory{
		SocketDir:  socketDirectory(t),
		WorkerID:   "worker-A",
		Delegation: lifecycle,
	}

	var spawned atomic.Int32
	var cleanups []func()
	for i := range 3 {
		envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
			UserID:   userid.MustNew("user-1"),
			WorkerID: "worker-A",
			TabID:    "agent-" + string(rune('A'+i)),
		})
		require.NoError(t, err)
		require.NotEmpty(t, envs)
		spawned.Add(1)
		cleanups = append(cleanups, cleanup)
	}

	// One terminal in the same scope.
	envs, termCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.NoError(t, err)
	require.NotEmpty(t, envs)
	cleanups = append(cleanups, termCleanup)

	acq, rel := lifecycle.snapshot()
	assert.Len(t, acq, 4, "every spawn must Acquire")
	assert.Len(t, rel, 0, "Release must wait for cleanup")

	for _, c := range cleanups {
		c()
	}
	_, rel = lifecycle.snapshot()
	assert.Len(t, rel, 4, "every cleanup must Release exactly once")
}

// workerCLI writes a program that stands for the Worker's CLI, and returns its
// path. It prints marker, so a test that runs `leapmux` can tell which CLI ran.
func workerCLI(t *testing.T, marker string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leapmux-under-test")
	testutil.WriteExecutable(t, path, "#!/bin/sh\necho '"+marker+"'\n")
	return path
}

// spawnAll spawns an agent, a terminal tab and a quake terminal, and returns
// the env of each by kind.
func spawnAll(t *testing.T, f *controlipc.Factory) map[string][]string {
	t.Helper()
	user := userid.MustNew("user-1")
	agentEnvs, agentCleanup, err := f.AgentSpawning(service.AgentSpawnInfo{UserID: user, WorkerID: "worker-A", TabID: "agent-1"})
	require.NoError(t, err)
	t.Cleanup(agentCleanup)
	terminalEnvs, terminalCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{UserID: user, WorkerID: "worker-A", TabID: "term-1"})
	require.NoError(t, err)
	t.Cleanup(terminalCleanup)
	quakeEnvs, quakeCleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{UserID: user, WorkerID: "worker-A", TabID: "quake-1", IsQuake: true})
	require.NoError(t, err)
	t.Cleanup(quakeCleanup)
	return map[string][]string{"agent": agentEnvs, "terminal": terminalEnvs, "quake terminal": quakeEnvs}
}

// Every spawn advertises the Worker's link to its CLI, whatever it spawns. The
// link lives in a directory of this Worker process in the data directory.
func TestFactory_SpawnAdvertisesTheControlCLI(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
	t.Cleanup(func() { _ = f.Close() })
	dataDir := t.TempDir()
	require.NoError(t, f.PrepareCLIDirectory(dataDir, workerCLI(t, "worker-cli")))
	canonical, err := lifecycle.CanonicalDir(dataDir)
	require.NoError(t, err)

	var link string
	for kind, envs := range spawnAll(t, f) {
		got := envValue(t, envs, controlenv.CLIVariable)
		require.NotEmpty(t, got, "a %s spawn must advertise the CLI", kind)
		if link == "" {
			link = got
		}
		assert.Equal(t, link, got, "every %s spawn of one Worker advertises the same link", kind)
	}
	assert.True(t, strings.HasPrefix(link, accountpaths.RuntimeDirFor(os.Getenv, canonical)+string(filepath.Separator)),
		"the link lives in the runtime directory of the Worker: %s", link)
	assert.FileExists(t, link)
}

// A factory that prepared no CLI directory, as in the desktop sidecar, whose
// executable does not serve `leapmux control`, advertises no CLI. Its spawns
// keep their remote control.
func TestFactory_SpawnWithoutCLIDirectoryAdvertisesNone(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	for kind, envs := range spawnAll(t, f) {
		assert.False(t, envutil.HasKey(envs, controlenv.CLIVariable),
			"a %s spawn must not advertise a CLI the Worker has not linked", kind)
		assert.NotEmpty(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), "a %s spawn keeps its remote control", kind)
	}
}

// A failed preparation leaves the factory without a CLI and does not refuse
// a later spawn.
func TestFactory_FailedCLIDirectoryKeepsRemoteControl(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	require.Error(t, f.PrepareCLIDirectory(t.TempDir(), filepath.Join(t.TempDir(), "missing")))

	envs := spawnAll(t, f)["agent"]
	assert.NotEmpty(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"))
	assert.Empty(t, envValue(t, envs, controlenv.CLIVariable))
}

// The directory is prepared once, before the first spawn. A second preparation
// would remove the first one's directory as a leftover of an ended process,
// and a spawn already handed out its link.
func TestFactory_PrepareCLIDirectoryOnlyOnceBeforeSpawning(t *testing.T) {
	t.Run("refuses a second preparation", func(t *testing.T) {
		f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
		t.Cleanup(func() { _ = f.Close() })
		dataDir := t.TempDir()
		require.NoError(t, f.PrepareCLIDirectory(dataDir, workerCLI(t, "worker-cli")))
		link := envValue(t, spawnAll(t, f)["agent"], controlenv.CLIVariable)

		require.Error(t, f.PrepareCLIDirectory(dataDir, workerCLI(t, "worker-cli")))
		assert.FileExists(t, link, "the refusal keeps the link that spawns already received")
	})

	t.Run("refuses a preparation after a spawn", func(t *testing.T) {
		f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
		spawnAll(t, f)

		require.Error(t, f.PrepareCLIDirectory(t.TempDir(), workerCLI(t, "worker-cli")))
	})

	t.Run("refuses a preparation after Close", func(t *testing.T) {
		f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
		require.NoError(t, f.Close())

		require.Error(t, f.PrepareCLIDirectory(t.TempDir(), workerCLI(t, "worker-cli")))
	})
}

// Concurrent preparations of one factory prepare one directory. A second
// preparation that ran beside the first would remove the first one's
// directory as a leftover of an ended process, and the link that the factory
// then advertises would be gone.
func TestFactory_PrepareCLIDirectoryOnceUnderConcurrentCalls(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
	t.Cleanup(func() { _ = f.Close() })
	dataDir := t.TempDir()
	target := workerCLI(t, "worker-cli")

	const callers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	succeeded := 0
	for range callers {
		wg.Go(func() {
			if f.PrepareCLIDirectory(dataDir, target) == nil {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	assert.Equal(t, 1, succeeded, "one preparation wins, and every other one is refused")
	link := envValue(t, spawnAll(t, f)["agent"], controlenv.CLIVariable)
	require.NotEmpty(t, link)
	assert.FileExists(t, link, "no concurrent preparation removed the advertised link")
}

// Close removes the directory of this Worker process, and only the link: the
// executable stays.
func TestFactory_CloseRemovesTheCLIDirectory(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
	target := workerCLI(t, "worker-cli")
	require.NoError(t, f.PrepareCLIDirectory(t.TempDir(), target))
	link := envValue(t, spawnAll(t, f)["agent"], controlenv.CLIVariable)

	require.NoError(t, f.Close())

	assert.NoDirExists(t, filepath.Dir(link))
	assert.FileExists(t, target)
}

// The whole chain, as a process that the Worker spawns sees it: the factory's
// link, applied to the environment by controlenv.Apply, makes a bare `leapmux`
// run the Worker's CLI ahead of another `leapmux` on PATH.
func TestFactory_SpawnedProcessRunsTheWorkerCLIByName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in CLI is a POSIX shell script")
	}
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}
	t.Cleanup(func() { _ = f.Close() })
	require.NoError(t, f.PrepareCLIDirectory(t.TempDir(), workerCLI(t, "worker-cli")))
	installed := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(installed, "leapmux"), "#!/bin/sh\necho 'installed-cli'\n")

	for kind, envs := range spawnAll(t, f) {
		env := controlenv.Apply([]string{"PATH=" + installed + ":/usr/bin:/bin"}, envs)
		cmd := exec.Command("/bin/sh", "-c", `leapmux; "$LEAPMUX_CONTROL_CLI"`)
		cmd.Env = env
		out, err := cmd.Output()
		require.NoError(t, err, kind)
		assert.Equal(t, "worker-cli\nworker-cli\n", string(out),
			"a %s finds the Worker's CLI by name and through LEAPMUX_CONTROL_CLI", kind)
	}
}

// TestFactory_SpawnRefusesEmptyUserID pins the local-IPC minting boundary:
// a zero user id must fail the spawn rather than building a Router as nobody
// (the same fail-closed rule ChannelOpen applies on the E2EE path).
//
// It must return service.ErrMissingIdentity specifically, not just any error:
// spawnControlIPC keys on that sentinel to decide FATAL-vs-degrade, so a plain
// errors.New here would silently make the spawn start without remote control
// instead of failing the tab.
func TestFactory_SpawnRefusesEmptyUserID(t *testing.T) {
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A"}

	_, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.UserID{},
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.Error(t, err, "spawn with a zero user id must fail")
	assert.Nil(t, cleanup)
	assert.ErrorIs(t, err, service.ErrMissingIdentity,
		"the sentinel is what makes the caller treat this as fatal rather than degradable")

	_, cleanup, err = f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   userid.UserID{},
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.Error(t, err, "terminal spawn with a zero user id must fail")
	assert.Nil(t, cleanup)
	assert.ErrorIs(t, err, service.ErrMissingIdentity)
}

func TestFactory_NilBackendsReturnUnimplemented(t *testing.T) {
	bus := service.NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	tabTunnels := service.NewTabTunnelStore(bus)
	f := &controlipc.Factory{
		SocketDir: socketDirectory(t),
		WorkerID:  "worker-A",
		// The store is what lets a tunnel call reach the Router's two nil
		// checks. Without it, the handler refuses the call first.
		TabTunnels: tabTunnels,
	}
	t.Cleanup(func() { _ = f.Close() })

	envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)

	client := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), unaryTestClient)

	// Nil LocalDispatcher returns gRPC Unimplemented (12) in-band, not Unknown (2).
	resp, err := client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{
		Method: "worker./leapmux.v1.WorkerAgentService/ListAgents",
	})
	require.NoError(t, err)
	require.NotNil(t, resp.GetError())
	assert.Equal(t, int32(12), resp.GetError().GetCode())

	// Nil CrossWorker returns Connect CodeUnimplemented.
	_, err = client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{
		Method:         "worker./leapmux.v1.WorkerAgentService/ListAgents",
		TargetWorkerId: "worker-B",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))

	// Nil HubBridge returns Connect CodeUnimplemented.
	_, err = client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{
		Method: "hub./leapmux.v1.WorkspaceService/LocateTab",
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))

	// Nil CrossWorker leaves the Router without a sibling tunnel opener, and
	// nil LocalTunnels leaves it without a local dialer. Each answers Connect
	// CodeUnimplemented, and neither panics on a typed nil.
	for _, targetWorkerID := range []string{"worker-B", ""} {
		stream, err := client.OpenTunnelSession(t.Context(), &leapmuxv1.OpenTunnelSessionRequest{
			TargetWorkerId: targetWorkerID, TargetAddr: "127.0.0.1", TargetPort: 8080,
		})
		if err == nil {
			_, err = stream.Receive()
		}
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err), "target worker %q", targetWorkerID)
	}
	assert.Empty(t, tabTunnels.Sessions(userid.MustNew("user-1")))
}

// The Factory gives its store to each socket that it spawns, so a session that
// a process of a tab opens is visible to the Worker's service.
func TestFactory_SpawnedSocketRegistersTunnelSessions(t *testing.T) {
	bus := service.NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	tabTunnels := service.NewTabTunnelStore(bus)
	local := &controlipctest.LocalTunnels{}
	f := &controlipc.Factory{
		SocketDir:    socketDirectory(t),
		WorkerID:     "worker-A",
		LocalTunnels: local,
		TabTunnels:   tabTunnels,
	}
	t.Cleanup(func() { _ = f.Close() })
	user := userid.MustNew("user-1")
	envs, cleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
		UserID:   user,
		WorkerID: "worker-A",
		TabID:    "term-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)

	client := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), (*hubtransport.Endpoint).StreamClient)

	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	t.Cleanup(cancel)
	stream, err := client.OpenTunnelSession(ctx, &leapmuxv1.OpenTunnelSessionRequest{TargetAddr: "127.0.0.1", TargetPort: 8080})
	require.NoError(t, err)
	opened, err := stream.Receive()
	require.NoError(t, err)
	require.NotEmpty(t, opened.GetOpened().GetSessionId())

	sessions := tabTunnels.Sessions(user)
	require.Len(t, sessions, 1)
	assert.Equal(t, opened.GetOpened().GetSessionId(), sessions[0].GetSessionId())
	assert.Equal(t, "term-1", sessions[0].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, sessions[0].GetTabType())
	assert.Equal(t, "worker-A", sessions[0].GetTargetWorkerId(), "an empty target selects this Worker")
	assert.Equal(t, "127.0.0.1", sessions[0].GetTargetAddr())
	assert.Equal(t, uint32(8080), sessions[0].GetTargetPort())
}

// The Factory gives its lifetime to each socket that it spawns. A stop of the
// Worker ends that lifetime before the factory closes the sockets, so a tunnel
// session of a tab states the reason of its end first.
func TestFactory_SpawnedSocketEndsTunnelSessionsWhenTheWorkerStops(t *testing.T) {
	bus := service.NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	lifetime, stopWorker := context.WithCancel(context.Background())
	t.Cleanup(stopWorker)
	f := &controlipc.Factory{
		SocketDir:    socketDirectory(t),
		WorkerID:     "worker-A",
		LocalTunnels: &controlipctest.LocalTunnels{},
		TabTunnels:   service.NewTabTunnelStore(bus),
		Lifetime:     lifetime,
	}
	t.Cleanup(func() { _ = f.Close() })
	envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{
		UserID:   userid.MustNew("user-1"),
		WorkerID: "worker-A",
		TabID:    "agent-1",
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)
	client := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), (*hubtransport.Endpoint).StreamClient)
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	t.Cleanup(cancel)
	stream, err := client.OpenTunnelSession(ctx, &leapmuxv1.OpenTunnelSessionRequest{TargetAddr: "127.0.0.1", TargetPort: 8080})
	require.NoError(t, err)
	opened, err := stream.Receive()
	require.NoError(t, err)
	require.NotNil(t, opened.GetOpened())

	stopWorker()

	msg, err := stream.Receive()
	require.NoError(t, err)
	requireSessionEnded(t, msg.GetEnded(), endWorkerStopping)
}

type resumeRouteRecorder struct {
	local, relay, hub atomic.Int32
}

func (r *resumeRouteRecorder) GetBearer(context.Context, userid.UserID) (string, error) {
	r.relay.Add(1)
	return "", errors.New("relay delegation recorder stopped the call")
}

func (*resumeRouteRecorder) DropBearer(context.Context, userid.UserID, string) error { return nil }

func (r *resumeRouteRecorder) CallHub(_ context.Context, _ userid.UserID, _ string, payload []byte) ([]byte, error) {
	r.hub.Add(1)
	return payload, nil
}

func TestFactory_ResumeAuthority(t *testing.T) {
	t.Parallel()
	const workerMethod = "/leapmux.v1.WorkerAgentService/ListAgents"
	const hubMethod = "/leapmux.v1.WorkspaceService/LocateTab"
	const denied = connect.CodePermissionDenied
	recorder := &resumeRouteRecorder{}
	dispatcher := channel.NewDispatcher()
	dispatcher.Handle(workerMethod, channel.Registration{}, func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		recorder.local.Add(1)
		_ = w.SendResponse(channelwire.NewPayloadResponse(req.GetPayload()))
	})
	endpoint, err := hubtransport.New("http://127.0.0.1:1")
	require.NoError(t, err)
	relay := crossworker.New(t.Context(), endpoint, nil, recorder)
	t.Cleanup(relay.Close)
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A", Dispatcher: dispatcher, CallSource: controlipctest.SourceOfToken, CrossWorker: relay, HubBridge: recorder}
	t.Cleanup(func() { _ = f.Close() })
	user := userid.MustNew("user-1")
	newDecision := func() *agent.ResumeOutput {
		var decision *agent.ResumeOutput
		decision = agent.NewResumeOutput("saved", "saved", func(agent.ResumeProof) error {
			return decision.CommitIfPending(func() error { return nil })
		}, nil)
		return decision
	}
	launch := func(tabID string, authority *agent.ResumeOutput) (func(bool), func(), []string) {
		t.Helper()
		envs, cleanup, err := f.AgentSpawning(service.AgentSpawnInfo{UserID: user, WorkerID: "worker-A", TabID: tabID, ResumeAuthority: authority})
		require.NoError(t, err)
		t.Cleanup(cleanup)
		client := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), unaryTestClient)
		return func(admitted bool) {
				t.Helper()
				localCalls, relayCalls, hubCalls := recorder.local.Load(), recorder.relay.Load(), recorder.hub.Load()
				// Route only after the minted token passes the per-launch admission check.
				payload := []byte("body")
				reply, err := client.Whoami(t.Context(), &leapmuxv1.WhoamiRequest{})
				if admitted {
					require.NoError(t, err)
					assert.Equal(t, "agent-1", reply.GetTabId())
				} else {
					require.Equal(t, denied, connect.CodeOf(err))
				}
				local, err := client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: "worker." + workerMethod, Payload: payload})
				if admitted {
					require.NoError(t, err)
					assert.Equal(t, payload, local.GetPayload())
				} else {
					require.Equal(t, denied, connect.CodeOf(err))
				}
				_, err = client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: "worker." + workerMethod, TargetWorkerId: "worker-B"})
				if admitted {
					require.ErrorContains(t, err, "relay delegation recorder stopped the call")
				} else {
					require.Equal(t, denied, connect.CodeOf(err))
				}
				hub, err := client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: "hub." + hubMethod, Payload: payload})
				if admitted {
					require.NoError(t, err)
					assert.Equal(t, payload, hub.GetPayload())
					localCalls++
					relayCalls++
					hubCalls++
				} else {
					require.Equal(t, denied, connect.CodeOf(err))
				}
				assert.Equal(t, localCalls, recorder.local.Load())
				assert.Equal(t, relayCalls, recorder.relay.Load())
				assert.Equal(t, hubCalls, recorder.hub.Load())
			}, func() {
				cleanup()
				_, err := client.Whoami(t.Context(), &leapmuxv1.WhoamiRequest{})
				assert.Error(t, err)
			}, envs
	}

	original := newDecision()
	oldCall, oldCleanup, oldEnv := launch("agent-1", original)
	oldCall(false)
	require.NoError(t, original.Confirm(agent.ResumeProof{ExpectedID: "saved", ObservedID: "saved"}))
	oldCall(true)
	rejected := newDecision()
	rejectedCall, _, _ := launch("rejected", rejected)
	rejected.Reject(assert.AnError)
	rejectedCall(false)

	oldCleanup()
	replacement := newDecision()
	replacementCall, _, replacementEnv := launch("agent-1", replacement)
	replacementCall(false)
	require.NoError(t, replacement.Confirm(agent.ResumeProof{ExpectedID: "saved", ObservedID: "saved"}))
	replacementCall(true)
	oldClient := ipcServiceClient(t, envValue(t, replacementEnv, "LEAPMUX_CONTROL_SOCK"), envValue(t, oldEnv, "LEAPMUX_CONTROL_TOKEN"), unaryTestClient)
	_, err = oldClient.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: "worker." + workerMethod})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	rejectedCall(false)
	assert.EqualValues(t, 2, recorder.local.Load())

	envs, cleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{UserID: user, WorkerID: "worker-A", TabID: "term"})
	require.NoError(t, err)
	defer cleanup()
	assert.Equal(t, "term", dialAndWhoami(t, envs).GetTabId())
	terminal := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), unaryTestClient)
	reply, err := terminal.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: "worker." + workerMethod, Payload: []byte("terminal")})
	require.NoError(t, err)
	assert.Equal(t, []byte("terminal"), reply.GetPayload())
	assert.EqualValues(t, 3, recorder.local.Load())
}

func TestFactory_RewritesCallingAgentForOwnerAndWorker(t *testing.T) {
	t.Parallel()

	const method = "/leapmux.v1.WorkerAgentService/ListAgents"
	const worker = "worker-A"
	old := channel.CallingAgent{ID: "source", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}
	replacement := channel.CallingAgent{ID: "replacement", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}
	owner := userid.MustNew("owner")
	dispatchEntered := make(chan struct{})
	releaseDispatch := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseDispatch) })
	defer release()
	dispatcher := channel.NewDispatcher()
	dispatcher.Handle(method, channel.Registration{}, func(ctx context.Context, caller channel.Caller, request *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		if string(request.GetPayload()) == "in-progress" {
			close(dispatchEntered)
			select {
			case <-releaseDispatch:
			case <-ctx.Done():
				return
			}
		}
		payload, err := json.Marshal(caller.Agents)
		if err != nil {
			panic(err)
		}
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	})

	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: worker, Dispatcher: dispatcher}
	t.Cleanup(func() { require.NoError(t, f.Close()) })

	caller := func(user userid.UserID, tab, host string) func(string) ([]channel.CallingAgent, error) {
		t.Helper()
		envs, cleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{
			UserID: user, WorkerID: host, TabID: tab, Agents: []channel.CallingAgent{old},
		})
		require.NoError(t, err)
		t.Cleanup(cleanup)
		client := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), unaryTestClient)
		return func(payload string) ([]channel.CallingAgent, error) {
			out, err := client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: "worker." + method, Payload: []byte(payload)})
			if err != nil {
				return nil, err
			}
			var agents []channel.CallingAgent
			err = json.Unmarshal(out.GetPayload(), &agents)
			return agents, err
		}
	}
	target := caller(owner, "same", worker)
	foreign := caller(userid.MustNew("other"), "foreign", worker)
	remote := caller(owner, "remote", "worker-B")
	expect := func(call func(string) ([]channel.CallingAgent, error), agent channel.CallingAgent) {
		t.Helper()
		ancestry, err := call("")
		require.NoError(t, err)
		assert.Equal(t, []channel.CallingAgent{agent}, ancestry)
	}
	expect(target, old)
	type result struct {
		ancestry []channel.CallingAgent
		err      error
	}
	accepted := make(chan result, 1)
	go func() {
		ancestry, err := target("in-progress")
		accepted <- result{ancestry, err}
	}()
	ctx := testutil.WallClockContext(t)
	select {
	case <-dispatchEntered:
	case <-ctx.Done():
		t.Fatal("the request did not enter IPC dispatch")
	}
	f.RewriteCallingAgent(owner, worker, old.ID, replacement)
	expect(target, replacement)
	expect(foreign, old)
	expect(remote, old)
	release()
	select {
	case result := <-accepted:
		require.NoError(t, result.err)
		assert.Equal(t, []channel.CallingAgent{old}, result.ancestry)
	case <-ctx.Done():
		t.Fatal("the in-progress request did not complete")
	}
}
