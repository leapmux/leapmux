package muse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testAgent(t *testing.T) (*Agent, *agenttest.Sink) {
	t.Helper()
	return testAgentWithClock(t, nil)
}

func testAgentWithClock(t *testing.T, clock quartz.Clock) (*Agent, *agenttest.Sink) {
	t.Helper()
	a, sink, _ := testAgentWithCancel(t, clock)
	return a, sink
}

// testAgentWithCancel also returns the cancel of the agent context, which ends the
// background work of the agent as a stopped host does.
func testAgentWithCancel(t *testing.T, clock quartz.Clock) (*Agent, *agenttest.Sink, context.CancelFunc) {
	t.Helper()
	sink := &agenttest.Sink{}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan struct{})
	a := &Agent{dispatcher: &outputDispatcher{}, connection: &connection{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "muse-test", ProviderName: "Muse Code", Ctx: ctx, Cancel: cancel, Stdin: &agenttest.Stdin{}, ProcessDone: done, Clock: clock})}, sink: agent.NewProviderServices(sink), sessionID: "session", settings: optionmap.Map{agent.OptionIDModel: "native"}, sessions: make(map[string]*sessionState)}
	t.Cleanup(func() { close(done); a.Process.Stop() })
	a.sessions["session"] = &sessionState{sink: a.sink, items: make(map[string]*itemState), completed: make(map[string]turnCompletionState), log: newNativeLog("session")}
	return a, sink, cancel
}
func feed(t *testing.T, a *Agent, method string, params any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	assert.NoError(t, err)
	a.HandleOutput(raw)
	return raw
}
func TestMuseTurnFrames(t *testing.T) {
	agenttest.AssertTurnFrames(t, []agenttest.TurnFrameCase{
		{Name: "starts", Line: `{"method":"turn/started","params":{"sessionId":"session","turnId":"turn"}}`, Moves: true},
		{Name: "completes", Line: `{"method":"turn/completed","params":{"sessionId":"session","turnId":"turn","terminal":"completed"}}`, Moves: true},
		{Name: "foreign session", Line: `{"method":"turn/started","params":{"sessionId":"foreign","turnId":"turn"}}`},
		{Name: "unknown notification", Line: `{"method":"future/event","params":{"sessionId":"session"}}`},
	}, func(t *testing.T, tc agenttest.TurnFrameCase) []bool {
		a, sink := testAgent(t)
		if tc.Name == "completes" {
			a.sessions["session"].turnID = "turn"
		}
		a.HandleOutput([]byte(tc.Line))
		return sink.TurnActiveCalls
	})
}
func TestMuseRejectsMissingAndReplacedSessions(t *testing.T) {
	a, _ := testAgent(t)
	agenttest.AssertRejectsMissingAndReplacedSessions(t, a)
}
func TestMuseBusyRefusalRepublishesTheTurn(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	agenttest.AssertBusyRefusalRepublishesTheTurn(t, sink, a, agenttest.SendInput(a, "later", nil))
}
func TestMuseRisingTurnTokens(t *testing.T) {
	a, sink := testAgent(t)
	agenttest.AssertRisingTurnTokens(t, sink, a)
}
func TestMusePreservesDistinctItemsWithARepeatedCallID(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	for _, id := range []string{"first", "second"} {
		item := resultItem(id, "same", "origin")
		item.Item.Revision = 1
		item.Item.Status = "inProgress"
		feed(t, a, "item/started", item)
		item.Item.Revision = 2
		item.Item.Status = "completed"
		item.Item.VisibleOutput = id
		raw := feed(t, a, "item/completed", item)
		a.HandleOutput(raw)
	}
	messages := sink.Messages()
	require.Len(t, messages, 4)
	assert.Equal(t, "first", messages[0].SpanID)
	assert.Equal(t, "second", messages[2].SpanID)
	feed(t, a, "turn/completed", map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "completed"})
	assert.Equal(t, []string{"turn_active:true", "turn_end", "turn_active:false"}, sink.TurnLifecycle())
}

func TestMuseChildStatusUsesTheGenericFinalState(t *testing.T) {
	assert.Equal(t, bgtask.StatusFailed, childStatusResult("failed", "closing"))
	assert.Equal(t, bgtask.StatusSucceeded, childStatusResult("completed", "recoveryPending"))
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, childStatusResult("futureFinal", "completed"))
}

func TestRetiredRootFramesDoNotPublishReplacementActivity(t *testing.T) {
	a, sink := testAgent(t)
	retired := a.sessions["session"]
	a.sessionID = "replacement"
	a.sessions["replacement"] = &sessionState{sink: a.sink, turnID: "replacement-turn", items: make(map[string]*itemState), completed: make(map[string]turnCompletionState), log: newNativeLog("replacement")}

	feed(t, a, methodTurnStarted, map[string]any{"sessionId": "session", "turnId": "retired-turn"})
	retired.turnID = "retired-turn"
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "retired-turn", "terminal": contracts.MuseTurnOutcomeCompleted})

	assert.Equal(t, []string{"turn_end"}, sink.TurnLifecycle())
	assert.Equal(t, "replacement-turn", a.sessions["replacement"].turnID)
}

func TestMalformedCompletionDoesNotConsumeTheTurn(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": true})
	assert.Equal(t, "turn", a.sessions["session"].turnID)
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCompleted})
	assert.Equal(t, []string{"turn_active:true", "turn_end", "turn_active:false"}, sink.TurnLifecycle())
}

func TestFinalItemReplayRetriesAFailedPersistence(t *testing.T) {
	a, sink := testAgent(t)
	sink.PersistErr = errors.New("store unavailable")
	item := resultItem("item", "call", "origin")
	item.Item.Revision = 1
	item.Item.Status = contracts.MuseItemStatusCompleted
	raw := feed(t, a, contracts.MuseMethodItemCompleted, item)
	assert.Zero(t, a.sessions["session"].items["item"].retainedRevision)

	sink.PersistErr = nil
	a.HandleOutput(raw)
	assert.Equal(t, int64(1), a.sessions["session"].items["item"].retainedRevision)
}

type nativeItemCaptureSink struct {
	*agenttest.Sink
	captures int
}

func (s *nativeItemCaptureSink) CaptureMessage(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
	if len(content.Original) > 0 {
		s.captures++
	}
	return s.Sink.CaptureMessage(content, span)
}

