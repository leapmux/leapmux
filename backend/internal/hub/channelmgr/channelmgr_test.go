package channelmgr

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

var noopSender = func(*leapmuxv1.ChannelMessage) error { return nil }

func bindChannelConn(t testing.TB, m *Manager, channelID, connID string) bool {
	t.Helper()
	// UseAuthorizedChannel with a nil operation binds the conn and reports
	// liveness. Callers must BindUser the target conn first — first-bind
	// refuses when the conn is not registered.
	_, ok, _ := m.UseAuthorizedChannel(channelID, connID, nil, nil)
	if !ok {
		if info, exists := m.GetChannelInfo(channelID); exists {
			t.Fatalf("bindChannelConn(%s, %s) failed; BindUser(%s, %s, ...) must run first (ConnID=%q)",
				channelID, connID, info.UserID, connID, info.ConnID)
		}
	}
	return ok
}

func TestRegisterAndExists(t *testing.T) {
	m := New(0)
	assert.False(t, m.Exists("ch1"))

	require.True(t, m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil))
	assert.True(t, m.Exists("ch1"))
	info, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "w1", info.WorkerID)
	assert.Equal(t, "u1", info.UserID)
}

func TestScheduleUnboundExpiryClosesAnUnboundChannel(t *testing.T) {
	m := New(0)
	require.True(t, m.RegisterForWorkerConn("opening", "worker", 0, "user", AuthInfo{}, nil))
	expired := make(chan ClosedChannel, 1)
	require.True(t, m.ScheduleUnboundExpiry("opening", 0, func(closed ClosedChannel) {
		expired <- closed
	}))

	select {
	case closed := <-expired:
		assert.Equal(t, "opening", closed.ChannelID)
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the unbound channel did not expire")
	}
	assert.False(t, m.Exists("opening"))
}

func TestFirstAuthorizedBindCancelsUnboundExpiry(t *testing.T) {
	m := New(0)
	require.True(t, m.RegisterForWorkerConn("opening", "worker", 0, "user", AuthInfo{}, nil))
	m.BindUser("user", "conn", noopSender, nil)
	require.True(t, m.ScheduleUnboundExpiry("opening", time.Hour, func(ClosedChannel) {
		t.Error("a bound channel must not expire as unbound")
	}))
	_, ok, err := m.UseAuthorizedChannel("opening", "conn", nil, nil)
	require.NoError(t, err)
	require.True(t, ok)

	m.mu.RLock()
	timer := m.channels["opening"].unboundTimer
	m.mu.RUnlock()
	assert.Nil(t, timer)
	m.CloseByID("opening")
}

func TestDuplicateUnboundExpiryDoesNotLeaveAnEarlierTimer(t *testing.T) {
	m := New(0)
	require.True(t, m.RegisterForWorkerConn("opening", "worker", 0, "user", AuthInfo{}, nil))
	expired := make(chan ClosedChannel, 1)
	require.True(t, m.ScheduleUnboundExpiry("opening", time.Hour, func(closed ClosedChannel) {
		expired <- closed
	}))
	m.mu.RLock()
	first := m.channels["opening"].unboundTimer
	m.mu.RUnlock()
	require.True(t, m.ScheduleUnboundExpiry("opening", 0, func(closed ClosedChannel) {
		expired <- closed
	}))

	m.mu.RLock()
	second := m.channels["opening"].unboundTimer
	m.mu.RUnlock()
	assert.Same(t, first, second, "a duplicate schedule must not replace the original deadline")
	m.CloseByID("opening")
	select {
	case closed := <-expired:
		t.Fatalf("closing the channel must stop its unbound timer: %+v", closed)
	default:
	}
}

// TestRegisterWithAuthInfo_RejectsDuplicateID ensures a second register for the
// same channelID is refused and leaves the original entry (and reverse indexes)
// untouched — previously an overwrite orphaned the old worker index.
func TestRegisterWithAuthInfo_RejectsDuplicateID(t *testing.T) {
	m := New(0)
	require.True(t, m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil))

	assert.False(t, m.RegisterForWorkerConn("ch1", "w2", 0, "u2", AuthInfo{}, nil),
		"duplicate channelID must be rejected")

	info, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "w1", info.WorkerID)
	assert.Equal(t, "u1", info.UserID)

	assert.Empty(t, m.UnregisterByWorkerConn("w2", 0), "rejected register must not index the new worker")
	removed := m.UnregisterByWorkerConn("w1", 0)
	require.Equal(t, []string{"ch1"}, removed)
	assert.False(t, m.Exists("ch1"))
}

// TestRegisterWithAuthInfo_AllowsReuseAfterClose: once CloseByID removes the
// map entry, the same channelID may be registered again.
func TestRegisterWithAuthInfo_AllowsReuseAfterClose(t *testing.T) {
	m := New(0)
	require.True(t, m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil))
	m.CloseByID("ch1")
	assert.False(t, m.Exists("ch1"))

	require.True(t, m.RegisterForWorkerConn("ch1", "w2", 0, "u2", AuthInfo{}, nil))
	info, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "w2", info.WorkerID)
	assert.Equal(t, "u2", info.UserID)
}

func TestUnregister(t *testing.T) {
	m := New(0)
	cancelled := false
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, func() { cancelled = true })

	m.CloseByID("ch1")
	assert.False(t, m.Exists("ch1"))
	assert.True(t, cancelled)
}

func TestUnregisterByWorker(t *testing.T) {
	m := New(0)
	var cancelledIDs []string
	var mu sync.Mutex

	for _, id := range []string{"ch1", "ch2", "ch3"} {
		channelID := id
		m.RegisterForWorkerConn(channelID, "w1", 0, "u1", AuthInfo{}, func() {
			mu.Lock()
			cancelledIDs = append(cancelledIDs, channelID)
			mu.Unlock()
		})
	}
	m.RegisterForWorkerConn("ch4", "w2", 0, "u2", AuthInfo{}, nil) // Different worker.

	removed := m.UnregisterByWorkerConn("w1", 0)
	assert.Len(t, removed, 3)
	assert.True(t, m.Exists("ch4"))
	assert.False(t, m.Exists("ch1"))
	assert.False(t, m.Exists("ch2"))
	assert.False(t, m.Exists("ch3"))
	assert.Len(t, cancelledIDs, 3)
}

func TestGetWorkerIDNonexistent(t *testing.T) {
	m := New(0)
	_, ok := m.GetChannelInfo("nonexistent")
	assert.False(t, ok)
}

func TestChannelConnBinding_TargetedRouting(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	// Two connections for the same user.
	var received1, received2 []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received1 = append(received1, msg)
		return nil
	}, nil)
	m.BindUser("u1", "conn2", func(msg *leapmuxv1.ChannelMessage) error {
		received2 = append(received2, msg)
		return nil
	}, nil)

	// Associate ch1 with conn1.
	assert.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	// SendToFrontend should only go to conn1.
	msg := &leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("targeted")}
	assert.True(t, m.SendToFrontend(msg))

	assert.Len(t, received1, 1)
	assert.Len(t, received2, 0) // conn2 should NOT receive it.
	assert.Equal(t, []byte("targeted"), received1[0].GetCiphertext())
}

func TestChannelConnBinding_Nonexistent(t *testing.T) {
	m := New(0)
	assert.False(t, bindChannelConn(t, m, "nonexistent", "conn1"))
}

func TestSendToFrontend_NoConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	// Channel without a bound conn — SendToFrontend should return false
	// because there's no route. In practice this never happens because the
	// worker only responds to frontend-initiated requests, and UseAuthorizedChannel
	// is called when the relay processes the first frontend→worker message.
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		return nil
	}, nil)

	msg := &leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("no-route")}
	assert.False(t, m.SendToFrontend(msg))
}

func TestSendToFrontend_WithConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	var received []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received = append(received, msg)
		return nil
	}, nil)

	bindChannelConn(t, m, "ch1", "conn1")

	msg := &leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("routed")}
	assert.True(t, m.SendToFrontend(msg))
	assert.Len(t, received, 1)

	// Also works when a new channel is registered and associated.
	m.RegisterForWorkerConn("ch2", "w1", 0, "u1", AuthInfo{}, nil)
	bindChannelConn(t, m, "ch2", "conn1")

	msg2 := &leapmuxv1.ChannelMessage{ChannelId: "ch2", Ciphertext: []byte("also-routed")}
	assert.True(t, m.SendToFrontend(msg2))
	assert.Len(t, received, 2)
}

func TestSendToFrontendOrdersCloseAfterInFlightMessage(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var flags []leapmuxv1.ChannelMessageFlags
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		if msg.GetFlags() != leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE {
			close(started)
			<-release
		}
		mu.Lock()
		flags = append(flags, msg.GetFlags())
		mu.Unlock()
		return nil
	}, nil)
	bindChannelConn(t, m, "ch1", "conn1")

	sendDone := make(chan bool, 1)
	go func() {
		sendDone <- m.SendToFrontend(&leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("data")})
	}()
	<-started
	closeDone := make(chan struct{})
	go func() {
		m.CloseByID("ch1")
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("channel close crossed an in-flight worker-to-frontend send")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	assert.True(t, <-sendDone)
	<-closeDone

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, flags, 2)
	assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, flags[0])
	assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE, flags[1])
}

func TestCloseByIDDoesNotBlockUnrelatedManagerOperations(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("blocked", "w1", 0, "u1", AuthInfo{}, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		if msg.GetFlags() == leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE {
			return nil
		}
		once.Do(func() { close(started) })
		<-release
		return nil
	}, nil)
	bindChannelConn(t, m, "blocked", "conn1")
	go m.SendToFrontend(&leapmuxv1.ChannelMessage{ChannelId: "blocked"})
	<-started
	closeDone := make(chan struct{})
	go func() {
		m.CloseByID("blocked")
		close(closeDone)
	}()

	registered := make(chan struct{})
	go func() {
		m.RegisterForWorkerConn("unrelated", "w2", 0, "u2", AuthInfo{}, nil)
		close(registered)
	}()
	select {
	case <-registered:
	case <-time.After(time.Second):
		t.Fatal("unrelated registration blocked behind channel operation lock")
	}
	close(release)
	<-closeDone
}

