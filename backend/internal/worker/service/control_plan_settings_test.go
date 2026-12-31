package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/copilot"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestPlanApprovalSettingsPersistOutsideTheNativeResponse(t *testing.T) {
	t.Parallel()
	for _, settings := range []*leapmuxv1.PlanApprovalSettings{
		{}, {PermissionMode: "default"},
	} {
		t.Run(settings.PermissionMode, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			}))
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim",
				Payload: []byte(`{"type":"control_request","request_id":"plan","request":{"tool_name":"ExitPlanMode","input":{"plan":"# Keep this plan"}}}`),
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			response := []byte(" {\"type\":\"control_response\",\"extra\":9007199254740993,\"response\":{\"subtype\":\"success\",\"request_id\":\"plan\",\"response\":{\"behavior\":\"allow\"}}} \n")
			var sent [][]byte
			svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
				sent = append(sent, append([]byte(nil), answer.Data...))
				return nil
			}
			chosen := workerAnswer{claimToken: "claim", content: response, planApproval: settings}
			require.NoError(t, svc.processControlAnswer(row, chosen))
			expectedNative := response
			if settings.PermissionMode != "" {
				expectedNative = bytes.Replace(response, []byte(`"behavior":"allow"`), []byte(`"behavior":"allow","updatedPermissions":[{"destination":"session","mode":"default","type":"setMode"}]`), 1)
			}
			require.Equal(t, [][]byte{expectedNative}, sent)
			answer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim"})
			require.NoError(t, err)
			require.Equal(t, response, answer.ResponseContent)
			require.Equal(t, expectedNative, answer.ResolvedContent)
			var recorded leapmuxv1.PlanApprovalSettings
			require.NoError(t, protojson.Unmarshal(answer.PlanApprovalSettings, &recorded))
			require.True(t, proto.Equal(settings, &recorded))
			require.JSONEq(t, `{"permissionMode":"`+settings.PermissionMode+`","clearContext":false}`, string(answer.PlanApprovalSettings))
			chosen.planApproval = &leapmuxv1.PlanApprovalSettings{PermissionMode: "bypassPermissions", ClearContext: true}
			require.NoError(t, svc.processControlAnswer(row, chosen))
			require.Len(t, sent, 1, "a completed response cannot resend or replace its saved settings")
			retained, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim"})
			require.NoError(t, err)
			require.Equal(t, answer.PlanApprovalSettings, retained.PlanApprovalSettings)
		})
	}
}

func TestPlanSettingsRequireAMatchingApprovalBeforeReservation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, behavior, mode, expectedError string
	}{
		{"Bash", "allow", "default", "matching plan request"},
		{"ExitPlanMode", "deny", "default", "matching plan request"},
		{"ExitPlanMode", "allow", "\xff", "encode plan approval settings"},
	} {
		t.Run(tc.tool+"-"+tc.behavior+"-"+tc.expectedError, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			}))
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "request", ClaimToken: "claim",
				Payload: []byte(fmt.Sprintf(`{"type":"control_request","request_id":"request","request":{"tool_name":%q}}`, tc.tool)),
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			writes := 0
			svc.sendControlResponseFn = func(string, agent.RawInput) error { writes++; return nil }
			err = svc.processControlAnswer(row, workerAnswer{
				claimToken: "claim", planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: tc.mode},
				content: []byte(fmt.Sprintf(`{"response":{"request_id":"request","response":{"behavior":%q}}}`, tc.behavior)),
			})
			require.ErrorContains(t, err, tc.expectedError)
			require.Zero(t, writes)
			_, err = svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
				AgentID: "agent-1", RequestID: "request", ClaimToken: "claim",
			})
			require.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}

