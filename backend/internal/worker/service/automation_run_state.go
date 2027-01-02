package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// runStateKind says what a run does now.
type runStateKind uint8

const (
	// runStays: a program of the run starts, or LeapMux replaces it. The state stays until the new program runs.
	runStays runStateKind = iota + 1
	// runGoesOn: at least one agent works, or an input will make it work.
	runGoesOn
	// runAsks: no agent works, and at least one waits for an answer of the user.
	runAsks
	// runHeld: no agent works, and the user paused the queue of the own agent with an input in it.
	runHeld
	// runIsOver: nothing works, and nothing waits.
	runIsOver
)

// runState is what the engine reads about a run.
type runState struct {
	kind runStateKind
	// asking has the agents and the subagents with an open question, with runAsks.
	asking []string
	// heldByEnd: the queue of an agent still has the pause RUN_ENDED, although the run goes on. The engine releases it.
	heldByEnd bool

	// The members below come with runIsOver.

	status leapmuxv1.AutomationRunStatus
	// failure says why the run failed.
	failure string
	// settles: the state counts only when it still holds after settleTime, because a second turn can follow at once.
	settles bool
	// ofNewInput: an input that the queue still holds caused this end. So a run that ended before worked again.
	ofNewInput bool
	// noProgram: the own agent of the run has no open program, so nothing can wake the run up.
	noProgram   bool
	commandExit sql.NullInt64
}

// sameAs reports whether the run does the same as before. The agents that ask can change meanwhile.
func (s runState) sameAs(other runState) bool {
	return s.kind == other.kind && s.status == other.status
}

// waitsForUser reports whether the run goes on only after the user does something.
func (s runState) waitsForUser() bool { return s.kind == runAsks || s.kind == runHeld }

// bringsBack reports whether an ended run with an open program works again in this state: an agent works or asks, or an
// input came and did not arrive.
func (s runState) bringsBack() bool {
	return s.kind == runGoesOn || s.waitsForUser() || s.ofNewInput
}

// runEndsNow is the state of a run that is over from this moment on.
func runEndsNow(status leapmuxv1.AutomationRunStatus, failure string) runState {
	return runState{kind: runIsOver, status: status, failure: failure}
}

const (
	runFailed      = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FAILED
	runStopped     = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STOPPED
	runInterrupted = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_INTERRUPTED
	runFinished    = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FINISHED
	runWorking     = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING
	runStarting    = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING
)

// runAgentWork is what decides the state of a run about one of its agents.
type runAgentWork struct {
	// asking has this agent and its subagents with an open question, also one at the start of its program. Nothing else
	// about the agent counts then, because it goes on only after the answer.
	asking []string
	// works: a turn, a task in the background, a goal that is active, or an input that the queue will deliver, such as a
	// planned retry and a message for later.
	works bool
	// starts: a program starts, or LeapMux replaces the present one.
	starts bool
	// hasProgram: a program runs that no exit ends now.
	hasProgram bool
	queue      inputqueue.Snapshot
}

// readRunAgent reads what an agent of a run does now. The caller resolves a subagent to its root agent.
func (svc *Service) readRunAgent(ctx context.Context, row *db.Agent) (runAgentWork, error) {
	queue, restarting, err := svc.InputQueue.SnapshotWithRestart(ctx, row.ID)
	if err != nil {
		return runAgentWork{}, fmt.Errorf("read the queue of agent %s: %w", row.ID, err)
	}
	startup, _ := svc.AgentStartup.readSnapshot(row.ID)
	work := runAgentWork{
		asking:     svc.Output.agentsAwaitingUser(row.ID),
		starts:     restarting || startup.status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTING,
		hasProgram: svc.Agents.AgentAlive(row.ID),
		queue:      queue,
	}
	if startup.startupPrompt != nil {
		work.asking = append(work.asking, row.ID)
	}
	activity, _ := svc.Output.agentActivityWithRowsCtx(ctx, row.ID, row.ID)
	goal := svc.Output.GoalSnapshotFrom(GoalColumnsOfAgent(*row)).Goal
	work.works = activity.Working() ||
		agent.GoalStatus(goal.GetStatus()) == agent.GoalStatusActive ||
		queueWorks(queue, queue.Paused && !work.starts)
	if !work.works && len(work.asking) == 0 {
		// A question that does not block its turn. The agent works on, so only an agent that does nothing waits for it.
		asks, err := svc.Output.HasPendingControlRequests(ctx, row.ID)
		if err != nil {
			return runAgentWork{}, fmt.Errorf("read the questions of agent %s: %w", row.ID, err)
		}
		if asks {
			work.asking = []string{row.ID}
		}
	}
	return work, nil
}

