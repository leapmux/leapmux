package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/lifecycle"
)

func TestWorkerLifecycleImpact(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	inv := &LifecycleInventory{}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) { return inv, nil }
	empty, err := svc.inspectWorkerImpact(t.Context())
	require.NoError(t, err)
	require.Empty(t, empty.tabs)
	for i := range 2048 {
		inv.Tabs = append(inv.Tabs, &v1.TabIdent{TabId: fmt.Sprint(i), TabType: v1.TabType_TAB_TYPE_FILE})
	}
	for _, kind := range []v1.TabType{v1.TabType_TAB_TYPE_IMAGE, v1.TabType_TAB_TYPE_ARTIFACT, v1.TabType_TAB_TYPE_ARTIFACTS, v1.TabType_TAB_TYPE_TERMINAL, v1.TabType_TAB_TYPE_BROWSER, v1.TabType_TAB_TYPE_USAGE, v1.TabType_TAB_TYPE_SIDE_CHATS} {
		inv.Tabs = append(inv.Tabs, &v1.TabIdent{TabId: kind.String(), TabType: kind})
	}
	manager := newFakeBrowserManager(svc)
	svc.Browsers = manager
	key := browser.SessionKey{TabID: "new", UserID: svc.RegisteredBy()}
	_, err = manager.Session(t.Context(), key)
	require.NoError(t, err)
	impact, err := svc.inspectWorkerImpact(t.Context())
	require.NoError(t, err)
	require.Len(t, impact.tabs, 2056)
	require.False(t, impact.equal(empty))
	manager.sessions["new"] = newFakeBrowserSession(key)
	next, err := svc.inspectWorkerImpact(t.Context())
	require.NoError(t, err)
	require.False(t, impact.equal(next))
	key.UserID = userid.MustNew("foreign")
	manager.sessions["new"] = newFakeBrowserSession(key)
	_, err = svc.inspectWorkerImpact(t.Context())
	require.Error(t, err)
	delete(manager.sessions, "new")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = svc.inspectWorkerImpact(ctx)
	require.Error(t, err)
	inv.Tabs = append(inv.Tabs, inv.Tabs[0])
	_, err = svc.inspectWorkerImpact(t.Context())
	require.Error(t, err)
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return nil, context.DeadlineExceeded
	}
	_, err = svc.inspectWorkerImpact(t.Context())
	require.Error(t, err)
}

func TestWorkerLifecycleImpactHiddenTaskChange(t *testing.T) {
	t.Parallel()
	svc, sink, root, _ := setupBgTaskTestWithService(t)
	ctx := t.Context()
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: root, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
	require.NoError(t, err)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
	inv := &LifecycleInventory{Tabs: []*v1.TabIdent{{TabId: root, TabType: v1.TabType_TAB_TYPE_AGENT}}, AgentRoots: map[string]string{root: root}}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) { return inv, nil }

	for i := range bgtask.MaxTasks + 1 {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: fmt.Sprintf("shell-%d", i), Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	}
	// The display now retains live rows past its nominal cap. Simulate the
	// registry retaining a working row outside the display window.
	hideTask := func(key string) {
		t.Helper()
		require.NoError(t, svc.Output.withBgTaskTx(ctx, root, func(view bgTaskView, _ *bgTaskEphemeral) error {
			_, _, err := view.evictAtLocked(ctx, view.cache.indexOf(key))
			return err
		}))
	}
	hideTask("shell-0")

	before := displayedRowKeys(t, svc, root)
	require.NotContains(t, before, "shell-0")
	read := func() *v1.ReviewWorkerLifecycleResponse {
		w := newTestWriter()
		svc.handleReviewWorkerLifecycle(ctx, caller, &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}, w)
		return decodeQueueResponse(t, w, &v1.ReviewWorkerLifecycleResponse{})
	}
	review := read()
	require.EqualValues(t, bgtask.MaxTasks+1, review.Tabs[0].ActiveTasks)
	require.NoError(t, sink.CloseBackgroundTask("shell-0", bgtask.StatusSucceeded))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "replacement", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	hideTask("replacement")
	require.Equal(t, before, displayedRowKeys(t, svc, root))
	var commits int
	_, err = svc.AdmitWorkerLifecycle(ctx, review.ReviewId, "", stopWorker, func() error { commits++; return nil })
	require.Error(t, err)
	require.Zero(t, commits)
	require.Equal(t, review.Tabs[0].ActiveTasks, read().Tabs[0].ActiveTasks)
}

