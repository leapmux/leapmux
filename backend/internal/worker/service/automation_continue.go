package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/inputwait"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// userInput is an input of the user that can change the Automation run of an agent. An answer to a prompt and a
// text in a terminal are no such input.
type userInput uint8

const (
	// userMessage is a message, a clear, or a compaction that the queue took.
	userMessage userInput = iota + 1
	// userGoal is a goal that the open program accepted.
	userGoal
	// userQueueAction is a resume, an advance, a retry, or a login recovery of a queue that holds an input. It
	// counts only after the end of the run.
	userQueueAction
	// userRestart is a restart of the agent. It counts only after the end of the run.
	userRestart
)

// runChange is what an input of the user changed in a run. The zero value means that nothing changed.
type runChange struct {
	runID, automationID string
	// continued says that the programs of the run were closed. Otherwise, a finished run with an open program works again,
	// or this was the first input of the user to a run that works.
	continued bool
}

// applyUserInput applies an input of the user to the run of agentID, in the write transaction that stores the
// input. It is the one place that decides what such an input does:
//
//   - No run: nothing.
//   - The run works: it has an input of the user, so it has no time limit, the cleanup leaves it alone, and the user
//     hears of the end of each agent (see isQuietEnd).
//   - The run ended: the same, and it works again from this transaction on. When its programs are closed or close now,
//     its queues get free also.
//   - The cleanup deletes the run: an error with the text for the user.
//
// The caller calls finishUserInput with the result after the transaction.
//
// The input of a subagent counts for the run of its root agent. It never continues a run whose programs are closed,
// because the program of the root cannot take it before that program has the subagent again. It still keeps the run
// from the cleanup.
func (svc *Service) applyUserInput(ctx context.Context, q *db.Queries, agentID string, input userInput) (runChange, error) {
	rootID, err := q.GetRootAgentID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return runChange{}, nil
	}
	if err != nil {
		return runChange{}, fmt.Errorf("find the root agent of an input: %w", err)
	}
	run, err := runOfTab(ctx, q, rootID)
	if err != nil || run == nil {
		return runChange{}, err
	}
	if svc.automations.claims.isClaimed(run.ID) {
		return runChange{}, &rpcStatusError{code: codes.FailedPrecondition, message: msgRunIsDeleted}
	}
	if (input == userQueueAction || input == userRestart) && !run.EndedAt.Valid {
		return runChange{}, nil
	}
	now := sqltime.SQLiteNullTimeOf(svc.Clock.Now())
	change := runChange{runID: run.ID, automationID: run.AutomationID}
	if !run.ReleasedAt.Valid {
		if run.UserInputAt.Valid && !run.EndedAt.Valid {
			return runChange{}, nil
		}
		if err := q.RecordUserInputOfRun(ctx, db.RecordUserInputOfRunParams{ID: run.ID, At: now}); err != nil {
			return runChange{}, fmt.Errorf("store the input of the user to a run: %w", err)
		}
		if run.EndedAt.Valid {
			if _, err := q.SetAutomationRunWorking(ctx, db.SetAutomationRunWorkingParams{ID: run.ID, Working: runWorking}); err != nil {
				return runChange{}, fmt.Errorf("store that a finished run works again: %w", err)
			}
		}
		return change, nil
	}
	if agentID != rootID {
		// No program starts, but the message waits in the queue of the subagent, so the cleanup must leave the run alone.
		return change, q.RecordUserInputOfRun(ctx, db.RecordUserInputOfRunParams{ID: run.ID, At: now})
	}
	if input == userGoal {
		return runChange{}, nil
	}
	changed, err := q.ContinueAutomationRun(ctx, db.ContinueAutomationRunParams{
		ID: run.ID, At: now, Working: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING,
		Deleting: leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_DELETING,
	})
	if err != nil || changed == 0 {
		return runChange{}, err
	}
	// The entry of a run that failed went with its end, and so does its snooze.
	change.continued = true
	return change, deleteRunSnooze(ctx, q, run)
}

// finishUserInput does what follows an input of the user to a run, after its transaction.
func (svc *Service) finishUserInput(change runChange) {
	if change.runID == "" {
		return
	}
	if change.continued {
		svc.finishContinuation(change.runID)
	} else {
		svc.publishAgentsOfRun(bgCtx(), change.runID)
	}
	svc.automations.publishRuns(change.automationID)
	svc.automations.noteRun(change.runID)
}

// countsAsUserMessage reports whether an input of this kind is a message, a clear, or a compaction. The other
// kinds answer a prompt.
func countsAsUserMessage(kind leapmuxv1.AgentInputKind) bool {
	return kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE ||
		kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT ||
		kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT
}

