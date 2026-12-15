package service

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

const gitRepoCacheDebounce = 200 * time.Millisecond

// gitRepoCache maintains an in-memory map of GitRepoStatus keyed by git
// toplevel so WatchWorkerPrivateEvents snapshots serve git state in O(1) with
// zero git subprocesses on the subscribe path.
//
// Refresh requests for working directories are deduplicated and debounced
// (200 ms), probed asynchronously outside the cache lock via batchFn, and
// published onto PrivateEvents only when GitRepoStatus actually changes.
type gitRepoCache struct {
	debounce  time.Duration
	clock     quartz.Clock
	batchFn   func(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus
	publishFn func(toplevel string, status *leapmuxv1.GitRepoStatus)

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu            sync.Mutex
	stopped       bool
	timer         *quartz.Timer
	pendingDirs   map[string]struct{}
	repos         map[string]*leapmuxv1.GitRepoStatus
	dirToToplevel map[string]string
}

func newGitRepoCache(
	clock quartz.Clock,
	debounce time.Duration,
	batchFn func(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus,
	publishFn func(toplevel string, status *leapmuxv1.GitRepoStatus),
) *gitRepoCache {
	if clock == nil {
		clock = quartz.NewReal()
	}
	if debounce <= 0 {
		debounce = gitRepoCacheDebounce
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &gitRepoCache{
		debounce:      debounce,
		clock:         clock,
		batchFn:       batchFn,
		publishFn:     publishFn,
		ctx:           ctx,
		cancel:        cancel,
		pendingDirs:   make(map[string]struct{}),
		repos:         make(map[string]*leapmuxv1.GitRepoStatus),
		dirToToplevel: make(map[string]string),
	}
}

// Snapshot returns a deterministic, cloned slice of every cached
// GitRepoStateLevel purely from memory without spawning git.
func (c *gitRepoCache) Snapshot() []*leapmuxv1.GitRepoStateLevel {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.repos) == 0 {
		return nil
	}
	keys := make([]string, 0, len(c.repos))
	for k := range c.repos {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*leapmuxv1.GitRepoStateLevel, 0, len(keys))
	for _, k := range keys {
		out = append(out, &leapmuxv1.GitRepoStateLevel{
			Toplevel: k,
			Status:   proto.Clone(c.repos[k]).(*leapmuxv1.GitRepoStatus),
		})
	}
	return out
}

// ToplevelForDir returns the cached git toplevel for workingDir, or "" if
// workingDir has not been probed yet or is not inside a git repository.
func (c *gitRepoCache) ToplevelForDir(workingDir string) string {
	if c == nil {
		return ""
	}
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dirToToplevel[dir]
}

// TriggerRefresh schedules a deduplicated, debounced async git probe for workingDir.
// Empty working directories are skipped.
func (c *gitRepoCache) TriggerRefresh(workingDir string) {
	if c == nil {
		return
	}
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return
	}
	c.TriggerDirs([]string{dir})
}

// TriggerDirs schedules a deduplicated, debounced async git probe for each
// non-empty directory in dirs.
func (c *gitRepoCache) TriggerDirs(dirs []string) {
	if c == nil || len(dirs) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	added := false
	for _, raw := range dirs {
		dir := strings.TrimSpace(raw)
		if dir == "" {
			continue
		}
		c.pendingDirs[dir] = struct{}{}
		added = true
	}
	if !added || c.timer != nil {
		return
	}
	c.timer = c.clock.AfterFunc(c.debounce, func() {
		c.runFlush()
	})
}

func (c *gitRepoCache) runFlush() {
	c.mu.Lock()
	c.timer = nil
	if c.stopped || len(c.pendingDirs) == 0 {
		c.mu.Unlock()
		return
	}
	dirs := make([]string, 0, len(c.pendingDirs))
	for d := range c.pendingDirs {
		dirs = append(dirs, d)
	}
	clear(c.pendingDirs)
	c.wg.Add(1)
	c.mu.Unlock()

	defer c.wg.Done()
	sort.Strings(dirs)

	if c.batchFn == nil || c.ctx.Err() != nil {
		return
	}
	results := c.batchFn(c.ctx, dirs)
	if c.ctx.Err() != nil {
		return
	}

	type changedRepo struct {
		toplevel string
		status   *leapmuxv1.GitRepoStatus
	}
	var changed []changedRepo

	c.mu.Lock()
	if !c.stopped {
		for i, dir := range dirs {
			if i >= len(results) {
				break
			}
			st := results[i]
			toplevel := ""
			if st != nil {
				toplevel = strings.TrimSpace(st.GetToplevel())
			}
			if toplevel == "" {
				delete(c.dirToToplevel, dir)
				continue
			}
			c.dirToToplevel[dir] = toplevel
			prev := c.repos[toplevel]
			if !proto.Equal(prev, st) {
				cloned := proto.Clone(st).(*leapmuxv1.GitRepoStatus)
				c.repos[toplevel] = cloned
				changed = append(changed, changedRepo{
					toplevel: toplevel,
					status:   proto.Clone(cloned).(*leapmuxv1.GitRepoStatus),
				})
			}
		}
		// If more directories arrived while batchFn was running, arm a follow-up timer.
		if len(c.pendingDirs) > 0 && c.timer == nil {
			c.timer = c.clock.AfterFunc(c.debounce, func() {
				c.runFlush()
			})
		}
	}
	c.mu.Unlock()

	if c.publishFn != nil {
		for _, ch := range changed {
			c.publishFn(ch.toplevel, ch.status)
		}
	}
}

// Stop cancels any in-flight git probes, stops pending debounce timers, and
// waits for active flush goroutines to exit. Idempotent.
func (c *gitRepoCache) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.stopped = true
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	clear(c.pendingDirs)
	c.mu.Unlock()

	c.cancel()
	c.wg.Wait()
}
