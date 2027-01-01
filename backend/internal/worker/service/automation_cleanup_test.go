package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

const workspaceOfRuns = "workspace-of-automation"

// tabsHub is the part of a Hub that has the tabs of this Worker. It answers as the real one does.
type tabsHub struct {
	mu   sync.Mutex
	tabs map[string]*tabAtHub
	// published has each tab that the Hub had at some time. It proves only the end of such a tab.
	published map[string]bool
	// asked has each close and each list that the cleanup asked for.
	asked []string
	// beforeClose runs before the answer to the close of a tab.
	beforeClose func(tabID string) error
	afterList   func()
	fails       error
}

type tabAtHub struct {
	ident       *leapmuxv1.TabIdent
	workspaceID string
	pinned      bool
}

func (h *tabsHub) ask(what string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, what)
	return h.fails
}

func (h *tabsHub) takeAsked() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	asked := h.asked
	h.asked = nil
	return asked
}

// has says that the Hub has a tab that the test stored itself.
func (h *tabsHub) has(tab *leapmuxv1.TabIdent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.published[tab.GetTabId()] = true
	h.tabs[tab.GetTabId()] = &tabAtHub{ident: tab, workspaceID: workspaceOfRuns}
}

// closes takes a tab away, as a close of the user does.
func (h *tabsHub) closes(tab *leapmuxv1.TabIdent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.tabs, tab.GetTabId())
}

func (h *tabsHub) pin(t *testing.T, tabID string, pinned bool) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	require.Contains(t, h.tabs, tabID)
	h.tabs[tabID].pinned = pinned
}

func (h *tabsHub) moveTo(t *testing.T, tabID, workspaceID string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	require.Contains(t, h.tabs, tabID)
	h.tabs[tabID].workspaceID = workspaceID
}

func (h *tabsHub) open() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := []string{}
	for id := range h.tabs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// cleanupFixture is a Worker with an Automation, whose Hub has its tabs.
type cleanupFixture struct {
	*eventsFixture
	hub *tabsHub
}

func newCleanupFixture(t *testing.T, spec *leapmuxv1.AutomationSpec, opts ...setupOption) *cleanupFixture {
	t.Helper()
	f := newEventsFixture(t, spec, opts...)
	f.workspacesAtHub()
	return withTabsHub(t, f, &tabsHub{tabs: map[string]*tabAtHub{}, published: map[string]bool{}})
}

func withTabsHub(t *testing.T, f *eventsFixture, hub *tabsHub) *cleanupFixture {
	t.Helper()
	withoutTerminalProcess(f.svc)
	// A tab that a test stored itself was opened where the Hub has it (see has).
	if creation := f.svc.readTabCreationIdentityFn; creation != nil {
		f.svc.readTabCreationIdentityFn = func(ctx context.Context, key db.GetTabCreationParams) (db.TabCreation, error) {
			row, err := creation(ctx, key)
			publication := &leapmuxv1.TabPublication{}
			if err != nil || proto.Unmarshal(row.PublicationPayload, publication) != nil {
				return row, err
			}
			if placement := publication.GetCreation().GetPlacement(); placement.GetWorkspaceId() == "fixture-workspace" {
				placement.WorkspaceId = workspaceOfRuns
				row.PublicationPayload, err = proto.Marshal(publication)
			}
			return row, err
		}
	}
	publish := f.svc.PublishTab
	f.svc.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		id := request.GetCreation().GetTabId()
		hub.mu.Lock()
		hub.published[id] = true
		hub.tabs[id] = &tabAtHub{
			ident:       &leapmuxv1.TabIdent{TabType: request.GetTabType(), TabId: id},
			workspaceID: request.GetCreation().GetPlacement().GetWorkspaceId(),
		}
		hub.mu.Unlock()
		return publish(ctx, request)
	}
	f.svc.CancelTabPublication = func(_ context.Context, request *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		id := request.GetCreation().GetTabId()
		assert.Equal(t, closedByWorker, mode, "only this mode keeps a pinned tab")
		if hub.beforeClose != nil {
			if err := hub.beforeClose(id); err != nil {
				return 0, err
			}
		}
		if err := hub.ask("close " + id); err != nil {
			return 0, err
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if tab := hub.tabs[id]; tab != nil && tab.pinned {
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_PINNED, nil
		}
		delete(hub.tabs, id)
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}
	f.svc.CheckTabRetirement = func(_ context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return slices.DeleteFunc(slices.Clone(tabs), func(tab *leapmuxv1.TabIdent) bool {
			return !hub.published[tab.GetTabId()] || hub.tabs[tab.GetTabId()] != nil
		}), nil
	}
	f.svc.ListAutomationWorkspaces = func(_ context.Context, ids []string) ([]*leapmuxv1.AutomationWorkspace, error) {
		if err := hub.ask("pins of " + strings.Join(ids, " ")); err != nil {
			return nil, err
		}
		hub.mu.Lock()
		workspaces := make([]*leapmuxv1.AutomationWorkspace, len(ids))
		for i, id := range ids {
			workspaces[i] = &leapmuxv1.AutomationWorkspace{WorkspaceId: id}
			for _, tab := range hub.tabs {
				if tab.pinned && tab.workspaceID == id {
					workspaces[i].PinnedTabs = append(workspaces[i].PinnedTabs, tab.ident)
				}
			}
		}
		hub.mu.Unlock()
		if hub.afterList != nil {
			hub.afterList()
		}
		return workspaces, nil
	}
	f.svc.ListOwnedTabs = func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		if err := hub.ask("tabs"); err != nil {
			return nil, err
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		answer := &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: "user-1"}
		for _, tab := range hub.tabs {
			answer.TabStates = append(answer.TabStates, &leapmuxv1.WorkerTabState{Tab: tab.ident, WorkspaceId: tab.workspaceID})
		}
		return answer, nil
	}
	return &cleanupFixture{eventsFixture: f, hub: hub}
}