func TestCloseByIDIfLeavesUnauthorizedChannelOpen(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "owner", AuthInfo{}, nil)

	closed := m.CloseByIDIf("ch1", func(info ChannelInfo) bool {
		return info.UserID == "attacker"
	})

	assert.Empty(t, closed)
	assert.True(t, m.Exists("ch1"))
}

func TestUseAuthorizedChannelOrdersCloseAfterInFlightOperation(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	operationDone := make(chan struct{})
	go func() {
		_, ok, err := m.UseAuthorizedChannel("ch1", "conn1", nil, func(ChannelInfo) error {
			close(started)
			<-release
			return nil
		})
		assert.True(t, ok)
		assert.NoError(t, err)
		close(operationDone)
	}()
	<-started

	closeDone := make(chan struct{})
	go func() {
		m.CloseByID("ch1")
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("channel close crossed an in-flight frontend-to-worker operation")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	<-operationDone
	<-closeDone
	assert.False(t, m.Exists("ch1"))
}

// waitOrDeadlock runs fn in a goroutine and fails the test if it does not
// return within the timeout -- used to prove a panic did not leak a lock that a
// later manager operation blocks on.
func waitOrDeadlock(t *testing.T, msg string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		fn()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal(msg)
	}
}

func TestUseChannelOperationPanicReleasesChannelOpLock(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	// A panic in the operation callback (in production, the worker-open
	// SendAndWait) must not leave the channel's opMu held: teardown re-acquires
	// it, so a leaked opMu would make revocation unable to close the channel.
	func() {
		defer func() { _ = recover() }()
		_, _, _ = m.UseChannelIf("ch1", nil, func(ChannelInfo) error {
			panic("boom in operation")
		})
	}()

	waitOrDeadlock(t, "CloseByID blocked: operation panic leaked the channel op lock", func() {
		m.CloseByID("ch1")
	})
	assert.False(t, m.Exists("ch1"))
}

func TestUseChannelAuthorizePanicReleasesManagerLock(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	// authorize runs under the manager-wide m.mu; a panic there must not freeze
	// every other manager operation for every channel.
	func() {
		defer func() { _ = recover() }()
		_, _, _ = m.UseChannelIf("ch1", func(ChannelInfo) bool {
			panic("boom in authorize")
		}, nil)
	}()

	waitOrDeadlock(t, "Register blocked: authorize panic leaked the manager lock", func() {
		m.RegisterForWorkerConn("ch2", "w2", 0, "u2", AuthInfo{}, nil)
	})
	// The channel's opMu must also be free for teardown.
	waitOrDeadlock(t, "CloseByID blocked: authorize panic leaked the channel op lock", func() {
		m.CloseByID("ch1")
	})
}

func TestCloseByIDIfPredicatePanicReleasesLocks(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	// The teardown predicate runs under both opMu and m.mu; a panic must leak
	// neither, or the manager deadlocks on the next operation.
	func() {
		defer func() { _ = recover() }()
		_ = m.CloseByIDIf("ch1", func(ChannelInfo) bool {
			panic("boom in predicate")
		})
	}()

	waitOrDeadlock(t, "manager op blocked: teardown predicate panic leaked a lock", func() {
		m.RegisterForWorkerConn("ch2", "w2", 0, "u2", AuthInfo{}, nil)
		m.CloseByID("ch1")
	})
}

func TestSendToFrontendIfAuthorizePanicReleasesLocks(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	// The relay authorize predicate runs under opMu + m.mu.RLock; a panic must
	// leak neither, or teardown (which re-acquires opMu) can no longer close the
	// channel.
	func() {
		defer func() { _ = recover() }()
		m.SendToFrontendIf(&leapmuxv1.ChannelMessage{ChannelId: "ch1"}, func(ChannelInfo) bool {
			panic("boom in authorize")
		})
	}()

	waitOrDeadlock(t, "CloseByID blocked: SendToFrontendIf authorize panic leaked a lock", func() {
		m.CloseByID("ch1")
	})
}

func TestMultipleConnections_EachChannelTargeted(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.RegisterForWorkerConn("ch2", "w1", 0, "u1", AuthInfo{}, nil)

	// Two connections for the same user, each owning a different channel.
	var received1, received2 []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received1 = append(received1, msg)
		return nil
	}, nil)
	m.BindUser("u1", "conn2", func(msg *leapmuxv1.ChannelMessage) error {
		received2 = append(received2, msg)
		return nil
	}, nil)

	// ch1 -> conn1, ch2 -> conn2
	bindChannelConn(t, m, "ch1", "conn1")
	bindChannelConn(t, m, "ch2", "conn2")

	// Messages route to correct connection only.
	msg1 := &leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("for-conn1")}
	assert.True(t, m.SendToFrontend(msg1))
	msg2 := &leapmuxv1.ChannelMessage{ChannelId: "ch2", Ciphertext: []byte("for-conn2")}
	assert.True(t, m.SendToFrontend(msg2))

	assert.Len(t, received1, 1)
	assert.Len(t, received2, 1)
	assert.Equal(t, "ch1", received1[0].GetChannelId())
	assert.Equal(t, "ch2", received2[0].GetChannelId())
}

func TestUnbindUser_KeepsOtherConnection(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	var received1, received2 []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received1 = append(received1, msg)
		return nil
	}, nil)
	m.BindUser("u1", "conn2", func(msg *leapmuxv1.ChannelMessage) error {
		received2 = append(received2, msg)
		return nil
	}, nil)

	bindChannelConn(t, m, "ch1", "conn2")

	// Unbind conn1 — conn2 should still work.
	m.UnbindUser("u1", "conn1")

	msg := &leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("after-unbind")}
	assert.True(t, m.SendToFrontend(msg))

	assert.Len(t, received1, 0)
	assert.Len(t, received2, 1)
}

func TestUnbindUser_LastConnection(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		return nil
	}, nil)
	bindChannelConn(t, m, "ch1", "conn1")

	// Verify bound.
	msg := &leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("hi")}
	assert.True(t, m.SendToFrontend(msg))

	// Unbind last connection.
	m.UnbindUser("u1", "conn1")

	// SendToFrontend should fail — no connections left.
	assert.False(t, m.SendToFrontend(msg))

	// Channel should still exist.
	assert.True(t, m.Exists("ch1"))
}

func TestUnbindUser_CallsCancel(t *testing.T) {
	m := New(0)
	cancelled := false
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		return nil
	}, func() { cancelled = true })

	m.UnbindUser("u1", "conn1")
	assert.True(t, cancelled)
}

func TestUnregisterByWorker_DoesNotCloseUserSender(t *testing.T) {
	m := New(0)

	userCancelled := false
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		return nil
	}, func() { userCancelled = true })

	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.RegisterForWorkerConn("ch2", "w1", 0, "u1", AuthInfo{}, nil)

	// UnregisterByWorkerConn removes channels but should NOT cancel user sender.
	removed := m.UnregisterByWorkerConn("w1", 0)
	assert.Len(t, removed, 2)
	assert.False(t, userCancelled)

	// New channels for same user should still work after conn binding.
	m.RegisterForWorkerConn("ch3", "w2", 0, "u1", AuthInfo{}, nil)
	bindChannelConn(t, m, "ch3", "conn1")
	msg := &leapmuxv1.ChannelMessage{ChannelId: "ch3", Ciphertext: []byte("still works")}
	assert.True(t, m.SendToFrontend(msg))
}

func TestUnregister_SendsCloseNotification(t *testing.T) {
	m := New(0)

	var received []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received = append(received, msg)
		return nil
	}, nil)

	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	bindChannelConn(t, m, "ch1", "conn1")

	// Unregister sends conn1 a close notification: the CLOSE flag marks it,
	// and it carries no ciphertext.
	m.CloseByID("ch1")

	if assert.Len(t, received, 1) {
		assert.Equal(t, "ch1", received[0].GetChannelId())
		assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE, received[0].GetFlags())
		assert.Empty(t, received[0].GetCiphertext())
	}
}

func TestUnregister_CloseNotification_NoConnID(t *testing.T) {
	m := New(0)

	// Channel without a bound conn — close notification cannot be sent
	// because we don't know which connection to target. This is acceptable;
	// the channel was never associated, so no frontend is waiting for it.
	var received []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received = append(received, msg)
		return nil
	}, nil)

	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	// No bound conn -- close notification goes nowhere.
	m.CloseByID("ch1")

	assert.Len(t, received, 0)
}

func TestUnbindUserAndCleanup_RemovesBoundAndPreservesUnboundChannels(t *testing.T) {
	m := New(0)

	m.BindUser("u1", "conn1", noopSender, nil)

	var boundCancelled, unboundCancelled bool
	m.RegisterForWorkerConn("ch_bound", "w1", 0, "u1", AuthInfo{}, func() { boundCancelled = true })
	bindChannelConn(t, m, "ch_bound", "conn1")
	m.RegisterForWorkerConn("ch_unbound", "w1", 0, "u1", AuthInfo{}, func() { unboundCancelled = true })
	m.RegisterForWorkerConn("ch_other_user", "w1", 0, "u2", AuthInfo{}, nil)

	removed := m.UnbindUserAndCleanup("u1", "conn1")

	require.Len(t, removed, 1)
	assert.Equal(t, "ch_bound", removed[0].ChannelID)
	assert.Equal(t, "w1", removed[0].WorkerID)
	assert.True(t, boundCancelled)
	assert.False(t, unboundCancelled, "unbound channel must survive relay unbind")
	assert.False(t, m.Exists("ch_bound"))
	assert.True(t, m.Exists("ch_unbound"))
	assert.True(t, m.Exists("ch_other_user"))

	// An empty connID must also never match unbound channels (ConnID == "").
	assert.Empty(t, m.UnbindUserAndCleanup("u1", ""))
	assert.True(t, m.Exists("ch_unbound"))

	// ScheduleUnboundExpiry still owns reaping the surviving unbound channel.
	expired := make(chan ClosedChannel, 1)
	require.True(t, m.ScheduleUnboundExpiry("ch_unbound", 0, func(cc ClosedChannel) {
		expired <- cc
	}))
	select {
	case cc := <-expired:
		assert.Equal(t, "ch_unbound", cc.ChannelID)
		assert.Equal(t, "w1", cc.WorkerID)
	case <-time.After(5 * time.Second):
		t.Fatal("ScheduleUnboundExpiry did not reap surviving unbound channel")
	}
	assert.True(t, unboundCancelled)
	assert.False(t, m.Exists("ch_unbound"))
}

