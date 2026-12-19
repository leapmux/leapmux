package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func TestRouteSubagentMessage_DropsTheForwardedSyntheticSkillBody(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Reviewer","prompt":"Inspect."}`))
	child := sink.Child("child-of-spawn-1")
	before := child.Messages()
	// The r2_subagent_skill probe forwards this synthetic text under the parent's spawn ID.
	a.HandleOutput([]byte(`{"type":"user","isSynthetic":true,"parent_tool_use_id":"spawn-1","message":{"role":"user","content":[{"type":"text","text":"# Keybindings Skill"}]}}`))
	assert.Empty(t, sink.Messages())
	assert.Equal(t, before, child.Messages())
}

func TestRouteSubagentMessage_KeepsTheSubagentAPIError(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Reviewer","prompt":"Inspect."}`))
	child := sink.Child("child-of-spawn-1")
	before := len(child.Messages())
	raw := claudeAPIErrorForTest(t, "API Error: 500 probe failure", "spawn-1")
	a.HandleOutput(raw)
	result := []byte(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"spawn-1","is_error":true,"content":"Agent terminated early due to an API error: 500 probe failure"}]}}`)
	a.HandleOutput(result)
	require.Len(t, child.Messages(), before+1)
	assert.JSONEq(t, string(raw), string(child.Messages()[before].Content))
	require.Len(t, sink.Messages(), 1)
	assert.JSONEq(t, string(result), string(sink.Messages()[0].Content))
}

func TestClaudeSubagentHandbackPersistsOneSharedReportInBothTranscripts(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newTestAgent(agentapi.NewProviderServices(sink))
	agent.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Parser reviewer","prompt":"Inspect the parser."}`))
	agent.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"handback-1","name":"SubagentHandback","input":{"message":"**Parser report**\n\n- Finding"}}]},"parent_tool_use_id":"spawn-1","task_description":"Parser reviewer"}`))
	agent.HandleOutput([]byte(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"handback-1","type":"tool_result","content":[{"type":"text","text":"{\"success\":true,\"message\":\"Report delivered to your caller.\"}"}]}]},"parent_tool_use_id":"spawn-1"}`))
	agent.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"handback-2","name":"SubagentHandback","input":{"message":"duplicate report"}}]},"parent_tool_use_id":"spawn-1","task_description":"Parser reviewer"}`))
	agent.HandleOutput([]byte(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"handback-2","type":"tool_result","content":[{"type":"text","text":"{\"success\":false,\"message\":\"already delivered\"}"}]}]},"parent_tool_use_id":"spawn-1"}`))
	assert.Empty(t, sink.LeapMuxNotifications(), "the child call alone does not prove that Claude delivered the report to the parent")
	child := sink.Child("child-of-spawn-1")
	require.Len(t, child.LeapMuxNotifications(), 1, "the child transcript records the report where the child made it")
	agent.HandleOutput([]byte(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"spawn-1","type":"tool_result","content":[{"type":"text","text":"report delivered separately"}]}]},"tool_use_result":{"status":"completed","agentId":"task-1","handback":"send","content":[{"type":"text","text":"report delivered separately"}]}}`))

	parentReports := sink.LeapMuxNotifications()
	require.Len(t, parentReports, 1)
	assert.Equal(t, "subagent_report", parentReports[0]["type"])
	assert.Equal(t, "**Parser report**\n\n- Finding", parentReports[0]["text"])
	assert.Equal(t, "Parser reviewer", parentReports[0]["label"])

	childReports := child.LeapMuxNotifications()
	require.Len(t, childReports, 1)
	assert.Equal(t, "subagent_report", childReports[0]["type"])
	assert.Equal(t, "**Parser report**\n\n- Finding", childReports[0]["text"])
	assert.Equal(t, "Parser reviewer", childReports[0]["label"])
	assert.NotContains(t, childReports[0], "status")
	assert.Equal(t, "send", parentReports[0]["status"])
	require.Len(t, child.Messages(), 1, "hand-back calls and acknowledgements must not render as tool rows")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, child.Messages()[0].Source)
}

func TestClaudeSubagentHandbackRespectsTheDeliveryOutcome(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		outcome      string
		wantInParent bool
	}{
		{outcome: "flagged", wantInParent: true},
		{outcome: "withheld", wantInParent: false},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			sink := &agenttest.Sink{}
			agent := newTestAgent(agentapi.NewProviderServices(sink))
			agent.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Reviewer","prompt":"Inspect."}`))
			agent.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"handback-1","name":"SubagentHandback","input":{"message":"Report"}}]},"parent_tool_use_id":"spawn-1","task_description":"Reviewer"}`))
			agent.HandleOutput([]byte(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"handback-1","type":"tool_result","content":"done"}]},"parent_tool_use_id":"spawn-1"}`))
			agent.HandleOutput([]byte(fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"spawn-1","type":"tool_result","content":"done"}]},"tool_use_result":{"handback":%q}}`, tc.outcome)))

			child := sink.Child("child-of-spawn-1")
			require.Len(t, child.LeapMuxNotifications(), 1)
			assert.NotContains(t, child.LeapMuxNotifications()[0], "status")
			if tc.wantInParent {
				require.Len(t, sink.LeapMuxNotifications(), 1)
				assert.Equal(t, tc.outcome, sink.LeapMuxNotifications()[0]["status"])
			} else {
				assert.Empty(t, sink.LeapMuxNotifications())
			}
		})
	}
}

func TestClaudeBackgroundSubagentHandbackUsesThePeerResultAndDropsTheChildEcho(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newTestAgent(agentapi.NewProviderServices(sink))
	agent.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Reviewer","prompt":"Inspect."}`))
	agent.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"handback-1","name":"SubagentHandback","input":{"message":"**Background report**\n\n- Finding"}}]},"parent_tool_use_id":"spawn-1","task_description":"Reviewer"}`))
	agent.HandleOutput([]byte(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"handback-1","type":"tool_result","content":"done"}]},"parent_tool_use_id":"spawn-1"}`))
	agent.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"**Background report**\n\n- Finding"}]},"parent_tool_use_id":"spawn-1","task_description":"Reviewer"}`))
	peerResult := `{"type":"result","subtype":"success","result":"done","origin":{"kind":"peer","from":"task-1","senderTaskId":"task-1","body":"[Subagent hand-back] The report follows:\n  **Background report**\n  \n  - Finding","handback":true}}`
	agent.HandleOutput([]byte(peerResult))

	child := sink.Child("child-of-spawn-1")
	require.Len(t, child.Messages(), 1, "the child echo must not duplicate the shared report")
	require.Len(t, child.LeapMuxNotifications(), 1)

	reports := sink.LeapMuxNotifications()
	require.Len(t, reports, 1)
	assert.Equal(t, "Reviewer", reports[0]["label"])
	assert.Equal(t, "**Background report**\n\n- Finding", reports[0]["text"])
	assert.Equal(t, "send", reports[0]["status"])
	assert.Zero(t, sink.MessageCount(), "the peer result is a report carrier, not a turn-end divider")
}

func TestClaudePeerHandbackSurvivesMissingChildState(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newTestAgent(agentapi.NewProviderServices(sink))
	agent.HandleOutput([]byte(`{"type":"result","subtype":"success","result":"done","origin":{"kind":"peer","from":"orphan-reviewer","senderTaskId":"unknown-task","body":"SECURITY WARNING: review carefully\n[Subagent hand-back] The report follows:\n  **Recovered report**\n  \n  - Finding","handback":true,"flagged":true}}`))

	reports := sink.LeapMuxNotifications()
	require.Len(t, reports, 1)
	assert.Equal(t, "orphan-reviewer", reports[0]["label"])
	assert.Equal(t, "**Recovered report**\n\n- Finding", reports[0]["text"])
	assert.Equal(t, "flagged", reports[0]["status"])
	assert.Zero(t, sink.MessageCount())
}

func TestClaudePeerHandbackUsesEventIdentityAcrossRestarts(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newTestAgent(agentapi.NewProviderServices(sink))
	agent.HandleOutput([]byte(`{"type":"result","uuid":"report-1","origin":{"kind":"peer","from":"orphan-reviewer","senderTaskId":"unknown-task","body":"[Subagent hand-back] The report follows:\n  Draft report","handback":true}}`))
	agent.HandleOutput([]byte(`{"type":"result","uuid":"report-2","origin":{"kind":"peer","from":"orphan-reviewer","senderTaskId":"unknown-task","body":"[Subagent hand-back] The report follows:\n  Corrected report","handback":true}}`))

	assert.Len(t, sink.LeapMuxNotifications(), 2, "a restarted peer task must keep its new report")
}

func TestClaudePeerHandbackReplayKeepsOneEventIdentity(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newTestAgent(agentapi.NewProviderServices(sink))
	line := []byte(`{"type":"result","uuid":"report-1","origin":{"kind":"peer","from":"reviewer","senderTaskId":"task-1","body":"[Subagent hand-back] The report follows:\n  Report","handback":true}}`)
	agent.HandleOutput(line)
	agent.HandleOutput(line)

	assert.Len(t, sink.LeapMuxNotifications(), 1, "one provider event must stay idempotent across replay")
}

// TestClaude_PendingTaskEndRecordsAndConsumes verifies the pending result map for a Task whose final result precedes task_started.
// recordPendingTaskEnd indexes the final status by the spawning tool-use ID.
// startTask consumes it under the task index's i.mu mutex when handleClaudeTaskStarted processes the late start.
// This test directly exercises storage and consumption so the reordered result cannot leave a Running row.
func TestClaude_PendingTaskEndRecordsAndConsumes(t *testing.T) {
	t.Parallel()
	var index claudeTaskIndex

	// A final result for spawn span "tu-1" arrives before task_started.
	index.recordPendingTaskEnd("tu-1", bgtask.StatusSucceeded)

	got, ok := index.startTask("task-1", bgtask.KindSubagent, "tu-1", "tu-1")
	assert.True(t, ok, "pending end taken on the late task_started")
	assert.Equal(t, bgtask.StatusSucceeded, got.status)
	_, ok = index.startTask("task-1", bgtask.KindSubagent, "tu-1", "tu-1")
	assert.False(t, ok, "entry consumed so it cannot fire twice")
}

// TestClaude_PendingTaskEndIgnoresEmptySpan verifies a result with no
// parent_tool_use_id (a non-forwarded envelope) does not seed a pending end
// that could never be matched by a task_started.
func TestClaude_PendingTaskEndIgnoresEmptySpan(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	a.tasks.recordPendingTaskEnd("", bgtask.StatusSucceeded)
	assert.Nil(t, a.tasks.runs.pendingEnd, "no entry recorded for an empty spawn span")
}

// Claude supports stopping one child through the stop_task control_request but provides no native child-input route.
// Assert both capability results here and through agenttest.AssertChildCapabilities.
func TestClaude_InterruptChildWithoutChildSteering(t *testing.T) {
	t.Parallel()

	assert.False(t, claudeProvider{}.ChildCapabilities(nil).AcceptsMessages,
		"Claude Code exposes no wire path that sends input to a subagent")
	_, sendsDirectInput := any(&Agent{}).(agentapi.ChildSteerer)
	assert.False(t, sendsDirectInput, "the agent must not implement ChildSteerer")
	_, interruptsChild := any(&Agent{}).(agentapi.ChildInterrupter)
	assert.True(t, interruptsChild, "the CLI's stop_task control_request stops one subagent alone")
}

// InterruptChild uses the registry row key, which equals Claude task_id, through this process's task index.
// A missing entry returns ErrChildRouteNotReady, which the handler can retry.
// Each of these absent routes must return the same sentinel:
//   - A previous process's task ID.
//   - An empty key.
//   - An early row still identified by its spawn span.
//   - A completed run whose notification removes its index entry.
func TestClaude_InterruptChildWithoutALiveTaskReturnsRetryable(t *testing.T) {
	t.Parallel()

	a := newTestAgent(agentapi.NewProviderServices(&agenttest.Sink{}))

	require.ErrorIs(t, a.InterruptChild("task-unknown", agentapi.StopContext{}), agentapi.ErrChildRouteNotReady)
	require.ErrorIs(t, a.InterruptChild("", agentapi.StopContext{}), agentapi.ErrChildRouteNotReady)
	require.ErrorIs(t, a.InterruptChild("prestart:spawn-1", agentapi.StopContext{}), agentapi.ErrChildRouteNotReady)

	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Reviewer","prompt":"Inspect."}`))
	assert.True(t, a.tasks.knowsTask("task-1"), "a task_started of this process registers the route")
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task-1","status":"completed"}`))
	require.ErrorIs(t, a.InterruptChild("task-1", agentapi.StopContext{}), agentapi.ErrChildRouteNotReady,
		"a finished run has nothing to stop, and its row key alone is no route")
}

// A forwarded child envelope can precede task_started, as a final result can precede the start through recordPendingTaskEnd.
// Before this correction, the missing task ID meant no child registry row.
// The tab therefore appeared idle with no thinking indicator while its transcript received live output.
func TestClaude_AForwardedEnvelopeBeforeTaskStartedOpensARunningRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))

	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"role": "assistant", "content": [{"type": "text", "text": "Working."}]}
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1, "the reordered envelope opens the row the task id could not")
	assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind)
	assert.Equal(t, bgtask.RoleChildTask, tasks[0].Role, "the first linked row owns child activity and routing")
	assert.Equal(t, bgtask.StatusRunning, tasks[0].Status,
		"the envelope that got here IS the subagent working")
	assert.Equal(t, "child-of-tu-spawn", tasks[0].ChildAgentID,
		"linked, or the child's own tab cannot find its run")
}

// The late task_started renames the early row to the task ID.
// Retain one row instead of creating another that orphans the first and counts the child twice.
func TestClaude_TheLateTaskStartedRenamesTheReorderedRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"role": "assistant", "content": [{"type": "text", "text": "Working."}]}
	}`))
	require.Len(t, sink.BackgroundTasks(), 1)

	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"description": "SCAN triage angle"
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1, "one run, one row")
	assert.Equal(t, "task-1", tasks[0].RowKey)
	assert.Equal(t, "SCAN triage angle", tasks[0].Title, "the real title lands on the renamed row")
	assert.Equal(t, "child-of-tu-spawn", tasks[0].ChildAgentID, "and it keeps its child")
}

// The ordinary order must be untouched: task_started first opens exactly one row
// under the task id, and its unconditional rename finds nothing to move.
func TestClaude_TaskStartedFirstOpensOneRowUnderTheTaskID(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))

	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"description": "SCAN triage angle"
	}`))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"role": "assistant", "content": [{"type": "text", "text": "Working."}]}
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, "task-1", tasks[0].RowKey)
}

