package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// lastResponsePayload is the payload of the writer's last unary reply.
func lastResponsePayload(t *testing.T, w *testResponseWriter) []byte {
	t.Helper()
	responses := w.responsesSnapshot()
	require.NotEmpty(t, responses, "the handler replied")
	return responses[len(responses)-1].GetPayload()
}

// setBrowserPolicy updates the Worker's agent policy as the user does.
func setBrowserPolicy(t *testing.T, d *testServiceDispatcher, policy leapmuxv1.WorkerBrowserAgentPolicy) *leapmuxv1.UpdateWorkerBrowserPolicyResponse {
	t.Helper()
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerSystemServiceUpdateWorkerBrowserPolicyProcedure, &leapmuxv1.UpdateWorkerBrowserPolicyRequest{AgentPolicy: policy})
	require.Empty(t, w.errors, "the update succeeds")
	var resp leapmuxv1.UpdateWorkerBrowserPolicyResponse
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &resp))
	return &resp
}

func readBrowserPolicy(t *testing.T, d *testServiceDispatcher) leapmuxv1.WorkerBrowserAgentPolicy {
	t.Helper()
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerSystemServiceGetWorkerBrowserPolicyProcedure, &leapmuxv1.GetWorkerBrowserPolicyRequest{})
	require.Empty(t, w.errors)
	var resp leapmuxv1.GetWorkerBrowserPolicyResponse
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &resp))
	return resp.GetAgentPolicy()
}

func TestBrowserPolicy_ReadsAndWritesThePolicyFile(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	assert.Equal(t, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON, readBrowserPolicy(t, d), "an absent file means ON")

	resp := setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK)
	assert.Equal(t, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK, resp.GetAgentPolicy())
	assert.Equal(t, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK, readBrowserPolicy(t, d))

	path := filepath.Join(svc.DataDir, "browser-policy.json")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var file map[string]int32
	require.NoError(t, json.Unmarshal(raw, &file))
	assert.Equal(t, map[string]int32{"agent_policy": int32(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK)}, file)
	info, err := os.Stat(path)
	require.NoError(t, err)
	if filepath.Separator == '/' {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

func TestBrowserPolicy_RefusesAnUnknownPolicy(t *testing.T) {
	t.Parallel()
	_, d, _ := setupBrowserService(t)
	for _, policy := range []leapmuxv1.WorkerBrowserAgentPolicy{
		leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_UNSPECIFIED,
		leapmuxv1.WorkerBrowserAgentPolicy(4),
	} {
		w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerSystemServiceUpdateWorkerBrowserPolicyProcedure, &leapmuxv1.UpdateWorkerBrowserPolicyRequest{AgentPolicy: policy})
		requireBrowserCode(t, w, codes.InvalidArgument, "OFF, ASK, or ON")
	}
	assert.Equal(t, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON, readBrowserPolicy(t, d), "a refused update changes nothing")
}

func TestBrowserPolicy_OffRefusesEveryAgentCallAndPayload(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-agent", "agent-tab")
	setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF)
	agent := browserAgentCaller("agent-tab")

	for _, method := range []string{
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure,
		leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure,
	} {
		w := callBrowser(t, d, agent, method, browserRequest(method, "b-agent"))
		requireBrowserCode(t, w, codes.FailedPrecondition, browser.MsgAgentBrowsersOff)
	}
	// An agent's call with no tab, which would select its default tab.
	w := callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, ""))
	requireBrowserCode(t, w, codes.FailedPrecondition, browser.MsgAgentBrowsersOff)
	assert.Empty(t, fake.registrations(), "a refused agent registers no session")

	payload := newTestWriter()
	dispatchBrowserCaller(d, agent, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-new", browserTabPayload("http://localhost:5173/", "", "")), payload)
	requireBrowserCode(t, payload, codes.FailedPrecondition, browser.MsgAgentBrowsersOff)

	// The user keeps every browser call, and opens a tab.
	user := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent"))
	assert.Empty(t, user.errors)
	userPayload := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest("b-user", browserTabPayload("", "", "")), userPayload)
	assert.Empty(t, userPayload.errors)
}

// TestBrowserPolicy_OffClosesEveryRawCdpEndpoint: a raw CDP client acts
// outside the calls that the policy refuses, so OFF closes every endpoint
// before the update answers, and the other policies close none.
func TestBrowserPolicy_OffClosesEveryRawCdpEndpoint(t *testing.T) {
	t.Parallel()
	_, d, fake := setupBrowserService(t)
	setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK)
	setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON)
	assert.Empty(t, fake.cdpCloseReasons(), "ASK and ON close no endpoint")
	setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF)
	assert.Equal(t, []string{browser.MsgAgentBrowsersOff}, fake.cdpCloseReasons())

	// A refused update closes nothing.
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerSystemServiceUpdateWorkerBrowserPolicyProcedure, &leapmuxv1.UpdateWorkerBrowserPolicyRequest{})
	requireBrowserCode(t, w, codes.InvalidArgument, "")
	assert.Len(t, fake.cdpCloseReasons(), 1)
}

