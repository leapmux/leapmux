package muse

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// More frames that Muse Code 1.5.0 (1.5.0-R11039.1) sent to the live probe of
// permission_profile_test.go: the refusal of a shell command by the model of
// :auto-review, and the JSON-RPC request of the escalated approval, which Muse sends
// beside its approval/requested notification.
const (
	museJudgeRefusedFrame        = `{"emittedAtMs":1797500501182,"jsonrpc":"2.0","method":"approval/resolved","params":{"approvalId":"01a28360-fc41-7563-a98f-efbbd05b5510","decidedAt":"2026-12-17T09:41:41.169847Z","decision":"abort","itemId":"01a28360-fc41-7563-a98f-efbbd05b5510","policyResult":"deny","resolvedBy":"llmJudge","sessionId":"session","sourceRange":{"first":{"id":"01a28360-fcb1-7441-a907-75853deb9d79","sequence":52},"last":{"id":"01a28360-fcb1-7441-a907-75853deb9d79","sequence":52},"stream":{"id":"session","kind":"session"}},"stageEvidence":[{"argv":["echo","hi"],"position":1,"requirementId":{"approvalId":"01a28360-fc41-7563-a98f-efbbd05b5510","sourceIndex":0},"resolution":{"kind":"unresolved"},"totalStages":2},{"argv":["echo","DONE-refuse"],"position":2,"requirementId":{"approvalId":"01a28360-fc41-7563-a98f-efbbd05b5510","sourceIndex":1},"resolution":{"kind":"knownSafe"},"totalStages":2}],"turnId":"01a28360-fb23-7f07-b7b0-0afbbd0e9ab5","viewCursor":"v14:session:13"}}`
	museJudgeEscalatedRequestRPC = `{"id":1,"jsonrpc":"2.0","method":"approval/request","params":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","availableChoices":[{"choiceId":"allow_once","decision":"approved","label":"Allow once","scope":"once"},{"acceptsFeedback":true,"choiceId":"abort","decision":"abort","label":"Reject","scope":"once"}],"currentRequirementId":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","sourceIndex":0},"itemId":"01a28361-13de-7af0-a1c0-479c9087311a","judgeEscalated":true,"protectedWrite":false,"rawArgs":"{\"command\":\"echo hi > escalate.txt && echo DONE-escalate\",\"description\":\"Run the scripted command.\"}","reviewerReason":"The probe asks for a escalate verdict.","sessionId":"session","sourceRange":{"first":{"id":"01a28361-1470-7ec3-9e2e-193b2ad6e7c4","sequence":101},"last":{"id":"01a28361-1470-7ec3-9e2e-193b2ad6e7c4","sequence":101},"stream":{"id":"session","kind":"session"}},"subject":{"command":"echo hi > escalate.txt && echo DONE-escalate","kind":"shell","stages":[{"argv":["echo","hi"],"argvComplete":false,"position":1,"requirementId":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","sourceIndex":0},"resolution":{"kind":"unresolved"},"totalStages":2},{"argv":["echo","DONE-escalate"],"argvComplete":true,"position":2,"requirementId":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","sourceIndex":1},"resolution":{"kind":"knownSafe"},"suggestedPrefix":{"argvPrefix":["echo"],"label":"Always allow in this workspace: echo ..."},"totalStages":2}],"workspaceRoot":"/probe/repo"},"taskId":"01a28361-13de-7af0-a1c0-479c9087311a","toolCallId":"call-escalate","toolName":"bash","turnId":"01a28361-1319-76a8-a4fd-fbb6baf96b35","viewCursor":"v14:session:30"}}`
	museJudgeRefusedID           = "01a28360-fc41-7563-a98f-efbbd05b5510"
	museJudgeApprovedID          = "01a2835f-ccac-7243-b7e0-619bdbbe1869"
	museJudgeEscalatedID         = "01a28361-13de-7af0-a1c0-479c9087311a"
)

// verdictRows returns the rows of sink that hold a verdict of the review model: each
// row that the Worker marked with the review that the verdict ends.
func verdictRows(t *testing.T, sink *agenttest.Sink) []agenttest.Message {
	t.Helper()
	var rows []agenttest.Message
	for _, message := range sink.Messages() {
		if _, ok := judgeReviewOfRow(t, message); ok {
			rows = append(rows, message)
		}
	}
	return rows
}

