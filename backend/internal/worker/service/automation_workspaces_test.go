package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// workspacesHub is the part of a Hub that keeps the workspaces of the Automations.
type workspacesHub struct {
	mu sync.Mutex
	// states has each workspace that exists. deleted has the ones that never come back.
	states  map[string]leapmuxv1.WorkspaceArchiveState
	deleted []string
	calls   []string
	// fails is the error of the next call, once. onList runs while the Hub answers the list.
	fails  error
	onList func()
}

func (h *workspacesHub) begin(call string) error {
	h.calls = append(h.calls, call)
	err := h.fails
	h.fails = nil
	return err
}

func (f *eventsFixture) workspacesAtHub() *workspacesHub {
	h := &workspacesHub{states: map[string]leapmuxv1.WorkspaceArchiveState{"workspace-of-automation": leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE}}
	f.svc.CreateAutomationWorkspace = func(_ context.Context, id string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if err := h.begin("create " + id); err != nil {
			return err
		}
		if slices.Contains(h.deleted, id) {
			return connect.NewError(connect.CodeAlreadyExists, "the ID is taken")
		}
		h.states[id] = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
		return nil
	}
	f.svc.DeleteAutomationWorkspace = func(_ context.Context, id string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if err := h.begin("delete " + id); err != nil {
			return err
		}
		if _, exists := h.states[id]; !exists {
			return connect.NewError(connect.CodeNotFound, "this user has no such workspace of an Automation")
		}
		delete(h.states, id)
		h.deleted = append(h.deleted, id)
		return nil
	}
	f.svc.ListAutomationWorkspaces = func(_ context.Context, ids []string) ([]*leapmuxv1.AutomationWorkspace, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if err := h.begin("list"); err != nil {
			return nil, err
		}
		var out []*leapmuxv1.AutomationWorkspace
		for _, id := range ids {
			if state, exists := h.states[id]; exists {
				out = append(out, &leapmuxv1.AutomationWorkspace{WorkspaceId: id, ArchiveState: state})
			}
		}
		if h.onList != nil {
			h.onList()
		}
		return out, nil
	}
	f.svc.ListOwnedTabs = func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		return &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: "user-1"}, nil
	}
	return h
}

func (f *eventsFixture) infoOf(t *testing.T, workspaceID string) *leapmuxv1.WorkspaceInfo {
	t.Helper()
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	for _, v := range workspaceInfoViews(view) {
		if v.GetWorkspaceId() == workspaceID {
			return v.GetInfo()
		}
	}
	return nil
}

func newWorkspacesFixture(t *testing.T) (*eventsFixture, *workspacesHub) {
	t.Helper()
	f := newEventsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	hub := f.workspacesAtHub()
	f.opensAccountStore(t)
	return f, hub
}

// syncs does one pass, and reports whether another one must follow.
func (f *eventsFixture) syncs(t *testing.T) (again bool) {
	t.Helper()
	again, err := f.svc.syncAutomationWorkspaces(t.Context())
	require.NoError(t, err)
	return again
}

// A workspace that is archived or gone pauses its Automation with this reason, and its ended runs close.
func TestSyncAutomationWorkspaces_PausesWhatIsArchivedOrMissing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*workspacesHub)
		want   *leapmuxv1.AutomationPauseReason
	}{
		"it exists": {func(*workspacesHub) {}, nil},
		"it is archived": {func(h *workspacesHub) {
			h.states["workspace-of-automation"] = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
		}, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_ARCHIVED)},
		"it is gone": {func(h *workspacesHub) { clear(h.states) }, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, hub := newWorkspacesFixture(t)
			tc.change(hub)
			ended := f.olderRun(t, "check")
			f.pass(t, 11*time.Second)
			for range 2 {
				f.syncs(t)
			}
			require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), ended.ID))
			assert.Equal(t, tc.want, f.automation(t).PauseReason)
			assert.Equal(t, tc.want == nil, f.svc.Agents.HasAgent(ended.AgentID))
			assert.Equal(t, []string{"list", "list"}, hub.calls)
			if tc.want != nil {
				assert.Equal(t, int64(2), f.automation(t).Revision, "a repeated pass changes nothing")
				assert.Nil(t, f.infoOf(t, "workspace-of-automation"))
			}
		})
	}
}

