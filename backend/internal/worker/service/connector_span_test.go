package service

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// resolveConnectorSpanID stays in this package: it decides which span a
// persisted row visually connects to, which is a persist-path concern rather
// than span-engine state. Its tests followed it here when the engine moved to
// the spantrack package.

func TestSpanTracker_ToolUseConnectorInSubagent(t *testing.T) {
	t.Parallel()

	// When a tool_use message is emitted inside a subagent, the tool_use's
	// own span hasn't been opened yet (it opens after persist). The parent
	// subagent span IS active. The span line for the subagent should render
	// as "connector" (├), not "active" (│).
	tracker := &SpanTracker{}
	tracker.OpenSpan("subagent", "")

	// Simulate persistAndBroadcast for a tool_use inside the subagent:
	//   span.SpanID       = "tool-1"  (not yet open)
	//   span.ParentSpanID = "subagent" (already open)
	//   span.Closing      = false
	connectorSpanID := resolveConnectorSpanID(agent.SpanInfo{SpanID: "tool-1", ParentSpanID: "subagent", Opening: true})
	_, lines, _ := tracker.Snapshot("subagent", connectorSpanID, false)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, SpanLineConnector, parsed[0].Type,
		"tool_use inside subagent should show connector to parent span")
}

func TestSpanTracker_ToolResultConnectorInSubagent(t *testing.T) {
	t.Parallel()

	// A tool_result (closing) message should still connect to the tool's
	// own span, not the parent — the span is open at this point.
	tracker := &SpanTracker{}
	tracker.OpenSpan("subagent", "")
	tracker.OpenSpan("tool-1", "subagent")

	connectorSpanID := resolveConnectorSpanID(agent.SpanInfo{SpanID: "tool-1", ParentSpanID: "subagent", Closing: true})
	_, lines, _ := tracker.Snapshot("subagent", connectorSpanID, true)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineConnectorEnd, parsed[1].Type,
		"tool_result should show connector_end on its own span")
}

func TestSpanTracker_TopLevelToolUseNoConnector(t *testing.T) {
	t.Parallel()

	// A top-level tool_use (no parent span) should have no connector, even if
	// the span is already open (e.g. a retried or raw pre-opened row).
	tracker := &SpanTracker{}
	tracker.OpenSpan("tool-1", "")

	connectorSpanID := resolveConnectorSpanID(agent.SpanInfo{SpanID: "tool-1", Opening: true})
	assert.Empty(t, connectorSpanID, "opening row without parent must never self-connect")
	_, lines, _ := tracker.Snapshot("", connectorSpanID, false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
}

func TestSpanTracker_ExplicitClosingConnectorUsesOverride(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("subagent", "")

	connectorSpanID := resolveConnectorSpanID(agent.SpanInfo{SpanID: "wait-1", ConnectorSpanID: "subagent", Closing: true})
	_, lines, _ := tracker.Snapshot("", connectorSpanID, true)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, SpanLineConnectorEnd, parsed[0].Type,
		"explicit connector override should let a spanless message close its parent span")
}

func newTestAgentSink(t *testing.T, agentID string, provider leapmuxv1.AgentProvider) (*Service, agent.ProviderServices, *agentOutputSink) {
	t.Helper()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(), AgentProvider: provider,
	}))
	rawSink := newTestRootOutputSink(t, svc.Output, agentID, provider)
	physical := requireRootOutputSink(t, svc.Output, agentID)
	return svc, rawSink, physical
}

func openTestToolSpan(t *testing.T, sink agent.ProviderServices, spanID, spanType string, payload []byte) {
	t.Helper()
	color := sink.ReserveSpanColor(spanID, "")
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: payload},
		agent.SpanInfo{SpanID: spanID, SpanType: spanType, SpanColor: color, Opening: true},
	))
	sink.OpenSpan(spanID, "")
}