// The child tab must open on its instruction instead of its first reply.
// In this test, task_started supplies the spawn prompt before forwarded output, so the prompt becomes the first child message.
// The separate reorder tests cover a forwarded envelope that arrives first.
func TestClaude_TaskStartedPersistsThePromptAsTheChildsFirstMessage(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))

	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"description": "SCAN triage angle",
		"prompt": "Review the diff and **report** every finding."
	}`))

	child := sink.Child("child-of-tu-spawn")
	msgs := child.Messages()
	require.Len(t, msgs, 1, "the prompt is the child transcript's only message so far")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, msgs[0].Source,
		"a USER envelope, so it renders as markdown in a user bubble like a typed message")
	assert.JSONEq(t, `{"content":"Review the diff and **report** every finding."}`, string(msgs[0].Content))
	assert.Empty(t, msgs[0].SpanID, "the prompt belongs to no tool span")

	// The subagent's own output still lands after it.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"role": "assistant", "content": [{"type": "text", "text": "On it."}]}
	}`))
	assert.Len(t, child.Messages(), 2)
}

// A background Task persists its opening prompt through the same spawn path, independently of whether or when the reader opens its tab.
func TestClaude_TaskStartedPersistsThePromptWithNoDescription(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"prompt": "First line\nSecond line"
	}`))

	child := sink.Child("child-of-tu-spawn")
	require.Len(t, child.Messages(), 1)
	assert.JSONEq(t, `{"content":"First line\nSecond line"}`, string(child.Messages()[0].Content))
}

// A task_started with no prompt must leave the transcript empty rather than
// persist a blank bubble.
func TestClaude_TaskStartedWithoutAPromptPersistsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"description": "SCAN triage angle"
	}`))

	child := sink.Child("child-of-tu-spawn")
	assert.Empty(t, child.Messages())
}

// A shell task (local_bash) has no transcript at all, so nothing is written.
func TestClaude_TaskStartedForAShellPersistsNoPrompt(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_bash",
		"prompt": "npm test"
	}`))

	// Assert the registry row's ChildAgentID instead of reading ChildSink's messages.
	// ChildSink creates its recording sink on demand, so an empty message list cannot prove that no shell child agent exists.
	// The actual row linkage proves that condition.
	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindShell, tasks[0].Kind)
	assert.Empty(t, tasks[0].ChildAgentID, "a shell task never gets a child transcript")
}

// task_notification supplies output_file for Task children and background shells.
// The output-file upsert must therefore preserve the task's indexed kind.
// Hardcoded KindShell formerly changed child rows into shell rows and removed their transcript link in the sidebar.
// The actual child tab still existed, but its row could no longer open it.
func TestClaude_TaskNotificationWithOutputFileKeepsTheSubagentKind(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"description": "Write two sentences about the ocean",
		"prompt": "Write two sentences about the ocean."
	}`))
	require.Len(t, sink.BackgroundTasks(), 1)
	require.Equal(t, bgtask.KindSubagent, sink.BackgroundTasks()[0].Kind)

	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_notification",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"status": "completed",
		"output_file": "/tmp/task-1.log"
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind, "the notification must not rewrite the kind")
	assert.Equal(t, "/tmp/task-1.log", tasks[0].Description)
}

// The shell output-file upsert must preserve its explicit shell kind also.
// A row recreated after eviction needs that kind to enter the correct display pool.
// The database rejects an unspecified kind for a new row instead of assuming a task type.
func TestClaude_TaskNotificationWithOutputFileKeepsTheShellKind(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-shell",
		"task_type": "local_bash",
		"description": "npm test"
	}`))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_notification",
		"task_id": "task-1",
		"tool_use_id": "tu-shell",
		"status": "completed",
		"output_file": "/tmp/shell.log"
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindShell, tasks[0].Kind)
}

// A dynamic workflow uses the same final notification path. The notification
// carries no task_type, so the task index must preserve the workflow kind.
func TestClaude_TaskNotificationWithOutputFileKeepsTheWorkflowKind(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "workflow-1",
		"tool_use_id": "tu-workflow",
		"task_type": "local_workflow",
		"workflow_name": "probe",
		"description": "Protocol probe"
	}`))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_notification",
		"task_id": "workflow-1",
		"tool_use_id": "tu-workflow",
		"status": "stopped",
		"output_file": "/tmp/workflow-1.log",
		"summary": "Protocol probe"
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindWorkflow, tasks[0].Kind)
	assert.Equal(t, bgtask.StatusStopped, tasks[0].Status)
	assert.Equal(t, "/tmp/workflow-1.log", tasks[0].Description)
	assert.Empty(t, tasks[0].ChildAgentID)
}

// background_tasks_changed replaces the CLI's live background list and excludes tasks with isBackgrounded=false.
// A foreground shell registers as local_bash after two seconds and already owns a registry row, but appears in no background-list payload.
//
// Keep this event as a no-op because the registry intentionally retains foreground shells also.
// Applying replacement semantics would delete a visible foreground row.
// A full native event queue first discards an event that is neither start nor end.
// Losing a background-list event could therefore hide a real background shell during its run.
func TestClaude_BackgroundTasksChangedLeavesTheRegistryAlone(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-sh",
		"tool_use_id": "tu-shell",
		"task_type": "local_bash",
		"description": "task test-e2e"
	}`))
	require.Len(t, sink.BackgroundTasks(), 1)

	// The empty list is the payload a FOREGROUND shell produces: nothing is
	// backgrounded, so the CLI reports no live background task.
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "background_tasks_changed",
		"tasks": []
	}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1, "the level signal must not evict the row")
	assert.Equal(t, "task-sh", tasks[0].RowKey)
	assert.Equal(t, bgtask.StatusRunning, tasks[0].Status)
	assert.Equal(t, "task test-e2e", tasks[0].Title)
	assertTaskEventConsumed(t, sink)
}

// task_updated drives row status transitions on final statuses and paused.
func TestClaude_TaskUpdatedDoesNotChangeTheRow(t *testing.T) {
	t.Parallel()

	t.Run("final completed closes row", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system",
			"subtype": "task_started",
			"task_id": "task-sh",
			"tool_use_id": "tu-shell",
			"task_type": "local_bash",
			"description": "sleep 30"
		}`))
		require.Len(t, sink.BackgroundTasks(), 1)

		a.HandleOutput([]byte(`{
			"type": "system",
			"subtype": "task_updated",
			"task_id": "task-sh",
			"patch": {"status": "completed", "end_time": 1760000000000, "is_backgrounded": true}
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero(), "final task_updated closes the row")
		assertTaskEventConsumed(t, sink)
	})

	t.Run("paused updates row without closing", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system",
			"subtype": "task_started",
			"task_id": "task-agent",
			"tool_use_id": "tu-agent",
			"task_type": "local_agent",
			"description": "Review changes"
		}`))

		a.HandleOutput([]byte(`{
			"type": "system",
			"subtype": "task_updated",
			"task_id": "task-agent",
			"patch": {"status": "paused", "description": "Waiting for input"}
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusPaused, tasks[0].Status)
		assert.True(t, tasks[0].EndedAt.IsZero(), "paused leaves the row open")
		assertTaskEventConsumed(t, sink)
	})
}

// A task event without an earlier task_started creates no row.
// Only start and final-notification events drive row creation.
// task_updated and background_tasks_changed therefore cannot create a row for an unknown task.
func TestClaude_TaskUpdatedForAnUnknownTaskCreatesNoRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_updated",
		"task_id": "task-never-started",
		"patch": {"is_backgrounded": true}
	}`))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "background_tasks_changed",
		"tasks": [{"task_id": "task-never-started", "task_type": "local_bash", "description": "sleep 30"}]
	}`))

	assert.Empty(t, sink.BackgroundTasks())
	assertTaskEventConsumed(t, sink)
}

// assertTaskEventConsumed verifies that a task event reaches neither persistence path.
// A system line declined by claudeHandleTaskEvent can enter PersistNotification when the classifier permits consolidation, or otherwise PersistMessage.
// Checking only one path could incorrectly pass when the line enters the other.
func assertTaskEventConsumed(t *testing.T, sink *agenttest.Sink) {
	t.Helper()
	assert.Empty(t, sink.Messages(), "a consumed event never reaches the transcript")
	assert.Empty(t, sink.PersistedNotifications(), "nor the notification thread")
}

// A replayed task_started (a re-attach after a worker restart) must not stack a
// second copy of the prompt on top of the transcript it already introduced.
func TestClaude_ReplayedTaskStartedDoesNotDuplicateThePrompt(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	started := []byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"prompt": "Do the thing."
	}`)
	a.HandleOutput(started)
	a.HandleOutput(started)

	child := sink.Child("child-of-tu-spawn")
	assert.Len(t, child.Messages(), 1)
}

// --- A subagent spawn owns no span ---

func TestClaude_ToolSpawnsSubagent(t *testing.T) {
	t.Parallel()

	assert.True(t, claudeToolSpawnsSubagent(ToolNameAgent))
	assert.True(t, claudeToolSpawnsSubagent(ToolNameTask),
		"Task is the legacy wire name for the SAME Agent tool")

	// The to-do tools share the Task prefix but start no subagent.
	for _, name := range []string{
		"Read", "Bash", "TaskCreate", "TaskUpdate", "TaskGet",
		"TaskList", "TaskOutput", "TaskStop", "AgentTool", "",
	} {
		assert.False(t, claudeToolSpawnsSubagent(name), "%q does not spawn", name)
	}
}

// A spawn tool_use opens no span and reserves no color.
// It still carries the span ID that the frontend pairs with tool_result and the span type later read through GetSpanType.
func TestClaude_AgentToolUseOpensNoSpan(t *testing.T) {
	t.Parallel()

	for _, toolName := range []string{ToolNameAgent, ToolNameTask} {
		t.Run(toolName, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			a := newTestAgent(agentapi.NewProviderServices(sink))
			a.HandleOutput([]byte(`{
				"type": "assistant",
				"message": {"role": "assistant", "content": [
					{"type": "tool_use", "id": "tu-spawn", "name": "` + toolName + `",
					 "input": {"description": "explore", "prompt": "look around"}}
				]}
			}`))

			assert.Empty(t, sink.OpenSpans(), "a spawn opens no span")
			assert.Empty(t, sink.ReservedColorSpans(),
				"a spawn reserves no color, so none is blocked while it runs")
			assert.Equal(t, toolName, sink.GetSpanType("tu-spawn"),
				"the span type is still recorded for the tool_result")

			msgs := sink.Messages()
			require.Len(t, msgs, 1)
			assert.Equal(t, "tu-spawn", msgs[0].SpanID, "the row still carries the span id")
			assert.Empty(t, msgs[0].SpansOpenAtPersist, "nothing else was open, so no rail")
		})
	}
}

// The guard is not too wide: an ordinary tool still opens a span and reserves
// a color.
func TestClaude_OrdinaryToolUseStillOpensASpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))

	open := sink.OpenSpans()
	require.Len(t, open, 1)
	assert.Equal(t, "tu-read", open[0].SpanID)
	assert.Equal(t, []string{"tu-read"}, sink.ReservedColorSpans())
}

// One assistant envelope can carry parallel tool calls. The spawn among them
// opens nothing while its siblings still open their spans.
func TestClaude_ParallelBlocksOpenOnlyTheNonSpawns(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-spawn", "name": "Agent", "input": {"prompt": "go"}},
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))

	open := sink.OpenSpans()
	require.Len(t, open, 1, "only the Read opens a span")
	assert.Equal(t, "tu-read", open[0].SpanID)
	// spanID/spanColor come from the FIRST tool_use block, which is the spawn,
	// so no color is reserved for this row at all.
	assert.Empty(t, sink.ReservedColorSpans())
}

// The spawn's tool_result closes nothing and draws no rail of its own.
func TestClaude_AgentToolResultDrawsNoRail(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-spawn", "name": "Agent", "input": {"prompt": "go"}}
		]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "user",
		"message": {"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "tu-spawn", "content": "the finding"}
		]}
	}`))

	msgs := sink.Messages()
	require.Len(t, msgs, 2)
	assert.True(t, msgs[1].Closing, "the tool_result is still a closer")
	assert.Equal(t, ToolNameAgent, msgs[1].SpanType,
		"span_type survives because the spawn never closed a span to forget it")
	assert.Empty(t, msgs[1].SpansOpenAtPersist, "and it draws no rail")
	assert.Empty(t, sink.OpenSpans())
}

// A spawn during an active Read call draws only that Read's rail, with one column rather than two.
func TestClaude_SpawnInsideOpenReadDrawsOneColumn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-spawn", "name": "Agent", "input": {"prompt": "go"}}
		]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "user",
		"message": {"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "tu-spawn", "content": "the finding"}
		]}
	}`))

	msgs := sink.Messages()
	require.Len(t, msgs, 3)
	for i, msg := range msgs[1:] {
		require.Len(t, msg.SpansOpenAtPersist, 1, "spawn row %d draws exactly one column", i)
		assert.Equal(t, "tu-read", msg.SpansOpenAtPersist[0].SpanID)
	}
	// The Read span remains open after both spawn rows and is the only open span.
	// The spawn tool_result calls CloseSpan but owns no span to remove, so it cannot change the Read column.
	assert.Equal(t, []string{"tu-spawn"}, sink.ClosedSpans())
	open := sink.OpenSpans()
	require.Len(t, open, 1, "the Read is still the only span that ever opened")
	assert.Equal(t, "tu-read", open[0].SpanID)
	assert.Equal(t, ToolNameAgent, sink.GetSpanType("tu-spawn"),
		"the close kept the recorded type, so the tool_result persisted the real name")
}

