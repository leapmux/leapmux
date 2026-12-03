package fastagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rootTurnObserver struct {
	*agenttest.Sink
	ended          chan struct{}
	resumeInactive <-chan struct{}
	once           sync.Once
}

func (sink *rootTurnObserver) SetTurnState(state agent.TurnState, seq uint64) {
	sink.Sink.SetTurnState(state, seq)
	if !state.Active {
		sink.once.Do(func() {
			close(sink.ended)
			if sink.resumeInactive != nil {
				<-sink.resumeInactive
			}
		})
	}
}

func TestFastagentRootTurnKeepsTheCompleteNativeConversationOrder(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	beforeReply, allowReply := make(chan struct{}), make(chan struct{})
	var release sync.Once
	allow := func() { release.Do(func() { close(allowReply) }) }
	t.Cleanup(allow)
	ready := make(chan *Agent, 1)
	a, _ := acptest.NewAgentForRPCWithRequestResponder(t, func() *Agent {
		return &Agent{home: home, workingDir: cwd, nativeCommands: true, bypassPermissions: true}
	}, func(a *Agent) *acp.Base { return &a.Base }, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method != acp.MethodSessionPrompt {
			return agenttest.RPCReply{Result: json.RawMessage("{}")}
		}
		current := <-ready
		updates := []string{
			"{\"sessionUpdate\":\"agent_message_chunk\",\"content\":{\"type\":\"text\",\"text\":\"Before native command.\"}}",
			"{\"sessionUpdate\":\"tool_call\",\"toolCallId\":\"live-read\",\"title\":\"read_text_file\",\"kind\":\"read\",\"status\":\"in_progress\",\"rawInput\":{\"path\":\"note.txt\"}}",
			"{\"sessionUpdate\":\"tool_call_update\",\"toolCallId\":\"live-read\",\"status\":\"completed\",\"content\":[{\"type\":\"content\",\"content\":{\"type\":\"text\",\"text\":\"Native file content.\"}}]}",
			"{\"sessionUpdate\":\"tool_call\",\"toolCallId\":\"unrelated-live-bash-uuid\",\"title\":\"bash\",\"kind\":\"execute\",\"status\":\"in_progress\"}",
			"{\"sessionUpdate\":\"tool_call_update\",\"toolCallId\":\"unrelated-live-bash-uuid\",\"status\":\"completed\",\"content\":[{\"type\":\"content\",\"content\":{\"type\":\"text\",\"text\":\"limited live tail\"}}]}",
			"{\"sessionUpdate\":\"agent_message_chunk\",\"content\":{\"type\":\"text\",\"text\":\"After native command.\"}}",
		}
		for _, update := range updates {
			packet, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "session-1", "update": json.RawMessage(update)}})
			require.NoError(t, err)
			current.HandleOutput(packet)
		}
		directory := writeFastagentRootArchive(t, home, "session-1", cwd, nil)
		history := "{\"messages\":[" +
			"{\"role\":\"user\",\"content\":[{\"type\":\"text\",\"text\":\"Run the native command.\"}]}," +
			"{\"role\":\"assistant\",\"timestamp\":\"2026-10-26T00:00:00Z\",\"content\":[{\"type\":\"text\",\"text\":\"Before native command.\"}],\"tool_calls\":{\"native-read\":{\"method\":\"tools/call\",\"params\":{\"name\":\"read_text_file\",\"arguments\":{\"path\":\"note.txt\"}}}},\"stop_reason\":\"toolUse\"}," +
			"{\"role\":\"user\",\"tool_results\":{\"native-read\":{\"content\":[{\"type\":\"text\",\"text\":\"Native file content.\"}],\"isError\":false}}}," +
			"{\"role\":\"assistant\",\"timestamp\":\"2026-10-26T00:00:01Z\",\"tool_calls\":{\"native-bash\":{\"method\":\"tools/call\",\"params\":{\"name\":\"bash\",\"arguments\":{\"command\":\"printf complete\"}}}},\"stop_reason\":\"toolUse\"}," +
			"{\"role\":\"user\",\"tool_results\":{\"native-bash\":{\"content\":[{\"type\":\"text\",\"text\":\"Complete native command output.\"}],\"isError\":false}}}," +
			"{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"After native command.\"}],\"stop_reason\":\"endTurn\"}" +
			"]}"
		require.NoError(t, os.WriteFile(filepath.Join(directory, "history_agent.json"), []byte(history), 0o600))
		close(beforeReply)
		<-allowReply
		return agenttest.RPCReply{Result: json.RawMessage("{\"stopReason\":\"end_turn\"}")}
	})
	sink := &rootTurnObserver{Sink: &agenttest.Sink{}, ended: make(chan struct{})}
	sink.UpdateSessionID("session-1")
	services := agent.NewOrderedProviderServices(sink.OutputQueue(), agent.NewProviderServices(sink))
	a.SetSinkForTest(services)
	*a.HooksForTest() = a.hooks("", services)
	a.ObserveCurrentMode("agent")
	a.WireTurnActiveForTest()
	require.NoError(t, a.initializeRootArchive(false))
	ready <- a
	receipt, err := a.SendInput("Run the native command.", nil)
	require.NoError(t, err)
	require.NotEmpty(t, receipt.TurnID)
	ctx := testutil.DeadlineContext(t)
	select {
	case <-beforeReply:
	case <-ctx.Done():
		t.Fatal("the native peer did not finish its root updates")
	}
	assert.Empty(t, sink.Messages(), "the selected root-turn policy holds every root row until its native ending")
	allow()
	select {
	case <-sink.ended:
	case <-ctx.Done():
		t.Fatal("the completed root turn did not release its transcript")
	}
	rows := sink.Messages()
	require.Len(t, rows, 7)
	expected := []string{
		"{\"type\":\"text\",\"text\":\"Before native command.\"}",
		"{\"method\":\"tools/call\",\"params\":{\"name\":\"read_text_file\",\"arguments\":{\"path\":\"note.txt\"}}}",
		"{\"content\":[{\"type\":\"text\",\"text\":\"Native file content.\"}],\"isError\":false}",
		"{\"method\":\"tools/call\",\"params\":{\"name\":\"bash\",\"arguments\":{\"command\":\"printf complete\"}}}",
		"{\"content\":[{\"type\":\"text\",\"text\":\"Complete native command output.\"}],\"isError\":false}",
		"{\"type\":\"text\",\"text\":\"After native command.\"}",
	}
	for index, source := range expected {
		assert.JSONEq(t, source, string(rows[index].Content), "row %d retains its unchanged native element", index)
		assert.Equal(t, "session-1", rows[index].AgentSessionID)
		assert.Equal(t, receipt.TurnID, rows[index].NativeTurnID)
		assert.Equal(t, receipt.InputID, rows[index].NativeInputID)
	}
	assert.True(t, rows[6].TurnEnd)
	assert.Equal(t, receipt.TurnID, rows[6].NativeTurnID)
	assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED, rows[6].InputTurnOutcome)
}