// TestUnbindUserAndCleanup_PreservesUnboundChannelsWhenAnotherConnExists
// verifies that disconnecting an older relay removes only channels bound to
// that relay and leaves unbound channels intact while another relay is active.
func TestUnbindUserAndCleanup_PreservesUnboundChannelsWhenAnotherConnExists(t *testing.T) {
	m := New(0)

	m.BindUser("u1", "old", noopSender, nil)
	m.BindUser("u1", "new", noopSender, nil)

	m.RegisterForWorkerConn("ch_old_bound", "w1", 0, "u1", AuthInfo{}, nil)
	bindChannelConn(t, m, "ch_old_bound", "old")
	m.RegisterForWorkerConn("ch_new_unbound", "w1", 0, "u1", AuthInfo{}, nil)

	removed := m.UnbindUserAndCleanup("u1", "old")

	assert.Len(t, removed, 1)
	assert.Equal(t, "ch_old_bound", removed[0].ChannelID)
	assert.False(t, m.Exists("ch_old_bound"))
	assert.True(t, m.Exists("ch_new_unbound"), "unbound channel must survive while another conn exists")
}

func TestUnbindUserAndCleanup_UnknownConn(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	removed := m.UnbindUserAndCleanup("u1", "never-bound")

	// Unbound channels are not tied to an unrelated relay disconnect.
	assert.Empty(t, removed)
	assert.True(t, m.Exists("ch1"))
}

func TestUnbindUserAndCleanup_CallsConnCancel(t *testing.T) {
	m := New(0)

	cancelled := false
	m.BindUser("u1", "conn1", noopSender, func() { cancelled = true })

	m.UnbindUserAndCleanup("u1", "conn1")
	assert.True(t, cancelled)
}

// TestUnbindUserAndCleanup_RaceWithConcurrentBind verifies that an old relay's
// UnbindUserAndCleanup racing with a new relay's BindUser and Register leaves
// the new unbound channel intact under every interleaving.
func TestUnbindUserAndCleanup_RaceWithConcurrentBind(t *testing.T) {
	const iterations = 5000

	for i := range iterations {
		m := New(0)
		m.BindUser("u1", "old", noopSender, nil)

		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			m.UnbindUserAndCleanup("u1", "old")
		}()

		newChannelID := "ch_new"
		go func() {
			defer wg.Done()
			m.BindUser("u1", "new", noopSender, nil)
			m.RegisterForWorkerConn(newChannelID, "w1", 0, "u1", AuthInfo{}, nil)
		}()

		wg.Wait()

		// "new" always finishes binding+registering, so the new channel
		// must always exist after both goroutines complete.
		assert.True(t, m.Exists(newChannelID),
			"iteration %d: ch_new must survive concurrent cleanup", i)
	}
}

func TestUnbindUserAndCleanup_RechecksConcurrentBindAfterChannelOperation(t *testing.T) {
	m := New(0)
	operationStarted := make(chan struct{})
	releaseOperation := make(chan struct{})
	m.BindUser("u1", "old", noopSender, nil)
	m.BindUser("u1", "new", noopSender, nil)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	operationDone := make(chan struct{})
	go func() {
		defer close(operationDone)
		// Hold opMu on the Lock bind path (first write of ConnID) so cleanup
		// can drop "old" while a concurrent BindUser("new") races the recheck.
		_, found, err := m.UseAuthorizedChannel("ch1", "new", nil, func(ChannelInfo) error {
			close(operationStarted)
			<-releaseOperation
			return nil
		})
		assert.True(t, found)
		assert.NoError(t, err)
	}()
	<-operationStarted

	cleanupDone := make(chan []ClosedChannel, 1)
	go func() { cleanupDone <- m.UnbindUserAndCleanup("u1", "old") }()
	require.Eventually(t, func() bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, hasOld := m.userSenders["u1"]["old"]
		return !hasOld
	}, time.Second, time.Millisecond)

	close(releaseOperation)
	<-operationDone
	require.Empty(t, <-cleanupDone)
	assert.True(t, m.Exists("ch1"), "a concurrent relay bind must preserve the unbound channel")
	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "new", got.ConnID)
}

func TestUnbindUser_ReturnsNoConns(t *testing.T) {
	m := New(0)
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		return nil
	}, nil)
	m.BindUser("u1", "conn2", func(msg *leapmuxv1.ChannelMessage) error {
		return nil
	}, nil)

	// First unbind — still has conn2.
	noConns := m.UnbindUser("u1", "conn1")
	assert.False(t, noConns)

	// Second unbind — no connections left.
	noConns = m.UnbindUser("u1", "conn2")
	assert.True(t, noConns)

	// Unbind nonexistent user.
	noConns = m.UnbindUser("u1", "conn3")
	assert.True(t, noConns)
}

func TestUnregisterByWorker_SendsCloseNotifications(t *testing.T) {
	m := New(0)

	var received []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		received = append(received, msg)
		return nil
	}, nil)

	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.RegisterForWorkerConn("ch2", "w1", 0, "u1", AuthInfo{}, nil)
	m.RegisterForWorkerConn("ch3", "w2", 0, "u1", AuthInfo{}, nil) // Different worker, should not be removed.

	bindChannelConn(t, m, "ch1", "conn1")
	bindChannelConn(t, m, "ch2", "conn1")

	removed := m.UnregisterByWorkerConn("w1", 0)
	assert.Len(t, removed, 2)

	// Should have received close notifications for ch1 and ch2 (empty ciphertext).
	assert.Len(t, received, 2)
	closedIDs := map[string]bool{}
	for _, msg := range received {
		closedIDs[msg.GetChannelId()] = true
		assert.Empty(t, msg.GetCiphertext())
	}
	assert.True(t, closedIDs["ch1"])
	assert.True(t, closedIDs["ch2"])
}

// --- Credential- and ACL-scoped close tests ---

// TestCloseByBearer_DropsOnlyMatchingChannels verifies the bearer-keyed
// teardown that fires alongside delegation-token revocation: only the
// channels authenticated by the revoked token go away. Cookie
// channels and channels held by other bearers are unaffected.
func TestCloseByBearer_DropsOnlyMatchingChannels(t *testing.T) {
	m := New(0)
	var bearerCancelled, otherCancelled, cookieCancelled bool

	m.RegisterForWorkerConn("ch-bearer", "w1", 0, "u1", AuthInfo{Credential: auth.APICredential("tok-revoke-me")}, func() { bearerCancelled = true })
	m.RegisterForWorkerConn("ch-other", "w1", 0, "u1", AuthInfo{Credential: auth.APICredential("tok-keep")}, func() { otherCancelled = true })
	m.RegisterForWorkerConn("ch-cookie", "w1", 0, "u1", AuthInfo{}, func() { cookieCancelled = true }) // no bearer

	closed := m.CloseByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok-revoke-me"))
	closedIDs := make([]string, 0, len(closed))
	for _, cc := range closed {
		closedIDs = append(closedIDs, cc.ChannelID)
	}
	assert.ElementsMatch(t, []string{"ch-bearer"}, closedIDs)
	assert.True(t, bearerCancelled, "bearer's channel cancel must fire")
	assert.False(t, otherCancelled, "other bearer's channel must survive")
	assert.False(t, cookieCancelled, "cookie channel must survive")
	assert.False(t, m.Exists("ch-bearer"))
	assert.True(t, m.Exists("ch-other"))
	assert.True(t, m.Exists("ch-cookie"))
}

func TestCloseByBearer_IsScopedByBearerKind(t *testing.T) {
	m := New(0)
	var apiCancelled, delegationCancelled bool

	m.RegisterForWorkerConn("ch-api", "w1", 0, "u1", AuthInfo{
		Credential: auth.APICredential("same-id"),
	}, func() { apiCancelled = true })
	m.RegisterForWorkerConn("ch-delegation", "w1", 0, "u1", AuthInfo{
		Credential: auth.DelegationCredential("same-id", "worker-mint"),
	}, func() { delegationCancelled = true })

	closed := m.CloseByBearer(auth.NewBearerRef(auth.BearerKindDelegation, "same-id"))
	closedIDs := make([]string, 0, len(closed))
	for _, cc := range closed {
		closedIDs = append(closedIDs, cc.ChannelID)
	}

	assert.ElementsMatch(t, []string{"ch-delegation"}, closedIDs)
	assert.False(t, apiCancelled, "api-token channel must survive delegation-token revocation with same row id")
	assert.True(t, delegationCancelled)
	assert.True(t, m.Exists("ch-api"))
	assert.False(t, m.Exists("ch-delegation"))
}

// TestCloseByBearer_EmptyTokenIDIsNoop locks down the safety check:
// a buggy revoke path that passes "" must NOT match every cookie
// channel (whose credential identity has no bearer row).
func TestCloseByBearer_EmptyTokenIDIsNoop(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch-cookie", "w1", 0, "u1", AuthInfo{}, nil)
	closed := m.CloseByBearer(auth.NewBearerRef(auth.BearerKindAPI, ""))
	assert.Empty(t, closed)
	assert.True(t, m.Exists("ch-cookie"))
}

func TestWithClockRejectsNil(t *testing.T) {
	t.Parallel()
	assert.Panics(t, func() { WithClock(nil) })
	m := New(0, nil)
	require.IsType(t, quartz.NewReal(), m.clock, "New must install the real clock by default")
}

