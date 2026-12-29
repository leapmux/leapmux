package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// mockResponseWriter counts SendStream calls for testing broadcast deduplication.
type mockResponseWriter struct {
	channelID   string
	streamCount atomic.Int64
	// sendErr, when non-nil, is returned from SendStream to simulate a
	// dead transport for invalidation tests. Stored as a pointer so tests
	// can clear it mid-run with sendErr.Store(nil) — atomic.Value would
	// panic on a nil store.
	sendErr atomic.Pointer[error]
	// onSend, when non-nil, runs at the top of SendStream. It lets a test
	// act from inside the broadcast send loop -- the one window where that
	// loop holds no lock -- to drive interleavings that would otherwise be
	// timing-dependent (e.g. a re-subscribe landing mid-broadcast).
	onSend atomic.Pointer[func()]
}

func (m *mockResponseWriter) SendResponse(_ *leapmuxv1.InnerRpcResponse) error { return nil }
func (m *mockResponseWriter) SendError(_ int32, _ string) error                { return nil }
func (m *mockResponseWriter) SendErrorWithDetails(_ int32, _ string, _ leapmuxv1.RpcErrorDomain, _ leapmuxv1.RpcErrorReason) error {
	return nil
}
func (m *mockResponseWriter) SendStream(_ context.Context, _ *leapmuxv1.InnerStreamMessage) error {
	if fn := m.onSend.Load(); fn != nil {
		(*fn)()
	}
	m.streamCount.Add(1)
	if errPtr := m.sendErr.Load(); errPtr != nil {
		return *errPtr
	}
	return nil
}
func (m *mockResponseWriter) ChannelID() string   { return m.channelID }
func (*mockResponseWriter) MaxPayloadBudget() int { return 0 }
func (*mockResponseWriter) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}

func newTestWatcher(channelID string) *mockResponseWriter {
	return &mockResponseWriter{channelID: channelID}
}

func TestWatchReplayIdentityRegistryKeepsAnImmutableTupleAndRejectsBeforeReplacement(t *testing.T) {
	t.Parallel()
	manager := NewWatcherManager()
	writer := newTestWatcher("tuple-channel")
	session := manager.BeginSession(writer.channelID)
	tuple := agentReplayTuple{replayID: 9007199254740995, replayMode: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR, cursorSeq: -1, windowTailSet: true}
	otherTuple := agentReplayTuple{replayID: 2}
	entries := []watchEntry{{id: "agent", replay: tuple}, {id: "other", replay: otherTuple}}
	previous, current, owned, err := manager.ApplyAgentWatchesForSession(writer.channelID, session, entries, true, writer)
	require.NoError(t, err)
	require.True(t, owned)
	assert.Empty(t, previous)
	assert.Equal(t, tuple, current["agent"].replay)
	current["agent"] = watchEntry{}
	entries[0].replay.cursorSeq = 8
	previous, current, owned, err = manager.ApplyAgentWatchesForSession(writer.channelID, session, entries, false, writer)
	require.NoError(t, err)
	require.True(t, owned)
	assert.Equal(t, tuple, previous["agent"].replay)
	assert.Equal(t, previous, current)
	registrations := manager.agents.snapshot("agent")
	require.Len(t, registrations, 1)
	nextWriter := newTestWatcher(writer.channelID)
	previous, current, owned, err = manager.ApplyAgentWatchesForSession(writer.channelID, session, entries[:1], true, nextWriter)
	require.Error(t, err)
	require.True(t, owned)
	assert.Equal(t, previous, current)
	assert.Equal(t, registrations, manager.agents.snapshot("agent"))
	assert.Equal(t, otherTuple, manager.AgentWatchesForChannel(writer.channelID)["other"].replay)
	manager.BroadcastAgentEvent("agent", testAgentEvent("agent"))
	assert.Equal(t, int64(1), writer.streamCount.Load())
	assert.Zero(t, nextWriter.streamCount.Load())
	entries[0].replay.replayID++
	_, current, owned, err = manager.ApplyAgentWatchesForSession(writer.channelID, session, entries[:1], true, nextWriter)
	require.NoError(t, err)
	require.True(t, owned)
	assert.Equal(t, entries[0].replay, current["agent"].replay)
	assert.NotContains(t, current, "other")
}

func TestWatchReplayIdentityRegistryProtectsASuccessorFromAnOlderInvalidRequest(t *testing.T) {
	t.Parallel()
	manager := NewWatcherManager()
	writer := newTestWatcher("replaced-channel")
	first := manager.BeginSession(writer.channelID)
	second := manager.BeginSession(writer.channelID)
	entry := watchEntry{id: "successor", replay: agentReplayTuple{replayID: 8}}
	require.NoError(t, manager.SetAgentWatchesForSession(writer.channelID, second, []watchEntry{entry}, writer))
	previous, current, owned, err := manager.ApplyAgentWatchesForSession(writer.channelID, first, []watchEntry{{id: "invalid"}}, true, writer)
	require.NoError(t, err)
	assert.False(t, owned)
	assert.Nil(t, previous)
	assert.Nil(t, current)
	manager.UnwatchSession(writer.channelID, first)
	_, current, owned, err = manager.ApplyAgentWatchesForSession(writer.channelID, second, nil, false, writer)
	require.NoError(t, err)
	require.True(t, owned)
	assert.Equal(t, map[string]watchEntry{"successor": entry}, current)
	manager.BroadcastAgentEvent("successor", testAgentEvent("successor"))
	assert.Equal(t, int64(1), writer.streamCount.Load())
}

func TestWatchReplayIdentityRegistryRetiresOnlyTheFailedTupleGeneration(t *testing.T) {
	t.Parallel()
	manager := NewWatcherManager()
	first := newTestWatcher("generation-channel")
	session := manager.BeginSession(first.channelID)
	entry := watchEntry{id: "agent", replay: agentReplayTuple{replayID: 1}}
	require.NoError(t, manager.SetAgentWatchesForSession(first.channelID, session, []watchEntry{entry}, first))
	second := newTestWatcher(first.channelID)
	entry.replay.replayID = 2
	first.failSends(channel.ErrTransportGone)
	replace := func() {
		assert.NoError(t, manager.SetAgentWatchesForSession(first.channelID, session, []watchEntry{entry}, second))
	}
	first.onSend.Store(&replace)
	manager.BroadcastAgentEvent("agent", testAgentEvent("agent"))
	_, current, owned, err := manager.ApplyAgentWatchesForSession(first.channelID, session, nil, false, second)
	require.NoError(t, err)
	require.True(t, owned)
	assert.Equal(t, entry, current["agent"])
	manager.BroadcastAgentEvent("agent", testAgentEvent("agent"))
	assert.Equal(t, int64(1), second.streamCount.Load())
}

func TestCapturedWatcherPanicReleasesTheFIFOClaimWithoutLosingLaterEvents(t *testing.T) {
	t.Parallel()
	manager := NewWatcherManager()
	writer := newTestWatcher("panic-queue-watcher")
	manager.agents.setWatches(writer.channelID, []watchEntry{{id: "agent-panic"}}, writer)
	panicDuringSend := func() {
		manager.EnqueueAgentEvent("agent-panic", testAgentEvent("agent-panic"))
		panic("the watcher failed during delivery")
	}
	writer.onSend.Store(&panicDuringSend)
	assert.PanicsWithValue(t, "the watcher failed during delivery", func() {
		manager.BroadcastAgentEvent("agent-panic", testAgentEvent("agent-panic"))
	})
	writer.onSend.Store(nil)
	manager.DrainAgentEvents("agent-panic")
	assert.Equal(t, int64(1), writer.streamCount.Load(), "the next drain must deliver the retained event")
	manager.BroadcastAgentEvent("agent-panic", testAgentEvent("agent-panic"))
	assert.Equal(t, int64(2), writer.streamCount.Load(), "a watcher panic must not hold the publication claim")
	manager.agentEvents.mu.Lock()
	_, retained := manager.agentEvents.queues["agent-panic"]
	manager.agentEvents.mu.Unlock()
	assert.False(t, retained, "the completed queue must release its event bodies")
}

// failSends arms the mock to return err from SendStream. Pass nil to clear.
func (m *mockResponseWriter) failSends(err error) {
	if err == nil {
		m.sendErr.Store(nil)
		return
	}
	m.sendErr.Store(&err)
}

// count reports how many channels are subscribed to entityID. Test-only
// accessor so assertions don't have to reproduce the lock discipline.
func (r *watcherRegistry) count(entityID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byEntity[entityID])
}

// hasEntity reports whether entityID has an entry at all, which is how
// the tests tell "no watchers left" from "empty map left behind".
func (r *watcherRegistry) hasEntity(entityID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.byEntity[entityID]
	return ok
}

// channelIDs reports the channels subscribed to entityID, for assertions
// about which ones survived rather than how many.
func (r *watcherRegistry) channelIDs(entityID string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.byEntity[entityID]))
	for channelID := range r.byEntity[entityID] {
		out = append(out, channelID)
	}
	return out
}

