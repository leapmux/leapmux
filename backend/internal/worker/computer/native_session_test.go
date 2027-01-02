package computer

import (
	"context"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// startReplyWithoutGeneration confirms no session, so its result is unknown.
func startReplyWithoutGeneration() *computeripcv1.IpcEnvelope {
	return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartSessionResp{StartSessionResp: &computeripcv1.StartSessionResponse{}}}
}

func TestHandbackSucceedsAfterTheFirstRequestEndsEarly(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	paused := pauseByStopShortcut(t, m, c, "tab")

	arrived, release := c.hold(t, isStart)
	ctx, cancel := context.WithCancel(t.Context())
	first := inBackground(func() error {
		_, err := m.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
			TabId: "tab", Controller: controllerAgent, ExplicitHandback: true, SessionGeneration: paused.GetSessionGeneration(),
		})
		return err
	})
	await(t, arrived)
	cancel()
	release()
	_ = await(t, first)

	if m.SessionState("tab").GetStatus() != statusActive {
		_, err := handBack(t, m, "tab", controllerAgent, "")
		require.NoError(t, err)
	}
	state := m.SessionState("tab")
	assert.Equal(t, statusActive, state.GetStatus())
	generation, exists := c.sessionGeneration("tab")
	require.True(t, exists)
	assert.Equal(t, state.GetSessionGeneration(), generation)
}

func TestHandbackCanBeRepeatedWithTheSameGenerationAfterAnUnknownResult(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	paused := pauseByStopShortcut(t, m, c, "tab")

	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isStart(request) {
			return nil, false
		}
		// The native session starts, and the Worker cannot read its reply.
		c.defaultReply(request)
		return startReplyWithoutGeneration(), true
	})
	_, err := handBack(t, m, "tab", controllerAgent, "")
	require.Error(t, err)
	state := m.SessionState("tab")
	require.Equal(t, statusAwaitingHandback, state.GetStatus())
	assert.Equal(t, paused.GetSessionGeneration(), state.GetSessionGeneration(), "a client can repeat its request")
	_, exists := c.sessionGeneration("tab")
	assert.False(t, exists, "the companion must stop a session that the Worker cannot confirm")

	c.onRequest(nil)
	resumed, err := handBack(t, m, "tab", controllerAgent, "")
	require.NoError(t, err)
	assert.Equal(t, statusActive, resumed.GetStatus())
	assert.Equal(t, controllerAgent, resumed.GetController())
	assert.Greater(t, resumed.GetSessionGeneration(), paused.GetSessionGeneration())
}

func TestHandbackKeepsTheVirtualDesktopAfterAnUnknownResult(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modeVirtual, BoundAgentID: "agent"})
	require.NoError(t, err)
	pauseByStopShortcut(t, m, c, "tab")
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isStart(request) {
			return nil, false
		}
		c.defaultReply(request)
		return startReplyWithoutGeneration(), true
	})
	_, err = handBack(t, m, "tab", controllerAgent, "")
	require.Error(t, err)
	assert.Empty(t, c.requestsWhere(isStop), "a stop ends the applications of the isolated desktop")
	c.onRequest(nil)
	resumed, err := handBack(t, m, "tab", controllerAgent, "")
	require.NoError(t, err)
	assert.Equal(t, statusActive, resumed.GetStatus())
}

func TestCompanionThatRefusesTheHandbackKeepsReportingRecovery(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	native, _ := c.sessionGeneration("tab")
	pauseByStopShortcut(t, m, c, "tab")
	c.refuse(isStart)
	_, err := handBack(t, m, "tab", controllerAgent, "")
	require.ErrorContains(t, err, "test refusal")
	assert.Empty(t, c.requestsWhere(isStop), "the refused start left the blocked session in place")

	m.mu.Lock()
	defer m.mu.Unlock()
	assert.Equal(t, native, m.sessions["tab"].nativeGeneration, "a recovery event carries the generation of the blocked session")
}

func TestEarlyEndOfTheOpenRequestLeavesNoNativeSession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	arrived, release := c.hold(t, isStart)
	ctx, cancel := context.WithCancel(t.Context())
	opened := inBackground(func() error {
		_, err := m.OpenSession(ctx, SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"})
		return err
	})
	await(t, arrived)
	cancel()
	release()
	_ = await(t, opened)
	require.NoError(t, m.CloseSession(t.Context(), "tab", Actor{}))
	_, exists := c.sessionGeneration("tab")
	assert.False(t, exists, "the companion still captures for a tab that the Worker closed")
}