func TestRetainedNativeItemDoesNotSubmitAnotherCopyOnReplay(t *testing.T) {
	a, sink := testAgent(t)
	var queue agent.OutputQueue
	counted := &nativeItemCaptureSink{Sink: sink}
	a.sink = agent.NewOrderedProviderServices(&queue, agent.NewProviderServices(counted))
	a.sessions["session"].sink = a.sink
	sink.PersistErr = assert.AnError
	item := resultItem("item", "call", "origin")
	item.Item.Revision, item.Item.Status = 1, contracts.MuseItemStatusCompleted
	raw := feed(t, a, contracts.MuseMethodItemCompleted, item)
	require.True(t, queue.HasPending())
	require.Equal(t, 1, counted.captures)
	a.HandleOutput(raw)
	assert.Equal(t, 1, counted.captures, "the retained row owns the retry and its publication")
	sink.PersistErr = nil
	require.NoError(t, queue.Flush())
	attempts := 0
	for _, message := range sink.Messages() {
		if message.SpanID == "item" && string(message.Content) == string(raw) {
			attempts++
		}
	}
	assert.Equal(t, 2, attempts, "the fake records one refused attempt and one successful write")
	stored, err := a.sink.ReadToolResultForSession("item", "session")
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, raw, stored.Content.Original)
	assert.False(t, queue.HasPending())
}

func childStatusResult(status, controlStatus string) bgtask.Status {
	return resolvedChildStatus(nativeItem{Status: status, ControlStatus: controlStatus})
}

type finalizationSink struct {
	*agenttest.Sink
	failMessage int
	failEnd     int
	successful  []agenttest.Message
}

func (s *finalizationSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if s.failMessage > 0 {
		s.failMessage--
		return errors.New("message store unavailable")
	}
	s.successful = append(s.successful, agenttest.Message{Content: append([]byte(nil), content.Original...), AgentSessionID: content.AgentSessionID, Completion: content.Completion, SpanID: span.SpanID})
	return s.Sink.PersistMessage(source, content, span)
}

func (s *finalizationSink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	if s.failEnd > 0 {
		s.failEnd--
		return errors.New("turn store unavailable")
	}
	s.successful = append(s.successful, agenttest.Message{Content: append([]byte(nil), content.Original...), AgentSessionID: content.AgentSessionID, Completion: content.Completion, TurnEnd: true})
	return s.Sink.PersistTurnEnd(content, span)
}

func testFinalizationAgent(t *testing.T) (*Agent, *finalizationSink) {
	t.Helper()
	a, recording := testAgent(t)
	sink := &finalizationSink{Sink: recording}
	a.sink = agent.NewProviderServices(sink)
	a.sessions["session"].sink = a.sink
	return a, sink
}

func TestUnknownTurnOutcomeRetainsContentWithoutInventingAnError(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	a.sessions["session"].generation.Append("text", agent.AssembledMessageKindText, "native partial text", providerkit.JoinVerbatim)
	item := resultItem("unfinished-tool", "call", "origin")
	item.Item.Revision = 1
	item.Item.Status = contracts.MuseItemStatusInProgress
	feed(t, a, contracts.MuseMethodItemStarted, item)
	divider := feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "futureFinal"})
	retained := 0
	for _, message := range sink.successful {
		if message.Completion == "" {
			continue
		}
		retained++
		assert.Equal(t, agent.MessageCompletion("finished"), message.Completion)
		assert.Equal(t, "session", message.AgentSessionID)
		if message.TurnEnd {
			assert.Equal(t, divider, message.Content)
		} else {
			assert.NotEqual(t, "unfinished-tool", message.SpanID, "an unknown non-interrupted outcome keeps the running tool open")
			var text map[string]any
			require.NoError(t, json.Unmarshal(message.Content, &text))
			assert.Equal(t, "native partial text", text["text"])
			assert.Equal(t, "finished", text["completion"])
		}
	}
	assert.Equal(t, 2, retained)
	assert.Empty(t, a.sessions["session"].turnID)
}

func TestCompletionReplayRetriesOnlyUnfinishedWrites(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	a.sessions["session"].generation.Append("text", agent.AssembledMessageKindText, "partial", providerkit.JoinVerbatim)
	sink.failEnd = 1
	raw := feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled})
	a.HandleOutput(raw)
	require.Len(t, sink.successful, 2)
	assert.False(t, sink.successful[0].TurnEnd)
	assert.True(t, sink.successful[1].TurnEnd)
	assert.Equal(t, raw, sink.successful[1].Content)
	assert.Equal(t, agent.MessageCompletionInterrupted, sink.successful[0].Completion)
	assert.Equal(t, agent.MessageCompletionInterrupted, sink.successful[1].Completion)
	a.HandleOutput(raw)
	assert.Len(t, sink.successful, 2)
}

func TestLaterTurnKeepsTheOriginalFailedCompletion(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "first")
	a.sessions["session"].generation.Append("first-text", agent.AssembledMessageKindText, "first partial", providerkit.JoinVerbatim)
	sink.failMessage = 1
	first := feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "first", "terminal": contracts.MuseTurnOutcomeCancelled})
	a.startTurn("session", "second")
	a.sessions["session"].generation.Append("second-text", agent.AssembledMessageKindText, "second partial", providerkit.JoinVerbatim)
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "second", "terminal": contracts.MuseTurnOutcomeCompleted})
	require.Len(t, sink.successful, 4)
	_, text, ended, ok := agenttest.DecodeAssembledMessage(sink.successful[0].Content)
	require.True(t, ok)
	assert.Equal(t, "first partial", text)
	assert.Equal(t, agent.MessageCompletionInterrupted, ended)
	assert.Equal(t, first, sink.successful[1].Content)
	assert.True(t, sink.successful[1].TurnEnd)
	_, text, ended, ok = agenttest.DecodeAssembledMessage(sink.successful[2].Content)
	require.True(t, ok)
	assert.Equal(t, "second partial", text)
	assert.Equal(t, agent.MessageCompletionComplete, ended)
}

func TestCompletionRetriesAFailedFinalNativeItem(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	item := resultItem("item", "call", "origin")
	item.Item.Revision = 1
	item.Item.Status = contracts.MuseItemStatusCompleted
	sink.failMessage = 1
	raw := feed(t, a, contracts.MuseMethodItemCompleted, item)
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCompleted})
	require.Len(t, sink.successful, 2)
	assert.Equal(t, raw, sink.successful[0].Content)
	assert.Equal(t, "session", sink.successful[0].AgentSessionID)
	assert.Equal(t, "item", sink.successful[0].SpanID)
	assert.True(t, sink.successful[1].TurnEnd)
}

func TestCompletedTurnsReleaseTheirCapturedWrites(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	for index := range 100 {
		id := "turn-" + jsonNumber(index)
		a.startTurn("session", id)
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": id, "terminal": contracts.MuseTurnOutcomeCompleted})
		assert.Empty(t, a.sessions["session"].finalizations)
	}
	assert.Len(t, sink.successful, 100)
}