// Workflow starts several agents and waits for the last to end, so it also owns no span.
// Its tool_use initially opens a span because the CLI feature flag prevents stable name-based detection.
// task_started supplies the first authoritative workflow classification and releases that span.
func TestClaude_WorkflowTaskStartedGivesTheSpanBack(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-wf", "name": "Workflow", "input": {"name": "review"}}
		]}
	}`))
	require.Len(t, sink.OpenSpans(), 1, "the tool_use opened one before we knew")

	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-wf",
		"tool_use_id": "tu-wf",
		"task_type": "local_workflow",
		"workflow_name": "review"
	}`))

	assert.Equal(t, []string{"tu-wf"}, sink.ClosedSpans(),
		"the span is given back although the workflow run keeps going")
	assert.Equal(t, "Workflow", sink.GetSpanType("tu-wf"),
		"and the recorded type survives, so the tool_result reads it back")

	// A tool row persisted after the discard draws no rail.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))
	msgs := sink.Messages()
	require.Len(t, msgs, 2)
	assert.Empty(t, msgs[1].SpansOpenAtPersist, "the workflow rail is gone")
}

// A shell keeps its ordinary Bash rail until tool_result closes it.
// Both background shells and foreground commands beyond the two-second registration threshold emit the same task_started shape.
// This test therefore verifies span preservation for both.
func TestClaude_ShellTaskStartedKeepsTheSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-bash", "name": "Bash", "input": {"command": "sleep 100"}}
		]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-sh",
		"tool_use_id": "tu-bash",
		"task_type": "local_bash",
		"description": "sleep 100"
	}`))

	assert.Empty(t, sink.ClosedSpans(), "a background shell keeps its span")
	open := sink.OpenSpans()
	require.Len(t, open, 1)
	assert.Equal(t, "tu-bash", open[0].SpanID)
}

// claudeToolSpawnsSubagent identifies a local_agent Task by name and opens no span for it.
// task_started still applies the task-type release check.
// That release changes nothing because no span exists and later rows therefore draw no spawn rail.
func TestClaude_AgentTaskStartedLeavesNoSpanOpen(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-spawn", "name": "Agent", "input": {"prompt": "go"}}
		]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"prompt": "go"
	}`))

	assert.Empty(t, sink.OpenSpans())

	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))
	msgs := sink.Messages()
	require.Len(t, msgs, 2)
	assert.Empty(t, msgs[1].SpansOpenAtPersist, "the spawn left no rail behind")
}

// task_started determines spawn behavior even for an unlisted task type.
// Release that task's span also.
// Using only known tool names would leave its rail open throughout the child run.
func TestClaude_UnknownTaskTypeGivesTheSpanBack(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	// A spawning tool whose wire name is in no list, so its tool_use opens a span.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-x", "name": "Delegate", "input": {"prompt": "go"}}
		]}
	}`))
	require.Len(t, sink.OpenSpans(), 1, "the unknown name opened one before we knew")

	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-x",
		"tool_use_id": "tu-x",
		"task_type": "local_fleet",
		"prompt": "go"
	}`))

	assert.Equal(t, []string{"tu-x"}, sink.ClosedSpans())
	assert.Equal(t, "Delegate", sink.GetSpanType("tu-x"),
		"the recorded type survives, so the tool_result reads it back")

	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))
	msgs := sink.Messages()
	require.Len(t, msgs, 2)
	assert.Empty(t, msgs[1].SpansOpenAtPersist, "the unknown spawn's rail is gone")
}

// A workflow event without a tool_use_id has no span to identify, so it discards
// nothing rather than discarding the empty id.
func TestClaude_WorkflowTaskStartedWithoutToolUseIDClosesNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-wf",
		"task_type": "local_workflow"
	}`))

	assert.Empty(t, sink.ClosedSpans())
	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindWorkflow, tasks[0].Kind)
	assert.Empty(t, tasks[0].GroupKey, "a workflow name is optional")
	assert.Empty(t, tasks[0].ChildAgentID)
}

// Reserve a child tool's color under its spawn span instead of the root.
// The reservation's parent determines its column, so using the root would color it for the wrong transcript.
// claudeSpanInfoFor accepts that parent from its caller, which supplies the only difference between these transcript paths.
func TestClaude_ChildTranscriptReservesUnderTheSpawnSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))

	child := sink.Child("child-of-tu-spawn")
	assert.Equal(t, []agenttest.SpanOpen{{SpanID: "tu-read", ParentSpanID: "tu-spawn"}},
		child.ReservedColors(), "the child reserves under the spawn span")
	assert.Empty(t, sink.ReservedColors(), "and nothing is reserved in the parent transcript")
}

// A spawn explicitly reports span_color=0, so persistence must preserve that value instead of replacing it with connector color.
// A main-session envelope can resolve ParentSpanID from its own tool_use_id, including a still-open span.
// Using that parent's color would tint a spawn card without a corresponding rail.
func TestClaude_SpawnRowUnderAnOpenParentStillTakesTheNeutralBorder(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))
	// A top-level envelope carrying tool_use_id: the parent span resolves to it.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"tool_use_id": "tu-read",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-spawn", "name": "Agent", "input": {"prompt": "go"}}
		]}
	}`))

	msgs := sink.Messages()
	require.Len(t, msgs, 2)
	assert.Equal(t, "tu-read", msgs[1].ParentSpanID, "the spawn row does sit under the open Read")
	assert.True(t, msgs[1].NoSpan,
		"and it is marked as owning no span, so nothing substitutes a colour for its 0")
	assert.Equal(t, []string{"tu-read"}, sink.ReservedColorSpans(),
		"only the Read reserved a colour; the spawn reserved none")
}

// A child can start another child, and that nested spawn owns no span in the current child transcript.
// Its output belongs to its own separate transcript.
func TestClaude_NestedSpawnOpensNoSpanInTheChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	// A forwarded envelope carries the spawning tool_use id, which routes it to
	// the child transcript.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"role": "assistant", "content": [
			{"type": "tool_use", "id": "tu-nested", "name": "Agent", "input": {"prompt": "go deeper"}},
			{"type": "tool_use", "id": "tu-read", "name": "Read", "input": {"file_path": "/tmp/a"}}
		]}
	}`))

	assert.Empty(t, sink.OpenSpans(), "the parent transcript is untouched")

	child := sink.Child("child-of-tu-spawn")
	open := child.OpenSpans()
	require.Len(t, open, 1, "only the Read opens a span in the child transcript")
	assert.Equal(t, "tu-read", open[0].SpanID)
	assert.Empty(t, child.ReservedColorSpans(),
		"the row's color comes from the first block, which is the nested spawn")
	assert.Equal(t, ToolNameAgent, child.GetSpanType("tu-nested"),
		"the nested spawn's type is still recorded for its tool_result")
}

// --- SendMessage restart ---
//
// Claude restarts an ended child after a parent message and repeats task_started with the same task_id.
// That event alone also matches resumed-session hydration, which announces every preceding task with final registry status.
// Record delivery intent at SendMessage and consume it at the corresponding task_started.
// These tests verify both steps and the invalid restart classifications they exclude.

// spawnAndFinishSubagent replays a complete first run:
//   - Spawn.
//   - One reply.
//   - Final notification.
//
// It returns the child's sink.
// The actual lifecycle establishes a successful final row and its transcript link before testing restart behavior.
// No directly seeded row replaces that prerequisite.
func spawnAndFinishSubagent(t *testing.T, a *Agent, sink *agenttest.Sink) *agenttest.Sink {
	t.Helper()
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"description": "Explore the parser",
		"prompt": "Find every caller."
	}`))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Found three."}]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_notification",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"status": "completed",
		"summary": "done"
	}`))
	child := sink.Child("child-of-tu-spawn")
	_, status, found, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, found, "the first run left a registry row")
	require.True(t, status.IsFinished(), "the first run finished")
	return child
}

// spanIDs flattens the recorded opens to their span ids.
func spanIDs(opens []agenttest.SpanOpen) []string {
	ids := make([]string, 0, len(opens))
	for _, o := range opens {
		ids = append(ids, o.SpanID)
	}
	return ids
}

// sendMessageTo supplies the parent's SendMessage tool_use and records expected restart delivery.
func sendMessageTo(a *Agent, toolUseID, recipient string) {
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"content": [{
			"type": "tool_use",
			"id": "` + toolUseID + `",
			"name": "SendMessage",
			"input": {"to": "` + recipient + `", "message": "keep going"}
		}]}
	}`))
}

// restartTaskStarted supplies the CLI's confirmed restart event.
// The tool_use_id identifies the restarting SendMessage call instead of the original spawn.
// Its prompt contains the text that the child actually receives.
func restartTaskStarted(a *Agent, toolUseID, prompt string) {
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "` + toolUseID + `",
		"task_type": "local_agent",
		"description": "Explore the parser",
		"prompt": "` + prompt + `"
	}`))
}

func TestClaude_SendMessageRevivesAFinishedSubagent(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(),
		"the armed task_started reopens the registry row")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, status, "the row is active again")

	msgs := child.Messages()
	require.Len(t, msgs, before+1, "the delivered message is appended to the SAME transcript")
	last := msgs[len(msgs)-1]
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, last.Source)
	assert.JSONEq(t, `{"content":"Also check the tests."}`, string(last.Content),
		"the text recorded is what task_started says the subagent received")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, last.LandmarkKind,
		"a mid-transcript message carries a user-message landmark")
}

// The restart task_started identifies SendMessage while that call still runs in the parent transcript.
// Keep its span open until its own tool_result closes it.
// An earlier release would leave connector_end without a preceding rail.
func TestClaude_ReviveDoesNotCloseTheSendMessageSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageTo(a, "tu-send", "task-1")
	require.Contains(t, spanIDs(sink.OpenSpans()), "tu-send", "SendMessage owns an ordinary span")
	restartTaskStarted(a, "tu-send", "more work")

	assert.NotContains(t, sink.ClosedSpans(), "tu-send",
		"a re-registration's tool_use_id is not a spawn span")
}

// A genuine first spawn still needs the task-type CloseSpan operation.
// Its output belongs to a separate transcript, so it owns no rail in this transcript.
func TestClaude_FirstTaskStartedStillClosesTheSpawnSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_workflow",
		"description": "a workflow run"
	}`))

	assert.Contains(t, sink.ClosedSpans(), "tu-spawn")
}

// Resumed-session hydration repeats task_started for an ended row without any current SendMessage.
// Reviving that row would reopen each previous child with no later close.
func TestClaude_TaskStartedWithoutASendMessageDoesNotRevive(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	restartTaskStarted(a, "tu-spawn", "(resumed agent)")

	assert.Empty(t, sink.RevivedTasks(), "an unarmed re-registration is not a revive")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status, "the row keeps its final status")
	assert.Len(t, child.Messages(), before, "nothing is appended to the transcript")
}

// A delivery intent lasts only until its sending turn ends.
// An intent with no matching restart by then can describe one of these sends:
//   - A message to a live child.
//   - A foreign recipient.
//   - A send refused by the CLI.
//
// The turn end removes it.
func TestClaude_SendMessageArmExpiresAtTheTurnEnd(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageTo(a, "tu-send", "task-1")
	a.HandleOutput([]byte(`{"type": "result", "subtype": "success", "result": "ok"}`))
	restartTaskStarted(a, "tu-send", "too late")

	assert.Empty(t, sink.RevivedTasks(), "the arm did not survive the turn")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status)
}

// to can identify a display name, another session, or a uds:/bridge:/did: address.
// None identifies a row in this registry, so its delivery intent matches no restart.
func TestClaude_SendMessageToAnUnknownRecipientIsInert(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	sendMessageTo(a, "tu-send", "bridge:some-other-machine")
	restartTaskStarted(a, "tu-send", "not for us")

	assert.Empty(t, sink.RevivedTasks())
	assert.Len(t, child.Messages(), before)
}

// A SendMessage to a Running child changes no registry state.
// The CLI queues that message without emitting task_started.
func TestClaude_SendMessageToARunningSubagentDoesNotRevive(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_started",
		"task_id": "task-1",
		"tool_use_id": "tu-spawn",
		"task_type": "local_agent",
		"prompt": "Find every caller."
	}`))

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "more work")

	assert.Empty(t, sink.RevivedTasks(), "an active row has nothing to revive")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, status)
}

// A child's SendMessage reaches this provider through the child transcript router.
// That path must also record delivery intent for its recipient.
func TestClaude_SendMessageFromAChildTranscriptArms(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	// A DIFFERENT subagent sends the message, so the envelope is forwarded.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-other-spawn",
		"message": {"content": [{
			"type": "tool_use",
			"id": "tu-send",
			"name": "SendMessage",
			"input": {"to": "task-1", "message": "keep going"}
		}]}
	}`))
	restartTaskStarted(a, "tu-send", "from a sibling")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(),
		"a subagent's SendMessage arms the same restart the parent's does")
}

