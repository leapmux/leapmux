package service

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// A new notification captures the active spans through PersistNotification.
// It displays vertical passthrough lines when a subagent tool span remains open.
func TestPersistNotification_StandaloneCapturesActiveSpans(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	svc.Output.rootTracker("agent-1").OpenSpan("span-A", "")

	notif, err := json.Marshal(map[string]any{"type": "context_cleared"})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, notif)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, rows[0].Source)
	assert.Equal(t, int64(0), rows[0].Depth)

	persisted := parseSpanLinesJSON(t, rows[0].SpanLines)
	require.Len(t, persisted, 1)
	require.NotNil(t, persisted[0])
	assert.Equal(t, "span-A", persisted[0].SpanID)
	assert.Equal(t, SpanLineActive, persisted[0].Type)

	assert.Equal(t, rows[0].SpanLines, broadcastSpanLinesByID(t, w, rows[0].ID), "broadcast SpanLines must match persisted SpanLines")
}

// A later notification refreshes span_lines when it appends to an existing thread.
// The thread moves to the latest sequence, so its lines must describe the currently active spans.
func TestPersistNotification_AppendRefreshesSpanLines(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	first, err := json.Marshal(map[string]any{"type": "context_cleared"})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, first)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "[]", rows[0].SpanLines, "no spans active when the first notification arrived")
	threadID := rows[0].ID

	// A subagent opens a span between the two notifications.
	svc.Output.rootTracker("agent-1").OpenSpan("span-A", "")

	second, err := json.Marshal(map[string]any{"type": "interrupted"})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, second)

	rows, err = svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1, "the two adjacent LeapMux notifications must consolidate into one thread row")
	assert.Equal(t, threadID, rows[0].ID, "consolidation reuses the original row id")

	persisted := parseSpanLinesJSON(t, rows[0].SpanLines)
	require.Len(t, persisted, 1, "the appended thread must pick up span-A even though it was opened after the row was created")
	require.NotNil(t, persisted[0])
	assert.Equal(t, "span-A", persisted[0].SpanID)
	assert.Equal(t, SpanLineActive, persisted[0].Type)

	assert.Equal(t, rows[0].SpanLines, broadcastSpanLinesByID(t, w, threadID), "the latest broadcast for the thread must carry the refreshed SpanLines")
}

// An append removes a closed span from the thread row's span_lines.
// The row must retain no stale vertical line for that span.
func TestPersistNotification_AppendDropsClosedSpan(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	svc.Output.rootTracker("agent-1").OpenSpan("span-A", "")

	first, err := json.Marshal(map[string]any{"type": "context_cleared"})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, first)

	svc.Output.rootTracker("agent-1").CloseSpan("span-A")

	second, err := json.Marshal(map[string]any{"type": "interrupted"})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, second)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "[]", rows[0].SpanLines, "a closed span must not linger as stale bars on a re-appended thread row")
}

// A notification with no active spans displays no vertical lines.
func TestPersistNotification_StandaloneEmptyTracker(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	notif, err := json.Marshal(map[string]any{"type": "context_cleared"})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, notif)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "[]", rows[0].SpanLines)
	assert.Equal(t, "[]", broadcastSpanLinesByID(t, w, rows[0].ID))
}

type classifyHookPlugin struct {
	agent.Provider
	onFirstClassify func()
	calls           atomic.Int32
}

func (p *classifyHookPlugin) Classify(raw json.RawMessage) agent.NotificationClassification {
	if p.calls.Add(1) == 1 && p.onFirstClassify != nil {
		p.onFirstClassify()
	}
	return p.Provider.Classify(raw)
}

