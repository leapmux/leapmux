package computer

import (
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

const (
	displaySleeps     = "The display of this Mac sleeps. LeapMux continues when it wakes."
	reasonInterrupted = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_INTERRUPTED
)

// interrupt sends the begin of an interruption of the tab "tab", or its end for an empty
// message, and returns after the Worker read it.
func (c *testCompanion) interrupt(t *testing.T, m *Manager, generation uint64, message string) {
	t.Helper()
	c.sendInterruption(generation, message)
	settle(t, m)
}

func (c *testCompanion) sendInterruption(generation uint64, message string) {
	c.send(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_SessionInterruptionEvent{
		SessionInterruptionEvent: &computeripcv1.SessionInterruptionEvent{TabId: "tab", SessionGeneration: generation, Message: message},
	}})
}

// interruptedReply is the answer of a companion to an action or a read during an
// interruption.
func interruptedReply() *computeripcv1.IpcEnvelope {
	return companionRefusal(codes.FailedPrecondition, reasonInterrupted, displaySleeps)
}

func TestEachViewerSeesAnInterruptionThatNeedsNoHandback(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{Queries: openTestQueries(t)})
	recordingID, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	viewer, observer := openTestWatch(t, m, "tab", "viewer", nil), openTestWatch(t, m, "tab", "observer", nil)
	before := m.SessionState("tab")

	c.interrupt(t, m, generation, displaySleeps)
	c.interrupt(t, m, generation, displaySleeps)
	for _, w := range []*Watcher{viewer, observer} {
		assert.Equal(t, displaySleeps, lastState(t, w).GetInterruption())
	}
	c.sendStill(recordingID, generation, smallStill)
	settle(t, m)
	state := m.SessionState("tab")
	assert.Equal(t, statusActive, state.GetStatus())
	assert.Equal(t, before.GetController(), state.GetController())
	assert.Equal(t, generation, state.GetSessionGeneration())
	assert.Equal(t, recordingID, state.GetActiveRecordingId(), "the recording continues")

	c.interrupt(t, m, generation, "")
	assert.Empty(t, lastState(t, viewer).GetInterruption())
	waitForRecordingWrites(t, m, "tab")
	assert.EqualValues(t, 1, m.recorder.List(mediarecord.ComputerKind, "tab")[0].StillCount)
	_, err = act(t, m, actorAgent, "agent", generation, testClick())
	require.NoError(t, err)

	entries, err := m.ListAuditLog(t.Context(), 100, 0, nil)
	require.NoError(t, err)
	kinds := 0
	for _, entry := range entries {
		if entry.GetEventKind() == leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_INTERRUPTION {
			kinds++
		}
	}
	assert.Equal(t, 2, kinds)
	details := auditDetails(t, m)
	assert.Equal(t, 1, strings.Count(details, " "+displaySleeps))
	assert.Equal(t, 1, strings.Count(details, "The interruption ended"))
}

func TestAnInterruptionBelongsToTheCaptureThatReportedIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, m *Manager, c *testCompanion, generation uint64)
		want string
	}{
		{name: "an older generation", run: func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			c.interrupt(t, m, generation-1, displaySleeps)
		}},
		{name: "a pause ends it, and a later report of the old capture changes nothing", run: func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			c.interrupt(t, m, generation, displaySleeps)
			c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
			require.Eventually(t, func() bool { return m.SessionState("tab").GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)
			assert.Empty(t, m.SessionState("tab").GetInterruption())
			c.interrupt(t, m, generation, "another")
			assert.Empty(t, m.SessionState("tab").GetInterruption())
			assert.NotContains(t, auditDetails(t, m), "another")
			c.returnDesktop(t, m, "tab")
			_, err := handBack(t, m, "tab", controllerAgent, "")
			require.NoError(t, err)
		}},
		{name: "a failover", run: func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			c.interrupt(t, m, generation, displaySleeps)
			failOver(t, m)
			assert.Empty(t, m.SessionState("tab").GetInterruption())
			_, err := handBack(t, m, "tab", controllerAgent, "")
			require.NoError(t, err)
		}},
		{name: "the companion ends", run: func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			c.interrupt(t, m, generation, displaySleeps)
			_ = c.conn.Close()
			require.Eventually(t, func() bool { return m.SessionState("tab").GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)
		}},
		{name: "the new capture begins with one", run: func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			pauseByStopShortcut(t, m, c, "tab")
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !isStart(request) {
					return nil, false
				}
				// The event goes out before the reply.
				c.sendInterruption(request.GetStartSession().GetSessionGeneration(), displaySleeps)
				return nil, false
			})
			_, err := handBack(t, m, "tab", controllerAgent, "")
			require.NoError(t, err)
			c.onRequest(nil)
		}, want: displaySleeps},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			tc.run(t, m, c, generation)
			assert.Equal(t, tc.want, m.SessionState("tab").GetInterruption())
		})
	}
}

