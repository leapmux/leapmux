package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/db"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// runCleanup is one pass without the callbacks of the search and the side chats.
func runCleanup(ctx context.Context, database *sql.DB, inputs *inputqueue.Manager, now time.Time, onSnapshotsDeleted func()) {
	runCleanupWithSearch(ctx, database, inputs, now, onSnapshotsDeleted, nil, nil, nil)
}

// setupTestDB creates an in-memory SQLite database with migrations applied
// and returns the raw *sql.DB and a *gendb.Queries handle.
func setupTestDB(t *testing.T) (*sql.DB, *gendb.Queries) {
	t.Helper()
	sqlDB, err := db.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	err = db.Migrate(context.Background(), sqlDB)
	require.NoError(t, err)

	return sqlDB, gendb.New(sqlDB)
}

func TestCleanup_WorktreeSoftDelete(t *testing.T) {
	t.Parallel()

	_, queries := setupTestDB(t)
	ctx := context.Background()

	// Create a worktree.
	_, err := queries.CreateWorktree(ctx, gendb.CreateWorktreeParams{
		ID:           "wt-1",
		WorktreePath: "/tmp/wt1",
		RepoRoot:     "/repo",
		RepoGitDir:   regularRepositoryGitDirForTest(t, "/repo"),
		BranchName:   "feature-1",
	})
	require.NoError(t, err)

	// Soft-delete the worktree.
	err = queries.DeleteWorktree(ctx, "wt-1")
	require.NoError(t, err)

	// GetWorktreeByPath should return sql.ErrNoRows (soft-deleted worktree is invisible).
	_, err = queries.GetWorktreeByPath(ctx, "/tmp/wt1")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// GetWorktreeByID should still return the worktree with DeletedAt set.
	wt, err := queries.GetWorktreeByID(ctx, "wt-1")
	require.NoError(t, err)
	assert.True(t, wt.DeletedAt.Valid, "expected DeletedAt to be set after soft delete")
}

func TestCleanup_HardDeleteWorktreesBefore(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()

	// Create and soft-delete a worktree.
	_, err := queries.CreateWorktree(ctx, gendb.CreateWorktreeParams{
		ID:           "wt-old",
		WorktreePath: "/tmp/wt-old",
		RepoRoot:     "/repo",
		RepoGitDir:   regularRepositoryGitDirForTest(t, "/repo"),
		BranchName:   "old-branch",
	})
	require.NoError(t, err)

	err = queries.DeleteWorktree(ctx, "wt-old")
	require.NoError(t, err)

	// Backdate deleted_at to 8 days ago via raw SQL.
	eightDaysAgo := time.Now().UTC().Add(-8 * 24 * time.Hour).Format("2006-01-02T15:04:05.000Z")
	_, err = sqlDB.ExecContext(ctx, "UPDATE worktrees SET deleted_at = ? WHERE id = ?", eightDaysAgo, "wt-old")
	require.NoError(t, err)

	// Hard-delete worktrees older than 7 days.
	cutoff := sqltime.SQLiteNullTimeOf(time.Now().Add(-7 * 24 * time.Hour))
	result, err := queries.HardDeleteWorktreesBefore(ctx, cutoff)
	require.NoError(t, err)

	n, err := result.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	// The worktree should be completely gone.
	_, err = queries.GetWorktreeByID(ctx, "wt-old")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestCleanup_HardDeleteWorktreesBefore_RetainsRecent(t *testing.T) {
	t.Parallel()

	_, queries := setupTestDB(t)
	ctx := context.Background()

	// Create and soft-delete a worktree (recently deleted).
	_, err := queries.CreateWorktree(ctx, gendb.CreateWorktreeParams{
		ID:           "wt-recent",
		WorktreePath: "/tmp/wt-recent",
		RepoRoot:     "/repo",
		RepoGitDir:   regularRepositoryGitDirForTest(t, "/repo"),
		BranchName:   "recent-branch",
	})
	require.NoError(t, err)

	err = queries.DeleteWorktree(ctx, "wt-recent")
	require.NoError(t, err)

	// Hard-delete worktrees older than 7 days. The recent one should survive.
	cutoff := sqltime.SQLiteNullTimeOf(time.Now().Add(-7 * 24 * time.Hour))
	result, err := queries.HardDeleteWorktreesBefore(ctx, cutoff)
	require.NoError(t, err)

	n, err := result.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)

	// The worktree should still exist.
	wt, err := queries.GetWorktreeByID(ctx, "wt-recent")
	require.NoError(t, err)
	assert.Equal(t, "wt-recent", wt.ID)
	assert.True(t, wt.DeletedAt.Valid, "expected DeletedAt to still be set")
}