// starts starts a run by hand and waits until its agent works. The branch has the first 4 characters of the ID.
func (f *cleanupFixture) starts(t *testing.T, id string) db.AutomationRun {
	t.Helper()
	f.runNow(t, userCaller(), id, "")
	// The start creates a worktree and writes a database, which can take longer than RequireEventually waits.
	for ctx := testutil.WallClockContext(t); ; time.Sleep(10 * time.Millisecond) {
		f.quiet(t)
		run := f.byID(t, id)
		if run.Status == runWorking {
			return run
		}
		if ctx.Err() != nil {
			queue, err := f.svc.InputQueue.Snapshot(t.Context(), run.AgentID)
			require.Fail(t, "the run does not work", "%+v, its queue: %+v %v", run, queue, err)
		}
	}
}

// finishesOpen finishes a run whose programs stay open. A late note, for example about the start of the program, starts
// the wait for a quiet run again. So one step of the clock is not always enough.
func (f *cleanupFixture) finishesOpen(t *testing.T, id string) {
	t.Helper()
	testutil.RequireEventually(t, func() bool {
		f.turn(t, f.byID(t, id).AgentID, false)
		f.pass(t, 11*time.Second)
		return f.byID(t, id).Status == runFinished
	}, "the run %s finishes", id)
	require.False(t, f.byID(t, id).ReleasedAt.Valid, "the programs of the run %s are open", id)
}

// ends finishes a run and closes its programs.
func (f *cleanupFixture) ends(t *testing.T, id string) db.AutomationRun {
	t.Helper()
	f.finishesOpen(t, id)
	f.closes(t, id)
	return f.byID(t, id)
}

func (f *cleanupFixture) closes(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, f.engine().endRun(t.Context(), id, runEnd{}))
	require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), id))
	f.quiet(t)
}

func (f *cleanupFixture) runs(t *testing.T, id string) db.AutomationRun {
	t.Helper()
	f.starts(t, id)
	return f.ends(t, id)
}

func (f *cleanupFixture) byID(t *testing.T, id string) db.AutomationRun {
	t.Helper()
	run, err := f.svc.Queries.GetAutomationRun(t.Context(), id)
	require.NoError(t, err)
	return run
}

func (f *cleanupFixture) keeps(t *testing.T, runs int64) {
	t.Helper()
	require.NoError(t, f.svc.Queries.SetAutomationKeepRuns(t.Context(), db.SetAutomationKeepRunsParams{
		KeepRuns: runs, UpdatedAt: sqltime.NewSQLiteTime(f.clock.Now()),
	}))
}

func (f *cleanupFixture) cleansUp(t *testing.T) {
	t.Helper()
	f.engine().cleanUp(t.Context())
}

