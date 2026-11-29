package crossworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// TestDelegationStore_MintRetriesOnTabPropagation simulates the
// tab-creation → mint race: the hub returns 403 "tab not owned by
// calling worker" until the workspace_tab_owned row becomes visible, then 200.
// The store must transparently retry until success.
func TestDelegationStore_MintRetriesOnTabPropagation(t *testing.T) {
	var calls atomic.Int32
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n < 3 {
			http.Error(w, "tab not owned by calling worker", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok_secret","token_id":"tok","expires_in":600}`))
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	store.MintRetryBackoff = 5 * time.Millisecond
	store.MintMaxAttempts = 6
	store.Acquire(userid.MustNew("user-1"))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)

	bearer, err := store.GetBearer(ctx, userid.MustNew("user-1"))
	require.NoError(t, err)
	assert.Equal(t, "lmx_tok_secret", bearer)
	assert.Equal(t, int32(3), calls.Load(), "expected 2 propagation 403s + 1 success")
}

// TestDelegationStore_MintGivesUpAfterMaxAttempts ensures the retry is
// bounded — if the tab never propagates, GetBearer must surface the
// propagation error rather than spinning forever.
func TestDelegationStore_MintGivesUpAfterMaxAttempts(t *testing.T) {
	var calls atomic.Int32
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "tab not owned by calling worker", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	store.MintRetryBackoff = 1 * time.Millisecond
	store.MintMaxAttempts = 4
	store.Acquire(userid.MustNew("user-1"))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)

	_, err := store.GetBearer(ctx, userid.MustNew("user-1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tab not yet visible to hub")
	assert.Equal(t, int32(4), calls.Load(), "should have used all attempts")
}

// TestDelegationStore_MintNonPropagationErrorDoesNotRetry confirms that
// non-propagation 4xx responses (auth failure, bad workspace) abort
// immediately rather than burning the retry budget.
func TestDelegationStore_MintNonPropagationErrorDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "user lacks workspace access", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	store.MintRetryBackoff = 1 * time.Millisecond
	store.MintMaxAttempts = 6
	store.Acquire(userid.MustNew("user-1"))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)

	_, err := store.GetBearer(ctx, userid.MustNew("user-1"))
	require.Error(t, err)
	assert.Equal(t, int32(1), calls.Load(), "non-propagation errors must not retry")
}

// TestDelegationStore_GetBearerCachesPerUser verifies the cache is keyed by
// user: repeated calls for the same user hit the cache, and a different user
// mints its own bearer.
func TestDelegationStore_GetBearerCachesPerUser(t *testing.T) {
	var calls atomic.Int32
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok_secret","token_id":"tok","expires_in":3600}`))
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	store.Acquire(userid.MustNew("u-1"))
	store.Acquire(userid.MustNew("u-1"))
	ctx := context.Background()

	_, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	_, err = store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load(), "second call for the same user must hit cache")

	// A DIFFERENT user is a different slot and does mint.
	store.Acquire(userid.MustNew("u-2"))
	_, err = store.GetBearer(ctx, userid.MustNew("u-2"))
	require.NoError(t, err)
	assert.Equal(t, int32(2), calls.Load(), "a different user must mint a fresh delegation")
}

// TestDelegationStore_GetBearerRemintsNearExpiry exercises the grace
// window against a hub that cannot renew: when the cached bearer is within
// MintGracePeriod of expiry and the hub refuses its renewal, the next call
// must mint a fresh token rather than return the soon-to-be-expired one.
func TestDelegationStore_GetBearerRemintsNearExpiry(t *testing.T) {
	var mints, others atomic.Int32
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/worker/delegation-tokens/mint" {
			others.Add(1)
			http.NotFound(w, r)
			return
		}
		n := mints.Add(1)
		w.Header().Set("Content-Type", "application/json")
		// The token lives one second, inside the grace period of five, so it is
		// due for a renewal from its mint.
		_, _ = fmt.Fprintf(w, `{"access_token":"lmx_tok_%d","token_id":"tok-%d","expires_in":1}`, n, n)
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	store.MintGracePeriod = 5 * time.Second
	// The mock clock stands still, so the token cannot expire between the two
	// calls. An expired token is minted again with no renewal attempt, which is
	// another path.
	store.Clock = testutil.NewQuartzMock(t)
	store.Acquire(userid.MustNew("u-1"))
	ctx := context.Background()

	first, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	second, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	assert.Equal(t, int32(1), others.Load(), "the second call must try one renewal, which this hub refuses")
	assert.Equal(t, int32(2), mints.Load(), "a refused renewal within the grace window must trigger a remint")
	assert.Equal(t, "lmx_tok_1", first)
	assert.Equal(t, "lmx_tok_2", second, "the second call must return the token of the second mint")
}

