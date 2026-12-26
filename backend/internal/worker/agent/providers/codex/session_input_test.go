package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexSessionInputRejectsMissingAndReplacedTargets(t *testing.T) {
	agenttest.AssertRejectsMissingAndReplacedSessions(t, &Agent{threadID: "current"})
}

// TestCodexRecoveryRefusesNewInputAdmission covers the admission rule: once a
// failure marked the process, SendInput and SendInputForSession write no
// native request, whatever their session states.
func TestCodexRecoveryRefusesNewInputAdmission(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	a.markAuthenticationRecoveryRequired()
	_, err := a.SendInput(agent.Input{Text: "hello"})
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	_, err = a.SendInputForSession("main-thread", agent.Input{Text: "hello"})
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	assert.Empty(t, requests(), "no request reached the stale process")
}

func TestCodexAuthenticationFailureAfterTurnSettingsCaptureRefusesReservation(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	a.turnDispatchMu.Lock()
	defer a.turnDispatchMu.Unlock()
	a.Mu.Lock()
	err := a.checkCodexInputLocked(nil)
	threadID, settings := a.threadID, a.turnSettingsLocked()
	a.Mu.Unlock()
	require.NoError(t, err, "the input passed the early admission check")
	a.markAuthenticationRecoveryRequired()
	pending, err := a.beginCodexTurnStart(threadID, []map[string]any{{"type": "text", "text": "later input"}}, settings, nil)
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	assert.Nil(t, pending)
	assert.Empty(t, requests())
}

func TestCodexAuthenticationFailureBeforeSteerWritePreservesOnlyValidatedAnswers(t *testing.T) {
	t.Parallel()
	for _, validated := range []bool{false, true} {
		t.Run(fmt.Sprintf("validated %t", validated), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.DeadlineContext(t)
			a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.threadID = "main-thread"
			feedCodexLines(a, `{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`)
			a.turnDispatchMu.Lock()
			var once sync.Once
			release := func() { once.Do(a.turnDispatchMu.Unlock) }
			t.Cleanup(release)
			done := make(chan error, 1)
			go func() {
				if validated {
					done <- agenttest.SteerInputForSession(a, "main-thread", agent.SteerRequest{Content: "the answer"})
				} else {
					done <- agenttest.SteerInput(a, agent.SteerRequest{Content: "new input"})
				}
			}()
			require.Eventually(t, func() bool {
				a.Mu.Lock()
				defer a.Mu.Unlock()
				return a.mainTurn.steers == 1
			}, 30*time.Second, time.Millisecond, "the steer passed its early check and waits to write")
			a.markAuthenticationRecoveryRequired()
			release()
			select {
			case err := <-done:
				if validated {
					require.NoError(t, err)
					require.Len(t, requests(), 1)
					assert.Equal(t, "turn/steer", requests()[0].Method)
				} else {
					require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
					assert.Empty(t, requests())
				}
			case <-ctx.Done():
				t.Fatal("the reserved steer did not settle")
			}
			a.Mu.Lock()
			assert.Zero(t, a.mainTurn.steers)
			a.Mu.Unlock()
		})
	}
}

