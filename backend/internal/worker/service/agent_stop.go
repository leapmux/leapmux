package service

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
)

var errStopTargetChanged = errors.New("the stopped turn no longer owns the process")

// interruptOutcome says what a stop did to the agent.
type interruptOutcome uint8

const (
	// interruptDelivered: the program got the stop. Its turn ends when the program reports the end.
	interruptDelivered interruptOutcome = iota + 1
	// interruptReplaced: the program ignored an earlier stop, so a new process took its place. The turn is
	// over, and the agent has an open program.
	interruptReplaced
)

const childInterruptRefusal = "this subagent cannot be interrupted"

// interruptAgentTurn stops the turn of an agent, or of a subagent inside the program of its owner. The
// error of an agent without a program is agent.ErrAgentNotFound.
//
// The row read runs first, and the two halves of opening a stop follow it in
// the order each branch can supply them. A ROOT publishes the stop before it
// closes the queue, so no write stands between the press and the indicator
// stopping. A CHILD closes its queue first, because the id its stop publishes
// against is the OWNER's, which only the registry row below states.
//
// An agent that closed, one without a row, and a child whose provider supports
// no stop open neither half.
func (svc *Service) interruptAgentTurn(ctx context.Context, agentID string) (interruptOutcome, error) {
	dbAgent, err := svc.Queries.GetAgentByID(ctx, agentID)
	if err != nil {
		return 0, &rpcStatusError{code: codes.NotFound, message: "agent not found", cause: err}
	}
	finish, err := svc.admitAgentMutation(ctx, dbAgent)
	if err != nil {
		return 0, err
	}
	defer finish()
	if dbAgent.ParentAgentID.Valid {
		return svc.interruptChildTurn(ctx, dbAgent)
	}
	target, _ := svc.Agents.CaptureStopTarget(agentID)
	stop := svc.Output.NoteAgentStopRequested(agentID, agentID)
	// The escalation branch is the second press, for a provider that has
	// PROVEN its own stop signal ineffective -- the running agent states
	// that fact through the Manager's escalation probe, the same
	// capability discovery steering uses, so no provider enum appears
	// here. Only then may this press replace the process instead of
	// signalling it. No pauseInputQueueForStop on this branch: the first
	// press already set that pause, and the planned-restart guard inside
	// the force stop owns the restart window.
	if target.EscalationReady() {
		if err := svc.forceStopAgentTurn(dbAgent, target, stop); err != nil {
			stop.Failed()
			slog.Warn("forced stop failed", "agent_id", agentID, "error", err)
			return 0, &rpcStatusError{code: codes.FailedPrecondition, message: "failed to interrupt the agent process; press Interrupt again", cause: err}
		}
		stop.Delivered(target)
		return interruptReplaced, nil
	}
	svc.pauseInputQueueForStop(agentID)
	if err := target.Interrupt(stop.Context()); err != nil {
		stop.Failed()
		slog.Warn("interrupt failed", "agent_id", agentID, "error", err)
		return 0, err
	}
	stop.Delivered(target)
	stop.SettleIdleRootStop()
	return interruptDelivered, nil
}

// interruptChildTurn resolves the registry row of a child agent, and then
// interrupts the child conversation inside the owner process via ChildInterrupter.
func (svc *Service) interruptChildTurn(ctx context.Context, child db.Agent) (interruptOutcome, error) {
	if !svc.Agents.Registry().Plugin(child.AgentProvider).ChildCapabilities(parseOptions(child.Options)).AcceptsInterrupt {
		return 0, withStatus(codes.FailedPrecondition, errors.New(childInterruptRefusal))
	}
	svc.pauseInputQueueForStop(child.ID)
	// Resolve the registry row and check that the owner runs before
	// calling InterruptChild: an owner without a program has nothing to
	// interrupt, and its error differs from the one of a missing child.
	row, err := svc.resolveChildRegistryRow(ctx, child.ID, childInterruptRefusal)
	if err != nil {
		return 0, err
	}
	target, err := svc.Agents.CaptureStopTarget(row.OwnerAgentID)
	if err != nil {
		return 0, err
	}
	stop := svc.Output.NoteAgentStopRequested(child.ID, row.OwnerAgentID)
	if err := target.InterruptChild(row.RowKey, stop.Context()); err != nil {
		stop.Failed()
		slog.Warn("interrupt child failed", "agent_id", child.ID, "error", err)
		return 0, err
	}
	stop.Delivered(target)
	stop.SettleIdleStop()
	return interruptDelivered, nil
}

type forceStopResult struct {
	done chan struct{}
	err  error
}

type forceStopOwner struct {
	target agent.StopTarget
	scope  *activityScope
}

// forceStopAgentTurn shares the actual result of one process replacement.
// A captured target prevents an old stop from replacing a newer process or turn.
func (svc *Service) forceStopAgentTurn(dbAgent db.Agent, target agent.StopTarget, stop *agentStopRequest) error {
	result := &forceStopResult{done: make(chan struct{})}
	owner := forceStopOwner{target: target, scope: stop.scope}
	actual, inFlight := svc.forceStops.LoadOrStore(owner, result)
	if inFlight {
		other := actual.(*forceStopResult)
		<-other.done
		return other.err
	}
	defer func() {
		close(result.done)
		svc.forceStops.CompareAndDelete(owner, result)
	}()
	current := func() bool { return target.IsCurrent() && stop.IsCurrent() }
	resumeSessionID, err := svc.restartAgentPreservingSession(dbAgent, storedRestartOptions, forcedStopMessages, restartTurnEndPending, current, nil)
	if errors.Is(err, errStopTargetChanged) {
		return nil
	}
	result.err = err
	if err != nil {
		return err
	}
	slog.Info("agent force-stopped by replacement", "agent_id", dbAgent.ID, "resume_session_id", resumeSessionID)
	return nil
}
