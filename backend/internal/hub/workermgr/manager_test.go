package workermgr

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/sendq"
)

// local equivalents of workermgrtest — this package cannot import that one
// without a cycle (workermgrtest imports workermgr).

type testRecorder struct {
	mu   sync.Mutex
	msgs []*leapmuxv1.ConnectResponse
	err  error
}

func (r *testRecorder) Write(msg *leapmuxv1.ConnectResponse) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.msgs = append(r.msgs, msg)
	return nil
}

func (r *testRecorder) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.msgs)
}

func (r *testRecorder) Messages() []*leapmuxv1.ConnectResponse {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*leapmuxv1.ConnectResponse, len(r.msgs))
	copy(out, r.msgs)
	return out
}

// testConnOwner is the account every fixture built by newTestConn belongs to.
// Tests about the per-account cap name their own owners via newOwnedTestConn;
// the rest share this one, which keeps them all in a single bucket so a test
// that DOES set a cap on a shared fixture cannot accidentally read as unlimited.
const testConnOwner = "u1"

func newTestConn(t *testing.T, workerID string, write func(*leapmuxv1.ConnectResponse) error, greeting *leapmuxv1.ConnectResponse) (*Conn, *SendPump) {
	t.Helper()
	return newOwnedTestConn(t, workerID, testConnOwner, write, greeting)
}

func newOwnedTestConn(t *testing.T, workerID, owner string, write func(*leapmuxv1.ConnectResponse) error, greeting *leapmuxv1.ConnectResponse) (*Conn, *SendPump) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	if write == nil {
		write = func(*leapmuxv1.ConnectResponse) error { return nil }
	}
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID:      workerID,
		Owner:         owner,
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(_ context.Context, msg *leapmuxv1.ConnectResponse) error { return write(msg) },
		OnChannelShed: ignoreChannelShed,
		Greeting:      greeting,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)
	return conn, pump
}

func newAutoDrainedConn(t *testing.T, workerID string, greeting *leapmuxv1.ConnectResponse) (*Conn, *testRecorder) {
	t.Helper()
	rec := &testRecorder{}
	conn, pump := newTestConn(t, workerID, rec.Write, greeting)
	go func() {
		for {
			select {
			case <-pump.Ready():
				_ = pump.Drain()
			case <-conn.Done():
				return
			}
		}
	}()
	return conn, rec
}

func TestMarkDeregistering(t *testing.T) {
	m := New(DenyAllReach())
	conn, _ := newTestConn(t, "b1", nil, nil)
	_, err := m.Register(conn)
	require.NoError(t, err)
	t.Cleanup(func() { m.Unregister("b1", conn) })

	assert.False(t, m.IsDeregistering("b1"))

	m.MarkDeregistering("b1")
	assert.True(t, m.IsDeregistering("b1"))

	assert.False(t, m.IsDeregistering("b2"))
}

func TestRegister_ReturnsReplacedFlag(t *testing.T) {
	m := New(DenyAllReach())

	conn1, _ := newTestConn(t, "w1", nil, nil)
	conn2, _ := newTestConn(t, "w1", nil, nil)
	conn3, _ := newTestConn(t, "w2", nil, nil)

	replaced, err := m.Register(conn1)
	require.NoError(t, err)
	assert.Nil(t, replaced)
	replaced, err = m.Register(conn2)
	require.NoError(t, err)
	assert.Equal(t, conn1, replaced)
	replaced, err = m.Register(conn3)
	require.NoError(t, err)
	assert.Nil(t, replaced)

	assert.Equal(t, conn2, m.ConnForTrustedPath("w1"))
	assert.False(t, m.Unregister("w1", conn1))
	assert.True(t, m.Unregister("w1", conn2))
}

func TestRegister_FencesReplacedConnection(t *testing.T) {
	m := New(DenyAllReach())
	oldSends := 0
	cancelled := false
	oldConn, _ := newTestConn(t, "w1", func(*leapmuxv1.ConnectResponse) error {
		oldSends++
		return nil
	}, nil)
	// Swap cancel so we can observe fencing.
	oldCancel := oldConn.cancel
	oldConn.cancel = func() {
		cancelled = true
		oldCancel()
	}
	_, _ = m.Register(oldConn)

	newConn, _ := newTestConn(t, "w1", nil, nil)
	replaced2, err2 := m.Register(newConn)
	require.NoError(t, err2)
	assert.Equal(t, oldConn, replaced2)
	assert.ErrorIs(t, oldConn.Send(&leapmuxv1.ConnectResponse{}), ErrConnectionClosed)
	assert.Zero(t, oldSends)
	assert.True(t, cancelled)
}

