package service

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testGitSelection supplies the owner and path and can track review release.
type testGitSelection struct {
	owner    userid.UserID
	path     string
	releases *atomic.Int32
	guards   *directoryGuards
}

func (s testGitSelection) releaseReview() {
	s.guards.close()
	if s.releases != nil {
		s.releases.Add(1)
	}
}
func (s testGitSelection) consumeReview() error {
	if s.releases != nil {
		s.releases.Add(1)
	}
	return s.guards.verifyAndClose()
}

func (s testGitSelection) reviewOwner() userid.UserID { return s.owner }

func (s testGitSelection) matchesReviewPath(path string) bool { return path == s.path }

func TestReviewedGitSelectionsRejectZeroOwners(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	now := clock.Now()
	owner := userid.MustNew("owner")
	store := reviewedGitSelections[testGitSelection]{clock: clock}
	stored := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
	require.NotEmpty(t, stored)
	var rejected atomic.Int32
	require.Empty(t, store.put(testGitSelection{path: "/checkout", releases: &rejected}, now))
	require.EqualValues(t, 1, rejected.Load(), "a rejected review must release its handles immediately")
	t.Cleanup(func() {
		store.shutdown()
		assert.EqualValues(t, 1, rejected.Load(), "the rejected review must not remain in the store")
	})

	t.Run("it refuses a zero caller of a stored owner", func(t *testing.T) {
		t.Parallel()
		_, ok := store.read(stored, userid.UserID{}, "/checkout", now, false)
		assert.False(t, ok)
	})
	t.Run("it returns a selection to its matching owner", func(t *testing.T) {
		t.Parallel()
		got, ok := store.read(stored, owner, "/checkout", now, false)
		require.True(t, ok)
		assert.Equal(t, testGitSelection{owner: owner, path: "/checkout"}, got)
	})
	t.Run("it refuses a zero caller renewing a stored owner", func(t *testing.T) {
		t.Parallel()
		assert.False(t, store.renew(stored, userid.UserID{}, "/checkout", now, now.Add(time.Minute)))
	})
	t.Run("it lets the matching owner renew", func(t *testing.T) {
		t.Parallel()
		assert.True(t, store.renew(stored, owner, "/checkout", now, now.Add(time.Minute)))
	})
}

// The subtests share one selection and run in order. Only the last one consumes it.
func TestReviewedGitSelectionsExpireAtTheDeadlineAndConsumeOnce(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	now := clock.Now()
	owner := userid.MustNew("owner")
	store := reviewedGitSelections[testGitSelection]{clock: clock}
	selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)

	t.Run("it keeps a selection across two reads that do not consume it", func(t *testing.T) {
		for range 2 {
			got, ok := store.read(selection, owner, "/checkout", now, false)
			require.True(t, ok)
			assert.Equal(t, "/checkout", got.path)
		}
	})
	t.Run("it keeps a selection after a refused consuming read", func(t *testing.T) {
		_, ok := store.read(selection, userid.MustNew("other"), "/checkout", now, true)
		assert.False(t, ok, "another owner must not consume the selection")
		_, ok = store.read(selection, owner, "/other", now, true)
		assert.False(t, ok, "another path must not consume the selection")
		_, ok = store.read(selection, owner, "/checkout", now, false)
		assert.True(t, ok, "a refusal must leave the selection in place")
	})
	t.Run("it refuses a selection at its deadline", func(t *testing.T) {
		_, ok := store.read(selection, owner, "/checkout", now.Add(checkoutSelectionLifetime-time.Nanosecond), false)
		assert.True(t, ok, "the last instant before the deadline still holds the selection")
		_, ok = store.read(selection, owner, "/checkout", now.Add(checkoutSelectionLifetime), false)
		assert.False(t, ok, "the deadline itself has expired the selection")
	})
	t.Run("it consumes a selection once", func(t *testing.T) {
		_, ok := store.read(selection, owner, "/checkout", now, true)
		require.True(t, ok)
		_, ok = store.read(selection, owner, "/checkout", now, false)
		assert.False(t, ok, "a consumed selection grants nothing")
	})
	t.Run("it lets exactly one of many concurrent consuming reads succeed", func(t *testing.T) {
		shared := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		var successes atomic.Int32
		started := make(chan struct{})
		var readers sync.WaitGroup
		for range 32 {
			readers.Go(func() {
				<-started
				if _, ok := store.read(shared, owner, "/checkout", now, true); ok {
					successes.Add(1)
				}
			})
		}
		close(started)
		readers.Wait()
		assert.Equal(t, int32(1), successes.Load())
	})
}

