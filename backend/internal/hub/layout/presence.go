package layout

import (
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// PresenceClearGrace is how long the tracker waits after a client's last
// WebSocket disconnects abnormally before evicting its presence entry.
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
	seq        uint64
	receivedAt time.Time
}

type userPresence struct {
	owner        userid.UserID
	entries      map[string]*presenceEntry
	lastActive   string
	nextSeq      uint64
	connCounts   map[string]int
	connectedSeq map[string]uint64
	clearTimers  map[string]*time.Timer
	clearGen     map[string]uint64
}

func newUserPresence(owner userid.UserID) *userPresence {
	return &userPresence{
		owner:        owner,
		entries:      make(map[string]*presenceEntry),
		connCounts:   make(map[string]int),
		connectedSeq: make(map[string]uint64),
		clearTimers:  make(map[string]*time.Timer),
		clearGen:     make(map[string]uint64),
	}
}

func (u *userPresence) empty() bool {
	return len(u.entries) == 0 && u.lastActive == "" && len(u.connCounts) == 0 && len(u.clearTimers) == 0
}

// activeLocked picks the single unambiguous active client for this user.
// Claimed entries (ordered by monotonic seq) take precedence over unclaimed
// live connections; if all claimed clients leave while another subscriber is
// still connected, the most recently connected subscriber becomes leader so a
// single remaining client never falls silent.
func (u *userPresence) activeLocked() string {
	var leader *presenceEntry
	for _, e := range u.entries {
		if leader == nil || e.seq > leader.seq {
			leader = e
		}
	}
	if leader != nil {
		return leader.clientID
	}
	var fallbackID string
	var fallbackSeq uint64
	for clientID, count := range u.connCounts {
		if count <= 0 {
			continue
		}
		seq := u.connectedSeq[clientID]
		if fallbackID == "" || seq > fallbackSeq {
			fallbackID = clientID
			fallbackSeq = seq
		}
	}
	return fallbackID
}

// PresenceTracker maintains ephemeral user-wide per-client heartbeats and
// emits PresenceNotification updates through SyncBroadcaster whenever a user's
// active client changes.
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

func (p *PresenceTracker) reconcileLeaderLocked(u *userPresence, now time.Time) (active string, changed bool, note syncbus.PresenceNotification) {
	active = u.activeLocked()
	if active == u.lastActive {
		return active, false, syncbus.PresenceNotification{}
	}
	u.lastActive = active
	u.nextSeq++
	return active, true, syncbus.PresenceNotification{
		ActiveClientID:     active,
		Seq:                u.nextSeq,
		UpdatedAtUnixMilli: now.UnixMilli(),
	}
}

// Heartbeat records a presence claim for (owner, clientID), returning the new
// active client ID and whether the active client changed.
func (p *PresenceTracker) Heartbeat(owner userid.UserID, clientID string) (active string, changed bool) {
	if owner.IsZero() || clientID == "" {
		return "", false
	}
	now := p.now()
	p.mu.Lock()
	u := p.getOrCreateLocked(owner)
	u.nextSeq++
	u.entries[clientID] = &presenceEntry{
		clientID:   clientID,
		seq:        u.nextSeq,
		receivedAt: now,
	}
	var note syncbus.PresenceNotification
	active, changed, note = p.reconcileLeaderLocked(u, now)
	p.mu.Unlock()

	if changed && p.broadcaster != nil {
		p.broadcaster.PublishPresence(owner, note)
	}
	return active, changed
}

