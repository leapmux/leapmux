package cmd

import (
	"fmt"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/inputwait"
)

// inputDeliveryState says what happens to a message after the Worker has it.
// It is the JSON field "delivery" of each command that queues an input.
type inputDeliveryState string

const (
	// inputDelivered: the agent has the message, or it gets it now.
	inputDelivered inputDeliveryState = "delivered"
	// inputWaitsForUser: the run of the agent ended, and only the user can continue it.
	inputWaitsForUser inputDeliveryState = "waits_for_user"
	// inputWaitsForResume: a pause holds the queue.
	inputWaitsForResume inputDeliveryState = "waits_for_resume"
	// inputWaitsForTime: the time of the message is in the future.
	inputWaitsForTime inputDeliveryState = "waits_for_time"
	// inputWaitsForQueue: the first input of the queue holds all of it, without a pause.
	inputWaitsForQueue inputDeliveryState = "waits_for_queue"
	// inputWaitsForStart: nothing comes before the message, and the agent still starts.
	inputWaitsForStart inputDeliveryState = "waits_for_start"
	// inputWaitsForTurn: a turn, a task in the background, or another input comes first.
	inputWaitsForTurn inputDeliveryState = "waits_for_turn"
)

// inputDelivery says what happens to the input inputID of the agent agentID, and
// why it waits. queue and acceptedSeq come from the answer of the Worker. hint is
// the text for a person, with the command that brings the message to the agent
// earlier. It is empty for a delivered message.
//
// The state is empty when neither the queue nor the transcript has the input,
// such as after somebody removed it.
//
// The order of the cases matters: a pause also holds a message with a later
// time, and a time also holds a message behind a failed one.
func inputDelivery(agentID string, queue *leapmuxv1.AgentInputQueueSnapshot, acceptedSeq int64, inputID string, now time.Time) (state inputDeliveryState, hint string) {
	if acceptedSeq > 0 {
		return inputDelivered, ""
	}
	item := findQueuedInput(queue, inputID)
	if item == nil {
		return "", ""
	}
	if agentTakesNow(item) {
		return inputDelivered, ""
	}
	shortAgent := cli.ShortID(agentID)
	if runEnded(queue) {
		if item.GetKind() != leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE {
			return inputWaitsForUser, "Queued. " + inputwait.RunEndedText
		}
		// The user wrote this one. While the run still ends, it continues with this message by itself.
		// A message from before the end waits, and a resume continues the run.
		return inputWaitsForUser, fmt.Sprintf("Queued, but the run of this agent has ended. To continue it, if the message stays in the queue: leapmux agent queue resume %s", shortAgent)
	}
	if reason := queue.GetPauseReason(); reason != leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED {
		return inputWaitsForResume, fmt.Sprintf("Queued, but the queue of this agent is paused (%s). %s", pauseReasonText(reason), continueCommand(reason, shortAgent))
	}
	if at, ok := scheduledTime(item); ok && at.After(now) {
		return inputWaitsForTime, fmt.Sprintf("Queued. The agent reads this %s.", localMoment(at, now))
	}
	if hold := queueHold(agentID, queue); hold != "" {
		return inputWaitsForQueue, "Queued, but " + hold
	}
	first := queue.GetItems()[0].GetId() == inputID
	if first && !queue.GetActiveTurn() && !item.GetCanPreempt() && !item.GetCanSteer() {
		return inputWaitsForStart, "Queued. The agent is starting."
	}
	hint = "Queued. The agent is working and reads this after its turn."
	shortInput := cli.ShortID(inputID)
	switch {
	case item.GetCanSteer():
		hint += fmt.Sprintf("\nTo put it into the running turn: leapmux agent queue steer %s %s", shortAgent, shortInput)
	case queue.GetActiveTurnSteerable() && isMessage(item) && slices.ContainsFunc(queue.GetItems(), inputLocked):
		// The queue delivers one message at a time, so the steer works a moment later.
		hint += fmt.Sprintf("\nTo put it into the running turn, when the agent has the message before it: leapmux agent queue steer %s %s", shortAgent, shortInput)
	case queue.GetActiveTurn() && item.GetCanPreempt():
		hint += fmt.Sprintf("\nTo interrupt the turn for it: leapmux agent queue preempt %s %s", shortAgent, shortInput)
	}
	return inputWaitsForTurn, hint
}

// isMessage reports whether item is a message of a user or an agent, and not a command such as a clear.
func isMessage(item *leapmuxv1.QueuedAgentInput) bool {
	return item.GetKind() == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE ||
		item.GetKind() == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE
}

// agentTakesNow reports whether the agent has item, or gets it now.
func agentTakesNow(item *leapmuxv1.QueuedAgentInput) bool {
	return item.GetDispatchesNow() || inputLocked(item)
}

// runEnded reports whether the ended Automation run of the agent holds the queue.
func runEnded(queue *leapmuxv1.AgentInputQueueSnapshot) bool {
	return queue.GetPauseReason() == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED
}

// noticeInputDelivery prints the hint of a message that waits. Only the text form
// has it: -q prints an ID alone, and every other form has the state as a field.
func noticeInputDelivery(inv *cli.Invocation, hint string) {
	if hint != "" && inv.Printer.Format == cli.FormatText {
		_ = inv.Printer.Notice("%s", hint)
	}
}

// pauseReasonText says in a few words why a queue is paused.
func pauseReasonText(reason leapmuxv1.AgentInputQueuePauseReason) string {
	switch reason {
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL:
		return "somebody paused it"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED:
		return "interrupted"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED:
		return "the agent stopped"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED:
		return "an input did not reach the agent"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN:
		return "an input may not have reached the agent"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT:
		return "the Worker could not read its own data"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY:
		return "the agent needs login recovery"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_WORKER_RESTARTED:
		return "LeapMux restarted while the agent worked"
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED:
		return "the run of its Automation ended"
	default:
		// A newer Worker can have a reason that this build does not know.
		return "unknown reason"
	}
}

// continueCommand is the sentence with the command that ends a pause.
func continueCommand(reason leapmuxv1.AgentInputQueuePauseReason, shortAgent string) string {
	switch reason {
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY:
		return "To continue: leapmux agent recover " + shortAgent
	case leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED:
		// A planned restart of the agent ends this pause by itself.
		return "To continue, if it stays paused: leapmux agent queue resume " + shortAgent
	default:
		return "To continue: leapmux agent queue resume " + shortAgent
	}
}

// scheduledTime is the time before which the agent does not read item.
func scheduledTime(item *leapmuxv1.QueuedAgentInput) (time.Time, bool) {
	if item.GetScheduledAt() == "" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, item.GetScheduledAt())
	return at, err == nil
}

// localMoment writes at in the time zone of now: "at 14:10" for today, and "on
// 2026-12-28 at 14:10" for another day.
func localMoment(at, now time.Time) string {
	at = at.In(now.Location())
	if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return at.Format("at 15:04")
	}
	return at.Format("on 2006-01-02 at 15:04")
}
