package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func replayedRunningTools(t *testing.T, svc *Service, agentID string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range svc.Output.SessionInfoReplayEvents(agentID) {
		info := replayedSessionInfo(t, ev)
		running, ok := info[contracts.SessionInfoKeyRunningTool].(map[string]any)
		if !ok {
			continue
		}
		if _, hasElapsed := running[contracts.RunningToolFieldElapsedMs]; hasElapsed {
			out = append(out, running)
		}
	}
	return out
}

func TestRunningToolElapsedLifecycleAndReplay(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "agent-elapsed", withClock(clock))
	sink.UpdateSessionID("sess-1")

	// Opening a regular tool span records its start time and replays elapsed_ms
	// from the Worker's monotonic clock.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use"}`)},
		agent.SpanInfo{SpanID: "span-b", SpanType: "Bash", Opening: true},
	))
	clock.Advance(12 * time.Second).MustWait(t.Context())

	// Opening a NoSpan subagent spawn tracks elapsed_ms without opening a rail.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use","name":"Agent"}`)},
		agent.SpanInfo{SpanID: "span-a", SpanType: "Agent", Opening: true, NoSpan: true},
	))
	clock.Advance(5 * time.Second).MustWait(t.Context())

	replayed := replayedRunningTools(t, svc, "agent-elapsed")
	require.Len(t, replayed, 2)
	// Sorted by (sessionID, spanID): span-a precedes span-b.
	assert.Equal(t, "span-a", replayed[0][contracts.RunningToolFieldSpanId])
	assert.Equal(t, "sess-1", replayed[0][contracts.RunningToolFieldAgentSessionId])
	assert.EqualValues(t, 5000, replayed[0][contracts.RunningToolFieldElapsedMs])

	assert.Equal(t, "span-b", replayed[1][contracts.RunningToolFieldSpanId])
	assert.Equal(t, "sess-1", replayed[1][contracts.RunningToolFieldAgentSessionId])
	assert.EqualValues(t, 17000, replayed[1][contracts.RunningToolFieldElapsedMs])

	// Re-opening an already active span preserves its original start instant.
	sink.OpenSpan("span-b", "")
	clock.Advance(3 * time.Second).MustWait(t.Context())
	replayed = replayedRunningTools(t, svc, "agent-elapsed")
	require.Len(t, replayed, 2)
	assert.EqualValues(t, 20000, replayed[1][contracts.RunningToolFieldElapsedMs])

	// SessionInfoSnapshot exposes the running tool when no permission check is active.
	snapshot := svc.Output.SessionInfoSnapshot("agent-elapsed")
	runningSnap, ok := snapshot[contracts.SessionInfoKeyRunningTool].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "span-b", runningSnap[contracts.RunningToolFieldSpanId])
	assert.EqualValues(t, 20000, runningSnap[contracts.RunningToolFieldElapsedMs])

	// When a permission check is also active on a running tool, SessionInfoSnapshot
	// preserves both permission_check and elapsed_ms while SessionInfoReplayEvents
	// still replays both frames.
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "span-b", true))
	snapshot = svc.Output.SessionInfoSnapshot("agent-elapsed")
	rawSnap, err := json.Marshal(snapshot[contracts.SessionInfoKeyRunningTool])
	require.NoError(t, err)
	var checkSnap map[string]any
	require.NoError(t, json.Unmarshal(rawSnap, &checkSnap))
	assert.Equal(t, true, checkSnap[contracts.RunningToolFieldPermissionCheck])
	assert.EqualValues(t, 20000, checkSnap[contracts.RunningToolFieldElapsedMs])
	require.Len(t, replayedRunningTools(t, svc, "agent-elapsed"), 2)
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "span-b", nil))

	// A permission check on a span without a recorded running start keeps
	// permission_check without inventing elapsed_ms.
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "span-check-only", true))
	snapshot = svc.Output.SessionInfoSnapshot("agent-elapsed")
	rawSnap, err = json.Marshal(snapshot[contracts.SessionInfoKeyRunningTool])
	require.NoError(t, err)
	var checkOnlySnap map[string]any
	require.NoError(t, json.Unmarshal(rawSnap, &checkOnlySnap))
	assert.Equal(t, true, checkOnlySnap[contracts.RunningToolFieldPermissionCheck])
	assert.NotContains(t, checkOnlySnap, contracts.RunningToolFieldElapsedMs)
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "span-check-only", nil))

	// Closing the NoSpan spawn drops its running tool entry.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_result"}`)},
		agent.SpanInfo{SpanID: "span-a", SpanType: "Agent", Closing: true, NoSpan: true},
	))
	replayed = replayedRunningTools(t, svc, "agent-elapsed")
	require.Len(t, replayed, 1)
	assert.Equal(t, "span-b", replayed[0][contracts.RunningToolFieldSpanId])

	// Closing the regular tool span drops its entry as well.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_result"}`)},
		agent.SpanInfo{SpanID: "span-b", SpanType: "Bash", Closing: true},
	))
	assert.Empty(t, replayedRunningTools(t, svc, "agent-elapsed"))
}