func TestCleanup_WorktreeTabsCascadeOnHardDelete(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()

	// Create a worktree and add a tab reference.
	_, err := queries.CreateWorktree(ctx, gendb.CreateWorktreeParams{
		ID:           "wt-cascade",
		WorktreePath: "/tmp/wt-cascade",
		RepoRoot:     "/repo",
		RepoGitDir:   regularRepositoryGitDirForTest(t, "/repo"),
		BranchName:   "cascade-branch",
	})
	require.NoError(t, err)

	err = queries.AddWorktreeTab(ctx, gendb.AddWorktreeTabParams{
		WorktreeID: "wt-cascade",
		TabType:    1, // TAB_TYPE_AGENT
		TabID:      "agent-1",
	})
	require.NoError(t, err)

	// Verify the tab reference exists.
	count, err := queries.CountWorktreeTabs(ctx, "wt-cascade")
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)

	// Soft-delete the worktree.
	err = queries.DeleteWorktree(ctx, "wt-cascade")
	require.NoError(t, err)

	// Backdate deleted_at to 8 days ago.
	eightDaysAgo := time.Now().UTC().Add(-8 * 24 * time.Hour).Format("2006-01-02T15:04:05.000Z")
	_, err = sqlDB.ExecContext(ctx, "UPDATE worktrees SET deleted_at = ? WHERE id = ?", eightDaysAgo, "wt-cascade")
	require.NoError(t, err)

	// Hard-delete.
	cutoff := sqltime.SQLiteNullTimeOf(time.Now().Add(-7 * 24 * time.Hour))
	result, err := queries.HardDeleteWorktreesBefore(ctx, cutoff)
	require.NoError(t, err)

	n, err := result.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	// The worktree should be gone.
	_, err = queries.GetWorktreeByID(ctx, "wt-cascade")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// The tab reference should also be gone (FK CASCADE).
	var tabCount int64
	err = sqlDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM worktree_tabs WHERE worktree_id = ?", "wt-cascade").Scan(&tabCount)
	require.NoError(t, err)
	assert.Equal(t, int64(0), tabCount, "expected tab references to be cascade-deleted")
}

// TestCleanup_SweepsSameInstantBoundaries pins the millisecond-exact boundary
// behavior of the three retention sweeps: stored timestamps and cutoffs are
// both canonical (SQLiteTime/SQLiteNullTime binds floor to the millisecond and
// serialize the canonical layout for both the stored rows and the cutoff),
// so `col < cutoff` must delete strictly-older rows and keep the exact-cutoff
// and newer rows even when everything shares the same second. The existing
// retention tests use multi-day gaps, which is exactly how the prior
// driver-layout cutoff bind (which missed every same-day row) shipped green.
func TestCleanup_SweepsSameInstantBoundaries(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()
	cutoffTime := time.Now().UTC().Truncate(time.Millisecond)
	cutoff := sqltime.SQLiteNullTimeOf(cutoffTime)

	seedAgent := func(id string, closedAt time.Time) {
		require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			ID: id, WorkingDir: "/tmp", Title: id, Options: "{}",
		}))
		_, err := sqlDB.ExecContext(ctx, "UPDATE agents SET closed_at = ? WHERE id = ?", timefmt.Format(closedAt), id)
		require.NoError(t, err)
	}
	seedAgent("agent-expired", cutoffTime.Add(-time.Millisecond))
	seedAgent("agent-at-cutoff", cutoffTime)
	seedAgent("agent-live", cutoffTime.Add(time.Millisecond))

	res, err := deleteClosedAgentsBefore(ctx, queries, cutoff)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "agents sweep must delete exactly the strictly-older same-second row")
	_, err = queries.GetAgentByID(ctx, "agent-expired")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	for _, keep := range []string{"agent-at-cutoff", "agent-live"} {
		_, err := queries.GetAgentByID(ctx, keep)
		assert.NoError(t, err)
	}

	seedTerminal := func(id string, closedAt time.Time) {
		require.NoError(t, queries.UpsertTerminal(ctx, gendb.UpsertTerminalParams{
			ID: id, WorkingDir: "/tmp", Shell: "/bin/zsh",
			Title: id, Cols: 80, Rows: 24, Screen: []byte{},
			ClosedAt: sqltime.SQLiteNullTimeOf(closedAt),
		}))
	}
	seedTerminal("term-expired", cutoffTime.Add(-time.Millisecond))
	seedTerminal("term-at-cutoff", cutoffTime)
	seedTerminal("term-live", cutoffTime.Add(time.Millisecond))

	res, err = deleteClosedTerminalsBefore(ctx, queries, cutoff)
	require.NoError(t, err)
	n, err = res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "terminals sweep must delete exactly the strictly-older same-second row")

	seedWorktree := func(id string, deletedAt time.Time) {
		_, cwErr := queries.CreateWorktree(ctx, gendb.CreateWorktreeParams{
			ID: id, WorktreePath: "/tmp/" + id, RepoRoot: "/repo", RepoGitDir: regularRepositoryGitDirForTest(t, "/repo"), BranchName: id,
		})
		require.NoError(t, cwErr)
		_, err := sqlDB.ExecContext(ctx, "UPDATE worktrees SET deleted_at = ? WHERE id = ?", timefmt.Format(deletedAt), id)
		require.NoError(t, err)
	}
	seedWorktree("wt-expired", cutoffTime.Add(-time.Millisecond))
	seedWorktree("wt-at-cutoff", cutoffTime)
	seedWorktree("wt-live", cutoffTime.Add(time.Millisecond))

	res, err = queries.HardDeleteWorktreesBefore(ctx, cutoff)
	require.NoError(t, err)
	n, err = res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "worktrees sweep must delete exactly the strictly-older same-second row")
}

