package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// newOrphanReconcilerHarness builds a worker DB + TabPayloadStore +
// reconciler and returns the lever to inject the hub's view via a
// mutable response the test owns.
//
// The injector takes the owner scope first because a hub response is only
// authoritative for the owner it names: `setFake("user-1", nil, nil)` means
// "user-1 has no tabs left", which is a reap instruction for user-1 and says
// nothing at all about anyone else.
func newOrphanReconcilerHarness(t *testing.T, opts OrphanReconcilerOptions, applyArchive archiveApplyFunc) (
	*db.Queries,
	*TabPayloadStore,
	*OrphanReconciler,
	func(string, []*leapmuxv1.WorkerTabState, error),
	*recordingTeardown,
) {
	t.Helper()
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(context.Background(), sqlDB))
	q := db.New(sqlDB)
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	files := NewTabPayloadStore(q, bus, &WorktreeLifecycle{}, func() string { return "imac" })

	// Guarded: Run drives listFn on its own goroutine, so a test that changes
	// the hub's answer while the reconciler is running (to model a channel
	// that settles after a failed pass) would otherwise race the read.
	var (
		fakeMu   sync.Mutex
		fakeResp *leapmuxv1.ListOwnedTabsForWorkerResponse
		fakeErr  error
	)
	listFn := func(_ context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		return fakeResp, fakeErr
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(testWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	quakes := NewQuakeTerminalStore()
	teardown := &recordingTeardown{q: q, files: files, quakes: quakes}
	if opts.BeginTabReconciliation == nil {
		opts.BeginTabReconciliation = fixedReconciliationPassWithArchive(teardown.closeTab, applyArchive)
	}
	if opts.ResumeAgents == nil {
		opts.ResumeAgents = func([]string) {}
	}
	if opts.ListOpenQuakeTerminals == nil {
		opts.ListOpenQuakeTerminals = quakes.ListOpen
	}
	// These tests assert WHAT a reap does, not WHEN it is due, and they drive
	// single passes on a real clock. Disable the grace so each one still reaps
	// in one pass. The grace itself has its own tests, which drive a fake clock
	// across the window: see TestReconcileTabs_* in orphan_reconciler_gc_test.go.
	if opts.TabGrace == 0 {
		opts.TabGrace = -1
	}
	rec := NewOrphanReconciler(q, listFn, opts)
	setFake := func(ownerUserID string, tabs []*leapmuxv1.WorkerTabState, err error) {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		for _, tab := range tabs {
			if tab.GetArchiveState() == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_UNSPECIFIED {
				tab.ArchiveState = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
			}
		}
		fakeResp = &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: ownerUserID, TabStates: tabs}
		fakeErr = err
	}
	return q, files, rec, setFake, teardown
}

// testWriter routes slog output through testing.TB.Log so failing
// tests print log lines but passing tests stay quiet.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) { w.t.Log(string(p)); return len(p), nil }

// TestNewOrphanReconciler_RefusesAListFnWithoutArchiveHooks pins the
// constructor guard that reconcileOnce depends on.
//
// A reconciler that reads the Hub's tab state MUST be able to apply it, so the
// hooks are required rather than optional. reconcileOnce relies on exactly that
// and calls applyArchiveState unconditionally: a nil check there would read as
// "the hooks are optional", and a wiring that omitted one would then converge
// while it silently skipped every archive transition. The panic is what keeps
// that wiring impossible, so it is the thing to pin.
func TestNewOrphanReconciler_RequiresResumeWithHubReads(t *testing.T) {
	t.Parallel()
	listFn := func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		return &leapmuxv1.ListOwnedTabsForWorkerResponse{}, nil
	}
	factory := fixedReconciliationPass(func(leapmuxv1.TabType, string, string) {})
	assert.Panics(t, func() {
		NewOrphanReconciler(nil, listFn, OrphanReconcilerOptions{BeginTabReconciliation: factory})
	})
	assert.NotPanics(t, func() {
		NewOrphanReconciler(nil, listFn, OrphanReconcilerOptions{BeginTabReconciliation: factory, ResumeAgents: func([]string) {}})
	})
}

func TestNewOrphanReconciler_LocalOnlyNeedsNoArchiveHooks(t *testing.T) {
	t.Parallel()

	assert.NotPanics(t, func() {
		NewOrphanReconciler(nil, nil, OrphanReconcilerOptions{
			BeginTabReconciliation: fixedReconciliationPass(func(leapmuxv1.TabType, string, string) {}),
		})
	})
}

func TestOrphanReconciler_FileTab_MissingOnHub_Revoked(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	// Local row that the hub no longer knows about.
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	setFake("user-1", nil, nil)

	// Manually drive a single pass — Run loop semantics are exercised by
	// the Trigger test below.
	require.True(t, runOnce(ctx, rec), "the pass must converge")

	rows, err := q.ListAllWorkerTabPayloads(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows, "stale local file tab should have been revoked")
}
func TestOrphanReconciler_Agent_MissingOnHub_Closed(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "ghost-agent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	agent, err := q.GetAgentByID(ctx, "ghost-agent")
	require.NoError(t, err)
	assert.True(t, agent.ClosedAt.Valid, "stale agent should have been closed locally")
}