func TestFinalizationReleasesSuccessfulWritesBeforeAnEndFailure(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	a.sessions["session"].generation.Append("text", agent.AssembledMessageKindText, "partial", providerkit.JoinVerbatim)
	sink.failEnd = 1
	raw := feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled})
	require.Len(t, a.sessions["session"].finalizations, 1)
	assert.Empty(t, a.sessions["session"].finalizations[0].messages)
	a.HandleOutput(raw)
	assert.Empty(t, a.sessions["session"].finalizations)
	assert.Len(t, sink.successful, 2)
}

func TestInterruptedTextKeepsItsOrderBeforeALaterTool(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	turn := "turn"
	text := itemParams{SessionID: "session", Item: nativeItem{ID: "text", Kind: contracts.MuseItemKindAgentMessage, TurnID: &turn, Revision: 1, Status: contracts.MuseItemStatusInProgress}}
	feed(t, a, contracts.MuseMethodItemStarted, text)
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "text", "viewCursor": "text-1", "delta": "before tool"})
	tool := resultItem("tool", "call", "origin")
	tool.Item.Revision = 1
	tool.Item.Status = contracts.MuseItemStatusInProgress
	feed(t, a, contracts.MuseMethodItemStarted, tool)
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled})
	require.Len(t, sink.successful, 4)
	_, partial, ended, ok := agenttest.DecodeAssembledMessage(sink.successful[1].Content)
	require.True(t, ok)
	assert.Equal(t, "before tool", partial)
	assert.Equal(t, agent.MessageCompletionInterrupted, ended)
	assert.Equal(t, "tool", sink.successful[2].SpanID)
	assert.True(t, sink.successful[3].TurnEnd)
}

func TestReasoningSummaryPartsKeepTheirBoundariesOnInterruption(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	turn := "turn"
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{SessionID: "session", Item: nativeItem{ID: "reasoning", Kind: contracts.MuseItemKindReasoning, TurnID: &turn, Revision: 1, Status: contracts.MuseItemStatusInProgress}})
	for index, part := range []struct{ field, text string }{{"summary.0", "first"}, {"summary.1", "second"}, {"summary.0", " part"}} {
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "reasoning", "viewCursor": "delta-" + jsonNumber(index), "field": part.field, "delta": part.text})
	}
	assert.Empty(t, sink.Messages(), "partial summaries are not transcript rows")
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled})
	var texts []string
	for _, message := range sink.Messages() {
		if _, text, _, ok := agenttest.DecodeAssembledMessage(message.Content); ok {
			texts = append(texts, text)
		}
	}
	assert.Equal(t, []string{"first", "second", " part"}, texts)
}

func TestTextItemsRejectDeltaFieldsForOtherKinds(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	turn := "turn"
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{SessionID: "session", Item: nativeItem{ID: "text", Kind: contracts.MuseItemKindAgentMessage, TurnID: &turn, Revision: 1, Status: contracts.MuseItemStatusInProgress}})
	for index, field := range []string{"output", "args", "summary.0", "summary.-1"} {
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "text", "viewCursor": "delta-" + jsonNumber(index), "field": field, "delta": "foreign"})
	}
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled})
	for _, message := range sink.Messages() {
		_, _, _, ok := agenttest.DecodeAssembledMessage(message.Content)
		assert.False(t, ok)
	}
}

func TestMuseHookRunPassingStoresNothing(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	for revision, status := range []string{"inProgress", "completed"} {
		feed(t, a, contracts.MuseMethodItemUpdated, map[string]any{
			"sessionId": "session", "item": map[string]any{
				"itemId": "hook", "revision": revision + 1, "kind": "hookRun", "status": status,
				"event": "Stop", "label": "post-turn", "runStatus": status, "turnId": "turn",
			},
		})
	}
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "completed"})
	require.Len(t, sink.Messages(), 1)
	assert.True(t, sink.Messages()[0].TurnEnd)
}

func TestMuseHookRunFailedPersists(t *testing.T) {
	for _, status := range []string{"failed", "timedOut", "rejected", "cancelled", "futureStatus"} {
		t.Run(status, func(t *testing.T) {
			a, sink := testAgent(t)
			// Muse run11 sends the hook event, label, and reason in the completed item.
			raw := feed(t, a, contracts.MuseMethodItemCompleted, map[string]any{
				"sessionId": "session", "item": map[string]any{
					"itemId": "hook", "revision": 2, "kind": "hookRun", "status": status,
					"event": "Stop", "label": "post-turn", "reason": "The hook refused the action.",
				},
			})
			a.HandleOutput(raw)
			require.Len(t, sink.Messages(), 1)
			assert.Equal(t, raw, sink.Messages()[0].Content)
		})
	}
}

func TestMuseRetryResolvesAtTheFirstDelta(t *testing.T) {
	for _, kind := range []string{"agentMessage", "reasoning"} {
		t.Run(kind, func(t *testing.T) {
			a, sink := testAgent(t)
			a.startTurn("session", "turn")
			feed(t, a, contracts.MuseMethodTurnRetryScheduled, map[string]any{"sessionId": "session", "turnId": "turn", "attempt": 1, "nextAttempt": 2, "maxAttempts": 10, "retryDelayMs": 1000, "reason": "The response ended early."})
			feed(t, a, contracts.MuseMethodItemStarted, map[string]any{"sessionId": "session", "item": map[string]any{"itemId": "answer", "kind": kind, "status": "inProgress", "revision": 1, "turnId": "turn"}})
			assert.Empty(t, sink.LeapMuxNotifications())
			field := "text"
			if kind == "reasoning" {
				field = "summary.0"
			}
			for _, cursor := range []string{"first", "second"} {
				feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "answer", "field": field, "delta": "new text", "viewCursor": cursor})
				require.Len(t, sink.LeapMuxNotifications(), 1)
				assert.Equal(t, contracts.NotificationTypeApiRetryResolved, sink.LeapMuxNotifications()[0][contracts.NotificationFieldType])
			}
		})
	}
}

