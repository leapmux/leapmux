package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

// tabCloseRetirement retains the live-row proof from the actual close write.
type tabCloseRetirement struct {
	RetiredLiveRow  bool
	Descendants     []string
	ClosedAgentIDs  []string
	RetiredAgentIDs []string
	PayloadRevoked  bool
	PayloadKind     leapmuxv1.TabType

	// closedBy is who closed a COMPUTER tab. Its zero value is the Worker itself.
	closedBy computer.Actor

	replacementOwner userid.UserID
	replacementID    string
}

func (svc *Service) retireAgentTree(ctx context.Context, key ownedTabKey) (tabCloseRetirement, error) {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return tabCloseRetirement{}, err
	}
	defer func() { _ = tx.Rollback() }()
	retirement, err := svc.retireTabResource(ctx, svc.Queries.WithTx(tx), key)
	if err != nil {
		return tabCloseRetirement{}, err
	}
	if err := tx.Commit(); err != nil {
		return tabCloseRetirement{}, err
	}
	return retirement, nil
}

// lockTabForRetirement keeps the deletion of a BROWSER or COMPUTER row and its
// close effects in one critical section with the calls that use the tab, such as
// its registration. Every other kind of tab has no such lock.
func (svc *Service) lockTabForRetirement(key ownedTabKey) func() {
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER {
		return svc.browserTabs.lock(key.tabID)
	}
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
		return svc.computerTabs.lock(key.tabID)
	}
	return func() {}
}

// retireTabResource writes SQL only. Its caller publishes effects after commit.
func (svc *Service) retireTabResource(ctx context.Context, q *db.Queries, key ownedTabKey) (tabCloseRetirement, error) {
	var retirement tabCloseRetirement
	switch {
	case key.tabType == leapmuxv1.TabType_TAB_TYPE_AGENT:
		ids, err := q.ListAgentTreeIDs(ctx, key.tabID)
		if err != nil {
			return retirement, err
		}
		for _, id := range ids {
			if id != key.tabID {
				retirement.Descendants = append(retirement.Descendants, id)
			}
		}
		var firstErr error
		for _, id := range ids {
			retired, err := rowsAffected(q.CloseAgent(ctx, id))
			if err != nil {
				if firstErr == nil {
					firstErr = err
				} else {
					slog.Warn("close another agent descendant failed", "agent_id", key.tabID, "descendant_id", id, "error", err)
				}
				continue
			}
			if id == key.tabID {
				retirement.RetiredLiveRow = retired
			}
			if retired {
				retirement.RetiredAgentIDs = append(retirement.RetiredAgentIDs, id)
			}
			retirement.ClosedAgentIDs = append(retirement.ClosedAgentIDs, id)
		}
		return retirement, firstErr
	case key.tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		retired, err := rowsAffected(q.CloseTerminal(ctx, key.tabID))
		retirement.RetiredLiveRow = retired
		return retirement, err
	case isPayloadTabType(key.tabType):
		kind, err := revokeTabPayloadRow(ctx, q, key.userID, key.tabID, tabcreation.IsArtifactViewerTabType(key.tabType))
		retirement.PayloadKind = kind
		retirement.RetiredLiveRow = kind != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED
		retirement.PayloadRevoked = retirement.RetiredLiveRow
		return retirement, err
	default:
		return retirement, errors.New("the tab type cannot retire a resource")
	}
}