func TestFastagentSingleTurnOpenCloseDoesNotReopenOnLiveTracker(t *testing.T) {
	runTurn := func(t *testing.T, updates []string, writeArchive bool, onBeforeReply func(t *testing.T, sink *rootTurnObserver)) (*rootTurnObserver, agenttest.Message) {
		t.Helper()
		home, cwd := t.TempDir(), t.TempDir()
		beforeReply, allowReply := make(chan struct{}), make(chan struct{})
		responderErr := make(chan error, 1)
		var release sync.Once
		allow := func() { release.Do(func() { close(allowReply) }) }
		defer allow()
		ready := make(chan *Agent, 1)
		a, _ := acptest.NewAgentForRPCWithRequestResponder(t, func() *Agent {
			return &Agent{home: home, workingDir: cwd, nativeCommands: true, bypassPermissions: true}
		}, func(a *Agent) *acp.Base { return &a.Base }, func(request agenttest.RecordedRequest) agenttest.RPCReply {
			if request.Method != acp.MethodSessionPrompt {
				return agenttest.RPCReply{Result: json.RawMessage("{}")}
			}
			current := <-ready
			var stepErr error
			for _, update := range updates {
				packet, err := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params":  map[string]any{"sessionId": "session-1", "update": json.RawMessage(update)},
				})
				if err != nil {
					stepErr = err
					break
				}
				current.HandleOutput(packet)
			}
			if stepErr == nil && writeArchive {
				directory := writeFastagentRootArchive(t, home, "session-1", cwd, nil)
				history := `{"messages":[` +
					`{"role":"user","content":[{"type":"text","text":"Run tool."}]},` +
					`{"role":"assistant","timestamp":"2026-10-26T00:00:00Z","tool_calls":{"native-tool-1":{"method":"tools/call","params":{"name":"bash","arguments":{"command":"echo hi"}}}},"stop_reason":"toolUse"},` +
					`{"role":"user","tool_results":{"native-tool-1":{"content":[{"type":"text","text":"hi"}],"isError":false}}},` +
					`{"role":"assistant","content":[{"type":"text","text":"Done."}],"stop_reason":"endTurn"}` +
					`]}`
				stepErr = os.WriteFile(filepath.Join(directory, "history_agent.json"), []byte(history), 0o600)
			}
			responderErr <- stepErr
			close(beforeReply)
			<-allowReply
			return agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}
		})
		resumeInactive := make(chan struct{})
		resume := sync.OnceFunc(func() { close(resumeInactive) })
		defer resume()
		sink := &rootTurnObserver{Sink: &agenttest.Sink{}, ended: make(chan struct{}), resumeInactive: resumeInactive}
		sink.UpdateSessionID("session-1")
		services := agent.NewOrderedProviderServices(sink.OutputQueue(), agent.NewProviderServices(sink))
		a.SetSinkForTest(services)
		*a.HooksForTest() = a.hooks("", services)
		a.ObserveCurrentMode("agent")
		a.WireTurnActiveForTest()
		require.NoError(t, a.initializeRootArchive(false))
		ready <- a
		_, err := a.SendInput("Run tool.", nil)
		require.NoError(t, err)
		ctx := testutil.DeadlineContext(t)
		select {
		case <-beforeReply:
			require.NoError(t, <-responderErr)
		case <-ctx.Done():
			t.Fatal("the native peer did not finish its root updates")
		}
		if onBeforeReply != nil {
			onBeforeReply(t, sink)
		}
		allow()
		select {
		case <-sink.ended:
		case <-ctx.Done():
			t.Fatal("the completed root turn did not release its transcript")
		}

		// The inactive state callback still owns the output queue. Submit a
		// message behind it to observe the span state when the probe persists.
		rowsBeforeProbe := len(sink.Messages())
		const probe = `{"probe":true}`
		err = a.Sink().PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(probe)}, agent.SpanInfo{})
		require.ErrorIs(t, err, agent.ErrOutputInFlight)
		resume()
		require.NoError(t, sink.OutputQueue().WaitForAdmittedWrites(ctx))
		rows := sink.Messages()
		require.Len(t, rows, rowsBeforeProbe+1)
		require.JSONEq(t, probe, string(rows[rowsBeforeProbe].Content))
		return sink, rows[rowsBeforeProbe]
	}

	for _, tc := range []struct {
		name         string
		writeArchive bool
	}{
		{name: "live fallback", writeArchive: false},
		{name: "archive backed", writeArchive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink, probe := runTurn(t, []string{
				`{"sessionUpdate":"tool_call","toolCallId":"tool-1","title":"bash","kind":"execute","status":"in_progress"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"tool-1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"hi"}}]}`,
			}, tc.writeArchive, nil)

			var openingRow, closingRow *agenttest.Message
			for _, msg := range sink.Messages() {
				if msg.SpanID == "" {
					continue
				}
				if !msg.Closing && openingRow == nil {
					openingRow = &msg
				} else if msg.Closing && closingRow == nil {
					closingRow = &msg
				}
			}
			require.NotNil(t, openingRow, "expected opening tool row")
			require.NotNil(t, closingRow, "expected closing tool row")
			if tc.writeArchive {
				assert.NotEqual(t, "tool-1", openingRow.SpanID, "archive-backed turn should use archive-derived span ID")
				assert.Contains(t, string(openingRow.Content), `"tools/call"`)
			} else {
				assert.Equal(t, "tool-1", openingRow.SpanID)
			}
			assert.Equal(t, openingRow.SpanID, closingRow.SpanID)
			assert.True(t, openingRow.Opening)
			assert.True(t, closingRow.Closing)
			assert.Equal(t, []agenttest.SpanOpen{{SpanID: openingRow.SpanID}}, sink.OpenSpans())
			assert.Equal(t, []string{openingRow.SpanID}, sink.ClosedSpans())
			assert.Empty(t, sink.ReservedColorSpans())

			assert.Empty(t, probe.SpansOpenAtPersist)
		})
	}

	t.Run("surviving tool mirrors onto liveTracker only at EOF", func(t *testing.T) {
		sink, probe := runTurn(t, []string{
			`{"sessionUpdate":"tool_call","toolCallId":"bg-survive","title":"bash","kind":"execute","status":"in_progress"}`,
		}, false, func(t *testing.T, sink *rootTurnObserver) {
			assert.Empty(t, sink.OpenSpans())
			assert.Empty(t, sink.ReservedColorSpans())
		})

		var openingRow *agenttest.Message
		for _, msg := range sink.Messages() {
			if msg.SpanID == "bg-survive" && !msg.Closing {
				openingRow = &msg
				break
			}
		}
		require.NotNil(t, openingRow)
		assert.True(t, openingRow.Opening)
		assert.Contains(t, sink.OpenSpans(), agenttest.SpanOpen{SpanID: "bg-survive"})

		assert.Equal(t, []agenttest.SpanOpen{{SpanID: "bg-survive"}}, probe.SpansOpenAtPersist)
	})
}

