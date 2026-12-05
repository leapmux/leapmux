package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// registerCloseTabHandler registers CloseTab, the one close RPC for every tab
// type.
//
// Ordinary close work survives a mid-RPC disconnect. Pending creation
// cancellation also owns its work under the Service context, while the caller
// context lets that caller stop waiting. The method is TRACKED, so Shutdown
// drains ordinary close work before it tears down the database pool.
func registerCloseTabHandler(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, dispatchTracked, svc.handleCloseTab)
}

// handleCloseTab closes one tab of any type.
//
// The method itself requires only worker:read, because the scope a close needs
// depends on the tab type, which the method cannot state. Each case below
// applies, in this order: the scopes (requireCloseScopes), the existence guard,
// and (for AGENT, TERMINAL, and BROWSER) the archived-workspace refusal.
func (svc *Service) handleCloseTab(ctx context.Context, caller channel.Caller, r *leapmuxv1.CloseTabRequest, sender channel.ResponseWriter) {
	tabID := r.GetTab().GetTabId()
	if tabID == "" {
		sendInvalidArgument(sender, "tab.tab_id is required")
		return
	}
	// A BROWSER close removes directories named by the tab id, and the id
	// comes from the client, so an id outside the tab-id alphabet (such as
	// "../..") is refused before any other step.
	if r.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_BROWSER && !tabcreation.ValidTabID(tabID) {
		sendInvalidArgument(sender, "tab.tab_id is not a valid tab id")
		return
	}
	userID := caller.UserID.String()
	unlockCreation := sync.OnceFunc(svc.creations.lock(creationKey{owner: userID, tabID: tabID}))
	defer unlockCreation()
	if svc.cancelPendingCreation(ctx, caller, r, sender, unlockCreation) {
		return
	}
	action := r.GetWorktreeAction()
	switch tabType := r.GetTab().GetTabType(); tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		unlockCreation()
		if !requireCloseScopes(sender, caller, leapmuxv1.Scope_SCOPE_AGENT_WRITE, action) {
			return
		}
		archived, ok := svc.requireAgentID(sender, tabID)
		if !ok || refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_AGENT_WRITE, archived, "agent") {
			return
		}
		sendProtoResponse(sender, svc.closeAgentTabCommon(userID, tabID, action, dropWorktreeLink))
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		unlockCreation()
		if !requireCloseScopes(sender, caller, leapmuxv1.Scope_SCOPE_TERMINAL_WRITE, action) {
			return
		}
		archived, ok := svc.requireTerminalID(sender, tabID)
		if !ok || refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_TERMINAL_WRITE, archived, "terminal") {
			return
		}
		sendProtoResponse(sender, svc.closeTerminalTabCommon(userID, tabID, action, dropWorktreeLink))
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_BROWSER:
		svc.closePayloadTab(caller, sender, tabID, tabType, action, unlockCreation)
	default:
		sendInvalidArgument(sender, "tab.tab_type must be AGENT, TERMINAL, FILE, IMAGE or BROWSER")
	}
}

// closePayloadTab closes a FILE, IMAGE, or BROWSER tab. The stored kind
// determines the required scope and the resource to retire.
//
// Closing an absent row is idempotent and can still clear its worktree link.
//
// An agent may close only a BROWSER tab that it owns. The rule reads the
// STORED kind, because the requested one comes from the client: a close that
// states FILE for a BROWSER row is refused the same way. An absent row passes,
// so a retried close of the agent's own tab still succeeds.
func (svc *Service) closePayloadTab(caller channel.Caller, sender channel.ResponseWriter, tabID string, requested leapmuxv1.TabType, action leapmuxv1.WorktreeAction, unlockCreation func()) {
	unlockBrowser := svc.browserTabs.lock(tabID)
	unlock := sync.OnceFunc(func() {
		unlockBrowser()
		unlockCreation()
	})
	defer unlock()
	// The STORED kind decides which worktree_tabs link to drop -- the link row
	// carries the tab type, so closing an IMAGE tab as FILE would leave its link
	// behind.
	//
	// Only an ABSENT row may fall back, to the kind the caller stated. Such a
	// link is already dead to worktree_tab_liveness (no backing row means
	// is_live = 0) and the worktree GC reaps it either way. A read that FAILED
	// is different: the row may well be the other kind, and a wrong guess makes
	// GetWorktreeForTab miss, so a requested REMOVE degrades to KEEP with
	// nothing reported while the link outlives the payload row it described.
	userID := caller.UserID.String()
	tabType, err := svc.TabPayloads.TabTypeOf(bgCtx(), userID, tabID)
	if err != nil {
		if !errors.Is(err, ErrTabPayloadNotFound) {
			sendInternalError(sender, err.Error())
			return
		}
		tabType = requested
	}
	scope, _ := tabCloseScope(tabType)
	if !requireCloseScopes(sender, caller, scope, action) {
		return
	}
	if tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER && svc.refuseForeignBrowserClose(bgCtx(), caller, sender, tabID) {
		return
	}
	sendProtoResponse(sender, svc.closePayloadTabWithLifetimeLock(userID, tabID, tabType, action, dropWorktreeLink, unlock))
}

// requireCloseScopes answers PermissionDenied unless the caller's grant holds
// closeScope, the scope that closes a tab of the requested type, and reports
// whether the caller passed.
//
// A WORKTREE_ACTION_REMOVE close also needs git:write, whatever the tab type.
// The removal runs `git worktree remove --force` and `git branch -D` -- a
// destructive write that scope.proto places under git:write ("manage a
// worktree"). No closeScope carries git:write, so without this check a grant
// that may only close agent tabs, or only read files, could delete a worktree
// and its branch. The escalation happens here, at the action, so that a KEEP
// close keeps needing only closeScope.
func requireCloseScopes(sender channel.ResponseWriter, caller channel.Caller, closeScope leapmuxv1.Scope, action leapmuxv1.WorktreeAction) bool {
	// The refusal uses the words of the registrar's method-level check.
	if refuseUngranted(sender, caller, closeScope) {
		return false
	}
	if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE && !caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE) {
		sendPermissionDenied(sender, "removing a worktree needs the git:write permission")
		return false
	}
	return true
}

