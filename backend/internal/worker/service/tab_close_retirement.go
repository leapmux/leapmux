package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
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
