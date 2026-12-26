//go:build unix

package copilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestBypassApprovesPendingPermissionsAndKeepsOtherControls(t *testing.T) {
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath},
	})
	sink := &copilotCancelLog{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-bypass", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: 30 * time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	request := func(kind, id string) {
		a.HandleOutput([]byte(fmt.Sprintf(`{"method":"session.event","params":{"sessionId":%q,"event":{"type":%q,"data":{"requestId":%q}}}}`,
			a.currentNativeSessionID(), kind+".requested", id)))
	}
	for _, kind := range []string{"permission", "user_input", "exit_plan_mode", "elicitation"} {
		request(kind, kind)
	}
	require.Equal(t, 4, sink.PublishedControlCount())
	permission := sink.PublishedControls()[0]
	a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.CopilotPermissionModeAllowAll})
	require.Eventually(t, func() bool { return len(sink.CanceledControls()) == 1 }, 30*time.Second, time.Millisecond)
	require.Equal(t, []copilotCanceledInstance{canceledInstance(permission)}, sink.canceledInstances(),
		"Copilot's completion of the approved request withdraws the card of the instance that the approval answered")
	request("permission", "later")
	require.Eventually(t, a.backgroundWork.Idle, 30*time.Second, time.Millisecond)
	data := readRecordedCopilotRequestLog(t, requestsPath)
	require.Equal(t, 2, bytes.Count(data, []byte(`"method":"session.permissions.handlePendingPermissionRequest"`)))
	require.NotContains(t, string(data), `"method":"session.ui.handlePendingUserInput"`)
	require.NotContains(t, string(data), `"method":"session.ui.handlePendingExitPlanMode"`)
	require.NotContains(t, string(data), `"method":"session.ui.handlePendingElicitation"`)
	require.Equal(t, 4, sink.PublishedControlCount(), "later permissions need no manual card")
}

// Copilot can accept an automatic approval and report no completion of the
// request. The receipt then retires the request, and the approval withdraws
// the card itself: the card of the instance that it answered.
func TestBypassApprovalWithdrawsTheCardOfTheInstanceThatItAnswered(t *testing.T) {
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_CONTROL_UNREPORTED=1"},
	})
	sink := &copilotCancelLog{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-bypass-unreported", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: 30 * time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	announceCopilotPermission(t, a, "permission")
	require.Equal(t, 1, sink.PublishedControlCount())
	permission := sink.LastPublishedControl()

	a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.CopilotPermissionModeAllowAll})
	require.Eventually(t, func() bool { return len(sink.canceledInstances()) == 1 }, 30*time.Second, time.Millisecond)
	require.Equal(t, []copilotCanceledInstance{canceledInstance(permission)}, sink.canceledInstances())
	a.controlMu.Lock()
	defer a.controlMu.Unlock()
	require.Empty(t, a.controls, "the receipt retires the approved request")
}

func TestFailedAutomaticApprovalDoesNotRepeatForAnotherPermission(t *testing.T) {
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection", WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
		Env: []string{"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath, "LEAPMUX_TEST_COPILOT_CONTROL_REJECT=1"},
	})
	sink := &agenttest.ControlSink{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-bypass-refusal", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), APITimeout: 30 * time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	request := func(id string) {
		a.HandleOutput([]byte(fmt.Sprintf(`{"method":"session.event","params":{"sessionId":%q,"event":{"type":"permission.requested","data":{"requestId":%q}}}}`, a.currentNativeSessionID(), id)))
	}
	request("first")
	a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.CopilotPermissionModeAllowAll})
	require.Eventually(t, a.backgroundWork.Idle, 30*time.Second, time.Millisecond)
	request("later")
	require.Eventually(t, a.backgroundWork.Idle, 30*time.Second, time.Millisecond)
	data := readRecordedCopilotRequestLog(t, requestsPath)
	count := 0
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if bytes.Contains(line, []byte(`"method":"session.permissions.handlePendingPermissionRequest"`)) && bytes.Contains(line, []byte(`"requestId":"first"`)) {
			count++
		}
	}
	require.Equal(t, 1, count, "a failed automatic answer leaves the request for the user")
	require.NotContains(t, string(data), "decisionContext", "LeapMux claims no person for an answer")
	require.Equal(t, 2, sink.PublishedControlCount())
	require.True(t, sink.LastPublishedControl().AutomaticAnswerFailed)
	require.Empty(t, sink.CanceledControls())
}