// sendMessageFromChild forwards a child's SendMessage under its spawn span.
// Its delivery intent belongs to that child's turn, which can outlive the root turn.
func sendMessageFromChild(a *Agent, spawnSpanID, toolUseID, recipient string) {
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "` + spawnSpanID + `",
		"message": {"content": [{
			"type": "tool_use",
			"id": "` + toolUseID + `",
			"name": "SendMessage",
			"input": {"to": "` + recipient + `", "message": "keep going"}
		}]}
	}`))
}

// A background child can outlive the root turn and later message an ended sibling.
// Keep that child's delivery intent after the root result.
// Clearing every scope at the root boundary would prevent the later task_started from reopening its recipient and recording the message.
func TestClaude_AChildArmSurvivesTheRootTurnEnd(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageFromChild(a, "tu-other-spawn", "tu-send", "task-1")
	a.HandleOutput([]byte(`{"type": "result", "subtype": "success", "result": "ok"}`))
	restartTaskStarted(a, "tu-send", "from a sibling")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(),
		"the root's turn end drops only the root's own arms")
}

// The child's own forwarded result ends its delivery-intent lifetime.
// Remove each unconsumed intent then instead of retaining it for the agent lifetime.
func TestClaude_AChildArmExpiresAtTheChildTurnEnd(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageFromChild(a, "tu-other-spawn", "tu-send", "task-1")
	a.HandleOutput([]byte(`{
		"type": "result",
		"parent_tool_use_id": "tu-other-spawn",
		"subtype": "success",
		"result": "ok"
	}`))
	restartTaskStarted(a, "tu-send", "too late")

	assert.Empty(t, sink.RevivedTasks(), "the arm did not survive the sending transcript's turn")
}

// A child turn's end must preserve root-scoped delivery intents.
// The scopes use distinct keys because a child commonly ends during an active root turn.
func TestClaude_AChildTurnEndKeepsTheRootArms(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageTo(a, "tu-send", "task-1")
	a.HandleOutput([]byte(`{
		"type": "result",
		"parent_tool_use_id": "tu-other-spawn",
		"subtype": "success",
		"result": "ok"
	}`))
	restartTaskStarted(a, "tu-send", "still armed")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(),
		"a subagent's turn end leaves the root's arms alone")
}

// Forwarded output after restart must use the child's existing transcript for either native tool-use ID.
// The original spawn span resolves one form, and the registry row key resolves the repeated-registration form.
//
// This test verifies transcript identity.
// TestClaude_RestartedSubagentKeepsOneRegistryRow separately requires one registry row for that same run.
// Preserving only the transcript formerly left a duplicate entry in the background-task list.
func TestClaude_RestartedSubagentOutputStaysInOneTranscript(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		parentToolUseID string
	}{
		{"original spawn span", "tu-spawn"},
		{"the re-registered tool_use id", "tu-send"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			a := newTestAgent(agentapi.NewProviderServices(sink))
			child := spawnAndFinishSubagent(t, a, sink)
			before := len(child.Messages())

			sendMessageTo(a, "tu-send", "task-1")
			restartTaskStarted(a, "tu-send", "Also check the tests.")
			a.HandleOutput([]byte(`{
				"type": "assistant",
				"parent_tool_use_id": "` + tc.parentToolUseID + `",
				"message": {"content": [{"type": "text", "text": "Checked them."}]}
			}`))

			msgs := child.Messages()
			require.Len(t, msgs, before+2, "the restart message and the new reply both land here")
			assert.Contains(t, string(msgs[len(msgs)-1].Content), "Checked them.")
			// Require one registry row as well as one transcript for either envelope ID.
			// Two rows linked to the same child would list it twice and open the same tab from both entries.
			assert.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
				"and the run keeps the single row it already had")
		})
	}
}

// A restart without a prompt still reopens its row.
// The child runs again and needs its thinking indicator even when no new text exists.
func TestClaude_ReviveWithoutAPromptStillReopensTheRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "   ")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
	assert.Len(t, child.Messages(), before, "a blank prompt persists no bubble")
}

// One SendMessage permits one restart.
// A duplicate task_started must not reopen the row after it closes again.
func TestClaude_OneSendMessageArmsOneRevive(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "first")
	a.HandleOutput([]byte(`{
		"type": "system",
		"subtype": "task_notification",
		"task_id": "task-1",
		"tool_use_id": "tu-send",
		"status": "completed"
	}`))
	restartTaskStarted(a, "tu-send", "second")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(), "the arm was consumed by the first")
}

// One assistant message can contain parallel SendMessage calls to two ended children.
// Record delivery intent for both recipients.
func TestClaude_SendMessageArmsEveryRecipientInOneMessage(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	for _, spawn := range []string{"tu-spawn-a", "tu-spawn-b"} {
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-` + spawn + `", "tool_use_id": "` + spawn + `",
			"task_type": "local_agent", "prompt": "go"
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-` + spawn + `", "status": "completed"
		}`))
	}

	a.HandleOutput([]byte(`{
		"type": "assistant",
		"message": {"content": [
			{"type": "tool_use", "id": "tu-send-a", "name": "SendMessage",
			 "input": {"to": "task-tu-spawn-a", "message": "one"}},
			{"type": "tool_use", "id": "tu-send-b", "name": "SendMessage",
			 "input": {"to": "task-tu-spawn-b", "message": "two"}}
		]}
	}`))
	for _, spawn := range []string{"tu-spawn-a", "tu-spawn-b"} {
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-` + spawn + `", "tool_use_id": "tu-send-` + spawn + `",
			"task_type": "local_agent", "prompt": "more"
		}`))
	}

	assert.ElementsMatch(t, []string{"task-tu-spawn-a", "task-tu-spawn-b"}, sink.RevivedTasks(),
		"a parallel pair of sends arms a restart for each recipient")
}

// Unreadable SendMessage input must neither stop the turn nor record delivery intent.
// to can be absent in malformed input or use a non-string structure permitted by the varying schema.
func TestClaude_SendMessageWithUnreadableInputArmsNothing(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		`{"message": "no recipient"}`,
		`{"to": {"nested": "object"}, "message": "wrong type"}`,
		`"not an object at all"`,
		`{"to": "", "message": "blank recipient"}`,
	} {
		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		spawnAndFinishSubagent(t, a, sink)

		a.HandleOutput([]byte(`{
			"type": "assistant",
			"message": {"content": [{
				"type": "tool_use", "id": "tu-send", "name": "SendMessage",
				"input": ` + input + `
			}]}
		}`))
		restartTaskStarted(a, "tu-send", "should not land")

		assert.Empty(t, sink.RevivedTasks(), "input %s must arm nothing", input)
	}
}

// A failed registry read supplies unknown state instead of proving that a row is absent.
// Treating it as absence formerly misclassified a restart during a worker's first registry read.
// That path released the active SendMessage span and treated the ended child as a new spawn.
func TestClaude_AnUnreadableRegistryDoesNotFreeTheSendMessageSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{LookupErr: errors.New("database is locked")}
	a := newTestAgent(agentapi.NewProviderServices(sink))

	sendMessageTo(a, "tu-send", "task-1")
	require.Contains(t, spanIDs(sink.OpenSpans()), "tu-send")
	restartTaskStarted(a, "tu-send", "more work")

	assert.NotContains(t, sink.ClosedSpans(), "tu-send",
		"a registry it could not read cannot prove this is a spawn")
	assert.NotContains(t, sink.ChildAgentIDs(), "child-of-tu-send",
		"nor can it prove the id is a spawn span worth opening a transcript from")
}

// A restart without a stored child link cannot resolve its transcript through that row.
// A failed linkage write can cause this state; display eviction preserves a linked row in storage.
// The event's tool_use_id identifies SendMessage, so EnsureChildAgent must not use it as a spawn span.
// Doing so creates a second transcript that later original-span envelopes duplicate.
func TestClaude_ReviveWithAnUnlinkedRowOpensNoSecondTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())
	// The child transcript exists; only the row's linkage to it is missing.
	sink.UnlinkBackgroundTask("task-1")

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.NotContains(t, sink.ChildAgentIDs(), "child-of-tu-send",
		"a SendMessage id must never open a transcript")
	assert.Len(t, child.Messages(), before, "the router writes nothing to a transcript the row does not identify")

	// Refusing the SendMessage ID does not remove the child's existing transcript.
	// Its own output can still resolve that transcript through the original spawn span.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Checked them."}]}
	}`))

	msgs := child.Messages()
	require.Len(t, msgs, before+1, "the reply lands in the subagent's own transcript")
	assert.Contains(t, string(msgs[before].Content), "Checked them.")
}

// Consume delivery intent only after a restart resolves its child transcript.
// An unresolved task_started retains that intent for a later retry.
// A failed registry revival preserves it for the same reason.
func TestClaude_ATaskStartedThatResolvesNoChildKeepsTheArm(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	sink.UnlinkBackgroundTask("task-1")

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.Empty(t, sink.RevivedTasks(), "no transcript resolved, so no revive happened")
	rearmed, _ := a.tasks.takeClaudeRestart("task-1")
	assert.True(t, rearmed, "the arm is still standing for a retry")
}

// The CLI can forward a restarted result under the original spawn span.
// The first run removes that span from the tool-use index, while restart also indexes the SendMessage call.
// Without the child-to-task fallback, a missing original-span index would leave the reopened row Running for the agent lifetime.
func TestClaude_ARestartedResultUnderTheSpawnSpanClosesTheRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	require.Equal(t, bgtask.StatusRunning, status, "the restart reopened the row")

	a.HandleOutput([]byte(`{
		"type": "result",
		"parent_tool_use_id": "tu-spawn",
		"subtype": "success"
	}`))

	_, status, ok, _ = sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status,
		"the restarted run's result closes the row it reopened")
}

// --- Wake restart ---
//
// Claude Code 2.1.233 also restarts an ended child when its own background shell completes.
// task_started then carries a <task-notification> prompt without tool_use_id.
// Reopen the row but exclude that model-facing harness notification from the user transcript.

// wakePrompt is the block the CLI hands a subagent when its shell completes.
func wakePrompt(shellTaskID string) string {
	return "<task-notification>\n<task-id>" + shellTaskID + "</task-id>\n" +
		"<tool-use-id>tu-bash</tool-use-id>\n<status>completed</status>\n</task-notification>"
}

// finishShellTask replays a backgrounded shell of the subagent, start to finish,
// so this process saw the id the wake block identifies.
func finishShellTask(a *Agent, shellTaskID string) {
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "` + shellTaskID + `", "tool_use_id": "tu-bash", "task_type": "local_bash"
	}`))
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_notification",
		"task_id": "` + shellTaskID + `", "tool_use_id": "tu-bash", "status": "completed"
	}`))
}

func TestClaude_AShellWakeRevivesTheSubagentWithoutAMessage(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())
	finishShellTask(a, "shell-1")

	// The wake carries no tool_use_id at all, which is the shape the CLI emits.
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "task_type": "local_agent",
		"prompt": ` + strconv.Quote(wakePrompt("shell-1")) + `
	}`))

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(), "the woken subagent's row reopens")
	assert.Len(t, child.Messages(), before,
		"a wake block is harness plumbing, not a message the user asked for")
}

// Exclude resumed-session hydration, which repeats earlier task prompts.
// The shell identified by an earlier wake belongs to a preceding process's completed-shell record, not this process's record.
func TestClaude_AWakeIdentifyingAnUnseenShellDoesNotRevive(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "task_type": "local_agent",
		"prompt": ` + strconv.Quote(wakePrompt("shell-from-a-previous-process")) + `
	}`))

	assert.Empty(t, sink.RevivedTasks(), "a wake this process cannot corroborate is not proof")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status)
}

// Read the task ID regardless of its line position when both notification tags exist.
// claudeWakeRestartedTask then requires a shell completed by this process, and revival requires an existing final child row.
// Those later checks provide the restart evidence.
// Rejecting a valid native layout would leave the row final while the child runs again.
func TestClaude_WakeTaskIDReadsTheBlockWhateverItsShape(t *testing.T) {
	t.Parallel()

	for name, prompt := range map[string]string{
		"multi-line":         wakePrompt("shell-9"),
		"one line":           "<task-notification><task-id>shell-9</task-id><status>completed</status></task-notification>",
		"id beside siblings": "<task-notification>\n<tool-use-id>tu</tool-use-id><task-id>shell-9</task-id>\n</task-notification>",
		"trailing prose":     "<task-notification>\n<task-id>shell-9</task-id>\n</task-notification>\nReport when done.",
		"padded id":          "<task-notification>\n<task-id> shell-9 </task-id>\n</task-notification>",
	} {
		id, ok := claudeWakeTaskID(prompt)
		assert.True(t, ok, "%s must read as a wake", name)
		assert.Equal(t, "shell-9", id, "%s", name)
	}

	for name, prompt := range map[string]string{
		"empty":              "",
		"open tag only":      "Explain how <task-notification> blocks work.\nThe <task-id>shell-9</task-id> is the shell.",
		"close tag only":     "Some preamble\n<task-id>shell-9</task-id>\n</task-notification>",
		"unopened id":        "<task-notification>\n<status>completed</status>\n</task-notification>",
		"empty id":           "<task-notification>\n<task-id></task-id>\n</task-notification>",
		"whitespace-only id": "<task-notification>\n<task-id>   </task-id>\n</task-notification>",
	} {
		_, ok := claudeWakeTaskID(prompt)
		assert.False(t, ok, "%s must not read as a wake", name)
	}
}

// The CLI can emit the complete wake block on one line.
// Accept that layout also.
// The preceding line-anchored parser rejected it and left the row final during the next active run.
func TestClaude_AOneLineWakeBlockRevivesTheRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	finishShellTask(a, "shell-7")

	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "task_type": "local_agent",
		"prompt": ` + strconv.Quote("<task-notification><task-id>shell-7</task-id><status>completed</status></task-notification>") + `
	}`))

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(),
		"a wake block on one line restarts the subagent like any other")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, status)
}

// Resolve a restart through the existing registry child link instead of its event's SendMessage tool-use ID.
// Passing that ID to EnsureChildAgent can miss both the row link and original spawn span.
// It would then create a second transcript and replace the durable row link with that orphan.
func TestClaude_ReviveResolvesTheChildFromTheRegistryRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.NotContains(t, sink.ChildAgentIDs(), "child-of-tu-send",
		"the SendMessage id must not open a transcript of its own")
	require.Len(t, child.Messages(), before+1, "the message lands in the transcript the ROW points at")
}

// After a failed registry revival, preserve the delivered message and restore delivery intent.
// The first-start fallback cannot append that text because PersistChildPrompt preserves a transcript that already contains messages.
func TestClaude_AFailedReviveKeepsTheMessageAndRearms(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{ReviveErr: errors.New("database is locked")}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	msgs := child.Messages()
	require.Len(t, msgs, before+1, "the delivered message is recorded although the row write failed")
	assert.JSONEq(t, `{"content":"Also check the tests."}`, string(msgs[len(msgs)-1].Content))
	rearmed, promptPersisted := a.tasks.takeClaudeRestart("task-1")
	assert.True(t, rearmed, "the arm is back, so a later task_started can retry")
	assert.True(t, promptPersisted, "the retry must not repeat the delivered message")
}

// A child can message an ended sibling, which must classify as a restart at both handleClaudeTaskStarted checks.
// Its SendMessage span type belongs to the sender's child tracker.
// The root tracker returns "" for that ID, just as it does for a spawn.
// With an unlinked recipient row, a mistaken classification would pass SendMessage to EnsureChildAgent and create another transcript.
// The durable row would then point to that orphan while actual child messages continue under the original spawn span.
func TestClaude_ASiblingSendOpensNoSecondTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	// The sender: a second, still-running subagent of the same root.
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-2", "tool_use_id": "tu-spawn-2", "task_type": "local_agent",
		"description": "Sibling", "prompt": "Coordinate."
	}`))
	sink.UnlinkBackgroundTask("task-1")

	sendMessageFromChild(a, "tu-spawn-2", "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "keep going")

	assert.NotContains(t, sink.ChildAgentIDs(), "child-of-tu-send",
		"a sibling's SendMessage id must never reach EnsureChildAgent")
}

