package codex

import (
	"strings"
	"testing"

	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

const (
	editStarted   = `{"method":"item/started","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"id":"edit","type":"fileChange","status":"inProgress","changes":[{"path":"example.go","kind":{"type":"update"},"diff":"-x\n+y"}]}}}`
	editCompleted = `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"id":"edit","type":"fileChange","status":"completed"}}}`
	editTurnEnd   = `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"raw-turn","status":"completed"}}}`
)

func TestCodexFileChangeInTerminatedCell(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "raw-turn"
	feedCodexLines(a,
		`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"type":"custom_tool_call","call_id":"raw-exec-call","name":"exec","input":"text(await tools.apply_patch(patch))"}}}`,
		editStarted,
		`{"method":"item/fileChange/outputDelta","params":{"threadId":"main-thread","turnId":"raw-turn","itemId":"edit","delta":"partial output"}}`,
		`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"type":"custom_tool_call_output","call_id":"raw-exec-call","output":"Script running with cell ID 23\nWall time 17.5 seconds\nOutput:\n"}}}`,
		`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"type":"function_call","name":"wait","call_id":"stop","arguments":"{\"cell_id\":\"23\",\"terminate\":true}"}}}`,
		`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"type":"function_call_output","call_id":"stop","output":"Script terminated\nWall time 0.0 seconds\nOutput:\n"}}}`,
	)
	require.Contains(t, sink.ClosedSpans(), "raw-exec-call")
	require.NotContains(t, sink.ClosedSpans(), "edit")

	feedCodexLines(a, editTurnEnd)
	messages := sink.Messages()
	rows := codexSpanRows(messages, "edit")
	require.Len(t, rows, 2)
	require.True(t, rows[1].Closing)
	require.Equal(t, agentapi.MessageCompletionInterrupted, rows[1].Completion)
	require.Equal(t, rows[0].Content, rows[1].Content)
	require.Contains(t, string(rows[1].SupplementalContent), "partial output")
	require.Contains(t, sink.ClosedSpans(), "edit")
	require.Equal(t, "edit", messages[len(messages)-2].SpanID)
	require.Contains(t, string(messages[len(messages)-1].Metadata), `"num_tool_uses":2`)

	feedCodexLines(a, `{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"next"}}}`, editCompleted)
	require.Len(t, codexSpanRows(sink.Messages(), "edit"), 2)
	require.Zero(t, a.TurnToolUses)
}

func TestCodexFileChangeWaitsForEveryPossibleCell(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "raw-turn"
	first, _ := rawExecPair(t, "first", "main-thread", "raw-turn")
	second, _ := rawExecPair(t, "second", "main-thread", "raw-turn")
	feedCodexLines(a,
		string(first),
		string(codexCellOutputFrame(t, "custom_tool_call_output", "first", codexTestCellYield, "main-thread", "raw-turn")),
		string(second),
		editStarted,
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"type":"commandExecution","id":"background","status":"inProgress"}}}`,
		string(codexCellOutputFrame(t, "custom_tool_call_output", "second", "Script terminated", "main-thread", "raw-turn")),
		editTurnEnd,
	)
	require.NotContains(t, sink.ClosedSpans(), "edit")
	require.Len(t, codexSpanRows(sink.Messages(), "edit"), 1)

	feedCodexLines(a,
		`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"next"}}}`,
		string(codexWaitCallFrame(t, "finish", "205", "main-thread", "next")),
		string(codexCellOutputFrame(t, "function_call_output", "finish", codexTestCellCompleted, "main-thread", "next")),
	)
	// A cell that started after the edit cannot own it.
	feedYieldedCodexCell(t, a, "main-thread", "next", "later")
	feedCodexLines(a, `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"next","status":"completed"}}}`)
	rows := codexSpanRows(sink.Messages(), "edit")
	require.Len(t, rows, 2)
	require.Equal(t, agentapi.MessageCompletionInterrupted, rows[1].Completion)
	require.NotContains(t, sink.ClosedSpans(), "background")
	require.Zero(t, sink.ResetSpanCount())
}

func TestCodexFileChangePrefersNativeResult(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "raw-turn"
	request, output := codexRawExecFrames(t)
	feedCodexLines(a, string(request), editStarted, string(output), editCompleted, editTurnEnd)
	rows := codexSpanRows(sink.Messages(), "edit")
	require.Len(t, rows, 2)
	require.True(t, rows[1].Closing)
	require.Empty(t, rows[1].Completion)
	require.Contains(t, string(rows[1].Content), `"status":"completed"`)
}

func TestCodexFileChangeOutsideCell(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "raw-turn"
	request, output := codexRawExecFrames(t)
	feedCodexLines(a, string(request), string(output), editStarted, editTurnEnd)
	require.NotContains(t, sink.ClosedSpans(), "edit")
	feedCodexLines(a, editCompleted)
	require.Contains(t, sink.ClosedSpans(), "edit")
}

func TestCodexFileChangeChildReplay(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "raw-turn"
	feedYieldedCodexCell(t, a, "main-thread", "raw-turn", "running")
	request, output := rawExecPair(t, "child-cell", "child", "raw-turn")
	feedCodexLines(a,
		`{"method":"turn/started","params":{"threadId":"child","turn":{"id":"raw-turn"}}}`,
		string(request), strings.ReplaceAll(editStarted, "main-thread", "child"), string(output),
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"raw-turn","item":{"type":"subAgentActivity","id":"spawn","kind":"started","agentThreadId":"child","agentPath":"/root/child"}}}`,
		editTurnEnd,
	)
	child := sink.Child("child-of-spawn")
	require.NotNil(t, child)
	require.Len(t, codexSpanRows(child.Messages(), "edit"), 1)
	feedCodexLines(a, `{"method":"turn/completed","params":{"threadId":"child","turn":{"id":"raw-turn","status":"failed"}}}`)
	rows := codexSpanRows(child.Messages(), "edit")
	require.Len(t, rows, 2)
	require.True(t, rows[1].Closing)
	require.Equal(t, agentapi.MessageCompletionError, rows[1].Completion)
	require.Empty(t, codexSpanRows(sink.Messages(), "edit"))
}

