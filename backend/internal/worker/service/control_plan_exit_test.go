package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const planExitSession = "plan-session"

// planExitAgent is a running agent that confirms mode as its permission mode.
type planExitAgent struct {
	*agenttest.RunningAgent
	provider leapmuxv1.AgentProvider
	mode     string
}

func (a *planExitAgent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	return testRegistry.StaticOptionGroups(a.provider)
}

func (a *planExitAgent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(map[string]string{agent.OptionIDPermissionMode: a.mode})
}

// deferringPlanExitAgent records the mode and the report of each deferred plan exit.
type deferringPlanExitAgent struct {
	planExitAgent
	modes   []string
	settled func(error)
}

func (a *deferringPlanExitAgent) DeferPlanExitMode(mode string, settled func(error)) {
	a.modes, a.settled = append(a.modes, mode), settled
}

// reportingPlanExitAgent returns to exitMode after a plan.
type reportingPlanExitAgent struct {
	planExitAgent
	exitMode string
}

func (a *reportingPlanExitAgent) PlanExitMode() string { return a.exitMode }

// startPlanExitAgent registers running as the process of agent-1.
func startPlanExitAgent(t *testing.T, svc *Service, running agent.Agent, provider leapmuxv1.AgentProvider) agent.ProviderServices {
	t.Helper()
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", provider)
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{AgentID: "agent-1", AgentProvider: provider, WorkingDir: t.TempDir()}, sink,
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return running, nil })
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAgent("agent-1") })
	return sink
}

// createPlanningAgent stores agent-1 in the permission mode plan, and a request of its session
// to leave plan mode with plan.
func createPlanningAgent(t *testing.T, svc *Service, provider leapmuxv1.AgentProvider, plan string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
		Options: marshalOptions(map[string]string{agent.OptionIDPermissionMode: "plan"}),
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: planExitSession}))
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: planExitSession, RequestID: "exit", ClaimToken: "claim", Plan: plan,
		Payload: []byte(`{"type":"control_request","request_id":"exit","id":7,"method":"interaction/requestUserInput",` +
			`"request":{"tool_name":"ExitPlanMode","tool_use_id":"call-exit","input":{}}}`),
	})
	svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
}

// answerPlanExit approves the request of createPlanningAgent with settings, or rejects it when
// settings is nil.
func answerPlanExit(t *testing.T, svc *Service, settings *leapmuxv1.PlanApprovalSettings) string {
	t.Helper()
	content := agent.AllowResponse("exit", nil)
	if settings == nil {
		content = agent.DenyResponse("exit", "")
	}
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "exit", workerAnswer{claimToken: "claim", content: content, planApproval: settings})
	return errText
}

// planExitErrors lists the error texts that the chat of agent-1 shows.
func planExitErrors(t *testing.T, svc *Service) []string {
	t.Helper()
	var texts []string
	for _, notice := range findNotificationsByType(readAllNotifications(t, svc.Queries, "agent-1"), contracts.NotificationTypeAgentError) {
		texts = append(texts, notice[contracts.NotificationFieldError].(string))
	}
	return texts
}

// planExitModeChanges lists the changes of the permission mode that the chat of agent-1 shows.
func planExitModeChanges(t *testing.T, svc *Service) []string {
	t.Helper()
	var changes []string
	for _, notice := range findNotificationsByType(readAllNotifications(t, svc.Queries, "agent-1"), contracts.NotificationTypeSettingsChanged) {
		change := notice[contracts.NotificationFieldChanges].(map[string]any)[agent.OptionIDPermissionMode].(map[string]any)
		changes = append(changes, change[contracts.NotificationFieldOld].(string)+" to "+change[contracts.NotificationFieldNew].(string))
	}
	return changes
}