func TestBrowserPolicy_ChangesWhileAnEndpointWaitsForBrowserStartup(t *testing.T) {
	t.Parallel()
	const (
		on  = leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON
		ask = leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK
		off = leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF
	)
	for _, tc := range []struct {
		name           string
		caller         channel.Caller
		initialPolicy  leapmuxv1.WorkerBrowserAgentPolicy
		updatedPolicy  leapmuxv1.WorkerBrowserAgentPolicy
		wantOpeners    []browser.Actor
		wantAdmissions int
	}{
		{name: "OFF refuses an agent admitted under ON", caller: browserAgentCaller("agent-tab"), initialPolicy: on, updatedPolicy: off},
		{name: "OFF refuses an agent approved under ASK", caller: browserAgentCaller("agent-tab"), initialPolicy: ask, updatedPolicy: off, wantAdmissions: 1},
		{name: "ASK allows an agent admitted under ON", caller: browserAgentCaller("agent-tab"), initialPolicy: on, updatedPolicy: ask, wantOpeners: []browser.Actor{{AgentTabID: "agent-tab"}}},
		{name: "OFF allows the user", caller: browserUserCaller(), initialPolicy: on, updatedPolicy: off, wantOpeners: []browser.Actor{{User: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const tabID = "b-cdp"
			svc, d, fake := setupBrowserService(t)
			registerStoredBrowserTab(t, svc, tabID, "agent-tab")
			setRawCdp(t, d, tabID, true)
			setBrowserPolicy(t, d, tc.initialPolicy)
			session := fake.session(tabID)
			startup, resume, requestDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
			resumeStartup := sync.OnceFunc(func() { close(resume) })
			defer func() {
				resumeStartup()
				testutil.Receive(t, requestDone, "the endpoint request to finish")
			}()
			session.onEnsureOpen = func() {
				close(startup)
				<-resume
			}
			endpointReply := newTestWriter()
			go func() {
				defer close(requestDone)
				dispatchBrowserCaller(d, tc.caller, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure,
					&leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: tabID}, endpointReply)
			}()
			testutil.Receive(t, startup, "the endpoint request to reach browser startup")
			assert.Len(t, session.agentAdmissions(), tc.wantAdmissions)

			policyReply := newTestWriter()
			policyDone := make(chan struct{})
			go func() {
				defer close(policyDone)
				dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerSystemServiceUpdateWorkerBrowserPolicyProcedure,
					&leapmuxv1.UpdateWorkerBrowserPolicyRequest{AgentPolicy: tc.updatedPolicy}, policyReply)
			}()
			testutil.Receive(t, policyDone, "the policy update to finish while startup waits")
			requireBrowserAllowed(t, policyReply, "update browser policy")
			require.Equal(t, tc.updatedPolicy, readBrowserPolicy(t, d))
			if tc.updatedPolicy == off {
				require.Equal(t, []string{browser.MsgAgentBrowsersOff}, fake.cdpCloseReasons())
			}
			resumeStartup()
			testutil.Receive(t, requestDone, "the endpoint request to finish after startup")
			assert.Equal(t, tc.wantOpeners, session.cdpOpenerList())
			assert.Len(t, session.agentAdmissions(), tc.wantAdmissions)
			if len(tc.wantOpeners) == 0 {
				requireBrowserCode(t, endpointReply, codes.FailedPrecondition, browser.MsgAgentBrowsersOff)
				assert.Empty(t, endpointReply.responsesSnapshot())
			} else {
				requireBrowserAllowed(t, endpointReply, "open the CDP endpoint")
				var resp leapmuxv1.OpenBrowserCdpEndpointResponse
				require.NoError(t, proto.Unmarshal(lastResponsePayload(t, endpointReply), &resp))
				assert.NotEmpty(t, resp.GetWsUrl())
			}
		})
	}
}

func TestBrowserPolicy_AskAdmitsEachAgentCallThroughItsSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-agent", "agent-tab")
	agent := browserAgentCaller("agent-tab")

	// ON asks nothing.
	w := callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent"))
	require.Empty(t, w.errors)
	assert.Empty(t, fake.session("b-agent").agentAdmissions())

	setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK)
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent"))
	require.Empty(t, w.errors)
	act := &leapmuxv1.ActOnBrowserRequest{
		Target:            &leapmuxv1.BrowserTarget{TabId: "b-agent"},
		Action:            &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "about:blank"},
		ApprovalTimeoutMs: 120_000,
	}
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, act)
	require.Empty(t, w.errors)
	// Each call that can wait for the admission states how long; the
	// approval shows the user the waiting call's command.
	inspect := browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent").(*leapmuxv1.InspectBrowserRequest)
	inspect.ApprovalTimeoutMs = 30_000
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, inspect)
	require.Empty(t, w.errors)
	wait := &leapmuxv1.WaitForBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: "b-agent"}, Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: 1}, ApprovalTimeoutMs: 40_000}
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, wait)
	require.Empty(t, w.errors)
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-agent", DownloadId: "d1", ApprovalTimeoutMs: 50_000})
	require.Empty(t, w.errors)
	assert.Equal(t, []fakeAdmission{
		{agentTabID: "agent-tab", summary: "snapshot", approvalTimeoutMs: 0},
		{agentTabID: "agent-tab", summary: "goto", approvalTimeoutMs: 120_000},
		{agentTabID: "agent-tab", summary: "snapshot", approvalTimeoutMs: 30_000},
		{agentTabID: "agent-tab", summary: "wait", approvalTimeoutMs: 40_000},
		{agentTabID: "agent-tab", summary: "downloads --save", approvalTimeoutMs: 50_000},
	}, fake.session("b-agent").agentAdmissions(), "each call waits for its admission as long as it states")

	// The user is never asked.
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent"))
	require.Empty(t, w.errors)
	assert.Len(t, fake.session("b-agent").agentAdmissions(), 5)

	// A refused admission refuses the call, which then runs nothing.
	fake.session("b-agent").setAdmitErr(&browser.RefusedError{Message: "the user denied this action"})
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent"))
	requireBrowserCode(t, w, codes.FailedPrecondition, "the user denied this action")
	fake.session("b-agent").setAdmitErr(errors.New("boom"))
	w = callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-agent"))
	requireBrowserCode(t, w, codes.Internal, "boom")
}
