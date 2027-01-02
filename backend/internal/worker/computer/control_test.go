package computer

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

// controlEnd is one way in which a controller loses control or the companion gets a
// new controller. run gets a context that already ended.
type controlEnd struct {
	name       string
	controller leapmuxv1.ComputerController
	run        func(t *testing.T, m *Manager, ended context.Context) error
	// reported is false when no caller waits for the result.
	reported bool
}

func controlEnds(clock *quartz.Mock, watch **Watcher) []controlEnd {
	change := func(controller leapmuxv1.ComputerController, viewerID string) func(*testing.T, *Manager, context.Context) error {
		return func(_ *testing.T, m *Manager, ended context.Context) error {
			_, err := m.SetControl(ended, "user-1", &leapmuxv1.SetComputerControlRequest{
				TabId: "tab", Controller: controller, ViewerId: viewerID, SessionGeneration: m.SessionState("tab").GetSessionGeneration(),
			})
			return err
		}
	}
	return []controlEnd{
		{name: "a viewer takes control from the agent", controller: controllerAgent, run: change(controllerViewer, "viewer"), reported: true},
		{name: "another viewer takes control", controller: controllerViewer, run: change(controllerViewer, "other"), reported: true},
		{name: "the viewer gives control back", controller: controllerViewer, run: change(controllerLocal, ""), reported: true},
		{name: "Private Entry begins", controller: controllerViewer, run: func(_ *testing.T, m *Manager, ended context.Context) error {
			_, err := m.SetControl(ended, "user-1", &leapmuxv1.SetComputerControlRequest{
				TabId: "tab", PrivateEntry: true, ViewerId: "viewer", SessionGeneration: m.SessionState("tab").GetSessionGeneration(),
			})
			return err
		}, reported: true},
		{name: "the agent hands off", controller: controllerAgent, run: func(_ *testing.T, m *Manager, ended context.Context) error {
			_, err := m.HandOff(ended, Actor{Kind: actorAgent, ID: "agent"}, &leapmuxv1.HandOffComputerRequest{
				TabId: "tab", SessionGeneration: m.SessionState("tab").GetSessionGeneration(), Reason: "Sign in",
			})
			return err
		}, reported: true},
		{name: "the policy falls to OBSERVE", controller: controllerAgent, run: func(_ *testing.T, m *Manager, ended context.Context) error {
			_, err := m.SetRemotePolicy(ended, "user-1", &leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyObserve})
			return err
		}, reported: true},
		{name: "the lease ends", controller: controllerAgent, run: func(t *testing.T, m *Manager, _ context.Context) error {
			clock.Advance(time.Second).MustWait(t.Context())
			m.CheckLeaseExpirations(t.Context())
			return nil
		}},
		{name: "the stream of the controlling viewer ends", controller: controllerViewer, run: func(*testing.T, *Manager, context.Context) error {
			(*watch).Close()
			return nil
		}},
	}
}

func setUpControlEnd(t *testing.T, end func(*quartz.Mock, **Watcher) controlEnd) (*Manager, *testCompanion, controlEnd) {
	t.Helper()
	clock := quartz.NewMock(t)
	var watch *Watcher
	tc := end(clock, &watch)
	m := newTestManager(t, ManagerConfig{Clock: clock, AgentLeaseTTL: time.Second})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	watch = openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", tc.controller, "viewer")
	c.forgetRequests(t, m)
	return m, c, tc
}

func TestEachEndOfControlReleasesTheHeldInputsAlthoughTheRequestEnded(t *testing.T) {
	t.Parallel()
	for i, listed := range controlEnds(nil, nil) {
		t.Run(listed.name, func(t *testing.T) {
			t.Parallel()
			m, c, tc := setUpControlEnd(t, func(clock *quartz.Mock, watch **Watcher) controlEnd { return controlEnds(clock, watch)[i] })
			ended, cancel := context.WithCancel(t.Context())
			cancel()
			require.NoError(t, tc.run(t, m, ended))
			generation, _ := c.sessionGeneration("tab")
			release := c.awaitRequest(t, isRelease).GetReleaseHeldInputs()
			assert.Equal(t, generation, release.GetSessionGeneration())
			assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
		})
	}
}

