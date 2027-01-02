package computer

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

// openDesktop opens the tab "tab" of the agent "agent". Nobody gave control to anybody.
func openDesktop(t *testing.T, mode leapmuxv1.ComputerSessionMode, cfg ManagerConfig) (*Manager, *testCompanion) {
	t.Helper()
	cfg.DataDir = t.TempDir()
	m := newTestManager(t, cfg)
	c := connectTestCompanion(t, m)
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: mode, BoundAgentID: "agent"})
	require.NoError(t, err)
	return m, c
}

func controllerOf(m *Manager) leapmuxv1.ComputerController {
	return m.SessionState("tab").GetController()
}

// giveControl is a request of a user that is no handback after a pause.
func giveControl(t *testing.T, m *Manager, controller leapmuxv1.ComputerController, viewerID string) {
	t.Helper()
	_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: "tab", Controller: controller, ViewerId: viewerID, SessionGeneration: m.SessionState("tab").GetSessionGeneration(),
	})
	require.NoError(t, err)
}

// agentRequests are the requests of an agent that need control.
var agentRequests = map[string]func(t *testing.T, m *Manager, agentID string) error{
	"a click": clickAsAgent,
	"a batch": func(t *testing.T, m *Manager, agentID string) error {
		_, err := act(t, m, actorAgent, agentID, m.SessionState("tab").GetSessionGeneration(), testClick(), testType("x"))
		return err
	},
	"a write to the clipboard": func(t *testing.T, m *Manager, agentID string) error {
		_, err := act(t, m, actorAgent, agentID, m.SessionState("tab").GetSessionGeneration(), computeraction.ClipboardWrite("x"))
		return err
	},
	"the start of a recording": func(t *testing.T, m *Manager, agentID string) error {
		return setRecording(t, m, actorAgent, agentID, m.SessionState("tab").GetSessionGeneration(), true)
	},
	"the stop of a recording": func(t *testing.T, m *Manager, agentID string) error {
		return setRecording(t, m, actorAgent, agentID, m.SessionState("tab").GetSessionGeneration(), false)
	},
	"a handoff": func(t *testing.T, m *Manager, agentID string) error {
		return handOff(t, m, agentID, m.SessionState("tab").GetSessionGeneration(), "Sign in")
	},
}

func TestTheAgentTakesControlOnlyOfADesktopWithoutAPerson(t *testing.T) {
	t.Parallel()
	for _, mode := range []leapmuxv1.ComputerSessionMode{modeVirtual, modePhysical} {
		for name, request := range agentRequests {
			t.Run(mode.String()+"/"+name, func(t *testing.T) {
				t.Parallel()
				m, c := openDesktop(t, mode, ManagerConfig{Queries: openTestQueries(t)})
				watch := openTestWatch(t, m, "tab", "viewer", nil)
				c.forgetRequests(t, m)
				if mode == modePhysical {
					assert.Equal(t, controllerLocal, controllerOf(m))
					err := request(t, m, "agent")
					requireReason(t, err, reasonLeaseHeld)
					assert.ErrorContains(t, err, "The local user controls this desktop.")
					assert.Equal(t, controllerLocal, controllerOf(m))
					assert.Empty(t, c.requestsWhere(func(*computeripcv1.IpcEnvelope) bool { return true }))
					return
				}
				assert.Equal(t, controllerNobody, controllerOf(m))
				require.NoError(t, request(t, m, "agent"))
				state := lastState(t, watch)
				if name == "a handoff" {
					assert.Equal(t, controllerNobody, state.GetController())
					assert.Equal(t, "Sign in", state.GetHandoffMessage())
				} else {
					assert.Equal(t, controllerAgent, state.GetController())
					assert.Equal(t, "agent", state.GetLeaseHolderId())
				}
				assert.Contains(t, auditDetails(t, m), "COMPUTER_AUDIT_ACTOR_KIND_AGENT agent The agent has control")
				settle(t, m)
				requests := c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool {
					return isRelease(e) || isOverlay(e) || isAction(e) || isRecordingStart(e)
				})
				require.GreaterOrEqual(t, len(requests), 2)
				assert.True(t, isRelease(requests[0]), "the companion releases each input before the agent acts")
				require.True(t, isOverlay(requests[1]))
				assert.True(t, requests[1].GetUpdateOverlay().GetActiveControl())
			})
		}
	}
}

