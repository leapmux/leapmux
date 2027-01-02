package service

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	pauseIt  = leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_PAUSE
	resumeIt = leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_RESUME
	deleteIt = leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_DELETE
)

func (f *callsFixture) changesState(t *testing.T, caller channel.Caller, request *leapmuxv1.ChangeAutomationStateRequest) (*leapmuxv1.ChangeAutomationStateResponse, *testError) {
	t.Helper()
	return callRPC[leapmuxv1.ChangeAutomationStateResponse](t, f, caller, leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, request)
}

func (f *callsFixture) deletes(t *testing.T, deleteScratch bool) *leapmuxv1.ChangeAutomationStateResponse {
	t.Helper()
	response, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: deleteIt, DeleteScratch: deleteScratch})
	require.Nil(t, refused)
	assert.Equal(t, uint32(1), response.GetChanged())
	return response
}

// deletesAlongside starts a deletion by the user in a goroutine.
func (f *callsFixture) deletesAlongside(t *testing.T, deleteScratch bool) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.deleteFor(t.Context(), automationAuthor{}, "automation", deleteScratch)
		done <- err
	}()
	return done
}

// scratchOf returns the folder of an agent, with a file that nobody saved.
func (f *callsFixture) scratchOf(t *testing.T, agentID string) string {
	t.Helper()
	dir := requireAgentRow(t, f.svc, agentID).WorkingDir
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("only here"), 0o600))
	return dir
}

