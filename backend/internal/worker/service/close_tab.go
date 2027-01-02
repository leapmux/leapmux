package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// registerCloseTabHandler registers CloseTab, the one close RPC for every tab
// type.
//
// CloseTab acknowledges the request once the Worker accepted the close, and the
// close runs in the background on the Worker's own context, so a caller that
// disconnects does not end it. The private event TabCloseFinished reports the
// outcome. The method is TRACKED, and each background close counts itself
// with beginCleanup, so Shutdown drains both before it tears down the
// database pool.
func registerCloseTabHandler(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, dispatchTracked, svc.handleCloseTab)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerTabServiceOpenNativeAgentTabProcedure, dispatchTracked, svc.handleOpenNativeAgentTab)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure, dispatchPlain, svc.handleGetAgentLaunchStatus)
}

// closeIDPattern is the form of a client-chosen close_id.
var closeIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// handleCloseTab starts the close of one tab of any type.
//
// The method itself requires only worker:read, because the scope a close needs
// depends on the tab type, which the method cannot state. Each case below
// applies, in this order: the scopes (requireCloseScopes), the existence guard,
// and (for AGENT, TERMINAL, BROWSER, and COMPUTER) the archived-workspace refusal. Every
// check that refuses the request runs before the reply. A quick close (a quake
// terminal, a child agent, an artifact viewer) finishes before the reply; every
// other close runs in the background (runTabClose). Each accepted close reports
// its outcome under the request's close_id.
func (svc *Service) handleCloseTab(ctx context.Context, caller channel.Caller, r *leapmuxv1.CloseTabRequest, sender channel.ResponseWriter) {
	tabID := r.GetTab().GetTabId()
	if tabID == "" {
		sendInvalidArgument(sender, "tab.tab_id is required")
		return
	}
	if closeID := r.GetCloseId(); closeID != "" && !closeIDPattern.MatchString(closeID) {
		sendInvalidArgument(sender, "close_id must have 1 to 64 letters, digits, '_' or '-'")
		return
	}
	choice, err := worktreeCloseChoiceOf(r)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	tabType := r.GetTab().GetTabType()
	closeScope := authscope.TabCloseScope(tabType)
	if closeScope == leapmuxv1.Scope_SCOPE_NEVER {
		sendInvalidArgument(sender, "tab.tab_type must be AGENT, TERMINAL, FILE, IMAGE, ARTIFACT, ARTIFACT_GROUP, ARTIFACTS, BROWSER, USAGE, SIDE_CHATS, MEMORY, AUTOMATION, PREVIOUS_ATTEMPT, OVERVIEW, SEARCH or COMPUTER")
		return
	}
	// BROWSER and COMPUTER closes remove directories named by the tab id, and the id
	// comes from the client, so an id outside the tab-id alphabet (such as
	// "../..") is refused before any other step.
	if (tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER || tabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER) && !tabcreation.ValidTabID(tabID) {
		sendInvalidArgument(sender, "tab.tab_id is not a valid tab id")
		return
	}
	action := r.GetWorktreeAction()
	if !requireCloseScopes(sender, caller, tabType, closeScope, action) {
		return
	}
	userID := caller.UserID.String()
	unlockCreation := sync.OnceFunc(svc.creations.lock(creationKey{owner: userID, tabID: tabID}))
	if svc.cancelPendingCreation(caller, r, sender, unlockCreation) {
		svc.automations.dismissAlertOfClosedTab(ctx, caller, r.GetTab())
		return
	}
	defer unlockCreation()
	switch {
	case tabType == leapmuxv1.TabType_TAB_TYPE_AGENT:
		unlockCreation()
		agent, err := svc.Queries.GetAgentLifecycleMeta(ctx, tabID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			sendInternalError(sender, err.Error())
			return
		}
		if err == nil && refuseArchivedWrite(sender, closeScope, agent.WorkspaceArchived, "agent") {
			return
		}
		if err == nil && agent.ParentAgentID.Valid {
			svc.reportAndAcknowledge(sender, caller.UserID, r, svc.closeAgentTabCommon(caller.UserID.String(), tabID, choice, nil))
			return
		}
	case tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		unlockCreation()
		if svc.QuakeTerminals.Has(tabID) {
			svc.reportAndAcknowledge(sender, caller.UserID, r, svc.closeQuakeTerminal(tabID))
			return
		}
		terminal, err := svc.Queries.GetTerminal(ctx, tabID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			sendInternalError(sender, err.Error())
			return
		}
		if err == nil && refuseArchivedWrite(sender, closeScope, terminal.WorkspaceArchived, "terminal") {
			return
		}
	case isPayloadTabType(tabType):
		var unlockTab func()
		if tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER || tabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
			unlockTab = svc.lockTabForRetirement(newOwnedTabKey(tabType, tabID, userID))
		}
		// worker_tab_payloads is keyed (user_id, tab_id), so a zero id unwraps
		// to "" and would MATCH every blank-owner row instead of none.
		ownerID, ownerOK := userid.OwnerFilter(caller.UserID)
		if !ownerOK {
			if unlockTab != nil {
				unlockTab()
			}
			sendInvalidArgument(sender, "caller identity is required")
			return
		}
		row, rowErr := svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: ownerID, TabID: tabID})
		if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
			if unlockTab != nil {
				unlockTab()
			}
			sendInternalError(sender, rowErr.Error())
			return
		}
		found := rowErr == nil
		storedType := leapmuxv1.TabType(row.TabType)
		effectiveType := tabType
		if found {
			effectiveType = storedType
		}
		if tabcreation.IsArtifactViewerTabType(effectiveType) || tabcreation.IsArtifactViewerTabType(tabType) {
			if unlockTab != nil {
				unlockTab()
			}
			if effectiveType != tabType || !canWriteArtifactViewer(caller) {
				sendPermissionDenied(sender, "artifact viewer close requires its exact tab kind and direct owner access")
				return
			}
			if action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED && action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP {
				sendInvalidArgument(sender, "artifact viewer close does not remove a worktree")
				return
			}
			if err := svc.revokeArtifactViewerLocked(bgCtx(), caller.UserID, tabType, tabID); err != nil {
				sendInternalError(sender, "artifact viewer close failed")
				return
			}
			svc.reportAndAcknowledge(sender, caller.UserID, r, &leapmuxv1.TabCloseOutcome{})
			return
		}
		if tabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER && effectiveType == tabType && found {
			if refuseArchivedWrite(sender, closeScope, row.WorkspaceArchived, "computer tab") {
				unlockTab()
				return
			}
			if err := svc.checkComputerUser(caller, tabID); err != nil {
				unlockTab()
				unlockTab = nil
				unlockCreation()
				// The user can begin after the check of the client, and before the Hub removed the
				// tab. The session must then end, because it has no tab.
				if !svc.isRetiredByHub(ctx, r.GetTab()) {
					sendComputerError(sender, err)
					return
				}
			}
		}
		if effectiveType == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			var closeErr error
			if unlockTab != nil {
				if found {
					closeErr = svc.checkBrowserCloseRow(caller, row)
				}
				unlockTab()
			} else {
				u := svc.lockTabForRetirement(newOwnedTabKey(effectiveType, tabID, userID))
				closeErr = svc.checkBrowserClose(ctx, caller, tabID)
				u()
			}
			if closeErr != nil {
				sendBrowserError(sender, closeErr)
				return
			}
		} else if unlockTab != nil {
			unlockTab()
		}
		unlockCreation()
		if found && storedType != tabType {
			sendFailedPrecondition(sender, "the tab type does not match its stored payload")
			return
		}
		if !tabcreation.TabTypeParticipatesInGit(tabType) && action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED && action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP {
			sendInvalidArgument(sender, contracts.TabTypeWireToken[tabType]+" tab close does not remove a worktree")
			return
		}
	case tabType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
		// The scope check rejects an unspecified tab type.
	}
	unlockCreation()
	if !svc.beginCleanup() {
		svc.reportAndAcknowledge(sender, caller.UserID, r, teardownResult(teardownPending, "the Worker is shutting down"))
		return
	}
	svc.automations.dismissAlertOfClosedTab(ctx, caller, r.GetTab())
	go svc.runTabClose(caller, r.GetTab(), choice, r.GetCloseId())
	sendProtoResponse(sender, &leapmuxv1.CloseTabResponse{})
}