func TestScheduleExpiryPastDeadlineFiresImmediately(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	require.True(t, m.RegisterForWorkerConn("past", "worker", 0, "user", AuthInfo{}, nil))

	expired := make(chan string, 1)
	require.True(t, m.ScheduleExpiry("past", auth.DeadlineAt(clock.Now().Add(-time.Second)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))

	select {
	case got := <-expired:
		assert.Equal(t, "past", got)
	case <-ctx.Done():
		t.Fatal("channel with an already-past deadline did not expire immediately")
	}
	assert.False(t, m.Exists("past"))
}

func TestScheduleExpiryRearmsTimerAfterHeapEmpties(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	require.True(t, m.RegisterForWorkerConn("first", "worker", 0, "user", AuthInfo{}, nil))
	require.True(t, m.RegisterForWorkerConn("second", "worker", 0, "user", AuthInfo{}, nil))

	expired := make(chan string, 2)
	require.True(t, m.ScheduleExpiry("first", auth.DeadlineAt(clock.Now().Add(time.Minute)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))
	timer := m.expiryTimer
	require.NotNil(t, timer)

	// Closing the only scheduled channel empties the heap and stops the timer.
	m.CloseByID("first")
	clock.Advance(2 * time.Minute).MustWait(ctx)
	assert.Empty(t, expired)

	// Scheduling a later channel reuses and re-arms the stopped timer.
	require.True(t, m.ScheduleExpiry("second", auth.DeadlineAt(clock.Now().Add(30*time.Second)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))
	require.Same(t, timer, m.expiryTimer, "re-arming after an empty heap must reuse the same timer")

	clock.Advance(29 * time.Second).MustWait(ctx)
	assert.Empty(t, expired)
	assert.True(t, m.Exists("second"))

	clock.Advance(time.Second).MustWait(ctx)
	select {
	case got := <-expired:
		assert.Equal(t, "second", got)
	case <-ctx.Done():
		t.Fatal("second channel did not expire after re-arming the timer")
	}
	assert.False(t, m.Exists("second"))
}

func TestScheduleUnboundExpiryHonorsDelayOnClock(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	require.True(t, m.RegisterForWorkerConn("opening", "worker", 0, "user", AuthInfo{}, nil))

	expired := make(chan ClosedChannel, 1)
	require.True(t, m.ScheduleUnboundExpiry("opening", 30*time.Second, func(closed ClosedChannel) {
		expired <- closed
	}))

	clock.Advance(29 * time.Second).MustWait(ctx)
	assert.True(t, m.Exists("opening"))
	assert.Empty(t, expired)

	clock.Advance(time.Second).MustWait(ctx)
	select {
	case closed := <-expired:
		assert.Equal(t, "opening", closed.ChannelID)
	case <-ctx.Done():
		t.Fatal("the unbound channel did not expire at its deadline")
	}
	assert.False(t, m.Exists("opening"))
}

func TestScheduleExpiryReusesTimerAndHonorsRescheduleAndRemoval(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	m.RegisterForWorkerConn("first", "worker", 0, "user", AuthInfo{}, nil)
	m.RegisterForWorkerConn("rescheduled", "worker", 0, "user", AuthInfo{}, nil)
	m.RegisterForWorkerConn("removed", "worker", 0, "user", AuthInfo{}, nil)

	expired := make(chan string, 3)
	now := clock.Now()
	require.True(t, m.ScheduleExpiry("rescheduled", auth.DeadlineAt(now.Add(25*time.Millisecond)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))
	timer := m.expiryTimer
	require.NotNil(t, timer)
	require.True(t, m.ScheduleExpiry("first", auth.DeadlineAt(now.Add(45*time.Millisecond)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))
	require.Same(t, timer, m.expiryTimer, "all channel expirations must share one timer")
	require.True(t, m.ScheduleExpiry("rescheduled", auth.DeadlineAt(now.Add(70*time.Millisecond)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))
	require.True(t, m.ScheduleExpiry("removed", auth.DeadlineAt(now.Add(30*time.Millisecond)), func(ch ClosedChannel) {
		expired <- ch.ChannelID
	}))
	m.CloseByID("removed")

	// Advancing past the old rescheduled (25ms) and removed (30ms) deadlines
	// up to 44ms must fire nothing; quartz fails the advance if any timer
	// remained armed before 45ms.
	clock.Advance(44 * time.Millisecond).MustWait(ctx)
	assert.Empty(t, expired)
	assert.True(t, m.Exists("first"))
	assert.True(t, m.Exists("rescheduled"))

	clock.Advance(time.Millisecond).MustWait(ctx)
	select {
	case got := <-expired:
		assert.Equal(t, "first", got)
	case <-ctx.Done():
		t.Fatal("first channel did not expire")
	}
	assert.False(t, m.Exists("first"))
	assert.True(t, m.Exists("rescheduled"))
	require.Same(t, timer, m.expiryTimer, "re-arming after a sweep must reuse the same timer")

	clock.Advance(24 * time.Millisecond).MustWait(ctx)
	assert.Empty(t, expired)
	assert.True(t, m.Exists("rescheduled"))

	clock.Advance(time.Millisecond).MustWait(ctx)
	select {
	case got := <-expired:
		assert.Equal(t, "rescheduled", got)
	case <-ctx.Done():
		t.Fatal("rescheduled channel did not expire")
	}
	assert.False(t, m.Exists("rescheduled"))

	// No stray timer remains armed (including the removed channel).
	clock.Advance(time.Hour).MustWait(ctx)
	assert.Empty(t, expired)
}

// A panic in a channel's onExpire callback (or the frontend close-notification
// inside drainRemoved) must be RECOVERED on the detached expiry-teardown
// goroutine: it runs with no caller to propagate to, so an unrecovered panic
// would crash the whole Hub process instead of dropping one expiry notification.
// Without the recover this test crashes the test binary; with it, the manager
// stays usable.
func TestExpirySweepRecoversFromCallbackPanic(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	m.RegisterForWorkerConn("boom", "worker", 0, "user", AuthInfo{}, nil)

	fired := make(chan struct{})
	now := clock.Now()
	require.True(t, m.ScheduleExpiry("boom", auth.DeadlineAt(now.Add(10*time.Millisecond)), func(ClosedChannel) {
		defer close(fired)
		panic("onExpire blew up")
	}))

	clock.Advance(10 * time.Millisecond).MustWait(ctx)
	select {
	case <-fired:
	case <-ctx.Done():
		t.Fatal("expiry callback never fired")
	}

	// The panicking channel is still torn down and the manager keeps working --
	// the sweep goroutine recovered rather than crashing the process.
	assert.False(t, m.Exists("boom"), "expired channel must be removed despite the panic")
	m.RegisterForWorkerConn("after", "worker", 0, "user", AuthInfo{}, nil)
	assert.True(t, m.Exists("after"), "manager must remain usable after recovering the panic")
}

// A revocation sweep must not be head-of-line-blocked by a single channel whose
// routed operation is wedged on an unresponsive worker: the shared teardown core
// tears each channel down under its OWN opMu concurrently (bounded), so a revoked
// credential's remaining channels stop relaying promptly instead of waiting behind
// the stuck one -- a security window, not just a latency one.
func TestCloseDoesNotHeadOfLineBlockOnWedgedChannel(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch-wedged", "w", 0, "u1", AuthInfo{}, nil)
	for _, id := range []string{"ch-a", "ch-b", "ch-c"} {
		m.RegisterForWorkerConn(id, "w", 0, "u1", AuthInfo{}, nil)
	}

	// Wedge ch-wedged: hold its opMu across a routed op that blocks.
	opHolding := make(chan struct{})
	opRelease := make(chan struct{})
	go func() {
		_, _, _ = m.UseChannelIf("ch-wedged", nil, func(ChannelInfo) error {
			close(opHolding)
			<-opRelease
			return nil
		})
	}()
	<-opHolding // ch-wedged's opMu is now held by the in-flight op

	// Fail-safe user revocation (non-positive generation) closes all of u1's
	// channels; the wedged one blocks on its opMu, the others must not wait for it.
	closeDone := make(chan struct{})
	go func() {
		m.CloseByUserRevocation("u1", -1)
		close(closeDone)
	}()

	require.Eventually(t, func() bool {
		return !m.Exists("ch-a") && !m.Exists("ch-b") && !m.Exists("ch-c")
	}, 2*time.Second, 5*time.Millisecond,
		"non-wedged channels must tear down without waiting on the wedged channel")

	// The sweep itself is still blocked on the wedged channel.
	select {
	case <-closeDone:
		t.Fatal("CloseByUserRevocation returned before the wedged channel's op released")
	case <-time.After(50 * time.Millisecond):
	}

	// Release the wedged op; the sweep completes and the last channel is gone.
	close(opRelease)
	<-closeDone
	assert.False(t, m.Exists("ch-wedged"))
}

// A bearer rotation (or session slide) that lands while a channel is still being
// opened -- registered and indexed, but not yet scheduled (onExpire == nil) --
// must not be lost. The recorded extension is carried into ScheduleExpiry so the
// channel is armed at the extended deadline, not the stale connect-time one.
func TestScheduleExpiryHonorsRescheduleDuringOpenWindow(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	now := clock.Now()
	connectExpiry := now.Add(20 * time.Millisecond)
	extended := now.Add(10 * time.Second)
	m.RegisterForWorkerConn("opening", "worker", 0, "user", AuthInfo{
		Credential:          auth.APICredential("tok-1"),
		CredentialExpiresAt: auth.DeadlineAt(connectExpiry),
	}, nil)

	// Rotation extends the bearer mid-handshake: the channel is indexed under the
	// bearer but not yet scheduled (onExpire nil, not in the heap).
	m.RescheduleExpiryByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok-1"), auth.DeadlineAt(extended))

	fired := make(chan string, 1)
	require.True(t, m.ScheduleExpiry("opening", auth.DeadlineAt(connectExpiry), func(ch ClosedChannel) {
		fired <- ch.ChannelID
	}))

	// It must NOT tear down at the stale pre-rotation deadline (20ms).
	clock.Advance(5 * time.Second).MustWait(ctx)
	assert.Empty(t, fired)
	assert.True(t, m.Exists("opening"), "channel must survive to its extended deadline")
	info, ok := m.GetChannelInfo("opening")
	require.True(t, ok)
	assert.Equal(t, auth.DeadlineAt(extended), info.AuthInfo.CredentialExpiresAt, "channel must carry the extended expiry")

	// It MUST tear down once the extended deadline arrives.
	clock.Advance(5 * time.Second).MustWait(ctx)
	select {
	case id := <-fired:
		assert.Equal(t, "opening", id)
	case <-ctx.Done():
		t.Fatal("channel did not expire at its extended deadline")
	}
	assert.False(t, m.Exists("opening"))
}

// ScheduleExpiry must report failure for a never-expires (zero) credential when
// the channel was torn down during the open handshake, instead of the previous
// unconditional true that committed a phantom-open for a channel already gone
// from the manager (and already closed at the worker).
func TestScheduleExpiryZeroExpiryRejectsRemovedChannel(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("gone", "worker", 0, "user", AuthInfo{
		Credential: auth.APICredential("tok-1"), // zero CredentialExpiresAt -> never expires
	}, nil)
	// A concurrent revocation removes the channel during the open handshake.
	m.CloseByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok-1"))

	ok := m.ScheduleExpiry("gone", auth.NeverExpires(), func(ClosedChannel) {})
	assert.False(t, ok, "scheduling a never-expires channel that was torn down must fail")
}

// A live never-expires channel still schedules successfully -- the liveness gate
// added for the removed case must not reject the healthy one.
func TestScheduleExpiryZeroExpiryAcceptsLiveChannel(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("live", "worker", 0, "user", AuthInfo{
		Credential: auth.APICredential("tok-1"),
	}, nil)

	ok := m.ScheduleExpiry("live", auth.NeverExpires(), func(ClosedChannel) {})
	assert.True(t, ok)
	assert.True(t, m.Exists("live"))
}

// TestScheduleExpiryRejectsNilOnExpire pins the entry-point guard. A scheduled
// channel is identified downstream by ch.onExpire != nil (rescheduleExpiryLocked
// routes a mid-open reschedule to pendingExpiry vs re-timing the heap on exactly
// that signal), so ScheduleExpiry rejects a nil callback rather than arming a
// channel that a later reschedule would misread as "still opening" and silently
// drop. Without the guard a live channel would schedule with onExpire == nil and
// this would return true.
func TestScheduleExpiryRejectsNilOnExpire(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("live", "worker", 0, "user", AuthInfo{
		Credential: auth.APICredential("tok-1"),
	}, nil)

	ok := m.ScheduleExpiry("live", auth.DeadlineAt(time.Now().Add(time.Hour)), nil)
	assert.False(t, ok,
		"a nil onExpire must be rejected so 'scheduled implies onExpire != nil' holds mechanically")
	assert.True(t, m.Exists("live"), "rejecting the schedule must not tear the channel down")
}

// A reschedule that CLEARS the deadline (zero) while the channel is still being
// opened (onExpire nil, not yet in the heap) must be honored verbatim, exactly
// like the already-scheduled zero-clear path -- the channel must never expire,
// not be armed at the stale connect-time deadline. Before the reschedule-flag
// change, the mid-open carry folded a zero recorded value back to the connect
// base and tore the channel down at ~20ms.
func TestScheduleExpiryHonorsZeroClearDuringOpenWindow(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	connectExpiry := clock.Now().Add(20 * time.Millisecond)
	m.RegisterForWorkerConn("opening", "worker", 0, "user", AuthInfo{
		Credential:          auth.APICredential("tok-1"),
		CredentialExpiresAt: auth.DeadlineAt(connectExpiry),
	}, nil)

	// A reschedule clears the bearer's deadline mid-handshake, before
	// ScheduleExpiry arms the timer (indexed by bearer, not yet scheduled).
	m.RescheduleExpiryByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok-1"), auth.NeverExpires())

	fired := make(chan string, 1)
	require.True(t, m.ScheduleExpiry("opening", auth.DeadlineAt(connectExpiry), func(ch ClosedChannel) {
		fired <- ch.ChannelID
	}))

	clock.Advance(time.Hour).MustWait(ctx)
	assert.Empty(t, fired)
	assert.True(t, m.Exists("opening"), "a cleared channel must never expire")
	info, ok := m.GetChannelInfo("opening")
	require.True(t, ok)
	assert.True(t, info.AuthInfo.CredentialExpiresAt.IsNever(), "cleared expiry must survive scheduling")
}

// An out-of-order reschedule to an EARLIER instant must not regress a
// still-later scheduled deadline: two concurrent same-credential extensions can
// arrive reversed, and without the monotonic guard the earlier one would win the
// heap and tear a still-valid channel down early. Mirrors the cache-side
// RecordBearerExpiry CAS.
func TestRescheduleExpiryDoesNotRegressScheduledDeadline(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	now := clock.Now()
	late := now.Add(10 * time.Second)
	early := now.Add(20 * time.Millisecond)
	m.RegisterForWorkerConn("ch", "worker", 0, "user", AuthInfo{
		Credential:          auth.APICredential("tok-1"),
		CredentialExpiresAt: auth.DeadlineAt(late),
	}, nil)
	fired := make(chan string, 1)
	require.True(t, m.ScheduleExpiry("ch", auth.DeadlineAt(late), func(c ClosedChannel) {
		fired <- c.ChannelID
	}))

	// A stale reschedule delivered out of order carries the earlier deadline.
	m.RescheduleExpiryByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok-1"), auth.DeadlineAt(early))

	clock.Advance(5 * time.Second).MustWait(ctx)
	assert.Empty(t, fired)
	assert.True(t, m.Exists("ch"))
	info, ok := m.GetChannelInfo("ch")
	require.True(t, ok)
	assert.Equal(t, auth.DeadlineAt(late), info.AuthInfo.CredentialExpiresAt,
		"the later finite deadline must survive an out-of-order earlier reschedule")

	clock.Advance(5 * time.Second).MustWait(ctx)
	select {
	case id := <-fired:
		assert.Equal(t, "ch", id)
	case <-ctx.Done():
		t.Fatal("channel did not expire at its surviving later deadline")
	}
	assert.False(t, m.Exists("ch"))
}

// A genuine LATER reschedule of an already-scheduled channel still extends it (the
// monotonic guard must not block a real extension). A clear still disarms it.
func TestRescheduleExpiryExtendsAndClearsScheduledDeadline(t *testing.T) {
	m := New(0)
	now := time.Now()
	ref := auth.NewBearerRef(auth.BearerKindAPI, "tok-1")
	m.RegisterForWorkerConn("ch", "worker", 0, "user", AuthInfo{
		Credential:          auth.APICredential("tok-1"),
		CredentialExpiresAt: auth.DeadlineAt(now.Add(time.Minute)),
	}, nil)
	require.True(t, m.ScheduleExpiry("ch", auth.DeadlineAt(now.Add(time.Minute)), func(ClosedChannel) {}))

	extended := now.Add(time.Hour)
	m.RescheduleExpiryByBearer(ref, auth.DeadlineAt(extended))
	info, ok := m.GetChannelInfo("ch")
	require.True(t, ok)
	assert.Equal(t, auth.DeadlineAt(extended), info.AuthInfo.CredentialExpiresAt, "a later reschedule extends")

	m.RescheduleExpiryByBearer(ref, auth.NeverExpires())
	info, ok = m.GetChannelInfo("ch")
	require.True(t, ok)
	assert.True(t, info.AuthInfo.CredentialExpiresAt.IsNever(), "a clear disarms the deadline")
}

// expireDueChannels must not spin when a zero (never-expires) entry ends up in
// the expiry heap. That state is prevented by construction today (ScheduleExpiry
// never pushes a zero; a clear heap.Removes it), but the outer loop guard reads a
// zero as year-1/already-past, so without the defensive drop the loop would
// re-select the same heap-top forever and hang the manager goroutine. Inject the
// invariant-violating state directly and assert the sweep terminates, drops the
// stray entry, and leaves the channel alive (never expires).
func TestExpireDueChannelsDropsStrayZeroHeapEntryWithoutSpinning(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch", "worker", 0, "user", AuthInfo{
		Credential:          auth.APICredential("tok-1"),
		CredentialExpiresAt: auth.DeadlineAt(time.Now().Add(time.Hour)),
	}, nil)
	require.True(t, m.ScheduleExpiry("ch", auth.DeadlineAt(time.Now().Add(time.Hour)), func(ClosedChannel) {}))

	// Corrupt the invariant: a zero (never-expires) expiresAt left in the heap.
	m.mu.Lock()
	ch := m.channels["ch"]
	require.NotNil(t, ch)
	ch.expiresAt = auth.NeverExpires()
	require.Len(t, m.expiries, 1)
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.expireDueChannels()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expireDueChannels spun on a stray zero heap entry instead of dropping it")
	}

	assert.True(t, m.Exists("ch"), "a never-expires channel must survive the sweep")
	m.mu.Lock()
	empty := len(m.expiries) == 0
	m.mu.Unlock()
	assert.True(t, empty, "the stray zero heap entry must be dropped")
}

// A due channel whose routed operation is wedged (its opMu is held) must not
// head-of-line-block the expiry of the other due channels: the sweep tears each
// down under its own opMu concurrently. The old sequential sweep processed the
// earliest-deadline channel first, so a wedge there blocked every later expiry.
func TestExpireDueChannelsConcurrent_WedgedChannelDoesNotBlockOthers(t *testing.T) {
	m := New(0)
	// Two live channels. A has the earlier deadline so it is the heap top and is
	// processed first -- the position that, when wedged, blocks a sequential sweep.
	m.RegisterForWorkerConn("A", "w", 0, "u", AuthInfo{Credential: auth.APICredential("ta"), CredentialExpiresAt: auth.DeadlineAt(time.Now().Add(time.Hour))}, nil)
	m.RegisterForWorkerConn("B", "w", 0, "u", AuthInfo{Credential: auth.APICredential("tb"), CredentialExpiresAt: auth.DeadlineAt(time.Now().Add(2 * time.Hour))}, nil)
	require.True(t, m.ScheduleExpiry("A", auth.DeadlineAt(time.Now().Add(time.Hour)), func(ClosedChannel) {}))
	bTorn := make(chan string, 1)
	require.True(t, m.ScheduleExpiry("B", auth.DeadlineAt(time.Now().Add(2*time.Hour)), func(c ClosedChannel) { bTorn <- c.ChannelID }))

	// Make both due (past deadline) without re-heapifying: A stays the heap top.
	past := time.Now().Add(-time.Hour)
	m.mu.Lock()
	chA := m.channels["A"]
	m.channels["A"].expiresAt = auth.DeadlineAt(past.Add(-time.Hour))
	m.channels["B"].expiresAt = auth.DeadlineAt(past)
	m.mu.Unlock()

	// Wedge A: hold its opMu so A's teardown goroutine blocks in acquireChannelOp.
	chA.opMu.Lock()

	sweepDone := make(chan struct{})
	go func() { m.expireDueChannels(); close(sweepDone) }()

	// B must be torn down even though A is wedged.
	select {
	case id := <-bTorn:
		assert.Equal(t, "B", id)
	case <-time.After(2 * time.Second):
		t.Fatal("B's expiry was head-of-line-blocked by the wedged channel A")
	}
	assert.False(t, m.Exists("B"), "B must be torn down while A is wedged")
	assert.True(t, m.Exists("A"), "A stays live while its teardown blocks on opMu")

	// Release A; the sweep completes and tears A down.
	chA.opMu.Unlock()
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("sweep did not complete after the wedged channel was released")
	}
	assert.False(t, m.Exists("A"), "A is torn down once its opMu is released")
}

func TestCloseByUserRevocation_DropsOnlyOlderUserGeneration(t *testing.T) {
	m := New(0)
	var oldSessionCancelled, oldCacheCancelled, currentCancelled, otherCancelled bool

	m.RegisterForWorkerConn("ch-old-session", "w1", 0, "u1", AuthInfo{
		UserAuthGeneration: 0,
	}, func() { oldSessionCancelled = true })
	m.RegisterForWorkerConn("ch-old-cache", "w1", 0, "u1", AuthInfo{
		UserAuthGeneration: 0,
	}, func() { oldCacheCancelled = true })
	m.RegisterForWorkerConn("ch-current", "w1", 0, "u1", AuthInfo{
		UserAuthGeneration: 1,
	}, func() { currentCancelled = true })
	m.RegisterForWorkerConn("ch-other", "w1", 0, "u2", AuthInfo{
		UserAuthGeneration: 0,
	}, func() { otherCancelled = true })

	closed := m.CloseByUserRevocation("u1", 1)
	ids := make([]string, 0, len(closed))
	for _, cc := range closed {
		ids = append(ids, cc.ChannelID)
	}

	assert.ElementsMatch(t, []string{"ch-old-session", "ch-old-cache"}, ids)
	assert.True(t, oldSessionCancelled)
	assert.True(t, oldCacheCancelled, "channels opened from pre-revocation cached auth must close")
	assert.False(t, currentCancelled, "current-generation auth must survive revocation replay")
	assert.False(t, otherCancelled)
	assert.False(t, m.Exists("ch-old-session"))
	assert.False(t, m.Exists("ch-old-cache"))
	assert.True(t, m.Exists("ch-current"))
	assert.True(t, m.Exists("ch-other"))
}

func TestRestampSessionGenerationSparesSurvivingSession(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch-current", "w1", 0, "u1", AuthInfo{
		Credential: auth.SessionCredential("s-current"), UserAuthGeneration: 0,
	}, nil)
	m.RegisterForWorkerConn("ch-old", "w1", 0, "u1", AuthInfo{
		Credential: auth.SessionCredential("s-old"), UserAuthGeneration: 0,
	}, nil)

	// Only the acting session is re-stamped onto the post-change generation.
	m.RestampSessionGeneration("s-current", 1)

	closed := m.CloseByUserRevocation("u1", 1)
	ids := make([]string, 0, len(closed))
	for _, cc := range closed {
		ids = append(ids, cc.ChannelID)
	}

	assert.ElementsMatch(t, []string{"ch-old"}, ids, "only the un-restamped older session closes")
	assert.True(t, m.Exists("ch-current"), "the re-stamped surviving session's channel must not be torn down")
	assert.False(t, m.Exists("ch-old"))
}

