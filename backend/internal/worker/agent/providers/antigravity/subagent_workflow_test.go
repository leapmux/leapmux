package antigravity

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workflowStep is a run_workflow step in the given status. Its render info
// holds a phase heading and one agent card for each card, as the language
// server writes them. A step with no cards has no render info, as the
// pending first frame of a workflow has none.
func workflowStep(status, callID, description string, cards ...workflowAgentCard) json.RawMessage {
	generic := map[string]any{"args": map[string]any{"Description": description, "Script": "await agent('probe', schema={'type': 'string'})"}}
	if len(cards) > 0 {
		blocks := []any{map[string]any{"markdown": "### Review"}}
		for _, card := range cards {
			blocks = append(blocks, map[string]any{"agent": map[string]any{"conversationId": card.ConversationID, "title": card.Title, "subtitle": "Running · self"}})
		}
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Running", "contentBlocks": blocks}}
	}
	raw, _ := json.Marshal(map[string]any{
		"type": contracts.AntigravityStepTypeGeneric, "status": status,
		"metadata": map[string]any{"toolCall": map[string]any{"id": callID, "name": contracts.AntigravityToolRunWorkflow}},
		"generic":  generic,
	})
	return raw
}

func workflowTaskPatch(t *testing.T, taskID string, stepIndex int, description string) *backgroundTasksPatch {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"indices": []int{0}, "totalLength": 1,
		"backgroundTasks": []any{map[string]any{"taskSnapshot": map[string]any{
			"taskId": taskID, "toolName": contracts.AntigravityToolRunWorkflow, "description": description,
			"stepIndex": stepIndex, "logUri": "file:///tmp/" + taskID + ".log",
		}}},
	})
	require.NoError(t, err)
	var patch backgroundTasksPatch
	require.NoError(t, json.Unmarshal(raw, &patch))
	return &patch
}

// The language server states each workflow agent only in an agent card of
// the run_workflow step, never in subtrajectoryUpdates. Each card must open
// a child agent, or nothing streams the agent's cascade.
func TestAntigravityWorkflowAgentsOpenAsGroupedChildren(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	first := workflowAgentCard{ConversationID: "workflow-agent-a", Title: "Verify G01"}
	second := workflowAgentCard{ConversationID: "workflow-agent-b", Title: "Verify G02"}
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify the findings", first, second),
	}))
	require.NoError(t, a.applyBackgroundTasks(a.root, workflowTaskPatch(t, "cascade/task-0", 0, "Verify the findings"), true))

	workflow, ok := sink.BackgroundTask("cascade/task-0")
	require.True(t, ok, "the workflow has its own row")
	assert.Equal(t, bgtask.KindWorkflow, workflow.Kind)
	assert.Equal(t, "Verify the findings", workflow.Title)
	assert.False(t, workflow.TitleIsCommand, "a workflow title is prose, not a command")
	assert.Equal(t, "Verify the findings", workflow.GroupLabel)
	require.NotEmpty(t, workflow.GroupKey)

	childAgentIDs := map[string]bool{}
	for _, card := range []workflowAgentCard{first, second} {
		row, ok := sink.BackgroundTask(card.ConversationID)
		require.True(t, ok, "workflow agent %s has a row", card.ConversationID)
		assert.Equal(t, bgtask.KindSubagent, row.Kind)
		assert.Equal(t, bgtask.StatusRunning, row.Status)
		assert.Equal(t, card.Title, row.Title)
		assert.Equal(t, workflow.GroupKey, row.GroupKey, "the agent row joins the group of its workflow")
		assert.Equal(t, workflow.GroupLabel, row.GroupLabel)
		require.NotEmpty(t, row.ChildAgentID)
		childAgentIDs[row.ChildAgentID] = true
		span, err := sink.ChildSpawnSpan(row.ChildAgentID)
		require.NoError(t, err)
		assert.Equal(t, "workflow-call", span, "the agent links the run_workflow call that started it")
		state := a.cascades[card.ConversationID]
		require.NotNil(t, state, "the agent's cascade is installed")
		assert.Same(t, a.root, state.parent)
		assert.Equal(t, row.ChildAgentID, state.childAgentID)
	}
	assert.Len(t, childAgentIDs, 2, "each workflow agent has an agent of its own")

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusDone, "workflow-call", "Verify the findings", first, second),
	}))
	workflow, ok = sink.BackgroundTask("cascade/task-0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, workflow.Status, "the finished step closes the workflow row")
	assert.Len(t, sink.BackgroundTasks(), 3, "the final frame repeats the cards and opens no new agent")
}