// reportAndAcknowledge reports the outcome of a close that ended before the
// reply, and then acknowledges the request. The report comes first, so a
// client that reads the reply finds the outcome already kept.
func (svc *Service) reportAndAcknowledge(sender channel.ResponseWriter, owner userid.UserID, r *leapmuxv1.CloseTabRequest, outcome *leapmuxv1.TabCloseOutcome) {
	svc.closeOutcomes.report(owner, r.GetTab(), r.GetCloseId(), outcome)
	sendProtoResponse(sender, &leapmuxv1.CloseTabResponse{})
}

// runTabClose runs one close that CloseTab accepted, on the Worker's own
// context, and reports its outcome. The handler counted it with beginCleanup,
// so Shutdown waits for it. The close keeps today's limits: an attempt for its
// identity read, proof and reservation, contracts.TabCloseBudget for the stop
// and the process join, and an attempt for its last two steps.
//
// The handler checked the caller's right to close a Browser tab before the
// reply. The retirement checks it again under the tab's lock, and a refusal
// there means the tab changed after the reply, such as the user taking
// control. That refusal can no longer answer the request, so it becomes a
// FAILED outcome, and the tab stays open on the Worker. A Computer tab has no
// second check: once the Hub removed the tab, its session always ends.
func (svc *Service) runTabClose(caller channel.Caller, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice, closeID string) {
	var outcome *leapmuxv1.TabCloseOutcome
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("background tab close panicked", "tab_id", tab.GetTabId(), "panic", recovered, "stack", string(debug.Stack()))
			outcome = teardownResult(teardownFailed, "The Worker could not finish closing the tab")
		}
		svc.closeOutcomes.report(caller.UserID, tab, closeID, outcome)
		svc.Cleanup.Done()
	}()
	finishAnswer := svc.automations.beginWorktreeAnswer(bgCtx(), caller, tab, choice)
	confirmed := false
	defer func() { finishAnswer(confirmed) }()
	result, closeErr := svc.closeRetiredTabForCaller(bgCtx(), caller, tab, choice)
	if closeErr != nil {
		result = &leapmuxv1.TabCloseOutcome{
			TeardownState:  teardownFailed,
			FailureMessage: dbCloseFailureMessage(tab.GetTabType()),
			FailureDetail:  closeErr.Error(),
		}
	}
	confirmed = result.GetTeardownState() == teardownConfirmed
	outcome = result
}

