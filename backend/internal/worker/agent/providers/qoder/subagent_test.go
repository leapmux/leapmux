//
// This suite needs a Windows bring-up that only a local Windows run can state:
// this file shares the workflow fixtures of the platform-specific Qoder suite.
// The suite keeps its full coverage on macOS and Linux.

package qoder

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

const qoderChildStarted = `{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Ask for one word","prompt":"Reply with PONG."}`
const qoderChildPrompt = `{"type":"user","parent_tool_use_id":"spawn-1","message":{"role":"user","content":[{"type":"text","text":"Reply with PONG."}]}}`
const qoderChildAnswer = `{"type":"assistant","parent_tool_use_id":"spawn-1","message":{"role":"assistant","content":[{"type":"text","text":"PONG"}]}}`
const qoderChildFinished = `{"type":"system","subtype":"task_notification","task_id":"task-1","tool_use_id":"spawn-1","status":"completed"}`

const qoderWorkflowLaunch = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"run-workflow","content":"Workflow launched in background."}]},"tool_use_result":{"summary":"Ask two children.","payload":"{\"status\":\"async_launched\",\"taskId\":\"wf-1\",\"runId\":\"wf_1\"}"}}`

func TestQoderChildPermissionRequestPublishesOnTheRootSink(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalAgent(t)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewModelProgressResetSink(agent.NewProviderServices(sink))
	// Source: .tmp/probe/qoder/run6/logs/frames.jsonl, frame 26.
	raw := []byte(`{"type":"control_request","request_id":"child-permission","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"child-call","agent_id":"child-native","input":{"command":"printf child"}}}`)
	a.HandleOutput(raw)
	require.Equal(t, 1, sink.PublishedControlCount())
	request := sink.LastPublishedControl()
	assert.Equal(t, "child-permission", request.RequestID)
	assert.Equal(t, raw, request.Payload)
	agenttest.AssertPublishedControlKeys(t, qoderProvider{}, sink)
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.BackgroundTasks())
}

func qoderWorkflowUserNotification(t *testing.T, sessionID, taskID, callID, outputFile, status string) []byte {
	t.Helper()
	text := fmt.Sprintf("<task-notification>\n<task-id>%s</task-id>\n<tool-use-id>%s</tool-use-id>\n<output-file>%s</output-file>\n<status>%s</status>\n<summary>Compute one local value.</summary>\n<result>NATIVEWORKFLOW42</result>\n</task-notification>", taskID, callID, outputFile, status)
	raw, err := json.Marshal(map[string]any{
		"type": "user", "session_id": sessionID, "parent_tool_use_id": nil, "isReplay": true,
		"message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}},
	})
	require.NoError(t, err)
	return raw
}

func TestQoderWorkflowUserCompletionClosesExactZeroChildRun(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			fixture := newQoderWorkflowFixture(t)
			writeQoderWorkflowFixtureFile(t, fixture.outputFile, fmt.Sprintf(`{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":%q,"result":"NATIVEWORKFLOW42","agentCount":0}`, status))
			require.NoError(t, os.Remove(fixture.journal))
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
			a.HandleOutput([]byte(qoderWorkflowLaunch))
			before := len(sink.Messages())
			notification := qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, status)
			a.HandleOutput(notification)
			workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
			require.True(t, exists)
			expected := bgtask.StatusSucceeded
			if status == "failed" {
				expected = bgtask.StatusFailed
			}
			assert.Equal(t, expected, workflow.Status)
			assert.Empty(t, workflow.ChildAgentID)
			assert.Len(t, sink.BackgroundTasks(), 1)
			require.Len(t, sink.Messages(), before)
			assert.JSONEq(t, qoderWorkflowLaunch, string(sink.Messages()[0].Content))
			assert.Empty(t, a.workflows)
		})
	}
}

func TestQoderWorkflowUserCompletionRejectsForeignIdentity(t *testing.T) {
	t.Parallel()
	for _, wrong := range []string{"session", "task", "call", "path"} {
		t.Run(wrong, func(t *testing.T) {
			t.Parallel()
			fixture := newQoderWorkflowFixture(t)
			writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","result":"NATIVEWORKFLOW42","agentCount":0}`)
			writeQoderWorkflowFixtureFile(t, fixture.journal, "")
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
			a.HandleOutput([]byte(qoderWorkflowLaunch))
			sessionID, taskID, callID, path := "session-1", "wf-1", "run-workflow", fixture.outputFile
			switch wrong {
			case "session":
				sessionID = "session-2"
			case "task":
				taskID = "wf-other"
			case "call":
				callID = "other-call"
			case "path":
				path = filepath.Join(fixture.workingDir, "output.json")
			}
			a.HandleOutput(qoderWorkflowUserNotification(t, sessionID, taskID, callID, path, "completed"))
			workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
			require.True(t, exists)
			assert.Equal(t, bgtask.StatusRunning, workflow.Status)
		})
	}
}

