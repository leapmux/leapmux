package devin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// newDevinGoalPeer starts an agent whose account may use goals.
func newDevinGoalPeer(t *testing.T, answer func(peerRequest) (agenttest.RPCReply, bool)) *devinPeer {
	t.Helper()
	p := newDevinPeer(t, answer)
	p.offerGoals()
	return p
}

// offerGoals feeds the command list of an account that may use goals.
func (p *devinPeer) offerGoals() {
	p.t.Helper()
	p.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]any{"name": devinGoalAdvertisedCommand}}})
}

func (p *devinPeer) goal(id, objective, status string, turns int) {
	p.t.Helper()
	p.update(withMeta(map[string]any{"sessionUpdate": "session_info_update"},
		map[string]any{devinMetaGoal: map[string]any{"id": id, "objective": objective, "status": status, "turns": turns}}))
}

func (p *devinPeer) act(action agent.GoalAction, objective string) error {
	_, err := p.agent.PerformGoalAction(action, objective)
	return err
}

func TestDevinOffersGoalsOnlyWithTheGoalCommand(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	assert.Empty(t, p.agent.SupportedGoalActions())
	assert.ErrorIs(t, p.act(agent.GoalActionSet, "x"), agent.ErrGoalControlUnsupported)
	p.offerGoals()
	assert.ElementsMatch(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}, p.agent.SupportedGoalActions())
}

// The reply of the request arrives when the goal stops, and each round is a turn that Devin starts by itself.
func TestDevinGoalRunsItsRounds(t *testing.T) {
	t.Parallel()
	p := newDevinGoalPeer(t, nil)
	require.NoError(t, p.act(agent.GoalActionSet, "write a file"))
	request := p.await(devinGoalSetMethod)
	assert.Equal(t, devinTestSession, request.Params["sessionId"])
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "write a file"}}, request.Params["prompt"])

	p.goal("g1", "write a file", "running", 0)
	p.working()
	p.text("Round one.", nil)
	p.goal("g1", "write a file", "running", 1)
	p.stopped("complete", "")
	assert.False(t, p.agent.AgentTurnActive())
	p.text("Continuing goal (turn 2 of 50): write a file", displayMeta())
	assert.False(t, p.agent.AgentTurnActive())
	p.text("Round two.", nil)
	assert.True(t, p.agent.AgentTurnActive())
	p.goal("g1", "write a file", "complete", 2)
	p.stopped("complete", "")
	p.reply(request, `{"stopReason":"end_turn"}`)

	assert.Equal(t, []string{"Round one.", "Round two."}, p.texts())
	assert.Len(t, turnEnds(&p.sink.Sink), 2)
	goal, found := p.sink.LastGoal()
	require.True(t, found)
	assert.Equal(t, "g1", goal.NativeID)
	assert.Equal(t, agent.GoalStatusDone, goal.Status)
	require.NotNil(t, goal.Iterations)
	assert.Equal(t, int32(2), *goal.Iterations)
	assert.False(t, goal.Snapshot)
}

func TestDevinGoalActionsUseTheGoalThatDevinReported(t *testing.T) {
	t.Parallel()
	p := newDevinGoalPeer(t, nil)
	assert.ErrorIs(t, p.act(agent.GoalActionResume, ""), agent.ErrGoalControlUnsupported, "no goal to resume")
	p.goal("g1", "x", "paused", 1)
	require.NoError(t, p.act(agent.GoalActionResume, ""))
	assert.Equal(t, map[string]any{"sessionId": devinTestSession, "goalId": "g1"}, p.await(devinGoalResumeMethod).Params)
	require.NoError(t, p.act(agent.GoalActionClear, ""))
	assert.Equal(t, map[string]any{"sessionId": devinTestSession, "goalId": "g1"}, p.await(devinGoalClearMethod).Params)
	p.goal("g1", "x", "cleared", 1)
	assert.Equal(t, 1, p.sink.GoalClears())
	assert.ErrorIs(t, p.act(agent.GoalActionResume, ""), agent.ErrGoalControlUnsupported)
	assert.ErrorIs(t, p.act(agent.GoalAction(99), ""), agent.ErrGoalControlUnsupported)
}