// ZCode turns plan mode off with each mode request, so a mode that arrives before its
// ExitPlanMode ran fails the exit. The running agent gets the chosen mode, and it alone says what
// runs. The stored mode must not state the choice before that.
func TestPlanApprovalHandsTheModeToAnAgentThatAppliesItAfterTheExit(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	for _, tc := range []struct{ name, choice, want string }{
		{"a choice", contracts.ZCodeModeYolo, contracts.ZCodeModeYolo},
		{"Unchanged takes the exit mode of ZCode", "", contracts.ZCodeModeBuild},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			createPlanningAgent(t, svc, provider, "# Ship it")
			running := &deferringPlanExitAgent{planExitAgent: planExitAgent{agenttest.NewRunningAgent("agent-1"), provider, contracts.ZCodeModePlan}}
			sink := startPlanExitAgent(t, svc, running, provider)

			require.Empty(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: tc.choice}))
			require.Equal(t, []string{tc.want}, running.modes)
			require.Equal(t, contracts.ZCodeModePlan, storedPermissionMode(t, svc, "agent-1"), "the agent still plans")

			running.mode = tc.want
			sink.PersistSettingsRefresh(running.SettingsSnapshot().SurfacedOptions)
			running.settled(nil)
			assert.Equal(t, tc.want, storedPermissionMode(t, svc, "agent-1"))
			assert.Equal(t, []string{contracts.ZCodeModePlan + " to " + tc.want}, planExitModeChanges(t, svc))
			assert.Empty(t, planExitErrors(t, svc))
		})
	}
}

func TestPlanRejectionHandsNoModeToTheAgent(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	svc, _, _ := setupTestService(t)
	createPlanningAgent(t, svc, provider, "# Ship it")
	running := &deferringPlanExitAgent{planExitAgent: planExitAgent{agenttest.NewRunningAgent("agent-1"), provider, contracts.ZCodeModePlan}}
	startPlanExitAgent(t, svc, running, provider)
	require.Empty(t, answerPlanExit(t, svc, nil))
	assert.Empty(t, running.modes)
	assert.Equal(t, contracts.ZCodeModePlan, storedPermissionMode(t, svc, "agent-1"))
}

// The approval reached the agent, so a refused mode cannot keep it back. The user must learn
// that the agent runs another mode, and which one.
func TestPlanApprovalReportsAModeThatTheAgentRefusedAfterTheExit(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	svc, _, _ := setupTestService(t)
	createPlanningAgent(t, svc, provider, "# Ship it")
	running := &deferringPlanExitAgent{planExitAgent: planExitAgent{agenttest.NewRunningAgent("agent-1"), provider, contracts.ZCodeModePlan}}
	sink := startPlanExitAgent(t, svc, running, provider)
	require.Empty(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.ZCodeModeYolo}))

	running.mode = contracts.ZCodeModeBuild
	sink.PersistSettingsRefresh(running.SettingsSnapshot().SurfacedOptions)
	running.settled(errors.New("the workspace does not allow yolo."))
	assert.Equal(t, []string{
		"The plan is approved, but the agent did not switch to Yolo: the workspace does not allow yolo. It continues in Build. To switch, select the mode again.",
	}, planExitErrors(t, svc))
	assert.Equal(t, []string{contracts.ZCodeModePlan + " to " + contracts.ZCodeModeBuild}, planExitModeChanges(t, svc))
	assert.Equal(t, contracts.ZCodeModeBuild, storedPermissionMode(t, svc, "agent-1"), "the settings state what runs")
}

// The report of an exit can arrive after its session is gone. It describes nothing that the
// user still sees.
func TestPlanExitReportOfAnotherSessionOrAnEndedProcessIsDropped(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	for name, end := range map[string]func(t *testing.T, svc *Service){
		"another session": func(t *testing.T, svc *Service) {
			require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "next-session"}))
		},
		"an ended process": func(_ *testing.T, svc *Service) { svc.Agents.StopAndWaitAgent("agent-1") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			createPlanningAgent(t, svc, provider, "# Ship it")
			running := &deferringPlanExitAgent{planExitAgent: planExitAgent{agenttest.NewRunningAgent("agent-1"), provider, contracts.ZCodeModePlan}}
			startPlanExitAgent(t, svc, running, provider)
			require.Empty(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.ZCodeModeYolo}))
			end(t, svc)
			running.settled(errors.New("refused"))
			assert.Empty(t, planExitErrors(t, svc))
			assert.Empty(t, planExitModeChanges(t, svc))
		})
	}
}