// applyTabCloseEffects publishes what a close changed, after the close
// committed. Every close of every tab type reaches it: the CloseTab RPC, the
// orphan reconciler, the teardown of a deleted workspace, and the cancel of a
// pending creation.
//
// The tab's status goes with the tab, and so do the statuses of the subagent
// tabs that an agent close retires with it. It is cleared whether or not the
// close retired a live row: a status describes a tab that is closing either
// way.
func (svc *Service) applyTabCloseEffects(ctx context.Context, key ownedTabKey, retirement tabCloseRetirement) error {
	var cleanupErr error
	svc.TabStatuses.forgetClosed(key)
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
		svc.ClearTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, key.tabID)
		svc.Output.CleanupChildAgents(retirement.Descendants)
		for _, id := range retirement.Descendants {
			svc.TabStatuses.forgetClosed(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, id, key.userID))
			svc.ClearTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, id)
		}
		for _, id := range retirement.ClosedAgentIDs {
			svc.Output.ForgetAgentGenerationState(id)
			svc.failoverProcessExits.Delete(id)
			if err := svc.InputQueue.RetireAgent(ctx, id); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("retire the input queue of agent %s: %w", id, err))
			}
		}
		if len(retirement.RetiredAgentIDs) != 0 {
			svc.retireAgentEventHistory(key.tabID, retirement.RetiredAgentIDs)
		}
		if svc.Notifications != nil {
			owner := svc.RegisteredBy()
			for _, id := range retirement.ClosedAgentIDs {
				svc.Notifications.ObservePrompts(owner, id, "", "", nil)
			}
		}
		if svc.PrivateEvents != nil {
			owner := svc.RegisteredBy()
			for _, id := range retirement.ClosedAgentIDs {
				removalOwner := owner
				removal := &leapmuxv1.AgentStateRemoved{AgentId: id}
				if id == key.tabID && retirement.replacementID != "" {
					removalOwner = retirement.replacementOwner
					removal.ReplacedByAgentId = retirement.replacementID
				}
				unlockAgent := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, id)
				svc.PrivateEvents.PublishAgentRemoved(removalOwner, removal)
				unlockAgent()

				unlockControls := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS, id)
				svc.PrivateEvents.PublishAgentControls(owner, id, nil)
				unlockControls()
			}
		}
	}
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
		svc.ClearTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, key.tabID)
		svc.clearTerminalLiveSignals(key.tabID)
		if retirement.RetiredLiveRow {
			svc.retireTerminalEventHistory(key.tabID)
		}
		if svc.PrivateEvents != nil {
			unlockTerm := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, key.tabID)
			svc.PrivateEvents.PublishTerminalRemoved(svc.RegisteredBy(), &leapmuxv1.TerminalStateRemoved{TerminalId: key.tabID})
			unlockTerm()
		}
	}
	if retirement.PayloadRevoked {
		kind := retirement.PayloadKind
		if kind == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			kind = key.tabType
		}
		svc.TabPayloads.publishRevoked(key.userID, key.tabID, kind)
	}
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER {
		// A retry can finish cleaning up a session or creation that belonged
		// to this account. An absent row alone gives no authority over the
		// session or directories, which use the tab ID across accounts.
		if owner, ok := userid.New(key.userID); ok &&
			(retirement.PayloadRevoked || svc.ownsBrowserResources(ctx, owner, key.tabID)) {
			svc.browserTabClosed(owner, key.tabID)
		}
		cleanupErr = errors.Join(cleanupErr, svc.releaseRetiredBrowserProfile(ctx, key.userID, key.tabID))
	}
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
		if owner, ok := userid.New(key.userID); ok {
			svc.computerTabs.cancelUses(owner, key.tabID, errComputerClosed, nil)
		}
		if svc.Computer != nil {
			if err := svc.Computer.CloseSession(ctx, key.tabID, retirement.closedBy); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close computer session %s: %w", key.tabID, err))
			}
		}
	}
	return cleanupErr
}

func revokeTabPayloadRow(ctx context.Context, q *db.Queries, userID, tabID string, allowArtifact bool) (leapmuxv1.TabType, error) {
	const unspecified = leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED
	owner, ok := userid.New(userID)
	if !ok || tabID == "" {
		return unspecified, errors.New("revoke tab payload: required field empty")
	}
	var artifactAllowed int64
	if allowArtifact {
		artifactAllowed = 1
	}
	kind, err := q.DeleteWorkerTabPayloadForClose(ctx, db.DeleteWorkerTabPayloadForCloseParams{
		UserID: owner.String(), TabID: tabID, AllowArtifact: artifactAllowed,
		ArtifactTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT), ArtifactGroupTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return unspecified, nil
	}
	if err != nil {
		return unspecified, fmt.Errorf("delete worker tab payload: %w", err)
	}
	if leapmuxv1.TabType(kind) == leapmuxv1.TabType_TAB_TYPE_BROWSER {
		if _, err := q.MarkBrowserProfileReleasing(ctx, db.MarkBrowserProfileReleasingParams{OwnerUserID: userID, TabID: tabID}); err != nil {
			return unspecified, fmt.Errorf("mark the browser profile for release: %w", err)
		}
	}
	return leapmuxv1.TabType(kind), nil
}

