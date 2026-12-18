package devin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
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

func TestDevinPlanApprovalWithoutAReadablePlanStillAsks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.md")
	agenttest.WriteFixtureFile(t, empty, " \n")
	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "none.md"), "empty": empty, "no path": "", "relative path": "plan.md", "a directory": dir,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			p.prompt("plan it")
			p.leavePlanMode(path)
			assert.Empty(t, p.plans())
			assert.Equal(t, 1, p.sink.PublishedControlCount())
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

func TestReadDevinPlanLimitsItsLength(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "plan.md")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", devinPlanReadLimit)), 0o600))
	plan, err := readDevinPlan(path)
	require.NoError(t, err)
	assert.Len(t, plan, devinPlanReadLimit)
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", devinPlanReadLimit+1)), 0o600))
	_, err = readDevinPlan(path)
	assert.Error(t, err)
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

// Devin selects the mode of its own option after the answer, so a mode that LeapMux sent before it would not stay.
func TestDevinPlanExitModeWaitsForTheEndOfThePlanMode(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	p.agent.DeferPlanExitMode("smart")
	assert.Empty(t, p.sent(acp.MethodSessionSetMode), "the Plan mode did not end")

	p.mode("accept-edits")
	assert.Equal(t, map[string]any{"sessionId": devinTestSession, "modeId": "smart"}, p.await(acp.MethodSessionSetMode).Params)

	p.mode("smart")
	p.mode("accept-edits")
	assert.Len(t, p.sent(acp.MethodSessionSetMode), 1, "a later change of the user stays")
}

func TestDevinPlanExitModeAppliesAtOnceAfterTheEndOfThePlanMode(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("plan it")
	p.mode("plan")
	p.leavePlanMode("")
	p.mode("accept-edits")
	p.agent.DeferPlanExitMode("smart")
	assert.Equal(t, "smart", p.await(acp.MethodSessionSetMode).Params["modeId"])
}

func TestDevinPlanExitModeSendsNothingWithoutNeed(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p *devinPeer, prompt peerRequest){
		"Devin selected the mode": func(p *devinPeer, _ peerRequest) { p.agent.DeferPlanExitMode("bypass"); p.mode("bypass") },
		"the turn ended in the mode": func(p *devinPeer, _ peerRequest) {
			p.agent.DeferPlanExitMode("smart")
			p.stopped("cancelled", "")
			p.mode("accept-edits")
		},
		"the approval states no mode": func(p *devinPeer, _ peerRequest) { p.agent.DeferPlanExitMode(""); p.mode("accept-edits") },
		"the approval stays in Plan":  func(p *devinPeer, _ peerRequest) { p.agent.DeferPlanExitMode("plan"); p.mode("accept-edits") },
		"a second request replaces it": func(p *devinPeer, _ peerRequest) {
			p.agent.DeferPlanExitMode("smart")
			p.leavePlanMode("")
			p.mode("accept-edits")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			prompt := p.prompt("plan it")
			p.mode("plan")
			p.leavePlanMode("")
			change(p, prompt)
			p.finish(prompt, "end_turn")
			assert.Empty(t, p.sent(acp.MethodSessionSetMode))
		})
	}
}