// A sibling's SendMessage still runs in that sibling's transcript when its recipient restarts.
// Keep the sender's rail until its own tool_result supplies the ending connector.
// Releasing it at the recipient's task_started would leave that connector without a preceding line.
func TestClaude_ASiblingSendKeepsItsSpanOpen(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-2", "tool_use_id": "tu-spawn-2", "task_type": "local_agent",
		"description": "Sibling", "prompt": "Coordinate."
	}`))

	sendMessageFromChild(a, "tu-spawn-2", "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "keep going")

	assert.NotContains(t, sink.ClosedSpans(), "tu-send",
		"the restart call still runs in the sibling's transcript")
}

// The root and a sibling can both address one recipient during a single root turn.
// A single sender value formerly let the second sender replace the first scope.
// Whichever turn ended first could then remove the other sender's required delivery intent.
// The restarted row remained final and lost its delivered message.
func TestClaude_ASecondSenderDoesNotCancelTheFirstsArm(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-2", "tool_use_id": "tu-spawn-2", "task_type": "local_agent",
		"description": "Sibling", "prompt": "Coordinate."
	}`))

	// The root records delivery intent first, then a live sibling addresses the same recipient.
	sendMessageTo(a, "tu-send-root", "task-1")
	sendMessageFromChild(a, "tu-spawn-2", "tu-send-child", "task-1")
	// The sibling turn ends and removes only its own delivery intents.
	a.HandleOutput([]byte(`{
		"type": "result", "parent_tool_use_id": "tu-spawn-2", "subtype": "success"
	}`))

	restartTaskStarted(a, "tu-send-root", "keep going")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(),
		"the root's arm survives the sibling's turn end")
}

// Require completed-shell evidence for a wake.
// Recording all ended tasks formerly let a subagent's own ID satisfy that requirement.
// Resumed-session hydration repeats that child's old wake prompt and would then reopen a row with no later close.
func TestClaude_AWakeIdentifyingASubagentIsNotProof(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	// task-1 is an ended subagent, so its ID must not count as completed-shell evidence in a replayed wake prompt.
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "task_type": "local_agent",
		"prompt": ` + strconv.Quote(wakePrompt("task-1")) + `
	}`))

	assert.Empty(t, sink.RevivedTasks(), "only a finished shell corroborates a wake")
	_, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status)
}

// A failed registry read alone supplies no restart evidence.
// It often occurs at a process's first registry access, which can describe a genuine first start.
// Suppressing the prompt fallback there formerly left a blank registry title.
// EnsureChildAgent then chose a pooled tab name instead of the spawn prompt's title.
func TestClaude_AnUnreadableRegistryKeepsThePromptTitleForAFirstStart(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{LookupErr: errors.New("database is locked")}
	a := newTestAgent(agentapi.NewProviderServices(sink))

	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "tool_use_id": "tu-spawn", "task_type": "local_agent",
		"prompt": "Find every caller of parseHeader."
	}`))

	_, _, _, lookupErr := sink.LookupBackgroundTask("task-1")
	require.Error(t, lookupErr, "the fake reports the registry as unreadable")
	rows := sink.BackgroundTasks()
	idx := slices.IndexFunc(rows, func(i bgtask.Item) bool { return i.RowKey == "task-1" })
	require.GreaterOrEqual(t, idx, 0, "the row is still created")
	assert.Equal(t, "Find every caller of parseHeader.", rows[idx].Title,
		"a first start still takes its title from the prompt")
}

// A wake block belongs to the model harness and must never become a row title.
// A failed registry read leaves known.exists=false because existence remains unknown.
// When the title check considered only SendMessage evidence, a wake used the prompt fallback and displayed a literal <task-notification> in the sidebar.
func TestClaude_AWakeBlockNeverBecomesTheRowTitle(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{LookupErr: errors.New("database is locked")}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	finishShellTask(a, "shell-7")

	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "task_type": "local_agent",
		"prompt": ` + strconv.Quote(wakePrompt("shell-7")) + `
	}`))

	rows := sink.BackgroundTasks()
	idx := slices.IndexFunc(rows, func(i bgtask.Item) bool { return i.RowKey == "task-1" })
	require.GreaterOrEqual(t, idx, 0, "the event still upserts a row")
	assert.Empty(t, rows[idx].Title, "a wake block must not become the row title")
}

// task_started still records task kind when it omits tool_use_id, as a wake event does.
// A later task_notification needs that kind to preserve the child's registry type.
// Skip the tool-use pair instead of inserting an empty key.
func TestClaude_StartTaskWithoutAToolUseIDStillRecordsTheKind(t *testing.T) {
	t.Parallel()

	var idx claudeTaskIndex

	pending, hasPending := idx.startTask("task-1", bgtask.KindSubagent, "", "")
	assert.False(t, hasPending, "no spawn span means no pending close to take")
	assert.Equal(t, bgtask.StatusPending, pending.status)
	assert.Equal(t, bgtask.KindSubagent, idx.kindForTask("task-1"))
	// Inspect the maps directly.
	// taskIDForToolUse("") returns before reading either map, so it cannot prove that startTask inserts no empty-key entries.
	assert.Empty(t, idx.runs.toolUseTask, "no reverse entry is written under an empty key")
	assert.Empty(t, idx.runs.taskToolUse, "and no forward set either")

	// And with a spawn span the pair IS written, both ways.
	idx.startTask("task-2", bgtask.KindShell, "tu-2", "tu-2")
	assert.Equal(t, "task-2", idx.taskIDForToolUse("tu-2"))
	assert.Equal(t, bgtask.KindShell, idx.kindForTask("task-2"))
}

// Exercise the title selector directly.
// The full handler needs six sink calls for each setup, and three of four branches require an injected failure there.
func TestClaude_TaskStartedTitleRule(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "desc",
		claudeTaskStartedTitle(&claudeTaskEnvelope{Description: "desc", Prompt: "p\nq"}, claudeKnownTask{}, claudeRestartEvidence{}),
		"a description wins outright")
	assert.Equal(t, "p",
		claudeTaskStartedTitle(&claudeTaskEnvelope{Prompt: "p\nq"}, claudeKnownTask{}, claudeRestartEvidence{}),
		"a first start falls back to the prompt's first line")
	assert.Empty(t,
		claudeTaskStartedTitle(&claudeTaskEnvelope{Prompt: "p"}, claudeKnownTask{exists: true}, claudeRestartEvidence{}),
		"a row that already exists keeps the title it has")
	assert.Empty(t,
		claudeTaskStartedTitle(&claudeTaskEnvelope{Prompt: "p"}, claudeKnownTask{}, claudeRestartEvidence{wake: true}),
		"and a wake never renames the row to its own block")
	assert.Empty(t,
		claudeTaskStartedTitle(&claudeTaskEnvelope{Prompt: "p"}, claudeKnownTask{}, claudeRestartEvidence{sendMessage: true}),
		"nor does the message the parent just sent")
	assert.Equal(t, "p",
		claudeTaskStartedTitle(&claudeTaskEnvelope{Prompt: "p"}, claudeKnownTask{unreadable: true}, claudeRestartEvidence{}),
		"an UNREADABLE registry is not evidence, so the fallback still runs")
}

// startTask indexes the restarted run's original spawn span and the call ID from its repeated registration.
// Both must resolve the run, and final notification must remove both.
// A retained ID could route another child's output into this ended transcript.
func TestClaude_StartTaskIndexesEveryToolUseIDOfARun(t *testing.T) {
	t.Parallel()

	var idx claudeTaskIndex

	idx.startTask("task-1", bgtask.KindSubagent, "tu-spawn", "tu-send")
	idx.rememberTaskChild("task-1", "child-1")
	assert.Equal(t, "task-1", idx.taskIDForToolUse("tu-spawn"))
	assert.Equal(t, "task-1", idx.taskIDForToolUse("tu-send"))

	idx.forgetTaskIndex("task-1")
	assert.Empty(t, idx.taskIDForToolUse("tu-spawn"), "the closing notification drops the spawn span")
	assert.Empty(t, idx.taskIDForToolUse("tu-send"), "and the call that restarted the task")
	assert.Equal(t, "task-1", idx.taskIDForChild("child-1"), "the durable transcript link outlives the run")
}

func TestClaude_ForgetTaskIndexDropsAnUndeliveredHandback(t *testing.T) {
	t.Parallel()

	var idx claudeTaskIndex
	idx.startTask("task-1", bgtask.KindSubagent, "spawn-1", "spawn-1")
	require.True(t, idx.rememberHandbackToolUse("spawn-1", "task-1", "handback-1", "Reviewer", "Report"))

	idx.forgetTaskIndex("task-1")

	var echo messageEnvelope
	echo.Message.RawContent = json.RawMessage(`[{"type":"text","text":"Report"}]`)
	assert.False(t, idx.isHandbackEcho("spawn-1", &echo))
	_, found := idx.takeHandbackForPeerResult("task-1", "")
	assert.False(t, found)
}

// A final result can precede task_started under either supplied tool-use ID.
// The late start must consume that close and finish its new row instead of leaving it Running.
func TestClaude_StartTaskTakesAPendingCloseUnderEitherToolUseID(t *testing.T) {
	t.Parallel()

	for _, recordedUnder := range []string{"tu-spawn", "tu-send"} {
		t.Run(recordedUnder, func(t *testing.T) {
			t.Parallel()

			var idx claudeTaskIndex
			idx.recordPendingTaskEnd(recordedUnder, bgtask.StatusFailed)

			pending, hasPending := idx.startTask("task-1", bgtask.KindSubagent, "tu-spawn", "tu-send")
			assert.True(t, hasPending, "the reordered close is taken")
			assert.Equal(t, bgtask.StatusFailed, pending.status)

			_, hasPending = idx.startTask("task-1", bgtask.KindSubagent, "tu-spawn", "tu-send")
			assert.False(t, hasPending, "the close is consumed, not left to fire twice")
		})
	}
}

// When both IDs hold a final result, the original spawn span determines the outcome because forwarded run envelopes use it.
// Still consume the other pending close so it cannot affect a later run with the same durable spawn span.
func TestClaude_StartTakesTheSpawnSpansCloseWhenBothIDsHoldOne(t *testing.T) {
	t.Parallel()

	var idx claudeTaskIndex
	idx.recordPendingTaskEnd("tu-spawn", bgtask.StatusFailed)
	idx.recordPendingTaskEnd("tu-send", bgtask.StatusStopped)

	pending, hasPending := idx.startTask("task-1", bgtask.KindSubagent, "tu-spawn", "tu-send")
	assert.True(t, hasPending)
	assert.Equal(t, bgtask.StatusFailed, pending.status, "the spawn span decides, not the last id visited")
	assert.Empty(t, idx.runs.pendingEnd, "and both entries are consumed")
}

// A task can recover an original span absent from its current event, leaving two task sets with one ID.
// The later writer owns the reverse entry.
// An earlier task's final notification must preserve that entry because the active run's forwarded envelopes use it.
func TestClaude_ForgetTaskIndexKeepsAnIDAnotherTaskNowOwns(t *testing.T) {
	t.Parallel()

	var idx claudeTaskIndex
	idx.startTask("task-A", bgtask.KindSubagent, "tu-spawn", "")
	idx.startTask("task-B", bgtask.KindSubagent, "tu-spawn", "")

	idx.forgetTaskIndex("task-A")
	assert.Equal(t, "task-B", idx.taskIDForToolUse("tu-spawn"),
		"the id still resolves to the task that owns it")
}

// A first run's forwarded output can precede task_started before a task ID exists.
// Create an early row under the spawn span and rename it when the start event arrives.
// One run then retains one row instead of an orphan beside another row.
func TestClaude_AFirstStartRenamesItsPreStartRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))

	// The reorder: the subagent talks before the CLI announces it.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Working."}]}
	}`))
	require.Equal(t, []string{"prestart:tu-spawn"}, agenttest.RowKeys(sink),
		"with no task id the row opens under the spawn span")

	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "tool_use_id": "tu-spawn",
		"task_type": "local_agent", "description": "Explore the parser"
	}`))

	assert.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
		"the late task_started folds the pre-start row into the run")
	childID, status, ok, err := sink.LookupBackgroundTask("task-1")
	require.NoError(t, err)
	require.True(t, ok, "the renamed row answers under the task id")
	assert.Equal(t, "child-of-tu-spawn", childID, "and it carries the transcript the pre-start row opened")
	assert.Equal(t, bgtask.StatusRunning, status)
}

// A restarted run can also forward output before task_started.
// Its child transcript already exists, so routeSubagentMessage resolves the actual row through that child without creating an early row.
//
// Require that no second row exists at any point.
// Renaming a duplicate afterwards would only repair the symptom, and the target key is already occupied on this path.
// See TestBgTask_RenameOntoOccupiedKeyDropsALoserTheWinnerSupersedes for a reorder that outlives the process able to resolve it.
func TestClaude_ARestartReorderOpensNoPreStartRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)

	sendMessageTo(a, "tu-send", "task-1")
	// The reorder: output before the task_started that announces the restart.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Already going."}]}
	}`))
	require.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
		"the child resolves the run, so no pre-start row opens")

	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
		"and the late task_started leaves it at one")
	child := sink.Child("child-of-tu-spawn")
	require.NotEmpty(t, child.Messages())
	assert.Contains(t, string(child.Messages()[len(child.Messages())-1].Content), "Also check the tests.",
		"the delivered message still reaches the transcript the row carries")
}

