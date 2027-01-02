package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// The cleanup of old runs. Each Automation keeps its newest finished runs, as many as the setting of this Worker says.
// Of an older one, the cleanup closes the tabs and deletes the folders (see automation_cleanup_folders.go). The line of the
// run stays in the list.
//
// Nobody confirms such a deletion, so each step decides from the present state: the setting, the pins, the tabs, and the
// folders. After a stop in the middle, the next cleanup does the rest for the same reason.

const (
	// cleanedRunsTimerTag identifies the timer of the cleanup on the clock.
	cleanedRunsTimerTag = "automation-cleanup"
	// listedRuns is how many runs the list of an Automation keeps, and listedLineAge is how long it keeps a line without
	// a run.
	listedRuns    = 1000
	listedLineAge = 90 * 24 * time.Hour
	// closedByWorker lets the Hub refuse the close of a pinned tab.
	closedByWorker = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_CLOSED_BY_WORKER
)

// StartAutomationCleanupLoop starts the goroutine that deletes the old runs: once an hour, and after each sign of
// cleanUpSoon. The returned channel closes when it ended.
func (svc *Service) StartAutomationCleanupLoop(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		e := svc.automations
		for {
			e.cleanUp(ctx)
			timer := svc.Clock.NewTimer(cleanupInterval+rand.N(cleanupJitter), cleanedRunsTimerTag)
			select {
			case <-ctx.Done():
			case <-timer.C:
			case <-e.cleanupDue:
			}
			timer.Stop(cleanedRunsTimerTag)
			if ctx.Err() != nil {
				return
			}
		}
	}()
	return done
}

// cleanUpSoon asks for a cleanup now, because a run finished, its programs closed, the setting changed, or the connection
// to the Hub is there. It never blocks.
func (e *AutomationEngine) cleanUpSoon() { signal(e.cleanupDue) }

// cleanupTabCache memoizes immutable tab->creation-workspace and tab->run lookups
// across iterations of a single cleanUp pass so deleting K runs does not repeat
// per-tab SQLite and json_each queries on every iteration.
type cleanupTabCache struct {
	creationWorkspace map[string]string
	tabRunID          map[string]string
}

func newCleanupTabCache() *cleanupTabCache {
	return &cleanupTabCache{
		creationWorkspace: make(map[string]string),
		tabRunID:          make(map[string]string),
	}
}

// cleanUp is one cleanup. Without a connection to the Hub it does nothing, because only the Hub knows the pins.
func (e *AutomationEngine) cleanUp(ctx context.Context) {
	failed := func(what string, err error) {
		if err != nil && ctx.Err() == nil {
			slog.Warn("the cleanup of old Automation runs failed; the next one tries again", "step", what, "error", err)
		}
	}
	cache := newCleanupTabCache()
	tried := make(map[string]bool)
	for {
		if ctx.Err() != nil || !e.svc.hubConnected() {
			return // The next connection asks for a cleanup.
		}
		// The user sees the tabs of the first runs close, and can still save the others: with a larger number, a pin, or a
		// Keep. So the choice of each run is a new one.
		run, err := e.nextOldRun(ctx, tried, cache)
		if err != nil {
			failed("choose a run", err)
			return
		}
		if run == nil {
			break
		}
		tried[run.id] = true
		failed("delete the run "+run.id, e.cleanUpRun(ctx, *run, cache))
	}
	failed("correct the folders in the lists", e.correctFolders(ctx, tried))
	failed("shorten the lists", e.shortenLists(ctx))
}

// nextOldRun returns a run that a cleanup deletes with the present setting, and that it did not try yet, or nil.
func (e *AutomationEngine) nextOldRun(ctx context.Context, tried map[string]bool, cache *cleanupTabCache) (*oldRun, error) {
	keep, err := e.svc.automationKeepRuns(ctx)
	if err != nil {
		return nil, err
	}
	old, err := e.oldRunsWithCache(ctx, keep, cache)
	if err != nil {
		return nil, err
	}
	for _, run := range old {
		if !tried[run.id] {
			return &run, nil
		}
	}
	return nil, nil
}