func TestMuseRetryResolvesAfterProvenChildText(t *testing.T) {
	for _, kind := range []string{"agentMessage", "reasoning"} {
		for _, queued := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/queued=%t", kind, queued), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					a, root := testAgent(t)
					state, sink := nativeHistoryChild(t, a, root)
					state.childViewPrefix = childViewPrefixReady
					a.startTurn("child", "turn")
					t.Cleanup(a.viewWork.CloseAndWait)
					release := make(chan struct{})
					releaseProjection := sync.OnceFunc(func() { close(release) })
					t.Cleanup(releaseProjection)
					if queued {
						projected := make(chan struct{})
						first := true
						a.viewWork.Run("child", func() {
							a.syncView("child")
							if first {
								first = false
								close(projected)
								<-release
							}
						})
						<-projected
					}
					retry := []byte(mustMuseChoiceJSON(t, map[string]any{"method": contracts.MuseMethodTurnRetryScheduled, "params": map[string]any{"sessionId": "child", "turnId": "turn", "attempt": 1, "nextAttempt": 2, "maxAttempts": 10, "retryDelayMs": 1000}}))
					a.HandleOutput(provedChildFrame(t, a, state, retry))
					feed(t, a, contracts.MuseMethodItemStarted, map[string]any{"sessionId": "child", "viewCursor": "opened", "item": map[string]any{"itemId": "answer", "kind": kind, "status": "inProgress", "revision": 1, "turnId": "turn"}})
					field := "text"
					if kind == "reasoning" {
						field = "summary.0"
					}
					feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "child", "itemId": "answer", "field": field, "delta": "new text", "viewCursor": "delta"})
					synctest.Wait()
					assert.Empty(t, sink.LeapMuxNotifications(), "unanchored text cannot resolve the projected retry")
					completed := childHistoryItemEvent(t, "completed", json.RawMessage(mustMuseChoiceJSON(t, map[string]any{"itemId": "answer", "kind": kind, "status": "completed", "revision": 2, "turnId": "turn", "text": "new text"})), 2)
					a.HandleOutput(completed)
					releaseProjection()
					// Shutdown discards pending repeats. Let every projection finish first.
					synctest.Wait()
					require.True(t, a.viewWork.Idle())
					require.Len(t, sink.LeapMuxNotifications(), 1)
					assert.Equal(t, contracts.NotificationTypeApiRetryResolved, sink.LeapMuxNotifications()[0][contracts.NotificationFieldType])
					assert.Empty(t, root.LeapMuxNotifications())
				})
			})
		}
	}
}

func TestMuseRetryDoesNotResolveAfterTheTurnEnds(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	feed(t, a, contracts.MuseMethodTurnRetryScheduled, map[string]any{"sessionId": "session", "turnId": "turn", "nextAttempt": 2})
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "failed"})
	a.startTurn("session", "next")
	feed(t, a, contracts.MuseMethodItemStarted, map[string]any{"sessionId": "session", "item": map[string]any{"itemId": "answer", "kind": "agentMessage", "status": "inProgress", "revision": 1, "turnId": "next"}})
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "answer", "field": "text", "delta": "new text", "viewCursor": "first"})
	assert.Empty(t, sink.LeapMuxNotifications())
}

func TestMuseFailedAttemptCarriesItsNativeCompletion(t *testing.T) {
	for _, kind := range []string{"agentMessage", "reasoning", "toolCall"} {
		for _, scenario := range []struct {
			status string
			want   agent.MessageCompletion
		}{
			{"failed", agent.MessageCompletionError},
			{"timedOut", agent.MessageCompletionError},
			{"cancelled", agent.MessageCompletionInterrupted},
			{"completed", ""},
		} {
			for _, failedWrite := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/failed-write=%t", kind, scenario.status, failedWrite), func(t *testing.T) {
					a, sink := testAgent(t)
					a.startTurn("session", "turn")
					if failedWrite {
						sink.PersistErr = errors.New("The store is unavailable.")
					}
					// Muse run6 retains the failed attempt as a completed native item.
					raw := feed(t, a, contracts.MuseMethodItemCompleted, map[string]any{"sessionId": "session", "item": map[string]any{
						"itemId": "attempt", "kind": kind, "revision": 1, "status": scenario.status,
						"turnId": "turn", "text": "PARTIAL-ATTEMPT-ONE", "tool": "bash",
					}})
					sink.PersistErr = nil
					if failedWrite {
						feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "completed"})
					}
					require.NotEmpty(t, sink.Messages())
					message := sink.Messages()[0]
					assert.Equal(t, raw, message.Content)
					if kind == "toolCall" {
						assert.Empty(t, message.Completion)
					} else {
						assert.Equal(t, scenario.want, message.Completion)
					}
				})
			}
		}
	}
}

func TestMuseCompactionIsLiveUntilItsItemCompletes(t *testing.T) {
	for _, child := range []bool{false, true} {
		for _, outcome := range []string{"compacted", "noop", "failed", "cancelled"} {
			t.Run(fmt.Sprintf("child=%t/outcome=%s", child, outcome), func(t *testing.T) {
				a, root := testAgent(t)
				id, sink := "session", root
				if child {
					id, sink = "child-session", &agenttest.Sink{}
					a.sessions[id] = &sessionState{sink: agent.NewProviderServices(sink), childID: "child", parentSessionID: "session", items: make(map[string]*itemState), completed: make(map[string]turnCompletionState)}
				}
				a.viewWork.CloseAndWait()
				item := itemParams{SessionID: id, Item: nativeItem{ID: "compact", Kind: "compaction", Revision: 1, Status: "inProgress", Trigger: "manual"}}
				raw, err := json.Marshal(map[string]any{"method": contracts.MuseMethodItemStarted, "params": item})
				require.NoError(t, err)
				if child {
					raw = provedChildFrame(t, a, a.sessions[id], raw)
				}
				a.HandleOutput(raw)
				a.HandleOutput(raw)
				if child {
					a.syncView(id)
				}
				assert.Equal(t, []map[string]any{{contracts.SessionInfoKeyCompaction: map[string]any{contracts.CompactionFieldTrigger: "manual"}}}, sink.SessionInfos())
				assert.Empty(t, sink.Messages())
				assert.Empty(t, sink.PersistedNotifications())
				item.Item.Revision, item.Item.Status, item.Item.Outcome = 2, "completed", outcome
				raw, err = json.Marshal(map[string]any{"method": contracts.MuseMethodItemCompleted, "params": item})
				require.NoError(t, err)
				if child {
					raw = provedChildFrame(t, a, a.sessions[id], raw)
				}
				a.HandleOutput(raw)
				a.HandleOutput(raw)
				if child {
					a.syncView(id)
				}
				assert.Equal(t, map[string]any{contracts.SessionInfoKeyCompaction: nil}, sink.LastSessionInfo())
				require.Len(t, sink.PersistedNotifications(), 1)
				assert.Equal(t, raw, sink.PersistedNotifications()[0].Content)
				if child {
					assert.Empty(t, root.SessionInfos())
				}
			})
		}
	}
}

func TestMuseCompactionOutlivesTheModelTurn(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "turn")
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{SessionID: "session", Item: nativeItem{ID: "compact", Kind: "compaction", Revision: 1, Status: "inProgress"}})
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "completed"})
	assert.Equal(t, map[string]any{contracts.SessionInfoKeyCompaction: map[string]any{}}, sink.LastSessionInfo())
	assert.Empty(t, sink.LeapMuxNotifications())
	a.retireHost(agent.MessageCompletionError)
	assert.Equal(t, map[string]any{contracts.SessionInfoKeyCompaction: nil}, sink.LastSessionInfo())
}