func TestFailedReleaseOfHeldInputsPausesTheSessionAndIsReported(t *testing.T) {
	t.Parallel()
	for i, listed := range controlEnds(nil, nil) {
		t.Run(listed.name, func(t *testing.T) {
			t.Parallel()
			m, c, tc := setUpControlEnd(t, func(clock *quartz.Mock, watch **Watcher) controlEnd { return controlEnds(clock, watch)[i] })
			m.mu.Lock()
			companion := m.companion
			m.mu.Unlock()
			c.refuse(isRelease)
			err := tc.run(t, m, t.Context())
			if tc.reported {
				require.ErrorContains(t, err, "did not confirm")
			}
			// The companion releases every input when its connection ends.
			select {
			case <-companion.closed:
			default:
				t.Error("the connection stayed open while an input can be pressed")
			}
			state := m.SessionState("tab")
			assert.Equal(t, statusAwaitingHandback, state.GetStatus())
			assert.Equal(t, controllerLocal, state.GetController())
		})
	}
}

func TestNobodyGetsControlWhileAnInputStaysPressed(t *testing.T) {
	t.Parallel()
	for i, listed := range controlEnds(nil, nil) {
		t.Run(listed.name, func(t *testing.T) {
			t.Parallel()
			m, c, tc := setUpControlEnd(t, func(clock *quartz.Mock, watch **Watcher) controlEnd { return controlEnds(clock, watch)[i] })
			companion := presentCompanion(m)
			observer := openTestWatch(t, m, "tab", "observer", nil)
			c.refuseRelease(true)
			err := tc.run(t, m, t.Context())
			if tc.reported {
				require.ErrorIs(t, err, errInputsHeld)
				require.ErrorContains(t, err, "Move the focus away from that program")
			}
			settle(t, m)
			select {
			case <-companion.closed:
				t.Error("only this companion knows the pressed inputs, and it repeats their release")
			default:
			}
			state := m.SessionState("tab")
			assert.Equal(t, statusActive, state.GetStatus())
			if tc.controller == controllerViewer && !tc.reported {
				assert.Equal(t, controllerViewer, state.GetController(), "the viewer can reconnect")
				return
			}
			assert.Equal(t, controllerLocal, state.GetController())
			assert.False(t, state.GetPrivateEntry())
			assert.False(t, c.awaitRequest(t, isOverlay).GetUpdateOverlay().GetActiveControl(), "the indicator shows the local user")
			assert.Equal(t, controllerLocal, lastState(t, observer).GetController(), "the viewers learn who has control")
			if state.GetEffectivePolicy() != policyControl {
				return
			}

			// The refusal ends, and the same change succeeds.
			c.refuseRelease(false)
			grantControl(t, m, "tab", controllerViewer, "other")
		})
	}
}

// lastState returns the newest state that a viewer got.
func lastState(t *testing.T, w *Watcher) *leapmuxv1.ComputerState {
	t.Helper()
	var last *leapmuxv1.ComputerState
	for len(w.events) != 0 {
		if state := (<-w.events).GetState(); state != nil {
			last = state
		}
	}
	require.NotNil(t, last)
	return last
}

func TestHandbackWaitsForTheReleaseOfAnInputThatStaysPressed(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	c.refuseRelease(true)
	pauseByStopShortcut(t, m, c, "tab")
	companion := presentCompanion(m)
	c.forgetRequests(t, m)

	_, err := handBack(t, m, "tab", controllerAgent, "")
	require.ErrorIs(t, err, errInputsHeld)
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
	assert.Empty(t, c.requestsWhere(isStart))
	select {
	case <-companion.closed:
		t.Error("the companion must stay to repeat the release")
	default:
	}

	c.refuseRelease(false)
	resumed, err := handBack(t, m, "tab", controllerAgent, "")
	require.NoError(t, err)
	assert.Equal(t, controllerAgent, resumed.GetController())
}

