package service

import (
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// checkoutSelectionLifetime bounds how long a reviewed selection grants its action.
const checkoutSelectionLifetime = 5 * time.Minute

// reviewedGitSelection binds one reviewed Git action to its owner and its path.
type reviewedGitSelection interface {
	reviewOwner() userid.UserID
	matchesReviewPath(path string) bool
}

type reviewedGitSelectionEntry[T any] struct {
	value     T
	expiresAt time.Time
}

// reviewedGitSelections stores the single-use selections of one reviewed Git
// action. Push and removal keep separate instances.
type reviewedGitSelections[T reviewedGitSelection] struct {
	mu      sync.Mutex
	entries map[string]reviewedGitSelectionEntry[T]
}

func (s *reviewedGitSelections[T]) put(selection T, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]reviewedGitSelectionEntry[T])
	}
	for key, entry := range s.entries {
		if !now.Before(entry.expiresAt) {
			delete(s.entries, key)
		}
	}
	selectionID := id.Generate()
	s.entries[selectionID] = reviewedGitSelectionEntry[T]{value: selection, expiresAt: now.Add(checkoutSelectionLifetime)}
	return selectionID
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
// A consuming read deletes the entry. A refusal leaves the entry in place.
func (s *reviewedGitSelections[T]) read(selectionID string, owner userid.UserID, path string, now time.Time, consume bool) (T, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero T
	entry, exists := s.entries[selectionID]
	if !exists || !now.Before(entry.expiresAt) ||
		!owner.MatchesUser(entry.value.reviewOwner()) || !entry.value.matchesReviewPath(path) {
		return zero, false
	}
	if consume {
		delete(s.entries, selectionID)
	}
	return entry.value, true
}