func TestRescheduleExpiryBySessionExtendsDeadline(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	expired := make(chan string, 1)
	now := clock.Now()
	m.RegisterForWorkerConn("ch", "w1", 0, "u1", AuthInfo{Credential: auth.SessionCredential("s1")}, nil)
	require.True(t, m.ScheduleExpiry("ch", auth.DeadlineAt(now.Add(30*time.Millisecond)), func(cc ClosedChannel) {
		expired <- cc.ChannelID
	}))

	// Extend well before the original deadline fires.
	m.RescheduleExpiryBySession("s1", auth.DeadlineAt(now.Add(10*time.Second)))

	clock.Advance(5 * time.Second).MustWait(ctx)
	assert.Empty(t, expired)
	assert.True(t, m.Exists("ch"), "a rescheduled channel must survive past its original deadline")

	clock.Advance(5 * time.Second).MustWait(ctx)
	select {
	case id := <-expired:
		assert.Equal(t, "ch", id)
	case <-ctx.Done():
		t.Fatal("rescheduled channel did not expire at its extended deadline")
	}
	assert.False(t, m.Exists("ch"))
}

func TestRescheduleExpiryByBearerClearsDeadlineOnZeroExpiry(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	expired := make(chan string, 1)
	m.RegisterForWorkerConn("ch", "w1", 0, "u1", AuthInfo{Credential: auth.APICredential("tok")}, nil)
	require.True(t, m.ScheduleExpiry("ch", auth.DeadlineAt(clock.Now().Add(30*time.Millisecond)), func(cc ClosedChannel) {
		expired <- cc.ChannelID
	}))

	// A zero expiry disarms the deadline entirely.
	m.RescheduleExpiryByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok"), auth.NeverExpires())

	clock.Advance(time.Hour).MustWait(ctx)
	assert.Empty(t, expired)
	assert.True(t, m.Exists("ch"))
}