// opens opens a tab as an agent of a run, and waits until its worktree exists.
func (f *cleanupFixture) opens(t *testing.T, caller channel.Caller, kind leapmuxv1.TabType, tabID, dir string, setup *leapmuxv1.GitSetup) {
	t.Helper()
	method, request := withGitSetup(kind, tabID, dir, setup)
	f.asks(t, caller, method, request)
}

// asks opens the tab beside its opener, as an agent does without a workspace of its choice (see opensElsewhere).
func (f *cleanupFixture) asks(t *testing.T, caller channel.Caller, method string, request proto.Message) {
	t.Helper()
	creationOfRequest(request).Placement.WorkspaceId = workspaceOfRuns
	f.opensElsewhere(t, caller, method, request)
}

// opensElsewhere opens the tab in the workspace of the request.
func (f *cleanupFixture) opensElsewhere(t *testing.T, caller channel.Caller, method string, request proto.Message) {
	t.Helper()
	tabID := creationOfRequest(request).GetTabId()
	require.Empty(t, callAs(t, f.d, caller, method, request))
	awaitCreationRecovery(t, f.svc)
	// The start of the tab runs Git, for example to create its worktree.
	testutil.RequireEventuallyWallClock(t, func() bool {
		// The start of a terminal waits a moment for its size.
		if wait, waits := f.clock.Peek(); waits && wait <= pendingResizeWaitCap {
			_, advanced := f.clock.AdvanceNext()
			advanced.MustWait(testutil.WallClockContext(t))
		}
		return !f.svc.AgentStartup.hasUnfinishedClaim(tabID) && !f.svc.TerminalStartup.hasUnfinishedClaim(tabID)
	}, "the tab started")
	f.quiet(t)
}

func creationOfRequest(request proto.Message) *leapmuxv1.TabCreation {
	switch request := request.(type) {
	case *leapmuxv1.OpenAgentRequest:
		return request.GetCreation()
	case *leapmuxv1.OpenTerminalRequest:
		return request.GetCreation()
	}
	return nil
}

func (f *cleanupFixture) agentIsOpen(t *testing.T, agentID string) bool {
	t.Helper()
	return !requireAgentRow(t, f.svc, agentID).ClosedAt.Valid
}

func hasBranch(t *testing.T, repo, branch string) bool {
	t.Helper()
	return git(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/"+branch) == branch
}

const (
	tabOfAgent    = leapmuxv1.TabType_TAB_TYPE_AGENT
	tabOfTerminal = leapmuxv1.TabType_TAB_TYPE_TERMINAL
)

// The whole deletion of an old run: its tabs, the ones that its agents opened, their worktrees and scratch folders, and
// the branches that nobody needs. The line stays, and so do the newer runs.
func TestAutomationCleanup_AnOldRun(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f := newCleanupFixture(t, worktreeSpec(repo, ""))
	f.keeps(t, 1)
	old := f.starts(t, "r001")
	own := agentTabCaller(old.AgentID)
	f.opens(t, own, tabOfAgent, "helper", repo, createWorktreeSetup("helper-branch", ""))
	ofHelper := tabCaller("helper", claudeAgent("helper"), claudeAgent(old.AgentID))
	f.opens(t, ofHelper, tabOfTerminal, "terminal", repo, createWorktreeSetup("terminal-branch", ""))
	method, request := scratchCreationRequest(tabOfAgent, creationIntent("scratch-helper"))
	f.asks(t, own, method, request)
	old = f.ends(t, "r001")
	require.Len(t, old.Folders, 4)
	paths := []string{}
	for _, folder := range old.Folders {
		path := folder.Worktree
		if folder.ScratchID != "" {
			path = requireAgentRow(t, f.svc, "scratch-helper").WorkingDir
			require.NoError(t, os.WriteFile(filepath.Join(path, "notes.txt"), []byte("only here"), 0o600))
		}
		require.DirExists(t, path)
		paths = append(paths, path)
	}
	newer := f.runs(t, "r002")
	f.hub.takeAsked()
	changes := f.changes.Load()

	f.cleansUp(t)
	for _, path := range paths {
		assert.NoDirExists(t, path)
	}
	for _, branch := range []string{old.Branch, "helper-branch", "terminal-branch"} {
		assert.False(t, hasBranch(t, repo, branch), branch)
	}
	for _, id := range []string{old.AgentID, "helper", "scratch-helper"} {
		assert.False(t, f.agentIsOpen(t, id), id)
	}
	cleaned := f.byID(t, "r001")
	assert.True(t, cleaned.CleanedAt.Valid)
	assert.Empty(t, cleaned.Folders)
	assert.Equal(t, runFinished, cleaned.Status, "the line stays")
	assert.Greater(t, f.changes.Load(), changes, "the app reads the list again")
	asked := f.hub.takeAsked()
	assert.Equal(t, []string{"pins of " + workspaceOfRuns, "tabs"}, asked[:2])
	closes := slices.DeleteFunc(asked, func(what string) bool { return !strings.HasPrefix(what, "close ") })
	require.Len(t, closes, 4)
	assert.ElementsMatch(t, []string{"close helper", "close scratch-helper", "close terminal"}, closes[:3], "the opened tabs close first")
	assert.Equal(t, "close "+old.AgentID, closes[3])

	assert.Equal(t, newer, f.byID(t, "r002"))
	assert.DirExists(t, newer.Folders[0].Worktree)
	assert.True(t, hasBranch(t, repo, newer.Branch))
	assert.True(t, f.agentIsOpen(t, newer.AgentID))
	f.cleansUp(t)
	assert.Empty(t, f.hub.takeAsked(), "nothing is left, so nobody asks the Hub")
	assert.False(t, f.engine().claims.isClaimed("r001"))
}

// finished seeds finished runs with closed programs and without a tab, the oldest one first.
func (f *cleanupFixture) finished(t *testing.T, ids ...string) {
	t.Helper()
	for _, id := range ids {
		f.seedRun(t, id, "event", runEndedClosed)
	}
}

func (f *cleanupFixture) cleaned(t *testing.T) []string {
	t.Helper()
	ids := []string{}
	for _, line := range f.lines(t) {
		if line.Status == runFinished && line.CleanedAt.Valid {
			ids = append(ids, line.ID)
		}
	}
	return ids
}

func numbered(prefix string, count int) []string {
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s%02d", prefix, i+1)
	}
	return ids
}

