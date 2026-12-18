package muse

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The results of mcpServer/readStartupNotices that Muse Code 1.5.0 (1.5.0-R11039.1)
// sent to a live probe under the local mock.
const (
	// An untrusted workspace with two servers in the user settings.
	museMCPWithheldReply = `{"notices": [{"severity": "warning", "text": "MCP startup withheld 2 servers: workspace is untrusted."}], "settled": true}`
	// A trusted workspace, read at once after session/start.
	museMCPUnsettledReply = `{"notices": [], "settled": false}`
	// The same startup after an optional server exited.
	museMCPSkippedReply = `{"notices": [{"severity": "optionalServerSkip", "text": "Optional MCP server ` + "`broken_probe`" + ` was skipped during startup: the transport closed unexpectedly."}], "settled": true}`
	// A trusted workspace whose required server exited.
	museMCPRequiredFailureReply = `{"notices": [{"severity": "error", "text": "Required MCP server ` + "`broken_required`" + ` failed during startup: initialization failed."}], "settled": true}`
	// A session without an MCP server.
	museMCPQuietReply = `{"notices": [], "settled": true}`
)

// mcpNoticePeer answers each mcpServer/readStartupNotices with the next reply, and
// repeats the last one. It records the session of each read.
type mcpNoticePeer struct {
	mu       sync.Mutex
	replies  []agenttest.RPCReply
	sessions []string
}

func (p *mcpNoticePeer) answer(t *testing.T) func(string, json.RawMessage) agenttest.RPCReply {
	return func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodMCPStartupNotices, method)
		var params struct {
			SessionID string `json:"sessionId"`
		}
		require.NoError(t, json.Unmarshal(raw, &params))
		p.mu.Lock()
		defer p.mu.Unlock()
		p.sessions = append(p.sessions, params.SessionID)
		reply := p.replies[0]
		if len(p.replies) > 1 {
			p.replies = p.replies[1:]
		}
		return reply
	}
}

func (p *mcpNoticePeer) reads() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.sessions...)
}

func mcpNoticeReplies(results ...string) []agenttest.RPCReply {
	replies := make([]agenttest.RPCReply, 0, len(results))
	for _, result := range results {
		replies = append(replies, agenttest.RPCReply{Result: json.RawMessage(result)})
	}
	return replies
}

// trapMCPStartupTimers catches each poll timer. These tests never stop a timer that
// they trap, so they trap no stop.
func trapMCPStartupTimers(t *testing.T, clock *quartz.Mock) *quartz.Trap {
	t.Helper()
	trap := clock.Trap().NewTimer(mcpStartupTimerTag)
	t.Cleanup(trap.Close)
	return trap
}

func statusNotice(text string) map[string]any {
	return map[string]any{contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus, contracts.NotificationFieldText: text}
}

func TestMuseStatesTheMCPStartupNoticesOfASettledStartup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply string
		want  []map[string]any
	}{
		{name: "withheld servers", reply: museMCPWithheldReply, want: []map[string]any{statusNotice("MCP startup withheld 2 servers: workspace is untrusted.")}},
		{name: "a skipped optional server", reply: museMCPSkippedReply, want: []map[string]any{statusNotice("Optional MCP server `broken_probe` was skipped during startup: the transport closed unexpectedly.")}},
		{name: "a failed required server", reply: museMCPRequiredFailureReply, want: []map[string]any{{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: "Required MCP server `broken_required` failed during startup: initialization failed.",
		}}},
		{name: "no notice", reply: museMCPQuietReply},
		{name: "a blank notice and an unknown severity", reply: `{"notices":[{"severity":"warning","text":" \t"},{"severity":"futureSeverity","text":" A future notice. "}],"settled":true}`, want: []map[string]any{statusNotice("A future notice.")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			peer := &mcpNoticePeer{replies: mcpNoticeReplies(tc.reply)}
			a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
			a.reportMCPStartupNotices("session")
			assert.Equal(t, []string{"session"}, peer.reads(), "a settled startup needs one read")
			assert.Equal(t, tc.want, sink.LeapMuxNotifications())
			assert.True(t, a.mcpStartupWork.Idle(), "a settled startup starts no background read")
		})
	}
}

// A refused read and a reply that the Worker cannot read leave the transcript alone, and
// nothing reads again.
func TestMuseUnreadableMCPStartupNoticesWriteNothing(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]agenttest.RPCReply{
		"a refusal":          {Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)},
		"no settled flag":    {Result: json.RawMessage(`{"notices":[{"severity":"warning","text":"MCP startup withheld 1 server: workspace is untrusted."}]}`)},
		"an undecodable one": {Result: json.RawMessage(`{"notices":"none","settled":true}`)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			peer := &mcpNoticePeer{replies: []agenttest.RPCReply{reply}}
			a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
			a.reportMCPStartupNotices("session")
			assert.Equal(t, []string{"session"}, peer.reads())
			assert.Empty(t, sink.LeapMuxNotifications())
			assert.True(t, a.mcpStartupWork.Idle())
		})
	}
}