// A stop of the Worker or a lost answer left a workspace in the middle. The next pass creates or deletes it.
func TestSyncAutomationWorkspaces_FinishesACreationAndADeletion(t *testing.T) {
	t.Parallel()
	t.Run("a creation", func(t *testing.T) {
		t.Parallel()
		f, hub := newWorkspacesFixture(t)
		clear(hub.states)
		f.exec(t, `UPDATE automations SET workspace_state = 1`)
		hub.fails = connect.NewError(connect.CodeUnavailable, "the answer is lost")
		_, err := f.svc.syncAutomationWorkspaces(t.Context())
		require.ErrorContains(t, err, "the answer is lost")
		assert.Equal(t, workspaceCreating, f.automation(t).WorkspaceState)
		for range 2 {
			f.syncs(t)
		}
		assert.Equal(t, workspaceReady, f.automation(t).WorkspaceState)
		assert.Nil(t, f.automation(t).PauseReason, "it exists since this pass, and the list did not have it yet")
		assert.Equal(t, []string{"create workspace-of-automation", "create workspace-of-automation", "list"}, hub.calls)
		assert.True(t, proto.Equal(&leapmuxv1.WorkspaceInfo{Title: "Watch", AutomationId: "automation", AutomationWorkerId: "worker-1"}, f.infoOf(t, "workspace-of-automation")))
	})
	t.Run("a creation that the user deleted meanwhile", func(t *testing.T) {
		t.Parallel()
		f, hub := newWorkspacesFixture(t)
		clear(hub.states)
		hub.deleted = []string{"workspace-of-automation"}
		f.exec(t, `UPDATE automations SET workspace_state = 1`)
		f.syncs(t)
		assert.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED), f.automation(t).PauseReason)

		f.resume(t)
		f.syncs(t)
		row := f.automation(t)
		assert.Equal(t, workspaceReady, row.WorkspaceState)
		assert.Contains(t, hub.states, row.WorkspaceID, "Resume creates a new workspace")
		assert.Equal(t, "Watch", f.infoOf(t, row.WorkspaceID).GetTitle())
	})
	t.Run("a deletion", func(t *testing.T) {
		t.Parallel()
		f, hub := newWorkspacesFixture(t)
		run := f.olderRun(t, "check")
		f.exec(t, `UPDATE automations SET workspace_state = 3`)
		clear(hub.states) // An earlier try deleted the workspace, and the Worker stopped then.
		row := f.automation(t)
		assert.True(t, f.syncs(t), "a deletion runs beside the pass, so another pass looks at it again")
		_, err := f.svc.deleteAutomation(t.Context(), &row)
		require.NoError(t, err, "a workspace that is gone already is no fault")
		assert.False(t, f.svc.Agents.HasAgent(run.AgentID), "its runs ended")
		_, err = f.svc.Queries.GetAutomation(t.Context(), "automation")
		require.ErrorIs(t, err, sql.ErrNoRows)
		assert.Empty(t, f.lines(t))
		assert.False(t, f.syncs(t))
	})
}

// A save creates or replaces a workspace while the Hub answers the list. The new one is not missing.
func TestSyncAutomationWorkspaces_ASaveDuringTheList(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	clear(hub.states)
	hub.onList = func() {
		f.create(t, "new", "user-1", testHub, scratchSpec())
		f.exec(t, `UPDATE automations SET workspace_id = 'another', revision = revision + 1 WHERE id = 'automation'`)
	}
	f.syncs(t)
	assert.Nil(t, f.automation(t).PauseReason)
	row, err := f.svc.Queries.GetAutomation(t.Context(), "new")
	require.NoError(t, err)
	assert.Nil(t, row.PauseReason)
}