// TestDelegationStore_GetBearerRequiresIDs guards the contract that
// downstream callers depend on: an unminted user_id is rejected at the store
// layer, not silently passed to the hub as a bearer for nobody.
func TestDelegationStore_GetBearerRequiresIDs(t *testing.T) {
	store := NewDelegationStore(testEndpointFor(t, "http://nowhere"), "tok", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	_, err := store.GetBearer(context.Background(), userid.UserID{})
	require.Error(t, err)
	_, err = store.GetBearer(context.Background(), userid.MustNew("u-1"))
	require.Error(t, err)
}

// stubMintRevokeServer returns an httptest.Server that mints / revokes
// using shared counters. The mint response carries a stable token id
// so tests can assert which token was revoked when multiple users are
// in play.
func stubMintRevokeServer(t *testing.T, mintCalls, revokeCalls *atomic.Int32, lastRevokedTokenID *atomic.Pointer[string]) *httptest.Server {
	t.Helper()
	return stubMintRevokeServerFull(t, mintCalls, revokeCalls, lastRevokedTokenID, nil)
}

func stubMintRevokeServerFull(t *testing.T, mintCalls, revokeCalls *atomic.Int32, lastRevokedTokenID *atomic.Pointer[string], onTabID func(string)) *httptest.Server {
	t.Helper()
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/worker/delegation-tokens/mint":
			n := mintCalls.Add(1)
			if onTabID != nil {
				var body struct {
					IssuedForTabID string `json:"issued_for_tab_id"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
					onTabID(body.IssuedForTabID)
				}
			}
			tokenID := "tok-" + string(rune('A'+n-1))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"lmx_` + tokenID + `_secret","token_id":"` + tokenID + `","expires_in":3600}`))
		case "/worker/delegation-tokens/revoke":
			revokeCalls.Add(1)
			if lastRevokedTokenID != nil {
				var body struct {
					TokenID string `json:"token_id"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body.TokenID != "" {
					id := body.TokenID
					lastRevokedTokenID.Store(&id)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestDelegationStore_AcquireReleaseRevokesOnLastRelease pins the
// refcount semantics: a single Acquire+GetBearer paired with a single
// Release must produce exactly one hub revoke. Without the refcount,
// Release wouldn't know whether other spawns still need the bearer.
func TestDelegationStore_AcquireReleaseRevokesOnLastRelease(t *testing.T) {
	var mints, revokes atomic.Int32
	srv := stubMintRevokeServer(t, &mints, &revokes, nil)
	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	ctx := context.Background()

	store.Acquire(userid.MustNew("u-1"))
	_, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)

	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))
	assert.Equal(t, int32(1), revokes.Load(), "single Acquire + single Release must revoke exactly once")

	// Subsequent Release for an unknown key is a no-op.
	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))
	assert.Equal(t, int32(1), revokes.Load(), "Release of an empty key must NOT call the hub again")
}

// TestDelegationStore_RefcountKeepsBearerAliveAcrossSpawns verifies
// the multi-agent case: two spawns share the same per-user
// delegation slot, and the bearer survives until the LAST one
// releases. Without refcounting, the first close would tear down a
// bearer the second agent still needs.
func TestDelegationStore_RefcountKeepsBearerAliveAcrossSpawns(t *testing.T) {
	var mints, revokes atomic.Int32
	srv := stubMintRevokeServer(t, &mints, &revokes, nil)
	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	ctx := context.Background()

	// Two spawns for the same user, each with its OWN tab -- which is what a
	// second agent actually looks like.
	store.Acquire(userid.MustNew("u-1"))
	store.Acquire(userid.MustNew("u-1"))
	_, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)

	// First release: no revoke yet.
	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))
	assert.Equal(t, int32(0), revokes.Load(), "Release with surviving refs must NOT revoke")

	// Bearer still cached and reusable.
	_, err = store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	assert.Equal(t, int32(1), mints.Load(), "second GetBearer must hit cache, not re-mint")

	// Last release fires the revoke.
	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))
	assert.Equal(t, int32(1), revokes.Load(), "last Release must revoke")
}

// TestDelegationStore_ReleaseWithoutMintIsHubFree captures the lazy-
// mint contract: agents that never make hub-bound calls leave no
// cached bearer behind. Releasing the slot for such an agent must
// NOT post anything to the hub — there's nothing to revoke.
func TestDelegationStore_ReleaseWithoutMintIsHubFree(t *testing.T) {
	var mints, revokes atomic.Int32
	srv := stubMintRevokeServer(t, &mints, &revokes, nil)
	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	ctx := context.Background()

	store.Acquire(userid.MustNew("u-1"))
	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))
	assert.Equal(t, int32(0), mints.Load())
	assert.Equal(t, int32(0), revokes.Load())
}

// TestDelegationStore_ReacquireAfterReleaseMintsFresh confirms the
// post-release state: once the last spawn releases, subsequent
// Acquire+GetBearer for the same key starts from scratch with a new
// mint instead of reviving the just-revoked bearer.
func TestDelegationStore_ReacquireAfterReleaseMintsFresh(t *testing.T) {
	var mints, revokes atomic.Int32
	srv := stubMintRevokeServer(t, &mints, &revokes, nil)
	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	ctx := context.Background()

	store.Acquire(userid.MustNew("u-1"))
	_, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))

	store.Acquire(userid.MustNew("u-1"))
	_, err = store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))

	assert.Equal(t, int32(2), mints.Load(), "second spawn must mint a fresh bearer")
	assert.Equal(t, int32(2), revokes.Load(), "each lifecycle must end in a revoke")
}

// TestDelegationStore_RefcountIsPerUser ensures Release under user-1 doesn't
// tear down a bearer cached for user-2. The cache key already gives this
// property, but the refcount table has to honour it too.
func TestDelegationStore_RefcountIsPerUser(t *testing.T) {
	var mints, revokes atomic.Int32
	srv := stubMintRevokeServer(t, &mints, &revokes, nil)
	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	ctx := context.Background()

	store.Acquire(userid.MustNew("u-1"))
	store.Acquire(userid.MustNew("u-2"))
	_, err := store.GetBearer(ctx, userid.MustNew("u-1"))
	require.NoError(t, err)
	_, err = store.GetBearer(ctx, userid.MustNew("u-2"))
	require.NoError(t, err)
	assert.Equal(t, int32(2), mints.Load(), "two users, two bearers")

	require.NoError(t, store.Release(ctx, userid.MustNew("u-1")))
	assert.Equal(t, int32(1), revokes.Load())

	// u-2's bearer survives — still cached, no extra mint on next call.
	_, err = store.GetBearer(ctx, userid.MustNew("u-2"))
	require.NoError(t, err)
	assert.Equal(t, int32(2), mints.Load(), "u-2's bearer must remain cached after u-1's Release")

	require.NoError(t, store.Release(ctx, userid.MustNew("u-2")))
	assert.Equal(t, int32(2), revokes.Load())
}

// TestDelegationStore_ReleaseRejectsEmptyArgs prevents accidental
// blanket-revokes (a slot keyed on an unminted id would otherwise iterate the
// whole table once we add user-scoped revocation).
//
// The typed parameter makes a blank id unreachable from any caller holding a
// minted identity, so what stays testable is the residual zero value -- the one
// shape Go cannot forbid. Every entrypoint that takes a user is listed, so a
// new one added without the refusal shows up as a missing line here.
// (Revoke and Invalidate used to be listed too; both were deleted as having
// no production caller.)
func TestDelegationStore_ReleaseRejectsEmptyArgs(t *testing.T) {
	store := NewDelegationStore(testEndpointFor(t, "http://nowhere"), "tok", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	require.NoError(t, store.Release(context.Background(), userid.UserID{}))
	store.Acquire(userid.UserID{}) // must be silent no-op, not a panic

	// Nothing was recorded under a zero-id key: a later minted Acquire for the
	// same user must start from a clean slot, not inherit a refcount from the
	// refused calls above. (There is no tab bookkeeping left to check -- the mint
	// reads its tab from the live inventory, so a refused Acquire has nothing it
	// could record.)
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Empty(t, store.refcount, "a refused Acquire must not create a refcount slot")
	assert.Empty(t, store.cached, "no refused call may leave a cached bearer")
}

// shortDelegationSocket builds a unix-socket path under os.TempDir()
// short enough to fit the platform's sun_path limit (~104 chars on
// macOS). t.TempDir() routinely produces directories that exceed it.
func shortDelegationSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.TempDir(), "leapmux-deleg-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "hub.sock")
}

// TestDelegationStore_MintAndRevokeOverUnixSocket exercises the solo /
// hub-over-unix-socket path: when the worker's HubURL is `unix:<path>`
// the mint and revoke POSTs must reach the hub through a socket-aware
// transport instead of being handed to net/http with a literal `unix:`
// scheme (which fails with "unsupported protocol scheme \"unix\"").
//
// Regression coverage for `leapmux control workspace list` from inside
// a remote-enabled terminal in solo mode.
func TestDelegationStore_MintAndRevokeOverUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses unix sockets; npipe variant exercised via locallisten tests")
	}

	sockPath := shortDelegationSocket(t)
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)

	var mintCalls, revokeCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/worker/delegation-tokens/mint", func(w http.ResponseWriter, r *http.Request) {
		mintCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok_secret","token_id":"tok-7","expires_in":600}`))
	})
	mux.HandleFunc("/worker/delegation-tokens/revoke", func(w http.ResponseWriter, r *http.Request) {
		revokeCalls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Shutdown(context.Background())
		_ = ln.Close()
	})

	store := NewDelegationStore(testEndpointFor(t, "unix:"+sockPath), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)

	store.Acquire(userid.MustNew("user-1"))
	bearer, err := store.GetBearer(ctx, userid.MustNew("user-1"))
	require.NoError(t, err)
	assert.Equal(t, "lmx_tok_secret", bearer)
	assert.Equal(t, int32(1), mintCalls.Load())

	require.NoError(t, store.Release(ctx, userid.MustNew("user-1")))
	assert.Equal(t, int32(1), revokeCalls.Load(),
		"revoke must reach the hub through the same socket-aware transport")
}