// requireCloseScopes answers PermissionDenied unless the caller's grant holds
// closeScope, the scope that closes a tab of the requested type, and reports
// whether the caller passed.
//
// For Git-participating tab types, WORKTREE_ACTION_REMOVE also needs git:write:
// the removal runs `git worktree remove` (with `--force` when
// `force_worktree_removal` is set) and `git branch -D`, a
// destructive write that scope.proto places under git:write ("manage a
// worktree"). No closeScope carries git:write, so without this check a grant
// that may only close agent tabs, or only read files, could delete a worktree
// and its branch. The escalation happens here, at the action, so that a KEEP
// close keeps needing only closeScope. Tabs that do not participate in Git
// (such as IMAGE and ARTIFACT) skip git:write escalation so their payload
// lookup and InvalidArgument refusal run in order.
func requireCloseScopes(sender channel.ResponseWriter, caller channel.Caller, tabType leapmuxv1.TabType, closeScope leapmuxv1.Scope, action leapmuxv1.WorktreeAction) bool {
	// The refusal uses the words of the registrar's method-level check.
	if refuseUngranted(sender, caller, closeScope) {
		return false
	}
	if tabcreation.IsArtifactViewerTabType(tabType) && !canWriteArtifactViewer(caller) {
		sendPermissionDenied(sender, "artifact viewer close requires its exact tab kind and direct owner access")
		return false
	}
	if tabcreation.TabTypeParticipatesInGit(tabType) && action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE && !caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE) {
		sendPermissionDenied(sender, "removing a worktree needs the git:write permission")
		return false
	}
	return true
}

// callerMaySeeCloseOutcome applies the rule that admits a close to the outcome
// of the close: a caller sees the outcome of each close that it may request,
// and no other. It needs the close scope of the tab type, the direct owner
// access of an artifact viewer close, and git:write when the outcome reports a
// worktree removal, because only a REMOVE close sets worktree_removal and
// requireCloseScopes escalates REMOVE to git:write.
//
// callerReadsTabType is the wrong rule here: it requires agent:read for an
// IMAGE tab, while the close of an IMAGE tab requires file:read.
func callerMaySeeCloseOutcome(caller channel.Caller, finished *leapmuxv1.TabCloseFinished) bool {
	tabType := finished.GetTab().GetTabType()
	closeScope := authscope.TabCloseScope(tabType)
	if closeScope == leapmuxv1.Scope_SCOPE_UNSPECIFIED || closeScope == leapmuxv1.Scope_SCOPE_NEVER || !caller.Allows(closeScope) {
		return false
	}
	if tabcreation.IsArtifactViewerTabType(tabType) && !canWriteArtifactViewer(caller) {
		return false
	}
	if finished.GetOutcome().GetWorktreeRemoval() != leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_UNSPECIFIED &&
		!caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE) {
		return false
	}
	return true
}

// worktreeCloseChoice is what a close asks for the worktree of its tab: the
// action, and for REMOVE the commit that the user reviewed and whether forced
// removal was authorized.
type worktreeCloseChoice struct {
	Action leapmuxv1.WorktreeAction
	// ExpectedHeadCommit is the reviewed HEAD of a REMOVE close, or nil when
	// the close carries no pin. "" pins an unborn HEAD.
	ExpectedHeadCommit *string
	// ForceWorktreeRemoval authorizes `git worktree remove --force` for a
	// REMOVE close with forceable conditions.
	ForceWorktreeRemoval bool
	// ReviewedForceReasons pins the force-removal reasons that the user
	// reviewed when authorizing ForceWorktreeRemoval.
	ReviewedForceReasons []string
}

// keepWorktreeChoice keeps the worktree. A close that no user confirmed uses
// it: a workspace cleanup, the reconciler, and the recovery of a teardown. It
// is no answer of the user, because only runTabClose takes one from a request.
var keepWorktreeChoice = worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP}

// headCommitPattern is the form of a full commit ID: SHA-1 or SHA-256, in
// lowercase hexadecimal, as `git rev-parse` prints it.
var headCommitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// worktreeCloseChoiceOf reads the worktree choice of r. It refuses a pin or
// force flag on a close that is not REMOVE, and a pin that is neither "" nor a
// full commit ID.
func worktreeCloseChoiceOf(r *leapmuxv1.CloseTabRequest) (worktreeCloseChoice, error) {
	choice := worktreeCloseChoice{Action: r.GetWorktreeAction()}
	if r.GetForceWorktreeRemoval() {
		if choice.Action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
			return worktreeCloseChoice{}, errors.New("force_worktree_removal needs worktree_action REMOVE")
		}
		choice.ForceWorktreeRemoval = true
		choice.ReviewedForceReasons = slices.Clone(r.GetReviewedForceReasons())
	} else if len(r.GetReviewedForceReasons()) > 0 {
		return worktreeCloseChoice{}, errors.New("reviewed_force_reasons needs force_worktree_removal")
	}
	if r.ExpectedHeadCommit == nil {
		return choice, nil
	}
	if choice.Action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		return worktreeCloseChoice{}, errors.New("expected_head_commit needs worktree_action REMOVE")
	}
	pin := r.GetExpectedHeadCommit()
	if pin != "" && !headCommitPattern.MatchString(pin) {
		return worktreeCloseChoice{}, errors.New("expected_head_commit must be empty or a full commit ID of 40 or 64 lowercase hexadecimal characters")
	}
	choice.ExpectedHeadCommit = &pin
	return choice, nil
}