func TestAtomicPersistMessageBranches(t *testing.T) {
	t.Parallel()

	t.Run("Opening and ExtraOpens commit atomically and never self-connect on raw retry", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"open two"}]}}`)},
			agent.SpanInfo{
				SpanID:     "s1",
				SpanType:   "Read",
				SpanColor:  c1,
				Opening:    true,
				ExtraOpens: []agent.SpanOpen{{SpanID: "s2", SpanType: "Bash"}},
			},
		))
		tracker := physical.currentSpanTracker()
		assert.True(t, tracker.HasSpan("s1"))
		assert.True(t, tracker.HasSpan("s2"))
		assert.Equal(t, "Bash", tracker.GetSpanType("s2"))

		// Retry on rawSink with s1 already open must not self-connect the opening row.
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"retry open"}]}}`)},
			agent.SpanInfo{SpanID: "s1", SpanType: "Read", SpanColor: c1, Opening: true},
		))
		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		retryLines := parseSpanLinesJSON(t, rows[1].SpanLines)
		require.Len(t, retryLines, 2)
		assert.Equal(t, SpanLineActive, retryLines[0].Type, "opening row must not self-connect to s1 even on retry")
		assert.Equal(t, SpanLineActive, retryLines[1].Type)
	})

	t.Run("Closing and ExtraCloses prune permission checks and publish root span activity", func(t *testing.T) {
		t.Parallel()
		svc, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"open":true}`)},
			agent.SpanInfo{
				SpanID:     "s1",
				SpanType:   "Read",
				SpanColor:  c1,
				Opening:    true,
				ExtraOpens: []agent.SpanOpen{{SpanID: "s2", SpanType: "Bash"}},
			},
		))
		physical.sessionInfoMu.Lock()
		if physical.activeToolSpans == nil {
			physical.activeToolSpans = make(map[runningToolSpanKey]activeToolSpan)
		}
		entry1 := physical.activeToolSpans[runningToolSpanKey{spanID: "s1"}]
		entry1.permissionCheck = json.RawMessage(`{}`)
		physical.activeToolSpans[runningToolSpanKey{spanID: "s1"}] = entry1
		entry2 := physical.activeToolSpans[runningToolSpanKey{spanID: "s2"}]
		entry2.permissionCheck = json.RawMessage(`{}`)
		physical.activeToolSpans[runningToolSpanKey{spanID: "s2"}] = entry2
		physical.sessionInfoMu.Unlock()

		seqBefore := svc.Output.activitySeq.Load()
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"close":true}`)},
			agent.SpanInfo{SpanID: "s1", SpanType: "Read", Closing: true, ExtraCloses: []string{"s2"}},
		))
		svc.Output.WaitActivityRefreshes()

		assert.False(t, physical.currentSpanTracker().HasActiveSpans())
		assert.Empty(t, physical.permissionCheckSnapshots(), "closing both spans must prune both permission checks")
		assert.Greater(t, svc.Output.activitySeq.Load(), seqBefore, "emptying active spans must publish root span activity")
	})

	t.Run("duplicate IdempotencyKey does not mutate SpanTracker", func(t *testing.T) {
		t.Parallel()
		_, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"k":"open"}`), IdempotencyKey: "dup-open"},
			agent.SpanInfo{SpanID: "s1", SpanType: "Read", Opening: true},
		))
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"k":"close"}`), IdempotencyKey: "dup-close"},
			agent.SpanInfo{SpanID: "s1", SpanType: "Read", Closing: true},
		))
		require.False(t, physical.currentSpanTracker().HasSpan("s1"))

		// Replaying dup-open must be a no-op and must not re-open s1.
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"k":"open"}`), IdempotencyKey: "dup-open"},
			agent.SpanInfo{SpanID: "s1", SpanType: "Read", Opening: true},
		))
		assert.False(t, physical.currentSpanTracker().HasSpan("s1"))

		// Open s2, then replay dup-close carrying Closing: true on s2 — must not close s2.
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"k":"open2"}`)},
			agent.SpanInfo{SpanID: "s2", SpanType: "Bash", Opening: true},
		))
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"k":"close"}`), IdempotencyKey: "dup-close"},
			agent.SpanInfo{SpanID: "s2", SpanType: "Bash", Closing: true},
		))
		assert.True(t, physical.currentSpanTracker().HasSpan("s2"))
	})

	t.Run("nil db returns explicit error without panicking", func(t *testing.T) {
		t.Parallel()
		h := NewOutputHandler(nil, nil, NewWatcherManager(), agent.NewManager(testRegistry, nil), nil, nil)
		_, _, _, _, err := h.persistMessageRow(
			t.Context(), "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{}, nil,
		)
		require.EqualError(t, err, "the output handler has no database")
	})

	t.Run("TranscriptScopeFor seeds live span geometry and colors while expired anchors start blank", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE)
		rawSink.UpdateSessionID("session-1")
		liveColor := rawSink.ReserveSpanColor("live-only", "")
		rawSink.SetSpanType("live-only", "Shell")
		rawSink.OpenSpan("live-only", "")

		anchor := agent.CaptureTranscript(rawSink, agent.MessageContent{AgentSessionID: "session-1"}, agent.SpanInfo{})
		scope, err := rawSink.TranscriptScopeFor(anchor)
		require.NoError(t, err)
		assert.Equal(t, "Shell", scope.GetSpanType("live-only"))

		color := scope.ReserveSpanColor("scoped-1", "")
		assert.NotEqual(t, liveColor, color, "live-seeded scope must avoid colliding with an already active span color")
		openCap, err := scope.CaptureTranscript(
			agent.MessageContent{Original: []byte(`{"scoped":"open"}`)},
			agent.SpanInfo{SpanID: "scoped-1", SpanType: "Bash", SpanColor: color, Opening: true},
		)
		require.NoError(t, err)
		scope.OpenSpan("scoped-1", "")
		closeCap, err := scope.CaptureTranscript(
			agent.MessageContent{Original: []byte(`{"scoped":"close"}`)},
			agent.SpanInfo{SpanID: "scoped-1", SpanType: "Bash", Closing: true},
		)
		require.NoError(t, err)
		scope.CloseSpan("scoped-1")
		closeLiveCap, err := scope.CaptureTranscript(
			agent.MessageContent{Original: []byte(`{"live":"close"}`)},
			agent.SpanInfo{SpanID: "live-only", SpanType: "Shell", Closing: true},
		)
		require.NoError(t, err)
		scope.CloseSpan("live-only")

		require.NoError(t, openCap.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
		active := physical.currentSpanTracker().ActiveSpans()
		var scopedActive *ActiveSpan
		for i := range active {
			if active[i].SpanID == "scoped-1" {
				scopedActive = &active[i]
				break
			}
		}
		require.NotNil(t, scopedActive)
		assert.Equal(t, int(color), scopedActive.ColorIndex)

		require.NoError(t, closeCap.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
		assert.False(t, physical.currentSpanTracker().HasSpan("scoped-1"))
		assert.True(t, physical.currentSpanTracker().HasSpan("live-only"))

		require.NoError(t, closeLiveCap.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
		assert.False(t, physical.currentSpanTracker().HasSpan("live-only"))

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		require.Len(t, rows, 3)

		openLines := parseSpanLinesJSON(t, rows[0].SpanLines)
		require.Len(t, openLines, 1, "live-seeded scope must carry live-only rail on Turn 2 opening row")
		assert.Equal(t, "live-only", openLines[0].SpanID)
		assert.Equal(t, int(liveColor), openLines[0].Color)

		closeLines := parseSpanLinesJSON(t, rows[1].SpanLines)
		require.Len(t, closeLines, 2)
		assert.Equal(t, "live-only", closeLines[0].SpanID)
		assert.Equal(t, "scoped-1", closeLines[1].SpanID)
		assert.Equal(t, SpanLineConnectorEnd, closeLines[1].Type)

		closeLiveLines := parseSpanLinesJSON(t, rows[2].SpanLines)
		require.Len(t, closeLiveLines, 1)
		assert.Equal(t, "live-only", closeLiveLines[0].SpanID)
		assert.Equal(t, int(liveColor), closeLiveLines[0].Color, "cross-turn close must preserve original live color")
		assert.Equal(t, SpanLineConnectorEnd, closeLiveLines[0].Type)
		assert.Equal(t, int64(liveColor), rows[2].SpanColor)

		// An expired anchor from a superseded session must still start blank.
		rawSink.UpdateSessionID("session-2")
		rawSink.OpenSpan("sess2-live", "")
		expiredScope, err := rawSink.TranscriptScopeFor(anchor)
		require.NoError(t, err)
		expiredCap, err := expiredScope.CaptureTranscript(agent.MessageContent{Original: []byte(`{"expired":true}`)}, agent.SpanInfo{})
		require.NoError(t, err)
		expiredOwner := expiredCap.FrozenContent().Publication.Owner().(*transcriptOwner)
		assert.Equal(t, "[]", expiredOwner.spanLines)
	})

	t.Run("persistMessageWithTodoEvent closes span atomically before todo update", func(t *testing.T) {
		t.Parallel()
		svc, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		rawSink.OpenSpan("todo-span", "")

		res, err := svc.Output.persistMessageWithTodoEvent(
			"agent-1",
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"todo":true}`)},
			agent.SpanInfo{SpanID: "todo-span", SpanType: "TodoWrite", Closing: true},
			physical.currentSpanTracker(),
			todoevents.Event{
				Kind:  todoevents.KindSnapshot,
				Items: []todoevents.Item{{ID: "1", Content: "check", Status: todoevents.StatusPending}},
			},
		)
		require.NoError(t, err)
		assert.NoError(t, res.todoError)
		assert.True(t, res.spanCommit.BecameEmpty)
		assert.Equal(t, []string{"todo-span"}, res.closedSpanIDs)
		assert.False(t, physical.currentSpanTracker().HasSpan("todo-span"))
	})

	t.Run("persistAndEnqueue without publication or registered sink succeeds without panic", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "orphan-agent", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		require.NoError(t, svc.Output.persistAndEnqueue(
			"orphan-agent",
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"content":"hi"}`)},
			agent.SpanInfo{},
			nil,
		))
		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "orphan-agent"})
		require.NoError(t, err)
		require.Len(t, rows, 1)
	})

	t.Run("frozen child sink capture preserves frozen span_lines and does not mutate replacement tracker", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, parent, _ := newTestAgentSink(t, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "child-1", Title: "Child"})
		require.NoError(t, err)

		first := parent.AcquireChildSink(childID)
		first.Sink.OpenSpan("frozen-span", "")
		// Supersede with a state-only lease (not activated): old owner stays IsCurrent() == true,
		// while first.CaptureMessage takes the frozen branch (owner.frozen == true).
		second := parent.AcquireChildStateSink(childID)
		captured := first.CaptureMessage(
			agent.MessageContent{Original: []byte(`{"frozen":true}`)},
			agent.SpanInfo{SpanID: "late-span", SpanType: "Bash", Opening: true},
		)
		owner := captured.Publication.Owner().(*transcriptOwner)
		assert.True(t, owner.IsCurrent())
		assert.Equal(t, captureFrozen, owner.captureMode)

		// Mutate the live child tracker before persisting the frozen capture.
		second.Sink.CloseSpan("frozen-span")
		second.Sink.OpenSpan("replacement-span", "")

		require.NoError(t, first.Sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, captured, agent.SpanInfo{SpanID: "late-span", SpanType: "Bash", Opening: true}))

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: childID})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		parsed := parseSpanLinesJSON(t, rows[0].SpanLines)
		require.Len(t, parsed, 1)
		assert.Equal(t, "frozen-span", parsed[0].SpanID, "frozen capture must preserve frozen span_lines")

		childPhysical := requireRootOutputSink(t, svc.Output, "root-1").rawChildSink(childID)
		assert.False(t, childPhysical.currentSpanTracker().HasSpan("late-span"), "frozen capture must not mutate replacement liveTracker")
		assert.True(t, childPhysical.currentSpanTracker().HasSpan("replacement-span"))
	})

	t.Run("non-Claude session replacement rebinds tracker while UpdateSessionHandle preserves spans and start seq", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, rawSink, physical := newTestAgentSink(t, "pi-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI)
		ordered := agent.NewModelProgressResetSink(rawSink)
		ordered.UpdateSessionID("s1")

		// Seed a user message so HasUserMessages is true.
		require.NoError(t, ordered.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"content":"hello"}`)},
			agent.SpanInfo{},
		))
		hasUser, err := svc.Queries.HasUserMessages(ctx, "pi-agent")
		require.NoError(t, err)
		require.True(t, hasUser)

		// Open s0 on live tracker.
		openTestToolSpan(t, ordered, "s0", "Bash", []byte(`{"tool":"open"}`))
		require.True(t, physical.currentSpanTracker().HasSpan("s0"))

		// Hold OutputQueue, submit a closing row + CloseSpan, then relocate handle with UpdateSessionHandle.
		queue := agent.OutputQueueFor(ordered)
		require.NotNil(t, queue)
		blocker, err := agent.ReserveCapturedTranscriptBatch(ordered)
		require.NoError(t, err)

		closeContent := ordered.CaptureMessage(agent.MessageContent{Original: []byte(`{"tool":"close"}`)}, agent.SpanInfo{SpanID: "s0", SpanType: "Bash", Closing: true})
		_ = ordered.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, closeContent, agent.SpanInfo{SpanID: "s0", SpanType: "Bash", Closing: true})
		ordered.CloseSpan("s0")

		ordered.UpdateSessionHandle("/moved/s1.jsonl")
		assert.True(t, closeContent.Publication.Owner().IsCurrent(), "UpdateSessionHandle must preserve lifetime")
		assert.True(t, physical.currentSpanTracker().HasSpan("s0"), "UpdateSessionHandle must not rebind or clear live spans")

		dbAgent, err := svc.Queries.GetAgentByID(ctx, "pi-agent")
		require.NoError(t, err)
		assert.Equal(t, "s1", dbAgent.AgentSessionID, "UpdateSessionHandle must leave immutable agent_session_id untouched")
		assert.Equal(t, "/moved/s1.jsonl", dbAgent.ResumeHandle, "UpdateSessionHandle must persist mutable resume_handle")
		assert.Zero(t, dbAgent.SessionStartSeq)
		hasUser, err = svc.Queries.HasUserMessages(ctx, "pi-agent")
		require.NoError(t, err)
		assert.True(t, hasUser, "UpdateSessionHandle must preserve HasUserMessages")

		// Release blocker and flush: queued close row + CloseSpan must close s0 cleanly.
		blocker.Discard()
		require.NoError(t, queue.Flush())
		assert.False(t, physical.currentSpanTracker().HasSpan("s0"), "flushed closing row must close s0")

		// Now open s1, block queue, queue ResetSpans, and switch to replacement session via UpdateSessionID.
		openTestToolSpan(t, ordered, "s1", "Bash", []byte(`{"tool":"s1"}`))
		blocker2, err := agent.ReserveCapturedTranscriptBatch(ordered)
		require.NoError(t, err)
		ordered.ResetSpans()

		ordered.UpdateSessionID("replacement")
		assert.False(t, physical.currentSpanTracker().HasActiveSpans(), "UpdateSessionID must immediately rebind tracker for non-Claude providers")

		blocker2.Discard()
		require.NoError(t, queue.Flush())
		require.NoError(t, ordered.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"new":"session"}`)},
			agent.SpanInfo{},
		))
		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "pi-agent"})
		require.NoError(t, err)
		assert.Equal(t, "[]", rows[len(rows)-1].SpanLines, "old-session spans must not leak onto replacement session")
	})
}

func TestDeepReviewCoreServiceRegressions(t *testing.T) {
	t.Parallel()

	t.Run("same-session turn-scope rotation preserves atomic Closing commit", func(t *testing.T) {
		t.Parallel()
		_, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		rawSink.UpdateSessionID("s1")
		rawSink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)

		openTestToolSpan(t, rawSink, "t1", "", []byte(`{"type":"assistant","id":"open-t1"}`))
		require.True(t, physical.currentSpanTracker().HasSpan("t1"))

		closingCaptured := rawSink.CaptureMessage(
			agent.MessageContent{Original: []byte(`{"type":"user","id":"close-t1"}`)},
			agent.SpanInfo{SpanID: "t1", Closing: true},
		)
		rawSink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 2)

		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			closingCaptured,
			agent.SpanInfo{SpanID: "t1", Closing: true},
		))
		assert.False(t, physical.currentSpanTracker().HasSpan("t1"), "same-session scope rotation must not skip atomic Closing commit")
	})

	t.Run("withSpanSnapshot Opening row does not self-connect when SpanID is already active", func(t *testing.T) {
		t.Parallel()
		_, rawSink, _ := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		rawSink.OpenSpan("s1", "")
		captured := rawSink.CaptureMessage(
			agent.MessageContent{Original: []byte(`{"type":"assistant","id":"reopen-s1"}`)},
			agent.SpanInfo{SpanID: "s1", Opening: true},
		)
		owner := captured.Publication.Owner().(*transcriptOwner)
		parsed := parseSpanLinesJSON(t, owner.spanLines)
		require.Len(t, parsed, 1)
		require.NotNil(t, parsed[0])
		assert.Equal(t, SpanLineActive, parsed[0].Type, "Opening row must not self-connect with connector when SpanID is already active")
	})

	t.Run("PersistMessage with ExtraCloses drops output tails for every closed span", func(t *testing.T) {
		t.Parallel()
		_, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		rawSink.UpdateSessionID("s1")
		rawSink.OpenSpan("t1", "")
		rawSink.OpenSpan("t2", "")
		rawSink.ReportProgress(agent.OutputTailProgress("t1", "out1", false))
		rawSink.ReportProgress(agent.OutputTailProgress("t2", "out2", false))
		require.Len(t, physical.progress.tailSnapshots(), 2)

		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"user","id":"close-both"}`)},
			agent.SpanInfo{SpanID: "t1", Closing: true, ExtraCloses: []string{"t2"}},
		))
		assert.Empty(t, physical.progress.tailSnapshots(), "ExtraCloses spans must drop their running output tails on close")
	})

	t.Run("stale TranscriptFrameSpans blocks SetSpanType and ReserveSpanColor on live tracker", func(t *testing.T) {
		t.Parallel()
		svc, rawSink, physical := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		rawSink.UpdateSessionID("s1")
		svc.Output.NoteAgentProcessStarted("agent-1")
		captured := rawSink.CaptureMessage(agent.MessageContent{}, agent.SpanInfo{})
		staleSpans := captured.Publication.Owner().(*transcriptOwner).TranscriptFrameSpans()

		// Swap turnPublisher so staleSpans is no longer the current live sink while still sharing the live tracker.
		svc.Output.turnPublisher.Store("agent-1", new(int))

		staleSpans.SetSpanType("stale-tool", "Bash")
		color := staleSpans.ReserveSpanColor("stale-tool", "")
		assert.Empty(t, physical.currentSpanTracker().GetSpanType("stale-tool"), "stale frame scope must not mutate live spanTypes")
		assert.Zero(t, color, "stale frame scope must not reserve colors on live tracker")
	})

	t.Run("UpdateSessionHandle keeps agent_session_id immutable for ReadToolRequest, controls, input_reply, and restart", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, rawSink, physical := newTestAgentSink(t, "pi-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI)
		rawSink.UpdateSessionID("s1")
		rawSink.UpdateSessionHandle("/orig/s1.jsonl")

		// Seed a queued user input bound to turn-1, plus a tool request, cached permission check, and blocking control under immutable s1.
		_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
			ID:                 "msg-user-1",
			AgentID:            "pi-1",
			AgentSessionID:     "s1",
			Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			Content:            []byte(`{"content":"hello"}`),
			ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			SpanLines:          "[]",
			NativeInputID:      "in-1",
		})
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `UPDATE messages SET from_input_queue = 1 WHERE agent_id = ? AND id = ?`, "pi-1", "msg-user-1")
		require.NoError(t, err)
		require.NoError(t, rawSink.BindNativeInputTurn(agent.NativeInputReceipt{SessionID: "s1", InputID: "in-1"}, "turn-1"))

		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"tool_execution_start","toolCallId":"call-1"}`), NativeInputID: "in-1", NativeTurnID: "turn-1"},
			agent.SpanInfo{SpanID: "call-1", SpanType: "bash", Opening: true},
		))
		rawSink.BroadcastSessionInfo(permissionCheckInfo("s1", "call-1", true))
		require.Len(t, physical.permissionCheckSnapshots(), 1)
		require.NoError(t, rawSink.PublishControlRequest(agent.ControlRequest{
			RequestID:      "req-s1",
			AgentSessionID: "s1",
			NativeTurnID:   "turn-1",
			NativeInputIDs: []string{"in-1"},
			Payload:        []byte(`{"type":"control_request","request_id":"req-s1","request":{"tool_name":"bash"}}`),
			SpanID:         "call-1",
		}))

		// Relocate the session file path via UpdateSessionHandle.
		rawSink.UpdateSessionHandle("/moved/s1.jsonl")

		dbAgent, err := svc.Queries.GetAgentByID(ctx, "pi-1")
		require.NoError(t, err)
		assert.Equal(t, "s1", dbAgent.AgentSessionID)
		assert.Equal(t, "/moved/s1.jsonl", dbAgent.ResumeHandle)
		assert.Equal(t, "/moved/s1.jsonl", storedResumeHandle(dbAgent))

		// ReadToolRequest still finds call-1 under immutable s1.
		storedTool, err := rawSink.ReadToolRequest("call-1")
		require.NoError(t, err)
		require.NotNil(t, storedTool, "ReadToolRequest must find tool rows persisted under immutable agent_session_id")

		// Clearing permission check under s1 removes the cached entry.
		rawSink.BroadcastSessionInfo(permissionCheckInfo("s1", "call-1", nil))
		assert.Empty(t, physical.permissionCheckSnapshots())

		// input_reply.sql joins and inputWaitingForUser keep matching across the handle relocation.
		replyState, err := svc.Queries.GetInputReplyState(ctx, db.GetInputReplyStateParams{
			AgentID:    "pi-1",
			InputID:    "msg-user-1",
			UserSource: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		})
		require.NoError(t, err)
		assert.Equal(t, "s1", replyState.AgentSessionID)
		assert.Equal(t, "s1", replyState.CurrentAgentSessionID)
		assert.True(t, svc.inputWaitingForUser("pi-1", replyState))

		// Re-publishing the same blocking control under s1 reuses its claim token.
		beforeClaim := requireLookupControlRequest(t, ctx, svc.Output, "pi-1", "req-s1").ClaimToken
		require.NoError(t, rawSink.PublishControlRequest(agent.ControlRequest{
			RequestID:      "req-s1",
			AgentSessionID: "s1",
			NativeTurnID:   "turn-1",
			NativeInputIDs: []string{"in-1"},
			Payload:        []byte(`{"type":"control_request","request_id":"req-s1","request":{"tool_name":"bash"}}`),
			SpanID:         "call-1",
		}))
		afterClaim := requireLookupControlRequest(t, ctx, svc.Output, "pi-1", "req-s1").ClaimToken
		assert.Equal(t, beforeClaim, afterClaim)

		// Publishing a non-blocking control stamped with immutable s1 succeeds after handle relocation.
		require.NoError(t, rawSink.PublishControlRequest(agent.ControlRequest{
			RequestID:      "req-nb-s1",
			AgentSessionID: "s1",
			NonBlocking:    true,
			Payload:        []byte(`{"type":"control_request","request_id":"req-nb-s1","request":{"tool_name":"AskUserQuestion"}}`),
		}))
		nbStored := requireLookupControlRequest(t, ctx, svc.Output, "pi-1", "req-nb-s1")
		assert.Equal(t, "req-nb-s1", nbStored.RequestID)

		// Simulate Worker restart: recreate OutputHandler against the same SQLite DB and restore sink session.
		restartedOutput := NewOutputHandler(svc.DB, svc.Queries, svc.Watchers, svc.Agents, nil, svc.Clock)
		restartedSink, _ := restartedOutput.NewRootSink("pi-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI)
		restartedSink.UpdateSessionID("s1")
		restartedSink.UpdateSessionHandle("/moved/s1.jsonl")

		// Rows written after restart join with pre-relocation rows via input_reply.sql and ReadToolRequest.
		require.NoError(t, restartedSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{
				Original:         []byte(`{"type":"message_end","text":"done"}`),
				NativeInputID:    "in-1",
				NativeTurnID:     "turn-1",
				InputTurnOutcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
			},
			agent.SpanInfo{SpanID: "call-1", Closing: true},
		))
		restartedTool, err := restartedSink.ReadToolRequest("call-1")
		require.NoError(t, err)
		require.NotNil(t, restartedTool, "ReadToolRequest must find pre-relocation rows after Worker restart")

		replyMsgs, err := svc.Queries.ListInputReplyMessages(ctx, db.ListInputReplyMessagesParams{
			AgentID:    "pi-1",
			InputID:    "msg-user-1",
			UserSource: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			CursorSeq:  0,
			PageSize:   20,
		})
		require.NoError(t, err)
		require.Len(t, replyMsgs, 2, "ListInputReplyMessages must join pre-relocation and post-restart rows under immutable agent_session_id")
		afterState, err := svc.Queries.GetInputReplyState(ctx, db.GetInputReplyStateParams{
			AgentID:    "pi-1",
			InputID:    "msg-user-1",
			UserSource: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED), afterState.Outcome)
	})

	t.Run("non-Claude ResetSpanTracker rebinds live tracker and invalidates pre-reset captures", func(t *testing.T) {
		t.Parallel()
		svc, rawSink, physical := newTestAgentSink(t, "codex-reset", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
		rawSink.OpenSpan("s0", "")
		captured := rawSink.CaptureMessage(agent.MessageContent{Original: []byte(`{"pre":"reset"}`)}, agent.SpanInfo{})
		beforeTracker := physical.currentSpanTracker()

		svc.Output.ResetSpanTracker("codex-reset")
		assert.NotSame(t, beforeTracker, physical.currentSpanTracker(), "ResetSpanTracker must rebind a fresh SpanTracker for non-Claude providers")
		assert.False(t, captured.Publication.Owner().(*transcriptOwner).IsSpanCurrent(), "pre-reset capture must not retain span authority after ResetSpanTracker")
	})

	t.Run("non-Claude physical root replacement separates durable child trackers", func(t *testing.T) {
		t.Parallel()
		svc, root, _ := newTestAgentSink(t, "codex-root", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
		childID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole:     bgtask.RoleChildActivity,
			ProviderChildKey: "child-1",
			Title:            "Child",
		})
		require.NoError(t, err)
		prior := root.AcquireChildStateSink(childID)
		prior.Sink.OpenSpan("old-span", "")

		successor := newTestRootOutputSink(t, svc.Output, "codex-root", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
		_ = successor.AcquireChildStateSink(childID)
		liveChild := requireChildOutputSink(t, requireRootOutputSink(t, svc.Output, "codex-root"), childID)
		assert.Empty(t, liveChild.currentSpanTracker().ActiveSpans(), "replacement root child sink must start with a fresh SpanTracker")
	})

	t.Run("persistMessageRow is atomic with concurrent ResetSpans", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, rawSink, physical := newTestAgentSink(t, "race-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		// Stretch createMessageRow so a concurrent ResetSpans lands in the
		// snapshot-to-commit window if liveTracker.mu is released before createMessageRow.
		_, err := svc.DB.ExecContext(ctx, `
			CREATE TRIGGER stretch_message_insert BEFORE INSERT ON messages
			WHEN NEW.span_id LIKE 's2-%'
			BEGIN
				SELECT CASE WHEN (
					WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < 100000)
					SELECT COUNT(*) FROM c
				) < 0 THEN RAISE(ABORT, 'impossible') END;
			END;
		`)
		require.NoError(t, err)

		sawDepthOne := false
		for i := range 5 {
			rawSink.ResetSpans()
			rawSink.OpenSpan("s1", "")
			spanID := fmt.Sprintf("s2-%d", i)
			entered := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(1)
			var persistErr error
			go func() {
				defer wg.Done()
				close(entered)
				persistErr = rawSink.PersistMessage(
					leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
					agent.MessageContent{Original: []byte(`{"child":"open"}`)},
					agent.SpanInfo{SpanID: spanID, ParentSpanID: "s1", Opening: true},
				)
			}()
			<-entered
			time.Sleep(time.Duration(i+1) * time.Millisecond)
			rawSink.ResetSpans()
			wg.Wait()
			require.NoError(t, persistErr)

			rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "race-agent"})
			require.NoError(t, err)
			last := rows[len(rows)-1]
			if last.Depth == 1 {
				sawDepthOne = true
				require.False(t, physical.currentSpanTracker().HasSpan(spanID),
					"iteration %d: row saw s1 open before ResetSpans (depth=1), so ResetSpans must not have interleaved before Commit and left %s resurrected", i, spanID)
			}
		}
		require.True(t, sawDepthOne, "expected at least one iteration where PersistMessage snapshotted s1 before ResetSpans")
	})

	t.Run("duplicate idempotency key and validation failure do not open or close live spans", func(t *testing.T) {
		t.Parallel()
		_, rawSink, physical := newTestAgentSink(t, "dup-span-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		rawSink.UpdateSessionID("sess-1")

		// Open via PersistMessage(Opening: true) with an idempotency key, then close it.
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"open"}`), IdempotencyKey: "k-open"},
			agent.SpanInfo{SpanID: "t-1", SpanType: "Bash", Opening: true},
		))
		require.True(t, physical.currentSpanTracker().HasSpan("t-1"))
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"close"}`), IdempotencyKey: "k-close"},
			agent.SpanInfo{SpanID: "t-1", SpanType: "Bash", Closing: true},
		))
		require.False(t, physical.currentSpanTracker().HasSpan("t-1"))

		// Replaying the opening row with the same IdempotencyKey hits sql.ErrNoRows
		// and must not resurrect the closed span.
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"open"}`), IdempotencyKey: "k-open"},
			agent.SpanInfo{SpanID: "t-1", SpanType: "Bash", Opening: true},
		))
		assert.False(t, physical.currentSpanTracker().HasSpan("t-1"))

		// A validation error before DB insert must not open a span either.
		err := rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"bad"}`), Metadata: []byte(`not-json`)},
			agent.SpanInfo{SpanID: "t-bad", SpanType: "Bash", Opening: true},
		)
		require.Error(t, err)
		assert.False(t, physical.currentSpanTracker().HasSpan("t-bad"))
	})

	t.Run("unbound sink admits explicit row session ID for spans while bound sink rejects foreign session", func(t *testing.T) {
		t.Parallel()
		_, rawSink, physical := newTestAgentSink(t, "unbound-span-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

		// Before UpdateSessionID binds a native session, explicit row session IDs
		// (as child sinks write) still commit row-coupled span transitions.
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"child-open"}`), AgentSessionID: "child-session"},
			agent.SpanInfo{SpanID: "s-unbound", SpanType: "bash", Opening: true},
		))
		assert.True(t, physical.currentSpanTracker().HasSpan("s-unbound"))
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"child-close"}`), AgentSessionID: "child-session"},
			agent.SpanInfo{SpanID: "s-unbound", SpanType: "bash", Closing: true},
		))
		assert.False(t, physical.currentSpanTracker().HasSpan("s-unbound"))

		// Once bound to "session-2", rows tagged with retired "session-1" must not
		// open or close spans on session-2's live SpanTracker.
		rawSink.UpdateSessionID("session-2")
		rawSink.OpenSpan("live-s2", "")
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"retired-open"}`), AgentSessionID: "session-1"},
			agent.SpanInfo{SpanID: "retired-span", SpanType: "bash", Opening: true},
		))
		assert.False(t, physical.currentSpanTracker().HasSpan("retired-span"))
		require.NoError(t, rawSink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"retired-close"}`), AgentSessionID: "session-1"},
			agent.SpanInfo{SpanID: "live-s2", SpanType: "bash", Closing: true},
		))
		assert.True(t, physical.currentSpanTracker().HasSpan("live-s2"))
	})
}