func TestAtomicCloseSpanPreventsOrphanedBarOnNotification(t *testing.T) {
	t.Parallel()

	t.Run("standalone notification after closing PersistMessage without trailing CloseSpan", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, w := setupTestService(t)
		rawSink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		c0 := sink.ReserveSpanColor("s0", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s0"}`)}, agent.SpanInfo{SpanID: "s0", SpanColor: c0}))
		sink.OpenSpan("s0", "")
		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s1"}`)}, agent.SpanInfo{SpanID: "s1", SpanColor: c1}))
		sink.OpenSpan("s1", "")

		// Commit s0's closing row without calling trailing CloseSpan("s0").
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"user","id":"close-s0"}`)}, agent.SpanInfo{SpanID: "s0", Closing: true}))

		// Persist a standalone notification (subagent_report uses standalone mode).
		notif, err := json.Marshal(map[string]any{"type": "subagent_report", "summary": "done"})
		require.NoError(t, err)
		persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, notif)

		rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 20})
		require.NoError(t, err)
		require.Len(t, rows, 4)
		notifRow := rows[len(rows)-1]
		assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, notifRow.Source)

		parsed := parseSpanLinesJSON(t, notifRow.SpanLines)
		require.Len(t, parsed, 2)
		assert.Nil(t, parsed[0], "closed span s0 must not appear as an orphaned bar on the notification")
		require.NotNil(t, parsed[1])
		assert.Equal(t, "s1", parsed[1].SpanID)
		assert.Equal(t, SpanLineActive, parsed[1].Type)
	})

	t.Run("threaded notification retried via errNotificationPreparationChanged after s0 closes", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, w := setupTestService(t)
		rawSink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		c0 := sink.ReserveSpanColor("s0", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s0"}`)}, agent.SpanInfo{SpanID: "s0", SpanColor: c0}))
		sink.OpenSpan("s0", "")
		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s1"}`)}, agent.SpanInfo{SpanID: "s1", SpanColor: c1}))
		sink.OpenSpan("s1", "")

		first := []byte(`{"type":"system","subtype":"api_retry","attempt":1}`)
		persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, first)

		// During prepareNotification (after readNotificationParent released SQLite and
		// after owner.passthroughLines was captured, before writeNotificationLocked
		// enters BEGIN IMMEDIATE), close s0 so writeNotificationLocked detects
		// errNotificationPreparationChanged and retries.
		directSink := agent.DirectProviderServices(rawSink)
		hook := &classifyHookPlugin{
			Provider: claude.Registration().Plugin,
			onFirstClassify: func() {
				require.NoError(t, directSink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"user","id":"close-s0"}`)}, agent.SpanInfo{SpanID: "s0", Closing: true}))
			},
		}

		second := []byte(`{"type":"system","subtype":"api_retry","attempt":2}`)
		_, err := svc.Output.persistNotificationThreaded(
			"agent-1",
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			hook,
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: second},
		)
		require.NoError(t, err)
		require.GreaterOrEqual(t, hook.calls.Load(), int32(2), "notification must have retried after errNotificationPreparationChanged")

		rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 20})
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(rows), 2)
		notifRow := rows[len(rows)-1]
		assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, notifRow.Source)

		parsed := parseSpanLinesJSON(t, notifRow.SpanLines)
		require.Len(t, parsed, 2)
		assert.Nil(t, parsed[0], "retried notification must drop closed span s0 instead of reusing stale owner.passthroughLines")
		require.NotNil(t, parsed[1])
		assert.Equal(t, "s1", parsed[1].SpanID)
		assert.Equal(t, SpanLineActive, parsed[1].Type)
	})
}

func TestPersistNotificationPrecomputedScopeKeepsFrozenSpanLines(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	rawSink.UpdateSessionID("sess-1")

	anchor := agent.CaptureTranscript(rawSink, agent.MessageContent{AgentSessionID: "sess-1"}, agent.SpanInfo{})
	scope, err := rawSink.TranscriptScopeFor(anchor)
	require.NoError(t, err)
	scope.OpenSpan("archive-1", "")

	captured, err := scope.CaptureTranscript(
		agent.MessageContent{Original: []byte(`{"type":"system","subtype":"api_retry","attempt":1}`)},
		agent.SpanInfo{},
	)
	require.NoError(t, err)

	// Open a different live span before committing the captured notification.
	rawSink.OpenSpan("live-1", "")
	_, err = captured.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	parsed := parseSpanLinesJSON(t, rows[0].SpanLines)
	require.Len(t, parsed, 1)
	require.NotNil(t, parsed[0])
	assert.Equal(t, "archive-1", parsed[0].SpanID, "precomputed scope notification must keep frozen scope span lines")
	assert.Equal(t, SpanLineActive, parsed[0].Type)
}
