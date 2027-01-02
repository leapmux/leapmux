package computer

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

func onEachDesktop(t *testing.T, test func(t *testing.T, mode leapmuxv1.ComputerSessionMode)) {
	t.Helper()
	for _, mode := range []leapmuxv1.ComputerSessionMode{modePhysical, modeVirtual} {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()
			test(t, mode)
		})
	}
}

// startAsAgent lets the agent act. On a physical desktop, the user gives it control first.
func startAsAgent(t *testing.T, m *Manager, mode leapmuxv1.ComputerSessionMode, agentID string) {
	t.Helper()
	if mode == modePhysical {
		requireReason(t, clickAsAgent(t, m, agentID), reasonLeaseHeld)
		giveControl(t, m, controllerAgent, "")
	}
	require.NoError(t, clickAsAgent(t, m, agentID))
	assert.Equal(t, agentID, m.SessionState("tab").GetLeaseHolderId())
}

func pressAsAgent(t *testing.T, m *Manager, agentID, key string) error {
	t.Helper()
	_, err := act(t, m, actorAgent, agentID, m.SessionState("tab").GetSessionGeneration(), computeraction.Input(computeraction.KeyDown(key)))
	return err
}

func isNewPicture(e *computeripcv1.IpcEnvelope) bool {
	return isStart(e) || isStop(e) || isStreamConfig(e)
}

func TestAnotherAgentEndsOnlyTheControlOfTheOldOne(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{Queries: openTestQueries(t)})
		watch := openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 800, EnableAudio: true})
		startAsAgent(t, m, mode, "agent")
		require.NoError(t, agentRequests["the start of a recording"](t, m, "agent"))
		require.NoError(t, pressAsAgent(t, m, "agent", "Shift"))
		require.Equal(t, []string{"Shift"}, c.heldInputs("tab"))
		before := m.SessionState("tab")
		native, _ := c.sessionGeneration("tab")
		c.forgetRequests(t, m)
		discardEvents(watch)

		after := chooseAgent(t, m, "agent-2")
		settle(t, m)
		assert.Equal(t, statusActive, after.GetStatus())
		assert.Equal(t, IdleController(mode), after.GetController())
		assert.Empty(t, after.GetLeaseHolderId())
		assert.Equal(t, before.GetSessionGeneration(), after.GetSessionGeneration())
		assert.Equal(t, before.GetActiveRecordingId(), after.GetActiveRecordingId(), "the recording continues")
		assert.Empty(t, c.heldInputs("tab"))
		assert.Len(t, c.releasesOf("tab"), 1)
		assert.False(t, c.awaitRequest(t, isOverlay).GetUpdateOverlay().GetActiveControl())
		assert.Empty(t, c.requestsWhere(isNewPicture), "the capture continues")
		assert.Empty(t, c.requestsWhere(isRecordingStop))
		current, _ := c.sessionGeneration("tab")
		assert.Equal(t, native, current)
		assert.Contains(t, auditDetails(t, m), "COMPUTER_AUDIT_ACTOR_KIND_VIEWER user-1 Changed the agent to agent-2")

		pushTestMedia(m, "tab", before.GetSessionGeneration(), testVideo(9))
		pictures := 0
		for len(watch.events) != 0 {
			event := <-watch.events
			assert.Nil(t, event.GetClearFrame(), "no view loses its picture")
			if event.GetMedia().GetVideo() != nil {
				pictures++
			}
		}
		assert.Equal(t, 1, pictures, "the picture continues")

		for request, send := range agentRequests {
			err := send(t, m, "agent")
			requireReason(t, err, reasonLeaseHeld)
			assert.ErrorContains(t, err, "This Computer tab belongs to another agent.", request)
		}
		startAsAgent(t, m, mode, "agent-2")
		require.NoError(t, agentRequests["the stop of a recording"](t, m, "agent-2"), "the new agent stops the recording of the old one")
		assert.False(t, m.SessionState("tab").GetRecording())
	})
}