// judgeReviewOfRow reads the review that the Worker carried into a verdict row.
func judgeReviewOfRow(t *testing.T, message agenttest.Message) (map[string]json.RawMessage, bool) {
	t.Helper()
	if len(message.SupplementalContent) == 0 {
		return nil, false
	}
	var supplement map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(message.SupplementalContent, &supplement))
	raw, ok := supplement[contracts.MuseSupplementFieldReview]
	if !ok {
		return nil, false
	}
	var review map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &review))
	return review, true
}

// frameSubject returns the subject of a native approval frame.
func frameSubject(t *testing.T, frame []byte) string {
	t.Helper()
	var decoded struct {
		Params struct {
			Subject json.RawMessage `json:"subject"`
		} `json:"params"`
	}
	require.NoError(t, json.Unmarshal(frame, &decoded))
	require.NotEmpty(t, decoded.Params.Subject)
	return string(decoded.Params.Subject)
}

// withJudgeFrameFields sets params fields of a native approval frame.
func withJudgeFrameFields(t *testing.T, frame []byte, fields map[string]any) []byte {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(frame, &decoded))
	params := decoded["params"].(map[string]any)
	for key, value := range fields {
		params[key] = value
	}
	raw, err := json.Marshal(decoded)
	require.NoError(t, err)
	return raw
}

// The model approves a command. No banner shows, and one row records the verdict with
// the command that the review frames stated and the verdict frame omits.
func TestMuseRecordsTheApprovalOfTheReviewModel(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	for _, frame := range []string{museJudgeReviewingFrame, museJudgeReviewStartedFrame, museJudgeReviewCompletedFrame, museJudgeApprovedFrame} {
		a.HandleOutput([]byte(frame))
	}
	assert.Empty(t, sink.requests)
	rows := verdictRows(t, sink.Sink)
	require.Len(t, rows, 1)
	assert.JSONEq(t, museJudgeApprovedFrame, string(rows[0].Content))
	assert.Equal(t, "session", rows[0].AgentSessionID)
	review, _ := judgeReviewOfRow(t, rows[0])
	assert.JSONEq(t, frameSubject(t, []byte(museJudgeReviewingFrame)), string(review["subject"]))
	assert.Empty(t, a.sessions["session"].judgeReviews)
}

// The model refuses a command. One row records the refusal with the command.
func TestMuseRecordsTheRefusalOfTheReviewModel(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	reviewing := rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeRefusedID)
	a.HandleOutput(reviewing)
	a.HandleOutput(rewriteJudgeFrame(t, museJudgeReviewStartedFrame, museJudgeRefusedID))
	a.HandleOutput(rewriteJudgeFrame(t, museJudgeReviewCompletedFrame, museJudgeRefusedID))
	a.HandleOutput([]byte(museJudgeRefusedFrame))
	assert.Empty(t, sink.requests)
	rows := verdictRows(t, sink.Sink)
	require.Len(t, rows, 1)
	assert.JSONEq(t, museJudgeRefusedFrame, string(rows[0].Content))
	review, _ := judgeReviewOfRow(t, rows[0])
	assert.JSONEq(t, frameSubject(t, reviewing), string(review["subject"]))
	assert.Empty(t, a.sessions["session"].judgeReviews)
}

// The model escalates a command to a person. One row records the escalation before the
// banner asks that person, although Muse states the escalation in a JSON-RPC request and
// again in a notification. The answer of the person records no second verdict.
func TestMuseRecordsTheEscalationOfTheReviewModelOnce(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	reviewing := rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeEscalatedID)
	a.HandleOutput(reviewing)
	a.HandleOutput(rewriteJudgeFrame(t, museJudgeReviewStartedFrame, museJudgeEscalatedID))
	a.HandleOutput([]byte(museJudgeEscalatedRequestRPC))
	a.HandleOutput([]byte(museJudgeEscalatedFrame))
	require.Len(t, sink.requests, 1, "the person still answers the escalated approval")
	rows := verdictRows(t, sink.Sink)
	require.Len(t, rows, 1)
	assert.JSONEq(t, museJudgeEscalatedRequestRPC, string(rows[0].Content))
	review, _ := judgeReviewOfRow(t, rows[0])
	assert.JSONEq(t, frameSubject(t, reviewing), string(review["subject"]))

	// The person answers; Muse resolves the approval by the user.
	answered := withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeApprovedFrame, museJudgeEscalatedID), map[string]any{"resolvedBy": "user"})
	a.HandleOutput(answered)
	assert.Len(t, verdictRows(t, sink.Sink), 1, "a decision of a person is no verdict of the model")
	assert.Empty(t, a.sessions["session"].judgeReviews)
}