func TestQoderWorkflowUserCompletionRejectsMalformedOrUnrelatedText(t *testing.T) {
	t.Parallel()
	for _, wrong := range []string{"missing-status", "repeated-task", "running", "ordinary-prefix", "assistant", "child", "not-replay", "nested-task", "padded-task"} {
		t.Run(wrong, func(t *testing.T) {
			t.Parallel()
			fixture := newQoderWorkflowFixture(t)
			writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","result":"NATIVEWORKFLOW42","agentCount":0}`)
			writeQoderWorkflowFixtureFile(t, fixture.journal, "")
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
			a.HandleOutput([]byte(qoderWorkflowLaunch))
			raw := qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed")
			var envelope map[string]any
			require.NoError(t, json.Unmarshal(raw, &envelope))
			message := envelope["message"].(map[string]any)
			block := message["content"].([]any)[0].(map[string]any)
			text := block["text"].(string)
			switch wrong {
			case "missing-status":
				text = strings.ReplaceAll(text, "<status>completed</status>\n", "")
			case "repeated-task":
				text = strings.ReplaceAll(text, "<task-id>wf-1</task-id>", "<task-id>wf-1</task-id><task-id>wf-1</task-id>")
			case "running":
				text = strings.ReplaceAll(text, "<status>completed</status>", "<status>running</status>")
			case "ordinary-prefix":
				text = "Explain this example XML.\n" + text
			case "assistant":
				envelope["type"] = "assistant"
				message["role"] = "assistant"
			case "child":
				envelope["parent_tool_use_id"] = "other-spawn"
			case "not-replay":
				envelope["isReplay"] = false
			case "nested-task":
				text = strings.ReplaceAll(text, "<task-id>wf-1</task-id>", "<task-id>wf-1<extra>ignored</extra></task-id>")
			case "padded-task":
				text = strings.ReplaceAll(text, "<task-id>wf-1</task-id>", "<task-id> wf-1 </task-id>")
			}
			block["text"] = text
			raw, err := json.Marshal(envelope)
			require.NoError(t, err)
			a.HandleOutput(raw)
			workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
			require.True(t, exists)
			assert.Equal(t, bgtask.StatusRunning, workflow.Status)
		})
	}
}

func TestQoderWorkflowUserCompletionReplayKeepsClosedRowWithoutReplayRows(t *testing.T) {
	t.Parallel()
	fixture := newQoderWorkflowFixture(t)
	writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","result":"NATIVEWORKFLOW42","agentCount":0}`)
	writeQoderWorkflowFixtureFile(t, fixture.journal, "")
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
	a.HandleOutput([]byte(qoderWorkflowLaunch))
	notification := qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed")
	a.HandleOutput(notification)
	a.HandleOutput(notification)
	workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
	require.True(t, exists)
	assert.Equal(t, bgtask.StatusSucceeded, workflow.Status)
	assert.Len(t, sink.BackgroundTasks(), 1)
	assert.Empty(t, a.workflows)
	rows := sink.Messages()
	require.Len(t, rows, 1)
	assert.JSONEq(t, qoderWorkflowLaunch, string(rows[0].Content))
}

func TestQoderWorkflowUserCompletionKeepsMissingCanonicalArchivePending(t *testing.T) {
	t.Parallel()
	fixture := newQoderWorkflowFixture(t)
	require.NoError(t, os.Remove(fixture.outputFile))
	clock := testutil.NewQuartzMock(t)
	sink := &agenttest.Sink{}
	a := newOfflineAgentWithRuntime(t, sink, clock, nil)
	a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
	a.HandleOutput([]byte(qoderWorkflowLaunch))
	a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))
	workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
	require.True(t, exists)
	assert.Equal(t, bgtask.StatusRunning, workflow.Status)
	assert.Empty(t, a.workflows)
	assert.Equal(t, 1, qoderArchiveJobCount(a))
}

