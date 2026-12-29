package service

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/util/pathutil"
)

type worktreeDirLock struct {
	mu   sync.RWMutex
	refs int
}

// WorktreeLifecycle serializes directory removal with live-tab admission and
// worktree creation on overlapping path subtrees. Tabs and worktree creations
// take shared read locks on their target directory and its ancestors in sorted
// key order; removal takes an exclusive write lock on the worktree root through
// its final reference check, Git removal, and tracking retirement.
// The zero value is ready for use. A Service and its payload store must share one instance.
type WorktreeLifecycle struct {
	mounts  func(string) (checkoutMounts, error)
	locksMu sync.Mutex
	locks   map[string]*worktreeDirLock
	// beforeAdmissionFn controls the point before lock acquisition in tests.
	beforeAdmissionFn func()
	// Tests can observe contenders before or after acquiring subtree read/write locks.
	beforeCreationAdmissionFn func()
	afterCreationAdmissionFn  func()
	beforeRemovalAdmissionFn  func()
}

func normalizeLifecycleKey(dir string) string {
	key := filepath.Clean(dir)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

func (l *WorktreeLifecycle) readMounts(top string) (checkoutMounts, error) {
	if l.mounts != nil {
		return l.mounts(top)
	}
	return readCheckoutMounts(top)
}

func (l *WorktreeLifecycle) lifecycleDirectoryKeys(dirs []string, write bool) []string {
	keys := map[string]struct{}{}
	add := func(prefix, path string) {
		for {
			keys[prefix+normalizeLifecycleKey(path)] = struct{}{}
			if write || filepath.Dir(path) == path {
				return
			}
			path = filepath.Dir(path)
		}
	}
	var mounts checkoutMounts
	loaded := false
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		path, _, err := projectDirectory(dir)
		if err != nil {
			path = pathutil.CanonicalizeAbsent(dir)
		}
		add("", path)
		if runtime.GOOS != "linux" && l.mounts == nil {
			continue
		}
		if !loaded {
			// A missing mount snapshot cannot prohibit a launch. Destructive
			// checks obtain a fresh snapshot and refuse if that read fails.
			mounts, _ = l.readMounts(path)
			loaded = true
		}
		if mounts.coordinate != nil {
			if _, coordinate, err := mounts.coordinate(path); err == nil {
				add("mount:", coordinate)
			}
		}
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	slices.Sort(ordered)
	return ordered
}

func (l *WorktreeLifecycle) retainDirectoryLock(dir string) (string, *worktreeDirLock) {
	key := normalizeLifecycleKey(dir)
	l.locksMu.Lock()
	defer l.locksMu.Unlock()
	if l.locks == nil {
		l.locks = make(map[string]*worktreeDirLock)
	}
	entry := l.locks[key]
	if entry == nil {
		entry = &worktreeDirLock{}
		l.locks[key] = entry
	}
	entry.refs++
	return key, entry
}

func (l *WorktreeLifecycle) releaseDirectoryLock(key string, entry *worktreeDirLock) {
	l.locksMu.Lock()
	defer l.locksMu.Unlock()
	entry.refs--
	if entry.refs == 0 && l.locks[key] == entry {
		delete(l.locks, key)
	}
}

func (l *WorktreeLifecycle) lockOrdered(ordered []string, write bool) func() {
	type heldLock struct {
		key   string
		entry *worktreeDirLock
	}
	locks := make([]heldLock, 0, len(ordered))
	for _, key := range ordered {
		k, entry := l.retainDirectoryLock(key)
		if write {
			entry.mu.Lock()
		} else {
			entry.mu.RLock()
		}
		locks = append(locks, heldLock{key: k, entry: entry})
	}
	return func() {
		for _, lock := range slices.Backward(locks) {
			if write {
				lock.entry.mu.Unlock()
			} else {
				lock.entry.mu.RUnlock()
			}
			l.releaseDirectoryLock(lock.key, lock.entry)
		}
	}
}

// admit captures existing directories before it waits, then validates them under the locks.
// A planned new worktree can be absent. Its live row protects the path before Git creates it.
func (l *WorktreeLifecycle) admit(dirs ...string) (func(), error) {
	type directory struct{ original, canonical string }
	var existing []directory
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if canonical, err := nativeDirectory(dir); err == nil {
			existing = append(existing, directory{dir, canonical})
		}
	}
	ordered := l.lifecycleDirectoryKeys(dirs, false)
	if l.beforeAdmissionFn != nil {
		l.beforeAdmissionFn()
	}
	release := l.lockOrdered(ordered, false)
	if !slices.Equal(ordered, l.lifecycleDirectoryKeys(dirs, false)) {
		release()
		return nil, fmt.Errorf("tab directory changed during admission")
	}
	for _, dir := range existing {
		canonical, err := nativeDirectory(dir.original)
		if err != nil || canonical != dir.canonical {
			release()
			return nil, fmt.Errorf("tab directory changed during admission: %s", dir.original)
		}
	}
	return release, nil
}

// beginCreation takes shared read locks on every planned worktree path and its
// ancestors so removal of an overlapping worktree serializes with creation while
// unrelated workspaces and repositories proceed without contention.
func (l *WorktreeLifecycle) beginCreation(dirs ...string) func() {
	if l.beforeCreationAdmissionFn != nil {
		l.beforeCreationAdmissionFn()
	}
	release := l.lockCurrentRoutes(dirs, false)
	if l.afterCreationAdmissionFn != nil {
		l.afterCreationAdmissionFn()
	}
	return release
}

func (l *WorktreeLifecycle) remove(dir string) func() {
	if l.beforeRemovalAdmissionFn != nil {
		l.beforeRemovalAdmissionFn()
	}
	return l.lockCurrentRoutes([]string{dir}, true)
}

// A mount or directory can change during a lock wait. Never hold the old
// routes while acquiring the new ones, since their sort order can differ.
func (l *WorktreeLifecycle) lockCurrentRoutes(dirs []string, write bool) func() {
	keys := l.lifecycleDirectoryKeys(dirs, write)
	for {
		release := l.lockOrdered(keys, write)
		current := l.lifecycleDirectoryKeys(dirs, write)
		if slices.Equal(keys, current) {
			return release
		}
		release()
		keys = current
	}
}

func (l *WorktreeLifecycle) tryReadLock(dir string) bool {
	key, entry := l.retainDirectoryLock(pathutil.CanonicalizeAbsent(dir))
	defer l.releaseDirectoryLock(key, entry)
	if entry.mu.TryRLock() {
		entry.mu.RUnlock()
		return true
	}
	return false
}

func (l *WorktreeLifecycle) tryRemoveLock(dir string) bool {
	key, entry := l.retainDirectoryLock(pathutil.CanonicalizeAbsent(dir))
	defer l.releaseDirectoryLock(key, entry)
	if entry.mu.TryLock() {
		entry.mu.Unlock()
		return true
	}
	return false
}