func TestConnFenceRejectsLaterSend(t *testing.T) {
	sent := 0
	conn, _ := newTestConn(t, "w1", func(*leapmuxv1.ConnectResponse) error {
		sent++
		return nil
	}, nil)
	conn.Fence()

	err := conn.Send(&leapmuxv1.ConnectResponse{})

	assert.ErrorIs(t, err, ErrConnectionClosed)
	assert.Zero(t, sent)
}

func TestFenceReturnsWhileAWriteIsParked(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	conn, pump := newTestConn(t, "w1", func(*leapmuxv1.ConnectResponse) error {
		close(started)
		<-release
		return nil
	}, nil)
	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{}))
	go func() { _ = pump.Drain() }()
	<-started

	fenceDone := make(chan struct{})
	go func() {
		conn.Fence()
		close(fenceDone)
	}()
	select {
	case <-fenceDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Fence blocked behind a parked drain write")
	}
}

func TestUnregisterReturnsWhileAWriteIsParked(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	conn, pump := newTestConn(t, "worker", func(*leapmuxv1.ConnectResponse) error {
		close(started)
		<-release
		return nil
	}, nil)
	mgr := New(DenyAllReach())
	_, _ = mgr.Register(conn)
	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{}))
	go func() { _ = pump.Drain() }()
	<-started

	unregistered := make(chan bool, 1)
	go func() { unregistered <- mgr.Unregister("worker", conn) }()

	select {
	case removed := <-unregistered:
		assert.True(t, removed)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Unregister blocked behind a parked drain write")
	}
	assert.False(t, mgr.OnlineForTrustedPath("worker"))

	// Unregister no longer Fences: the handler drains then Fences so leftover
	// frames are not discarded. Send may still enqueue until Fence.
	require.NoError(t, conn.Send(&leapmuxv1.ConnectResponse{}))
	conn.Fence()
	assert.ErrorIs(t, conn.Send(&leapmuxv1.ConnectResponse{}), ErrConnectionClosed)
}

func TestManager_ConnForTrustedPath_NotRegistered(t *testing.T) {
	m := New(DenyAllReach())

	conn := m.ConnForTrustedPath("nonexistent-worker")
	assert.Nil(t, conn, "ConnForTrustedPath on unregistered worker should return nil")
}

func TestManager_OnlineForTrustedPath_NotRegistered(t *testing.T) {
	m := New(DenyAllReach())

	assert.False(t, m.OnlineForTrustedPath("nonexistent-worker"), "OnlineForTrustedPath should return false for unknown worker")
}

// Register enqueues a Conn's Greeting BEFORE publishing it. With a single
// handler drain that makes it mechanically the first frame written.
func TestRegisterSendsGreetingBeforePublishing(t *testing.T) {
	m := New(DenyAllReach())

	rec := &testRecorder{}
	greeting := &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{RegisteredBy: "alice"},
		},
	}
	conn, pump := newTestConn(t, "w1", rec.Write, greeting)

	replaced, err := m.Register(conn)
	require.NoError(t, err)
	assert.Nil(t, replaced)
	assert.Nil(t, conn.Greeting, "Register clears Greeting after enqueue")
	assert.Same(t, conn, m.ConnForTrustedPath("w1"), "conn must be published after Register")
	assert.Zero(t, rec.Len(), "greeting is queued, not written, until Drain")

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	require.NoError(t, pump.Drain())

	msgs := rec.Messages()
	require.Len(t, msgs, 2)
	assert.NotNil(t, msgs[0].GetWorkerIdentity(), "greeting must be frame 0")
	assert.NotNil(t, msgs[1].GetReconcileNudge(), "post-Register enqueue drains after the greeting")
}

// A greeting that cannot be enqueued (fenced queue) must not be published.
func TestRegisterRefusesGreetingOnAFencedConn(t *testing.T) {
	m := New(DenyAllReach())
	conn, _ := newTestConn(t, "w1", nil, &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{RegisteredBy: "alice"},
		},
	})
	conn.Fence()

	replaced, err := m.Register(conn)
	require.ErrorIs(t, err, ErrConnectionClosed)
	assert.Nil(t, replaced)
	assert.Nil(t, m.ConnForTrustedPath("w1"), "a conn whose greeting cannot be enqueued must not be published")
}