func TestATabCanLoseItsAgent(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{Queries: openTestQueries(t)})
		startAsAgent(t, m, mode, "agent")
		require.NoError(t, agentRequests["the start of a recording"](t, m, "agent"))
		require.NoError(t, pressAsAgent(t, m, "agent", "Shift"))
		state := chooseAgent(t, m, "")
		assert.Equal(t, statusActive, state.GetStatus())
		assert.Equal(t, IdleController(mode), state.GetController())
		assert.Empty(t, c.heldInputs("tab"))
		assert.Contains(t, auditDetails(t, m), "user-1 Removed the agent")
		require.ErrorContains(t, clickAsAgent(t, m, "agent"), "This Computer tab has no agent.")
		require.NoError(t, setRecording(t, m, actorViewer, "user-1", state.GetSessionGeneration(), false), "the user stops the recording of the old agent")
		chooseAgent(t, m, "agent")
		startAsAgent(t, m, mode, "agent")
	})
}

func TestTheSameAgentChangesNothing(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{Queries: openTestQueries(t)})
		watch := openTestWatch(t, m, "tab", "viewer", nil)
		startAsAgent(t, m, mode, "agent")
		inspect(t, m, "screenshot", "agent")
		before, log := m.SessionState("tab"), auditDetails(t, m)
		c.forgetRequests(t, m)
		discardEvents(watch)
		after := chooseAgent(t, m, "agent")
		assert.Equal(t, before.String(), after.String())
		assert.Empty(t, watch.events)
		assert.Empty(t, c.requestsWhere(func(*computeripcv1.IpcEnvelope) bool { return true }))
		assert.Equal(t, log, auditDetails(t, m))
		require.NoError(t, clickAsAgent(t, m, "agent"), "its read stays good")
	})
}

func TestAnotherAgentChangesNothingForAUserWhoHasControl(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		name := "control"
		if private {
			name = "Private Entry"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
				m, c := openDesktop(t, mode, ManagerConfig{})
				watch := openTestWatch(t, m, "tab", "viewer", nil)
				if private {
					enterPrivateEntry(t, m, "tab", "viewer")
				} else {
					giveControl(t, m, controllerViewer, "viewer")
				}
				generation := m.SessionState("tab").GetSessionGeneration()
				require.NoError(t, sendInput(t, m, generation, computeraction.KeyDown("Shift")))
				c.forgetRequests(t, m)
				m.mu.Lock()
				before := m.sessions["tab"].controlLocked()
				m.mu.Unlock()
				discardEvents(watch)

				state := chooseAgent(t, m, "agent-2")
				settle(t, m)
				assert.Equal(t, controllerViewer, state.GetController())
				assert.Equal(t, private, state.GetPrivateEntry())
				assert.Equal(t, generation, state.GetSessionGeneration())
				m.mu.Lock()
				assert.Equal(t, before, m.sessions["tab"].controlLocked())
				m.mu.Unlock()
				assert.Empty(t, c.releasesOf("tab"), "no input of the user ends")
				assert.Empty(t, c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool { return isNewPicture(e) || isOverlay(e) }))
				require.Len(t, watch.events, 1)
				assert.Equal(t, "agent-2", (<-watch.events).GetState().GetBoundAgentId())
				require.NoError(t, sendInput(t, m, generation, computeraction.KeyUp("Shift")))
				requireReason(t, clickAsAgent(t, m, "agent"), map[bool]leapmuxv1.RpcErrorReason{false: reasonLeaseHeld, true: reasonHostPaused}[private])

				giveControl(t, m, controllerAgent, "")
				require.NoError(t, clickAsAgent(t, m, "agent-2"))
			})
		})
	}
}