func TestStartWithoutConfirmationStopsTheNativeSession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isStart(request) {
			return nil, false
		}
		c.defaultReply(request)
		return startReplyWithoutGeneration(), true
	})
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"})
	require.Error(t, err)
	assert.Nil(t, m.SessionState("tab"))
	start := c.awaitRequest(t, isStart).GetStartSession()
	stop := c.awaitRequest(t, isStop).GetStopSession()
	assert.Equal(t, start.GetSessionGeneration(), stop.GetSessionGeneration())
	_, exists := c.sessionGeneration("tab")
	assert.False(t, exists)

	c.onRequest(nil)
	openTestSession(t, m, "tab", "agent")
}

func TestSessionStartGivesTheViewSizeToTheCompanion(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical})
	require.NoError(t, err)
	openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 800})

	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "")
	config := c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig()
	assert.EqualValues(t, 1280, config.GetStreamConfig().GetMaxWidth())
	assert.EqualValues(t, 800, config.GetStreamConfig().GetMaxHeight())
	keyframe := c.awaitRequest(t, func(e *computeripcv1.IpcEnvelope) bool { return e.GetMediaFeedback() != nil })
	assert.True(t, keyframe.GetMediaFeedback().GetFeedback().GetRequestKeyframe())
}

func TestHandbackMovesToThePrimaryDisplayWhenTheActiveDisplayIsGone(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	state, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, DisplayID: "disp-2", BoundAgentID: "agent"})
	require.NoError(t, err)
	require.Equal(t, "disp-2", state.GetActiveDisplayId())
	pauseByStopShortcut(t, m, c, "tab")
	c.mu.Lock()
	c.displays = []string{"disp-1"}
	c.mu.Unlock()

	resumed, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err)
	assert.Equal(t, statusActive, resumed.GetStatus())
	assert.Equal(t, "disp-1", resumed.GetActiveDisplayId())
}

func TestGenerationsOfANewWorkerProcessAreHigherThanTheOldOnes(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	first := newTestManager(t, ManagerConfig{Clock: clock})
	c := connectTestCompanion(t, first)
	openTestSession(t, first, "tab", "agent")
	last := pauseByStopShortcut(t, first, c, "tab").GetSessionGeneration()
	shutDown(first)

	clock.Advance(time.Second).MustWait(t.Context())
	second := newTestManager(t, ManagerConfig{Clock: clock})
	connectTestCompanion(t, second)
	assert.Greater(t, openTestSession(t, second, "tab", "agent").GetSessionGeneration(), last,
		"a viewer drops each frame whose generation is not higher than the newest one that it saw")
}

// startOutcomes are the replies of a start whose session paused before the reply left.
// The companion has the new session in both cases.
var startOutcomes = map[string]bool{"the start succeeds": false, "the start gets an error": true}

func pauseDuringStart(c *testCompanion, failed bool) {
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isStart(request) {
			return nil, false
		}
		reply := c.pauseDuring(request, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
		if failed {
			reply = companionRefusal(codes.FailedPrecondition, reasonHostPaused, "Someone used the mouse")
		}
		return reply, true
	})
}

func TestSessionThatPausesWhileItOpensStays(t *testing.T) {
	t.Parallel()
	for name, failed := range startOutcomes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			pauseDuringStart(c, failed)
			_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"})
			require.Error(t, err)
			state := m.SessionState("tab")
			require.NotNil(t, state, "the companion still has this session, and it reports the return of the desktop")
			assert.Equal(t, statusAwaitingHandback, state.GetStatus())
			assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH, state.GetBlockedReason())
			assert.Empty(t, c.requestsWhere(isStop))

			require.NoError(t, m.CloseSession(t.Context(), "tab", Actor{}))
			_, exists := c.sessionGeneration("tab")
			assert.False(t, exists, "the end of the tab stops the native session")
		})
	}
}

func TestSessionThatPausesDuringItsHandbackCanBeHandedBackAgain(t *testing.T) {
	t.Parallel()
	for pauseName, pause := range map[string]func(*testing.T, *Manager, *testCompanion) *testCompanion{
		"after the stop shortcut": func(t *testing.T, m *Manager, c *testCompanion) *testCompanion {
			pauseByStopShortcut(t, m, c, "tab")
			return c
		},
		"after the end of the connection": func(t *testing.T, m *Manager, _ *testCompanion) *testCompanion {
			m.detachCompanion(presentCompanion(m))
			return connectTestCompanion(t, m)
		},
	} {
		for outcome, failed := range startOutcomes {
			t.Run(pauseName+", "+outcome, func(t *testing.T) {
				t.Parallel()
				m := newTestManager(t, ManagerConfig{})
				c := connectTestCompanion(t, m)
				openTestSession(t, m, "tab", "agent")
				c = pause(t, m, c)
				pauseDuringStart(c, failed)
				_, err := handBack(t, m, "tab", controllerLocal, "")
				require.Error(t, err)
				require.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())

				c.onRequest(nil)
				c.returnDesktop(t, m, "tab")
				resumed, err := handBack(t, m, "tab", controllerLocal, "")
				require.NoError(t, err)
				assert.Equal(t, statusActive, resumed.GetStatus())
			})
		}
	}
}

