package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
