package service

import (
	"encoding/json"
	"testing"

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
	connectorSpanID := resolveConnectorSpanID("tool-1", "", "subagent", false)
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

	connectorSpanID := resolveConnectorSpanID("tool-1", "", "subagent", true)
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

	// A top-level tool_use (no parent span) should have no connector.
	tracker := &SpanTracker{}

	connectorSpanID := resolveConnectorSpanID("tool-1", "", "", false)
	_, lines, _ := tracker.Snapshot("", connectorSpanID, false)
	assert.Equal(t, "[]", lines)
}

func TestSpanTracker_ExplicitClosingConnectorUsesOverride(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("subagent", "")

	connectorSpanID := resolveConnectorSpanID("wait-1", "subagent", "", true)
	_, lines, _ := tracker.Snapshot("", connectorSpanID, true)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, SpanLineConnectorEnd, parsed[0].Type,
		"explicit connector override should let a spanless message close its parent span")
}

func TestAtomicPersistMessageBranches(t *testing.T) {
	t.Parallel()

	t.Run("Opening and ExtraOpens commit atomically and never self-connect on raw retry", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		physical := requireRootOutputSink(t, svc.Output, "agent-1")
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
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		physical := requireRootOutputSink(t, svc.Output, "agent-1")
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
		if physical.activePermissionChecks == nil {
			physical.activePermissionChecks = make(map[permissionCheckKey]json.RawMessage)
		}
		physical.activePermissionChecks[permissionCheckKey{spanID: "s1"}] = json.RawMessage(`{}`)
		physical.activePermissionChecks[permissionCheckKey{spanID: "s2"}] = json.RawMessage(`{}`)
		physical.sessionInfoMu.Unlock()

		seqBefore := svc.Output.activitySeq.Load()
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"close":true}`)},
			agent.SpanInfo{SpanID: "s1", SpanType: "Read", Closing: true, ExtraCloses: []string{"s2"}},
		))
		svc.Output.WaitActivityRefreshes()

		assert.False(t, physical.currentSpanTracker().HasActiveSpans())
		physical.sessionInfoMu.Lock()
		assert.Empty(t, physical.activePermissionChecks, "closing both spans must prune both permission checks")
		physical.sessionInfoMu.Unlock()
		assert.Greater(t, svc.Output.activitySeq.Load(), seqBefore, "emptying active spans must publish root span activity")
	})

	t.Run("duplicate IdempotencyKey does not mutate SpanTracker", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		physical := requireRootOutputSink(t, svc.Output, "agent-1")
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

	t.Run("precomputedSpans preserves scope geometry while applying transitions atomically to liveTracker", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_KIMI_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_KIMI_CODE)
		physical := requireRootOutputSink(t, svc.Output, "agent-1")
		rawSink.UpdateSessionID("kimi-sess-1")
		rawSink.OpenSpan("live-only", "")

		anchor := agent.CaptureTranscript(rawSink, agent.MessageContent{AgentSessionID: "kimi-sess-1"}, agent.SpanInfo{})
		scope, err := rawSink.TranscriptScopeFor(anchor)
		require.NoError(t, err)

		color := scope.ReserveSpanColor("scoped-1", "")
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

		require.NoError(t, openCap.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
		// Opening applied atomically to liveTracker with exact color c, while row kept scope's empty precomputed spanLines.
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

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		assert.Equal(t, "[]", rows[0].SpanLines, "precomputed opening row must preserve scope.tracker geometry without live-only")
		closeLines := parseSpanLinesJSON(t, rows[1].SpanLines)
		require.Len(t, closeLines, 1)
		assert.Equal(t, "scoped-1", closeLines[0].SpanID)
		assert.Equal(t, SpanLineConnectorEnd, closeLines[0].Type)
	})

	t.Run("persistMessageWithTodoEvent closes span atomically before todo update", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		physical := requireRootOutputSink(t, svc.Output, "agent-1")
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
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "root-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		parent := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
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
		assert.True(t, owner.frozen)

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
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "pi-agent", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "pi-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI)
		physical := requireRootOutputSink(t, svc.Output, "pi-agent")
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
		c0 := ordered.ReserveSpanColor("s0", "")
		require.NoError(t, ordered.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"open"}`)},
			agent.SpanInfo{SpanID: "s0", SpanType: "Bash", SpanColor: c0, Opening: true},
		))
		ordered.OpenSpan("s0", "")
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
		assert.Equal(t, "/moved/s1.jsonl", dbAgent.AgentSessionID)
		assert.Zero(t, dbAgent.SessionStartSeq)
		hasUser, err = svc.Queries.HasUserMessages(ctx, "pi-agent")
		require.NoError(t, err)
		assert.True(t, hasUser, "UpdateSessionHandle must preserve HasUserMessages")

		// Release blocker and flush: queued close row + CloseSpan must close s0 cleanly.
		blocker.Discard()
		require.NoError(t, queue.Flush())
		assert.False(t, physical.currentSpanTracker().HasSpan("s0"), "flushed closing row must close s0")

		// Now open s1, block queue, queue ResetSpans, and switch to replacement session via UpdateSessionID.
		c1 := ordered.ReserveSpanColor("s1", "")
		require.NoError(t, ordered.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"tool":"s1"}`)},
			agent.SpanInfo{SpanID: "s1", SpanType: "Bash", SpanColor: c1, Opening: true},
		))
		ordered.OpenSpan("s1", "")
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
