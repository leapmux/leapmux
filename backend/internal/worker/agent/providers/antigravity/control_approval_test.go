package antigravity

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unreadablePermission is a permission whose resource LeapMux cannot read.
// Only Bypass answers it without the user.
const unreadablePermission = `{"permission":{"resource":"a resource that is not an object","actionDescription":"Approve the unreadable resource"}}`

// requestedPermission is the interaction of a step that asks for the
// permission to do the action on the target.
func requestedPermission(action, target string) json.RawMessage {
	// A map of strings always marshals.
	raw, _ := json.Marshal(map[string]any{"permission": map[string]any{"resource": map[string]any{"action": action, "target": target}}})
	return raw
}

func seedApprovalControl(t *testing.T, a *Agent, index int, action, target string) *antigravityControl {
	t.Helper()
	return seedControl(t, a, index, requestedPermission(action, target))
}

// seedControl installs the control of a step at index that waits for an
// answer to the interaction.
func seedControl(t *testing.T, a *Agent, index int, interaction json.RawMessage) *antigravityControl {
	t.Helper()
	raw := waitingStep(string(interaction), 0)
	step, err := decodeStep(raw)
	require.NoError(t, err)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	control, err := newInteractionControl(a.root.id, a.root.trajectoryID, index, step, step.Metadata.ToolCall.ID)
	require.NoError(t, err)
	a.root.controls[index] = control
	a.root.steps[index] = &stepState{status: contracts.AntigravityStepStatusWaiting, raw: raw}
	return control
}

func waitForApprovalWork(t *testing.T, a *Agent) {
	t.Helper()
	require.Eventually(t, a.approvalWork.Idle, 30*time.Second, 5*time.Millisecond)
}

func approvedNotificationCount(sink *interactionPublicationSink) int {
	count := 0
	for _, notification := range sink.Notifications() {
		if notification[contracts.NotificationFieldType] == contracts.NotificationTypePendingRequestsApproved {
			count++
		}
	}
	return count
}

