package computer

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// handoffReport is one call of a hook for a handoff.
type handoffReport struct {
	handoff Handoff
	ended   bool
}

// reportHandoffs sends each call of the two hooks to the returned channel.
func reportHandoffs(cfg *ManagerConfig) <-chan handoffReport {
	reports := make(chan handoffReport, 16)
	cfg.OnHandoff = func(_ context.Context, handoff Handoff) { reports <- handoffReport{handoff, false} }
	cfg.OnHandoffEnded = func(handoff Handoff) { reports <- handoffReport{handoff, true} }
	return reports
}

// handOffTestSession opens a session in which the agent asks the user for help.
func handOffTestSession(t *testing.T, m *Manager, message string) error {
	t.Helper()
	state, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", UserID: userid.MustNew("user-1"), Mode: modePhysical, BoundAgentID: "agent"})
	require.NoError(t, err)
	grantControl(t, m, "tab", controllerAgent, "")
	return handOff(t, m, "agent", state.GetSessionGeneration(), message)
}

func TestAHandoffIsReportedWithItsUserItsAgentAndItsMessage(t *testing.T) {
	t.Parallel()
	cfg := ManagerConfig{}
	reports := reportHandoffs(&cfg)
	m := newTestManager(t, cfg)
	connectTestCompanion(t, m)
	require.NoError(t, handOffTestSession(t, m, "  Enter the code from your phone \n"))

	requested := await(t, reports)
	assert.False(t, requested.ended)
	assert.NotEmpty(t, requested.handoff.ID)
	id := requested.handoff.ID
	requested.handoff.ID = ""
	assert.Equal(t, Handoff{TabID: "tab", UserID: userid.MustNew("user-1"), AgentID: "agent", Message: "Enter the code from your phone"}, requested.handoff)
	assert.Equal(t, "Enter the code from your phone", m.SessionState("tab").GetHandoffMessage())

	// The user looks at the desktop first. The request ends when the agent has control again.
	openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	assert.NotEmpty(t, m.SessionState("tab").GetHandoffMessage())
	assert.Empty(t, reports)
	grantControl(t, m, "tab", controllerAgent, "")
	ended := await(t, reports)
	assert.True(t, ended.ended)
	assert.Equal(t, id, ended.handoff.ID)
	assert.Empty(t, m.SessionState("tab").GetHandoffMessage())

	require.NoError(t, handOff(t, m, "agent", m.SessionState("tab").GetSessionGeneration(), "Again"))
	assert.NotEqual(t, id, await(t, reports).handoff.ID, "each request has its own notification")
}

func TestEachEndOfASessionOrOfItsControlEndsTheHandoffOnce(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, m *Manager, c *testCompanion) error{
		"the tab closes": func(t *testing.T, m *Manager, _ *testCompanion) error {
			return m.CloseSession(t.Context(), "tab", Actor{})
		},
		"the workspace is archived": func(t *testing.T, m *Manager, _ *testCompanion) error { return m.SuspendSession(t.Context(), "tab") },
		"the Worker stops":          func(_ *testing.T, m *Manager, _ *testCompanion) error { shutDown(m); return nil },
		"the user presses the shortcut": func(t *testing.T, m *Manager, c *testCompanion) error {
			pauseByStopShortcut(t, m, c, "tab")
			return nil
		},
		"the companion ends":  func(_ *testing.T, _ *Manager, c *testCompanion) error { return c.conn.Close() },
		"Computer Use is off": func(t *testing.T, m *Manager, _ *testCompanion) error { return setLocalPolicy(t, m, policyOff) },
		"the tab gets another agent": func(t *testing.T, m *Manager, _ *testCompanion) error {
			chooseAgent(t, m, "other")
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := ManagerConfig{}
			reports := reportHandoffs(&cfg)
			m := newTestManager(t, cfg)
			c := connectTestCompanion(t, m)
			require.NoError(t, handOffTestSession(t, m, "Sign in"))
			requested := await(t, reports)
			require.NoError(t, end(t, m, c))
			assert.Equal(t, handoffReport{requested.handoff, true}, await(t, reports))
			shutDown(m)
			assert.Empty(t, reports)
		})
	}
}

func TestHandOffReturnsTheStateThatTheUserSees(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	c.forgetRequests(t, m)
	state, err := m.HandOff(t.Context(), Actor{Kind: actorAgent, ID: "agent"}, &leapmuxv1.HandOffComputerRequest{TabId: "tab", SessionGeneration: generation, Reason: " Sign in "})
	require.NoError(t, err)
	assert.Equal(t, controllerLocal, state.GetController())
	assert.Equal(t, "Sign in", state.GetHandoffMessage())
	assert.Equal(t, generation, state.GetSessionGeneration(), "a handoff does not change the generation")
	assert.Len(t, c.requestsWhere(isRelease), 1, "the companion released the inputs of the agent")
	_, err = m.HandOff(t.Context(), Actor{Kind: actorAgent, ID: "agent"}, &leapmuxv1.HandOffComputerRequest{TabId: "tab", SessionGeneration: generation, Reason: "Again"})
	requireReason(t, err, reasonLeaseHeld)
}

// A hook can wait for the database, and every tab of the Worker shares the locks of the
// manager.
func TestASlowHookDelaysNoOtherOperationAndSeesTheRequestBeforeItsEnd(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	order := make(chan string, 4)
	m := newTestManager(t, ManagerConfig{
		OnHandoff: func(context.Context, Handoff) {
			close(entered)
			<-release
			order <- "request"
		},
		OnHandoffEnded: func(Handoff) { order <- "end" },
	})
	connectTestCompanion(t, m)
	require.NoError(t, handOffTestSession(t, m, "Sign in"))
	await(t, entered)
	closed := inBackground(func() error { return m.CloseSession(t.Context(), "tab", Actor{}) })
	require.NoError(t, await(t, closed))
	close(release)
	assert.Equal(t, "request", await(t, order))
	assert.Equal(t, "end", await(t, order))
}

func TestAHandoffNeedsAMessageThatANotificationCanHold(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		message string
		refused string
	}{
		"no message":                {" \n", "needs a message"},
		"the longest message":       {strings.Repeat("a", maxHandoffMessageBytes), ""},
		"one byte more than that":   {strings.Repeat("a", maxHandoffMessageBytes+1), "the limit is 4096 bytes"},
		"blanks around the longest": {" " + strings.Repeat("a", maxHandoffMessageBytes) + " ", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := ManagerConfig{}
			reports := reportHandoffs(&cfg)
			m := newTestManager(t, cfg)
			connectTestCompanion(t, m)
			err := handOffTestSession(t, m, tc.message)
			if tc.refused == "" {
				require.NoError(t, err)
				await(t, reports)
				return
			}
			var domain *DomainError
			require.ErrorAs(t, err, &domain)
			assert.Equal(t, codes.InvalidArgument, domain.Code)
			assert.Contains(t, domain.Message, tc.refused)
			assert.Equal(t, controllerAgent, m.SessionState("tab").GetController(), "the agent can correct its request")
			shutDown(m)
			assert.Empty(t, reports)
		})
	}
}