func TestOrphanReconciler_Terminal_MissingOnHub_Closed(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:     "ghost-term", // screen is NOT NULL; an empty byte slice satisfies the constraint.
		Screen: []byte{},
	}))
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	term, err := q.GetTerminal(ctx, "ghost-term")
	require.NoError(t, err)
	assert.True(t, term.ClosedAt.Valid, "stale terminal should have been closed locally")
}

// recordingTeardown stands in for the Service's per-type teardown hooks, which
// the reconciler now requires. It records which ids it was handed AND performs
// the real DB close, so a test can assert both the delegation (the reconciler's
// own job: spot staleness and hand off) and the storage effect.
//
// It replaces the old fakeAgentStopper / fakeTerminalStopper pair. Those existed
// to observe the reconciler's narrower fallback tier -- a DB close plus a bare
// process stop -- which has been deleted: stopping the subprocess is now part of
// the one shared teardown an online close runs, so there is no separate stopper
// to fake.
type recordingTeardown struct {
	q      *db.Queries
	files  *TabPayloadStore
	quakes *QuakeTerminalStore

	agents    []string
	terminals []string
	fileTabs  []string
}

// closeTab stands in for the proved tab close of (*Service), which this harness
// has no Service to call. It records which ids it was handed AND performs the
// real storage effect, so a test can assert both the delegation (the
// reconciler's own job: spot staleness and hand off) and the result.
//
// It is faithful to what that close does for a payload-backed tab -- delete the
// worker_tab_payloads row -- and it drives the real
// TabPayloadStore, so the tests still assert against real storage rather than
// against what a mock was told to return.
//
// One method, not three: it replaces the old per-type fakes, which existed to
// observe the reconciler's deleted fallback tier.
func (r *recordingTeardown) closeTab(tabType leapmuxv1.TabType, userID, tabID string) {
	ctx := context.Background()
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		r.agents = append(r.agents, tabID)
		_, _ = r.q.CloseAgent(ctx, tabID)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		r.terminals = append(r.terminals, tabID)
		if r.quakes != nil && r.quakes.Has(tabID) {
			r.quakes.Delete(tabID)
			return
		}
		_, _ = r.q.CloseTerminal(ctx, tabID)
	case leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_IMAGE,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
		leapmuxv1.TabType_TAB_TYPE_BROWSER,
		leapmuxv1.TabType_TAB_TYPE_USAGE,
		leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
		leapmuxv1.TabType_TAB_TYPE_MEMORY,
		leapmuxv1.TabType_TAB_TYPE_AUTOMATION,
		leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT,
		leapmuxv1.TabType_TAB_TYPE_OVERVIEW,
		leapmuxv1.TabType_TAB_TYPE_SEARCH,
		leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		r.fileTabs = append(r.fileTabs, tabID)
		_ = r.files.RevokeRow(ctx, userID, tabID)
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP:
	}
}

// TestOrphanReconciler_Agent_MissingOnHub_StopsInMemory asserts the reconciler
// hands a hub-absent agent to the shared per-type teardown, which is what stops
// the live exec.Cmd. Without that hop the subprocess keeps running until the
// worker process exits -- closed_at alone only prevents a respawn.
func TestOrphanReconciler_Agent_MissingOnHub_StopsInMemory(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "ghost-agent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	agent, err := q.GetAgentByID(ctx, "ghost-agent")
	require.NoError(t, err)
	assert.True(t, agent.ClosedAt.Valid, "stale agent row must be closed in SQLite")
	assert.Equal(t, []string{"ghost-agent"}, teardown.agents,
		"reconciler must hand the stale agent to the shared teardown -- which stops the exec.Cmd, clears runtime state and runs the registered cleanups -- rather than only closing the row")
}

// TestOrphanReconciler_Terminal_MissingOnHub_StopsInMemory mirrors the agent
// variant for terminal subprocesses (PTY-attached shells). The shared teardown
// uses RemoveTerminal, which also drops the manager's terminals/meta/exitDone
// entries -- the deleted fallback leaked one set per reaped terminal.
func TestOrphanReconciler_Terminal_MissingOnHub_StopsInMemory(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: "ghost-term", Screen: []byte{},
	}))
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	term, err := q.GetTerminal(ctx, "ghost-term")
	require.NoError(t, err)
	assert.True(t, term.ClosedAt.Valid, "stale terminal row must be closed in SQLite")
	assert.Equal(t, []string{"ghost-term"}, teardown.terminals,
		"reconciler must hand the stale terminal to the shared teardown so the PTY shell is reaped now")
}

// TestOrphanReconciler_Agent_PresentOnHub_DoesNotStop is the don't-overreach
// test: when the hub still references the agent, the reconciler must not hand it
// to the teardown at all (otherwise every live agent would be killed hourly).
func TestOrphanReconciler_Agent_PresentOnHub_DoesNotStop(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "live-agent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", []*leapmuxv1.WorkerTabState{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "live-agent"}},
	}, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	agent, err := q.GetAgentByID(ctx, "live-agent")
	require.NoError(t, err)
	assert.False(t, agent.ClosedAt.Valid, "agent still referenced by hub must stay open")
	assert.Empty(t, teardown.agents, "live agent must NOT receive a stop signal")
}