// The newest finished runs of each Automation stay. The order is the one of the starts, and not the one of the ends.
func TestAutomationCleanup_KeepsTheNewestRuns(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		keep int64 // -1: the user never set it.
		want []string
	}{
		"the default is 10": {-1, numbered("r", 2)},
		"10":                {10, numbered("r", 2)},
		"1":                 {1, numbered("r", 11)},
		"12":                {12, []string{}},
		"0 keeps every run": {0, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.finished(t, numbered("r", 12)...)
			f.exec(t, `UPDATE automation_runs SET ended_at = '2020-01-01T00:00:00.000Z' WHERE id = 'r12'`)
			keep := tc.keep
			if keep < 0 {
				keep = 10
			} else {
				f.keeps(t, keep)
			}
			old, err := f.engine().oldRuns(t.Context(), keep)
			require.NoError(t, err)
			assert.Len(t, old, len(tc.want), "the number that a save shows before it deletes")
			assert.Empty(t, f.cleaned(t), "to count deletes nothing")
			f.cleansUp(t)
			assert.Equal(t, tc.want, f.cleaned(t))
			assert.Len(t, f.lines(t), 12, "each line stays in the list")
		})
	}
}

// The runs of another Automation, of another owner, and at another Hub count for themselves, and only the ones of the
// present owner go.
func TestAutomationCleanup_EachAutomationForItself(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.engine().changed = func(string) {}
	f.keeps(t, 2)
	f.create(t, "second", "user-1", testHub, scratchSpec())
	f.create(t, "deleting", "user-1", testHub, scratchSpec())
	f.create(t, "of-another-user", "user-2", testHub, scratchSpec())
	f.create(t, "at-another-hub", "user-1", "https://other.example.test", scratchSpec())
	f.finished(t, numbered("a", 3)...)
	for _, id := range []string{"second", "deleting", "of-another-user", "at-another-hub"} {
		ids := numbered(id, 4)
		f.finished(t, ids...)
		f.exec(t, `UPDATE automation_runs SET automation_id = ? WHERE id LIKE ?`, id, id+"%")
	}
	f.exec(t, `UPDATE automations SET workspace_state = ? WHERE id = 'deleting'`, workspaceDeleting)
	f.cleansUp(t)
	assert.Equal(t, []string{"a01", "second01", "second02"}, f.cleaned(t))
}

