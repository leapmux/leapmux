package cleanup

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func setupTestStore(t *testing.T) store.TestableStore {
	t.Helper()
	st, err := sqlite.OpenTestable(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// cleanupSpyStore serves the real store with its cleanup half replaced by a
// spy.
type cleanupSpyStore struct {
	store.Store
	cleanup store.CleanupStore
}

func (s cleanupSpyStore) Cleanup() store.CleanupStore {
	return s.cleanup
}

type cleanupSpy struct {
	store.CleanupStore
	called             bool
	compactionRuns     int
	sessionRuns        atomic.Int32
	sessionResults     []int64
	pendingEmailRuns   atomic.Int32
	pendingEmailResult []int64
	results            []int64
	afterRun           func()
}

func (s *cleanupSpy) ClearStalePendingEmails(ctx context.Context, before time.Time) (int64, error) {
	runIdx := int(s.pendingEmailRuns.Add(1))
	if len(s.pendingEmailResult) > 0 {
		if runIdx <= len(s.pendingEmailResult) {
			return s.pendingEmailResult[runIdx-1], nil
		}
		return 0, nil
	}
	return s.CleanupStore.ClearStalePendingEmails(ctx, before)
}

func (s *cleanupSpy) HardDeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	runIdx := int(s.sessionRuns.Add(1))
	if len(s.sessionResults) > 0 {
		if runIdx <= len(s.sessionResults) {
			return s.sessionResults[runIdx-1], nil
		}
		return 0, nil
	}
	return s.CleanupStore.HardDeleteExpiredSessions(ctx, now)
}

func (s *cleanupSpy) CompactPublishedRevocationEvents(_ context.Context, _ store.CompactRevocationEventsParams) (int64, error) {
	s.called = true
	s.compactionRuns++
	var result int64
	if s.compactionRuns <= len(s.results) {
		result = s.results[s.compactionRuns-1]
	}
	if s.afterRun != nil {
		s.afterRun()
	}
	return result, nil
}

func TestRun_CleansUpOldRecords(t *testing.T) {
	st := setupTestStore(t)
	ctx := context.Background()

	// Create a user.
	userID := id.Generate()
	hash, err := password.Hash("TestPassword1!")
	require.NoError(t, err)
	err = st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "testuser",
		PasswordHash: hash, DisplayName: "Test", FirstCredentialExempt: true,
	})
	require.NoError(t, err)

	// Soft-delete the user and backdate to 8 days ago.
	err = st.Users().Delete(ctx, userID)
	require.NoError(t, err)
	past := time.Now().UTC().Add(-8 * 24 * time.Hour)
	err = st.TestHelper().SetDeletedAt(ctx, store.EntityUsers, userID, past)
	require.NoError(t, err)

	// Run cleanup.
	run(ctx, st)

	// Verify hard-deleted.
	_, err = st.Users().GetByIDIncludeDeleted(ctx, userID)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestRun_RetainsRecentlyDeleted(t *testing.T) {
	st := setupTestStore(t)
	ctx := context.Background()

	// Create and soft-delete a user (recent, within retention).
	userID := id.Generate()
	hash, err := password.Hash("TestPassword1!")
	require.NoError(t, err)
	err = st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "testuser",
		PasswordHash: hash, DisplayName: "Test", FirstCredentialExempt: true,
	})
	require.NoError(t, err)
	err = st.Users().Delete(ctx, userID)
	require.NoError(t, err)

	// Run cleanup.
	run(ctx, st)

	// User should still exist (recently deleted, within 7-day retention).
	user, err := st.Users().GetByIDIncludeDeleted(ctx, userID)
	require.NoError(t, err)
	require.NotNil(t, user.DeletedAt)
}

