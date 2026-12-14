package antigravity

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The times of a revival. The language server created the stored child's
// steps before the restart, the parent's model then called send_message, and
// the message that the call delivered started the child's next steps.
const (
	beforeRevival = "2026-12-02T05:48:42.896494Z"
	messageCalled = "2026-12-02T06:48:46.899867Z"
	afterRevival  = "2026-12-02T06:48:54.803634Z"
)

// sendMessageStep is a send_message step of the parent that the model created
// at createdAt. argument is the recipient that the call states, and resolved
// is the cascade that the language server resolved it to, which only a
// finished step states.
func sendMessageStep(status, argument, resolved, createdAt string) json.RawMessage {
	args, _ := json.Marshal(map[string]string{"Recipient": argument, "Message": "Continue your review."})
	step := map[string]any{
		"type": contracts.AntigravityStepTypeGeneric, "status": status,
		"metadata": map[string]any{
			"createdAt": createdAt,
			"toolCall":  map[string]any{"id": "message-call", "name": contracts.AntigravityToolSendMessage, "argumentsJson": string(args)},
		},
	}
	if resolved != "" {
		step["generic"] = map[string]any{"result": map[string]any{"metadata": map[string]any{"recipient": resolved}}}
	}
	raw, _ := json.Marshal(step)
	return raw
}

// stepCreatedAt is a step that the language server created at createdAt. An
// empty createdAt leaves the time out.
func stepCreatedAt(status, text, createdAt string) json.RawMessage {
	metadata := map[string]any{}
	if createdAt != "" {
		metadata["createdAt"] = createdAt
	}
	raw, _ := json.Marshal(map[string]any{
		"type": contracts.AntigravityStepTypePlannerResponse, "status": status, "metadata": metadata,
		"plannerResponse": map[string]any{"modifiedResponse": text},
	})
	return raw
}

// withCreatedAt states createdAt as the time at which the language server
// created the raw step.
func withCreatedAt(t *testing.T, raw json.RawMessage, createdAt string) json.RawMessage {
	t.Helper()
	var step map[string]any
	require.NoError(t, json.Unmarshal(raw, &step))
	metadata, _ := step["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["createdAt"] = createdAt
	step["metadata"] = metadata
	out, err := json.Marshal(step)
	require.NoError(t, err)
	return out
}

// registerStoredChild records a child that a Worker before the restart
// opened and finished with status: its agent and its registry row.
func registerStoredChild(t *testing.T, a *Agent, sink *agenttest.Sink, key string, status bgtask.Status) string {
	t.Helper()
	childAgentID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: key, AgentSessionID: key, Title: "Reviewer",
	})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask, RowKey: key, ChildAgentID: childAgentID, Kind: bgtask.KindSubagent,
		Title: "Reviewer", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask(key, status))
	return childAgentID
}

// resumeRoot marks the root as a cascade that this process resumed, as Start
// does after a restart.
func resumeRoot(a *Agent, seededCount int) {
	a.Mu.Lock()
	a.root.stored = true
	a.root.seededCount = seededCount
	a.Mu.Unlock()
}

// storedChildServer is a language server that holds one stored child. Its
// steps are the child's whole trajectory, and a stream that starts below the
// end delivers the rest with the status in delivering, which is running
// unless the test sets another.
type storedChildServer struct {
	t          *testing.T
	steps      []json.RawMessage
	delivering string

	mu       sync.Mutex
	starts   []int
	offsets  []int
	attached chan int
	answered chan string
}

func newStoredChildServer(t *testing.T, steps ...json.RawMessage) *storedChildServer {
	return &storedChildServer{t: t, steps: steps, delivering: cascadeStatusRunning, attached: make(chan int, 8), answered: make(chan string, 8)}
}