// TestDelegationStore_SweepExpired_DropsExpiredAndOrphaned pins down
// the defense-in-depth eviction pass: cached rows whose access token
// expired before the cutoff are dropped, but ONLY if no live spawn
// still references them (refcount == 0). Refcounted rows survive
// because the next GetBearer call will mint a fresh token through
// the existing slot — eviction would force a redundant Acquire round-
// trip on the very next call.
func TestDelegationStore_SweepExpired_DropsExpiredAndOrphaned(t *testing.T) {
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok_secret","token_id":"tok","expires_in":1}`))
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	store.Acquire(userid.MustNew("user-1"))
	store.Acquire(userid.MustNew("user-2"))

	// Mint both bearers so they land in the cache.
	_, err := store.GetBearer(context.Background(), userid.MustNew("user-1"))
	require.NoError(t, err)
	_, err = store.GetBearer(context.Background(), userid.MustNew("user-2"))
	require.NoError(t, err)

	// Drop user-2's refcount so its row is now orphaned (refcount 0),
	// while user-1's refcount stays at 1 — it's still actively used.
	require.NoError(t, store.Release(context.Background(), userid.MustNew("user-2")))

	// At this point user-2's slot is already deleted by Release. To
	// exercise SweepExpired's "orphaned + expired" combination, simulate
	// an orphan that Release didn't reach: re-Acquire then mutate
	// refcount manually under the store mutex.
	store.Acquire(userid.MustNew("user-2"))
	_, err = store.GetBearer(context.Background(), userid.MustNew("user-2"))
	require.NoError(t, err)
	store.mu.Lock()
	store.refcount["user-2"] = 0
	store.mu.Unlock()

	// Wait long enough that the 1-second expires_in has passed.
	time.Sleep(1100 * time.Millisecond)

	dropped := store.SweepExpired(time.Now())
	assert.Equal(t, 1, dropped, "exactly the orphaned + expired row should be reaped")

	store.mu.Lock()
	_, hasOrphaned := store.cached["user-2"]
	_, hasRefcounted := store.cached["user-1"]
	store.mu.Unlock()
	assert.False(t, hasOrphaned, "orphaned + expired row must be evicted")
	assert.True(t, hasRefcounted, "refcounted row must be preserved even when expired")
}

