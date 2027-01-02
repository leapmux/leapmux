package service

import (
	"context"
	"database/sql"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// agentBinding tells whether a BROWSER or COMPUTER tab can belong to an agent now.
type agentBinding int

const (
	agentBindable agentBinding = iota
	// agentElsewhere means that this Worker has no row of the agent. Another Worker can
	// host it.
	agentElsewhere
	agentInFailover
	agentClosed
	agentClosing
)

// readAgentBinding runs inside the transaction that writes the binding. A pending
// failover refuses new bindings before it lists the tabs of the agent. Without that
// order, the failover can miss a new binding, and nothing moves it later.
func (svc *Service) readAgentBinding(ctx context.Context, q *db.Queries, userID userid.UserID, agentID string) (agentBinding, db.Agent, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return agentElsewhere, db.Agent{}, errCreationOwnerMissing
	}
	if svc.HubAuthorityID != "" {
		_, err := q.FindActiveAgentFailoverForAttempt(ctx, db.FindActiveAgentFailoverForAttemptParams{
			OwnerUserID: owner, WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID, AgentID: agentID,
		})
		if err == nil {
			return agentInFailover, db.Agent{}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return agentElsewhere, db.Agent{}, err
		}
	}
	row, err := q.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return agentElsewhere, db.Agent{}, nil
	}
	if err != nil {
		return agentElsewhere, db.Agent{}, err
	}
	if row.ClosedAt.Valid || row.ReplacedByAgentID != "" {
		return agentClosed, row, nil
	}
	creation, err := q.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner, WorkerID: svc.WorkerID, TabID: agentID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return agentElsewhere, db.Agent{}, err
	}
	if err == nil && creation.TabType == int64(leapmuxv1.TabType_TAB_TYPE_AGENT) && creation.TeardownPending {
		return agentClosing, row, nil
	}
	return agentBindable, row, nil
}