func TestAnAgentTakesControlAgainAfterTheEndOfItsLease(t *testing.T) {
	t.Parallel()
	for name, tick := range map[string]bool{"after the next tick": true, "before the next tick": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := quartz.NewMock(t)
			m, c := openDesktop(t, modeVirtual, ManagerConfig{Queries: openTestQueries(t), Clock: clock, AgentLeaseTTL: time.Minute})
			inspect(t, m, "screenshot", "agent")
			require.NoError(t, clickAsAgent(t, m, "agent"))
			m.mu.Lock()
			m.sessions["tab"].leaseExpiresAt = clock.Now()
			m.mu.Unlock()
			if tick {
				m.CheckLeaseExpirations(t.Context())
				assert.Equal(t, controllerNobody, controllerOf(m))
				assert.Contains(t, auditDetails(t, m), "control lease expired; nobody has control")
				settle(t, m)
				overlays := c.requestsWhere(isOverlay)
				overlay := overlays[len(overlays)-1].GetUpdateOverlay()
				assert.False(t, overlay.GetActiveControl())
				assert.Equal(t, "Nobody", overlay.GetControllerLabel())
			}
			require.NoError(t, clickAsAgent(t, m, "agent"), "nobody changed the desktop, so the old read is good")
			assert.Equal(t, controllerAgent, controllerOf(m))
			m.CheckLeaseExpirations(t.Context())
			assert.Equal(t, controllerAgent, controllerOf(m), "the lease is new")
		})
	}
}

func TestAnAgentWaitsForTheUserAndThenReadsTheScreenAgain(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, m *Manager){
		"the lease of the user ends": func(t *testing.T, m *Manager) {
			m.mu.Lock()
			m.sessions["tab"].leaseExpiresAt = m.clock.Now()
			m.mu.Unlock()
			m.CheckLeaseExpirations(t.Context())
		},
		"the user gives control to nobody":         func(t *testing.T, m *Manager) { giveControl(t, m, controllerNobody, "") },
		"the user gives control to the local user": func(t *testing.T, m *Manager) { giveControl(t, m, controllerLocal, "") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, c := openDesktop(t, modeVirtual, ManagerConfig{})
			inspect(t, m, "snapshot", "agent")
			giveControl(t, m, controllerViewer, "viewer")
			for request, send := range agentRequests {
				err := send(t, m, "agent")
				requireReason(t, err, reasonLeaseHeld)
				assert.ErrorContains(t, err, "A viewer controls this desktop.", request)
			}
			assert.False(t, m.TakesControl("tab", "agent"))
			inspect(t, m, "snapshot", "agent")
			end(t, m)
			assert.Equal(t, controllerNobody, controllerOf(m))
			requireReason(t, clickAsAgent(t, m, "agent"), reasonStale)
			assert.Empty(t, c.requestsWhere(isAction))
			inspect(t, m, "snapshot", "agent")
			require.NoError(t, clickAsAgent(t, m, "agent"))
		})
	}
}

func TestAPauseOfAVirtualDesktopKeepsItsHandback(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	inspect(t, m, "snapshot", "agent")
	require.NoError(t, clickAsAgent(t, m, "agent"))
	pauseByStopShortcut(t, m, c, "tab")
	for request, send := range agentRequests {
		requireReason(t, send(t, m, "agent"), reasonAwaitingHandback)
		assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus(), request)
	}
	assert.False(t, m.TakesControl("tab", "agent"))
	_, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err)
	assert.Equal(t, controllerNobody, controllerOf(m))
	assert.True(t, m.TakesControl("tab", "agent"))
	requireReason(t, clickAsAgent(t, m, "agent"), reasonStale)
	inspect(t, m, "snapshot", "agent")
	require.NoError(t, clickAsAgent(t, m, "agent"))
}