// The user deletes an Automation with a run that works, and one that ended. Each tab of its workspace goes, also a pinned
// one, and the scratch folders go only when the user asks for it.
func TestDeleteAutomation_WithItsRuns(t *testing.T) {
	t.Parallel()
	for name, deleteScratch := range map[string]bool{"with the scratch folders": true, "without them": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
			ended := f.runs(t, "r001")
			works := f.starts(t, "r002")
			method, request := scratchCreationRequest(tabOfAgent, creationIntent("helper"))
			f.asks(t, agentTabCaller(works.AgentID), method, request)
			f.asks(t, agentTabCaller(works.AgentID), leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, func() *leapmuxv1.OpenTerminalRequest {
				_, request := testProcessCreation(tabOfTerminal, "terminal", t.TempDir())
				return request.(*leapmuxv1.OpenTerminalRequest)
			}())
			for _, id := range []string{"helper", "terminal"} {
				f.hub.moveTo(t, id, workspaceOfRuns)
			}
			f.hub.pin(t, ended.AgentID, true)
			folders := []string{f.scratchOf(t, ended.AgentID), f.scratchOf(t, works.AgentID), f.scratchOf(t, "helper")}
			f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'news', '2030-01-01T00:00:00.000Z')`)

			response := f.deletes(t, deleteScratch)
			assert.Empty(t, response.GetKeptFolders())
			for _, folder := range folders {
				if deleteScratch {
					assert.NoDirExists(t, folder)
				} else {
					assert.FileExists(t, filepath.Join(folder, "notes.txt"))
				}
			}
			assert.Empty(t, f.workspaces.states)
			assert.Empty(t, f.hub.open())
			for _, id := range []string{ended.AgentID, works.AgentID, "helper"} {
				assert.False(t, f.agentIsOpen(t, id), id)
				assert.False(t, f.svc.Agents.HasAgent(id), id)
			}
			f.requireNone(t, "automation")
			assert.Empty(t, f.lines(t))
			assert.Empty(t, f.snoozes(t))
			assert.False(t, f.syncs(t), "nothing is left for the next pass")
			f.tick(t)
			assert.Empty(t, f.lines(t), "nothing starts any more")

			_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: deleteIt})
			requireCallRefused(t, refused, codes.NotFound, "does not exist any more")
		})
	}
}

// Two tabs of a run stand in another workspace. They stay with their folders, and they are ordinary tabs afterwards.
func TestDeleteAutomation_ATabInAnotherWorkspace(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	method, request := scratchCreationRequest(tabOfAgent, creationIntent("helper"))
	f.asks(t, agentTabCaller(run.AgentID), method, request)
	f.exec(t, `UPDATE agents SET title = 'Load test' WHERE id = 'helper'`)
	f.ends(t, "r001")
	stays := f.runs(t, "r002").AgentID
	f.hub.moveTo(t, stays, "another")
	f.hub.moveTo(t, "helper", "another")
	folders := map[string]string{stays: f.scratchOf(t, stays), "helper": f.scratchOf(t, "helper")}
	gone := f.scratchOf(t, run.AgentID)
	seedAgentOpenedBy(t, f.svc, "ordinary")
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("helper", "waits", "from an agent")))
	queues := make(chan *leapmuxv1.AgentInputQueueSnapshot, 16)
	app := &turnAdmissionWatchingWriter{testResponseWriter: &testResponseWriter{channelID: "app"}, onEvent: func(event *leapmuxv1.AgentEvent) {
		if changed := event.GetInputQueueChanged(); changed != nil {
			queues <- changed.GetSnapshot()
		}
	}}
	registerAgentWatch(f.svc, app.channelID, "helper", app)
	require.True(t, f.svc.agentRuns(t.Context(), []db.Agent{requireAgentRow(t, f.svc, stays)}).quiet[stays], "its end is quiet as long as the run exists")

	response := f.deletes(t, true)
	require.Len(t, response.GetKeptFolders(), 2)
	kept := map[string]*leapmuxv1.AutomationRunFolder{}
	for _, folder := range response.GetKeptFolders() {
		assert.True(t, folder.GetScratch())
		assert.Equal(t, scratchInUseBlock, folder.GetReason())
		kept[folder.GetAgentTitle()] = folder
	}
	assert.True(t, pathutil.SamePath(folders[stays], kept[""].GetPath()), "%v", kept)
	assert.True(t, pathutil.SamePath(folders["helper"], kept["Load test"].GetPath()), "%v", kept)
	assert.NoDirExists(t, gone)

	for id, folder := range folders {
		assert.FileExists(t, filepath.Join(folder, "notes.txt"))
		assert.True(t, f.agentIsOpen(t, id), id)
	}
	assert.ElementsMatch(t, []string{stays, "helper"}, f.hub.open())
	assert.False(t, f.queue(t, stays).Paused, "nothing waits there")
	queue := f.queue(t, "helper")
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, queue.PauseReason, "its message waits as for each stopped agent")
	assert.Equal(t, queue.PauseReason, testutil.Receive(t, queues, "an open app hears of it").GetPauseReason())
	require.Len(t, queue.Items, 1)
	resumed, err := f.svc.Queries.ListRootAgentIDsForResume(t.Context())
	require.NoError(t, err)
	assert.Subset(t, resumed, []string{stays, "helper"}, "a restart of the Worker starts them again")
	assert.Empty(t, f.svc.agentRuns(t.Context(), []db.Agent{requireAgentRow(t, f.svc, stays)}).quiet)

	require.Empty(t, f.send(t, userCaller(), messageTo(stays, "in", "go on")))
	testutil.RequireEventually(t, func() bool {
		texts := f.texts()
		return len(texts) > 0 && texts[len(texts)-1] == stays+": go on"
	}, "its program starts again")
	resume := queueActions("helper")["resume"]
	require.Empty(t, callAs(t, f.d, userCaller(), resume.procedure, resume.request))
	testutil.RequireEventually(t, func() bool {
		texts := f.texts()
		return texts[len(texts)-1] == "helper: from an agent"
	}, "Resume delivers the message")
	f.cleansUp(t)
	assert.True(t, f.agentIsOpen(t, stays), "no cleanup takes it")
}

// A deletion stops in the middle, for each step. The row and the runs stay, and the next pass does the rest. The entry of an
// Automation that an agent deleted follows the same steps.
func TestDeleteAutomation_GoesOnAfterAStop(t *testing.T) {
	t.Parallel()
	type breaks = func(*testing.T, *callsFixture)
	hubFails := func(change func(*callsFixture, *atomic.Bool)) breaks {
		return func(_ *testing.T, f *callsFixture) {
			fails := &atomic.Bool{}
			fails.Store(true)
			change(f, fails)
		}
	}
	errLost := connect.NewError(connect.CodeUnavailable, "the connection broke")
	for name, tc := range map[string]struct {
		query  string // A query that fails once.
		breaks breaks
		// closed: the tab of the run closed before the stop.
		closed bool
	}{
		"before the end of the runs": {query: "ListOpenRunsOfAutomation"},
		"at the list of the tabs": {breaks: hubFails(func(f *callsFixture, fails *atomic.Bool) {
			list := f.svc.ListOwnedTabs
			f.svc.ListOwnedTabs = func(ctx context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
				if fails.CompareAndSwap(true, false) {
					return nil, errLost
				}
				return list(ctx)
			}
		})},
		"at the workspace": {breaks: func(_ *testing.T, f *callsFixture) { f.workspaces.fails = errLost }},
		// The Hub deleted the workspace, and it does not list its tabs any more.
		"before the close of the tabs": {breaks: hubFails(func(f *callsFixture, fails *atomic.Bool) {
			deletes := f.svc.DeleteAutomationWorkspace
			f.svc.DeleteAutomationWorkspace = func(ctx context.Context, id string) error {
				if err := deletes(ctx, id); err != nil || !fails.CompareAndSwap(true, false) {
					return err
				}
				return errLost
			}
		})},
		"at the scratch folders": {query: "ListFoldersOfAutomation", closed: true},
		"at the last step": {closed: true, breaks: func(t *testing.T, f *callsFixture) {
			f.exec(t, `CREATE TRIGGER full BEFORE DELETE ON automation_runs BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
		}},
	} {
		runs := func(t *testing.T, leavesEntry bool) {
			t.Parallel()
			var opts []setupOption
			fails := &atomic.Bool{}
			if tc.query != "" {
				var option setupOption
				option, fails = failsOnce(tc.query)
				opts = append(opts, option)
			}
			f := newCallsFixture(t, scratchSpec(), opts...)
			run := f.starts(t, "r001")
			folder := f.scratchOf(t, run.AgentID)
			seedTerminalOpenedBy(t, f.svc, "terminal", run.AgentID)
			f.hub.has(&leapmuxv1.TabIdent{TabType: tabOfTerminal, TabId: "terminal"})
			if tc.breaks != nil {
				tc.breaks(t, f)
			}
			f.exec(t, `UPDATE automations SET workspace_state = 3, delete_scratch = TRUE`)
			if leavesEntry {
				f.exec(t, `UPDATE automations SET news = 3, news_by = x'', deleted_runs = 1`)
			}
			row := f.automation(t)
			fails.Store(tc.query != "")
			_, err := f.svc.deleteAutomation(t.Context(), &row)
			require.Error(t, err)
			assert.Equal(t, workspaceDeleting, f.automation(t).WorkspaceState, "the row stays")
			assert.Len(t, f.lines(t), 1)
			assert.Equal(t, !tc.closed, f.agentIsOpen(t, run.AgentID))

			f.exec(t, `DROP TRIGGER IF EXISTS full`)
			_, err = f.svc.deleteAutomation(t.Context(), &row)
			require.NoError(t, err)
			if leavesEntry {
				assert.Equal(t, workspaceDeleted, f.automation(t).WorkspaceState)
				assert.Empty(t, f.lines(t))
			} else {
				f.requireNone(t, "automation")
			}
			assert.False(t, f.agentIsOpen(t, run.AgentID))
			assert.NoDirExists(t, folder)
			assert.Empty(t, f.hub.open())
			terminals, err := f.svc.Queries.ListAllOpenTerminalIDs(t.Context())
			require.NoError(t, err)
			assert.Empty(t, terminals)
		}
		t.Run(name, func(t *testing.T) { runs(t, false) })
		t.Run(name+", and the entry stays", func(t *testing.T) { runs(t, true) })
	}
}