// A QUAKE terminal -- the shell behind the quake panel -- has no CRDT tab, so
// the hub can never list it. Compared against the hub like any other terminal
// it would look absent on every single pass and be reaped the moment the grace
// expired, which kills a live shell that the user types in. Its liveness is a
// question about its working DIRECTORY, which only this worker's own tables can
// answer.
//
// This is the regression test for that: it is the whole reason the
// directory->shell link lives on the worker rather than in the browser.
func TestOrphanReconciler_QuakeTerminal_DirectoryStillHasATab_Survives(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "live-agent", WorkingDir: "/repo", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, created := teardown.quakes.RegisterOrAdopt(QuakeTerminal{ID: "quake", WorkingDir: "/repo"})
	require.True(t, created)
	// The hub lists the agent tab and knows nothing of the quake terminal,
	// which is the steady state for every quake panel the user ever opened.
	setFake("user-1", []*leapmuxv1.WorkerTabState{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "live-agent"}},
	}, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	assert.True(t, teardown.quakes.Has("quake"), "a directory with a live tab keeps its shell")
	assert.Empty(t, teardown.terminals, "a live quake terminal must NOT be handed to the teardown")
}

// The opposite case: the last tab in a directory going away takes the shell
// with it. The agent pass of the SAME pass is what closes that tab, which is why
// the quake pass runs after it -- run earlier it would still read the row as
// open and leave the shell alive for a whole interval.
func TestOrphanReconciler_QuakeTerminal_DirectoryHasNoTabsLeft_Closed(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "ghost-agent", WorkingDir: "/repo", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, created := teardown.quakes.RegisterOrAdopt(QuakeTerminal{ID: "quake", WorkingDir: "/repo"})
	require.True(t, created)
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	assert.False(t, teardown.quakes.Has("quake"), "a directory with no tabs left loses its shell")
	assert.Contains(t, teardown.terminals, "quake")
}

// A tab in ANOTHER directory is not a reference. Without the per-directory
// grouping the reap would ask "are there any tabs at all?" and one unrelated
// agent anywhere on the worker would keep every quake shell alive.
func TestOrphanReconciler_QuakeTerminal_ATabInAnotherDirectoryIsNoReference(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "elsewhere", WorkingDir: "/other", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, created := teardown.quakes.RegisterOrAdopt(QuakeTerminal{ID: "quake", WorkingDir: "/repo"})
	require.True(t, created)
	setFake("user-1", []*leapmuxv1.WorkerTabState{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "elsewhere"}},
	}, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	assert.False(t, teardown.quakes.Has("quake"), "/other does not keep /repo's shell alive")
	assert.Contains(t, teardown.terminals, "quake")
}

func TestOrphanReconciler_ReapsQuakeWhenSQLiteTablesEmpty(t *testing.T) {
	t.Parallel()

	_, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	_, created := teardown.quakes.RegisterOrAdopt(QuakeTerminal{ID: "orphan-quake", WorkingDir: "/empty-worker"})
	require.True(t, created)
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must run and converge even when SQLite tables are empty")

	assert.False(t, teardown.quakes.Has("orphan-quake"), "an orphaned quake terminal must be reaped when SQLite has zero rows")
	assert.Contains(t, teardown.terminals, "orphan-quake")
}

func TestOrphanReconciler_AppliesArchiveStateBeforeConvergence(t *testing.T) {
	t.Parallel()

	var calls []leapmuxv1.WorkspaceArchiveState
	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, func(_ context.Context, state leapmuxv1.WorkspaceArchiveState, _ userid.UserID, tabs []*leapmuxv1.TabIdent) ([]string, error) {
		calls = append(calls, state)
		require.Equal(t, "agent-archived", tabs[0].GetTabId())
		return nil, nil
	})
	require.NoError(t, q.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-archived", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", []*leapmuxv1.WorkerTabState{{
		Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-archived"},
		ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
	}}, nil)

	require.True(t, runOnce(t.Context(), rec))
	assert.Equal(t, []leapmuxv1.WorkspaceArchiveState{
		leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
	}, calls)
	assert.Empty(t, teardown.agents)
}

// The archive pass forwards the response's owner with each bucket, so a
// payload-backed tab stays addressable: worker_tab_payloads is keyed (user_id,
// tab_id), and an id without its owner addresses no row. A row that addresses
// no tab, or that states a type this worker cannot archive, drops out of the
// pass and does not stop it.
func TestOrphanReconciler_ArchivePassForwardsTheResponseOwner(t *testing.T) {
	t.Parallel()

	received := map[leapmuxv1.WorkspaceArchiveState][]*leapmuxv1.TabIdent{}
	owners := map[leapmuxv1.WorkspaceArchiveState]string{}
	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, func(_ context.Context, state leapmuxv1.WorkspaceArchiveState, owner userid.UserID, tabs []*leapmuxv1.TabIdent) ([]string, error) {
		received[state] = append(received[state], tabs...)
		owners[state] = owner.String()
		return nil, nil
	})
	require.NoError(t, q.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-active", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	archivedFile := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "file-a"}
	activeAgent := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-active"}
	archived := leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	active := leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	setFake("user-a", []*leapmuxv1.WorkerTabState{
		{Tab: archivedFile, ArchiveState: archived},
		{Tab: activeAgent, ArchiveState: active},
		// A row that addresses no tab.
		{ArchiveState: archived},
		// A row whose type a newer hub knows and this worker does not.
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType(99), TabId: "future"}, ArchiveState: archived},
	}, nil)

	require.True(t, runOnce(t.Context(), rec), "a row the worker cannot classify must not stop the pass")
	require.Len(t, received[archived], 1)
	assert.True(t, proto.Equal(archivedFile, received[archived][0]), "got %v", received[archived][0])
	assert.Equal(t, "user-a", owners[archived], "the archived FILE tab must travel with the response's owner")
	require.Len(t, received[active], 1)
	assert.True(t, proto.Equal(activeAgent, received[active][0]), "got %v", received[active][0])
	assert.Equal(t, "user-a", owners[active])
	assert.Empty(t, teardown.agents, "the agent the hub lists is not reaped")
}

