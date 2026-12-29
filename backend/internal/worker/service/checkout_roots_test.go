package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	foundCheckout   = leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_WORKTREE_FOUND
	noCheckout      = leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_NO_WORKTREE
	unknownCheckout = leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE
)

func readTestCheckoutRoots(t *testing.T, d testRPCDispatcher, paths ...string) []*leapmuxv1.CheckoutRootResult {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceResolveCheckoutRootsProcedure, &leapmuxv1.ResolveCheckoutRootsRequest{WorkingDirs: paths}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var result leapmuxv1.ResolveCheckoutRootsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &result))
	return result.Results
}

func TestCheckoutRootDiscovery(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	require.Empty(t, readTestCheckoutRoots(t, d))
	repo := initRepo(t)
	linked := createWorktreeForTest(t, svc, repo, "checkout-root-linked").WorkingDir
	nested := filepath.Join(repo, "nested")
	require.NoError(t, os.Rename(initRepo(t), nested))
	plain := t.TempDir()
	broken := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(broken, ".git", "HEAD"), []byte("broken"), 0600))
	rows := readTestCheckoutRoots(t, d, linked, plain, nested, linked, "", broken, repo)
	require.Len(t, rows, 6)
	for i, path := range []string{linked, plain, nested, "", broken, repo} {
		row := rows[i]
		assert.Equal(t, path, row.WorkingDir)
		switch path {
		case "", broken:
			assert.Equal(t, unknownCheckout, row.Discovery)
			assert.Empty(t, row.CheckoutRoot)
			assert.NotEmpty(t, row.ErrorHint)
			assert.NotContains(t, row.ErrorHint, broken)
		case plain:
			assert.Equal(t, noCheckout, row.Discovery)
		default:
			assert.Equal(t, foundCheckout, row.Discovery)
			assert.Equal(t, pathutil.Canonicalize(path), row.CheckoutRoot)
		}
	}
	if runtime.GOOS != "windows" {
		spaced := filepath.Join(plain, "directory ")
		require.NoError(t, os.Rename(initRepo(t), spaced))
		alias := filepath.Join(plain, "alias")
		require.NoError(t, os.Symlink(spaced, alias))
		for _, row := range readTestCheckoutRoots(t, d, spaced, alias) {
			assert.Equal(t, pathutil.Canonicalize(spaced), row.CheckoutRoot)
		}
		svc.GitRepos.mu.Lock()
		svc.GitRepos.dirToToplevel[strings.TrimSpace(spaced)] = spaced
		svc.GitRepos.mu.Unlock()
		require.NoError(t, os.Rename(spaced, spaced+"old"))
		require.NoError(t, os.Mkdir(spaced, 0700))
		assert.Equal(t, noCheckout, readTestCheckoutRoots(t, d, spaced)[0].Discovery)
	}
}

func TestCheckoutRootCapacity(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	var calls atomic.Int32
	svc.checkoutRoots.lookup = func(context.Context, string) (string, error) { calls.Add(1); return "", os.ErrPermission }
	dir := t.TempDir()
	paths := make([]string, 65)
	for i := range paths {
		paths[i] = dir
	}
	dispatch(d, leapmuxv1connect.WorkerGitServiceResolveCheckoutRootsProcedure, &leapmuxv1.ResolveCheckoutRootsRequest{WorkingDirs: paths}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeInvalidArgument, w.errors[0].code)
	assert.Zero(t, calls.Load())
	for i := range paths[:64] {
		paths[i] = filepath.Join(dir, fmt.Sprint(i))
	}
	rows := readTestCheckoutRoots(t, d, paths[:64]...)
	require.Len(t, rows, 64)
	assert.EqualValues(t, 64, calls.Load())
	for i, row := range rows {
		assert.Equal(t, paths[i], row.WorkingDir)
		assert.Equal(t, unknownCheckout, row.Discovery)
	}
}