// worktreeLinkPolicy decides what a non-REMOVE close does with the tab's
// worktree_tabs row. The zero value is dropWorktreeLink, the historical
// behaviour -- but Go has no default arguments, so every call site states the
// policy explicitly and none can inherit it by omission.
type worktreeLinkPolicy int

const (
	// dropWorktreeLink unregisters the tab, which is right for a KEEP close of
	// a single tab: the user asked to keep the worktree, and a zero-link
	// worktree is deliberately excluded from orphan GC, so the directory
	// survives until they remove it themselves.
	dropWorktreeLink worktreeLinkPolicy = iota
	// keepWorktreeLinkForReconciler leaves a dead link for database cleanup.
	// Workspace deletion uses this policy. It grants no permission to delete Git artifacts.
	keepWorktreeLinkForReconciler
)

// closeWorktreeDisposition is what a close decided about a worktree the tab's
// startup created, in the one case the close itself cannot act on it: the
// startup goroutine is still running, so the worktree_tabs link the close
// looks for may not be written yet.
//
// It exists because the outcome of closing a tab must NOT depend on whether
// the close raced startup. Without it the startup goroutine treated every
// close as a failed startup and force-removed the worktree -- discarding a
// directory the user had just been shown a dialog about and explicitly asked
// to keep, along with any uncommitted work in it.
type closeWorktreeDisposition int

const (
	// keepWorktreeOnClose leaves the worktree alone: the close pinned KEEP,
	// either as the user's explicit "Close anyway" or as the offline
	// fallback. The link is never written, so the worktree ends at zero
	// links -- exactly what an online KEEP close of a fully-started tab
	// leaves behind, and deliberately excluded from orphan GC.
	keepWorktreeOnClose closeWorktreeDisposition = iota
	// removeWorktreeOnClose rolls the worktree back on the close's behalf.
	// The user confirmed REMOVE in the last-tab (or delete-branch) dialog,
	// which is the one path allowed to discard uncommitted work -- they were
	// shown the dirty/unpushed counts first. The close could not honour it
	// itself because the link did not exist yet.
	removeWorktreeOnClose
	// strandWorktreeOnClose writes a dead link after workspace deletion interrupts startup.
	// The reconciler later removes the link and preserves the worktree and branch.
	strandWorktreeOnClose
)

// closeWorktreeDispositionFor derives the disposition from the two things a
// close already states. Kept next to both enums so the mapping cannot drift
// from what dropWorktreeLink / keepWorktreeLinkForReconciler mean.
func closeWorktreeDispositionFor(action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) closeWorktreeDisposition {
	// Checked first: closeTabForConvergence pins the action to UNSPECIFIED, so
	// the policy is the only thing that distinguishes a deleted workspace from
	// a reconciler reap of a single tab.
	if linkPolicy == keepWorktreeLinkForReconciler {
		return strandWorktreeOnClose
	}
	if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		return removeWorktreeOnClose
	}
	return keepWorktreeOnClose
}

// closePayloadTabCommon drives the shared closeTabCommon flow for a
// payload-backed tab (FILE or IMAGE). It exists so their close path uses the
// same worktree-tab link drop and conditional `git worktree remove` machinery
// as an agent or terminal close — the only payload-specific work is dropping
// the worker_tab_payloads row (which doubles as the TabPayloadRevoked emit).
// stopProcess is a noop because such tabs own no process on the worker.
//
// tabType is the tab's OWN kind, not a constant: the worktree_tabs link row
// carries it, so closing an IMAGE tab as FILE would leave the link standing.
//
// Three entry points call it, and each states its own link policy: the CloseTab
// RPC (dropWorktreeLink), CloseTabForReconcile (dropWorktreeLink), and
// closeTabForDeletedWorkspace (keepWorktreeLinkForReconciler). The last two
// arrive through closeTabForConvergence.
//
// The reconciler used to hand-roll its own teardown here to avoid the
// worktree-removal branch. An UNSPECIFIED action never enters that branch
// anyway, so the shared flow is correct for it.
func (svc *Service) closePayloadTabCommon(userID, tabID string, tabType leapmuxv1.TabType, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) *leapmuxv1.CloseTabResponse {
	key := newOwnedTabKey(tabType, tabID, userID)
	return svc.closePayloadTabWithLifetimeLock(userID, tabID, tabType, action, linkPolicy, svc.lockBrowserTabForRetirement(key))
}

// closePayloadTabWithLifetimeLock releases the lock after retirement and
// its effects, before worktree cleanup. The RPC path takes the same lock
// before it reads the stored kind and checks browser close permissions.
func (svc *Service) closePayloadTabWithLifetimeLock(userID, tabID string, tabType leapmuxv1.TabType, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy, unlock func()) *leapmuxv1.CloseTabResponse {
	// Read BEFORE the teardown, because the reap below needs the row's
	// working_dir and the revoke deletes the row on the way out.
	//
	// A FILE or IMAGE tab is a reference to its directory exactly as an agent
	// or a terminal tab is -- the panel opens over one -- so closing the last
	// viewer in a directory must reap its shell. Without this the synchronous
	// path was blind to that case and only the reconciler's next pass reclaimed
	// the PTY, a full interval later.
	payloadWorkingDir := svc.payloadTabWorkingDir(userID, tabID)
	return svc.closeTabCommon(
		tabType,
		tabID,
		userID,
		action,
		linkPolicy,
		func() { svc.stopPayloadTabForClose(userID, tabID, tabType, payloadWorkingDir, linkPolicy) },
		func() (bool, error) {
			key := newOwnedTabKey(tabType, tabID, userID)
			defer unlock()
			retirement, err := svc.retireTabResource(bgCtx(), svc.Queries, key)
			if err == nil || tabType != leapmuxv1.TabType_TAB_TYPE_BROWSER {
				svc.applyTabCloseEffects(bgCtx(), key, retirement)
			}
			return retirement.RetiredLiveRow, err
		},
	)
}