// automationKeepRuns returns how many finished runs of each Automation stay. 0 keeps every run.
func (svc *Service) automationKeepRuns(ctx context.Context) (int64, error) {
	keep, err := svc.Queries.GetAutomationKeepRuns(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.AutomationKeepRunsDefault, nil
	}
	return keep, err
}

// oldRun is a run that the cleanup deletes, with the workspace of its Automation.
type oldRun struct{ id, workspaceID string }

// oldRuns returns the runs that a cleanup with this setting deletes: the finished runs of each Automation of the present
// owner beyond the newest ones, with closed programs. The number of a setting that nobody saved yet is len(oldRuns(...)).
//
// A run with an input of the user and a run of keptByUser stay, and they do not count.
func (e *AutomationEngine) oldRuns(ctx context.Context, keep int64) ([]oldRun, error) {
	return e.oldRunsWithCache(ctx, keep, nil)
}

func (e *AutomationEngine) oldRunsWithCache(ctx context.Context, keep int64, cache *cleanupTabCache) ([]oldRun, error) {
	ownerID, ok := userid.OwnerFilter(e.svc.RegisteredBy())
	if !ok || keep == 0 {
		return nil, nil
	}
	finished, err := e.svc.Queries.ListFinishedRuns(ctx, db.ListFinishedRunsParams{
		OwnerUserID: ownerID, HubUrl: e.svc.sshHubScopeURL(), Ready: workspaceReady, Finished: runFinished,
	})
	if err != nil {
		return nil, fmt.Errorf("list the finished runs: %w", err)
	}
	ofAutomation := make(map[string][]db.ListFinishedRunsRow) // The newest run is the first one.
	for _, run := range finished {
		ofAutomation[run.AutomationID] = append(ofAutomation[run.AutomationID], run)
	}
	maps.DeleteFunc(ofAutomation, func(_ string, runs []db.ListFinishedRunsRow) bool { return int64(len(runs)) <= keep })
	if len(ofAutomation) == 0 {
		return nil, nil
	}
	kept, err := e.keptByUser(ctx, ofAutomation, cache)
	if err != nil {
		return nil, err
	}
	var old []oldRun
	for _, runs := range ofAutomation {
		counted := int64(0)
		for _, run := range runs {
			switch {
			case kept[run.ID]:
			case counted < keep:
				counted++
			case run.ReleasedAt.Valid:
				old = append(old, oldRun{id: run.ID, workspaceID: run.WorkspaceID})
			}
		}
	}
	return old, nil
}

// keptByUser returns the runs that the user keeps: one with a pinned tab, one with a tab that the user moved to another
// workspace, and one with a folder that is pinned or that has an open Quake terminal in it. The Hub knows the pins and the
// workspaces of the tabs.
//
// A Quake terminal counts, because the close of the last tab in its folder ends it with everything that runs there.
func (e *AutomationEngine) keptByUser(ctx context.Context, ofAutomation map[string][]db.ListFinishedRunsRow, cache *cleanupTabCache) (map[string]bool, error) {
	workspaces := make([]string, 0, len(ofAutomation))
	for _, runs := range ofAutomation {
		workspaces = append(workspaces, runs[0].WorkspaceID)
	}
	tabs, err := e.svc.pinnedTabsIn(ctx, workspaces)
	if err != nil {
		return nil, err
	}
	moved, err := e.svc.movedTabs(ctx, cache)
	if err != nil {
		return nil, err
	}
	kept := make(map[string]bool)
	for _, tab := range append(tabs, moved...) {
		tabID := tab.GetTabId()
		if cache != nil {
			if runID, cached := cache.tabRunID[tabID]; cached {
				if runID != "" {
					kept[runID] = true
				}
				continue
			}
		}
		run, err := runOfTab(ctx, e.svc.Queries, tabID)
		if err != nil {
			return nil, err
		}
		runID := ""
		if run != nil {
			runID = run.ID
			kept[runID] = true
		}
		if cache != nil {
			cache.tabRunID[tabID] = runID
		}
	}
	folders, err := e.svc.pinnedFolders(ctx, e.svc.RegisteredBy())
	if err != nil {
		return nil, err
	}
	for _, shell := range e.svc.QuakeTerminals.ListOpen() {
		folders = append(folders, pathutil.Canonicalize(shell.WorkingDir))
	}
	base, err := e.svc.scratchBase()
	if err != nil {
		return nil, err
	}
	for _, runs := range ofAutomation {
		for _, run := range runs {
			if slices.ContainsFunc(run.Folders, func(folder stored.Folder) bool { return isAnyInside(folders, pathOfFolder(base, folder)) }) {
				kept[run.ID] = true
			}
		}
	}
	return kept, nil
}