func TestNativeCopilotControlResponseRequiresAReceipt(t *testing.T) {
	for _, outcome := range []string{"timeout", "missing-receipt", "protocol-error"} {
		t.Run(outcome, func(t *testing.T) {
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
				WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
				Env:     []string{"LEAPMUX_TEST_COPILOT_CONTROL_OUTCOME=" + outcome},
			})
			sink := &agenttest.ControlSink{}
			provider, err := startNativeCopilot(t.Context(), agent.Options{
				AgentID: "native-control-receipt", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), APITimeout: time.Second,
			}, agent.NewProviderServices(sink))
			require.NoError(t, err)
			t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
			a := provider.(*Agent)
			a.HandleOutput([]byte(fmt.Sprintf(`{"method":"session.event","params":{"sessionId":%q,"event":{"type":"permission.requested","data":{"requestId":"request"}}}}`, a.currentNativeSessionID())))
			identifier := sink.LastPublishedControl().RequestID
			response := []byte(fmt.Sprintf(`{"response":{"request_id":%q,"response":{"kind":"approve-once"}}}`, identifier))
			err = a.SendRawInput(sink.Answer(identifier, response))
			require.Error(t, err)
			require.Equal(t, outcome != "protocol-error", errors.Is(err, agent.ErrDeliveryUncertain))
			if errors.Is(err, agent.ErrDeliveryUncertain) {
				require.ErrorContains(t, a.SendRawInput(sink.Answer(identifier, response)), "no longer pending",
					"an uncertain delivery must not send the answer again")
			}
		})
	}
}

func TestNativeCopilotRefusedControlResponseRemainsPending(t *testing.T) {
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_CONTROL_REJECT=1"},
	})
	sink := &agenttest.ControlSink{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-control-refusal", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	a.HandleOutput([]byte(fmt.Sprintf(`{"method":"session.event","params":{"sessionId":%q,"event":{"type":"permission.requested","data":{"requestId":"request"}}}}`, a.currentNativeSessionID())))
	require.Equal(t, 1, sink.PublishedControlCount())
	identifier := sink.LastPublishedControl().RequestID
	response := []byte(fmt.Sprintf(`{"response":{"request_id":%q,"response":{"kind":"approve-once"}}}`, identifier))
	require.ErrorContains(t, a.SendRawInput(sink.Answer(identifier, response)), "did not accept")
	a.controlMu.Lock()
	pending := a.controls[identifier]
	a.controlMu.Unlock()
	require.NotNil(t, pending)
	a.stateMu.Lock()
	a.sessionID = "another-session"
	a.stateMu.Unlock()
	require.ErrorContains(t, a.SendRawInput(sink.Answer(identifier, response)), "previous session")
	a.stateMu.Lock()
	a.sessionID = pending.sessionID
	a.stateMu.Unlock()
}