// senderFor reports the writer entityID's registration for channelID
// will send through. The whole point of rebinding is that this changes
// while count does not, so a count-only assertion cannot see it.
func (r *watcherRegistry) senderFor(entityID, channelID string) channel.ResponseWriter {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byEntity[entityID][channelID].sender
}

// assertSameSender fails unless got is the writer that a registration held
// earlier. It compares the interface values instead of pointers, because the
// dispatcher hands a streaming handler its writer inside a value that keeps the
// declared reply shape.
func assertSameSender(t *testing.T, want, got channel.ResponseWriter, msgAndArgs ...any) {
	t.Helper()
	if want != got {
		assert.Fail(t, "the registration holds a different sender", msgAndArgs...)
	}
}

func testAgentEvent(agentID string) *leapmuxv1.AgentEvent {
	return &leapmuxv1.AgentEvent{
		AgentId: agentID,
		Event: &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{
			Id:  "msg-1",
			Seq: 1,
		}},
	}
}

func testTerminalEvent(terminalID string, data []byte) *leapmuxv1.TerminalEvent {
	return &leapmuxv1.TerminalEvent{
		TerminalId: terminalID,
		Event:      &leapmuxv1.TerminalEvent_Data{Data: &leapmuxv1.TerminalData{Data: data}},
	}
}

func TestBroadcastTerminalEvent_DeduplicatesWithinPerTerminal(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	// Register the same channel 5 times for the same terminal.
	for range 5 {
		m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)
	}

	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))

	assert.Equal(t, int64(1), mock.streamCount.Load())
}

func TestBroadcastAgentEvent_DeduplicatesWithinWatchers(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	for range 5 {
		m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)
	}

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, int64(1), mock.streamCount.Load())
}

func TestBroadcastAgentEventQueuesSynchronousReentry(t *testing.T) {
	t.Parallel()
	manager := NewWatcherManager()
	writer := newTestWatcher("reentrant-agent-event")
	manager.agents.setWatches(writer.channelID, []watchEntry{{id: "agent"}}, writer)
	var entered, reentered, nested atomic.Bool
	callback := func() {
		if !entered.CompareAndSwap(false, true) {
			reentered.Store(true)
			return
		}
		defer entered.Store(false)
		if nested.CompareAndSwap(false, true) {
			manager.BroadcastAgentEvent("agent", testAgentEvent("agent"))
		}
	}
	writer.onSend.Store(&callback)
	manager.BroadcastAgentEvent("agent", testAgentEvent("agent"))
	assert.False(t, reentered.Load(), "a callback must enqueue the next event without entering the active send")
	assert.Equal(t, int64(2), writer.streamCount.Load())
}

func TestBroadcastTerminalEvent_DistinctWatchersAllReceive(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock1 := newTestWatcher("ch-1")
	mock2 := newTestWatcher("ch-2")

	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock1)
	m.terminals.setWatches("ch-2", []watchEntry{{id: "term-1"}}, mock2)

	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))

	assert.Equal(t, int64(1), mock1.streamCount.Load(), "watcher 1")
	assert.Equal(t, int64(1), mock2.streamCount.Load(), "watcher 2")
}

// Registrations are keyed by channel id, so asserting that five repeats
// leave a count of 1 only restates the map's type. What repetition must
// actually preserve is DELIVERY: one event still reaches the channel
// once, through a sender that is still live.
func TestWatchTerminal_IdempotentRegistration(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	for range 5 {
		m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)
	}

	assert.Equal(t, 1, m.terminals.count("term-1"))

	m.BroadcastTerminalEvent("term-1", &leapmuxv1.TerminalEvent{TerminalId: "term-1"})

	assert.Equal(t, int64(1), mock.streamCount.Load(),
		"re-registering must not fan one event out several times")
}

func TestWatchAgent_IdempotentRegistration(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	for range 5 {
		m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)
	}

	assert.Equal(t, 1, m.agents.count("agent-1"))

	m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{AgentId: "agent-1"})

	assert.Equal(t, int64(1), mock.streamCount.Load(),
		"re-registering must not fan one event out several times")
}

// TestWatchAgent_ReRegisterReplacesTheSender pins that re-registering a
// channel routes later events through the NEW sender, which is what lets
// a reconnect on the same channel ID pick up the fresh stream.
func TestWatchAgent_ReRegisterReplacesTheSender(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	first := newTestWatcher("ch-1")
	second := newTestWatcher("ch-1")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, first)
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, second)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, int64(0), first.streamCount.Load(), "the replaced sender must not be used")
	assert.Equal(t, int64(1), second.streamCount.Load(), "the replacing sender receives the event")
}

func TestAgentEvent_DoesNotReachTerminalWatchers(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	// Only register for terminal events.
	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, int64(0), mock.streamCount.Load(), "expected 0 broadcasts to terminal watcher")
}

func TestTerminalEvent_DoesNotReachAgentWatchers(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	// Only register for agent events.
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)

	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))

	assert.Equal(t, int64(0), mock.streamCount.Load(), "expected 0 broadcasts to agent watcher")
}

func TestUnwatchAll_RemovesFromAllLists(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}, {id: "agent-2"}}, mock)
	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}, {id: "term-2"}}, mock)

	m.UnwatchAll("ch-1")

	agentCount := m.agents.count("agent-1") + m.agents.count("agent-2")
	termCount := m.terminals.count("term-1") + m.terminals.count("term-2")
	assert.Equal(t, 0, agentCount, "expected 0 agent watchers after UnwatchAll")
	assert.Equal(t, 0, termCount, "expected 0 terminal watchers after UnwatchAll")

	// Verify no broadcasts reach the removed watcher.
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))

	assert.Equal(t, int64(0), mock.streamCount.Load(), "expected 0 broadcasts after UnwatchAll")
}

func TestUnwatchSession_DoesNotWipeSuccessor(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	first := newTestWatcher("ch-1")
	second := newTestWatcher("ch-1")

	sid1 := m.BeginSession("ch-1")
	require.NoError(t, m.SetAgentWatchesForSession("ch-1", sid1, []watchEntry{{id: "agent-1", replay: agentReplayTuple{replayID: 1}}}, first))

	sid2 := m.BeginSession("ch-1")
	// BeginSession clears predecessor watches so promotion starts clean.
	assert.Equal(t, 0, m.agents.count("agent-1"))
	require.NoError(t, m.SetAgentWatchesForSession("ch-1", sid2, []watchEntry{{id: "agent-2", replay: agentReplayTuple{replayID: 1}}}, second))

	// Predecessor teardown must not clear the successor's registrations.
	m.UnwatchSession("ch-1", sid1)
	assert.Equal(t, 1, m.agents.count("agent-2"))
	assert.Equal(t, 0, m.agents.count("agent-1"))

	m.BroadcastAgentEvent("agent-2", testAgentEvent("agent-2"))
	assert.Equal(t, int64(1), second.streamCount.Load())
	assert.Equal(t, int64(0), first.streamCount.Load())
}

func TestBeginSession_ClearsPredecessorWatches(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	first := newTestWatcher("ch-1")
	sid1 := m.BeginSession("ch-1")
	require.NoError(t, m.SetAgentWatchesForSession("ch-1", sid1, []watchEntry{{id: "agent-1", replay: agentReplayTuple{replayID: 1}}}, first))
	require.Contains(t, m.AgentWatchesForChannel("ch-1"), "agent-1")

	_ = m.BeginSession("ch-1")
	assert.Empty(t, m.AgentWatchesForChannel("ch-1"), "successor BeginSession must drop stale FULL so catch-up can re-fire")
}

func TestWatchesForChannel_ReflectsCurrentRegistrations(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	m.agents.setWatches("ch-1", []watchEntry{
		{id: "agent-1", replay: agentReplayTuple{replayID: 1}},
		{id: "agent-2", replay: agentReplayTuple{replayID: 2}},
	}, mock)
	m.terminals.setWatches("ch-1", []watchEntry{
		{id: "term-1", geometry: true},
	}, mock)

	agentWatches := m.AgentWatchesForChannel("ch-1")
	require.Equal(t, uint64(1), agentWatches["agent-1"].replay.replayID)
	require.Equal(t, uint64(2), agentWatches["agent-2"].replay.replayID)
	require.True(t, m.TerminalWatchesForChannel("ch-1")["term-1"].geometry)
	assert.Empty(t, m.AgentWatchesForChannel("ch-other"))

	// After replace, omitted entities disappear from the snapshot.
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1", replay: agentReplayTuple{replayID: 3}}}, mock)
	agentWatches = m.AgentWatchesForChannel("ch-1")
	require.Equal(t, uint64(3), agentWatches["agent-1"].replay.replayID)
	_, has2 := agentWatches["agent-2"]
	assert.False(t, has2)
}