// TestDelegationStore_ConcurrentFirstMintCollapsesToOne pins the singleflight on
// GetBearer.
//
// Two callers that miss the cache together used to each POST the mint endpoint
// and each receive a DISTINCT token_id. Only one survives in `cached`, so the
// other is never passed to revokeTokenID by Release -- a live delegation
// credential with nothing able to revoke it until its TTL expires.
//
// The race became reachable when the cache key collapsed from (user, workspace)
// to user alone: two spawns in different workspaces on one worker used to hold
// separate slots and mint separately by design, and now share one.
func TestDelegationStore_ConcurrentFirstMintCollapsesToOne(t *testing.T) {
	var mints atomic.Int32
	release := make(chan struct{})
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := mints.Add(1)
		// Hold the first mint open so a second caller is guaranteed to arrive
		// while it is still in flight -- the exact window the singleflight closes.
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w,
			`{"access_token":"lmx_tok_%d","token_id":"tok-%d","expires_in":3600}`, n, n)
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	user := userid.MustNew("u-1")
	store.Acquire(user)
	store.Acquire(user)

	const callers = 2
	var wg sync.WaitGroup
	bearers := make([]string, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := store.GetBearer(context.Background(),
				user)
			bearers[i], errs[i] = b, err
		}()
	}
	// Both are past the cache miss and one holds the flight by the time the
	// handler is unblocked.
	require.Eventually(t, func() bool { return mints.Load() >= 1 }, 2*time.Second, 5*time.Millisecond)
	close(release)
	wg.Wait()

	for i := range callers {
		require.NoError(t, errs[i])
	}
	assert.Equal(t, int32(1), mints.Load(),
		"concurrent first-time callers for one slot must mint ONE token; a second mint leaves an unrevocable credential live until TTL")
	assert.Equal(t, bearers[0], bearers[1], "both callers must receive the same bearer")
}

// staticLiveTab is a LiveTabProvider that always gives one tab, standing in for
// the worker's open-tab tables.
func staticLiveTab(tabID string) LiveTabProvider {
	return func() (string, bool) { return tabID, true }
}

