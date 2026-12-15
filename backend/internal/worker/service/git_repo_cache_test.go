package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestGitRepoCache_DedupesDebouncesAndPublishesOnlyOnChange(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	var mu sync.Mutex
	var batchCalls [][]string
	var published []*leapmuxv1.GitRepoStateLevel
	branch := "main"
	dirty := false
	flushed := make(chan struct{}, 4)

	cache := newGitRepoCache(clk, 200*time.Millisecond,
		func(_ context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			mu.Lock()
			copied := append([]string(nil), dirs...)
			batchCalls = append(batchCalls, copied)
			curBranch := branch
			curDirty := dirty
			mu.Unlock()

			out := make([]*leapmuxv1.GitRepoStatus, len(dirs))
			for i, d := range dirs {
				if d == "/not-a-repo" {
					out[i] = nil
					continue
				}
				out[i] = &leapmuxv1.GitRepoStatus{
					Toplevel: "/repo",
					Branch:   curBranch,
					Modified: curDirty,
				}
			}
			flushed <- struct{}{}
			return out
		},
		func(toplevel string, status *leapmuxv1.GitRepoStatus) {
			mu.Lock()
			published = append(published, &leapmuxv1.GitRepoStateLevel{
				Toplevel: toplevel,
				Status:   status,
			})
			mu.Unlock()
		},
	)
	defer cache.Stop()

	// Empty directory is skipped; duplicate dirs coalesce before the debounce fires.
	cache.TriggerRefresh("")
	cache.TriggerRefresh("   ")
	cache.TriggerRefresh("/repo/pkg/a")
	cache.TriggerRefresh("/repo/pkg/a")
	cache.TriggerDirs([]string{"/repo/pkg/b", "/not-a-repo"})

	// Snapshot before debounce returns empty purely from memory (zero git calls).
	assert.Empty(t, cache.Snapshot())
	mu.Lock()
	assert.Empty(t, batchCalls)
	mu.Unlock()

	clk.Advance(200 * time.Millisecond).MustWait(t.Context())
	<-flushed

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(published) == 1
	}, 2*time.Second, 5*time.Millisecond)

	mu.Lock()
	require.Len(t, batchCalls, 1)
	assert.Equal(t, []string{"/not-a-repo", "/repo/pkg/a", "/repo/pkg/b"}, batchCalls[0])
	require.Len(t, published, 1, "two subdirs of /repo must publish only one GitRepoStateLevel")
	assert.Equal(t, "/repo", published[0].GetToplevel())
	assert.Equal(t, "main", published[0].GetStatus().GetBranch())
	mu.Unlock()

	assert.Equal(t, "/repo", cache.ToplevelForDir("/repo/pkg/a"))
	assert.Equal(t, "/repo", cache.ToplevelForDir("/repo/pkg/b"))
	assert.Empty(t, cache.ToplevelForDir("/not-a-repo"))

	snap := cache.Snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, "main", snap[0].GetStatus().GetBranch())

	// Re-triggering with identical status emits no duplicate publish.
	cache.TriggerRefresh("/repo/pkg/a")
	clk.Advance(200 * time.Millisecond).MustWait(t.Context())
	<-flushed
	mu.Lock()
	assert.Len(t, batchCalls, 2)
	assert.Len(t, published, 1, "unchanged status must not republish")
	dirty = true
	branch = "feat/sync"
	mu.Unlock()

	// Changing branch/dirty emits a new publish.
	cache.TriggerRefresh("/repo/pkg/a")
	clk.Advance(200 * time.Millisecond).MustWait(t.Context())
	<-flushed
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(published) == 2
	}, 2*time.Second, 5*time.Millisecond)
	mu.Lock()
	assert.Equal(t, "feat/sync", published[1].GetStatus().GetBranch())
	assert.True(t, published[1].GetStatus().GetModified())
	mu.Unlock()
}

func TestGitRepoCache_StopCancelsInFlightProbe(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	started := make(chan struct{})
	var canceled atomic.Bool

	cache := newGitRepoCache(clk, 50*time.Millisecond,
		func(ctx context.Context, _ []string) []*leapmuxv1.GitRepoStatus {
			close(started)
			<-ctx.Done()
			canceled.Store(true)
			return nil
		},
		nil,
	)

	cache.TriggerRefresh("/repo")
	clk.Advance(50 * time.Millisecond)
	<-started

	cache.Stop()
	assert.True(t, canceled.Load(), "Stop must cancel in-flight git probes and wait for completion")
}