func TestQoderWorkflowUserCompletionRequiresJournalForDeclaredOrKnownChildren(t *testing.T) {
	t.Parallel()
	for _, knownChild := range []bool{false, true} {
		t.Run(fmt.Sprintf("known-child-%t", knownChild), func(t *testing.T) {
			t.Parallel()
			fixture := newQoderWorkflowFixture(t)
			count := 1
			if knownChild {
				count = 0
			}
			writeQoderWorkflowFixtureFile(t, fixture.outputFile, fmt.Sprintf(`{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","agentCount":%d}`, count))
			require.NoError(t, os.Remove(fixture.journal))
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
			a.HandleOutput([]byte(qoderWorkflowLaunch))
			if knownChild {
				a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"child-task-1","tool_use_id":"run-workflow","task_type":"local_agent","subagent_type":"workflow-subagent","description":"First child","prompt":"Reply with FIRST."}`))
			}
			a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))
			workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
			require.True(t, exists)
			assert.Equal(t, bgtask.StatusRunning, workflow.Status)
		})
	}
}

func TestQoderWorkflowUserCompletionRequiresCanonicalFinalStatus(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"running", "failed", "", "unknown"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			fixture := newQoderWorkflowFixture(t)
			writeQoderWorkflowFixtureFile(t, fixture.outputFile, fmt.Sprintf(`{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":%q,"agentCount":0}`, status))
			writeQoderWorkflowFixtureFile(t, fixture.journal, "")
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
			a.HandleOutput([]byte(qoderWorkflowLaunch))
			a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))
			workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
			require.True(t, exists)
			assert.Equal(t, bgtask.StatusRunning, workflow.Status)
		})
	}
}

func TestQoderWorkflowKeepsDistinctChildrenUnderOneGroup(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderWorkflowLaunch))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"child-task-1","tool_use_id":"run-workflow","task_type":"local_agent","subagent_type":"workflow-subagent","description":"First child","prompt":"Reply with FIRST."}`))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"child-task-2","tool_use_id":"run-workflow","task_type":"local_agent","subagent_type":"workflow-subagent","description":"Second child","prompt":"Reply with SECOND."}`))

	workflow, exists := sink.BackgroundTask("workflow:session-1:run-workflow")
	require.True(t, exists, "the native launch must open a workflow row")
	assert.Equal(t, bgtask.KindWorkflow, workflow.Kind)
	assert.Equal(t, bgtask.StatusRunning, workflow.Status)
	assert.Equal(t, "Ask two children.", workflow.GroupLabel)
	first, exists := sink.BackgroundTask("child-task-1")
	require.True(t, exists, "the first task ID must keep its own row")
	second, exists := sink.BackgroundTask("child-task-2")
	require.True(t, exists, "the second task ID must keep its own row")
	assert.Equal(t, "workflow:session-1:run-workflow", first.GroupKey)
	assert.Equal(t, first.GroupKey, second.GroupKey)
	assert.Equal(t, workflow.GroupLabel, first.GroupLabel)
	assert.Equal(t, workflow.GroupLabel, second.GroupLabel)
	assert.NotEqual(t, first.ChildAgentID, second.ChildAgentID)
	assert.NotEmpty(t, first.ChildAgentID)
	assert.NotEmpty(t, second.ChildAgentID)
	assert.Len(t, sink.Child(first.ChildAgentID).Messages(), 1)
	assert.Len(t, sink.Child(second.ChildAgentID).Messages(), 1)
}

func TestQoderChildTaskLifecycleRoutesItsTranscript(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))

	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok, "the native task start must create a child registry row")
	assert.Equal(t, bgtask.KindSubagent, row.Kind)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Equal(t, "Ask for one word", row.Title)
	require.NotEmpty(t, row.ChildAgentID)
	child := sink.Child(row.ChildAgentID)
	require.Len(t, child.Messages(), 1)
	var prompt map[string]string
	require.NoError(t, json.Unmarshal(child.Messages()[0].Content, &prompt))
	assert.Equal(t, "Reply with PONG.", prompt["content"])

	a.HandleOutput([]byte(qoderChildPrompt))
	a.HandleOutput([]byte(qoderChildAnswer))
	assert.Empty(t, sink.Messages(), "child frames must not enter the root transcript")
	childMessages := child.Messages()
	require.Len(t, childMessages, 2)
	assert.Contains(t, string(childMessages[1].Content), "PONG")

	a.HandleOutput([]byte(qoderChildFinished))
	row, ok = sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	assert.Empty(t, sink.Messages(), "task bookends belong to the registry")
}

func TestQoderChildTaskReplayDoesNotDuplicateItsPrompt(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(qoderChildStarted))

	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	assert.Len(t, sink.BackgroundTasks(), 1)
	assert.Len(t, sink.Child(row.ChildAgentID).Messages(), 1)
}