func TestNativeCopilotControlResponseDelivery(t *testing.T) {
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath},
	})
	sink := &agenttest.ControlSink{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-controls", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	cases := []struct {
		kind, method, field, answer string
	}{
		{"auto_mode_switch", "ui.handlePendingAutoModeSwitch", "response", `"no"`},
		{"permission", "permissions.handlePendingPermissionRequest", "result", `{"kind":"approve-once"}`},
		{"user_input", "ui.handlePendingUserInput", "response", `{"answer":"","wasFreeform":false}`},
		{"exit_plan_mode", "ui.handlePendingExitPlanMode", "response", `{"approved":false,"autoApproveEdits":false,"selectedAction":"exit_only","feedback":""}`},
		{"elicitation", "ui.handlePendingElicitation", "result", `{"action":"accept","content":{"count":0,"enabled":false,"text":"","large":9007199254740993}}`},
	}
	for index, tc := range cases {
		requestID := fmt.Sprintf("native-request-%d", index)
		frame := fmt.Sprintf(`{"method":"session.event","params":{"sessionId":%q,"event":{"type":%q,"data":{"requestId":%q}}}}`, a.currentNativeSessionID(), tc.kind+".requested", requestID)
		a.HandleOutput([]byte(frame))
		require.Equal(t, index+1, sink.PublishedControlCount())
		identifier := sink.LastPublishedControl().RequestID
		response := []byte(fmt.Sprintf(`{"response":{"request_id":%q,"response":%s}}`, identifier, tc.answer))
		require.NoError(t, a.SendRawInput(sink.Answer(identifier, response)))
		require.ErrorContains(t, a.SendRawInput(sink.Answer(identifier, response)), "no longer pending")
	}
	raw := readRecordedCopilotRequestLog(t, requestsPath)
	for index, tc := range cases {
		matched := false
		for line := range bytes.SplitSeq(bytes.TrimSpace(raw), []byte{'\n'}) {
			var request struct {
				Method string                     `json:"method"`
				Params map[string]json.RawMessage `json:"params"`
			}
			require.NoError(t, json.Unmarshal(line, &request))
			if request.Method == "session."+tc.method {
				matched = true
				require.JSONEq(t, fmt.Sprintf(`"native-request-%d"`, index), string(request.Params["requestId"]))
				require.Equal(t, tc.answer, string(request.Params[tc.field]))
			}
		}
		require.True(t, matched, tc.method)
	}
}

// Copilot can announce a waiting request again with other data under the
// same request ID, and the announcement replaces the request's instance. The
// runtime applies an answer to the request ID, so an answer reaches it only
// while the instance that it answers is current, and an answer that states no
// instance reaches nothing. The card of the replaced instance is withdrawn.
func TestNativeCopilotRefusesAnAnswerToAReplacedRequest(t *testing.T) {
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath},
	})
	sink := &agenttest.ControlSink{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-replaced", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: 30 * time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	asked := func(toolCallID string) []byte {
		return []byte(fmt.Sprintf(`{"method":"session.event","params":{"sessionId":%q,"event":{"type":"permission.requested","data":{"requestId":"permission","toolCallId":%q}}}}`,
			a.currentNativeSessionID(), toolCallID))
	}
	a.HandleOutput(asked("first"))
	require.Equal(t, 1, sink.PublishedControlCount())
	replaced := sink.LastPublishedControl()
	a.HandleOutput(asked("second"))
	require.Equal(t, 2, sink.PublishedControlCount())
	current := sink.LastPublishedControl()
	require.Equal(t, replaced.RequestID, current.RequestID)
	require.NotEmpty(t, current.InstanceID)
	require.NotEqual(t, replaced.InstanceID, current.InstanceID)
	require.Equal(t, []string{replaced.RequestID}, sink.CanceledControls(), "the card of the replaced instance is withdrawn")

	answer := []byte(fmt.Sprintf(`{"response":{"request_id":%q,"response":{"kind":"approve-once"}}}`, current.RequestID))
	require.ErrorIs(t, a.SendRawInput(agent.RawInput{Data: answer, ControlInstanceID: replaced.InstanceID}), agent.ErrControlInstanceReplaced)
	require.ErrorIs(t, a.SendRawInput(agent.RawInput{Data: answer}), agent.ErrControlInstanceUnstated)
	nativeAnswers := func() int {
		data := readRecordedCopilotRequestLog(t, requestsPath)
		return bytes.Count(data, []byte(`"method":"session.permissions.handlePendingPermissionRequest"`))
	}
	require.Zero(t, nativeAnswers(), "no answer reaches the request that replaced the answered one")
	require.NoError(t, a.SendRawInput(agent.RawInput{Data: answer, ControlInstanceID: current.InstanceID}))
	require.Equal(t, 1, nativeAnswers())
}

