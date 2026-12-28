package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// fakeTabTunnelSession is a TabTunnelSession that counts its calls.
type fakeTabTunnelSession struct {
	dials  atomic.Int32
	closes atomic.Int32
	done   chan struct{}
	// onClose runs inside Close, before Done ends.
	onClose func()
	once    sync.Once
}

func newFakeTabTunnelSession() *fakeTabTunnelSession {
	return &fakeTabTunnelSession{done: make(chan struct{})}
}

func (s *fakeTabTunnelSession) Dial(context.Context) (TabTunnelConn, error) {
	s.dials.Add(1)
	return nil, nil
}

func (s *fakeTabTunnelSession) Done() <-chan struct{} { return s.done }

func (s *fakeTabTunnelSession) Close() {
	s.closes.Add(1)
	s.once.Do(func() {
		if s.onClose != nil {
			s.onClose()
		}
		close(s.done)
	})
}

var (
	tabTunnelOwner      = userid.MustNew("user-1")
	otherTabTunnelOwner = userid.MustNew("user-2")
)

// tabTunnelLists subscribes to the private events of owner on bus, and returns
// a channel that receives the session list of each TabTunnelsChanged event. It
// returns after the bus holds the subscriber.
func tabTunnelLists(t *testing.T, bus *PrivateEventsBus, owner userid.UserID) <-chan []*leapmuxv1.TabTunnelInfo {
	t.Helper()
	lists := make(chan []*leapmuxv1.TabTunnelInfo, 64)
	registered := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		var once sync.Once
		_ = bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{},
			nil,
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					once.Do(func() { close(registered) })
					return nil
				}
				if changed := evt.GetStateUpdate().GetTabTunnelsChanged(); changed != nil {
					lists <- changed.GetSessions()
				}
				return nil
			})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	testutil.Receive(t, registered, "the subscriber to register")
	return lists
}

// nextTabTunnelList waits for the next list that tabTunnelLists received.
func nextTabTunnelList(t *testing.T, lists <-chan []*leapmuxv1.TabTunnelInfo) []*leapmuxv1.TabTunnelInfo {
	t.Helper()
	return testutil.Receive(t, lists, "the store to publish a list")
}

// requireNoTabTunnelList fails the test when the store published a list that
// the test did not read. It publishes a sentinel list on the bus itself. A
// subscriber receives its events in the order of their publish, so the next
// list of the subscriber must be the sentinel: a list of the store would come
// first.
func requireNoTabTunnelList(t *testing.T, bus *PrivateEventsBus, owner userid.UserID, lists <-chan []*leapmuxv1.TabTunnelInfo) {
	t.Helper()
	bus.PublishTabTunnelsChanged(owner, []*leapmuxv1.TabTunnelInfo{{SessionId: "sentinel"}})
	assert.Equal(t, []string{"sentinel"}, sessionIDs(nextTabTunnelList(t, lists)),
		"the store published a list that the test did not expect")
}

func sessionIDs(sessions []*leapmuxv1.TabTunnelInfo) []string {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.GetSessionId())
	}
	return ids
}

