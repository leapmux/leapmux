package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

const (
	stateQueued    = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED
	pausedByTurn   = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED
	pausedByStop   = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
	pausedForLogin = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY
	pausedByRunEnd = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED
)

// waitsForTheUser is what a person reads about a message of an agent to an ended run.
const waitsForTheUser = "Queued. This run has ended, and its agent reads this only when the user continues the run."

// The table goes through the cases in the order that inputDelivery checks them, and
// each case with two causes shows which one counts.
func TestInputDelivery(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("KST", 9*60*60)
	now := time.Date(2026, 12, 25, 13, 0, 0, 0, zone)
	const agent, mine, other = "518aad82-0000", "42d00f98-0000", "11112222-0000"
	item := func(edit func(*leapmuxv1.QueuedAgentInput)) *leapmuxv1.QueuedAgentInput {
		it := &leapmuxv1.QueuedAgentInput{Id: mine, State: stateQueued}
		if edit != nil {
			edit(it)
		}
		return it
	}
	before := &leapmuxv1.QueuedAgentInput{Id: other, State: stateQueued}
	at := func(when string) func(*leapmuxv1.QueuedAgentInput) {
		return func(it *leapmuxv1.QueuedAgentInput) { it.ScheduledAt = when }
	}
	steerable := func(it *leapmuxv1.QueuedAgentInput) { it.CanSteer = true }
	fromAgent := func(it *leapmuxv1.QueuedAgentInput) {
		it.Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE
	}
	for name, tc := range map[string]struct {
		queue    *leapmuxv1.AgentInputQueueSnapshot
		accepted int64
		state    inputDeliveryState
		hint     string
	}{
		"the agent accepted it":                      {accepted: 7, state: inputDelivered},
		"an accepted input counts over a full queue": {queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByTurn, Items: []*leapmuxv1.QueuedAgentInput{before}}, accepted: 7, state: inputDelivered},
		"somebody removed it":                        {queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{before}}},
		"no queue at all":                            {},
		"it goes out now": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(func(it *leapmuxv1.QueuedAgentInput) { it.DispatchesNow = true })}},
			state: inputDelivered,
		},
		"the Worker sends it": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{item(func(it *leapmuxv1.QueuedAgentInput) {
				it.State = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING
			})}},
			state: inputDelivered,
		},
		"a steer waits for its echo": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{item(func(it *leapmuxv1.QueuedAgentInput) {
				it.State = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO
			})}},
			state: inputDelivered,
		},
		"a pause": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByTurn, Items: []*leapmuxv1.QueuedAgentInput{item(nil)}},
			state: inputWaitsForResume,
			hint:  "Queued, but the queue of this agent is paused (interrupted). To continue: leapmux agent queue resume 518aad82",
		},
		"an ended run": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByRunEnd, Items: []*leapmuxv1.QueuedAgentInput{item(fromAgent)}},
			state: inputWaitsForUser,
			hint:  waitsForTheUser,
		},
		"an ended run counts before a later time": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByRunEnd, Items: []*leapmuxv1.QueuedAgentInput{before, item(func(it *leapmuxv1.QueuedAgentInput) {
				fromAgent(it)
				it.ScheduledAt = "2026-12-25T05:10:00.000Z"
			})}},
			state: inputWaitsForUser,
			hint:  waitsForTheUser,
		},
		"a message of the user in an ended run": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByRunEnd, Items: []*leapmuxv1.QueuedAgentInput{item(func(it *leapmuxv1.QueuedAgentInput) {
				it.Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
			})}},
			state: inputWaitsForUser,
			hint:  "Queued, but the run of this agent has ended. To continue it, if the message stays in the queue: leapmux agent queue resume 518aad82",
		},
		"an ended run whose agent read it before": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByRunEnd}, accepted: 7, state: inputDelivered,
		},
		"a pause counts before a later time": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByTurn, Items: []*leapmuxv1.QueuedAgentInput{item(at("2026-12-25T05:10:00.000Z"))}},
			state: inputWaitsForResume,
			hint:  "Queued, but the queue of this agent is paused (interrupted). To continue: leapmux agent queue resume 518aad82",
		},
		"a pause for the login": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedForLogin, Items: []*leapmuxv1.QueuedAgentInput{item(nil)}},
			state: inputWaitsForResume,
			hint:  "Queued, but the queue of this agent is paused (the agent needs login recovery). To continue: leapmux agent recover 518aad82",
		},
		"a pause that a planned restart ends": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{PauseReason: pausedByStop, Items: []*leapmuxv1.QueuedAgentInput{item(nil)}},
			state: inputWaitsForResume,
			hint:  "Queued, but the queue of this agent is paused (the agent stopped). To continue, if it stays paused: leapmux agent queue resume 518aad82",
		},
		"a time today": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(at("2026-12-25T05:10:00.000Z"))}},
			state: inputWaitsForTime,
			hint:  "Queued. The agent reads this at 14:10.",
		},
		"a time that is tomorrow only in the zone of the user": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(at("2026-12-25T15:30:00.000Z"))}},
			state: inputWaitsForTime,
			hint:  "Queued. The agent reads this on 2026-12-26 at 00:30.",
		},
		"a time counts before a queue that holds": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{
				{Id: other, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, Error: "no login"},
				item(at("2026-12-25T05:10:00.000Z")),
			}},
			state: inputWaitsForTime,
			hint:  "Queued. The agent reads this at 14:10.",
		},
		"a time that came": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{item(at("2026-12-25T04:00:00.000Z"))}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.",
		},
		"a time that nobody can read": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{item(at("soon"))}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.",
		},
		"a first input that failed": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{
				{Id: other, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, Error: "no login"}, item(nil),
			}},
			state: inputWaitsForQueue,
			hint: `Queued, but the queue of agent 518aad82-0000 holds: its first input 11112222-0000 failed (no login); ` +
				`remove it with "leapmux agent queue remove 518aad82-0000 11112222-0000", or retry it with "leapmux agent queue retry 518aad82-0000 11112222-0000"`,
		},
		"a first input that is open in an editor": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{{Id: other, State: stateQueued, EditOwnerClientId: "c1"}, item(nil)}},
			state: inputWaitsForQueue,
			hint:  "Queued, but the queue of agent 518aad82-0000 holds: LeapMux has its first input 11112222-0000 open in an editor",
		},
		"an agent that starts": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(nil)}},
			state: inputWaitsForStart,
			hint:  "Queued. The agent is starting.",
		},
		"another input behind it does not count": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(nil), before}},
			state: inputWaitsForStart,
			hint:  "Queued. The agent is starting.",
		},
		"another input comes first": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{before, item(nil)}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.",
		},
		"a turn that takes no steer": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{item(nil)}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.",
		},
		"a turn that takes a steer": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, ActiveTurnSteerable: true, Items: []*leapmuxv1.QueuedAgentInput{item(steerable)}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.\nTo put it into the running turn: leapmux agent queue steer 518aad82 42d00f98",
		},
		"a turn that only a preemption ends": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{item(func(it *leapmuxv1.QueuedAgentInput) { it.CanPreempt = true })}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.\nTo interrupt the turn for it: leapmux agent queue preempt 518aad82 42d00f98",
		},
		"a turn that still takes another message": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, ActiveTurnSteerable: true, Items: []*leapmuxv1.QueuedAgentInput{
				{Id: other, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO},
				item(func(it *leapmuxv1.QueuedAgentInput) {
					it.Kind, it.CanPreempt = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, true
				}),
			}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.\nTo put it into the running turn, when the agent has the message before it: leapmux agent queue steer 518aad82 42d00f98",
		},
		"a turn that takes steers, but not this input": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, ActiveTurnSteerable: true, Items: []*leapmuxv1.QueuedAgentInput{item(nil)}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.",
		},
		"a task in the background without a turn": {
			queue: &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(func(it *leapmuxv1.QueuedAgentInput) { it.CanPreempt = true })}},
			state: inputWaitsForTurn,
			hint:  "Queued. The agent is working and reads this after its turn.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			state, hint := inputDelivery(agent, tc.queue, tc.accepted, mine, now)
			assert.Equal(t, tc.state, state)
			assert.Equal(t, tc.hint, hint)
		})
	}
}