// Devin has no request that pauses a goal. A stop of the round pauses it.
func TestDevinGoalPauseStopsTheRound(t *testing.T) {
	t.Parallel()
	p := newDevinGoalPeer(t, nil)
	p.goal("g1", "x", "running", 0)
	p.working()
	require.NoError(t, p.act(agent.GoalActionPause, ""))
	assert.Equal(t, devinTestSession, p.await(acp.MethodSessionCancel).Params["sessionId"])
	p.goal("g1", "x", "paused", 0)
	p.stopped("cancelled", "")
	goal, _ := p.sink.LastGoal()
	assert.Equal(t, agent.GoalStatusPaused, goal.Status)
	assert.Empty(t, agenttest.AgentErrorTexts(p.sink.Notifications()))
}

// Devin keeps a goal in its process. The card of a goal that the process lost has nothing to clear there.
func TestDevinClearOfAGoalThatDevinLostClearsTheCard(t *testing.T) {
	t.Parallel()
	p := newDevinGoalPeer(t, nil)
	require.NoError(t, p.act(agent.GoalActionClear, ""))
	assert.Equal(t, 1, p.sink.GoalClears())
	assert.Empty(t, p.sent(devinGoalClearMethod))
}

func TestDevinGoalRequestFailures(t *testing.T) {
	t.Parallel()
	p := newDevinGoalPeer(t, func(request peerRequest) (agenttest.RPCReply, bool) {
		if request.Method == devinGoalClearMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"no such goal"}`)}, true
		}
		return agenttest.RPCReply{}, false
	})
	prompt := p.prompt("hello")
	assert.ErrorIs(t, p.act(agent.GoalActionSet, "x"), agent.ErrAgentBusy, "Devin refuses a goal while a turn runs")
	p.finish(prompt, "end_turn")
	require.NoError(t, p.act(agent.GoalActionSet, "x"))
	p.refuse(p.await(devinGoalSetMethod), -32600, "Wait for the current turn to finish first.")
	p.eventually(func() bool { return len(agenttest.AgentErrorTexts(p.sink.Notifications())) == 1 }, "the refusal reaches the transcript")
	p.goal("g1", "x", "running", 0)
	assert.ErrorContains(t, p.act(agent.GoalActionClear, ""), "no such goal")
}

func TestDevinGoalStatus(t *testing.T) {
	t.Parallel()
	for wire, want := range map[string]agent.GoalStatus{
		"running": agent.GoalStatusActive, "paused": agent.GoalStatusPaused, "blocked": agent.GoalStatusBlocked, "complete": agent.GoalStatusDone,
	} {
		status, detail := devinGoalStatus(wire)
		assert.Equal(t, want, status)
		assert.Empty(t, detail)
	}
	status, detail := devinGoalStatus("waiting")
	assert.Equal(t, agent.GoalStatusUnknown, status)
	assert.Equal(t, "waiting", detail)
}

func TestDevinUnreadableGoalReportChangesNothing(t *testing.T) {
	t.Parallel()
	p := newDevinGoalPeer(t, nil)
	p.update(withMeta(map[string]any{"sessionUpdate": "session_info_update"}, map[string]any{devinMetaGoal: "text"}))
	assert.Empty(t, p.sink.Goals())
	assert.Zero(t, p.sink.GoalClears())
}

func TestDevinRestoresTheGoalOfAResumedSession(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		reply  agenttest.RPCReply
		goals  int
		clears []bool
	}{
		"a goal that still runs": {agenttest.RPCReply{Result: json.RawMessage(`{"goal":{"id":"g1","objective":"x","status":"paused","turns":3}}`)}, 1, nil},
		"a goal that Devin lost": {agenttest.RPCReply{Result: json.RawMessage(`{}`)}, 0, []bool{true}},
		"a refusal":              {agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}, 0, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinGoalPeer(t, func(request peerRequest) (agenttest.RPCReply, bool) {
				return tc.reply, request.Method == devinGoalGetMethod
			})
			p.agent.restoreGoal()
			p.await(devinGoalGetMethod)
			p.sent("test/none")
			p.eventually(func() bool {
				return len(p.sink.Goals()) == tc.goals && len(p.sink.GoalClearSnapshots()) == len(tc.clears)
			}, "the reply is read")
			if tc.goals > 0 {
				goal, _ := p.sink.LastGoal()
				assert.True(t, goal.Snapshot, "a restated goal writes no notice")
			}
			if len(tc.clears) > 0 {
				assert.Equal(t, tc.clears, p.sink.GoalClearSnapshots())
			}
		})
	}
}