func TestAnOpenHandoffKeepsTheAgentWaiting(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	require.NoError(t, clickAsAgent(t, m, "agent"))
	require.NoError(t, agentRequests["a handoff"](t, m, "agent"))
	assert.Equal(t, controllerNobody, controllerOf(m))
	requireWaiting := func() {
		t.Helper()
		for request, send := range agentRequests {
			err := send(t, m, "agent")
			requireReason(t, err, reasonLeaseHeld)
			assert.ErrorContains(t, err, "Your request for help waits for a user.", request)
		}
		assert.False(t, m.TakesControl("tab", "agent"))
		assert.Equal(t, "Sign in", m.SessionState("tab").GetHandoffMessage())
	}
	requireWaiting()
	// The user does the step and only closes the view.
	giveControl(t, m, controllerViewer, "viewer")
	giveControl(t, m, controllerNobody, "")
	requireWaiting()
	assert.Len(t, c.requestsWhere(isAction), 1)

	giveControl(t, m, controllerAgent, "")
	assert.Empty(t, m.SessionState("tab").GetHandoffMessage())
	require.NoError(t, clickAsAgent(t, m, "agent"))
}

func TestOnlyTheAgentOfTheTabTakesControl(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{Queries: openTestQueries(t)})
	const each = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := map[string][]error{}
	for range each {
		for _, agentID := range []string{"agent", "agent-2"} {
			wg.Go(func() {
				if err := clickAsAgent(t, m, agentID); err != nil {
					mu.Lock()
					failed[agentID] = append(failed[agentID], err)
					mu.Unlock()
				}
			})
		}
	}
	wg.Wait()
	assert.Empty(t, failed["agent"])
	require.Len(t, failed["agent-2"], each)
	for _, err := range failed["agent-2"] {
		requireReason(t, err, reasonLeaseHeld)
		assert.ErrorContains(t, err, "This Computer tab belongs to another agent.")
	}
	assert.Equal(t, "agent", m.SessionState("tab").GetLeaseHolderId())
	assert.Len(t, c.requestsWhere(isAction), each)
	assert.Equal(t, 1, strings.Count(auditDetails(t, m), "The agent has control"), "the agent took control one time")
	assert.True(t, slices.ContainsFunc(c.requestsWhere(isOverlay), func(e *computeripcv1.IpcEnvelope) bool { return e.GetUpdateOverlay().GetActiveControl() }))
}

func TestOnlyAnAgentWithATabTakesControl(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	generation := m.SessionState("tab").GetSessionGeneration()
	_, err := act(t, m, actorViewer, "user-1", generation, testClick())
	requireReason(t, err, reasonLeaseHeld)
	require.ErrorContains(t, err, "Nobody controls this desktop.")
	require.ErrorContains(t, clickAsAgent(t, m, ""), "does not identify the agent")
	m.mu.Lock()
	m.sessions["tab"].boundAgentID = ""
	m.mu.Unlock()
	require.ErrorContains(t, clickAsAgent(t, m, "agent"), "This Computer tab has no agent.")
	_, err = act(t, m, actorAgent, "agent", generation-1, testClick())
	requireReason(t, err, reasonStale)
	assert.False(t, m.TakesControl("tab", "agent"))
	assert.False(t, m.TakesControl("tab", ""))
	assert.Equal(t, controllerNobody, controllerOf(m))
	assert.Empty(t, c.requestsWhere(isAction))
}

func TestAUserTakesControlDuringTheActionThatTookIt(t *testing.T) {
	t.Parallel()
	for name, match := range map[string]func(*computeripcv1.IpcEnvelope) bool{"during the action": isAction, "while the agent takes control": isRelease} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, c := openDesktop(t, modeVirtual, ManagerConfig{})
			generation := m.SessionState("tab").GetSessionGeneration()
			arrived, release := c.hold(t, match)
			acted := inBackground(func() error {
				_, err := m.Act(context.Background(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
					TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick(), testClick(), testClick()},
				})
				return err
			})
			await(t, arrived)
			taken := inBackground(func() error {
				_, err := m.SetControl(context.Background(), "user-1", &leapmuxv1.SetComputerControlRequest{
					TabId: "tab", Controller: controllerViewer, ViewerId: "viewer", SessionGeneration: generation,
				})
				return err
			})
			if name == "during the action" {
				require.Eventually(t, func() bool { return controllerOf(m) == controllerNobody }, testWait, time.Millisecond, "the agent loses control at once")
			}
			release()
			require.NoError(t, await(t, taken))
			_ = await(t, acted)
			settle(t, m)
			assert.Equal(t, controllerViewer, controllerOf(m))
			ran := len(c.requestsWhere(isAction))
			if name == "during the action" {
				assert.Equal(t, 1, ran)
			}
			requireReason(t, clickAsAgent(t, m, "agent"), reasonLeaseHeld)
			assert.Len(t, c.requestsWhere(isAction), ran)
		})
	}
}