// closeWorktreeDisposition is what a close decided about a worktree the tab's
// startup created, in the one case the close itself cannot act on it: the
// startup goroutine is still running, so the worktree_tabs link the close
// looks for may not be written yet.
//
// It exists because the outcome of closing a tab must NOT depend on whether
// the close raced startup. Without it the startup goroutine treated every
// close as a failed startup and rolled back the created worktree -- removing a
// directory the user had just been shown a dialog about and explicitly asked
// to keep.
type closeWorktreeDisposition int

const (
	// keepWorktreeOnClose leaves the worktree alone: the close pinned KEEP,
	// either as the user's explicit "Close anyway" or as the offline
	// fallback. The link is never written, so the worktree ends at zero
	// links -- exactly what an online KEEP close of a fully-started tab
	// leaves behind, and deliberately excluded from orphan GC.
	keepWorktreeOnClose closeWorktreeDisposition = iota
	// removeWorktreeOnClose rolls back a clean worktree on the close's behalf.
	// The user confirmed non-forced REMOVE while startup still owned the
	// worktree link.
	removeWorktreeOnClose
	// forceRemoveWorktreeOnClose rolls back a worktree with forceable warnings
	// on the close's behalf after the user explicitly authorized force removal.
	forceRemoveWorktreeOnClose
)

// closeWorktreeDispositionFor derives the disposition from the worktree choice
// of the close that interrupted the startup. Kept next to the enum so the
// mapping cannot drift from what each disposition means.
func closeWorktreeDispositionFor(choice worktreeCloseChoice) closeWorktreeDisposition {
	if choice.Action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		if choice.ForceWorktreeRemoval {
			return forceRemoveWorktreeOnClose
		}
		return removeWorktreeOnClose
	}
	return keepWorktreeOnClose
}

// closePayloadTabCommon closes a File or Image tab through the shared
// teardown. It retires the owner-scoped payload and its typed worktree link,
// and reaps the directory's quake terminal when no other tab uses that
// directory. The only payload-specific work is dropping the
// worker_tab_payloads row, which doubles as the TabPayloadRevoked emit. Such
// a tab owns no process, so its stop step runs only that reap.
//
// tabType is the tab's OWN kind, not a constant: the worktree_tabs link row
// carries it, so closing an IMAGE tab as FILE would leave the link standing.
func (svc *Service) closePayloadTabCommon(userID, tabID string, tabType leapmuxv1.TabType, choice worktreeCloseChoice) *leapmuxv1.TabCloseOutcome {
	key := newOwnedTabKey(tabType, tabID, userID)
	unlock := svc.lockTabForRetirement(key)
	workingDir := svc.payloadTabWorkingDir(userID, tabID)
	return svc.closePayloadTabWithLifetimeLock(userID, tabID, tabType, choice, workingDir, computer.Actor{}, unlock)
}