func (s *storedChildServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case languageServerService + "StreamAgentStateUpdates":
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(s.t, err) || !assert.GreaterOrEqual(s.t, len(body), 5) {
			return
		}
		var request struct {
			InitialStepsPageBounds struct {
				StartIndex int `json:"startIndex"`
			} `json:"initialStepsPageBounds"`
		}
		if !assert.NoError(s.t, json.Unmarshal(body[5:], &request)) {
			return
		}
		start := request.InitialStepsPageBounds.StartIndex
		if start == pastEveryStep {
			frame, _ := json.Marshal(map[string]any{"update": map[string]any{
				"mainTrajectoryUpdate": map[string]any{"stepsUpdate": map[string]any{"totalLength": len(s.steps)}},
			}})
			_, _ = w.Write(encodeSingleFrame(frame))
			return
		}
		s.mu.Lock()
		s.starts = append(s.starts, start)
		s.mu.Unlock()
		update := map[string]any{"status": cascadeStatusIdle, "fullyIdle": true, "trajectoryId": "child-trajectory"}
		if start < len(s.steps) {
			indices := make([]int, 0, len(s.steps)-start)
			for index := start; index < len(s.steps); index++ {
				indices = append(indices, index)
			}
			update["status"] = s.delivering
			update["fullyIdle"] = s.delivering == cascadeStatusIdle
			update["mainTrajectoryUpdate"] = map[string]any{"stepsUpdate": map[string]any{
				"indices": indices, "totalLength": len(s.steps), "steps": s.steps[start:],
			}}
		}
		frame, _ := json.Marshal(map[string]any{"update": update})
		_, _ = w.Write(encodeSingleFrame(frame))
		w.(http.Flusher).Flush()
		s.attached <- start
		<-r.Context().Done()
	case languageServerService + "GetCascadeTrajectorySteps":
		var request struct {
			StepOffset int `json:"stepOffset"`
		}
		if !assert.NoError(s.t, json.NewDecoder(r.Body).Decode(&request)) {
			return
		}
		s.mu.Lock()
		s.offsets = append(s.offsets, request.StepOffset)
		s.mu.Unlock()
		steps := []json.RawMessage{}
		if request.StepOffset < len(s.steps) {
			steps = s.steps[request.StepOffset:]
		}
		reply, _ := json.Marshal(map[string]any{"steps": steps})
		_, _ = w.Write(reply)
	case languageServerService + "HandleCascadeUserInteraction":
		var request struct {
			CascadeID string `json:"cascadeId"`
		}
		if assert.NoError(s.t, json.NewDecoder(r.Body).Decode(&request)) {
			s.answered <- request.CascadeID
		}
		_, _ = w.Write([]byte(`{}`))
	default:
		s.t.Errorf("unexpected native method: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *storedChildServer) reads() (starts, offsets []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.starts), slices.Clone(s.offsets)
}

// A restart stops every child, and the resumed root's stream lists none of
// them. The parent wakes a stopped child with send_message, and the child's
// revived turn must reach LeapMux: its row runs again, and its permission
// gets an answer. A child that nobody streams waits on its first permission
// forever, never reports, and so never wakes the parent.
func TestAntigravityParentMessageRevivesAStoredChild(t *testing.T) {
	a, sink := testAgent(t)
	resumeRoot(a, 3)
	registerStoredChild(t, a, sink, "stored-child", bgtask.StatusStopped)
	server := newStoredChildServer(t,
		stepCreatedAt(contracts.AntigravityStepStatusDone, "Old 0.", beforeRevival),
		stepCreatedAt(contracts.AntigravityStepStatusDone, "Old 1.", beforeRevival),
		stepCreatedAt(contracts.AntigravityStepStatusDone, "Old 2.", beforeRevival),
		stepCreatedAt(contracts.AntigravityStepStatusCanceled, "Old 3.", beforeRevival),
		stepCreatedAt(contracts.AntigravityStepStatusDone, "Revived 4.", afterRevival),
		stepCreatedAt(contracts.AntigravityStepStatusGenerating, "Revived 5.", afterRevival),
	)
	a.rpc = testAntigravityRPC(t, server.handle)
	t.Cleanup(func() { stopTestStreams(a) })

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "stored-child", "stored-child", messageCalled),
	}))
	a.Mu.Lock()
	child := a.cascades["stored-child"]
	a.Mu.Unlock()
	require.NotNil(t, child, "the message opens the stopped child that it revives")
	assert.Same(t, a.root, child.parent, "the child opens under the cascade that messaged it")
	assert.Equal(t, 4, receiveTestValue(t, server.attached), "the stream starts at the first step that the message started")
	a.Mu.Lock()
	seeded := child.seededCount
	a.Mu.Unlock()
	assert.Equal(t, 4, seeded, "no step from before the restart replays")
	assert.Eventually(t, func() bool {
		row, ok := sink.BackgroundTask("stored-child")
		return ok && row.Status == bgtask.StatusRunning
	}, 30*time.Second, 5*time.Millisecond, "the child's row runs again")
	_, offsets := server.reads()
	assert.Equal(t, []int{5, 4, 2}, offsets, "the boundary search reads the end of the trajectory, not all of it")
}