func TestSetAgentWatchesForSession_IgnoresSupersededSession(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	first := newTestWatcher("ch-1")
	second := newTestWatcher("ch-1")

	sid1 := m.BeginSession("ch-1")
	sid2 := m.BeginSession("ch-1")
	require.NoError(t, m.SetAgentWatchesForSession("ch-1", sid2, []watchEntry{{id: "agent-2", replay: agentReplayTuple{replayID: 1}}}, second))
	// Late apply from the cancelled session must not re-register.
	require.NoError(t, m.SetAgentWatchesForSession("ch-1", sid1, []watchEntry{{id: "agent-1", replay: agentReplayTuple{replayID: 1}}}, first))

	assert.Equal(t, 0, m.agents.count("agent-1"))
	assert.Equal(t, 1, m.agents.count("agent-2"))
}

func TestBroadcast_DropsWatcherOnSendError(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-dead")
	mock.failSends(errors.New("transport gone"))

	m.agents.setWatches("ch-dead", []watchEntry{{id: "agent-1"}}, mock)

	// First broadcast hits the dead sender once.
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mock.streamCount.Load(), "expected 1 send attempt before invalidation")

	assert.Equal(t, 0, m.agents.count("agent-1"), "expected watcher to be removed after SendStream error")

	// Subsequent broadcasts must skip the dead watcher.
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mock.streamCount.Load(), "expected no further sends after invalidation")
}

func TestBroadcast_TerminalDropsWatcherOnSendError(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-dead")
	mock.failSends(errors.New("transport gone"))

	m.terminals.setWatches("ch-dead", []watchEntry{{id: "term-1"}}, mock)

	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))
	assert.Equal(t, int64(1), mock.streamCount.Load())

	assert.Equal(t, 0, m.terminals.count("term-1"), "expected terminal watcher to be removed after SendStream error")

	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("b")))
	assert.Equal(t, int64(1), mock.streamCount.Load(), "expected no further sends after invalidation")
}

func TestBroadcast_DropsOnlyDeadWatcher(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mockDead := newTestWatcher("ch-dead")
	mockDead.failSends(errors.New("transport gone"))
	mockLive := newTestWatcher("ch-live")

	m.agents.setWatches("ch-dead", []watchEntry{{id: "agent-1"}}, mockDead)
	m.agents.setWatches("ch-live", []watchEntry{{id: "agent-1"}}, mockLive)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mockDead.streamCount.Load())
	assert.Equal(t, int64(1), mockLive.streamCount.Load())

	assert.Equal(t, 1, m.agents.count("agent-1"), "live watcher should remain registered")

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mockDead.streamCount.Load(), "dead watcher should not receive further events")
	assert.Equal(t, int64(2), mockLive.streamCount.Load(), "live watcher should receive subsequent events")
}

// TestBroadcast_KeepsWatcherWhenChannelRejectsOneMessage pins that a
// per-message rejection does NOT unsubscribe the client. The channel is
// healthy -- it refused this one payload for being unmarshalable or over
// the size cap -- so no transport error follows, which means nothing
// trips the frontend's reconnect. Retiring here would leave a live
// client silently receiving nothing for that entity until it happened to
// re-issue WatchEvents.
func TestBroadcast_KeepsWatcherWhenChannelRejectsOneMessage(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	mock.failSends(fmt.Errorf("message too large: 99 > 10: %w", channel.ErrMessageRejected))

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, 1, m.agents.count("agent-1"),
		"a rejected message must not unsubscribe a healthy client")

	// The subscription must still be usable once a sendable event comes.
	mock.failSends(nil)
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(2), mock.streamCount.Load(),
		"the surviving watcher must keep receiving later events")
}

// TestBroadcast_TerminalKeepsWatcherWhenChannelRejectsOneMessage is the
// terminal twin: a single oversized frame must not deafen the tab.
func TestBroadcast_TerminalKeepsWatcherWhenChannelRejectsOneMessage(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	mock.failSends(fmt.Errorf("message too large: 99 > 10: %w", channel.ErrMessageRejected))

	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)
	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))

	assert.Equal(t, 1, m.terminals.count("term-1"),
		"a rejected frame must not unsubscribe a healthy terminal watcher")
}

// TestWatcher_ReSubscribeAfterInvalidate pins that a channel that lost
// its watcher to a SendStream failure can re-register on the same
// agent and receive subsequent broadcasts. Without this the registry
// slot would stay stuck closed and reconnect would silently keep
// missing events.
func TestWatcher_ReSubscribeAfterInvalidate(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()

	// First registration: send fails, watcher gets dropped.
	mockDead := newTestWatcher("ch-1")
	mockDead.failSends(errors.New("transport gone"))
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mockDead)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, 0, m.agents.count("agent-1"), "precondition: dead watcher should be dropped")

	// Re-subscribe on the same channel ID with a fresh sender.
	mockAlive := newTestWatcher("ch-1")
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mockAlive)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mockAlive.streamCount.Load(), "re-subscribed watcher should receive broadcasts")
}

// TestWatcher_InvalidateScopedToEntity pins the chosen semantic that a
// SendStream failure invalidates the watcher only for the failing
// entity, leaving the same channel's other-entity registrations intact
// AND functional. A future "drop the whole channel on first failure"
// change would surface here as a test failure rather than a behavior
// shift.
//
// The scope is deliberate: a send error is not necessarily channel-wide
// (see channel.ErrMessageRejected), so unsubscribing everything would
// punish a healthy client for one bad entity.
func TestWatcher_InvalidateScopedToEntity(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-multi")
	mock.failSends(errors.New("transport gone"))

	m.agents.setWatches("ch-multi", []watchEntry{{id: "agent-1"}, {id: "agent-2"}}, mock)

	// First send to agent-1 fails — should drop the agent-1 registration
	// but leave agent-2's intact (same channel, same sender).
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, 0, m.agents.count("agent-1"), "agent-1 watcher should be dropped after its send failed")
	assert.Equal(t, 1, m.agents.count("agent-2"), "agent-2 watcher should remain registered")

	// With the transient error cleared, agent-2 broadcasts must reach
	// the surviving watcher — proving the registration isn't merely
	// present but still functional.
	mock.failSends(nil)
	beforeAgent2 := mock.streamCount.Load()
	m.BroadcastAgentEvent("agent-2", testAgentEvent("agent-2"))
	assert.Equal(t, beforeAgent2+1, mock.streamCount.Load(), "agent-2 broadcast should reach the surviving watcher")
}

// TestWatcher_AnotherChannelRegisteringDoesNotDisarmTheSweep pins that
// generations are per registration, not per registry-wide counter
// reading: a DIFFERENT channel subscribing mid-broadcast bumps nextGen,
// which must not make the failing channel's snapshot look stale.
//
// This is the surviving half of the defect that motivated the rewrite.
// The generation used to live on the caller-supplied watcher object,
// which WatchEvents registered under every requested entity, so each
// registration re-stamped the ones before it; the sweep then compared a
// stale snapshot against a bumped generation, concluded the failure
// belonged to a superseded registration, and left a genuinely dead one
// in place to fail again on every later event.
func TestWatcher_AnotherChannelRegisteringDoesNotDisarmTheSweep(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	mock.failSends(errors.New("transport gone"))
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)

	// Subscribe the other channel from inside the (unlocked) send loop so
	// the interleaving is deterministic rather than timing-dependent.
	other := newTestWatcher("ch-2")
	registerOther := func() {
		m.agents.setWatches("ch-2", []watchEntry{{id: "agent-1"}}, other)
	}
	mock.onSend.Store(&registerOther)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	mock.onSend.Store(nil)

	assert.Equal(t, []string{"ch-2"}, m.agents.channelIDs("agent-1"),
		"the dead channel must be retired even though another channel subscribed mid-broadcast")
}

// TestWatcher_TerminalRegistrationDoesNotDisarmTheAgentSweep is the
// cross-registry twin, and models the real handler shape: a watchSession
// calls SetAgentWatchesForSession and ApplyTerminalWatchesForSession
// separately, so an agent broadcast can land between the two. The terminal
// call must not perturb the agent registration's generation.
func TestWatcher_TerminalRegistrationDoesNotDisarmTheAgentSweep(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	mock.failSends(errors.New("transport gone"))
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)

	registerTerminal := func() {
		m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)
	}
	mock.onSend.Store(&registerTerminal)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	mock.onSend.Store(nil)

	assert.Equal(t, 0, m.agents.count("agent-1"),
		"a terminal registration must not disarm the agent sweep")
	assert.Equal(t, 1, m.terminals.count("term-1"),
		"the terminal registration must survive")
}

func TestUnwatchAll_PreservesOtherChannels(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock1 := newTestWatcher("ch-1")
	mock2 := newTestWatcher("ch-2")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock1)
	m.agents.setWatches("ch-2", []watchEntry{{id: "agent-1"}}, mock2)
	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock1)
	m.terminals.setWatches("ch-2", []watchEntry{{id: "term-1"}}, mock2)

	// Unwatch only ch-1.
	m.UnwatchAll("ch-1")

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	m.BroadcastTerminalEvent("term-1", testTerminalEvent("term-1", []byte("a")))

	assert.Equal(t, int64(0), mock1.streamCount.Load(), "ch-1: expected 0 broadcasts")
	assert.Equal(t, int64(2), mock2.streamCount.Load(), "ch-2: expected 2 broadcasts (agent+terminal)")
}