func TestRun_RetainsTabReplacementsForThirtyDays(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hub.db")
	st, err := sqlite.OpenTestable(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	database, err := sqlitedb.Open(path, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	owner := userid.MustNew(storetest.SeedUser(t, st, "replacement-owner").ID)
	worker := storetest.SeedWorker(t, st, owner.String())

	now := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	cutoff := now.Add(-30 * 24 * time.Hour)
	for _, row := range []struct {
		id string
		at time.Time
	}{
		{"expired", cutoff.Add(-time.Millisecond)},
		{"at-cutoff", cutoff},
		{"recent", cutoff.Add(time.Millisecond)},
	} {
		require.NoError(t, st.Layout().InsertTabReplacement(ctx, owner, row.id, row.id+"-new", worker.ID))
		_, err := database.ExecContext(ctx, "UPDATE tab_replacements SET created_at = ? WHERE owner_user_id = ? AND old_tab_id = ?",
			sqltime.NewSQLiteTime(row.at), owner.String(), row.id)
		require.NoError(t, err)
	}

	runAt(ctx, st, now)

	_, err = st.Layout().GetTabReplacement(ctx, owner, "expired")
	assert.ErrorIs(t, err, store.ErrNotFound)
	for _, id := range []string{"at-cutoff", "recent"} {
		replacement, err := st.Layout().GetTabReplacement(ctx, owner, id)
		require.NoError(t, err)
		assert.Equal(t, id+"-new", replacement.NewTabID)
	}
}

func TestRun_CompactsPublishedRevocationEvents(t *testing.T) {
	st := setupTestStore(t)
	spy := &cleanupSpy{CleanupStore: st.Cleanup()}

	run(context.Background(), cleanupSpyStore{Store: st, cleanup: spy})

	require.True(t, spy.called)
}

func TestRun_CapsRevocationCompactionWorkPerPass(t *testing.T) {
	st := setupTestStore(t)
	results := make([]int64, maxCleanupBatches+1)
	for i := range results {
		results[i] = store.CleanupBatchLimit
	}
	spy := &cleanupSpy{
		CleanupStore: st.Cleanup(),
		results:      results,
	}

	run(context.Background(), cleanupSpyStore{Store: st, cleanup: spy})

	require.Equal(t, maxCleanupBatches, spy.compactionRuns)
}

func TestRun_DrainsRevocationCompactionUntilEmpty(t *testing.T) {
	// The loop must keep compacting until a batch deletes NOTHING, not stop on a
	// partial batch. This decouples termination from the delete query's internal
	// LIMIT (a separate constant that could drift from CleanupBatchLimit): a drain
	// check must still follow a batch that deletes fewer than a full page.
	st := setupTestStore(t)
	spy := &cleanupSpy{
		CleanupStore: st.Cleanup(),
		results:      []int64{store.CleanupBatchLimit, store.CleanupBatchLimit / 2, 0},
	}

	run(context.Background(), cleanupSpyStore{Store: st, cleanup: spy})

	// 1000 -> continue, 500 (partial) -> continue (must NOT stop here), 0 -> stop.
	require.Equal(t, 3, spy.compactionRuns)
}

func TestRun_StopsRevocationCompactionWhenContextIsCanceled(t *testing.T) {
	st := setupTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	spy := &cleanupSpy{
		CleanupStore: st.Cleanup(),
		results:      []int64{store.CleanupBatchLimit, store.CleanupBatchLimit},
		afterRun:     cancel,
	}

	run(ctx, cleanupSpyStore{Store: st, cleanup: spy})

	require.Equal(t, 1, spy.compactionRuns)
}

func TestRun_CleansTheAccountStores(t *testing.T) {
	st := setupTestStore(t)
	owner := storetest.SeedUser(t, st, "account-store-owner")
	writer := storetest.SeedWorker(t, st, owner.ID)
	storetest.SeedWorker(t, st, owner.ID) // It never asks, so it holds the changes back.
	storetest.SeedAccountChange(t, st, owner.ID, writer.ID, "memory/old", time.Now().Add(-store.AccountStoreRetention-time.Hour))
	storetest.ConfirmAccountChanges(t, st, owner.ID, writer.ID)
	young := storetest.SeedUser(t, st, "account-store-young")
	youngWriter := storetest.SeedWorker(t, st, young.ID)
	storetest.SeedWorker(t, st, young.ID)
	storetest.SeedAccountChange(t, st, young.ID, youngWriter.ID, "memory/new", time.Now().Add(-store.AccountStoreRetention+time.Hour))
	storetest.ConfirmAccountChanges(t, st, young.ID, youngWriter.ID)

	run(t.Context(), st)

	for _, tc := range []struct {
		user *store.User
		want int64
	}{{owner, 0}, {young, 1 << 10}} {
		size, err := st.AccountStore().SumChangeSizes(t.Context(), userid.MustNew(tc.user.ID))
		require.NoError(t, err)
		assert.Equal(t, tc.want, size, tc.user.Username)
	}
}

// DrainUntilEmpty is the shared loop behind both paged sweeps, so this test
// pins its contract directly rather than only through the two callers:
// terminate on a pass that deletes nothing, stop on the first error, respect
// the runaway limit, and report a cancelled context as a PAUSE (total, no
// error) rather than a failure -- the store already committed the deleted rows
// and the next scheduled sweep picks up the rest.
func TestDrainUntilEmpty(t *testing.T) {
	t.Run("drains until a pass deletes nothing", func(t *testing.T) {
		pages := []int64{1000, 1000, 250, 0}
		var calls int
		total, err := DrainUntilEmpty(context.Background(), 10, func() (int64, error) {
			n := pages[calls]
			calls++
			return n, nil
		})
		require.NoError(t, err)
		assert.Equal(t, int64(2250), total)
		assert.Equal(t, 4, calls, "must stop on the empty pass, not keep going to maxPasses")
	})

	t.Run("stops on the first error and keeps what was already deleted", func(t *testing.T) {
		var calls int
		total, err := DrainUntilEmpty(context.Background(), 10, func() (int64, error) {
			calls++
			if calls == 2 {
				return 7, assert.AnError
			}
			return 100, nil
		})
		require.ErrorIs(t, err, assert.AnError)
		assert.Equal(t, int64(107), total, "the failing pass's own deletions still count")
		assert.Equal(t, 2, calls)
	})

	t.Run("honours the runaway bound", func(t *testing.T) {
		var calls int
		total, err := DrainUntilEmpty(context.Background(), 3, func() (int64, error) {
			calls++
			return 1000, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 3, calls)
		assert.Equal(t, int64(3000), total)
	})

	t.Run("treats a cancelled context as a pause, not a failure", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var calls int
		total, err := DrainUntilEmpty(ctx, 10, func() (int64, error) {
			calls++
			cancel()
			return 100, nil
		})
		require.NoError(t, err, "shutdown mid-drain must not log as a cleanup failure")
		assert.Equal(t, int64(100), total)
		assert.Equal(t, 1, calls, "the cancellation is observed before the next pass")
	})

	t.Run("never calls the pass when already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var calls int
		total, err := DrainUntilEmpty(ctx, 10, func() (int64, error) {
			calls++
			return 100, nil
		})
		require.NoError(t, err)
		assert.Zero(t, total)
		assert.Zero(t, calls)
	})
}

// TestRun_DeletesAPITokensPastBothDeadlines covers the sweep that the capped
// credential lifetime needs. A live row that can no longer authenticate AND
// can no longer renew never works again, so nothing removes it otherwise:
// the revoked-row sweep skips it (revoked_at is NULL) and it accumulates for
// the life of the hub.
//
// The negative cases are the whole point of the WHERE clause. A row inside
// the retention margin stays, because a user whose CLI stopped working asks
// days later and the row is what answers them. A row whose refresh window is
// open stays. A row with a LIVE access expiry stays whatever its refresh
// window says: bearer validation reads expires_at alone, so that credential
// still works -- an administrator issues one with a year of access and
// ninety days of refresh, and a sweep on the refresh column alone deleted it
// on day ninety-seven. A row that never expires stays.
func TestRun_DeletesAPITokensPastBothDeadlines(t *testing.T) {
	st := setupTestStore(t)
	ctx := context.Background()

	userID := id.Generate()
	hash, err := password.Hash("TestPassword1!")
	require.NoError(t, err)
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "tokenuser",
		PasswordHash: hash, DisplayName: "Token", FirstCredentialExempt: true,
	}))
	owner := userid.MustNew(userID)

	now := time.Now().UTC()
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	seed := func(name string, expiresAt, refreshExpiresAt *time.Time) string {
		tokenID := id.Generate()
		require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance: store.APITokenIssuanceAuthorizationCode,
			ID:       tokenID, UserID: owner, ClientID: oauthapp.ControlCLIClientID, InstallationName: name, GrantedScopes: authscope.NonAdminGrant().String(),
			SecretHash: []byte("s-" + tokenID), RefreshHash: []byte("r-" + tokenID),
			ExpiresAt: expiresAt, RefreshExpiresAt: refreshExpiresAt,
		}))
		return tokenID
	}

	stale := at(-cleanupRetention - time.Hour)
	// Both deadlines past the margin: swept.
	swept := seed("swept", stale, stale)
	// Both past, but the refresh window closed INSIDE the margin: kept, so
	// the row can still explain the failure to its owner.
	recent := seed("recent", stale, at(-time.Hour))
	// The refresh window is still open: kept.
	liveRefresh := seed("live-refresh", stale, at(24*time.Hour))
	// The ACCESS token is still live, and its refresh window closed long
	// ago. This is the admin-issued shape, and it must survive: the bearer
	// still authenticates.
	liveAccess := seed("live-access", at(300*24*time.Hour), stale)
	// A row with no refresh deadline but a live access expiry: kept.
	noRefresh := seed("no-refresh", at(time.Hour), nil)
	// A row that never expires: kept, whatever else is true of it.
	neverExpires := seed("never-expires", nil, stale)

	run(ctx, st)

	_, err = st.APITokens().GetByID(ctx, swept)
	require.ErrorIs(t, err, store.ErrNotFound, "a row past both deadlines and the margin must be swept")
	for _, kept := range []struct {
		id, why string
	}{
		{recent, "a row inside the retention margin must stay"},
		{liveRefresh, "a row whose refresh window is open must stay"},
		{liveAccess, "a row whose access token still authenticates must stay"},
		{noRefresh, "a row with no refresh deadline and a live access expiry must stay"},
		{neverExpires, "a row with no access expiry must stay"},
	} {
		_, err = st.APITokens().GetByID(ctx, kept.id)
		require.NoError(t, err, kept.why)
	}
}

