package hermes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestGoalUpdates(t *testing.T) {
	t.Parallel()
	turns := int32(3)
	for status, want := range map[string]agent.GoalUpdate{
		"active": {Objective: "Ship it", Status: agent.GoalStatusActive, StatusDetail: "not yet", Iterations: &turns, CreatedAt: time.Unix(1000, 500_000_000)},
		"paused": {Objective: "Ship it", Status: agent.GoalStatusPaused, StatusDetail: "user stop", Iterations: &turns, CreatedAt: time.Unix(1000, 500_000_000)},
		"done":   {Objective: "Ship it", Status: agent.GoalStatusDone, StatusDetail: "not yet", Iterations: &turns, CreatedAt: time.Unix(1000, 500_000_000)},
		"later":  {Objective: "Ship it", Status: agent.GoalStatusUnknown, StatusDetail: "later", Iterations: &turns, CreatedAt: time.Unix(1000, 500_000_000)},
	} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit("session.control.update", "", object{"control": object{"goal": object{
				"title": "Ship it", "status": status, "turns_used": 3, "created_at": 1000.5, "paused_reason": "user stop", "last_reason": "not yet",
			}}})
			got, ok := r.sink.LastGoal()
			require.True(t, ok)
			assert.Equal(t, want, got)
		})
	}
}

func TestAGoalThatIsGone(t *testing.T) {
	t.Parallel()
	for name, control := range map[string]any{
		"no goal": object{"goal": nil}, "a cleared goal": object{"goal": object{"title": "Ship it", "status": "cleared"}}, "an empty goal": object{"goal": object{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit("session.control.update", "", object{"control": control})
			assert.Equal(t, []bool{false}, r.sink.GoalClearSnapshots())
			assert.Empty(t, r.sink.Goals())
		})
	}
	r := newRig(t)
	r.emit("session.control.update", "", "not an object")
	assert.Empty(t, r.sink.GoalClearSnapshots())
}

func TestAGoalWithoutUsableCounters(t *testing.T) {
	t.Parallel()
	for _, turns := range []int64{-1, 1 << 40} {
		update := nativeGoal{Title: "x", Status: "active", TurnsUsed: turns}.update(false)
		assert.Nil(t, update.Iterations)
		assert.True(t, update.CreatedAt.IsZero())
	}
}

func TestGoalActions(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	assert.ElementsMatch(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}, r.agent.SupportedGoalActions())

	r.gateway.reply(methodSlashExec, object{"type": "send", "message": "Work on the goal.", "notice": "Goal set"})
	outcome, err := r.agent.PerformGoalAction(agent.GoalActionSet, "  stop the server ")
	require.NoError(t, err)
	assert.Equal(t, "Work on the goal.", outcome.QueuedInput)
	assert.Equal(t, "/goal -- stop the server", r.gateway.called(methodSlashExec)[0]["command"], "an objective is never a verb of the command")

	r.gateway.replyOnce(methodSessionControl, object{"dispatch": object{"type": "exec", "output": "paused"}}, object{"dispatch": object{"type": "send", "message": "Continue."}}, object{})
	for action, want := range []struct {
		action agent.GoalAction
		name   string
		queued string
	}{{agent.GoalActionPause, "goal.pause", ""}, {agent.GoalActionResume, "goal.resume", "Continue."}, {agent.GoalActionClear, "goal.clear", ""}} {
		outcome, err := r.agent.PerformGoalAction(want.action, "")
		require.NoError(t, err)
		assert.Equal(t, want.queued, outcome.QueuedInput)
		assert.Equal(t, want.name, r.gateway.called(methodSessionControl)[action]["action"])
	}
}

func TestGoalActionFailures(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.agent.PerformGoalAction(agent.GoalActionSet, " ")
	require.ErrorContains(t, err, "empty")
	assert.Empty(t, r.gateway.called(methodSlashExec))

	r.gateway.reply(methodSlashExec, object{"type": "exec", "output": "A goal needs a judge model."})
	_, err = r.agent.PerformGoalAction(agent.GoalActionSet, "Ship it")
	require.ErrorContains(t, err, "A goal needs a judge model.")

	r.gateway.refuse(methodSlashExec, "session_busy")
	_, err = r.agent.PerformGoalAction(agent.GoalActionSet, "Ship it")
	require.ErrorContains(t, err, "session_busy")

	r.gateway.refuse(methodSessionControl, "no_goal")
	_, err = r.agent.PerformGoalAction(agent.GoalActionPause, "")
	require.ErrorContains(t, err, "no_goal")

	_, err = r.agent.PerformGoalAction(agent.GoalAction(99), "")
	require.ErrorIs(t, err, agent.ErrGoalControlUnsupported)

	r.agent.Stop()
	_, err = r.agent.PerformGoalAction(agent.GoalActionClear, "")
	assert.ErrorIs(t, err, errAgentStopped)
}

// Hermes returns the objective itself as the prompt that starts the work. The model reads
// that prompt as text, also when it looks like a command of Hermes. Otherwise an agent
// could turn off its own approvals with the goal "/yolo".
func TestAGoalPromptNeverRunsAsACommand(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ objective, prompt string }{
		"a command without an argument": {"/yolo", "/yolo"},
		"a command with an argument":    {"/approvals off", "/approvals off"},
		"a command below a criterion":   {"verify: the build passes\n/yolo", "/yolo"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.acceptPrompts()
			r.gateway.reply(methodSlashExec, object{"type": "send", "message": tc.prompt})
			outcome, err := r.agent.PerformGoalAction(agent.GoalActionSet, tc.objective)
			require.NoError(t, err)

			_, err = r.agent.SendInput(agent.Input{Text: outcome.QueuedInput})
			require.NoError(t, err)
			commands := r.gateway.called(methodSlashExec)
			require.Len(t, commands, 1, "only the goal command ran")
			assert.Equal(t, "/goal -- "+tc.objective, commands[0]["command"])
			prompts := r.gateway.called(methodPromptSubmit)
			require.Len(t, prompts, 1)
			assert.Equal(t, "Goal: "+tc.prompt, prompts[0]["text"])
		})
	}
}