// TestCloseByBearer_NotifiesFrontend verifies the close path drives
// the same CHANNEL_CLOSE notification the frontend receives on a
// user-initiated CloseChannel. Without this, the browser-side store
// would keep the channel "open" until its own RPC timed out.
func TestCloseByBearer_NotifiesFrontend(t *testing.T) {
	m := New(0)

	var mu sync.Mutex
	var msgs []*leapmuxv1.ChannelMessage
	m.BindUser("u1", "conn1", func(msg *leapmuxv1.ChannelMessage) error {
		mu.Lock()
		defer mu.Unlock()
		msgs = append(msgs, msg)
		return nil
	}, nil)
	m.RegisterForWorkerConn("ch", "w1", 0, "u1", AuthInfo{Credential: auth.APICredential("tok")}, nil)
	bindChannelConn(t, m, "ch", "conn1")

	closed := m.CloseByBearer(auth.NewBearerRef(auth.BearerKindAPI, "tok"))
	assert.Len(t, closed, 1)
	mu.Lock()
	defer mu.Unlock()
	closeFrames := 0
	for _, m := range msgs {
		if m.GetFlags() == leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE && m.GetChannelId() == "ch" {
			closeFrames++
		}
	}
	assert.Equal(t, 1, closeFrames, "frontend must receive a CHANNEL_MESSAGE_FLAGS_CLOSE for the dropped channel")
}

// The expiry sweep's Phase-2 fan-out is bounded by channelExpireConcurrency so a
// large simultaneously-expiring cohort cannot spawn an unbounded goroutine
// burst. The bound must (a) never exceed channelExpireConcurrency concurrent
// teardowns and (b) still tear down EVERY due channel -- the semaphore caps
// concurrency, it must not drop work.
func TestExpireDueChannelsBoundedFanOutClosesAll(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	m := New(0, WithClock(clock))
	const n = channelExpireConcurrency*3 + 5 // comfortably over the cap
	expired := make(chan string, n)
	var concurrent, maxConcurrent atomic.Int64
	fullConcurrency := make(chan struct{})
	var releaseOnce sync.Once
	now := clock.Now()
	for i := range n {
		id := fmt.Sprintf("ch-%d", i)
		m.RegisterForWorkerConn(id, "worker", 0, "user", AuthInfo{}, nil)
		require.True(t, m.ScheduleExpiry(id, auth.DeadlineAt(now.Add(20*time.Millisecond)), func(ch ClosedChannel) {
			cur := concurrent.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			// Hold every slot until the fan-out reaches its cap so the test
			// deterministically proves both that teardowns overlap and that the
			// semaphore never admits more than channelExpireConcurrency at once.
			if cur >= channelExpireConcurrency {
				releaseOnce.Do(func() { close(fullConcurrency) })
			}
			select {
			case <-fullConcurrency:
			case <-ctx.Done():
			}
			concurrent.Add(-1)
			expired <- ch.ChannelID
		}))
	}

	clock.Advance(20 * time.Millisecond).MustWait(ctx)

	seen := make(map[string]struct{}, n)
	for len(seen) < n {
		select {
		case id := <-expired:
			seen[id] = struct{}{}
		default:
			t.Fatalf("only %d of %d channels expired under the fan-out cap", len(seen), n)
		}
	}

	assert.Equal(t, int64(channelExpireConcurrency), maxConcurrent.Load(),
		"the expiry fan-out must run up to and never exceed channelExpireConcurrency concurrent teardowns")
	for i := range n {
		assert.False(t, m.Exists(fmt.Sprintf("ch-%d", i)), "every due channel must be torn down")
	}
}