// enqueueForCaller queues an input of a call. An input of the user counts for the run of the agent (see
// applyUserInput). An input of an agent waits behind the pause of an ended run. With mustReach, the queue refuses
// it there, when it does not know the input yet. A repeated request changes nothing.
func (svc *Service) enqueueForCaller(ctx context.Context, caller channel.Caller, item inputqueue.NewItem, mustReach bool) (inputqueue.Snapshot, inputqueue.EnqueueReceipt, error) {
	var change runChange
	snapshot, receipt, err := svc.InputQueue.EnqueueForRun(ctx, item, func(tx *sql.Tx, added bool) (_ bool, err error) {
		q := svc.Queries.WithTx(tx)
		switch {
		case !added:
			return false, nil
		case len(caller.Agents) > 0:
			if !mustReach {
				return false, nil
			}
			return false, refuseUnreadMessage(ctx, q, item.AgentID)
		case !countsAsUserMessage(item.Kind):
			return false, nil
		}
		change, err = svc.applyUserInput(ctx, q, item.AgentID, userMessage)
		return svc.queueMayStart(change), err
	})
	if err == nil {
		svc.finishUserInput(change)
	}
	return snapshot, receipt, err
}

// refuseUnreadMessage refuses a message whose sender waits for the agent, when only the user can continue the run
// of that agent.
func refuseUnreadMessage(ctx context.Context, q *db.Queries, agentID string) error {
	rootID, err := q.GetRootAgentID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the root agent of a message: %w", err)
	}
	run, err := runOfTab(ctx, q, rootID)
	if err != nil || run == nil || !run.ReleasedAt.Valid {
		return err
	}
	return &rpcStatusError{code: codes.FailedPrecondition, message: inputwait.RunEndedText}
}

// actOnQueue lets act change the queue of agentID, and then applies this action of the user to the run of the
// agent. It returns the newest snapshot.
//
// The order matters: behind the pause RUN_ENDED, the queue only stores the outcome of the action, such as a retry
// of a failed input. So an action that the queue refuses continues no run. The action can deliver an input at
// once, so the look at the inputs comes before it.
func (svc *Service) actOnQueue(ctx context.Context, caller channel.Caller, agentID string, act func() (inputqueue.Snapshot, error)) (inputqueue.Snapshot, error) {
	before, err := svc.InputQueue.Snapshot(ctx, agentID)
	if err != nil {
		return before, err
	}
	snapshot, err := act()
	if err != nil || len(before.Items) == 0 {
		return snapshot, err
	}
	after, err := svc.applyUserAction(ctx, caller, agentID, userQueueAction)
	if err != nil || after == nil {
		return snapshot, err
	}
	return *after, nil
}

// applyUserAction applies an input that the queue does not hold to the run of agentID, and ends the pause of the
// queue when the run works again. Then it returns the new snapshot, and otherwise nil. It does nothing for a call
// of an agent.
func (svc *Service) applyUserAction(ctx context.Context, caller channel.Caller, agentID string, input userInput) (*inputqueue.Snapshot, error) {
	if len(caller.Agents) > 0 {
		return nil, nil
	}
	// The agent of a run belongs to it from its creation on, so an agent without a run needs no transaction.
	rootID, err := svc.Queries.GetRootAgentID(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if run, err := runOfTab(ctx, svc.Queries, rootID); err != nil || run == nil {
		return nil, err
	}
	var change runChange
	snapshot, err := svc.InputQueue.ContinueEndedRun(ctx, agentID, func(tx *sql.Tx) (_ bool, err error) {
		change, err = svc.applyUserInput(ctx, svc.Queries.WithTx(tx), agentID, input)
		return svc.queueMayStart(change), err
	})
	if err != nil {
		return nil, err
	}
	svc.finishUserInput(change)
	if !change.continued {
		return nil, nil
	}
	return &snapshot, nil
}

// queueMayStart reports whether the queue of an agent can end its pause in the transaction that continues its run.
// While the old programs of the run stop, the pause stays, and the end of the stop releases the queue. No message
// then reaches a program that ends.
func (svc *Service) queueMayStart(change runChange) bool {
	return change.continued && !svc.automations.stops.isRunning(change.runID)
}

// continueRunForRestart continues the ended run of an agent that the user restarts. The restart needs no input,
// because the user asks for the program itself.
func (svc *Service) continueRunForRestart(ctx context.Context, caller channel.Caller, agentID string) error {
	if _, err := svc.applyUserAction(ctx, caller, agentID, userRestart); err != nil {
		return err
	}
	return svc.refuseProgramStart(ctx, caller, agentID)
}

// awaitStopOfRun waits until no old program of the run of a tab stops any more.
func (svc *Service) awaitStopOfRun(ctx context.Context, tabID string) error {
	run, err := runOfTab(ctx, svc.Queries, tabID)
	if err != nil || run == nil {
		return err
	}
	return svc.automations.stops.wait(ctx, run.ID)
}

// finishContinuation releases every queue of a run that works again, it starts each creation of a tab that stopped in
// the middle, and it publishes the state of each agent of the run. Each release tells the engine about the run. While
// the programs of the run stop, it releases nothing, and the end of the stop calls it again. The run works already, so
// a fault here stops nothing: the next look of the engine at the run repeats the release.
func (svc *Service) finishContinuation(runID string) {
	if err := svc.releaseQueuesOfRun(bgCtx(), runID); err != nil {
		slog.Warn("release the queues of a continued run failed", "run_id", runID, "error", err)
	}
	svc.TriggerTabCreationRecovery()
	svc.publishAgentsOfRun(bgCtx(), runID)
}