// The Hub does not answer. The call says that the deletion goes on, nothing else can change the Automation, and the user can
// also call again.
func TestDeleteAutomation_ASecondTry(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	l := f.listens(t)
	l.hears(t)
	require.NotNil(t, f.lists(t)[0].GetEvents()[0].GetNextDueAt())
	f.workspaces.fails = connect.NewError(connect.CodeUnavailable, "the connection broke")
	_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: deleteIt})
	requireCallRefused(t, refused, codes.Unavailable, "It tries again by itself.")
	testutil.Receive(t, f.svc.automationWorkspaces, "a pass comes soon")
	assert.Nil(t, l.level(t).GetEvents()[0].GetNextDueAt(), "nothing starts any more")
	for _, kind := range []leapmuxv1.AutomationChangeKind{pauseIt, resumeIt} {
		_, refused = f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: kind})
		requireCallRefused(t, refused, codes.NotFound, "does not exist any more")
	}
	f.deletes(t, false)
	f.requireNone(t, "automation")
	assert.Equal(t, []string{"removed automation"}, l.hears(t))
}

// The user writes to an agent of a run while the deletion ends the run. The message starts nothing.
func TestDeleteAutomation_AMessageDuringTheEnd(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	before := f.starts0()
	var refused []testError
	f.set(&f.onStop, func() { refused = f.send(t, userCaller(), messageTo(run.AgentID, "in", "go on")) })
	f.deletes(t, false)
	f.quiet(t)
	assert.Empty(t, refused, "the queue takes it, and it goes with the tab")
	assert.Equal(t, before, f.starts0())
	assert.NotContains(t, f.texts(), run.AgentID+": go on")
	assert.False(t, f.agentIsOpen(t, run.AgentID))
}

