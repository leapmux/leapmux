package antigravity

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workflowStep is a run_workflow step in the given status. Its render info
// holds a phase heading and one agent card for each card, as the language
// server writes them. A step with no cards has no render info, as the
// pending first frame of a workflow has none.
func workflowStep(status, callID, description string, cards ...workflowAgentCard) json.RawMessage {
	return cardStep(contracts.AntigravityToolRunWorkflow, status, callID, description, cards...)
}

// cardStep is a generic step of the tool, in the shape of workflowStep.
func cardStep(tool, status, callID, description string, cards ...workflowAgentCard) json.RawMessage {
	args := map[string]any{"Description": description, "Script": "await agent('probe', schema={'type': 'string'})"}
	argumentsJSON, _ := json.Marshal(args)
	generic := map[string]any{"args": args}
	if len(cards) > 0 {
		blocks := []any{map[string]any{"markdown": "### Review"}}
		for _, card := range cards {
			blocks = append(blocks, map[string]any{"agent": map[string]any{"conversationId": card.ConversationID, "title": card.Title, "subtitle": "Running · self"}})
		}
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Running", "contentBlocks": blocks}}
	}
	raw, _ := json.Marshal(map[string]any{
		"type": contracts.AntigravityStepTypeGeneric, "status": status,
		"metadata": map[string]any{"toolCall": map[string]any{"id": callID, "name": tool, "argumentsJson": string(argumentsJSON)}},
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

// Only the agent cards of a run_workflow step identify workflow agents. A card
// with no cascade ID, and a card that identifies the parent's own cascade,
// identify no child.
func TestAntigravityWorkflowAgentsIgnoresCardsWithoutAChild(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	notWorkflow := cardStep(contracts.AntigravityToolManageTask, contracts.AntigravityStepStatusDone, "task-call", "",
		workflowAgentCard{ConversationID: "not-a-workflow-agent", Title: "Listed"})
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
			a.root.steps[2] = &stepState{status: contracts.AntigravityStepStatusRunning, liveOutputAccepted: true}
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
	t.Cleanup(func() { stopTestStreams(a) })
	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeBypass})
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify the findings",
			workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	assert.Equal(t, "workflow-agent", receiveTestValue(t, answers), "the Worker answers the agent's permission in the agent's cascade")
}

// controlRecorder records the control requests that the Worker publishes and
// cancels through one sink.
type controlRecorder struct {
	agent.ProviderServices
	mu        *sync.Mutex
	published *[]agent.ControlRequest
	canceled  *[]string
}

func (s controlRecorder) PublishControlRequest(request agent.ControlRequest) error {
	s.mu.Lock()
	*s.published = append(*s.published, request)
	s.mu.Unlock()
	return s.ProviderServices.PublishControlRequest(request)
}

func (s controlRecorder) CancelControlRequestInstance(requestID, instanceID string) {
	s.mu.Lock()
	*s.canceled = append(*s.canceled, requestID)
	s.mu.Unlock()
	s.ProviderServices.CancelControlRequestInstance(requestID, instanceID)
}

// Outside Bypass, the permission of a workflow agent is a request for the
// user. The Worker publishes it in the parent's tab, as a subagent's request
// of Claude Code shows there: a request only in the agent's own tab gives the
// parent no sign that the workflow waits for the user. The answer reaches the
// agent's cascade, which the request states.
func TestAntigravityWorkflowAgentPermissionGoesToTheUserInTheParentTab(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	var mu sync.Mutex
	var published []agent.ControlRequest
	var canceled []string
	a.root.sink = controlRecorder{ProviderServices: a.root.sink, mu: &mu, published: &published, canceled: &canceled}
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
	mu.Lock()
	requests := slices.Clone(published)
	mu.Unlock()
	require.Len(t, requests, 1, "the parent's tab holds the request")
	assert.Equal(t, control.requestID, requests[0].RequestID)
	assert.Equal(t, "cascade", requests[0].AgentSessionID, "the request takes the session of the tab that holds it, or the Worker refuses its answer")
	assert.Empty(t, requests[0].NativeTurnID, "the agent's execution is no turn of the parent's tab")
	var payload struct {
		CascadeID string `json:"cascadeId"`
	}
	require.NoError(t, json.Unmarshal(requests[0].Payload, &payload))
	assert.Equal(t, "workflow-agent", payload.CascadeID, "the answer reaches the agent's cascade")
	row, ok := sink.BackgroundTask("workflow-agent")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	a.withdrawInteraction(child, 0)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{control.requestID}, canceled, "the parent's tab drops the request that the agent withdrew")
}