// startCopilotWithPlan starts an agent in the Plan session mode under permissionMode, on
// the fake runtime that env configures. A plan of the agent waits for approval. It
// returns the agent, its sink, and the path of the log that records each request.
func startCopilotWithPlan(t *testing.T, permissionMode string, env ...string) (*Agent, *agenttest.ControlSink, string) {
	t.Helper()
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
		Env:     append([]string{"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath}, env...),
	})
	sink := &agenttest.ControlSink{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-plan", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), APITimeout: 30 * time.Second,
		Options: optionmap.Map{
			copilotOptionSessionMode: contracts.CopilotModePlan, agent.OptionIDPermissionMode: permissionMode,
		},
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	a.HandleOutput(fmt.Appendf(nil,
		`{"method":"session.event","params":{"sessionId":%q,"event":{"type":"exit_plan_mode.requested","data":{"requestId":"plan","planContent":"# Ship it","recommendedAction":"interactive"}}}}`,
		a.currentNativeSessionID()))
	require.Equal(t, 1, sink.PublishedControlCount())
	return a, sink, requestsPath
}

// approveCopilotPlan answers the waiting plan with an approval.
func approveCopilotPlan(a *Agent, sink *agenttest.ControlSink) error {
	identifier := sink.LastPublishedControl().RequestID
	return a.SendRawInput(sink.Answer(identifier, fmt.Appendf(nil,
		`{"response":{"request_id":%q,"response":{"approved":true,"selectedAction":"interactive"}}}`, identifier)))
}

// copilotPlanRequests lists, in order, the permission modes that LeapMux sent and its
// answers to a plan. The startup sends the first permission mode.
func copilotPlanRequests(t *testing.T, requestsPath string) []string {
	t.Helper()
	var requests []string
	for _, request := range readRecordedCopilotRequests(t, requestsPath) {
		switch request.Method {
		case "session.permissions.setMode":
			requests = append(requests, fmt.Sprintf("permission mode %v", request.Params["mode"]))
		case "session.ui.handlePendingExitPlanMode":
			requests = append(requests, "plan answer")
		}
	}
	return requests
}

// The Worker applies the permission choice of a plan approval first and approves the
// plan second (PlanApprovalOptionsPrecedeExit). The waiting plan stays answerable across
// the change, and the exit, which ends the Plan session mode, keeps the chosen mode.
func TestNativeCopilotPlanApprovalContinuesUnderTheChosenPermissionMode(t *testing.T) {
	const (
		assisted = contracts.CopilotPermissionModeAssisted
		allowAll = contracts.CopilotPermissionModeAllowAll
	)
	for _, tc := range []struct {
		name, running, choice, want string
		requests                    []string
	}{
		{"Smart leaves Bypass", allowAll, assisted, assisted, []string{"permission mode " + allowAll, "permission mode " + assisted, "plan answer"}},
		{"Bypass leaves Smart", assisted, allowAll, allowAll, []string{"permission mode " + assisted, "permission mode " + allowAll, "plan answer"}},
		{"Unchanged keeps Bypass", allowAll, "", allowAll, []string{"permission mode " + allowAll, "plan answer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink, requestsPath := startCopilotWithPlan(t, tc.running)
			if options := (copilotProvider{}).PlanApprovalOptions(tc.choice); len(options) > 0 {
				result := a.UpdateSettings(options)
				require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)
			}
			require.NoError(t, approveCopilotPlan(a, sink))

			require.Eventually(t, func() bool {
				return a.SettingsSnapshot().SurfacedOptions[copilotOptionSessionMode] == contracts.CopilotModeInteractive && a.backgroundWork.Idle()
			}, 30*time.Second, time.Millisecond, "the exit ends the Plan session mode")
			require.Equal(t, tc.want, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
			require.Equal(t, tc.want, sink.LastSettingsRefresh().PermissionMode, "the refresh after the exit stores the chosen mode")
			require.Equal(t, tc.requests, copilotPlanRequests(t, requestsPath))
		})
	}
}

// An approval with Clear Context opens a new session, which takes over the Plan session
// mode. The settings of the approved plan must end that mode before the plan runs.
func TestNativeCopilotRunsAnApprovedPlanOutsideThePlanModeOfTheNewSession(t *testing.T) {
	const (
		assisted = contracts.CopilotPermissionModeAssisted
		allowAll = contracts.CopilotPermissionModeAllowAll
	)
	for name, tc := range map[string]struct{ choice, want string }{
		"a permission choice": {assisted, assisted},
		"Unchanged":           {"", allowAll},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _ := startCopilotWithPlan(t, allowAll)
			planned := a.currentNativeSessionID()
			executing, err := a.ClearContext("")
			require.NoError(t, err)
			require.NotEqual(t, planned, executing)
			require.Equal(t, contracts.CopilotModePlan, a.SettingsSnapshot().SurfacedOptions[copilotOptionSessionMode], "a clear keeps the settings of the session")

			options := (copilotProvider{}).PlanExecutionOptions(tc.choice)
			result := a.UpdateSettings(options)
			for key := range options {
				require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[key].State, key)
			}
			require.Equal(t, contracts.CopilotModeInteractive, result.SurfacedOptions[copilotOptionSessionMode])
			require.Equal(t, tc.want, result.SurfacedOptions[agent.OptionIDPermissionMode])
		})
	}
}