// payloadTabWorkingDir reads the directory a payload-backed tab works in, or
// "" when it has no readable row.
//
// The owner goes through userid.New and the miss returns EARLY, because
// worker_tab_payloads is keyed (user_id, tab_id): a zero id unwraps to "",
// which MATCHES every blank-owner row instead of none.
//
// "" is the honest answer for every failure here. The quake reap treats it as
// "no directory to ask about", and the orphan reconciler re-asks on its next
// pass -- so a read that fails costs a delay rather than a wrong close.
func (svc *Service) payloadTabWorkingDir(userID, tabID string) string {
	owner, ok := userid.New(userID)
	if !ok {
		return ""
	}
	row, err := svc.Queries.GetWorkerTabPayload(bgCtx(),
		db.GetWorkerTabPayloadParams{UserID: owner.String(), TabID: tabID})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("failed to read the payload row for a tab close; skipping the quake reap",
				"tab_id", tabID, "error", err)
		}
		return ""
	}
	return row.WorkingDir
}

// closeTabCommon runs the shared tab-close flow for every tab type the CloseTab
// handler closes. The handler is
// registered as a tracked dispatcher method (dispatchTracked) so the
// dispatcher's bound Cleanup counter is incremented synchronously
// BEFORE the dispatched goroutine launches — the Cleanup wait in Shutdown
// can't slip past an in-flight close. closeTabCommon itself stays free of
// Cleanup.Add to avoid the inside-goroutine-Add race the
// dispatcher-level tracking was introduced to fix. The orphan
// reconciler routes through here too, by way of closeTabForConvergence; it
// always passes WORKTREE_ACTION_UNSPECIFIED, so it never takes the
// worktree-removal branch below.
//
// On WorktreeAction_REMOVE, the worktree is resolved BEFORE the
// tab→worktree association is dropped — otherwise we'd lose the link
// needed to decide whether the worktree can be deleted. If a partial
// failure occurs (DB soft-delete, worktree remove) the returned
// result populates failure_message / failure_detail / worktree_path /
// worktree_id so the UI can toast a warning. The returned
// *CloseTabResponse is never nil.
//
// userID is the authenticated caller. It scopes every worktree_tabs read and
// delete below, because a FILE tab's id is unique only within a user -- an
// owner-blind delete would detach a DIFFERENT user's still-open file tab from
// the same worktree. AGENT/TERMINAL callers may pass "" or the real user;
// worktreeTabUserID normalizes both to the "" those links were written with.
func (svc *Service) closeTabCommon(
	tabType leapmuxv1.TabType,
	tabID string,
	userID string,
	action leapmuxv1.WorktreeAction,
	linkPolicy worktreeLinkPolicy,
	stopProcess func(),
	closeDB func() (retiredLiveRow bool, err error),
) *leapmuxv1.CloseTabResponse {
	snapshot := svc.prepareTabClose(bgCtx(), tabType, tabID, userID, action, linkPolicy, stopProcess)
	defer releaseRemovalIdentityBestEffort(snapshot.RemovalIdentity)
	result := snapshot.Result

	retiredLiveRow, err := closeDB()
	if err != nil {
		slog.Error("failed to close tab in DB", "tab_type", tabType, "tab_id", tabID, "error", err)
		result.FailureMessage = dbCloseFailureMessage(tabType)
		result.FailureDetail = err.Error()
		// The tab didn't close, so no worktree work ran below. Own the
		// worktree-removal outcome here so the result is coherent: for a
		// REMOVE, the removal the user asked for failed (this also
		// overwrites the FAILED-but-"couldn't look up worktree" partial
		// state the lookup-error branch above may have left, which would
		// otherwise pair this close-failure message with a stale outcome);
		// for KEEP it stays UNSPECIFIED. No worktree path is attached —
		// the worktree itself was never touched, so there is nothing for
		// the user to clean up by hand.
		if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
			result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED
		}
		return result
	}

	continued, continuationErr := svc.continueTabClose(bgCtx(), snapshot, retiredLiveRow, &memoryWorktreeRemovalJournal{identity: snapshot.RemovalIdentity})
	if continuationErr != nil {
		slog.Warn("continue closed tab cleanup failed", "tab_id", tabID, "error", continuationErr)
	}
	return continued
}