func TestTabTunnelStore_OpenPublishesTheWholeList(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	lists := tabTunnelLists(t, bus, tabTunnelOwner)

	firstEntry, ok := store.Open(tabTunnelOwner,
		TabTunnelSource{SocketID: "a", TabID: "agent-1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		TabTunnelTarget{WorkerID: "worker-2", Addr: "10.0.0.5", Port: 5432},
		newFakeTabTunnelSession())
	require.True(t, ok)
	first := firstEntry.SessionID()
	require.NotEmpty(t, first)
	require.Equal(t, []string{first}, sessionIDs(nextTabTunnelList(t, lists)))

	secondEntry, ok := store.Open(tabTunnelOwner,
		TabTunnelSource{SocketID: "b", TabID: "term-1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		TabTunnelTarget{WorkerID: "worker-1", Addr: "127.0.0.1", Port: 8080},
		newFakeTabTunnelSession())
	require.True(t, ok)
	second := secondEntry.SessionID()
	require.NotEqual(t, first, second, "each session gets its own id")

	list := nextTabTunnelList(t, lists)
	require.Len(t, list, 2, "the event states the whole list, not the one change")
	byID := map[string]*leapmuxv1.TabTunnelInfo{list[0].GetSessionId(): list[0], list[1].GetSessionId(): list[1]}
	assert.Equal(t, "agent-1", byID[first].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, byID[first].GetTabType())
	assert.Equal(t, "worker-2", byID[first].GetTargetWorkerId())
	assert.Equal(t, "10.0.0.5", byID[first].GetTargetAddr())
	assert.Equal(t, uint32(5432), byID[first].GetTargetPort())
	assert.Equal(t, "term-1", byID[second].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, byID[second].GetTabType())
	assert.Equal(t, "worker-1", byID[second].GetTargetWorkerId())
	assert.Equal(t, "127.0.0.1", byID[second].GetTargetAddr())
	assert.Equal(t, uint32(8080), byID[second].GetTargetPort())

	opened := []string{first, second}
	for len(opened) < orderedSessionCount {
		id, _ := openTabTunnel(t, store, tabTunnelOwner, "c")
		opened = append(opened, id)
		list = nextTabTunnelList(t, lists)
	}
	assert.ElementsMatch(t, opened, sessionIDs(list))
	assert.IsIncreasing(t, sessionIDs(list), "the list is ordered by session id")
}

// orderedSessionCount is the number of sessions that a test opens before it
// asserts the order of a list. The ids are random, so a list of this many
// sessions is in order by chance once in 8! (40320) runs. With two sessions,
// a store that does not sort would pass about half of the runs.
const orderedSessionCount = 8

// openTabTunnel opens a session of owner on socket, and returns its id and its
// double.
func openTabTunnel(t *testing.T, store *TabTunnelStore, owner userid.UserID, socket string) (string, *fakeTabTunnelSession) {
	t.Helper()
	session := newFakeTabTunnelSession()
	entry, ok := store.Open(owner,
		TabTunnelSource{SocketID: socket, TabID: "term-1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		TabTunnelTarget{WorkerID: "worker-1", Addr: "127.0.0.1", Port: 8080},
		session)
	if !assert.True(t, ok) {
		return "", session
	}
	return entry.SessionID(), session
}

func TestTabTunnelStore_EndPublishesTheRest(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	first, _ := openTabTunnel(t, store, tabTunnelOwner, "a")
	second, _ := openTabTunnel(t, store, tabTunnelOwner, "a")
	lists := tabTunnelLists(t, bus, tabTunnelOwner)

	store.End(first)
	assert.Equal(t, []string{second}, sessionIDs(nextTabTunnelList(t, lists)))

	store.End(first)
	requireNoTabTunnelList(t, bus, tabTunnelOwner, lists)
	assert.Equal(t, []string{second}, sessionIDs(store.Sessions(tabTunnelOwner)))
}

func TestTabTunnelStore_LookupNeedsTheSocket(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	id, session := openTabTunnel(t, store, tabTunnelOwner, "a")

	entry, ok := store.Lookup("a", id)
	require.True(t, ok)
	_, _ = entry.Dial(context.Background())
	assert.Equal(t, int32(1), session.dials.Load(), "the entry dials through its session")
	assert.Equal(t, (<-chan struct{})(session.done), entry.Done(), "the entry's Done is the session's")

	_, ok = store.Lookup("b", id)
	assert.False(t, ok, "the id of a session must not reach it from another socket")
	_, ok = store.Lookup("a", "other")
	assert.False(t, ok)
	_, ok = store.Lookup("", id)
	assert.False(t, ok, "an empty socket id is no wildcard")
}

func TestTabTunnelStore_StopClosesAndMarks(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	id, session := openTabTunnel(t, store, tabTunnelOwner, "a")
	entry, ok := store.Lookup("a", id)
	require.True(t, ok)
	var stoppedInsideClose atomic.Bool
	session.onClose = func() { stoppedInsideClose.Store(entry.Stopped()) }

	require.False(t, entry.Stopped())
	assert.True(t, store.Stop(tabTunnelOwner, id))
	assert.Equal(t, int32(1), session.closes.Load())
	assert.True(t, stoppedInsideClose.Load(),
		"Stop must mark the entry before it closes the session: a reader that wakes on Done reads Stopped")
	assert.True(t, entry.Stopped())
	assert.Equal(t, []string{id}, sessionIDs(store.Sessions(tabTunnelOwner)), "Stop does not remove the session; End does")

	store.End(id)
	assert.True(t, entry.Stopped(), "Stopped stays valid after End removed the entry")
	assert.Empty(t, store.Sessions(tabTunnelOwner))
}

func TestTabTunnelStore_StopRefusesAnotherOwner(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	id, session := openTabTunnel(t, store, tabTunnelOwner, "a")
	entry, _ := store.Lookup("a", id)

	assert.False(t, store.Stop(otherTabTunnelOwner, id), "another user must not stop the session")
	assert.False(t, store.Stop(tabTunnelOwner, "unknown"))
	assert.False(t, store.Stop(userid.UserID{}, id), "an unminted caller owns no session")
	assert.Zero(t, session.closes.Load())
	assert.False(t, entry.Stopped())
}

func TestTabTunnelStore_StopPublishesOnEveryCall(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	id, _ := openTabTunnel(t, store, tabTunnelOwner, "a")
	lists := tabTunnelLists(t, bus, tabTunnelOwner)

	// A frontend that missed an event still shows a row. A Stop with an id
	// that the store does not hold must make it agree again.
	require.False(t, store.Stop(tabTunnelOwner, "unknown"))
	assert.Equal(t, []string{id}, sessionIDs(nextTabTunnelList(t, lists)))

	store.End(id)
	require.Empty(t, nextTabTunnelList(t, lists))
	require.False(t, store.Stop(tabTunnelOwner, id))
	assert.Empty(t, nextTabTunnelList(t, lists), "a Stop with no session states an empty list")
}

func TestTabTunnelStore_EndWithoutStopIsNotAStop(t *testing.T) {
	t.Parallel()
	store := NewTabTunnelStore(NewPrivateEventsBus())
	id, session := openTabTunnel(t, store, tabTunnelOwner, "a")
	entry, ok := store.Lookup("a", id)
	require.True(t, ok)

	store.End(id)

	assert.False(t, entry.Stopped())
	assert.Zero(t, session.closes.Load(), "End removes the session; its handler closes it")
	assert.Empty(t, store.Sessions(tabTunnelOwner))
	store.End("unknown")
}

func TestTabTunnelStore_SnapshotStatesTheList(t *testing.T) {
	t.Parallel()
	store := NewTabTunnelStore(NewPrivateEventsBus())
	// The sessions come from two sockets, so the list is the owner's and not
	// one socket's.
	sockets := []string{"a", "b"}
	opened := make([]string, 0, orderedSessionCount)
	for i := range orderedSessionCount {
		id, _ := openTabTunnel(t, store, tabTunnelOwner, sockets[i%len(sockets)])
		opened = append(opened, id)
	}

	events := store.snapshotFor(tabTunnelOwner)
	require.Len(t, events, 1)
	assert.ElementsMatch(t, opened, sessionIDs(events[0].GetTabTunnelsChanged().GetSessions()))
	assert.IsIncreasing(t, sessionIDs(events[0].GetTabTunnelsChanged().GetSessions()), "the list is ordered by session id")

	assert.Empty(t, store.snapshotFor(otherTabTunnelOwner), "an owner without a session gets no event")
	assert.Empty(t, store.snapshotFor(userid.UserID{}), "an unminted owner owns nothing")
}

func TestTabTunnelStore_UnmintedOwnerStoresNothing(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	lists := tabTunnelLists(t, bus, tabTunnelOwner)

	entry, ok := store.Open(userid.UserID{},
		TabTunnelSource{SocketID: "a"}, TabTunnelTarget{WorkerID: "worker-1", Addr: "127.0.0.1", Port: 80},
		newFakeTabTunnelSession())
	assert.False(t, ok)
	assert.Nil(t, entry)
	assert.Empty(t, store.Sessions(userid.UserID{}))

	own, _ := openTabTunnel(t, store, tabTunnelOwner, "a")
	assert.Equal(t, []string{own}, sessionIDs(nextTabTunnelList(t, lists)),
		"the list of a real owner states only its own session")
}

// The check of the plan's item 8 runs this test under the race detector.
func TestTabTunnelStore_ConcurrentOpenAndEnd(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)

	var kept []string
	for range 4 {
		id, _ := openTabTunnel(t, store, tabTunnelOwner, "kept")
		kept = append(kept, id)
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			id, _ := openTabTunnel(t, store, tabTunnelOwner, "churn")
			_, _ = store.Lookup("churn", id)
			_ = store.Sessions(tabTunnelOwner)
			_ = store.snapshotFor(tabTunnelOwner)
			store.Stop(tabTunnelOwner, id)
			store.End(id)
		})
	}
	wg.Wait()

	assert.ElementsMatch(t, kept, sessionIDs(store.Sessions(tabTunnelOwner)))
}