// The timers of one close, identified to a test clock. The attempt covers the
// identity read, the Hub proof, and the reservation. The budget covers the stop
// and the process join. The finish attempt covers the last two steps.
const (
	closeAttemptTimerTag = "close-attempt"
	closeBudgetTimerTag  = "close-budget"
	closeFinishTimerTag  = "close-finish"
)

const (
	teardownConfirmed = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED
	teardownPending   = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_PENDING
	teardownFailed    = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_FAILED
)

func teardownResult(state leapmuxv1.TabTeardownState, message string) *leapmuxv1.TabCloseOutcome {
	return &leapmuxv1.TabCloseOutcome{TeardownState: state, FailureMessage: message}
}

// tabsClosing reports whether a close of any of tabs still runs: its teardown,
// or the cancellation of its pending creation. A close inserts its teardowns
// entry before it retires the tab's row, so a caller that reads the live rows
// first and this second sees a running close in at least one of the two reads.
func (svc *Service) tabsClosing(owner string, tabs []*leapmuxv1.TabIdent) bool {
	c := svc.creations
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, tab := range tabs {
		key := creationKey{owner: owner, tabID: tab.GetTabId()}
		if _, closing := c.teardowns[key]; closing {
			return true
		}
		if _, cancelling := c.cancellations[key]; cancelling {
			return true
		}
	}
	return false
}

func (svc *Service) readTabCreationIdentity(ctx context.Context, key db.GetTabCreationParams) (db.TabCreation, error) {
	ownerID, ownerOK := userid.New(key.UserID)
	if !ownerOK {
		return db.TabCreation{}, errCreationOwnerMissing
	}
	key.UserID = ownerID.String()
	if svc.readTabCreationIdentityFn != nil {
		return svc.readTabCreationIdentityFn(ctx, key)
	}
	return svc.Queries.GetTabCreation(ctx, key)
}

func (svc *Service) closeRetiredTab(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice) *leapmuxv1.TabCloseOutcome {
	result, _ := svc.closeRetiredTabIf(ctx, userID, tab, choice, nil, requireHubRetirement)
	return result
}

// closeRetiredTabForCaller checks the caller's Browser close permission before
// admitting retirement. A refusal has no close outcome.
func (svc *Service) closeRetiredTabForCaller(ctx context.Context, caller channel.Caller, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice) (*leapmuxv1.TabCloseOutcome, error) {
	result, _, err := svc.closeRetiredTabWithCaller(ctx, caller.UserID.String(), tab, choice, nil, requireHubRetirement, false, &caller)
	return result, err
}

// isRetiredByHub reports whether the Hub proves that the tab is gone from the layout.
// Without an answer of the Hub, it reports false.
func (svc *Service) isRetiredByHub(ctx context.Context, tab *leapmuxv1.TabIdent) bool {
	if svc.CheckTabRetirement == nil {
		return false
	}
	ctx, cancel := svc.clockTimeout(ctx, svc.creationAttemptTimeout(), closeAttemptTimerTag)
	defer cancel()
	proofs, err := svc.CheckTabRetirement(ctx, []*leapmuxv1.TabIdent{tab})
	return err == nil && provesRetirement(proofs, tab)
}

func provesRetirement(proofs []*leapmuxv1.TabIdent, tab *leapmuxv1.TabIdent) bool {
	return slices.ContainsFunc(proofs, func(proof *leapmuxv1.TabIdent) bool { return proto.Equal(proof, tab) })
}

type retirementDisposition uint8

const (
	retirementExcluded retirementDisposition = iota
	retirementDeferred
	retirementRetry
	retirementComplete
)

type retirementProof uint8

const (
	requireHubRetirement retirementProof = iota
	requirePublicationRejection
	requireFailoverRetirement
	requireFailoverRollback
)

// closeRetiredTabIf admits teardown under the same key lock as creation. It
// joins startup and process effects after releasing the lock for finalizers.
func (svc *Service) closeRetiredTabIf(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice, stillCurrent func() bool, proofKind retirementProof) (*leapmuxv1.TabCloseOutcome, retirementDisposition) {
	owner := svc.RegisteredBy()
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK || validatedOwner != userID {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementExcluded
	}
	userID = validatedOwner
	if proofKind == requireHubRetirement && svc.CheckTabRetirement == nil {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementRetry
	}
	return svc.closeRetiredTabWithPreproof(ctx, userID, tab, choice, stillCurrent, proofKind, false)
}