// TestDelegationStore_MintSendsOnlyUserAndTab pins the mint request body: the
// user the bearer is for, and the tab the hub checks this worker hosts. The hub
// stores no spawn identity, and the store caches one bearer per user, so any
// other key would describe one spawn while the bearer serves them all.
func TestDelegationStore_MintSendsOnlyUserAndTab(t *testing.T) {
	var gotBody atomic.Value
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		gotBody.Store(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok","token_id":"tok","expires_in":3600}`))
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-live")
	user := userid.MustNew("u-1")
	store.Acquire(user)

	_, err := store.GetBearer(context.Background(), user)
	require.NoError(t, err)
	body, ok := gotBody.Load().(map[string]any)
	require.True(t, ok, "the stub must have received one mint request")
	assert.Equal(t, map[string]any{"user_id": "u-1", "issued_for_tab_id": "tab-live"}, body)
}

// TestDelegationStore_MintReadsTheTabFromTheLiveInventory pins that the mint's
// issued_for_tab_id comes from the worker's own open-tab tables, not from
// Acquire/Release bookkeeping.
//
// This is what makes a missed Release harmless. The store used to keep a shadow set
// of "tabs this worker hosts", maintained by Acquire/Release; a Release that never
// ran -- a panic in a cleanup, or a close path added later that bypasses the
// registry -- left a dead tab id in it, the hub answered 403 "tab not owned by
// calling worker", and nothing pruned it because a 403 is also what a
// not-yet-propagated tab looks like. Every later mint for that user failed.
func TestDelegationStore_MintReadsTheTabFromTheLiveInventory(t *testing.T) {
	var gotTabID atomic.Value
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotTabID.Store(body["issued_for_tab_id"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok","token_id":"tok","expires_in":3600}`))
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	user := userid.MustNew("u-1")
	// The inventory says "term-live". No Acquire has named any tab.
	store.LiveTab = staticLiveTab("term-live")
	store.Acquire(user)

	_, err := store.GetBearer(context.Background(), user)
	require.NoError(t, err)
	assert.Equal(t, "term-live", gotTabID.Load(),
		"the mint must take its tab from the live inventory")
}

// TestDelegationStore_MissedReleaseCannotPoisonLaterMints is the property the
// derivation buys: a spawn that never releases leaves nothing behind for the next
// mint to trip over, because there is no shadow set to go stale.
func TestDelegationStore_MissedReleaseCannotPoisonLaterMints(t *testing.T) {
	var mints atomic.Int32
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mints.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"lmx_tok","token_id":"tok","expires_in":3600}`))
	}))
	t.Cleanup(srv.Close)

	store := NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	user := userid.MustNew("u-1")
	live := "agent-survivor"
	store.LiveTab = func() (string, bool) { return live, true }

	// Two spawns; the first is closed WITHOUT its Release ever running.
	store.Acquire(user)
	store.Acquire(user)
	// (no Release for the first spawn -- that is the whole point)

	// Force a fresh mint, as a near-expiry refresh would.
	store.MintGracePeriod = 2 * time.Hour
	_, err := store.GetBearer(context.Background(), user)
	require.NoError(t, err, "a missed Release must not break the surviving spawn's mint")
	assert.Equal(t, int32(1), mints.Load())
}

// TestDelegationStore_MintWithoutAnyLiveTabFailsLoudly keeps the fail-closed half:
// with nothing hosted there is no tab to claim, and the mint must say so
// rather than send a blank tab id the hub would refuse opaquely.
func TestDelegationStore_MintWithoutAnyLiveTabFailsLoudly(t *testing.T) {
	store := NewDelegationStore(testEndpointFor(t, "http://unused"), "worker-auth", "worker-1")
	store.LiveTab = staticLiveTab("tab-1")
	user := userid.MustNew("u-1")
	store.LiveTab = func() (string, bool) { return "", false }
	store.Acquire(user)

	_, err := store.GetBearer(context.Background(), user)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hosts no open tab")
}

// fakeDelegationHub serves the mint, renew and revoke routes of the hub, and
// counts each call. Each mint returns a different token. A test sets onMint or
// onRenew to hold a call, or to choose its status.
type fakeDelegationHub struct {
	mints, renews, revokes atomic.Int32
	// mintLifetime and renewLifetime are the expires_in of each answer.
	mintLifetime, renewLifetime time.Duration
	// onMint and onRenew run before the answer and return its status. Nil
	// answers 200. n counts the calls of the route from 1.
	onMint  func(n int32) int
	onRenew func(n int32) int

	mu sync.Mutex
	// renewedTokenIDs and renewTabIDs hold the body fields of each renew call.
	renewedTokenIDs, renewTabIDs []string
}

func newFakeDelegationHub() *fakeDelegationHub {
	return &fakeDelegationHub{mintLifetime: 10 * time.Minute, renewLifetime: time.Hour}
}

func (h *fakeDelegationHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/worker/delegation-tokens/mint":
		n := h.mints.Add(1)
		if status := h.status(h.onMint, n); status != http.StatusOK {
			http.Error(w, "mint refused", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"lmx_tok_%d","token_id":"tok-%d","expires_in":%d}`,
			n, n, int64(h.mintLifetime/time.Second))
	case "/worker/delegation-tokens/renew":
		n := h.renews.Add(1)
		var body struct {
			TokenID        string `json:"token_id"`
			IssuedForTabID string `json:"issued_for_tab_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		h.mu.Lock()
		h.renewedTokenIDs = append(h.renewedTokenIDs, body.TokenID)
		h.renewTabIDs = append(h.renewTabIDs, body.IssuedForTabID)
		h.mu.Unlock()
		if status := h.status(h.onRenew, n); status != http.StatusOK {
			http.Error(w, "renew refused", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"expires_in":%d}`, int64(h.renewLifetime/time.Second))
	case "/worker/delegation-tokens/revoke":
		h.revokes.Add(1)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (h *fakeDelegationHub) status(hook func(int32) int, n int32) int {
	if hook == nil {
		return http.StatusOK
	}
	return hook(n)
}

func (h *fakeDelegationHub) renewCalls() (tokenIDs, tabIDs []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.renewedTokenIDs...), append([]string(nil), h.renewTabIDs...)
}

// handlerTransport answers a request with a handler in the caller's goroutine,
// with no socket. A test inside a synctest bubble needs that: a goroutine that
// waits on the network never counts as blocked there.
type handlerTransport struct{ handler http.Handler }

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

// renewalUser is the one user of the renewal tests.
var renewalUser = userid.MustNew("u-1")

// newRenewalStore builds a store on hub with a mock clock and a live tab. With
// inProcess, the store reaches hub through handlerTransport, for a test inside
// a synctest bubble. Otherwise it reaches hub through a real server.
func newRenewalStore(t *testing.T, hub *fakeDelegationHub, inProcess bool) (*DelegationStore, *quartz.Mock) {
	t.Helper()
	var store *DelegationStore
	if inProcess {
		store = NewDelegationStore(testEndpointFor(t, "http://hub.invalid"), "worker-auth", "worker-1")
		store.HTTPClient = &http.Client{Transport: handlerTransport{handler: hub}}
	} else {
		srv := hubtransporttest.NewServer(t, hub)
		t.Cleanup(srv.Close)
		store = NewDelegationStore(testEndpointFor(t, srv.URL), "worker-auth", "worker-1")
	}
	clock := testutil.NewQuartzMock(t)
	store.Clock = clock
	store.LiveTab = staticLiveTab("tab-1")
	return store, clock
}

// cachedDelegationOf reads the cache entry of the renewal user.
func cachedDelegationOf(store *DelegationStore) (cachedDelegation, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	c, ok := store.cached[delegationKey(renewalUser)]
	return c, ok
}

// awaitSignal waits for ch, and fails the test with what when the deadline of
// ctx comes first.
func awaitSignal[T any](t *testing.T, ctx context.Context, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		require.FailNow(t, "timed out waiting for "+what)
		panic("unreachable")
	}
}