func (svc *Service) prepareTabClose(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy, stopProcess func()) *tabCloseSnapshot {
	// Capture the actual directory before payload revocation removes it.
	var workingDir string
	var rootEligible bool
	var removalInfo *gitPathInfo
	if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		var err error
		workingDir, err = svc.getTabWorkingDir(ctx, tabType, tabID, userID)
		if err == nil {
			removalInfo, err = queryGitPathInfo(ctx, workingDir)
			rootEligible = err == nil && isGitTopLevel(workingDir, removalInfo) && removalInfo.IsWorktree
		}
	}
	stopProcess()

	result := &leapmuxv1.CloseTabResponse{}
	snapshot := &tabCloseSnapshot{
		TabType: tabType, TabID: tabID, UserID: userID, Action: action, LinkPolicy: linkPolicy,
		WorkingDir: workingDir, RootEligible: rootEligible, RemovalInfo: removalInfo, Result: result,
	}
	const selectionRefusalMessage = "The Worker kept the worktree because it could not verify the selected checkout"
	var selection *selectedWorktreeIdentity
	if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE &&
		(tabType == leapmuxv1.TabType_TAB_TYPE_AGENT || tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL) {
		owner, owned := userid.New(userID)
		err := errCreationOwnerMissing
		if owned {
			selection, err = svc.readTabWorktreeSelection(ctx, tabType, tabID, owner)
		}
		if err != nil {
			setWorktreeRemovalFailed(result, &db.Worktree{WorktreePath: workingDir}, err)
			snapshot.LookupFailed = true
			return snapshot
		}
		if selection != nil {
			err = errSelectedWorktreeUnproved
			if rootEligible {
				err = selection.verify(removalInfo, true)
			}
			if err != nil {
				setWorktreeRemovalRefused(result, &db.Worktree{WorktreePath: selection.Path}, selectionRefusalMessage, err.Error())
				snapshot.Action = leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP
				return snapshot
			}
		}
	}

	// When REMOVE is requested, look up the worktree BEFORE the
	// tab-worktree association is dropped, so we still see the link.
	// The final live-directory check protects every sibling tab before removal.
	var wtForRemoval *db.Worktree
	worktreeLookupFailed := false
	if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		wt, err := svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{
			TabType: tabType,
			TabID:   tabID,
			UserID:  worktreeTabUserID(tabType, userID),
		})
		switch {
		case err == nil:
			wtForRemoval = &wt
		case errors.Is(err, sql.ErrNoRows):
			if rootEligible {
				tracked, pathErr := svc.Queries.GetWorktreeByPath(ctx, removalInfo.TopLevel)
				if pathErr == nil {
					wtForRemoval = &tracked
				} else if !errors.Is(pathErr, sql.ErrNoRows) {
					setWorktreeRemovalFailed(result, &db.Worktree{WorktreePath: removalInfo.TopLevel}, pathErr)
					worktreeLookupFailed = true
				}
			}
		default:
			// A real DB error means we can't tell whether this close
			// should remove the worktree. Surface it as a partial failure
			// (rather than silently degrading to KEEP) so the caller can
			// warn the user that the worktree may need manual cleanup.
			slog.Warn("failed to look up worktree for tab close", "tab_type", tabType, "tab_id", tabID, "error", err)
			result.FailureMessage = "Failed to check worktree for removal"
			result.FailureDetail = err.Error()
			result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED
			worktreeLookupFailed = true
		}
	}

	snapshot.Worktree = wtForRemoval
	snapshot.LookupFailed = worktreeLookupFailed
	if wtForRemoval != nil && rootEligible && !worktreeLookupFailed {
		err := svc.withGitIndexLock(wtForRemoval.RepoGitDir, func() error {
			var captureErr error
			snapshot.RemovalIdentity, captureErr = svc.captureWorktreeRemovalIdentityLocked(ctx, *wtForRemoval, newOwnedTabKey(tabType, tabID, userID), selection)
			return captureErr
		})
		if errors.Is(err, errSelectedWorktreeChanged) || errors.Is(err, errSelectedWorktreeUnproved) {
			setWorktreeRemovalRefused(result, wtForRemoval, selectionRefusalMessage, err.Error())
			snapshot.Action = leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP
			snapshot.Worktree = nil
			return snapshot
		}
		if err != nil {
			setWorktreeRemovalFailed(result, wtForRemoval, err)
			snapshot.LookupFailed = true
		}
	}
	return snapshot
}

func (svc *Service) continueTabClose(ctx context.Context, snapshot *tabCloseSnapshot, retiredLiveRow bool, journal worktreeRemovalJournal) (*leapmuxv1.CloseTabResponse, error) {
	tabType, tabID, userID := snapshot.TabType, snapshot.TabID, snapshot.UserID
	action, linkPolicy := snapshot.Action, snapshot.LinkPolicy
	workingDir, rootEligible, removalInfo := snapshot.WorkingDir, snapshot.RootEligible, snapshot.RemovalInfo
	wtForRemoval, worktreeLookupFailed, result := snapshot.Worktree, snapshot.LookupFailed, snapshot.Result

	// When we resolved a worktree for REMOVE, guard the association
	// delete by worktree_id via removeTabFromWorktreeContext. Otherwise (KEEP,
	// or REMOVE that degraded to no-worktree) fall through to the cheap
	// single-query unregisterTab.
	if wtForRemoval == nil {
		if worktreeLookupFailed {
			// Preserve the link on lookup failure. The reconciler can clean the dead link later.
			return result, nil
		}
		if linkPolicy == keepWorktreeLinkForReconciler {
			// Same reasoning as the worktreeLookupFailed branch above: keep the
			// strand so the reconciler still sees a candidate.
			return result, nil
		}
		if err := svc.unregisterTabContext(ctx, tabType, tabID, userID); err != nil {
			return result, err
		}
		if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE && (!retiredLiveRow || (removalInfo != nil && removalInfo.IsWorktree)) {
			wt := &db.Worktree{}
			if removalInfo != nil {
				wt.WorktreePath = removalInfo.TopLevel
			}
			setWorktreeRemovalRefused(result, wt, "Worktree kept: deletion was not authorized", "The close did not authorize linked worktree deletion")
		}
		return result, nil
	}

	if !rootEligible {
		if err := svc.unregisterTabContext(ctx, tabType, tabID, userID); err != nil {
			return result, err
		}
		setWorktreeRemovalRefused(result, wtForRemoval, "Worktree kept: deletion was not authorized", "Only a tab at the linked worktree top level can authorize deletion")
		return result, nil
	}
	if err := svc.removeWorktreeIfLastReferenceRecorded(ctx, result, wtForRemoval, tabType, tabID, userID, retiredLiveRow, workingDir, journal); err != nil {
		return result, err
	}
	return result, nil

}