// In Bypass, the Worker answers the permission that the revived child asks
// for. Without the answer, the child's command waits forever, the child never
// reports, and nothing wakes the parent.
func TestAntigravityBypassAnswersTheRevivedChildPermission(t *testing.T) {
	a, sink := testAgent(t)
	a.mode = contracts.AntigravityModeBypass
	resumeRoot(a, 3)
	registerStoredChild(t, a, sink, "stored-child", bgtask.StatusStopped)
	server := newStoredChildServer(t,
		stepCreatedAt(contracts.AntigravityStepStatusCanceled, "Old 0.", beforeRevival),
		withCreatedAt(t, waitingStep(`{"permission":{"resource":{"action":"command","target":"git diff"}}}`, 0), afterRevival),
	)
	a.rpc = testAntigravityRPC(t, server.handle)
	t.Cleanup(func() { stopTestStreams(a) })

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "stored-child", "stored-child", messageCalled),
	}))
	assert.Equal(t, 1, receiveTestValue(t, server.attached))
	assert.Equal(t, "stored-child", receiveTestValue(t, server.answered), "Bypass answers the permission in the child's cascade")
}

// A revived child can finish its turn before its stream opens, and its first
// frame is then idle. The steps at or after the revival boundary are still the
// turn that the message started, so the row runs again and then closes with
// that turn's outcome.
func TestAntigravityRevivedChildThatAlreadyFinishedClosesWithItsOutcome(t *testing.T) {
	a, sink := testAgent(t)
	resumeRoot(a, 3)
	registerStoredChild(t, a, sink, "stored-child", bgtask.StatusStopped)
	server := newStoredChildServer(t,
		stepCreatedAt(contracts.AntigravityStepStatusCanceled, "Old 0.", beforeRevival),
		stepCreatedAt(contracts.AntigravityStepStatusDone, "Revived report.", afterRevival),
	)
	server.delivering = cascadeStatusIdle
	a.rpc = testAntigravityRPC(t, server.handle)
	t.Cleanup(func() { stopTestStreams(a) })

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "stored-child", "stored-child", messageCalled),
	}))
	assert.Equal(t, 1, receiveTestValue(t, server.attached))
	assert.Eventually(t, func() bool {
		row, ok := sink.BackgroundTask("stored-child")
		return ok && row.Status == bgtask.StatusSucceeded && row.ReviveCount == 1
	}, 30*time.Second, 5*time.Millisecond, "the row runs again for the revived turn and closes with its outcome")
}

// A running send_message step states the recipient only as its argument. The
// Worker opens the child from it, so the child's stream starts before the
// message can start a step.
func TestAntigravityRunningMessageRevivesAStoredChild(t *testing.T) {
	a, sink := testAgent(t)
	resumeRoot(a, 3)
	registerStoredChild(t, a, sink, "stored-child", bgtask.StatusSucceeded)
	server := newStoredChildServer(t, stepCreatedAt(contracts.AntigravityStepStatusDone, "Old 0.", beforeRevival))
	a.rpc = testAntigravityRPC(t, server.handle)
	t.Cleanup(func() { stopTestStreams(a) })

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusRunning, "stored-child", "", messageCalled),
	}))
	assert.Equal(t, 1, receiveTestValue(t, server.attached), "the stream starts after the child's last stored step")
	row, ok := sink.BackgroundTask("stored-child")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status, "a child that the message has not started yet keeps its outcome")
}