func TestPrivateEntryEndsAlthoughAnInputStaysPressed(t *testing.T) {
	t.Parallel()
	for name, mode := range map[string]leapmuxv1.ComputerSessionMode{"physical desktop": modePhysical, "virtual desktop": modeVirtual} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: mode, BoundAgentID: "agent"})
			require.NoError(t, err)
			companion := presentCompanion(m)
			openTestWatch(t, m, "tab", "viewer", nil)
			private := enterPrivateEntry(t, m, "tab", "viewer")
			c.refuseRelease(true)

			_, err = m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
				TabId: "tab", Controller: controllerAgent, SessionGeneration: private.GetSessionGeneration(),
			})
			require.ErrorIs(t, err, errInputsHeld)
			state := m.SessionState("tab")
			assert.Equal(t, statusActive, state.GetStatus())
			assert.False(t, state.GetPrivateEntry())
			assert.Equal(t, IdleController(mode), state.GetController())
			assert.Greater(t, state.GetSessionGeneration(), private.GetSessionGeneration(), "the private capture ended")
			native, _ := c.sessionGeneration("tab")
			assert.Equal(t, state.GetSessionGeneration(), native)
			assert.Equal(t, mode == modePhysical, len(c.requestsWhere(isStop)) != 0, "a stop ends the applications of the isolated desktop")
			select {
			case <-companion.closed:
				t.Error("every other session must continue")
			default:
			}
		})
	}
}

func TestOtherViewersKeepTheirPictureWhenAnInputOfTheControllingViewerStaysPressed(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "observer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 800})
	stream := openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1920, MaxHeight: 1080})
	grantControl(t, m, "tab", controllerViewer, "viewer")
	c.forgetRequests(t, m)
	c.refuseRelease(true)
	stream.Close()
	config := c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig().GetStreamConfig()
	assert.EqualValues(t, 1280, config.GetMaxWidth(), "the companion encodes for the viewer that stays")
}

func TestReturnOfControlUpdatesTheIndicatorOnTheHostScreen(t *testing.T) {
	t.Parallel()
	for i, listed := range controlEnds(nil, nil) {
		if listed.controller != controllerAgent {
			continue
		}
		t.Run(listed.name, func(t *testing.T) {
			t.Parallel()
			m, c, tc := setUpControlEnd(t, func(clock *quartz.Mock, watch **Watcher) controlEnd { return controlEnds(clock, watch)[i] })
			require.NoError(t, tc.run(t, m, t.Context()))
			overlay := c.awaitRequest(t, isOverlay).GetUpdateOverlay()
			controller := m.SessionState("tab").GetController()
			assert.Equal(t, controller != controllerLocal, overlay.GetActiveControl())
			assert.Equal(t, controllerLabel(controller), overlay.GetControllerLabel())
		})
	}
}

// heldInputs returns the inputs that stay pressed in the companion after the requests
// that it served.
func (c *testCompanion) heldInputs(tabID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var held []string
	for _, request := range c.requests {
		if release := request.GetReleaseHeldInputs(); release.GetTabId() == tabID {
			held = nil
		}
		action := request.GetExecuteAction()
		if action.GetTabId() != tabID {
			continue
		}
		release := func(input string) {
			held = slices.DeleteFunc(held, func(pressed string) bool { return pressed == input })
		}
		switch event := action.GetAction().GetInput().GetEvent().(type) {
		case *leapmuxv1.ComputerInput_MouseDown:
			held = append(held, event.MouseDown.GetButton().String())
		case *leapmuxv1.ComputerInput_MouseUp:
			release(event.MouseUp.GetButton().String())
		case *leapmuxv1.ComputerInput_KeyDown:
			held = append(held, event.KeyDown.GetKey())
		case *leapmuxv1.ComputerInput_KeyUp:
			release(event.KeyUp.GetKey())
		}
	}
	return held
}