func TestReviewedGitSelectionPathPoliciesMatchTheirOwnOperation(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")

	t.Run("it lets push match only the exact working directory", func(t *testing.T) {
		t.Parallel()
		pushes := reviewedPushSelections{clock: testutil.NewQuartzMock(t)}
		now := pushes.clock.Now()
		selection := pushes.put(reviewedPushSelection{owner: owner, workingDir: "/checkout/sub"}, now)
		_, err := pushes.read(selection, owner, "/checkout/sub", now, false)
		require.NoError(t, err)
		_, err = pushes.read(selection, owner, "/checkout/sub/", now, false)
		assert.Error(t, err, "a trailing separator is a different input for push")
		_, err = pushes.read(selection, owner, "/checkout/./sub", now, false)
		assert.Error(t, err, "a redundant path component is a different input for push")
	})
	t.Run("it lets removal match an equivalent spelling of the checkout", func(t *testing.T) {
		t.Parallel()
		removals := worktreeRemovalSelections{clock: testutil.NewQuartzMock(t)}
		now := removals.clock.Now()
		selection := removals.put(worktreeRemovalSelection{
			owner: owner, identity: checkoutPaths{Path: "/checkout/reviewed"},
		}, now)
		for _, spelling := range []string{"/checkout/reviewed", "/checkout/reviewed/", "/checkout/nested/../reviewed"} {
			_, err := removals.read(selection, owner, spelling, now, false)
			assert.NoError(t, err, "%s names the reviewed checkout", spelling)
		}
		_, caseErr := removals.read(selection, owner, "/checkout/Reviewed", now, false)
		require.Error(t, caseErr)
		_, err := removals.read(selection, owner, "/checkout/other", now, false)
		assert.Error(t, err, "another checkout must not match the review")
	})
}

func TestReviewedGitSelectionsRenew(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")

	t.Run("it extends the lifetime to the later deadline", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{clock: testutil.NewQuartzMock(t)}
		now := store.clock.Now()
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		later := now.Add(checkoutSelectionLifetime + time.Minute)
		require.True(t, store.renew(selection, owner, "/checkout", now, later))
		_, ok := store.read(selection, owner, "/checkout", later.Add(-time.Nanosecond), false)
		assert.True(t, ok, "the renewed selection holds until its new deadline")
		_, ok = store.read(selection, owner, "/checkout", later, false)
		assert.False(t, ok, "the new deadline expires the selection")
	})
	t.Run("it never shortens the lifetime", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{clock: testutil.NewQuartzMock(t)}
		now := store.clock.Now()
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		require.True(t, store.renew(selection, owner, "/checkout", now, now.Add(time.Second)))
		_, ok := store.read(selection, owner, "/checkout", now.Add(checkoutSelectionLifetime-time.Nanosecond), false)
		assert.True(t, ok)
	})
	t.Run("it refuses what read refuses and changes nothing", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{clock: testutil.NewQuartzMock(t)}
		now := store.clock.Now()
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		later := now.Add(checkoutSelectionLifetime + time.Minute)
		assert.False(t, store.renew("missing", owner, "/checkout", now, later))
		assert.False(t, store.renew(selection, userid.MustNew("other"), "/checkout", now, later))
		assert.False(t, store.renew(selection, owner, "/other", now, later))
		assert.False(t, store.renew(selection, owner, "/checkout", now.Add(checkoutSelectionLifetime), later),
			"an expired selection stays expired")
		_, ok := store.read(selection, owner, "/checkout", now.Add(checkoutSelectionLifetime), false)
		assert.False(t, ok, "a refused renewal keeps the old deadline")
	})
	t.Run("it does not renew a consumed selection", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{clock: testutil.NewQuartzMock(t)}
		now := store.clock.Now()
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		_, ok := store.read(selection, owner, "/checkout", now, true)
		require.True(t, ok)
		assert.False(t, store.renew(selection, owner, "/checkout", now, now.Add(checkoutSelectionLifetime+time.Minute)))
	})
}