// A workflow agent can run a workflow of its own. The request of a nested
// agent goes to the top tab of the tree, which is the one tab that the user
// watches, and not to the tab of the agent that started it.
func TestAntigravityNestedWorkflowAgentPermissionGoesToTheTopTab(t *testing.T) {
	a, _ := testAgent(t)
	a.streamCancel()
	var mu sync.Mutex
	var published []agent.ControlRequest
	var canceled []string
	a.root.sink = controlRecorder{ProviderServices: a.root.sink, mu: &mu, published: &published, canceled: &canceled}
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "outer-call", "Outer workflow",
			workflowAgentCard{ConversationID: "outer-agent", Title: "Outer agent"}),
	}))
	outer := a.cascades["outer-agent"]
	require.NotNil(t, outer)
	require.NoError(t, a.applyUpdate(outer, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "inner-call", "Inner workflow",
			workflowAgentCard{ConversationID: "inner-agent", Title: "Inner agent"}),
	}), false))
	inner := a.cascades["inner-agent"]
	require.NotNil(t, inner)
	update := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		waitingStep(`{"permission":{"resource":{"action":"command","target":"go test ./..."}}}`, 0),
	})
	update.TrajectoryID = "inner-trajectory"
	require.NoError(t, a.applyUpdate(inner, update, true))
	a.Mu.Lock()
	control := inner.controls[0]
	a.Mu.Unlock()
	require.NotNil(t, control)
	assert.Eventually(t, func() bool {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return control.published
	}, 30*time.Second, 5*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, published, 1, "the top tab holds the request")
	assert.Equal(t, "cascade", published[0].AgentSessionID)
	var payload struct {
		CascadeID string `json:"cascadeId"`
	}
	require.NoError(t, json.Unmarshal(published[0].Payload, &payload))
	assert.Equal(t, "inner-agent", payload.CascadeID, "the answer reaches the nested agent's cascade")
}

// A steer of a workflow agent is an input of the agent's own tab, while the
// agent's request is in the parent's tab. The Worker reads a binding only for
// the inputs of the agent whose tab holds the request, so the agent's request
// binds no steer, in either tab.
func TestAntigravityWorkflowAgentRequestBindsNoSteer(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify the findings",
			workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	child := a.cascades["workflow-agent"]
	require.NotNil(t, child)
	receipt := agent.NativeInputReceipt{InputID: "steer-input"}
	a.Mu.Lock()
	child.inputReplies = map[string]*inputReply{receipt.InputID: {
		receipt: receipt, trajectoryID: "agent-trajectory", executionID: "execution", inputIndex: 0, steered: true,
	}}
	a.Mu.Unlock()
	permission := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_WAITING","metadata":{"executionId":"execution"},"requestedInteraction":{"permission":{"resource":{"action":"command","target":"printf ready"}}}}`)
	require.NoError(t, a.applyUpdate(child, inputReplyUpdate(cascadeStatusRunning, "agent-trajectory", 2, []int{1}, permission), true))
	a.Mu.Lock()
	control := child.controls[1]
	a.Mu.Unlock()
	require.NotNil(t, control)
	assert.Eventually(t, func() bool {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return control.published
	}, 30*time.Second, 5*time.Millisecond)
	require.NoError(t, sink.OutputQueue().Flush())
	require.NoError(t, sink.Child(child.childAgentID).OutputQueue().Flush())
	assert.Empty(t, sink.NativeControlInputBindings(), "the parent's tab binds no input of the agent")
	assert.Empty(t, sink.Child(child.childAgentID).NativeControlInputBindings(), "the agent's tab holds no request to bind")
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
	assert.False(t, step.runsWorkflow())
	assert.Equal(t, workflowRun{}, step.workflowRun())
}

