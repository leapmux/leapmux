package service

import (
	"context"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// passRunOn lets the Automation run of an agent follow a failover, in the transaction that moves everything else of the
// agent. The replacement of the own agent becomes the own one.
//
// A failover by the user counts as a restart by the user, because both ask for a program. So an ended run continues. The
// stored creation of the replacement says who asked, also after a restart of the Worker.
func (svc *Service) passRunOn(ctx context.Context, q *db.Queries, owner userid.UserID, row db.AgentFailover) (runChange, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return runChange{}, errFailoverOwnerChanged
	}
	run, err := runOfTab(ctx, q, row.OldAgentID)
	if err != nil || run == nil {
		return runChange{}, err
	}
	if run.AgentID == row.OldAgentID {
		replacement := channel.CallingAgent{ID: row.NewAgentID, Provider: leapmuxv1.AgentProvider(row.TargetProvider)}
		if err := replaceOwnAgent(ctx, q, run, replacement); err != nil {
			return runChange{}, err
		}
	}
	creation, err := q.GetTabCreation(ctx, db.GetTabCreationParams{UserID: ownerID, WorkerID: row.WorkerID, TabID: row.NewAgentID})
	if err != nil {
		return runChange{}, fmt.Errorf("read the creation of a replacement: %w", err)
	}
	inputs, err := decodeCreationRecoveryInputs(creation.RuntimePayload)
	if err != nil {
		return runChange{}, err
	}
	if len(inputs.Agents) > 0 {
		return runChange{runID: run.ID, automationID: run.AutomationID}, nil
	}
	change, err := svc.applyUserInput(ctx, q, row.NewAgentID, userRestart)
	change.runID, change.automationID = run.ID, run.AutomationID
	return change, err
}

// finishPassingRunOn does what follows passRunOn after the commit.
//
// The programs of the run can have closed while the replacement started, and an agent does not continue a run. So the
// program of the replacement closes also.
func (svc *Service) finishPassingRunOn(ctx context.Context, row db.AgentFailover, change runChange) {
	if change.runID == "" {
		return
	}
	svc.automations.notes.joinsRun(row.NewAgentID)
	if err := svc.checkProgramStart(ctx, row.NewAgentID); errors.Is(err, errRunMayNotStart) && !change.continued {
		if run, err := svc.Queries.GetAutomationRun(ctx, change.runID); err == nil {
			svc.automations.holdQueues(ctx, &run, []string{row.NewAgentID})
		}
		svc.Agents.StopAgent(row.NewAgentID)
	}
	svc.finishUserInput(change)
}
