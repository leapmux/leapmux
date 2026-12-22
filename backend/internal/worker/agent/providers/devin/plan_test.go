package devin

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// leavePlanMode feeds the call that leaves the Plan mode, and the request for the approval.
func (p *devinPeer) leavePlanMode(planFile string) {
	p.t.Helper()
	p.update(toolCall("call_2", "exit_plan_mode", map[string]any{}, nil))
	p.update(toolCall("call_2", "exit_plan_mode", map[string]any{}, map[string]any{devinMetaPlanFilePath: planFile, "cognition.ai/isExitPlan": true}))
	p.agent.HandleOutput(planRequest(p.t))
}

func (p *devinPeer) plans() []string {
	return assembledTexts(&p.sink.Sink, agent.AssembledMessageKindPlan)
}

// The request states no plan. It is in the file that the call states.
func TestDevinPlanApprovalShowsThePlanFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "plan-1.md")
	agenttest.WriteFixtureFile(t, path, "# The plan\n\n1. Do a thing\n")
	p := newDevinPeer(t, nil)
	p.prompt("plan it")

	p.leavePlanMode(path)

	assert.Equal(t, []string{"# The plan\n\n1. Do a thing\n"}, p.plans())
	assert.Equal(t, 1, p.sink.PublishedControlCount())
	assert.Equal(t, "# The plan\n\n1. Do a thing\n", agenttest.RequestedPlanOf(devinProvider{}, p.sink.LastPublishedControl()))
	p.agent.stateMu.Lock()
	defer p.agent.stateMu.Unlock()
	assert.Empty(t, p.agent.calls.plans)
}

// The plan on disk is the newest one: the user can edit it, and so can the model after a refusal.
func TestDevinSecondPlanApprovalReadsTheFileAgain(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "plan-1.md")
	agenttest.WriteFixtureFile(t, path, "# One\n")
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.leavePlanMode(path)
	p.update(toolUpdate("call_2", "failed", nil))
	agenttest.WriteFixtureFile(t, path, "# Two\n")
	p.leavePlanMode(path)
	assert.Equal(t, []string{"# One\n", "# Two\n"}, p.plans())
}

// A plan that LeapMux cannot read must not pass for the plan of an earlier request.
func TestDevinPlanApprovalWithoutAReadablePlanStatesNone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	good, empty, long := filepath.Join(dir, "good.md"), filepath.Join(dir, "empty.md"), filepath.Join(dir, "long.md")
	agenttest.WriteFixtureFile(t, good, "# Older plan\n")
	agenttest.WriteFixtureFile(t, empty, " \n")
	agenttest.WriteFixtureFile(t, long, strings.Repeat("a", providerkit.PlanReadLimit+1))
	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "none.md"), "empty": empty, "too long": long, "no path": "", "relative path": "plan.md", "a directory": dir,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			p.prompt("plan it")
			p.leavePlanMode(good)
			p.update(toolUpdate("call_2", "failed", nil))
			assert.Equal(t, "# Older plan\n", agenttest.RequestedPlanOf(devinProvider{}, p.sink.LastPublishedControl()))

			p.agent.WithdrawOutstandingControlRequest(p.sink.LastPublishedControl().RequestID)
			p.leavePlanMode(path)
			assert.Equal(t, []string{"# Older plan\n"}, p.plans(), "a plan that LeapMux cannot read draws no row")
			assert.Equal(t, 2, p.sink.PublishedControlCount(), "the user can still answer")
			assert.Empty(t, strings.TrimSpace(agenttest.RequestedPlanOf(devinProvider{}, p.sink.LastPublishedControl())))
		})
	}
}

// A model can leave the Plan mode without a plan file, and state a summary in the call.
func TestDevinPlanApprovalShowsTheSummaryInPlaceOfAMissingFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "plan-1.md")
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	leave := func() {
		p.update(toolCall("call_2", "exit_plan_mode", map[string]any{"plan": "Change one file."}, map[string]any{devinMetaPlanFilePath: path}))
		p.agent.HandleOutput(planRequest(t))
	}
	leave()
	assert.Equal(t, []string{"Change one file."}, p.plans())
	agenttest.WriteFixtureFile(t, path, "# The plan\n")
	leave()
	assert.Equal(t, []string{"Change one file.", "# The plan\n"}, p.plans(), "the file is the plan that Devin gives the model")
}

// Devin states no path for a session whose model never wrote the plan file.
func TestDevinPlanApprovalShowsTheSummaryWithoutAPath(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	for range 2 {
		p.update(toolCall("call_2", "exit_plan_mode", map[string]any{"plan": "Change one file."}, nil))
	}
	p.agent.HandleOutput(planRequest(t))
	assert.Equal(t, []string{"Change one file."}, p.plans())
}