func TestWorkerLifecycleImpactRefusesUnreadableChildActivity(t *testing.T) {
	t.Parallel()
	svc, sink, root, _ := setupBgTaskTestWithService(t)
	ctx := t.Context()
	child, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "child", Title: "Child",
	})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("child", bgtask.StatusSucceeded))
	for i := range bgtask.MaxTasks {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: fmt.Sprintf("filler-%d", i), Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning}))
	}
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: root, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
	require.NoError(t, err)
	rows, err := svc.Output.LoadBackgroundTasks(ctx, root)
	require.NoError(t, err)
	require.False(t, hasRegistryRowFor(rows, child))
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
	inv := &LifecycleInventory{
		Tabs:       []*v1.TabIdent{{TabId: root, TabType: v1.TabType_TAB_TYPE_AGENT}, {TabId: child, TabType: v1.TabType_TAB_TYPE_AGENT}},
		AgentRoots: map[string]string{root: root, child: root},
	}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) { return inv, nil }
	read := func() *testResponseWriter {
		w := newTestWriter()
		svc.handleReviewWorkerLifecycle(ctx, caller, &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}, w)
		return w
	}
	receipt := decodeQueueResponse(t, read(), &v1.ReviewWorkerLifecycleResponse{})
	svc.Output.WaitActivityRefreshes()
	original := svc.Output.queries
	svc.Output.queries = db.New(failingLifecycleActivityStore{svc.DB})
	defer func() { svc.Output.queries = original }()
	require.NotEmpty(t, read().errors)
	_, err = svc.AdmitWorkerLifecycle(ctx, receipt.ReviewId, "", stopWorker, func() error {
		t.Error("admitted shutdown with unreadable activity")
		return nil
	})
	require.Error(t, err)
}

type failingLifecycleActivityStore struct{ db.DBTX }

func (s failingLifecycleActivityStore) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "LifecycleAgentActivity") {
		return nil, errors.New("activity read failed")
	}
	return s.DBTX.QueryContext(ctx, query, args...)
}

func (s failingLifecycleActivityStore) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "GetAgentBackgroundTaskByChildAgentID") {
		return s.DBTX.QueryRowContext(ctx, "SELECT * FROM nonexistent_activity_table")
	}
	return s.DBTX.QueryRowContext(ctx, query, args...)
}

func TestWorkerLifecycleImpactAgentTurnsAndPrompts(t *testing.T) {
	t.Parallel()
	svc, sink, root, _ := setupBgTaskTestWithService(t)
	ctx := t.Context()
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: root, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
	require.NoError(t, err)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return &LifecycleInventory{
			Tabs: []*v1.TabIdent{{TabId: root, TabType: v1.TabType_TAB_TYPE_AGENT}}, AgentRoots: map[string]string{root: root},
		}, nil
	}
	review := func(state v1.AgentActivityState) *v1.ReviewWorkerLifecycleResponse {
		t.Helper()
		w := newTestWriter()
		svc.handleReviewWorkerLifecycle(ctx, caller, &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}, w)
		r := decodeQueueResponse(t, w, &v1.ReviewWorkerLifecycleResponse{})
		require.Len(t, r.Tabs, 1)
		require.Equal(t, state, r.Tabs[0].Activity)
		return r
	}
	var commits int
	apply := func(r *v1.ReviewWorkerLifecycleResponse) error {
		_, err := svc.AdmitWorkerLifecycle(ctx, r.ReviewId, "", stopWorker, func() error { commits++; return nil })
		return err
	}
	idle := review(v1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE)
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
	require.Error(t, apply(idle))
	working := review(v1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING)
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 2)
	require.Error(t, apply(working))
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "same", Payload: []byte(`{"native":"first request"}`)}))
	waiting := review(v1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "same", Payload: []byte(`{"native":"second request"}`)}))
	require.Error(t, apply(waiting))
	require.Zero(t, commits)
	require.NoError(t, apply(review(v1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER)))
	require.Equal(t, 1, commits)
}