// stopBetweenStepsSpy cancels the loop's context inside the FIRST step and
// counts the second, so a run that walks on after the cancel is observable in
// both the step count and the log.
type stopBetweenStepsSpy struct {
	store.CleanupStore
	cancel      context.CancelFunc
	stepsRan    int
	firstCalled bool
}

func (s *stopBetweenStepsSpy) HardDeleteExpiredSessions(_ context.Context, _ time.Time) (int64, error) {
	s.firstCalled = true
	s.cancel()
	return 0, nil
}

func (s *stopBetweenStepsSpy) HardDeleteWorkspacesBefore(_ context.Context, _ time.Time) (int64, error) {
	s.stepsRan++
	return 0, nil
}

func (s *stopBetweenStepsSpy) HardDeleteUsersBefore(_ context.Context, _ time.Time) (int64, error) {
	s.stepsRan++
	return 0, nil
}

// A context that ends mid-pass must skip every later step, quietly: a store
// that closes under the shutdown would turn each remaining step into an
// Error line and a failed read.
func TestRunStopsBetweenStepsAfterCancel(t *testing.T) {
	st := setupTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	spy := &stopBetweenStepsSpy{CleanupStore: st.Cleanup(), cancel: cancel}

	previousLogger := slog.Default()
	var errors int
	slog.SetDefault(slog.New(&errorCountingHandler{count: &errors}))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	run(ctx, cleanupSpyStore{Store: st, cleanup: spy})

	require.True(t, spy.firstCalled, "the first step must run")
	assert.Zero(t, spy.stepsRan, "no later step may run after the context ended")
	assert.Zero(t, errors, "the skipped steps must log nothing")
}

