package muse

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Muse 1.5.0 raises an approval of a child session on the approval plane of its parent:
// each frame states the session of the parent, and subagentOrigin states the child. A
// live probe under the local mock showed this shape for the approval/reviewing,
// approval/updated, approval/resolved, and escalation frames of a workflow child.
var museChildOrigin = map[string]any{"childRunId": "child-run", "childSessionId": "child-session", "subagentId": "native-child"}

// childApprovalFrame attributes a frame of the approval plane of the root to the child.
func childApprovalFrame(t *testing.T, frame []byte) []byte {
	t.Helper()
	return withJudgeFrameFields(t, frame, map[string]any{"subagentOrigin": museChildOrigin})
}

// museChildApprovalSession registers the child session of museChildOrigin with its own
// recording sink.
func museChildApprovalSession(a *Agent) *museControlPublicationSink {
	sink := &museControlPublicationSink{Sink: &agenttest.Sink{}}
	a.stateMu.Lock()
	a.sessions["child-session"] = &sessionState{sink: agent.NewProviderServices(sink), childID: "child-agent", parentSessionID: "session", subagentID: "native-child", items: make(map[string]*itemState), completed: make(map[string]turnCompletionState), log: newNativeLog("child-session"), childViewPrefix: childViewPrefixReady}
	a.stateMu.Unlock()
	return sink
}

// museUserResolution is the resolution of an approval of museJudge*Frame by the answer of
// a person.
func museUserResolution(t *testing.T, approvalID string) []byte {
	t.Helper()
	return withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeApprovedFrame, approvalID), map[string]any{"resolvedBy": "user"})
}

// A person answers the approval of a child in the tab of that child, beside its tool
// call. The answer still decides the approval on the plane of the parent, which owns it.
func TestMuseShowsTheApprovalOfAChildInTheTabOfTheChild(t *testing.T) {
	t.Parallel()
	a, rootSink := museControlPublicationAgent(t)
	childSink := museChildApprovalSession(a)
	requested := childApprovalFrame(t, withJudgeFrameFields(t, []byte(museJudgeEscalatedFrame), map[string]any{"judgeEscalated": false}))
	a.HandleOutput(requested)
	assert.Empty(t, rootSink.requests, "the tab of the parent shows no approval of the child")
	require.Len(t, childSink.requests, 1)
	request := childSink.requests[0]
	key := testApprovalKey("session", museJudgeEscalatedID, 0)
	assert.Equal(t, key, request.RequestID)
	assert.Equal(t, "child-session", request.AgentSessionID)
	assert.Equal(t, museJudgeEscalatedID, request.SpanID, "the banner joins the tool call of the child")
	assert.JSONEq(t, string(requested), string(request.Payload))

	result := agenttest.ResolveAnswer(museProvider{}, request.Payload, key, agent.ControlAnswer{Content: approvalAnswer(key)})
	require.False(t, result.Withhold)
	var decide struct {
		Method string `json:"method"`
		Params struct {
			SessionID  string `json:"sessionId"`
			ApprovalID string `json:"approvalId"`
		} `json:"params"`
	}
	require.NoError(t, json.Unmarshal(result.Content, &decide))
	assert.Equal(t, methodApprovalDecide, decide.Method)
	assert.Equal(t, "session", decide.Params.SessionID, "the plane of the parent owns the approval")
	assert.Equal(t, museJudgeEscalatedID, decide.Params.ApprovalID)

	resolved := childApprovalFrame(t, museUserResolution(t, museJudgeEscalatedID))
	a.HandleOutput(resolved)
	assert.Equal(t, []string{key}, childSink.canceled)
	assert.Empty(t, rootSink.canceled)
	assert.Empty(t, a.sessions["child-session"].controls)
	assert.Empty(t, a.sessions["session"].controls)
	settlements := childSink.PersistedNotifications()
	require.Len(t, settlements, 1, "the transcript of the child records the answer")
	assert.JSONEq(t, string(resolved), string(settlements[0].Content))
	assert.Equal(t, "child-session", settlements[0].AgentSessionID)
	assert.Empty(t, rootSink.PersistedNotifications())
}