type bearerResult struct {
	bearer string
	err    error
}

// getBearerAsync calls GetBearer for the renewal user on a new goroutine.
func getBearerAsync(store *DelegationStore) <-chan bearerResult {
	done := make(chan bearerResult, 1)
	go func() {
		bearer, err := store.GetBearer(context.Background(), renewalUser)
		done <- bearerResult{bearer: bearer, err: err}
	}()
	return done
}

func TestDelegationStore_GetBearerRenewsNearExpiry(t *testing.T) {
	hub := newFakeDelegationHub()
	store, clock := newRenewalStore(t, hub, false)
	store.Acquire(renewalUser)
	ctx := context.Background()

	first, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	// The token lives ten minutes, and the grace period is five.
	clock.Advance(6 * time.Minute)

	second, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	assert.Equal(t, first, second, "a renewal keeps the bearer")
	assert.Equal(t, int32(1), hub.renews.Load())
	assert.Equal(t, int32(1), hub.mints.Load(), "a renewal must not mint")
	tokenIDs, tabIDs := hub.renewCalls()
	assert.Equal(t, []string{"tok-1"}, tokenIDs)
	assert.Equal(t, []string{"tab-1"}, tabIDs, "the renewal states a live tab, as the mint does")

	c, ok := cachedDelegationOf(store)
	require.True(t, ok)
	assert.Equal(t, clock.Now().Add(hub.renewLifetime), c.expiresAt, "the renewal moves the cached expiry")

	// The renewed token is fresh again, so the next call reaches no hub route.
	third, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	assert.Equal(t, first, third)
	assert.Equal(t, int32(1), hub.renews.Load())
}

func TestDelegationStore_GetBearerMintsWhenTheRenewalIsRefused(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			hub := newFakeDelegationHub()
			hub.onRenew = func(int32) int { return status }
			store, clock := newRenewalStore(t, hub, false)
			store.Acquire(renewalUser)
			ctx := context.Background()

			first, err := store.GetBearer(ctx, renewalUser)
			require.NoError(t, err)
			clock.Advance(6 * time.Minute)

			second, err := store.GetBearer(ctx, renewalUser)
			require.NoError(t, err)
			assert.Equal(t, int32(1), hub.renews.Load())
			assert.Equal(t, int32(2), hub.mints.Load(), "a token that the hub cannot renew is replaced")
			assert.Equal(t, "lmx_tok_1", first)
			assert.Equal(t, "lmx_tok_2", second)

			c, ok := cachedDelegationOf(store)
			require.True(t, ok)
			assert.Equal(t, "tok-2", c.tokenID)
		})
	}
}

func TestDelegationStore_GetBearerKeepsItsTokenAfterATransientRenewalFailure(t *testing.T) {
	hub := newFakeDelegationHub()
	hub.onRenew = func(int32) int { return http.StatusInternalServerError }
	store, clock := newRenewalStore(t, hub, false)
	store.Acquire(renewalUser)
	ctx := context.Background()

	first, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	before, ok := cachedDelegationOf(store)
	require.True(t, ok)
	clock.Advance(6 * time.Minute)

	second, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err, "a renewal that fails for a moment must not fail the call: the token is still valid")
	assert.Equal(t, first, second)
	assert.Equal(t, int32(1), hub.renews.Load())
	assert.Equal(t, int32(1), hub.mints.Load(),
		"a mint here would replace the token, and its channels would get no more renewals")

	after, ok := cachedDelegationOf(store)
	require.True(t, ok)
	assert.Equal(t, before, after, "a failed renewal changes nothing in the cache")
}

func TestDelegationStore_GetBearerMintsAfterTheExpiry(t *testing.T) {
	for name, age := range map[string]time.Duration{
		// The recorded instant itself counts as expired, as it does at the hub.
		"at the instant of the expiry": 10 * time.Minute,
		"after the expiry":             10*time.Minute + time.Second,
	} {
		t.Run(name, func(t *testing.T) {
			hub := newFakeDelegationHub()
			store, clock := newRenewalStore(t, hub, false)
			store.Acquire(renewalUser)
			ctx := context.Background()

			_, err := store.GetBearer(ctx, renewalUser)
			require.NoError(t, err)
			clock.Advance(age)

			second, err := store.GetBearer(ctx, renewalUser)
			require.NoError(t, err)
			assert.Zero(t, hub.renews.Load(), "an expired token cannot be renewed, so the store must not ask")
			assert.Equal(t, int32(2), hub.mints.Load())
			assert.Equal(t, "lmx_tok_2", second)
		})
	}
}