func TestCheckoutRootPool(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, _, w := setupTestService(t, withClock(clock))
	ctx := testutil.DeadlineContext(t)
	var running, peak atomic.Int32
	started := make(chan struct{}, 8)
	dir := t.TempDir()
	svc.checkoutRoots.lookup = func(ctx context.Context, path string) (string, error) {
		if path == dir {
			return dir, nil
		}
		n := running.Add(1)
		defer running.Add(-1)
		for old := peak.Load(); old < n; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}
	paths := []string{dir}
	for i := range 6 {
		paths = append(paths, filepath.Join(dir, fmt.Sprint(i)))
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.resolveCheckoutRoots(ctx, channel.Caller{}, &leapmuxv1.ResolveCheckoutRootsRequest{WorkingDirs: paths}, w)
	}()
	for range 4 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("four probes did not start")
		}
	}
	clock.Advance(gitReadTimeout / 2).MustWait(ctx)
	fifth := make(chan string, 1)
	go func() {
		root, _ := svc.checkoutRoot(ctx, dir)
		fifth <- root
	}()
	testutil.AssertEventually(t, func() bool {
		svc.checkoutRoots.mu.Lock()
		defer svc.checkoutRoots.mu.Unlock()
		return svc.checkoutRoots.active[dir] != nil
	}, "the second request must wait for a Worker permit")
	select {
	case <-fifth:
		t.Fatal("the fifth probe ran before a permit was free")
	default:
	}
	clock.Advance(gitReadTimeout / 2).MustWait(ctx)
	select {
	case root := <-fifth:
		assert.Equal(t, dir, root)
	case <-ctx.Done():
		t.Fatal("the fifth probe did not acquire a released permit")
	}
	<-done
	require.Len(t, w.responses, 1)
	var result leapmuxv1.ResolveCheckoutRootsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &result))
	require.Len(t, result.Results, len(paths))
	assert.Equal(t, dir, result.Results[0].CheckoutRoot)
	for _, r := range result.Results[1:] {
		assert.Equal(t, unknownCheckout, r.Discovery)
	}
	assert.EqualValues(t, 4, peak.Load())
	testutil.AssertEventually(t, func() bool { return len(svc.checkoutRoots.permits) == 0 }, "release timed out permits")
}

func TestCheckoutRootSharedWaiters(t *testing.T) {
	t.Parallel()
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprint(shutdown), func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			ctx := testutil.DeadlineContext(t)
			var calls atomic.Int32
			release := make(chan struct{})
			defer func() {
				if shutdown {
					close(release)
				}
			}()
			pool := svc.checkoutRoots
			pool.lookup = func(ctx context.Context, path string) (string, error) {
				calls.Add(1)
				select {
				case <-release:
					return path, nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			read := func(ctx context.Context) <-chan string {
				result := make(chan string, 1)
				go func() { root, _ := svc.checkoutRoot(ctx, "shared"); result <- root }()
				return result
			}
			first, cancel := context.WithCancel(ctx)
			defer cancel()
			a, b := read(first), read(ctx)
			testutil.AssertEventually(t, func() bool {
				pool.mu.Lock()
				defer pool.mu.Unlock()
				return pool.active["shared"] != nil && pool.active["shared"].waiters == 2 && calls.Load() == 1
			}, "both requests share a single probe")
			cancel()
			assert.Empty(t, <-a)
			if shutdown {
				svc.Shutdown()
				assert.Empty(t, <-b)
			} else {
				close(release)
				assert.Equal(t, "shared", <-b)
			}
			assert.EqualValues(t, 1, calls.Load())
			testutil.AssertEventually(t, func() bool { return len(pool.permits) == 0 }, "release the shared permit")
		})
	}
}

// Delay evaluation of the deadline until the probe publishes its result.
// Both cases of the waiter's select are then ready on entry.
type checkoutDeadline struct {
	context.Context
	publish func()
}

func (c checkoutDeadline) Done() <-chan struct{} {
	c.publish()
	return c.Context.Done()
}

func TestCheckoutRootPreservesCompletedResultAtDeadline(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pool := svc.checkoutRoots
	// Exercise both choices of the runtime when two channels are ready.
	for range 64 {
		probe := &checkoutProbe{done: make(chan struct{}), cancel: cancel, waiters: 1}
		pool.mu.Lock()
		pool.active["dir"] = probe
		pool.mu.Unlock()
		pool.lookup = func(context.Context, string) (string, error) { return "root", nil }
		deadline := checkoutDeadline{ctx, func() { pool.run(t.Context(), "dir", probe) }}
		root, verdict := svc.checkoutRoot(deadline, "dir")
		require.Equal(t, "root", root)
		require.Equal(t, foundCheckout, verdict)
	}
}