func (svc *Service) closeRetiredTabWithPreproof(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice, stillCurrent func() bool, proofKind retirementProof, preproved bool) (*leapmuxv1.TabCloseOutcome, retirementDisposition) {
	result, disposition, _ := svc.closeRetiredTabWithCaller(ctx, userID, tab, choice, stillCurrent, proofKind, preproved, nil)
	return result, disposition
}

func (svc *Service) closeRetiredTabWithCaller(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice, stillCurrent func() bool, proofKind retirementProof, preproved bool, caller *channel.Caller) (*leapmuxv1.TabCloseOutcome, retirementDisposition, error) {
	owner := svc.RegisteredBy()
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK || validatedOwner != userID {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementExcluded, nil
	}
	userID = validatedOwner
	if proofKind == requireHubRetirement && !preproved && svc.CheckTabRetirement == nil {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementRetry, nil
	}
	// ctx stays the context that the caller passed. Each stage below derives
	// its own limit from it, so a slow stage cannot spend the time of the next.
	attemptCtx, cancelAttempt := svc.clockTimeout(ctx, svc.creationAttemptTimeout(), closeAttemptTimerTag)
	defer cancelAttempt()
	tabID, tabType := tab.GetTabId(), tab.GetTabType()
	key := creationKey{owner: userID, tabID: tabID}
	c := svc.creations
	unlock := c.lock(key)
	row, err := svc.readTabCreationIdentity(attemptCtx, db.GetTabCreationParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.TabType != int64(tabType)) {
		unlock()
		return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity"), retirementExcluded, nil
	}
	if err != nil {
		unlock()
		slog.Warn("read tab identity before retirement", "tab_id", tabID, "error", err)
		return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity"), retirementRetry, nil
	}
	// Each read of the creation applies this check, because the row can change while the lock is free.
	deferred := func(row db.TabCreation) bool {
		return (stillCurrent != nil && !stillCurrent()) || row.State == creationCancelRequested ||
			(tabType == leapmuxv1.TabType_TAB_TYPE_AGENT && proofKind == requireHubRetirement && svc.hasFailoverAttempt(attemptCtx, userID, tabID))
	}
	if deferred(row) {
		unlock()
		return teardownResult(teardownPending, "The tab has a pending lifecycle operation"), retirementDeferred, nil
	}
	// A second close of a tab repeats the local steps and reports their outcome.
	// It needs no proof, and it admits no teardown.
	finishedBefore := false
	if proofKind == requirePublicationRejection {
		if row.State != creationRejected || !row.TeardownPending {
			unlock()
			return teardownResult(teardownConfirmed, ""), retirementComplete, nil
		}
		receipt := &leapmuxv1.PublishTabResponse{}
		if err := proto.Unmarshal(row.PublicationResult, receipt); err != nil || receipt.GetRejected() == nil {
			unlock()
			return teardownResult(teardownFailed, "The Worker could not verify the rejected publication"), retirementRetry, nil
		}
	} else {
		if row.State == creationRejected {
			unlock()
			return teardownResult(teardownPending, "The tab has a pending lifecycle operation"), retirementExcluded, nil
		}
		finishedBefore, err = svc.tabCloseFinished(attemptCtx, row)
		if err != nil {
			unlock()
			slog.Warn("read tab resource before retirement", "tab_id", tabID, "error", err)
			return teardownResult(teardownPending, "The Worker could not verify the tab's resource"), retirementRetry, nil
		}
		if !finishedBefore && !preproved {
			unlock()
			proofs, err := svc.CheckTabRetirement(attemptCtx, []*leapmuxv1.TabIdent{tab})
			unlock = c.lock(key)
			current, readErr := svc.readTabCreationIdentity(attemptCtx, db.GetTabCreationParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID})
			if errors.Is(readErr, sql.ErrNoRows) || (readErr == nil && current.TabType != int64(tabType)) {
				unlock()
				return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity"), retirementExcluded, nil
			}
			if readErr != nil {
				unlock()
				slog.Warn("read tab identity before retirement", "tab_id", tabID, "error", readErr)
				return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity"), retirementRetry, nil
			}
			// A startup can publish or commit the creation while the Hub answers. That
			// refuses no close: the proof holds for the tab in each of these states.
			if deferred(current) {
				unlock()
				return teardownResult(teardownPending, "The tab has a pending lifecycle operation"), retirementDeferred, nil
			}
			if current.State == creationRejected {
				unlock()
				return teardownResult(teardownPending, "The tab has a pending lifecycle operation"), retirementExcluded, nil
			}
			row = current
			finishedBefore, readErr = svc.tabCloseFinished(attemptCtx, row)
			if readErr != nil || (err != nil && !finishedBefore) {
				unlock()
				return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementRetry, nil
			}
			if !finishedBefore && !provesRetirement(proofs, tab) {
				unlock()
				if row.TeardownPending {
					return teardownResult(teardownPending, "The Hub has not confirmed this tab's retirement"), retirementRetry, nil
				}
				return teardownResult(teardownPending, "The Hub has not retired this tab"), retirementExcluded, nil
			}
		}
	}
	if !svc.RegisteredBy().Matches(row.UserID) || svc.WorkerID != row.WorkerID {
		unlock()
		return teardownResult(teardownPending, "The Worker registration changed during tab retirement"), retirementExcluded, nil
	}
	c.mu.Lock()
	_, inProgress := c.teardowns[key]
	if !inProgress {
		if c.teardowns == nil {
			c.teardowns = make(map[creationKey]struct{})
		}
		c.teardowns[key] = struct{}{}
	}
	c.mu.Unlock()
	if inProgress {
		unlock()
		return teardownResult(teardownPending, "The Worker is still closing this tab"), retirementRetry, nil
	}
	defer func() {
		c.mu.Lock()
		delete(c.teardowns, key)
		c.mu.Unlock()
	}()

	var unlockTab func()
	var browserWorkingDir string
	var closedBy computer.Actor
	if caller != nil {
		closedBy = computerActor(*caller)
	}
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_BROWSER:
		unlockTab = svc.lockTabForRetirement(newOwnedTabKey(tabType, tabID, userID))
		if caller != nil {
			row, found, err := svc.readAndCheckBrowserClose(attemptCtx, *caller, tabID)
			if err != nil {
				unlockTab()
				unlock()
				return nil, retirementExcluded, err
			}
			if found {
				browserWorkingDir = row.WorkingDir
			}
		} else {
			browserWorkingDir = svc.payloadTabWorkingDir(userID, tabID)
		}
	case leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		unlockTab = svc.lockTabForRetirement(newOwnedTabKey(tabType, tabID, userID))
	default:
	}
	params := db.SetTabTeardownPendingParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID, TabType: int64(tabType)}
	if !finishedBefore {
		if err := svc.reserveOrdinaryTabTeardown(attemptCtx, params, row); err != nil {
			if unlockTab != nil {
				unlockTab()
			}
			unlock()
			return teardownResult(teardownFailed, err.Error()), retirementRetry, nil
		}
	}
	cancelAttempt()
	// The stop and the process join share one budget, so a stop of up to the
	// budget still confirms. One agent stop alone can take agentStopTimeout.
	budgetCtx, cancelBudget := svc.clockTimeout(ctx, contracts.TabCloseBudget, closeBudgetTimerTag)
	defer cancelBudget()
	registry := svc.tabStartupRegistry(tabType)
	if registry != nil {
		release := registry.holdCloseAdmission(tabID)
		defer release()
	}
	unlock()

	recovering := row.TeardownPending
	if recovering {
		choice = keepWorktreeChoice
	}
	waitForProcess := func() error { return svc.joinRetiredTabProcess(budgetCtx, tab, registry) }

	var result *leapmuxv1.TabCloseOutcome
	switch {
	case tabType == leapmuxv1.TabType_TAB_TYPE_AGENT:
		result = svc.closeAgentTabCommon(userID, tabID, choice, waitForProcess)
	case tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		result = svc.closeTerminalTabCommon(userID, tabID, choice, waitForProcess)
	case tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER, tabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		result = svc.closePayloadTabWithLifetimeLock(userID, tabID, tabType, choice, browserWorkingDir, closedBy, unlockTab)
	case isPayloadTabType(tabType) && !tabcreation.IsArtifactViewerTabType(tabType):
		result = svc.closePayloadTabCommon(userID, tabID, tabType, choice)
	default:
		return teardownResult(teardownFailed, "The tab type cannot retire a resource"), retirementExcluded, nil
	}
	cancelBudget()
	if result.GetTeardownState() != teardownConfirmed {
		return result, retirementRetry, nil
	}
	if finishedBefore {
		return result, retirementComplete, nil
	}
	// The worktree removal of a REMOVE close ran inside the switch, on bgCtx and
	// under no limit. The last two steps get a new attempt of their own, so a
	// slow removal cannot expire them.
	finishCtx, cancelFinish := svc.clockTimeout(ctx, svc.creationAttemptTimeout(), closeFinishTimerTag)
	defer cancelFinish()
	if (proofKind == requireHubRetirement || proofKind == requireFailoverRetirement) && tabType == leapmuxv1.TabType_TAB_TYPE_AGENT && svc.RetireNativeAgentTabs != nil {
		if err := svc.RetireNativeAgentTabs(finishCtx, tab); err != nil {
			result.TeardownState = teardownPending
			if result.GetFailureMessage() == "" {
				result.FailureMessage = "The Worker has not finished retiring the agent's transcript tabs"
			}
			return result, retirementRetry, nil
		}
	}
	if changed, err := svc.Queries.FinishTabTeardown(finishCtx, db.FinishTabTeardownParams(params)); err != nil || changed != 1 {
		result.TeardownState = teardownFailed
		if result.GetFailureMessage() == "" {
			result.FailureMessage = "The Worker could not confirm tab cleanup"
			if err != nil {
				result.FailureDetail = err.Error()
			}
		}
		return result, retirementRetry, nil
	}
	return result, retirementComplete, nil
}