func TestAnotherAgentKeepsAPause(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{})
		startAsAgent(t, m, mode, "agent")
		c.forgetRequests(t, m)
		before := pauseByStopShortcut(t, m, c, "tab")
		c.awaitRequest(t, isRelease) // The pause releases the inputs in the background.
		c.forgetRequests(t, m)
		after := chooseAgent(t, m, "agent-2")
		assert.Equal(t, statusAwaitingHandback, after.GetStatus())
		assert.Equal(t, before.GetBlockedReason(), after.GetBlockedReason())
		assert.Equal(t, before.GetBlockedMessage(), after.GetBlockedMessage())
		assert.Equal(t, before.GetSessionGeneration(), after.GetSessionGeneration())
		assert.Empty(t, c.requestsWhere(func(*computeripcv1.IpcEnvelope) bool { return true }))
		for _, agentID := range []string{"agent", "agent-2"} {
			requireReason(t, clickAsAgent(t, m, agentID), reasonAwaitingHandback)
		}
		state, err := handBack(t, m, "tab", controllerAgent, "")
		require.NoError(t, err)
		assert.Equal(t, "agent-2", state.GetLeaseHolderId())
		require.NoError(t, clickAsAgent(t, m, "agent-2"))
	})
}

func TestTheNewAgentDoesNotStopTheRecordingOfTheUser(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, _ := openDesktop(t, mode, ManagerConfig{})
		startAsAgent(t, m, mode, "agent")
		generation := m.SessionState("tab").GetSessionGeneration()
		require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, true))
		chooseAgent(t, m, "agent-2")
		startAsAgent(t, m, mode, "agent-2")
		require.Error(t, agentRequests["the stop of a recording"](t, m, "agent-2"))
		assert.True(t, m.SessionState("tab").GetRecording())
		assert.Len(t, m.recorder.List(mediarecord.ComputerKind, "tab"), 1)
	})
}

// No action of the old agent runs after the choice, and no input of it reaches the new one.
func TestAnotherAgentDuringAnActionOfTheOldOne(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{})
		startAsAgent(t, m, mode, "agent")
		generation := m.SessionState("tab").GetSessionGeneration()
		c.forgetRequests(t, m)
		arrived, release := c.hold(t, isAction)
		batch := func(actions ...*leapmuxv1.ComputerAction) <-chan error {
			return inBackground(func() error {
				_, err := m.Act(context.Background(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{TabId: "tab", SessionGeneration: generation, Actions: actions})
				return err
			})
		}
		running := batch(computeraction.Input(computeraction.MouseDown(computeraction.At(1, 1), leftButton)), testClick())
		await(t, arrived)
		waiting := batch(testPress("Enter"))
		chosen := inBackground(func() *leapmuxv1.ComputerState {
			return m.ChangeAgent(context.Background(), Actor{Kind: actorViewer, ID: "user-1"}, "tab", "agent-2")
		})
		require.Eventually(t, func() bool { return controllerOf(m) == IdleController(mode) }, testWait, time.Millisecond, "the old agent loses control at once")
		assert.Equal(t, "agent-2", m.SessionState("tab").GetBoundAgentId())
		release()
		for _, ended := range []<-chan error{running, waiting} {
			err := await(t, ended)
			requireReason(t, err, reasonLeaseHeld)
			assert.ErrorContains(t, err, "This Computer tab belongs to another agent.")
		}
		assert.Equal(t, statusActive, await(t, chosen).GetStatus())
		assert.Len(t, c.requestsWhere(isAction), 1, "only the action that ran already")
		assert.Empty(t, c.heldInputs("tab"))
		startAsAgent(t, m, mode, "agent-2")
	})
}

func TestTheLateReleaseOfTheOldAgentEndsNoInputOfTheNewOne(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	require.NoError(t, pressAsAgent(t, m, "agent", "Shift"))
	m.mu.Lock()
	s := m.sessions["tab"]
	s.boundAgentID = "agent-2"
	revocation := m.revokeControlLocked(s)
	m.mu.Unlock()
	// The new agent gets policyMu before the choice does.
	require.NoError(t, pressAsAgent(t, m, "agent-2", "Alt"))
	require.Equal(t, []string{"Alt"}, c.heldInputs("tab"), "the new agent acts only after the release")
	m.policyMu.Lock()
	err := m.finishControlRevocation(t.Context(), revocation, workerActor(""), leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE, "late")
	m.policyMu.Unlock()
	require.NoError(t, err)
	assert.Equal(t, []string{"Alt"}, c.heldInputs("tab"))
	assert.Equal(t, controllerAgent, controllerOf(m))
}