func TestOrphanReconciler_ArchiveFailurePreventsConvergenceAndReaping(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, func(context.Context, leapmuxv1.WorkspaceArchiveState, userid.UserID, []*leapmuxv1.TabIdent) ([]string, error) {
		return nil, assert.AnError
	})
	require.NoError(t, q.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-live", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", []*leapmuxv1.WorkerTabState{{
		Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-live"},
		ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
	}}, nil)

	assert.False(t, runOnce(t.Context(), rec))
	assert.Empty(t, teardown.agents)
}

// TestOrphanReconciler_ResumesUnarchivedAgentsWithoutWaitingForConvergence
// pins the resume timing, and it is the INVERSE of what this pass first did.
//
// The resume used to be held until the whole pass converged, so that it could
// not race an orphan close from that same pass. It cannot race one: the resume
// list and the reap set are disjoint by construction. Both derive from ONE hub
// response -- a resumed id comes from a tab the hub LISTED, and reconcileAgents
// reaps only ids the hub OMITTED.
//
// The hold cost a real delay. Any unrelated tab sitting inside its orphan grace
// window keeps the pass non-converged, so an unarchive the user just asked for
// waited on a countdown that had nothing to do with it -- which is exactly the
// state this test sets up.
func TestOrphanReconciler_ResumesUnarchivedAgentsWithoutWaitingForConvergence(t *testing.T) {
	t.Parallel()

	now := time.Now()
	firstApply := true
	var resumed []string
	q, _, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		Now:      func() time.Time { return now },
		TabGrace: 10 * time.Second,

		ResumeAgents: func(agentIDs []string) {
			resumed = append(resumed, agentIDs...)
		},
	}, func(context.Context, leapmuxv1.WorkspaceArchiveState, userid.UserID, []*leapmuxv1.TabIdent) ([]string, error) {
		if firstApply {
			firstApply = false
			return []string{"agent-active"}, nil
		}
		return nil, nil
	})
	for _, agentID := range []string{"agent-active", "agent-stale"} {
		require.NoError(t, q.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: agentID, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
	}
	setFake("user-1", []*leapmuxv1.WorkerTabState{{
		Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-active"},
		ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
	}}, nil)

	// agent-stale is absent from the hub list, so this pass starts its grace
	// clock and reports NON-converged. The resume must not wait on that.
	assert.False(t, runOnce(t.Context(), rec), "the stale tab still waits for its close grace")
	assert.Equal(t, []string{"agent-active"}, resumed,
		"an unarchived agent resumes on the pass that unarchived it, whatever an unrelated tab's grace is doing")

	// The edge does not repeat: the second pass reports no changed row, so the
	// agent is not scheduled twice.
	now = now.Add(11 * time.Second)
	assert.True(t, runOnce(t.Context(), rec))
	assert.Equal(t, []string{"agent-active"}, resumed, "a converged pass must not resume the same agent again")
}

func TestOrphanReconciler_ListError_DoesNotPanic_DoesNotCloseRows(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "live", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "live-agent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", nil, errors.New("hub unavailable"))

	require.False(t, runOnce(ctx, rec),
		"a failed hub leg must report NON-convergence -- that bool is what the retry backoff keys off")

	rows, err := q.ListAllWorkerTabPayloads(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "list error must not revoke live rows")
	agent, err := q.GetAgentByID(ctx, "live-agent")
	require.NoError(t, err)
	assert.False(t, agent.ClosedAt.Valid, "list error must not close live agents")
}

func TestOrphanReconciler_TriggerRunsPassImmediately(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		// A long interval keeps the tick from racing with Trigger.
		Interval: time.Hour,
	}, ignoreHarnessArchiveState)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	setFake("user-1", nil, nil)

	go rec.Run(ctx)
	// Run kicks off one pass at start; wait for it to settle.
	require.Eventually(t, func() bool {
		rows, err := q.ListAllWorkerTabPayloads(ctx)
		return err == nil && len(rows) == 0
	}, 2*time.Second, 10*time.Millisecond, "startup pass should revoke the orphan")

	// Add another orphan and confirm Trigger fires a fresh pass.
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost2", Payload: filePayload(testutil.NativeAbsPath("/r/b.go")),
	}))
	rec.Trigger()
	require.Eventually(t, func() bool {
		rows, err := q.ListAllWorkerTabPayloads(ctx)
		return err == nil && len(rows) == 0
	}, 2*time.Second, 10*time.Millisecond, "Trigger should run another pass")

	cancel()
	rec.Stop(nil)
}

