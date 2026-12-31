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

	mu                sync.Mutex
	stopped           bool
	flushing          bool
	timer             *quartz.Timer
	pendingDirs       map[string]struct{}
	repos             map[string]*leapmuxv1.GitRepoStatus
	dirToToplevel     map[string]string
	onDirsResolved    func(dirs []string)
	onFlushed         func()
	onToplevelChanged func(toplevel string)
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

// SetOnDirsResolved registers a callback invoked after a flush whenever one or
// more directories newly resolve to a git toplevel or change toplevel.
func (c *gitRepoCache) SetOnDirsResolved(fn func(dirs []string)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onDirsResolved = fn
	c.mu.Unlock()
}

// SetOnFlushed registers a callback invoked after each flush.
func (c *gitRepoCache) SetOnFlushed(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onFlushed = fn
	c.mu.Unlock()
}

// SetOnToplevelChanged registers a callback invoked after a flush for each
// changed or evicted git toplevel so dependent caches (such as FindFiles) can invalidate.
func (c *gitRepoCache) SetOnToplevelChanged(fn func(toplevel string)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onToplevelChanged = fn
	c.mu.Unlock()
}

// NeedsProbe reports whether workingDir has never been probed yet. Known
// non-git directories are negatively cached so cold-path triggers do not
// repeatedly spawn git subprocesses.
func (c *gitRepoCache) NeedsProbe(workingDir string) bool {
	if c == nil {
		return false
	}
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, known := c.dirToToplevel[dir]
	return !known
}

// TriggerColdDir schedules a probe for workingDir only if it has never been
// probed before.
func (c *gitRepoCache) TriggerColdDir(workingDir string) {
	if c == nil || !c.NeedsProbe(workingDir) {
		return
	}
	c.TriggerRefresh(workingDir)
}

// TriggerColdDirs schedules probes only for directories in dirs that have
// never been probed before.
func (c *gitRepoCache) TriggerColdDirs(dirs []string) {
	if c == nil || len(dirs) == 0 {
		return
	}
	c.mu.Lock()
	var cold []string
	for _, raw := range dirs {
		dir := strings.TrimSpace(raw)
		if dir == "" {
			continue
		}
		if _, known := c.dirToToplevel[dir]; !known {
			cold = append(cold, dir)
		}
	}
	c.mu.Unlock()
	if len(cold) > 0 {
		c.TriggerDirs(cold)
	}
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
	if !added || c.timer != nil || c.flushing {
		return
	}
	c.timer = c.clock.AfterFunc(c.debounce, func() {
		c.runFlush()
	}, "git-repo-cache", "debounce")
}

func (c *gitRepoCache) runFlush() {
	c.mu.Lock()
	c.timer = nil
	if c.stopped || c.flushing || len(c.pendingDirs) == 0 {
		c.mu.Unlock()
		return
	}
	c.flushing = true
	dirs := make([]string, 0, len(c.pendingDirs))
	for d := range c.pendingDirs {
		dirs = append(dirs, d)
	}
	clear(c.pendingDirs)
	c.wg.Add(1)
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.flushing = false
		if !c.stopped && len(c.pendingDirs) > 0 && c.timer == nil {
			c.timer = c.clock.AfterFunc(c.debounce, func() {
				c.runFlush()
			}, "git-repo-cache", "debounce")
		}
		c.mu.Unlock()
		c.wg.Done()
	}()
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
	var resolvedDirs []string
	var onDirsResolved func(dirs []string)
	var onFlushed func()
	var onToplevelChanged func(toplevel string)
	var changedToplevels []string

	c.mu.Lock()
	if !c.stopped {
		onDirsResolved, onFlushed, onToplevelChanged = c.onDirsResolved, c.onFlushed, c.onToplevelChanged
		var evictedToplevels map[string]struct{}
		for i, dir := range dirs {
			if i >= len(results) {
				break
			}
			st := results[i]
			toplevel := ""
			if st != nil {
				toplevel = strings.TrimSpace(st.GetToplevel())
			}
			oldToplevel, wasKnown := c.dirToToplevel[dir]
			c.dirToToplevel[dir] = toplevel
			if oldToplevel != "" && oldToplevel != toplevel {
				if evictedToplevels == nil {
					evictedToplevels = make(map[string]struct{})
				}
				evictedToplevels[oldToplevel] = struct{}{}
			}
			if toplevel != oldToplevel || (!wasKnown && toplevel != "") {
				resolvedDirs = append(resolvedDirs, dir)
			}
			if toplevel == "" {
				continue
			}
			prev := c.repos[toplevel]
			if !proto.Equal(prev, st) {
				// Stored protos are immutable; Snapshot clones on read, so one
				// clone serves both cache storage and the publish callback.
				cloned := proto.CloneOf(st)
				c.repos[toplevel] = cloned
				changed = append(changed, changedRepo{
					toplevel: toplevel,
					status:   cloned,
				})
			}
		}
		for oldTop := range evictedToplevels {
			changedToplevels = append(changedToplevels, oldTop)
			stillReferenced := false
			for _, mappedTop := range c.dirToToplevel {
				if mappedTop == oldTop {
					stillReferenced = true
					break
				}
			}
			if !stillReferenced {
				delete(c.repos, oldTop)
			}
		}
	}
	c.mu.Unlock()

	if c.publishFn != nil {
		for _, ch := range changed {
			c.publishFn(ch.toplevel, ch.status)
		}
	}
	if onToplevelChanged != nil {
		for _, ch := range changed {
			onToplevelChanged(ch.toplevel)
		}
		for _, oldTop := range changedToplevels {
			onToplevelChanged(oldTop)
		}
	}
	if onDirsResolved != nil && len(resolvedDirs) > 0 {
		onDirsResolved(resolvedDirs)
	}
	if onFlushed != nil {
		onFlushed()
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