// StartLoop's returned channel closes when the loop stopped, so a shutdown can
// join a pass in flight.
func TestStartLoopChannelClosesAfterCancel(t *testing.T) {
	st := setupTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	stopped := StartLoop(ctx, st)

	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the cleanup loop's channel never closed after the cancel")
	}
}

func TestRun_ReapsExpiredPinReservations(t *testing.T) {
	t.Parallel()
	st := setupTestStore(t)
	ctx := context.Background()

	userID := id.Generate()
	hash, err := password.Hash("TestPassword1!")
	require.NoError(t, err)
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID: userID, Username: "pinuser",
		PasswordHash: hash, DisplayName: "Pin", FirstCredentialExempt: true,
	}))
	owner := userid.MustNew(userID)
	now := time.Now().UTC()

	expiredPin := store.PinReservation{
		OwnerUserID: owner,
		WorkerID:    "worker-1",
		PinID:       "pin-expired",
		ExpiresMS:   now.Add(-time.Minute).UnixMilli(),
	}
	livePin := store.PinReservation{
		OwnerUserID: owner,
		WorkerID:    "worker-1",
		PinID:       "pin-live",
		ExpiresMS:   now.Add(10 * time.Minute).UnixMilli(),
	}
	require.NoError(t, st.Workspaces().ReservePin(ctx, expiredPin))
	require.NoError(t, st.Workspaces().ReservePin(ctx, livePin))

	run(ctx, st)

	// Re-checking with cutoff 0 proves the expired row was physically deleted,
	// not merely hidden by an expiry filter.
	expiredCheck := expiredPin
	expiredCheck.ExpiresMS = 0
	consumed, err := st.Workspaces().ConsumePin(ctx, expiredCheck)
	require.NoError(t, err)
	assert.False(t, consumed, "expired pin reservation must be deleted by cleanup")

	live, err := st.Workspaces().LivePinReservations(ctx, owner, "worker-1", []string{expiredPin.PinID, livePin.PinID}, now.UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, []string{livePin.PinID}, live, "live pin reservation must survive cleanup")
}