func TestQoderChildStreamBlocksBecomeRenderableRows(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	for _, frame := range []string{
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"message_start","message":{"id":"child-answer","role":"assistant","content":[]}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Check the task."}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"PONG"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_stop","index":1}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"message_stop"}}`,
	} {
		a.HandleOutput([]byte(frame))
	}

	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	progress := sink.Child(row.ChildAgentID).ProgressUpdates()
	assert.Contains(t, progress, agent.VisibleModelProgress(qoderProgressScope("thinking", 0), "Check the task.", agent.AssembledMessageKindReasoning))
	assert.Contains(t, progress, agent.VisibleModelProgress(qoderProgressScope("text", 1), "PONG", agent.AssembledMessageKindText))
	assert.Contains(t, progress, agent.CompleteModelProgress(qoderProgressScope("text", 1)))
	childRows := sink.Child(row.ChildAgentID).Messages()
	require.Len(t, childRows, 3, "the prompt, thought, and answer are the only visible child rows")
	assert.Empty(t, sink.Messages())
	var thought, answer struct {
		Type    string `json:"type"`
		Message struct {
			Content []map[string]any `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal(childRows[1].Content, &thought))
	require.NoError(t, json.Unmarshal(childRows[2].Content, &answer))
	require.Len(t, thought.Message.Content, 1)
	require.Len(t, answer.Message.Content, 1)
	assert.Equal(t, "assistant", thought.Type)
	assert.Equal(t, "Check the task.", thought.Message.Content[0]["thinking"])
	assert.Equal(t, "assistant", answer.Type)
	assert.Equal(t, "PONG", answer.Message.Content[0]["text"])
}

func TestQoderChildToolArgumentsUseCompletedJSON(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	for _, frame := range []string{
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"read-1","name":"Read","input":{}}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":\"note.txt\"}"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_stop","index":0}}`,
	} {
		a.HandleOutput([]byte(frame))
	}
	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	childRows := sink.Child(row.ChildAgentID).Messages()
	require.Len(t, childRows, 2)
	var envelope struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type  string         `json:"type"`
				ID    string         `json:"id"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	require.NoError(t, json.Unmarshal(childRows[1].Content, &envelope))
	require.Len(t, envelope.Message.Content, 1)
	assert.Equal(t, "assistant", envelope.Type)
	assert.Equal(t, "tool_use", envelope.Message.Content[0].Type)
	assert.Equal(t, "read-1", envelope.Message.Content[0].ID)
	assert.Equal(t, "Read", envelope.Message.Content[0].Name)
	assert.Equal(t, "note.txt", envelope.Message.Content[0].Input["file_path"])
}

func TestQoderChildStreamCapsLargeTextWithoutLosingTheRow(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	frame, err := json.Marshal(map[string]any{
		"type": "stream_event", "parent_tool_use_id": "spawn-1",
		"event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{
			"type": "text_delta", "text": strings.Repeat("A", qoderChildBlockByteLimit+32),
		}},
	})
	require.NoError(t, err)
	a.HandleOutput(frame)
	a.HandleOutput([]byte(`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_stop","index":0}}`))
	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	childRows := sink.Child(row.ChildAgentID).Messages()
	require.Len(t, childRows, 2)
	assert.Contains(t, string(childRows[1].Content), "[Child output truncated]")
	assert.Less(t, len(childRows[1].Content), qoderChildBlockByteLimit+512)
}

func TestQoderChildStreamsKeepConcurrentChildrenSeparate(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-2","tool_use_id":"spawn-2","task_type":"local_agent","description":"Second child","prompt":"Reply with SECOND."}`))
	for _, frame := range []string{
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-2","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-2","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"SECOND"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"FIRST"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-2","event":{"type":"content_block_stop","index":0}}`,
	} {
		a.HandleOutput([]byte(frame))
	}
	first, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	second, ok := sink.BackgroundTask("spawn-2")
	require.True(t, ok)
	firstRows := sink.Child(first.ChildAgentID).Messages()
	secondRows := sink.Child(second.ChildAgentID).Messages()
	require.Len(t, firstRows, 2)
	require.Len(t, secondRows, 2)
	assert.Contains(t, string(firstRows[1].Content), "FIRST")
	assert.NotContains(t, string(firstRows[1].Content), "SECOND")
	assert.Contains(t, string(secondRows[1].Content), "SECOND")
	assert.NotContains(t, string(secondRows[1].Content), "FIRST")
}

func TestQoderChildMalformedToolInputShowsAReadableNotice(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	for _, frame := range []string{
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"read-1","name":"Read","input":{}}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{bad"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"spawn-1","event":{"type":"content_block_stop","index":0}}`,
	} {
		a.HandleOutput([]byte(frame))
	}
	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	childRows := sink.Child(row.ChildAgentID).Messages()
	require.Len(t, childRows, 2)
	assert.Contains(t, string(childRows[1].Content), "Child tool input could not be decoded.")
	assert.True(t, json.Valid(childRows[1].Content))
}

func TestQoderChildTaskFinalStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status bgtask.Status
	}{
		{name: "completed", status: bgtask.StatusSucceeded},
		{name: "failed", status: bgtask.StatusFailed},
		{name: "stopped", status: bgtask.StatusStopped},
		{name: "cancelled", status: bgtask.StatusStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.HandleOutput([]byte(qoderChildStarted))
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task-1","tool_use_id":"spawn-1","status":"` + tc.name + `"}`))
			row, ok := sink.BackgroundTask("spawn-1")
			require.True(t, ok)
			assert.Equal(t, tc.status, row.Status)
		})
	}
}