// closePayloadTabWithLifetimeLock releases the lock after retirement and
// its effects, before worktree cleanup. payloadWorkingDir is read under the
// lifetime lock before row deletion so the quake reap knows its directory
// without repeating GetWorkerTabPayload. closedBy goes to the audit log of a
// COMPUTER tab.
func (svc *Service) closePayloadTabWithLifetimeLock(userID, tabID string, tabType leapmuxv1.TabType, choice worktreeCloseChoice, payloadWorkingDir string, closedBy computer.Actor, unlock func()) *leapmuxv1.TabCloseOutcome {
	return svc.closeTabCommon(
		tabType,
		tabID,
		userID,
		choice,
		func() { svc.stopPayloadTabForClose(userID, tabID, tabType, payloadWorkingDir) },
		func() (bool, error) {
			key := newOwnedTabKey(tabType, tabID, userID)
			defer unlock()
			retirement, err := svc.retireTabResource(bgCtx(), svc.Queries, key)
			retirement.closedBy = closedBy
			if err == nil || tabType != leapmuxv1.TabType_TAB_TYPE_BROWSER {
				err = errors.Join(err, svc.applyTabCloseEffects(bgCtx(), key, retirement))
			}
			return retirement.RetiredLiveRow, err
		},
		nil,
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
// handler closes. The handler runs an ordinary close in the background
// (runTabClose), and counts it with beginCleanup BEFORE the goroutine starts,
// so the Cleanup wait in Shutdown can't slip past an in-flight close.
// closeTabCommon itself stays free of Cleanup.Add to avoid the
// inside-goroutine-Add race that counting in the caller prevents. Workspace
// cleanup and proof-aware reconciliation route through here too; both pass
// WORKTREE_ACTION_KEEP, so they never take the worktree-removal branch
// below.
//
// On WorktreeAction_REMOVE, the worktree is resolved BEFORE the
// tab→worktree association is dropped — otherwise we'd lose the link
// needed to decide whether the worktree can be deleted. If a partial
// failure occurs (DB soft-delete, worktree remove) the returned
// result populates failure_message / failure_detail / worktree_path /
// worktree_id so the UI can toast a warning. The returned
// *TabCloseOutcome is never nil.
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
	choice worktreeCloseChoice,
	stopProcess func(),
	closeDB func() (retiredLiveRow bool, err error),
	waitForProcess func() error,
) *leapmuxv1.TabCloseOutcome {
	snapshot := svc.prepareTabClose(bgCtx(), tabType, tabID, userID, choice.Action, stopProcess)
	defer releaseRemovalIdentityBestEffort(snapshot.RemovalIdentity)
	result := snapshot.Result

	retiredLiveRow, err := closeDB()
	if err == nil && svc.afterTabRowRetiredFn != nil {
		svc.afterTabRowRetiredFn(tabID)
	}
	if err != nil {
		slog.Error("failed to close tab in DB", "tab_type", tabType, "tab_id", tabID, "error", err)
		result.FailureMessage = dbCloseFailureMessage(tabType)
		result.FailureDetail = err.Error()
		result.TeardownState = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_FAILED
		// The tab didn't close, so no worktree work ran below. Own the
		// worktree-removal outcome here so the result is coherent: for a
		// REMOVE, the removal the user asked for failed (this also
		// overwrites the FAILED-but-"couldn't look up worktree" partial
		// state the lookup-error branch above may have left, which would
		// otherwise pair this close-failure message with a stale outcome);
		// for KEEP it stays UNSPECIFIED. No worktree path is attached —
		// the worktree itself was never touched, so there is nothing for
		// the user to clean up by hand.
		if choice.Action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
			result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED
		}
		return result
	}

	if waitForProcess != nil {
		if err := waitForProcess(); err != nil {
			result.TeardownState = teardownPending
			result.FailureMessage = "The Worker is still stopping the tab"
			result.FailureDetail = err.Error()
			return result
		}
	}
	journal := &memoryWorktreeRemovalJournal{
		identity:             snapshot.RemovalIdentity,
		expectedHeadCommit:   choice.ExpectedHeadCommit,
		forceRemoval:         choice.ForceWorktreeRemoval,
		reviewedForceReasons: choice.ReviewedForceReasons,
	}
	continued, continuationErr := svc.continueTabClose(bgCtx(), snapshot, retiredLiveRow, journal)
	if continuationErr != nil {
		slog.Warn("continue closed tab cleanup failed", "tab_id", tabID, "error", continuationErr)
		if continued.GetFailureMessage() == "" {
			continued.FailureMessage = "The Worker could not finish tab cleanup"
			continued.FailureDetail = continuationErr.Error()
		}
		continued.TeardownState = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_FAILED
	} else {
		continued.TeardownState = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED
	}
	return continued
}