// Claude Code returns to the mode from before the plan and reports it. A stored guess, such as
// Accept Edits, would hide that the agent runs in Bypass Permissions.
func TestPlanApprovalLeavesTheModeToAnAgentThatReportsIt(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	for _, choice := range []string{"", contracts.ClaudeModeAuto} {
		t.Run("choice "+choice, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			createPlanningAgent(t, svc, provider, "# Ship it")
			running := &reportingPlanExitAgent{planExitAgent: planExitAgent{agenttest.NewRunningAgent("agent-1"), provider, contracts.ClaudeModePlan}, exitMode: contracts.ClaudeModeBypassPermissions}
			sink := startPlanExitAgent(t, svc, running, provider)
			// The report can reach the Worker before the answer is recorded.
			svc.sendControlResponseFn = func(string, agent.RawInput) error {
				sink.UpdatePermissionMode(contracts.ClaudeModeBypassPermissions)
				return nil
			}
			require.Empty(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: choice}))
			assert.Equal(t, contracts.ClaudeModeBypassPermissions, storedPermissionMode(t, svc, "agent-1"))
			assert.Equal(t, []string{contracts.ClaudeModePlan + " to " + contracts.ClaudeModeBypassPermissions}, planExitModeChanges(t, svc))
		})
	}
}

// Clear Context ends the session before it leaves plan mode, so the queued plan states the mode
// of the fresh session: the choice of the user, or else the mode from before the plan. The
// session that wrote the plan still plans, so the stored mode stays.
func TestPlanApprovalWithClearContextTakesTheModeFromBeforeThePlan(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	for _, tc := range []struct{ name, choice, before, want string }{
		{"a choice", contracts.ClaudeModeAuto, contracts.ClaudeModeDontAsk, contracts.ClaudeModeAuto},
		{"Unchanged", "", contracts.ClaudeModeDontAsk, contracts.ClaudeModeDontAsk},
		{"Unchanged in an agent that started in plan mode", "", "", contracts.ClaudeModeDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			createPlanningAgent(t, svc, provider, "# Ship it")
			running := &reportingPlanExitAgent{planExitAgent: planExitAgent{agenttest.NewRunningAgent("agent-1"), provider, contracts.ClaudeModePlan}, exitMode: tc.before}
			startPlanExitAgent(t, svc, running, provider).UpdatePlan([]byte("# Ship it"), leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, "Ship it")
			_, err := svc.InputQueue.SetPaused(t.Context(), "agent-1", true)
			require.NoError(t, err)
			require.Empty(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: tc.choice, ClearContext: true}))
			snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, tc.want, snapshot.Items[0].TargetMode)
			assert.Contains(t, snapshot.Items[0].TextPreview, "# Ship it")
			assert.Equal(t, contracts.ClaudeModePlan, storedPermissionMode(t, svc, "agent-1"))
		})
	}
}

// Without a copy of the plan, the fresh session would get no plan. The approval must fail while
// the user can still answer it in another way.
func TestPlanApprovalWithClearContextIsRefusedWithoutThePlan(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	svc, _, _ := setupTestService(t)
	createPlanningAgent(t, svc, provider, "")
	require.Contains(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.ClaudeModeAuto, ClearContext: true}), "Turn off Clear Context")
	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "exit")
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
	assert.Equal(t, contracts.ClaudeModePlan, storedPermissionMode(t, svc, "agent-1"))

	require.Empty(t, answerPlanExit(t, svc, &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.ClaudeModeAuto}), "the plan takes another answer")
}

// planRequestCase is a request of a provider for the approval of a plan. Claude Code waits for
// its answer, and LeapMux answers the request of Codex itself.
type planRequestCase struct {
	provider leapmuxv1.AgentProvider
	payload  string
}