// Only a finished run goes. A run with an open program counts, and it goes after its program closed.
func TestAutomationCleanup_WhichRunsStay(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set    string
		counts bool
	}{
		"failed":                  {set: runFailedAndEnded},
		"stopped":                 {set: `status = 4, ended_at = started_at, released_at = started_at`},
		"interrupted":             {set: `status = 6, ended_at = started_at, released_at = started_at`},
		"it works":                {set: runWorks},
		"it starts":               {set: runStarts},
		"the user wrote":          {set: runEndedClosed + `, user_input_at = started_at`},
		"finished, and open":      {set: runEndedOpen, counts: true},
		"a line without a run":    {set: `status = 7, agent_id = '', input_id = '', ended_at = started_at, released_at = started_at, cleaned_at = started_at`},
		"another cleanup deleted": {set: runEndedClosed + `, cleaned_at = started_at`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.engine().notes.isOpen = false // The seeded runs have no agent, so no look may end them.
			f.keeps(t, 1)
			f.finished(t, "old")
			f.seedRun(t, "oldest", "event", tc.set)
			f.exec(t, `UPDATE automation_runs SET sequence = -1 WHERE id = 'oldest'`)
			before := f.byID(t, "oldest")
			f.cleansUp(t)
			assert.Equal(t, before, f.byID(t, "oldest"), "an old run that stays")

			old, err := f.engine().oldRuns(t.Context(), 1)
			require.NoError(t, err)
			assert.Empty(t, old, "the number of a smaller setting does not have it either")

			f.seedRun(t, "newest", "event", tc.set)
			f.cleansUp(t)
			assert.Equal(t, tc.counts, f.byID(t, "old").CleanedAt.Valid, "a newer run of this kind takes a place only when it counts")
			if tc.counts {
				f.exec(t, `UPDATE automation_runs SET released_at = started_at WHERE id = 'oldest'`)
				f.cleansUp(t)
				assert.True(t, f.byID(t, "oldest").CleanedAt.Valid, "its program is closed now")
			}
		})
	}
}

// A kept run does not count: 2 runs with a pinned tab and one with an input of the user leave 13 of them.
func TestAutomationCleanup_AKeptRunDoesNotCount(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.finished(t, numbered("r", 14)...)
	f.exec(t, `UPDATE automation_runs SET user_input_at = started_at WHERE id = 'r13'`)
	seedAgentOpenedBy(t, f.svc, "agent-r12")
	seedAgentOpenedBy(t, f.svc, "agent-r01")
	seedAgentOpenedBy(t, f.svc, "helper-of-r01", "agent-r01")
	seedAgentOpenedBy(t, f.svc, "ordinary")
	for _, id := range []string{"agent-r12", "agent-r01", "helper-of-r01", "ordinary"} {
		f.hub.has(agentTabIdent(id))
	}
	f.hub.pin(t, "agent-r12", true)
	f.hub.pin(t, "helper-of-r01", true)
	f.hub.pin(t, "ordinary", true)
	f.cleansUp(t)
	assert.Equal(t, []string{"r02"}, f.cleaned(t), "11 count, and 10 of them stay")
	assert.NotContains(t, strings.Join(f.hub.takeAsked(), " "), "close", "a run with a pinned tab closes no tab")

	f.hub.pin(t, "helper-of-r01", false)
	f.cleansUp(t)
	assert.Equal(t, []string{"r01", "r02"}, f.cleaned(t), "after the unpin, the next cleanup takes it")
}

// A run with a pinned tab keeps its worktree and its scratch folder, whichever of its tabs has the pin.
func TestAutomationCleanup_APinnedTabKeepsTheFolders(t *testing.T) {
	t.Parallel()
	for _, pinned := range []string{"own", "helper"} {
		t.Run(pinned, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f := newCleanupFixture(t, worktreeSpec(repo, ""))
			f.keeps(t, 1)
			old := f.starts(t, "r001")
			method, request := scratchCreationRequest(tabOfAgent, creationIntent("helper"))
			f.asks(t, agentTabCaller(old.AgentID), method, request)
			tabID := "helper"
			if pinned == "own" {
				tabID = old.AgentID
			}
			f.hub.pin(t, tabID, true)
			old = f.ends(t, "r001")
			assert.False(t, f.svc.Agents.HasAgent(old.AgentID), "a pin keeps no program")
			f.runs(t, "r002")
			for range 2 {
				f.cleansUp(t)
			}
			scratch := requireAgentRow(t, f.svc, "helper").WorkingDir
			assert.Equal(t, old, f.byID(t, "r001"))
			assert.DirExists(t, old.Folders[0].Worktree)
			assert.DirExists(t, scratch)
			assert.True(t, f.agentIsOpen(t, old.AgentID) && f.agentIsOpen(t, "helper"))

			f.hub.pin(t, tabID, false)
			f.cleansUp(t)
			assert.True(t, f.byID(t, "r001").CleanedAt.Valid)
			assert.NoDirExists(t, old.Folders[0].Worktree)
			assert.NoDirExists(t, scratch)
		})
	}
}

