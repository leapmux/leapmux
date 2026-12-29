// Package inputwait decides whether an agent still has a message to read. It holds the rule of the
// command `agent wait` outside of the command line, so the Worker can decide in the same way.
package inputwait

import (
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// RunEndedText says why a message of an agent waits, or why it was refused: only the user can continue the
// Automation run of the agent that should read it.
const RunEndedText = "This run has ended, and its agent reads this only when the user continues the run."

// QueuedForDispatch reports whether the queue holds a message that the agent
// will read without a decision of the user: one that waits, dispatches or
// waits for its echo, and that is due. A failed message waits for the user,
// and a message scheduled for later is not due yet.
//
// A paused queue still counts. A planned restart pauses it too, and that
// pause ends by itself; the public snapshot does not say which pause it is.
// The one exception is the pause of an ended Automation run, because only the
// user ends it.
func QueuedForDispatch(snapshot *leapmuxv1.AgentInputQueueSnapshot, now time.Time) bool {
	if snapshot.GetPauseReason() == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED {
		return false
	}
	for _, item := range snapshot.GetItems() {
		switch item.GetState() {
		case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
			leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING,
			leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO:
		default:
			continue
		}
		if item.GetScheduledAt() == "" {
			return true
		}
		// The Worker states a canonical UTC RFC 3339 time. One that does not
		// parse counts as due, so a wait never ends on a message it cannot
		// read the time of.
		at, err := time.Parse(time.RFC3339Nano, item.GetScheduledAt())
		if err != nil || !at.After(now) {
			return true
		}
	}
	return false
}