// The Worker approves the plan only under a confirmed permission mode, so a mode that
// Copilot refuses, or whose result LeapMux cannot read, must not settle as confirmed.
// The plan stays open for another answer.
func TestNativeCopilotKeepsThePlanOpenWhenThePermissionChoiceIsNotConfirmed(t *testing.T) {
	const allowAll = contracts.CopilotPermissionModeAllowAll
	refuse := "LEAPMUX_TEST_COPILOT_REFUSE_MODE=" + contracts.CopilotPermissionModeAssisted
	for _, tc := range []struct {
		name string
		env  []string
	}{
		{name: "a refusal", env: []string{refuse}},
		{name: "an error reply", env: []string{refuse, "LEAPMUX_TEST_COPILOT_REFUSAL=error"}},
		// The startup reads the permission mode twice: once for the open session, and once
		// after it set the stored settings.
		{name: "an unreadable result", env: []string{"LEAPMUX_TEST_COPILOT_FAIL_PERMISSION_READS_AFTER=2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink, requestsPath := startCopilotWithPlan(t, allowAll, tc.env...)
			result := a.UpdateSettings((copilotProvider{}).PlanApprovalOptions(contracts.CopilotPermissionModeAssisted))
			require.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDPermissionMode].State)
			require.Equal(t, []string{"permission mode " + allowAll, "permission mode " + contracts.CopilotPermissionModeAssisted},
				copilotPlanRequests(t, requestsPath))
			require.Empty(t, sink.CanceledControls(), "the prompt of the plan stays")
			require.NoError(t, approveCopilotPlan(a, sink), "the plan takes another answer")
		})
	}
}

// deliverCopilotControl answers one pending permission request and reports the value
// the runtime received.
func deliverCopilotControl(t *testing.T, a *Agent, sink *agenttest.ControlSink, answer string) string {
	t.Helper()
	identifier := sink.LastPublishedControl().RequestID
	require.NoError(t, a.SendRawInput(sink.Answer(identifier, fmt.Appendf(nil, `{"response":{"request_id":%q,"response":%s}}`, identifier, answer))))
	raw, err := a.SendRequest("probe.lastControlValue", json.RawMessage(`{}`), time.Second)
	require.NoError(t, err)
	var probe struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(raw, &probe))
	return probe.Value
}

func startCopilotForControls(t *testing.T, env ...string) (*Agent, *agenttest.ControlSink) {
	t.Helper()
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: env,
	})
	sink := &agenttest.ControlSink{}
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-control-location", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: 2 * time.Second,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	a := provider.(*Agent)
	announceCopilotPermission(t, a, "request")
	return a, sink
}

// announceCopilotPermission delivers one native permission request to the agent.
func announceCopilotPermission(t *testing.T, a *Agent, requestID string) {
	t.Helper()
	a.HandleOutput(fmt.Appendf(nil,
		`{"method":"session.event","params":{"sessionId":%q,"event":{"type":"permission.requested","data":{"requestId":%q,"permissionRequest":{"kind":"read","path":"/project/main.go"}}}}}`,
		a.currentNativeSessionID(), requestID))
}