// Muse sends no event when its MCP startup settles, so an unsettled startup is read
// again after each poll until it settles. Its notices then reach the transcript once.
func TestMuseReadsAnUnsettledMCPStartupUntilItSettles(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	a, sink := testAgentWithClock(t, clock)
	newTimer := trapMCPStartupTimers(t, clock)
	peer := &mcpNoticePeer{replies: mcpNoticeReplies(museMCPUnsettledReply, museMCPUnsettledReply, museMCPSkippedReply)}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
	ctx := testutil.DeadlineContext(t)
	a.reportMCPStartupNotices("session")
	assert.Empty(t, sink.LeapMuxNotifications(), "an unsettled startup states nothing yet")
	for range 2 {
		delay := testutil.WaitForTimer(t, ctx, newTimer)
		assert.Equal(t, mcpStartupPoll, delay)
		clock.Advance(delay).MustWait(ctx)
	}
	a.mcpStartupWork.CloseAndWait()
	assert.Equal(t, []string{"session", "session", "session"}, peer.reads())
	assert.Equal(t, []map[string]any{statusNotice("Optional MCP server `broken_probe` was skipped during startup: the transport closed unexpectedly.")}, sink.LeapMuxNotifications())
}

// A startup that never settles stops at the startup timeout. Each notice that it already
// produced is final, so the transcript states those.
func TestMuseStatesTheNoticesOfAnMCPStartupThatOutlastsTheStartupTimeout(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	a, sink := testAgentWithClock(t, clock)
	a.opts.StartupTimeout = 2 * mcpStartupPoll
	newTimer := trapMCPStartupTimers(t, clock)
	unsettled := `{"notices":[{"severity":"optionalServerSkip","text":"Optional MCP server ` + "`slow`" + ` was skipped."}],"settled":false}`
	peer := &mcpNoticePeer{replies: mcpNoticeReplies(unsettled)}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
	ctx := testutil.DeadlineContext(t)
	a.reportMCPStartupNotices("session")
	for range 2 {
		clock.Advance(testutil.WaitForTimer(t, ctx, newTimer)).MustWait(ctx)
	}
	a.mcpStartupWork.CloseAndWait()
	assert.Len(t, peer.reads(), 3, "the read at the startup timeout is the last one")
	assert.Equal(t, []map[string]any{statusNotice("Optional MCP server `slow` was skipped.")}, sink.LeapMuxNotifications())
}

// The notices belong to the session that started. A replacement session stops the reads
// of the old one, and the old notices stay out of the new transcript.
func TestMuseDropsTheMCPStartupNoticesOfAReplacedSession(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	a, sink := testAgentWithClock(t, clock)
	newTimer := trapMCPStartupTimers(t, clock)
	peer := &mcpNoticePeer{replies: mcpNoticeReplies(museMCPUnsettledReply, museMCPWithheldReply)}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
	ctx := testutil.DeadlineContext(t)
	a.reportMCPStartupNotices("session")
	delay := testutil.WaitForTimer(t, ctx, newTimer)
	a.stateMu.Lock()
	a.sessionID = "replacement"
	a.sessions["replacement"] = &sessionState{sink: a.sink, items: make(map[string]*itemState), completed: make(map[string]turnCompletionState), log: newNativeLog("replacement")}
	a.stateMu.Unlock()
	clock.Advance(delay).MustWait(ctx)
	a.mcpStartupWork.CloseAndWait()
	assert.Equal(t, []string{"session"}, peer.reads())
	assert.Empty(t, sink.LeapMuxNotifications())
}

// A stopping agent ends the wait for an unsettled startup.
func TestMuseStopEndsTheWaitForAnUnsettledMCPStartup(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	a, sink, stop := testAgentWithCancel(t, clock)
	newTimer, stopTimer := testutil.NewTimerTraps(t, clock, mcpStartupTimerTag)
	peer := &mcpNoticePeer{replies: mcpNoticeReplies(museMCPUnsettledReply)}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
	ctx := testutil.DeadlineContext(t)
	a.reportMCPStartupNotices("session")
	testutil.WaitForTimer(t, ctx, newTimer)
	stop()
	stopTimer.MustWait(ctx).MustRelease(ctx)
	done := make(chan struct{})
	go func() {
		a.mcpStartupWork.CloseAndWait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the wait for the MCP startup outlived the agent")
	}
	assert.Equal(t, []string{"session"}, peer.reads())
	assert.Empty(t, sink.LeapMuxNotifications())
}
