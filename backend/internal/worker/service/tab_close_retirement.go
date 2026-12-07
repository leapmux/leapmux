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
	"github.com/leapmux/leapmux/internal/util/userid"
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

// retireTabResource writes SQL only. Its caller publishes effects after commit.
func (svc *Service) retireTabResource(ctx context.Context, q *db.Queries, key ownedTabKey) (tabCloseRetirement, error) {
	var retirement tabCloseRetirement
	switch key.tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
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
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		retired, err := rowsAffected(q.CloseTerminal(ctx, key.tabID))
		retirement.RetiredLiveRow = retired
		return retirement, err
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS:
		kind, err := revokeTabPayloadRow(ctx, q, key.userID, key.tabID, key.tabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT)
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
		svc.Output.CleanupChildAgents(retirement.Descendants)
		for _, id := range retirement.Descendants {
			svc.TabStatuses.forgetClosed(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, id, key.userID))
		}
		for _, id := range retirement.ClosedAgentIDs {
			svc.Output.ForgetAgentGenerationState(id)
			if err := svc.InputQueue.RetireAgent(ctx, id); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("retire the input queue of agent %s: %w", id, err))
			}
		}
		if len(retirement.RetiredAgentIDs) != 0 {
			svc.retireAgentEventHistory(key.tabID, retirement.RetiredAgentIDs)
		}
	}
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL && retirement.RetiredLiveRow {
		svc.retireTerminalEventHistory(key.tabID)
	}
	if retirement.PayloadRevoked {
		kind := retirement.PayloadKind
		if kind == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			kind = key.tabType
		}
		svc.TabPayloads.publishRevoked(key.userID, key.tabID, kind)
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
		UserID: owner.String(), TabID: tabID, AllowArtifact: artifactAllowed, ArtifactTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return unspecified, nil
	}
	if err != nil {
		return unspecified, fmt.Errorf("delete worker tab payload: %w", err)
	}
	return leapmuxv1.TabType(kind), nil
}

const (
	teardownConfirmed = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED
	teardownPending   = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_PENDING
	teardownFailed    = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_FAILED
)