// Release removes the cache entry under the lock and revokes the token after
// it. A renewal that returns in between must not put the entry back: the
// store would then hand out a revoked bearer for an hour.
func TestDelegationStore_ReleaseDuringARenewalLeavesNoToken(t *testing.T) {
	hub := newFakeDelegationHub()
	arrived, release := make(chan struct{}), make(chan struct{})
	hub.onRenew = func(int32) int {
		close(arrived)
		<-release
		return http.StatusOK
	}
	store, clock := newRenewalStore(t, hub, false)
	store.Acquire(renewalUser)
	ctx := testutil.DeadlineContext(t)

	_, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	clock.Advance(6 * time.Minute)

	renewing := getBearerAsync(store)
	awaitSignal(t, ctx, arrived, "the renew call")
	require.NoError(t, store.Release(ctx, renewalUser))
	assert.Equal(t, int32(1), hub.revokes.Load())
	close(release)
	require.NoError(t, awaitSignal(t, ctx, renewing, "the renewing GetBearer").err)

	_, ok := cachedDelegationOf(store)
	assert.False(t, ok, "the renewal must not put back the entry that Release removed")
	assert.Equal(t, int32(1), hub.revokes.Load())

	// The slot is empty, so the next spawn mints a new token.
	store.Acquire(renewalUser)
	next, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	assert.Equal(t, "lmx_tok_2", next)
	assert.Equal(t, int32(2), hub.mints.Load())
}

func TestDelegationStore_ARenewalDoesNotOverwriteANewerToken(t *testing.T) {
	hub := newFakeDelegationHub()
	arrived, release := make(chan struct{}), make(chan struct{})
	hub.onRenew = func(int32) int {
		close(arrived)
		<-release
		return http.StatusOK
	}
	store, clock := newRenewalStore(t, hub, false)
	store.Acquire(renewalUser)
	ctx := testutil.DeadlineContext(t)

	_, err := store.GetBearer(ctx, renewalUser)
	require.NoError(t, err)
	clock.Advance(6 * time.Minute)

	renewing := getBearerAsync(store)
	awaitSignal(t, ctx, arrived, "the renew call")
	newer := cachedDelegation{bearer: "lmx_newer", tokenID: "tok-newer", expiresAt: clock.Now().Add(42 * time.Minute)}
	store.mu.Lock()
	store.cached[delegationKey(renewalUser)] = newer
	store.mu.Unlock()
	close(release)
	require.NoError(t, awaitSignal(t, ctx, renewing, "the renewing GetBearer").err)

	c, ok := cachedDelegationOf(store)
	require.True(t, ok)
	assert.Equal(t, newer, c, "the renewal of the older token must leave the newer one and its expiry alone")
}

// runRenewerInBubble starts RunRenewer inside a synctest bubble, and returns
// when its ticker exists. advance moves the mock clock by one tick and returns
// after the renewer handled that tick.
func runRenewerInBubble(t *testing.T, store *DelegationStore, clock *quartz.Mock) (advance func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		store.RunRenewer(ctx, DelegationRenewInterval)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	synctest.Wait()
	return func() {
		clock.Advance(DelegationRenewInterval).MustWait(context.Background())
		synctest.Wait()
	}
}

func TestDelegationStore_RunRenewerRenewsAReferencedToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		store, clock := newRenewalStore(t, hub, true)
		store.Acquire(renewalUser)
		bearer, err := store.GetBearer(context.Background(), renewalUser)
		require.NoError(t, err)
		minted, _ := cachedDelegationOf(store)
		advance := runRenewerInBubble(t, store, clock)

		// The token lives ten minutes. Four ticks leave six, which is more
		// than the grace period of five.
		for range 4 {
			advance()
		}
		require.Zero(t, hub.renews.Load(), "a token outside the grace period is not due")

		// The fifth tick leaves exactly the grace period, which is due.
		advance()
		require.Equal(t, int32(1), hub.renews.Load())
		c, ok := cachedDelegationOf(store)
		require.True(t, ok)
		assert.Equal(t, clock.Now().Add(hub.renewLifetime), c.expiresAt, "the renewal moves the cached expiry")
		assert.NotEqual(t, minted.expiresAt, c.expiresAt)
		assert.Equal(t, bearer, c.bearer, "the renewal keeps the bearer")
		assert.Zero(t, hub.revokes.Load())
		assert.Equal(t, int32(1), hub.mints.Load())

		// The renewed token is fresh again.
		advance()
		assert.Equal(t, int32(1), hub.renews.Load())
	})
}

func TestDelegationStore_RunRenewerSkipsAnUnreferencedToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		store, clock := newRenewalStore(t, hub, true)
		// No Acquire: no live spawn refers to the token.
		_, err := store.GetBearer(context.Background(), renewalUser)
		require.NoError(t, err)
		advance := runRenewerInBubble(t, store, clock)

		for range 6 {
			advance()
		}
		assert.Zero(t, hub.renews.Load(), "a token without a live spawn must expire by itself")
	})
}