// The answer of the Hub is older than a restore of the workspace and a Resume of the user. It changes nothing.
func TestSyncAutomationWorkspaces_AnOldAnswer(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	hub.states["workspace-of-automation"] = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	f.syncs(t)
	require.NotNil(t, f.automation(t).PauseReason)
	hub.onList = func() {
		hub.states["workspace-of-automation"] = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
		f.resume(t)
	}
	f.syncs(t)
	assert.Nil(t, f.automation(t).PauseReason, "the workspace is active, and the user resumed the Automation")
}

// The user paused the Automation, and later its workspace goes. The entry then gives this reason, and one Resume is enough.
func TestSyncAutomationWorkspaces_ADeletedWorkspaceOfAPausedAutomation(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	f.pauseByUser(t)
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'paused', '2030-01-01T00:00:00.000Z')`)
	hub.states["workspace-of-automation"] = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	f.syncs(t)
	assert.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER), f.automation(t).PauseReason, "each other reason keeps the first one")
	assert.Equal(t, []string{"paused"}, f.snoozes(t))

	clear(hub.states)
	hub.deleted = []string{"workspace-of-automation"}
	for range 2 {
		f.syncs(t)
		row := f.automation(t)
		assert.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED), row.PauseReason)
		assert.Equal(t, int64(3), row.Revision, "a repeated pass changes nothing")
	}
	assert.Empty(t, f.snoozes(t), "the entry says something new")

	f.resume(t)
	f.syncs(t)
	row := f.automation(t)
	assert.Nil(t, row.PauseReason)
	assert.Equal(t, workspaceReady, row.WorkspaceState)
	assert.Contains(t, hub.states, row.WorkspaceID)
}

// archives moves the workspace of the Automation into the archive, or back, and the Worker hears of it.
func (h *workspacesHub) archives(t *testing.T, f *eventsFixture, archived bool) {
	t.Helper()
	state := leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	if archived {
		state = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	}
	h.states["workspace-of-automation"] = state
	f.syncs(t)
}

// The workspace returns from the archive. LeapMux ends only the pause that it made itself.
func TestArchive_WhichPauseEndsAtTheReturn(t *testing.T) {
	t.Parallel()
	pauses := func(reason leapmuxv1.AutomationPauseReason) func(*testing.T, *eventsFixture) {
		return func(t *testing.T, f *eventsFixture) {
			t.Helper()
			require.NoError(t, f.engine().pause(t.Context(), "automation", reason))
		}
	}
	const (
		byUser     = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER
		byAgent    = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT
		failedRuns = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED
	)
	for name, tc := range map[string]struct {
		before, during, after func(*testing.T, *eventsFixture)
		// want is the reason of the pause that stays, or nil.
		want *leapmuxv1.AutomationPauseReason
	}{
		"nothing else":                        {},
		"the user paused before the archive":  {before: pauses(byUser), want: new(byUser)},
		"an agent paused before the archive":  {before: pauses(byAgent), want: new(byAgent)},
		"the user pauses during the archive":  {during: pauses(byUser), want: new(byUser)},
		"the third run fails in the archive":  {during: pauses(failedRuns), want: new(failedRuns)},
		"the user resumes during the archive": {during: resumes},
		"the user pauses after the return":    {after: pauses(byUser), want: new(byUser)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, hub := newWorkspacesFixture(t)
			does := func(step func(*testing.T, *eventsFixture)) {
				if step != nil {
					step(t, f)
				}
			}
			does(tc.before)
			hub.archives(t, f, true)
			require.NotNil(t, f.automation(t).PauseReason)
			does(tc.during)
			hub.archives(t, f, true)
			f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'paused', '2030-01-01T00:00:00.000Z')`)
			hub.archives(t, f, false)
			does(tc.after)
			f.syncs(t)
			assert.Equal(t, tc.want, f.automation(t).PauseReason)
			if tc.want == nil {
				assert.Empty(t, f.snoozes(t), "the snooze goes with the entry")
				assert.Equal(t, "Watch", f.infoOf(t, "workspace-of-automation").GetTitle())
			}
			f.passes(t, 5*time.Minute)
			assert.Equal(t, tc.want == nil, len(f.ran()) > 0, "the check looks again only without a pause")
		})
	}
}