func TestMuseHostExitWithoutNativeCompletionLeavesTheReplyUnproved(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.startTurn("session", "unfinished-turn")
	a.retireHost(agent.MessageCompletionError)
	rows := sink.Messages()
	require.Len(t, rows, 1)
	assert.Equal(t, "session", rows[0].AgentSessionID)
	assert.Equal(t, "unfinished-turn", rows[0].NativeTurnID)
	assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, rows[0].InputTurnOutcome)
}

func TestMuseCompactionEndWithoutStartClearsLiveState(t *testing.T) {
	a, sink := testAgent(t)
	feed(t, a, contracts.MuseMethodItemCompleted, itemParams{SessionID: "session", Item: nativeItem{ID: "compact", Kind: "compaction", Revision: 1, Status: "completed", Outcome: "failed"}})
	assert.Equal(t, map[string]any{contracts.SessionInfoKeyCompaction: nil}, sink.LastSessionInfo())
	require.Len(t, sink.PersistedNotifications(), 1)
}

type museCompactionSessionSwitchSink struct {
	agent.ProviderServices
	a    *Agent
	done chan struct{}
}

func (s *museCompactionSessionSwitchSink) PersistNotification(_ leapmuxv1.MessageSource, _ agent.MessageContent) (bool, error) {
	locked := make(chan struct{})
	go func() {
		s.a.stateMu.Lock()
		close(locked)
		s.a.sessionID = "replacement"
		s.a.stateMu.Unlock()
		close(s.done)
	}()
	<-locked
	return false, errors.New("The compaction write failed.")
}

func TestMuseCompactionDoesNotRaceASessionReplacement(t *testing.T) {
	a, _ := testAgent(t)
	a.sessions["replacement"] = &sessionState{sink: a.sink, items: make(map[string]*itemState), completed: make(map[string]turnCompletionState)}
	done := make(chan struct{})
	a.sessions["session"].sink = &museCompactionSessionSwitchSink{ProviderServices: a.sink, a: a, done: done}
	feed(t, a, contracts.MuseMethodItemCompleted, itemParams{SessionID: "session", Item: nativeItem{ID: "compact", Kind: "compaction", Revision: 1, Status: "completed", Outcome: "compacted"}})
	<-done
}

func TestMuseSubagentItemStoresNoRow(t *testing.T) {
	for _, kind := range []string{"subagent", "reminderChild"} {
		t.Run(kind, func(t *testing.T) {
			a, sink := testAgent(t)
			a.startTurn("session", "turn")
			a.sessions["child"] = &sessionState{sink: a.sink.ChildSink("child-agent"), childID: "child-agent", parentSessionID: "session", items: make(map[string]*itemState), completed: make(map[string]turnCompletionState)}
			turnID := "turn"
			item := itemParams{SessionID: "session", Item: nativeItem{ID: "child-item", Kind: kind, Revision: 1, Status: "completed", TurnID: &turnID, ChildSessionID: "child", SubagentID: "native-child", Objective: "Read the code"}}
			feed(t, a, contracts.MuseMethodItemCompleted, item)
			assert.Empty(t, sink.Messages())
			if kind == "subagent" {
				row, ok := sink.BackgroundTask(bgtask.NormalizeRowKey("session:child:native-child"))
				require.True(t, ok)
				assert.Equal(t, bgtask.StatusSucceeded, row.Status)
				assert.Equal(t, "child-agent", row.ChildAgentID)
			}
			feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "completed"})
			require.Len(t, sink.Messages(), 1)
			assert.True(t, sink.Messages()[0].TurnEnd)
		})
	}
}

func TestMuseToolCallArgumentsItemStoresNoRow(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			a.startTurn("session", "turn")
			turnID := "turn"
			feed(t, a, contracts.MuseMethodItemCompleted, itemParams{
				SessionID: "session",
				Item: nativeItem{
					ID:       "args-1",
					Kind:     museItemToolCallArguments,
					Revision: 2,
					Status:   status,
					TurnID:   &turnID,
					Tool:     "bash",
					CallID:   "call-1",
				},
			})
			assert.Empty(t, sink.Messages(), "live-only toolCallArguments must not persist as a transcript row")
			feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "completed"})
			require.Len(t, sink.Messages(), 1)
			assert.True(t, sink.Messages()[0].TurnEnd)
		})
	}
}

type museRetryOrderSink struct {
	agent.ProviderServices
	rows []string
}

func (s *museRetryOrderSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	s.rows = append(s.rows, "message")
	return s.ProviderServices.PersistMessage(source, content, span)
}

func (s *museRetryOrderSink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	s.rows = append(s.rows, "retry")
	return s.ProviderServices.PersistNotification(source, content)
}

func (s *museRetryOrderSink) PersistLeapMuxNotification(content map[string]any) {
	s.rows = append(s.rows, "resolution")
	s.ProviderServices.PersistLeapMuxNotification(content)
}

func (s *museRetryOrderSink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	s.rows = append(s.rows, "end")
	return s.ProviderServices.PersistTurnEnd(content, span)
}

// feedMuseRetryBeforeItemEnd uses the event order recorded in Muse run6.
func feedMuseRetryBeforeItemEnd(t *testing.T, a *Agent) itemParams {
	t.Helper()
	a.startTurn("session", "turn")
	turn := "turn"
	item := itemParams{SessionID: "session", Item: nativeItem{ID: "first", Kind: "agentMessage", Revision: 1, Status: "inProgress", TurnID: &turn}}
	feed(t, a, contracts.MuseMethodItemStarted, item)
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "first", "viewCursor": "first", "delta": "partial "})
	feed(t, a, contracts.MuseMethodTurnRetryScheduled, map[string]any{"sessionId": "session", "turnId": "turn", "nextAttempt": 2})
	return item
}

func TestMuseRetryNoticeFollowsTheFailedAttempt(t *testing.T) {
	a, base := testAgent(t)
	sink := &museRetryOrderSink{ProviderServices: a.sink}
	a.sink, a.sessions["session"].sink = sink, sink
	item := feedMuseRetryBeforeItemEnd(t, a)
	assert.Empty(t, sink.rows)
	item.Item.Status, item.Item.Revision, item.Item.Text = "failed", 2, "partial "
	feed(t, a, contracts.MuseMethodItemCompleted, item)
	assert.Equal(t, []string{"message", "retry"}, sink.rows)
	item.Item.ID, item.Item.Status, item.Item.Text, item.Item.Revision = "second", "inProgress", "", 1
	feed(t, a, contracts.MuseMethodItemStarted, item)
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "second", "viewCursor": "second", "delta": "answer"})
	assert.Equal(t, []string{"message", "retry", "resolution"}, sink.rows)
	require.Len(t, base.Messages(), 1)
	assert.Equal(t, agent.MessageCompletionError, base.Messages()[0].Completion)
}