// TestCloseAgentAndCloseTerminalAreIdempotent is the regression for a leak that
// made the retention sweep unreachable.
//
// The orphan reconciler re-closes rows it finds absent from the hub's list, and
// ListAllAgentIDs / ListAllTerminalIDs return closed rows too -- so without
// `AND closed_at IS NULL` every hourly pass re-stamped closed_at = now. The
// retention delete matches `closed_at < cutoff`, so a row whose timestamp keeps
// advancing can never fall past the cutoff: the rows, their cascaded messages,
// and the terminals' 100KB screen blobs accumulate for the machine's lifetime.
//
// Asserted by planting an OLD closed_at and re-closing: comparing two rapid
// closes would be flaky, since the timestamps could round to the same value and
// pass either way.
func TestCloseAgentAndCloseTerminalAreIdempotent(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()
	old := timefmt.Format(time.Now().Add(-30 * 24 * time.Hour))

	require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ID: "agent-1", WorkingDir: "/tmp"}))
	require.NoError(t, queries.UpsertTerminal(ctx, gendb.UpsertTerminalParams{
		ID: "term-1", Cols: 80, Rows: 24, Screen: []byte("screen"),
	}))
	_, err := sqlDB.ExecContext(ctx, `UPDATE agents SET closed_at = ? WHERE id = ?`, old, "agent-1")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `UPDATE terminals SET closed_at = ? WHERE id = ?`, old, "term-1")
	require.NoError(t, err)

	// What the reconciler does on every pass for a row the hub no longer lists.
	require.NoError(t, closeErr(queries.CloseAgent(ctx, "agent-1")))
	require.NoError(t, closeErr(queries.CloseTerminal(ctx, "term-1")))

	agent, err := queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, old, timefmt.Format(agent.ClosedAt.Time),
		"re-closing must not advance closed_at, or the retention sweep can never reclaim this row")

	terminal, err := queries.GetTerminal(ctx, "term-1")
	require.NoError(t, err)
	assert.Equal(t, old, timefmt.Format(terminal.ClosedAt.Time),
		"same for terminals, whose rows carry the screen blob")

	// And the row is now genuinely reachable by retention, which is the point.
	cutoff := sqltime.SQLiteNullTimeOf(time.Now().Add(-cleanupRetention))
	res, err := deleteClosedTerminalsBefore(ctx, queries, cutoff)
	require.NoError(t, err)
	affected, err := res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(1), affected, "the terminal must fall past the retention cutoff")
}

// closeErr discards the affected-row count from an :execresult tab close and
// returns just the error, so tests that only need the side effect can keep using
// require.NoError. CloseAgent / CloseTerminal report that count because
// closeTabCommon uses it to tell a live close from a re-close of an
// already-closed row.
func closeErr(_ sql.Result, err error) error { return err }

// TestCleanupRegistry_CloseDuringStartupWindowStillRetiresTheResource pins the
// mechanism that lets the orphan reconciler read only OPEN rows.
//
// A tab's row becomes durable (and therefore reapable) BEFORE spawnControlIPC
// registers its cleanup. A close landing in that window used to make run() a
// silent no-op, and the cleanup registered afterwards was fired by nobody: the
// tab's unix-socket listener stayed open and its delegation token unrevoked for
// the life of the worker process. The reconciler covered for it only by
// re-tearing-down closed rows on every pass.
func TestCleanupRegistry_CloseDuringStartupWindowStillRetiresTheResource(t *testing.T) {
	t.Parallel()

	var reg cleanupRegistry
	ran := 0

	// Row is durable; the cleanup did not arrive yet.
	reg.claim("tab-1")
	// A reap lands in the window.
	reg.closeTab("tab-1")
	require.Equal(t, 0, ran, "nothing to retire yet -- the resource does not exist")

	// The spawn finishes and registers. It must be retired IMMEDIATELY rather
	// than stored for a close that already happened.
	reg.register("tab-1", func() { ran++ })
	assert.Equal(t, 1, ran, "a cleanup arriving after its tab was closed must fire at once, not sit unreachable")

	// ...and only once: a later close must not double-fire it.
	reg.closeTab("tab-1")
	assert.Equal(t, 1, ran, "the cleanup must not run twice")
}

