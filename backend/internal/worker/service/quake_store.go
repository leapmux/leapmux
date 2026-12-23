package service

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const maxClosedQuakeIDs = 4096

// QuakeTerminal holds the in-memory metadata for an active quake terminal.
// Quake terminals live strictly in memory for the current Worker process and
// never persist to SQLite.
type QuakeTerminal struct {
	OwnerID       userid.UserID
	ID            string
	WorkingDir    string
	ShellStartDir string
	Shell         string
	Title         string
	Cols          int64
	Rows          int64
	StartupError  string
	CreatedAt     time.Time
	// OpenedBy holds the agents that opened the terminal, the nearest one first.
	OpenedBy   []channel.CallingAgent
	generation uint64
}

// QuakeTerminalStore tracks open quake terminals in memory, enforcing at most
// one active quake terminal per working directory. It also remembers recently
// closed quake IDs so late RestartTerminal RPCs still return FailedPrecondition.
type QuakeTerminalStore struct {
	mu             sync.Mutex
	byID           map[string]*QuakeTerminal
	byDir          map[string]*QuakeTerminal
	retiring       map[string]*QuakeTerminal
	closedIDs      map[string]struct{}
	closedOrder    []string
	lastGeneration uint64

	// Package-internal test hooks for deterministic concurrent-open tests.
	afterRegister  func(id string)
	hideLookupOnce func(workingDir string) bool
}

// NewQuakeTerminalStore constructs an empty in-memory QuakeTerminalStore.
func NewQuakeTerminalStore() *QuakeTerminalStore {
	return &QuakeTerminalStore{
		byID:      make(map[string]*QuakeTerminal),
		byDir:     make(map[string]*QuakeTerminal),
		retiring:  make(map[string]*QuakeTerminal),
		closedIDs: make(map[string]struct{}),
	}
}

// RegisterOrAdopt inserts q when its working directory has no active quake
// terminal and returns (q, true). When another quake terminal already owns
// q.WorkingDir, it returns a copy of the existing entry and created=false.
func (s *QuakeTerminalStore) RegisterOrAdopt(q QuakeTerminal) (QuakeTerminal, bool) {
	s.mu.Lock()
	if existing, ok := s.byDir[q.WorkingDir]; ok {
		adopted := *existing
		s.mu.Unlock()
		return adopted, false
	}
	if q.CreatedAt.IsZero() {
		q.CreatedAt = nowMillis()
	}
	s.lastGeneration++
	q.generation = s.lastGeneration
	stored := new(QuakeTerminal)
	*stored = q
	delete(s.closedIDs, q.ID)
	s.byID[q.ID] = stored
	s.byDir[q.WorkingDir] = stored
	afterHook := s.afterRegister
	s.mu.Unlock()
	if afterHook != nil {
		afterHook(q.ID)
	}
	return q, true
}

// Get returns a copy of the quake terminal for id.
func (s *QuakeTerminalStore) Get(id string) (QuakeTerminal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.byID[id]
	if !ok {
		return QuakeTerminal{}, false
	}
	return *q, true
}

// GetByWorkingDir returns a copy of the quake terminal registered for dir.
func (s *QuakeTerminalStore) GetByWorkingDir(dir string) (QuakeTerminal, bool) {
	s.mu.Lock()
	if s.hideLookupOnce != nil && s.hideLookupOnce(dir) {
		s.hideLookupOnce = nil
		s.mu.Unlock()
		return QuakeTerminal{}, false
	}
	q, ok := s.byDir[dir]
	if !ok {
		s.mu.Unlock()
		return QuakeTerminal{}, false
	}
	copied := *q
	s.mu.Unlock()
	return copied, true
}

// currentGeneration accepts a liveness observation only while that exact
// generation is still available for adoption.
func (s *QuakeTerminalStore) currentGeneration(observed QuakeTerminal) (QuakeTerminal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.byDir[observed.WorkingDir]
	if current == nil || current.generation != observed.generation {
		return QuakeTerminal{}, false
	}
	return *current, true
}

// Has reports whether id is an active quake terminal.
func (s *QuakeTerminalStore) Has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.byID[id]
	return ok
}

// IsKnownQuake reports whether id is an active or previously closed quake terminal.
func (s *QuakeTerminalStore) IsKnownQuake(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[id]; ok {
		return true
	}
	_, closed := s.closedIDs[id]
	return closed
}

// ListOpen returns copies of every active quake terminal.
func (s *QuakeTerminalStore) ListOpen() []QuakeTerminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.byID) == 0 {
		return nil
	}
	out := make([]QuakeTerminal, 0, len(s.byID))
	for _, q := range s.byID {
		out = append(out, *q)
	}
	slices.SortFunc(out, func(a, b QuakeTerminal) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// ListByWorkingDirs returns copies of active quake terminals whose working
// directory is in dirs.
func (s *QuakeTerminalStore) ListByWorkingDirs(dirs []string) []QuakeTerminal {
	if len(dirs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := make(map[string]struct{}, len(dirs))
	var out []QuakeTerminal
	for _, dir := range dirs {
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		if q, ok := s.byDir[dir]; ok {
			out = append(out, *q)
		}
	}
	return out
}

// UpdateTitle updates the stored title for an active quake terminal.
func (s *QuakeTerminalStore) UpdateTitle(id, title string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.byID[id]
	if !ok {
		return false
	}
	q.Title = title
	return true
}

// SetStartupError sets or clears the startup error for an active quake terminal.
func (s *QuakeTerminalStore) SetStartupError(id, errMsg string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.byID[id]
	if !ok {
		return false
	}
	q.StartupError = errMsg
	return true
}

// Delete removes id from the store and remembers it as a closed quake ID.
func (s *QuakeTerminalStore) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unregister(id)
}

func (s *QuakeTerminalStore) beginRetirement(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.byID[id]
	if entry == nil {
		return false
	}
	s.retiring[id] = entry
	s.unregister(id)
	return true
}

func (s *QuakeTerminalStore) finishRetirement(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.retiring, id)
}

func (s *QuakeTerminalStore) removalReferenceDirs(includeActive bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	dirs := make([]string, 0, len(s.byID)+len(s.retiring))
	if includeActive {
		for _, q := range s.byID {
			dirs = append(dirs, q.WorkingDir)
		}
	}
	for _, q := range s.retiring {
		dirs = append(dirs, q.WorkingDir)
	}
	return dirs
}

// unregister removes an active registration while the caller holds the store lock.
func (s *QuakeTerminalStore) unregister(id string) {
	q, ok := s.byID[id]
	if !ok {
		return
	}
	delete(s.byID, id)
	if s.byDir[q.WorkingDir] == q {
		delete(s.byDir, q.WorkingDir)
	}
	if _, recorded := s.closedIDs[id]; !recorded {
		if len(s.closedOrder) >= maxClosedQuakeIDs {
			evicted := s.closedOrder[0]
			copy(s.closedOrder, s.closedOrder[1:])
			s.closedOrder[len(s.closedOrder)-1] = ""
			s.closedOrder = s.closedOrder[:len(s.closedOrder)-1]
			delete(s.closedIDs, evicted)
		}
		s.closedIDs[id] = struct{}{}
		s.closedOrder = append(s.closedOrder, id)
	}
}