func (svc *Service) prepareTabClose(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string, action leapmuxv1.WorktreeAction, stopProcess func()) *tabCloseSnapshot {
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

	result := &leapmuxv1.TabCloseOutcome{}
	snapshot := &tabCloseSnapshot{
		TabType: tabType, TabID: tabID, UserID: userID, AdmittedAction: action, Action: action,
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

// continueTabClose finishes a close after its row is retired.
//
// When we resolved a worktree for REMOVE, guard the association
// delete by worktree_id via removeTabFromWorktreeContext. Otherwise (KEEP,
// or REMOVE that degraded to no-worktree) fall through to the cheap
// single-query unregisterTab.
//
// Unregistering the tab is how a KEEP close is expressed: the user asked to
// keep the worktree, and a zero-link worktree is excluded from orphan GC, so
// the directory and its branch survive until the user removes them.
func (svc *Service) continueTabClose(ctx context.Context, snapshot *tabCloseSnapshot, retiredLiveRow bool, journal worktreeRemovalJournal) (*leapmuxv1.TabCloseOutcome, error) {
	tabType, tabID, userID := snapshot.TabType, snapshot.TabID, snapshot.UserID
	action := snapshot.Action
	workingDir, rootEligible, removalInfo := snapshot.WorkingDir, snapshot.RootEligible, snapshot.RemovalInfo
	wtForRemoval, worktreeLookupFailed, result := snapshot.Worktree, snapshot.LookupFailed, snapshot.Result

	if worktreeLookupFailed {
		// The lookup failure only prevents Git removal. Unlink the exact
		// retired tab so a failed Git lookup cannot leave teardown incomplete.
		return result, svc.unregisterTabContext(ctx, tabType, tabID, userID)
	}
	if wtForRemoval == nil {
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

// The failure messages of a removal that needs a new or a first confirmation.
const (
	worktreeNeedsForce         = "Worktree kept: force delete is required"
	worktreeChangedAfterReview = "Worktree kept: it changed after the review"
)

func (svc *Service) removeWorktreeIfLastReferenceRecorded(ctx context.Context, result *leapmuxv1.TabCloseOutcome, wt *db.Worktree, tabType leapmuxv1.TabType, tabID, userID string, retiredLiveRow bool, workingDir string, journal worktreeRemovalJournal) error {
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
	case errors.Is(err, sql.ErrNoRows) || err == nil && latest.DeletedAt.Valid:
		if err := svc.unregisterTabContext(ctx, tabType, tabID, userID); err != nil {
			return err
		}
		result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED
		if checkpoint := journal.Checkpoint(); checkpoint != nil && checkpoint.DirectoryRemoved && checkpoint.matches(*wt) {
			defer svc.lockGitIndex(wt.RepoGitDir)()
			setWorktreeRemoved(result, observeRemovedWorktreeBranch(ctx, nil, *checkpoint, branchKeptResumed), checkpoint)
		}
		return nil
	case err != nil:
		// Can't confirm the row state, so we can't safely remove. Surface a
		// partial failure rather than risk a double `git worktree remove`.
		slog.Warn("failed to re-read worktree under removal lock", "worktree_id", wt.ID, "error", err)
		setWorktreeRemovalFailed(result, wt, err)
		return err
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
			branchCleanup, err := svc.removeWorktreeFromDiskRecorded(ctx, *wt, journal, newOwnedTabKey(tabType, tabID, userID))
			if err != nil {
				setWorktreeRemovalFailed(result, wt, err)
				if _, ok := errors.AsType[*closeProgressWriteError](err); ok {
					return err
				}
				return nil
			}
			setWorktreeRemoved(result, branchCleanup, journal.Checkpoint())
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
	// Check the reviewed HEAD pin before the dirty/force policy so a moved or
	// orphaned HEAD reports the review-drift refusal instead of a force prompt.
	if expected, pinned := journal.ExpectedHeadCommit(); pinned {
		if err := reviewedHeadChange(expected, verdict.info); err != nil {
			setWorktreeRemovalRefused(result, wt, worktreeChangedAfterReview, err.Error())
			return nil
		}
	}
	// Enforce the unified removal policy inside the per-worktree removal lock
	// before invoking `git worktree remove`. Always evaluate forceable reasons
	// so forced closes reject newly introduced unreviewed conditions.
	policy, policyErr := svc.evaluateLiveWorktreeRemovalPolicy(ctx, verdict.info, policyEvalOptions{
		needStatusDetails: false,
	})
	if policyErr != nil {
		setWorktreeRemovalFailed(result, wt, policyErr)
		return nil
	}
	if policy.hardBlock != "" {
		slog.Info("refusing a worktree removal due to a hard block",
			"worktree_id", wt.ID, "worktree_path", wt.WorktreePath, "reason", policy.hardBlock)
		msg := "Worktree kept: git refuses to remove it"
		if policy.containmentBlocked {
			msg = "Worktree kept: removal is blocked"
		}
		setWorktreeRemovalRefused(result, wt, msg, policy.hardBlock)
		return nil
	}
	if !journal.ForceRemoval() && len(policy.forceReasons) > 0 {
		detail := strings.Join(formatWorktreeForceReasons(policy.forceReasons), "; ")
		slog.Info("refusing a worktree removal that requires force",
			"worktree_id", wt.ID, "worktree_path", wt.WorktreePath, "reason", detail)
		setWorktreeRemovalRefused(result, wt, worktreeNeedsForce, detail)
		return nil
	}
	if journal.ForceRemoval() && !forceReasonStringsCoveredBy(policy.forceReasons, journal.ReviewedForceReasons()) {
		detail := strings.Join(formatWorktreeForceReasons(policy.forceReasons), "; ")
		slog.Info("refusing a forced worktree removal because unreviewed conditions appeared",
			"worktree_id", wt.ID, "worktree_path", wt.WorktreePath, "reason", detail)
		setWorktreeRemovalRefused(result, wt, worktreeChangedAfterReview, detail)
		return nil
	}
	if svc.beforeWorktreeRemovalFn != nil {
		svc.beforeWorktreeRemovalFn()
	}
	branchCleanup, err := svc.removeWorktreeFromDiskRecorded(ctx, *wt, journal, newOwnedTabKey(tabType, tabID, userID))
	if err != nil {
		if late, ok := errors.AsType[*lateRemovalRefusal](err); ok {
			setWorktreeRemovalRefused(result, wt, late.message, late.detail)
			return nil
		}
		// HEAD moved after the user reviewed it. The refusal keeps the
		// directory, the branch, and the tracking row, as a KEEP close does.
		if _, ok := errors.AsType[*checkoutChangedAfterReviewError](err); ok {
			setWorktreeRemovalRefused(result, wt, worktreeChangedAfterReview, err.Error())
			return nil
		}
		// Another ref stopped holding the commits after the policy check.
		if lost, ok := errors.AsType[*commitLossError](err); ok {
			message := worktreeNeedsForce
			if journal.ForceRemoval() {
				message = worktreeChangedAfterReview
			}
			setWorktreeRemovalRefused(result, wt, message, lost.loss.String())
			return nil
		}
		setWorktreeRemovalFailed(result, wt, err)
		if _, ok := errors.AsType[*closeProgressWriteError](err); ok {
			return err
		}
		return nil
	}
	setWorktreeRemoved(result, branchCleanup, journal.Checkpoint())
	return nil
}

// setWorktreeRemoved reports a finished removal, with the commit ID that keeps
// or restores the commits of its HEAD.
func setWorktreeRemoved(result *leapmuxv1.TabCloseOutcome, branchCleanup *leapmuxv1.WorktreeBranchCleanup, checkpoint *worktreeRemovalCheckpoint) {
	result.WorktreeRemoval = leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED
	result.BranchCleanup = branchCleanup
	if checkpoint.Branch == "" {
		result.DetachedHeadCommit = checkpoint.Commit
	}
}

// setWorktreeRemovalRefused reports a deliberate refusal through the existing failure format.
// The tab closes, but the directory and branch remain.
func setWorktreeRemovalRefused(result *leapmuxv1.TabCloseOutcome, wt *db.Worktree, message, reason string) {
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
func setWorktreeRemovalFailed(result *leapmuxv1.TabCloseOutcome, wt *db.Worktree, err error) {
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
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACT:
		return "Failed to close artifact"
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP:
		return "Failed to close artifact group"
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACTS:
		return "Failed to close artifacts tab"
	case leapmuxv1.TabType_TAB_TYPE_BROWSER:
		return "Failed to close browser tab"
	case leapmuxv1.TabType_TAB_TYPE_USAGE:
		return "Failed to close usage tab"
	case leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS:
		return "Failed to close side chats tab"
	case leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		return "Failed to close computer tab"
	case leapmuxv1.TabType_TAB_TYPE_MEMORY:
		return "Failed to close the Memory tab"
	case leapmuxv1.TabType_TAB_TYPE_AUTOMATION:
		return "Failed to close the Automation tab"
	case leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT:
		return "Failed to close the Previous Attempt tab"
	case leapmuxv1.TabType_TAB_TYPE_OVERVIEW:
		return "Failed to close the Overview tab"
	case leapmuxv1.TabType_TAB_TYPE_SEARCH:
		return "Failed to close the Search tab"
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
// one it closed -- see TabCloseOutcome.descendant_agent_ids for why they cannot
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
func (svc *Service) closeAgentTabCommon(userID, agentID string, choice worktreeCloseChoice, waitForProcess func() error) *leapmuxv1.TabCloseOutcome {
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
		svc.ClearTabAttention(bgCtx(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)
		for _, id := range childDescendants {
			svc.TabStatuses.forgetClosed(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, id, userID))
			svc.ClearTabAttention(bgCtx(), leapmuxv1.TabType_TAB_TYPE_AGENT, id)
		}
		return &leapmuxv1.TabCloseOutcome{DescendantAgentIds: childDescendants}
	}
	// A cold start can hold the lifecycle lock while its provider handshake
	// ignores cancellation. Close admission before the stop and database stamp,
	// without waiting for that lock. The start path stops a late process.
	releaseCloseAdmission := svc.AgentStartup.holdCloseAdmission(agentID)
	defer releaseCloseAdmission()
	svc.AgentStartup.cancelAndClear(agentID, svc.startupCloseDisposition(choice, newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID), dbAgent.WorkingDir, &svc.AgentStartup.startupCore))
	if svc.beforeAgentCloseTeardownFn != nil {
		svc.beforeAgentCloseTeardownFn(agentID)
	}

	rootTeardown := func() { svc.stopRootAgentTabForClose(bgCtx(), userID, agentID, dbAgent, choice.Action) }
	rootClose := func() (bool, error) {
		if svc.beforeAgentRetirementFn != nil {
			svc.beforeAgentRetirementFn(agentID)
		}
		retirement, err := svc.retireAgentTree(bgCtx(), newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID))
		descendants = retirement.Descendants
		if err != nil {
			return false, err
		}
		if owner, ok := userid.New(userID); ok && dbAgent.ReplacedByAgentID != "" {
			if _, err := svc.agentAttemptCreation(bgCtx(), owner, agentID); err == nil {
				retirement.replacementOwner = owner
				retirement.replacementID = dbAgent.ReplacedByAgentID
			}
		}
		return retirement.RetiredLiveRow, svc.applyTabCloseEffects(bgCtx(), newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, userID), retirement)
	}
	result := svc.closeTabCommon(
		leapmuxv1.TabType_TAB_TYPE_AGENT,
		agentID,
		userID,
		choice,
		rootTeardown,
		rootClose,
		waitForProcess,
	)
	result.DescendantAgentIds = descendants
	return result
}

// closeTerminalTabCommon is the terminal mirror of closeAgentTabCommon. Note it
// uses RemoveTerminal, not StopTerminal: the latter signals the process but
// leaves the manager's terminals/meta/exitDone entries behind, which the
// reconciler used to do and which leaked one entry per reaped terminal.
func (svc *Service) closeTerminalTabCommon(userID, terminalID string, choice worktreeCloseChoice, waitForProcess func() error) *leapmuxv1.TabCloseOutcome {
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
		choice,
		func() {
			svc.stopTerminalTabForClose(userID, terminalID, workingDir, termErr == nil, choice)
		},
		func() (bool, error) {
			key := newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID, userID)
			retirement, err := svc.retireTabResource(bgCtx(), svc.Queries, key)
			// As the agent and payload closes do, so every tab type publishes
			// what its close changed through the one funnel.
			return retirement.RetiredLiveRow, errors.Join(err, svc.applyTabCloseEffects(bgCtx(), key, retirement))
		},
		waitForProcess,
	)
}

