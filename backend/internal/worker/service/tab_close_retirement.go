package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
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
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACT:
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
func (svc *Service) applyTabCloseEffects(ctx context.Context, key ownedTabKey, retirement tabCloseRetirement) {
	svc.TabStatuses.forgetClosed(key)
	if key.tabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
		svc.Output.CleanupChildAgents(retirement.Descendants)
		for _, id := range retirement.Descendants {
			svc.TabStatuses.forgetClosed(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, id, key.userID))
		}
		for _, id := range retirement.ClosedAgentIDs {
			svc.Output.ForgetAgentGenerationState(id)
			if err := svc.InputQueue.RetireAgent(ctx, id); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
				slog.Warn("retire the input queue of a closed agent failed", "agent_id", id, "error", err)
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
	if svc.readTabCreationIdentityFn != nil {
		return svc.readTabCreationIdentityFn(ctx, key)
	}
	return svc.Queries.GetTabCreation(ctx, key)
}

func (svc *Service) closeRetiredTab(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy) *leapmuxv1.CloseTabResponse {
	return svc.closeRetiredTabIf(ctx, userID, tab, action, linkPolicy, nil)
}

// closeRetiredTabIf admits teardown under the same key lock as creation. It
// joins startup and process effects after releasing the lock for finalizers.
func (svc *Service) closeRetiredTabIf(ctx context.Context, userID string, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction, linkPolicy worktreeLinkPolicy, stillCurrent func() bool) *leapmuxv1.CloseTabResponse {
	owner := svc.RegisteredBy()
	if !owner.Matches(userID) || svc.CheckTabRetirement == nil {
		return teardownResult(teardownPending, "The Worker could not verify tab retirement")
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
		return teardownResult(teardownPending, "The Worker could not verify the tab's registered identity")
	}
	if err != nil {
		unlock()
		return teardownResult(teardownFailed, err.Error())
	}
	if (stillCurrent != nil && !stillCurrent()) || row.State == creationCancelRequested {
		unlock()
		return teardownResult(teardownPending, "The tab has a pending lifecycle operation")
	}
	proofs, err := svc.CheckTabRetirement(ctx, []*leapmuxv1.TabIdent{tab})
	if err != nil {
		unlock()
		return teardownResult(teardownPending, "The Worker could not verify tab retirement")
	}
	if !slices.ContainsFunc(proofs, func(proof *leapmuxv1.TabIdent) bool { return proto.Equal(proof, tab) }) {
		unlock()
		return teardownResult(teardownPending, "The Hub has not retired this tab")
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
		return teardownResult(teardownPending, "The Worker is still closing this tab")
	}
	defer func() {
		c.mu.Lock()
		delete(c.teardowns, key)
		c.mu.Unlock()
	}()

	params := db.SetTabTeardownPendingParams{UserID: userID, WorkerID: svc.WorkerID, TabID: tabID, TabType: int64(tabType)}
	if _, err := svc.Queries.SetTabTeardownPending(ctx, params); err != nil {
		unlock()
		return teardownResult(teardownFailed, err.Error())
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
		result = svc.closeAgentTabCommon(userID, tabID, action, linkPolicy, waitForProcess)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		result = svc.closeTerminalTabCommon(userID, tabID, action, linkPolicy, waitForProcess)
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE:
		result = svc.closePayloadTabCommon(userID, tabID, tabType, action, linkPolicy)
	default:
		return teardownResult(teardownFailed, "The tab type cannot retire a resource")
	}
	if result.GetTeardownState() != teardownConfirmed {
		return result
	}
	if tabType == leapmuxv1.TabType_TAB_TYPE_AGENT && svc.RetireNativeAgentTabs != nil {
		if err := svc.RetireNativeAgentTabs(ctx, tab); err != nil {
			return teardownResult(teardownPending, "The Worker has not finished retiring the agent's transcript tabs")
		}
	}
	if _, err := svc.Queries.FinishTabTeardown(ctx, db.FinishTabTeardownParams(params)); err != nil {
		return teardownResult(teardownFailed, err.Error())
	}
	return result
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
	if err := registry.waitForFinishedContext(ctx, entry); err != nil {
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
	for _, row := range rows {
		tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType(row.TabType), TabId: row.TabID}
		result := svc.closeRetiredTab(ctx, owner, tab, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, dropWorktreeLink)
		if result.GetTeardownState() != teardownConfirmed {
			pending = errors.Join(pending, fmt.Errorf("cleanup for tab %s is pending: %s", row.TabID, result.GetFailureMessage()))
		}
	}
	return errors.Join(ctx.Err(), pending)
}
