package computer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func fullHDConfig() *leapmuxv1.MediaStreamConfig {
	return &leapmuxv1.MediaStreamConfig{MaxWidth: 1920, MaxHeight: 1080, MaxFps: 30}
}

// discardEvents drops what a viewer did not read yet.
func discardEvents(watches ...*Watcher) {
	for _, w := range watches {
		for len(w.events) != 0 {
			<-w.events
		}
	}
}

func TestDisplayChangesOnlyAfterTheCompanionShowsIt(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	selecting := openTestWatch(t, m, "tab", "viewer-1", fullHDConfig())
	other := openTestWatch(t, m, "tab", "viewer-2", fullHDConfig())
	settle(t, m)
	discardEvents(selecting, other)

	arrived, release := c.hold(t, isStreamConfig)
	selected := inBackground(func() *DomainError { return selecting.ApplyFeedback(t.Context(), "disp-2", nil, nil) })
	await(t, arrived)
	assert.Equal(t, "disp-1", m.SessionState("tab").GetActiveDisplayId(), "the companion still shows the old display")
	assert.Empty(t, other.events)
	release()
	require.Nil(t, await(t, selected))
	for _, w := range []*Watcher{selecting, other} {
		assert.Equal(t, "disp-2", await(t, w.Events()).GetState().GetActiveDisplayId())
	}
}

func TestRefusedDisplayKeepsTheOldOneAndAnswersTheViewer(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	watch := openTestWatch(t, m, "tab", "viewer", fullHDConfig())
	settle(t, m)
	discardEvents(watch)
	require.Nil(t, watch.ApplyFeedback(t.Context(), "unplugged", nil, nil))
	assert.Equal(t, "disp-1", await(t, watch.Events()).GetState().GetActiveDisplayId())
	assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
	assert.NoError(t, watch.Context().Err())

	// A viewer that opens with the display of a monitor that is gone still gets frames.
	c.forgetRequests(t, m)
	small := &leapmuxv1.MediaStreamConfig{MaxWidth: 1000, MaxHeight: 700, MaxFps: 30}
	opened, err := m.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: "tab", ViewerId: "later", DisplayId: "unplugged", Config: small}, true)
	require.NoError(t, err)
	t.Cleanup(opened.Close)
	settle(t, m)
	sent := c.requestsWhere(isStreamConfig)
	require.Len(t, sent, 2)
	assert.Empty(t, sent[1].GetUpdateStreamConfig().GetDisplayId())
	assert.EqualValues(t, 1920, sent[1].GetUpdateStreamConfig().GetStreamConfig().GetMaxWidth(), "the larger pane needs the same picture as before")

	// The viewer that selects a display without a view gets the same answer.
	c.forgetRequests(t, m)
	hidden := openTestWatch(t, m, "tab", "hidden", nil)
	discardEvents(hidden)
	require.Nil(t, hidden.ApplyFeedback(t.Context(), "disp-2", nil, nil))
	assert.Equal(t, "disp-1", await(t, hidden.Events()).GetState().GetActiveDisplayId())
	settle(t, m)
	assert.Empty(t, c.requestsWhere(isStreamConfig))
}

func TestOnlyTheViewerInControlSelectsTheDisplay(t *testing.T) {
	t.Parallel()
	agentStream := func(t *testing.T, m *Manager) *Watcher {
		w, err := m.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: "tab", ViewerId: "agent-stream", Config: fullHDConfig()}, false)
		require.NoError(t, err)
		t.Cleanup(w.Close)
		return w
	}
	for name, tc := range map[string]struct {
		controller leapmuxv1.ComputerController
		private    bool
		byAgent    bool
		selector   string
		selects    bool
	}{
		"the viewer in control":                 {controller: controllerViewer, selector: "viewer-1", selects: true},
		"another viewer":                        {controller: controllerViewer, selector: "viewer-2"},
		"the viewer in Private Entry":           {controller: controllerViewer, private: true, selector: "viewer-1", selects: true},
		"another viewer during Private Entry":   {controller: controllerViewer, private: true, selector: "viewer-2"},
		"an agent during Private Entry":         {controller: controllerViewer, private: true, byAgent: true},
		"a viewer while an agent has control":   {controller: controllerAgent, selector: "viewer-2", selects: true},
		"a viewer while nobody has control":     {controller: controllerLocal, selector: "viewer-2", selects: true},
		"an agent without control":              {controller: controllerLocal, byAgent: true},
		"an agent in control":                   {controller: controllerAgent, byAgent: true},
		"an agent while a viewer is in control": {controller: controllerViewer, byAgent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			viewers := map[string]*Watcher{}
			for _, id := range []string{"viewer-1", "viewer-2"} {
				viewers[id] = openTestWatch(t, m, "tab", id, fullHDConfig())
			}
			selecting := viewers[tc.selector]
			if tc.byAgent {
				selecting = agentStream(t, m)
			}
			if tc.controller == controllerViewer {
				grantControl(t, m, "tab", controllerViewer, "viewer-1")
			}
			if tc.controller == controllerAgent {
				grantControl(t, m, "tab", controllerAgent, "")
			}
			if tc.private {
				enterPrivateEntry(t, m, "tab", "viewer-1")
			}
			c.forgetRequests(t, m)
			discardEvents(selecting, viewers["viewer-1"])

			require.Nil(t, selecting.ApplyFeedback(t.Context(), "disp-2", nil, nil))
			settle(t, m)
			want := "disp-1"
			if tc.selects {
				want = "disp-2"
				require.Len(t, c.requestsWhere(isStreamConfig), 1)
				assert.Equal(t, want, c.requestsWhere(isStreamConfig)[0].GetUpdateStreamConfig().GetDisplayId())
			} else {
				assert.Empty(t, c.requestsWhere(isStreamConfig))
				assert.Empty(t, viewers["viewer-1"].events, "the viewer in control notices nothing")
			}
			assert.Equal(t, want, m.SessionState("tab").GetActiveDisplayId())
			if tc.private && !tc.selects {
				assert.Empty(t, selecting.events, "Private Entry covers this view, and it gets the state at the end")
				return
			}
			assert.Equal(t, want, await(t, selecting.Events()).GetState().GetActiveDisplayId(), "the viewer waits for an answer")
		})
	}
}