// Only the runtime can turn a working directory into its own location key, so the
// agent resolves it at delivery and leaves every other value in the answer alone.
func TestNativeCopilotProjectApprovalCarriesTheResolvedLocation(t *testing.T) {
	a, sink := startCopilotForControls(t)
	delivered := deliverCopilotControl(t, a, sink,
		`{"kind":"approve-for-location","approval":{"kind":"read"},"unknown":9007199254740993,"empty":""}`)
	require.Contains(t, delivered, `"locationKey":"location-`+a.opts.WorkingDir+`"`)
	require.Contains(t, delivered, `"unknown":9007199254740993`, "the untouched fields keep their exact bytes")
	require.Contains(t, delivered, `"empty":""`)
}

// An answer that already names its location, and every other decision, reaches the
// runtime byte for byte.
func TestNativeCopilotOtherApprovalsPassThroughUnchanged(t *testing.T) {
	a, sink := startCopilotForControls(t)
	for index, answer := range []string{
		`{"kind":"approve-once"}`,
		`{"kind":"approve-for-session","approval":{"kind":"read"}}`,
		`{"kind":"approve-for-location","approval":{"kind":"read"},"locationKey":"already-resolved"}`,
		`{"kind":"reject","feedback":""}`,
	} {
		// Each answered request is completed by the runtime, so the next decision
		// needs a request of its own.
		announceCopilotPermission(t, a, fmt.Sprintf("request-%d", index))
		require.JSONEq(t, answer, deliverCopilotControl(t, a, sink, answer), answer)
	}
}

// A directory the runtime resolves to no location refuses the delivery. Sending an
// approval with no location would address it to nothing.
func TestNativeCopilotProjectApprovalNeedsALocation(t *testing.T) {
	a, sink := startCopilotForControls(t, "LEAPMUX_TEST_COPILOT_NO_LOCATION=1")
	identifier := sink.LastPublishedControl().RequestID
	err := a.SendRawInput(sink.Answer(identifier, fmt.Appendf(nil,
		`{"response":{"request_id":%q,"response":{"kind":"approve-for-location","approval":{"kind":"read"}}}}`, identifier)))

	require.ErrorContains(t, err, "no permission location")
}

func TestAutoModeSwitchAnswerCallsTheMethod(t *testing.T) {
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	a, sink := startCopilotForControls(t, "LEAPMUX_TEST_COPILOT_SESSION_REQUESTS="+requestsPath)
	a.HandleOutput(fmt.Appendf(nil, `{"method":"session.event","params":{"sessionId":%q,"event":{"type":"auto_mode_switch.requested","data":{"requestId":"switch-1"}}}}`, a.currentNativeSessionID()))
	request := sink.LastPublishedControl()
	resolution, claimed := copilotResolveControlAnswer(agenttest.ControlResponseContextOf(request.Payload, request.RequestID,
		agent.ControlAnswer{Content: copilotAnswer(request.RequestID, map[string]any{"behavior": "deny"})}))
	require.True(t, claimed)
	require.False(t, resolution.Withhold)
	require.NoError(t, a.SendRawInput(sink.Answer(request.RequestID, resolution.Content)))
	raw := readRecordedCopilotRequestLog(t, requestsPath)
	var calls []json.RawMessage
	for line := range bytes.SplitSeq(bytes.TrimSpace(raw), []byte{'\n'}) {
		var request struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(line, &request))
		if request.Method == "session.ui.handlePendingAutoModeSwitch" {
			calls = append(calls, request.Params)
		}
	}
	require.Len(t, calls, 1)
	require.JSONEq(t, fmt.Sprintf(`{"sessionId":%q,"requestId":"switch-1","response":"no"}`, a.currentNativeSessionID()), string(calls[0]))
}

func TestSamplingAllowRunsTheInferenceThenResolves(t *testing.T) {
	testSamplingDecision(t, "allow", "success")
}

