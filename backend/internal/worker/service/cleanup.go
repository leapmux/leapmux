package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/periodic"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const (
	cleanupInterval  = 1 * time.Hour
	cleanupRetention = 7 * 24 * time.Hour
	// sideChatRetention starts at the last question of a side chat.
	sideChatRetention = 30 * 24 * time.Hour
	cleanupJitter     = 5 * time.Minute
	cleanupBatchDelay = 50 * time.Millisecond
	// computerAuditRetention is how long the activity log of the desktops keeps an entry.
	computerAuditRetention = 90 * 24 * time.Hour
)

// StartCleanupLoop starts a background goroutine that periodically deletes what
// no longer has a use (see runRetentionCleanup). A random jitter of up to
// cleanupJitter is added before each run. The returned channel closes after the
// loop stops.
func (svc *Service) StartCleanupLoop(ctx context.Context) <-chan struct{} {
	return periodic.Start(ctx, periodic.Schedule{Interval: cleanupInterval, Jitter: cleanupJitter}, func(ctx context.Context) {
		svc.runRetentionCleanup(ctx, svc.Clock.Now())
	})
}

// runRetentionCleanup hard-deletes:
//   - the agents, the terminals, and the worktrees that have been closed or
//     deleted for longer than the retention period
//   - expired unreferenced artifacts and artifact groups
//   - the attention rows of tabs that are not open
//   - the tasks for AGENTS.md that the user started longer than
//     memoryIncorporationRetention ago
//   - the side chats whose last question is older than sideChatRetention
//   - the Computer activity log entries older than computerAuditRetention
//   - the rows of the queued inputs that someone removed longer than
//     inputqueue.RemovedInputRetention ago
//
// It also drops the indexed code roots that are no longer on the disk. After a
// pass that deleted agents or artifacts, search.db physically erases their text.
func (svc *Service) runRetentionCleanup(ctx context.Context, now time.Time) {
	runCleanupWithSearch(ctx, svc.DB, svc.InputQueue, now, svc.PurgeArtifactCaches, svc.Search.RequestPhysicalScrub, svc.Search.PruneMissingCodeRoots, svc.SideChatExpired)
}

// StartOrphanSweepLoop starts a background goroutine that periodically reclaims the
// in-memory tracker state of agents the DB no longer lists as open (see
// SweepOrphanedAgentState). Shares the cleanup cadence and jitter. The returned
// channel closes after the loop stops.
func (svc *Service) StartOrphanSweepLoop(ctx context.Context) <-chan struct{} {
	return periodic.Start(ctx, periodic.Schedule{Interval: cleanupInterval, Jitter: cleanupJitter}, func(context.Context) {
		svc.SweepOrphanedAgentState()
	})
}

// SweepOrphanedAgentState reclaims the in-memory tracker state of agents that are
// gone for good -- closed or deleted in the DB and not running -- but were never
// routed through a cleanup path. It backstops the per-exit handler, which
// deliberately keeps the trackers (ClearPendingControlRequests, not CleanupAgent) so
// a relaunch can consolidate notifications. Open-but-inactive agents are LEFT ALONE:
// their state is intentionally retained for a possible relaunch; only agents the DB no
// longer lists as open are reclaimed.
func (svc *Service) SweepOrphanedAgentState() {
	tracked := svc.Output.TrackedAgentIDs()
	if len(tracked) == 0 {
		return
	}
	openIDs, err := svc.Queries.ListAllOpenAgentIDs(bgCtx())
	if err != nil {
		slog.Error("orphan sweep: list open agents", "error", err)
		return
	}
	open := make(map[string]struct{}, len(openIDs))
	for _, id := range openIDs {
		open[id] = struct{}{}
	}
	var swept int
	for _, id := range tracked {
		if _, isOpen := open[id]; isOpen {
			continue // open agent: state retained for a possible relaunch
		}
		if svc.Agents.HasAgent(id) {
			continue // still running (defensive; a running agent should be open)
		}
		svc.Output.CleanupAgent(id)
		svc.Output.ForgetAgentGenerationState(id)
		swept++
	}
	if swept > 0 {
		slog.Info("orphan sweep: reclaimed in-memory agent state", "count", swept)
	}
}