// The answer of a person in the tab of a child reaches Muse on the plane of the parent,
// and the child holds the control while Muse decides.
func TestMuseSendsTheAnswerToTheApprovalOfAChild(t *testing.T) {
	t.Parallel()
	a, _ := museControlPublicationAgent(t)
	childSink := museChildApprovalSession(a)
	var decided []json.RawMessage
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		var params struct {
			CommandID string `json:"commandId"`
		}
		if err := json.Unmarshal(raw, &params); err != nil {
			t.Error(err)
		}
		if method == methodApprovalDecide {
			decided = append(decided, raw)
		}
		encoded, _ := json.Marshal(map[string]string{"commandId": params.CommandID, "status": "accepted"})
		return agenttest.RPCReply{Result: encoded}
	}})
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, []byte(museJudgeEscalatedFrame), map[string]any{"judgeEscalated": false})))
	require.Len(t, childSink.requests, 1)
	key := testApprovalKey("session", museJudgeEscalatedID, 0)
	answer := agenttest.ResolveAnswer(museProvider{}, childSink.requests[0].Payload, key, agent.ControlAnswer{Content: approvalAnswer(key)})
	require.False(t, answer.Withhold)
	require.NoError(t, a.SendRawInput(agent.RawInput{Data: answer.Content}))
	require.Len(t, decided, 1)
	var params struct {
		SessionID  string `json:"sessionId"`
		ApprovalID string `json:"approvalId"`
		ChoiceID   string `json:"choiceId"`
	}
	require.NoError(t, json.Unmarshal(decided[0], &params))
	assert.Equal(t, "session", params.SessionID)
	assert.Equal(t, museJudgeEscalatedID, params.ApprovalID)
	assert.Equal(t, "allow_once", params.ChoiceID)
	assert.True(t, a.sessions["child-session"].controls[museJudgeEscalatedID].responding)
}

// The next stage of the approval of a child replaces its banner in the tab of the child.
func TestMuseShowsTheNextStageOfAChildApprovalInTheTabOfTheChild(t *testing.T) {
	t.Parallel()
	a, rootSink := museControlPublicationAgent(t)
	childSink := museChildApprovalSession(a)
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, []byte(museJudgeEscalatedFrame), map[string]any{"judgeEscalated": false})))
	updated := childApprovalFrame(t, withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeReviewCompletedFrame, museJudgeEscalatedID), map[string]any{
		"change":               map[string]any{"kind": "stageResolved", "choiceId": "allow_once", "decision": "approved"},
		"currentRequirementId": map[string]any{"approvalId": museJudgeEscalatedID, "sourceIndex": 1},
	}))
	a.HandleOutput(updated)
	assert.Empty(t, rootSink.requests)
	require.Len(t, childSink.requests, 2)
	assert.Equal(t, testApprovalKey("session", museJudgeEscalatedID, 1), childSink.requests[1].RequestID)
	assert.Equal(t, []string{testApprovalKey("session", museJudgeEscalatedID, 0)}, childSink.canceled)
}

// The review model of a child escalates an approval. Its row and its banner both join
// the tab of the child.
func TestMuseShowsTheEscalationOfAChildInTheTabOfTheChild(t *testing.T) {
	t.Parallel()
	a, rootSink := museControlPublicationAgent(t)
	childSink := museChildApprovalSession(a)
	a.HandleOutput(childApprovalFrame(t, rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeEscalatedID)))
	a.HandleOutput(childApprovalFrame(t, rewriteJudgeFrame(t, museJudgeReviewStartedFrame, museJudgeEscalatedID)))
	a.HandleOutput(childApprovalFrame(t, rewriteJudgeFrame(t, museJudgeReviewCompletedFrame, museJudgeEscalatedID)))
	assert.Empty(t, childSink.requests, "no person answers a review in progress")
	a.HandleOutput(childApprovalFrame(t, []byte(museJudgeEscalatedRequestRPC)))
	a.HandleOutput(childApprovalFrame(t, []byte(museJudgeEscalatedFrame)))
	assert.Empty(t, rootSink.requests)
	require.Len(t, childSink.requests, 1)
	prompt := (museProvider{}).ReadControlRequest(agent.ControlRequestInput{Payload: childSink.requests[0].Payload})
	assert.Equal(t, "The probe asks for a escalate verdict.", prompt.GetPermission().GetReason())
	require.Len(t, verdictRows(t, childSink.Sink), 1)
	assert.Empty(t, verdictRows(t, rootSink.Sink))

	a.HandleOutput(childApprovalFrame(t, museUserResolution(t, museJudgeEscalatedID)))
	assert.Equal(t, []string{testApprovalKey("session", museJudgeEscalatedID, 0)}, childSink.canceled)
	assert.Empty(t, a.sessions["child-session"].judgeReviews)
	assert.Empty(t, a.sessions["session"].judgeReviews)
	assert.Len(t, verdictRows(t, childSink.Sink), 1, "the answer of a person is no verdict of the model")
}

