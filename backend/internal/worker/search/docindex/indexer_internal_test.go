package docindex

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

func TestBackgroundCycleEnforcesBackfillDutyCycleWhileKeepingDrainResponsive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	dir := t.TempDir()
	wdb, err := workerdb.Open(filepath.Join(dir, "worker.db"), sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = wdb.Close() })
	require.NoError(t, workerdb.Migrate(ctx, wdb))

	_, err = wdb.ExecContext(ctx, `
		INSERT INTO agents (id, workspace_id, title, agent_provider)
		VALUES ('ag-dc', 'ws-dc', 'Duty Cycle', 1)`)
	require.NoError(t, err)

	// Insert 300 messages (> 2 backfill batches) and clear search_dirty so backfill has multiple steps.
	tx, err := wdb.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES (?, 'ag-dc', ?, 'sess-1', 1, ?, 1, '2026-01-01T10:00:00.000Z')`)
	require.NoError(t, err)
	for i := 1; i <= 300; i++ {
		_, err = stmt.ExecContext(ctx, fmt.Sprintf("m-dc-%03d", i), i, []byte(`{"content":"duty cycle backfill row"}`))
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	_, err = tx.ExecContext(ctx, `DELETE FROM search_dirty`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	store := NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	// Deterministic synthetic clock: first BackfillStep takes 100ms, imposing a 300ms cooldown (~25% duty cycle).
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var currentNs atomic.Int64
	currentNs.Store(base.UnixNano())
	var clockCalls atomic.Int64
	store.nowFunc = func() time.Time {
		n := clockCalls.Add(1)
		// Call 1: gate check (t=0); Call 2: start (t=0); Call 3: elapsed end (t=100ms); Call 4: cooldown base (t=100ms).
		if n == 3 {
			currentNs.Store(base.Add(100 * time.Millisecond).UnixNano())
		}
		return time.Unix(0, currentNs.Load()).UTC()
	}

	// Cycle 1: runs first backfill batch (128 docs) and sets cooldown until t=400ms (100ms + 3*100ms).
	store.runBackgroundCycle(ctx)
	assert.Equal(t, uint64(backfillBatchSize), store.Status(ctx).ChatDocCount)
	assert.Equal(t, base.Add(400*time.Millisecond), store.nextBackfillAt)

	// Add a live dirty message during the cooldown window (t=200ms).
	currentNs.Store(base.Add(200 * time.Millisecond).UnixNano())
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-live-hot', 'ag-dc', 999, 'sess-1', 1, ?, 1, '2026-01-01T12:00:00.000Z')`,
		[]byte(`{"content":"hot_live_dirty_during_cooldown"}`))
	require.NoError(t, err)

	// Cycle 2 during cooldown: DrainDirtyOnce MUST index m-live-hot while BackfillStep stays paused.
	store.runBackgroundCycle(ctx)
	assert.Equal(t, uint64(backfillBatchSize+1), store.Status(ctx).ChatDocCount,
		"backfill must stay paused during 3x cooldown while DrainDirtyOnce remains responsive")
	res, err := store.Search(ctx, SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("hot_live_dirty_during_cooldown"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)

	// Advance clock past cooldown (t=400ms): Cycle 3 resumes backfill.
	currentNs.Store(base.Add(400 * time.Millisecond).UnixNano())
	store.runBackgroundCycle(ctx)
	assert.Equal(t, uint64(2*backfillBatchSize+1), store.Status(ctx).ChatDocCount)
}