// queueWorks reports whether a queue makes its agent work without the user: a turn runs, or the queue will deliver an
// input, also one for later. isHeld says that a pause holds the queue. This is the one rule for it: the state of a run, the
// notes, and the transaction of an end all ask it.
//
// The first input decides. One that failed stays there until the user does something, and nothing behind it arrives.
func queueWorks(queue inputqueue.Snapshot, isHeld bool) bool {
	return queue.ActiveTurn || !isHeld && len(queue.Items) > 0 && !waitsForRetry(firstInput(queue))
}

// firstInput returns the input that the queue delivers next. An input that awaits its echo is delivered already, so it is
// the first one only when no other one is there. The queue has at least one input.
func firstInput(queue inputqueue.Snapshot) inputqueue.SnapshotItem {
	return queue.Items[max(queue.HeadIndex(), 0)]
}

// waitsForRetry reports whether an input failed, or whether nobody knows if it arrived.
func waitsForRetry(input inputqueue.SnapshotItem) bool {
	return input.State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED ||
		input.State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN
}

// readRunState decides what a run does now. It asks each agent for itself first, and then the first case that holds
// counts:
//
//  1. The own agent is closed or archived: stopped.
//  2. An agent still has the pause of the end: the run goes on. The user continued it, and its old programs still stop,
//     or the Worker stopped before it released the queue. Only this pause says so, because the input of the user can wait
//     at another agent, or it can be a restart.
//  3. Its program did not start: failed.
//  4. A program starts, or LeapMux replaces it: the state stays.
//  5. Its program ended, or a new start failed: failed.
//  6. Its queue holds an input that did not arrive, or that waits because somebody interrupted the turn: see
//     undeliveredInputState.
//  7. An agent works: the run goes on.
//  8. An agent waits for an answer: so does the run.
//  9. The user paused the queue of the own agent with an input: the run is held.
//  10. Otherwise, the turn of the last input of the own agent decides.
//
// Only the own agent can make a run fail. The state of a run that does not have the tab of its agent yet stays.
func (svc *Service) readRunState(ctx context.Context, run *db.AutomationRun) (runState, error) {
	if run.TerminalID != "" {
		return svc.readTerminalRun(ctx, run)
	}
	own, err := svc.getAgentByID(ctx, run.AgentID)
	if errors.Is(err, sql.ErrNoRows) && run.Status == runStarting {
		return runState{kind: runStays}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return runState{}, fmt.Errorf("read the agent of a run: %w", err)
	}
	if err != nil || own.ClosedAt.Valid || own.WorkspaceArchived {
		state := runEndsNow(runStopped, "")
		state.noProgram = true
		return state, nil
	}
	owner := leapmuxv1.AgentInputQueuePauseOwner_AGENT_INPUT_QUEUE_PAUSE_OWNER_RUN_ENDED
	held, err := svc.Queries.ListHeldAgentsOfRun(ctx, db.ListHeldAgentsOfRunParams{RunID: run.ID, RunEnded: &owner})
	if err != nil {
		return runState{}, fmt.Errorf("list the held queues of a run: %w", err)
	}
	if len(held) > 0 {
		return runState{kind: runGoesOn, heldByEnd: true}, nil
	}
	if svc.agentStartupFailed(&own) {
		startup, _ := svc.AgentStartup.readSnapshot(own.ID)
		state := runEndsNow(runFailed, cmp.Or(startup.startupError, own.StartupError))
		state.noProgram = true
		return state, nil
	}
	work, err := svc.readRunAgent(ctx, &own)
	if err != nil {
		return runState{}, err
	}
	if len(work.asking) == 0 {
		programEnd := svc.automations.notes.programEnd(own.ID) // After the queue, see agentNotes.programEnds.
		switch {
		case work.starts:
			return runState{kind: runStays}, nil
		case !work.hasProgram && !work.works && programEnd != "":
			state := runEndsNow(runFailed, programEnd)
			state.noProgram = true
			return state, nil
		}
		if state, ends := undeliveredInputState(work.queue); ends && (work.queue.Paused || !work.works) {
			return state, nil
		}
	}
	agents, err := svc.agentsOfRun(ctx, run.ID)
	if err != nil {
		return runState{}, err
	}
	works, asking := work.works && len(work.asking) == 0, work.asking
	for i := range agents {
		if agents[i].ID == own.ID {
			continue
		}
		other, err := svc.readRunAgent(ctx, &agents[i])
		if err != nil {
			return runState{}, err
		}
		works = works || other.works && len(other.asking) == 0
		asking = append(asking, other.asking...)
	}
	switch {
	case works:
		return runState{kind: runGoesOn}, nil
	case len(asking) > 0:
		return runState{kind: runAsks, asking: asking}, nil
	case work.queue.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL && len(work.queue.Items) > 0:
		return runState{kind: runHeld}, nil
	}
	state, err := svc.lastTurnState(ctx, own.ID)
	state.noProgram = !work.hasProgram
	return state, err
}