// An approval of a child that the Worker does not know yet stays with the parent until
// it resolves, even when the child becomes known meanwhile. Its banner, its next stage,
// and its resolution then reach the same tab.
func TestMuseKeepsTheApprovalOfAnUnknownChildWithTheParent(t *testing.T) {
	t.Parallel()
	a, rootSink := museControlPublicationAgent(t)
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, []byte(museJudgeEscalatedFrame), map[string]any{"judgeEscalated": false})))
	require.Len(t, rootSink.requests, 1)
	assert.Equal(t, "session", rootSink.requests[0].AgentSessionID)
	childSink := museChildApprovalSession(a)
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeReviewCompletedFrame, museJudgeEscalatedID), map[string]any{
		"change":               map[string]any{"kind": "stageResolved", "choiceId": "allow_once", "decision": "approved"},
		"currentRequirementId": map[string]any{"approvalId": museJudgeEscalatedID, "sourceIndex": 1},
	})))
	require.Len(t, rootSink.requests, 2)
	a.HandleOutput(childApprovalFrame(t, museUserResolution(t, museJudgeEscalatedID)))
	assert.Empty(t, childSink.requests)
	assert.Equal(t, []string{testApprovalKey("session", museJudgeEscalatedID, 0), testApprovalKey("session", museJudgeEscalatedID, 1)}, rootSink.canceled)
	assert.Empty(t, a.sessions["session"].controls)

	// The next approval of that child joins its tab.
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeEscalatedFrame, "next-approval"), map[string]any{"judgeEscalated": false})))
	require.Len(t, childSink.requests, 1)
	assert.Equal(t, "child-session", childSink.requests[0].AgentSessionID)
}

// A child that retires takes its approvals along. A later frame of the same approval
// then reaches the parent, where a person can still answer it.
func TestMuseShowsTheApprovalOfARetiredChildWithTheParent(t *testing.T) {
	t.Parallel()
	a, rootSink := museControlPublicationAgent(t)
	childSink := museChildApprovalSession(a)
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, []byte(museJudgeEscalatedFrame), map[string]any{"judgeEscalated": false})))
	require.Len(t, childSink.requests, 1)
	a.stateMu.Lock()
	a.sessions["child-session"].retired = true
	a.stateMu.Unlock()
	a.HandleOutput(childApprovalFrame(t, withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeReviewCompletedFrame, museJudgeEscalatedID), map[string]any{
		"change":               map[string]any{"kind": "stageResolved", "choiceId": "allow_once", "decision": "approved"},
		"currentRequirementId": map[string]any{"approvalId": museJudgeEscalatedID, "sourceIndex": 1},
	})))
	require.Len(t, rootSink.requests, 1)
	assert.Equal(t, "session", rootSink.requests[0].AgentSessionID)
}

// The bypass of the root answers no approval of a child, as for a child that raises the
// approval in its own session (TestRootBypassKeepsChildRequirementsManual).
func TestRootBypassKeepsAChildRequirementOnThePlaneOfTheParentManual(t *testing.T) {
	a, _ := testAgent(t)
	rootSink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(rootSink)
	a.sessions["session"].sink = a.sink
	childSink := &agenttest.ControlSink{}
	a.sessions["child-session"] = &sessionState{childID: "child-agent", parentSessionID: "session", sink: agent.NewProviderServices(childSink), items: make(map[string]*itemState), completed: make(map[string]turnCompletionState)}
	a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModeAllowAll
	a.HandleOutput(childApprovalFrame(t, nativePermissionRequest(t, "child-approval", 0)))
	a.viewWork.CloseAndWait()
	assert.Equal(t, 0, rootSink.PublishedControlCount())
	assert.Equal(t, 1, childSink.PublishedControlCount())
	assert.True(t, a.approvalWork.Idle())
	assert.Empty(t, childSink.CanceledControls())
}
