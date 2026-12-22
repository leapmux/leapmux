package grok

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// advertiseCommands delivers the command set of the test session, as Grok
// sends it on every change.
func advertiseCommands(t *testing.T, a *Agent, names ...string) {
	t.Helper()
	commands := make([]any, len(names))
	for i, name := range names {
		commands[i] = map[string]any{"name": name}
	}
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "available_commands_update", "availableCommands": commands,
	}))
}

func TestGrokOffersGoalsOnlyWithTheGoalCommand(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	assert.Empty(t, a.SupportedGoalActions(), "a build without the goal command offers no control")
	_, err := a.PerformGoalAction(agent.GoalActionSet, "Ship it")
	assert.ErrorIs(t, err, agent.ErrGoalControlUnsupported)

	advertiseCommands(t, a, "compact", "goal")

	assert.Equal(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionPause, agent.GoalActionResume}, a.SupportedGoalActions(),
		"Grok has no way to clear a goal")
	assert.Equal(t, 1, sink.GoalCapabilityPublishes(), "the browser learns that the control exists")
}

// promptTexts returns the text of each session/prompt that the agent sent.
func promptTexts(t *testing.T, requests []agenttest.RecordedRequest) []string {
	t.Helper()
	var texts []string
	for _, request := range requestsFor(requests, "session/prompt") {
		blocks, ok := request.Params["prompt"].([]any)
		require.True(t, ok, "a prompt carries content blocks")
		require.Len(t, blocks, 1)
		block, ok := blocks[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "text", block["type"])
		text, _ := block["text"].(string)
		texts = append(texts, text)
	}
	return texts
}

// Each action is Grok's `/goal` command, sent to Grok's own queue at once, and
// the worker queues nothing. An idle agent gets the command the same way.
func TestGrokGoalActionsSendTheGoalCommand(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")

	for _, tc := range []struct {
		action    agent.GoalAction
		objective string
		want      string
	}{
		{action: agent.GoalActionSet, objective: "Ship the\nrelease", want: "/goal Ship the release"},
		{action: agent.GoalActionPause, want: "/goal pause"},
		{action: agent.GoalActionResume, want: "/goal resume"},
	} {
		outcome, err := a.PerformGoalAction(tc.action, tc.objective)
		require.NoError(t, err)
		assert.Empty(t, outcome.QueuedInput)
	}
	syncPeer(t, a)
	assert.Equal(t, []string{"/goal Ship the release", "/goal pause", "/goal resume"}, promptTexts(t, requests()))
	assert.False(t, a.PromptActive(), "a goal command takes no prompt slot of the base")
}

// Grok answers `/goal clear` that clearing a goal is not supported, so a
// clear is refused before it reaches Grok.
func TestGrokGoalClearIsUnsupported(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")

	_, err := a.PerformGoalAction(agent.GoalActionClear, "")
	assert.ErrorIs(t, err, agent.ErrGoalControlUnsupported)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), "session/prompt"))
}

// Grok answers a command it refuses with a JSON-RPC error. The transcript
// states the refusal, with the cause that Grok states in the error's data.
func TestGrokGoalCommandRefusalReachesTheTranscript(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == acp.MethodSessionPrompt {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"Internal error","data":{"message":"session is closing"}}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	advertiseCommands(t, a, "goal")

	_, err := a.PerformGoalAction(agent.GoalActionPause, "")
	require.NoError(t, err, "the refusal arrives after the command left")
	testutil.RequireEventually(t, func() bool { return len(agenttest.AgentErrorTexts(sink.Notifications())) > 0 })

	assert.Equal(t, []string{`/goal pause failed: json-rpc error -32603: Internal error: {"message":"session is closing"}`}, agenttest.AgentErrorTexts(sink.Notifications()))
}