// An update of an escalated approval reaches the person, as the update of any other
// approval does.
func TestMuseShowsTheUpdateOfAnEscalatedApproval(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	a.HandleOutput(rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeEscalatedID))
	a.HandleOutput([]byte(museJudgeEscalatedFrame))
	require.Len(t, sink.requests, 1)
	updated := withJudgeFrameFields(t, rewriteJudgeFrame(t, museJudgeReviewCompletedFrame, museJudgeEscalatedID), map[string]any{
		"change":               map[string]any{"kind": "stageResolved", "choiceId": "allow_once", "decision": "approved"},
		"currentRequirementId": map[string]any{"approvalId": museJudgeEscalatedID, "sourceIndex": 1},
	})
	a.HandleOutput(updated)
	assert.Len(t, sink.requests, 2)
}

// A Worker that missed the start of a review, as after a restart, still records the
// verdict with what the frames hold, and shows no banner for the review in progress.
func TestMuseRecordsAVerdictWhoseReviewTheWorkerMissed(t *testing.T) {
	t.Parallel()
	t.Run("only the verdict", func(t *testing.T) {
		t.Parallel()
		a, sink := museControlPublicationAgent(t)
		a.HandleOutput([]byte(museJudgeApprovedFrame))
		rows := verdictRows(t, sink.Sink)
		require.Len(t, rows, 1)
		assert.JSONEq(t, museJudgeApprovedFrame, string(rows[0].Content))
		review, _ := judgeReviewOfRow(t, rows[0])
		assert.Empty(t, review, "no review frame stated the subject")
		assert.Empty(t, a.sessions["session"].judgeReviews)
	})
	t.Run("the progress of the review", func(t *testing.T) {
		t.Parallel()
		a, sink := museControlPublicationAgent(t)
		a.HandleOutput([]byte(museJudgeReviewStartedFrame))
		a.HandleOutput([]byte(museJudgeReviewCompletedFrame))
		assert.Empty(t, sink.requests, "no person answers a review in progress")
		a.HandleOutput([]byte(museJudgeApprovedFrame))
		rows := verdictRows(t, sink.Sink)
		require.Len(t, rows, 1)
		review, _ := judgeReviewOfRow(t, rows[0])
		assert.JSONEq(t, frameSubject(t, []byte(museJudgeReviewStartedFrame)), string(review["subject"]))
	})
	t.Run("only the escalation", func(t *testing.T) {
		t.Parallel()
		a, sink := museControlPublicationAgent(t)
		a.HandleOutput([]byte(museJudgeEscalatedFrame))
		require.Len(t, sink.requests, 1)
		rows := verdictRows(t, sink.Sink)
		require.Len(t, rows, 1)
		assert.JSONEq(t, museJudgeEscalatedFrame, string(rows[0].Content))
		review, _ := judgeReviewOfRow(t, rows[0])
		assert.Empty(t, review, "the escalation frame states its own subject")
	})
}

// A verdict that Muse replays records no second row.
func TestMuseRecordsAReplayedVerdictOnce(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	for _, frame := range []string{museJudgeReviewingFrame, museJudgeApprovedFrame, museJudgeApprovedFrame} {
		a.HandleOutput([]byte(frame))
	}
	assert.Len(t, verdictRows(t, sink.Sink), 1)
}

// A decision that no model made is no verdict: neither one of a person nor one of a
// policy rule records a verdict row.
func TestMuseRecordsNoVerdictForAnotherResolver(t *testing.T) {
	t.Parallel()
	for _, resolver := range []string{"user", "policy", ""} {
		t.Run(resolver, func(t *testing.T) {
			t.Parallel()
			a, sink := museControlPublicationAgent(t)
			a.HandleOutput([]byte(museJudgeReviewingFrame))
			a.HandleOutput(withJudgeFrameFields(t, []byte(museJudgeApprovedFrame), map[string]any{"resolvedBy": resolver}))
			assert.Empty(t, verdictRows(t, sink.Sink))
			assert.Empty(t, a.sessions["session"].judgeReviews)
		})
	}
}

// A request that does not state an escalation records no verdict, although the model
// reviewed the approval before. Its update still reaches the person who answers it.
func TestMuseRecordsNoVerdictForARequestThatTheModelDidNotEscalate(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	a.HandleOutput(rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeEscalatedID))
	a.HandleOutput(withJudgeFrameFields(t, []byte(museJudgeEscalatedFrame), map[string]any{"judgeEscalated": false}))
	require.Len(t, sink.requests, 1)
	assert.Empty(t, verdictRows(t, sink.Sink))
}