// The call can address the child by another name than its cascade ID. Only
// the finished step states the cascade that the language server resolved,
// and the Worker opens the child from that one.
func TestAntigravityMessageOpensTheResolvedRecipient(t *testing.T) {
	a, sink := testAgent(t)
	resumeRoot(a, 3)
	registerStoredChild(t, a, sink, "stored-child", bgtask.StatusSucceeded)
	server := newStoredChildServer(t, stepCreatedAt(contracts.AntigravityStepStatusDone, "Old 0.", beforeRevival))
	a.rpc = testAntigravityRPC(t, server.handle)
	t.Cleanup(func() { stopTestStreams(a) })

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusRunning, "Reviewer", "", messageCalled),
	}))
	a.Mu.Lock()
	assert.Nil(t, a.cascades["Reviewer"], "a name that the registry does not link opens nothing")
	a.Mu.Unlock()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "Reviewer", "stored-child", messageCalled),
	}))
	assert.Equal(t, 1, receiveTestValue(t, server.attached))
}

// A message to a cascade that the agent's registry does not link to a child
// transcript opens nothing: the recipient can be the parent, a sibling of
// another agent, or a guess of the model.
func TestAntigravityMessageToAnUnknownCascadeOpensNothing(t *testing.T) {
	a, _ := testAgent(t)
	a.streamCancel()
	resumeRoot(a, 3)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{3, 4}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "stranger", "stranger", messageCalled),
		sendMessageStep(contracts.AntigravityStepStatusDone, "cascade", "cascade", messageCalled),
	}))
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Nil(t, a.cascades["stranger"])
	assert.Empty(t, a.root.childKeys)
	assert.Len(t, a.cascades, 1, "the message to the cascade itself changes nothing")
}

// A message to a child whose stream this process still holds changes nothing:
// the child's own stream shows what the message starts.
func TestAntigravityMessageToAStreamedChildKeepsItsStream(t *testing.T) {
	a, _ := testAgent(t)
	a.streamCancel()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify", agentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	a.Mu.Lock()
	child := a.cascades["workflow-agent"]
	a.Mu.Unlock()
	require.NotNil(t, child)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "workflow-agent", "workflow-agent", messageCalled),
	}))
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Same(t, child, a.cascades["workflow-agent"])
	assert.Zero(t, child.seededCount)
}

// A message can wake a child whose stream the Worker closed, such as a
// workflow agent that retired when its workflow ended. Its stream reopens
// after the steps that the child already showed, as input to its tab does.
func TestAntigravityParentMessageReopensARetiredChild(t *testing.T) {
	a, _ := testAgent(t)
	server := newStoredChildServer(t,
		plannerStep(contracts.AntigravityStepStatusDone, "Done."),
		finishStep(),
	)
	server.delivering = cascadeStatusIdle
	a.rpc = testAntigravityRPC(t, server.handle)
	t.Cleanup(func() { stopTestStreams(a) })
	child := workflowAgentForTurnEnd(t, a)
	assert.Equal(t, 0, receiveTestValue(t, server.attached))
	receiveTestValue(t, child.connected)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		workflowStep(contracts.AntigravityStepStatusDone, "workflow-call", "Verify", agentCard{ConversationID: "workflow-agent", Title: "Verify G01"}),
	}))
	a.Mu.Lock()
	done := child.streamDone
	a.Mu.Unlock()
	receiveTestValue(t, done)

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1}, []json.RawMessage{
		sendMessageStep(contracts.AntigravityStepStatusDone, "workflow-agent", "workflow-agent", messageCalled),
	}))
	assert.Equal(t, 2, receiveTestValue(t, server.attached), "the stream reopens after the steps that the agent already showed")
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.False(t, child.closed)
}

