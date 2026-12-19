package opencode

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goalTestServer records the native requests of a goal test and answers each one.
type goalTestServer struct {
	mu       sync.Mutex
	requests []goalTestRequest
}

type goalTestRequest struct {
	Path string
	Body map[string]any
}

func (s *goalTestServer) recorded() []goalTestRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]goalTestRequest(nil), s.requests...)
}

func newGoalTestAgent(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) (*Agent, *goalTestServer, *agenttest.ControlSink) {
	t.Helper()
	server := &goalTestServer{}
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.ContentLength != 0 {
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		}
		server.mu.Lock()
		server.requests = append(server.requests, goalTestRequest{Path: r.Method + " " + r.URL.Path, Body: body})
		server.mu.Unlock()
		answer(w, r)
	})
	a, sink := assemblyAgent(t, rpc)
	return a, server, sink
}

func TestOpenCodeGoalReportsEveryActionForARootSession(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	assert.Equal(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}, a.SupportedGoalActions())
	a.Mu.Lock()
	a.root = nil
	a.Mu.Unlock()
	assert.Empty(t, a.SupportedGoalActions(), "an agent without a root session has no goal")
}

// LeapMux runs OpenCode's own `/goal` command on the root session. A set quotes the objective, so OpenCode keeps the
// quotes of the objective itself.
func TestOpenCodeGoalActionsRunTheNativeGoalCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		action    agent.GoalAction
		objective string
		text      string
	}{
		{"set", agent.GoalActionSet, "  Ship the release  ", `"Ship the release"`},
		{"set a quoted objective", agent.GoalActionSet, `"Ship" it`, `""Ship" it"`},
		{"pause", agent.GoalActionPause, "", "pause"},
		{"resume", agent.GoalActionResume, "", "resume"},
		{"clear", agent.GoalActionClear, "", "clear"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, server, _ := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			outcome, err := a.PerformGoalAction(tc.action, tc.objective)
			require.NoError(t, err)
			assert.Empty(t, outcome.QueuedInput, "the command takes effect at once")
			assert.Equal(t, []goalTestRequest{{
				Path: "POST /api/session/ses_1/command",
				Body: map[string]any{"name": "goal", "text": tc.text},
			}}, server.recorded())
		})
	}
}

// OpenCode reads these objectives, after it trims and removes the quotes that LeapMux adds, as a control word or as
// no objective.
func TestOpenCodeGoalRefusesAnObjectiveThatOpenCodeReadsAsAControlWord(t *testing.T) {
	t.Parallel()
	for _, objective := range []string{"", "   ", "pause", "Resume", " CLEAR "} {
		a, server, _ := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		_, err := a.PerformGoalAction(agent.GoalActionSet, objective)
		require.ErrorIs(t, err, agent.ErrGoalObjectiveIsCommand, objective)
		assert.Empty(t, server.recorded(), objective)
	}
}

// OpenCode removes only the quotes that LeapMux adds, so a quoted control word stays an objective with its quotes.
func TestOpenCodeGoalKeepsAQuotedControlWordAsTheObjective(t *testing.T) {
	t.Parallel()
	for _, objective := range []string{`"pause"`, "'clear'", "“resume”"} {
		a, server, _ := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		_, err := a.PerformGoalAction(agent.GoalActionSet, objective)
		require.NoError(t, err, objective)
		assert.Equal(t, []goalTestRequest{{
			Path: "POST /api/session/ses_1/command",
			Body: map[string]any{"name": "goal", "text": `"` + objective + `"`},
		}}, server.recorded(), objective)
	}
}

