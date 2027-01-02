package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The Worker stopped, and every program with it. These functions run once at its next start, between RestoreState and
// the first loop that starts a program or a queue. They cover the runs of every owner, because a Worker learns its
// present owner only from its Hub.

// noteTasksAtStop remembers each agent whose task in the background the stop interrupted. RestoreState calls it in the
// transaction that marks these tasks, because a task leaves no other trace: a queue without an input gets no pause for
// it.
func (e *AutomationEngine) noteTasksAtStop(ctx context.Context, q *db.Queries) error {
	agents, err := q.ListAgentsWithWorkingBackgroundTasks(ctx, db.ListAgentsWithWorkingBackgroundTasksParams{
		PendingStatus: leapmuxv1.BackgroundTaskStatus(bgtask.StatusPending), RunningStatus: leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
	})
	if err != nil {
		return fmt.Errorf("list the agents with a task in the background: %w", err)
	}
	e.tasksAtStop = agents
	return nil
}

// decideAfterRestart decides about each run whose programs were open. A run goes on when it did nothing yet, or when
// nothing worked and an input waits. Every other one ends (see endAfterRestart). Then it pauses the queues of each ended
// run that do not have their pause yet, also of one whose end the stop interrupted. A fault leaves one run as it is, and
// the other ones still get their decision.
func (e *AutomationEngine) decideAfterRestart(ctx context.Context) error {
	tasks := e.tasksAtStop
	e.tasksAtStop = nil
	runs, err := e.svc.Queries.ListOpenRuns(ctx)
	if err != nil {
		return fmt.Errorf("list the Automation runs with an open program: %w", err)
	}
	var errs error
	for i := range runs {
		run := &runs[i]
		end, ends, err := e.endAfterRestart(ctx, run, tasks)
		if err == nil && ends {
			err = e.storeEndAfterRestart(ctx, run, end)
		}
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("decide about the Automation run %s: %w", run.ID, err))
		}
	}
	owner := leapmuxv1.AgentInputQueuePauseOwner_AGENT_INPUT_QUEUE_PAUSE_OWNER_RUN_ENDED
	halfEnded, err := e.svc.Queries.ListEndedRunsToHold(ctx, db.ListEndedRunsToHoldParams{RunEnded: &owner, Kinds: []int64{
		int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION),
		int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT),
		int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR),
	}})
	if err != nil {
		return errors.Join(errs, fmt.Errorf("list the ended Automation runs without their last step: %w", err))
	}
	for i := range halfEnded {
		agents, err := e.svc.Queries.ListOpenAgentIDsOfRun(ctx, halfEnded[i].ID)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("list the agents of an ended run: %w", err))
			continue
		}
		e.holdQueues(ctx, &halfEnded[i], agents)
	}
	return errs
}

// endAfterRestart decides whether a run ends because of the stop, and how. The first input decides, and not the status:
//
//  1. The run ended before: its program is gone, so only its queues get their pause.
//  2. The first input was on its way: the agent can have done half of its work, so LeapMux does not repeat it.
//  3. No agent of the run took an input, and the user wrote nothing: the run did nothing yet, and it goes on.
//  4. An agent of the run worked at the stop: the run was interrupted. This holds also when the program of the own agent
//     ended by itself and the engine did not store it any more. A stop of the machine ends the Worker and each program at the
//     same moment, and nobody can tell this from a crash afterwards.
//  5. Otherwise, the state of the run decides. An input that waits lets the run go on, and so does the pause of an end that
//     the user continued.
//
// While the queue of an agent still has this pause, its old program did its work for the ended part of the run. So this
// work does not count.
func (e *AutomationEngine) endAfterRestart(ctx context.Context, run *db.AutomationRun, tasks []string) (end runEnd, ends bool, err error) {
	if run.EndedAt.Valid {
		return runEnd{}, true, nil
	}
	if run.TerminalID != "" {
		if run.Status == runWorking {
			return endOf(runEndsNow(runInterrupted, "LeapMux restarted while the terminal command ran.")), true, nil
		}
		// The durable terminal creation knows whether it claimed the command.
		return runEnd{}, false, nil
	}
	agents, err := e.svc.Queries.ListOpenAgentIDsOfRun(ctx, run.ID)
	if err != nil {
		return runEnd{}, false, fmt.Errorf("list its agents: %w", err)
	}
	worked, tookInput := false, run.UserInputAt.Valid
	for _, agentID := range agents {
		queue, err := e.svc.InputQueue.Snapshot(ctx, agentID)
		if err != nil {
			return runEnd{}, false, fmt.Errorf("read the queue of agent %s: %w", agentID, err)
		}
		if queue.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED {
			continue
		}
		for i := range queue.Items {
			if queue.Items[i].ID == run.InputID && queue.Items[i].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN {
				return interruptedByRestart(), true, nil
			}
		}
		worked = worked || slices.Contains(tasks, agentID) ||
			queue.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_WORKER_RESTARTED ||
			queue.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN ||
			agentID == run.AgentID && queue.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
		if _, err := e.svc.Queries.GetLastAcceptedInput(ctx, agentID); err == nil {
			tookInput = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return runEnd{}, false, fmt.Errorf("look for an input of agent %s: %w", agentID, err)
		}
	}
	if !tookInput {
		return runEnd{}, false, nil
	}
	if worked {
		return interruptedByRestart(), true, nil
	}
	state, err := e.svc.readRunState(ctx, run)
	return endOf(state), state.kind == runIsOver, err
}

func interruptedByRestart() runEnd {
	return endOf(runEndsNow(runInterrupted, "LeapMux restarted while the agent worked."))
}

// storeEndAfterRestart is endRun without a program. decideAfterRestart pauses the queues afterwards.
func (e *AutomationEngine) storeEndAfterRestart(ctx context.Context, run *db.AutomationRun, end runEnd) error {
	// No program is left to stop, so no stop begins, and no end of one releases a queue or a creation too early.
	ending := &runEnding{engine: e, run: *run, end: end, at: e.svc.Clock.Now()}
	if err := e.svc.inTransaction(ctx, func(tx *sql.Tx) error { return ending.store(ctx, tx) }); err != nil {
		return fmt.Errorf("store the end of the run: %w", err)
	}
	if ending.givesAlert() {
		e.svc.acknowledgeTabAttention(ctx, runTabType(run), run.TabID)
	}
	// The result needs Git, and the start of the Worker does not wait for it.
	e.start(func() { e.storeResult(run) })
	return nil
}

// WatchAutomationRuns lets the engine look at the runs from now on. See watchRuns.
func (svc *Service) WatchAutomationRuns(ctx context.Context) {
	if err := svc.automations.watchRuns(ctx); err != nil {
		slog.Error("look at the Automation runs after a restart failed", "error", err)
	}
}

// DecideRunsAfterRestart decides about each Automation run that the stop of the Worker met. See decideAfterRestart.
func (svc *Service) DecideRunsAfterRestart(ctx context.Context) {
	if err := svc.automations.decideAfterRestart(ctx); err != nil {
		slog.Error("decide about the Automation runs after a restart failed", "error", err)
	}
}