// TestChannelInfoCarriesTheCurrentConnID pins the field a close predicate
// needs to tell one frontend binding from another.
//
// A relay that fails to deliver tears the channel down, but the frontend
// can rebind that channel to a fresh connection in the window between the
// failure and the close. Without ConnID a predicate can only match on the
// worker, so it would close the NEW binding -- exactly what
// UnbindUserAndCleanup's own ConnID check exists to protect.
func TestChannelInfoCarriesTheCurrentConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn-old", func(*leapmuxv1.ChannelMessage) error { return nil }, nil)

	_, ok, err := m.UseAuthorizedChannel("ch1", "conn-old",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)

	// A close aimed at the binding that failed still finds it.
	closed := m.CloseByIDIf("ch1", func(info ChannelInfo) bool {
		return info.WorkerID == "w1" && info.ConnID == "conn-old"
	})
	assert.Len(t, closed, 1, "the failing binding must be closable")
}

// TestCloseByIDIfSkipsAChannelReboundToAnotherConnection is the guard
// itself: a close carrying a stale conn id must leave the new binding
// alone.
func TestCloseByIDIfSkipsAChannelReboundToAnotherConnection(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn-new", func(*leapmuxv1.ChannelMessage) error { return nil }, nil)

	// The channel has moved on to a fresh relay connection.
	_, ok, err := m.UseAuthorizedChannel("ch1", "conn-new",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)

	// A teardown raised against the PREVIOUS connection must not take it.
	closed := m.CloseByIDIf("ch1", func(info ChannelInfo) bool {
		return info.WorkerID == "w1" && info.ConnID == "conn-old"
	})

	assert.Empty(t, closed, "a stale conn id must not close the rebound channel")
	assert.True(t, m.Exists("ch1"), "the new binding survives")
}

// TestUseAuthorizedChannel_SameConnReusePreservesBinding covers the #279
// steady-state path: after the first bind, a later frame with the same ConnID
// must succeed and leave the binding unchanged (RLock-only, no write).
func TestUseAuthorizedChannel_SameConnReusePreservesBinding(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)

	info, ok, err := m.UseAuthorizedChannel("ch1", "conn1",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "conn1", info.ConnID, "first bind must return the newly written ConnID in the snapshot")

	var ops atomic.Int32
	info, ok, err = m.UseAuthorizedChannel("ch1", "conn1",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error {
			ops.Add(1)
			return nil
		})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "conn1", info.ConnID)
	assert.Equal(t, int32(1), ops.Load(), "RLock reuse path must still run the operation")

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "conn1", got.ConnID)

	closed := m.CloseByIDIf("ch1", func(info ChannelInfo) bool {
		return info.ConnID == "conn1"
	})
	assert.Len(t, closed, 1)
}

// TestUseAuthorizedChannel_ReuseAuthorizeHoldsRLockOnly proves the steady-state
// path authorizes under RLock: a concurrent GetChannelInfo (another reader)
// must complete while authorize is still inside the critical section. Nested
// Manager calls inside authorize are forbidden (see liveAndAuthorizeLocked) —
// under Lock, or under RLock with a waiting writer, they deadlock.
func TestUseAuthorizedChannel_ReuseAuthorizeHoldsRLockOnly(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	authorizeEntered := make(chan struct{})
	releaseAuthorize := make(chan struct{})
	readerDone := make(chan struct{})

	go func() {
		<-authorizeEntered
		_, infoOK := m.GetChannelInfo("ch1")
		assert.True(t, infoOK)
		close(readerDone)
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, ok, err := m.UseAuthorizedChannel("ch1", "conn1",
			func(ChannelInfo) bool {
				close(authorizeEntered)
				<-releaseAuthorize
				return true
			},
			func(ChannelInfo) error { return nil })
		assert.NoError(t, err)
		assert.True(t, ok)
	}()

	waitOrDeadlock(t, "reuse authorize blocked concurrent GetChannelInfo (path took write lock)", func() {
		<-readerDone
	})
	close(releaseAuthorize)
	waitOrDeadlock(t, "reuse authorize did not finish after reader", func() {
		<-done
	})
}

// TestUseAuthorizedChannel_RebindUpdatesConnID covers the write-lock upgrade:
// a real ConnID change must update the snapshot and leave stale-conn closes alone.
func TestUseAuthorizedChannel_RebindUpdatesConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn-old", noopSender, nil)
	m.BindUser("u1", "conn-new", noopSender, nil)

	_, ok, err := m.UseAuthorizedChannel("ch1", "conn-old",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)

	info, ok, err := m.UseAuthorizedChannel("ch1", "conn-new",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "conn-new", info.ConnID)

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "conn-new", got.ConnID)

	assert.Empty(t, m.CloseByIDIf("ch1", func(info ChannelInfo) bool {
		return info.ConnID == "conn-old"
	}), "stale conn must not close the rebound channel")
	assert.True(t, m.Exists("ch1"))
}

// TestUseChannelIf_NilBindLeavesConnIDEmpty covers bindModeNone: the RLock
// path must succeed without ever writing ConnID.
func TestUseChannelIf_NilBindLeavesConnIDEmpty(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	info, ok, err := m.UseChannelIf("ch1", nil, func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, info.ConnID)

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Empty(t, got.ConnID)
}

// TestUseChannelIf_PreservesExistingConnID: bindModeNone must not clear or
// rewrite an already-bound ConnID (and must not require hasUserConn).
func TestUseChannelIf_PreservesExistingConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))
	m.UnbindUser("u1", "conn1") // sender gone; bindModeNone must still operate

	info, ok, err := m.UseChannelIf("ch1", nil, func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "conn1", info.ConnID)

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "conn1", got.ConnID, "UseChannelIf must leave ConnID untouched")
}

// TestUseAuthorizedChannel_RefuseClearToEmptyString: clearing ConnID via
// bindModeConn("") is a NeedWrite that refuses when "" is not registered.
func TestUseAuthorizedChannel_RefuseClearToEmptyString(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	_, ok, err := m.UseAuthorizedChannel("ch1", "",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok)

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "conn1", got.ConnID, "refuse-to-clear must preserve the prior binding")
}

// TestUseAuthorizedChannel_RejectDoesNotBindConnID ensures a failing authorize
// on the first-bind Lock path leaves ConnID empty (authorize runs once under
// Lock with the ConnID write, not under the RLock needBind peek).
func TestUseAuthorizedChannel_RejectDoesNotBindConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)

	var calls atomic.Int32
	_, ok, err := m.UseAuthorizedChannel("ch1", "conn1",
		func(ChannelInfo) bool {
			calls.Add(1)
			return false
		},
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, int32(1), calls.Load(), "bind-path authorize must run once under Lock")

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Empty(t, got.ConnID, "rejected authorize must not bind ConnID")
}

// TestUseAuthorizedChannel_RejectOnRebindPreservesPriorConnID covers authorize
// failing under Lock during a real ConnID change: the prior binding must stay.
func TestUseAuthorizedChannel_RejectOnRebindPreservesPriorConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn-old", noopSender, nil)
	m.BindUser("u1", "conn-new", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn-old"))

	var calls atomic.Int32
	_, ok, err := m.UseAuthorizedChannel("ch1", "conn-new",
		func(ChannelInfo) bool {
			calls.Add(1)
			return false
		},
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, int32(1), calls.Load())

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "conn-old", got.ConnID, "failed rebind authorize must not clear or overwrite ConnID")
}

// TestUseAuthorizedChannel_SteadyStateRejectPreservesConnID: once bound, a
// later authorize failure on the RLock reuse path must leave ConnID intact.
func TestUseAuthorizedChannel_SteadyStateRejectPreservesConnID(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	var calls atomic.Int32
	_, ok, err := m.UseAuthorizedChannel("ch1", "conn1",
		func(ChannelInfo) bool {
			calls.Add(1)
			return false
		},
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, int32(1), calls.Load())

	got, ok := m.GetChannelInfo("ch1")
	require.True(t, ok)
	assert.Equal(t, "conn1", got.ConnID, "steady-state reject must not clear the binding")
}

// A class that is neither CONTROL nor MEDIA is a defect of the caller. The channel then
// reaches no connection, instead of one that serves another class.
func TestAnUnknownChannelClassMatchesNoControlConnection(t *testing.T) {
	t.Parallel()
	const control = leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL
	for _, unknown := range []leapmuxv1.ChannelClass{leapmuxv1.ChannelClass_CHANNEL_CLASS_UNSPECIFIED, 99} {
		t.Run(unknown.String(), func(t *testing.T) {
			t.Parallel()
			bind := func(channelClass, connClass leapmuxv1.ChannelClass) (*Manager, bool) {
				m := New(0)
				m.BindUserForClass("user", "conn", connClass, noopSender, nil)
				require.True(t, m.RegisterForWorkerConnWithClass("channel", "worker", 1, 0, channelClass, "user", AuthInfo{}, nil))
				_, bound, err := m.UseAuthorizedChannel("channel", "conn", nil, nil)
				require.NoError(t, err)
				return m, bound
			}

			_, bound := bind(unknown, control)
			assert.False(t, bound, "a channel of an unknown class")
			_, bound = bind(control, unknown)
			assert.False(t, bound, "a connection of an unknown class")

			m, bound := bind(control, control)
			require.True(t, bound)
			relayed, _, err := m.RelayWorkerMessageForClass(&leapmuxv1.ChannelMessage{ChannelId: "channel"}, "worker", unknown, 0)
			require.NoError(t, err)
			assert.False(t, relayed, "a Worker message of an unknown class")
		})
	}
}