// TestWatcher_ResubscribeDuringBroadcastDoesNotRaceSender pins that the
// broadcast send loop never reads a registration's sender while a
// re-subscribe is replacing it. broadcast must run its sends OUTSIDE the
// registry lock (a SendStream can block on the transport, and the
// dead-watcher sweep afterwards takes the write lock), so the sender it
// uses has to be snapshotted under the read lock rather than read off
// the stored registration.
//
// sender is an interface -- two words, type descriptor plus data
// pointer -- so an unsynchronised read concurrent with a re-registration
// can tear and pair one implementation's type with another's pointer.
// Runs under -race, which is what actually catches the unsynchronised
// access; without -race this exercises the re-subscribe path and asserts
// every broadcast still lands somewhere.
func TestWatcher_ResubscribeDuringBroadcastDoesNotRaceSender(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	firstMock := newTestWatcher("ch-race")
	m.agents.setWatches("ch-race", []watchEntry{{id: "agent-race"}}, firstMock)

	const rounds = 200
	event := testAgentEvent("agent-race")

	// Each re-subscribe installs a DISTINCT mock, so a torn interface read
	// would pair one mock's type word with another's data pointer.
	mocks := make([]*mockResponseWriter, 0, rounds)
	resubscribed := make(chan struct{})
	go func() {
		defer close(resubscribed)
		for range rounds {
			nextMock := newTestWatcher("ch-race")
			mocks = append(mocks, nextMock)
			m.agents.setWatches("ch-race", []watchEntry{{id: "agent-race"}}, nextMock)
		}
	}()

	for range rounds {
		m.BroadcastAgentEvent("agent-race", event)
	}
	<-resubscribed

	delivered := firstMock.streamCount.Load()
	for _, mock := range mocks {
		delivered += mock.streamCount.Load()
	}
	assert.Equal(t, int64(rounds), delivered,
		"every broadcast must reach exactly one of the senders registered for the channel")
}

// TestWatcher_FailedSendDoesNotDropAFresherResubscribe pins that a
// SendStream failure retires only the registration that actually
// failed. The send loop runs unlocked, so a client that reconnects
// mid-broadcast can install a fresh sender between the snapshot and
// the send; the old sender's failure must not then unregister the new,
// live one. Dropping by channel ID alone did exactly that, leaving a
// just-reconnected client silently receiving nothing until it
// subscribed again.
//
// The re-subscribe is driven from inside SendStream so the
// interleaving is deterministic rather than timing-dependent.
func TestWatcher_FailedSendDoesNotDropAFresherResubscribe(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	staleMock := newTestWatcher("ch-1")
	staleMock.failSends(errors.New("transport gone"))
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, staleMock)

	freshMock := newTestWatcher("ch-1")
	resubscribe := func() {
		m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, freshMock)
	}
	staleMock.onSend.Store(&resubscribe)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, 1, m.agents.count("agent-1"),
		"the re-subscribed watcher must survive the stale sender's failure")

	// The surviving registration must be the FRESH one and still usable.
	staleMock.onSend.Store(nil)
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), freshMock.streamCount.Load(),
		"broadcasts after the failure must reach the re-subscribed sender")
	assert.Equal(t, int64(1), staleMock.streamCount.Load(),
		"the stale sender must not receive further broadcasts")
}

// TestWatcher_StaleFailureDoesNotDropAReusedChannelID pins that a
// generation is never reused, so a broadcast still in flight cannot
// retire a registration created after its own snapshot was taken.
//
// The interleaving: a broadcast snapshots a dying watcher, and while its
// (unlocked) send is running the channel is torn down and re-subscribed
// under the SAME channel ID. The sweep that follows must recognise the
// new registration as a different one and leave it alone. A counter that
// restarted per subscriber would collide with the stale snapshot;
// minting generations from the registry cannot.
func TestWatcher_StaleFailureDoesNotDropAReusedChannelID(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	staleMock := newTestWatcher("ch-1")
	staleMock.failSends(errors.New("transport gone"))
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, staleMock)

	freshMock := newTestWatcher("ch-1")
	teardownAndResubscribe := func() {
		m.UnwatchAll("ch-1")
		m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, freshMock)
	}
	staleMock.onSend.Store(&teardownAndResubscribe)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, 1, m.agents.count("agent-1"),
		"a registration created after the broadcast's snapshot must survive that broadcast's failure")

	staleMock.onSend.Store(nil)
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), freshMock.streamCount.Load(),
		"the re-subscribed sender must still receive broadcasts")
}

// TestBroadcast_DropsEverySimultaneouslyFailingWatcher pins the
// multi-failure path through retire: one sweep retires every channel
// that failed in the same broadcast, and leaves the survivors
// registered. TestBroadcast_DropsOnlyDeadWatcher covers the
// single-failure case; this one exercises the sweep with more than one
// entry, which is where a per-channel lookup could drop too few or too
// many.
func TestBroadcast_DropsEverySimultaneouslyFailingWatcher(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mockDeadA := newTestWatcher("ch-dead-a")
	mockDeadB := newTestWatcher("ch-dead-b")
	mockLive := newTestWatcher("ch-live")
	mockDeadA.failSends(errors.New("transport gone"))
	mockDeadB.failSends(errors.New("peer dropped"))

	m.agents.setWatches("ch-dead-a", []watchEntry{{id: "agent-1"}}, mockDeadA)
	m.agents.setWatches("ch-live", []watchEntry{{id: "agent-1"}}, mockLive)
	m.agents.setWatches("ch-dead-b", []watchEntry{{id: "agent-1"}}, mockDeadB)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.Equal(t, []string{"ch-live"}, m.agents.channelIDs("agent-1"),
		"both failing channels must be retired in the same sweep, and only those")

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mockDeadA.streamCount.Load(), "ch-dead-a must not be sent to again")
	assert.Equal(t, int64(1), mockDeadB.streamCount.Load(), "ch-dead-b must not be sent to again")
	assert.Equal(t, int64(2), mockLive.streamCount.Load(), "the live channel keeps receiving")
}

// TestRetire_RemovesTheEntityEntryWhenItEmpties pins that retiring the
// last watcher for an entity deletes the entity's entry rather than
// leaving an empty inner map behind, so a long-lived worker doesn't
// accumulate one entry per entity it ever broadcast to.
func TestRetire_RemovesTheEntityEntryWhenItEmpties(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	mock.failSends(errors.New("transport gone"))
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))

	assert.False(t, m.agents.hasEntity("agent-1"),
		"the entity entry must be deleted once its last watcher is retired")
}

// TestUnwatchAll_RemovesTheEntityEntryWhenItEmpties is the UnwatchAll
// twin of the test above.
func TestUnwatchAll_RemovesTheEntityEntryWhenItEmpties(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)
	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)

	m.UnwatchAll("ch-1")

	assert.False(t, m.agents.hasEntity("agent-1"),
		"the agent entry must be deleted once its last watcher leaves")
	assert.False(t, m.terminals.hasEntity("term-1"),
		"the terminal entry must be deleted once its last watcher leaves")
}

// TestSetAgentWatches_DropsEntitiesTheNewRequestOmits pins that a
// WatchEvents request states the channel's whole current interest, not
// an increment. Nothing else can retire the omitted entity: closing a
// stream is client-local and produces no frame the worker sees, so an
// additive registry kept shipping events for a tab nobody was listening
// to until the channel itself closed.
func TestSetAgentWatches_DropsEntitiesTheNewRequestOmits(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}, {id: "agent-2"}}, mock)
	require.Equal(t, 1, m.agents.count("agent-2"), "precondition: both agents watched")

	// The tab for agent-2 closed; the client re-issues with the rest.
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)

	assert.Equal(t, 0, m.agents.count("agent-2"), "the omitted agent must be unsubscribed")
	m.BroadcastAgentEvent("agent-2", testAgentEvent("agent-2"))
	assert.Equal(t, int64(0), mock.streamCount.Load(), "the omitted agent must not broadcast")

	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mock.streamCount.Load(), "the retained agent must still broadcast")
}

// TestSetTerminalWatches_DropsEntitiesTheNewRequestOmits is the terminal
// twin of the test above.
func TestSetTerminalWatches_DropsEntitiesTheNewRequestOmits(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}, {id: "term-2"}}, mock)
	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)

	assert.Equal(t, 0, m.terminals.count("term-2"), "the omitted terminal must be unsubscribed")
	assert.Equal(t, 1, m.terminals.count("term-1"), "the retained terminal stays")
}

