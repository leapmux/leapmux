package layout

import (
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// PresenceClearGrace is how long the tracker waits after a client's last
// WebSocket disconnects before evicting its presence entries.
const PresenceClearGrace = 60 * time.Second

// PresenceOption customizes a PresenceTracker.
type PresenceOption func(*PresenceTracker)

// WithPresenceClearGrace overrides the deferred clear grace window.
func WithPresenceClearGrace(d time.Duration) PresenceOption {
	return func(p *PresenceTracker) {
		p.clearGrace = d
	}
}

type presenceEntry struct {
	clientID   string
	receivedAt time.Time
}

type userPresence struct {
	owner userid.UserID
	// workspace_id -> client_id -> entry
	rows        map[string]map[string]*presenceEntry
	lastActive  map[string]string
	connCounts  map[string]int
	clearTimers map[string]*time.Timer
	clearGen    map[string]uint64
}

func newUserPresence(owner userid.UserID) *userPresence {
	return &userPresence{
		owner:       owner,
		rows:        make(map[string]map[string]*presenceEntry),
		lastActive:  make(map[string]string),
		connCounts:  make(map[string]int),
		clearTimers: make(map[string]*time.Timer),
		clearGen:    make(map[string]uint64),
	}
}

func (u *userPresence) empty() bool {
	return len(u.rows) == 0 && len(u.lastActive) == 0 && len(u.connCounts) == 0 && len(u.clearTimers) == 0
}

func (u *userPresence) activeLocked(workspaceID string) string {
	row := u.rows[workspaceID]
	var leader *presenceEntry
	var runnerUpAt time.Time
	for _, e := range row {
		switch {
		case leader == nil || e.receivedAt.After(leader.receivedAt):
			if leader != nil {
				runnerUpAt = leader.receivedAt
			}
			leader = e
		case e.receivedAt.After(runnerUpAt):
			runnerUpAt = e.receivedAt
		}
	}
	if leader == nil {
		return ""
	}
	if !leader.receivedAt.After(runnerUpAt) && len(row) > 1 {
		return ""
	}
	return leader.clientID
}

// PresenceTracker maintains ephemeral per-(user, workspace, client) heartbeats
// and emits PresenceNotification updates through SyncBroadcaster whenever a
// workspace's active client changes.
type PresenceTracker struct {
	mu          sync.Mutex
	users       map[string]*userPresence
	broadcaster syncbus.SyncBroadcaster
	clearGrace  time.Duration
	now         func() time.Time
	closed      bool
}

// NewPresenceTracker creates a tracker publishing changes to broadcaster.
func NewPresenceTracker(broadcaster syncbus.SyncBroadcaster, nowFn func() time.Time, opts ...PresenceOption) *PresenceTracker {
	if nowFn == nil {
		nowFn = time.Now
	}
	p := &PresenceTracker{
		users:       make(map[string]*userPresence),
		broadcaster: broadcaster,
		clearGrace:  PresenceClearGrace,
		now:         nowFn,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func (p *PresenceTracker) getOrCreateLocked(owner userid.UserID) *userPresence {
	key := owner.String()
	u, ok := p.users[key]
	if !ok {
		u = newUserPresence(owner)
		p.users[key] = u
	}
	return u
}

func (p *PresenceTracker) maybeDeleteUserLocked(owner userid.UserID) {
	key := owner.String()
	if u, ok := p.users[key]; ok && u.empty() {
		delete(p.users, key)
	}
}

// Heartbeat records a presence event for (owner, workspaceID, clientID),
// returning the new active client ID and whether the active client changed.
func (p *PresenceTracker) Heartbeat(owner userid.UserID, workspaceID, clientID string) (active string, changed bool) {
	if owner.IsZero() || workspaceID == "" || clientID == "" {
		return "", false
	}
	now := p.now()
	p.mu.Lock()
	u := p.getOrCreateLocked(owner)
	row, ok := u.rows[workspaceID]
	if !ok {
		row = make(map[string]*presenceEntry)
		u.rows[workspaceID] = row
	}
	row[clientID] = &presenceEntry{clientID: clientID, receivedAt: now}
	active = u.activeLocked(workspaceID)
	if active != u.lastActive[workspaceID] {
		u.lastActive[workspaceID] = active
		changed = true
	}
	p.mu.Unlock()

	if changed && p.broadcaster != nil {
		p.broadcaster.PublishPresence(owner, syncbus.PresenceNotification{
			WorkspaceID:        workspaceID,
			ActiveClientID:     active,
			UpdatedAtUnixMilli: now.UnixMilli(),
		})
	}
	return active, changed
}

// Active returns the currently active client for (owner, workspaceID).
func (p *PresenceTracker) Active(owner userid.UserID, workspaceID string) string {
	if owner.IsZero() || workspaceID == "" {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[owner.String()]
	if u == nil {
		return ""
	}
	return u.activeLocked(workspaceID)
}

// ActiveForWorkspaces returns the current active client ID for each requested
// workspace that has a non-empty leader.
func (p *PresenceTracker) ActiveForWorkspaces(owner userid.UserID, workspaceIDs []string) map[string]string {
	if owner.IsZero() || len(workspaceIDs) == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[owner.String()]
	if u == nil {
		return nil
	}
	var out map[string]string
	for _, wsID := range workspaceIDs {
		if active := u.activeLocked(wsID); active != "" {
			if out == nil {
				out = make(map[string]string)
			}
			out[wsID] = active
		}
	}
	return out
}

// OnConnect increments the live subscription count for (owner, clientID) and
// cancels any pending deferred-clear timer.
func (p *PresenceTracker) OnConnect(owner userid.UserID, clientID string) {
	if owner.IsZero() || clientID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	u := p.getOrCreateLocked(owner)
	u.connCounts[clientID]++
	if t, ok := u.clearTimers[clientID]; ok {
		t.Stop()
		delete(u.clearTimers, clientID)
	}
}

// OnDisconnect decrements the live subscription count for (owner, clientID).
// When the count reaches zero, a deferred clear runs after clearGrace.
func (p *PresenceTracker) OnDisconnect(owner userid.UserID, clientID string) {
	if owner.IsZero() || clientID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	u := p.users[owner.String()]
	if u == nil {
		return
	}
	u.connCounts[clientID]--
	if u.connCounts[clientID] > 0 {
		return
	}
	delete(u.connCounts, clientID)
	if t, ok := u.clearTimers[clientID]; ok {
		t.Stop()
	}
	if p.clearGrace <= 0 {
		delete(u.clearTimers, clientID)
		changes := p.removeClientLocked(u, clientID)
		p.maybeDeleteUserLocked(owner)
		nowMS := p.now().UnixMilli()
		p.mu.Unlock()
		p.publishChanges(owner, changes, nowMS)
		p.mu.Lock()
		return
	}
	u.clearGen[clientID]++
	gen := u.clearGen[clientID]
	u.clearTimers[clientID] = time.AfterFunc(p.clearGrace, func() {
		p.processClear(owner, clientID, gen)
	})
}

func (p *PresenceTracker) processClear(owner userid.UserID, clientID string, expectedGen uint64) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	u := p.users[owner.String()]
	if u == nil {
		p.mu.Unlock()
		return
	}
	if _, scheduled := u.clearTimers[clientID]; !scheduled || u.clearGen[clientID] != expectedGen {
		p.mu.Unlock()
		return
	}
	delete(u.clearTimers, clientID)
	delete(u.clearGen, clientID)
	if u.connCounts[clientID] > 0 {
		p.mu.Unlock()
		return
	}
	changes := p.removeClientLocked(u, clientID)
	p.maybeDeleteUserLocked(owner)
	nowMS := p.now().UnixMilli()
	p.mu.Unlock()

	p.publishChanges(owner, changes, nowMS)
}

// RemoveClient immediately drops every presence entry for (owner, clientID)
// and publishes any workspace leader transitions.
func (p *PresenceTracker) RemoveClient(owner userid.UserID, clientID string) map[string]string {
	if owner.IsZero() || clientID == "" {
		return nil
	}
	p.mu.Lock()
	u := p.users[owner.String()]
	if u == nil {
		p.mu.Unlock()
		return nil
	}
	changes := p.removeClientLocked(u, clientID)
	p.maybeDeleteUserLocked(owner)
	nowMS := p.now().UnixMilli()
	p.mu.Unlock()

	p.publishChanges(owner, changes, nowMS)
	return changes
}

func (p *PresenceTracker) removeClientLocked(u *userPresence, clientID string) map[string]string {
	var changes map[string]string
	for wsID, row := range u.rows {
		if _, ok := row[clientID]; !ok {
			continue
		}
		delete(row, clientID)
		if len(row) == 0 {
			delete(u.rows, wsID)
		}
		active := u.activeLocked(wsID)
		if active != u.lastActive[wsID] {
			if active == "" {
				delete(u.lastActive, wsID)
			} else {
				u.lastActive[wsID] = active
			}
			if changes == nil {
				changes = make(map[string]string)
			}
			changes[wsID] = active
		}
	}
	return changes
}

// SweepInactive drops presence entries older than cutoff across all users and
// publishes any resulting leader changes.
func (p *PresenceTracker) SweepInactive(cutoff time.Time) {
	type userChanges struct {
		owner   userid.UserID
		changes map[string]string
	}
	var all []userChanges
	nowMS := p.now().UnixMilli()

	p.mu.Lock()
	for key, u := range p.users {
		var changes map[string]string
		for wsID, row := range u.rows {
			for clientID, entry := range row {
				if entry.receivedAt.Before(cutoff) {
					delete(row, clientID)
				}
			}
			if len(row) == 0 {
				delete(u.rows, wsID)
			}
			active := u.activeLocked(wsID)
			if active == u.lastActive[wsID] {
				continue
			}
			if active == "" {
				delete(u.lastActive, wsID)
			} else {
				u.lastActive[wsID] = active
			}
			if changes == nil {
				changes = make(map[string]string)
			}
			changes[wsID] = active
		}
		if len(changes) > 0 {
			all = append(all, userChanges{owner: u.owner, changes: changes})
		}
		if u.empty() {
			delete(p.users, key)
		}
	}
	p.mu.Unlock()

	for _, uc := range all {
		p.publishChanges(uc.owner, uc.changes, nowMS)
	}
}

func (p *PresenceTracker) publishChanges(owner userid.UserID, changes map[string]string, nowMS int64) {
	if p.broadcaster == nil || len(changes) == 0 {
		return
	}
	for wsID, active := range changes {
		p.broadcaster.PublishPresence(owner, syncbus.PresenceNotification{
			WorkspaceID:        wsID,
			ActiveClientID:     active,
			UpdatedAtUnixMilli: nowMS,
		})
	}
}

// Close stops every pending deferred-clear timer. Idempotent.
func (p *PresenceTracker) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, u := range p.users {
		for cid, t := range u.clearTimers {
			t.Stop()
			delete(u.clearTimers, cid)
		}
	}
}
