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

func collectAncestorKeys(keys map[string]struct{}, canonical string) {
	if canonical == "" {
		return
	}
	for ancestor := filepath.Clean(canonical); ; ancestor = filepath.Dir(ancestor) {
		keys[normalizeLifecycleKey(ancestor)] = struct{}{}
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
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

func (l *WorktreeLifecycle) rlockOrdered(ordered []string) func() {
	type heldLock struct {
		key   string
		entry *worktreeDirLock
	}
	locks := make([]heldLock, 0, len(ordered))
	for _, key := range ordered {
		k, entry := l.retainDirectoryLock(key)
		entry.mu.RLock()
		locks = append(locks, heldLock{key: k, entry: entry})
	}
	return func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].entry.mu.RUnlock()
			l.releaseDirectoryLock(locks[i].key, locks[i].entry)
		}
	}
}

// admit captures existing directories before it waits, then validates them under the locks.
// A planned new worktree can be absent. Its live row protects the path before Git creates it.
func (l *WorktreeLifecycle) admit(dirs ...string) (func(), error) {
	type directory struct{ original, canonical string }
	var existing []directory
	keys := make(map[string]struct{})
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		canonical, err := canonicalGitDirectory(dir)
		if err != nil {
			continue
		}
		existing = append(existing, directory{dir, canonical})
		collectAncestorKeys(keys, canonical)
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	slices.Sort(ordered)
	if l.beforeAdmissionFn != nil {
		l.beforeAdmissionFn()
	}
	release := l.rlockOrdered(ordered)
	for _, dir := range existing {
		canonical, err := canonicalGitDirectory(dir.original)
		if err != nil || !pathutil.SamePath(canonical, dir.canonical) {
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
	keys := make(map[string]struct{})
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		collectAncestorKeys(keys, pathutil.CanonicalizeAbsent(dir))
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	slices.Sort(ordered)
	if l.beforeCreationAdmissionFn != nil {
		l.beforeCreationAdmissionFn()
	}
	release := l.rlockOrdered(ordered)
	if l.afterCreationAdmissionFn != nil {
		l.afterCreationAdmissionFn()
	}
	return release
}

func (l *WorktreeLifecycle) remove(dir string) func() {
	if l.beforeRemovalAdmissionFn != nil {
		l.beforeRemovalAdmissionFn()
	}
	key, entry := l.retainDirectoryLock(pathutil.CanonicalizeAbsent(dir))
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		l.releaseDirectoryLock(key, entry)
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
