package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// agentEventCapturingWriter captures the most recent AgentStatusChange so
// individual fields can be asserted in BroadcastGitStatus tests.
type agentEventCapturingWriter struct {
	channelID string
	mu        sync.Mutex
	last      *leapmuxv1.AgentStatusChange
	lastAgent string // AgentEvent.agent_id of the last status change
	streamCnt int64
}

func (m *agentEventCapturingWriter) SendResponse(_ *leapmuxv1.InnerRpcResponse) error {
	return nil
}
func (m *agentEventCapturingWriter) SendError(_ int32, _ string) error { return nil }
func (m *agentEventCapturingWriter) SendErrorWithDetails(_ int32, _ string, _ leapmuxv1.RpcErrorDomain, _ leapmuxv1.RpcErrorReason) error {
	return nil
}
func (m *agentEventCapturingWriter) SendStream(s *leapmuxv1.InnerStreamMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamCnt++
	resp := &leapmuxv1.WatchEventsResponse{}
	if err := proto.Unmarshal(s.GetPayload(), resp); err != nil {
		return nil
	}
	if sc := resp.GetAgentEvent().GetStatusChange(); sc != nil {
		m.last = sc
		m.lastAgent = resp.GetAgentEvent().GetAgentId()
	}
	return nil
}
func (m *agentEventCapturingWriter) ChannelID() string   { return m.channelID }
func (*agentEventCapturingWriter) MaxPayloadBudget() int { return 0 }
func (*agentEventCapturingWriter) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}

func (m *agentEventCapturingWriter) lastStatus() *leapmuxv1.AgentStatusChange {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last
}

func (m *agentEventCapturingWriter) lastAgentID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastAgent
}

func (m *agentEventCapturingWriter) count() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streamCnt
}

// newGitStatusFixture mints a minimal service + sink against a tempdir agent.
// The tempdir is *not* a git repo, so gitutil.GetGitStatus returns an empty
// GitRepoStatus — sufficient to assert event shape without dragging git
// state into the test. Returns the concrete *agentOutputSink so tests can
// reach BroadcastGitStatus directly (it's not on the agent.ProviderServices
// interface — providers don't call it; the sink fires it automatically
// at turn-end).
func newGitStatusFixture(t *testing.T) (*agentOutputSink, *agentEventCapturingWriter) {
	t.Helper()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:  "opus",
			agent.OptionIDEffort: "high",
		}),
	}))

	mock := &agentEventCapturingWriter{channelID: "ch-1"}
	registerAgentWatch(svc, "ch-1", "agent-1", leapmuxv1.WatchMode_WATCH_MODE_FULL, mock)

	newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := requireRootOutputSink(t, svc.Output, "agent-1")
	return sink, mock
}

// TestBroadcastGitStatus_EmitsPartialStatusChange verifies that
// BroadcastGitStatus produces exactly one AgentStatusChange with
// Status=UNSPECIFIED (so the frontend treats status/settings as
// "no change") and GitStatus populated, inside an event envelope that
// identifies the agent. This is the contract that lets per-turn callers
// refresh git state without re-shipping the full settings/catalog payload.
func TestBroadcastGitStatus_EmitsPartialStatusChange(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	sink.BroadcastGitStatus()

	assert.Equal(t, int64(1), mock.count(), "BroadcastGitStatus should fan out exactly one event")
	sc := mock.lastStatus()
	require.NotNil(t, sc, "captured event must be a StatusChange")

	assert.Equal(t, "agent-1", mock.lastAgentID(), "the event envelope identifies the agent")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED, sc.GetStatus(),
		"BroadcastGitStatus must NOT set Status — UNSPECIFIED tells the frontend to leave other fields as-is")
	// Catalog/settings fields must remain unset so the frontend doesn't
	// overwrite its last-known catalog with empties.
	assert.Empty(t, sc.GetAgentSessionId(), "AgentSessionId must not be repopulated on a git-status refresh")
	assert.Equal(t, leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_UNSPECIFIED, sc.GetQueuedInputDispatch(),
		"a partial update leaves the queue-head dispatch UNSPECIFIED, which the frontend reads as no update")
	assert.Empty(t, sc.GetOptionGroups(), "OptionGroups must not be re-shipped on a git-status refresh")
}

// TestBroadcastGitStatus_RepeatedCallsBroadcastEachTime confirms the call
// is not throttled or memoized at the sink layer — every per-turn
// invocation produces an event so the frontend always sees the latest
// gitStatus snapshot.
func TestBroadcastGitStatus_RepeatedCallsBroadcastEachTime(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	for i := 0; i < 3; i++ {
		sink.BroadcastGitStatus()
	}

	assert.Equal(t, int64(3), mock.count(),
		"BroadcastGitStatus must broadcast each call; debouncing belongs higher in the stack if needed")
}

// TestPersistTurnEnd_AutoBroadcastsGitStatus locks in the turn-end
// contract: every provider's terminal envelope (Codex turn/completed,
// Claude type:"result", ACP prompt response, Pi agent_end) routes
// through PersistTurnEnd, which auto-fires BroadcastGitStatus so
// providers don't have to. The auto-fire runs on a goroutine to keep
// the agent's stdout-read loop free of the git-subprocess + DB
// latency, so the test polls.
func TestPersistTurnEnd_AutoBroadcastsGitStatus(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success"}`)}, agent.SpanInfo{}))

	require.Eventually(t, func() bool {
		return mock.lastStatus() != nil
	}, time.Second, 10*time.Millisecond,
		"PersistTurnEnd should auto-fire BroadcastGitStatus on a goroutine")
	sc := mock.lastStatus()
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED, sc.GetStatus(),
		"auto-fired git-status broadcast must use the partial-update shape")
}

// TestPersistMessage_DoesNotBroadcastGitStatus confirms the
// auto-fire lives on PersistTurnEnd only — regular AGENT/USER
// PersistMessage calls must not pay the git-status cost on every
// message.
func TestPersistMessage_DoesNotBroadcastGitStatus(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	for _, source := range []leapmuxv1.MessageSource{
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX,
	} {
		require.NoError(t, sink.PersistMessage(source, agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{}))
	}

	// Give any spurious goroutine fire enough time to land. With the
	// gate working correctly, no goroutine ever starts.
	time.Sleep(50 * time.Millisecond)
	sc := mock.lastStatus()
	assert.Nil(t, sc, "PersistMessage must not auto-broadcast git status")
}

// The turn-end broadcast runs on a counted goroutine: WaitActivityRefreshes
// must return only after it finished, so the caller's next read sees the event
// without polling.
func TestTurnEndGitBroadcastIsJoinedByWaitActivityRefreshes(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success"}`)}, agent.SpanInfo{}))
	sink.h.SetShuttingDown()
	sink.h.WaitActivityRefreshes()

	require.NotNil(t, mock.lastStatus(),
		"the joined broadcast must have published before WaitActivityRefreshes returned")
}

// A shutdown that already began admits no broadcast: the refused turn end
// starts no goroutine, so no status event exists after the drain.
func TestTurnEndStartsNoGitBroadcastAfterShutdownBegins(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)
	sink.h.SetShuttingDown()

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success"}`)}, agent.SpanInfo{}))
	sink.h.WaitActivityRefreshes()

	assert.Nil(t, mock.lastStatus(),
		"a refused broadcast must not reach the watcher, in flight or otherwise")
}
