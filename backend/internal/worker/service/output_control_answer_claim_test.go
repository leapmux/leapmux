package service

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestControlResponseReservationRequiresTheCurrentRequestInstance(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "request", ClaimToken: "new-claim", Payload: []byte(`{"id":"request"}`),
	})
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "request", ClaimToken: "old-claim", RequestPayload: []byte(`{"id":"request"}`),
	}, false, "", func() error {
		t.Error("the Worker verified a listener for a retired instance")
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, deliveryID, "an earlier metadata read must not reserve a replaced request")
}

func TestControlResponseReservationChecksAdmissionBeforeWriting(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	params := testControlRequestParams{
		AgentID: "agent-1", RequestID: "request", ClaimToken: "claim", Payload: []byte(`{"id":"request"}`),
	}
	createTestControlRequest(t, t.Context(), svc.Output, params)
	stale := errors.New("the messaging listener lease expired")
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID: params.AgentID, RequestID: params.RequestID, ClaimToken: params.ClaimToken, RequestPayload: params.Payload,
	}, false, "", func() error { return stale })
	require.ErrorIs(t, err, stale)
	require.Empty(t, deliveryID)
	_, err = svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
		AgentID: params.AgentID, RequestID: params.RequestID, ClaimToken: params.ClaimToken,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// createClaimTestAgent creates a minimal agent row so the durable answer claim (a control_response_answers
// row FK-referencing agents) can be inserted.
func createClaimTestAgent(t *testing.T, svc *Service, id string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID: id, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
}

// TestClaimControlResponseAnswer pins the per-INSTANCE idempotency claim processControlAnswer uses to
// dedup a duplicate answer (an RPC retry or a second window echoing the SAME claim_token): the first
// claim for a (agent, request, token) triple wins and a repeat loses, claims are isolated per request,
// per agent, and per token, a DIFFERENT token for the same request id claims fresh (the reused-instance
// case), and CleanupAgent (which also runs on a transient restart) does NOT clear the durable claim.
func TestClaimControlResponseAnswer(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createClaimTestAgent(t, svc, "agent-2")
	for _, request := range []testControlRequestParams{
		{AgentID: "agent-1", RequestID: "req-1", ClaimToken: "tokA"},
		{AgentID: "agent-1", RequestID: "req-2", ClaimToken: "tokA"},
		{AgentID: "agent-1", RequestID: "req-3"},
		{AgentID: "agent-2", RequestID: "req-1", ClaimToken: "tokA"},
	} {
		request.Payload = []byte(`{}`)
		createTestControlRequest(t, t.Context(), svc.Output, request)
	}

	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-1", "tokA", `{}`), "the first claim wins")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-1", "tokA", `{}`),
		"a repeat claim with the SAME token loses -- the duplicate answer draws no second row")

	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-2", "tokA", `{}`),
		"a different request on the same agent is independent")
	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-2", "req-1", "tokA", `{}`),
		"the same request id on a different agent is independent")

	// A REUSED request id whose NEW instance carries a DIFFERENT token claims fresh, while the prior
	// instance's token stays claimed -- so a stale duplicate of the prior instance (tokA) still loses.
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "tokB", Payload: []byte(`{"reissued":true}`),
	})
	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-1", "tokB", `{"reissued":true}`),
		"the reissued instance's fresh token claims a distinct key")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-1", "tokA", `{"reissued":true}`),
		"a stale duplicate of the PRIOR instance (old token) still loses")

	// An empty token (a pre-token answer, or a frontend lookup miss) degrades to request_id-only dedup.
	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-3", "", `{}`), "empty-token first claim wins")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-3", "", `{}`),
		"a repeat empty-token claim for the same request loses (id-only dedup fallback)")

	// CleanupAgent runs on a transient context reset and does NOT touch the durable claim rows.
	svc.Output.CleanupAgent("agent-1")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "req-2", "tokA", `{}`),
		"the durable claim survives CleanupAgent (a transient restart), so the duplicate still loses")
}

// TestClaimControlResponseAnswer_ConcurrentClaimsExactlyOneWins pins the atomicity the dedup rests on:
// N simultaneous claims for the SAME (agent, request, token) -- the concurrent two-window case the
// claim exists to serialize -- must yield exactly ONE winner, never two persisting rows. The
// (agent_id, request_id, claim_token) primary key is the serialization point. Run with -race to also
// exercise the shared *sql.DB.
func TestClaimControlResponseAnswer_ConcurrentClaimsExactlyOneWins(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")

	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "tokA", Payload: []byte(`{}`),
	})
	const n = 64
	var wins int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range n {
		wg.Go(func() {
			<-start // release all goroutines at once to maximize contention
			if claimControlResponseForTest(t, svc.Output, "agent-1", "req-1", "tokA", `{}`) {
				atomic.AddInt32(&wins, 1)
			}
		})
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), wins, "exactly one concurrent claim wins; the rest are deduped duplicates")
}