// TestOrphanReconciler_RetriesAfterHubListFailure pins the convergence
// guarantee the reconnect Trigger is supposed to provide.
//
// Trigger() fires when the worker reconnects, which is precisely when the hub
// RPC is most likely to be answered by a channel that has not settled yet. That
// one shot used to be dropped on the floor -- a failed listFn logged a warning
// and returned, and nothing ran again until the next interval tick, an hour
// away by default. So a tab the user closed while the machine was asleep kept
// its process alive on the worker long after it woke up.
//
// The interval here is an hour, so anything that converges within the Eventually
// budget can only have come from the failure retry.
func TestOrphanReconciler_RetriesAfterHubListFailure(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		Interval: time.Hour,
	}, ignoreHarnessArchiveState)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	// The startup pass and any retry before the switch below both fail.
	setFake("user-1", nil, errors.New("channel not ready"))

	go rec.Run(ctx)
	// The failing passes must not reap anything -- a hub answer we never got
	// says nothing about which tabs still exist.
	require.Never(t, func() bool {
		rows, err := q.ListAllWorkerTabPayloads(ctx)
		return err == nil && len(rows) == 0
	}, 500*time.Millisecond, 50*time.Millisecond, "a failed hub list must not reap")

	// The channel settles. No Trigger and no tick: only the backoff retry can
	// pick this up.
	setFake("user-1", nil, nil)
	require.Eventually(t, func() bool {
		rows, err := q.ListAllWorkerTabPayloads(ctx)
		return err == nil && len(rows) == 0
	}, 10*time.Second, 20*time.Millisecond,
		"a pass whose hub leg failed must be retried without waiting for the interval")

	cancel()
	rec.Stop(nil)
}

// runOnce drives exactly one reconciliation pass and returns whether it
// CONVERGED -- the bool the seam exists to expose.
//
// It used to swallow that and return a literal nil, which made every
// `require.NoError(t, runOnce(...))` below unfailable: a regression that made
// reconcileOnce report false on every pass (a hub list error, a failed local
// probe, a blank owner scope) left all of them green as long as the specific
// rows each test inspected happened to line up.
//
// It calls the pass directly (through export_test.go) rather than starting Run
// and cancelling it after a sleep. The sleep was a window sized by the machine
// instead of by the state it waited for: the pass's DB writes take the same
// context Run does, so a cancel that landed mid-pass abandoned them, and the
// test then failed reporting that the reconciler had not closed a stale tab.
// Under -race with the whole package in parallel, 50 ms stopped being enough.
//
// Run's own loop semantics -- the startup pass, ticks, Trigger coalescing and
// the retry backoff -- are covered by the Trigger and retry tests below, which
// genuinely are about the loop.
func runOnce(ctx context.Context, rec *OrphanReconciler) bool {
	return rec.ReconcileOnceForTest(ctx)
}

// TestOrphanReconciler_FileTab_SharedTabIDStaysWithItsOwner pins the owner axis
// of the reconciler's hub-vs-local comparison.
//
// ListAllWorkerTabPayloads walks EVERY user's rows and the hub's owned-tab view is
// keyed by (user_id, tab_id), so two owners can legitimately hold the same
// client-minted FILE tab id. Keying the comparison by (tab_type, tab_id) alone
// would match user-b's local row against user-a's hub row, so the reconciler
// keys the hub rows by the response's owner and every local row by its own.
func TestOrphanReconciler_FileTab_SharedTabIDStaysWithItsOwner(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	const sharedTabID = "file-1700000000000-1"
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-a", TabID: sharedTabID, Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-b", TabID: sharedTabID, Payload: filePayload(testutil.NativeAbsPath("/r/b.go")),
	}))

	// The response is scoped to user-a and lists the shared id. user-a's row
	// matches it; user-b's row is outside the scope, so it is not "absent"
	// either. Neither is reaped.
	setFake("user-a", []*leapmuxv1.WorkerTabState{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: sharedTabID}},
	}, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	byUser := tabPayloadsByUser(t, q, ctx)
	require.Contains(t, byUser, "user-a")
	require.Contains(t, byUser, "user-b")
	assert.Equal(t, testutil.NativeAbsPath("/r/a.go"), filePathOf(t, byUser["user-a"]),
		"user-a must be reconciled against user-a's hub row, not user-b's")
	assert.Equal(t, testutil.NativeAbsPath("/r/b.go"), filePathOf(t, byUser["user-b"]),
		"user-b's row lies outside the response's scope, so it must survive")
}