func TestSavedPlanSettingsStaySeparateDuringRecording(t *testing.T) {
	t.Parallel()
	response := []byte(` {"type":"control_response","response":{"subtype":"success","request_id":"plan","response":{"behavior":"allow"}},"large":9007199254740993} `)
	request := []byte(` {"request":{"tool_name":"ExitPlanMode","input":{"plan":"# Plan"}},"extra":false} `)
	for _, settings := range []string{`{"permissionMode":"","clearContext":false}`, `{"permissionMode":"default","clearContext":true}`} {
		plan, err := controlResponsePlanFromAnswer(testRegistry, db.ControlResponseAnswer{
			RequestID: "plan", RequestPayload: request, ResponseContent: response, ResolvedContent: response,
			PlanApprovalSettings: []byte(settings),
		})
		require.NoError(t, err)
		content, err := controlResponseMessageContent(plan, nil)
		require.NoError(t, err)
		require.Equal(t, response, content.Original)
		require.Equal(t, request, content.Supplemental)
		var metadata map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(content.Metadata, &metadata))
		require.JSONEq(t, settings, string(metadata["plan_approval_settings"]))
	}
	_, err := controlResponsePlanFromAnswer(testRegistry, db.ControlResponseAnswer{PlanApprovalSettings: []byte(`{"clearContext":`)})
	require.ErrorContains(t, err, "read saved plan approval settings")
}

