package service

import (
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// Each action store holds at most three directory handles per review.
// On macOS all handles share one additional kqueue descriptor.
const maxGuardedReviews = 32

// checkoutSelectionLifetime limits how long a reviewed selection grants its action.
const checkoutSelectionLifetime = 5 * time.Minute

// reviewedGitSelection binds one reviewed Git action to its owner and its path.
type reviewedGitSelection interface {
	releaseReview()
	consumeReview() error
	reviewOwner() userid.UserID
	matchesReviewPath(path string) bool
}

type reviewedGitSelectionEntry[T any] struct {
	value     T
	expiresAt time.Time
	timer     *quartz.Timer
}

// reviewedGitSelections stores the single-use selections of one reviewed Git
// action. Push and removal keep separate instances.
type reviewedGitSelections[T reviewedGitSelection] struct {
	clock   quartz.Clock
	closed  bool
	mu      sync.Mutex
	entries map[string]reviewedGitSelectionEntry[T]
}

func (s *reviewedGitSelections[T]) put(selection T, now time.Time) string {
	s.mu.Lock()
	if s.closed || len(s.entries) >= maxGuardedReviews || selection.reviewOwner().IsZero() {
		s.mu.Unlock()
		selection.releaseReview()
		return ""
	}
	if s.entries == nil {
		s.entries = make(map[string]reviewedGitSelectionEntry[T])
	}
	key := id.Generate()
	deadline := now.Add(checkoutSelectionLifetime)
	timer := s.clock.AfterFunc(deadline.Sub(s.clock.Now()), func() { s.expire(key) })
	s.entries[key] = reviewedGitSelectionEntry[T]{value: selection, expiresAt: deadline, timer: timer}
	s.mu.Unlock()
	return key
}

// A renewal extends the deadline without racing the original timer.
func (s *reviewedGitSelections[T]) expire(key string) {
	s.mu.Lock()
	entry, ok := s.entries[key]
	if !ok {
		s.mu.Unlock()
		return
	}
	if remaining := entry.expiresAt.Sub(s.clock.Now()); remaining > 0 {
		entry.timer = s.clock.AfterFunc(remaining, func() { s.expire(key) })
		s.entries[key] = entry
		s.mu.Unlock()
		return
	}
	delete(s.entries, key)
	s.mu.Unlock()
	entry.value.releaseReview()
}

func (s *reviewedGitSelections[T]) shutdown() {
	s.mu.Lock()
	s.closed = true
	entries := s.entries
	s.entries = nil
	s.mu.Unlock()
	for _, entry := range entries {
		entry.timer.Stop()
		entry.value.releaseReview()
	}
}

// renew extends the lifetime of a selection to until, and never shortens it.
// It applies the checks of read, and reports whether the selection exists.
func (s *reviewedGitSelections[T]) renew(selectionID string, owner userid.UserID, path string, now, until time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, exists := s.entries[selectionID]
	if !exists || !now.Before(entry.expiresAt) ||
		!owner.MatchesUser(entry.value.reviewOwner()) || !entry.value.matchesReviewPath(path) {
		return false
	}
	if until.After(entry.expiresAt) {
		entry.expiresAt = until
		s.entries[selectionID] = entry
	}
	return true
}

// read returns the selection while its owner, its path and its lifetime hold.
// A mismatched request leaves the entry in place. A consuming read claims
// it once, even when the final directory check refuses the action.
func (s *reviewedGitSelections[T]) read(selectionID string, owner userid.UserID, path string, now time.Time, consume bool) (T, bool) {
	s.mu.Lock()
	var zero T
	entry, exists := s.entries[selectionID]
	if !exists || !now.Before(entry.expiresAt) ||
		!owner.MatchesUser(entry.value.reviewOwner()) || !entry.value.matchesReviewPath(path) {
		s.mu.Unlock()
		return zero, false
	}
	if consume {
		delete(s.entries, selectionID)
	}
	s.mu.Unlock()
	if consume {
		entry.timer.Stop()
		if entry.value.consumeReview() != nil {
			return zero, false
		}
	}
	return entry.value, true
}