// TestOrphanReconciler_FileTab_SharedTabIDReapsOnlyTheStaleOwner is the
// destructive half of the same aliasing bug: when only ONE of two owners
// sharing a tab id is still known to the hub, the owner-blind key lets the
// stale row match the live owner's entry -- so it is never reaped, and the
// dropped owner's row survives indefinitely under the live owner's cover.
//
// The response is scoped to user-b, the owner being reaped: that is what makes
// user-b's absence mean "dropped" rather than "not asked about". user-a's row
// shares the id but lies outside that scope, so the collision must not shield
// user-b's row, and the scope must not reap user-a's.
func TestOrphanReconciler_FileTab_SharedTabIDReapsOnlyTheStaleOwner(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	const sharedTabID = "file-1700000000000-1"
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-a", TabID: sharedTabID, Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-b", TabID: sharedTabID, Payload: filePayload(testutil.NativeAbsPath("/r/b.go")),
	}))

	// Only user-a's tab survives at the hub, so the response scoped to user-b
	// lists none of user-b's tabs.
	setFake("user-b", []*leapmuxv1.WorkerTabState{}, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	byUser := tabPayloadsByUser(t, q, ctx)
	require.Contains(t, byUser, "user-a", "the hub-known owner's row must survive")
	assert.Equal(t, testutil.NativeAbsPath("/r/a.go"), filePathOf(t, byUser["user-a"]),
		"and must not be confused with a stranger's row")
	assert.NotContains(t, byUser, "user-b",
		"the owner the hub no longer knows about must be reaped, not shielded by the collision")
}

// TestOrphanReconciler_FileTab_OutOfScopeOwnerIsNotReaped pins the invariant
// that makes the hub's owner-scoped ListOwnedTabsForWorker safe.
//
// The hub's query binds user_id, so its response enumerates ONE owner's tabs.
// This reconciler reaps by absence -- "not in the hub list" means "the CRDT
// dropped it" -- and ListAllWorkerTabPayloads walks every owner's local rows. Read
// a one-owner list as a universal absence and every other owner's live file
// tabs are destroyed (worktree link dropped, then the row revoked) on the next
// tick. That is a live data-loss bug, not a latent one, which is why the
// response declares its scope and this test holds the line.
func TestOrphanReconciler_FileTab_OutOfScopeOwnerIsNotReaped(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-a", TabID: "file-a", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-b", TabID: "file-b", Payload: filePayload(testutil.NativeAbsPath("/r/b.go")),
	}))
	// Link user-b's tab to a worktree: the reap drops that link FIRST, so an
	// unscoped reap is observable here even before the file-tab row goes.
	_, cwErr := q.CreateWorktree(ctx, db.CreateWorktreeParams{
		ID: "wt-b", WorktreePath: testutil.NativeAbsPath("/r/b"), RepoRoot: testutil.NativeAbsPath("/r"), RepoGitDir: testutil.NativeAbsPath("/r/.git"), BranchName: "b",
	})
	require.NoError(t, cwErr)
	require.NoError(t, q.AddWorktreeTab(ctx, db.AddWorktreeTabParams{
		WorktreeID: "wt-b", TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: "file-b", UserID: "user-b",
	}))

	// A response scoped to user-a, listing user-a's live tab. It says nothing
	// about user-b -- who is not "absent", merely not asked about.
	setFake("user-a", []*leapmuxv1.WorkerTabState{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "file-a"}},
	}, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	byUser := tabPayloadsByUser(t, q, ctx)
	require.Contains(t, byUser, "user-a", "the in-scope owner's listed tab must survive")
	require.Contains(t, byUser, "user-b",
		"a row owned by a user the response does not cover must be left alone, not reaped")

	links, err := q.CountWorktreeTabs(ctx, "wt-b")
	require.NoError(t, err)
	assert.Equal(t, int64(1), links, "the out-of-scope row's worktree link must survive too")
}

// TestOrphanReconciler_UndeclaredScopeReapsNothing covers the degenerate case:
// a response that specifies no owner is authoritative for nobody, so an empty tab
// list must not be read as "every local tab is an orphan". Fail closed -- a
// missed reap is a leak, an unfounded reap is data loss.
func TestOrphanReconciler_UndeclaredScopeReapsNothing(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		// Warn-level: the skipped pass logs at Warn and the harness default
		// only prints Errors, which would hide it.
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, ignoreHarnessArchiveState)
	ctx := context.Background()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-a", TabID: "file-a", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-a", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("", nil, nil)

	require.False(t, runOnce(ctx, rec),
		"an undeclared owner scope reaps nothing and must not claim to have converged")

	rows, err := q.ListAllWorkerTabPayloads(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "an unscoped response must not revoke file tabs")
	agent, err := q.GetAgentByID(ctx, "agent-a")
	require.NoError(t, err)
	assert.False(t, agent.ClosedAt.Valid, "an unscoped response must not close agents either")
}

// tabPayloadsByUser indexes every worker_tab_payloads row by owner. The tests above
// deliberately share one tab id across owners, so the owner is the only usable
// index key.
func tabPayloadsByUser(t *testing.T, q *db.Queries, ctx context.Context) map[string]db.WorkerTabPayload {
	t.Helper()
	rows, err := q.ListAllWorkerTabPayloads(ctx)
	require.NoError(t, err)
	out := make(map[string]db.WorkerTabPayload, len(rows))
	for _, r := range rows {
		out[r.UserID] = r
	}
	return out
}