// A wake from a shell completed in an earlier process has no current-process restart proof and supplies no tool_use_id.
// The durable registry row still links the child transcript.
// Read its original spawn span independently of whether the current process can prove that wake.
func TestClaude_ARestartWithNoPerProcessEvidenceStillKeepsOneRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	spawnAndFinishSubagent(t, newTestAgent(agentapi.NewProviderServices(sink)), sink)

	// A fresh agent with the same sink models worker restart.
	// The registry and child rows survive, while the tool-use index and childTask map start empty.
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Back at it."}]}
	}`))
	a.HandleOutput([]byte(`{
		"type": "system", "subtype": "task_started",
		"task_id": "task-1", "task_type": "local_agent",
		"description": "Explore the parser"
	}`))

	assert.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
		"the durable spawn span folds the pre-start row back into the run")
}

// A unique tool-use ID recorded as SendMessage must never later identify a spawn.
// Keep that classification after the sending turn ends.
// The CLI ends the recipient's previous run before delivery, so its task_started can arrive after that sending turn.
func TestClaude_ARestartCallIsRefusedAfterTheTurnEnd(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	sink.UnlinkBackgroundTask("task-1")

	sendMessageTo(a, "tu-send", "task-1")
	a.HandleOutput([]byte(`{"type": "result", "subtype": "success", "result": "ok"}`))
	restartTaskStarted(a, "tu-send", "too late")

	assert.NotContains(t, sink.ChildAgentIDs(), "child-of-tu-send",
		"a SendMessage id is not a spawn span, whichever turn its task_started lands in")
	assert.NotContains(t, sink.ClosedSpans(), "tu-send",
		"and its rail is not freed either")
}

// A restart can fail to read the child's original spawn span and must still deliver its message and reopen its row.
// The span only improves routing resolution.
// Refusing the restart because that read fails would lose the parent's message without a later text retry.
func TestClaude_ARestartSurvivesAnUnreadableSpawnSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{SpawnSpanErr: errors.New("boom")}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	child := spawnAndFinishSubagent(t, a, sink)
	before := len(child.Messages())

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.Equal(t, []string{"task-1"}, sink.RevivedTasks(), "the row still reopens")
	require.Len(t, child.Messages(), before+1, "the delivered message still lands")

	// The run still owns one registry row.
	// Without the span index, routeSubagentMessage resolves through the existing child.
	// Otherwise this envelope would create prestart:tu-spawn beside task-1 for the same transcript, with no later close for the additional row.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Checked them."}]}
	}`))
	assert.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
		"an unreadable spawn span still costs no second row")
}

// A failed child-link write can leave no transcript from which to read the original span.
// Do not treat the restarting call ID as a replacement spawn span or create a child through that call.
func TestClaude_ARestartOfAnUnlinkedRowOpensNoChildUnderTheRestartCall(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	spawnAndFinishSubagent(t, a, sink)
	sink.UnlinkBackgroundTask("task-1")

	sendMessageTo(a, "tu-send", "task-1")
	restartTaskStarted(a, "tu-send", "Also check the tests.")

	assert.NotContains(t, sink.ChildAgentIDs(), "child-of-tu-send",
		"a re-registration's tool_use id is not a spawn span")

	// A row without its child link still retains the original task identity.
	// The first start records childTask, and completion preserves it.
	// The forwarded envelope resolves through that map instead of opening an additional early row.
	a.HandleOutput([]byte(`{
		"type": "assistant",
		"parent_tool_use_id": "tu-spawn",
		"message": {"content": [{"type": "text", "text": "Checked them."}]}
	}`))
	assert.Equal(t, []string{"task-1"}, agenttest.RowKeys(sink),
		"an unlinked row still costs no second row")
}

// A restarted child forwards output under its original spawn span while task_started identifies the restarting call.
// Retain exactly one registry row for either restart form.
// A second spawn-span row would link the same transcript, list the child twice, and open one tab from both entries.
//
// Both native restart forms omit the original span from their task_started event.
// Each therefore requires its own restart evidence.
func TestClaude_RestartedSubagentKeepsOneRegistryRow(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		restart func(a *Agent)
		// want is every row key the run legitimately leaves behind, sorted. The
		// wake case runs a shell of its own, so it owns one more.
		want []string
	}{
		{"SendMessage", func(a *Agent) {
			sendMessageTo(a, "tu-send", "task-1")
			restartTaskStarted(a, "tu-send", "Also check the tests.")
		}, []string{"task-1"}},
		{"shell wake", func(a *Agent) {
			finishShellTask(a, "shell-1")
			a.HandleOutput([]byte(`{
				"type": "system", "subtype": "task_started",
				"task_id": "task-1", "task_type": "local_agent",
				"prompt": ` + strconv.Quote(wakePrompt("shell-1")) + `
			}`))
		}, []string{"shell-1", "task-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			a := newTestAgent(agentapi.NewProviderServices(sink))
			spawnAndFinishSubagent(t, a, sink)
			tc.restart(a)
			a.HandleOutput([]byte(`{
				"type": "assistant",
				"parent_tool_use_id": "tu-spawn",
				"message": {"content": [{"type": "text", "text": "Checked them."}]}
			}`))

			assert.Equal(t, tc.want, agenttest.RowKeys(sink),
				"the restarted run keeps the row it already had")
		})
	}
}

func TestClaudeTaskStartedWaitsForItsCapturedSendMessage(t *testing.T) {
	t.Parallel()
	for _, sibling := range []bool{false, true} {
		t.Run(fmt.Sprintf("sibling=%t", sibling), func(t *testing.T) {
			sink := &agenttest.Sink{}
			services := agentapi.NewProviderServices(sink)
			a := newTestAgent(services)
			recipient := spawnAndFinishSubagent(t, a, sink)
			before := len(recipient.Messages())
			sender := services
			if sibling {
				a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"sender","tool_use_id":"sender-spawn","task_type":"local_agent","prompt":"send"}`))
				sender = services.ChildSink("child-of-sender-spawn")
			}
			queue := agentapi.OutputQueueFor(sender)
			require.NotNil(t, queue)
			blocker := agentapi.NewOutputOwner()
			queue.Append(agentapi.OutputWrite{Owner: blocker, Label: "block sender storage", Run: func() error {
				return errors.New("the sender store is unavailable")
			}})
			if sibling {
				sendMessageFromChild(a, "sender-spawn", "send-call", "task-1")
			} else {
				sendMessageTo(a, "send-call", "task-1")
			}
			restartTaskStarted(a, "send-call", "Also check the tests.")
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task-1","status":"completed","summary":"again"}`))

			replies, unregister, err := a.controlReplies.Register("independent")
			require.NoError(t, err)
			defer unregister()
			reply := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"independent","response":{}}}`)
			require.True(t, a.handlePendingControlResponse(&providerkit.ParsedLine{Type: claudeMsgTypeControlResponse, Raw: reply}))
			select {
			case got := <-replies:
				assert.JSONEq(t, string(reply), string(got))
			default:
				t.Fatal("the control reply must reach its waiter while the task start waits")
			}

			assert.Empty(t, sink.RevivedTasks())
			assert.Len(t, recipient.Messages(), before)
			queue.ClearOwner(blocker)
			require.NoError(t, agentapi.FlushPendingOutput(sender))
			require.Equal(t, []string{"task-1"}, sink.RevivedTasks())
			rows := recipient.Messages()
			require.Len(t, rows, before+1)
			assert.JSONEq(t, `{"content":"Also check the tests."}`, string(rows[before].Content))
			_, status, found, err := sink.LookupBackgroundTask("task-1")
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, bgtask.StatusSucceeded, status, "the later notification closes the restarted task")
		})
	}
}

func TestClaudeFinalHoldFollowsFramesWaitingForRestartRouting(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	services := agentapi.NewProviderServices(sink)
	a := newTestAgent(services)
	spawnAndFinishSubagent(t, a, sink)
	queue := agentapi.OutputQueueFor(services)
	require.NotNil(t, queue)
	blocker := agentapi.NewOutputOwner()
	queue.Append(agentapi.OutputWrite{Owner: blocker, Label: "block sender storage", Run: func() error {
		return errors.New("the sender store is unavailable")
	}})
	sendMessageTo(a, "send-call", "task-1")
	restartTaskStarted(a, "send-call", "continue")
	a.HandleOutput([]byte(`{"type":"assistant","uuid":"final","is_api_error_message":true,"message":{"content":[{"type":"text","text":"EOF error"}]}}`))
	a.readerFinalReservation = make(chan struct{})
	a.flushHeldAPIError()
	select {
	case <-a.readerFinalReservation:
	default:
		t.Fatal("the reader must reserve EOF while the sender store is still unavailable")
	}
	assert.Empty(t, sink.Messages())

	queue.ClearOwner(blocker)
	require.NoError(t, agentapi.FlushPendingOutput(services))
	require.Equal(t, []string{"task-1"}, sink.RevivedTasks())
	rows := sink.Messages()
	require.Len(t, rows, 2)
	assert.Equal(t, "send-call", rows[0].SpanID)
	assert.Equal(t, "final", rows[1].IdempotencyKey)
}

func TestClaudeEOFReservesBeforeLaterWorkerWriteWhileSiblingSenderWaits(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a, services, sender, blocker := holdClaudeSiblingRestart(t, sink, sink)
	a.HandleOutput([]byte(`{"type":"assistant","uuid":"final","is_api_error_message":true,"message":{"content":[{"type":"text","text":"EOF error"}]}}`))
	a.readerFinalReservation = make(chan struct{})
	a.flushHeldAPIError()
	select {
	case <-a.readerFinalReservation:
	default:
		t.Fatal("EOF must reserve its queue position while sender storage is unavailable")
	}
	rootQueue := agentapi.OutputQueueFor(services)
	var sentinelKeys []string
	sentinel := rootQueue.Append(agentapi.OutputWrite{Label: "later Worker write", Run: func() error {
		for _, row := range sink.Messages() {
			sentinelKeys = append(sentinelKeys, row.IdempotencyKey)
		}
		return nil
	}})[0]
	_ = agentapi.FlushPendingOutput(services)
	assert.False(t, sentinel.Done(), "the later Worker write must stay behind EOF")

	agentapi.OutputQueueFor(sender).ClearOwner(blocker)
	require.NoError(t, agentapi.FlushPendingOutput(sender))
	require.NoError(t, agentapi.FlushPendingOutput(services))
	require.True(t, sentinel.Done())
	assert.Equal(t, []string{"final"}, sentinelKeys)
}

type claudeContextResetOrderSink struct {
	agenttest.Sink
	keysBeforeReset []string
}

func (sink *claudeContextResetOrderSink) PersistNotification(source leapmuxv1.MessageSource, content agentapi.MessageContent) (bool, error) {
	if providerkit.StringField(content.Original, "type") == "context_cleared" {
		for _, row := range sink.Messages() {
			sink.keysBeforeReset = append(sink.keysBeforeReset, row.IdempotencyKey)
		}
	}
	return sink.Sink.PersistNotification(source, content)
}

func TestClaudeConversationResetFollowsFrameWaitingForSiblingRestart(t *testing.T) {
	t.Parallel()

	sink := &claudeContextResetOrderSink{}
	a, services, sender, blocker := holdClaudeSiblingRestart(t, sink, &sink.Sink)
	a.HandleOutput([]byte(`{"type":"assistant","uuid":"before-reset","message":{"content":[{"type":"text","text":"before reset"}]}}`))
	a.HandleOutput([]byte(`{"type":"conversation_reset","new_conversation_id":"ignored"}`))
	assert.Empty(t, sink.PersistedNotifications(), "the reset must wait for the prior frame's route")

	agentapi.OutputQueueFor(sender).ClearOwner(blocker)
	require.NoError(t, agentapi.FlushPendingOutput(sender))
	require.NoError(t, agentapi.FlushPendingOutput(services))
	assert.Equal(t, []string{"before-reset"}, sink.keysBeforeReset)
	notifications := sink.PersistedNotifications()
	require.Len(t, notifications, 1)
	assert.JSONEq(t, `{"type":"context_cleared"}`, string(notifications[0].Content))
}

func holdClaudeSiblingRestart(t *testing.T, sink agentapi.ServiceFacets, recorder *agenttest.Sink) (*Agent, agentapi.ProviderServices, agentapi.ProviderServices, *agentapi.OutputOwner) {
	t.Helper()

	services := agentapi.NewProviderServices(sink)
	a := newTestAgent(services)
	spawnAndFinishSubagent(t, a, recorder)
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"sender","tool_use_id":"sender-spawn","task_type":"local_agent","prompt":"send"}`))
	sender := services.ChildSink("child-of-sender-spawn")
	queue := agentapi.OutputQueueFor(sender)
	require.NotNil(t, queue)
	blocker := agentapi.NewOutputOwner()
	queue.Append(agentapi.OutputWrite{Owner: blocker, Label: "block sibling storage", Run: func() error {
		return errors.New("sibling storage is unavailable")
	}})
	sendMessageFromChild(a, "sender-spawn", "send-call", "task-1")
	restartTaskStarted(a, "send-call", "continue")
	return a, services, sender, blocker
}

