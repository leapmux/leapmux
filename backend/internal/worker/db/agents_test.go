package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	queries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestAdvanceAgentReadPosition(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))

	_, err = connection.ExecContext(t.Context(), `INSERT INTO agents (id, message_seq_hwm) VALUES ('agent-1', 10)`)
	require.NoError(t, err)

	q := queries.New(connection)
	baseTime := time.Date(2026, 11, 26, 13, 0, 0, 0, time.UTC)

	steps := []struct {
		seq     int64
		at      time.Time
		wantSeq int64
	}{
		{seq: 4, at: baseTime.Add(1 * time.Minute), wantSeq: 4},
		{seq: 2, at: baseTime.Add(2 * time.Minute), wantSeq: 4},
		{seq: 50, at: baseTime.Add(3 * time.Minute), wantSeq: 10},
		{seq: 0, at: baseTime.Add(4 * time.Minute), wantSeq: 10},
	}

	for _, step := range steps {
		at := step.at
		rows, err := q.AdvanceAgentReadPosition(t.Context(), queries.AdvanceAgentReadPositionParams{
			Seq:    step.seq,
			ReadAt: sqltime.NewSQLiteNullTime(&at),
			ID:     "agent-1",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), rows)

		agentRow, err := q.GetAgentByID(t.Context(), "agent-1")
		require.NoError(t, err)
		assert.Equal(t, step.wantSeq, agentRow.ReadSeq)
		require.True(t, agentRow.ReadAt.Valid)
		assert.True(t, agentRow.ReadAt.Time.Equal(at), "expected read_at %v, got %v", at, agentRow.ReadAt.Time)
	}

	later := baseTime.Add(5 * time.Minute)
	rows, err := q.AdvanceAgentReadPosition(t.Context(), queries.AdvanceAgentReadPositionParams{
		Seq:    5,
		ReadAt: sqltime.NewSQLiteNullTime(&later),
		ID:     "unknown-agent",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), rows)
}

func TestUpdateAgentSessionHandlePreservesSessionStartSeq(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, q := openMigratedWorkerDB(t)
	require.NoError(t, q.CreateAgent(ctx, queries.CreateAgentParams{
		ID:                     "agent-1",
		WorkingDir:             t.TempDir(),
		AgentProvider:          leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		PendingResumeSessionID: "pending",
	}))
	require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-uuid-1",
	}))
	_, err := q.CreateMessage(ctx, queries.CreateMessageParams{
		ID:                             "user-1",
		AgentID:                        "agent-1",
		AgentSessionID:                 "session-uuid-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:                        []byte(`{"content":"hi"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SpanLines:                      "[]",
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now().UTC()),
	})
	require.NoError(t, err)

	require.NoError(t, q.UpdateAgentSessionHandle(ctx, queries.UpdateAgentSessionHandleParams{
		ResumeHandle: "/moved/s1.jsonl",
		ID:           "agent-1",
	}))

	agentRow, err := q.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "session-uuid-1", agentRow.AgentSessionID, "UpdateAgentSessionHandle must leave immutable agent_session_id untouched")
	assert.Equal(t, "/moved/s1.jsonl", agentRow.ResumeHandle)
	assert.Empty(t, agentRow.PendingResumeSessionID)
	assert.Zero(t, agentRow.SessionStartSeq, "UpdateAgentSessionHandle must not advance session_start_seq")

	hasUser, err := q.HasUserMessages(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, hasUser, "HasUserMessages must stay true after a handle-only update")

	// Replacing agent_session_id clears stale resume_handle, while re-confirming the same ID keeps it.
	require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-uuid-1",
	}))
	agentRow, err = q.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "/moved/s1.jsonl", agentRow.ResumeHandle, "same-session UpdateAgentSessionID must keep resume_handle")

	require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-uuid-2",
	}))
	agentRow, err = q.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "session-uuid-2", agentRow.AgentSessionID)
	assert.Empty(t, agentRow.ResumeHandle, "new session ID must clear stale resume_handle")
}
