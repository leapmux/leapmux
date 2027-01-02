package computer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
)

func TestSuspendAllReleasesEveryInputBeforeItEndsASession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "physical", "agent")
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "virtual", Mode: modeVirtual, BoundAgentID: "agent"})
	require.NoError(t, err)
	c.forgetRequests(t, m)
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()

	m.SuspendAll(testWait)
	var order []string
	for _, request := range c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool { return isRelease(e) || isStop(e) }) {
		if isRelease(request) {
			order = append(order, "release")
		} else {
			order = append(order, "stop")
		}
	}
	assert.Equal(t, []string{"release", "release", "stop", "stop"}, order)
	assert.Empty(t, m.ListSessions())
	select {
	case <-companion.closed:
		t.Error("a Browser recording still needs the encoder of the companion")
	default:
	}
	_, err = m.OpenSession(t.Context(), SessionOptions{TabID: "late", Mode: modePhysical, BoundAgentID: "agent"})
	require.ErrorContains(t, err, "shutting down")

	m.ShutdownWithin(testWait)
	select {
	case <-companion.closed:
	default:
		t.Error("the connection stayed open after the shutdown")
	}
}

func TestBrowserRecordingEncodesUntilTheCompanionEnds(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	encoder, err := m.BrowserFrameTranscoder().StartRecordingEncoder()
	require.NoError(t, err)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if request.GetTranscodeFrame() != nil {
			time.Sleep(10 * time.Millisecond)
		}
		return nil, false
	})
	encoded := inBackground(func() int {
		frames := 0
		for i := range 20 {
			if _, _, err := encoder.Encode([]byte{0xff, 0xd8}, int64(i)*33, i == 0); err == nil {
				frames++
			}
		}
		return frames
	})
	m.SuspendAll(testWait)
	assert.Equal(t, 20, await(t, encoded))
	require.NoError(t, encoder.Close())
	m.ShutdownWithin(testWait)
	_, _, err = encoder.Encode([]byte{0xff, 0xd8}, 700, false)
	require.Error(t, err)
}

func TestShutdownReturnsAtItsLimitAlthoughTheCompanionDoesNotAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hold func(*computeripcv1.IpcEnvelope) bool
	}{
		{"the start of a session", isStart},
		{"the release of the inputs", isRelease},
		{"the stop of a session", isStop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const limit = 600 * time.Millisecond
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			arrived, _ := c.hold(t, tc.hold)
			var opened <-chan error
			if tc.hold(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartSession{StartSession: &computeripcv1.StartSessionRequest{}}}) {
				opened = inBackground(func() error {
					_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "other", Mode: modeVirtual, BoundAgentID: "agent"})
					return err
				})
				await(t, arrived)
			}
			began := time.Now()
			m.ShutdownWithin(limit)
			assert.Less(t, time.Since(began), limit+200*time.Millisecond)
			assert.Empty(t, m.ListSessions())
			if opened != nil {
				require.Error(t, await(t, opened))
			}
		})
	}
}

func TestShutdownWithoutTimeStillReleasesTheInputs(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()
	m.SuspendAll(0)
	await(t, companion.closed) // The companion releases every input at the end of its connection.
	m.ShutdownWithin(0)
	require.Eventually(t, func() bool { return len(m.ListSessions()) == 0 }, testWait, time.Millisecond, "the sessions end after the limit")
}

func TestShutdownReleasesTheInputsOfEachSessionAlthoughOneStaysPressed(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "physical", "agent")
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "virtual", Mode: modeVirtual, BoundAgentID: "agent"})
	require.NoError(t, err)
	c.forgetRequests(t, m)
	c.refuseRelease(true)

	m.SuspendAll(testWait)
	assert.Len(t, c.requestsWhere(isRelease), 2)
	assert.Len(t, c.requestsWhere(isStop), 2)
	assert.Empty(t, m.ListSessions())
}