func TestDeepReviewFastAgentRootCapturePosition(t *testing.T) {
	t.Parallel()
	home, cwd := t.TempDir(), t.TempDir()
	a, _ := acptest.NewAgentForRPC(t, func() *Agent {
		return &Agent{home: home, workingDir: cwd, nativeCommands: true}
	}, func(a *Agent) *acp.Base { return &a.Base })
	sink := &agenttest.Sink{}
	sink.UpdateSessionID("session-1")
	services := agent.NewOrderedProviderServices(sink.OutputQueue(), agent.NewProviderServices(sink))
	a.SetSinkForTest(services)
	a.ObserveCurrentMode("agent")
	require.NoError(t, a.initializeRootArchive(false))
	root := a.openRootTranscript(acp.RootTranscriptStart{SessionID: "session-1", NativeModeID: "agent"}, services)
	require.NotNil(t, root)
	require.NoError(t, root.Prepare())
	capture := root.Reserve()
	writer := capture.Writer()

	require.NoError(t, writer.PersistTurnEndUnpublished(agent.MessageContent{
		Original:   []byte(`{"stopReason":"end_turn"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{}))
	assert.Empty(t, sink.Messages(), "PersistTurnEndUnpublished must buffer in rootCapturePosition instead of writing directly to live sink")

	err := writer.RetractMessagesByIdempotencyKey(agent.MessageContent{}, []string{"k1"})
	require.Error(t, err, "RetractMessagesByIdempotencyKey must be rejected on buffered rootCapturePosition instead of bypassing to live sink")

	spans := capture.Spans()
	require.NotNil(t, spans)
	sink.SetSpanType("prior-tool", "read")
	spans.SetSpanType("buf-tool", "execute")
	assert.Empty(t, sink.GetSpanType("buf-tool"), "buffered SetSpanType must not mutate live SpanTracker")
	assert.Equal(t, "execute", spans.GetSpanType("buf-tool"), "buffered GetSpanType must read local buffered types")
	assert.Equal(t, "read", spans.GetSpanType("prior-tool"), "buffered GetSpanType must fall back to delegate types")

	capture.Complete()
	require.NoError(t, root.Finish(acp.RootTranscriptCompletion{Reason: acp.RootTranscriptPromptEnded, Completion: agent.MessageCompletionComplete}))
	require.NoError(t, sink.OutputQueue().WaitForAdmittedWrites(testutil.DeadlineContext(t)))
	require.Len(t, sink.Messages(), 1)
	assert.False(t, sink.Messages()[0].TurnEnd, "replayed PersistTurnEndUnpublished must stay unpublished")
}
