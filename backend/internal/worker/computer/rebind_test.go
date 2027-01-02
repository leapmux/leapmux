package computer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// agentChanges are the two ways in which a tab gets another agent.
var agentChanges = map[string]func(*testing.T, *Manager){
	"another agent in To:": func(t *testing.T, m *Manager) { chooseAgent(t, m, "agent-2") },
	"a failover":           failOver,
}

func chooseAgent(t *testing.T, m *Manager, agentID string) *leapmuxv1.ComputerState {
	t.Helper()
	state := m.ChangeAgent(t.Context(), Actor{Kind: actorViewer, ID: "user-1"}, "tab", agentID)
	require.Equal(t, agentID, state.GetBoundAgentId())
	return state
}

func failOver(t *testing.T, m *Manager) {
	t.Helper()
	m.PauseForFailover(t.Context(), "tab")
	m.CommitFailoverBinding("tab", "agent-2")
}

func openSessionOfAgent(t *testing.T, m *Manager, mode leapmuxv1.ComputerSessionMode) *leapmuxv1.ComputerState {
	t.Helper()
	state, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: mode, BoundAgentID: "agent"})
	require.NoError(t, err)
	return state
}

func TestAFailoverEndsWhatTheOldAgentDidAndKeepsAVirtualDesktop(t *testing.T) {
	t.Parallel()
	for mode, stops := range map[leapmuxv1.ComputerSessionMode]int{modeVirtual: 0, modePhysical: 1} {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{DataDir: t.TempDir()})
			c := connectTestCompanion(t, m)
			generation := openSessionOfAgent(t, m, mode).GetSessionGeneration()
			watch := openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 800, EnableAudio: true})
			grantControl(t, m, "tab", controllerAgent, "")
			recordingID, err := startTestRecording(m, "tab", false, "agent")
			require.NoError(t, err)
			press := &leapmuxv1.ActOnComputerRequest{TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{computeraction.Input(computeraction.KeyDown("Shift"))}}
			_, err = m.Act(t.Context(), actorAgent, "agent", press)
			require.NoError(t, err)
			require.Equal(t, []string{"Shift"}, c.heldInputs("tab"))

			failOver(t, m)
			settle(t, m)
			assert.Len(t, c.requestsWhere(isStop), stops, "a stop ends every application of a virtual desktop")
			paused := m.SessionState("tab")
			assert.Equal(t, statusAwaitingHandback, paused.GetStatus())
			assert.Equal(t, IdleController(mode), paused.GetController())
			assert.Equal(t, "agent-2", paused.GetBoundAgentId())
			assert.False(t, paused.GetRecording())
			recording := m.recorder.RecordingByID(mediarecord.ComputerKind, "tab", recordingID)
			require.Eventually(t, func() bool { return !m.recorder.IsRunning(recording) }, testWait, time.Millisecond)
			if stops == 0 {
				assert.Empty(t, c.heldInputs("tab"))
				assert.Equal(t, recordingID, c.awaitRequest(t, isRecordingStop).GetStopRecordingEncoder().GetRecordingId())
				stream := c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig()
				assert.Equal(t, generation, stream.GetSessionGeneration())
				assert.False(t, hasViewport(stream.GetStreamConfig()), "the companion must not capture for nobody")
				assert.False(t, stream.GetStreamConfig().GetEnableAudio())
			}
			for len(watch.events) != 0 {
				<-watch.events
			}
			pushTestMedia(m, "tab", generation, testVideo(9))
			assert.Empty(t, watch.events, "a late picture of the old agent reaches nobody")
			press.SessionGeneration = paused.GetSessionGeneration()
			for _, agent := range []string{"agent", "agent-2"} {
				_, err = m.Act(t.Context(), actorAgent, agent, press)
				requireReason(t, err, reasonAwaitingHandback)
			}
			_, err = m.AdmitInspection("tab", 0)
			requireReason(t, err, reasonAwaitingHandback)

			resumed, err := handBack(t, m, "tab", controllerAgent, "")
			require.NoError(t, err)
			settle(t, m)
			assert.Equal(t, statusActive, resumed.GetStatus())
			assert.Equal(t, "agent-2", resumed.GetLeaseHolderId())
			assert.Len(t, c.requestsWhere(isStop), stops)
			native, _ := c.sessionGeneration("tab")
			assert.Greater(t, native, generation, "the new capture shows no picture of the old one")
			assert.EqualValues(t, 1280, c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig().GetStreamConfig().GetMaxWidth(), "the viewer sees the desktop again")
		})
	}
}

func TestAFailoverGivesNoControlOfAVirtualDesktopWhileAnInputStaysPressed(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openSessionOfAgent(t, m, modeVirtual)
	grantControl(t, m, "tab", controllerAgent, "")
	companion := presentCompanion(m)
	c.refuseRelease(true)
	failOver(t, m)
	_, err := handBack(t, m, "tab", controllerAgent, "")
	require.ErrorIs(t, err, errInputsHeld)
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
	select {
	case <-companion.closed:
		t.Error("the end of the connection ends the applications of the desktop")
	default:
	}
	c.refuseRelease(false)
	_, err = handBack(t, m, "tab", controllerAgent, "")
	require.NoError(t, err)
	assert.Empty(t, c.requestsWhere(isStop))
}

func TestAFailoverOfAVirtualDesktopWithoutAConfirmedReleaseEndsTheConnection(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openSessionOfAgent(t, m, modeVirtual)
	grantControl(t, m, "tab", controllerAgent, "")
	companion := presentCompanion(m)
	c.refuse(isRelease)
	failOver(t, m)
	await(t, companion.closed)
	state := m.SessionState("tab")
	assert.Equal(t, statusAwaitingHandback, state.GetStatus())
	assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED, state.GetBlockedReason())
	assert.Equal(t, "agent-2", state.GetBoundAgentId())
}

// A failover can end the Private Entry of the user.
func TestAFailoverDuringPrivateEntryShowsNoPrivatePictureOfAVirtualDesktop(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openSessionOfAgent(t, m, modeVirtual)
	size := &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 800}
	openTestWatch(t, m, "tab", "viewer", size)
	observer := openTestWatch(t, m, "tab", "observer", size)
	private := enterPrivateEntry(t, m, "tab", "viewer").GetSessionGeneration()
	failOver(t, m)
	assert.False(t, m.SessionState("tab").GetPrivateEntry())
	_, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err)
	pushTestMedia(m, "tab", private, testVideo(9))
	for len(observer.events) != 0 {
		assert.Nil(t, (<-observer.events).GetMedia(), "a private picture belongs to the old capture")
	}
	assert.Empty(t, c.requestsWhere(isStop))
}
