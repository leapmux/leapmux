package computer

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

var visibleView = &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720}

func TestADesktopIsInUseWhileAUserSeesItOrWhileItIsRecorded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		begin func(t *testing.T, m *Manager, c *testCompanion, generation uint64)
		want  bool
	}{
		{name: "an open tab without a view", begin: func(*testing.T, *Manager, *testCompanion, uint64) {}},
		{name: "a visible view", begin: func(t *testing.T, m *Manager, _ *testCompanion, _ uint64) {
			openTestWatch(t, m, "tab", "viewer", visibleView)
		}, want: true},
		{name: "a hidden view", begin: func(t *testing.T, m *Manager, _ *testCompanion, _ uint64) {
			watch := openTestWatch(t, m, "tab", "viewer", visibleView)
			require.Nil(t, watch.ApplyFeedback(t.Context(), "", &leapmuxv1.MediaStreamConfig{}, nil))
		}},
		{name: "a closed view", begin: func(t *testing.T, m *Manager, _ *testCompanion, _ uint64) {
			openTestWatch(t, m, "tab", "viewer", visibleView).Close()
		}},
		{name: "a stream of an agent", begin: func(t *testing.T, m *Manager, _ *testCompanion, _ uint64) {
			w, err := m.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: "tab", ViewerId: "agent", Config: visibleView}, false)
			require.NoError(t, err)
			t.Cleanup(w.Close)
		}},
		{name: "a view of a paused session", begin: func(t *testing.T, m *Manager, c *testCompanion, _ uint64) {
			openTestWatch(t, m, "tab", "viewer", visibleView)
			pauseByStopShortcut(t, m, c, "tab")
		}},
		{name: "a view during an interruption", begin: func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			openTestWatch(t, m, "tab", "viewer", visibleView)
			c.interrupt(t, m, generation, displaySleeps)
		}, want: true},
		{name: "a recording", begin: func(t *testing.T, m *Manager, _ *testCompanion, generation uint64) {
			require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
		}, want: true},
		{name: "a stopped recording", begin: func(t *testing.T, m *Manager, _ *testCompanion, generation uint64) {
			require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
			require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, c, generation := setUpRecording(t, ManagerConfig{})
			tc.begin(t, m, c, generation)
			assert.Equal(t, tc.want, m.InUse())
		})
	}
}

func TestBusyWorkKeepsAPausedVirtualDesktopUntilItsSessionEnds(t *testing.T) {
	t.Parallel()
	s := &computerSession{tabID: "v", mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL,
		status: leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, nativeGeneration: 3}
	m := &Manager{sessions: map[string]*computerSession{"v": s}}
	work := m.BusyWork()
	require.Len(t, work, 1)
	assert.True(t, work[0].Applications)
	assert.False(t, work[0].Recording)
	s.recordingRuns = true
	work = m.BusyWork()
	require.Len(t, work, 1)
	assert.True(t, work[0].Recording)
	s.recordingRuns = false
	s.nativeGeneration = 0
	assert.Empty(t, m.BusyWork())
}

func TestEachBeginOfAUseAndEachActionIsReported(t *testing.T) {
	t.Parallel()
	var uses atomic.Int32
	m, c, generation := setUpRecording(t, ManagerConfig{OnUse: func() { uses.Add(1) }})
	reported := func() bool { return uses.Swap(0) > 0 }
	assert.False(t, reported(), "an open tab is no use")

	_, err := act(t, m, actorAgent, "agent", generation, testPress("Enter"))
	require.NoError(t, err)
	assert.True(t, reported(), "an action of an agent")
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
	assert.True(t, reported(), "the start of a recording")
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))

	watch := openTestWatch(t, m, "tab", "viewer", nil)
	assert.False(t, reported(), "a hidden view")
	require.Nil(t, watch.ApplyFeedback(t.Context(), "", visibleView, nil))
	assert.True(t, reported(), "the view shows")
	require.Nil(t, watch.ApplyFeedback(t.Context(), "", nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: 1}))
	assert.False(t, reported(), "the pictures of a view are no new use")

	pauseByStopShortcut(t, m, c, "tab")
	reported()
	_, err = handBack(t, m, "tab", controllerViewer, "viewer")
	require.NoError(t, err)
	assert.True(t, reported(), "the visible view continues after the pause")
	require.NoError(t, sendInput(t, m, m.SessionState("tab").GetSessionGeneration(), testMove()))
	assert.True(t, reported(), "an input of a viewer")
}
