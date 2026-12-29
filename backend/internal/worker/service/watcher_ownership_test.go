package service

import (
	"sync"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWatcherOwnershipRejectsAnUninitializedSession(t *testing.T) {
	t.Parallel()
	manager := NewWatcherManager()
	require.False(t, manager.isOwner("channel", 0))
	sender := newTestWatcher("channel")
	require.NoError(t, manager.SetAgentWatchesForSession("channel", 0, []watchEntry{{id: "agent", replay: agentReplayTuple{replayID: 1}}}, sender))
	manager.ApplyTerminalWatchesForSession("channel", 0, []watchEntry{{id: "terminal"}}, true, sender)
	require.Empty(t, manager.AgentWatchesForChannel("channel"))
	require.Empty(t, manager.TerminalWatchesForChannel("channel"))
}

// Concurrent stream replacement must leave both subscriptions on the latest session.
func TestWatcherOwnershipSurvivesConcurrentReplacement(t *testing.T) {
	t.Parallel()
	for round := range 40 {
		manager := NewWatcherManager()
		var completed sync.WaitGroup
		var latestMu sync.Mutex
		var latestID uint64
		var latest *mockResponseWriter
		start := make(chan struct{})
		for range 16 {
			completed.Go(func() {
				<-start
				var previous uint64
				for range 32 {
					if previous != 0 {
						manager.UnwatchSession("channel", previous)
					}
					sender := newTestWatcher("channel")
					id := manager.BeginSession("channel")
					latestMu.Lock()
					if id > latestID {
						latestID, latest = id, sender
					}
					latestMu.Unlock()
					assert.NoError(t, manager.SetAgentWatchesForSession("channel", id, []watchEntry{{id: "agent", replay: agentReplayTuple{replayID: id}}}, sender))
					manager.ApplyTerminalWatchesForSession("channel", id, []watchEntry{{id: "terminal"}}, true, sender)
					previous = id
				}
			})
		}
		close(start)
		completed.Wait()
		require.True(t, manager.isOwner("channel", latestID))
		manager.BroadcastAgentEvent("agent", &leapmuxv1.AgentEvent{
			AgentId: "agent",
			Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: &leapmuxv1.AgentChatMessage{Id: "msg-1", Seq: 1}},
		})
		manager.BroadcastTerminalEvent("terminal", testTerminalEvent("terminal", []byte("output")))
		require.Equal(t, int64(2), latest.streamCount.Load(), "round %d: both events must reach the latest session", round)
	}
}

func TestApplyTerminalWatches(t *testing.T) {
	t.Parallel()
	m := NewWatcherManager()
	w := newTestWatcher("ch")
	session := m.BeginSession("ch")
	entry := watchEntry{id: "t", resyncID: 7}
	add, ok := m.ApplyTerminalWatchesForSession("ch", session, []watchEntry{entry}, true, w)
	require.True(t, ok)
	assert.Empty(t, add.previous)
	assert.Equal(t, entry, add.current["t"])
	retain, ok := m.ApplyTerminalWatchesForSession("ch", session, nil, false, w)
	require.True(t, ok)
	assert.Equal(t, add.current, retain.current)
	m.terminals.retire(m.terminals.snapshot("t"))
	restore, ok := m.ApplyTerminalWatchesForSession("ch", session, []watchEntry{entry}, true, w)
	require.True(t, ok)
	assert.Empty(t, restore.previous)
	assert.Equal(t, add.current, restore.current)
	m.BeginSession("ch")
	_, ok = m.ApplyTerminalWatchesForSession("ch", session, nil, true, w)
	assert.False(t, ok)
}