func TestClaudePlanApprovalIncludesTheNativePermissionUpdate(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "ExitPlanMode")
	var delivered []byte
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		delivered = append([]byte(nil), answer.Data...)
		return nil
	}
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{
		claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow","updatedInput":{}}}}`),
		planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: "bypassPermissions"},
	}))
	var native struct {
		Response struct {
			Response struct {
				UpdatedPermissions []map[string]string `json:"updatedPermissions"`
			} `json:"response"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(delivered, &native))
	require.Equal(t, []map[string]string{{"type": "setMode", "mode": "bypassPermissions", "destination": "session"}}, native.Response.Response.UpdatedPermissions)
}

// The transcript row repeats the bytes the claim row holds; it does not encode
// the message a second time. One value therefore has one encoding, and the
// stored form cannot be reshaped by a later change to the marshal options --
// which is what a settings blob written without EmitDefaultValues would meet.
func TestSavedPlanSettingsReachTheTranscriptAsStored(t *testing.T) {
	t.Parallel()
	response := []byte(`{"response":{"subtype":"success","request_id":"plan","response":{"behavior":"allow"}}}`)
	stored := []byte(`{"permissionMode":"default"}`)
	plan, err := controlResponsePlanFromAnswer(testRegistry, db.ControlResponseAnswer{
		RequestID: "plan", RequestPayload: []byte(`{"request":{"tool_name":"ExitPlanMode"}}`),
		ResponseContent: response, ResolvedContent: response,
		PlanApprovalSettings: stored,
	})
	require.NoError(t, err)
	require.Equal(t, stored, plan.settingsJSON)

	content, err := controlResponseMessageContent(plan, nil)
	require.NoError(t, err)
	var metadata map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(content.Metadata, &metadata))
	require.Equal(t, string(stored), string(metadata["plan_approval_settings"]),
		"a second marshal would add the default clearContext the stored bytes omit")
}

// copilotPlanRuntime is a running Copilot agent that presents a plan. Copilot
// keeps the permission mode apart from the Plan session mode, so the approval of
// the plan ends Plan mode and leaves the permission mode as it is.
type copilotPlanRuntime struct {
	*agenttest.RunningAgent
	sink agent.ProviderServices

	mu             sync.Mutex
	permissionMode string
	// refusedMode is a permission mode that a policy refuses.
	refusedMode string
	// answerErr refuses the answer to the plan.
	answerErr error
	// modeAfterExit is a permission mode that Copilot reports once the plan ended.
	modeAfterExit string
	// calls lists the requests that reached Copilot, in order.
	calls []string
	// sessionMode is the session mode. A cleared context keeps it.
	sessionMode string
	// input is the first message of the cleared session.
	input chan string
}

func (r *copilotPlanRuntime) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	return copilot.Registration().OptionGroups
}

func (r *copilotPlanRuntime) SettingsSnapshot() agent.SettingsApplyResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return agent.ConfirmedSettings(map[string]string{
		agent.OptionIDPermissionMode: r.permissionMode, contracts.CopilotOptionSessionMode: r.sessionMode,
	})
}

func (r *copilotPlanRuntime) UpdateSettings(options OptionMap) agent.SettingsApplyResult {
	mode := options[agent.OptionIDPermissionMode]
	r.mu.Lock()
	if sessionMode := options[contracts.CopilotOptionSessionMode]; sessionMode != "" {
		r.calls = append(r.calls, "session mode "+sessionMode)
		r.sessionMode = sessionMode
	}
	if mode != "" {
		r.calls = append(r.calls, "permission mode "+mode)
	}
	refused := mode != "" && mode == r.refusedMode
	if mode != "" && !refused {
		r.permissionMode = mode
	}
	r.mu.Unlock()
	result := r.SettingsSnapshot()
	r.sink.PersistSettingsRefresh(result.SurfacedOptions)
	if refused {
		result.Settlements[agent.OptionIDPermissionMode] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	return result
}

func (r *copilotPlanRuntime) SendRawInput(agent.RawInput) error {
	r.mu.Lock()
	r.calls = append(r.calls, "answer")
	err := r.answerErr
	if err == nil && r.modeAfterExit != "" {
		r.permissionMode = r.modeAfterExit
	}
	r.mu.Unlock()
	if err == nil {
		// The end of Plan mode makes the agent read and store the native settings again.
		r.sink.PersistSettingsRefresh(r.SettingsSnapshot().SurfacedOptions)
	}
	return err
}

// ClearContext opens a session with the settings of the one that it replaces.
func (r *copilotPlanRuntime) ClearContext(string) (string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, "new session")
	r.mu.Unlock()
	r.sink.UpdateSessionID("copilot-session-2")
	return "copilot-session-2", nil
}

func (r *copilotPlanRuntime) SendInputForSession(_ string, input agent.Input) (agent.InputDelivery, error) {
	text := input.Text
	r.input <- text
	return agent.InputDelivery{Disposition: agent.InputStartedTurn}, nil
}

func (r *copilotPlanRuntime) recordedCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

const copilotPlanSession = "copilot-session-1"

// startCopilotPlan starts agent-1 on runtime with a plan that waits for approval,
// and returns the key of that request.
func startCopilotPlan(t *testing.T, svc *Service, runtime *copilotPlanRuntime) string {
	t.Helper()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
		Options: marshalOptions(map[string]string{
			agent.OptionIDPermissionMode:       runtime.permissionMode,
			contracts.CopilotOptionSessionMode: contracts.CopilotModePlan,
		}),
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: copilotPlanSession}))
	runtime.RunningAgent, runtime.sessionMode = agenttest.NewRunningAgent("agent-1"), contracts.CopilotModePlan
	runtime.sink = newTestRootOutputSink(t, svc.Output, "agent-1", provider)
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{
		AgentID: "agent-1", AgentProvider: provider, WorkingDir: t.TempDir(),
	}, runtime.sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		return runtime, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAgent("agent-1") })
	return storeCopilotPlanRequest(t, svc, "agent-1", copilotPlanSession)
}

// storeCopilotPlanRequest stores the native request to leave Plan mode, and returns its key.
func storeCopilotPlanRequest(t *testing.T, svc *Service, agentID, sessionID string) string {
	t.Helper()
	payload := fmt.Appendf(nil, `{"jsonrpc":"2.0","method":%q,"params":{"sessionId":%q,"event":{"type":%q,"data":{`+
		`"requestId":"plan-1","summary":"Ship it","planContent":"# Ship it","actions":["interactive"],"recommendedAction":"interactive"}}}}`,
		contracts.CopilotMethodSessionEvent, sessionID, contracts.CopilotEventExitPlanModeRequested)
	key, ok := testRegistry.Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT).ControlRequestKey(payload, sessionID)
	require.True(t, ok)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: agentID, AgentSessionID: sessionID, RequestID: key, ClaimToken: "claim", Payload: payload, Plan: "# Ship it",
	})
	return key
}

// approveCopilotPlan answers the request with an approval that carries mode, the
// value of the permission choice. Unchanged carries none.
func approveCopilotPlan(requestID, mode string) workerAnswer {
	return workerAnswer{
		claimToken:   "claim",
		content:      agent.AllowResponse(requestID, nil),
		planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: mode},
	}
}

func storedPermissionMode(t *testing.T, svc *Service, agentID string) string {
	t.Helper()
	row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	return parseOptions(row.Options)[agent.OptionIDPermissionMode]
}

// A plan approval in Copilot carries the permission choice of the prompt. The
// running agent must get it before the approval: Copilot starts the next step of
// the turn as soon as it takes the approval, and that step runs under the
// permission mode of that moment.
func TestCopilotPlanApprovalAppliesThePermissionChoiceBeforeTheApproval(t *testing.T) {
	t.Parallel()
	const (
		manual   = contracts.CopilotPermissionModeManual
		assisted = contracts.CopilotPermissionModeAssisted
		allowAll = contracts.CopilotPermissionModeAllowAll
	)
	for _, tc := range []struct {
		name     string
		running  string
		choice   string
		wantMode string
		calls    []string
	}{
		{name: "Smart leaves Bypass", running: allowAll, choice: assisted, wantMode: assisted, calls: []string{"permission mode " + assisted, "answer"}},
		{name: "Bypass leaves Smart", running: assisted, choice: allowAll, wantMode: allowAll, calls: []string{"permission mode " + allowAll, "answer"}},
		{name: "Smart in a Smart session", running: assisted, choice: assisted, wantMode: assisted, calls: []string{"permission mode " + assisted, "answer"}},
		{name: "Unchanged keeps Bypass", running: allowAll, wantMode: allowAll, calls: []string{"answer"}},
		{name: "Unchanged keeps Manual", running: manual, wantMode: manual, calls: []string{"answer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			runtime := &copilotPlanRuntime{permissionMode: tc.running}
			requestID := startCopilotPlan(t, svc, runtime)

			state, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, tc.choice))
			require.Empty(t, errText)
			require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, state)

			require.Equal(t, tc.calls, runtime.recordedCalls())
			require.Equal(t, tc.wantMode, runtime.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode], "the running agent")
			require.Equal(t, tc.wantMode, storedPermissionMode(t, svc, "agent-1"), "the stored settings")
		})
	}
}

// A refused permission choice must not look like a success. The plan stays open, so
// the agent does not start the work under permissions that the user did not choose,
// and the user can answer again.
func TestCopilotPlanApprovalWaitsWhenCopilotRefusesThePermissionChoice(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{
		permissionMode: contracts.CopilotPermissionModeAllowAll, refusedMode: contracts.CopilotPermissionModeAssisted,
	}
	requestID := startCopilotPlan(t, svc, runtime)

	state, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAssisted))
	require.Equal(t, "GitHub Copilot did not confirm the change of Permissions to Assisted. The plan still waits for your approval. "+
		"Select another choice beside Approve, and approve the plan again", errText)
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state)
	require.Equal(t, []string{"permission mode " + contracts.CopilotPermissionModeAssisted}, runtime.recordedCalls(), "the approval waits")
	require.Equal(t, contracts.CopilotPermissionModeAllowAll, storedPermissionMode(t, svc, "agent-1"), "the settings state what runs")
	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", requestID)

	_, errText = deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, ""))
	require.Empty(t, errText, "the user can answer the same plan with another choice")
	require.Equal(t, []string{"permission mode " + contracts.CopilotPermissionModeAssisted, "answer"}, runtime.recordedCalls())
}

// The permission mode is already in force when Copilot refuses the approval itself.
// The stored settings must state it, and the plan stays open.
func TestCopilotPlanApprovalKeepsTheConfirmedPermissionModeWhenTheApprovalFails(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{
		permissionMode: contracts.CopilotPermissionModeAllowAll, answerErr: errors.New("Copilot did not accept the approval"),
	}
	requestID := startCopilotPlan(t, svc, runtime)

	state, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAssisted))
	require.Contains(t, errText, "did not accept the approval")
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state)
	require.Equal(t, contracts.CopilotPermissionModeAssisted, storedPermissionMode(t, svc, "agent-1"))
	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", requestID)
}

// A process that ended can neither confirm the permission choice nor take the approval.
// The failed approval must not store the choice, or the next launch would run in Bypass
// although nobody approved the plan.
func TestCopilotPlanApprovalStoresNoPermissionChoiceAfterTheProcessEnded(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{permissionMode: contracts.CopilotPermissionModeManual}
	startCopilotPlan(t, svc, runtime)
	svc.Agents.StopAndWaitAgent("agent-1")
	require.False(t, svc.Agents.HasAgent("agent-1"))
	// The exit clears each waiting request. An answer that found its request before that
	// moment still arrives here, so store the request again.
	requestID := storeCopilotPlanRequest(t, svc, "agent-1", copilotPlanSession)

	state, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAllowAll))
	require.Contains(t, errText, agent.ErrAgentNotFound.Error())
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state)
	require.Empty(t, runtime.recordedCalls())
	require.Equal(t, contracts.CopilotPermissionModeManual, storedPermissionMode(t, svc, "agent-1"))
}

// Two clients can answer one plan. The first answer owns the plan while Copilot still
// changes the permission mode, so the choice of the second answer reaches nothing.
func TestCopilotPlanApprovalKeepsTheFirstPermissionChoiceWhenASecondAnswerArrives(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{permissionMode: contracts.CopilotPermissionModeManual}
	requestID := startCopilotPlan(t, svc, runtime)
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	changing, proceed := make(chan struct{}), make(chan struct{})
	svc.updateAgentSettingsFn = func(agentID string, options OptionMap) agent.SettingsApplyResult {
		close(changing)
		<-proceed
		return svc.Agents.UpdateSettings(agentID, options)
	}
	first := make(chan error, 1)
	go func() {
		first <- svc.processControlAnswer(row, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAssisted))
	}()
	select {
	case <-changing:
	case err := <-first:
		require.FailNow(t, "the first answer ended before it changed the permission mode", "%v", err)
	}

	state, _ := deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAllowAll))
	close(proceed)
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, state)
	require.NoError(t, <-first)
	require.Equal(t, []string{"permission mode " + contracts.CopilotPermissionModeAssisted, "answer"}, runtime.recordedCalls())
	require.Equal(t, contracts.CopilotPermissionModeAssisted, storedPermissionMode(t, svc, "agent-1"))
}

// The settings state what the agent runs. When Copilot reports another permission
// mode after the plan ended, the recorded choice must not hide it.
func TestCopilotPlanApprovalKeepsThePermissionModeThatCopilotReportsAfterThePlan(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{
		permissionMode: contracts.CopilotPermissionModeAllowAll, modeAfterExit: contracts.CopilotPermissionModeManual,
	}
	requestID := startCopilotPlan(t, svc, runtime)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAssisted))
	require.Empty(t, errText)
	require.Equal(t, contracts.CopilotPermissionModeManual, storedPermissionMode(t, svc, "agent-1"))
}

// A rejected plan carries no permission choice, so the running agent gets the rejection alone.
func TestCopilotPlanRejectionChangesNoPermissionMode(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{permissionMode: contracts.CopilotPermissionModeAllowAll}
	requestID := startCopilotPlan(t, svc, runtime)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, workerAnswer{
		claimToken: "claim", content: agent.DenyResponse(requestID, "Use another name."),
	})
	require.Empty(t, errText)
	require.Equal(t, []string{"answer"}, runtime.recordedCalls(), "one answer, and no settings change")
	require.Equal(t, contracts.CopilotPermissionModeAllowAll, storedPermissionMode(t, svc, "agent-1"))
}

// Clear Context runs the plan in a new session, which opens in the Plan session mode of the
// one before it. Before the plan starts, that session must leave the Plan mode and take the
// permission choice. Its first message carries the whole plan, because it holds nothing else.
func TestCopilotPlanApprovalWithClearContextRunsThePlanOutsidePlanMode(t *testing.T) {
	t.Parallel()
	const (
		assisted = contracts.CopilotPermissionModeAssisted
		allowAll = contracts.CopilotPermissionModeAllowAll
	)
	for _, tc := range []struct {
		name, choice, wantMode string
		calls                  []string
	}{
		{"a permission choice", assisted, assisted, []string{"new session", "session mode interactive", "permission mode " + assisted}},
		{"Unchanged", "", allowAll, []string{"new session", "session mode interactive"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			runtime := &copilotPlanRuntime{permissionMode: allowAll, input: make(chan string, 1)}
			requestID := startCopilotPlan(t, svc, runtime)
			runtime.sink.UpdatePlan([]byte("# Ship it"), leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, "Ship it")

			answer := approveCopilotPlan(requestID, tc.choice)
			answer.planApproval.ClearContext = true
			_, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, answer)
			require.Empty(t, errText)

			select {
			case text := <-runtime.input:
				require.Contains(t, text, "# Ship it")
			case <-testutil.DeadlineContext(t).Done():
				t.Fatal("the new session did not get the plan")
			}
			require.Equal(t, tc.calls, runtime.recordedCalls(), "the plan starts after the settings, and nobody answers the ended session")
			require.Equal(t, tc.wantMode, storedPermissionMode(t, svc, "agent-1"))
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Equal(t, contracts.CopilotModeInteractive, parseOptions(row.Options)[contracts.CopilotOptionSessionMode])
		})
	}
}

// The process can end before the queued plan reaches it. The new process opens in the stored
// settings, which still state the Plan session mode, so its launch must leave that mode too.
func TestPlanExecutionRestartLaunchesOutsidePlanMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		provider leapmuxv1.AgentProvider
		stored   OptionMap
		target   string
		want     OptionMap
	}{
		{
			name: "Copilot keeps the permission mode", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
			stored: OptionMap{contracts.CopilotOptionSessionMode: contracts.CopilotModePlan, agent.OptionIDPermissionMode: contracts.CopilotPermissionModeManual},
			want:   OptionMap{contracts.CopilotOptionSessionMode: contracts.CopilotModeInteractive, agent.OptionIDPermissionMode: contracts.CopilotPermissionModeManual},
		},
		{
			name: "Claude Code takes the mode of the approval", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			stored: OptionMap{agent.OptionIDPermissionMode: contracts.ClaudeModePlan}, target: contracts.ClaudeModeAuto,
			want: OptionMap{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: tc.provider, Options: marshalOptions(tc.stored),
			}))
			var launched OptionMap
			svc.startAgentFn = func(_ context.Context, options agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				launched = options.Options
				return options.Options, nil
			}
			require.NoError(t, svc.initiatePlanExecutionRestart("agent-1", tc.target))
			for key, value := range tc.want {
				require.Equal(t, value, launched[key], key)
			}
		})
	}
}

// One Copilot process serves the main agent and its subagents, and they share one
// permission mode. A choice in the prompt of a subagent goes to the main agent.
func TestCopilotPlanApprovalOfASubagentAppliesThePermissionChoiceToTheMainAgent(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	runtime := &copilotPlanRuntime{permissionMode: contracts.CopilotPermissionModeAllowAll}
	startCopilotPlan(t, svc, runtime)
	root, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	child := createControlResponseChild(t, svc, root, "child")
	requestID := storeCopilotPlanRequest(t, svc, child.ID, child.AgentSessionID)

	_, errText := deliverControlAnswerForTest(t, svc, child.ID, requestID, approveCopilotPlan(requestID, contracts.CopilotPermissionModeAssisted))
	require.Empty(t, errText)
	require.Equal(t, []string{"permission mode " + contracts.CopilotPermissionModeAssisted, "answer"}, runtime.recordedCalls())
	require.Equal(t, contracts.CopilotPermissionModeAssisted, storedPermissionMode(t, svc, root.ID))
}
