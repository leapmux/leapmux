package cmd

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	steerProcedure   = leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure
	preemptProcedure = leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure
)

// steersOf returns the steers that the fake Worker received.
func steersOf(w *queueWorker) []*leapmuxv1.SteerQueuedAgentInputRequest {
	var steers []*leapmuxv1.SteerQueuedAgentInputRequest
	for _, request := range w.recorded() {
		if steer, ok := request.(*leapmuxv1.SteerQueuedAgentInputRequest); ok {
			steers = append(steers, steer)
		}
	}
	return steers
}

func runningTurn(q *leapmuxv1.AgentInputQueueSnapshot) {
	q.ActiveTurn, q.ActiveTurnSteerable = true, true
}

// An idle agent reads the message at once, so nothing needs a steer.
func TestAgentSendDefault_AnIdleAgentNeedsNoSteer(t *testing.T) {
	id := fullTestID("ag-2")
	w := newQueueWorker()
	startAgentWorker(t, id, w)

	data := sendTo(t, id, "Run the tests").Data(t)
	assert.Equal(t, "delivered", data["delivery"])
	assert.Empty(t, steersOf(w))
}

func TestAgentSendDefault_SteersIntoTheRunningTurn(t *testing.T) {
	id := fullTestID("ag-2")
	for name, state := range map[string]leapmuxv1.AgentInputState{
		"the agent has the message": leapmuxv1.AgentInputState_AGENT_INPUT_STATE_UNSPECIFIED,
		"the echo is pending":       leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO,
	} {
		t.Run(name, func(t *testing.T) {
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
			w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
			w.deliverySnapshot = func(inputID string) *leapmuxv1.AgentInputQueueSnapshot {
				snapshot := &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
				if state != leapmuxv1.AgentInputState_AGENT_INPUT_STATE_UNSPECIFIED {
					snapshot.Items = []*leapmuxv1.QueuedAgentInput{{Id: inputID, State: state}}
				}
				return snapshot
			}
			startAgentWorker(t, id, w)

			out := runControlText(t, "agent", "send", id, "Use the other branch")
			require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
			assert.Contains(t, out.Stdout, "delivered")
			assert.Empty(t, out.Stderr)
			assert.Contains(t, w.called(), steerProcedure)
			assert.False(t, receive(t, testutil.DeadlineContext(t), w.enqueued).GetMustReachAgent(), "the message may wait")
		})
	}
}

// A task in the background holds the queue although no turn runs, so the message still needs a steer.
func TestAgentSendDefault_SteersPastABackgroundTask(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	w.deliverySnapshot = func(string) *leapmuxv1.AgentInputQueueSnapshot {
		return &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
	}
	startAgentWorker(t, id, w)

	assert.Equal(t, "delivered", sendTo(t, id, "Use the other branch").Data(t)["delivery"])
	assert.Contains(t, w.called(), steerProcedure)
}

// Each refusal of the Worker leaves the message in the queue, and the command
// succeeds with the reason. --steer fails for the same refusals.
func TestAgentSendDefault_KeepsARefusedMessageInTheQueue(t *testing.T) {
	id := fullTestID("ag-2")
	shortAgent := cli.ShortID(id)
	queued := func(edit func(q *leapmuxv1.AgentInputQueueSnapshot)) func(string) *leapmuxv1.AgentInputQueueSnapshot {
		return func(inputID string) *leapmuxv1.AgentInputQueueSnapshot {
			q := queuedAlone(inputID, true)
			q.Items[0].Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
			if edit != nil {
				edit(q)
			}
			return q
		}
	}
	for name, tc := range map[string]struct {
		refusal  string
		queue    func(string) *leapmuxv1.AgentInputQueueSnapshot
		delivery string
		hint     string
	}{
		"a provider without steering": {
			"the agent cannot take this steer",
			queued(func(q *leapmuxv1.AgentInputQueueSnapshot) { q.Items[0].CanPreempt = true }),
			"waits_for_turn", "To interrupt the turn for it: leapmux agent queue preempt " + shortAgent,
		},
		"a command that cannot run in a turn": {
			"the agent cannot take this steer: this command cannot be steered into an active turn", queued(nil),
			"waits_for_turn", "reads this after its turn",
		},
		"an attachment that a turn does not take": {
			"the agent cannot take this steer: a running turn does not take report.pdf", queued(nil),
			"waits_for_turn", "reads this after its turn",
		},
		"a queue that still delivers": {
			"queue state does not permit steering",
			queued(func(q *leapmuxv1.AgentInputQueueSnapshot) {
				q.ActiveTurnSteerable = true
				q.Items[0].CanPreempt = true
				q.Items = append([]*leapmuxv1.QueuedAgentInput{{Id: inputAlpha, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO}}, q.Items...)
			}),
			"waits_for_turn", "leapmux agent queue steer " + shortAgent,
		},
		"a compaction": {
			"queue state does not permit steering", queued(nil),
			"waits_for_turn", "reads this after its turn",
		},
		"a paused queue": {
			"queue state does not permit steering",
			queued(func(q *leapmuxv1.AgentInputQueueSnapshot) { q.PauseReason = pausedByTurn }),
			"waits_for_resume", "To continue: leapmux agent queue resume " + shortAgent,
		},
	} {
		t.Run(name, func(t *testing.T) {
			start := func() *activityWorker {
				w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
				w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
				w.deliveryRefusal = &deliveryRefusal{code: codes.FailedPrecondition, message: tc.refusal, queue: tc.queue}
				startAgentWorker(t, id, w)
				return w
			}
			w := start()
			data := sendTo(t, id, "Use the other branch").Data(t)
			assert.Equal(t, tc.delivery, data["delivery"])
			assert.NotEmpty(t, data["input_id"])
			assert.Contains(t, w.called(), steerProcedure)
			assert.Len(t, w.enqueued, 1, "the message goes out once")

			start()
			text := runControlText(t, "agent", "send", id, "Use the other branch")
			require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
			assert.Contains(t, text.Stderr, tc.hint)

			start()
			sendTo(t, id, "Use the other branch", "--steer").requireFailure(t, cli.CodeConflict)
		})
	}
}