// movedTabs returns the tabs that stand in another workspace now than the one in which they were opened. An agent can open
// a helper in any workspace, so the workspace of the Automation says nothing about it.
//
// The own agent of a run always starts in the workspace of its Automation. Its creation does not say so when the user moved
// the tab, closed it, and reopened it in the other workspace.
func (svc *Service) movedTabs(ctx context.Context, cache *cleanupTabCache) ([]*leapmuxv1.TabIdent, error) {
	tabs, err := svc.tabsAtHub(ctx)
	if err != nil {
		return nil, err
	}
	ofAutomation, err := svc.workspacesOfRunTabs(ctx, tabs)
	if err != nil {
		return nil, err
	}
	var moved []*leapmuxv1.TabIdent
	for _, tab := range tabs {
		tabID := tab.GetTab().GetTabId()
		createdWorkspace, hasCreated := ofAutomation[tabID]
		if !hasCreated && cache != nil {
			createdWorkspace, hasCreated = cache.creationWorkspace[tabID]
		}
		if !hasCreated {
			_, publication, err := svc.publicationOfTab(ctx, svc.RegisteredBy(), tabID)
			if errors.Is(err, sql.ErrNoRows) {
				if cache != nil {
					cache.creationWorkspace[tabID] = ""
				}
				continue
			}
			if err != nil {
				return nil, err
			}
			createdWorkspace = publication.GetCreation().GetPlacement().GetWorkspaceId()
			if cache != nil {
				cache.creationWorkspace[tabID] = createdWorkspace
			}
		}
		if createdWorkspace != "" && createdWorkspace != tab.GetWorkspaceId() {
			moved = append(moved, tab.GetTab())
		}
	}
	return moved, nil
}

// workspacesOfRunTabs returns the workspace of the Automation for each of these tabs that is the main tab of a run.
func (svc *Service) workspacesOfRunTabs(ctx context.Context, tabs []*leapmuxv1.WorkerTabState) (map[string]string, error) {
	var ids []string
	for _, tab := range tabs {
		if tab.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT || tab.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
			ids = append(ids, tab.GetTab().GetTabId())
		}
	}
	rows, err := svc.Queries.ListWorkspacesOfRunTabs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list the workspaces of the runs: %w", err)
	}
	workspaces := make(map[string]string, len(rows))
	for _, row := range rows {
		workspaces[row.TabID] = row.WorkspaceID
	}
	return workspaces, nil
}

// publicationOfTab returns the stored creation of a tab, and what this Worker asked the Hub to create for it.
func (svc *Service) publicationOfTab(ctx context.Context, owner userid.UserID, tabID string) (db.TabCreation, *leapmuxv1.TabPublication, error) {
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.TabCreation{}, nil, errCreationOwnerMissing
	}
	row, err := svc.readTabCreationIdentity(ctx, db.GetTabCreationParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID})
	if err != nil {
		return db.TabCreation{}, nil, fmt.Errorf("read the creation of the tab %s: %w", tabID, err)
	}
	publication := &leapmuxv1.TabPublication{}
	if err := proto.Unmarshal(row.PublicationPayload, publication); err != nil {
		return db.TabCreation{}, nil, fmt.Errorf("decode the publication of the tab %s: %w", tabID, err)
	}
	return row, publication, nil
}

// pinnedTabsIn returns the pinned tabs of these workspaces. The pin of a tab in another workspace, and the one of the view
// of a subagent, are not there: the Hub refuses to close these tabs.
func (svc *Service) pinnedTabsIn(ctx context.Context, workspaceIDs []string) ([]*leapmuxv1.TabIdent, error) {
	attempt, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	defer cancel()
	workspaces, err := svc.ListAutomationWorkspaces(attempt, workspaceIDs)
	if err != nil {
		return nil, fmt.Errorf("ask the Hub for the pinned tabs: %w", err)
	}
	var pinned []*leapmuxv1.TabIdent
	for _, workspace := range workspaces {
		pinned = append(pinned, workspace.GetPinnedTabs()...)
	}
	return pinned, nil
}