func TestOpenCodeGoalCommandStatesTheNativeRefusal(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"_tag":"CommandExecutionError","command":"goal","message":"No active goal to pause."}`))
	})
	_, err := a.PerformGoalAction(agent.GoalActionPause, "")
	require.EqualError(t, err, "OpenCode refused the goal command: No active goal to pause.")
}

func TestOpenCodeGoalActionNeedsARootSession(t *testing.T) {
	t.Parallel()
	a, server, _ := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	a.Mu.Lock()
	a.root = nil
	a.Mu.Unlock()
	_, err := a.PerformGoalAction(agent.GoalActionClear, "")
	require.Error(t, err)
	assert.Empty(t, server.recorded())
}

func goalEvent(t *testing.T, sessionID string, goal any) json.RawMessage {
	t.Helper()
	return assemblyEvent(t, "rpc.opencode.goal.changed", map[string]any{"sessionID": sessionID, "goal": goal})
}

func goalState(status, reason string, rounds int) map[string]any {
	state := map[string]any{"id": "goal_1", "objective": "Ship the release", "status": status, "rounds": rounds, "maxRounds": 50, "boot": "boot_1", "updatedAt": 1}
	if reason != "" {
		state["reason"] = reason
	}
	return state
}

func TestOpenCodeGoalChangeUpdatesTheGoalOfTheRootSession(t *testing.T) {
	t.Parallel()
	a, _, sink := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, state := range []map[string]any{
		goalState("active", "", 0),
		goalState("paused", "Paused by the user", 1),
		goalState("complete", "The tests pass.", 2),
		goalState("unexpected", "", 3),
	} {
		require.NoError(t, a.acceptNativeEvent(t.Context(), goalEvent(t, "ses_1", state)))
	}
	require.NoError(t, a.acceptNativeEvent(t.Context(), goalEvent(t, "ses_1", nil)))
	goals := sink.Goals()
	require.Len(t, goals, 4)
	iterations := func(n int32) *int32 { return &n }
	assert.Equal(t, agent.GoalUpdate{NativeID: "goal_1", Objective: "Ship the release", Status: agent.GoalStatusActive, Iterations: iterations(0)}, goals[0])
	assert.Equal(t, agent.GoalUpdate{NativeID: "goal_1", Objective: "Ship the release", Status: agent.GoalStatusPaused, StatusDetail: "Paused by the user", Iterations: iterations(1)}, goals[1])
	assert.Equal(t, agent.GoalUpdate{NativeID: "goal_1", Objective: "Ship the release", Status: agent.GoalStatusDone, StatusDetail: "The tests pass.", Iterations: iterations(2)}, goals[2])
	assert.Equal(t, agent.GoalStatusUnknown, goals[3].Status)
	assert.Equal(t, 1, sink.GoalClears())
	assert.Equal(t, []bool{false}, sink.GoalClearSnapshots())
}

// A goal belongs to the root session: the sink refuses the goal of a child, as it refuses every child goal.
func TestOpenCodeGoalChangeIgnoresAnotherSession(t *testing.T) {
	t.Parallel()
	a, _, sink := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	child, err := a.newRun(openCodeSessionInfo{ID: "ses_child", ParentID: "ses_1", Agent: "general"}, a.sink)
	require.NoError(t, err)
	a.Mu.Lock()
	a.runs[child.id] = child
	a.Mu.Unlock()
	require.NoError(t, a.acceptNativeEvent(t.Context(), goalEvent(t, "ses_child", goalState("active", "", 0))))
	require.NoError(t, a.acceptNativeEvent(t.Context(), goalEvent(t, "ses_child", nil)))
	assert.Empty(t, sink.Goals())
	assert.Zero(t, sink.GoalClears())
}

func TestOpenCodeGoalChangeRefusesAMalformedGoal(t *testing.T) {
	t.Parallel()
	a, _, sink := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	require.Error(t, a.acceptNativeEvent(t.Context(), goalEvent(t, "ses_1", "not a goal")))
	require.Error(t, a.acceptNativeEvent(t.Context(), goalEvent(t, "ses_1", map[string]any{"id": "goal_1", "status": "active"})), "a goal states its objective")
	assert.Empty(t, sink.Goals())
}

// The goal outlives a restart of OpenCode, so the session reads it when it opens. The read restates the goal and
// writes no transcript row.
func TestOpenCodeGoalSnapshotRestatesTheStoredGoal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply string
		goal  *agent.GoalUpdate
	}{
		{"paused by the restart", `{"output":{"id":"goal_1","objective":"Ship the release","status":"paused","reason":"The server restarted while the goal was active","rounds":3,"maxRounds":50,"boot":"boot_0","updatedAt":1}}`, &agent.GoalUpdate{
			NativeID: "goal_1", Objective: "Ship the release", Status: agent.GoalStatusPaused,
			StatusDetail: "The server restarted while the goal was active", Snapshot: true,
		}},
		{"no goal", `{"output":null}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, server, sink := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.reply))
			})
			require.NoError(t, a.restoreGoal(t.Context()))
			assert.Equal(t, []goalTestRequest{{
				Path: "POST /api/rpc/opencode.goal/get",
				Body: map[string]any{"input": map[string]any{"sessionID": "ses_1"}},
			}}, server.recorded())
			if tc.goal == nil {
				assert.Empty(t, sink.Goals())
				assert.Equal(t, []bool{true}, sink.GoalClearSnapshots())
				return
			}
			goals := sink.Goals()
			require.Len(t, goals, 1)
			rounds := int32(3)
			tc.goal.Iterations = &rounds
			assert.Equal(t, *tc.goal, goals[0])
			assert.Zero(t, sink.GoalClears())
		})
	}
}

func TestOpenCodeGoalSnapshotFailureKeepsTheStoredGoal(t *testing.T) {
	t.Parallel()
	a, _, sink := newGoalTestAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	require.Error(t, a.restoreGoal(t.Context()))
	assert.Empty(t, sink.Goals())
	assert.Zero(t, sink.GoalClears())
}