// A move of a tab sends only a nudge, so the pass is what tells the Worker the new workspace. It
// must do so before it starts an agent, which starts with the shared memory of its workspace.
func TestOrphanReconciler_FollowsTheWorkspaceOfAnAgent(t *testing.T) {
	t.Parallel()
	var q *db.Queries
	workspaceOf := func(id string) string {
		row, err := q.GetAgentByID(t.Context(), id)
		require.NoError(t, err)
		return row.WorkspaceID
	}
	atStart := map[string]string{}
	q, _, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		ResumeAgents: func(ids []string) {
			for _, id := range ids {
				atStart[id] = workspaceOf(id)
			}
		},
	}, func(_ context.Context, _ leapmuxv1.WorkspaceArchiveState, _ userid.UserID, tabs []*leapmuxv1.TabIdent) ([]string, error) {
		return []string{tabs[0].GetTabId()}, nil
	})
	for _, id := range []string{"moved", "stays"} {
		require.NoError(t, q.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: id, WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
	}
	require.NoError(t, q.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "child", ParentAgentID: sql.NullString{String: "moved", Valid: true}, SpawnSpanID: "span",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	state := func(id, workspaceID string) *leapmuxv1.WorkerTabState {
		return &leapmuxv1.WorkerTabState{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id}, WorkspaceId: workspaceID}
	}
	setFake("user-1", []*leapmuxv1.WorkerTabState{state("moved", "ws-2"), state("stays", "ws-1"), state("child", "ws-2")}, nil)

	require.True(t, runOnce(t.Context(), rec))
	assert.Equal(t, map[string]string{"moved": "ws-2"}, atStart)
	assert.Equal(t, "ws-2", workspaceOf("moved"))
	assert.Equal(t, "ws-1", workspaceOf("stays"))
	assert.Empty(t, workspaceOf("child"), "a native transcript uses the workspace of its root agent")

	setFake("user-1", []*leapmuxv1.WorkerTabState{state("moved", ""), state("stays", "ws-1")}, nil)
	require.True(t, runOnce(t.Context(), rec))
	assert.Equal(t, "ws-2", workspaceOf("moved"), "a Hub that states no workspace changes nothing")
}

// TestReconcileAgentsSkipsChildAgents pins that the orphan reconciler never
// reaps a child agent. reconcileAgents iterates ListAllOpenRootAgentIDs (roots
// only; parent_agent_id IS NULL), so a tabless child -- which is its DEFAULT
// state and disappears when its root closes -- is never handed to the teardown.
//
// Both agents here are open and absent from the hub (the orphan condition). The
// root MAY be reaped per the existing logic (and is), but the child must stay
// open: closed_at stays NULL and the shared teardown is never called for it.
func TestReconcileAgentsSkipsChildAgents(t *testing.T) {
	t.Parallel()

	q, _, rec, setFake, teardown := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{}, ignoreHarnessArchiveState)
	ctx := context.Background()

	// Root + child, both open, both absent from the hub. The child is linked to
	// the root via parent_agent_id, so ListAllOpenRootAgentIDs returns only the
	// root.
	require.NoError(t, q.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-orphan", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, q.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID:            "child-orphan",
		ParentAgentID: sql.NullString{String: "root-orphan", Valid: true},
		SpawnSpanID:   "span-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	setFake("user-1", nil, nil)

	require.True(t, runOnce(ctx, rec), "the pass must converge")

	// The root is hub-absent, so it is reaped per the existing logic: closed_at
	// is stamped and the shared teardown ran for it.
	root, err := q.GetAgentByID(ctx, "root-orphan")
	require.NoError(t, err)
	assert.True(t, root.ClosedAt.Valid, "the hub-absent root must be reaped")
	assert.Contains(t, teardown.agents, "root-orphan",
		"the root must be handed to the shared teardown")

	// The child must NEVER be reaped: it is tabless by design and disappears
	// only when its root closes. closed_at stays NULL and the teardown is never
	// invoked for it.
	child, err := q.GetAgentByID(ctx, "child-orphan")
	require.NoError(t, err)
	assert.False(t, child.ClosedAt.Valid,
		"a child agent must never be reaped by the orphan reconciler -- it is tabless by design and disappears with its root")
	assert.NotContains(t, teardown.agents, "child-orphan",
		"the child must never be handed to the shared teardown")
}

// TestOrphanReconciler_OnConvergedReportsOnlyAConvergedPass pins the hook the
// boot-time agent resume starts on.
//
// Two properties matter and both are easy to lose. The hook must stay SILENT
// while the hub branch fails -- a hook that fired anyway would start the resume
// sweep against a hub the worker never reached, which is the state in which a
// resumed agent cannot be given a control socket at all. And it must also fire
// from the RETRY case: the startup pass of a worker whose channel is not
// settled yet always fails, so a hook that reported only on the first pass
// would never see the eventual convergence, and the agents would stay cold for
// the life of the process.
func TestOrphanReconciler_OnConvergedReportsOnlyAConvergedPass(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	converged := 0
	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		Interval: time.Hour,
		OnConverged: func() {
			mu.Lock()
			converged++
			mu.Unlock()
		},
	}, ignoreHarnessArchiveState)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	setFake("user-1", nil, errors.New("channel not ready"))

	go rec.Run(ctx)

	// While the hub branch fails, the reconciler must keep retrying and the hook
	// must never fire. Wait for the retry backoff to produce several passes, so
	// this is not merely a read taken before the first one ran.
	require.Never(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return converged > 0
	}, 1500*time.Millisecond, 10*time.Millisecond,
		"the hook fired for a pass that never reached the hub")

	// The channel settles. Only the backoff retry can pick this up, so a report
	// here proves the retry case reports as well as the first pass.
	setFake("user-1", nil, nil)
	require.Eventually(t, func() bool {
		rows, err := q.ListAllWorkerTabPayloads(ctx)
		if err != nil || len(rows) != 0 {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		return converged > 0
	}, 10*time.Second, 20*time.Millisecond,
		"a converged pass reached through the retry backoff must still report")

	cancel()
	rec.Stop(nil)
}