// The render info of a workflow step is written for display. The reader keeps
// each agent card that it can read, and skips the rest.
func TestAntigravityWorkflowRunSkipsWhatItCannotRead(t *testing.T) {
	raw := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING",
		"metadata":{"toolCall":{"id":"workflow-call","name":"run_workflow","argumentsJson":"{\"Description\":[\"not\",\"text\"]}"}},
		"generic":{"result":{"stepRenderInfo":{"contentBlocks":[
			{"agent":"not an object"},
			{"agent":{"conversationId":"readable-agent","title":"Readable"}},
			{"markdown":"### Phase"},
			{"agent":{"conversationId":7}},
			{"agent":{"title":"No conversation"}}
		]}}}}`)
	step, err := decodeStep(raw)
	require.NoError(t, err)
	require.True(t, step.runsWorkflow())
	run := step.workflowRun()
	assert.Empty(t, run.Description, "an unreadable description leaves the run without one")
	assert.Equal(t, []workflowAgentCard{{ConversationID: "readable-agent", Title: "Readable"}}, run.Agents)

	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{raw}))
	row, ok := sink.BackgroundTask("readable-agent")
	require.True(t, ok, "the readable agent opens a child")
	assert.Equal(t, workflowGroupKey("cascade", 0), row.GroupKey)
	assert.Len(t, sink.BackgroundTasks(), 1)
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

// childOrderSink records the order of the first EnsureChildAgent call for each
// native child.
type childOrderSink struct {
	agent.ProviderServices
	mu   *sync.Mutex
	keys *[]string
}

func (s childOrderSink) EnsureChildAgent(spec agent.ChildAgentSpec) (string, error) {
	s.mu.Lock()
	if !slices.Contains(*s.keys, spec.ProviderChildKey) {
		*s.keys = append(*s.keys, spec.ProviderChildKey)
	}
	s.mu.Unlock()
	return s.ProviderServices.EnsureChildAgent(spec)
}

// A workflow starts its agents together, and one frame can state several new
// cards. The Worker opens them in the order of the cards, so the sidebar lists
// them as the workflow started them.
func TestAntigravityWorkflowAgentsOpenInCardOrder(t *testing.T) {
	cards := []workflowAgentCard{
		{ConversationID: "agent-01", Title: "One"},
		{ConversationID: "agent-02", Title: "Two"},
		{ConversationID: "agent-03", Title: "Three"},
		{ConversationID: "agent-04", Title: "Four"},
		{ConversationID: "agent-05", Title: "Five"},
	}
	want := []string{"agent-01", "agent-02", "agent-03", "agent-04", "agent-05"}
	// Map iteration order is random, so one run of a wrong order can still
	// match by chance. Twenty runs make a chance match negligible.
	for range 20 {
		a, _ := testAgent(t)
		a.streamCancel()
		var keys []string
		a.root.sink = childOrderSink{ProviderServices: a.root.sink, mu: &sync.Mutex{}, keys: &keys}
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Five agents", cards...),
		}))
		require.Equal(t, want, keys)
	}
}

// A child key that identifies the cascade itself would replace the cascade's
// own state in a.cascades. No source of child keys registers one.
func TestAntigravityChildKeysNeverIdentifyTheCascadeItself(t *testing.T) {
	t.Run("subtrajectory", func(t *testing.T) {
		a, _ := testAgent(t)
		a.streamCancel()
		update := agentStateUpdate{Status: cascadeStatusRunning}
		require.NoError(t, json.Unmarshal([]byte(`{"cascade":{"status":"CASCADE_RUN_STATUS_RUNNING"}}`), &update.Subtrajectories))
		feedUpdate(t, a, update)
		assert.Empty(t, a.root.childKeys)
	})
	t.Run("invoke_subagent result", func(t *testing.T) {
		a, _ := testAgent(t)
		a.streamCancel()
		var step antigravityStep
		step.Type = contracts.AntigravityStepTypeInvokeSubagent
		step.InvokeSubagent.Results = append(step.InvokeSubagent.Results, struct {
			ConversationID string `json:"conversationId"`
		}{ConversationID: "cascade"})
		a.linkChildren(a.root, 0, step)
		assert.Empty(t, a.root.childKeys)
	})
}

// A run_workflow call with no description still heads its group with a word,
// and the agent rows carry the same label as the workflow row.
func TestAntigravityWorkflowGroupLabel(t *testing.T) {
	for _, tc := range []struct {
		name, stepDescription, taskDescription, want string
	}{
		{name: "no description anywhere", want: "Workflow"},
		{name: "a blank description", stepDescription: "  ", taskDescription: " ", want: "Workflow"},
		{name: "a description that only the task states", taskDescription: "Verify the findings", want: "Verify the findings"},
		{name: "a padded description", stepDescription: "  Verify  ", taskDescription: "  Verify  ", want: "Verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			require.NoError(t, a.applyBackgroundTasks(a.root, workflowTaskPatch(t, "cascade/task-0", 0, tc.taskDescription), true))
			feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
				workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", tc.stepDescription, workflowAgentCard{ConversationID: "agent-a", Title: "A"}),
			}))
			workflow, ok := sink.BackgroundTask("cascade/task-0")
			require.True(t, ok)
			agentRow, ok := sink.BackgroundTask("agent-a")
			require.True(t, ok)
			assert.Equal(t, tc.want, workflow.GroupLabel)
			assert.Equal(t, tc.want, workflow.Title)
			assert.Equal(t, tc.want, agentRow.GroupLabel)
		})
	}
}

// The browser reads the description of a run_workflow call from the call's
// arguments. The Worker reads the same field, so the group label and the
// transcript title agree even when the generic payload states no arguments.
func TestAntigravityWorkflowDescriptionComesFromTheCallArguments(t *testing.T) {
	raw := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING",
		"metadata":{"toolCall":{"id":"workflow-call","name":"run_workflow","argumentsJson":"{\"Description\":\"From the call\"}"}},
		"generic":{"result":{"stepRenderInfo":{"contentBlocks":[{"agent":{"conversationId":"agent-a","title":"A"}}]}}}}`)
	a, sink := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{raw}))
	row, ok := sink.BackgroundTask("agent-a")
	require.True(t, ok)
	assert.Equal(t, "From the call", row.GroupLabel)
}