func TestWorkerLifecycleImpactBrowserGeneration(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"saved browser", "reopened browser"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			ctx := t.Context()
			caller := channel.LocalAgentCaller(svc.RegisteredBy())
			caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
			svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
			svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
				return &LifecycleInventory{}, nil
			}

			manager := newFakeBrowserManager(svc)
			svc.Browsers = manager
			key := browser.SessionKey{TabID: "unwatched-browser", UserID: svc.RegisteredBy()}
			registered, err := manager.Session(ctx, key)
			require.NoError(t, err)
			read := func() *v1.ReviewWorkerLifecycleResponse {
				t.Helper()
				w := newTestWriter()
				svc.handleReviewWorkerLifecycle(ctx, caller, &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}, w)
				return decodeQueueResponse(t, w, &v1.ReviewWorkerLifecycleResponse{})
			}

			review := read()
			require.Len(t, review.Tabs, 1)
			require.True(t, review.Tabs[0].Live)
			manager.SuspendSession(key.TabID)
			if scenario == "saved browser" {
				saved := read()
				require.Len(t, saved.Tabs, 1)
				require.Equal(t, key.TabID, saved.Tabs[0].GetTab().GetTabId())
				require.False(t, saved.Tabs[0].Live, "the saved registration has no running browser context")
				return
			}

			// The same registration opens a new browser context without a browser watcher.
			s := manager.session(key.TabID)
			s.mu.Lock()
			s.state.RestartId = "reopened-generation"
			s.state.Status = v1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
			s.mu.Unlock()
			current, ok := manager.Registered(key.TabID)
			require.True(t, ok)
			require.Same(t, registered, current)
			var commits int
			confirm := func() error { commits++; return nil }
			_, err = svc.AdmitWorkerLifecycle(ctx, review.ReviewId, "", stopWorker, confirm)
			require.Error(t, err)
			require.Zero(t, commits)
			fresh := read()
			require.True(t, fresh.Tabs[0].Live)
			_, err = svc.AdmitWorkerLifecycle(ctx, fresh.ReviewId, "", stopWorker, confirm)
			require.NoError(t, err)
			require.Equal(t, 1, commits)
		})
	}
}

func TestWorkerLifecycleImpactAttributesChildActivityOnce(t *testing.T) {
	t.Parallel()
	svc, sink, root, _ := setupBgTaskTestWithService(t)
	ctx := t.Context()
	child, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "child", Title: "Child",
	})
	require.NoError(t, err)
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: root, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
	require.NoError(t, err)
	const kind = v1.TabType_TAB_TYPE_AGENT
	// The inventory describes Worker ownership and contains no workspace placement.
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return &LifecycleInventory{
			Tabs:       []*v1.TabIdent{{TabId: root, TabType: kind}, {TabId: child, TabType: kind}},
			AgentRoots: map[string]string{root: root, child: root},
		}, nil
	}
	snapshot := func() *v1.WorkerLifecycleTab {
		t.Helper()
		impact, err := svc.inspectWorkerImpact(ctx)
		require.NoError(t, err)
		require.Len(t, impact.tabs, 2)
		byID := make(map[string]*v1.WorkerLifecycleTab, 2)
		for _, tab := range impact.tabs {
			byID[tab.GetTab().GetTabId()] = tab
		}
		require.NotNil(t, byID[root])
		require.NotNil(t, byID[child])
		require.Zero(t, byID[child].ActiveTasks)
		require.Equal(t, v1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, byID[child].Activity)
		return byID[root]
	}

	rootTab := snapshot()
	require.Equal(t, v1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, rootTab.Activity)
	require.EqualValues(t, 1, rootTab.ActiveTasks)

	svc.Output.setTurnActive(root, root, true)
	rootTab = snapshot()
	require.Equal(t, v1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, rootTab.Activity)
	require.EqualValues(t, 1, rootTab.ActiveTasks)

	svc.Output.setTurnActive(root, root, false)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "root-shell", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	rootTab = snapshot()
	require.Equal(t, v1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, rootTab.Activity)
	require.EqualValues(t, 2, rootTab.ActiveTasks)

	require.NoError(t, sink.CloseBackgroundTask("root-shell", bgtask.StatusSucceeded))
	svc.Output.noteControlRequestAdded(root, root, "root-prompt", "root-claim")
	rootTab = snapshot()
	require.Equal(t, v1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, rootTab.Activity)
	require.EqualValues(t, 1, rootTab.ActiveTasks)
}