// A new reason of a pause needs its own words, because the token of the protocol is
// no text for a person.
func TestPauseReasonText_HasWordsForEveryReason(t *testing.T) {
	t.Parallel()
	seen := map[string]protoreflect.Name{}
	values := leapmuxv1.AgentInputQueuePauseReason(0).Descriptor().Values()
	for i := range values.Len() {
		value := values.Get(i)
		if value.Number() == 0 {
			continue
		}
		reason := leapmuxv1.AgentInputQueuePauseReason(value.Number())
		text := pauseReasonText(reason)
		assert.NotContains(t, text, "_", "%s", value.Name())
		if reason != pausedByTurn {
			assert.NotEqual(t, strings.ReplaceAll(enumToken(reason), "_", " "), text, "%s has no words of its own", value.Name())
		}
		assert.Empty(t, seen[text], "%s has the words of another reason: %q", value.Name(), text)
		seen[text] = value.Name()
	}
	require.NotEmpty(t, seen)
	assert.NotEmpty(t, pauseReasonText(leapmuxv1.AgentInputQueuePauseReason(99)), "a reason of a newer Worker still gives a text")
}

// setQueue changes the queue that the fake Worker answers with.
func (w *queueWorker) setQueue(edit func(*leapmuxv1.AgentInputQueueSnapshot)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	edit(w.queue)
}