// What happened in the time of the archive follows the rules for an absence, and no count starts again.
func TestArchive_TheEventsAfterTheReturn(t *testing.T) {
	t.Parallel()
	for _, runAfterAbsence := range []bool{false, true} {
		t.Run(fmt.Sprintf("a run after an absence: %v", runAfterAbsence), func(t *testing.T) {
			t.Parallel()
			event := timeEvent("time", "daily 09:00")
			event.GetTime().RunAfterAbsence = runAfterAbsence
			f := newEventsFixture(t, scratchSpec(event))
			hub := f.workspacesAtHub()
			f.opensAccountStore(t)
			hub.archives(t, f, true)
			f.at(t, "30 11:00:00")
			require.Empty(t, f.lines(t))
			hub.archives(t, f, false)
			f.tick(t)
			require.Len(t, f.lines(t), 1, "only the newest planned time counts")
			line := f.newest(t)
			assert.Equal(t, moment(t, "30 09:00:00"), line.PlannedAt.Time.UTC())
			if runAfterAbsence {
				assert.Equal(t, "Daily at 09:00 · Late by 2 hours", f.works(t).Title)
			} else {
				assert.Equal(t, lineMissed, line.Status)
				assert.Contains(t, line.Notice, "the workspace was archived")
			}
			f.requireDue(t, "time", "31 09:00:00", "the next day")
		})
	}
	t.Run("a problem that 3 runs did not solve", func(t *testing.T) {
		t.Parallel()
		f, hub := newWorkspacesFixture(t)
		f.checkGives(1, "")
		f.lookAt(t, "check", "08:05:00")
		f.at(t, "08:05:00")
		for range 3 {
			f.finishes(t)
			f.passes(t, 30*time.Minute)
		}
		require.Len(t, f.lines(t), 3, "the event pauses")
		before, resumedAfter := f.event(t, "check").SolvedAfterRun, f.automation(t).ResumedAfterRun
		hub.archives(t, f, true)
		looks := len(f.ran())
		f.passes(t, time.Minute)
		require.Len(t, f.ran(), looks)
		hub.archives(t, f, false)
		f.tick(t)
		assert.Len(t, f.ran(), looks+1, "the check looks at once")
		assert.Len(t, f.lines(t), 3, "the event stays paused")
		assert.Equal(t, before, f.event(t, "check").SolvedAfterRun)
		assert.Equal(t, resumedAfter, f.automation(t).ResumedAfterRun, "failed runs from before the archive count on")
	})
}

// The answer of the Hub is from before a new pause because of the archive. It does not end this pause.
func TestArchive_AnOldAnswerEndsNoNewPause(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	hub.archives(t, f, true)
	hub.onList = func() {
		// The user presses Resume and archives the workspace again, and a run finds it archived.
		f.resume(t)
		f.exec(t, `UPDATE automations SET pause_reason = 3, revision = revision + 1`)
	}
	hub.archives(t, f, false)
	assert.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_ARCHIVED), f.automation(t).PauseReason)
}