func TestClaudeTaskNotificationClosesChildOpenToolsAndWorkflowSpanReleaseNotDoubleClosed(t *testing.T) {
	t.Parallel()

	t.Run("task_notification closes remaining child open tools with status-mapped completion", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name            string
			status          string
			markInterrupted bool
			wantTaskStatus  bgtask.Status
			completion      agentapi.MessageCompletion
		}{
			{name: "stopped", status: "stopped", wantTaskStatus: bgtask.StatusStopped, completion: agentapi.MessageCompletionInterrupted},
			{name: "interrupted", status: "stopped", markInterrupted: true, wantTaskStatus: bgtask.StatusInterrupted, completion: agentapi.MessageCompletionInterrupted},
			{name: "failed", status: "failed", wantTaskStatus: bgtask.StatusFailed, completion: agentapi.MessageCompletionError},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sink := &agenttest.Sink{}
				a := newTestAgent(agentapi.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","description":"Worker","prompt":"run"}`))
				a.HandleOutput([]byte(`{"type":"assistant","parent_tool_use_id":"spawn-1","uuid":"child-u1","message":{"content":[{"type":"tool_use","id":"child-tool-1","name":"Bash","input":{"command":"sleep 10"}}]}}`))
				child := sink.Child("child-of-spawn-1")
				require.NotNil(t, child)
				require.NotContains(t, child.ClosedSpans(), "child-tool-1")
				if tc.markInterrupted {
					a.tasks.markInterrupted("task-1")
				}

				a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task-1","status":"` + tc.status + `","summary":"ended"}`))

				_, taskStatus, found, err := sink.LookupBackgroundTask("task-1")
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, tc.wantTaskStatus, taskStatus)
				assert.Contains(t, child.ClosedSpans(), "child-tool-1")
				assert.Contains(t, child.TurnLifecycle(), "reset_spans")
				assert.Contains(t, child.ProgressUpdates(), agentapi.ResetProgress())
				var closing []agenttest.Message
				for _, msg := range child.Messages() {
					if msg.SpanID == "child-tool-1" && msg.Closing {
						closing = append(closing, msg)
					}
				}
				require.Len(t, closing, 1)
				assert.Equal(t, tc.completion, closing[0].Completion)
			})
		}
	})

	t.Run("workflow span released by task_started is not double-closed on interrupt", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a, _ := newClaudeAgentWithStdin(agentapi.NewProviderServices(sink))
		require.NoError(t, agenttest.SendInput(a, "run workflow", nil))
		a.HandleOutput([]byte(`{"type":"assistant","uuid":"u1","message":{"content":[{"type":"tool_use","id":"wf-call-1","name":"WorkflowTool","input":{}}]}}`))
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"wf-task-1","tool_use_id":"wf-call-1","task_type":"local_workflow","workflow_name":"review"}`))
		require.Contains(t, sink.ClosedSpans(), "wf-call-1")

		a.noteInterruptRequested()
		a.HandleOutput([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`))

		// No synthetic closing row is emitted for the already-released workflow span.
		var wfClosing int
		for _, msg := range sink.Messages() {
			if msg.SpanID == "wf-call-1" && msg.Closing {
				wfClosing++
			}
		}
		assert.Zero(t, wfClosing)
	})
}

func TestClaudeChildResultAndNotificationCleanupOpenTools(t *testing.T) {
	t.Parallel()

	t.Run("interrupted child result closes open child tools, resets spans and progress, and forgets child ledger", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		services := agentapi.NewProviderServices(sink)
		a := newTestAgent(services)
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-res-int","tool_use_id":"spawn-res-int","task_type":"local_agent","description":"Worker","prompt":"run"}`))
		a.HandleOutput([]byte(`{"type":"assistant","parent_tool_use_id":"spawn-res-int","uuid":"cu1","message":{"content":[{"type":"tool_use","id":"child-tool-int","name":"Bash","input":{"command":"sleep 10"}}]}}`))
		childID := "child-of-spawn-res-int"
		child := sink.Child(childID)
		require.NotNil(t, child)
		services.ChildSink(childID).ReportProgress(agentapi.OutputDeltaProgress("child-tool-int", 25))
		a.tasks.markInterrupted("task-res-int")

		a.HandleOutput([]byte(`{"type":"result","parent_tool_use_id":"spawn-res-int","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`))

		assert.Contains(t, child.ClosedSpans(), "child-tool-int")
		assert.Contains(t, child.TurnLifecycle(), "reset_spans")
		assert.Equal(t, agentapi.ProgressSnapshot{}, child.ProgressSnapshot())
		assert.Contains(t, child.ProgressUpdates(), agentapi.ResetProgress())
		var closing []agenttest.Message
		for _, msg := range child.Messages() {
			if msg.SpanID == "child-tool-int" && msg.Closing {
				closing = append(closing, msg)
			}
		}
		require.Len(t, closing, 1)
		assert.Equal(t, agentapi.MessageCompletionInterrupted, closing[0].Completion)

		a.openTools.mu.Lock()
		_, stillTracked := a.openTools.children[childID]
		a.openTools.mu.Unlock()
		assert.False(t, stillTracked, "completed child ledger must be forgotten after interrupted result")
	})

	t.Run("errored child result closes open child tools with error completion and forgets child ledger", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		services := agentapi.NewProviderServices(sink)
		a := newTestAgent(services)
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-res-err","tool_use_id":"spawn-res-err","task_type":"local_agent","description":"Worker","prompt":"run"}`))
		a.HandleOutput([]byte(`{"type":"assistant","parent_tool_use_id":"spawn-res-err","uuid":"cu1","message":{"content":[{"type":"tool_use","id":"child-tool-err","name":"Bash","input":{"command":"sleep 10"}}]}}`))
		childID := "child-of-spawn-res-err"
		child := sink.Child(childID)
		require.NotNil(t, child)
		services.ChildSink(childID).ReportProgress(agentapi.OutputDeltaProgress("child-tool-err", 30))

		a.HandleOutput([]byte(`{"type":"result","parent_tool_use_id":"spawn-res-err","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error"}`))

		assert.Contains(t, child.ClosedSpans(), "child-tool-err")
		assert.Contains(t, child.TurnLifecycle(), "reset_spans")
		assert.Equal(t, agentapi.ProgressSnapshot{}, child.ProgressSnapshot())
		var closing []agenttest.Message
		for _, msg := range child.Messages() {
			if msg.SpanID == "child-tool-err" && msg.Closing {
				closing = append(closing, msg)
			}
		}
		require.Len(t, closing, 1)
		assert.Equal(t, agentapi.MessageCompletionError, closing[0].Completion)

		a.openTools.mu.Lock()
		_, stillTracked := a.openTools.children[childID]
		a.openTools.mu.Unlock()
		assert.False(t, stillTracked, "completed child ledger must be forgotten after errored result")
	})

	t.Run("task_notification stopped forgets child ledger and orders behind queued child writes", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		services := agentapi.NewProviderServices(sink)
		a := newTestAgent(services)
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-seq","tool_use_id":"spawn-seq","task_type":"local_agent","description":"Worker","prompt":"run"}`))
		childID := "child-of-spawn-seq"
		child := sink.Child(childID)
		require.NotNil(t, child)
		childServices := services.ChildSink(childID)
		queue := agentapi.OutputQueueFor(childServices)
		require.NotNil(t, queue)

		blocker := agentapi.NewOutputOwner()
		queue.Append(agentapi.OutputWrite{Owner: blocker, Label: "block child write", Run: func() error {
			return agentapi.ErrOutputInFlight
		}})

		// Queue an assistant tool_use followed by task_notification: stopped while the child queue is blocked.
		a.HandleOutput([]byte(`{"type":"assistant","parent_tool_use_id":"spawn-seq","uuid":"cu1","message":{"content":[{"type":"tool_use","id":"child-tool-seq","name":"Bash","input":{"command":"sleep 10"}}]}}`))
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task-seq","status":"stopped","summary":"stopped"}`))

		assert.Empty(t, child.ClosedSpans(), "blocked child notification must wait for queued child writes")

		queue.ClearOwner(blocker)
		require.NoError(t, agentapi.FlushPendingOutput(childServices))

		assert.Contains(t, child.ClosedSpans(), "child-tool-seq")
		assert.Contains(t, child.TurnLifecycle(), "reset_spans")
		var openIdx, closeIdx = -1, -1
		for i, msg := range child.Messages() {
			if msg.SpanID == "child-tool-seq" && !msg.Closing {
				openIdx = i
			}
			if msg.SpanID == "child-tool-seq" && msg.Closing {
				closeIdx = i
			}
		}
		require.NotEqual(t, -1, openIdx, "opening row must persist")
		require.NotEqual(t, -1, closeIdx, "closing row must persist")
		assert.Less(t, openIdx, closeIdx, "closing row must land after queued opening row")

		a.openTools.mu.Lock()
		_, stillTracked := a.openTools.children[childID]
		a.openTools.mu.Unlock()
		assert.False(t, stillTracked, "child ledger must be forgotten after stopped task_notification")
	})

	t.Run("superseded child run notification does not wipe replacement child run progress", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		services := agentapi.NewProviderServices(sink)
		a := newTestAgent(services)
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-rev","tool_use_id":"spawn-rev","task_type":"local_agent","description":"Worker","prompt":"run"}`))
		childID := "child-of-spawn-rev"
		child := sink.Child(childID)
		require.NotNil(t, child)
		childServices := services.ChildSink(childID)
		queue := agentapi.OutputQueueFor(childServices)
		require.NotNil(t, queue)

		// Open a tool in run 1, then block the child queue and deliver run 1's stopped notification.
		a.HandleOutput([]byte(`{"type":"assistant","parent_tool_use_id":"spawn-rev","uuid":"cu1","message":{"content":[{"type":"tool_use","id":"tool-run-1","name":"Bash","input":{"command":"sleep 10"}}]}}`))
		blocker := agentapi.NewOutputOwner()
		queue.Append(agentapi.OutputWrite{Owner: blocker, Label: "block run-1 stop", Run: func() error {
			return agentapi.ErrOutputInFlight
		}})
		a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task-rev","status":"stopped","summary":"stopped"}`))

		// Replace the child transcript lease as happens on child restart, then report run 2's live progress.
		a.replaceChildTranscript(childID)
		childServices.OpenSpan("tool-run-2", "spawn-rev")
		childServices.ReportProgress(agentapi.OutputDeltaProgress("tool-run-2", 88))
		resetsBefore := child.ResetSpanCount()

		// Flushing run 1's delayed notification must not wipe run 2's live spans or progress.
		queue.ClearOwner(blocker)
		require.NoError(t, agentapi.FlushPendingOutput(childServices))

		assert.Equal(t, resetsBefore, child.ResetSpanCount(),
			"superseded child run notification must not reset replacement run spans")
		assert.Equal(t, int64(88), child.ProgressSnapshot().OutputBytes,
			"superseded child run notification must not wipe replacement run progress")
	})
}

func TestClaude_TaskUpdatedLifecycleAndTrailingNotification(t *testing.T) {
	t.Parallel()

	t.Run("completed and trailing notification", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-1", "tool_use_id": "tu-1", "task_type": "local_agent", "description": "Explore"
		}`))

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-1", "patch": {"status": "completed"}
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero())
		assert.False(t, a.tasks.knowsTask("task-1"))
		require.ErrorIs(t, a.InterruptChild("task-1", agentapi.StopContext{}), agentapi.ErrChildRouteNotReady)

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-1", "tool_use_id": "tu-1", "status": "completed",
			"summary": "All done", "output_file": "/tmp/task-1.log"
		}`))

		tasks = sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
		assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind)
		assert.Equal(t, "All done", tasks[0].ActiveForm)
		assert.Equal(t, "/tmp/task-1.log", tasks[0].Description)
		assert.Empty(t, a.tasks.runs.pendingTaskEnd)
	})

	t.Run("failed closes row and workflow", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "wf-1", "tool_use_id": "tu-wf", "task_type": "local_workflow",
			"workflow_name": "deploy", "description": "Deploy"
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_progress",
			"task_id": "wf-1",
			"workflow_progress": [{"type": "workflow_agent", "index": 0, "label": "Builder", "state": "progress"}]
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "wf-1", "patch": {"status": "failed", "error": "build failed"}
		}`))

		_, wfStatus, ok, err := sink.LookupBackgroundTask("wf-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusFailed, wfStatus)

		_, agentStatus, ok, err := sink.LookupBackgroundTask("wf-1/wf/0")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusFailed, agentStatus)
	})

	t.Run("killed without interrupt closes stopped", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-kill", "tool_use_id": "tu-kill", "task_type": "local_agent", "description": "Run"
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-kill", "patch": {"status": "killed"}
		}`))

		_, status, ok, err := sink.LookupBackgroundTask("task-kill")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusStopped, status)
	})

	t.Run("killed after InterruptChild preserves StatusInterrupted across trailing stopped notification", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-int", "tool_use_id": "tu-int", "task_type": "local_agent", "description": "Run"
		}`))
		a.tasks.markInterrupted("task-int")

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-int", "patch": {"status": "killed"}
		}`))

		_, status, ok, err := sink.LookupBackgroundTask("task-int")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusInterrupted, status)
		assert.False(t, a.tasks.knowsTask("task-int"))
		require.ErrorIs(t, a.InterruptChild("task-int", agentapi.StopContext{}), agentapi.ErrChildRouteNotReady)

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-int", "tool_use_id": "tu-int", "status": "stopped",
			"summary": "Subagent interrupted", "output_file": "/tmp/task-int.log"
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusInterrupted, tasks[0].Status, "trailing stopped notification must preserve StatusInterrupted")
		assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind)
		assert.Equal(t, "Subagent interrupted", tasks[0].ActiveForm)
		assert.Equal(t, "/tmp/task-int.log", tasks[0].Description)
		assert.Empty(t, a.tasks.runs.pendingTaskEnd)
	})

	t.Run("unknown non-final patch is ignored", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "unknown-task", "patch": {"status": "paused"}
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "unknown-task", "patch": {"status": "running"}
		}`))

		assert.Empty(t, sink.BackgroundTasks())
	})

	t.Run("shell closed by task_updated enables subsequent shell wake", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		spawnAndFinishSubagent(t, a, sink)
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "shell-upd", "tool_use_id": "tu-bash", "task_type": "local_bash", "description": "sleep 1"
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "shell-upd", "patch": {"status": "completed"}
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-1", "task_type": "local_agent",
			"prompt": ` + strconv.Quote(wakePrompt("shell-upd")) + `
		}`))

		assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
	})
}