func TestDisableDuringARefusedHandbackStopsTheSessionThatTheCompanionHas(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	native, _ := c.sessionGeneration("tab")
	pauseByStopShortcut(t, m, c, "tab")
	companion := presentCompanion(m)
	arrived, answer := make(chan struct{}), make(chan struct{})
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isStart(request) {
			return nil, false
		}
		close(arrived)
		<-answer
		return companionRefusal(codes.FailedPrecondition, reasonHostPaused, "The screen is locked"), true
	})
	handedBack := inBackground(func() error {
		_, err := handBack(t, m, "tab", controllerLocal, "")
		return err
	})
	await(t, arrived)
	disabled := inBackground(func() error { return setLocalPolicy(t, m, policyOff) })
	require.Eventually(t, func() bool { return m.EffectivePolicy() == policyOff }, testWait, time.Millisecond)
	close(answer)
	require.ErrorContains(t, await(t, handedBack), "The screen is locked")
	require.NoError(t, await(t, disabled))
	assert.Equal(t, native, c.awaitRequest(t, isStop).GetStopSession().GetSessionGeneration())
	select {
	case <-companion.closed:
		t.Error("the companion confirmed the stop, so its connection must stay")
	default:
	}
}

func TestStopShortcutDuringTheStopOfAnUnconfirmedStartPermitsAHandback(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	pauseByStopShortcut(t, m, c, "tab")
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		switch {
		case isStart(request):
			c.defaultReply(request)
			return startReplyWithoutGeneration(), true
		case isStop(request):
			c.sendAuthority("tab", request.GetStopSession().GetSessionGeneration(), false,
				leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
		}
		return nil, false
	})
	_, err := handBack(t, m, "tab", controllerLocal, "")
	require.Error(t, err)
	_, exists := c.sessionGeneration("tab")
	require.False(t, exists)

	c.onRequest(nil)
	resumed, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err, "no session of the companion can report the return of the desktop")
	assert.Equal(t, statusActive, resumed.GetStatus())
}

func TestStartWithoutAnAnswerEndsTheConnection(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{CompanionShutdownTimeout: 50 * time.Millisecond})
	m.nativeCallTimeout = 50 * time.Millisecond
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "running", "agent")
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()
	arrived, _ := c.hold(t, isStart)
	opened := inBackground(func() error {
		_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modeVirtual, BoundAgentID: "agent"})
		return err
	})
	await(t, arrived)
	require.ErrorContains(t, await(t, opened), "timed out")
	assert.Nil(t, m.SessionState("tab"))
	select {
	case <-companion.closed:
	default:
		t.Error("the companion can run a session that no tab owns")
	}
	assert.Equal(t, statusAwaitingHandback, m.SessionState("running").GetStatus())
}

func TestSessionStartsOnlyInAModeThatTheHostHas(t *testing.T) {
	t.Parallel()
	const unknownMode = leapmuxv1.ComputerSessionMode(99)
	for _, tc := range []struct {
		name string
		mode leapmuxv1.ComputerSessionMode
		code codes.Code
	}{
		{"unknown mode", unknownMode, codes.InvalidArgument},
		{"virtual desktop on a host without one", modeVirtual, codes.FailedPrecondition},
	} {
		for _, private := range []bool{false, true} {
			name := tc.name
			if private {
				name += " during Private Entry"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				m := newTestManager(t, ManagerConfig{})
				c := connectTestCompanion(t, m, testHello{&leapmuxv1.ComputerAvailability{Os: "darwin", HwEncoders: []string{"test-h264"}}})
				if private {
					openTestSession(t, m, "private", "agent")
					openTestWatch(t, m, "private", "viewer", nil)
					enterPrivateEntry(t, m, "private", "viewer")
				}
				c.forgetRequests(t, m)

				_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: tc.mode, BoundAgentID: "agent"})
				var refusal *DomainError
				require.ErrorAs(t, err, &refusal)
				assert.Equal(t, tc.code, refusal.Code)
				assert.Nil(t, m.SessionState("tab"))
				assert.Empty(t, c.requestsWhere(isStart), "each other session of this host shows the physical desktop")
			})
		}
	}
}

func TestVirtualSessionStartsNothingOnACompanionWithoutAVirtualDesktop(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	first := connectTestCompanion(t, m)
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modeVirtual, BoundAgentID: "agent"})
	require.NoError(t, err)
	_ = first.conn.Close()
	require.Eventually(t, func() bool { return m.SessionState("tab").GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)

	second := connectTestCompanion(t, m, testHello{&leapmuxv1.ComputerAvailability{Os: "darwin"}})
	_, err = handBack(t, m, "tab", controllerLocal, "")
	require.ErrorContains(t, err, "virtual desktop")
	assert.Empty(t, second.requestsWhere(isStart))
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
}