// A workflow agent of a resumed session is in no frame that the resumed
// stream replays: its card is in a step before the replay boundary, and
// subtrajectoryUpdates never lists it. Input to its tab opens it from its
// registry row, from its own replay boundary, so nothing replays.
func TestAntigravityResumedWorkflowAgentTakesInput(t *testing.T) {
	a, sink := testAgent(t)
	a.Mu.Lock()
	a.root.stored = true
	a.root.seededCount = 3
	a.Mu.Unlock()
	groupKey := workflowGroupKey("cascade", 1)
	childAgentID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "workflow-agent", AgentSessionID: "workflow-agent", Title: "Reviewer",
	})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask, RowKey: "workflow-agent", ChildAgentID: childAgentID, Kind: bgtask.KindSubagent,
		GroupKey: groupKey, GroupLabel: "Review", Title: "Reviewer", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("workflow-agent", bgtask.StatusSucceeded))
	sent := make(chan string, 2)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "StreamAgentStateUpdates":
			body, err := io.ReadAll(r.Body)
			if !assert.NoError(t, err) || !assert.GreaterOrEqual(t, len(body), 5) {
				return
			}
			var request struct {
				ConversationID         string `json:"conversationId"`
				InitialStepsPageBounds struct {
					StartIndex int `json:"startIndex"`
				} `json:"initialStepsPageBounds"`
			}
			if !assert.NoError(t, json.Unmarshal(body[5:], &request)) {
				return
			}
			if request.InitialStepsPageBounds.StartIndex == pastEveryStep {
				_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":4}}}}`)))
				return
			}
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE"}}`)))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case languageServerService + "SendUserCascadeMessage":
			var request struct {
				CascadeID string `json:"cascadeId"`
			}
			if assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
				sent <- request.CascadeID
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native method: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	t.Cleanup(func() { stopTestStreams(a) })

	require.NoError(t, agenttest.SendChildInput(a, "workflow-agent", agent.ChildInput{Content: "continue"}))
	assert.Equal(t, "workflow-agent", receiveTestValue(t, sent), "the input reaches the agent's own cascade")
	a.Mu.Lock()
	state := a.cascades["workflow-agent"]
	require.NotNil(t, state)
	seeded, parent := state.seededCount, state.parent
	a.Mu.Unlock()
	assert.Equal(t, 4, seeded, "the agent opens at its own replay boundary, so nothing replays")
	assert.Same(t, a.root, parent)
	row, ok := sink.BackgroundTask("workflow-agent")
	require.True(t, ok)
	assert.Equal(t, groupKey, row.GroupKey, "the agent row stays in its workflow group")
}