func TestClaimControlResponseAnswerRejectsDatabaseFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "tokA", Payload: []byte(`{}`),
	})
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_control_reservation BEFORE INSERT ON control_response_payloads BEGIN SELECT RAISE(ABORT, 'reservation unavailable'); END`)
	require.NoError(t, err)
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "tokA", RequestPayload: []byte(`{}`),
	}, false, "")
	require.ErrorContains(t, err, "reservation unavailable")
	require.Empty(t, deliveryID, "a failed reservation must not permit delivery")
}

// TestClaimControlResponseAnswer_ReusedRequestIDDistinctTokenClaimsFresh is the id-reuse closure guard.
func TestClaimControlResponseAnswer_ReusedRequestIDDistinctTokenClaimsFresh(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")

	// The pre-relaunch subprocess answered Codex/ACP-style request id "2" (instance A, token "instA").
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "2", ClaimToken: "instA", Payload: []byte(`{}`),
	})
	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-1", "2", "instA", `{}`), "instance A's answer wins")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "2", "instA", `{}`),
		"a same-instance duplicate (same token) still loses")

	// The subprocess exits/relaunches: ClearPendingControlRequests drops live blocking controls
	// without touching durable claims.
	svc.Output.ClearPendingControlRequests("agent-1")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "2", "instA", `{}`),
		"a duplicate of instance A straddling the relaunch (old token) is still deduped")

	// The NEW subprocess re-issues request id "2" -- a fresh INSTANCE minting a distinct token.
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "2", ClaimToken: "instB", Payload: []byte(`{}`),
	})
	assert.True(t, claimControlResponseForTest(t, svc.Output, "agent-1", "2", "instB", `{}`),
		"the reissued instance's fresh token claims fresh -- the genuine post-relaunch answer is not withheld")
	assert.False(t, claimControlResponseForTest(t, svc.Output, "agent-1", "2", "instA", `{}`),
		"instance A's stale duplicate STILL loses even after instance B claimed -- the reuse window stays closed")
}

func TestClaimControlResponseAnswerAndCancelSerializeUnderRace(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.SetTurnState(agent.TurnState{Active: true}, 1)

	for i := range 50 {
		token := "tok-" + string(rune('A'+(i%26))) + "-" + string(rune('0'+(i/26)))
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID:  "req-race",
			InstanceID: token,
			Payload:    []byte(`{"id":"req-race","method":"approve"}`),
		}))
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var claimErr error
		go func() {
			defer wg.Done()
			<-start
			_, claimErr = svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
				AgentID: "agent-1", RequestID: "req-race", ClaimToken: token,
				RequestPayload: []byte(`{}`), ResponseContent: []byte(`{}`), ResolvedContent: []byte(`{}`),
			}, false, "")
		}()
		go func() {
			defer wg.Done()
			<-start
			sink.CancelControlRequest("req-race")
		}()
		close(start)
		wg.Wait()
		require.NoError(t, claimErr)
	}
}

func claimControlResponseForTest(t *testing.T, output *OutputHandler, agentID, requestID, claimToken, requestPayload string) bool {
	t.Helper()
	deliveryID, err := output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, RequestPayload: []byte(requestPayload),
	}, false, "")
	assert.NoError(t, err)
	return deliveryID != ""
}

func TestClaimControlResponseAnswerRollsBackSeqOnConflict(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	_, err := svc.Queries.StoreControlRequest(ctx, db.StoreControlRequestParams{
		AgentID:        "agent-1",
		AgentSessionID: "sess-1",
		RequestID:      "req-nb",
		Payload:        []byte(`{"question":"original"}`),
		ClaimToken:     "tok-1",
		SpanID:         "s0",
	})
	require.NoError(t, err)

	var beforeHWM int64
	require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT message_seq_hwm FROM agents WHERE id = ?`, "agent-1").Scan(&beforeHWM))

	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID:         "agent-1",
		RequestID:       "req-nb",
		ClaimToken:      "tok-1",
		AgentSessionID:  "sess-1",
		RequestPayload:  []byte(`{"question":"stale-mismatched"}`),
		ResponseContent: []byte(`{"answer":"yes"}`),
		ResolvedContent: []byte(`{"answer":"yes"}`),
		NonBlocking:     true,
	}, true, "s0")
	require.NoError(t, err)
	assert.Empty(t, deliveryID, "mismatched request payload must not claim delivery")

	var afterHWM int64
	require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT message_seq_hwm FROM agents WHERE id = ?`, "agent-1").Scan(&afterHWM))
	assert.Equal(t, beforeHWM, afterHWM, "rolled-back claim must restore agents.message_seq_hwm")
}