func TestQoderChildTaskIgnoresMissingIdentity(t *testing.T) {
	t.Parallel()
	for _, frame := range []string{
		`{"type":"system","subtype":"task_started","task_id":"task-1","task_type":"local_agent","prompt":"work"}`,
		`{"type":"system","subtype":"task_started","tool_use_id":"spawn-1","task_type":"local_agent","prompt":"work"}`,
		`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"unknown","prompt":"work"}`,
	} {
		sink := &agenttest.Sink{}
		a := newOfflineAgent(t, sink)
		a.HandleOutput([]byte(frame))
		assert.Empty(t, sink.BackgroundTasks(), frame)
	}
}

func TestQoderUnknownChildFrameDoesNotEnterTheRoot(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(`{"type":"assistant","parent_tool_use_id":"unknown","message":{"role":"assistant","content":[{"type":"text","text":"stray child"}]}}`))
	assert.Empty(t, sink.Messages(), "an unknown child frame must not become a root answer")
}

func TestQoderTaskUpdatedClosesActiveRows(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-2","tool_use_id":"spawn-2","task_type":"local_agent","description":"Second child","prompt":"Work."}`))

	// Non-final patch leaves the child open and persists no unknown frame.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-2","patch":{"status":"running"}}`))
	second, ok := sink.BackgroundTask("spawn-2")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, second.Status)

	// Top-level killed status closes the aborted background local_agent without tool_use_id.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-1","status":"killed"}`))
	first, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusStopped, first.Status)
	assert.ErrorIs(t, a.InterruptChild("spawn-1", agent.StopContext{}), agent.ErrChildRouteNotReady)

	// Nested patch.status closes the second child as failed.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-2","patch":{"status":"failed"}}`))
	second, ok = sink.BackgroundTask("spawn-2")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, second.Status)
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
}

// The list closes background shells: bash-1 by the final status that the list states, and bash-2 by its drop. It
// changes no row of a task child, also for a status that it states, because task_updated and task_notification
// close a child.
func TestQoderBackgroundTasksChangedClosesShellsOnly(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-2","tool_use_id":"spawn-2","task_type":"local_agent","description":"Second child","prompt":"Work."}`))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"bash-1","task_type":"local_bash","description":"Build project"}`))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"bash-2","task_type":"local_bash","description":"Watch logs"}`))

	a.HandleOutput([]byte(`{"type":"system","subtype":"background_tasks_changed","session_id":"session-1","tasks":[{"task_id":"task-1","status":"completed"},{"task_id":"task-2","status":"running"},{"task_id":"bash-1","status":"failed"}]}`))

	bash1, ok := sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, bash1.Status)
	bash2, ok := sink.BackgroundTask("bash-2")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, bash2.Status)

	// An empty list drops both children.
	a.HandleOutput([]byte(qoderChildDropped))
	for _, rowKey := range []string{"spawn-1", "spawn-2"} {
		row, ok := sink.BackgroundTask(rowKey)
		require.True(t, ok, rowKey)
		assert.Equal(t, bgtask.StatusRunning, row.Status, rowKey)
	}
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
}

// Qoder 1.1.111 runs an Agent call that states no run_in_background in the background, and lists the child in
// background_tasks_changed. When the child ends, Qoder first sends a list without it, and only then reports its
// status through task_updated, which carries the task ID alone, and task_notification.
const (
	qoderChildListed  = `{"type":"system","subtype":"background_tasks_changed","session_id":"session-1","tasks":[{"task_id":"task-1","task_type":"local_agent","description":"Ask for one word"}]}`
	qoderChildDropped = `{"type":"system","subtype":"background_tasks_changed","session_id":"session-1","tasks":[]}`
)

// recordQoderCloses records each status that closes the row rowKey, so a test can prove that no other status showed.
func recordQoderCloses(sink *agenttest.Sink, rowKey string) func() []bgtask.Status {
	var closes []bgtask.Status
	sink.OnCloseBackgroundTask = func(key string, status bgtask.Status) {
		if key == rowKey {
			closes = append(closes, status)
		}
	}
	return func() []bgtask.Status { return closes }
}

func TestQoderDroppedChildTakesItsReportedStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		final  string
		status bgtask.Status
	}{
		{name: "task_updated completed", final: `{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-1","patch":{"status":"completed","end_time":1}}`, status: bgtask.StatusSucceeded},
		{name: "task_updated failed", final: `{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-1","patch":{"status":"failed","end_time":1}}`, status: bgtask.StatusFailed},
		{name: "task_updated killed", final: `{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-1","patch":{"status":"killed","end_time":1}}`, status: bgtask.StatusStopped},
		{name: "task_notification with the spawn tool_use_id alone", final: `{"type":"system","subtype":"task_notification","session_id":"session-1","tool_use_id":"spawn-1","status":"completed"}`, status: bgtask.StatusSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			closes := recordQoderCloses(sink, "spawn-1")
			a := newOfflineAgent(t, sink)
			a.HandleOutput([]byte(qoderChildStarted))
			a.HandleOutput([]byte(qoderChildListed))
			a.HandleOutput([]byte(qoderChildDropped))
			row, ok := sink.BackgroundTask("spawn-1")
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusRunning, row.Status, "the drop states no outcome")
			a.mu.Lock()
			assert.Equal(t, map[string]string{"spawn-1": "task-1"}, a.childTaskIDs, "the dropped child still takes stop_task")
			a.mu.Unlock()

			a.HandleOutput([]byte(tc.final))
			row, ok = sink.BackgroundTask("spawn-1")
			require.True(t, ok)
			assert.Equal(t, tc.status, row.Status)

			// The task_notification that follows, and a later list, keep the reported status.
			a.HandleOutput([]byte(qoderChildFinished))
			a.HandleOutput([]byte(qoderChildDropped))
			row, ok = sink.BackgroundTask("spawn-1")
			require.True(t, ok)
			assert.Equal(t, tc.status, row.Status)
			assert.Equal(t, []bgtask.Status{tc.status}, closes(), "the row never shows an unknown outcome")
			a.mu.Lock()
			assert.Empty(t, a.childTaskIDs)
			a.mu.Unlock()
			assert.Empty(t, sink.Messages())
			assert.Empty(t, sink.PersistedNotifications())
		})
	}
}

// A dropped child without a final status stays running, also after a status that is not final and after the status
// of another task, until the exit of the process closes it.
func TestQoderDroppedChildStaysRunningUntilTheProcessExits(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	closes := recordQoderCloses(sink, "spawn-1")
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(qoderChildListed))
	a.HandleOutput([]byte(qoderChildDropped))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-1","patch":{"status":"running"}}`))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"task-other","patch":{"status":"completed"}}`))
	row, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Empty(t, closes())

	a.finishStream()
	exitStatus := agent.IncompleteTaskStatus(a.ProcessExitCompletion())
	row, ok = sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	assert.Equal(t, exitStatus, row.Status)
	assert.Equal(t, []bgtask.Status{exitStatus}, closes())
}

// A background shell that the list drops closes with an unknown outcome, and then takes the final status that Qoder
// reports after the drop.
func TestQoderBackgroundShellTakesTheStatusThatFollowsItsDropFromTheList(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_id":"bash-1","tool_use_id":"bash-call-1","task_type":"local_bash","description":"Build project"}`))
	a.HandleOutput([]byte(`{"type":"system","subtype":"background_tasks_changed","session_id":"session-1","tasks":[{"task_id":"bash-1","task_type":"local_bash","description":"Build project"}]}`))
	a.HandleOutput([]byte(qoderChildDropped))
	row, ok := sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, row.Status)

	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"bash-1","patch":{"status":"failed","end_time":1}}`))
	row, ok = sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, row.Status)

	// A first concrete outcome stays: a later status for the same task changes nothing.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","session_id":"session-1","task_id":"bash-1","status":"completed"}`))
	row, ok = sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, row.Status)
	a.mu.Lock()
	assert.Empty(t, a.droppedShells)
	a.mu.Unlock()
	assert.Empty(t, sink.Messages())
}

// A dropped shell keeps its unknown outcome when no final status follows, and the exit of the process releases it.
func TestQoderDroppedShellWithoutAFinalStatusKeepsItsUnknownOutcome(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_id":"bash-1","task_type":"local_bash","description":"Build project"}`))
	a.HandleOutput([]byte(qoderChildDropped))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","session_id":"session-1","task_id":"bash-1","patch":{"status":"running"}}`))
	row, ok := sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, row.Status)
	a.mu.Lock()
	assert.Equal(t, map[string]string{"bash-1": "bash-1"}, a.droppedShells, "a later final status may still state the outcome")
	a.mu.Unlock()

	a.finishStream()
	a.mu.Lock()
	assert.Empty(t, a.droppedShells)
	a.mu.Unlock()
	row, ok = sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, row.Status)
}

