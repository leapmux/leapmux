package service

import (
	"cmp"
	"context"
	"io"
	"slices"
	"sync"
	"sync/atomic"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// TabTunnelConn is one TCP connection of a tab tunnel session. CloseWrite
// closes the write side only, so the target reads the end of the client's
// bytes and can still answer.
type TabTunnelConn interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// TabTunnelSession is the path of one tunnel session to its target: a
// dedicated channel to a sibling worker, or this worker's own network.
type TabTunnelSession interface {
	// Dial opens one connection to the target of the session.
	Dial(ctx context.Context) (TabTunnelConn, error)
	// Done ends when the session ends: after Close, and when the session lost
	// the path to its target.
	Done() <-chan struct{}
	// Close ends the session and every connection of it, and ends Done. It is
	// idempotent and safe from any goroutine.
	Close()
}

// TabTunnelSource states where a session comes from. SocketID is the tab
// socket that opened it. TabID is empty for a quake terminal, which has no tab.
type TabTunnelSource struct {
	SocketID string
	TabID    string
	TabType  leapmuxv1.TabType
}

// TabTunnelTarget states where the connections of a session dial to. WorkerID
// is the worker that dials.
type TabTunnelTarget struct {
	WorkerID string
	Addr     string
	Port     uint32
}

// TabTunnelStore holds every tunnel session that a process of a tab on this
// worker holds open (ControlIPCService.OpenTunnelSession). It is the one
// source for three readers:
//
//   - DialTunnelConn finds a session with Lookup, by the id and by the socket
//     that opened it.
//   - The frontends read the owner's list: the store publishes
//     TabTunnelsChanged when a session opens or ends, and the bootstrap of
//     WatchWorkerPrivateEvents replays it (snapshotFor).
//   - CloseTabTunnelSession ends one session with Stop.
//
// It lives in memory only. A session lives while its stream on the tab socket
// does, so nothing of it outlives the worker.
//
// The sessions are grouped by owner, keyed by the owner's id as the bus keys
// its subscribers, because the events go to the owner's subscribers only. Stop
// finds a session under the caller's key, so it compares no identity.
//
// Each change is published UNDER mu, so two events leave in the order of the
// two changes. An event states the whole list of the owner, never one change:
// the bus drops an event for a slow subscriber, and a later list repairs that.
// The bus publish never waits (see PrivateEventsBus.publish), so the hold is
// short, and the lock order is always mu, then the bus lock. snapshotFor and
// Sessions take only mu.
type TabTunnelStore struct {
	events *PrivateEventsBus

	mu      sync.Mutex
	byOwner map[string]*ownerTabTunnels
}

// ownerTabTunnels is the sessions of one user's tabs, by session id. An entry
// exists only while it holds a session.
type ownerTabTunnels struct {
	owner    userid.UserID
	sessions map[string]*TabTunnelEntry
}

// TabTunnelEntry is one stored session.
type TabTunnelEntry struct {
	// info is what the frontends read. The store and its events share it, so
	// it must stay immutable.
	info        *leapmuxv1.TabTunnelInfo
	socketID    string
	session     TabTunnelSession
	stopped     atomic.Bool
	streamEnded atomic.Bool
}

// SessionID returns the id that the store assigned to the session.
func (e *TabTunnelEntry) SessionID() string { return e.info.GetSessionId() }

// Dial opens one connection to the target of the session.
func (e *TabTunnelEntry) Dial(ctx context.Context) (TabTunnelConn, error) {
	return e.session.Dial(ctx)
}

// Done ends when the session ends.
func (e *TabTunnelEntry) Done() <-chan struct{} { return e.session.Done() }

// Target returns where the connections of the session dial to.
func (e *TabTunnelEntry) Target() TabTunnelTarget {
	return TabTunnelTarget{
		WorkerID: e.info.GetTargetWorkerId(),
		Addr:     e.info.GetTargetAddr(),
		Port:     e.info.GetTargetPort(),
	}
}

// Stopped reports whether Stop ended the session. Stop sets it before it
// closes the session, so a reader that wakes on Done reads the right value. It
// stays valid after End removed the entry.
func (e *TabTunnelEntry) Stopped() bool { return e.stopped.Load() }

// MarkStreamEnded records that the session's own control-socket stream ended
// before the target or Worker stopped. Call it before closing the session so
// connection streams that wake on Done cancel instead of reporting target_lost.
func (e *TabTunnelEntry) MarkStreamEnded() { e.streamEnded.Store(true) }

// StreamEnded reports whether MarkStreamEnded ran before the session closed.
func (e *TabTunnelEntry) StreamEnded() bool { return e.streamEnded.Load() }

// NewTabTunnelStore returns an empty store that publishes its changes on
// events.
func NewTabTunnelStore(events *PrivateEventsBus) *TabTunnelStore {
	return &TabTunnelStore{
		events:  events,
		byOwner: make(map[string]*ownerTabTunnels),
	}
}

// Open stores a session under a new id, publishes the owner's list, and returns
// its entry. The worker assigns the id, so a client cannot choose one.
//
// An unminted owner stores nothing and answers false. No subscriber could read
// the session: the bus refuses to register or publish to such an owner.
func (s *TabTunnelStore) Open(owner userid.UserID, source TabTunnelSource, target TabTunnelTarget, session TabTunnelSession) (*TabTunnelEntry, bool) {
	if owner.IsZero() {
		return nil, false
	}
	sessionID := id.Generate()
	entry := &TabTunnelEntry{
		info: &leapmuxv1.TabTunnelInfo{
			SessionId:      sessionID,
			TabId:          source.TabID,
			TabType:        source.TabType,
			TargetWorkerId: target.WorkerID,
			TargetAddr:     target.Addr,
			TargetPort:     target.Port,
		},
		socketID: source.SocketID,
		session:  session,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tunnels, found := s.byOwner[owner.String()]
	if !found {
		tunnels = &ownerTabTunnels{owner: owner, sessions: make(map[string]*TabTunnelEntry)}
		s.byOwner[owner.String()] = tunnels
	}
	tunnels.sessions[sessionID] = entry
	s.publishLocked(owner)
	return entry, true
}

// Lookup returns the session with sessionID that the socket socketID opened.
// It answers false for an unknown id and for the id of another socket.
//
// It has no form without a socket, and that is the whole isolation between two
// tabs: the token of one tab cannot reach the session of another.
func (s *TabTunnelStore) Lookup(socketID, sessionID string) (*TabTunnelEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, entry := s.findLocked(sessionID)
	if entry == nil || entry.socketID != socketID {
		return nil, false
	}
	return entry, true
}

// End removes a session and publishes the owner's list. The handler of the
// session's stream calls it when the stream ends. A second call does nothing.
func (s *TabTunnelStore) End(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tunnels, entry := s.findLocked(sessionID)
	if entry == nil {
		return
	}
	delete(tunnels.sessions, sessionID)
	if len(tunnels.sessions) == 0 {
		delete(s.byOwner, tunnels.owner.String())
	}
	s.publishLocked(tunnels.owner)
}

// Stop marks one session of owner as stopped and closes it. It answers false
// for an unknown id and for a session of another owner.
//
// It publishes the owner's list on every call, also for an unknown id. The bus
// drops an event for a slow subscriber, so a frontend can still show a session
// that the store no longer holds, and a repeated Stop is how that frontend
// agrees again.
//
// It does not remove the session. End does, when the session's stream ends.
func (s *TabTunnelStore) Stop(owner userid.UserID, sessionID string) bool {
	s.mu.Lock()
	var entry *TabTunnelEntry
	if tunnels, ok := s.byOwner[owner.String()]; ok {
		entry = tunnels.sessions[sessionID]
	}
	if entry != nil {
		entry.stopped.Store(true)
	}
	s.publishLocked(owner)
	s.mu.Unlock()
	if entry == nil {
		return false
	}
	// Outside mu: Close of a session to a sibling worker closes a channel.
	entry.session.Close()
	return true
}

// Sessions returns the sessions of owner, ordered by session id.
func (s *TabTunnelStore) Sessions(owner userid.UserID) []*leapmuxv1.TabTunnelInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionsLocked(owner)
}

// snapshotFor returns one TabTunnelsChanged when owner has a session, and
// nothing otherwise, for the bootstrap of WatchWorkerPrivateEvents. A new
// stream starts from an empty list, so an empty list needs no event.
//
// It takes only the store lock, never the bus lock, which is what lets
// SnapshotAndSubscribe call it: its snapshotFn must not reenter the bus.
func (s *TabTunnelStore) snapshotFor(owner userid.UserID) []*leapmuxv1.WorkerStateUpdate {
	sessions := s.Sessions(owner)
	if len(sessions) == 0 {
		return nil
	}
	return []*leapmuxv1.WorkerStateUpdate{tabTunnelsChangedUpdate(sessions)}
}

// findLocked returns the session with sessionID and the owner's entry that
// holds it, or nils. It looks under every owner, because the handlers of the
// tab socket state a session by its id alone. A worker serves one user, so
// that is one map lookup. The caller holds mu.
func (s *TabTunnelStore) findLocked(sessionID string) (*ownerTabTunnels, *TabTunnelEntry) {
	for _, tunnels := range s.byOwner {
		if entry, ok := tunnels.sessions[sessionID]; ok {
			return tunnels, entry
		}
	}
	return nil, nil
}

// sessionsLocked returns the sessions of owner, ordered by session id. Map
// iteration order is random, and a stable order keeps two events that state
// the same sessions equal. The caller holds mu.
func (s *TabTunnelStore) sessionsLocked(owner userid.UserID) []*leapmuxv1.TabTunnelInfo {
	tunnels, ok := s.byOwner[owner.String()]
	if !ok {
		return nil
	}
	sessions := make([]*leapmuxv1.TabTunnelInfo, 0, len(tunnels.sessions))
	for _, entry := range tunnels.sessions {
		sessions = append(sessions, entry.info)
	}
	slices.SortFunc(sessions, func(a, b *leapmuxv1.TabTunnelInfo) int {
		return cmp.Compare(a.GetSessionId(), b.GetSessionId())
	})
	return sessions
}

// publishLocked publishes the current list of owner. The caller holds mu.
func (s *TabTunnelStore) publishLocked(owner userid.UserID) {
	s.events.PublishTabTunnelsChanged(owner, s.sessionsLocked(owner))
}