func teardownResult(state leapmuxv1.TabTeardownState, message string) *leapmuxv1.CloseTabResponse {
	return &leapmuxv1.CloseTabResponse{TeardownState: state, FailureMessage: message}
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

func (svc *Service) closeRetiredTab(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction) *leapmuxv1.CloseTabResponse {
	result, _ := svc.closeRetiredTabIf(ctx, userID, tab, action, nil, requireHubRetirement)
	return result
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
)

// closeRetiredTabIf admits teardown under the same key lock as creation. It
// joins startup and process effects after releasing the lock for finalizers.
func (svc *Service) closeRetiredTabIf(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction, stillCurrent func() bool, proofKind retirementProof) (*leapmuxv1.CloseTabResponse, retirementDisposition) {
	owner := svc.RegisteredBy()
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK || validatedOwner != userID {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementExcluded
	}
	userID = validatedOwner
	if proofKind == requireHubRetirement && svc.CheckTabRetirement == nil {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementRetry
	}
	return svc.closeRetiredTabWithPreproof(ctx, userID, tab, action, stillCurrent, proofKind, false)
}

func (svc *Service) closeRetiredTabWithPreproof(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction, stillCurrent func() bool, proofKind retirementProof, preproved bool) (*leapmuxv1.CloseTabResponse, retirementDisposition) {
	owner := svc.RegisteredBy()
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK || validatedOwner != userID {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementExcluded
	}
	userID = validatedOwner
	if proofKind == requireHubRetirement && !preproved && svc.CheckTabRetirement == nil {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementRetry
	}
	ctx, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	defer cancel()
	tabID, tabType := tab.GetTabId(), tab.GetTabType()
	key := creationKey{owner: userID, tabID: tabID}
	c := svc.creations
	unlock := c.lock(key)
	row, err := svc.readTabCreationIdentity(ctx, db.GetTabCreationParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.TabType != int64(tabType)) {
		unlock()
		return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity"), retirementExcluded
	}
	if err != nil {
		unlock()
		slog.Warn("read tab identity before retirement", "tab_id", tabID, "error", err)
		return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity"), retirementRetry
	}
	if (stillCurrent != nil && !stillCurrent()) || row.State == creationCancelRequested {
		unlock()
		return teardownResult(teardownPending, "The tab has a pending lifecycle operation"), retirementDeferred
	}
	if proofKind == requirePublicationRejection {
		if row.State != creationRejected || !row.TeardownPending {
			unlock()
			return teardownResult(teardownConfirmed, ""), retirementComplete
		}
		receipt := &leapmuxv1.PublishTabResponse{}
		if err := proto.Unmarshal(row.PublicationResult, receipt); err != nil || receipt.GetRejected() == nil {
			unlock()
			return teardownResult(teardownFailed, "The Worker could not verify the rejected publication"), retirementRetry
		}
	} else {
		if row.State == creationRejected {
			unlock()
			return teardownResult(teardownPending, "The tab has a pending lifecycle operation"), retirementExcluded
		}
		if !preproved {
			proofs, err := svc.CheckTabRetirement(ctx, []*leapmuxv1.TabIdent{tab})
			if err != nil {
				unlock()
				return teardownResult(teardownPending, "The Worker could not verify tab retirement"), retirementRetry
			}
			if !slices.ContainsFunc(proofs, func(proof *leapmuxv1.TabIdent) bool { return proto.Equal(proof, tab) }) {
				unlock()
				if row.TeardownPending {
					return teardownResult(teardownPending, "The Hub has not confirmed this tab's retirement"), retirementRetry
				}
				return teardownResult(teardownPending, "The Hub has not retired this tab"), retirementExcluded
			}
		}
	}
	if !svc.RegisteredBy().Matches(row.UserID) || svc.WorkerID != row.WorkerID {
		unlock()
		return teardownResult(teardownPending, "The Worker registration changed during tab retirement"), retirementExcluded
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
		return teardownResult(teardownPending, "The Worker is still closing this tab"), retirementRetry
	}
	defer func() {
		c.mu.Lock()
		delete(c.teardowns, key)
		c.mu.Unlock()
	}()

	params := db.SetTabTeardownPendingParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID, TabType: int64(tabType)}
	if err := svc.reserveOrdinaryTabTeardown(ctx, params, row); err != nil {
		unlock()
		return teardownResult(teardownFailed, err.Error()), retirementRetry
	}
	registry := svc.tabStartupRegistry(tabType)
	if registry != nil {
		release := registry.holdCloseAdmission(tabID)
		defer release()
	}
	unlock()

	recovering := row.TeardownPending
	if recovering {
		action = leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP
	}
	waitForProcess := func() error { return svc.joinRetiredTabProcess(ctx, tab, registry) }

	var result *leapmuxv1.CloseTabResponse
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		result = svc.closeAgentTabCommon(userID, tabID, action, waitForProcess)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		result = svc.closeTerminalTabCommon(userID, tabID, action, waitForProcess)
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS:
		result = svc.closePayloadTabCommon(userID, tabID, tabType, action)
	default:
		return teardownResult(teardownFailed, "The tab type cannot retire a resource"), retirementExcluded
	}
	if result.GetTeardownState() != teardownConfirmed {
		return result, retirementRetry
	}
	if proofKind == requireHubRetirement && tabType == leapmuxv1.TabType_TAB_TYPE_AGENT && svc.RetireNativeAgentTabs != nil {
		if err := svc.RetireNativeAgentTabs(ctx, tab); err != nil {
			result.TeardownState = teardownPending
			if result.GetFailureMessage() == "" {
				result.FailureMessage = "The Worker has not finished retiring the agent's transcript tabs"
			}
			return result, retirementRetry
		}
	}
	if changed, err := svc.Queries.FinishTabTeardown(ctx, db.FinishTabTeardownParams(params)); err != nil || changed != 1 {
		result.TeardownState = teardownFailed
		if result.GetFailureMessage() == "" {
			result.FailureMessage = "The Worker could not confirm tab cleanup"
			if err != nil {
				result.FailureDetail = err.Error()
			}
		}
		return result, retirementRetry
	}
	return result, retirementComplete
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
	result, _ := svc.closeRetiredTabIf(ctx, row.UserID, tab, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, nil, requirePublicationRejection)
	if result.GetTeardownState() != teardownConfirmed {
		return fmt.Errorf("cleanup for rejected tab %s is pending: %s", row.TabID, result.GetFailureMessage())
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
func (svc *Service) closeRetiredTabs(ctx context.Context, userID string, tabs []*leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction) []*leapmuxv1.CloseTabResponse {
	results := make([]*leapmuxv1.CloseTabResponse, len(tabs))
	if len(tabs) == 0 {
		return results
	}
	if len(tabs) == 1 {
		results[0] = svc.closeRetiredTab(ctx, userID, tabs[0], action)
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
		proofCtx, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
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
		if !proved[tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}] {
			results[i] = teardownResult(teardownPending, "The Hub has not confirmed this tab's retirement")
			continue
		}
		g.Go(func() error {
			res, _ := svc.closeRetiredTabWithPreproof(ctx, validatedOwner, tab, action, nil, requireHubRetirement, true)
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
	for i, result := range svc.closeRetiredTabs(ctx, owner, retireTabs, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP) {
		if result.GetTeardownState() != teardownConfirmed {
			pending = errors.Join(pending, fmt.Errorf("cleanup for tab %s is pending: %s", retireTabs[i].GetTabId(), result.GetFailureMessage()))
		}
	}
	return errors.Join(ctx.Err(), pending)
}