func TestPrivateEventVisible_TabTunnels(t *testing.T) {
	t.Parallel()
	evt := &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
			StateUpdate: tabTunnelsChangedUpdate([]*leapmuxv1.TabTunnelInfo{{SessionId: "s1", TargetAddr: "10.0.0.5", TargetPort: 5432}}),
		},
	}
	required := []leapmuxv1.Scope{
		leapmuxv1.Scope_SCOPE_TUNNEL_OPEN,
		leapmuxv1.Scope_SCOPE_WORKSPACE_READ,
		leapmuxv1.Scope_SCOPE_AGENT_READ,
		leapmuxv1.Scope_SCOPE_TERMINAL_READ,
	}
	owner := userid.MustNew("u1")

	full := channel.NewCaller(owner, authscope.MustNew(required...))
	assert.True(t, privateEventVisible(full, evt))
	assert.True(t, privateEventVisible(channel.LocalAgentCaller(owner), evt), "the unscoped caller sees the list")

	// The event states the targets of every tunnel, and tabs of both kinds. A
	// caller that lacks any one of the four scopes sees none of it.
	for _, missing := range required {
		t.Run("without "+missing.String(), func(t *testing.T) {
			caller := channel.NewCaller(owner, authscope.MustNew(required...).Without(missing))
			assert.False(t, privateEventVisible(caller, evt))
		})
	}
	assert.False(t, privateEventVisible(channel.Caller{UserID: owner}, evt), "the zero grant sees nothing")
}