// runCleanupWithSearch is one pass of the retention cleanup. Each callback can be nil:
//   - onSnapshotsDeleted runs after the pass deleted the content of an artifact.
//   - onSearchDeleted runs after the pass deleted agents, artifacts, or artifact groups.
//   - onCodeRootsPruned runs once in each pass.
//   - onSideChatDeleted runs for each side chat that the pass deleted.
func runCleanupWithSearch(ctx context.Context, database *sql.DB, inputs *inputqueue.Manager, now time.Time, onSnapshotsDeleted, onSearchDeleted func(), onCodeRootsPruned func(context.Context), onSideChatDeleted func(db.DeleteSideChatsBeforeRow)) {
	// Bound as a SQLiteNullTime: the sweeps compare closed_at/deleted_at as raw
	// strings, so the cutoff must be byte-exact against the stored bytes.
	// SQLiteNullTime.Value() emits the canonical strftime layout; a raw time.Time
	// bind would serialize in the driver's own layout (and is now a compile
	// error) and skip every same-day row.
	cutoff := sqltime.SQLiteNullTimeOf(now.Add(-cleanupRetention))
	queries := db.New(database)

	var searchDeleted int64
	searchDeleted += cleanupStepCount(ctx, "agents", func() (sql.Result, error) { return deleteClosedAgentsBefore(ctx, queries, cutoff) })
	searchDeleted += cleanupStepCount(ctx, "artifact families", func() (sql.Result, error) {
		return removeExpiredArtifacts(ctx, database, queries, sqltime.NewSQLiteTime(cutoff.Time), onSnapshotsDeleted)
	})
	// A step of its own, so that a pass without an expired standalone artifact
	// still collects the groups.
	searchDeleted += cleanupStepCount(ctx, "artifact groups", func() (sql.Result, error) {
		return removeExpiredArtifactGroups(ctx, database, queries, cutoff, onSnapshotsDeleted)
	})
	if searchDeleted > 0 && onSearchDeleted != nil {
		onSearchDeleted()
	}
	cleanupStep(ctx, "terminals", func() (sql.Result, error) { return deleteClosedTerminalsBefore(ctx, queries, cutoff) })
	cleanupStep(ctx, "worktrees", func() (sql.Result, error) { return queries.HardDeleteWorktreesBefore(ctx, cutoff) })
	if onCodeRootsPruned != nil {
		onCodeRootsPruned(ctx)
	}
	// No retention: a closed tab never needs attention again. The close clears the
	// row itself, unless the Worker stops between the two.
	cleanupStep(ctx, "attention of closed tabs", func() (sql.Result, error) {
		return queries.DeleteClosedTabAttention(ctx, db.DeleteClosedTabAttentionParams{
			AgentTabType:    leapmuxv1.TabType_TAB_TYPE_AGENT,
			TerminalTabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL,
		})
	})
	cleanupStep(ctx, "tasks for AGENTS.md", func() (sql.Result, error) {
		return queries.DeleteMemoryIncorporationsBefore(ctx, sqltime.NewSQLiteTime(now.Add(-memoryIncorporationRetention)))
	})
	cleanupStep(ctx, "side chats", func() (sql.Result, error) {
		deleted, err := queries.DeleteSideChatsBefore(ctx, sqltime.NewSQLiteTime(now.Add(-sideChatRetention)))
		if onSideChatDeleted != nil {
			for _, row := range deleted {
				onSideChatDeleted(row)
			}
		}
		return driver.RowsAffected(len(deleted)), err
	})
	cleanupStep(ctx, "activity of desktops", func() (sql.Result, error) {
		return queries.DeleteComputerAuditLogBefore(ctx, now.Add(-computerAuditRetention).UnixMilli())
	})
	// The queue computes its own cutoff, from the clock that stamped each
	// removal, with its own retention.
	cleanupStep(ctx, "removed agent inputs", func() (sql.Result, error) { return inputs.PurgeRemoved(ctx) })
}

func removeExpiredArtifacts(ctx context.Context, database *sql.DB, queries *db.Queries, cutoff sqltime.SQLiteTime, onSnapshotsDeleted func()) (sql.Result, error) {
	return sweepArtifacts(ctx, database, queries, onSnapshotsDeleted, func(q *db.Queries) (sql.Result, error) {
		return q.DeleteExpiredArtifactFamilies(ctx, db.DeleteExpiredArtifactFamiliesParams{Cutoff: cutoff, BatchSize: contracts.MaxArtifactBatch})
	})
}

func removeExpiredArtifactGroups(ctx context.Context, database *sql.DB, queries *db.Queries, cutoff sqltime.SQLiteNullTime, onSnapshotsDeleted func()) (sql.Result, error) {
	return sweepArtifacts(ctx, database, queries, onSnapshotsDeleted, func(q *db.Queries) (sql.Result, error) {
		return q.DeleteExpiredArtifactGroups(ctx, db.DeleteExpiredArtifactGroupsParams{Cutoff: cutoff, BatchSize: contracts.MaxArtifactBatch})
	})
}

// sweepArtifacts deletes expired rows and the content that no revision uses after
// that, in one transaction.
func sweepArtifacts(ctx context.Context, database *sql.DB, queries *db.Queries, onSnapshotsDeleted func(), sweep func(*db.Queries) (sql.Result, error)) (sql.Result, error) {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := queries.WithTx(tx)
	result, err := sweep(q)
	if err != nil {
		return nil, err
	}
	deletedSnapshots, err := q.DeleteUnreferencedArtifactSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if deletedSnapshots > 0 && onSnapshotsDeleted != nil {
		onSnapshotsDeleted()
	}
	return result, nil
}

func deleteClosedAgentsBefore(ctx context.Context, queries *db.Queries, cutoff sqltime.SQLiteNullTime) (sql.Result, error) {
	return queries.DeleteClosedAgentsBefore(ctx, db.DeleteClosedAgentsBeforeParams{
		Cutoff: cutoff, TabType: int64(leapmuxv1.TabType_TAB_TYPE_AGENT), CancelRequestedState: creationCancelRequested,
	})
}

func deleteClosedTerminalsBefore(ctx context.Context, queries *db.Queries, cutoff sqltime.SQLiteNullTime) (sql.Result, error) {
	return queries.DeleteClosedTerminalsBefore(ctx, db.DeleteClosedTerminalsBeforeParams{
		Cutoff: cutoff, TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL), CancelRequestedState: creationCancelRequested,
	})
}

func cleanupStep(ctx context.Context, name string, fn func() (sql.Result, error)) {
	cleanupStepCount(ctx, name, fn)
}

func cleanupStepCount(ctx context.Context, name string, fn func() (sql.Result, error)) int64 {
	var total int64

loop:
	for {
		res, err := fn()
		if err != nil {
			// Shutdown cancels a pass in progress and waits for it, so a query
			// that the cancel ended is no failure.
			if ctx.Err() == nil {
				slog.Error("cleanup step failed", "step", name, "error", err)
			}
			return total
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			break
		}
		total += n

		timer := time.NewTimer(cleanupBatchDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			break loop
		case <-timer.C:
		}
	}

	if total > 0 {
		slog.Info("cleanup step complete", "step", name, "count", total)
	}
	return total
}