func TestEndOfAStreamOfTheControllingViewerReleasesWhatItHolds(t *testing.T) {
	t.Parallel()
	// The browser of the viewer can end between a press and its release, and a new
	// stream of the same viewer does not know what the old one pressed.
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, m *Manager, c *testCompanion, stream *Watcher)
	}{
		{"the only stream closes", func(_ *testing.T, _ *Manager, _ *testCompanion, stream *Watcher) { stream.Close() }},
		{"the old stream closes after a new one opened", func(t *testing.T, m *Manager, _ *testCompanion, stream *Watcher) {
			openTestWatch(t, m, "tab", "viewer", nil)
			stream.Close()
		}},
		{"nobody reads the stream", func(t *testing.T, m *Manager, _ *testCompanion, stream *Watcher) {
			m.mu.Lock()
			for range cap(stream.events) + 1 {
				m.broadcastStateLocked(m.sessions["tab"])
			}
			m.mu.Unlock()
			<-stream.Context().Done()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			stream := openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", controllerViewer, "viewer")
			require.NoError(t, sendInput(t, m, generation, computeraction.MouseDown(computeraction.At(1, 2), leftButton), computeraction.KeyDown("Shift")))
			require.Equal(t, []string{leftButton.String(), "Shift"}, c.heldInputs("tab"))

			tc.end(t, m, c, stream)
			require.Eventually(t, func() bool { return len(c.heldInputs("tab")) == 0 }, testWait, time.Millisecond)
			assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
		})
	}
}

func TestInputOfAViewerWithoutAnOpenViewIsRefused(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	state := openTestSession(t, m, "tab", "agent")
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	press := &leapmuxv1.SendComputerInputRequest{
		TabId: "tab", ViewerId: "viewer", SessionGeneration: state.GetSessionGeneration(),
		Events: []*leapmuxv1.ComputerInput{computeraction.KeyDown("Shift")},
	}
	_, err := m.SendViewerInput(t.Context(), "user-1", press)
	require.NoError(t, err)
	watch.Close()
	c.forgetRequests(t, m)
	_, err = m.SendViewerInput(t.Context(), "user-1", press)
	requireReason(t, err, reasonHostPaused)
	assert.Empty(t, c.requestsWhere(isAction), "no later event of this viewer releases the key")
}

func TestActionIsNotSentAfterAViewerTakesControl(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		name := "control"
		if private {
			name = "Private Entry"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			state := openTestSession(t, m, "tab", "agent")
			openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", controllerAgent, "")

			// The controller changes while the companion performs the first action.
			arrived, release := c.hold(t, isAction)
			acted := inBackground(func() error {
				_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
					TabId: "tab", SessionGeneration: state.GetSessionGeneration(),
					Actions: []*leapmuxv1.ComputerAction{testClick(), testType("x")},
				})
				return err
			})
			await(t, arrived)
			taken := inBackground(func() error {
				_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
					TabId: "tab", Controller: controllerViewer, ViewerId: "viewer", PrivateEntry: private, SessionGeneration: state.GetSessionGeneration(),
				})
				return err
			})
			require.Eventually(t, func() bool { return m.SessionState("tab").GetController() != controllerAgent }, testWait, time.Millisecond)
			release()
			require.NoError(t, await(t, taken))
			require.Error(t, await(t, acted))
			assert.Len(t, c.requestsWhere(isAction), 1, "the second action did not start before the change")
		})
	}
}

func TestQueuedRequestIsRefusedWhenTheControllerChanges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		controller leapmuxv1.ComputerController
		send       func(*Manager, uint64) error
	}{
		{"agent action", controllerAgent, func(m *Manager, generation uint64) error {
			_, err := m.Act(context.Background(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
				TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()},
			})
			return err
		}},
		{"viewer input", controllerViewer, func(m *Manager, generation uint64) error {
			_, err := m.SendViewerInput(context.Background(), "user-1", &leapmuxv1.SendComputerInputRequest{
				TabId: "tab", ViewerId: "viewer", SessionGeneration: generation, Events: []*leapmuxv1.ComputerInput{testMove()},
			})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", tc.controller, "viewer")
			m.mu.Lock()
			companion := m.companion
			m.mu.Unlock()

			// The companion serves an inspection and reads nothing, and another message
			// waits in its write. The request of this test must wait behind it.
			arrived, release := c.hold(t, isInspect)
			inspected := inBackground(func() error {
				_, err := m.Inspect(t.Context(), inspectQuery("tab", "ocr"), "")
				return err
			})
			await(t, arrived)
			awaitWriteSlot(t, companion, false)
			go companion.sendMediaFeedback("tab", generation, false, &leapmuxv1.MediaFeedback{RequestKeyframe: true})
			awaitWriteSlot(t, companion, true)
			sent := inBackground(func() error { return tc.send(m, generation) })
			require.Eventually(t, func() bool {
				companion.pendingMu.Lock()
				defer companion.pendingMu.Unlock()
				return len(companion.pending) == 2
			}, testWait, time.Millisecond)

			changed := inBackground(func() error {
				_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
					TabId: "tab", Controller: controllerLocal, SessionGeneration: generation,
				})
				return err
			})
			require.Eventually(t, func() bool { return m.SessionState("tab").GetController() == controllerLocal }, testWait, time.Millisecond)
			release()
			require.NoError(t, await(t, inspected))
			requireReason(t, await(t, sent), reasonLeaseHeld)
			require.NoError(t, await(t, changed))
			assert.Empty(t, c.requestsWhere(isAction))
		})
	}
}