// A conn with no greeting registers exactly as before -- the field is optional.
func TestRegisterWithoutGreetingPublishes(t *testing.T) {
	m := New(DenyAllReach())
	conn, _ := newTestConn(t, "w1", nil, nil)
	replaced, err := m.Register(conn)
	require.NoError(t, err)
	assert.Nil(t, replaced)
	assert.NotNil(t, m.ConnForTrustedPath("w1"))
}

type fakeReachAuthorizer struct {
	err   error
	asked []string
}

func (f *fakeReachAuthorizer) AuthorizeWorkerReach(_ context.Context, _ *auth.UserInfo, workerID string) error {
	f.asked = append(f.asked, workerID)
	return f.err
}

func TestNew_RequiresReachAuthorizer(t *testing.T) {
	assert.Panics(t, func() { New(nil) },
		"a registry with no gate must not be constructible")

	var typedNil *fakeReachAuthorizer
	assert.Panics(t, func() { New(typedNil) },
		"a typed-nil authorizer is still no gate")
}

func TestDenyAllReach_Denies(t *testing.T) {
	m := New(DenyAllReach())
	conn, _ := newTestConn(t, "w1", nil, nil)
	_, err := m.Register(conn)
	require.NoError(t, err)

	got, err := m.ConnForUser(context.Background(), &auth.UserInfo{}, "w1")
	require.ErrorIs(t, err, ErrReachDenied,
		"a deny-all registry must refuse user-directed reach")
	assert.Nil(t, got, "no connection may be returned by a deny-all registry")
}

// OwnerConnsForTrustedPath returns the connections of one owner's workers and
// no other owner's, and nothing for an owner with none or a blank owner.
func TestManager_OwnerConnsForTrustedPath(t *testing.T) {
	m := New(&fakeReachAuthorizer{})
	aliceOne, _ := newOwnedTestConn(t, "w1", "alice", nil, nil)
	aliceTwo, _ := newOwnedTestConn(t, "w2", "alice", nil, nil)
	bob, _ := newOwnedTestConn(t, "w3", "bob", nil, nil)
	for _, conn := range []*Conn{aliceOne, aliceTwo, bob} {
		_, err := m.Register(conn)
		require.NoError(t, err)
	}

	assert.ElementsMatch(t, []*Conn{aliceOne, aliceTwo}, m.OwnerConnsForTrustedPath("alice"))
	assert.Equal(t, []*Conn{bob}, m.OwnerConnsForTrustedPath("bob"))
	assert.Empty(t, m.OwnerConnsForTrustedPath("carol"))
	assert.Empty(t, m.OwnerConnsForTrustedPath(""))

	require.True(t, m.Unregister("w1", aliceOne))
	assert.Equal(t, []*Conn{aliceTwo}, m.OwnerConnsForTrustedPath("alice"), "an unregistered connection is gone")
}

// A reconnecting worker replaces its own connection, so the owner's list holds
// the replacement and never the fenced predecessor. A worker id that comes
// back under another owner moves to that owner's list.
func TestManager_OwnerConnsForTrustedPathFollowsAReplacement(t *testing.T) {
	m := New(&fakeReachAuthorizer{})
	first, _ := newOwnedTestConn(t, "w1", "alice", nil, nil)
	_, err := m.Register(first)
	require.NoError(t, err)

	reconnected, _ := newOwnedTestConn(t, "w1", "alice", nil, nil)
	replaced, err := m.Register(reconnected)
	require.NoError(t, err)
	require.Equal(t, first, replaced)
	assert.Equal(t, []*Conn{reconnected}, m.OwnerConnsForTrustedPath("alice"))

	moved, _ := newOwnedTestConn(t, "w1", "bob", nil, nil)
	replaced, err = m.Register(moved)
	require.NoError(t, err)
	require.Equal(t, reconnected, replaced)
	assert.Empty(t, m.OwnerConnsForTrustedPath("alice"), "the worker id left alice's list")
	assert.Equal(t, []*Conn{moved}, m.OwnerConnsForTrustedPath("bob"))

	// The predecessor's late cleanup removes nothing: the replacement stays.
	assert.False(t, m.Unregister("w1", reconnected))
	assert.Equal(t, []*Conn{moved}, m.OwnerConnsForTrustedPath("bob"))
}