// A workflow starts its agents over time, and each frame of the step repeats
// the cards of the agents that it started before. A later card opens one new
// child, and a repeated card opens none.
func TestAntigravityWorkflowFramesAddOnlyNewAgents(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	first := workflowAgentCard{ConversationID: "workflow-agent-a", Title: "Discover"}
	second := workflowAgentCard{ConversationID: "workflow-agent-b", Title: "Review"}
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusPending, "workflow-call", "Discover, then review"),
	}))
	assert.Empty(t, sink.BackgroundTasks(), "the pending frame states no agent")
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Discover, then review", first),
	}))
	firstRow, ok := sink.BackgroundTask(first.ConversationID)
	require.True(t, ok)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Discover, then review", first, second),
	}))
	require.Len(t, sink.BackgroundTasks(), 2)
	again, ok := sink.BackgroundTask(first.ConversationID)
	require.True(t, ok)
	assert.Equal(t, firstRow.ChildAgentID, again.ChildAgentID, "a repeated card keeps its agent")
	secondRow, ok := sink.BackgroundTask(second.ConversationID)
	require.True(t, ok)
	assert.NotEqual(t, firstRow.ChildAgentID, secondRow.ChildAgentID)
	assert.Equal(t, firstRow.GroupKey, secondRow.GroupKey)
	assert.Equal(t, workflowGroupKey("cascade", 3), secondRow.GroupKey, "the group key states the step that ran the workflow")
}

// Two run_workflow steps of one cascade form two groups.
func TestAntigravityWorkflowGroupsAreDistinctPerStep(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1, 4}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "first-call", "First workflow", workflowAgentCard{ConversationID: "agent-1", Title: "One"}),
		workflowStep(contracts.AntigravityStepStatusRunning, "second-call", "Second workflow", workflowAgentCard{ConversationID: "agent-2", Title: "Two"}),
	}))
	one, ok := sink.BackgroundTask("agent-1")
	require.True(t, ok)
	two, ok := sink.BackgroundTask("agent-2")
	require.True(t, ok)
	assert.NotEqual(t, one.GroupKey, two.GroupKey)
	assert.Equal(t, "First workflow", one.GroupLabel)
	assert.Equal(t, "Second workflow", two.GroupLabel)
}

// Only the agent cards of a run_workflow step name workflow agents. A card
// with no conversation, and a card that names the cascade itself, name no
// child.
func TestAntigravityWorkflowAgentsIgnoresCardsThatNameNoChild(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	notWorkflow, err := json.Marshal(map[string]any{
		"type": contracts.AntigravityStepTypeGeneric, "status": contracts.AntigravityStepStatusDone,
		"metadata": map[string]any{"toolCall": map[string]any{"id": "task-call", "name": contracts.AntigravityToolManageTask}},
		"generic": map[string]any{"result": map[string]any{"stepRenderInfo": map[string]any{"contentBlocks": []any{
			map[string]any{"agent": map[string]any{"conversationId": "not-a-workflow-agent", "title": "Listed"}},
		}}}},
	})
	require.NoError(t, err)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{
		notWorkflow,
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Edge cards",
			workflowAgentCard{ConversationID: "", Title: "No conversation"},
			workflowAgentCard{ConversationID: "cascade", Title: "The cascade itself"},
		),
	}))
	assert.Empty(t, sink.BackgroundTasks())
	assert.Len(t, a.cascades, 1, "only the root cascade is installed")
	assert.Empty(t, a.root.childKeys)
}

