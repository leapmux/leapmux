package db_test

import (
	"fmt"
	"os"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlDeliveriesSeparateOperationIdentities(t *testing.T) {
	t.Parallel()
	database := integerEnumStore(t)
	for _, kind := range []int{1, 2} {
		_, err := database.ExecContext(t.Context(), `INSERT INTO control_deliveries
		(id, agent_id, kind, operation_id, instance_id, state) VALUES (?, 'enum-owner', ?, 'same-operation', 'same-instance', 1)`, kind, kind)
		require.NoError(t, err)
	}
	_, err := database.ExecContext(t.Context(), `INSERT INTO control_deliveries
	(id, agent_id, kind, operation_id, instance_id, state) VALUES ('duplicate', 'enum-owner', 1, 'same-operation', 'same-instance', 1)`)
	require.Error(t, err, "one operation instance must have only one delivery")
	_, err = database.ExecContext(t.Context(), `INSERT INTO auto_review_approval_payloads (delivery_id, message_id) VALUES ('1', 'enum-message')`)
	require.Error(t, err, "a review payload must not attach to an ordinary response")
	_, err = database.ExecContext(t.Context(), `INSERT INTO auto_review_approval_payloads (delivery_id, message_id) VALUES ('2', 'enum-message')`)
	require.NoError(t, err)
	_, err = database.ExecContext(t.Context(), `DELETE FROM control_deliveries WHERE id='2'`)
	require.NoError(t, err)
	var count int
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT count(*) FROM auto_review_approval_payloads WHERE delivery_id='2'`).Scan(&count))
	require.Zero(t, count, "releasing delivery must remove its payload")
}

func TestControlPayloadKindsMatchTheirDeliveryKind(t *testing.T) {
	t.Parallel()
	schema, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	for _, kind := range []leapmuxv1.ControlDeliveryKind{
		leapmuxv1.ControlDeliveryKind_CONTROL_DELIVERY_KIND_CONTROL_RESPONSE,
		leapmuxv1.ControlDeliveryKind_CONTROL_DELIVERY_KIND_AUTO_REVIEW_APPROVAL,
	} {
		require.Contains(t, string(schema), fmt.Sprintf("kind INTEGER NOT NULL DEFAULT %d CHECK (kind = %d)", kind, kind))
	}
}

func TestControlDeliveryViewsUseTheLedgerState(t *testing.T) {
	t.Parallel()
	database := integerEnumStore(t)
	for _, state := range []leapmuxv1.ControlDeliveryState{
		leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_PENDING,
		leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_UNCERTAIN,
		leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_DELIVERED,
		leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED,
	} {
		_, err := database.ExecContext(t.Context(), "UPDATE control_deliveries SET state = ?", state)
		require.NoError(t, err)
		for _, view := range []string{"control_response_answers", "auto_review_approvals"} {
			var got int32
			require.NoError(t, database.QueryRowContext(t.Context(), "SELECT state FROM "+view).Scan(&got))
			require.Equal(t, int32(state), got)
		}
	}
	_, err := database.ExecContext(t.Context(), "DELETE FROM agents WHERE id = 'enum-owner'")
	require.NoError(t, err)
	for _, table := range []string{"control_deliveries", "control_response_payloads", "auto_review_approval_payloads"} {
		var count int
		require.NoError(t, database.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&count))
		require.Zero(t, count)
	}
}

// TestControlResponseAnswerReportsItsAgentsProvider pins where the answers
// view takes agent_provider from. The payload stores no provider: the view
// joins the answering agent, which never changes provider.
func TestControlResponseAnswerReportsItsAgentsProvider(t *testing.T) {
	t.Parallel()

	sqlDB, err := db.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := t.Context()
	require.NoError(t, db.Migrate(ctx, sqlDB))
	q := gendb.New(sqlDB)
	require.NoError(t, q.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "codex-agent", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, dbtest.StoreControlResponse(ctx, sqlDB, gendb.ControlResponseAnswer{
		AgentID: "codex-agent", RequestID: "request", ClaimToken: "claim", AgentSessionID: "session",
		Decision: []byte(`{"allow":true}`),
	}))

	answer, err := q.GetControlResponseAnswer(ctx, gendb.GetControlResponseAnswerParams{
		AgentID: "codex-agent", RequestID: "request", ClaimToken: "claim",
	})
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, answer.AgentProvider)
	require.Equal(t, []byte(`{"allow":true}`), answer.Decision)
}

func TestControlRequestPersistsSpanIDAndPreservesOnSameInstance(t *testing.T) {
	t.Parallel()

	sqlDB, err := db.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := t.Context()
	require.NoError(t, db.Migrate(ctx, sqlDB))
	q := gendb.New(sqlDB)
	require.NoError(t, q.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	payload := []byte(`{"request_id":"req-1"}`)
	first, err := q.StoreControlRequest(ctx, gendb.StoreControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "sess-1", RequestID: "req-1",
		Payload: payload, ClaimToken: "claim-1", SourceSeq: 3, SpanID: "call-1",
	})
	require.NoError(t, err)
	assert.Equal(t, "call-1", first.SpanID)

	second, err := q.StoreControlRequest(ctx, gendb.StoreControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "sess-1", RequestID: "req-1",
		Payload: payload, ClaimToken: "claim-1", SourceSeq: 0, SpanID: "",
	})
	require.NoError(t, err)
	assert.Equal(t, "call-1", second.SpanID, "same-instance re-announcement with empty SpanID must preserve stored SpanID")
	assert.Equal(t, int64(3), second.SourceSeq)

	third, err := q.StoreControlRequest(ctx, gendb.StoreControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "sess-1", RequestID: "req-1",
		Payload: payload, ClaimToken: "claim-2", SourceSeq: 4, SpanID: "call-2",
	})
	require.NoError(t, err)
	assert.Equal(t, "call-2", third.SpanID, "a new claim token must replace SpanID")
}

func TestControlResponsePayloadCheckRejectsInvalidReservedSeqOrSpanLines(t *testing.T) {
	t.Parallel()

	sqlDB, err := db.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := t.Context()
	require.NoError(t, db.Migrate(ctx, sqlDB))
	q := gendb.New(sqlDB)
	require.NoError(t, q.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	claimDelivery := func(deliveryID, requestID string) {
		t.Helper()
		_, err := q.ClaimControlDelivery(ctx, gendb.ClaimControlDeliveryParams{
			ID: deliveryID, AgentID: "agent-1",
			Kind:        leapmuxv1.ControlDeliveryKind_CONTROL_DELIVERY_KIND_CONTROL_RESPONSE,
			OperationID: requestID, InstanceID: "claim-1",
			State: leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_PENDING,
		})
		require.NoError(t, err)
	}

	for _, tc := range []struct {
		name        string
		deliveryID  string
		reservedSeq int64
		spanLines   string
	}{
		{name: "negative reserved_seq", deliveryID: "bad-neg", reservedSeq: -1, spanLines: "[]"},
		{name: "empty span_lines", deliveryID: "bad-empty", reservedSeq: 1, spanLines: ""},
		{name: "non-empty span_lines with reserved_seq 0", deliveryID: "bad-unreserved", reservedSeq: 0, spanLines: `[{"span_id":"s1"}]`},
	} {
		claimDelivery(tc.deliveryID, tc.deliveryID)
		_, err := sqlDB.ExecContext(ctx,
			`INSERT INTO control_response_payloads (delivery_id, reserved_seq, span_lines) VALUES (?, ?, ?)`,
			tc.deliveryID, tc.reservedSeq, tc.spanLines,
		)
		require.ErrorContains(t, err, "CHECK constraint failed", tc.name)
	}

	claimDelivery("good-zero", "req-zero")
	_, err = sqlDB.ExecContext(ctx,
		`INSERT INTO control_response_payloads (delivery_id, reserved_seq, span_lines) VALUES ('good-zero', 0, '[]')`,
	)
	require.NoError(t, err)
	ansZero, err := q.GetControlResponseAnswer(ctx, gendb.GetControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-zero", ClaimToken: "claim-1",
	})
	require.NoError(t, err)
	assert.Zero(t, ansZero.ReservedSeq)
	assert.Equal(t, "[]", ansZero.SpanLines)

	const connectorJSON = `[{"span_id":"s1","color":1,"type":"connector"}]`
	claimDelivery("good-reserved", "req-reserved")
	_, err = sqlDB.ExecContext(ctx,
		`INSERT INTO control_response_payloads (delivery_id, reserved_seq, span_lines) VALUES ('good-reserved', 5, ?)`,
		connectorJSON,
	)
	require.NoError(t, err)
	ansReserved, err := q.GetControlResponseAnswer(ctx, gendb.GetControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-reserved", ClaimToken: "claim-1",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(5), ansReserved.ReservedSeq)
	assert.Equal(t, connectorJSON, ansReserved.SpanLines)
}