// Only the call that leaves the Plan mode states a plan.
func TestDevinReadsNoPlanFromAnotherCall(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("run it")
	p.update(toolCall("call_1", "mcp_call_tool", map[string]any{"plan": "Not a plan."}, nil))
	p.agent.stateMu.Lock()
	defer p.agent.stateMu.Unlock()
	assert.Empty(t, p.agent.calls.plans)
}

func TestDevinToolPermissionReadsNoPlan(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("run it")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "ls"}, nil))
	p.agent.HandleOutput(permissionRequest(t, 5, "call_1", nil, "allow_once", "reject_once"))
	assert.Empty(t, p.plans())
}

// mode feeds a mode that Devin reports.
func (p *devinPeer) mode(modeID string) {
	p.t.Helper()
	p.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": modeID})
}

// deferPlanExit hands Devin the mode of an approved plan, and returns the outcomes that the agent reports.
func (p *devinPeer) deferPlanExit(mode string) <-chan error {
	outcomes := make(chan error, 2)
	p.agent.DeferPlanExitMode(mode, func(refusal error) { outcomes <- refusal })
	return outcomes
}

func (p *devinPeer) awaitOutcome(outcomes <-chan error) error {
	p.t.Helper()
	select {
	case refusal := <-outcomes:
		return refusal
	case <-time.After(devinTestWait):
		p.t.Fatal("the agent did not report the outcome of the plan exit")
		return nil
	}
}

// Devin selects the mode of its own option after the answer, so a mode that LeapMux sent before it would not stay.
func TestDevinPlanExitModeWaitsForTheEndOfThePlanMode(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	outcomes := p.deferPlanExit("smart")
	assert.Empty(t, p.sent(acp.MethodSessionSetMode), "the Plan mode did not end")

	p.mode("accept-edits")
	assert.Equal(t, map[string]any{"sessionId": devinTestSession, "modeId": "smart"}, p.await(acp.MethodSessionSetMode).Params)
	require.NoError(t, p.awaitOutcome(outcomes))
	assert.Equal(t, "smart", p.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])

	p.mode("smart")
	p.mode("accept-edits")
	assert.Len(t, p.sent(acp.MethodSessionSetMode), 1, "a later change of the user stays")
	assert.Empty(t, outcomes, "one approval has one outcome")
}

func TestDevinPlanExitModeAppliesAtOnceAfterTheEndOfThePlanMode(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	p.mode("accept-edits")
	outcomes := p.deferPlanExit("smart")
	assert.Equal(t, "smart", p.await(acp.MethodSessionSetMode).Params["modeId"])
	require.NoError(t, p.awaitOutcome(outcomes))
}

// A refused mode leaves the session in the mode that Devin selected. The agent reports the refusal, and its settings
// state the mode that runs.
func TestDevinReportsAPlanExitModeThatDevinRefuses(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, func(request peerRequest) (agenttest.RPCReply, bool) {
		if request.Method == acp.MethodSessionSetMode {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"the mode is not available"}`)}, true
		}
		return agenttest.RPCReply{}, false
	})
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	outcomes := p.deferPlanExit("smart")
	p.mode("accept-edits")
	require.ErrorContains(t, p.awaitOutcome(outcomes), "did not confirm")
	assert.Equal(t, "accept-edits", p.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
	assert.Equal(t, "accept-edits", p.sink.LastSettingsRefresh().PermissionMode)
}

// A turn that ends in the Plan mode implements no plan, so the chosen mode never applies.
func TestDevinReportsAPlanExitWhoseTurnEndsInThePlanMode(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	outcomes := p.deferPlanExit("smart")
	p.stopped("cancelled", "")
	require.ErrorIs(t, p.awaitOutcome(outcomes), errDevinPlanModeKept)
	p.mode("accept-edits")
	assert.Empty(t, p.sent(acp.MethodSessionSetMode))
	assert.Empty(t, outcomes)
}

func TestDevinPlanExitModeSendsNothingWhenDevinSelectedTheMode(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	outcomes := p.deferPlanExit("bypass")
	p.mode("bypass")
	require.NoError(t, p.awaitOutcome(outcomes))
	assert.Empty(t, p.sent(acp.MethodSessionSetMode))
}

func TestDevinPlanExitModeSendsAndReportsNothingWithoutNeed(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p *devinPeer) <-chan error{
		"the approval states no mode": func(p *devinPeer) <-chan error { return p.deferPlanExit("") },
		"the approval stays in Plan":  func(p *devinPeer) <-chan error { return p.deferPlanExit("plan") },
		"a second request replaces it": func(p *devinPeer) <-chan error {
			outcomes := p.deferPlanExit("smart")
			p.leavePlanMode("")
			return outcomes
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			prompt := p.prompt("plan it")
			p.mode("plan")
			p.leavePlanMode("")
			outcomes := change(p)
			p.mode("accept-edits")
			p.finish(prompt, "end_turn")
			assert.Empty(t, p.sent(acp.MethodSessionSetMode))
			assert.Empty(t, outcomes)
		})
	}
}