func TestAntigravityAutomaticApprovalUncertaintyPublishesAndContinues(t *testing.T) {
	a, sink := publicationTestAgent(t, nil)
	seedApprovalControl(t, a, 0, contracts.AntigravityPermissionActionCommand, "first command")
	seedApprovalControl(t, a, 1, contracts.AntigravityPermissionActionCommand, "second command")
	var requests atomic.Int32
	var failedIndex atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Interaction struct {
				StepIndex int `json:"stepIndex"`
			} `json:"interaction"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		if requests.Add(1) == 1 {
			failedIndex.Store(int32(request.Interaction.StepIndex))
			w.Header().Set("Content-Length", "5")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeBypass})
	waitForApprovalWork(t, a)
	assert.Equal(t, int32(2), requests.Load())
	require.Equal(t, 1, sink.PublishedControlCount())
	assert.True(t, sink.LastPublishedControl().AutomaticAnswerFailed)
	var published struct {
		StepIndex int `json:"stepIndex"`
	}
	require.NoError(t, json.Unmarshal(sink.LastPublishedControl().Payload, &published))
	assert.Equal(t, int(failedIndex.Load()), published.StepIndex)
	assert.Zero(t, approvedNotificationCount(sink))
	require.Len(t, sink.Notifications(), 1)
	assert.Equal(t, contracts.NotificationTypeAgentError, sink.Notifications()[0][contracts.NotificationFieldType])
	a.queuePermissionApprovals()
	waitForApprovalWork(t, a)
	assert.Equal(t, int32(2), requests.Load(), "uncertain approval must not be sent automatically again")
	assert.Equal(t, 1, sink.PublishedControlCount())
}

func TestAntigravityAutomaticApprovalChecksRefusalFreshness(t *testing.T) {
	for _, mutation := range []string{"pending", "retired", "replaced"} {
		t.Run(mutation, func(t *testing.T) {
			a, sink := publicationTestAgent(t, nil)
			original := seedApprovalControl(t, a, 0, contracts.AntigravityPermissionActionWriteFile, filepath.Join(a.workspaces[0], "original.txt"))
			entered := make(chan struct{}, 1)
			release, unblock := newTestGate(t)
			var requests atomic.Int32
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				entered <- struct{}{}
				<-release
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("input not registered"))
			})
			a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeAcceptEdits})
			receiveTestValue(t, entered)
			var replacement *antigravityControl
			if mutation != "pending" {
				a.withdrawInteraction(a.root, 0)
				if mutation == "replaced" {
					// Accept-edits leaves a command to the user.
					replacement = seedApprovalControl(t, a, 0, contracts.AntigravityPermissionActionCommand, "replacement command")
				}
			}
			unblock()
			waitForApprovalWork(t, a)
			assert.Equal(t, int32(1), requests.Load())
			assert.Zero(t, approvedNotificationCount(sink))
			switch mutation {
			case "pending":
				require.Equal(t, 1, sink.PublishedControlCount())
				assert.Equal(t, original.instanceID, sink.LastPublishedControl().InstanceID)
			case "replaced":
				require.Equal(t, 1, sink.PublishedControlCount())
				assert.Equal(t, replacement.instanceID, sink.LastPublishedControl().InstanceID)
			default:
				assert.Zero(t, sink.PublishedControlCount())
			}
		})
	}
}

// A switch to a permission mode applies that mode's policy to each pending
// permission: it answers the permissions that the mode allows, and publishes
// the rest for the user.
func TestAntigravityPermissionModeChangesReuseApprovalPolicy(t *testing.T) {
	// A workflow script outside a trusted workspace asks for this.
	unsandboxed := requestedPermission("unsandboxed", "print('workflow')")
	for _, scenario := range []struct {
		name        string
		interaction func(workspace string) json.RawMessage
		mode        string
		answered    bool
	}{
		{
			name: "bypass answers a command",
			interaction: func(string) json.RawMessage {
				return requestedPermission(contracts.AntigravityPermissionActionCommand, "echo marker")
			},
			mode: contracts.AntigravityModeBypass, answered: true,
		},
		{
			name:        "bypass answers an unsandboxed run",
			interaction: func(string) json.RawMessage { return unsandboxed },
			mode:        contracts.AntigravityModeBypass, answered: true,
		},
		{
			name: "bypass answers an action that LeapMux has no title for",
			interaction: func(string) json.RawMessage {
				return requestedPermission("download_url", "https://example.com/archive.zip")
			},
			mode: contracts.AntigravityModeBypass, answered: true,
		},
		{
			name:        "bypass answers a permission with no action",
			interaction: func(string) json.RawMessage { return json.RawMessage(`{"permission":{"resource":{}}}`) },
			mode:        contracts.AntigravityModeBypass, answered: true,
		},
		{
			name:        "bypass answers a permission whose resource LeapMux cannot read",
			interaction: func(string) json.RawMessage { return json.RawMessage(unreadablePermission) },
			mode:        contracts.AntigravityModeBypass, answered: true,
		},
		{
			name: "bypass answers a permission whose target has another shape",
			interaction: func(string) json.RawMessage {
				return json.RawMessage(`{"permission":{"resource":{"action":"command","target":{"commandLine":"ls"}}}}`)
			},
			mode: contracts.AntigravityModeBypass, answered: true,
		},
		{
			name:        "accept-edits leaves a permission whose resource LeapMux cannot read to the user",
			interaction: func(string) json.RawMessage { return json.RawMessage(unreadablePermission) },
			mode:        contracts.AntigravityModeAcceptEdits,
		},
		{
			name: "accept-edits answers a write inside the workspace",
			interaction: func(workspace string) json.RawMessage {
				return requestedPermission(contracts.AntigravityPermissionActionWriteFile, filepath.Join(workspace, "new.txt"))
			},
			mode: contracts.AntigravityModeAcceptEdits, answered: true,
		},
		{
			name: "accept-edits leaves a write outside the workspace to the user",
			interaction: func(workspace string) json.RawMessage {
				return requestedPermission(contracts.AntigravityPermissionActionWriteFile, filepath.Join(filepath.Dir(workspace), "outside.txt"))
			},
			mode: contracts.AntigravityModeAcceptEdits,
		},
		{
			name:        "accept-edits leaves an unsandboxed run to the user",
			interaction: func(string) json.RawMessage { return unsandboxed },
			mode:        contracts.AntigravityModeAcceptEdits,
		},
		{
			name:        "default leaves an unsandboxed run to the user",
			interaction: func(string) json.RawMessage { return unsandboxed },
			mode:        contracts.AntigravityModeDefault,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, sink := publicationTestAgent(t, nil)
			seedControl(t, a, 0, scenario.interaction(a.workspaces[0]))
			var requests atomic.Int32
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte(`{}`))
			})
			a.UpdateSettings(optionmap.Map{"permissionMode": scenario.mode})
			waitForApprovalWork(t, a)
			if scenario.answered {
				assert.Equal(t, int32(1), requests.Load())
				assert.Zero(t, sink.PublishedControlCount())
			} else {
				assert.Zero(t, requests.Load())
				assert.Equal(t, 1, sink.PublishedControlCount())
			}
		})
	}
}

// The automatic approval policy reads the interaction that the step requests
// now. A permission that the step replaced with a question answers nothing,
// so a switch to Bypass sends no permission answer to the question.
func TestAntigravityPermissionModeChangeReadsTheCurrentInteraction(t *testing.T) {
	a, sink := publicationTestAgent(t, nil)
	rpc, server := newRecordedLanguageServer(t)
	a.Mu.Lock()
	a.rpc = rpc
	a.Mu.Unlock()
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{waitingInteractionStep("permission")}))
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{waitingInteractionStep("question")}))
	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeBypass})
	waitForApprovalWork(t, a)
	assert.Empty(t, server.answered(), "no permission answer reaches a step that asks a question")
	require.Equal(t, 2, sink.PublishedControlCount())
	assert.NotNil(t, agenttest.ControlPromptOf(antigravityProvider{}, sink.LastPublishedControl().Payload).GetQuestion())
}

// An automatic approval claims the interaction that it answers, not the
// step. The language server keeps each answered interaction of a step in
// `completedInteractions`, and the step can then request another one. The
// policy answers that one too, even when it repeats the first, and it does
// not answer a repeated frame of an interaction that it answered.
func TestAntigravityAutomaticApprovalAnswersEachInteractionOfAStep(t *testing.T) {
	a, sink := publicationTestAgent(t, nil)
	rpc, server := newRecordedLanguageServer(t)
	a.Mu.Lock()
	a.rpc = rpc
	a.mode = contracts.AntigravityModeBypass
	a.Mu.Unlock()
	first := waitingStep(`{"permission":{"resource":{"action":"command","target":"echo first"}}}`, 0)
	second := `{"permission":{"resource":{"action":"command","target":"echo second"}}}`
	for _, tc := range []struct {
		step    json.RawMessage
		answers int
	}{
		{step: first, answers: 1},
		{step: first, answers: 1},
		{step: waitingStep(second, 1), answers: 2},
		{step: waitingStep(second, 2), answers: 3},
	} {
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{tc.step}))
		waitForApprovalWork(t, a)
		require.Len(t, server.answered(), tc.answers)
	}
	for _, answer := range server.answered() {
		assert.JSONEq(t, `{"trajectoryId":"trajectory","stepIndex":0,"permission":{"allow":true,"scope":"PERMISSION_SCOPE_ONCE"}}`, string(answer))
	}
	assert.Zero(t, sink.PublishedControlCount())
}

// Hold a manual publication while the step replaces the permission selected
// for automatic approval. The policy must leave the new question to the user.
func TestAntigravityAutomaticApprovalDropsAReplacedInteraction(t *testing.T) {
	a, sink := publicationTestAgent(t, nil)
	rpc, server := newRecordedLanguageServer(t)
	a.Mu.Lock()
	a.rpc = rpc
	a.Mu.Unlock()
	sink.fail.Store(true)
	// Accept-edits answers the write inside the workspace and leaves the
	// command to the user.
	approvable := waitingStep(string(requestedPermission(contracts.AntigravityPermissionActionWriteFile, filepath.Join(a.workspaces[0], "approved.txt"))), 0)
	manual := waitingStep(string(requestedPermission(contracts.AntigravityPermissionActionCommand, "echo manual")), 0)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{approvable, manual}))
	require.Zero(t, sink.PublishedControlCount(), "both publications wait in the output queue")
	a.Mu.Lock()
	approved := a.root.controls[0]
	a.Mu.Unlock()
	require.NotNil(t, approved)
	sink.fail.Store(false)
	sink.entered = make(chan struct{}, 8)
	var unblock func()
	sink.release, unblock = newTestGate(t)

	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeAcceptEdits})
	receiveTestValue(t, sink.entered)
	a.Mu.Lock()
	claimed := approved.approvalClaimed
	a.Mu.Unlock()
	require.False(t, claimed, "the approval waits for the manual publication before claiming the permission")
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{waitingInteractionStep("question")}))
	unblock()
	waitForApprovalWork(t, a)

	assert.Empty(t, server.answered(), "the approval of the replaced permission reaches no interaction")
	assert.Zero(t, approvedNotificationCount(sink))
	a.Mu.Lock()
	current := a.root.controls[0]
	a.Mu.Unlock()
	require.NotNil(t, current)
	assert.NotEqual(t, approved.instanceID, current.instanceID)
	var published []string
	for _, request := range sink.PublishedControls() {
		published = append(published, request.InstanceID)
	}
	assert.Contains(t, published, current.instanceID, "the user sees the question that replaced the permission")
}

func TestAntigravityPermissionModeRevokesUnclaimedApprovals(t *testing.T) {
	a, sink := publicationTestAgent(t, nil)
	seedApprovalControl(t, a, 0, contracts.AntigravityPermissionActionCommand, "first command")
	seedApprovalControl(t, a, 1, contracts.AntigravityPermissionActionCommand, "second command")
	entered := make(chan int, 2)
	release, unblock := newTestGate(t)
	var requests atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Interaction struct {
				StepIndex int `json:"stepIndex"`
			} `json:"interaction"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		if requests.Add(1) == 1 {
			entered <- request.Interaction.StepIndex
			<-release
		}
		_, _ = w.Write([]byte(`{}`))
	})
	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeBypass})
	claimed := receiveTestValue(t, entered)
	a.UpdateSettings(optionmap.Map{"permissionMode": contracts.AntigravityModeDefault})
	unblock()
	waitForApprovalWork(t, a)
	assert.Equal(t, int32(1), requests.Load())
	require.Equal(t, 1, sink.PublishedControlCount())
	var manual struct {
		StepIndex int `json:"stepIndex"`
	}
	require.NoError(t, json.Unmarshal(sink.LastPublishedControl().Payload, &manual))
	assert.NotEqual(t, claimed, manual.StepIndex)
	a.queuePermissionApprovals()
	waitForApprovalWork(t, a)
	assert.Equal(t, int32(1), requests.Load())
	assert.Equal(t, 1, sink.PublishedControlCount())
}

func TestAntigravityDowngradeBeforeApprovalDispatch(t *testing.T) {
	a, sink := publicationTestAgent(t, nil)
	// Accept-edits answers the first, a write inside the workspace, and leaves
	// the second, a command, to the user.
	first := seedApprovalControl(t, a, 0, contracts.AntigravityPermissionActionWriteFile, filepath.Join(a.workspaces[0], "first.txt"))
	second := seedApprovalControl(t, a, 1, contracts.AntigravityPermissionActionCommand, "command")
	sink.entered = make(chan struct{}, 2)
	var unblock func()
	sink.release, unblock = newTestGate(t)
	var sent atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		_, _ = w.Write([]byte(`{}`))
	})
	a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: contracts.AntigravityModeAcceptEdits})
	receiveTestValue(t, sink.entered)
	a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: contracts.AntigravityModeDefault})
	unblock()
	waitForApprovalWork(t, a)
	assert.Zero(t, sent.Load())
	assert.Equal(t, 2, sink.PublishedControlCount())
	assert.Equal(t, first.instanceID, sink.active[first.requestID])
	assert.Equal(t, second.instanceID, sink.active[second.requestID])
}