// TestCodexTurnStartAuthenticationRejectionMarksAndRefusesLaterInput covers the
// explicit turn/start rejection: it settles the request, marks the process, and
// a second input sends no second turn/start.
func TestCodexTurnStartAuthenticationRejectionMarksAndRefusesLaterInput(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
		if request.Method == "turn/start" {
			return agenttest.RPCReply{Error: json.RawMessage(
				`{"code":-32000,"message":"Your access token could not be refreshed because you have since logged out or signed in to another account. Please sign in again."}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	_, err := a.SendInput(agent.Input{Text: "first"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, "an explicit rejection is a known failure")
	require.Len(t, requests(), 1)
	assert.True(t, recoveryRequired(a), "the rejection marks the process before the request settles")
	_, err = a.SendInput(agent.Input{Text: "second"})
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	assert.Len(t, requests(), 1, "the stale process receives no second turn/start")
}

// TestCodexLateTurnStartRejectionMarksTheSharedProcess covers authentication
// evidence that outlives its request. A context clear keeps the same process.
func TestCodexLateTurnStartRejectionMarksTheSharedProcess(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	held := make(chan func(agenttest.RPCReply), 1)
	unsubscribed := make(chan struct{})
	a, _, requests := newCodexAgentForAsyncRPCRequests(t, func(request codexRecordedRequest, reply func(agenttest.RPCReply)) {
		switch request.Method {
		case "turn/start":
			select {
			case held <- reply:
			default:
			}
		case "thread/unsubscribe":
			reply(agenttest.RPCReply{Result: json.RawMessage(`{}`)})
			close(unsubscribed)
		case "thread/start":
			reply(agenttest.RPCReply{Result: json.RawMessage(
				`{"thread":{"id":"new-thread","historyMode":"paginated","ephemeral":false},"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.4"}`)})
		default:
			reply(agenttest.RPCReply{Result: json.RawMessage(`{}`)})
		}
	})
	a.threadID = "main-thread"

	first := make(chan error, 1)
	go func() { first <- agenttest.SendInput(a, "held", nil) }()
	var deliver func(agenttest.RPCReply)
	select {
	case deliver = <-held:
	case <-ctx.Done():
		t.Fatal("the fixture did not capture the held reply")
	}
	a.Mu.Lock()
	pending := a.pendingStart
	a.Mu.Unlock()
	require.NotNil(t, pending)

	// A context clear retires the pending turn/start and replaces the thread.
	_, err := a.ClearContext("")
	require.NoError(t, err)
	select {
	case err := <-first:
		require.Error(t, err, "the clear settles the retired request's waiter")
	case <-ctx.Done():
		t.Fatal("the retired turn/start did not settle its waiter")
	}

	// Invoke the retired request's handler synchronously. A buffered peer reply
	// would not prove that the detached handler ran before the assertion.
	a.handleCodexTurnStartResult(pending, nil, &providerkit.JSONRPCResponseError{
		Message: "workspace routing discovery unauthorized (401)",
	})
	assert.True(t, recoveryRequired(a), "the same physical process still holds the rejected login")
	assert.Equal(t, "new-thread", a.currentThreadID(), "the retired request cannot replace the current thread")
	// Retired-thread cleanup runs independently of the completed clear. Wait
	// for its unsubscribe before counting, so the count cannot grow under the
	// assertion below.
	select {
	case <-unsubscribed:
	case <-ctx.Done():
		t.Fatal("the clear did not unsubscribe the retired thread")
	}
	before := len(requests())
	require.ErrorIs(t, agenttest.SendInput(a, "new input", nil), agent.ErrInputProcessRestartRequired)
	assert.Len(t, requests(), before, "the new thread cannot send input through the stale process")
	deliver(agenttest.RPCReply{Result: json.RawMessage(`{}`)})
}

// TestCodexMarkedProcessRefusesCompactionAndClear covers the remaining
// admission sites on one marked process: a native compaction writes nothing,
// and a context clear takes the restart fallback instead of the stale process.
func TestCodexMarkedProcessRefusesCompactionAndClear(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	a.markAuthenticationRecoveryRequired()

	err := a.CompactContext()
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	_, err = a.ClearContext("")
	require.ErrorIs(t, err, agent.ErrContextClearUnsupported,
		"a context clear on a stale process routes through the restart fallback")
	assert.Empty(t, requests(), "the stale process received no native request")
}

// TestCodexCompactionAuthenticationRejectionMarksRecovery covers an explicit
// compaction rejection that states a credential failure.
func TestCodexCompactionAuthenticationRejectionMarksRecovery(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
		if request.Method == "thread/compact/start" {
			return agenttest.RPCReply{Error: json.RawMessage(
				`{"code":-32000,"message":"Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again."}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	err := a.CompactContext()
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, "an explicit rejection is known")
	assert.True(t, recoveryRequired(a), "the compaction rejection marks the process")
	require.Len(t, requests(), 1)
}

// TestCodexCompactionTimeoutStaysUncertainAndUnmarked drives the compaction
// ack timer on a mock clock: a lost compaction answer stays delivery-uncertain
// and marks no recovery.
func TestCodexCompactionTimeoutStaysUncertainAndUnmarked(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	newTimer, stopTimer := testutil.NewTimerTraps(t, clock, codexCompactionAckTimerTag)
	a, _, _ := newCodexAgentForAsyncRPCRequests(t, func(request codexRecordedRequest, reply func(agenttest.RPCReply)) {
		if request.Method == "thread/compact/start" {
			return // The answer never arrives.
		}
		reply(agenttest.RPCReply{Result: json.RawMessage(`{}`)})
	}, clock)
	a.threadID = "main-thread"

	uncertain := make(chan error, 1)
	go func() { uncertain <- a.CompactContext() }()
	delay := testutil.WaitForTimer(t, ctx, newTimer)
	testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)

	select {
	case err := <-uncertain:
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	case <-ctx.Done():
		t.Fatal("the unanswered compaction did not resolve at its deadline")
	}
	assert.False(t, recoveryRequired(a), "an uncertain compaction marks nothing")
}

// TestCodexRecoveryRefusesNewPromptSteeringButDeliversValidatedAnswers covers
// steering on a process that a child authentication failure marked while its
// main turn still runs: a new prompt is refused and retained by the caller; a
// session-validated question answer still reaches the active turn so its work
// can finish.
func TestCodexRecoveryRefusesNewPromptSteeringButDeliversValidatedAnswers(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	feedCodexLines(a, `{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`)
	feedCodexLines(a,
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-thread","agentPath":"/root/child"}}}`,
		`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"failed","error":{"message":"signed in to another account","codexErrorInfo":"unauthorized"}}}}`,
	)
	require.True(t, recoveryRequired(a))
	_, err := a.SteerInput(agent.SteerRequest{Content: "a new prompt"})
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	assert.Empty(t, requests(), "no turn/steer reached the stale process for a new prompt")
	_, err = a.SteerInputForSession("main-thread", agent.SteerRequest{Content: "the answer"})
	require.NoError(t, err, "a validated answer still steers into the active turn")
	require.Len(t, requests(), 1)
	assert.Equal(t, "turn/steer", requests()[0].Method)
}