func TestAgentLeaseEndsOnlyWithoutARequestOfTheAgent(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock, AgentLeaseTTL: 30 * time.Second})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	pass := func(seconds int) {
		for range seconds {
			clock.Advance(time.Second).MustWait(t.Context())
		}
		waitForPolicyOperation(m)
		m.CheckLeaseExpirations(t.Context())
	}
	act := func(actions int) error {
		batch := make([]*leapmuxv1.ComputerAction, actions)
		for i := range batch {
			batch[i] = testClick()
		}
		_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
			TabId: "tab", SessionGeneration: generation, StopOnError: true, Actions: batch,
		})
		return err
	}

	// A batch that takes longer than the lease keeps it.
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if isAction(request) {
			clock.Advance(time.Second).MustWait(t.Context())
		}
		return nil, false
	})
	require.NoError(t, act(40))
	c.onRequest(nil)
	pass(25)
	require.NoError(t, act(1), "the last action of the batch renewed the lease")

	pass(31)
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController(), "an idle agent loses control")
	requireReason(t, act(1), reasonLeaseHeld)
}

func TestTabWithoutAnAgentGivesNoAgentControl(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	state := openTestSession(t, m, "tab", "")
	give := func() error {
		_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
			TabId: "tab", Controller: controllerAgent, ExplicitHandback: true, SessionGeneration: m.SessionState("tab").GetSessionGeneration(),
		})
		return err
	}
	var refusal *DomainError
	require.ErrorAs(t, give(), &refusal)
	assert.Equal(t, codes.FailedPrecondition, refusal.Code)
	assert.Contains(t, refusal.Message, "No agent is bound")
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())

	// A handback after a pause still works for the local user.
	pauseByStopShortcut(t, m, c, "tab")
	require.Error(t, give())
	resumed, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err)
	assert.Equal(t, statusActive, resumed.GetStatus())
	assert.Greater(t, resumed.GetSessionGeneration(), state.GetSessionGeneration())
}

func TestActionOfTheUserRenewsTheLeaseOfTheAgent(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock, AgentLeaseTTL: 30 * time.Second})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	pass := func(seconds int) {
		for range seconds {
			clock.Advance(time.Second).MustWait(t.Context())
		}
		m.CheckLeaseExpirations(t.Context())
	}
	pass(20)
	_, err := m.Act(t.Context(), actorViewer, "user-1", &leapmuxv1.ActOnComputerRequest{
		TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()},
	})
	require.NoError(t, err)
	pass(20)
	assert.Equal(t, controllerAgent, m.SessionState("tab").GetController(), "an action of the user's CLI renews the lease")
	pass(11)
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
}

func TestHandoffMessageStaysUntilTheAgentHasControlAgain(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	require.NoError(t, handOff(t, m, "agent", generation, "Sign in"))
	assert.Equal(t, "Sign in", grantControl(t, m, "tab", controllerViewer, "viewer").GetHandoffMessage())
	assert.Empty(t, grantControl(t, m, "tab", controllerAgent, "").GetHandoffMessage())
}

func TestAuditLogBlamesNoViewerForTheEndOfAPrivateEntryLease(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock, Queries: openTestQueries(t), PrivateEntryLeaseTTL: time.Second})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer", nil)
	enterPrivateEntry(t, m, "tab", "viewer")
	clock.Advance(time.Second).MustWait(t.Context())
	m.CheckLeaseExpirations(t.Context())
	require.False(t, m.SessionState("tab").GetPrivateEntry())

	entries, err := m.ListAuditLog(t.Context(), 1, 0, nil)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, actorSystem, entries[0].GetActorKind())
	assert.Contains(t, entries[0].GetDetail(), "expired")
}