// TestCleanupRegistry_CloseAfterTheCleanupLandedStillTombstonesTheTab covers the
// OTHER order, which is the one closeTab exists for.
//
// A close runs its teardown BEFORE it stamps closed_at. A relaunch that lands
// between the two reads an open row, passes every guard, mints a socket and
// registers it -- and nothing runs that cleanup again, because the close already
// fired. Marking the tab on the way out is what makes that register retire the
// socket instead of storing it for a tab no client can see.
func TestCleanupRegistry_CloseAfterTheCleanupLandedStillTombstonesTheTab(t *testing.T) {
	t.Parallel()

	var reg cleanupRegistry
	first, second := 0, 0

	reg.claim("tab-1")
	reg.register("tab-1", func() { first++ })
	reg.closeTab("tab-1")
	require.Equal(t, 1, first, "the close retires the live cleanup")

	// The relaunch that raced the close.
	reg.replace("tab-1")
	reg.register("tab-1", func() { second++ })
	assert.Equal(t, 1, second,
		"a socket minted for a tab whose close already ran must be retired at once, not stored for nobody")
}

// TestCleanupRegistry_RetireIsNotAClose pins the half that the unconditional
// mark must NOT reach.
//
// A startup that rolls itself back retires its own resource, but the tab stays
// open and the user can restart it. Tombstoning there would make the next
// restart's register retire the socket it had just minted, so the process would
// come up with no remote control -- the exact failure the mark exists to
// prevent, caused by the mark.
func TestCleanupRegistry_RetireIsNotAClose(t *testing.T) {
	t.Parallel()

	var reg cleanupRegistry
	rolledBack, relaunched := 0, 0

	reg.claim("tab-1")
	reg.register("tab-1", func() { rolledBack++ })
	reg.retire("tab-1")
	require.Equal(t, 1, rolledBack, "the rollback retires its own resource")

	// The user restarts the tab. Its socket must survive registration.
	reg.claim("tab-1")
	reg.register("tab-1", func() { relaunched++ })
	assert.Zero(t, relaunched,
		"a rollback tombstoned a live tab; the restart retired the socket it had just minted")

	reg.closeTab("tab-1")
	assert.Equal(t, 1, relaunched, "the real close retires it")
}

// TestCleanupRegistry_NormalOrderAndAbandonedClaim covers the two paths that
// must NOT trigger the window behaviour: the ordinary
// register-then-run sequence, and a spawn that aborts before registering.
func TestCleanupRegistry_NormalOrderAndAbandonedClaim(t *testing.T) {
	t.Parallel()

	var reg cleanupRegistry

	// Ordinary order: claim, register, then close.
	ran := 0
	reg.claim("tab-ok")
	reg.register("tab-ok", func() { ran++ })
	assert.Equal(t, 0, ran, "registering must not fire the cleanup on its own")
	reg.closeTab("tab-ok")
	assert.Equal(t, 1, ran, "the close fires it")

	// A spawn that aborts before it registers leaves nothing behind, so a
	// rollback for that id retires nothing and tombstones nothing.
	reg.claim("tab-aborted")
	reg.abandonClaim("tab-aborted")
	reg.retire("tab-aborted")
	late := 0
	reg.register("tab-aborted", func() { late++ })
	assert.Equal(t, 0, late,
		"a rollback for a spawn that registered nothing must leave the tab live -- the user can still restart it")
}