// TestSetAgentWatches_LeavesOtherChannelsAlone pins that the prune is
// scoped to the calling channel: one client narrowing its tab set must
// not unsubscribe a different client watching the same agent.
func TestSetAgentWatches_LeavesOtherChannelsAlone(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mine := newTestWatcher("ch-1")
	theirs := newTestWatcher("ch-2")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}, {id: "agent-2"}}, mine)
	m.agents.setWatches("ch-2", []watchEntry{{id: "agent-2"}}, theirs)

	// ch-1 drops agent-2; ch-2 still wants it.
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mine)

	assert.Equal(t, []string{"ch-2"}, m.agents.channelIDs("agent-2"),
		"pruning one channel must not disturb another channel's subscription")

	m.BroadcastAgentEvent("agent-2", testAgentEvent("agent-2"))
	assert.Equal(t, int64(1), theirs.streamCount.Load(), "the other channel still receives")
	assert.Equal(t, int64(0), mine.streamCount.Load(), "the pruned channel does not")
}

// TestSetAgentWatches_EmptySetUnsubscribesEverything covers the boundary
// the prune loop makes reachable: a request naming no agents at all.
func TestSetAgentWatches_EmptySetUnsubscribesEverything(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}, {id: "agent-2"}}, mock)
	m.agents.setWatches("ch-1", nil, mock)

	assert.False(t, m.agents.hasEntity("agent-1"), "agent-1 entry must be gone")
	assert.False(t, m.agents.hasEntity("agent-2"), "agent-2 entry must be gone")
}

// TestSetAgentWatches_RepeatedIDRegistersOnce pins that a request naming
// the same agent twice yields one registration, not a duplicate that a
// later sweep would have to reconcile.
func TestSetAgentWatches_RepeatedIDRegistersOnce(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}, {id: "agent-1"}}, mock)

	assert.Equal(t, 1, m.agents.count("agent-1"))
	m.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	assert.Equal(t, int64(1), mock.streamCount.Load(), "one registration, one send")
}

// TestSetAgentWatches_SecondStreamOnSameChannelReplacesTheFirst pins the
// consequence of the invariant setWatches documents -- one live
// WatchEvents stream per channel id.
//
// It is a client-side discipline the registry cannot enforce, so this
// records what happens when it is broken: the second subscriber's set
// wins outright and the first is deafened on anything it uniquely held,
// with no error to either side. That is why a pooled cross-worker channel
// must not be shared by two subscriptions.
func TestSetAgentWatches_SecondStreamOnSameChannelReplacesTheFirst(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	firstStream := newTestWatcher("ch-1")
	secondStream := newTestWatcher("ch-1")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, firstStream)
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-2"}}, secondStream)

	assert.False(t, m.agents.hasEntity("agent-1"),
		"the first stream's exclusive subscription is dropped, silently")
	m.BroadcastAgentEvent("agent-2", testAgentEvent("agent-2"))
	assert.Equal(t, int64(0), firstStream.streamCount.Load())
	assert.Equal(t, int64(1), secondStream.streamCount.Load())
}

// deadTransportWriter fails every SendStream with a transport-level
// error, and counts the attempts. The error is deliberately NOT
// channel.ErrMessageRejected: that sentinel means "this one message was
// refused", which a replay must survive rather than abandon.
type deadTransportWriter struct {
	mockResponseWriter
}

func newDeadTransportWriter(channelID string) *deadTransportWriter {
	w := &deadTransportWriter{mockResponseWriter{channelID: channelID}}
	w.failSends(errors.New("stream closed"))
	return w
}

// TestReplaySink_StopsSendingOnceTheTransportDies pins the abort the
// catch-up burst never had.
//
// A page refresh replays a CatchUpStart, a page of messages, a todo
// refresh, a status, every pending control request and a CatchUpComplete
// per agent. Every one of those discarded its send error, so a client
// that dropped at the start of the burst still had the worker marshal,
// encrypt and hand the whole thing to a transport that was already gone.
func TestReplaySink_StopsSendingOnceTheTransportDies(t *testing.T) {
	t.Parallel()

	w := newDeadTransportWriter("ch-1")
	retired := 0
	sink := newReplaySink(w, 0, func() { retired++ }, nil)

	for range 10 {
		sink.send(&leapmuxv1.WatchEventsResponse{
			Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: testAgentEvent("agent-1")},
		})
	}

	assert.Equal(t, int64(1), w.streamCount.Load(),
		"the first failure must latch; the other nine sends never reach the transport")
	assert.False(t, sink.alive(), "and the sink reports the burst should be abandoned")
	assert.Equal(t, 1, retired)
}

// TestReplaySink_StopsOnceItsSessionNoLongerServesTheStream pins the check of
// the session. The channel sends a frame on a stream that the client
// cancelled, so a replay must stop by itself once its session is cancelled or
// replaced. An ended session is no failure of the replay, so the sink retires
// nothing.
func TestReplaySink_StopsOnceItsSessionNoLongerServesTheStream(t *testing.T) {
	t.Parallel()

	w := newTestWatcher("ch-1")
	retired := 0
	serving := true
	sink := newReplaySink(w, 0, func() { retired++ }, func() bool { return serving })
	event := &leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: testAgentEvent("agent-1")},
	}

	sink.send(event)
	require.True(t, sink.alive())
	serving = false
	for range 3 {
		sink.send(event)
	}

	assert.Equal(t, int64(1), w.streamCount.Load(), "no send may follow the end of the session")
	assert.False(t, sink.alive())
	assert.Zero(t, retired)
}

// TestReplaySink_KeepsGoingWhenOneMessageIsRejected pins the other side.
// An oversized event is the channel refusing ONE message on a healthy
// stream; abandoning the rest of a page refresh over it would lose every
// later message for no reason.
func TestReplaySink_KeepsGoingWhenOneMessageIsRejected(t *testing.T) {
	t.Parallel()

	w := newTestWatcher("ch-1")
	w.failSends(fmt.Errorf("message too large: %w", channel.ErrMessageRejected))
	retired := 0
	sink := newReplaySink(w, 0, func() { retired++ }, nil)

	for range 5 {
		sink.send(&leapmuxv1.WatchEventsResponse{
			Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: testAgentEvent("agent-1")},
		})
	}

	assert.Equal(t, int64(5), w.streamCount.Load(),
		"a per-message rejection must not abandon the replay")
	assert.True(t, sink.alive())
	assert.Zero(t, retired)
}

func TestReplaySinkRetiresBeforePreparationError(t *testing.T) {
	t.Parallel()
	base := newTestWriter()
	retired := 0
	var sink *replaySink
	writer := &replayIdentityWriter{testResponseWriter: base, onError: func() {
		assert.Equal(t, 1, retired)
		assert.False(t, sink.alive())
		sink.fail(errors.New("reentrant failure"))
	}}
	sink = newReplaySink(writer, 0, func() {
		retired++
		assert.False(t, sink.alive(), "failure is latched before the callback")
		sink.send(&leapmuxv1.WatchEventsResponse{})
	}, nil)
	sink.fail(nil)
	assert.Zero(t, retired)
	assert.True(t, sink.alive())
	sink.fail(errors.New("projection failed"))
	sink.fail(errors.New("duplicate failure"))
	assert.Equal(t, 1, retired)
	require.Len(t, base.rejections(), 1, "the failure must reach the client once")
}

// TestTransportDead_ClassifiesEachFailureKind pins the one place two
// callers agree on what a send error means. broadcast uses it to decide
// whether to retire a subscription; the replay sink uses it to decide
// whether to abandon a catch-up burst. Getting either wrong is silent:
// too eager deafens a live client, too lax keeps shipping into the void.
// broadcast reports its OWN line for a send failure that boundSender.SendStream
// has already logged. When that line was an unconditional Warn, one disconnect
// cost one WARN per open watcher -- the same per-stream noise the level
// classification exists to remove, just under different message text.
//
// The two halves are asserted together because the fix is not "log less": a
// transport error on a LIVE connection is still a fault worth warning about,
// and transportDead answers true for BOTH, which is why the level has to come
// from the teardown classifier instead.
func TestBroadcast_ReportsATornDownTransportAtDebugAndARealFaultAtWarn(t *testing.T) {
	t.Run("teardown", func(t *testing.T) {
		logs := testutil.CaptureDefaultLogger(t)
		r := newWatcherRegistry()
		w := &mockResponseWriter{channelID: "ch-1"}
		w.failSends(fmt.Errorf("send channel message: %w", channel.ErrTransportGone))
		r.setWatches("ch-1", []watchEntry{{id: "e-1"}}, w)

		r.broadcast("e-1", &leapmuxv1.WatchEventsResponse{}, classContent, nil)

		assert.Contains(t, logs.String(), "broadcast: SendStream failed")
		assert.NotContains(t, logs.String(), "level=WARN",
			"a disconnect must not cost one warning per open watcher")
	})

	t.Run("real fault", func(t *testing.T) {
		logs := testutil.CaptureDefaultLogger(t)
		r := newWatcherRegistry()
		w := &mockResponseWriter{channelID: "ch-1"}
		w.failSends(fmt.Errorf("write: connection reset"))
		r.setWatches("ch-1", []watchEntry{{id: "e-1"}}, w)

		r.broadcast("e-1", &leapmuxv1.WatchEventsResponse{}, classContent, nil)

		assert.Contains(t, logs.String(), "level=WARN",
			"a transport error on a live connection is still a fault")
	})
}

