package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// agentEventCapturingWriter counts WatchEvents frames and records git-refresh
// triggers for BroadcastGitStatus and message-enrichment tests.
type agentEventCapturingWriter struct {
	channelID    string
	workingDir   string
	mu           sync.Mutex
	gitRefreshes []string
	streamCnt    int64
}

func (m *agentEventCapturingWriter) SendResponse(_ *leapmuxv1.InnerRpcResponse) error {
	return nil
}
func (m *agentEventCapturingWriter) SendError(_ int32, _ string) error { return nil }
func (m *agentEventCapturingWriter) SendErrorWithDetails(_ int32, _ string, _ leapmuxv1.RpcErrorDomain, _ leapmuxv1.RpcErrorReason) error {
	return nil
}
func (m *agentEventCapturingWriter) SendStream(_ context.Context, _ *leapmuxv1.InnerStreamMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamCnt++
	return nil
}
func (m *agentEventCapturingWriter) ChannelID() string   { return m.channelID }
func (*agentEventCapturingWriter) MaxPayloadBudget() int { return 0 }
func (*agentEventCapturingWriter) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}

func (m *agentEventCapturingWriter) recordGitRefresh(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gitRefreshes = append(m.gitRefreshes, dir)
}

func (m *agentEventCapturingWriter) refreshes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.gitRefreshes...)
}

func (m *agentEventCapturingWriter) count() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streamCnt
}

// newGitStatusFixture mints a minimal service + sink against a tempdir agent.
// Returns the concrete *agentOutputSink so tests can reach BroadcastGitStatus
// directly (it's not on the agent.ProviderServices interface — providers don't
// call it; the sink fires it automatically at turn-end).
func newGitStatusFixture(t *testing.T) (*agentOutputSink, *agentEventCapturingWriter) {
	t.Helper()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:  "opus",
			agent.OptionIDEffort: "high",
		}),
	}))

	mock := &agentEventCapturingWriter{channelID: "ch-1", workingDir: workingDir}
	registerAgentWatch(svc, "ch-1", "agent-1", mock)

	prevGitRefresh := svc.Output.onGitRefresh
	svc.Output.onGitRefresh = func(dir string) {
		mock.recordGitRefresh(dir)
		if prevGitRefresh != nil {
			prevGitRefresh(dir)
		}
	}

	newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := requireRootOutputSink(t, svc.Output, "agent-1")
	return sink, mock
}

// TestBroadcastGitStatus_EmitsPartialStatusChange verifies that
// BroadcastGitStatus triggers a git-repo refresh for the agent's working
// directory via Option 1b PrivateEvents/GitRepos without emitting any
// WatchEvents frame.
func TestBroadcastGitStatus_EmitsPartialStatusChange(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	sink.BroadcastGitStatus()

	assert.Equal(t, []string{mock.workingDir}, mock.refreshes(),
		"BroadcastGitStatus should trigger a git refresh for the agent's working directory")
	assert.Zero(t, mock.count(),
		"BroadcastGitStatus must not emit WatchEvents frames in Option 1b")
}

// TestBroadcastGitStatus_RepeatedCallsBroadcastEachTime confirms the call
// is not throttled or memoized at the sink layer — every per-turn
// invocation triggers a git refresh; debouncing belongs in GitRepos.
func TestBroadcastGitStatus_RepeatedCallsBroadcastEachTime(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)

	for range 3 {
		sink.BroadcastGitStatus()
	}

	assert.Equal(t, []string{mock.workingDir, mock.workingDir, mock.workingDir}, mock.refreshes(),
		"BroadcastGitStatus must trigger each call; debouncing belongs higher in the stack if needed")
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
		return len(mock.refreshes()) == 1
	}, time.Second, 10*time.Millisecond,
		"PersistTurnEnd should auto-fire BroadcastGitStatus on a goroutine")
	assert.Equal(t, []string{mock.workingDir}, mock.refreshes())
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
	assert.Empty(t, mock.refreshes(), "PersistMessage must not auto-broadcast git status")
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

	assert.Equal(t, []string{mock.workingDir}, mock.refreshes(),
		"the joined refresh must have run before WaitActivityRefreshes returned")
}

// A shutdown that already began admits no broadcast: the refused turn end
// starts no goroutine, so no refresh runs after the drain.
func TestTurnEndStartsNoGitBroadcastAfterShutdownBegins(t *testing.T) {
	t.Parallel()

	sink, mock := newGitStatusFixture(t)
	sink.h.SetShuttingDown()

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success"}`)}, agent.SpanInfo{}))
	sink.h.WaitActivityRefreshes()

	assert.Empty(t, mock.refreshes(),
		"a refused refresh must not run, in flight or otherwise")
}