// TestCleanup_DeleteClosedAgentsReclaimsChildAlongsideRoot pins that a CLOSED
// child agent row is reclaimed by the same retention sweep that deletes its
// root. Children soft-close with the tree (their closed_at is stamped when the
// root closes), and agents.parent_agent_id carries ON DELETE CASCADE, so once
// the sweep deletes the root the child is removed by the cascade -- it does not
// strand behind a parent that no longer exists.
//
// Both rows are backdated past the retention window; after the sweep BOTH must
// be gone. (RowsAffected reports only the explicit delete; the child is removed
// by the FK cascade, so the count is not a reliable signal here -- row
// existence is.)
func TestCleanup_DeleteClosedAgentsReclaimsChildAlongsideRoot(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()

	// Root + child, linked via parent_agent_id.
	require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "root-closed", WorkingDir: "/tmp",
	}))
	require.NoError(t, queries.CreateChildAgent(ctx, gendb.CreateChildAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "child-closed",
		ParentAgentID: sql.NullString{String: "root-closed", Valid: true},
		SpawnSpanID:   "span-1",
		WorkingDir:    "/tmp",
	}))

	// Backdate BOTH rows' closed_at past the retention window. A child soft-
	// closes with its tree, so both are stamped when the root closes.
	old := time.Now().UTC().Add(-(cleanupRetention + 24*time.Hour)).Format("2006-01-02T15:04:05.000Z")
	_, err := sqlDB.ExecContext(ctx, `UPDATE agents SET closed_at = ? WHERE id IN (?, ?)`,
		old, "root-closed", "child-closed")
	require.NoError(t, err)

	// The retention sweep: same cutoff runCleanup uses.
	cutoff := sqltime.SQLiteNullTimeOf(time.Now().Add(-cleanupRetention))
	_, err = deleteClosedAgentsBefore(ctx, queries, cutoff)
	require.NoError(t, err)

	// Both rows are gone -- the child does not strand behind a deleted root. The
	// child is reclaimed by the parent_agent_id ON DELETE CASCADE when the root
	// is removed, so a closed tree is fully reclaimed in one sweep.
	_, err = queries.GetAgentByID(ctx, "root-closed")
	assert.ErrorIs(t, err, sql.ErrNoRows, "the closed root must be reclaimed")
	_, err = queries.GetAgentByID(ctx, "child-closed")
	assert.ErrorIs(t, err, sql.ErrNoRows,
		"the closed child must be reclaimed alongside its root via the parent_agent_id cascade, not stranded")
}

// TestCleanup_DeleteClosedAgentsRetainsChildWhenRootRetained is the retention-
// window twin: when the closed tree is NEWER than the cutoff, the sweep retains
// BOTH the root and the child. The child shares the root's retention fate --
// it is not deleted out from under a root the sweep chose to keep.
func TestCleanup_DeleteClosedAgentsRetainsChildWhenRootRetained(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()

	require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "root-recent", WorkingDir: "/tmp",
	}))
	require.NoError(t, queries.CreateChildAgent(ctx, gendb.CreateChildAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "child-recent",
		ParentAgentID: sql.NullString{String: "root-recent", Valid: true},
		SpawnSpanID:   "span-2",
		WorkingDir:    "/tmp",
	}))

	// Stamp closed_at just inside the retention window (newer than the cutoff).
	recent := time.Now().UTC().Add(-(cleanupRetention - 24*time.Hour)).Format("2006-01-02T15:04:05.000Z")
	_, err := sqlDB.ExecContext(ctx, `UPDATE agents SET closed_at = ? WHERE id IN (?, ?)`,
		recent, "root-recent", "child-recent")
	require.NoError(t, err)

	cutoff := sqltime.SQLiteNullTimeOf(time.Now().Add(-cleanupRetention))
	res, err := deleteClosedAgentsBefore(ctx, queries, cutoff)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(0), n, "rows inside the retention window must not be reclaimed")

	for _, id := range []string{"root-recent", "child-recent"} {
		_, err := queries.GetAgentByID(ctx, id)
		assert.NoError(t, err, "%s must survive: it shares its root's retention fate", id)
	}
}

// The retention pass purges the row of a queued input that someone removed
// longer than inputqueue.RemovedInputRetention ago, by the queue's clock, and
// keeps the row of a later removal, which still turns a retry of its request
// into a repeat. The inputs that the queue holds stay.
func TestCleanup_PurgesRemovedAgentInputsPastTheirRetention(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := t.Context()
	require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	start := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	clock.Set(start).MustWait(ctx)
	store := inputqueue.NewStore(sqlDB, clock)
	enqueue := func(id string) {
		t.Helper()
		_, err := store.Enqueue(ctx, inputqueue.NewItem{
			ID: id, AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: id,
		})
		require.NoError(t, err)
	}
	enqueue("held")
	enqueue("removed-first")
	_, err := store.Delete(ctx, "agent-1", "removed-first")
	require.NoError(t, err)
	clock.Set(start.Add(time.Hour)).MustWait(ctx)
	enqueue("removed-later")
	_, err = store.Delete(ctx, "agent-1", "removed-later")
	require.NoError(t, err)

	// The first removal is just past the retention, and the later one is not.
	clock.Set(start.Add(inputqueue.RemovedInputRetention + time.Millisecond)).MustWait(ctx)
	inputs := inputqueue.NewManager(store, nil, nil)
	t.Cleanup(inputs.StopAndWait)
	runCleanup(ctx, sqlDB, inputs, clock.Now(), nil)

	rowIDs := func(table string) []string {
		rows, err := sqlDB.QueryContext(ctx, `SELECT id FROM `+table+` ORDER BY id`)
		require.NoError(t, err)
		defer func() { require.NoError(t, rows.Close()) }()
		var ids []string
		for rows.Next() {
			var id string
			require.NoError(t, rows.Scan(&id))
			ids = append(ids, id)
		}
		require.NoError(t, rows.Err())
		return ids
	}
	assert.Equal(t, []string{"held"}, rowIDs("agent_input_queue_items"))
	assert.Equal(t, []string{"removed-later"}, rowIDs("agent_input_queue_removed"))
	snapshot, err := store.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "held", snapshot.Items[0].ID)
}