func TestAgentSend_SaysWhyTheMessageWaits(t *testing.T) {
	id := fullTestID("ag-2")
	commands := map[string][]string{
		"send":    {"agent", "send", id, "Run the tests"},
		"clear":   {"agent", "clear", id},
		"compact": {"agent", "compact", id},
	}
	for name, tc := range map[string]struct {
		queue    func(*leapmuxv1.AgentInputQueueSnapshot)
		delivery string
		hint     string
	}{
		"an idle agent":  {nil, "delivered", ""},
		"a running turn": {func(q *leapmuxv1.AgentInputQueueSnapshot) { q.ActiveTurn = true }, "waits_for_turn", "Queued. The agent is working and reads this after its turn."},
		"a paused queue": {func(q *leapmuxv1.AgentInputQueueSnapshot) { q.PauseReason = pausedByTurn }, "waits_for_resume", "Queued, but the queue of this agent is paused (interrupted). To continue: leapmux agent queue resume " + cli.ShortID(id)},
		// The fake Worker makes no agent message, so these are words for the user.
		"an ended run": {func(q *leapmuxv1.AgentInputQueueSnapshot) { q.PauseReason = pausedByRunEnd }, "waits_for_user", "run"},
		"a message that failed": {func(q *leapmuxv1.AgentInputQueueSnapshot) {
			q.Items = append(q.Items, &leapmuxv1.QueuedAgentInput{Id: inputAlpha, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, Error: "no login"})
		}, "waits_for_queue", "its first input " + inputAlpha + " failed (no login)"},
	} {
		for verb, args := range commands {
			t.Run(name+"/"+verb, func(t *testing.T) {
				start := func() *queueWorker {
					w := newQueueWorker()
					if tc.queue != nil {
						w.setQueue(tc.queue)
					}
					startAgentWorker(t, id, w)
					return w
				}
				start()
				assert.Equal(t, tc.delivery, runControl(t, args...).Data(t)["delivery"])

				start()
				text := runControlText(t, args...)
				require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
				assert.Contains(t, text.Stdout, tc.delivery)
				if tc.hint == "" {
					assert.Empty(t, text.Stderr)
				} else {
					assert.Contains(t, text.Stderr, tc.hint)
				}

				w := start()
				quiet := runControlText(t, append(args, "-q")...)
				require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
				assert.Equal(t, w.itemIDs()[len(w.itemIDs())-1]+"\n", quiet.Stdout, "-q prints the input ID alone")
				assert.Empty(t, quiet.Stderr, "-q prints no hint")
			})
		}
	}
}

