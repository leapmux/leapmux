package computer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

func inspect(t *testing.T, m *Manager, kind, byAgent string) {
	t.Helper()
	_, err := m.Inspect(t.Context(), inspectQuery("tab", kind), byAgent)
	require.NoError(t, err)
}

func clickAsAgent(t *testing.T, m *Manager, agentID string) error {
	t.Helper()
	_, err := act(t, m, actorAgent, agentID, m.SessionState("tab").GetSessionGeneration(), computeraction.Click(computeraction.At(420, 180), leftButton, 1))
	return err
}

// takeAndHandBack gives a viewer control, and then the agent again.
func takeAndHandBack(t *testing.T, m *Manager) {
	t.Helper()
	grantControl(t, m, "tab", controllerViewer, "viewer")
	grantControl(t, m, "tab", controllerAgent, "")
}

func TestAnAgentReadsTheScreenAgainAfterAUserHadControl(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, m *Manager, c *testCompanion)
		refused bool
	}{
		{name: "a user had control after the read", prepare: func(t *testing.T, m *Manager, _ *testCompanion) {
			inspect(t, m, "screenshot", "agent")
			takeAndHandBack(t, m)
		}, refused: true},
		{name: "the agent read while the user had control", prepare: func(t *testing.T, m *Manager, _ *testCompanion) {
			grantControl(t, m, "tab", controllerViewer, "viewer")
			inspect(t, m, "snapshot", "agent")
			grantControl(t, m, "tab", controllerAgent, "")
		}, refused: true},
		{name: "the desktop paused after the read", prepare: func(t *testing.T, m *Manager, c *testCompanion) {
			inspect(t, m, "ocr", "agent")
			pauseByStopShortcut(t, m, c, "tab")
			_, err := handBack(t, m, "tab", controllerAgent, "")
			require.NoError(t, err)
		}, refused: true},
		{name: "the handback comes before the reply of the read", prepare: func(t *testing.T, m *Manager, c *testCompanion) {
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if isInspect(request) {
					m.mu.Lock()
					m.sessions["tab"].controlTurn++
					m.mu.Unlock()
				}
				return nil, false
			})
			inspect(t, m, "snapshot", "agent")
			c.onRequest(nil)
		}, refused: true},
		{name: "only another agent and a user read again", prepare: func(t *testing.T, m *Manager, _ *testCompanion) {
			inspect(t, m, "screenshot", "agent")
			takeAndHandBack(t, m)
			inspect(t, m, "screenshot", "agent-2")
			inspect(t, m, "screenshot", "")
		}, refused: true},
		{name: "the agent read something else than the screen", prepare: func(t *testing.T, m *Manager, _ *testCompanion) {
			inspect(t, m, "screenshot", "agent")
			takeAndHandBack(t, m)
			inspect(t, m, "displays", "agent")
			inspect(t, m, "element", "agent")
		}, refused: true},
		{name: "the agent read nothing yet", prepare: func(t *testing.T, m *Manager, _ *testCompanion) { takeAndHandBack(t, m) }},
		{name: "the agent kept control", prepare: func(t *testing.T, m *Manager, _ *testCompanion) {
			inspect(t, m, "screenshot", "agent")
			grantControl(t, m, "tab", controllerAgent, "")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			grantControl(t, m, "tab", controllerAgent, "")
			tc.prepare(t, m, c)
			err := clickAsAgent(t, m, "agent")
			if !tc.refused {
				require.NoError(t, err)
				return
			}
			requireReason(t, err, reasonStale)
			require.ErrorContains(t, err, "Take a new snapshot before you act.")
			assert.Empty(t, c.requestsWhere(isAction))
			assert.Empty(t, actionEntries(t, m), "the click did not happen")
			for _, kind := range []string{"snapshot", "find", "ocr", "screenshot"} {
				takeAndHandBack(t, m)
				require.Error(t, clickAsAgent(t, m, "agent"))
				inspect(t, m, kind, "agent")
				require.NoError(t, clickAsAgent(t, m, "agent"), kind)
			}
		})
	}
}

func TestAnOldReadStopsOnlyWhatChangesTheDesktop(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	inspect(t, m, "screenshot", "agent")
	takeAndHandBack(t, m)
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))
	_, err := act(t, m, actorAgent, "agent", generation, testType("x"))
	requireReason(t, err, reasonStale)
	_, err = act(t, m, actorViewer, "user-1", generation, testClick())
	require.NoError(t, err, "the command line of the user")
	require.NoError(t, handOff(t, m, "agent", generation, "Sign in"))
	assert.Len(t, c.requestsWhere(isAction), 1)
}

func TestABatchEndsWhenAUserHadControlBetweenTwoActions(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	inspect(t, m, "snapshot", "agent")
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if isAction(request) {
			// The user takes control and hands it back during the first action.
			m.mu.Lock()
			s := m.sessions["tab"]
			m.dropLeaseLocked(s)
			m.grantControlLocked(s, controlGrant{controller: controllerAgent, holder: "agent"})
			m.mu.Unlock()
		}
		return nil, false
	})
	_, err := act(t, m, actorAgent, "agent", generation, testClick(), testClick())
	requireReason(t, err, reasonStale)
	assert.Len(t, c.requestsWhere(isAction), 1)
}

func TestTheAgentOfAFailoverKnowsTheOldPositions(t *testing.T) {
	t.Parallel()
	for name, refused := range map[string]bool{"a failover": true, "another agent in To:": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			grantControl(t, m, "tab", controllerAgent, "")
			inspect(t, m, "screenshot", "agent")
			agentChanges[name](t, m)
			_, err := handBack(t, m, "tab", controllerAgent, "")
			require.NoError(t, err)
			err = clickAsAgent(t, m, "agent-2")
			assert.Equal(t, refused, err != nil, "%v", err)
			inspect(t, m, "screenshot", "agent-2")
			require.NoError(t, clickAsAgent(t, m, "agent-2"))
		})
	}
}