// A reconnect starts the stream at the first step that it must follow. It
// skips an open shell step that a background task follows, but not an open
// workflow step, whose later frames start more agents.
func TestAntigravityReconnectKeepsAnOpenWorkflowStep(t *testing.T) {
	for _, tc := range []struct {
		name       string
		workflow   bool
		startIndex int
	}{
		{name: "shell", workflow: false, startIndex: 3},
		{name: "workflow", workflow: true, startIndex: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := testAgent(t)
			a.Mu.Lock()
			defer a.Mu.Unlock()
			a.root.steps[0] = &stepState{consumed: true}
			a.root.steps[1] = &stepState{consumed: true}
			a.root.steps[2] = &stepState{status: contracts.AntigravityStepStatusRunning, liveOutputAccepted: true, workflow: tc.workflow}
			a.root.background["task-2"] = backgroundTask{rowKey: "task-2", stepIndex: 2, workflow: tc.workflow}
			assert.Equal(t, tc.startIndex, a.firstOpenIndexLocked(a.root))
		})
	}
}

// The regression of a run_workflow that hung for hours: every workflow agent
// waited for the permission of its first command, because nothing streamed
// its cascade. In Bypass, the Worker must answer that permission in the
// agent's own cascade.
func TestAntigravityWorkflowAgentPermissionIsAnsweredInItsCascade(t *testing.T) {
	a, _ := testAgent(t)
	waiting := waitingStep(`{"permission":{"resource":{"action":"command","target":"rg -n tabActive frontend/src/"}}}`, 0)
	answers := make(chan string, 4)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "StreamAgentStateUpdates":
			body, err := io.ReadAll(r.Body)
			if !assert.NoError(t, err) || !assert.GreaterOrEqual(t, len(body), 5) {
				return
			}
			var request struct {
				ConversationID string `json:"conversationId"`
			}
			if !assert.NoError(t, json.Unmarshal(body[5:], &request)) {
				return
			}
			if request.ConversationID == "workflow-agent" {
				frame, err := json.Marshal(map[string]any{"update": map[string]any{
					"status": cascadeStatusRunning, "trajectoryId": "agent-trajectory",
					"mainTrajectoryUpdate": map[string]any{"stepsUpdate": map[string]any{
						"indices": []int{0}, "steps": []json.RawMessage{waiting}, "totalLength": 1,
					}},
				}})
				if !assert.NoError(t, err) {
					return
				}
				_, _ = w.Write(encodeSingleFrame(frame))
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		case languageServerService + "HandleCascadeUserInteraction":
			var request struct {
				CascadeID   string          `json:"cascadeId"`
				Interaction json.RawMessage `json:"interaction"`
			}
			if assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
				assert.JSONEq(t, `{"trajectoryId":"agent-trajectory","stepIndex":0,"permission":{"allow":true,"scope":"PERMISSION_SCOPE_ONCE"}}`, string(request.Interaction))
				answers <- request.CascadeID
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native method: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	// Cleanups run last first. End the streams before the server closes,
	// because the server waits for each open stream handler.
	t.Cleanup(func() {
		a.Mu.Lock()
		cancel, group := a.streamCancel, a.streamWG
		a.Mu.Unlock()
		cancel()
		group.Wait()
	})
	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeBypass})
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify the findings",
			workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	assert.Equal(t, "workflow-agent", receiveTestValue(t, answers), "the Worker answers the agent's permission in the agent's cascade")
}

// Outside Bypass, the permission of a workflow agent is a request for the
// user, which the Worker publishes in the agent's own transcript.
func TestAntigravityWorkflowAgentPermissionGoesToTheUserByDefault(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify the findings",
			workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	child := a.cascades["workflow-agent"]
	require.NotNil(t, child)
	update := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		waitingStep(`{"permission":{"resource":{"action":"command","target":"go test ./..."}}}`, 0),
	})
	update.TrajectoryID = "agent-trajectory"
	require.NoError(t, a.applyUpdate(child, update, true))
	a.Mu.Lock()
	control := child.controls[0]
	a.Mu.Unlock()
	require.NotNil(t, control, "the agent's waiting step has a control")
	assert.Equal(t, "workflow-agent", control.cascadeID)
	assert.False(t, control.approvalClaimed, "no automatic answer claims it")
	assert.Eventually(t, func() bool {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return control.published
	}, 30*time.Second, 5*time.Millisecond, "the Worker publishes the request for the user")
	row, ok := sink.BackgroundTask("workflow-agent")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
}