func TestTransportDead_ClassifiesEachFailureKind(t *testing.T) {
	t.Parallel()

	assert.False(t, transportDead(nil), "a successful send is not a dead transport")
	assert.False(t, transportDead(fmt.Errorf("too large: %w", channel.ErrMessageRejected)),
		"a refused message leaves the channel healthy")
	assert.False(t, transportDead(fmt.Errorf("bad envelope: %w", errEventNotMarshalable)),
		"an unencodable envelope never reached the transport")
	assert.True(t, transportDead(fmt.Errorf("send channel message: %w", channel.ErrTransportGone)),
		"a gone Hub connection is the commonest way a subscription ends")
	assert.True(t, transportDead(errors.New("stream closed")),
		"anything else means further sends are pointless")
}

// TestReplaySink_KeepsGoingWhenOneEventCannotBeMarshalled pins that a
// defect in one envelope costs that event and nothing more. Latching on
// it would drop the message page, the status and the control requests
// queued behind it, for a failure the client had no part in.
//
// The unencodable event is real, not simulated: proto3 string fields
// must hold valid UTF-8, so an agent id carrying a lone continuation
// byte fails proto.Marshal before anything reaches the transport.
func TestReplaySink_KeepsGoingWhenOneEventCannotBeMarshalled(t *testing.T) {
	t.Parallel()

	w := newTestWatcher("ch-1")
	retired := 0
	sink := newReplaySink(w, 0, func() { retired++ }, nil)

	unencodable := &leapmuxv1.AgentEvent{
		AgentId: string([]byte{0x80}),
		Event: &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{
			Id:  "msg-bad",
			Seq: 1,
		}},
	}
	require.Error(t, broadcastWatchEvent(w, &leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: unencodable},
	}), "precondition: this envelope really is unencodable")
	before := w.streamCount.Load()

	sink.send(&leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: unencodable},
	})
	assert.True(t, sink.alive(), "an unencodable event must not abandon the burst")
	assert.Equal(t, before, w.streamCount.Load(), "and must not reach the transport")

	sink.send(&leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: testAgentEvent("agent-1")},
	})
	assert.Equal(t, before+1, w.streamCount.Load(), "the next event still goes out")
	assert.Zero(t, retired)
}

// TestRetire_DoesNotCleanUpAfterAnyoneElse pins the SCOPE of retire's
// entity-entry cleanup: it removes the entry only when its own work
// emptied the map.
//
// The empty-but-present map below is MANUFACTURED -- no production path
// leaves one, because setWatches, unwatchAll and retire all prune on
// empty. That is exactly the point. Unguarded, the cleanup read as "delete
// whenever the map happens to be empty", which was correct only by
// agreement among three call sites and visible at none of them; gated on
// having dropped something, retire cleans up after itself and nothing
// else, so the next path that stops pruning cannot silently recruit this
// one to cover for it.
func TestRetire_DoesNotCleanUpAfterAnyoneElse(t *testing.T) {
	t.Parallel()

	r := newWatcherRegistry()
	r.mu.Lock()
	r.byEntity["e-1"] = map[string]registration{}
	r.mu.Unlock()

	// A failure that matches nothing, so retire drops nothing.
	r.retire([]registration{{entityID: "e-1", channelID: "ch-gone", gen: 99}})

	assert.True(t, r.hasEntity("e-1"),
		"retire must not remove an entry it did not empty")
}

// TestBroadcast_ReregisterChangesDelivery verifies that unwatching stops
// delivery, re-watching restores it with a single registration, and dropping
// the entity from setWatches silences subsequent broadcasts.
func TestBroadcast_ReregisterChangesDelivery(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")

	m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
		AgentId: "agent-1",
		Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Seq: 1}},
	})
	assert.Equal(t, int64(0), mock.streamCount.Load(), "unwatched channel receives no content")

	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)
	assert.Equal(t, 1, m.agents.count("agent-1"))

	m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
		AgentId: "agent-1",
		Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Seq: 2}},
	})
	assert.Equal(t, int64(1), mock.streamCount.Load(), "FULL receives content once registered")

	m.agents.setWatches("ch-1", nil, mock)
	m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
		AgentId: "agent-1",
		Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Seq: 3}},
	})
	assert.Equal(t, int64(1), mock.streamCount.Load(), "unwatched channel again skips content")
}

func TestBroadcast_ContentSkipsWithoutWatcher(t *testing.T) {
	t.Parallel()

	t.Run("empty audience skips content", func(t *testing.T) {
		t.Parallel()
		m := NewWatcherManager()
		// No registration at all — broadcast must be a quiet no-op.
		m.BroadcastTerminalEvent("term-1", &leapmuxv1.TerminalEvent{
			TerminalId: "term-1",
			Event:      &leapmuxv1.TerminalEvent_Data{Data: &leapmuxv1.TerminalData{Data: []byte("x")}},
		})
	})

	t.Run("registered audience delivers content to every FULL watcher", func(t *testing.T) {
		t.Parallel()
		m := NewWatcherManager()
		first := newTestWatcher("ch-first")
		second := newTestWatcher("ch-second")
		m.agents.setWatches("ch-first", []watchEntry{{id: "agent-1"}}, first)
		m.agents.setWatches("ch-second", []watchEntry{{id: "agent-1"}}, second)
		m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
			AgentId: "agent-1",
			Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Seq: 1}},
		})
		assert.Equal(t, int64(1), first.streamCount.Load())
		assert.Equal(t, int64(1), second.streamCount.Load())
	})
}

type payloadCountingWriter struct {
	mockResponseWriter
	payloadBytes atomic.Int64
}

func (m *payloadCountingWriter) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	m.payloadBytes.Add(int64(len(msg.GetPayload())))
	return m.mockResponseWriter.SendStream(ctx, msg)
}

func TestBroadcast_LazyMarshalSkipsWhenNoMatchingWatcher(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := &payloadCountingWriter{mockResponseWriter: *newTestWatcher("ch-1")}

	// Geometry opt-out watcher must not receive or force marshalling for ScreenGeometry.
	m.terminals.setWatches("ch-1", []watchEntry{{id: "term-1", geometry: false}}, mock)
	m.BroadcastTerminalEvent("term-1", &leapmuxv1.TerminalEvent{
		TerminalId: "term-1",
		Event: &leapmuxv1.TerminalEvent_ScreenGeometry{
			ScreenGeometry: &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 1, Cols: 80, Rows: 24},
		},
	})

	assert.Equal(t, int64(0), mock.streamCount.Load())
	assert.Equal(t, int64(0), mock.payloadBytes.Load(), "geometry broadcast must not send when no opted-in watcher exists")
}

func TestAgentEventOneofContainsOnlyFullWatchEvents(t *testing.T) {
	t.Parallel()

	wantFullOnly := map[string]bool{
		"agent_message":            true,
		"catch_up_start":           true,
		"catch_up_complete":        true,
		"todos_changed":            true,
		"background_tasks_changed": true,
		"input_queue_changed":      true,
		"messages_retracted":       true,
		"option_groups_changed":    true,
		"initial_page":             true,
		"initial_replay_failed":    true,
		"todos_part":               true,
		"background_tasks_part":    true,
	}

	msg := &leapmuxv1.AgentEvent{}
	desc := msg.ProtoReflect().Descriptor().Oneofs().ByName("event")
	require.NotNil(t, desc)
	seen := make(map[string]bool, desc.Fields().Len())
	for i := 0; i < desc.Fields().Len(); i++ {
		name := string(desc.Fields().Get(i).Name())
		seen[name] = true
		assert.Truef(t, wantFullOnly[name], "unexpected AgentEvent oneof field %q on FULL-only WatchEvents", name)
	}
	assert.Equal(t, wantFullOnly, seen)
}

func TestBroadcast_InputQueueChangedReachesFullWatcher(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	unwatched := newTestWatcher("ch-1")

	queueEvent := func() *leapmuxv1.AgentEvent {
		return &leapmuxv1.AgentEvent{
			AgentId: "agent-1",
			Event: &leapmuxv1.AgentEvent_InputQueueChanged{
				InputQueueChanged: &leapmuxv1.AgentInputQueueChanged{Snapshot: &leapmuxv1.AgentInputQueueSnapshot{}},
			},
		}
	}
	m.BroadcastAgentEvent("agent-1", queueEvent())
	assert.Equal(t, int64(0), unwatched.streamCount.Load())

	full := newTestWatcher("ch-2")
	m.agents.setWatches("ch-2", []watchEntry{{id: "agent-1"}}, full)
	m.BroadcastAgentEvent("agent-1", queueEvent())
	assert.Equal(t, int64(1), full.streamCount.Load(), "a FULL watcher reads the queue snapshot")
	assert.Equal(t, int64(0), unwatched.streamCount.Load())
}

