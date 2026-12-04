package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

func answerApproval(t *testing.T, d *testServiceDispatcher, tabID, approvalID string, decision leapmuxv1.BrowserApprovalDecision) *testResponseWriter {
	t.Helper()
	return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceAnswerBrowserApprovalProcedure,
		&leapmuxv1.AnswerBrowserApprovalRequest{TabId: tabID, ApprovalId: approvalID, Decision: decision})
}

func TestBrowserAnswerApprovalPassesTheDecisionToTheSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")

	for _, decision := range []leapmuxv1.BrowserApprovalDecision{
		leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE,
		leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN,
		leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY,
	} {
		w := answerApproval(t, d, "b-1", "approval-7", decision)
		requireBrowserAllowed(t, w, "AnswerBrowserApproval")
		require.Len(t, w.responsesSnapshot(), 1)
	}
	assert.Equal(t, []fakeApprovalAnswer{
		{approvalID: "approval-7", decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE},
		{approvalID: "approval-7", decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN},
		{approvalID: "approval-7", decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY},
	}, fake.session("b-1").approvalAnswers())
}

func TestBrowserAnswerApprovalAnswersTheSessionsRefusalWithItsCode(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")
	answerApproval(t, d, "b-1", "approval-1", leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	session := fake.session("b-1")
	require.NotNil(t, session)

	session.setAnswerErr(&browser.NotFoundError{Message: "no approval approval-9 waits: it was answered, withdrawn, or timed out"})
	w := answerApproval(t, d, "b-1", "approval-9", leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireBrowserCode(t, w, codes.NotFound, "no approval approval-9 waits")

	session.setAnswerErr(&browser.ArgumentError{Message: "the decision must be ALLOW_ONCE, ALLOW_ORIGIN, or DENY"})
	w = answerApproval(t, d, "b-1", "approval-9", leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_UNSPECIFIED)
	requireBrowserCode(t, w, codes.InvalidArgument, "the decision must be")
}

func TestBrowserAgentsHandoffReachesItsSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")
	handoff := &leapmuxv1.ActOnBrowserRequest{
		Target:            &leapmuxv1.BrowserTarget{TabId: "b-1"},
		Action:            &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: "Sign in, then hand back."}},
		ApprovalTimeoutMs: 5000,
	}
	w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, handoff)
	requireBrowserAllowed(t, w, "an agent's hand-off")
	acts := fake.session("b-1").actions()
	require.Len(t, acts, 1)
	assert.Equal(t, "Sign in, then hand back.", acts[0].GetHandoff().GetMessage())
	assert.Equal(t, int32(5000), acts[0].GetApprovalTimeoutMs(), "the approval timeout reaches the session")

	w = callBrowser(t, d, browserAgentCaller("other-agent"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, handoff)
	requireBrowserCode(t, w, codes.FailedPrecondition, "ask the user to bind it to you")
	assert.Len(t, fake.session("b-1").actions(), 1, "another agent's hand-off never reaches the session")
}

func TestBrowserAnswerApprovalOfAnUnknownTab(t *testing.T) {
	t.Parallel()
	_, d, fake := setupBrowserService(t)
	w := answerApproval(t, d, "b-missing", "approval-1", leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireBrowserCode(t, w, codes.NotFound, "no browser tab b-missing")
	assert.Empty(t, fake.registrations(), "no session registers for a tab that does not exist")
}