// starts0 has each start of a program. The name starts belongs to a run here.
func (f *callsFixture) starts0() []string { return f.runFixture.starts() }

// The engine still opens the tab of a run. The deletion waits for it, so no tab comes into being afterwards.
func TestDeleteAutomation_DuringAnOpening(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.runNow(t, userCaller(), "r001", "")
	done := f.deletesAlongside(t, true)
	testutil.RequireEventually(t, func() bool {
		// The creation of a tab looks at its row again after a second.
		if wait, waits := f.clock.Peek(); waits {
			f.clock.Advance(min(wait, time.Second)).MustWait(testutil.DeadlineContext(t))
		}
		select {
		case err := <-done:
			require.NoError(t, err)
			return true
		default:
			return false
		}
	}, "the deletion ends")
	f.quiet(t)
	f.requireNone(t, "automation")
	assert.Empty(t, f.hub.open())
	run, err := f.svc.Queries.ListAllOpenAgentIDs(t.Context())
	require.NoError(t, err)
	assert.Empty(t, run)
	assert.Empty(t, f.engine().openings)
}

// The rows stay until each opening ended. Without them, an opening could not find that its run is over.
func TestDeleteAutomation_WaitsForAnOpening(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	opening := make(chan struct{})
	e := f.engine()
	e.mu.Lock()
	e.openings["r001"] = opening
	e.mu.Unlock()
	done := f.deletesAlongside(t, false)
	testutil.RequireEventually(t, func() bool { return !f.agentIsOpen(t, run.AgentID) }, "its tab closes")
	select {
	case err := <-done:
		t.Fatalf("the deletion did not wait for the opening: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	assert.Len(t, f.lines(t), 1)
	close(opening)
	require.NoError(t, testutil.Receive(t, done, "the deletion ends"))
	f.requireNone(t, "automation")
}

// Who can delete it.
func TestDeleteAutomation_ByAnAgent(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	seedAgentOpenedBy(t, f.svc, "author")
	author := agentTabCaller("author")
	f.saved(t, author, "own", 0, newSpec(checkEvent("a", 5*time.Minute)))
	f.seedRun(t, "of-own", "a", runEndedClosed)
	f.exec(t, `UPDATE automation_runs SET automation_id = 'own' WHERE id = 'of-own'`)
	// "nobody" is the Automation that identifies a family on another machine.
	f.saved(t, author, "member", 0, newSpec(checkEvent("a", 5*time.Minute)))
	f.exec(t, `UPDATE automations SET ancestors = ? WHERE id = 'member'`, stored.Ancestors{{ID: "own"}, {ID: "nobody"}})
	for _, id := range []string{"automation", "own", "nobody"} {
		for _, family := range []bool{false, true} {
			_, refused := f.changesState(t, author, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: deleteIt, DeleteScratch: true, Family: family})
			requireCallRefused(t, refused, codes.PermissionDenied, "an agent cannot delete a scratch folder; ask the user to delete it")
		}
	}
	for _, id := range []string{"automation", "own", "member"} {
		assert.Equal(t, workspaceReady, f.row(t, id).WorkspaceState)
		assert.Equal(t, int64(1), f.row(t, id).Revision)
	}
}

// Somebody deletes the Automation while the Hub creates its workspace. The Hub got the deletion first, so the creation takes
// the workspace away again.
func TestCreateWorkspaceOf_ADeletionInBetween(t *testing.T) {
	t.Parallel()
	for name, statement := range map[string]string{"it goes": `UPDATE automations SET workspace_state = 3`, "it is gone": `DELETE FROM automations`} {
		f := newCallsFixture(t, scratchSpec())
		f.exec(t, `UPDATE automations SET workspace_state = 1`)
		row := f.automation(t)
		creates := f.svc.CreateAutomationWorkspace
		f.svc.CreateAutomationWorkspace = func(ctx context.Context, id string) error {
			f.exec(t, statement)
			return creates(ctx, id)
		}
		_, err := f.svc.createWorkspaceOf(t.Context(), &row)
		require.NoError(t, err, name)
		assert.Empty(t, f.workspaces.states, name)
		assert.Nil(t, f.infoOf(t, row.WorkspaceID), name)
	}
}