// removeWorktreeIfLastReference drops the closed tab's link and checks deletion eligibility again.
// The removal lock serializes concurrent closes and database-link cleanup for this worktree.
// Keep the lock through Git removal. Large worktrees can require a long removal operation.
// A failed lookup or reference check preserves the directory and reports the failure.
func (svc *Service) removeWorktreeIfLastReference(result *leapmuxv1.CloseTabResponse, wt *db.Worktree, tabType leapmuxv1.TabType, tabID, userID string, retiredLiveRow bool, workingDir string) {
	identity, err := svc.captureWorktreeRemovalIdentity(bgCtx(), *wt, newOwnedTabKey(tabType, tabID, userID))
	if err != nil {
		setWorktreeRemovalFailed(result, wt, err)
		return
	}
	defer releaseRemovalIdentityBestEffort(identity)
	if err := svc.removeWorktreeIfLastReferenceRecorded(bgCtx(), result, wt, tabType, tabID, userID, retiredLiveRow, workingDir, &memoryWorktreeRemovalJournal{identity: identity}); err != nil {
		slog.Warn("continue worktree removal failed", "worktree_id", wt.ID, "error", err)
	}
}

func (svc *Service) removeWorktreeIfLastReferenceRecorded(ctx context.Context, result *leapmuxv1.CloseTabResponse, wt *db.Worktree, tabType leapmuxv1.TabType, tabID, userID string, retiredLiveRow bool, workingDir string, journal worktreeRemovalJournal) error {
	mu := svc.worktreeRemovalLock(wt.ID)
	mu.Lock()
	defer mu.Unlock()
	defer svc.worktreeLifecycle.remove(wt.WorktreePath)()

	// wt was resolved by GetWorktreeForTab BEFORE we held the lock, so a
	// concurrent REMOVE close (a sibling tab) may have removed
	// this worktree in the meantime. Re-read the row under the lock and
	// bail if it is gone. This also defends a subtler hazard: the lock is
	// keyed by worktree id, and the unique partial index on worktree_path
	// (WHERE deleted_at IS NULL) means a directory cannot be re-adopted under
	// a NEW row until this row is soft-deleted -- so a soft-deleted/absent row
	// here is exactly the case where blindly running `git worktree remove
	// wt.WorktreePath` could rip out a freshly-adopted worktree that now owns
	// the same path under a different id (and a different lock). Bailing on a
	// gone row closes that window.
	switch latest, err := svc.Queries.GetWorktreeByID(ctx, wt.ID); {
	case errors.Is(err, sql.ErrNoRows):
		// Hard-deleted (HardDeleteWorktreesBefore) after a prior soft-delete:
		// already gone, same as the soft-deleted case below.
		if err := svc.unregisterTabContext(ctx, tabType, tabID, userID); err != nil {
			return err
		}
		result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED
		return nil
	case err != nil:
		// Can't confirm the row state, so we can't safely remove. Surface a
		// partial failure rather than risk a double `git worktree remove`.
		slog.Warn("failed to re-read worktree under removal lock", "worktree_id", wt.ID, "error", err)
		setWorktreeRemovalFailed(result, wt, err)
		return err
	case latest.DeletedAt.Valid:
		// A concurrent close already removed this record. Drop our
		// now-dead link so it isn't left as a strand, and report the final
		// state -- the worktree the user asked to delete is gone.
		if err := svc.unregisterTabContext(ctx, tabType, tabID, userID); err != nil {
			return err
		}
		result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED
		return nil
	}

	if err := svc.removeTabFromWorktreeContext(ctx, tabType, tabID, userID, wt.ID); err != nil {
		// We couldn't drop THIS tab's link, so the count below would still
		// see it and wrongly conclude the worktree is still referenced --
		// silently leaking it when this was the last tab. Surface a partial
		// failure instead, symmetric with the count and remove failures below.
		slog.Warn("failed to drop worktree tab link during close", "worktree_id", wt.ID, "tab_id", tabID, "error", err)
		setWorktreeRemovalFailed(result, wt, err)
		return err
	}
	if err := svc.Queries.DeleteDeadWorktreeTabs(ctx, wt.ID); err != nil {
		setWorktreeRemovalFailed(result, wt, err)
		return err
	}
	if !retiredLiveRow {
		setWorktreeRemovalRefused(result, wt, "Worktree kept: deletion was not authorized", "The tab was already closed")
		return nil
	}
	checkpoint := journal.Checkpoint()
	if checkpoint != nil {
		directoryRemoved := checkpoint.DirectoryRemoved
		if !directoryRemoved {
			if _, err := os.Stat(wt.WorktreePath); errors.Is(err, os.ErrNotExist) && !svc.gitStillListsWorktree(ctx, *wt) {
				directoryRemoved = true
			}
		}
		if directoryRemoved {
			// Physical removal is confirmed. Only nondestructive cleanup remains.
			if err := svc.removeWorktreeFromDiskRecorded(ctx, *wt, journal); err != nil {
				setWorktreeRemovalFailed(result, wt, err)
				var progressErr *closeProgressWriteError
				if errors.As(err, &progressErr) {
					return err
				}
				return nil
			}
			result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED
			return nil
		}
	}
	verdict := svc.checkWorktreeRemovalEligibility(ctx, workingDir, wt.WorktreePath, newOwnedTabKey(tabType, tabID, userID))
	if verdict.refusal != "" {
		setWorktreeRemovalRefused(result, wt, "Worktree kept: deletion was not authorized", verdict.refusal)
		return nil
	}
	if verdict.err != nil {
		setWorktreeRemovalFailed(result, wt, verdict.err)
		return verdict.err
	}
	if verdict.otherLiveTabs {
		result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED
		return nil
	}
	// Enforce the removal policy HERE, at the site that runs the removal, and
	// not only at the clients that offered the choice. The clients read the
	// same verdict to disable a button and to refuse a flag, but a client that
	// ignores the field still reaches this line, and a `git worktree lock`
	// taken after the dialog opened beats any answer they were given. This
	// check runs inside the per-worktree removal lock the caller already holds,
	// so it cannot be raced, and it reports the curated sentence rather than
	// git's raw stderr.
	//
	// A probe that cannot answer falls through to the removal. That matches the
	// fail-open rule worktreeRemovalBlockedReason states: a block the worker
	// cannot confirm would refuse a removal the user can have.
	if reason, err := svc.worktreeRemovalBlockedReason(ctx, wt.WorktreePath, verdict.info); err != nil {
		slog.Warn("worktree removal policy could not be read; attempting the removal",
			"worktree_id", wt.ID, "worktree_path", wt.WorktreePath, "error", err)
	} else if reason != "" {
		slog.Info("refusing a worktree removal git would reject",
			"worktree_id", wt.ID, "worktree_path", wt.WorktreePath, "reason", reason)
		setWorktreeRemovalRefused(result, wt, "Worktree kept: git refuses to remove it", reason)
		return nil
	}
	if svc.beforeWorktreeRemovalFn != nil {
		svc.beforeWorktreeRemovalFn()
	}
	if err := svc.removeWorktreeFromDiskRecorded(ctx, *wt, journal); err != nil {
		setWorktreeRemovalFailed(result, wt, err)
		var progressErr *closeProgressWriteError
		if errors.As(err, &progressErr) {
			return err
		}
		return nil
	}
	result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED
	return nil
}