// Each call returns its own slice, so a caller that changes it cannot change
// the registry or the next caller's answer.
func TestManager_OwnerConnsForTrustedPathReturnsAFreshSlice(t *testing.T) {
	m := New(&fakeReachAuthorizer{})
	alice, _ := newOwnedTestConn(t, "w1", "alice", nil, nil)
	_, err := m.Register(alice)
	require.NoError(t, err)

	first := m.OwnerConnsForTrustedPath("alice")
	require.Len(t, first, 1)
	first[0] = nil

	assert.Equal(t, []*Conn{alice}, m.OwnerConnsForTrustedPath("alice"))
}

// The fan-out reads the registry while connections come and go. Run under
// -race, this fails on an unguarded read. Every answer holds only the
// requested owner's connections.
func TestManager_OwnerConnsForTrustedPathIsSafeDuringRegistration(t *testing.T) {
	m := New(&fakeReachAuthorizer{})
	const workers = 8
	conns := make([]*Conn, workers)
	for i := range conns {
		owner := "alice"
		if i%2 == 1 {
			owner = "bob"
		}
		conns[i], _ = newOwnedTestConn(t, string(rune('a'+i)), owner, nil, nil)
	}

	var wg sync.WaitGroup
	for _, conn := range conns {
		wg.Go(func() {
			for range 50 {
				_, err := m.Register(conn)
				if !assert.NoError(t, err) {
					return
				}
				m.Unregister(conn.WorkerID, conn)
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			for range 200 {
				for _, conn := range m.OwnerConnsForTrustedPath("alice") {
					assert.Equal(t, "alice", conn.Owner())
				}
			}
		})
	}
	wg.Wait()
	assert.Empty(t, m.OwnerConnsForTrustedPath("alice"), "every connection unregistered at the end")
	assert.Empty(t, m.OwnerConnsForTrustedPath("bob"))
}

func TestManager_ConnForUser_NilUserDenies(t *testing.T) {
	allow := &fakeReachAuthorizer{}
	m := New(allow)
	conn, _ := newTestConn(t, "w1", nil, nil)
	_, err := m.Register(conn)
	require.NoError(t, err)

	got, err := m.ConnForUser(context.Background(), nil, "w1")
	require.ErrorIs(t, err, ErrReachDenied, "a nil principal must be refused")
	assert.Nil(t, got)
	assert.Empty(t, allow.asked, "the authorizer must never be handed a nil principal")
}

func TestManager_ConnForUser_DeregisteringWorkerIsUnreachable(t *testing.T) {
	m := New(&fakeReachAuthorizer{})
	conn, _ := newTestConn(t, "w1", nil, nil)
	_, err := m.Register(conn)
	require.NoError(t, err)

	got, err := m.ConnForUser(context.Background(), &auth.UserInfo{}, "w1")
	require.NoError(t, err)
	require.Same(t, conn, got, "control: an ordinary worker is reachable")

	m.MarkDeregistering("w1")

	got, err = m.ConnForUser(context.Background(), &auth.UserInfo{}, "w1")
	require.NoError(t, err, "a worker being torn down is unreachable, not an error")
	assert.Nil(t, got, "a deregistering worker must not be handed to its user")
	assert.Same(t, conn, m.ConnForTrustedPath("w1"),
		"the trusted path stays open: it is how the deregister notification is delivered")

	require.True(t, m.Unregister("w1", conn))
	fresh, _ := newTestConn(t, "w1", nil, nil)
	_, err = m.Register(fresh)
	require.NoError(t, err)
	t.Cleanup(func() { m.Unregister("w1", fresh) })
	got, err = m.ConnForUser(context.Background(), &auth.UserInfo{}, "w1")
	require.NoError(t, err)
	assert.Same(t, fresh, got, "a new membership requires fresh authorization")
}

func TestErrReachDenied_IsPermissionDenied(t *testing.T) {
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(ErrReachDenied),
		"a permanent deny must not reach the client as an unknown fault")
}

func TestManager_ConnForUser_DeniedDoesNotLeakLiveness(t *testing.T) {
	denied := &fakeReachAuthorizer{err: errors.New("not your worker")}
	m := New(denied)
	online, _ := newTestConn(t, "online", nil, nil)
	_, err := m.Register(online)
	require.NoError(t, err)

	for _, workerID := range []string{"online", "never-registered"} {
		got, err := m.ConnForUser(context.Background(), &auth.UserInfo{}, workerID)
		require.Error(t, err, "a denied reach must error")
		assert.Nil(t, got)
	}
	assert.Equal(t, []string{"online", "never-registered"}, denied.asked,
		"the authorizer runs for both, so neither answer depends on connectedness")
}