func TestRun_DrainsBatchedDeletesUntilEmpty(t *testing.T) {
	t.Parallel()
	st := setupTestStore(t)
	spy := &cleanupSpy{
		CleanupStore:       st.Cleanup(),
		sessionResults:     []int64{store.CleanupBatchLimit, 42, 0},
		pendingEmailResult: []int64{store.CleanupBatchLimit, 5, 0},
	}

	run(context.Background(), cleanupSpyStore{Store: st, cleanup: spy})

	assert.Equal(t, int32(3), spy.sessionRuns.Load(),
		"batched deletes must loop until a pass deletes zero rows")
	assert.Equal(t, int32(3), spy.pendingEmailRuns.Load(),
		"stale pending email clears must loop until a pass updates zero rows")
}

func TestStartLoop_SkipsFirstRun(t *testing.T) {
	t.Parallel()
	st := setupTestStore(t)
	spy := &cleanupSpy{CleanupStore: st.Cleanup()}
	clock := testutil.NewQuartzMock(t)

	ctx, cancel := context.WithCancel(context.Background())
	var stopped <-chan struct{}
	t.Cleanup(func() {
		cancel()
		if stopped != nil {
			<-stopped
		}
	})
	tickerTrap := clock.Trap().NewTicker("periodic.ticker")
	t.Cleanup(tickerTrap.Close)

	stopped = startLoop(ctx, cleanupSpyStore{Store: st, cleanup: spy}, clock)

	// When SkipFirstRun is true, arming the interval ticker is the loop's first
	// clock operation; no sweep runs at startup.
	interval := testutil.WaitForTimer(t, testutil.DeadlineContext(t), tickerTrap)
	assert.Equal(t, cleanupInterval, interval)
	assert.Zero(t, spy.sessionRuns.Load(), "cleanup must not run immediately on startup")
}

// errorCountingHandler counts Error records, so a test can assert a quiet log.
type errorCountingHandler struct {
	count *int
	mu    sync.Mutex
}

func (h *errorCountingHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelError
}

func (h *errorCountingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Level == slog.LevelError {
		*h.count++
	}
	return nil
}

func (h *errorCountingHandler) WithAttrs(attrs []slog.Attr) slog.Handler { return h }
func (h *errorCountingHandler) WithGroup(name string) slog.Handler       { return h }

// A receipt of a closed tab has no age limit, because only its Worker can state
// that it needs the receipt no longer. The hard delete of the Worker ends that
// need.
func TestRun_KeepsAPublicationReceiptAsLongAsItsWorker(t *testing.T) {
	st := setupTestStore(t)
	ctx := t.Context()
	owner := storetest.SeedUser(t, st, "receipt-owner")
	present, removed := storetest.SeedWorker(t, st, owner.ID), storetest.SeedWorker(t, st, owner.ID)
	receipt := func(workerID string) store.WorkerTabPublicationKey {
		key := store.WorkerTabPublicationKey{UserID: userid.MustNew(owner.ID), WorkerID: workerID, TabID: "closed-on-" + workerID}
		require.NoError(t, st.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
			WorkerTabPublicationKey: key,
			RequestHash:             make([]byte, 32), ResponsePayload: []byte("published"),
		}))
		return key
	}
	kept, deleted := receipt(present.ID), receipt(removed.ID)
	require.NoError(t, st.TestHelper().SetDeletedAt(ctx, store.EntityWorkers, removed.ID, time.Now().UTC().Add(-8*24*time.Hour)))

	run(ctx, st)

	_, err := st.WorkerTabPublications().Get(ctx, kept)
	require.NoError(t, err)
	_, err = st.WorkerTabPublications().Get(ctx, deleted)
	require.ErrorIs(t, err, store.ErrNotFound)
}