// The objective is text of the user, so the log holds none of it. The chat still
// shows the whole command.
//
// It cannot run in parallel, because it replaces the process logger.
func TestGrokGoalCommandRefusalKeepsTheObjectiveOutOfTheLog(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	a, sink, _ := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == acp.MethodSessionPrompt {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"Internal error"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	advertiseCommands(t, a, "goal")

	_, err := a.PerformGoalAction(agent.GoalActionSet, "ship the payroll export")
	require.NoError(t, err)
	testutil.RequireEventually(t, func() bool { return len(agenttest.AgentErrorTexts(sink.Notifications())) > 0 })

	assert.Contains(t, agenttest.AgentErrorTexts(sink.Notifications())[0], "/goal ship the payroll export failed")
	assert.Contains(t, logs.String(), "grok goal command failed")
	assert.Contains(t, logs.String(), "Internal error")
	assert.NotContains(t, logs.String(), "payroll")
}

// A command that the agent cannot write fails at once and reaches the caller.
func TestGrokGoalCommandOfAStoppedAgentFails(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")
	a.SetStoppedForTest(true)

	_, err := a.PerformGoalAction(agent.GoalActionPause, "")
	require.EqualError(t, err, "agent is stopped")
	assert.Empty(t, requestsFor(requests(), "session/prompt"))
}

// An agent with no session cannot name a session in the command, so it fails at
// once with the plain cause and sends nothing.
func TestGrokGoalCommandOfAnAgentWithNoSessionFails(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")
	a.SetSessionIDForTest("")

	_, err := a.PerformGoalAction(agent.GoalActionPause, "")

	require.EqualError(t, err, "agent has no active session")
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), "session/prompt"))
}

func TestGrokGoalRefusesAnObjectiveThatGrokReadsAsACommand(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")

	for _, objective := range []string{"status", "STATUS", "clear", " CLEAR ", "pause", "resume"} {
		_, err := a.PerformGoalAction(agent.GoalActionSet, objective)
		assert.ErrorIs(t, err, agent.ErrGoalObjectiveIsCommand, objective)
	}
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), "session/prompt"), "a refused objective sends nothing")
	// A command word that only starts the objective is a real objective, and
	// Grok's goal skill reads no budget flag, so the model gets the whole text.
	objectives := []string{"clear the queue", "ship it --budget 5000", "document --budget handling"}
	var want []string
	for _, objective := range objectives {
		_, err := a.PerformGoalAction(agent.GoalActionSet, objective)
		require.NoError(t, err, objective)
		want = append(want, "/goal "+objective)
	}
	syncPeer(t, a)
	assert.Equal(t, want, promptTexts(t, requests()))
}

func TestGrokGoalStatusMapping(t *testing.T) {
	t.Parallel()
	for wire, want := range map[string]agent.GoalStatus{
		"active": agent.GoalStatusActive, "user_paused": agent.GoalStatusPaused, "back_off_paused": agent.GoalStatusPaused,
		"no_progress_paused": agent.GoalStatusPaused, "infra_paused": agent.GoalStatusPaused,
		"blocked": agent.GoalStatusBlocked, "budget_limited": agent.GoalStatusBlocked, "complete": agent.GoalStatusDone,
		"something-new": agent.GoalStatusBlocked,
	} {
		assert.Equal(t, want, grokGoalStatus(wire), wire)
	}
}

func TestGrokGoalUpdateReachesTheCard(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Create goal.txt", "status": "infra_paused",
		"phase": "planning", "token_budget": 20000, "tokens_used": 1200, "elapsed_ms": 4500, "total_worker_rounds": 2,
		"pause_message": "No plan was produced",
	}))

	goal, ok := sink.LastGoal()
	require.True(t, ok)
	assert.Equal(t, "g-1", goal.NativeID)
	assert.Equal(t, "Create goal.txt", goal.Objective)
	assert.Equal(t, agent.GoalStatusPaused, goal.Status)
	assert.Equal(t, "infra paused: No plan was produced", goal.StatusDetail)
	require.NotNil(t, goal.TokenBudget)
	assert.Equal(t, int64(20000), *goal.TokenBudget)
	require.NotNil(t, goal.TokensUsed)
	assert.Equal(t, int64(1200), *goal.TokensUsed)
	require.NotNil(t, goal.TimeUsedSeconds)
	assert.Equal(t, int64(4), *goal.TimeUsedSeconds)
	require.NotNil(t, goal.Iterations)
	assert.Equal(t, int32(2), *goal.Iterations)
}