// closeQuakeTerminal tears down an in-memory quake terminal without touching
// SQLite or recursing into closeQuakeTerminalIfUnused.
func (svc *Service) closeQuakeTerminal(terminalID string) *leapmuxv1.TabCloseOutcome {
	return svc.retireQuakeTerminal(terminalID, "")
}

func (svc *Service) retireQuakeTerminal(terminalID, exitedShellID string) *leapmuxv1.TabCloseOutcome {
	retiring := svc.QuakeTerminals.beginRetirement(terminalID)
	join := retiring && svc.beginCleanup()
	registry := &svc.TerminalStartup.startupCore
	release := registry.holdCloseAdmission(terminalID)
	entry := registry.cancelStartup(terminalID, false, func(entry *startupEntry) {
		entry.closeRaced = true
		entry.closeDisposition = keepWorktreeOnClose
	})
	svc.Terminals.RemoveTerminal(terminalID)
	svc.clearTerminalBellCoalesce(terminalID)
	svc.clearTerminalLiveSignals(terminalID)
	svc.terminalCleanups.closeTab(terminalID)
	if svc.PrivateEvents != nil {
		unlockTerm := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, terminalID)
		svc.PrivateEvents.PublishTerminalRemoved(svc.RegisteredBy(), &leapmuxv1.TerminalStateRemoved{TerminalId: terminalID, IsQuake: true, ExitedShellId: exitedShellID})
		unlockTerm()
	}
	if !join {
		release()
		return &leapmuxv1.TabCloseOutcome{}
	}
	go func() {
		defer svc.Cleanup.Done()
		defer release()
		ctx := svc.creations.ctx
		if err := registry.waitForRetirement(ctx, entry); err != nil {
			return
		}
		svc.Terminals.RemoveTerminal(terminalID)
		if err := svc.Terminals.WaitForTabPublishers(ctx, terminalID); err == nil {
			svc.QuakeTerminals.finishRetirement(terminalID)
		}
	}()
	return &leapmuxv1.TabCloseOutcome{}
}