// A close normally clears the attention row of its tab. A Worker that stops between the close and
// that step leaves the row, and no later event reaches it, because the tab never opens again.
func TestRunCleanupDeletesAttentionOfClosedTabs(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	const agentType, terminalType = leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL

	attention := func(tabType leapmuxv1.TabType, id string) {
		kind := leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED
		_, err := queries.UpsertTabAttention(ctx, gendb.UpsertTabAttentionParams{
			TabID: id, TabType: tabType, AttentionKind: &kind,
			OccurredAt: sqltime.SQLiteNullTimeOf(now), UpdatedAt: sqltime.NewSQLiteTime(now),
		})
		require.NoError(t, err)
	}
	for _, id := range []string{"agent-open", "agent-closed"} {
		require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ID: id, WorkingDir: "/tmp", Options: "{}",
		}))
		attention(agentType, id)
	}
	// The close is recent, so the retention keeps the row of the agent itself.
	_, err := sqlDB.ExecContext(ctx, "UPDATE agents SET closed_at = ? WHERE id = 'agent-closed'", timefmt.Format(now))
	require.NoError(t, err)
	for id, closedAt := range map[string]sqltime.SQLiteNullTime{"term-open": {}, "term-closed": sqltime.SQLiteNullTimeOf(now)} {
		require.NoError(t, queries.UpsertTerminal(ctx, gendb.UpsertTerminalParams{
			ID: id, WorkingDir: "/tmp", Shell: "/bin/sh", Cols: 80, Rows: 24, Screen: []byte{}, ClosedAt: closedAt,
		}))
		attention(terminalType, id)
	}
	// The row of the tab itself is gone.
	attention(agentType, "agent-gone")
	attention(terminalType, "term-gone")

	inputs := inputqueue.NewManager(inputqueue.NewStore(sqlDB, quartz.NewReal()), nil, nil)
	t.Cleanup(inputs.StopAndWait)
	runCleanup(ctx, sqlDB, inputs, now, nil)

	rows, err := queries.ListUnackedTabAttention(ctx)
	require.NoError(t, err)
	var kept []string
	for _, row := range rows {
		kept = append(kept, row.TabID)
	}
	assert.Equal(t, []string{"agent-open", "term-open"}, kept)
	_, err = queries.GetAgentByID(ctx, "agent-closed")
	assert.NoError(t, err)
}