func TestSamplingDenyRejectsWithoutAResponse(t *testing.T) {
	testSamplingDecision(t, "deny", "success")
}

func TestSamplingFailedInferenceRejects(t *testing.T) {
	for _, action := range []string{"failure", "cancelled"} {
		t.Run(action, func(t *testing.T) { testSamplingDecision(t, "allow", action) })
	}
}

func testSamplingDecision(t *testing.T, decision, action string) {
	t.Helper()
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	a, sink := startCopilotForControls(t, "LEAPMUX_TEST_COPILOT_SESSION_REQUESTS="+requestsPath, "LEAPMUX_TEST_COPILOT_SAMPLING_ACTION="+action)
	// Trimmed from .tmp/verify-c29/copilot/round2/mcp/frames.jsonl.
	data := `{"requestId":"sample-1","serverName":"sampler","mcpRequestId":"sampling-1","request":{"messages":[{"role":"user","content":{"type":"text","text":"Reply with SAMPLED."}}],"maxTokens":20}}`
	a.HandleOutput(fmt.Appendf(nil, `{"method":"session.event","params":{"sessionId":%q,"event":{"type":"sampling.requested","data":%s,"ephemeral":true}}}`, a.currentNativeSessionID(), data))
	require.Equal(t, 2, sink.PublishedControlCount())
	request := sink.LastPublishedControl()
	resolution, claimed := copilotResolveControlAnswer(agenttest.ControlResponseContextOf(request.Payload, request.RequestID,
		agent.ControlAnswer{Content: copilotAnswer(request.RequestID, map[string]any{"behavior": decision})}))
	require.True(t, claimed)
	require.False(t, resolution.Withhold)
	uncertain := decision == "allow" && action != "success" && action != "failure" && action != "cancelled"
	responseErr := a.SendRawInput(sink.Answer(request.RequestID, resolution.Content))
	if uncertain {
		require.ErrorIs(t, responseErr, agent.ErrDeliveryUncertain)
		require.ErrorContains(t, a.SendRawInput(sink.Answer(request.RequestID, resolution.Content)), "no longer pending")
	} else {
		require.NoError(t, responseErr)
	}
	raw := readRecordedCopilotRequestLog(t, requestsPath)
	var methods []string
	var result map[string]json.RawMessage
	for line := range bytes.SplitSeq(bytes.TrimSpace(raw), []byte{'\n'}) {
		var call struct {
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(line, &call))
		switch call.Method {
		case "session.mcp.executeSampling":
			methods = append(methods, call.Method)
			require.JSONEq(t, `"leapmux-sampling-sample-1"`, string(call.Params["requestId"]))
			require.JSONEq(t, `"sampling-1"`, string(call.Params["mcpRequestId"]))
			require.JSONEq(t, `"sampler"`, string(call.Params["serverName"]))
			require.JSONEq(t, `{"messages":[{"role":"user","content":{"type":"text","text":"Reply with SAMPLED."}}],"maxTokens":20}`, string(call.Params["request"]))
		case "session.ui.handlePendingSampling":
			methods = append(methods, call.Method)
			result = call.Params
		}
	}
	if uncertain {
		require.Equal(t, []string{"session.mcp.executeSampling"}, methods)
		require.Nil(t, result)
		return
	}
	if decision == "allow" {
		require.Equal(t, []string{"session.mcp.executeSampling", "session.ui.handlePendingSampling"}, methods)
	} else {
		require.Equal(t, []string{"session.ui.handlePendingSampling"}, methods)
	}
	require.JSONEq(t, `"sample-1"`, string(result["requestId"]))
	if decision == "allow" && action == "success" {
		require.JSONEq(t, `{"role":"assistant","content":{"type":"text","text":"SAMPLED"},"model":"mock-model"}`, string(result["response"]))
	} else {
		require.NotContains(t, result, "response")
	}
}

func TestSamplingMalformedResultDoesNotRepeatTheInference(t *testing.T) {
	for _, action := range []string{"unknown", "missing-result", "malformed"} {
		t.Run(action, func(t *testing.T) { testSamplingDecision(t, "allow", action) })
	}
}