func TestPrivateEventsSnapshot_IncludesTheTabTunnels(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	_, err := svc.TabStatuses.set(newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", "user-1"),
		tabTunnelOwner, defaultTabStatusKey, &leapmuxv1.TabStatus{Text: "Running the tests"}, svc.TabStatuses.currentCloseEpoch())
	require.NoError(t, err)
	id, _ := openTabTunnel(t, svc.TabTunnels, tabTunnelOwner, "a")

	snap, err := svc.buildPrivateEventsSnapshot(context.Background(), channel.LocalAgentCaller(tabTunnelOwner), PrivateSubscribeOptions{})
	require.NoError(t, err)
	events := snap.Updates

	var statuses, tunnelLists int
	for _, evt := range events {
		switch {
		case evt.GetTabStatusChanged() != nil:
			statuses++
			assert.Equal(t, "agent-1", evt.GetTabStatusChanged().GetTabId())
		case evt.GetTabTunnelsChanged() != nil:
			tunnelLists++
			assert.Equal(t, []string{id}, sessionIDs(evt.GetTabTunnelsChanged().GetSessions()))
		}
	}
	assert.Equal(t, 1, statuses, "the snapshot holds the tab status")
	assert.Equal(t, 1, tunnelLists, "the snapshot holds the tab tunnel list")
}

func TestCloseTabTunnelSession(t *testing.T) {
	t.Parallel()
	const method = leapmuxv1connect.WorkerPrivateServiceCloseTabTunnelSessionProcedure
	svc, d, _ := setupTestService(t)
	id, session := openTabTunnel(t, svc.TabTunnels, tabTunnelOwner, "a")

	w := newTestWriter()
	dispatch(d, method, &leapmuxv1.CloseTabTunnelSessionRequest{SessionId: id}, w)
	decodeResponse(t, w, &leapmuxv1.CloseTabTunnelSessionResponse{})
	assert.Equal(t, int32(1), session.closes.Load())
	entry, ok := svc.TabTunnels.Lookup("a", id)
	require.True(t, ok)
	assert.True(t, entry.Stopped())

	// An unknown id succeeds: the session already ended.
	w = newTestWriter()
	dispatch(d, method, &leapmuxv1.CloseTabTunnelSessionRequest{SessionId: "unknown"}, w)
	decodeResponse(t, w, &leapmuxv1.CloseTabTunnelSessionResponse{})
	assert.Equal(t, int32(1), session.closes.Load(), "an unknown id closes nothing")

	w = newTestWriter()
	dispatch(d, method, &leapmuxv1.CloseTabTunnelSessionRequest{}, w)
	assert.Equal(t, "session_id is required", requireRefused(t, w, codes.InvalidArgument))
}

func TestTabTunnelEntry_MarkStreamEndedSurvivesEnd(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	store := NewTabTunnelStore(bus)
	session := newFakeTabTunnelSession()
	entry, ok := store.Open(tabTunnelOwner, TabTunnelSource{SocketID: "a", TabID: "agent-1"}, TabTunnelTarget{WorkerID: "worker-b", Addr: "10.0.0.5", Port: 5432}, session)
	require.True(t, ok)

	assert.False(t, entry.StreamEnded())
	entry.MarkStreamEnded()
	assert.True(t, entry.StreamEnded())

	store.End(entry.SessionID())
	session.Close()
	assert.True(t, entry.StreamEnded(), "StreamEnded stays true after End removed the entry")
}