// A viewer renews its control with each picture that it shows and with its input, and an
// agent with each request. Neither happens while the system gives no picture.
func TestNoLeaseEndsDuringAnInterruption(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		take func(t *testing.T, m *Manager)
		want leapmuxv1.ComputerController
	}{
		{"an agent", func(t *testing.T, m *Manager) { grantControl(t, m, "tab", controllerAgent, "") }, controllerAgent},
		{"a viewer", func(t *testing.T, m *Manager) { grantControl(t, m, "tab", controllerViewer, "viewer") }, controllerViewer},
		{"Private Entry", func(t *testing.T, m *Manager) { enterPrivateEntry(t, m, "tab", "viewer") }, controllerViewer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := quartz.NewMock(t)
			m := newTestManager(t, ManagerConfig{Clock: clock, AgentLeaseTTL: 30 * time.Second, ViewerLeaseTTL: 30 * time.Second, PrivateEntryLeaseTTL: 30 * time.Second})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			watch := openTestWatch(t, m, "tab", "viewer", nil)
			tc.take(t, m)
			pass := func(seconds int) {
				for range seconds {
					clock.Advance(time.Second).MustWait(t.Context())
				}
				for len(watch.events) != 0 {
					<-watch.events
				}
				m.CheckLeaseExpirations(t.Context())
			}
			pass(20)
			c.interrupt(t, m, generation, displaySleeps)
			pass(45)
			state := m.SessionState("tab")
			assert.Equal(t, tc.want, state.GetController())
			assert.Equal(t, tc.name == "Private Entry", state.GetPrivateEntry())

			c.interrupt(t, m, generation, "")
			pass(29)
			assert.Equal(t, tc.want, m.SessionState("tab").GetController(), "the controller gets its complete time again")
			pass(2)
			assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
		})
	}
}

func TestAViewerThatLeftDuringAnInterruptionLosesControl(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock, ViewerLeaseTTL: 2 * time.Second})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	c.interrupt(t, m, generation, displaySleeps)
	watch.Close()
	for range 3 {
		clock.Advance(time.Second).MustWait(t.Context())
	}
	m.CheckLeaseExpirations(t.Context())
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController(), "nobody would use this control")
}

func TestARequestDuringAnInterruptionReturnsTheErrorOfTheCompanion(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{Queries: openTestQueries(t)})
	c.interrupt(t, m, generation, displaySleeps)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		return interruptedReply(), isAction(request) || isInspect(request) || isHitTest(request)
	})
	requireInterrupted := func(err error) {
		t.Helper()
		requireReason(t, err, reasonInterrupted)
		require.ErrorContains(t, err, displaySleeps)
		assert.True(t, Interrupted(err))
	}
	_, err := m.Inspect(t.Context(), inspectQuery("tab", "ocr"), "agent")
	requireInterrupted(err)
	_, err = m.HitTest(t.Context(), &leapmuxv1.HitTestComputerElementRequest{TabId: "tab"})
	requireInterrupted(err)
	// The next action of a batch would fail also, so the batch ends, also when it continues
	// after another error.
	_, err = act(t, m, actorAgent, "agent", generation, testClick(), testPress("Enter"))
	requireInterrupted(err)
	assert.Len(t, c.requestsWhere(isAction), 1)
	assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())

	require.NoError(t, handOff(t, m, "agent", generation, "Unlock the screen"), "the agent can ask for help")
	assert.Equal(t, "Unlock the screen", m.SessionState("tab").GetHandoffMessage())
}

func TestAnInterruptionEndsALongText(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	parts := 0
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isAction(request) {
			return nil, false
		}
		parts++
		return interruptedReply(), parts > 1
	})
	_, err := act(t, m, actorAgent, "agent", generation, testType(longText()), testPress("Enter"))
	requireReason(t, err, reasonInterrupted)
	require.ErrorContains(t, err, "The text stopped after")
	assert.Len(t, c.requestsWhere(isAction), 2)
}
