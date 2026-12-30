package cleanup

import (
	"context"
	"log/slog"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/periodic"
)

const (
	cleanupInterval         = 1 * time.Hour
	cleanupRetention        = 7 * 24 * time.Hour
	tabReplacementRetention = 30 * 24 * time.Hour
	cleanupJitter           = 5 * time.Minute
	maxCleanupBatches       = 100
)

// StartLoop starts a background goroutine that periodically hard-deletes
// soft-deleted records whose deletion is older than the retention period.
//
// It skips the immediate startup pass (SkipFirstRun: true) and adds random
// jitter up to cleanupJitter before each sweep so a rolling deployment of
// multiple Hub replicas does not launch simultaneous bulk deletes at boot.
// StartLoop returns the channel that closes when the loop has stopped, so
// shutdown can join a pass in flight before the store closes. See
// periodic.Start for the contract.
func StartLoop(ctx context.Context, st store.Store) <-chan struct{} {
	return startLoop(ctx, st, nil)
}

func startLoop(ctx context.Context, st store.Store, clock quartz.Clock) <-chan struct{} {
	return periodic.Start(ctx, periodic.Schedule{
		Clock:        clock,
		Interval:     cleanupInterval,
		Jitter:       cleanupJitter,
		SkipFirstRun: true,
	}, func(ctx context.Context) {
		run(ctx, st)
	})
}

func run(ctx context.Context, st store.Store) {
	runAt(ctx, st, time.Now().UTC())
}

func runAt(ctx context.Context, st store.Store, now time.Time) {
	cutoff := now.Add(-cleanupRetention)
	cs := st.Cleanup()

	// step skips everything after a cancelled context, so a shutdown that ends
	// the loop mid-pass does not walk the remaining steps into a closed store,
	// logging "cleanup step failed" at Error for each one. The order below
	// still respects FK dependencies: child rows before parent rows, and
	// pin reservations/workspaces/workers refer to users.
	step := func(name string, fn func() (int64, error)) {
		if ctx.Err() != nil {
			return
		}
		cleanupStep(name, fn)
	}
	drainStep := func(name string, fn func() (int64, error)) {
		step(name, func() (int64, error) {
			return DrainUntilEmpty(ctx, maxCleanupBatches, fn)
		})
	}
	drainStep("expired sessions", func() (int64, error) { return cs.HardDeleteExpiredSessions(ctx, now) })
	drainStep("expired checkout pin reservations", func() (int64, error) {
		return cs.ExpirePinReservations(ctx, now.UnixMilli())
	})
	drainStep("expired tab replacements", func() (int64, error) {
		return st.Layout().DeleteExpiredTabReplacements(ctx, now.Add(-tabReplacementRetention), 256)
	})
	drainStep("expired retired replacement receipts", func() (int64, error) {
		return st.WorkerTabPublications().DeleteExpiredRetiredReplacements(ctx, now.Add(-tabReplacementRetention), 256)
	})
	drainStep("expired sealed automation events", func() (int64, error) {
		return st.AutomationMailbox().DeleteExpired(ctx, now, 256)
	})
	// Before the workspaces: a row of a deleted workspace stays while its title is not deleted.
	drainStep("account stores", func() (int64, error) { return store.CleanAccountStores(ctx, st, now) })
	drainStep("workspaces", func() (int64, error) { return cs.HardDeleteWorkspacesBefore(ctx, cutoff) })
	drainStep("workers", func() (int64, error) { return cs.HardDeleteWorkersBefore(ctx, cutoff) })
	drainStep("expired registration keys", func() (int64, error) { return cs.HardDeleteExpiredRegistrationKeysBefore(ctx, cutoff) })
	drainStep("stale pending emails", func() (int64, error) { return cs.ClearStalePendingEmails(ctx, cutoff) })
	drainStep("users", func() (int64, error) { return cs.HardDeleteUsersBefore(ctx, cutoff) })
	drainStep("expired OAuth authorization codes", func() (int64, error) {
		return cs.DeleteExpiredOAuthAuthorizationCodes(ctx, now)
	})
	// Hard-delete API tokens whose revocation is older than the retention
	// window. Same pattern as workspaces/users.
	drainStep("revoked API tokens", func() (int64, error) { return cs.DeleteRevokedAPITokensBefore(ctx, cutoff) })
	// A live token whose access expiry passed AND whose refresh window closed
	// can never authenticate or renew again, so the row only records history.
	// BOTH deadlines, because bearer validation reads expires_at alone: an
	// administrator can issue a credential with a year of access and ninety
	// days of refresh, and sweeping on the refresh column alone would delete
	// it while it still worked. The sweep uses the SAME retention margin as
	// the revoked rows, deliberately: a user whose CLI stopped working asks
	// days later, and the row is what answers them.
	drainStep("expired API tokens", func() (int64, error) { return cs.DeleteExpiredAPITokensBefore(ctx, cutoff) })
	// Delegation tokens are short-lived and high-churn (one per agent
	// spawn). Hard-delete revoked rows after the retention window so the
	// table does not grow without limit.
	drainStep("revoked delegation tokens", func() (int64, error) { return cs.DeleteRevokedDelegationTokensBefore(ctx, cutoff) })
	// Expired delegation tokens (TTL passed without an explicit revoke)
	// are also worth pruning eagerly since they accumulate one-per-spawn.
	drainStep("expired delegation tokens", func() (int64, error) { return cs.DeleteExpiredDelegationTokensBefore(ctx, now) })
	// Consumed captcha salts past their challenge expiry can no longer
	// verify anything, so the rows only add to table growth until this
	// sweep drops them.
	drainStep("expired altcha salts", func() (int64, error) { return cs.DeleteExpiredAltchaSalts(ctx, now) })
	drainStep("expired command receipts", func() (int64, error) {
		return cs.DeleteExpiredCommandReceipts(ctx, now)
	})
	drainStep("published revocation events", func() (int64, error) {
		return cs.CompactPublishedRevocationEvents(ctx, store.CompactRevocationEventsParams{
			Cutoff: cutoff,
		})
	})
	drainStep("stale user client acks", func() (int64, error) {
		return st.UserSync().PruneClientAcksBefore(ctx, cutoff)
	})
}

// DrainUntilEmpty runs a paged delete until it deletes nothing, a pass fails,
// the caller cancels the context, or it reaches maxPasses, and reports the
// running total.
//
// Terminating on deleted==0 rather than on a short page keeps every caller
// correct no matter what its query's internal LIMIT is, instead of duplicating
// that page size as a second source of truth in Go -- which could silently drift
// from the SQL and either stop the sweep early (a slow leak) or fire an extra
// no-op query. maxPasses is the runaway limit, not the expected pass count.
//
// A cancelled context returns the total WITHOUT an error: the store already
// committed the deleted rows and the next scheduled sweep picks up the
// remainder, so shutdown mid-drain is a pause, not a failure worth logging.
func DrainUntilEmpty(ctx context.Context, maxPasses int, pass func() (int64, error)) (int64, error) {
	var total int64
	for range maxPasses {
		if ctx.Err() != nil {
			return total, nil
		}
		deleted, err := pass()
		total += deleted
		if err != nil || deleted == 0 {
			return total, err
		}
	}
	return total, nil
}

func cleanupStep(name string, fn func() (int64, error)) {
	n, err := fn()
	if err != nil {
		slog.Error("cleanup step failed", "step", name, "error", err)
		return
	}
	if n > 0 {
		slog.Info("cleanup step complete", "step", name, "count", n)
	}
}