var planRequestCases = map[string]planRequestCase{
	"a plan exit":   {leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, `{"type":"control_request","request_id":%q,"request":{"tool_name":"ExitPlanMode","tool_use_id":"call-exit","input":{}}}`},
	"a plan prompt": {leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, `{"type":"control_request","request_id":%q,"request":{"tool_name":"CodexPlanModePrompt","input":{}}}`},
}

// planRequestRig is an agent whose sink publishes plans and the requests for their approval.
type planRequestRig struct {
	t    *testing.T
	svc  *Service
	sink agent.ProviderServices
	tc   planRequestCase
}

func newPlanRequestRig(t *testing.T, tc planRequestCase) *planRequestRig {
	t.Helper()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: tc.provider}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: planExitSession}))
	_, err := svc.InputQueue.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", tc.provider)
	sink.UpdateSessionID(planExitSession)
	return &planRequestRig{t: t, svc: svc, sink: sink, tc: tc}
}

// save saves plan, as a provider does before it publishes the request.
func (r *planRequestRig) save(plan, title string) {
	r.t.Helper()
	r.sink.UpdatePlan([]byte(plan), leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, title)
}

// request publishes a request for the approval of plan.
func (r *planRequestRig) request(requestID, plan string) {
	r.t.Helper()
	require.NoError(r.t, r.sink.PublishControlRequest(agent.ControlRequest{RequestID: requestID, Payload: fmt.Appendf(nil, r.tc.payload, requestID), Plan: plan}))
}

// approve approves the request with Clear Context.
func (r *planRequestRig) approve(requestID string) (leapmuxv1.ControlResponseState, string) {
	r.t.Helper()
	pending := requireLookupControlRequest(r.t, r.t.Context(), r.svc.Output, "agent-1", requestID)
	return deliverControlAnswerForTest(r.t, r.svc, "agent-1", requestID, workerAnswer{
		claimToken: pending.ClaimToken, content: agent.AllowResponse(requestID, nil), planApproval: &leapmuxv1.PlanApprovalSettings{ClearContext: true},
	})
}

func (r *planRequestRig) planFile() string {
	r.t.Helper()
	return requireAgentRow(r.t, r.svc, "agent-1").PlanFilePath
}

// queued lists the texts that wait for the agent.
func (r *planRequestRig) queued() []string {
	r.t.Helper()
	snapshot, err := r.svc.InputQueue.Snapshot(r.t.Context(), "agent-1")
	require.NoError(r.t, err)
	var texts []string
	for _, item := range snapshot.Items {
		texts = append(texts, item.TextPreview)
	}
	return texts
}

// An approval with Clear Context runs the plan of its own request. When LeapMux has no text of
// that plan, an older saved plan must not stand in for it: the user approved something else.
func TestPlanApprovalWithClearContextNeverRunsAnOlderPlan(t *testing.T) {
	t.Parallel()
	for name, tc := range planRequestCases {
		for _, unknown := range []string{"", " \n\t"} {
			t.Run(fmt.Sprintf("%s %q", name, unknown), func(t *testing.T) {
				t.Parallel()
				rig := newPlanRequestRig(t, tc)
				rig.save("# Older plan", "Older plan")
				older := rig.planFile()
				require.NotEmpty(t, older)

				rig.request("newer", unknown)
				state, errText := rig.approve("newer")
				require.Equal(t, errPlanNotSaved.Error(), errText)
				require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state, "the user can answer the plan in another way")
				requireLookupControlRequest(t, t.Context(), rig.svc.Output, "agent-1", "newer")
				require.Empty(t, rig.queued())

				// The older plan is not the current one any more, and its file stays.
				require.Empty(t, rig.planFile())
				content, err := os.ReadFile(older)
				require.NoError(t, err)
				require.Equal(t, "# Older plan", string(content))
				updates := findNotificationsByType(readAllNotifications(t, rig.svc.Queries, "agent-1"), contracts.NotificationTypePlanUpdated)
				require.NotEmpty(t, updates)
				require.Equal(t, map[string]any{
					contracts.NotificationFieldType: contracts.NotificationTypePlanUpdated, contracts.NotificationFieldPlanTitle: "", contracts.NotificationFieldPlanFilePath: "",
				}, updates[len(updates)-1], "a client drops the older plan file")

				// A later request that states the older plan again works as any other.
				rig.save("# Older plan", "Older plan")
				rig.request("restated", "# Older plan")
				_, errText = rig.approve("restated")
				require.Empty(t, errText)
				require.Len(t, rig.queued(), 1)
				require.Contains(t, rig.queued()[0], "# Older plan")
				require.Contains(t, rig.queued()[0], "The plan is stored at "+rig.planFile())
			})
		}
	}
}

