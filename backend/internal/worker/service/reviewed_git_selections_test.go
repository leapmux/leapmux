package service

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testGitSelection is the smallest payload the store accepts: an owner and a path.
type testGitSelection struct {
	owner userid.UserID
	path  string
}

func (s testGitSelection) reviewOwner() userid.UserID { return s.owner }

func (s testGitSelection) matchesReviewPath(path string) bool { return path == s.path }

func TestReviewedGitSelectionsRejectZeroOwners(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	owner := userid.MustNew("owner")
	store := reviewedGitSelections[testGitSelection]{}
	stored := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
	storedForNobody := store.put(testGitSelection{path: "/checkout"}, now)

	t.Run("it refuses a zero caller of a stored owner", func(t *testing.T) {
		t.Parallel()
		_, ok := store.read(stored, userid.UserID{}, "/checkout", now, false)
		assert.False(t, ok)
	})
	t.Run("it refuses a real caller of a zero stored owner", func(t *testing.T) {
		t.Parallel()
		_, ok := store.read(storedForNobody, owner, "/checkout", now, false)
		assert.False(t, ok)
	})
	t.Run("it refuses a zero caller of a zero stored owner", func(t *testing.T) {
		t.Parallel()
		_, ok := store.read(storedForNobody, userid.UserID{}, "/checkout", now, false)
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
	t.Run("it refuses a real caller renewing a zero stored owner", func(t *testing.T) {
		t.Parallel()
		assert.False(t, store.renew(storedForNobody, owner, "/checkout", now, now.Add(time.Minute)))
	})
	t.Run("it refuses a zero caller renewing a zero stored owner", func(t *testing.T) {
		t.Parallel()
		assert.False(t, store.renew(storedForNobody, userid.UserID{}, "/checkout", now, now.Add(time.Minute)))
	})
	t.Run("it lets the matching owner renew", func(t *testing.T) {
		t.Parallel()
		assert.True(t, store.renew(stored, owner, "/checkout", now, now.Add(time.Minute)))
	})
}

// The subtests share one selection and run in order. Only the last one consumes it.
func TestReviewedGitSelectionsExpireAtTheDeadlineAndConsumeOnce(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	owner := userid.MustNew("owner")
	store := reviewedGitSelections[testGitSelection]{}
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
			readers.Add(1)
			go func() {
				defer readers.Done()
				<-started
				if _, ok := store.read(shared, owner, "/checkout", now, true); ok {
					successes.Add(1)
				}
			}()
		}
		close(started)
		readers.Wait()
		assert.Equal(t, int32(1), successes.Load())
	})
}

func TestReviewedGitSelectionPathPoliciesMatchTheirOwnOperation(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	owner := userid.MustNew("owner")

	t.Run("it lets push match only the exact working directory", func(t *testing.T) {
		t.Parallel()
		pushes := reviewedPushSelections{}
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
		removals := worktreeRemovalSelections{}
		selection := removals.put(worktreeRemovalSelection{
			owner: owner, identity: selectedWorktreeIdentity{Path: "/checkout/reviewed"},
		}, now)
		for _, spelling := range []string{"/checkout/reviewed", "/checkout/reviewed/", "/checkout/nested/../reviewed"} {
			_, err := removals.read(selection, owner, spelling, now, false)
			assert.NoError(t, err, "%s names the reviewed checkout", spelling)
		}
		_, err := removals.read(selection, owner, "/checkout/other", now, false)
		assert.Error(t, err, "another checkout must not match the review")
	})
}

func TestReviewedGitSelectionsRenew(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	owner := userid.MustNew("owner")
	later := now.Add(checkoutSelectionLifetime + time.Minute)

	t.Run("it extends the lifetime to the later deadline", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{}
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		require.True(t, store.renew(selection, owner, "/checkout", now, later))
		_, ok := store.read(selection, owner, "/checkout", later.Add(-time.Nanosecond), false)
		assert.True(t, ok, "the renewed selection holds until its new deadline")
		_, ok = store.read(selection, owner, "/checkout", later, false)
		assert.False(t, ok, "the new deadline expires the selection")
	})
	t.Run("it never shortens the lifetime", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{}
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		require.True(t, store.renew(selection, owner, "/checkout", now, now.Add(time.Second)))
		_, ok := store.read(selection, owner, "/checkout", now.Add(checkoutSelectionLifetime-time.Nanosecond), false)
		assert.True(t, ok)
	})
	t.Run("it refuses what read refuses and changes nothing", func(t *testing.T) {
		t.Parallel()
		store := reviewedGitSelections[testGitSelection]{}
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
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
		store := reviewedGitSelections[testGitSelection]{}
		selection := store.put(testGitSelection{owner: owner, path: "/checkout"}, now)
		_, ok := store.read(selection, owner, "/checkout", now, true)
		require.True(t, ok)
		assert.False(t, store.renew(selection, owner, "/checkout", now, later))
	})
}