// cleanUpRun closes the tabs of a run, and then it deletes its folders. While it works, no input of the user continues the
// run (see runClaims).
func (e *AutomationEngine) cleanUpRun(ctx context.Context, old oldRun, cache *cleanupTabCache) error {
	e.claims.claim(old.id)
	defer e.claims.release(old.id)
	run, err := e.confirmClaim(ctx, old.id)
	if err != nil || run == nil {
		return err
	}
	// The row says that the programs are closed before they are gone. The end of the stop asks for a cleanup.
	if e.stops.isRunning(run.ID) {
		return nil
	}
	tabs, err := openTabsOfRun(ctx, e.svc.Queries, run.ID)
	if err != nil {
		return fmt.Errorf("list the tabs of the run: %w", err)
	}
	owner := e.svc.RegisteredBy()
	stays, err := e.closeTabsOfRun(ctx, owner, run, tabs, cache)
	if err != nil || stays {
		return err
	}
	return e.deleteFolders(ctx, owner, run, old.workspaceID)
}

// confirmClaim reads a claimed run, or returns nil when the cleanup must leave it alone. An input of the user reads the
// claim in its write transaction, and this reads the run in one. So an input that came first is in the row here, and each
// later one finds the claim.
//
// It also writes the title of each opened tab into the folder that this tab created, because its row goes with its close.
func (e *AutomationEngine) confirmClaim(ctx context.Context, runID string) (*db.AutomationRun, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var run db.AutomationRun
	stays := false
	err := e.svc.inTransaction(ctx, func(tx *sql.Tx) (err error) {
		q := e.svc.Queries.WithTx(tx)
		run, err = q.GetAutomationRun(ctx, runID)
		if errors.Is(err, sql.ErrNoRows) { // Its Automation is gone.
			stays = true
			return nil
		}
		if err != nil {
			return err
		}
		// Since the choice of the run, only the user can have changed it, because its programs are closed. A deletion of its
		// Automation decides about its folders in another way.
		automation, err := q.GetAutomation(ctx, run.AutomationID)
		if err != nil {
			return err
		}
		if stays = run.UserInputAt.Valid || automation.WorkspaceState != workspaceReady; stays {
			return nil
		}
		changed := false
		for i := range run.Folders {
			folder := &run.Folders[i]
			if folder.Title != "" || folder.IsOwn || folder.TabID == run.TabID {
				continue
			}
			if folder.Title, err = titleOfTab(ctx, q, folder.TabID); err != nil {
				return err
			}
			changed = changed || folder.Title != ""
		}
		if !changed {
			return nil
		}
		return q.SetAutomationRunFolders(ctx, db.SetAutomationRunFoldersParams{ID: runID, Folders: run.Folders})
	})
	if err != nil {
		return nil, fmt.Errorf("claim the run: %w", err)
	}
	if stays {
		return nil, nil
	}
	return &run, nil
}

// titleOfTab returns the title of an agent or of a terminal, or "" when its row is gone.
func titleOfTab(ctx context.Context, q *db.Queries, tabID string) (string, error) {
	title, err := q.GetAgentTitle(ctx, tabID)
	if errors.Is(err, sql.ErrNoRows) {
		title, err = q.GetTerminalTitle(ctx, tabID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return title, err
}

// closeTabsOfRun closes the tabs that the agents of a run opened, and then its own one. A tab that the user pins or moves
// meanwhile stops it, and stays says so: the run then keeps the tabs that are still open.
func (e *AutomationEngine) closeTabsOfRun(ctx context.Context, owner userid.UserID, run *db.AutomationRun, open archiveTabSet, cache *cleanupTabCache) (stays bool, err error) {
	var tabs []*leapmuxv1.TabIdent
	for _, id := range open.terminals {
		tabs = append(tabs, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: id})
	}
	own := slices.Index(open.agents, run.AgentID)
	if own >= 0 {
		open.agents = append(slices.Delete(open.agents, own, own+1), run.AgentID)
	}
	for _, id := range open.agents {
		tabs = append(tabs, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id})
	}
	for i, tab := range tabs {
		if i > 0 { // The choice of the run looked at the first one a moment ago.
			moved, err := e.svc.movedTabs(ctx, cache)
			if err != nil {
				return false, err
			}
			if slices.ContainsFunc(tabs[i:], func(tab *leapmuxv1.TabIdent) bool { return hasTab(moved, tab) }) {
				return true, nil
			}
		}
		if pinned, err := e.svc.closeTabAsWorker(ctx, owner, tab); err != nil || pinned {
			return pinned, err
		}
	}
	return false, nil
}