func TestGrokGoalUpdateLeavesAbsentCountersAbsent(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Ship", "status": "active",
	}))
	goal, ok := sink.LastGoal()
	require.True(t, ok)
	assert.Equal(t, agent.GoalStatusActive, goal.Status)
	assert.Empty(t, goal.StatusDetail, "an active goal needs no detail")
	assert.Nil(t, goal.TokenBudget)
	assert.Nil(t, goal.TokensUsed)
	assert.Nil(t, goal.TimeUsedSeconds)
	assert.Nil(t, goal.Iterations)
}

func TestGrokClearedGoalLeavesTheCard(t *testing.T) {
	t.Parallel()
	for name, update := range map[string]map[string]any{
		"cleared":    {"sessionUpdate": "goal_updated", "goal_id": "", "objective": "", "status": "cleared", "phase": "idle"},
		"no goal id": {"sessionUpdate": "goal_updated", "objective": "x", "status": "active"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.HandleOutput(notification(t, grokTestSession, update))
			assert.Equal(t, 1, sink.GoalClears())
			assert.Equal(t, []bool{false}, sink.GoalClearSnapshots(), "a clear that Grok reports is a real transition")
			_, ok := sink.LastGoal()
			assert.False(t, ok)
		})
	}
}

func TestGrokChildGoalUpdateIsNotTheParentsGoal(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	// A row routes the child session, so the agent serves it, and only the
	// main-session rule keeps its goal off the parent's card.
	a.AttachChildSession(acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_spawn"})
	a.HandleOutput(notification(t, "child-session", map[string]any{
		"sessionUpdate": "goal_updated", "goal_id": "g-child", "objective": "sub", "status": "active",
	}))
	_, ok := sink.LastGoal()
	assert.False(t, ok)
	assert.Zero(t, sink.GoalClears())
}

func TestGrokSeedsItsCommandsFromTheInitializeResponse(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.seedAvailableCommands(json.RawMessage(`{"protocolVersion":1,"_meta":{"availableCommands":[{"name":"compact"},{"name":"goal"}]}}`))

	assert.True(t, a.HasAvailableCommand("goal"))
	assert.Len(t, a.SupportedGoalActions(), 3)
	assert.Equal(t, 1, sink.GoalCapabilityPublishes())

	for _, response := range []string{`{}`, `{"_meta":{}}`, `{"_meta":{"availableCommands":"goal"}}`, `not json`} {
		a.seedAvailableCommands(json.RawMessage(response))
		assert.True(t, a.HasAvailableCommand("goal"), "a response with no list keeps the known commands: %s", response)
	}
}

func TestGrokGoalStatusDetail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status, message, want string
	}{
		{status: "active", message: "ignored", want: ""},
		{status: "user_paused", message: "ignored", want: ""},
		{status: "complete", message: "ignored", want: ""},
		{status: "back_off_paused", want: "back off paused"},
		{status: "blocked", message: " Waiting for CI ", want: "blocked: Waiting for CI"},
		{status: "budget_limited", message: "  ", want: "budget limited"},
		{status: "some_new_word", want: "some new word"},
	} {
		assert.Equal(t, tc.want, grokGoalStatusDetail(grokGoalUpdate{Status: tc.status, PauseMessage: tc.message}), tc.status)
	}
}

func TestGrokUnreadableGoalUpdateChangesNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "goal_updated", "goal_id": 7, "status": "active"}))
	_, ok := sink.LastGoal()
	assert.False(t, ok)
	assert.Zero(t, sink.GoalClears(), "an update that cannot be read does not state that no goal exists")
}