// Muse 1.5.0 raises an approval of a child session on the approval plane of its parent:
// the frame states the session of the parent and the child in subagentOrigin. The
// verdict joins the transcript of the child, which holds the tool call that the model
// judged.
func TestMuseRecordsAVerdictOfAChildInTheTranscriptOfTheChild(t *testing.T) {
	t.Parallel()
	origin := map[string]any{"childRunId": "child-run", "childSessionId": "child-session", "subagentId": "native-child"}
	childFrame := func(t *testing.T, frame []byte) []byte {
		t.Helper()
		return withJudgeFrameFields(t, frame, map[string]any{"subagentOrigin": origin})
	}
	t.Run("a known child", func(t *testing.T) {
		t.Parallel()
		a, sink := museControlPublicationAgent(t)
		a.sessions["child-session"] = &sessionState{sink: a.sink.ChildSink("child-agent"), childID: "child-agent", parentSessionID: "session", subagentID: "native-child", items: make(map[string]*itemState), completed: make(map[string]turnCompletionState), log: newNativeLog("child-session"), childViewPrefix: childViewPrefixReady}
		reviewing := childFrame(t, []byte(museJudgeReviewingFrame))
		a.HandleOutput(reviewing)
		a.HandleOutput(childFrame(t, []byte(museJudgeReviewStartedFrame)))
		a.HandleOutput(childFrame(t, []byte(museJudgeReviewCompletedFrame)))
		a.HandleOutput(childFrame(t, []byte(museJudgeApprovedFrame)))
		refusedReviewing := childFrame(t, rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeRefusedID))
		a.HandleOutput(refusedReviewing)
		a.HandleOutput(childFrame(t, []byte(museJudgeRefusedFrame)))
		escalatedReviewing := childFrame(t, rewriteJudgeFrame(t, museJudgeReviewingFrame, museJudgeEscalatedID))
		a.HandleOutput(escalatedReviewing)
		a.HandleOutput(childFrame(t, []byte(museJudgeEscalatedFrame)))
		assert.Empty(t, sink.requests, "the escalation asks the person in the tab of the child (child_approval_test.go)")
		assert.Empty(t, verdictRows(t, sink.Sink), "the parent transcript holds no verdict of the child")
		rows := verdictRows(t, sink.Child("child-agent"))
		require.Len(t, rows, 3)
		for index, want := range []struct {
			method    string
			reviewing []byte
		}{
			{method: "approval/resolved", reviewing: reviewing},
			{method: "approval/resolved", reviewing: refusedReviewing},
			{method: "approval/requested", reviewing: escalatedReviewing},
		} {
			assert.Equal(t, "child-session", rows[index].AgentSessionID)
			assert.Contains(t, string(rows[index].Content), `"method":"`+want.method+`"`)
			review, _ := judgeReviewOfRow(t, rows[index])
			assert.JSONEq(t, frameSubject(t, want.reviewing), string(review["subject"]))
		}
	})
	t.Run("an unknown child", func(t *testing.T) {
		t.Parallel()
		a, sink := museControlPublicationAgent(t)
		a.HandleOutput(childFrame(t, []byte(museJudgeReviewingFrame)))
		a.HandleOutput(childFrame(t, []byte(museJudgeApprovedFrame)))
		rows := verdictRows(t, sink.Sink)
		require.Len(t, rows, 1, "a verdict whose child the Worker does not know stays in the transcript of its session")
		assert.Equal(t, "session", rows[0].AgentSessionID)
	})
}

// A verdict of a retired session records no row.
func TestMuseRecordsNoVerdictOfARetiredSession(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	a.HandleOutput([]byte(museJudgeReviewingFrame))
	a.stateMu.Lock()
	a.sessions["session"].retired = true
	a.stateMu.Unlock()
	a.HandleOutput([]byte(museJudgeApprovedFrame))
	assert.Empty(t, verdictRows(t, sink.Sink))
}

// Only an update that reports a review change starts a review that the Worker missed.
// Another update of an approval that no review holds reaches the person.
func TestMuseReadsOnlyAReviewChangeAsTheProgressOfAMissedReview(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	updated := withJudgeFrameFields(t, []byte(museJudgeReviewStartedFrame), map[string]any{"change": map[string]any{"kind": "restartRecovered", "executable": true}})
	a.HandleOutput(updated)
	require.Len(t, sink.requests, 1, "an update that reports no review reaches the person")
	assert.Contains(t, string(sink.requests[0].Payload), "restartRecovered")
}