func TestBroadcast_TodosChangedReachesFullWatcher(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	mock := newTestWatcher("ch-1")
	m.agents.setWatches("ch-1", []watchEntry{{id: "agent-1"}}, mock)

	m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
		AgentId: "agent-1",
		Event: &leapmuxv1.AgentEvent_TodosChanged{
			TodosChanged: &leapmuxv1.AgentTodoSnapshot{},
		},
	})
	assert.Equal(t, int64(1), mock.streamCount.Load())
}

func TestSetWatches_AddsAndRemovesTheEntity(t *testing.T) {
	t.Parallel()

	r := newWatcherRegistry()
	mock := newTestWatcher("ch-1")
	assert.False(t, r.hasEntity("term-1"))

	r.setWatches("ch-1", []watchEntry{{id: "term-1"}}, mock)
	assert.True(t, r.hasEntity("term-1"))

	r.setWatches("ch-1", nil, mock)
	assert.False(t, r.hasEntity("term-1"))
}

func TestEventClassCoversEveryTerminalOneofCase(t *testing.T) {
	t.Parallel()

	msg := &leapmuxv1.TerminalEvent{}
	desc := msg.ProtoReflect().Descriptor().Oneofs().ByName("event")
	require.NotNil(t, desc)
	for i := 0; i < desc.Fields().Len(); i++ {
		field := desc.Fields().Get(i)
		t.Run(string(field.Name()), func(t *testing.T) {
			ev := &leapmuxv1.TerminalEvent{}
			ev.ProtoReflect().Set(field, ev.ProtoReflect().NewField(field))
			_ = terminalEventClass(ev)
		})
	}
}

func TestTerminalGeometryRequiresAnOptInWatch(t *testing.T) {
	t.Parallel()
	registry := newWatcherRegistry()
	legacy, geometry := newTestWriter(), newTestWriter()
	registry.setWatches("legacy", []watchEntry{{id: "terminal"}}, legacy)
	registry.setWatches("geometry", []watchEntry{{id: "terminal", geometry: true}}, geometry)
	event := &leapmuxv1.TerminalEvent{TerminalId: "terminal", Event: &leapmuxv1.TerminalEvent_ScreenGeometry{
		ScreenGeometry: &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 2, Cols: 12, Rows: 2},
	}}
	registry.broadcast("terminal", &leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_TerminalEvent{TerminalEvent: event},
	}, terminalEventClass(event), nil)
	assert.Empty(t, legacy.streamsSnapshot())
	require.Len(t, geometry.streamsSnapshot(), 1)
}

func TestRetire_DropsTheEntityOnceItsLastWatcherGoes(t *testing.T) {
	t.Parallel()

	r := newWatcherRegistry()
	w := newTestWatcher("ch-1")
	r.setWatches("ch-1", []watchEntry{{id: "e-1"}}, w)

	live := r.snapshot("e-1")
	require.Len(t, live, 1)
	r.retire(live)

	assert.Equal(t, 0, r.count("e-1"))
	assert.False(t, r.hasEntity("e-1"),
		"the entity entry goes with its last registration")
}

func TestBroadcast_IncludeReplyTextIsolationAndConcurrency(t *testing.T) {
	t.Parallel()

	decodeMessages := func(w *testResponseWriter) []*leapmuxv1.AgentChatMessage {
		var out []*leapmuxv1.AgentChatMessage
		for _, frame := range w.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			require.NoError(t, proto.Unmarshal(frame.GetPayload(), &resp))
			if msg := resp.GetAgentEvent().GetAgentMessage(); msg != nil {
				out = append(out, msg)
			}
		}
		return out
	}

	t.Run("resolves once per broadcast, isolates watchers, and never mutates input", func(t *testing.T) {
		t.Parallel()

		m := NewWatcherManager()
		var resolveCalls atomic.Int64
		m.resolveReplyText = func(msg *leapmuxv1.AgentChatMessage) *string {
			resolveCalls.Add(1)
			if msg.GetId() == "no-reply" {
				return nil
			}
			return new("resolved:" + msg.GetId())
		}

		watcherA := &testResponseWriter{channelID: "ch-a"}
		watcherB := &testResponseWriter{channelID: "ch-b"}
		watcherC := &testResponseWriter{channelID: "ch-c"}
		m.agents.setWatches("ch-a", []watchEntry{{id: "agent-1", includeReplyText: true}}, watcherA)
		m.agents.setWatches("ch-b", []watchEntry{{id: "agent-1", includeReplyText: false}}, watcherB)
		m.agents.setWatches("ch-c", []watchEntry{{id: "agent-1", includeReplyText: true}}, watcherC)

		origEvent := &leapmuxv1.AgentEvent{
			AgentId: "agent-1",
			Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Id: "m-1", Seq: 1}},
		}
		m.BroadcastAgentEvent("agent-1", origEvent)

		assert.Equal(t, int64(1), resolveCalls.Load(), "resolveReplyText must run once across multiple opted-in watchers")
		assert.Nil(t, origEvent.GetAgentMessage().ReplyText, "broadcast must never mutate the caller's event")

		msgsA := decodeMessages(watcherA)
		msgsB := decodeMessages(watcherB)
		msgsC := decodeMessages(watcherC)
		require.Len(t, msgsA, 1)
		require.Len(t, msgsB, 1)
		require.Len(t, msgsC, 1)
		require.NotNil(t, msgsA[0].ReplyText)
		assert.Equal(t, "resolved:m-1", msgsA[0].GetReplyText())
		assert.Nil(t, msgsB[0].ReplyText, "watcher with include_reply_text=false must receive nil ReplyText")
		require.NotNil(t, msgsC[0].ReplyText)
		assert.Equal(t, "resolved:m-1", msgsC[0].GetReplyText())

		// When resolver returns nil, both opted-in watchers still receive the base payload and resolver runs once.
		m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
			AgentId: "agent-1",
			Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Id: "no-reply", Seq: 2}},
		})
		assert.Equal(t, int64(2), resolveCalls.Load())
		msgsA = decodeMessages(watcherA)
		require.Len(t, msgsA, 2)
		assert.Nil(t, msgsA[1].ReplyText)

		// When no watcher opts in, resolveReplyText is skipped altogether.
		m.UnwatchAll("ch-a")
		m.UnwatchAll("ch-c")
		m.BroadcastAgentEvent("agent-1", &leapmuxv1.AgentEvent{
			AgentId: "agent-1",
			Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Id: "m-3", Seq: 3}},
		})
		assert.Equal(t, int64(2), resolveCalls.Load(), "resolveReplyText must not run when no watcher opts in")
	})

	t.Run("concurrent broadcasts and subscription updates stay race-free and isolated", func(t *testing.T) {
		t.Parallel()

		m := NewWatcherManager()
		m.resolveReplyText = func(msg *leapmuxv1.AgentChatMessage) *string {
			return new("text:" + msg.GetId())
		}

		watcherA := &testResponseWriter{channelID: "ch-race-a"}
		watcherB := &testResponseWriter{channelID: "ch-race-b"}
		watcherToggle := &testResponseWriter{channelID: "ch-race-toggle"}
		m.agents.setWatches("ch-race-a", []watchEntry{{id: "agent-race", includeReplyText: true}}, watcherA)
		m.agents.setWatches("ch-race-b", []watchEntry{{id: "agent-race", includeReplyText: false}}, watcherB)

		const workers = 4
		const perWorker = 25
		var wg sync.WaitGroup
		wg.Go(func() {
			for i := range workers * perWorker {
				m.agents.setWatches("ch-race-toggle", []watchEntry{{
					id:               "agent-race",
					includeReplyText: i%2 == 0,
				}}, watcherToggle)
			}
		})
		for workerIdx := range workers {
			wg.Go(func() {
				for j := range perWorker {
					seq := int64(workerIdx*perWorker + j + 1)
					id := fmt.Sprintf("msg-%d-%d", workerIdx, j)
					m.BroadcastAgentEvent("agent-race", &leapmuxv1.AgentEvent{
						AgentId: "agent-race",
						Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Id: id, Seq: seq}},
					})
				}
			})
		}
		wg.Wait()

		msgsA := decodeMessages(watcherA)
		msgsB := decodeMessages(watcherB)
		require.Len(t, msgsA, workers*perWorker)
		require.Len(t, msgsB, workers*perWorker)
		for _, msg := range msgsA {
			require.NotNil(t, msg.ReplyText, "watcher A must receive ReplyText for %s", msg.GetId())
			assert.Equal(t, "text:"+msg.GetId(), msg.GetReplyText())
		}
		for _, msg := range msgsB {
			assert.Nil(t, msg.ReplyText, "watcher B must receive nil ReplyText for %s", msg.GetId())
		}
	})
}