func TestAgentSend_ASteerThatTheQueueHoldsBackSaysWhy(t *testing.T) {
	id := fullTestID("ag-2")
	for _, flag := range []string{"--steer", "--preempt"} {
		t.Run(flag, func(t *testing.T) {
			w := newQueueWorker()
			w.setQueue(func(q *leapmuxv1.AgentInputQueueSnapshot) { q.PauseReason = pausedByTurn })
			startAgentWorker(t, id, w)
			out := runControlText(t, "agent", "send", id, "Run the tests", flag)
			require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
			assert.Contains(t, out.Stdout, "waits_for_resume")
			assert.Contains(t, out.Stderr, "To continue: leapmux agent queue resume "+cli.ShortID(id))
		})
	}
}

// Only the user can continue the run, so a caller that needs the agent now fails at once. No hint sends it to
// another request ID, because none helps.
func TestAgentSend_ToAnEndedRunFailsForACallerThatNeedsTheAgent(t *testing.T) {
	id := fullTestID("ag-2")
	const refusal = "This run has ended, and its agent reads this only when the user continues the run."
	for _, flags := range [][]string{{"--steer"}, {"--preempt"}, {"--steer", "--request-id", "r-1"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			w := newQueueWorker()
			w.refuse(codes.FailedPrecondition, refusal)
			startAgentWorker(t, id, w)
			out := runControlText(t, append([]string{"agent", "send", id, "Run the tests"}, flags...)...)
			assert.NotEqual(t, cli.ExitOK, out.Code)
			assert.Contains(t, out.Stderr, refusal)
			assert.NotContains(t, out.Stderr, "new id")
			assert.NotContains(t, out.Stderr, "retry")
			requests := w.recorded()
			require.Len(t, requests, 1, "nothing asks for a steer of a message that the queue does not have")
			assert.True(t, requests[0].(*leapmuxv1.EnqueueAgentInputRequest).GetMustReachAgent())
		})
	}
	w := newQueueWorker()
	startAgentWorker(t, id, w)
	require.Equal(t, cli.ExitOK, sendTo(t, id, "Run the tests").Code)
	assert.False(t, w.recorded()[0].(*leapmuxv1.EnqueueAgentInputRequest).GetMustReachAgent(), "an ordinary message may wait")
}

func TestAgentRequestStatus_AMessageInAnEndedRun(t *testing.T) {
	id := fullTestID("ag-2")
	w := newQueueWorker()
	startAgentWorker(t, id, w)
	require.Equal(t, cli.ExitOK, sendTo(t, id, "Run the tests", "--request-id", "r-1").Code)
	w.setQueue(func(q *leapmuxv1.AgentInputQueueSnapshot) {
		q.PauseReason = pausedByRunEnd
		q.Items[0].Kind, q.Items[0].DispatchesNow = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE, false
	})
	assert.Equal(t, "waits_for_user", runControl(t, "agent", "request-status", id, "r-1").Data(t)["delivery"])
	text := runControlText(t, "agent", "request-status", id, "r-1")
	assert.Contains(t, text.Stdout, "delivery:    waits_for_user\n")
	assert.Contains(t, text.Stderr, waitsForTheUser)
}

func TestAgentRequestStatus_SaysWhyTheMessageWaits(t *testing.T) {
	id := fullTestID("ag-2")
	w := newQueueWorker()
	w.setQueue(func(q *leapmuxv1.AgentInputQueueSnapshot) { q.ActiveTurn = true })
	startAgentWorker(t, id, w)
	require.Equal(t, cli.ExitOK, sendTo(t, id, "Run the tests", "--request-id", "r-1").Code)

	data := runControl(t, "agent", "request-status", id, "r-1").Data(t)
	assert.Equal(t, "waits_for_turn", data["delivery"])
	assert.Equal(t, "queued", data["queue_state"], "the old field keeps its value")

	text := runControlText(t, "agent", "request-status", id, "r-1")
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	assert.Contains(t, text.Stdout, "delivery:    waits_for_turn\n")
	assert.Contains(t, text.Stderr, "Queued. The agent is working and reads this after its turn.")

	quiet := runControlText(t, "agent", "request-status", id, "r-1", "-q")
	assert.Equal(t, "queued\n", quiet.Stdout)
	assert.Empty(t, quiet.Stderr)
}