func TestMuseRetryNoticeSurvivesATurnEndWithoutAnItemEnd(t *testing.T) {
	a, _ := testAgent(t)
	sink := &museRetryOrderSink{ProviderServices: a.sink}
	a.sink, a.sessions["session"].sink = sink, sink
	feedMuseRetryBeforeItemEnd(t, a)
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "failed"})
	assert.Equal(t, []string{"message", "retry", "end"}, sink.rows)
}

func TestMuseQueuedFailureKeepsTheTurnEndBeforeRelease(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.sink = agent.NewModelProgressResetSink(a.sink)
	a.sessions["session"].sink = a.sink
	feedMuseRetryBeforeItemEnd(t, a)
	sink.failMessage = 1
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "failed"})
	assert.Equal(t, []string{"turn_active:true", "turn_end", "turn_active:false"}, sink.TurnLifecycle())
	require.Len(t, sink.PersistedNotifications(), 1)
	require.Len(t, sink.Messages(), 2)
	assert.True(t, sink.Messages()[1].TurnEnd)
}

func TestMuseRetryResolvesBeforeTheFirstTool(t *testing.T) {
	for _, kind := range []string{"toolCall", "userShell"} {
		t.Run(kind, func(t *testing.T) {
			a, base := testAgent(t)
			sink := &museRetryOrderSink{ProviderServices: a.sink}
			a.sink, a.sessions["session"].sink = sink, sink
			a.startTurn("session", "turn")
			feed(t, a, contracts.MuseMethodTurnRetryScheduled, map[string]any{"sessionId": "session", "turnId": "turn", "nextAttempt": 2})
			turn := "turn"
			item := itemParams{SessionID: "session", Item: nativeItem{ID: "tool", Kind: kind, Tool: "bash", Revision: 1, Status: "inProgress", TurnID: &turn}}
			feed(t, a, contracts.MuseMethodItemStarted, item)
			if kind == "toolCall" {
				assert.Equal(t, []string{"retry", "resolution", "message"}, sink.rows)
				require.Len(t, base.LeapMuxNotifications(), 1)
			} else {
				assert.Equal(t, []string{"retry", "message"}, sink.rows)
				assert.Empty(t, base.LeapMuxNotifications(), "a user shell is not model output")
			}
		})
	}
}

func TestMuseQueuedFailuresHoldAllFinalRows(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.sink = agent.NewModelProgressResetSink(a.sink)
	a.sessions["session"].sink = a.sink
	feedMuseRetryBeforeItemEnd(t, a)
	sink.failMessage = 100
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "failed"})
	assert.Equal(t, []string{"turn_active:true"}, sink.TurnLifecycle())
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
	sink.failMessage = 0
	require.NoError(t, agent.FlushPendingOutput(a.sink))
	assert.Equal(t, []string{"turn_active:true", "turn_end", "turn_active:false"}, sink.TurnLifecycle())
	require.Len(t, sink.PersistedNotifications(), 1)
	require.Len(t, sink.Messages(), 2)
	assert.True(t, sink.Messages()[1].TurnEnd)
}

func TestMuseRetiredItemsKeepRowsWithoutLiveEffects(t *testing.T) {
	a, sink := testAgent(t)
	a.sessions["session"].retired = true
	a.sessionID = "replacement"
	a.sessions["replacement"] = &sessionState{sink: a.sink, items: make(map[string]*itemState), completed: make(map[string]turnCompletionState), log: newNativeLog("replacement")}
	sink.UpdateSessionID("replacement")
	item := resultItem("old-tool", "call", "origin")
	item.Item.Revision, item.Item.Status = 1, "inProgress"
	feed(t, a, contracts.MuseMethodItemStarted, item)
	item.Item.Revision, item.Item.Status = 2, "completed"
	feed(t, a, contracts.MuseMethodItemCompleted, item)
	feed(t, a, contracts.MuseMethodItemCompleted, itemParams{SessionID: "session", Item: nativeItem{ID: "old-workflow", Kind: "workflow", Status: "completed", Revision: 1, WorkflowRunID: "old-run"}})
	require.Len(t, sink.Messages(), 3)
	for _, message := range sink.Messages() {
		assert.Equal(t, "session", message.AgentSessionID)
	}
	assert.Empty(t, sink.OpenSpans())
	assert.Empty(t, sink.ClosedSpans())
	assert.Empty(t, sink.ProgressUpdates())
	assert.Empty(t, sink.BackgroundTasks())
	assert.Empty(t, sink.TurnActiveCalls)
}

func TestMuseQueuedToolStartOpensItsSpanAfterTheWrite(t *testing.T) {
	a, sink := testFinalizationAgent(t)
	a.sink = agent.NewModelProgressResetSink(a.sink)
	a.sessions["session"].sink = a.sink
	sink.failMessage = 1
	item := resultItem("tool", "call", "origin")
	item.Item.Revision, item.Item.Status = 1, "inProgress"
	feed(t, a, contracts.MuseMethodItemStarted, item)
	require.NoError(t, agent.FlushPendingOutput(a.sink))
	require.Len(t, sink.Messages(), 1)
	require.Len(t, sink.OpenSpans(), 1)
	assert.Equal(t, "tool", sink.OpenSpans()[0].SpanID)
}

func TestMuseHistoricalRetryDoesNotResolveTheCurrentTurn(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "old-turn")
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "old-turn", "terminal": "failed"})
	a.startTurn("session", "current-turn")
	// A recovered view page can contain a retry notice from an earlier turn.
	feed(t, a, contracts.MuseMethodTurnRetryScheduled, map[string]any{"sessionId": "session", "turnId": "old-turn", "nextAttempt": 2})
	turn := "current-turn"
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{SessionID: "session", Item: nativeItem{ID: "current-answer", Kind: "agentMessage", Revision: 1, Status: "inProgress", TurnID: &turn}})
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": "current-answer", "viewCursor": "current", "delta": "new answer"})
	assert.Empty(t, sink.LeapMuxNotifications())
	require.Len(t, sink.PersistedNotifications(), 1)
}

type nativeNotificationCaptureSink struct {
	*nativeItemCaptureSink
	failure error
}

func (s *nativeNotificationCaptureSink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	if s.failure != nil {
		return false, s.failure
	}
	return s.Sink.PersistNotification(source, content)
}

func TestRetainedMuseCompactionDoesNotSubmitAnotherCopyOnReplay(t *testing.T) {
	a, base := testAgent(t)
	counted := &nativeNotificationCaptureSink{nativeItemCaptureSink: &nativeItemCaptureSink{Sink: base}, failure: assert.AnError}
	var queue agent.OutputQueue
	a.sink = agent.NewOrderedProviderServices(&queue, agent.NewProviderServices(counted))
	a.sessions["session"].sink = a.sink
	item := itemParams{SessionID: "session", Item: nativeItem{ID: "compact", Kind: contracts.MuseItemKindCompaction, Revision: 1, Status: contracts.MuseItemStatusCompleted, Outcome: "compacted"}}
	raw := feed(t, a, contracts.MuseMethodItemCompleted, item)
	require.True(t, queue.HasPending())
	require.Equal(t, 1, counted.captures)
	a.HandleOutput(raw)
	assert.Equal(t, 1, counted.captures, "the retained compaction already owns its notification retry")
	counted.failure = nil
	require.NoError(t, queue.Flush())
	notifications := base.PersistedNotifications()
	require.Len(t, notifications, 1)
	assert.Equal(t, raw, notifications[0].Content)
	assert.False(t, queue.HasPending())
}