// Active returns the currently active client for owner, or "" when none.
func (p *PresenceTracker) Active(owner userid.UserID) string {
	if owner.IsZero() {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[owner.String()]
	if u == nil {
		return ""
	}
	return u.activeLocked()
}

// OnConnect increments the live subscription count for (owner, clientID),
// cancels any pending deferred-clear timer, and elects clientID immediately
// when the user has no current leader.
func (p *PresenceTracker) OnConnect(owner userid.UserID, clientID string) {
	if owner.IsZero() || clientID == "" {
		return
	}
	now := p.now()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	u := p.getOrCreateLocked(owner)
	u.connCounts[clientID]++
	u.nextSeq++
	u.connectedSeq[clientID] = u.nextSeq
	if t, ok := u.clearTimers[clientID]; ok {
		t.Stop()
		delete(u.clearTimers, clientID)
	}
	// Auto-elect the first connected client when no claimed entry exists yet,
	// so a newly opened tab leads immediately without stealing from an already
	// active client when a background tab connects later.
	if len(u.entries) == 0 {
		u.nextSeq++
		u.entries[clientID] = &presenceEntry{
			clientID:   clientID,
			seq:        u.nextSeq,
			receivedAt: now,
		}
	}
	_, changed, note := p.reconcileLeaderLocked(u, now)
	p.mu.Unlock()

	if changed && p.broadcaster != nil {
		p.broadcaster.PublishPresence(owner, note)
	}
}

// OnDisconnect decrements the live subscription count for (owner, clientID).
// When the count reaches zero, immediate=true (a clean WebSocket close, such
// as closing or reloading a tab) evicts clientID right away; otherwise a
// deferred clear runs after clearGrace.
func (p *PresenceTracker) OnDisconnect(owner userid.UserID, clientID string, immediate bool) {
	if owner.IsZero() || clientID == "" {
		return
	}
	now := p.now()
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
	u.connCounts[clientID]--
	if u.connCounts[clientID] > 0 {
		p.mu.Unlock()
		return
	}
	delete(u.connCounts, clientID)
	delete(u.connectedSeq, clientID)
	if t, ok := u.clearTimers[clientID]; ok {
		t.Stop()
	}
	if immediate || p.clearGrace <= 0 {
		delete(u.clearTimers, clientID)
		delete(u.clearGen, clientID)
		delete(u.entries, clientID)
		_, changed, note := p.reconcileLeaderLocked(u, now)
		p.maybeDeleteUserLocked(owner)
		p.mu.Unlock()
		if changed && p.broadcaster != nil {
			p.broadcaster.PublishPresence(owner, note)
		}
		return
	}
	u.clearGen[clientID]++
	gen := u.clearGen[clientID]
	u.clearTimers[clientID] = time.AfterFunc(p.clearGrace, func() {
		p.processClear(owner, clientID, gen)
	})
	p.mu.Unlock()
}

func (p *PresenceTracker) processClear(owner userid.UserID, clientID string, expectedGen uint64) {
	now := p.now()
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
	delete(u.entries, clientID)
	_, changed, note := p.reconcileLeaderLocked(u, now)
	p.maybeDeleteUserLocked(owner)
	p.mu.Unlock()

	if changed && p.broadcaster != nil {
		p.broadcaster.PublishPresence(owner, note)
	}
}

// SweepInactive drops presence entries older than cutoff for clients without
// an active WebSocket subscription and publishes any resulting leader changes.
// Connected subscribers keep their presence for the lifetime of the stream.
func (p *PresenceTracker) SweepInactive(cutoff time.Time) {
	type userChange struct {
		owner userid.UserID
		note  syncbus.PresenceNotification
	}
	var all []userChange
	now := p.now()

	p.mu.Lock()
	for key, u := range p.users {
		for clientID, entry := range u.entries {
			if u.connCounts[clientID] == 0 && entry.receivedAt.Before(cutoff) {
				delete(u.entries, clientID)
			}
		}
		if _, changed, note := p.reconcileLeaderLocked(u, now); changed {
			all = append(all, userChange{owner: u.owner, note: note})
		}
		if u.empty() {
			delete(p.users, key)
		}
	}
	p.mu.Unlock()

	if p.broadcaster == nil {
		return
	}
	for _, uc := range all {
		p.broadcaster.PublishPresence(uc.owner, uc.note)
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