func TestAnotherAgentDuringTheStartOfASession(t *testing.T) {
	t.Parallel()
	choose := func(m *Manager) <-chan *leapmuxv1.ComputerState {
		return inBackground(func() *leapmuxv1.ComputerState {
			return m.ChangeAgent(context.Background(), Actor{Kind: actorViewer, ID: "user-1"}, "tab", "agent-2")
		})
	}
	t.Run("the first start", func(t *testing.T) {
		t.Parallel()
		onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			arrived, release := c.hold(t, isStart)
			opened := inBackground(func() error {
				_, err := m.OpenSession(context.Background(), SessionOptions{TabID: "tab", Mode: mode, BoundAgentID: "agent"})
				return err
			})
			await(t, arrived)
			chosen := choose(m)
			require.Eventually(t, func() bool { return m.SessionState("tab").GetBoundAgentId() == "agent-2" }, testWait, time.Millisecond)
			release()
			require.NoError(t, await(t, opened))
			await(t, chosen)
			assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
			require.Error(t, clickAsAgent(t, m, "agent"))
			startAsAgent(t, m, mode, "agent-2")
			assert.Len(t, c.requestsWhere(isStart), 1)
		})
	})
	t.Run("a handback to the old agent", func(t *testing.T) {
		t.Parallel()
		onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
			m, c := openDesktop(t, mode, ManagerConfig{})
			generation := pauseByStopShortcut(t, m, c, "tab").GetSessionGeneration()
			arrived, release := c.hold(t, isStart)
			resumed := inBackground(func() error {
				_, err := m.SetControl(context.Background(), "user-1", &leapmuxv1.SetComputerControlRequest{
					TabId: "tab", Controller: controllerAgent, ExplicitHandback: true, SessionGeneration: generation,
				})
				return err
			})
			await(t, arrived)
			chosen := choose(m)
			require.Eventually(t, func() bool { return m.SessionState("tab").GetBoundAgentId() == "agent-2" }, testWait, time.Millisecond)
			release()
			require.NoError(t, await(t, resumed))
			await(t, chosen)
			state := m.SessionState("tab")
			assert.Equal(t, statusActive, state.GetStatus())
			assert.Equal(t, IdleController(mode), state.GetController(), "the user gave control to the old agent, and not to the new one")
			startAsAgent(t, m, mode, "agent-2")
		})
	})
}

func TestTheOldAgentThatTakesControlDuringTheChoiceGetsNone(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	arrived, release := c.hold(t, isRelease)
	generation := m.SessionState("tab").GetSessionGeneration()
	acted := inBackground(func() error {
		_, err := m.Act(context.Background(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()}})
		return err
	})
	await(t, arrived)
	assert.Equal(t, controllerNobody, chooseAgent(t, m, "agent-2").GetController())
	release()
	require.ErrorContains(t, await(t, acted), "This Computer tab belongs to another agent.")
	assert.Equal(t, controllerNobody, controllerOf(m))
	assert.Empty(t, c.requestsWhere(isAction))
	require.NoError(t, clickAsAgent(t, m, "agent-2"))
}

func TestAnAgentTakesNoControlForTheOneThatReplacedIt(t *testing.T) {
	t.Parallel()
	m, c := openDesktop(t, modeVirtual, ManagerConfig{})
	chooseAgent(t, m, "agent-2")
	c.forgetRequests(t, m)
	m.policyMu.Lock()
	_, err := m.setControl(t.Context(), Actor{Kind: actorAgent, ID: "agent"}, &leapmuxv1.SetComputerControlRequest{
		TabId: "tab", Controller: controllerAgent, SessionGeneration: m.SessionState("tab").GetSessionGeneration(),
	}, nil)
	m.policyMu.Unlock()
	require.ErrorContains(t, err, "This Computer tab belongs to another agent.")
	assert.Equal(t, controllerNobody, controllerOf(m))
	assert.Empty(t, c.releasesOf("tab"))
}