func TestGrokGoalUpdateCountsWholeSeconds(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Ship", "status": "active", "elapsed_ms": 999, "total_worker_rounds": 0,
	}))
	goal, ok := sink.LastGoal()
	require.True(t, ok)
	require.NotNil(t, goal.TimeUsedSeconds)
	assert.Equal(t, int64(0), *goal.TimeUsedSeconds)
	require.NotNil(t, goal.Iterations, "a count of zero is a count, not an absent one")
	assert.Equal(t, int32(0), *goal.Iterations)
}

func TestGrokGoalSetRefusesABlankObjective(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")
	for _, objective := range []string{"", " \n\t "} {
		outcome, err := a.PerformGoalAction(agent.GoalActionSet, objective)
		assert.Error(t, err, "%q", objective)
		assert.Empty(t, outcome.QueuedInput, "a refused goal queues nothing")
	}
}

// Grok runs each goal round as a turn of its own and starts the next round as
// soon as one ends, so the agent is never idle while the goal runs. A command
// that waits in the worker's queue for an idle agent never reaches the goal.
// Grok queues a prompt that arrives during a turn and runs it before the next
// round of the goal, so the command goes to Grok's own queue at once, also
// while a turn runs.
func TestGrokGoalCommandReachesGrokWhileATurnRuns(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	advertiseCommands(t, a, "goal")
	a.SetPromptActiveForTest(true)

	outcome, err := a.PerformGoalAction(agent.GoalActionPause, "")
	require.NoError(t, err)
	assert.Empty(t, outcome.QueuedInput, "a command that waits for an idle agent never reaches a running goal")
	syncPeer(t, a)
	prompts := requestsFor(requests(), "session/prompt")
	require.Len(t, prompts, 1)
	assert.Equal(t, grokTestSession, prompts[0].Params["sessionId"])
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "/goal pause"}}, prompts[0].Params["prompt"])
}