// TestOrphanReconciler_NoOnConvergedHookIsFine pins that the hook stays optional
// -- every existing caller and test constructs the reconciler without one.
func TestOrphanReconciler_NoOnConvergedHookIsFine(t *testing.T) {
	t.Parallel()

	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		Interval: time.Hour,
	}, ignoreHarnessArchiveState)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	setFake("user-1", nil, nil)

	go rec.Run(ctx)
	require.Eventually(t, func() bool {
		rows, err := q.ListAllWorkerTabPayloads(ctx)
		return err == nil && len(rows) == 0
	}, 10*time.Second, 20*time.Millisecond,
		"a converged pass with no hook must complete rather than panic on a nil func")

	cancel()
	rec.Stop(nil)
}

func TestOrphanReconcilerReportsTabConvergenceAndRetriesFailedPinSweep(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	pinRetry := make(chan struct{})
	reported := make(chan struct{}, 1)
	firstAttempt := true
	q, files, rec, setFake, _ := newOrphanReconcilerHarness(t, OrphanReconcilerOptions{
		Interval: time.Hour,
		ReconcileCheckoutPins: func(ctx context.Context) error {
			if firstAttempt {
				firstAttempt = false
				return errors.New("pin retirement proof failed")
			}
			close(pinRetry)
			<-ctx.Done()
			return ctx.Err()
		},
		OnConverged: func() {
			select {
			case reported <- struct{}{}:
			default:
			}
		},
	}, ignoreHarnessArchiveState)
	require.NoError(t, files.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "ghost", Payload: filePayload(testutil.NativeAbsPath("/r/a.go")),
	}))
	setFake("user-1", nil, nil)

	go rec.Run(ctx)
	defer func() {
		cancel()
		rec.Stop(nil)
	}()
	select {
	case <-pinRetry:
	case <-ctx.Done():
		t.Fatal("the failed pin sweep was not retried")
	}
	rows, err := q.ListAllWorkerTabPayloads(ctx)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.Len(t, reported, 1, "the tab convergence callback must run even when pin proof fails")
}

func TestOrphanReconcilerSweepsPinsWithoutLocalTabs(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"idle worker", "nil tab list", "failed proof", "wrong owner", "unexpected pin"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			ctx := t.Context()
			dir := t.TempDir()
			owner := svc.RegisteredBy().String()
			retire := storeTestCheckoutPin(t, svc, owner, dir)
			keep := storeTestCheckoutPin(t, svc, owner, dir)
			foreign := storeTestCheckoutPin(t, svc, "user-2", dir)
			calls := 0
			svc.CheckPinRetirement = func(_ context.Context, ids []string) (*leapmuxv1.CheckPinRetirementResponse, error) {
				calls++
				require.ElementsMatch(t, []string{retire, keep}, ids)
				switch scenario {
				case "failed proof":
					return nil, errors.New("the Hub unreachable")
				case "wrong owner":
					return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: "user-2", RetiredPinIds: []string{retire}}, nil
				case "unexpected pin":
					return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: owner, RetiredPinIds: []string{foreign}}, nil
				default:
					return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: owner, RetiredPinIds: []string{retire}}, nil
				}
			}
			list := func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
				t.Fatal("the tab list must not be read on a Worker without tabs")
				return nil, nil
			}
			if scenario == "nil tab list" {
				list = nil
			}
			r := NewOrphanReconciler(svc.Queries, list, OrphanReconcilerOptions{
				ReconcileCheckoutPins:  svc.ReconcileCheckoutPins,
				BeginTabReconciliation: svc.BeginTabReconciliation,
				ResumeAgents:           ignoreAgentResume,
			})
			hasLocal, known := r.hasAnyLocalRows(ctx)
			require.True(t, known)
			require.False(t, hasLocal)
			converged := scenario == "idle worker" || scenario == "nil tab list"
			require.Equal(t, converged, r.reconcileOnce(ctx))
			require.Equal(t, 1, calls)
			ids, err := svc.Queries.ListPinCandidates(ctx, db.ListPinCandidatesParams{OwnerUserID: owner, PageSize: 10})
			require.NoError(t, err)
			if converged {
				require.Equal(t, []string{keep}, ids)
			} else {
				require.ElementsMatch(t, []string{retire, keep}, ids)
			}
			ids, err = svc.Queries.ListPinCandidates(ctx, db.ListPinCandidatesParams{OwnerUserID: "user-2", PageSize: 10})
			require.NoError(t, err)
			require.Equal(t, []string{foreign}, ids)
			require.DirExists(t, dir)
		})
	}
}