// The Worker can also answer the steer without an error and leave the message queued.
func TestAgentSendDefault_KeepsAMessageThatTheTurnDidNotTake(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
	startAgentWorker(t, id, w)

	assert.Equal(t, "waits_for_turn", sendTo(t, id, "Use the other branch").Data(t)["delivery"])
}

func TestAgentSendDefault_KeepsTheErrorOfARealFailure(t *testing.T) {
	id := fullTestID("ag-2")
	inState := func(state leapmuxv1.AgentInputState) func(string) *leapmuxv1.AgentInputQueueSnapshot {
		return func(inputID string) *leapmuxv1.AgentInputQueueSnapshot {
			return &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{{Id: inputID, State: state, Error: "provider went away"}}}
		}
	}
	for name, tc := range map[string]struct {
		prepare     func(w *activityWorker)
		code        cli.Code
		message     string
		disposition string
	}{
		"a failed delivery": {
			func(w *activityWorker) {
				w.deliverySnapshot = inState(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED)
			},
			cli.CodeInternal, "provider went away", dispositionInProgress,
		},
		"an uncertain delivery": {
			func(w *activityWorker) {
				w.deliverySnapshot = inState(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN)
			},
			cli.CodeConflict, "could not confirm delivery", dispositionOutcomeUnknown,
		},
		"a Worker that went away": {
			func(w *activityWorker) {
				w.deliveryRefusal = &deliveryRefusal{code: codes.Unavailable, message: "the worker is shutting down"}
			},
			cli.CodeUnavailable, "the worker is shutting down", dispositionInProgress,
		},
		"a message that left the queue without a receipt": {
			func(w *activityWorker) {
				w.deliveryRefusal = &deliveryRefusal{
					code: codes.NotFound, message: "queued agent input not found",
					queue: func(string) *leapmuxv1.AgentInputQueueSnapshot {
						return &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
					},
				}
			},
			cli.CodeNotFound, "queued agent input not found", dispositionOutcomeUnknown,
		},
		// The refusal alone is no failure of this command, so the error says what it could not read.
		"a queue that nobody can read after the refusal": {
			func(w *activityWorker) {
				w.deliveryRefusal = &deliveryRefusal{code: codes.FailedPrecondition, message: "the agent cannot take this steer"}
				w.queueReadCode = codes.Unavailable
			},
			cli.CodeUnavailable, "the queue cannot be read", dispositionInProgress,
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
			w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
			tc.prepare(w)
			startAgentWorker(t, id, w)
			failure := sendTo(t, id, "Use the other branch").requireFailure(t, tc.code)
			assert.Contains(t, failure.Message, tc.message)
			require.NotNil(t, failure.Receipt)
			assert.Equal(t, tc.disposition, failure.Receipt.Disposition)
			assert.Len(t, w.enqueued, 1)
		})
	}
}

// --queue, --at, and a wait for the reply keep the message for its own turn.
func TestAgentSend_QueuesWithoutASteer(t *testing.T) {
	id := fullTestID("ag-2")
	for name, tc := range map[string]struct {
		args     []string
		delivery string
	}{
		"--queue":          {[]string{"--queue"}, "waits_for_turn"},
		"--at":             {[]string{"--at", "2099-01-02T12:00:00Z"}, "waits_for_time"},
		"--queue and --at": {[]string{"--queue", "--at", "2099-01-02T12:00:00Z"}, "waits_for_time"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newQueueWorker()
			w.setQueue(runningTurn)
			startAgentWorker(t, id, w)
			data := sendTo(t, id, append([]string{"Run the tests"}, tc.args...)...).Data(t)
			assert.Equal(t, tc.delivery, data["delivery"])
			assert.Empty(t, steersOf(w))
		})
	}
}