func TestClaude_OutOfOrderTaskNotificationAndPreRestartKnownTask(t *testing.T) {
	t.Parallel()

	t.Run("task_notification before task_started buffers without KindUnspecified and closes on start", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-early", "tool_use_id": "tu-early", "status": "completed",
			"summary": "Finished early", "output_file": "/tmp/early.log"
		}`))
		assert.Empty(t, sink.BackgroundTasks(), "buffering must not create a KindUnspecified row")

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-early", "tool_use_id": "tu-early", "task_type": "local_bash",
			"description": "fast cmd"
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.KindShell, tasks[0].Kind)
		assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero())
		assert.Equal(t, "Finished early", tasks[0].ActiveForm)
		assert.Equal(t, "/tmp/early.log", tasks[0].Description)
		assert.False(t, a.tasks.knowsTask("task-early"))
	})

	t.Run("final task_updated before task_started buffers and closes on start", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-early-upd", "patch": {"status": "failed", "error": "boom"}
		}`))
		assert.Empty(t, sink.BackgroundTasks())

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-early-upd", "tool_use_id": "tu-early-upd", "task_type": "local_agent",
			"description": "worker"
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind)
		assert.Equal(t, bgtask.StatusFailed, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero())
		assert.Equal(t, "boom", tasks[0].ActiveForm)
	})

	t.Run("pre-restart task in registry closes immediately without buffering", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey:        "task-prerestart",
			Kind:          bgtask.KindSubagent,
			ParentAgentID: "agent-root",
			Title:         "Resumed worker",
			Status:        bgtask.StatusRunning,
		}))
		a := newTestAgent(agentapi.NewProviderServices(sink))

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-prerestart", "status": "completed", "summary": "done after restart"
		}`))

		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero())
		assert.Equal(t, "done after restart", tasks[0].ActiveForm)
	})
}

func TestClaude_ShellWakePromptIsNoticeAndNamedSendMessage(t *testing.T) {
	t.Parallel()

	t.Run("promptIsNotice shell wake with stripped prompt revives without persisting message", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		child := spawnAndFinishSubagent(t, a, sink)
		before := len(child.Messages())
		finishShellTask(a, "shell-1")

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-1", "task_type": "local_agent",
			"prompt": "", "promptIsNotice": true
		}`))

		assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
		assert.Len(t, child.Messages(), before)
		_, status, ok, err := sink.LookupBackgroundTask("task-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, status)
	})

	t.Run("promptIsNotice never persists non-empty prompt as user message", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		child := spawnAndFinishSubagent(t, a, sink)
		before := len(child.Messages())

		sendMessageTo(a, "tu-send", "task-1")
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_started",
			"task_id": "task-1", "tool_use_id": "tu-send", "task_type": "local_agent",
			"prompt": "internal harness notice", "promptIsNotice": true
		}`))

		assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
		assert.Len(t, child.Messages(), before, "promptIsNotice must suppress user message persistence")
	})

	t.Run("SendMessage by subagent spawn name revives finished subagent", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		a.HandleOutput([]byte(`{
			"type": "assistant",
			"message": {"content": [{
				"type": "tool_use",
				"id": "tu-spawn",
				"name": "Agent",
				"input": {"name": "reviewer", "prompt": "Find every caller."}
			}]}
		}`))
		child := spawnAndFinishSubagent(t, a, sink)
		before := len(child.Messages())

		sendMessageTo(a, "tu-send", "reviewer")
		restartTaskStarted(a, "tu-send", "Please also check edge cases.")

		assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
		_, status, ok, err := sink.LookupBackgroundTask("task-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, status)
		msgs := child.Messages()
		require.Len(t, msgs, before+1)
		assert.JSONEq(t, `{"content":"Please also check edge cases."}`, string(msgs[len(msgs)-1].Content))
	})
}

func TestClaude_OutOfOrderRestartedJobEndBuffersAndClosesOnStart(t *testing.T) {
	t.Parallel()

	t.Run("task_notification for restarted job before task_started closes on start", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		spawnAndFinishSubagent(t, a, sink)

		sendMessageTo(a, "tu-send-2", "task-1")
		// Job 2's notification arrives BEFORE Job 2's task_started.
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-1", "tool_use_id": "tu-send-2", "status": "failed",
			"summary": "Job 2 failed early", "output_file": "/tmp/job2.log"
		}`))
		restartTaskStarted(a, "tu-send-2", "Run job 2.")

		assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusFailed, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero())
		assert.Equal(t, "Job 2 failed early", tasks[0].ActiveForm)
		assert.Equal(t, "/tmp/job2.log", tasks[0].Description)
		assert.False(t, a.tasks.knowsTask("task-1"))
	})

	t.Run("final task_updated for restarted job before task_started closes on start", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		spawnAndFinishSubagent(t, a, sink)

		sendMessageTo(a, "tu-send-3", "task-1")
		// Job 2's final task_updated arrives BEFORE Job 2's task_started.
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-1", "patch": {"status": "failed", "error": "Job 2 crashed"}
		}`))
		restartTaskStarted(a, "tu-send-3", "Run job 2.")

		assert.Equal(t, []string{"task-1"}, sink.RevivedTasks())
		tasks := sink.BackgroundTasks()
		require.Len(t, tasks, 1)
		assert.Equal(t, bgtask.StatusFailed, tasks[0].Status)
		assert.False(t, tasks[0].EndedAt.IsZero())
		assert.Equal(t, "Job 2 crashed", tasks[0].ActiveForm)
		assert.False(t, a.tasks.knowsTask("task-1"))
	})

	t.Run("duplicate job 1 task_updated without armed restart is still suppressed", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		spawnAndFinishSubagent(t, a, sink)

		// Duplicate Job 1 final task_updated with no armed restart must not buffer a pending end.
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-1", "patch": {"status": "failed", "error": "stale duplicate"}
		}`))
		assert.Empty(t, a.tasks.runs.pendingTaskEnd)

		// A later legitimate SendMessage restart must stay running until its own end arrives.
		sendMessageTo(a, "tu-send-4", "task-1")
		restartTaskStarted(a, "tu-send-4", "Run job 2 cleanly.")
		_, status, ok, err := sink.LookupBackgroundTask("task-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, status)
	})
}

type recordingUpsertKindSink struct {
	*agenttest.Sink
	upsertedKinds []bgtask.Kind
}

func (s *recordingUpsertKindSink) UpsertBackgroundTask(task bgtask.Upsert) error {
	s.upsertedKinds = append(s.upsertedKinds, task.Kind)
	return s.Sink.UpsertBackgroundTask(task)
}

func TestClaude_PreRestartTaskUpdatedPreservesKindForTrailingOutputFile(t *testing.T) {
	t.Parallel()

	t.Run("pre-restart subagent derives KindSubagent from known child link", func(t *testing.T) {
		t.Parallel()
		base := &agenttest.Sink{}
		childID, err := base.EnsureChildAgent(agentapi.ChildAgentSpec{
			RegistryRole:     bgtask.RoleChildTask,
			SpawnSpanID:      "spawn-pre",
			ProviderChildKey: "task-pre-sub",
			Title:            "Pre-restart worker",
		})
		require.NoError(t, err)
		require.NoError(t, base.UpsertBackgroundTask(bgtask.Upsert{
			RowKey:        "task-pre-sub",
			Kind:          bgtask.KindSubagent,
			ChildAgentID:  childID,
			ParentAgentID: "agent-root",
			Title:         "Pre-restart worker",
			Status:        bgtask.StatusRunning,
		}))
		rec := &recordingUpsertKindSink{Sink: base}
		a := newTestAgent(agentapi.NewProviderServices(rec))

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-pre-sub", "patch": {"status": "completed"}
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-pre-sub", "status": "completed",
			"summary": "Done after restart", "output_file": "/tmp/pre-sub.log"
		}`))

		require.Equal(t, []bgtask.Kind{bgtask.KindSubagent}, rec.upsertedKinds)
		row, ok := base.BackgroundTask("task-pre-sub")
		require.True(t, ok)
		assert.Equal(t, bgtask.KindSubagent, row.Kind)
		assert.Equal(t, "/tmp/pre-sub.log", row.Description)
		assert.Equal(t, "Done after restart", row.ActiveForm)
	})

	t.Run("pre-restart shell without child link never upserts KindUnspecified", func(t *testing.T) {
		t.Parallel()
		base := &agenttest.Sink{}
		require.NoError(t, base.UpsertBackgroundTask(bgtask.Upsert{
			RowKey:        "task-pre-shell",
			Kind:          bgtask.KindShell,
			ParentAgentID: "agent-root",
			Title:         "sleep 5",
			Status:        bgtask.StatusRunning,
		}))
		rec := &recordingUpsertKindSink{Sink: base}
		a := newTestAgent(agentapi.NewProviderServices(rec))

		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_updated",
			"task_id": "task-pre-shell", "patch": {"status": "completed"}
		}`))
		a.HandleOutput([]byte(`{
			"type": "system", "subtype": "task_notification",
			"task_id": "task-pre-shell", "status": "completed",
			"summary": "Shell done", "output_file": "/tmp/pre-shell.log"
		}`))

		assert.NotContains(t, rec.upsertedKinds, bgtask.KindUnspecified, "must never upsert KindUnspecified")
		row, ok := base.BackgroundTask("task-pre-shell")
		require.True(t, ok)
		assert.Equal(t, bgtask.KindShell, row.Kind)
		assert.Equal(t, "/tmp/pre-shell.log", row.Description)
		assert.Equal(t, "Shell done", row.ActiveForm)
	})
}

func TestAbortedChildResultClosesItsTaskAsInterrupted(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-aborted","tool_use_id":"spawn-aborted","task_type":"local_agent","prompt":"Inspect."}`))
	a.HandleOutput([]byte(`{"type":"result","parent_tool_use_id":"spawn-aborted","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`))

	row, ok := sink.BackgroundTask("task-aborted")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusInterrupted, row.Status)
}

func TestClaudeTaskReportPrecedesTheParentReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, fields string
		want         int
	}{
		{"delivered", `"handback":"send","handback_report":{"toolUseId":"hand-1","text":"Findings"}`, 1},
		{"flagged", `"handback":"flagged","handback_report":{"toolUseId":"hand-1","text":"Findings"}`, 1},
		{"withheld", `"handback":"withheld","handback_report":{"toolUseId":"hand-1","text":"Findings"}`, 0},
		{"ordinary status", `"summary":"Findings"`, 0},
		{"report summary", `"summary":"Findings","summary_is_report":true`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newTestAgent(agentapi.NewProviderServices(sink))
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"t","tool_use_id":"spawn","task_type":"local_agent","description":"Review","prompt":"Check."}`))
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_updated","task_id":"t","patch":{"status":"completed"}}`))
			event := []byte(`{"type":"system","subtype":"task_notification","task_id":"t","run_id":"run","tool_use_id":"spawn","uuid":"event","status":"completed","description":"Review",` + tc.fields + `}`)
			a.HandleOutput(event)
			require.Len(t, sink.LeapMuxNotifications(), tc.want)
			a.HandleOutput(event)
			if tc.want == 1 {
				if tc.name != "report summary" {
					a.HandleOutput([]byte(fmt.Sprintf(`{"type":"result","uuid":"later","origin":{"kind":"peer","handback":true,"senderTaskId":"t","handbackToolUseId":"hand-1","flagged":%t,"body":"The report follows:\n  Findings"}}`, tc.name == "flagged")))
				}
				require.Len(t, sink.LeapMuxNotifications(), 1)
				assert.Equal(t, "Findings", sink.LeapMuxNotifications()[0]["text"])
				if tc.name == "flagged" {
					assert.Equal(t, "flagged", sink.LeapMuxNotifications()[0]["status"])
				}
			}
		})
	}
}

func TestClaudeChildStreamReachesOnlyItsOwnTranscript(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"tu-spawn","task_type":"local_agent","description":"Scan"}`))
	a.HandleOutput([]byte(`{"type":"stream_event","parent_tool_use_id":"tu-spawn","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Reading"}}}`))
	assert.Contains(t, sink.Child("child-of-tu-spawn").ProgressUpdates(), agentapi.VisibleModelProgress("claude:text", "Reading", agentapi.AssembledMessageKindText))
	assert.Empty(t, sink.ProgressUpdates())
}

func TestClaudeTaskMetadataDoesNotLoseOrMisrouteCompletion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, extra string
		finished    bool
	}{
		{"malformed", `"summary_is_report":"true"`, true}, {"foreign", `"session_id":"other"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newTestAgent(agentapi.NewProviderServices(sink))
			a.sessionID = "current"
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task","tool_use_id":"spawn","task_type":"local_agent","description":"Scan"}`))
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_notification","task_id":"task","status":"completed",` + tc.extra + `}`))
			_, status, ok, err := sink.LookupBackgroundTask("task")
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, tc.finished, status.IsFinished())
		})
	}
}

func TestClaudeLatePeerKeepsNewerReport(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newTestAgent(agentapi.NewProviderServices(sink))
	a.tasks.startTask("task", bgtask.KindSubagent, "spawn", "spawn")
	require.True(t, a.tasks.rememberHandbackToolUse("spawn", "task", "new", "Later", "Second report"))
	var env messageEnvelope
	env.Origin.Kind = "peer"
	env.Origin.Handback = true
	env.Origin.SenderTaskID = "task"
	env.Origin.HandbackToolUseID = "old"
	env.Origin.HandbackReportText = "First report"
	require.True(t, a.persistClaudePeerHandbackResult(&env))
	_, found := a.tasks.takeHandbackForPeerResult("task", "new")
	require.True(t, found)
}

func TestClaudeChildPreviewFollowsOutputOrder(t *testing.T) {
	t.Parallel()
	for _, delayed := range []bool{false, true} {
		sink := &agenttest.Sink{}
		a := newTestAgent(agentapi.NewProviderServices(sink))
		row := []byte(`{"type":"assistant","parent_tool_use_id":"spawn","message":{"content":[{"type":"text","text":"First"}]}}`)
		decision := &claudeOutputDecision{}
		if delayed {
			a.outputOrder.senders = map[string]*claudeOutputDecision{"spawn": decision}
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task","tool_use_id":"spawn","task_type":"local_agent","description":"Scan"}`))
		} else {
			a.HandleOutput(row)
		}
		a.HandleOutput([]byte(`{"type":"stream_event","parent_tool_use_id":"spawn","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Reading"}}}`))
		decision.resolve(true)
		child := sink.Child("child-of-spawn")
		assert.Contains(t, child.ProgressUpdates(), agentapi.VisibleModelProgress("claude:text", "Reading", agentapi.AssembledMessageKindText))
		before := len(child.ProgressUpdates())
		a.HandleOutput(row)
		assert.Contains(t, child.ProgressUpdates()[before:], agentapi.ResetModelProgress())
	}
}