// The generic payload differs by tool. A payload that the workflow reader
// would not read must not fail the decode of the step.
func TestAntigravityGenericStepOfAnotherShapeStillDecodes(t *testing.T) {
	raw := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE",
		"metadata":{"toolCall":{"id":"other-call","name":"manage_task"}},
		"generic":{"args":{"Description":42},"result":{"stepRenderInfo":{"contentBlocks":[{"agent":"not an object"}]}}}}`)
	step, err := decodeStep(raw)
	require.NoError(t, err)
	assert.Equal(t, contracts.AntigravityToolManageTask, step.Metadata.ToolCall.Name)
	_, isWorkflow := step.workflowRun()
	assert.False(t, isWorkflow)
}

// The render info of a workflow step is written for display. The reader keeps
// each agent card that it can read, and skips the rest.
func TestAntigravityWorkflowRunSkipsWhatItCannotRead(t *testing.T) {
	raw := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING",
		"metadata":{"toolCall":{"id":"workflow-call","name":"run_workflow"}},
		"generic":{"args":{"Description":["not","text"]},"result":{"stepRenderInfo":{"contentBlocks":[
			{"agent":"not an object"},
			{"agent":{"conversationId":"readable-agent","title":"Readable"}},
			{"markdown":"### Phase"},
			{"agent":{"conversationId":7}},
			{"agent":{"title":"No conversation"}}
		]}}}}`)
	step, err := decodeStep(raw)
	require.NoError(t, err)
	run, isWorkflow := step.workflowRun()
	require.True(t, isWorkflow)
	assert.Empty(t, run.Description, "an unreadable description leaves the run without a label")
	assert.Equal(t, []workflowAgentCard{{ConversationID: "readable-agent", Title: "Readable"}}, run.Agents)

	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{raw}))
	row, ok := sink.BackgroundTask("readable-agent")
	require.True(t, ok, "the readable agent opens a child")
	assert.Equal(t, workflowGroupKey("cascade", 0), row.GroupKey)
	assert.Len(t, sink.BackgroundTasks(), 1)
}

// A workflow step with no payload, or a payload that is not an object, starts
// no agent.
func TestAntigravityWorkflowRunWithoutAReadablePayload(t *testing.T) {
	for _, generic := range []string{``, `,"generic":null`, `,"generic":"text"`, `,"generic":{}`} {
		raw := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_PENDING",
			"metadata":{"toolCall":{"id":"workflow-call","name":"run_workflow"}}` + generic + `}`)
		step, err := decodeStep(raw)
		require.NoError(t, err, "generic payload %q", generic)
		run, isWorkflow := step.workflowRun()
		assert.True(t, isWorkflow)
		assert.Empty(t, run.Agents, "generic payload %q", generic)
	}
}

// A workflow agent is a full agent and can run a workflow of its own. Its
// agents open below it, in a group of its own step.
func TestAntigravityWorkflowAgentRunsANestedWorkflow(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "outer-call", "Outer workflow",
			workflowAgentCard{ConversationID: "outer-agent", Title: "Outer agent"}),
	}))
	outer := a.cascades["outer-agent"]
	require.NotNil(t, outer)
	require.NoError(t, a.applyUpdate(outer, updateWithSteps(cascadeStatusRunning, []int{4}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "inner-call", "Inner workflow",
			workflowAgentCard{ConversationID: "inner-agent", Title: "Inner agent"}),
	}), false))
	inner := a.cascades["inner-agent"]
	require.NotNil(t, inner, "the nested workflow agent is installed")
	assert.Same(t, outer, inner.parent)
	row, ok := sink.BackgroundTask("inner-agent")
	require.True(t, ok)
	assert.Equal(t, workflowGroupKey("outer-agent", 4), row.GroupKey)
	assert.Equal(t, "Inner workflow", row.GroupLabel)
	outerRow, ok := sink.BackgroundTask("outer-agent")
	require.True(t, ok)
	assert.NotEqual(t, outerRow.GroupKey, row.GroupKey)
	span, err := sink.Child(outer.childAgentID).ChildSpawnSpan(inner.childAgentID)
	require.NoError(t, err)
	assert.Equal(t, "inner-call", span, "the nested agent links the call of the workflow agent that started it")
}