func TestMuseNormalAndErrorTurnPreserveBackgroundAndOpenTools(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{contracts.MuseTurnOutcomeCompleted, contracts.MuseTurnOutcomeFailed} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			a.startTurn("session", "turn-1")
			turn := "turn-1"
			feed(t, a, contracts.MuseMethodItemStarted, itemParams{
				SessionID: "session",
				Item: nativeItem{
					ID: "tool-bg", Kind: contracts.MuseItemKindToolCall, Tool: "bash", Background: true,
					Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn,
				},
			})
			feed(t, a, contracts.MuseMethodItemStarted, itemParams{
				SessionID: "session",
				Item: nativeItem{
					ID: "tool-fg", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
					Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn,
				},
			})
			feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
				"sessionId": "session", "itemId": "tool-bg", "field": "output", "viewCursor": "c1", "delta": "still running\n",
			})
			feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
				"sessionId": "session", "turnId": "turn-1", "terminal": outcome,
			})

			assert.Empty(t, sink.ClosedSpans())
			assert.NotContains(t, sink.TurnLifecycle(), "reset_spans")
			assert.NotContains(t, sink.ProgressUpdates(), agent.ResetProgress())
			var closing int
			for _, m := range sink.Messages() {
				if m.Closing && (m.SpanID == "tool-bg" || m.SpanID == "tool-fg") {
					closing++
				}
			}
			assert.Zero(t, closing, "non-interrupted turn must keep open tools alive")
			row, found := sink.BackgroundTask(museBackgroundTaskRowKey("session", "tool-bg"))
			require.True(t, found, "background tool must register a bgtask row")
			assert.Equal(t, bgtask.KindShell, row.Kind)
			assert.Equal(t, bgtask.StatusRunning, row.Status, "non-interrupted turn must keep background tool running")
		})
	}
}

func TestMuseTurnTwoInterruptAndIdleInterruptCloseTurnOneToolsAndSuppressLateRevision(t *testing.T) {
	t.Parallel()

	t.Run("turn two interrupt closes turn one open tools and suppresses late revision and delta while updating background task", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		a.startTurn("session", "turn-1")
		turn1 := "turn-1"
		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "tool-1", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "tool-bg", Kind: contracts.MuseItemKindToolCall, Tool: "bash", Background: true,
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
			"sessionId": "session", "turnId": "turn-1", "terminal": contracts.MuseTurnOutcomeCompleted,
		})
		require.Empty(t, sink.ClosedSpans())
		bgKey := museBackgroundTaskRowKey("session", "tool-bg")
		bgRow, found := sink.BackgroundTask(bgKey)
		require.True(t, found)
		require.Equal(t, bgtask.StatusRunning, bgRow.Status)

		a.startTurn("session", "turn-2")
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
			"sessionId": "session", "turnId": "turn-2", "terminal": contracts.MuseTurnOutcomeCancelled,
		})
		assert.Contains(t, sink.ClosedSpans(), "tool-1")
		assert.Contains(t, sink.ClosedSpans(), "tool-bg")
		assert.Contains(t, sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, sink.ProgressUpdates(), agent.ResetProgress())
		bgRow, found = sink.BackgroundTask(bgKey)
		require.True(t, found)
		assert.Equal(t, bgtask.StatusRunning, bgRow.Status, "interrupt must preserve independent background tool bgtask row")

		msgsBefore := sink.MessageCount()
		progressBefore := len(sink.ProgressUpdates())
		// Late delta and late completed revisions must not revive progress or duplicate closing rows,
		// while still letting observeChildOrTask close the background tool's bgtask row.
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
			"sessionId": "session", "itemId": "tool-1", "field": "output", "viewCursor": "late-c", "delta": "late output",
		})
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
			"sessionId": "session", "itemId": "tool-bg", "field": "output", "viewCursor": "late-bg", "delta": "late bg output",
		})
		feed(t, a, contracts.MuseMethodItemCompleted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "tool-1", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
				Revision: 2, Status: contracts.MuseItemStatusCompleted, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodItemCompleted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "tool-bg", Kind: contracts.MuseItemKindToolCall, Tool: "bash", Background: true,
				Revision: 2, Status: contracts.MuseItemStatusCompleted, TurnID: &turn1,
			},
		})
		assert.Equal(t, msgsBefore, sink.MessageCount(), "late revisions must not persist duplicate closing rows")
		assert.Len(t, sink.ProgressUpdates(), progressBefore, "late deltas must not revive progress")
		bgRow, found = sink.BackgroundTask(bgKey)
		require.True(t, found)
		assert.Equal(t, bgtask.StatusSucceeded, bgRow.Status, "late completed revision must still close background tool bgtask row via observeChildOrTask")
	})

	t.Run("idle interrupt closes cross-turn tool without synthetic turn end", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		a.startTurn("session", "turn-1")
		turn1 := "turn-1"
		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "tool-idle", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
			"sessionId": "session", "turnId": "turn-1", "terminal": contracts.MuseTurnOutcomeCompleted,
		})
		require.Empty(t, sink.ClosedSpans())

		turnEndsBefore := 0
		for _, m := range sink.Messages() {
			if m.TurnEnd {
				turnEndsBefore++
			}
		}
		require.NoError(t, a.Interrupt(agent.StopContext{}))
		assert.Contains(t, sink.ClosedSpans(), "tool-idle")
		assert.Contains(t, sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, sink.ProgressUpdates(), agent.ResetProgress())

		turnEndsAfter := 0
		var foundClosing bool
		for _, m := range sink.Messages() {
			if m.TurnEnd {
				turnEndsAfter++
			}
			if m.Closing && m.SpanID == "tool-idle" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionInterrupted, m.Completion)
			}
		}
		assert.Equal(t, turnEndsBefore, turnEndsAfter, "idle interrupt must not write a synthetic turn.end")
		assert.True(t, foundClosing)
	})

	t.Run("idle interrupt with nil session is a no-op", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		delete(a.sessions, a.sessionID)
		require.NoError(t, a.Interrupt(agent.StopContext{}))
		assert.Empty(t, sink.ClosedSpans())
		assert.NotContains(t, sink.TurnLifecycle(), "reset_spans")
		assert.NotContains(t, sink.ProgressUpdates(), agent.ResetProgress())
		assert.Empty(t, sink.Messages())
	})

	t.Run("idle interrupt with retired session is a no-op", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		a.startTurn("session", "turn-1")
		turn1 := "turn-1"
		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "tool-retired", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
			"sessionId": "session", "turnId": "turn-1", "terminal": contracts.MuseTurnOutcomeCompleted,
		})
		require.Empty(t, sink.ClosedSpans())

		a.sessions[a.sessionID].retired = true
		msgsBefore := sink.MessageCount()
		progressBefore := len(sink.ProgressUpdates())
		lifecycleBefore := len(sink.TurnLifecycle())

		require.NoError(t, a.Interrupt(agent.StopContext{}))
		assert.Empty(t, sink.ClosedSpans())
		assert.Len(t, sink.TurnLifecycle(), lifecycleBefore)
		assert.NotContains(t, sink.TurnLifecycle(), "reset_spans")
		assert.Len(t, sink.ProgressUpdates(), progressBefore)
		assert.NotContains(t, sink.ProgressUpdates(), agent.ResetProgress())
		assert.Equal(t, msgsBefore, sink.MessageCount())
	})
}