func TestQoderToollessTaskNotificationResolvesTrackedTasks(t *testing.T) {
	t.Parallel()
	t.Run("local_agent", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newOfflineAgent(t, sink)
		a.HandleOutput([]byte(qoderChildStarted))
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","session_id":"session-1","task_id":"task-1","status":"completed"}`))
		row, ok := sink.BackgroundTask("spawn-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)
		assert.Empty(t, sink.Messages())
	})
	t.Run("workflow", func(t *testing.T) {
		t.Parallel()
		fixture := newQoderWorkflowFixture(t)
		writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","agentCount":0}`)
		require.NoError(t, os.Remove(fixture.journal))
		sink := &agenttest.Sink{}
		a := newOfflineAgent(t, sink)
		a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
		a.HandleOutput([]byte(qoderWorkflowLaunch))
		a.HandleOutput([]byte(fmt.Sprintf(`{"type":"system","subtype":"task_notification","session_id":"session-1","task_id":"wf-1","status":"completed","output_file":%q}`, fixture.outputFile)))
		workflow, ok := sink.BackgroundTask("workflow:session-1:run-workflow")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, workflow.Status)
	})
}

func TestQoderLocalBashAndInProcessTeammateLifecycle(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)

	// local_bash with empty task_id stays ignored.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_type":"local_bash"}`))
	assert.Empty(t, sink.BackgroundTasks())

	// local_bash with task_id opens as KindShell and closes via task_notification.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_id":"bash-1","task_type":"local_bash","description":"Run unit tests"}`))
	shell, ok := sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.KindShell, shell.Kind)
	assert.Equal(t, bgtask.StatusRunning, shell.Status)
	assert.Equal(t, "Run unit tests", shell.Title)

	a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","session_id":"session-1","task_id":"bash-1","status":"completed"}`))
	shell, ok = sink.BackgroundTask("bash-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, shell.Status)

	// in_process_teammate with no identity is ignored.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_type":"in_process_teammate","description":"No id"}`))
	assert.Len(t, sink.BackgroundTasks(), 1)

	// in_process_teammate with task_id opens as KindSubagent with a child transcript and closes cleanly.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_id":"mate-1","task_type":"in_process_teammate","description":"Reviewer","prompt":"Review the patch."}`))
	mate, ok := sink.BackgroundTask("mate-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.KindSubagent, mate.Kind)
	assert.Equal(t, bgtask.StatusRunning, mate.Status)
	assert.Equal(t, "Reviewer", mate.Title)
	require.NotEmpty(t, mate.ChildAgentID)

	a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","session_id":"session-1","task_id":"mate-1","status":"completed"}`))
	mate, ok = sink.BackgroundTask("mate-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, mate.Status)
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
}

func TestQoderWorkflowReplayCompletionRetryAndFallback(t *testing.T) {
	t.Parallel()
	t.Run("duplicate replay wakes pending archive retry", func(t *testing.T) {
		t.Parallel()
		fixture := newQoderWorkflowFixture(t)
		require.NoError(t, os.Remove(fixture.outputFile))
		require.NoError(t, os.Remove(fixture.journal))
		clock := testutil.NewQuartzMock(t)
		sink := &agenttest.Sink{}
		a := newOfflineAgentWithRuntime(t, sink, clock, nil)
		a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
		a.HandleOutput([]byte(qoderWorkflowLaunch))

		notification := qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed")
		a.HandleOutput(notification)
		workflow, ok := sink.BackgroundTask("workflow:session-1:run-workflow")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, workflow.Status)
		assert.Empty(t, a.workflows)
		assert.Equal(t, 1, qoderArchiveJobCount(a))

		writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","agentCount":0}`)
		a.HandleOutput(notification)
		workflow, ok = sink.BackgroundTask("workflow:session-1:run-workflow")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, workflow.Status)
		assert.Zero(t, qoderArchiveJobCount(a))
	})

	t.Run("non-incomplete error during retry settles as unknown outcome", func(t *testing.T) {
		t.Parallel()
		fixture := newQoderWorkflowFixture(t)
		require.NoError(t, os.Remove(fixture.outputFile))
		clock := testutil.NewQuartzMock(t)
		sink := &agenttest.Sink{}
		closed := qoderChildCloseSignal(sink, "workflow:session-1:run-workflow")
		a := newOfflineAgentWithRuntime(t, sink, clock, nil)
		newTimer, stopTimer := testutil.NewTimerTraps(t, clock, qoderArchiveTimerTag)
		ctx := testutil.DeadlineContext(t)
		a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
		a.HandleOutput([]byte(qoderWorkflowLaunch))
		a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))

		delay := testutil.WaitForTimer(t, ctx, newTimer)
		writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"failed","agentCount":0}`)
		testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)
		awaitQoderChildClose(t, ctx, closed)
		awaitQoderArchiveRetries(t, ctx, a)

		workflow, ok := sink.BackgroundTask("workflow:session-1:run-workflow")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, workflow.Status)
	})

	t.Run("retry timeout settles as unknown outcome", func(t *testing.T) {
		t.Parallel()
		fixture := newQoderWorkflowFixture(t)
		require.NoError(t, os.Remove(fixture.outputFile))
		clock := testutil.NewQuartzMock(t)
		sink := &agenttest.Sink{}
		closed := qoderChildCloseSignal(sink, "workflow:session-1:run-workflow")
		a := newOfflineAgentWithRuntime(t, sink, clock, nil)
		newTimer, stopTimer := testutil.NewTimerTraps(t, clock, qoderArchiveTimerTag)
		ctx := testutil.DeadlineContext(t)
		a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
		a.HandleOutput([]byte(qoderWorkflowLaunch))
		a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))

		elapsed := time.Duration(0)
		for elapsed < qoderArchiveRetryLimit {
			delay := testutil.WaitForTimer(t, ctx, newTimer)
			testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)
			elapsed += delay
		}
		awaitQoderChildClose(t, ctx, closed)
		awaitQoderArchiveRetries(t, ctx, a)

		workflow, ok := sink.BackgroundTask("workflow:session-1:run-workflow")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, workflow.Status)
	})

	t.Run("process exit settles as unknown outcome", func(t *testing.T) {
		t.Parallel()
		fixture := newQoderWorkflowFixture(t)
		require.NoError(t, os.Remove(fixture.outputFile))
		clock := testutil.NewQuartzMock(t)
		processDone := make(chan struct{})
		sink := &agenttest.Sink{}
		closed := qoderChildCloseSignal(sink, "workflow:session-1:run-workflow")
		a := newOfflineAgentWithRuntime(t, sink, clock, processDone)
		newTimer, stopTimer := testutil.NewTimerTraps(t, clock, qoderArchiveTimerTag)
		ctx := testutil.DeadlineContext(t)
		a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
		a.HandleOutput([]byte(qoderWorkflowLaunch))
		a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))

		assert.Equal(t, qoderArchiveRetryFirst, testutil.WaitForTimer(t, ctx, newTimer))
		close(processDone)
		stopTimer.MustWait(ctx).MustRelease(ctx)
		awaitQoderChildClose(t, ctx, closed)
		awaitQoderArchiveRetries(t, ctx, a)

		workflow, ok := sink.BackgroundTask("workflow:session-1:run-workflow")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, workflow.Status)
	})
}

func TestQoderBackgroundTasksChangedLeavesChildrenRunning(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)

	// Start a foreground local_agent, a foreground in_process_teammate, and a
	// background local_agent (run_in_background on its Agent tool_use).
	a.HandleOutput([]byte(qoderChildStarted))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_id":"mate-1","task_type":"in_process_teammate","description":"Reviewer","prompt":"Review the patch."}`))
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"session-1","message":{"role":"assistant","content":[{"type":"tool_use","id":"spawn-bg","name":"Agent","input":{"description":"Background child","prompt":"Work in background.","run_in_background":true}}]}}`))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"session-1","task_id":"task-bg","tool_use_id":"spawn-bg","task_type":"local_agent","description":"Background child","prompt":"Work in background."}`))

	// An empty background_tasks_changed list omits all three tasks, and each stays running until its final status.
	a.HandleOutput([]byte(`{"type":"system","subtype":"background_tasks_changed","session_id":"session-1","tasks":[]}`))

	fgAgent, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, fgAgent.Status, "foreground local_agent must stay running when omitted from background_tasks_changed")

	fgMate, ok := sink.BackgroundTask("mate-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, fgMate.Status, "foreground in_process_teammate must stay running when omitted from background_tasks_changed")

	bgAgent, ok := sink.BackgroundTask("spawn-bg")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, bgAgent.Status, "background local_agent must stay running when omitted from background_tasks_changed")
}