// tabCloseFinished reports whether the Worker finished the close of the tab that
// row records: no teardown is pending, and the resource of the tab is gone.
//
// The Hub can delete the publication receipt of such a tab at any time (see
// WorkerTabInventory). A teardown that a second close admits would then wait
// for a proof that never comes.
func (svc *Service) tabCloseFinished(ctx context.Context, row db.TabCreation) (bool, error) {
	if row.TeardownPending || (row.State != creationCommitted && row.State != creationCanceled) {
		return false, nil
	}
	owner, ok := userid.New(row.UserID)
	if !ok {
		return false, errCreationOwnerMissing
	}
	present, err := tabResourcePresent(ctx, svc.Queries, owner, leapmuxv1.TabType(row.TabType), row.TabID)
	return err == nil && !present, err
}

// reserveOrdinaryTabTeardown prevents a proved retirement from racing a second
// creation cancellation, including after the local close result is lost.
func (svc *Service) reserveOrdinaryTabTeardown(ctx context.Context, params db.SetTabTeardownPendingParams, row db.TabCreation) error {
	ownerID, ownerOK := userid.New(params.UserID)
	if !ownerOK {
		return errCreationOwnerMissing
	}
	params.UserID = ownerID.String()
	if row.TeardownPending {
		return nil
	}
	save := func(q *db.Queries) error {
		changed, err := q.SetTabTeardownPending(ctx, params)
		if err != nil {
			return err
		}
		if changed != 1 {
			return errors.New("the creation changed before tab retirement was reserved")
		}
		return nil
	}
	if row.State != creationPending && row.State != creationPublished {
		return save(svc.Queries)
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	changed, err := q.RejectTabCreation(ctx, db.RejectTabCreationParams{
		State: creationCanceled, FailureMessage: "the Hub retired this tab",
		UserID: params.UserID, WorkerID: params.WorkerID, TabID: params.TabID, State_2: row.State,
	})
	if err != nil {
		return err
	}
	if changed != 1 {
		return errors.New("the creation changed before tab retirement was reserved")
	}
	if err := save(q); err != nil {
		return err
	}
	return tx.Commit()
}

func (svc *Service) drainRejectedTabCreation(ctx context.Context, row db.TabCreation) error {
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType(row.TabType), TabId: row.TabID}
	result, _ := svc.closeRetiredTabIf(ctx, row.UserID, tab, keepWorktreeChoice, nil, requirePublicationRejection)
	if result.GetTeardownState() != teardownConfirmed {
		return fmt.Errorf("cleanup for rejected tab %s is pending: %s", row.TabID, result.GetFailureMessage())
	}
	if err := svc.removeRefusedScratch(ctx, row); err != nil {
		return fmt.Errorf("cleanup of the Scratch folder of rejected tab %s is pending: %w", row.TabID, err)
	}
	return nil
}