func TestMuseIdleRetireSessionStatesClosesOpenTools(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.startTurn("session", "turn-1")
	turn1 := "turn-1"
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{
		SessionID: "session",
		Item: nativeItem{
			ID: "tool-exit", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
			Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
		},
	})
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
		"sessionId": "session", "turnId": "turn-1", "terminal": contracts.MuseTurnOutcomeCompleted,
	})
	require.Empty(t, sink.ClosedSpans())

	a.retireHost(agent.MessageCompletionError)
	assert.Contains(t, sink.ClosedSpans(), "tool-exit")
	assert.Contains(t, sink.TurnLifecycle(), "reset_spans")
	assert.Contains(t, sink.ProgressUpdates(), agent.ResetProgress())
}

func TestMuseCompletesModelProgressOnItemEndAndResetsOnInterruptAndClear(t *testing.T) {
	t.Parallel()

	t.Run("completes model progress for agentMessage and reasoning items", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		a.startTurn("session", "turn-1")
		turn1 := "turn-1"
		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "msg-1", Kind: contracts.MuseItemKindAgentMessage,
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
			"sessionId": "session", "itemId": "msg-1", "field": "text", "viewCursor": "m1", "delta": "hello",
		})
		feed(t, a, contracts.MuseMethodItemCompleted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "msg-1", Kind: contracts.MuseItemKindAgentMessage,
				Revision: 2, Status: contracts.MuseItemStatusCompleted, TurnID: &turn1,
			},
		})
		assert.Contains(t, sink.ProgressUpdates(), agent.CompleteModelProgress("msg-1"))

		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "reason-1", Kind: contracts.MuseItemKindReasoning,
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
			"sessionId": "session", "itemId": "reason-1", "field": "summary.0", "viewCursor": "r1", "delta": "thinking",
		})
		feed(t, a, contracts.MuseMethodItemCompleted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "reason-1", Kind: contracts.MuseItemKindReasoning,
				Revision: 2, Status: contracts.MuseItemStatusCompleted, TurnID: &turn1,
			},
		})
		assert.Contains(t, sink.ProgressUpdates(), agent.CompleteModelProgress("reason-1"))
	})

	t.Run("resets spans and progress on interrupted turn", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		a.startTurn("session", "turn-1")
		turn1 := "turn-1"
		feed(t, a, contracts.MuseMethodItemStarted, itemParams{
			SessionID: "session",
			Item: nativeItem{
				ID: "msg-cut", Kind: contracts.MuseItemKindAgentMessage,
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		})
		feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
			"sessionId": "session", "itemId": "msg-cut", "field": "text", "viewCursor": "m-cut", "delta": "partial",
		})
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
			"sessionId": "session", "turnId": "turn-1", "terminal": contracts.MuseTurnOutcomeCancelled,
		})
		assert.Contains(t, sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, sink.ProgressUpdates(), agent.ResetProgress())
	})

	for _, tc := range []struct {
		name        string
		replacement string
		openTool    bool
	}{
		{name: "ClearContext resets spans and progress via retired session cleanup", replacement: "replacement", openTool: true},
		{name: "ClearContext resets spans and progress via fallback when session ID is unchanged", replacement: "session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			if tc.openTool {
				a.startTurn("session", "turn-1")
				turn1 := "turn-1"
				feed(t, a, contracts.MuseMethodItemStarted, itemParams{
					SessionID: "session",
					Item: nativeItem{
						ID: "tool-clear", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
						Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
					},
				})
				feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
					"sessionId": "session", "turnId": "turn-1", "terminal": contracts.MuseTurnOutcomeCompleted,
				})
				require.Empty(t, sink.ClosedSpans())
			}
			a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
				if method == methodSessionStart {
					return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"` + tc.replacement + `","modelId":null,"activeTurnId":null}}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			}})

			lifecycleBefore := len(sink.TurnLifecycle())
			progressBefore := len(sink.ProgressUpdates())
			id, err := a.ClearContext("")
			require.NoError(t, err)
			assert.Equal(t, tc.replacement, id)
			if tc.openTool {
				assert.Contains(t, sink.ClosedSpans(), "tool-clear")
			}
			assert.Contains(t, sink.TurnLifecycle()[lifecycleBefore:], "reset_spans")
			assert.Contains(t, sink.ProgressUpdates()[progressBefore:], agent.ResetProgress())
		})
	}
}

func TestRetryExhaustedQuotaAtReportedReset(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	feed(t, a, "turn/started", map[string]any{"sessionId": "session", "turnId": "turn"})
	feed(t, a, "turn/completed", map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "failed", "error": map[string]any{"kind": "modelError", "message": "API error 429: Individual quota reached. Resets in 1h. (rate_limit_error)", "retryable": true}})
	require.Equal(t, 1, sink.AutoScheduleCount())
	assert.WithinDuration(t, a.Clock().Now().Add(time.Hour), sink.LastAutoSchedule().ResetAt, time.Second)
}

func TestMuseTypedTierLimitSchedulesOnlyAtReset(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	feed(t, a, "turn/started", map[string]any{"sessionId": "session", "turnId": "turn"})
	feed(t, a, "turn/completed", map[string]any{"sessionId": "session", "turnId": "turn", "terminal": "failed", "error": map[string]any{"kind": "modelError", "message": "API error 429: Quota exhausted", "quota": map[string]any{"limitKind": "tierLimit", "resetsAtMs": 1797694042000}, "retryable": false}})
	require.Equal(t, 1, sink.AutoScheduleCount())
	assert.Equal(t, int64(1797694042000), sink.LastAutoSchedule().ResetAt.UnixMilli())
}