// Shutdown cancels a retention pass in progress and waits for it. A query that the
// cancel ended is the stop working, so it is no failure to report. A query that
// fails on a live context still is.
//
// Not parallel: it captures the process-global default logger.
func TestCleanupStep_LogsAFailureOnlyWhenTheContextIsLive(t *testing.T) {
	const failureLog = "cleanup step failed"
	failing := func() (sql.Result, error) { return nil, errors.New("disk I/O error") }

	t.Run("a live context", func(t *testing.T) {
		logs := testutil.CaptureDefaultLogger(t)
		cleanupStep(context.Background(), "agents", failing)
		assert.Contains(t, logs.String(), failureLog)
	})

	t.Run("a canceled context", func(t *testing.T) {
		logs := testutil.CaptureDefaultLogger(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cleanupStep(ctx, "agents", func() (sql.Result, error) { return nil, ctx.Err() })
		assert.NotContains(t, logs.String(), failureLog)
	})
}

func TestCleanupRetainsRetiringProcessCheckoutReferences(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := testutil.WallClockContext(t)
	repo := initRepo(t)
	for _, test := range []struct {
		id   string
		kind leapmuxv1.TabType
	}{
		{"retiring-agent", leapmuxv1.TabType_TAB_TYPE_AGENT},
		{"canceling-terminal", leapmuxv1.TabType_TAB_TYPE_TERMINAL},
	} {
		t.Run(test.id, func(t *testing.T) {
			checkout := createWorktreeForTest(t, svc, repo, test.id)
			info, err := queryGitPathInfo(ctx, checkout.WorkingDir)
			require.NoError(t, err)
			if test.kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
				createAgentForPath(t, svc, test.id, checkout.WorkingDir)
			} else {
				createTerminalForPath(t, svc, test.id, checkout.WorkingDir)
			}
			key := gendb.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: test.id}
			require.NoError(t, svc.Queries.InsertTabCreation(ctx, gendb.InsertTabCreationParams{
				UserID: key.UserID, WorkerID: key.WorkerID, TabID: key.TabID, TabType: int64(test.kind),
				RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
				RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted,
			}))
			old := timefmt.Format(time.Now().Add(-cleanupRetention - 24*time.Hour))
			var finish func()
			if test.kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
				_, err = svc.DB.ExecContext(ctx, "UPDATE agents SET closed_at = ? WHERE id = ?", old, test.id)
				require.NoError(t, err)
				params := gendb.SetTabTeardownPendingParams{UserID: key.UserID, WorkerID: key.WorkerID, TabID: key.TabID, TabType: int64(test.kind)}
				_, err = svc.Queries.SetTabTeardownPending(ctx, params)
				require.NoError(t, err)
				finish = func() {
					_, err := svc.Queries.FinishTabTeardown(ctx, gendb.FinishTabTeardownParams(params))
					require.NoError(t, err)
				}
			} else {
				_, err = svc.DB.ExecContext(ctx, "UPDATE terminals SET closed_at = ? WHERE id = ?", old, test.id)
				require.NoError(t, err)
				_, err = svc.DB.ExecContext(ctx, "UPDATE tab_creations SET state = ?, cancel_mode = ?, cancel_action = ? WHERE user_id = ? AND worker_id = ? AND tab_id = ?",
					creationCancelRequested, int64(cancelRetired), int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP), key.UserID, key.WorkerID, key.TabID)
				require.NoError(t, err)
				finish = func() {
					_, err := svc.Queries.FinishTabCreationCancel(ctx, gendb.FinishTabCreationCancelParams{
						State: creationCanceled, CloseResponsePayload: sql.Null[[]byte]{V: []byte{}, Valid: true},
						UserID: key.UserID, WorkerID: key.WorkerID, TabID: key.TabID, State_2: creationCancelRequested,
					})
					require.NoError(t, err)
				}
			}
			remove := func() *leapmuxv1.RemoveReviewedWorktreeResponse {
				t.Helper()
				token := storeWorktreeRemovalTestSelection(t, svc, svc.RegisteredBy(), info)
				writer := newTestWriter()
				dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure,
					&leapmuxv1.RemoveReviewedWorktreeRequest{Path: checkout.WorkingDir, RemovalSelectionId: token}, writer)
				require.Empty(t, writer.rejections())
				require.Len(t, writer.responsesSnapshot(), 1)
				var response leapmuxv1.RemoveReviewedWorktreeResponse
				require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &response))
				return &response
			}
			runCleanup(ctx, svc.DB, svc.InputQueue, time.Now(), nil)
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, remove().GetOutcome())
			require.DirExists(t, checkout.WorkingDir)

			finish()
			runCleanup(ctx, svc.DB, svc.InputQueue, time.Now(), nil)
			if test.kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
				_, err = svc.Queries.GetAgentByID(ctx, test.id)
			} else {
				_, err = svc.Queries.GetTerminal(ctx, test.id)
			}
			require.ErrorIs(t, err, sql.ErrNoRows)
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, remove().GetOutcome())
		})
	}
}