func TestManager_ConnForUser_AuthorizedReturnsConn(t *testing.T) {
	allow := &fakeReachAuthorizer{}
	m := New(allow)
	conn, _ := newTestConn(t, "w1", nil, nil)
	_, err := m.Register(conn)
	require.NoError(t, err)

	got, err := m.ConnForUser(context.Background(), &auth.UserInfo{}, "w1")
	require.NoError(t, err)
	assert.Equal(t, conn, got)

	offline, err := m.ConnForUser(context.Background(), &auth.UserInfo{}, "not-connected")
	require.NoError(t, err, "authorized-but-offline is not an error")
	assert.Nil(t, offline)
	assert.Equal(t, []string{"w1", "not-connected"}, allow.asked,
		"both lookups are authorized before the map is read")
}

func newTestMediaConn(t *testing.T, workerID string) *Conn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, _ := NewMediaConn(ctx, cancel, MediaConnConfig{
		WorkerID:      workerID,
		Owner:         "owner-1",
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
		OnChannelShed: func(string) {},
	})
	return conn
}

func TestManager_AttachDetachAndTeardownMediaConn(t *testing.T) {
	t.Parallel()

	m := New(DenyAllReach())
	m.SetMaxWorkersPerUser(1)

	ctrl1, _ := newTestConn(t, "w1", nil, nil)
	_, err := m.Register(ctrl1)
	require.NoError(t, err)

	// Stale workerConnID is rejected and fenced.
	staleMedia := newTestMediaConn(t, "w1")
	replaced, err := m.AttachMediaConn("w1", ctrl1.ConnID()+999, staleMedia)
	require.ErrorIs(t, err, ErrMediaControlConnMismatch)
	assert.Nil(t, replaced)
	select {
	case <-staleMedia.Done():
	default:
		t.Fatal("rejected media conn must be fenced")
	}

	// Valid attach succeeds without consuming maxWorkersPerUser (which is 1).
	media1 := newTestMediaConn(t, "w1")
	replaced, err = m.AttachMediaConn("w1", ctrl1.ConnID(), media1)
	require.NoError(t, err)
	assert.Nil(t, replaced)
	assert.Same(t, media1, ctrl1.MediaConn())

	// Replacement media conn fences media1 and swaps in media2.
	media2 := newTestMediaConn(t, "w1")
	replaced, err = m.AttachMediaConn("w1", ctrl1.ConnID(), media2)
	require.NoError(t, err)
	assert.Same(t, media1, replaced)
	assert.Same(t, media2, ctrl1.MediaConn())
	select {
	case <-media1.Done():
	default:
		t.Fatal("replaced media conn must be fenced")
	}

	// Stale DetachMediaConn on media1 must not detach media2.
	assert.False(t, m.DetachMediaConn("w1", ctrl1.ConnID(), media1))
	assert.Same(t, media2, ctrl1.MediaConn())

	// Control replacement automatically fences media2.
	ctrl2, _ := newTestConn(t, "w1", nil, nil)
	replacedCtrl, err := m.Register(ctrl2)
	require.NoError(t, err)
	assert.Same(t, ctrl1, replacedCtrl)
	select {
	case <-media2.Done():
	default:
		t.Fatal("control replacement must fence the attached media conn")
	}
	assert.Nil(t, ctrl1.MediaConn())

	// Attach media3 to ctrl2, then FenceAll must fence media3 and reject further attaches.
	media3 := newTestMediaConn(t, "w1")
	_, err = m.AttachMediaConn("w1", ctrl2.ConnID(), media3)
	require.NoError(t, err)
	m.FenceAll()
	select {
	case <-media3.Done():
	default:
		t.Fatal("FenceAll must fence attached media conn")
	}

	media4 := newTestMediaConn(t, "w1")
	_, err = m.AttachMediaConn("w1", ctrl2.ConnID(), media4)
	require.ErrorIs(t, err, ErrRegistryFenced)
	select {
	case <-media4.Done():
	default:
		t.Fatal("media conn rejected by fenced registry must be fenced")
	}
}