// setWorktreeRemovalRefused reports a deliberate refusal through the existing failure format.
// The tab closes, but the directory and branch remain.
func setWorktreeRemovalRefused(result *leapmuxv1.CloseTabResponse, wt *db.Worktree, message, reason string) {
	result.FailureMessage = message
	result.FailureDetail = reason
	result.WorktreePath = wt.WorktreePath
	result.WorktreeId = wt.ID
	result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED
}

// setWorktreeRemovalFailed marks result as a failed worktree removal,
// stamping the path + id so the UI can point the user at the directory
// for manual cleanup. Shared by the link-drop, count, and `git worktree
// remove` failure paths, which all carry the same partial-failure shape.
func setWorktreeRemovalFailed(result *leapmuxv1.CloseTabResponse, wt *db.Worktree, err error) {
	result.FailureMessage = "Failed to remove worktree"
	result.FailureDetail = err.Error()
	result.WorktreePath = wt.WorktreePath
	result.WorktreeId = wt.ID
	result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED
}

// rowsAffected adapts an :execresult close to closeTabCommon's
// (retiredLiveRow, err) contract. CloseAgent / CloseTerminal carry
// `AND closed_at IS NULL`, so zero affected rows means the row was already
// closed -- the tab was not live and this close retired nothing.
func rowsAffected(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func dbCloseFailureMessage(tabType leapmuxv1.TabType) string {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		return "Failed to close agent"
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return "Failed to close terminal"
	case leapmuxv1.TabType_TAB_TYPE_FILE:
		return "Failed to close file"
	case leapmuxv1.TabType_TAB_TYPE_IMAGE:
		return "Failed to close image"
	case leapmuxv1.TabType_TAB_TYPE_BROWSER:
		return "Failed to close browser tab"
	default:
		return "Failed to close tab"
	}
}