type countingLifecycleActivityStore struct {
	db.DBTX
	reads int
}

func (s *countingLifecycleActivityStore) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "ListLifecycleAgentActivity") {
		s.reads++
	}
	return s.DBTX.QueryContext(ctx, query, args...)
}

func TestWorkerLifecycleImpactBatchesRoots(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	inv := &LifecycleInventory{AgentRoots: map[string]string{}}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) { return inv, nil }
	for _, id := range []string{"one", "two", "idle"} {
		dir := t.TempDir()
		const provider = v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{ID: id, WorkingDir: dir, AgentProvider: provider}))
		sink := newTestRootOutputSink(t, svc.Output, id, provider)
		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: id, WorkingDir: dir}, sink, claudetest.StartSilent)
		require.NoError(t, err)
		if id != "idle" {
			require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "same-key", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
		}
		inv.AgentRoots[id] = id
		inv.Tabs = append(inv.Tabs, &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_AGENT, TabId: id})
	}
	svc.Output.WaitActivityRefreshes()
	store := &countingLifecycleActivityStore{DBTX: svc.DB}
	original := svc.Output.queries
	svc.Output.queries = db.New(store)
	defer func() { svc.Output.queries = original }()
	impact, err := svc.inspectWorkerImpact(ctx)
	require.NoError(t, err)
	require.Len(t, impact.agents["one"].tasks, 1)
	require.Len(t, impact.agents["two"].tasks, 1)
	require.Empty(t, impact.agents["idle"].tasks)
	require.Equal(t, 1, store.reads)
}

func TestInspectWorkerImpactRefusesZeroAndForeignOwners(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("browser session with zero or foreign owner", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
			return &LifecycleInventory{}, nil
		}
		manager := newFakeBrowserManager(svc)
		svc.Browsers = manager

		for _, uid := range []userid.UserID{{}, userid.MustNew("foreign-user")} {
			manager.sessions["tab-1"] = newFakeBrowserSession(browser.SessionKey{TabID: "tab-1", UserID: uid})
			_, err := svc.inspectWorkerImpact(ctx)
			require.ErrorIs(t, err, errIncompleteImpact)
		}

		manager.sessions["tab-1"] = newFakeBrowserSession(browser.SessionKey{TabID: "tab-1", UserID: svc.RegisteredBy()})
		impact, err := svc.inspectWorkerImpact(ctx)
		require.NoError(t, err)
		require.Len(t, impact.browsers, 1)
	})

	t.Run("quake terminal with zero or foreign owner", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
			return &LifecycleInventory{}, nil
		}
		termID := "quake-1"
		dir := t.TempDir()
		startLiveTestTerminal(t, svc, termID, "")

		for _, uid := range []userid.UserID{{}, userid.MustNew("foreign-user")} {
			svc.QuakeTerminals.Delete(termID)
			_, created := svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: termID, WorkingDir: dir, OwnerID: uid})
			require.True(t, created)
			_, err := svc.inspectWorkerImpact(ctx)
			require.ErrorIs(t, err, errIncompleteImpact)
		}

		svc.QuakeTerminals.Delete(termID)
		_, created := svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: termID, WorkingDir: dir, OwnerID: svc.RegisteredBy()})
		require.True(t, created)
		impact, err := svc.inspectWorkerImpact(ctx)
		require.NoError(t, err)
		require.Contains(t, impact.quakes, termID)
	})
}