func TestDelegationStore_RunRenewerSkipsAFreshToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		store, clock := newRenewalStore(t, hub, true)
		store.Acquire(renewalUser)
		_, err := store.GetBearer(context.Background(), renewalUser)
		require.NoError(t, err)
		advance := runRenewerInBubble(t, store, clock)

		advance()
		assert.Zero(t, hub.renews.Load())
	})
}

func TestDelegationStore_RunRenewerTriesAgainAfterAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		hub.onRenew = func(n int32) int {
			if n == 1 {
				return http.StatusInternalServerError
			}
			return http.StatusOK
		}
		store, clock := newRenewalStore(t, hub, true)
		store.Acquire(renewalUser)
		_, err := store.GetBearer(context.Background(), renewalUser)
		require.NoError(t, err)
		minted, _ := cachedDelegationOf(store)
		advance := runRenewerInBubble(t, store, clock)

		for range 5 {
			advance()
		}
		require.Equal(t, int32(1), hub.renews.Load())
		c, _ := cachedDelegationOf(store)
		require.Equal(t, minted, c, "a failed renewal changes nothing")

		advance()
		require.Equal(t, int32(2), hub.renews.Load(), "the next tick tries again")
		c, _ = cachedDelegationOf(store)
		assert.Equal(t, clock.Now().Add(hub.renewLifetime), c.expiresAt)
		assert.Equal(t, int32(1), hub.mints.Load(), "the renewer never mints")
	})
}

func TestDelegationStore_RunRenewerStopsWithItsContext(t *testing.T) {
	store, _ := newRenewalStore(t, newFakeDelegationHub(), false)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		store.RunRenewer(ctx, DelegationRenewInterval)
	}()
	cancel()
	awaitSignal(t, testutil.DeadlineContext(t), stopped, "RunRenewer to return")
}

// joinARenewal brings one GetBearer into a held renewal and a second one into
// the wait for it, inside a synctest bubble. It returns after both are blocked.
// The test then lets the hub answer through release.
func joinARenewal(t *testing.T, hub *fakeDelegationHub, renewStatus int) (store *DelegationStore, first string, leader, joiner <-chan bearerResult, release chan struct{}) {
	t.Helper()
	arrived := make(chan struct{})
	release = make(chan struct{})
	hub.onRenew = func(int32) int {
		close(arrived)
		<-release
		return renewStatus
	}
	store, clock := newRenewalStore(t, hub, true)
	store.Acquire(renewalUser)
	first, err := store.GetBearer(context.Background(), renewalUser)
	require.NoError(t, err)
	clock.Advance(6 * time.Minute)

	leader = getBearerAsync(store)
	<-arrived
	joiner = getBearerAsync(store)
	// The leader waits in the hub's handler, and the joiner waits for the
	// leader's flight. Wait returns only when both are blocked there.
	synctest.Wait()
	return store, first, leader, joiner, release
}

func TestDelegationStore_AJoinerOfARenewalGetsTheSameBearer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		_, first, leader, joiner, release := joinARenewal(t, hub, http.StatusOK)
		close(release)

		for _, result := range []bearerResult{<-leader, <-joiner} {
			require.NoError(t, result.err)
			assert.Equal(t, first, result.bearer)
		}
		assert.Equal(t, int32(1), hub.renews.Load(), "the joiner must not send a second renewal")
		assert.Equal(t, int32(1), hub.mints.Load())
	})
}

// A flight that renews has no minted token to hand to its joiner. A joiner
// that took its bearer from such a flight returned an empty bearer.
func TestDelegationStore_AJoinerOfARefusedRenewalGetsTheNewBearer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		_, _, leader, joiner, release := joinARenewal(t, hub, http.StatusConflict)
		close(release)

		for _, result := range []bearerResult{<-leader, <-joiner} {
			require.NoError(t, result.err)
			assert.Equal(t, "lmx_tok_2", result.bearer, "both calls return the bearer of the second mint")
		}
		assert.Equal(t, int32(1), hub.renews.Load())
		assert.Equal(t, int32(2), hub.mints.Load(), "one flight covers the renewal and the mint that follows it")
	})
}

func TestDelegationStore_AJoinerOfAFailedMintGetsItsError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newFakeDelegationHub()
		arrived, release := make(chan struct{}), make(chan struct{})
		hub.onMint = func(int32) int {
			close(arrived)
			<-release
			// The mint does not try a 401 again.
			return http.StatusUnauthorized
		}
		store, _ := newRenewalStore(t, hub, true)
		store.Acquire(renewalUser)

		leader := getBearerAsync(store)
		<-arrived
		joiner := getBearerAsync(store)
		synctest.Wait()
		close(release)

		leaderResult, joinerResult := <-leader, <-joiner
		require.Error(t, leaderResult.err)
		assert.Contains(t, leaderResult.err.Error(), "mint failed (401)")
		assert.Equal(t, leaderResult.err, joinerResult.err, "the joiner returns the error of the flight's mint")
		assert.Empty(t, joinerResult.bearer)
		assert.Equal(t, int32(1), hub.mints.Load(), "the joiner must not send a second mint")
	})
}
