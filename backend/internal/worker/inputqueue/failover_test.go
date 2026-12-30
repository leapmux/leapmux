package inputqueue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestMigrateQueueForFailover_PreservesScheduledInputAndReceipt(t *testing.T) {
	t.Parallel()
	database, queue := newStoreFixture(t)
	ctx := t.Context()
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	schedule := time.Now().UTC().Add(time.Hour).Truncate(time.Millisecond)
	sourceInput := NewItem{
		ID: "queued", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "inspect the results", ScheduledAt: &schedule,
		Attachments: []Attachment{{Filename: "results.txt", MimeType: "text/plain", Data: []byte("results")}},
	}
	_, err := queue.Enqueue(ctx, sourceInput)
	require.NoError(t, err)
	_, err = queue.SetPaused(ctx, "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
	require.NoError(t, err)

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := queue.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	require.Equal(t, FailoverQueueTransfer{Migrated: 1}, transfer)
	require.NoError(t, tx.Commit())

	old, err := queue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, old.Items)
	newState, err := queue.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, newState.Items, 1)
	assert.Equal(t, "queued", newState.Items[0].ID)
	assert.Equal(t, schedule, *newState.Items[0].ScheduledAt)
	assert.True(t, newState.Paused)

	sourceInput.AgentID = "successor"
	replayed, err := queue.Enqueue(ctx, sourceInput)
	require.NoError(t, err)
	assert.Len(t, replayed.Items, 1)
	sourceInput.Text = "different request"
	_, err = queue.Enqueue(ctx, sourceInput)
	assert.ErrorIs(t, err, ErrConflict)

	_, text, attachments, err := queue.BeginEdit(ctx, "successor", sourceInput.ID, "editor", false)
	require.NoError(t, err)
	assert.Equal(t, "inspect the results", text)
	require.Len(t, attachments, 1)
	assert.Equal(t, "results.txt", attachments[0].Filename)
	assert.Equal(t, "text/plain", attachments[0].MimeType)
	assert.Equal(t, []byte("results"), attachments[0].Data)
}

func TestMigrateQueueForFailover_EmptySourcePreservesStagedHandoff(t *testing.T) {
	t.Parallel()

	database, queue := newStoreFixture(t)
	ctx := t.Context()
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := queue.Enqueue(ctx, NewItem{
		ID: "handoff", AgentID: "successor", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "Continue the review.",
	})
	require.NoError(t, err)

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := queue.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	assert.Equal(t, FailoverQueueTransfer{}, transfer)
	require.NoError(t, tx.Commit())

	source, err := queue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, source.Items)
	successor, err := queue.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, successor.Items, 1)
	assert.Equal(t, "handoff", successor.Items[0].ID)
	assert.Equal(t, "Continue the review.", successor.Items[0].TextPreview)
	assert.False(t, successor.Paused)
}

func TestMigrateQueueForFailover_DoesNotStrandPortableInputBehindOldApproval(t *testing.T) {
	t.Parallel()

	database, queue := newStoreFixture(t)
	ctx := t.Context()
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := queue.Enqueue(ctx, NewItem{
		ID: "approval", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		Text: "Execute the approved plan.", PrepareContext: true,
	})
	require.NoError(t, err)
	require.NoError(t, dbtest.StoreControlResponse(ctx, database, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "plan-request", ClaimToken: "claim",
		State:   leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED,
		InputID: "approval", PlanApprovalSettings: []byte(`{"clearContext":true}`),
	}))
	_, err = queue.Enqueue(ctx, NewItem{
		ID: "message", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "Summarize the changes.",
	})
	require.NoError(t, err)

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := queue.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	require.Equal(t, FailoverQueueTransfer{Migrated: 1, Undelivered: 1}, transfer)
	require.NoError(t, tx.Commit())

	source, err := queue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, source.Items, 1)
	assert.Equal(t, "approval", source.Items[0].ID)
	prepared, _, err := queue.PrepareDispatch(ctx, "successor", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	assert.Equal(t, "message", prepared.Item.ID)
}