func TestAPaneThatOpensWithAnotherDisplayKeepsTheOneOfTheController(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer-1", fullHDConfig())
	grantControl(t, m, "tab", controllerViewer, "viewer-1")
	c.forgetRequests(t, m)
	larger := &leapmuxv1.MediaStreamConfig{MaxWidth: 2560, MaxHeight: 1440, MaxFps: 30}
	opened, err := m.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: "tab", ViewerId: "viewer-2", DisplayId: "disp-2", Config: larger}, true)
	require.NoError(t, err)
	t.Cleanup(opened.Close)
	settle(t, m)
	sent := c.requestsWhere(isStreamConfig)
	require.Len(t, sent, 1, "the new pane still gets its stream")
	assert.Empty(t, sent[0].GetUpdateStreamConfig().GetDisplayId())
	assert.EqualValues(t, 2560, sent[0].GetUpdateStreamConfig().GetStreamConfig().GetMaxWidth())
	assert.Equal(t, "disp-1", m.SessionState("tab").GetActiveDisplayId())
}

func TestDisplayChangeWithoutAnAnswerPausesTheSession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	watch := openTestWatch(t, m, "tab", "viewer", fullHDConfig())
	m.nativeCallTimeout = 50 * time.Millisecond
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		return nil, isStreamConfig(request)
	})
	require.Nil(t, watch.ApplyFeedback(t.Context(), "disp-2", nil, nil))
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus(), "nobody knows which display the companion shows")
	assert.False(t, m.Availability(t.Context()).GetCompanionConnected())
}

func TestDisplayOfAPausedSessionAppliesAtItsNextStart(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	watch := openTestWatch(t, m, "tab", "viewer", fullHDConfig())
	pauseByStopShortcut(t, m, c, "tab")
	c.forgetRequests(t, m)
	require.Nil(t, watch.ApplyFeedback(t.Context(), "disp-2", nil, nil))
	settle(t, m)
	assert.Empty(t, c.requestsWhere(isStreamConfig))
	state, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err)
	assert.Equal(t, "disp-2", state.GetActiveDisplayId())
	assert.Equal(t, "disp-2", c.awaitRequest(t, isStart).GetStartSession().GetDisplayId())
}

func TestConfigurationSentDuringThePrivateEntryOfAnotherViewerApplies(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "private", nil)
	other := openTestWatch(t, m, "tab", "other", fullHDConfig())
	private := enterPrivateEntry(t, m, "tab", "private")
	c.forgetRequests(t, m)

	// The viewer resizes its pane while it is blank, and never sends that size again.
	resized := &leapmuxv1.MediaStreamConfig{MaxWidth: 2560, MaxHeight: 1440, MaxFps: 30}
	require.Nil(t, other.ApplyFeedback(t.Context(), "", resized, &leapmuxv1.MediaFeedback{RequestKeyframe: true}))
	settle(t, m)
	assert.Empty(t, c.requestsWhere(isStreamConfig), "the private viewer keeps its own stream")
	assert.Empty(t, c.requestsWhere(isFeedback))

	_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: "tab", Controller: controllerLocal, SessionGeneration: private.GetSessionGeneration(),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 2560, c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig().GetStreamConfig().GetMaxWidth())
}