func TestReviewCapacityWithLiveDirectories(t *testing.T) {
	// Exercise the peak descriptor count without other parallel fixtures.
	clock := testutil.NewQuartzMock(t)
	owner := userid.MustNew("owner")
	var paths []string
	for range 3 {
		path, err := nativeDirectory(t.TempDir())
		require.NoError(t, err)
		paths = append(paths, path)
	}
	var reviews []*directoryGuards
	for range 2 { // Push and removal have independent stores.
		store := &reviewedGitSelections[testGitSelection]{clock: clock}
		defer store.shutdown()
		for i := range 33 {
			guards, err := guardDirectories(paths...)
			require.NoError(t, err)
			require.Len(t, guards.handles, 3)
			key := store.put(testGitSelection{owner: owner, path: paths[0], guards: guards}, clock.Now())
			if i == 32 {
				require.Empty(t, key)
				require.Error(t, guards.verify())
				continue
			}
			require.NotEmpty(t, key)
			reviews = append(reviews, guards)
		}
	}
	for _, review := range reviews {
		require.NoError(t, review.verify())
	}
}

func TestReviewGuardRelease(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"consumed", "expired", "renewed", "shutdown", "capacity"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			store := reviewedGitSelections[testGitSelection]{clock: clock}
			var releases atomic.Int32
			owner := userid.MustNew("owner")
			path, err := nativeDirectory(t.TempDir())
			require.NoError(t, err)
			guards, err := guardDirectories(path)
			require.NoError(t, err)
			t.Cleanup(guards.close)
			sel := testGitSelection{owner: owner, path: path, releases: &releases, guards: guards}
			now := clock.Now()
			token := store.put(sel, now)
			require.NotEmpty(t, token)
			_, ok := store.read(token, owner, "/other", now, true)
			require.False(t, ok)

			borrowed := make(chan error, 1)
			released := make(chan struct{})
			resume := sync.OnceFunc(func() { close(released) })
			defer resume()
			verified := make(chan error, 1)
			go func() {
				selection, ok := store.read(token, owner, sel.path, now, false)
				if !ok {
					borrowed <- errors.New("the review is unavailable before release")
					return
				}
				borrowed <- selection.guards.verify()
				<-released
				verified <- selection.guards.verify()
			}()
			require.NoError(t, testutil.Receive(t, borrowed, "borrowed live review"))
			switch when {
			case "consumed":
				_, ok = store.read(token, owner, sel.path, now, true)
				require.True(t, ok)
			case "expired":
				clock.Advance(checkoutSelectionLifetime).MustWait(t.Context())
			case "renewed":
				require.True(t, store.renew(token, owner, sel.path, now, now.Add(2*checkoutSelectionLifetime)))
				clock.Advance(checkoutSelectionLifetime).MustWait(t.Context())
				require.Zero(t, releases.Load())
				clock.Advance(checkoutSelectionLifetime).MustWait(t.Context())
			case "capacity":
				other := testGitSelection{owner: userid.MustNew("other"), path: "/other"}
				for range 31 { // The first owner already holds one of the 32 reviews.
					require.NotEmpty(t, store.put(other, now))
				}
				var refused atomic.Int32
				other.releases = &refused
				require.Empty(t, store.put(other, now))
				require.EqualValues(t, 1, refused.Load())
				_, ok = store.read(token, owner, sel.path, now, true)
				require.True(t, ok)
				replacement := store.put(other, now)
				require.NotEmpty(t, replacement)
				_, ok = store.read(replacement, other.owner, other.path, now, false)
				require.True(t, ok)
				require.EqualValues(t, 1, refused.Load())
				store.shutdown()
				require.EqualValues(t, 2, refused.Load())
			case "shutdown":
				store.shutdown()
			}
			resume()
			require.ErrorIs(t, testutil.Receive(t, verified, "guard verification after release"), errSelectedWorktreeChanged)
			require.EqualValues(t, 1, releases.Load())
			store.shutdown()
			require.EqualValues(t, 1, releases.Load())
			require.Empty(t, store.put(sel, clock.Now()))
			require.EqualValues(t, 2, releases.Load())
		})
	}
}