// A key that the agent's registry does not link to a transcript opens no
// cascade, so a guessed native ID cannot start a conversation.
func TestAntigravityUnregisteredChildKeyStaysNotReady(t *testing.T) {
	a, _ := testAgent(t)
	a.streamCancel()
	err := agenttest.SendChildInput(a, "never-registered", agent.ChildInput{Content: "continue"})
	require.ErrorIs(t, err, agent.ErrChildRouteNotReady)
	assert.Nil(t, a.cascades["never-registered"])
	assert.Empty(t, a.root.childKeys)
}

// antigravityWorkflowAgentsFixture mirrors
// testdata/antigravity_workflow_agents_conformance.json.
type antigravityWorkflowAgentsFixture struct {
	Cases []struct {
		Why     string              `json:"why"`
		Generic json.RawMessage     `json:"generic"`
		Agents  []workflowAgentCard `json:"agents"`
	} `json:"cases"`
}

// The Worker half of testdata/antigravity_workflow_agents_conformance.json.
// The browser suite replays the same file against antigravityWorkflowResult,
// so the Worker opens a child for exactly the agents that the transcript draws.
func TestAntigravityWorkflowAgentsConformance(t *testing.T) {
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "antigravity_workflow_agents_conformance.json"))
	require.NoError(t, err)
	var fixture antigravityWorkflowAgentsFixture
	require.NoError(t, json.Unmarshal(raw, &fixture))
	// A fixture that loads no case would pass while it asserts nothing.
	require.NotEmpty(t, fixture.Cases)
	for _, tc := range fixture.Cases {
		step := map[string]any{
			"type": contracts.AntigravityStepTypeGeneric, "status": contracts.AntigravityStepStatusDone,
			"metadata": map[string]any{"toolCall": map[string]any{"id": "workflow-call", "name": contracts.AntigravityToolRunWorkflow, "argumentsJson": "{}"}},
		}
		if tc.Generic != nil {
			step["generic"] = tc.Generic
		}
		encoded, err := json.Marshal(step)
		require.NoError(t, err, tc.Why)
		decoded, err := decodeStep(encoded)
		require.NoError(t, err, tc.Why)
		agents := decoded.workflowRun().Agents
		if agents == nil {
			agents = []workflowAgentCard{}
		}
		assert.Equal(t, tc.Agents, agents, tc.Why)
	}
}

// finishStep is the step that ends a workflow agent with its report.
func finishStep() json.RawMessage {
	return json.RawMessage(`{"type":"CORTEX_STEP_TYPE_FINISH","status":"CORTEX_STEP_STATUS_DONE",` +
		`"metadata":{"toolCall":{"id":"agent-finish","name":"finish","argumentsJson":"{\"result\":\"done\"}"}},` +
		`"finish":{"outputString":"{\"result\":\"done\"}"}}`)
}