func TestABatchThatLostControlDoesNotTakeItAgain(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	generation := m.SessionState("tab").GetSessionGeneration()
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if isAction(request) {
			// A user takes control and leaves during the first action.
			m.mu.Lock()
			s := m.sessions["tab"]
			m.grantControlLocked(s, controlGrant{controller: controllerViewer, holder: "viewer"})
			m.dropLeaseLocked(s)
			m.mu.Unlock()
		}
		return nil, false
	})
	_, err := act(t, m, actorAgent, "agent", generation, testClick(), testClick())
	requireReason(t, err, reasonLeaseHeld)
	require.ErrorContains(t, err, "You lost control of this desktop during the request.")
	assert.Len(t, c.requestsWhere(isAction), 1)
	assert.Equal(t, controllerNobody, controllerOf(m))
}

func TestThePolicyLimitsTheAgentOfAVirtualDesktop(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	require.NoError(t, clickAsAgent(t, m, "agent"))
	require.NoError(t, setLocalPolicy(t, m, policyObserve))
	assert.Equal(t, controllerNobody, controllerOf(m), "the lower policy ends the control")
	for request, send := range agentRequests {
		requireReason(t, send(t, m, "agent"), reasonPolicyDisabled)
		assert.Equal(t, controllerNobody, controllerOf(m), request)
	}
	assert.False(t, m.TakesControl("tab", "agent"))
	assert.Len(t, c.requestsWhere(isAction), 1)
	require.NoError(t, setLocalPolicy(t, m, policyControl))
	require.NoError(t, clickAsAgent(t, m, "agent"))
}

func TestADesktopThatNobodyControlsLosesNoControl(t *testing.T) {
	t.Parallel()
	t.Run("it shows no controller at its start", func(t *testing.T) {
		t.Parallel()
		m, c := openDesktop(t, modeVirtual, ManagerConfig{})
		settle(t, m)
		assert.Empty(t, c.requestsWhere(isOverlay))
	})
	t.Run("a lower policy ends nothing", func(t *testing.T) {
		t.Parallel()
		m, c := openDesktop(t, modeVirtual, ManagerConfig{Queries: openTestQueries(t)})
		c.forgetRequests(t, m)
		writeLocalPolicy(t, m, policyObserve)
		_, ended, err := m.ReloadPolicy(t.Context())
		require.NoError(t, err)
		assert.Zero(t, ended)
		assert.Empty(t, c.requestsWhere(isRelease))
		assert.NotContains(t, auditDetails(t, m), "nobody has control")
	})
	t.Run("a user takes it in one step", func(t *testing.T) {
		t.Parallel()
		m, _ := openDesktop(t, modeVirtual, ManagerConfig{})
		watch := openTestWatch(t, m, "tab", "viewer", nil)
		discardEvents(watch)
		giveControl(t, m, controllerViewer, "viewer")
		require.Len(t, watch.events, 1)
		assert.Equal(t, controllerViewer, (<-watch.events).GetState().GetController())
	})
	t.Run("its agent waits for the start", func(t *testing.T) {
		t.Parallel()
		m, _ := openDesktop(t, modeVirtual, ManagerConfig{})
		assert.True(t, m.TakesControl("tab", "agent"))
		m.mu.Lock()
		m.sessions["tab"].status = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_READY
		m.mu.Unlock()
		assert.False(t, m.TakesControl("tab", "agent"))
		require.Error(t, clickAsAgent(t, m, "agent"))
		assert.Equal(t, controllerNobody, controllerOf(m))
	})
}

func TestAnInputThatStaysPressedGivesTheAgentNoControl(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	c.refuseRelease(true)
	err := clickAsAgent(t, m, "agent")
	require.ErrorIs(t, err, errInputsHeld)
	assert.Equal(t, controllerNobody, controllerOf(m))
	assert.Empty(t, c.requestsWhere(isAction))
	c.refuseRelease(false)
	require.NoError(t, clickAsAgent(t, m, "agent"))
}