func TestARefusedHandbackTellsWhyTheDesktopIsNotAvailable(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pause func(t *testing.T, m *Manager, c *testCompanion)
		want  string
	}{
		"the stop shortcut": {func(t *testing.T, m *Manager, c *testCompanion) {
			generation, _ := c.sessionGeneration("tab")
			c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
			require.Eventually(t, func() bool { return m.SessionState("tab").GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)
		}, "The desktop is not available yet. The local user pressed the stop shortcut."},
		"the end of the companion": {func(_ *testing.T, m *Manager, _ *testCompanion) { m.detachCompanion(presentCompanion(m)) },
			"The desktop is not available yet. " + companionDisconnectedMessage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			tc.pause(t, m, c)
			_, err := handBack(t, m, "tab", controllerAgent, "")
			requireReason(t, err, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK)
			assert.EqualError(t, err, tc.want)
		})
	}
}

func TestUnconfirmedReleaseAfterAPauseEndsTheConnection(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()
	c.refuse(isRelease)
	c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
	await(t, companion.closed)
	require.Eventually(t, func() bool {
		return m.SessionState("tab").GetBlockedReason() == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED
	}, testWait, time.Millisecond)
}

func TestInputThatStaysPressedAfterAPauseKeepsTheConnection(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	companion := presentCompanion(m)
	c.refuseRelease(true)
	paused := pauseByStopShortcut(t, m, c, "tab")
	c.awaitRequest(t, isRelease)
	settle(t, m)
	assert.Equal(t, statusAwaitingHandback, paused.GetStatus())
	assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH, m.SessionState("tab").GetBlockedReason())
	select {
	case <-companion.closed:
		t.Error("the companion must stay to repeat the release")
	default:
	}
}

func TestStopShortcutDuringTheEndOfPrivateEntryPermitsAHandback(t *testing.T) {
	t.Parallel()
	for name, during := range map[string]func(*computeripcv1.IpcEnvelope) bool{
		"during the release of the inputs": isRelease,
		"during the stop of the capture":   isStop,
		"during the start of the new one":  isStart,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			openTestWatch(t, m, "tab", "viewer", nil)
			private := enterPrivateEntry(t, m, "tab", "viewer")
			var once sync.Once
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !during(request) {
					return nil, false
				}
				var reply *computeripcv1.IpcEnvelope
				once.Do(func() {
					// A stop removes the session, so its event goes out before it.
					if isStop(request) {
						c.sendAuthority("tab", private.GetSessionGeneration(), false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
						return
					}
					reply = c.pauseDuring(request, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
				})
				return reply, reply != nil
			})
			_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
				TabId: "tab", Controller: controllerLocal, SessionGeneration: private.GetSessionGeneration(),
			})
			require.Error(t, err)
			state := m.SessionState("tab")
			assert.Equal(t, statusAwaitingHandback, state.GetStatus())
			assert.False(t, state.GetPrivateEntry())

			c.returnDesktop(t, m, "tab")
			resumed, err := handBack(t, m, "tab", controllerLocal, "")
			require.NoError(t, err)
			assert.Equal(t, statusActive, resumed.GetStatus())
		})
	}
}

func TestStopOfOneTabWaitsForASlowRequestOfAnotherTab(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*Manager) error{
		"close":    func(m *Manager) error { return m.CloseSession(context.Background(), "tab", Actor{}) },
		"failover": func(m *Manager) error { m.PauseForFailover(context.Background(), "tab"); return nil },
		"end of Private Entry": func(m *Manager) error {
			_, err := m.SetControl(context.Background(), "user-1", &leapmuxv1.SetComputerControlRequest{
				TabId: "tab", Controller: controllerLocal, SessionGeneration: m.SessionState("tab").GetSessionGeneration(),
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{CompanionShutdownTimeout: 50 * time.Millisecond})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "busy", Mode: modeVirtual, BoundAgentID: "agent"})
			require.NoError(t, err)
			openTestWatch(t, m, "tab", "viewer", nil)
			if name == "end of Private Entry" {
				enterPrivateEntry(t, m, "tab", "viewer")
			}
			release, read := holdInspection(t, m, c, "busy")
			stopped := inBackground(func() error { return stop(m) })
			time.Sleep(200 * time.Millisecond) // Longer than CompanionShutdownTimeout.
			release()
			require.NoError(t, await(t, read))
			require.NoError(t, await(t, stopped))
			assert.Equal(t, statusActive, m.SessionState("busy").GetStatus())
		})
	}
}