// The program of a run takes its time to stop. The deletion of its Automation waits for it, and nothing else does.
func TestDeleteAutomation_HoldsUpNobody(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	f.engine().changed = func(string) {}
	for _, id := range []string{"a-deleted", "b-new"} {
		f.create(t, id, "user-1", testHub, scratchSpec())
		hub.states["workspace-of-"+id] = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	}
	f.exec(t, `UPDATE automations SET workspace_state = 3 WHERE id = 'a-deleted'`)
	f.exec(t, `UPDATE automations SET workspace_state = 1 WHERE id = 'b-new'`)
	f.seedRun(t, "slow", "check", runEndedClosed)
	f.exec(t, `UPDATE automation_runs SET automation_id = 'a-deleted'`)
	endStop := f.svc.beginRunStop("slow")
	for range 2 {
		f.syncs(t)
	}
	created, err := f.svc.Queries.GetAutomation(t.Context(), "b-new")
	require.NoError(t, err)
	assert.Equal(t, workspaceReady, created.WorkspaceState)

	row, err := f.svc.Queries.GetAutomation(t.Context(), "a-deleted")
	require.NoError(t, err)
	impatient, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = f.svc.deleteAutomation(impatient, &row)
	require.ErrorIs(t, err, context.Canceled, "the caller leaves, and the deletion goes on")
	joined := f.svc.startDeletion(&row)
	endStop()
	require.NoError(t, testutil.Receive(t, joined, "the deletion").Err)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	assert.Equal(t, []string{"workspace-of-a-deleted"}, hub.deleted)
	assert.Equal(t, 1, strings.Count(strings.Join(hub.calls, "\n"), "delete "), "the passes and the user share one deletion")
}

// The stop of the Worker ends a deletion, and it waits for it.
func TestDeleteAutomation_DuringAShutdown(t *testing.T) {
	t.Parallel()
	f, _ := newWorkspacesFixture(t)
	f.exec(t, `UPDATE automations SET workspace_state = 3`)
	f.seedRun(t, "slow", "check", runEndedClosed)
	endStop := f.svc.beginRunStop("slow")
	row := f.automation(t)
	asks := make(chan struct{})
	var answered atomic.Bool
	f.svc.DeleteAutomationWorkspace = func(ctx context.Context, _ string) error {
		close(asks)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // The connection takes a moment to close.
		answered.Store(true)
		return ctx.Err()
	}
	f.syncs(t)
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.deleteAutomation(t.Context(), &row)
		done <- err
	}()
	endStop()
	testutil.Receive(t, asks, "the Hub gets the call")
	f.engine().stop()
	assert.True(t, f.engine().drained(time.Minute))
	assert.True(t, answered.Load(), "the database stays open until the deletion ended")
	require.Error(t, testutil.Receive(t, done, "the deletion"))
	_, err := f.svc.deleteAutomation(t.Context(), &row)
	require.Error(t, err, "none begins any more")
	assert.Equal(t, workspaceDeleting, f.automation(t).WorkspaceState, "the next Worker does the rest")
}

// The title and the machine in the account store follow the Automation. Without a difference, nothing is written.
func TestSyncAutomationWorkspaces_WritesTheTitle(t *testing.T) {
	t.Parallel()
	f, _ := newWorkspacesFixture(t)
	sync := func() *leapmuxv1.WorkspaceInfo {
		t.Helper()
		f.syncs(t)
		return f.infoOf(t, "workspace-of-automation")
	}
	assert.Equal(t, "Watch", sync().GetTitle())
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	first, _ := view.Object("workspace/workspace-of-automation")
	sync()
	view, err = f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	again, _ := view.Object("workspace/workspace-of-automation")
	assert.Equal(t, first.ChangeID, again.ChangeID, "nothing differs")

	f.save(t, func(s *leapmuxv1.AutomationSpec) { s.Name = "Watch CI" })
	assert.Equal(t, "Watch CI", sync().GetTitle())
	f.writesInfo(t, "workspace-of-automation", &leapmuxv1.WorkspaceInfo{Title: "Watch CI", AutomationId: "automation", AutomationWorkerId: "worker-before"})
	assert.Equal(t, "worker-1", sync().GetAutomationWorkerId(), "a new registration gave this machine another ID")
}