// closeTabAsWorker closes a tab that nobody asked to close. The Hub decides first: it keeps a pinned tab, and then nothing
// changes. After a stop in the middle, a second call does the rest.
func (svc *Service) closeTabAsWorker(ctx context.Context, owner userid.UserID, tab *leapmuxv1.TabIdent) (pinned bool, err error) {
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return false, errCreationOwnerMissing
	}
	unlock := sync.OnceFunc(svc.creations.lock(creationKey{owner: userID, tabID: tab.GetTabId()}))
	defer unlock()
	row, publication, err := svc.publicationOfTab(ctx, owner, tab.GetTabId())
	if err != nil {
		return false, err
	}
	attempt, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	outcome, err := svc.CancelTabPublication(attempt, publication, closedByWorker)
	cancel()
	switch {
	case err != nil:
		return false, fmt.Errorf("close the tab %s at the Hub: %w", tab.GetTabId(), err)
	case outcome == leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_PINNED:
		return true, nil
	case outcome != leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED:
		return false, fmt.Errorf("the Hub did not close the tab %s", tab.GetTabId())
	}
	var result *leapmuxv1.TabCloseOutcome
	if row.State == creationPending {
		// The Hub proves only the end of a tab that it published, and it did not publish this one. Its answer is the fence
		// that the cancellation of a creation needs.
		if row, err = setCreationCancel(ctx, svc.Queries, row, keepWorktreeChoice, cancelUnpublished, true); err != nil {
			return false, fmt.Errorf("cancel the creation of the tab %s: %w", tab.GetTabId(), err)
		}
		unlock()
		if result, err = svc.finishPendingCreationCancellation(ctx, row); err != nil {
			return false, fmt.Errorf("cancel the creation of the tab %s: %w", tab.GetTabId(), err)
		}
	} else {
		unlock()
		result = svc.closeRetiredTab(ctx, userID, tab, keepWorktreeChoice)
	}
	if result.GetTeardownState() != teardownConfirmed {
		return false, fmt.Errorf("close the tab %s: %s", tab.GetTabId(), result.GetFailureMessage())
	}
	return false, nil
}

// shortenLists deletes the oldest lines of each list: the runs beyond the newest ones, and the old lines without a run. A
// run stays as long as it has a folder, because nothing else knows that LeapMux made this folder.
func (e *AutomationEngine) shortenLists(ctx context.Context) error {
	q := e.svc.Queries
	cutoff := e.svc.Clock.Now().Add(-listedLineAge)
	if err := q.DeleteOldAutomationLines(ctx, sqltime.SQLiteNullTimeOf(cutoff)); err != nil {
		return fmt.Errorf("delete the old lines without a run: %w", err)
	}
	if _, err := q.DeleteExpiredAutomationWebhookDeliveries(ctx, sqltime.NewSQLiteTime(cutoff)); err != nil {
		return fmt.Errorf("delete the old webhook deliveries: %w", err)
	}
	long, err := q.ListAutomationsWithManyRuns(ctx, listedRuns)
	if err != nil {
		return fmt.Errorf("find the long lists: %w", err)
	}
	for _, automationID := range long {
		if err := q.DeleteOldAutomationRuns(ctx, db.DeleteOldAutomationRunsParams{AutomationID: automationID, Kept: listedRuns}); err != nil {
			return fmt.Errorf("delete the runs beyond the newest ones: %w", err)
		}
	}
	return nil
}