func TestTwoChoicesOneDirectlyAfterTheOther(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{Queries: openTestQueries(t)})
		startAsAgent(t, m, mode, "agent")
		inspect(t, m, "screenshot", "agent")
		c.forgetRequests(t, m)
		opened, release := holdStartOfAnotherTab(t, m, c)
		var chosen []<-chan *leapmuxv1.ComputerState
		for _, agentID := range []string{"agent-2", "agent-3", "agent"} {
			chosen = append(chosen, inBackground(func() *leapmuxv1.ComputerState {
				return m.ChangeAgent(context.Background(), Actor{Kind: actorViewer, ID: "user-1"}, "tab", agentID)
			}))
			require.Eventually(t, func() bool { return m.SessionState("tab").GetBoundAgentId() == agentID }, testWait, time.Millisecond, "a start of another tab delays no choice")
			assert.Equal(t, IdleController(mode), controllerOf(m))
		}
		release()
		require.NoError(t, await(t, opened))
		for _, state := range chosen {
			assert.Equal(t, statusActive, await(t, state).GetStatus())
		}
		assert.Len(t, c.releasesOf("tab"), 1, "only the first choice ended a control")
		if mode == modePhysical {
			giveControl(t, m, controllerAgent, "")
		}
		requireReason(t, clickAsAgent(t, m, "agent"), reasonStale)
		inspect(t, m, "screenshot", "agent")
		require.NoError(t, clickAsAgent(t, m, "agent"))
	})
}

// The new agent is like the first agent of a new tab.
func TestTheNewAgentNeedsAReadOnlyForWhatItSawBefore(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		for name, read := range map[string]bool{"it read nothing": false, "it read the screen before the choice": true} {
			m, _ := openDesktop(t, mode, ManagerConfig{})
			startAsAgent(t, m, mode, "agent")
			if read {
				inspect(t, m, "snapshot", "agent-2")
			}
			chooseAgent(t, m, "agent-2")
			if mode == modePhysical {
				giveControl(t, m, controllerAgent, "")
			}
			_, err := act(t, m, actorAgent, "agent-2", m.SessionState("tab").GetSessionGeneration(),
				computeraction.AppOpen("Mail"), computeraction.AppRun("xterm"), testPress("Enter"))
			assert.Equal(t, read, err != nil, "%s: %v", name, err)
			inspect(t, m, "snapshot", "agent-2")
			require.NoError(t, clickAsAgent(t, m, "agent-2"), name)
		}
	})
}

func TestAnInputThatStaysPressedGivesTheNewAgentNoControl(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{})
		startAsAgent(t, m, mode, "agent")
		c.refuseRelease(true)
		state := chooseAgent(t, m, "agent-2")
		assert.Equal(t, statusActive, state.GetStatus())
		start := func() error {
			if mode == modeVirtual {
				return clickAsAgent(t, m, "agent-2")
			}
			_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{TabId: "tab", Controller: controllerAgent, SessionGeneration: state.GetSessionGeneration()})
			return err
		}
		require.ErrorIs(t, start(), errInputsHeld)
		assert.Equal(t, IdleController(mode), controllerOf(m))
		c.refuseRelease(false)
		require.NoError(t, start())
		require.NoError(t, clickAsAgent(t, m, "agent-2"))
	})
}

func TestAnotherAgentWithoutAConfirmedReleasePausesTheSession(t *testing.T) {
	t.Parallel()
	onEachDesktop(t, func(t *testing.T, mode leapmuxv1.ComputerSessionMode) {
		m, c := openDesktop(t, mode, ManagerConfig{})
		startAsAgent(t, m, mode, "agent")
		c.refuse(isRelease)
		state := chooseAgent(t, m, "agent-2")
		assert.Equal(t, statusAwaitingHandback, state.GetStatus())
		assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED, state.GetBlockedReason())
	})
}