// closeAgentTabCommon is the whole teardown for one agent tab: cancel any
// in-flight startup, stop the subprocess, clear its runtime state, run its
// registered cleanups, and close the DB row.
//
// Extracted so the ONLINE close (CloseTab), the batch close
// (handleCleanupWorkspace) and the OFFLINE convergence path
// (OrphanReconciler.reconcileAgents) cannot diverge. They had: the reconciler
// ran only the DB close plus StopAgent, omitting AgentStartup.cancelAndClear
// (so a startup racing the reap kept running and could rewrite the rows just
// closed), Output.ClearAgentRuntimeState, and agentCleanups.run -- which is the
// spawnControlIPC teardown, so the tab's unix-socket listener stayed open and its
// delegation token stayed UNREVOKED for the life of the worker process. This
// commit made that offline path the normal one, which is what turned a
// discrepancy into a leak.
// Returns the close result, whose descendant_agent_ids holds the agent's
// DESCENDANT subagent ids, at any depth and in no particular order (the query
// walks the tree breadth-first, so a parent comes BEFORE its own children). An
// agent id is also its tab id, so the caller retires those tabs alongside the
// one it closed -- see CloseTabResponse.descendant_agent_ids for why they cannot
// outlive it, and for the filter every caller must apply.
//
// For a ROOT the list is read AFTER the teardown, and that is the point. The
// provider keeps creating child rows while it drains: `EnsureChildAgent` fires
// from the stdout scan loop, and `StopAgent` returns only once that loop is
// done. A list captured at entry therefore misses a subagent spawned during the
// drain -- which would then never have its per-agent maps freed, never be
// reported to a client, and never be reaped, because the orphan reconciler
// walks roots only. One read after the teardown answers both consumers, and
// replaces the second recursive walk this function used to run.
//
// A child close reads its own list early: it runs no teardown at all. That
// close is UI-only, but the child's own subagents still go with it.
func (svc *Service) closeAgentTabCommon(userID, agentID string, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) *leapmuxv1.CloseTabResponse {
	// Assigned by rootClose below for a root, and by the child branch for a
	// child. Read in the return statement, which runs after closeTabCommon.
	var descendants []string

	// A virtual child agent (a subagent transcript): closing its tab is
	// UI-only. Run NO teardown, stamp NO closed_at, and return an empty
	// successful result. Transcript + registry survive (they live under the
	// root); reopening the tab re-hydrates from the still-open row.
	dbAgent, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		// Logged for the reason closeTerminalTabCommon logs its own read: a
		// failure here leaves dbAgent.WorkingDir empty, the quake reap treats
		// that as "no directory", and the shell survives its last tab until the
		// reconciler's next pass with nothing in the log to say why.
		slog.Error("failed to read the agent row for a tab close; skipping the quake reap",
			"agent_id", agentID, "error", err)
	}
	if err == nil && dbAgent.ParentAgentID.Valid {
		childDescendants, derr := svc.Queries.ListDescendantAgentIDs(bgCtx(), sql.NullString{String: agentID, Valid: true})
		if derr != nil {
			// Only the caller's tab cleanup is lost, and an orphaned subagent tab
			// is recoverable (the user closes it).
			slog.Warn("close agent: list descendants failed", "agent", agentID, "err", derr)
			childDescendants = nil
		}
		// The row stays open, but the tab and its subagent tabs close, and a
		// status belongs to the tab. This branch skips applyTabCloseEffects,
		// so it clears the statuses itself.
		svc.TabStatuses.forgetClosed(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID))
		for _, id := range childDescendants {
			svc.TabStatuses.forgetClosed(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, id, userID))
		}
		return &leapmuxv1.CloseTabResponse{DescendantAgentIds: childDescendants}
	}
	// A cold start can hold the lifecycle lock while its provider handshake
	// ignores cancellation. Close admission before the stop and database stamp,
	// without waiting for that lock. The start path stops a late process.
	releaseCloseAdmission := svc.AgentStartup.holdCloseAdmission(agentID)
	defer releaseCloseAdmission()
	effectiveAction := svc.startupCloseAction(action, newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID), dbAgent.WorkingDir, &svc.AgentStartup.startupCore)
	svc.AgentStartup.cancelAndClear(agentID, closeWorktreeDispositionFor(effectiveAction, linkPolicy))
	if svc.beforeAgentCloseTeardownFn != nil {
		svc.beforeAgentCloseTeardownFn(agentID)
	}

	rootTeardown := func() { svc.stopRootAgentTabForClose(bgCtx(), userID, agentID, dbAgent, action, linkPolicy) }
	rootClose := func() (bool, error) {
		if svc.beforeAgentRetirementFn != nil {
			svc.beforeAgentRetirementFn(agentID)
		}
		retirement, err := svc.retireAgentTree(bgCtx(), newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID))
		descendants = retirement.Descendants
		svc.applyTabCloseEffects(bgCtx(), newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID), retirement)
		return retirement.RetiredLiveRow, err
	}
	result := svc.closeTabCommon(
		leapmuxv1.TabType_TAB_TYPE_AGENT,
		agentID,
		userID,
		action,
		linkPolicy,
		rootTeardown,
		rootClose,
	)
	result.DescendantAgentIds = descendants
	return result
}

// closeTerminalTabCommon is the terminal mirror of closeAgentTabCommon. Note it
// uses RemoveTerminal, not StopTerminal: the latter signals the process but
// leaves the manager's terminals/meta/exitDone entries behind, which the
// reconciler used to do and which leaked one entry per reaped terminal.
func (svc *Service) closeTerminalTabCommon(userID, terminalID string, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) *leapmuxv1.CloseTabResponse {
	releaseCloseAdmission := svc.TerminalStartup.holdCloseAdmission(terminalID)
	defer releaseCloseAdmission()
	if svc.QuakeTerminals.Has(terminalID) {
		return svc.closeQuakeTerminal(terminalID)
	}
	// Read BEFORE the teardown, because the reap below needs the row's
	// working_dir and closeTabCommon stamps closed_at on the way out. A failed
	// read leaves workingDir empty, which the reap treats as "no directory",
	// and the orphan reconciler picks it up on its next pass.
	workingDir, termErr := svc.Queries.GetTerminalWorkingDir(bgCtx(), terminalID)
	if termErr != nil && !errors.Is(termErr, sql.ErrNoRows) {
		slog.Error("failed to read the terminal row for a tab close; skipping the quake reap",
			"terminal_id", terminalID, "error", termErr)
	}
	return svc.closeTabCommon(
		leapmuxv1.TabType_TAB_TYPE_TERMINAL,
		terminalID,
		userID,
		action,
		linkPolicy,
		func() {
			svc.stopTerminalTabForClose(userID, terminalID, workingDir, termErr == nil, action, linkPolicy)
		},
		func() (bool, error) {
			key := newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID, userID)
			retirement, err := svc.retireTabResource(bgCtx(), svc.Queries, key)
			// As the agent and payload closes do, so every tab type publishes
			// what its close changed through the one funnel.
			svc.applyTabCloseEffects(bgCtx(), key, retirement)
			return retirement.RetiredLiveRow, err
		},
	)
}

// closeQuakeTerminal tears down an in-memory quake terminal without touching
// SQLite or recursing into closeQuakeTerminalIfUnused.
func (svc *Service) closeQuakeTerminal(terminalID string) *leapmuxv1.CloseTabResponse {
	svc.TerminalStartup.cancelAndClear(terminalID, keepWorktreeOnClose)
	svc.Terminals.RemoveTerminal(terminalID)
	svc.clearTerminalBellCoalesce(terminalID)
	svc.terminalCleanups.closeTab(terminalID)
	svc.QuakeTerminals.Delete(terminalID)
	return &leapmuxv1.CloseTabResponse{}
}