// Stop and the time limit close the program of a run with a pinned tab, and the tab stays.
func TestAutomationCleanup_APinKeepsNoProgram(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]runEnd{"Stop": {status: runStopped}, "the time limit": endAtLimit(testRunLimit)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			run := f.starts(t, "r001")
			f.hub.pin(t, run.AgentID, true)
			f.turn(t, run.AgentID, false)
			require.NoError(t, f.engine().endRun(t.Context(), run.ID, end))
			require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), run.ID))
			assert.False(t, f.svc.Agents.HasAgent(run.AgentID))
			assert.True(t, f.agentIsOpen(t, run.AgentID))
			assert.Equal(t, []string{run.AgentID}, f.hub.open())
		})
	}
}

// The user pins a tab after the cleanup read the pins. The Hub refuses the close. The run stays with the tabs that are still
// open, and a message continues it.
func TestAutomationCleanup_ThePinThatOnlyTheHubKnows(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pins func(*testing.T, *cleanupFixture, string)
		// helperPinned: the helper has the pin, and not the own agent.
		helperPinned bool
	}{
		"between the look and the close": {pins: func(t *testing.T, f *cleanupFixture, tabID string) {
			f.hub.afterList = func() { f.hub.pin(t, tabID, true) }
		}},
		"at an opened agent": {helperPinned: true, pins: func(t *testing.T, f *cleanupFixture, tabID string) {
			f.hub.afterList = func() { f.hub.pin(t, tabID, true) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.keeps(t, 1)
			old := f.starts(t, "r001")
			f.opens(t, agentTabCaller(old.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
			old = f.ends(t, "r001")
			f.runs(t, "r002")
			pinned := old.AgentID
			if tc.helperPinned {
				pinned = "helper"
			}
			tc.pins(t, f, pinned)
			f.cleansUp(t)
			after := f.byID(t, "r001")
			assert.False(t, after.CleanedAt.Valid)
			assert.Equal(t, old.Folders, after.Folders)
			assert.DirExists(t, requireAgentRow(t, f.svc, old.AgentID).WorkingDir)
			assert.True(t, f.agentIsOpen(t, old.AgentID))
			assert.Equal(t, tc.helperPinned, f.agentIsOpen(t, "helper"), "the opened tabs close first")
			assert.Equal(t, tc.helperPinned, slices.Contains(f.hub.open(), "helper"))
			require.NoError(t, f.svc.ResolvePendingTabCreations(t.Context()), "no creation waits for this close")

			f.hub.afterList = nil
			require.Empty(t, f.send(t, userCaller(), messageTo(old.AgentID, "go-on", "Go on.")))
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), old.AgentID+": Go on.") }, "the message reaches the agent")
			assert.Equal(t, runWorking, f.byID(t, "r001").Status)
		})
	}
}

// deletedNow is the refusal of an input to a run that the cleanup deletes.
func deletedNow(t *testing.T, refusals []testError) bool {
	t.Helper()
	if len(refusals) == 0 {
		return false
	}
	require.Len(t, refusals, 1)
	require.Equal(t, msgRunIsDeleted, refusals[0].message)
	return true
}