// workflowAgentForTurnEnd opens one workflow agent under a running workflow
// step of the root, with its streams stopped, and returns its cascade.
func workflowAgentForTurnEnd(t *testing.T, a *Agent) *cascadeState {
	t.Helper()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify",
			workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	a.Mu.Lock()
	child := a.cascades["workflow-agent"]
	a.Mu.Unlock()
	require.NotNil(t, child)
	return child
}

// agy fails a workflow agent whose turn ends without a call of finish: it asks
// the agent three more times to call finish, then ends the agent's turn with
// no error step, and the workflow states the agent as failed. The agent's row
// closes as failed too, as the workflow states it.
func TestAntigravityWorkflowAgentTurnWithoutFinishFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		steps  []json.RawMessage
		status bgtask.Status
	}{
		{name: "no finish", steps: []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "No finish.")}, status: bgtask.StatusFailed},
		{name: "finish", steps: []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "Done."), finishStep()}, status: bgtask.StatusSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			child := workflowAgentForTurnEnd(t, a)
			indices := make([]int, len(tc.steps))
			for index := range indices {
				indices[index] = index
			}
			require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, indices, tc.steps), false))
			require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))
			row, ok := sink.BackgroundTask("workflow-agent")
			require.True(t, ok)
			assert.Equal(t, tc.status, row.Status)
		})
	}
}

// A subagent that is no workflow agent has no finish call, and its turn that
// ends without one succeeds.
func TestAntigravitySubagentTurnWithoutFinishSucceeds(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "Done.")}), false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// A turn that answers the user's own input to a workflow agent's tab is no
// turn that the workflow started, so it needs no finish call.
func TestAntigravityWorkflowAgentInputTurnWithoutFinishSucceeds(t *testing.T) {
	a, sink := testAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "SendUserCascadeMessage":
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native method: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	t.Cleanup(func() { stopTestStreams(a) })
	// The agent's own stream is not started: the test feeds its frames.
	a.Mu.Lock()
	a.root.childKeys["workflow-agent"] = &childKey{role: "Verify G01", groupKey: workflowGroupKey("cascade", 0), groupLabel: "Verify"}
	a.Mu.Unlock()
	child := newCascadeState("workflow-agent", a.sink.ChildSink("child-agent"), a.generation, false)
	child.parent = a.root
	child.childAgentID = "child-agent"
	child.rowOpen = true
	child.trajectoryID = "agent-trajectory"
	a.Mu.Lock()
	a.cascades[child.id] = child
	a.root.childKeys["workflow-agent"].state = child
	a.Mu.Unlock()
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask, RowKey: child.id, ChildAgentID: child.childAgentID, Kind: bgtask.KindSubagent,
		GroupKey: workflowGroupKey("cascade", 0), Status: bgtask.StatusRunning,
	}))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))

	require.NoError(t, agenttest.SendChildInput(a, "workflow-agent", agent.ChildInput{Content: "Summarize again."}))
	require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "Summary.")}), false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))
	row, ok := sink.BackgroundTask("workflow-agent")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// agy ends every agent of a workflow when the workflow ends, so the Worker