// The saved plan can change while a request waits, as when the agent writes its next plan. The
// approval still runs the plan that the user read.
func TestPlanApprovalWithClearContextRunsThePlanOfItsRequest(t *testing.T) {
	t.Parallel()
	for name, tc := range planRequestCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newPlanRequestRig(t, tc)
			rig.save("# Approved plan", "Approved plan")
			rig.request("open", "# Approved plan")
			rig.save("# Next plan", "Next plan")
			_, errText := rig.approve("open")
			require.Empty(t, errText)
			require.Len(t, rig.queued(), 1)
			require.Contains(t, rig.queued()[0], "# Approved plan")
			require.NotContains(t, rig.queued()[0], "Next plan")
			require.NotContains(t, rig.queued()[0], "The plan is stored at", "the saved file holds another plan")
		})
	}
}

// A plan that LeapMux could not save can still run, because the request states it. The older file
// must not pass for it.
func TestPlanRequestEndsTheLinkToASavedPlanThatIsAnother(t *testing.T) {
	t.Parallel()
	for name, tc := range planRequestCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newPlanRequestRig(t, tc)
			rig.save("# Older plan", "Older plan")
			rig.request("unsaved", "# Newer plan")
			require.Empty(t, rig.planFile())
			_, errText := rig.approve("unsaved")
			require.Empty(t, errText)
			require.Len(t, rig.queued(), 1)
			require.Contains(t, rig.queued()[0], "# Newer plan")
			require.NotContains(t, rig.queued()[0], "Older plan")
		})
	}
}

func TestPlanLinkSurvivesItsOwnRequestAndOtherRequests(t *testing.T) {
	t.Parallel()
	rig := newPlanRequestRig(t, planRequestCases["a plan exit"])
	rig.save("# Ship it", "Ship it")
	saved := rig.planFile()
	rig.request("plan", "# Ship it")
	require.NoError(t, rig.sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "tool", Payload: []byte(`{"type":"control_request","request_id":"tool","request":{"tool_name":"Bash","input":{"command":"ls"}}}`),
	}))
	require.Equal(t, saved, rig.planFile())
	updates := findNotificationsByType(readAllNotifications(t, rig.svc.Queries, "agent-1"), contracts.NotificationTypePlanUpdated)
	require.Len(t, updates, 1, "only the saved plan is announced")
}

// An agent can announce a waiting request again, and its plan file can hold another plan by then.
// The payload is the same, so only the plan tells the two apart. The prompt of the first plan must
// not approve the second one.
func TestPlanRequestWithAnotherPlanIsANewInstance(t *testing.T) {
	t.Parallel()
	rig := newPlanRequestRig(t, planRequestCases["a plan exit"])
	token := func(plan string) string {
		rig.request("plan", plan)
		return requireLookupControlRequest(t, t.Context(), rig.svc.Output, "agent-1", "plan").ClaimToken
	}
	first := token("# First")
	require.Equal(t, first, token("# First"), "the same announcement keeps the prompt")
	require.NotEqual(t, first, token("# Second"))
	_, errText := rig.approve("plan")
	require.Empty(t, errText)
	require.Len(t, rig.queued(), 1)
	require.Contains(t, rig.queued()[0], "# Second")
}