func (f *eventsFixture) writesInfo(t *testing.T, workspaceID string, info *leapmuxv1.WorkspaceInfo) {
	t.Helper()
	writeObjects(t, f.svc.AccountStore, "change-"+info.GetAutomationWorkerId(), &leapmuxv1.StoredObject{
		ObjectId: "workspace/" + workspaceID, ChangedBy: changedByUser(), Body: &leapmuxv1.StoredObject_Workspace{Workspace: info},
	})
}

// A fault of one Automation holds up no other one, and only the ones of the present owner and Hub count.
func TestSyncAutomationWorkspaces_EachForItself(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	f.engine().changed = func(string) {}
	f.create(t, "a-broken", "user-1", testHub, scratchSpec())
	f.create(t, "foreign", "user-2", testHub, scratchSpec())
	f.create(t, "elsewhere", "user-1", "https://other.example.test", scratchSpec())
	f.create(t, "deleted", "user-1", testHub, scratchSpec())
	f.exec(t, `UPDATE automations SET workspace_state = 1 WHERE id = 'a-broken'`)
	f.exec(t, `UPDATE automations SET workspace_state = 4 WHERE id = 'deleted'`)
	f.svc.CreateAutomationWorkspace = func(context.Context, string) error { return errors.New("the Hub has no space") }
	_, err := f.svc.syncAutomationWorkspaces(t.Context())
	require.ErrorContains(t, err, "the workspace of the Automation a-broken: create it at the Hub: the Hub has no space")
	assert.Equal(t, "Watch", f.infoOf(t, "workspace-of-automation").GetTitle())
	for _, id := range []string{"foreign", "elsewhere", "deleted"} {
		row, err := f.svc.Queries.GetAutomation(t.Context(), id)
		require.NoError(t, err)
		assert.Nil(t, row.PauseReason, id)
	}
	f.offline.Store(true)
	calls := len(hub.calls)
	f.syncs(t)
	assert.Len(t, hub.calls, calls, "without the Hub, the next connection asks for a pass")
}

// Each connection and each sign of the Hub gives one pass, and a pass that failed comes again after a minute.
func TestAutomationWorkspaceLoop(t *testing.T) {
	t.Parallel()
	f, hub := newWorkspacesFixture(t)
	passes := func() int {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.calls)
	}
	trap := f.clock.Trap().NewTimer(automationWorkspacesTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := f.svc.StartAutomationWorkspaceLoop(ctx)
	f.connects(true)
	testutil.RequireEventually(t, func() bool { return passes() == 1 }, "a connection")
	hub.mu.Lock()
	hub.fails = errors.New("the Hub restarts")
	hub.mu.Unlock()
	f.svc.TriggerAutomationWorkspaces()
	call := trap.MustWait(testutil.DeadlineContext(t))
	assert.Equal(t, time.Minute, call.Duration)
	call.MustRelease(testutil.DeadlineContext(t))
	assert.Equal(t, 2, passes())
	f.clock.advanceInSteps(t, time.Minute)
	testutil.RequireEventually(t, func() bool { return passes() == 3 }, "the next try")

	f.exec(t, `UPDATE automations SET workspace_state = 3`)
	hub.mu.Lock()
	hub.fails = errors.New("the Hub restarts")
	hub.mu.Unlock()
	f.svc.TriggerAutomationWorkspaces()
	call = trap.MustWait(testutil.DeadlineContext(t))
	assert.Equal(t, time.Minute, call.Duration, "a deletion that is not done comes again")
	call.MustRelease(testutil.DeadlineContext(t))
	testutil.RequireEventually(t, func() bool { return passes() == 4 }, "the deletion fails")
	trap.Close()
	f.clock.advanceInSteps(t, time.Minute)
	testutil.RequireEventually(t, func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.deleted) == 1
	}, "the next pass deletes the workspace")
	cancel()
	testutil.Receive(t, done, "the loop ends")
}