// closeTabForConvergence is the single entry point for a close nobody is waiting
// on: the orphan reconciler's reap, and the teardown of a deleted workspace's
// tabs. It owns the per-type dispatch and pins the worktree action to UNSPECIFIED,
// so a convergence close cannot ask for a worktree removal -- the Hub's "this tab
// is gone" says nothing about whether the directory should go, and the
// worktree-removal branch is reserved for a user who was shown a dialog.
//
// Pinning it here is what makes the illegal pairing unrepresentable rather than
// merely absent: REMOVE + keep-link silently ignored the policy, and every caller
// used to restate both arguments by hand at five sites.
//
// linkPolicy is the one axis that genuinely varies, and the two callers below name
// which they are, so no third caller has to work it out.
func (svc *Service) closeTabForConvergence(
	tabType leapmuxv1.TabType,
	userID, tabID string,
	linkPolicy worktreeLinkPolicy,
) {
	const action = leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		// The descendant ids go unused: a convergence close has no client to
		// report them to, and the CRDT tab records are already gone -- that IS
		// what drove this close.
		svc.closeAgentTabCommon(userID, tabID, action, linkPolicy)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		svc.closeTerminalTabCommon(userID, tabID, action, linkPolicy)
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_BROWSER:
		// A payload-backed tab owns no process, so this reduces to dropping its
		// row. A BROWSER tab's session ends in applyTabCloseEffects.
		svc.closePayloadTabCommon(userID, tabID, tabType, action, linkPolicy)
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
		slog.Warn("convergence close: unsupported tab type", "tab_id", tabID, "tab_type", tabType)
	}
}

// CloseTabForReconcile is the orphan reconciler's entry point: the OFFLINE half of
// a user's own tab close.
//
// It drops the worktree link, which is how KEEP is expressed -- a zero-link
// worktree is excluded from ListOrphanCandidateWorktrees, so the directory
// survives until the user removes it themselves, exactly as an online KEEP close
// leaves it. An offline close pins KEEP, so honouring it here is what stops the
// offline path from destroying a clean worktree the identical online close kept.
//
// userID is empty for AGENT and TERMINAL, whose links are written owner-blind; a
// payload-backed tab's id (FILE, IMAGE or BROWSER) is unique only within a user, so its
// owner is required.
func (svc *Service) CloseTabForReconcile(tabType leapmuxv1.TabType, userID, tabID string) {
	svc.closeTabForConvergence(tabType, userID, tabID, dropWorktreeLink)
}

// closeTabForDeletedWorkspace preserves Git artifacts and leaves links for database cleanup.
func (svc *Service) closeTabForDeletedWorkspace(tabType leapmuxv1.TabType, userID, tabID string) {
	svc.closeTabForConvergence(tabType, userID, tabID, keepWorktreeLinkForReconciler)
}

func (svc *Service) stopPayloadTabForClose(userID, tabID string, tabType leapmuxv1.TabType, payloadWorkingDir string, linkPolicy worktreeLinkPolicy) {
	// An empty directory means "no row, or no owner to read it with",
	// which closeQuakeTerminalIfUnused treats as nothing to reap. The
	// orphan reconciler picks that case up on its next pass.
	svc.closeQuakeTerminalIfUnused(userID, payloadWorkingDir, tabType, tabID, linkPolicy)
}

func (svc *Service) stopRootAgentTabForClose(ctx context.Context, userID, agentID string, dbAgent db.Agent, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) {
	// The QUAKE terminal of this agent's directory goes with it, but only
	// once this agent was the LAST tab working there -- the shell belongs
	// to the directory, not to any one tab, so another agent or terminal
	// tab in the same directory keeps it. Here rather than in the
	// CloseTab handler because rootTeardown is the one funnel every close
	// passes through -- the online RPC, closeTabForConvergence (the orphan
	// reap and the deleted-workspace sweep), and the workspace cleanup. In
	// the handler the offline paths would be a weaker subset, which is the
	// defect this function's doc says it exists to prevent, and the reaped
	// agent would leave a shell running until the worker process exited.
	//
	// dbAgent is the row read above, so this costs no second query. A read
	// that failed leaves WorkingDir empty, which
	// closeQuakeTerminalIfUnused treats as "no directory to reap" and the
	// orphan reconciler picks up on its next pass.
	svc.closeQuakeTerminalIfUnused(userID, dbAgent.WorkingDir, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, linkPolicy)
	// Close the root AND every virtual descendant in one tree. Closing only
	// the root row would orphan child rows (they have no worktree_tabs link
	// and are invisible to the reconciler). Free each child's span
	// tracker/caches alongside the row teardown.
	svc.Agents.StopAgent(agentID)
	svc.Output.ClearAgentRuntimeState(agentID)
	svc.agentCleanups.closeTab(agentID)
	// Prune all child sinks and per-child state in one pass. Calling
	// CleanupAgent per child would scan rootSinks for each (O(children x
	// roots) on a root close); the root is known here, so clear its whole
	// childSinks map once and delete the cheap per-agent maps per child.
	svc.Output.ForgetChildSinks(agentID)
	// The per-child maps are freed in rootClose, which is where the child
	// list is read -- see this function's doc. ForgetChildSinks stays here
	// because it is keyed by the ROOT and needs no list at all.
	//
	// A close with no running process still gives the registry rows a final status
	// as 'stopped' (a deliberate user action).
	svc.Output.MarkAgentBackgroundTasksExited(agentID, true)
}

func (svc *Service) stopTerminalTabForClose(userID, terminalID, workingDir string, known bool, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) {
	if known {
		svc.closeQuakeTerminalIfUnused(userID, workingDir, leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID, linkPolicy)
	}
	effectiveAction := svc.startupCloseAction(action, newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID, userID), workingDir, &svc.TerminalStartup.startupCore)
	svc.TerminalStartup.cancelAndClear(terminalID, closeWorktreeDispositionFor(effectiveAction, linkPolicy))
	svc.Terminals.RemoveTerminal(terminalID)
	svc.clearTerminalBellCoalesce(terminalID)
	svc.terminalCleanups.closeTab(terminalID)
}