func TestQoderWorkflowReplayNonIncompleteArchiveErrorClosesWorkflow(t *testing.T) {
	t.Parallel()
	fixture := newQoderWorkflowFixture(t)
	writeQoderWorkflowFixtureFile(t, fixture.outputFile, `{"runId":"wf_1","taskId":"wf-1","workflowName":"native-code","status":"completed","agentCount":1}`)
	// Journal entry with an unknown child state produces a non-incomplete archive error
	// after canonical output.json has already confirmed completion.
	writeQoderWorkflowFixtureFile(t, fixture.journal, `{"type":"result","agentId":"child-1","result":{"state":"corrupt","outputPath":"/tmp/child-1.output","transcriptPath":"/tmp/agent-child-1.jsonl"}}`+"\n")

	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.opts = agent.Options{HomeDir: fixture.homeDir, WorkingDir: fixture.workingDir}
	a.HandleOutput([]byte(qoderWorkflowLaunch))
	a.HandleOutput(qoderWorkflowUserNotification(t, "session-1", "wf-1", "run-workflow", fixture.outputFile, "completed"))

	workflow, ok := sink.BackgroundTask("workflow:session-1:run-workflow")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, workflow.Status, "non-incomplete archive error on replay must close the workflow instead of stranding it running")
	assert.Empty(t, a.workflows)
	assert.NotEmpty(t, sink.LeapMuxNotifications())
}