func TestRunningToolElapsedSkipsCompletedAndForceClosedRows(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "agent-instant", withClock(clock))
	sink.UpdateSessionID("sess-1")

	// A single-frame tool call with Opening and Closing both set must never stay running.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_done"}`)},
		agent.SpanInfo{SpanID: "instant-1", SpanType: "Read", Opening: true, Closing: true},
	))
	// A row with Completion set is already final and must not open a running tool.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use"}`), Completion: agent.MessageCompletionInterrupted},
		agent.SpanInfo{SpanID: "aborted-1", SpanType: "Bash", Opening: true},
	))

	assert.Empty(t, replayedRunningTools(t, svc, "agent-instant"))
}

func TestRunningToolElapsedTurnEndSessionChangeAndResetCleanup(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "agent-cleanup", withClock(clock))
	sink.UpdateSessionID("sess-1")

	// span-open remains open in SpanTracker (e.g., cross-turn background command),
	// while span-nospan has no rail in SpanTracker.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use"}`)},
		agent.SpanInfo{SpanID: "span-open", SpanType: "Bash", Opening: true},
	))
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use"}`)},
		agent.SpanInfo{SpanID: "span-nospan", SpanType: "Agent", Opening: true, NoSpan: true},
	))

	// Turn end prunes entries not in SpanTracker while preserving open spans.
	require.NoError(t, sink.PersistTurnEnd(
		agent.MessageContent{Original: []byte(`{"type":"result"}`), Completion: agent.MessageCompletionComplete},
		agent.SpanInfo{},
	))
	replayed := replayedRunningTools(t, svc, "agent-cleanup")
	require.Len(t, replayed, 1)
	assert.Equal(t, "span-open", replayed[0][contracts.RunningToolFieldSpanId])

	// Switching native session clears prior session's running tools.
	sink.UpdateSessionID("sess-2")
	assert.Empty(t, replayedRunningTools(t, svc, "agent-cleanup"))

	// ResetSpans clears all active running tools.
	sink.OpenSpan("span-after", "")
	require.Len(t, replayedRunningTools(t, svc, "agent-cleanup"), 1)
	sink.ResetSpans()
	assert.Empty(t, replayedRunningTools(t, svc, "agent-cleanup"))

	// SettleIdleStop clears active running tools when a delivered idle interrupt settles.
	sink.OpenSpan("span-idle-stop", "")
	require.Len(t, replayedRunningTools(t, svc, "agent-cleanup"), 1)
	svc.Agents.PutAgentForTest("agent-cleanup", newHeldStopAgent(t.Context(), 1))
	target, err := svc.Agents.CaptureStopTarget("agent-cleanup")
	require.NoError(t, err)
	stop := svc.Output.NoteAgentStopRequested("agent-cleanup", "agent-cleanup")
	stop.Delivered(target)
	stop.SettleIdleStop()
	assert.Empty(t, replayedRunningTools(t, svc, "agent-cleanup"))
}

func TestRunningToolElapsedClearedOnProcessExit(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "agent-exit-cleanup", withClock(clock))
	sink.UpdateSessionID("sess-1")

	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use"}`)},
		agent.SpanInfo{SpanID: "span-crash", SpanType: "Bash", Opening: true},
	))
	clock.Advance(10 * time.Second).MustWait(t.Context())
	require.Len(t, replayedRunningTools(t, svc, "agent-exit-cleanup"), 1)

	svc.Output.invalidateExitedProcessSessionInfo("agent-exit-cleanup", sink)

	assert.Empty(t, replayedRunningTools(t, svc, "agent-exit-cleanup"),
		"exited process must not replay growing running_tool elapsed_ms")
	snap := svc.Output.SessionInfoSnapshot("agent-exit-cleanup")
	assert.NotContains(t, snap, contracts.SessionInfoKeyRunningTool,
		"SessionInfoSnapshot must omit running_tool after process exit")
}