// TestUseAuthorizedChannel_RefuseBindWhenTargetConnGone verifies that binding
// refuses a target connID that has already been unbound rather than attaching
// a dead ConnID to a surviving unbound channel.
func TestUseAuthorizedChannel_RefuseBindWhenTargetConnGone(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn-dead", noopSender, nil)
	m.BindUser("u1", "conn-alive", noopSender, nil)

	closed := m.UnbindUserAndCleanup("u1", "conn-dead")
	assert.Empty(t, closed, "unrelated relay unbind must leave the unbound channel open")

	_, ok, err := m.UseAuthorizedChannel("ch1", "conn-dead",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok, "must refuse bind to an unbound conn")

	got, exists := m.GetChannelInfo("ch1")
	require.True(t, exists)
	assert.Empty(t, got.ConnID, "must not bind a dead conn")
}

// TestUseAuthorizedChannel_RefuseReuseWhenBoundConnUnbound: Ready/reuse must
// reject when ConnID still matches but UnbindUser dropped the registration
// without cleanup (channel kept alive by another conn).
func TestUseAuthorizedChannel_RefuseReuseWhenBoundConnUnbound(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	m.BindUser("u1", "conn2", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	assert.False(t, m.UnbindUser("u1", "conn1"), "conn2 keeps the user map alive")

	_, ok, err := m.UseAuthorizedChannel("ch1", "conn1",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok, "reuse must refuse a matching but unbound ConnID")

	got, exists := m.GetChannelInfo("ch1")
	require.True(t, exists)
	assert.Equal(t, "conn1", got.ConnID, "refuse must not clear the stale binding")
}

// TestUseAuthorizedChannel_RefuseRebindWhenTargetConnGone: a rebind to a conn
// that was unbound must fail under Lock and leave the prior ConnID intact.
func TestUseAuthorizedChannel_RefuseRebindWhenTargetConnGone(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn-old", noopSender, nil)
	m.BindUser("u1", "conn-gone", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn-old"))

	assert.Empty(t, m.UnbindUserAndCleanup("u1", "conn-gone"))

	_, ok, err := m.UseAuthorizedChannel("ch1", "conn-gone",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	assert.False(t, ok)

	got, exists := m.GetChannelInfo("ch1")
	require.True(t, exists)
	assert.Equal(t, "conn-old", got.ConnID, "failed rebind must preserve the prior binding")
}

// TestUseChannelIf_RejectAuthorizeLeavesChannel: nil-bind peek path must reject
// under RLock without ever taking the write upgrade. Concurrent GetChannelInfo
// while authorize runs proves the critical section is still a shared RLock.
func TestUseChannelIf_RejectAuthorizeLeavesChannel(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)

	authorizeEntered := make(chan struct{})
	releaseAuthorize := make(chan struct{})
	readerDone := make(chan struct{})

	go func() {
		<-authorizeEntered
		_, infoOK := m.GetChannelInfo("ch1")
		assert.True(t, infoOK)
		close(readerDone)
	}()

	var calls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, ok, err := m.UseChannelIf("ch1",
			func(ChannelInfo) bool {
				calls.Add(1)
				close(authorizeEntered)
				<-releaseAuthorize
				return false
			},
			func(ChannelInfo) error { return nil })
		assert.NoError(t, err)
		assert.False(t, ok)
	}()

	waitOrDeadlock(t, "nil-bind reject took write lock (blocked concurrent GetChannelInfo)", func() {
		<-readerDone
	})
	close(releaseAuthorize)
	waitOrDeadlock(t, "nil-bind reject did not finish", func() {
		<-done
	})
	assert.Equal(t, int32(1), calls.Load())
	assert.True(t, m.Exists("ch1"))
}

// TestUseAuthorizedChannel_AuthorizePanicOnBindLockReleasesLocks ensures a
// panic in authorize under the Lock bind path still releases m.mu and opMu
// and leaves ConnID unbound.
func TestUseAuthorizedChannel_AuthorizePanicOnBindLockReleasesLocks(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)

	var calls atomic.Int32
	func() {
		defer func() { _ = recover() }()
		_, _, _ = m.UseAuthorizedChannel("ch1", "conn1",
			func(ChannelInfo) bool {
				calls.Add(1)
				panic("boom on bind authorize")
			},
			nil)
	}()
	assert.Equal(t, int32(1), calls.Load(), "panic must occur on the Lock bind authorize")

	got, exists := m.GetChannelInfo("ch1")
	require.True(t, exists)
	assert.Empty(t, got.ConnID, "panic before ConnID write must leave the channel unbound")

	waitOrDeadlock(t, "Register blocked: bind authorize panic leaked m.mu", func() {
		m.RegisterForWorkerConn("ch2", "w2", 0, "u2", AuthInfo{}, nil)
	})
	waitOrDeadlock(t, "CloseByID blocked: bind authorize panic leaked opMu", func() {
		m.CloseByID("ch1")
	})
	assert.False(t, m.Exists("ch1"))
}

// TestUseAuthorizedChannel_AuthorizePanicOnReuseReleasesLocks covers Ready-path
// authorize panic with a matching ConnID (not only nil-bind UseChannelIf).
func TestUseAuthorizedChannel_AuthorizePanicOnReuseReleasesLocks(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	var calls atomic.Int32
	func() {
		defer func() { _ = recover() }()
		_, _, _ = m.UseAuthorizedChannel("ch1", "conn1",
			func(ChannelInfo) bool {
				calls.Add(1)
				panic("boom on reuse authorize")
			},
			nil)
	}()
	assert.Equal(t, int32(1), calls.Load())

	got, exists := m.GetChannelInfo("ch1")
	require.True(t, exists)
	assert.Equal(t, "conn1", got.ConnID, "reuse panic must not clear the binding")

	waitOrDeadlock(t, "Register blocked: reuse authorize panic leaked m.mu", func() {
		m.RegisterForWorkerConn("ch2", "w2", 0, "u2", AuthInfo{}, nil)
	})
	waitOrDeadlock(t, "CloseByID blocked: reuse authorize panic leaked opMu", func() {
		m.CloseByID("ch1")
	})
}

// TestUseAuthorizedChannel_HasUserConnIgnoresNilSendFn: bind presence keys off
// registration, not SendFunc — a registered conn with nil sendFn still binds.
func TestUseAuthorizedChannel_HasUserConnIgnoresNilSendFn(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", nil, nil)

	info, ok, err := m.UseAuthorizedChannel("ch1", "conn1",
		func(ChannelInfo) bool { return true },
		func(ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "conn1", info.ConnID)
}

// TestSendToFrontendIf_AuthorizeRejectSharesLiveGate: SendToFrontendIf must
// refuse via the shared liveAndAuthorizeLocked helper (same gate as useChannel).
func TestSendToFrontendIf_AuthorizeRejectSharesLiveGate(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	m.BindUser("u1", "conn1", noopSender, nil)
	require.True(t, bindChannelConn(t, m, "ch1", "conn1"))

	var calls atomic.Int32
	ok := m.SendToFrontendIf(
		&leapmuxv1.ChannelMessage{ChannelId: "ch1", Ciphertext: []byte("x")},
		func(ChannelInfo) bool {
			calls.Add(1)
			return false
		},
	)
	assert.False(t, ok)
	assert.Equal(t, int32(1), calls.Load())
	assert.True(t, m.Exists("ch1"))
}

// TestUnbindUserAndCleanup_BlankUserClosesNothing pins the fail-closed
// direction of the owner predicate.
//
// The comparison used to be a raw `ch.UserID != userID`, which treats
// blank-vs-blank as a MATCH -- so a blank caller id would have selected every
// blank-owner channel in the manager for teardown. Matches never matches a
// blank, so an unidentifiable caller closes nothing. This is a destructive
// sweep; the safe answer to "who is this?" is "nobody's channels".
func TestUnbindUserAndCleanup_BlankUserClosesNothing(t *testing.T) {
	m := New(0)

	m.BindUser("", "conn1", noopSender, nil)
	m.RegisterForWorkerConn("ch_blank_owner", "w1", 0, "", AuthInfo{}, nil)
	bindChannelConn(t, m, "ch_blank_owner", "conn1")

	removed := m.UnbindUserAndCleanup("", "conn1")
	assert.Empty(t, removed, "a blank user id must close nothing at all")
	assert.True(t, m.Exists("ch_blank_owner"), "the blank-owner channel survives")

	// Control: a real owner still closes its own channel, so the assertion
	// above means "refused" rather than "this fixture closes nothing".
	m.BindUser("u1", "conn2", noopSender, nil)
	m.RegisterForWorkerConn("ch_owned", "w1", 0, "u1", AuthInfo{}, nil)
	bindChannelConn(t, m, "ch_owned", "conn2")
	removed = m.UnbindUserAndCleanup("u1", "conn2")
	assert.NotEmpty(t, removed, "control: the owning id still unbinds its channel")
}

func TestUnregisterByWorkerConn_MatchesOnlyExactConnIDWhenNonZero(t *testing.T) {
	t.Parallel()
	m := New(0)

	require.True(t, m.RegisterForWorkerConn("ch_conn1", "w1", 1, "u1", AuthInfo{}, nil))
	require.True(t, m.RegisterForWorkerConn("ch_conn2", "w1", 2, "u1", AuthInfo{}, nil))
	require.True(t, m.RegisterForWorkerConn("ch_zero", "w1", 0, "u1", AuthInfo{}, nil))
	require.True(t, m.RegisterForWorkerConn("ch_other_worker", "w2", 1, "u1", AuthInfo{}, nil))

	removed := m.UnregisterByWorkerConn("w1", 1)
	assert.ElementsMatch(t, []string{"ch_conn1"}, removed)
	assert.False(t, m.Exists("ch_conn1"))
	assert.True(t, m.Exists("ch_conn2"), "channels bound to another connection must survive")
	assert.True(t, m.Exists("ch_zero"), "channels with workerConnID 0 must not match a non-zero connection teardown")
	assert.True(t, m.Exists("ch_other_worker"), "channels on another worker must survive")

	removedAll := m.UnregisterByWorkerConn("w1", 0)
	assert.ElementsMatch(t, []string{"ch_conn2", "ch_zero"}, removedAll)
	assert.False(t, m.Exists("ch_conn2"))
	assert.False(t, m.Exists("ch_zero"))
	assert.True(t, m.Exists("ch_other_worker"))
}