// An input of the user and the claim never miss each other: with the input first the run stays, and with the claim first
// the input is refused. That holds for the own agent and for an opened one.
func TestAutomationCleanup_TheClaimAndAnInputOfTheUser(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		// arrange lets send run in one moment of the cleanup.
		arrange func(f *cleanupFixture, own string, send func())
		refused bool
		// helperStays: the cleanup did not get to the opened agent.
		helperStays bool
	}{
		"the input comes before the cleanup": {arrange: func(_ *cleanupFixture, _ string, send func()) { send() }, helperStays: true},
		"the input comes between the choice and the claim": {
			arrange:     func(f *cleanupFixture, _ string, send func()) { f.hub.afterList = send },
			helperStays: true,
		},
		"directly after the claim, before the cleanup read the run": {
			refused: true,
			arrange: func(f *cleanupFixture, _ string, send func()) {
				f.hub.afterList = func() {
					f.engine().mu.Lock() // The cleanup cannot read the run.
					go func() {
						defer f.engine().mu.Unlock()
						for !f.engine().claims.isClaimed("r001") {
							time.Sleep(time.Millisecond)
						}
						send()
					}()
				}
			},
		},
		"before the first close": {
			refused: true,
			arrange: func(f *cleanupFixture, _ string, send func()) {
				f.hub.beforeClose = func(tabID string) error {
					if tabID == "helper" {
						send()
					}
					return nil
				}
			},
		},
		"between the closes": {
			refused: true,
			arrange: func(f *cleanupFixture, own string, send func()) {
				f.hub.beforeClose = func(tabID string) error {
					if tabID == own {
						send()
					}
					return nil
				}
			},
		},
	} {
		for _, target := range []string{"the own agent", "an opened agent"} {
			if target == "an opened agent" && name == "between the closes" {
				continue // Its tab is closed then.
			}
			t.Run(name+"/"+target, func(t *testing.T) {
				t.Parallel()
				f := newCleanupFixture(t, scratchSpec())
				f.keeps(t, 1)
				old := f.starts(t, "r001")
				f.opens(t, agentTabCaller(old.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
				old = f.ends(t, "r001")
				f.runs(t, "r002")
				folder := requireAgentRow(t, f.svc, old.AgentID).WorkingDir
				to := old.AgentID
				if target == "an opened agent" {
					to = "helper"
				}
				var refusals []testError
				sent := false
				tc.arrange(f, old.AgentID, func() {
					if !sent {
						sent = true
						refusals = f.send(t, userCaller(), messageTo(to, "go-on", "Go on."))
					}
				})
				f.cleansUp(t)
				require.True(t, sent)
				require.Equal(t, tc.refused, deletedNow(t, refusals))
				if tc.refused {
					assert.True(t, f.byID(t, "r001").CleanedAt.Valid)
					assert.NoDirExists(t, folder)
					assert.NotContains(t, f.texts(), to+": Go on.")
					return
				}
				testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), to+": Go on.") }, "the program gets the message")
				run := f.byID(t, "r001")
				assert.True(t, run.UserInputAt.Valid && !run.CleanedAt.Valid)
				assert.DirExists(t, folder)
				assert.True(t, f.agentIsOpen(t, old.AgentID))
				assert.Equal(t, tc.helperStays, f.agentIsOpen(t, "helper"))
				f.turn(t, to, false)
			})
		}
	}
}

// The same with both at once, over and over: the message arrives and the run stays, or the message is refused and the run
// goes. There is no third result.
func TestAutomationCleanup_ARaceOfTheClaimAndAnInput(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	results := map[bool]int{}
	for i := range 25 {
		id := fmt.Sprintf("r%03d", i)
		old := f.runs(t, id)
		f.finished(t, fmt.Sprintf("newer-%d", i))
		folder := requireAgentRow(t, f.svc, old.AgentID).WorkingDir
		var both sync.WaitGroup
		var refused bool
		both.Go(func() {
			time.Sleep(time.Duration(i%3) * 100 * time.Microsecond)
			f.cleansUp(t)
		})
		both.Go(func() {
			time.Sleep(time.Duration(i%5) * 100 * time.Microsecond)
			refusals := f.send(t, userCaller(), messageTo(old.AgentID, "go-on-"+id, "Go on."))
			refused = len(refusals) > 0
		})
		both.Wait()
		run := f.byID(t, id)
		results[refused]++
		assert.Equal(t, refused, run.CleanedAt.Valid, "round %d", i)
		assert.Equal(t, refused, !run.UserInputAt.Valid, "round %d", i)
		assert.Equal(t, !refused, f.agentIsOpen(t, old.AgentID), "round %d", i)
		if refused {
			assert.NoDirExists(t, folder)
		} else {
			assert.DirExists(t, folder)
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), old.AgentID+": Go on.") }, "the message arrives")
			f.turn(t, old.AgentID, false)
			require.NoError(t, f.engine().stopRun(t.Context(), id)) // The next run by hand waits for it.
			require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), id))
		}
	}
	t.Logf("%d messages were refused, and %d arrived", results[true], results[false])
}