func TestRunningToolElapsedSurvivesReleaseSpanRailUntilClosingRow(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "agent-release-rail", withClock(clock))
	sink.UpdateSessionID("sess-1")

	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use","name":"Workflow"}`)},
		agent.SpanInfo{SpanID: "span-wf", SpanType: "Workflow", Opening: true},
	))
	clock.Advance(4 * time.Second).MustWait(t.Context())
	require.True(t, svc.Output.rootTracker("agent-release-rail").HasSpan("span-wf"))

	// Releasing the display rail (Claude task_started / ACP late-recognized spawn)
	// frees the SpanTracker column without dropping running_tool elapsed tracking.
	sink.ReleaseSpanRail("span-wf")
	assert.False(t, svc.Output.rootTracker("agent-release-rail").HasSpan("span-wf"))

	clock.Advance(6 * time.Second).MustWait(t.Context())
	replayed := replayedRunningTools(t, svc, "agent-release-rail")
	require.Len(t, replayed, 1)
	assert.Equal(t, "span-wf", replayed[0][contracts.RunningToolFieldSpanId])
	assert.EqualValues(t, 10000, replayed[0][contracts.RunningToolFieldElapsedMs])

	// Closing the workflow row drops the running_tool entry cleanly.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		agent.MessageContent{Original: []byte(`{"type":"tool_result"}`)},
		agent.SpanInfo{SpanID: "span-wf", SpanType: "Workflow", Closing: true, NoSpan: true},
	))
	assert.Empty(t, replayedRunningTools(t, svc, "agent-release-rail"))

	// Contrast with CloseSpan (abandoned/interrupted tool): drops both the rail and running_tool tracking.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"tool_use","name":"Bash"}`)},
		agent.SpanInfo{SpanID: "span-abandoned", SpanType: "Bash", Opening: true},
	))
	require.Len(t, replayedRunningTools(t, svc, "agent-release-rail"), 1)
	sink.CloseSpan("span-abandoned")
	assert.False(t, svc.Output.rootTracker("agent-release-rail").HasSpan("span-abandoned"))
	assert.Empty(t, replayedRunningTools(t, svc, "agent-release-rail"))
}

func TestRunningToolElapsedConcurrentPersistAndSessionSwitch(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "agent-concurrent-span", withClock(clock))
	sink.UpdateSessionID("sess-1")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 20 {
			_ = sink.PersistMessage(
				leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: []byte(`{"type":"tool_use"}`)},
				agent.SpanInfo{SpanID: "span-" + string(rune('a'+i)), SpanType: "Bash", Opening: true},
			)
		}
	}()
	sink.UpdateSessionID("sess-2")
	<-done

	// Every surviving running tool entry after UpdateSessionID("sess-2") must belong to sess-2.
	for _, entry := range replayedRunningTools(t, svc, "agent-concurrent-span") {
		assert.Equal(t, "sess-2", entry[contracts.RunningToolFieldAgentSessionId])
	}
}

func TestRunningToolElapsedBroadcastsInitialZeroOnLiveWatchEvents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	clock := testutil.NewQuartzMock(t)
	svc, d, w := setupTestService(t, withClock(clock))
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		ID:            "agent-live-watch",
		WorkingDir:    t.TempDir(),
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-live-watch", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.UpdateSessionID("codex-sess")

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-live-watch", ReplayId: 1}},
	}, w)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, 5*time.Second, 20*time.Millisecond)

	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"item/started"}`)},
		agent.SpanInfo{SpanID: "call-42", SpanType: "commandExecution", Opening: true},
	))

	var found map[string]any
	require.Eventually(t, func() bool {
		for _, ev := range decodeAgentEvents(w) {
			msg := ev.GetAgentMessage()
			if msg == nil || msg.GetSeq() != -1 {
				continue
			}
			raw, err := msgcodec.Decompress(msg.GetContent(), msg.GetContentCompression())
			if err != nil {
				continue
			}
			var payload struct {
				Type string         `json:"type"`
				Info map[string]any `json:"info"`
			}
			if json.Unmarshal(raw, &payload) != nil || payload.Type != "agent_session_info" {
				continue
			}
			if running, ok := payload.Info[contracts.SessionInfoKeyRunningTool].(map[string]any); ok {
				if running[contracts.RunningToolFieldSpanId] == "call-42" {
					found = running
					return true
				}
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond, "live watcher must receive initial elapsed_ms: 0 running_tool frame")

	assert.Equal(t, "codex-sess", found[contracts.RunningToolFieldAgentSessionId])
	assert.EqualValues(t, 0, found[contracts.RunningToolFieldElapsedMs])
}