func TestCodexFileChangeChildEndsWithoutTurnCompleted(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "root"
	request, output := rawExecPair(t, "child-cell", "child", "raw-turn")
	feedCodexLines(a,
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root","item":{"type":"subAgentActivity","id":"spawn","kind":"started","agentThreadId":"child","agentPath":"/root/child"}}}`,
		`{"method":"turn/started","params":{"threadId":"child","turn":{"id":"raw-turn"}}}`,
		string(request), strings.ReplaceAll(editStarted, "main-thread", "child"), string(output),
		`{"method":"thread/status/changed","params":{"threadId":"child","status":{"type":"notLoaded"}}}`,
	)
	child := sink.Child("child-of-spawn")
	require.NotNil(t, child)
	require.Contains(t, child.ClosedSpans(), "edit")
	require.Empty(t, codexSpanRows(sink.Messages(), "edit"))
}

func TestCodexFileChangeDoesNotRetainEvictedCellOutput(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.mainTurn.id = "raw-turn"
	request, _ := codexRawExecFrames(t)
	feedCodexLines(a, string(request), editStarted,
		string(codexCellOutputFrame(t, "custom_tool_call_output", "raw-exec-call", codexTestCellYield, "main-thread", "raw-turn")))
	key := codexRawExecutionKey{threadID: "main-thread", turnID: "raw-turn", callID: "raw-exec-call"}
	call := a.rawExecutionCalls[key]
	require.NotNil(t, call)
	a.finishCodexRawExecution(key, agentapi.MessageCompletionInterrupted)
	feedCodexLines(a, editTurnEnd)
	require.NotContains(t, sink.ClosedSpans(), "edit", "eviction does not prove the cell ended")
	require.Empty(t, call.output.Original)
	require.Empty(t, call.request.Original)
	require.Nil(t, call.sink)
}