// Grok answers the prompt that holds a goal loop after the command that ran
// inside it: the pause command starts after the running round, ends, and only
// then does the response of the goal prompt arrive. The command carries no id
// of LeapMux's, so its turn waits behind the goal prompt and ends with it.
func TestGrokGoalCommandThatEndsBeforeTheGoalPromptResponseEndsBothTurns(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	goalPrompt := ownPromptID(t, a)
	a.SetPromptActiveForTest(true)
	a.HandleOutput(queueChanged(t, grokTestSession, goalPrompt))
	a.HandleOutput(turnCompleted(t, goalPrompt))

	a.HandleOutput(queueChanged(t, grokTestSession, "goal-pause-command"))
	assert.False(t, a.AgentTurnActive(), "the command's turn waits for the end of the goal prompt")
	a.HandleOutput(turnCompleted(t, "goal-pause-command"))
	assert.True(t, a.PromptActive(), "the goal prompt has no response yet")

	a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{"stopReason":"end_turn"}`), nil)

	assert.False(t, a.PromptActive(), "the response of the goal prompt ends both turns")
	assert.False(t, a.AgentTurnActive())
	assert.Len(t, turnEnds(sink.Messages()), 2, "each turn keeps its own end row")
}

// agentHostGoal encodes the goal notice that Grok Build 2.0 sends its own TUI
// beside each goal_updated. A nil ended states no end of a goal run.
func agentHostGoal(t *testing.T, sessionID string, ended map[string]any) []byte {
	t.Helper()
	var endedValue any
	if ended != nil {
		endedValue = ended
	}
	return frame(t, map[string]any{"method": "_x.ai/agent_host/goal", "params": map[string]any{
		"sessionId": sessionID,
		"goal":      map[string]any{"objective": "Ship", "status": "paused", "continuations": 3},
		"ended":     endedValue,
	}})
}

// grokPausedGoal is the goal_updated that Grok Build 2.0 sends for every
// pause, its own or the reader's.
func grokPausedGoal() map[string]any {
	return map[string]any{"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Ship", "status": "user_paused", "total_worker_rounds": 0}
}

// Grok Build 2.0 pauses a goal by itself after three rounds in a row that call
// no tool. goal_updated reports that pause as `user_paused`, and only the
// ended run of `_x.ai/agent_host/goal` states `autoPausedAfter`.
func TestGrokGoalAutoPauseStatesItsReason(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Ship", "status": "active"}))
	a.HandleOutput(notification(t, grokTestSession, grokPausedGoal()))
	goal, ok := sink.LastGoal()
	require.True(t, ok)
	require.Empty(t, goal.StatusDetail, "goal_updated alone cannot tell the two pauses apart")

	a.HandleOutput(agentHostGoal(t, grokTestSession, map[string]any{"objective": "Ship", "end": "paused", "continuations": 3, "autoPausedAfter": 3}))

	goal, ok = sink.LastGoal()
	require.True(t, ok)
	assert.Equal(t, agent.GoalStatusPaused, goal.Status)
	assert.Equal(t, "g-1", goal.NativeID)
	assert.Equal(t, "Ship", goal.Objective)
	assert.Equal(t, "auto-paused after 3 rounds in a row without a tool call", goal.StatusDetail)

	a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Ship", "status": "active"}))
	goal, ok = sink.LastGoal()
	require.True(t, ok)
	assert.Empty(t, goal.StatusDetail, "the resumed goal states no reason of the earlier pause")
}

// The reader's own pause ends the run with no `autoPausedAfter`, so the card
// states no reason, as for any `user_paused`.
func TestGrokGoalPauseByTheReaderStatesNoReason(t *testing.T) {
	t.Parallel()
	for name, ended := range map[string]map[string]any{
		"the reader's pause": {"objective": "Ship", "end": "paused", "continuations": 3},
		"a zero count":       {"objective": "Ship", "end": "paused", "autoPausedAfter": 0},
		"another end":        {"objective": "Ship", "end": "completed", "autoPausedAfter": 3},
		"no ended run":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.HandleOutput(notification(t, grokTestSession, grokPausedGoal()))
			before := len(sink.Goals())
			a.HandleOutput(agentHostGoal(t, grokTestSession, ended))
			goal, ok := sink.LastGoal()
			require.True(t, ok)
			assert.Empty(t, goal.StatusDetail)
			assert.Len(t, sink.Goals(), before, "the notice changes nothing")
		})
	}
}

// An auto-pause notice needs a paused goal that goal_updated reported for the
// main session. A child session's notice, a notice before any goal, and a
// notice for a goal that runs change nothing.
func TestGrokGoalAutoPauseNeedsThePausedGoalOfTheMainSession(t *testing.T) {
	t.Parallel()
	autoPause := map[string]any{"objective": "Ship", "end": "paused", "autoPausedAfter": 3}

	t.Run("no goal", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(agentHostGoal(t, grokTestSession, autoPause))
		_, ok := sink.LastGoal()
		assert.False(t, ok)
	})
	t.Run("a running goal", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "goal_updated", "goal_id": "g-1", "objective": "Ship", "status": "active"}))
		a.HandleOutput(agentHostGoal(t, grokTestSession, autoPause))
		goal, ok := sink.LastGoal()
		require.True(t, ok)
		assert.Equal(t, agent.GoalStatusActive, goal.Status)
		assert.Empty(t, goal.StatusDetail)
	})
	t.Run("a child session", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.AttachChildSession(acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_spawn"})
		a.HandleOutput(notification(t, grokTestSession, grokPausedGoal()))
		a.HandleOutput(agentHostGoal(t, "child-session", autoPause))
		goal, ok := sink.LastGoal()
		require.True(t, ok)
		assert.Empty(t, goal.StatusDetail)
	})
	t.Run("a cleared goal", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(notification(t, grokTestSession, grokPausedGoal()))
		a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "goal_updated", "goal_id": "", "status": "cleared"}))
		require.Equal(t, 1, sink.GoalClears())
		before := len(sink.Goals())
		a.HandleOutput(agentHostGoal(t, grokTestSession, autoPause))
		assert.Len(t, sink.Goals(), before, "the notice does not bring back a cleared goal")
	})
}