// closes an agent's stream once the workflow step has finished and the agent
// is idle. An agent that still works retires at its idle frame.
func TestAntigravityWorkflowEndRetiresItsAgents(t *testing.T) {
	t.Run("an idle agent retires when the step finishes", func(t *testing.T) {
		a, _ := testAgent(t)
		a.streamCancel()
		child := workflowAgentForTurnEnd(t, a)
		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "Done."), finishStep()}), false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			workflowStep(contracts.AntigravityStepStatusDone, "workflow-call", "Verify", workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
		}))
		a.Mu.Lock()
		closed, installed := child.closed, a.cascades["workflow-agent"] == child
		a.Mu.Unlock()
		assert.True(t, closed, "the agent's stream closes")
		assert.True(t, installed, "the agent stays installed, so input reopens it")
	})
	t.Run("a working agent retires at its idle frame", func(t *testing.T) {
		a, _ := testAgent(t)
		a.streamCancel()
		child := workflowAgentForTurnEnd(t, a)
		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusRunning, "Working.")}), false))
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			workflowStep(contracts.AntigravityStepStatusDone, "workflow-call", "Verify", workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
		}))
		a.Mu.Lock()
		closedWhileWorking := child.closed
		a.Mu.Unlock()
		assert.False(t, closedWhileWorking, "a working agent keeps its stream")
		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "Done."), finishStep()}), false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))
		a.Mu.Lock()
		closed := child.closed
		a.Mu.Unlock()
		assert.True(t, closed, "the idle frame retires the agent")
	})
	t.Run("a subagent outside the workflow keeps its stream", func(t *testing.T) {
		a, _ := testAgent(t)
		a.streamCancel()
		child := workflowAgentForTurnEnd(t, a)
		a.Mu.Lock()
		a.root.childKeys["subagent"] = &childKey{role: "Researcher"}
		a.Mu.Unlock()
		a.ensureChildren(a.root)
		a.Mu.Lock()
		subagent := a.cascades["subagent"]
		a.Mu.Unlock()
		require.NotNil(t, subagent)
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle}, false))
		require.NoError(t, a.applyUpdate(subagent, agentStateUpdate{Status: cascadeStatusIdle}, false))
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			workflowStep(contracts.AntigravityStepStatusDone, "workflow-call", "Verify", workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
		}))
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.True(t, child.closed)
		assert.False(t, subagent.closed, "a native peer can wake a subagent, so its stream stays open")
	})
}

// Input to a retired workflow agent's tab reopens its stream from its replay
// boundary, so nothing replays, and the input reaches the agent's cascade.
func TestAntigravityRetiredWorkflowAgentReopensOnInput(t *testing.T) {
	a, _ := testAgent(t)
	var mu sync.Mutex
	var starts []int
	opened := make(chan struct{}, 4)
	sent := make(chan string, 2)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "StreamAgentStateUpdates":
			body, err := io.ReadAll(r.Body)
			if !assert.NoError(t, err) || !assert.GreaterOrEqual(t, len(body), 5) {
				return
			}
			var request struct {
				InitialStepsPageBounds struct {
					StartIndex int `json:"startIndex"`
				} `json:"initialStepsPageBounds"`
			}
			if !assert.NoError(t, json.Unmarshal(body[5:], &request)) {
				return
			}
			mu.Lock()
			first := len(starts) == 0
			starts = append(starts, request.InitialStepsPageBounds.StartIndex)
			mu.Unlock()
			frame := `{"update":{"status":"CASCADE_RUN_STATUS_IDLE","trajectoryId":"agent-trajectory"}}`
			if first {
				steps, _ := json.Marshal([]json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "Done."), finishStep()})
				frame = `{"update":{"status":"CASCADE_RUN_STATUS_IDLE","trajectoryId":"agent-trajectory","mainTrajectoryUpdate":{"stepsUpdate":{"indices":[0,1],"totalLength":2,"steps":` + string(steps) + `}}}}`
			}
			_, _ = w.Write(encodeSingleFrame([]byte(frame)))
			w.(http.Flusher).Flush()
			opened <- struct{}{}
			<-r.Context().Done()
		case languageServerService + "SendUserCascadeMessage":
			var request struct {
				CascadeID string `json:"cascadeId"`
			}
			if assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
				sent <- request.CascadeID
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native method: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	t.Cleanup(func() { stopTestStreams(a) })
	child := workflowAgentForTurnEnd(t, a)
	receiveTestValue(t, opened)
	receiveTestValue(t, child.connected)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusDone, "workflow-call", "Verify", workflowAgentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	a.Mu.Lock()
	done := child.streamDone
	a.Mu.Unlock()
	receiveTestValue(t, done)

	require.NoError(t, agenttest.SendChildInput(a, "workflow-agent", agent.ChildInput{Content: "Summarize again."}))
	assert.Equal(t, "workflow-agent", receiveTestValue(t, sent))
	receiveTestValue(t, opened)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []int{0, 2}, starts, "the reopened stream starts after the steps that the agent already showed")
}