// holdInspection reads the screen of a tab, and it keeps the companion busy with that
// until the caller calls release.
func holdInspection(t *testing.T, m *Manager, c *testCompanion, tabID string) (release func(), read <-chan error) {
	t.Helper()
	arrived, release := c.hold(t, isInspect)
	read = inBackground(func() error {
		_, err := m.Inspect(context.Background(), inspectQuery(tabID, "ocr"), "")
		return err
	})
	await(t, arrived)
	return release, read
}

func TestStopOfAnUnconfirmedStartWaitsForASlowRequestOfAnotherTab(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{CompanionShutdownTimeout: 50 * time.Millisecond})
	c := connectTestCompanion(t, m)
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "busy", Mode: modeVirtual, BoundAgentID: "agent"})
	require.NoError(t, err)
	companion := presentCompanion(m)
	read := make(chan error, 1)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		switch {
		case isStart(request):
			c.defaultReply(request)
			// The inspection holds the write slot, so it goes out before the stop.
			awaitWriteSlot(t, companion, false)
			go func() {
				_, err := m.Inspect(context.Background(), inspectQuery("busy", "ocr"), "")
				read <- err
			}()
			awaitWriteSlot(t, companion, true)
			return startReplyWithoutGeneration(), true
		case isInspect(request):
			time.Sleep(200 * time.Millisecond) // Longer than CompanionShutdownTimeout.
		}
		return nil, false
	})
	_, err = m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"})
	require.Error(t, err)
	require.NoError(t, await(t, read))
	assert.Len(t, c.requestsWhere(isStop), 1)
	assert.Equal(t, statusActive, m.SessionState("busy").GetStatus())
}

func TestEndOfPrivateEntryFailsWhenTheCompanionCannotStartANewCapture(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer", nil)
	observer := openTestWatch(t, m, "tab", "observer", nil)
	private := enterPrivateEntry(t, m, "tab", "viewer")
	c.refuse(isStart)
	_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: "tab", Controller: controllerLocal, SessionGeneration: private.GetSessionGeneration(),
	})
	require.ErrorContains(t, err, "could not clear Private Entry capture")
	state := m.SessionState("tab")
	assert.Equal(t, statusAwaitingHandback, state.GetStatus())
	assert.False(t, state.GetPrivateEntry())
	assert.False(t, m.Availability(t.Context()).GetCompanionConnected())
	for len(observer.events) != 0 {
		assert.Nil(t, (<-observer.Events()).GetMedia())
	}
}

func TestSessionStartShowsAControllerThatGotControlBeforeTheCompanionConnected(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"})
	require.NoError(t, err)
	grantControl(t, m, "tab", controllerAgent, "")
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	overlay := c.awaitRequest(t, isOverlay).GetUpdateOverlay()
	assert.True(t, overlay.GetActiveControl())
	assert.Equal(t, "Agent", overlay.GetControllerLabel())
}

func TestAnotherAgentForATabWithoutASessionGivesNoState(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	connectTestCompanion(t, m)
	assert.Nil(t, m.ChangeAgent(t.Context(), Actor{Kind: actorViewer, ID: "user-1"}, "tab", "agent-2"), "only the row of the tab knows its mode")
	assert.Contains(t, auditDetails(t, m), "COMPUTER_AUDIT_ACTOR_KIND_VIEWER user-1 Changed the agent to agent-2")

	opened := openTestSession(t, m, "tab", "agent-2")
	assert.Equal(t, statusActive, opened.GetStatus())
	_, err := m.AdmitInspection("tab", 0)
	require.NoError(t, err)
}