func (svc *Service) tabStartupRegistry(tabType leapmuxv1.TabType) *startupCore {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		return &svc.AgentStartup.startupCore
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return &svc.TerminalStartup.startupCore
	default:
		return nil
	}
}

func (svc *Service) joinRetiredTabProcess(ctx context.Context, tab *leapmuxv1.TabIdent, registry *startupCore) error {
	if registry == nil {
		return nil
	}
	tabID := tab.GetTabId()
	entry := registry.cancelStartup(tabID, false, func(entry *startupEntry) {
		entry.closeRaced = true
		entry.closeDisposition = keepWorktreeOnClose
	})
	if err := registry.waitForRetirement(ctx, entry); err != nil {
		return err
	}
	switch tab.GetTabType() {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		svc.Agents.StopAgent(tabID)
		return svc.Agents.WaitForAgentExit(ctx, tabID)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		svc.Terminals.RemoveTerminal(tabID)
		return svc.Terminals.WaitForTabPublishers(ctx, tabID)
	default:
		return nil
	}
}

const batchRetirementTeardownConcurrency = 8

// closeRetiredTabs batches Hub retirement proofs into one CheckTabRetirement
// RPC and runs local teardowns with bounded concurrency, preserving input order.
// Every close keeps its worktree, because no user confirmed a removal.
func (svc *Service) closeRetiredTabs(ctx context.Context, userID string, tabs []*leapmuxv1.TabIdent) []*leapmuxv1.TabCloseOutcome {
	results := make([]*leapmuxv1.TabCloseOutcome, len(tabs))
	if len(tabs) == 0 {
		return results
	}
	if len(tabs) == 1 {
		results[0] = svc.closeRetiredTab(ctx, userID, tabs[0], keepWorktreeChoice)
		return results
	}
	owner := svc.RegisteredBy()
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK || validatedOwner != userID || svc.CheckTabRetirement == nil {
		for i := range tabs {
			results[i] = teardownResult(teardownPending, "The Worker could not verify tab retirement")
		}
		return results
	}
	proved := make(map[tabTypeIDKey]bool, len(tabs))
	for start := 0; start < len(tabs); start += contracts.MaxArtifactBatch {
		end := min(start+contracts.MaxArtifactBatch, len(tabs))
		chunk := tabs[start:end]
		proofCtx, cancel := svc.clockTimeout(ctx, svc.creationAttemptTimeout(), closeAttemptTimerTag)
		proofs, err := svc.CheckTabRetirement(proofCtx, chunk)
		cancel()
		if err != nil {
			for i := start; i < end; i++ {
				results[i] = teardownResult(teardownPending, "The Worker could not verify tab retirement")
			}
			continue
		}
		for _, proof := range proofs {
			proved[tabTypeIDKey{tabType: proof.GetTabType(), tabID: proof.GetTabId()}] = true
		}
	}
	var g errgroup.Group
	g.SetLimit(batchRetirementTeardownConcurrency)
	for i, tab := range tabs {
		if results[i] != nil {
			continue
		}
		g.Go(func() error {
			// A tab without a proof can still be one whose close finished before.
			preproved := proved[tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}]
			res, _ := svc.closeRetiredTabWithPreproof(ctx, validatedOwner, tab, keepWorktreeChoice, nil, requireHubRetirement, preproved)
			results[i] = res
			return nil
		})
	}
	_ = g.Wait()
	return results
}

// drainPendingTabTeardowns retries only local retirement and Keep cleanup.
func (svc *Service) DrainPendingTabTeardowns(ctx context.Context) error {
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return errCreationOwnerMissing
	}
	rows, err := svc.Queries.ListPendingTabTeardowns(ctx, db.ListPendingTabTeardownsParams{UserID: owner, WorkerID: svc.WorkerID})
	if err != nil {
		return err
	}
	var pending error
	var retireTabs []*leapmuxv1.TabIdent
	for _, row := range rows {
		if row.State == creationRejected {
			pending = errors.Join(pending, svc.drainRejectedTabCreation(ctx, row))
			continue
		}
		retireTabs = append(retireTabs, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType(row.TabType), TabId: row.TabID})
	}
	for i, result := range svc.closeRetiredTabs(ctx, owner, retireTabs) {
		if result.GetTeardownState() != teardownConfirmed {
			pending = errors.Join(pending, fmt.Errorf("cleanup for tab %s is pending: %s", retireTabs[i].GetTabId(), result.GetFailureMessage()))
		}
	}
	return errors.Join(ctx.Err(), pending)
}