func (svc *Service) stopPayloadTabForClose(userID, tabID string, tabType leapmuxv1.TabType, payloadWorkingDir string) {
	// An empty directory means "no row, or no owner to read it with",
	// which closeQuakeTerminalIfUnused treats as nothing to reap. The
	// orphan reconciler picks that case up on its next pass.
	svc.closeQuakeTerminalIfUnused(userID, payloadWorkingDir, tabType, tabID)
}

func (svc *Service) stopRootAgentTabForClose(ctx context.Context, userID, agentID string, dbAgent db.Agent, action leapmuxv1.WorktreeAction) {
	// The QUAKE terminal of this agent's directory goes with it, but only
	// once this agent was the LAST tab working there -- the shell belongs
	// to the directory, not to any one tab, so another agent or terminal
	// tab in the same directory keeps it. Here rather than in the
	// CloseTab handler because rootTeardown is the one funnel every close
	// passes through -- the online RPC, proof-aware orphan reconciliation, and
	// workspace cleanup. A teardown written in the handler would be a weaker
	// subset for the reconciliation and cleanup paths, which is the defect
	// this function's doc says it exists to prevent, and the reaped agent
	// would leave a shell running until the worker process exited.
	//
	// dbAgent is the row read above, so this costs no second query. A read
	// that failed leaves WorkingDir empty, which
	// closeQuakeTerminalIfUnused treats as "no directory to reap" and the
	// orphan reconciler picks up on its next pass.
	svc.closeQuakeTerminalIfUnused(userID, dbAgent.WorkingDir, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)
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

func (svc *Service) stopTerminalTabForClose(userID, terminalID, workingDir string, known bool, choice worktreeCloseChoice) {
	if known {
		svc.closeQuakeTerminalIfUnused(userID, workingDir, leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID)
	}
	svc.TerminalStartup.cancelAndClear(terminalID, svc.startupCloseDisposition(choice, newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID, userID), workingDir, &svc.TerminalStartup.startupCore))
	svc.Terminals.RemoveTerminal(terminalID)
	svc.clearTerminalBellCoalesce(terminalID)
	svc.clearTerminalLiveSignals(terminalID)
	svc.terminalCleanups.closeTab(terminalID)
}

func (svc *Service) startupCloseDisposition(choice worktreeCloseChoice, key ownedTabKey, workingDir string, core *startupCore) closeWorktreeDisposition {
	effectiveAction := svc.startupCloseAction(choice.Action, key, workingDir, core)
	if effectiveAction != leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		return keepWorktreeOnClose
	}
	if choice.ForceWorktreeRemoval {
		return forceRemoveWorktreeOnClose
	}
	return removeWorktreeOnClose
}

type lateRemovalRefusal struct{ message, detail string }

func (e *lateRemovalRefusal) Error() string { return e.message + ". " + e.detail }