// undeliveredInputState is the end of a run whose own agent has an input that does not arrive. The first input of the queue
// decides, also without a pause: the user can have continued the run behind an input that failed. When the first input
// only waits, the reason of the pause decides. A pause of the user is no end then, and an empty queue is none either: the
// last turn decides.
func undeliveredInputState(queue inputqueue.Snapshot) (state runState, ends bool) {
	if len(queue.Items) == 0 {
		return runState{}, false
	}
	switch first := firstInput(queue); first.State {
	case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED:
		state = runEndsNow(runFailed, cmp.Or(first.Error, didNotArriveText))
	case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN:
		state = runEndsNow(runInterrupted, cmp.Or(first.Error, perhapsArrivedText))
	default:
		state = stateOfPause(queue)
	}
	state.ofNewInput = true
	return state, state.kind == runIsOver
}

// Why a run ended whose input did not arrive, when the input does not say it.
const (
	didNotArriveText   = "An input did not reach the agent."
	perhapsArrivedText = "LeapMux cannot tell whether an input reached the agent."
)

// stateOfPause is the end of a run because LeapMux or an interrupt paused the queue before an input that waits. It returns
// the zero value without such a pause.
func stateOfPause(queue inputqueue.Snapshot) runState {
	switch queue.PauseReason {
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED:
		return runEndsNow(runFailed, cmp.Or(firstInputError(queue), didNotArriveText))
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_WORKER_RESTARTED:
		return runEndsNow(runInterrupted, cmp.Or(firstInputError(queue), perhapsArrivedText))
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED:
		return runEndsNow(runStopped, "")
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL,
		// readRunState handles this pause before.
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED:
	}
	return runState{}
}

func firstInputError(queue inputqueue.Snapshot) string {
	for i := range queue.Items {
		if queue.Items[i].Error != "" {
			return queue.Items[i].Error
		}
	}
	return ""
}

// lastTurnState is the end of a run in which nothing works or waits. The last input that the own agent took decides,
// from whomever it came. An input without a known outcome counts as finished, because several programs report none.
func (svc *Service) lastTurnState(ctx context.Context, agentID string) (runState, error) {
	state := runState{kind: runIsOver, status: runFinished, settles: true}
	inputID, err := svc.Queries.GetLastAcceptedInput(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("read the last input of the agent of a run: %w", err)
	}
	accepted, err := svc.inputOutcome(ctx, agentID, inputID)
	if err != nil {
		return state, fmt.Errorf("read the outcome of the last input of a run: %w", err)
	}
	switch accepted.Reply.GetOutcome() {
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED:
		state.status, state.failure = runFailed, "The last turn of the agent failed."
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED:
		state.status = runStopped
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNSPECIFIED,
		leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
		leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED:
	}
	return state, nil
}

// agentsOfRun returns the open agents of a run: its own agent, and each agent on this Worker that has it among its
// openers. An agent on another machine goes on by itself.
func (svc *Service) agentsOfRun(ctx context.Context, runID string) ([]db.Agent, error) {
	ids, err := svc.Queries.ListOpenAgentIDsOfRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("list the agents of a run: %w", err)
	}
	agents := make([]db.Agent, 0, len(ids))
	for _, id := range ids {
		row, err := svc.getAgentByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || err == nil && row.ClosedAt.Valid {
			continue // It closed since the list.
		}
		if err != nil {
			return nil, fmt.Errorf("read agent %s of a run: %w", id, err)
		}
		agents = append(agents, row)
	}
	return agents, nil
}