// revivalBoundary finds the first step that the message started from the end
// of the trajectory, so a long history costs no read.
func TestAntigravityRevivalBoundary(t *testing.T) {
	since, err := time.Parse(time.RFC3339Nano, messageCalled)
	require.NoError(t, err)
	old := func(text string) json.RawMessage {
		return stepCreatedAt(contracts.AntigravityStepStatusDone, text, beforeRevival)
	}
	revived := func(text string) json.RawMessage {
		return stepCreatedAt(contracts.AntigravityStepStatusDone, text, afterRevival)
	}
	for _, tc := range []struct {
		name     string
		steps    []json.RawMessage
		count    int
		boundary int
		offsets  []int
	}{
		{name: "an empty trajectory", count: 0, boundary: 0, offsets: nil},
		{name: "no step yet from the message", steps: []json.RawMessage{old("0"), old("1"), old("2")}, count: 3, boundary: 3, offsets: []int{2}},
		{name: "one step from the message", steps: []json.RawMessage{old("0"), old("1"), revived("2")}, count: 3, boundary: 2, offsets: []int{2, 1}},
		{name: "every step from the message", steps: []json.RawMessage{revived("0"), revived("1"), revived("2")}, count: 3, boundary: 0, offsets: []int{2, 1, 0}},
		{
			name:  "a step without a time counts as one from the message",
			steps: []json.RawMessage{old("0"), old("1"), stepCreatedAt(contracts.AntigravityStepStatusDone, "2", ""), revived("3")},
			count: 4, boundary: 2, offsets: []int{3, 2, 0},
		},
		{
			name:  "steps that the message started after the count was read",
			steps: []json.RawMessage{old("0"), old("1"), revived("2"), revived("3")},
			count: 2, boundary: 2, offsets: []int{1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := testAgent(t)
			server := newStoredChildServer(t, tc.steps...)
			a.rpc = testAntigravityRPC(t, server.handle)
			boundary, err := a.revivalBoundary(t.Context(), "stored-child", tc.count, since)
			require.NoError(t, err)
			assert.Equal(t, tc.boundary, boundary)
			_, offsets := server.reads()
			assert.Equal(t, tc.offsets, offsets)
		})
	}
}

func TestAntigravityMessageRecipient(t *testing.T) {
	called, err := time.Parse(time.RFC3339Nano, messageCalled)
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		raw       string
		recipient string
		createdAt time.Time
	}{
		{
			name:      "the resolved recipient of a finished step wins over the argument",
			raw:       string(sendMessageStep(contracts.AntigravityStepStatusDone, "Reviewer", "child-cascade", messageCalled)),
			recipient: "child-cascade", createdAt: called,
		},
		{
			name:      "a running step states the argument",
			raw:       string(sendMessageStep(contracts.AntigravityStepStatusRunning, "child-cascade", "", messageCalled)),
			recipient: "child-cascade", createdAt: called,
		},
		{
			name: "another tool addresses no cascade",
			raw: `{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"` + messageCalled +
				`","toolCall":{"name":"manage_subagents","argumentsJson":"{\"Recipient\":\"child-cascade\"}"}}}`,
		},
		{
			name: "a recipient that is no text addresses no cascade",
			raw: `{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"` + messageCalled +
				`","toolCall":{"name":"send_message","argumentsJson":"{\"Recipient\":7}"}},"generic":{"result":{"metadata":{"recipient":["child-cascade"]}}}}`,
			createdAt: called,
		},
		{
			name: "a step without a readable time states the recipient with no time",
			raw: `{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"createdAt":"yesterday",` +
				`"toolCall":{"name":"send_message","argumentsJson":"{\"Recipient\":\"child-cascade\"}"}}}`,
			recipient: "child-cascade",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, err := decodeStep(json.RawMessage(tc.raw))
			require.NoError(t, err)
			recipient, createdAt := step.messageRecipient()
			assert.Equal(t, tc.recipient, recipient)
			assert.True(t, tc.createdAt.Equal(createdAt), "created at %v, want %v", createdAt, tc.createdAt)
		})
	}
}