func TestWatcher_FactPublicationDoesNotQueueOrDrainAgentEvents(t *testing.T) {
	t.Parallel()

	m := NewWatcherManager()
	var facts []string
	m.recordAgentFact = func(agentID string, _ semanticevents.AgentFactInput) {
		facts = append(facts, agentID)
	}

	w := newTestWatcher("ch-fact")
	m.agents.setWatches("ch-fact", []watchEntry{{id: "agent-1"}}, w)

	// Recording a fact without an event must neither queue a dummy item nor
	// drain an unrelated pending event on the same entity.
	m.RecordAgentFact("agent-1", semanticevents.AgentFactInput{})
	m.EnqueueAgentEventAndFact("agent-1", nil, semanticevents.AgentFactInput{})

	assert.Equal(t, []string{"agent-1", "agent-1"}, facts)
	m.agentEvents.mu.Lock()
	_, queued := m.agentEvents.queues["agent-1"]
	m.agentEvents.mu.Unlock()
	assert.False(t, queued, "fact-only publications must not create an agentEvents queue entry")

	m.EnqueueAgentEvent("agent-1", testAgentEvent("agent-1"))
	m.RecordAgentFact("agent-1", semanticevents.AgentFactInput{})
	assert.Equal(t, int64(0), w.streamCount.Load(),
		"RecordAgentFact must not drain queued WatchEvents frames")

	m.DrainAgentEvents("agent-1")
	assert.Equal(t, int64(1), w.streamCount.Load())
}

// The sidebar of a subagent tab shows the background tasks and the to-dos of its root, so the
// watcher of a subagent takes both changes of the root, and nothing else of it.
func TestBroadcast_RootStateReachesTheWatchersOfItsSubagents(t *testing.T) {
	t.Parallel()

	manager := NewWatcherManager()
	child := newTestWatcher("child-channel")
	both := newTestWatcher("split-channel")
	stranger := newTestWatcher("other-channel")
	entry := func(id, rootID string) watchEntry {
		return watchEntry{id: id, rootID: rootID, replay: agentReplayTuple{replayID: 1}}
	}
	manager.agents.setWatches(child.channelID, []watchEntry{entry("child", "root"), entry("sibling", "root")}, child)
	manager.agents.setWatches(both.channelID, []watchEntry{entry("root", ""), entry("child", "root")}, both)
	manager.agents.setWatches(stranger.channelID, []watchEntry{entry("other-child", "other-root")}, stranger)

	manager.BroadcastAgentEvent("root", &leapmuxv1.AgentEvent{AgentId: "root", Event: &leapmuxv1.AgentEvent_BackgroundTasksChanged{
		BackgroundTasksChanged: &leapmuxv1.AgentBackgroundTaskSnapshot{},
	}})
	manager.BroadcastAgentEvent("root", &leapmuxv1.AgentEvent{AgentId: "root", Event: &leapmuxv1.AgentEvent_TodosChanged{
		TodosChanged: &leapmuxv1.AgentTodoSnapshot{},
	}})
	assert.Equal(t, int64(2), child.streamCount.Load(), "one event for each change, although the channel watches two subagents")
	assert.Equal(t, int64(2), both.streamCount.Load(), "one event for each change, although the channel watches the root too")
	assert.Zero(t, stranger.streamCount.Load())

	manager.BroadcastAgentEvent("root", &leapmuxv1.AgentEvent{AgentId: "root", Event: &leapmuxv1.AgentEvent_AgentMessage{
		AgentMessage: &leapmuxv1.AgentChatMessage{Id: "m"},
	}})
	assert.Equal(t, int64(2), child.streamCount.Load(), "the transcript of the root stays with the watchers of the root")
	assert.Equal(t, int64(3), both.streamCount.Load())
}

// A dead transport that fails on a change of the root retires the subagent registration that the
// change reached through.
func TestBroadcast_RootStateFailureRetiresTheSubagentWatcher(t *testing.T) {
	t.Parallel()

	manager := NewWatcherManager()
	writer := newTestWatcher("child-channel")
	gone := channel.ErrTransportGone
	writer.sendErr.Store(&gone)
	manager.agents.setWatches(writer.channelID, []watchEntry{{id: "child", rootID: "root", replay: agentReplayTuple{replayID: 1}}}, writer)
	manager.BroadcastAgentEvent("root", &leapmuxv1.AgentEvent{AgentId: "root", Event: &leapmuxv1.AgentEvent_TodosChanged{
		TodosChanged: &leapmuxv1.AgentTodoSnapshot{},
	}})
	assert.False(t, manager.agents.hasEntity("child"))
}

type heldTerminalWriter struct {
	*testResponseWriter
	beforeData func() error
}

func (w *heldTerminalWriter) SendStream(ctx context.Context, frame *leapmuxv1.InnerStreamMessage) error {
	var resp leapmuxv1.WatchEventsResponse
	if err := proto.Unmarshal(frame.Payload, &resp); err != nil {
		return err
	}
	if resp.GetTerminalEvent().GetData() != nil {
		if err := w.beforeData(); err != nil {
			return err
		}
	}
	return w.testResponseWriter.SendStream(ctx, frame)
}

func TestWatcherTerminalDelivery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"success", "failure", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			seedTerminal(t, svc, "t")
			ctx := testutil.DeadlineContext(t)
			parked := make(chan int, 1)
			release := make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			var claimed atomic.Bool
			var sessions [2]*watchSession
			var writers [2]*heldTerminalWriter
			for i := range writers {
				w := &heldTerminalWriter{testResponseWriter: newTestWriter(), beforeData: func() error {
					if claimed.CompareAndSwap(false, true) {
						parked <- i
						<-release
						if mode == "failure" {
							return errors.New("send failed")
						}
					}
					return nil
				}}
				w.channelID = fmt.Sprint(i)
				writers[i] = w
				session := newWatchSession(ctx, svc, channel.LocalAgentCaller(userid.MustNew("user-1")), w)
				t.Cleanup(session.OnCancel)
				sessions[i] = session
				svc.Watchers.ApplyTerminalWatchesForSession(w.channelID, session.sessionID, []watchEntry{{id: "t"}}, true, w)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				svc.Watchers.BroadcastTerminalEvent("t", &leapmuxv1.TerminalEvent{TerminalId: "t", Event: &leapmuxv1.TerminalEvent_Data{Data: &leapmuxv1.TerminalData{Data: []byte("tail")}}})
			}()
			defer func() { resume(); <-done }()
			var first int
			select {
			case first = <-parked:
			case <-ctx.Done():
				t.Fatal("no data send")
			}
			other := 1 - first
			remove := &leapmuxv1.WatchEventsRequest{UpdateId: 2}
			detached := make(chan struct{})
			go func() { defer close(detached); sessions[other].apply(remove) }()
			select {
			case <-detached:
			case <-ctx.Done():
				t.Fatal("a blocked sibling prevented removal")
			}
			require.Len(t, writers[other].streamsSnapshot(), 1)
			assert.Equal(t, uint64(2), waitWatchUpdateAck(t, writers[other].testResponseWriter).GetUpdateId())
			sessions[first].apply(&leapmuxv1.WatchEventsRequest{UpdateId: 1, Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "t"}}})
			removed := make(chan struct{})
			go func() { defer close(removed); sessions[first].apply(remove) }()
			testutil.AssertEventually(t, func() bool { return svc.Watchers.terminals.count("t") == 0 }, "remove the retained subscription")
			if mode == "cancel" {
				sessions[first].OnCancel()
			} else {
				resume()
			}
			select {
			case <-removed:
			case <-ctx.Done():
				t.Fatal("removal did not finish")
			}
			resume()
			<-done
			assert.Len(t, writers[other].streamsSnapshot(), 1, "a detached recipient cannot receive the broadcast")
			var order []string
			for _, frame := range writers[first].streamsSnapshot() {
				var resp leapmuxv1.WatchEventsResponse
				require.NoError(t, proto.Unmarshal(frame.Payload, &resp))
				if resp.GetTerminalEvent().GetData() != nil {
					order = append(order, "data")
				} else {
					order = append(order, fmt.Sprint(resp.GetUpdateAck().GetUpdateId()))
				}
			}
			switch mode {
			case "success":
				assert.Equal(t, []string{"1", "data", "2"}, order)
			case "failure":
				assert.Equal(t, []string{"1", "2"}, order)
			case "cancel":
				assert.Equal(t, []string{"1", "data"}, order)
			}
		})
	}
}

func TestReplaySinkRetiresWhenTheScreenBarrierFails(t *testing.T) {
	t.Parallel()
	w := newTestWatcher("screen")
	w.failSends(channel.ErrMessageRejected)
	retired := 0
	sink := newReplaySink(w, 0, func() { retired++ }, nil)
	for range 2 {
		sink.send(&leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_TerminalEvent{
			TerminalEvent: &leapmuxv1.TerminalEvent{TerminalId: "t", Event: &leapmuxv1.TerminalEvent_Data{
				Data: &leapmuxv1.TerminalData{ReplayComplete: true},
			}},
		}})
	}
	assert.False(t, sink.alive())
	assert.Equal(t, 1, retired)
	assert.Equal(t, int64(1), w.streamCount.Load())
}