func TestAgentSendWait_SteersOnlyOnRequest(t *testing.T) {
	id := fullTestID("ag-2")
	for name, tc := range map[string]struct {
		args   []string
		called string
	}{
		"--wait":           {[]string{"--wait"}, ""},
		"--wait --queue":   {[]string{"--wait", "--queue"}, ""},
		"--wait --steer":   {[]string{"--wait", "--steer"}, steerProcedure},
		"--wait --preempt": {[]string{"--wait", "--preempt"}, preemptProcedure},
	} {
		t.Run(name, func(t *testing.T) {
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
			w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
			w.deliverySnapshot = func(string) *leapmuxv1.AgentInputQueueSnapshot {
				return &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
			}
			w.interruptRequested = true
			if tc.called == preemptProcedure {
				w.deliverySnapshot = func(inputID string) *leapmuxv1.AgentInputQueueSnapshot { return queuedAlone(inputID, true) }
			}
			startAgentWorker(t, id, w)
			ctx := testutil.DeadlineContext(t)
			finished := make(chan error, 1)
			go func() {
				select {
				case in := <-w.enqueued:
					select {
					case <-w.queueRead:
					case <-ctx.Done():
						finished <- ctx.Err()
						return
					}
					w.deliver(in.GetInputId(), false, replyRow(0, "Done."))
					w.setState(id, idle)
					finished <- nil
				case <-ctx.Done():
					finished <- ctx.Err()
				}
			}()

			data := sendTo(t, id, append([]string{"Run the tests"}, tc.args...)...).Data(t)
			require.NoError(t, receive(t, ctx, finished))
			assert.Equal(t, []any{"Done."}, data["replies"])
			for _, procedure := range []string{steerProcedure, preemptProcedure} {
				if procedure == tc.called {
					assert.Contains(t, w.called(), procedure)
				} else {
					assert.NotContains(t, w.called(), procedure)
				}
			}
		})
	}
}

func TestAgentSend_TheDeliveryOptionsExcludeEachOther(t *testing.T) {
	for _, flags := range [][]string{{"--queue", "--steer"}, {"--queue", "--preempt"}, {"--steer", "--preempt"}, {"--queue", "--steer", "--preempt"}} {
		f := sendTo(t, "ag-1", append([]string{"hi"}, flags...)...).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--queue, --steer, and --preempt exclude each other", "%v", flags)
	}
}

// A retry finds the message of the first run in the queue, and can steer that one.
func TestAgentSendDefault_ARetrySteersTheQueuedMessageOnce(t *testing.T) {
	id := fullTestID("ag-2")
	w := newQueueWorker()
	w.setQueue(runningTurn)
	startAgentWorker(t, id, w)
	wantID := requestScopedID("branch-1", requestScopeAgentSend, id)

	first := sendTo(t, id, "Use the other branch", "--request-id", "branch-1", "--queue").Data(t)
	require.Equal(t, wantID, first["input_id"])
	require.Empty(t, steersOf(w))

	again := sendTo(t, id, "Use the other branch", "--request-id", "branch-1").Data(t)
	assert.Equal(t, first, again)
	assert.Equal(t, []string{wantID}, w.itemIDs())
	steers := steersOf(w)
	require.Len(t, steers, 1)
	assert.Equal(t, wantID, steers[0].GetInputId())

	w.deliver(wantID)
	sendTo(t, id, "Use the other branch", "--request-id", "branch-1").Data(t)
	assert.Empty(t, w.itemIDs(), "nothing goes out a second time")
	assert.Len(t, steersOf(w), 1)
}

// After a lost answer, a receipt proves that the queue has the message. The
// command then steers that message, and sends no second one.
func TestAgentSendDefault_SteersAfterALostAnswer(t *testing.T) {
	id := fullTestID("ag-2")
	for name, tc := range map[string]struct {
		args     []string
		refused  bool
		delivery string
		steered  bool
	}{
		"the turn takes it":    {nil, false, "delivered", true},
		"the turn refuses it":  {nil, true, "waits_for_turn", true},
		"--queue asks nothing": {[]string{"--queue"}, false, "waits_for_turn", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
			w.deliverySnapshot = func(string) *leapmuxv1.AgentInputQueueSnapshot {
				return &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
			}
			if tc.refused {
				w.deliveryRefusal = &deliveryRefusal{code: codes.FailedPrecondition, message: "the agent cannot take this steer"}
			}
			var mu sync.Mutex
			sent := 0
			startAgentWorker(t, id, funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
				if req.GetMethod() != leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
					w.DispatchWith(ctx, caller, req, rw)
					return
				}
				var in leapmuxv1.EnqueueAgentInputRequest
				if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
					_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
					return
				}
				mu.Lock()
				sent++
				mu.Unlock()
				w.publishQueue(id, queuedAlone(in.GetInputId(), true))
				_ = rw.SendErrorWithDetails(int32(codes.Unavailable), "the enqueue reply was lost",
					leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED)
			}))

			data := sendTo(t, id, append([]string{"Use the other branch"}, tc.args...)...).Data(t)
			assert.Equal(t, tc.delivery, data["delivery"])
			if tc.steered {
				assert.Contains(t, w.called(), steerProcedure)
			} else {
				assert.NotContains(t, w.called(), steerProcedure)
			}
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, 1, sent)
		})
	}
}