func TestCleanupWithSearchTriggersScrubAndAllowsNilCallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	now := time.Now().UTC()
	expired := now.Add(-10 * 24 * time.Hour)
	expiredStr := timefmt.Format(expired)
	owner := svc.RegisteredBy().String()

	// 1. Expired closed agent triggers search physical scrub.
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-cleanup-scrub",
		WorkingDir:    "/tmp",
		Title:         "Expired Agent",
		Options:       "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `UPDATE agents SET closed_at = ? WHERE id = 'agent-cleanup-scrub'`, expiredStr)
	require.NoError(t, err)

	var scrubCalls int
	var pruneCalls int
	runCleanupWithSearch(ctx, svc.DB, svc.InputQueue, now, nil, func() {
		scrubCalls++
	}, func(context.Context) {
		pruneCalls++
	}, nil)
	assert.Equal(t, 1, scrubCalls, "deleting an expired closed agent must trigger search physical scrub")
	assert.Equal(t, 1, pruneCalls, "cleanup must prune missing indexed code roots")

	// 2. Expired standalone artifact family triggers search physical scrub.
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
		VALUES ('snap-cleanup-exp', ?, 1, 'text/plain', 'exp.txt', ?, 1, 3)`,
		int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN), []byte("old"))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, retained_in_library, latest_revision_created_at, created_at)
		VALUES ('fam-cleanup-exp', ?, 0, ?, ?)`, owner, expiredStr, expiredStr)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
		VALUES ('rev-cleanup-exp', 'fam-cleanup-exp', 1, 'snap-cleanup-exp', 'Expired Artifact', ?)`, expiredStr)
	require.NoError(t, err)

	runCleanupWithSearch(ctx, svc.DB, svc.InputQueue, now, nil, func() {
		scrubCalls++
	}, nil, nil)
	assert.Equal(t, 2, scrubCalls, "deleting an expired artifact family must trigger search physical scrub")
	_, err = svc.Queries.GetArtifactFamilyOwner(ctx, gendb.GetArtifactFamilyOwnerParams{OwnerUserID: owner, ID: "fam-cleanup-exp"})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// 3. Expired artifact group triggers search physical scrub.
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, retained_in_library, created_at, updated_at)
		VALUES ('grp-cleanup-exp', ?, 'grp-cleanup-exp', 0, '', 'Expired Group', 'summary', 0, ?, ?)`,
		owner, expiredStr, expiredStr)
	require.NoError(t, err)

	runCleanupWithSearch(ctx, svc.DB, svc.InputQueue, now, nil, func() {
		scrubCalls++
	}, nil, nil)
	assert.Equal(t, 3, scrubCalls, "deleting an expired artifact group must trigger search physical scrub")
	var grpCount int
	require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_groups WHERE id = 'grp-cleanup-exp'`).Scan(&grpCount))
	assert.Equal(t, 0, grpCount)

	// 4. Nil callback safety when deleting an expired row and when nothing is deleted.
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, retained_in_library, created_at, updated_at)
		VALUES ('grp-cleanup-nil', ?, 'grp-cleanup-nil', 0, '', 'Expired Nil Callback Group', 'summary', 0, ?, ?)`,
		owner, expiredStr, expiredStr)
	require.NoError(t, err)
	runCleanupWithSearch(ctx, svc.DB, svc.InputQueue, now, nil, nil, nil, nil)
	runCleanupWithSearch(ctx, svc.DB, svc.InputQueue, now, nil, nil, nil, nil)
}

func TestCleanup_DeletesSideChats30DaysAfterTheirLastQuestion(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	sqlDB, queries := svc.DB, svc.Queries
	ctx := t.Context()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for id, age := range map[string]time.Duration{
		"older": sideChatRetention + time.Second, "exact": sideChatRetention, "younger": sideChatRetention - time.Second,
	} {
		asked := sqltime.NewSQLiteTime(now.Add(-age))
		// The retention starts at the last question, so the age of the chat does not count.
		require.NoError(t, queries.CreateSideChat(ctx, gendb.CreateSideChatParams{
			ID: id, UserID: "user", WorkspaceID: "ws", Source: []byte{1}, CreatedAt: sqltime.NewSQLiteTime(now.Add(-90 * 24 * time.Hour)), LastAskedAt: asked,
		}))
		require.NoError(t, queries.CreateSideChatTurn(ctx, gendb.CreateSideChatTurnParams{
			ID: id, ChatID: id, Ordinal: 1, AgentID: "agent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options: "{}", RequestedOptions: "{}", Question: "q", State: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED, AskedAt: asked,
		}))
	}
	for _, id := range []string{"older", "exact", "younger"} {
		_, err := sqlDB.ExecContext(ctx, "INSERT INTO side_chat_steps(turn_id, ordinal, message) VALUES (?, 1, X'01')", id)
		require.NoError(t, err)
	}
	var reported []gendb.DeleteSideChatsBeforeRow
	runCleanupWithSearch(ctx, sqlDB, svc.InputQueue, now, nil, nil, nil, func(row gendb.DeleteSideChatsBeforeRow) { reported = append(reported, row) })
	assert.Equal(t, []gendb.DeleteSideChatsBeforeRow{{ID: "older", UserID: "user", WorkspaceID: "ws"}}, reported)
	for table, column := range map[string]string{"side_chats": "id", "side_chat_turns": "id", "side_chat_steps": "turn_id"} {
		rows, err := sqlDB.QueryContext(ctx, "SELECT "+column+" FROM "+table+" ORDER BY 1")
		require.NoError(t, err)
		var ids []string
		for rows.Next() {
			var id string
			require.NoError(t, rows.Scan(&id))
			ids = append(ids, id)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		assert.Equal(t, []string{"exact", "younger"}, ids, table)
	}
}
