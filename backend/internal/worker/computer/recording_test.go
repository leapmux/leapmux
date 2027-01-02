package computer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// readStills reads each still of a recording, and its timeline.
func readStills(tabID, recordingID string) *leapmuxv1.ReadComputerRecordingRequest {
	return &leapmuxv1.ReadComputerRecordingRequest{TabId: tabID, Read: &leapmuxv1.MediaRecordingRead{
		RecordingId: recordingID, IncludeTimeline: true,
		Range: &leapmuxv1.MediaRecordingRead_Stills{Stills: &leapmuxv1.MediaRecordingStillRange{}},
	}}
}

func TestStartOfARecordingGoesThroughTheAdmissionOfTheService(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		admit   func(m *Manager, tabID string, start func() error) error
		want    string
		running bool
	}{
		{name: "admitted", admit: func(_ *Manager, _ string, start func() error) error { return start() }, running: true},
		{name: "refused", admit: func(*Manager, string, func() error) error {
			return companionUnavailable("the tab is closing")
		}, want: "the tab is closing"},
		{name: "a viewer takes control meanwhile", admit: func(m *Manager, tabID string, start func() error) error {
			// SetControl needs each lock that the Manager has.
			_, err := m.SetControl(context.Background(), "user-1", &leapmuxv1.SetComputerControlRequest{
				TabId: tabID, Controller: controllerViewer, ViewerId: "viewer", SessionGeneration: m.SessionState(tabID).GetSessionGeneration(),
			})
			if err != nil {
				return err
			}
			return start()
		}, want: "A viewer controls this desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var m *Manager
			m = newTestManager(t, ManagerConfig{
				DataDir: t.TempDir(),
				AdmitRecordingStart: func(_ context.Context, tabID string, start func() error) error {
					return tc.admit(m, tabID, start)
				},
			})
			connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			grantControl(t, m, "tab", controllerAgent, "")
			acted := inBackground(func() error {
				return setRecording(t, m, actorAgent, "agent", generation, true)
			})
			err := await(t, acted)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
			assert.Equal(t, tc.running, m.SessionState("tab").GetRecording())
			assert.Equal(t, tc.running, len(m.recorder.List(mediarecord.ComputerKind, "tab")) == 1, "a refused start leaves no recording")
		})
	}
}

func TestDisabledPolicyRefusesEachReadOfASavedRecording(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{DataDir: t.TempDir(), Queries: openTestQueries(t)})
	rec, err := m.recorder.Start(mediarecord.StartOptions{
		Kind: mediarecord.ComputerKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4,
	})
	require.NoError(t, err)
	m.recorder.AppendStill(rec, 40, "image/jpeg", []byte{0xff, 0xd8, 0xff, 0xd9})
	m.recorder.Stop(rec, "test")
	reads := map[string]func() error{
		"list": func() error {
			_, err := m.Recordings("tab")
			return err
		},
		"recording": func() error {
			_, err := m.ReadRecording(t.Context(), readStills("tab", rec.ID()))
			return err
		},
		"start": func() error {
			_, err := m.recordingStart("tab", rec.ID())
			return err
		},
		"frame by index": func() error {
			_, err := m.ReadRecordingFrame(t.Context(), "tab", &leapmuxv1.MediaRecordingFrameQuery{
				RecordingId: rec.ID(), Frame: &leapmuxv1.MediaRecordingFrameQuery_StillIndex{},
			})
			return err
		},
		"frame by time": func() error {
			_, err := m.ReadRecordingFrame(t.Context(), "tab", &leapmuxv1.MediaRecordingFrameQuery{
				RecordingId: rec.ID(), Frame: &leapmuxv1.MediaRecordingFrameQuery_OffsetMs{OffsetMs: 40},
			})
			return err
		},
	}
	for name, read := range reads {
		require.NoError(t, read(), name)
	}
	_, _, err = m.ExtractRecordingClip("tab", rec.ID(), 0, 1000, mediarecord.MaxClipBytes)
	require.Error(t, err)
	var refusal *DomainError
	require.NotErrorAs(t, err, &refusal, "the recorder reports a recording without video")

	reads["clip"] = func() error {
		_, _, err := m.ExtractRecordingClip("tab", rec.ID(), 0, 1000, mediarecord.MaxClipBytes)
		return err
	}
	writeLocalPolicy(t, m, policyOff)
	_, _, err = m.ReloadPolicy(t.Context())
	require.NoError(t, err)
	for name, read := range reads {
		t.Run(name, func(t *testing.T) { requireReason(t, read(), reasonPolicyDisabled) })
	}
}

func TestRecordingsOfATabNeedNoSession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{DataDir: t.TempDir()})
	empty, err := m.Recordings("tab")
	require.NoError(t, err)
	assert.Empty(t, empty)

	rec, err := m.recorder.Start(mediarecord.StartOptions{
		Kind: mediarecord.ComputerKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4,
	})
	require.NoError(t, err)
	for offset := range int64(3) {
		m.recorder.AppendStill(rec, offset*40, "image/jpeg", []byte{0xff, 0xd8, byte(offset), 0xff, 0xd9})
	}
	m.recorder.Stop(rec, "test")
	recordings, err := m.Recordings("tab")
	require.NoError(t, err)
	require.Len(t, recordings, 1)
	item := recordings[0]
	assert.Equal(t, rec.ID(), item.GetRecordingId())
	assert.EqualValues(t, 3, item.GetStillCount())
	assert.EqualValues(t, 3, item.GetFrameCount())
	assert.Equal(t, leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, item.GetFormat())
	assert.NotZero(t, item.GetBytes())
	started, err := m.recordingStart("tab", rec.ID())
	require.NoError(t, err)
	assert.Equal(t, started, item.GetStartUnixMs())
	assert.GreaterOrEqual(t, item.GetEndUnixMs(), started)
	_, err = m.recordingStart("other", rec.ID())
	var notFound *mediarecord.NotFoundError
	require.ErrorAs(t, err, &notFound)
}

// setUpRecording returns a session that the agent controls.
func setUpRecording(t *testing.T, cfg ManagerConfig) (*Manager, *testCompanion, uint64) {
	t.Helper()
	cfg.DataDir = t.TempDir()
	m := newTestManager(t, cfg)
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	return m, c, generation
}

// recordingOf returns the recording that the session of the tab "tab" has now.
func recordingOf(m *Manager) *computerRecording {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions["tab"].recording
}

// waitForRecordingWrites returns after the recording of the tab stored each picture and each
// entry of an action that it got.
func waitForRecordingWrites(t *testing.T, m *Manager, tabID string) {
	t.Helper()
	m.mu.Lock()
	rec := m.sessions[tabID].recording
	m.mu.Unlock()
	stored := make(chan struct{})
	rec.writes.Push(0, func() { close(stored) }, nil)
	await(t, stored)
}

// timelineOf returns the timeline of the running recording of the tab "tab".
func timelineOf(t *testing.T, m *Manager) []*leapmuxv1.MediaTimelineEvent {
	t.Helper()
	waitForRecordingWrites(t, m, "tab")
	reply, err := m.ReadRecording(t.Context(), readStills("tab", recordingOf(m).ID()))
	require.NoError(t, err)
	return reply.GetTimeline()
}

func act(t *testing.T, m *Manager, kind leapmuxv1.ComputerAuditActorKind, id string, generation uint64, actions ...*leapmuxv1.ComputerAction) (*leapmuxv1.ActOnComputerResponse, error) {
	t.Helper()
	return m.Act(t.Context(), kind, id, &leapmuxv1.ActOnComputerRequest{TabId: "tab", SessionGeneration: generation, Actions: actions})
}

func TestRecordingRunsOnlyAfterTheCompanionConfirmsIt(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	arrived, release := c.hold(t, isRecordingStart)
	started := inBackground(func() error {
		_, err := startTestRecording(m, "tab", true, "")
		return err
	})
	await(t, arrived)
	assert.False(t, m.SessionState("tab").GetRecording())

	// The first pictures come before the reply. The recording needs them, because the
	// next keyframe is 2 seconds later.
	id := c.awaitRequest(t, isRecordingStart).GetStartRecordingEncoder().GetRecordingId()
	c.sendStill(id, generation, smallStill)
	release()
	require.NoError(t, await(t, started))
	state := m.SessionState("tab")
	assert.True(t, state.GetRecording())
	assert.Equal(t, id, state.GetActiveRecordingId())
	waitForRecordingWrites(t, m, "tab")
	recordings := m.recorder.List(mediarecord.ComputerKind, "tab")
	require.Len(t, recordings, 1)
	assert.EqualValues(t, 1, recordings[0].StillCount)
}

func TestRecordingThatTheCompanionDoesNotStartIsReported(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// answer gets the start request.
		answer  func(m *Manager, c *testCompanion, generation uint64) (*computeripcv1.IpcEnvelope, bool)
		want    string
		stopped bool
		paused  bool
	}{
		{name: "refused", answer: func(*Manager, *testCompanion, uint64) (*computeripcv1.IpcEnvelope, bool) {
			return companionRefusal(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "no encoder is available"), true
		}, want: "no encoder is available"},
		{name: "no answer", answer: func(*Manager, *testCompanion, uint64) (*computeripcv1.IpcEnvelope, bool) {
			return nil, true
		}, want: "timed out", stopped: true},
		{name: "a pause begins", answer: func(_ *Manager, c *testCompanion, generation uint64) (*computeripcv1.IpcEnvelope, bool) {
			// The goroutine that reads the reply also stops the recording.
			c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
			return nil, false
		}, want: "stopped while it started", paused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, c, generation := setUpRecording(t, ManagerConfig{})
			if tc.stopped {
				m.nativeCallTimeout = 50 * time.Millisecond
			}
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !isRecordingStart(request) {
					return nil, false
				}
				return tc.answer(m, c, generation)
			})
			id, err := startTestRecording(m, "tab", true, "")
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, id)
			assert.False(t, m.SessionState("tab").GetRecording())
			for _, recording := range m.recorder.List(mediarecord.ComputerKind, "tab") {
				assert.NotZero(t, recording.EndUnixMs, "the recording must not run")
			}
			if tc.paused {
				assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
				return
			}
			assert.Contains(t, m.SessionState("tab").GetRecordingStatus(), "could not start")
			settle(t, m)
			assert.Equal(t, tc.stopped, len(c.requestsWhere(isRecordingStop)) == 1, "an encoder whose start is unknown must stop")

			c.onRequest(nil)
			_, err = startTestRecording(m, "tab", true, "")
			require.NoError(t, err)
			assert.Empty(t, m.SessionState("tab").GetRecordingStatus())
		})
	}
}

// Two recorders on one directory would break the shared quota.
func TestNewManagerNeedsTheRecorderOfTheWorker(t *testing.T) {
	t.Parallel()
	m, err := NewManager(ManagerConfig{DataDir: t.TempDir(), DeferListener: true})
	require.EqualError(t, err, "computer: the configuration has no recorder")
	assert.Nil(t, m)
}

func TestRecordingNeedsARunningSession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{DataDir: t.TempDir()})
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"})
	require.NoError(t, err)
	_, err = startTestRecording(m, "tab", true, "")
	requireReason(t, err, reasonHostPaused)
	assert.Empty(t, m.recorder.List(mediarecord.ComputerKind, "tab"))
}

func TestEvictionDuringTheStartStopsTheEncoderAfterItsStart(t *testing.T) {
	t.Parallel()
	// The meta.json files of both recordings fit the quota, but not with the frame of the
	// other recording too.
	m, c, _ := setUpRecording(t, ManagerConfig{Recorder: mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir(), Quota: 250})})
	other, err := m.recorder.Start(mediarecord.StartOptions{Kind: mediarecord.BrowserKind, TabID: "other", ByUser: true})
	require.NoError(t, err)
	t.Cleanup(func() { m.recorder.Stop(other, "") })
	arrived, release := c.hold(t, isRecordingStart)
	started := inBackground(func() error {
		_, err := startTestRecording(m, "tab", false, "agent")
		return err
	})
	await(t, arrived)
	m.recorder.AppendMJPEGFrame(other, make([]byte, 128), time.Now().UnixMilli())
	require.Empty(t, m.recorder.List(mediarecord.ComputerKind, "tab"))
	release()
	require.ErrorContains(t, await(t, started), "stopped while it started")
	stop := c.awaitRequest(t, isRecordingStop).GetStopRecordingEncoder()
	order := c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool { return isRecordingStart(e) || isRecordingStop(e) })
	require.Len(t, order, 2)
	assert.Equal(t, order[0].GetStartRecordingEncoder().GetRecordingId(), stop.GetRecordingId())
	state := m.SessionState("tab")
	assert.False(t, state.GetRecording())
	assert.Contains(t, state.GetRecordingStatus(), "make room")
}

func TestAgentCannotStopTheRecordingOfTheUser(t *testing.T) {
	t.Parallel()
	m, _, generation := setUpRecording(t, ManagerConfig{})
	require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, true))
	id := m.SessionState("tab").GetActiveRecordingId()
	err := setRecording(t, m, actorAgent, "agent", generation, false)
	var refusal *DomainError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, codes.FailedPrecondition, refusal.Code)
	assert.Equal(t, "the user started this recording", refusal.Message)
	assert.Equal(t, id, m.SessionState("tab").GetActiveRecordingId())

	require.ErrorContains(t, setRecording(t, m, actorAgent, "agent", generation, true), "recording already")
	assert.Equal(t, id, m.SessionState("tab").GetActiveRecordingId(), "a second start does not replace the recording")

	require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, false))
	assert.False(t, m.SessionState("tab").GetRecording())
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false), "an agent stops its own recording")
	assert.False(t, m.SessionState("tab").GetRecording())
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
	require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, false), "the user stops the recording of an agent")
	assert.False(t, m.SessionState("tab").GetRecording())
}

// sendStill sends one picture of the recording of the tab "tab".
func (c *testCompanion) sendStill(recordingID string, generation uint64, still []byte) {
	c.send(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_RecordingMediaChunk{
		RecordingMediaChunk: &computeripcv1.RecordingMediaChunkEvent{
			TabId: "tab", RecordingId: recordingID, SessionGeneration: generation, StillImage: still, CapturedUnixUs: time.Now().UnixMicro(),
		},
	}})
}

var smallStill = []byte{0xff, 0xd8, 0xff, 0xd9}

// The companion takes no picture during an action, so the effect of the last action is
// only in the picture that it takes at the stop.
func TestARecordingGetsItsLastPictureAtItsStop(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]bool{"the companion answers": true, "the companion gives no answer": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, c, generation := setUpRecording(t, ManagerConfig{})
			companion := presentCompanion(m)
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !isRecordingStop(request) {
					return nil, false
				}
				c.sendStill(request.GetStopRecordingEncoder().GetRecordingId(), generation, smallStill)
				return nil, !answers
			})
			began := time.Now()
			require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
			_, err := act(t, m, actorAgent, "agent", generation, testClick())
			require.NoError(t, err)
			require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))
			if !answers {
				assert.GreaterOrEqual(t, time.Since(began), recordingFinishLimit, "the last picture can need the complete limit")
			}
			recordings := m.recorder.List(mediarecord.ComputerKind, "tab")
			require.Len(t, recordings, 1)
			assert.EqualValues(t, 1, recordings[0].StillCount)
			assert.NotZero(t, recordings[0].EndUnixMs)
			assert.False(t, m.SessionState("tab").GetRecording())
			assert.Len(t, c.requestsWhere(isRecordingStop), 1)
			select {
			case <-companion.closed:
				t.Error("every session must continue after a recording without an answer")
			default:
			}
		})
	}
}

func TestAPauseDuringTheStopKeepsNoLaterPicture(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if isRecordingStop(request) {
			c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
			c.sendStill(request.GetStopRecordingEncoder().GetRecordingId(), generation, smallStill)
		}
		return nil, false
	})
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))
	recordings := m.recorder.List(mediarecord.ComputerKind, "tab")
	require.Len(t, recordings, 1)
	assert.Zero(t, recordings[0].StillCount)
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
}

func TestTheEncoderOfARecordingStopsAlthoughTheCompanionWasBusyAtItsStop(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	_, err := startTestRecording(m, "tab", false, "agent")
	require.NoError(t, err)
	// The companion serves an inspection and reads nothing, and another message waits in
	// its write. The stop cannot go out before the limit.
	release, read := holdInspection(t, m, c, "tab")
	companion := presentCompanion(m)
	awaitWriteSlot(t, companion, false)
	go companion.sendMediaFeedback("tab", generation, false, &leapmuxv1.MediaFeedback{RequestKeyframe: true})
	awaitWriteSlot(t, companion, true)
	stopped := inBackground(func() error {
		return setRecording(t, m, actorAgent, "agent", generation, false)
	})
	time.Sleep(recordingFinishLimit + 100*time.Millisecond)
	release()
	require.NoError(t, await(t, read))
	require.NoError(t, await(t, stopped))
	settle(t, m)
	assert.Len(t, c.requestsWhere(isRecordingStop), 1)
}

func TestTimelineOfARecordingShowsEachActionByItsKind(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	_, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if verbOf(request) != "scroll" {
			return nil, false
		}
		return companionRefusal(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "cannot scroll"), true
	})
	_, err = act(t, m, actorAgent, "agent", generation,
		computeraction.Click(computeraction.Ref("e4"), leftButton, 1),
		testType("SECRET-1"),
		testPress("7"),
		testPress("Enter"),
		computeraction.Input(computeraction.Scroll(computeraction.At(10, 20), 0, 40)),
	)
	require.NoError(t, err)
	var shown []string
	for _, event := range timelineOf(t, m) {
		assert.Equal(t, "action", event.GetKind())
		shown = append(shown, event.GetLabel()+"|"+event.GetDetail())
	}
	assert.Equal(t, []string{"click|ref=e4", "type|[redacted]", "press|[redacted]", "press|key=Enter", "scroll (refused)|(10,20)"}, shown)
}

func TestDecoderIsAvailableOnlyWhenTheCompanionCanDecode(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	decoder := m.CompanionDecoder()
	assert.False(t, decoder.Available(), "no companion")
	connectTestCompanion(t, m)
	assert.False(t, decoder.Available(), "a companion without a decoder")
	connectTestCompanion(t, m, testHello{&leapmuxv1.ComputerAvailability{H264DecodeAvailable: true}})
	assert.True(t, decoder.Available())

	// The library that the Worker installed also decodes.
	connectTestCompanion(t, m)
	m.mu.Lock()
	m.companion.openH264Configured = true
	m.mu.Unlock()
	assert.True(t, decoder.Available())
}

func TestFailedDecodeGivesTheErrorTypesOfTheRecorder(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	decode := func(ctx context.Context) error {
		_, err := m.CompanionDecoder().DecodeFrames(ctx, "/nowhere/video.mp4", 0, 1, 0)
		return err
	}
	var unavailable *mediarecord.UnavailableError
	require.ErrorAs(t, decode(t.Context()), &unavailable, "no companion")

	c := connectTestCompanion(t, m)
	isDecode := func(e *computeripcv1.IpcEnvelope) bool { return e.GetDecodeRecordingFrames() != nil }
	answer := func(code codes.Code) {
		c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
			return companionRefusal(code, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "cannot decode"), isDecode(request)
		})
	}
	answer(codes.NotFound)
	var notFound *mediarecord.NotFoundError
	require.ErrorAs(t, decode(t.Context()), &notFound)
	assert.Equal(t, "cannot decode", notFound.Message)
	answer(codes.InvalidArgument)
	var argument *mediarecord.ArgumentError
	require.ErrorAs(t, decode(t.Context()), &argument)
	answer(codes.FailedPrecondition)
	var precondition *mediarecord.FailedPreconditionError
	require.ErrorAs(t, decode(t.Context()), &precondition)

	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		return nil, isDecode(request)
	})
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, decode(short), context.DeadlineExceeded)
	ended, end := context.WithCancel(t.Context())
	end()
	require.ErrorIs(t, decode(ended), context.Canceled)

	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if isDecode(request) {
			_ = c.conn.Close()
		}
		return nil, isDecode(request)
	})
	unavailable = nil
	require.ErrorAs(t, decode(t.Context()), &unavailable, "the connection ends during the call")
}

func TestBrowserRecordingNeedsAnH264Encoder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		encoders []string
		openH264 bool
		want     bool
	}{
		{encoders: []string{"mf-software-h264"}, want: true},
		{encoders: []string{"vaapi-av1", "vaapi-h264"}, want: true},
		{openH264: true, want: true},
		{encoders: []string{"vaapi-av1", "jpeg"}},
		{},
	} {
		t.Run(strings.Join(tc.encoders, ","), func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			connectTestCompanion(t, m, testHello{&leapmuxv1.ComputerAvailability{HwEncoders: tc.encoders, Openh264Available: tc.openH264}})
			_, err := m.BrowserFrameTranscoder().StartRecordingEncoder()
			assert.Equal(t, tc.want, err == nil, "%v", err)
		})
	}
}

// The picture of a recording has another size than the desktop, so the timeline holds
// shares of the picture.
func TestTimelineShowsWhereAnActionActedAndWhatItChanged(t *testing.T) {
	t.Parallel()
	share := func(value float64) *float64 { return &value }
	for _, tc := range []struct {
		name    string
		pointer *leapmuxv1.ComputerPosition
		changed *leapmuxv1.ComputerRect
		x, y    *float64
		area    *leapmuxv1.MediaPictureArea
	}{
		{name: "a point on a display with an origin of its own", pointer: &leapmuxv1.ComputerPosition{X: -900, Y: 250}, x: share(0.1), y: share(0.25)},
		{name: "the top left corner", pointer: &leapmuxv1.ComputerPosition{X: -1000, Y: 50}, x: share(0), y: share(0)},
		{name: "a point on the other display", pointer: &leapmuxv1.ComputerPosition{X: 10, Y: 250}},
		{name: "the first point below the display", pointer: &leapmuxv1.ComputerPosition{X: -900, Y: 850}},
		{name: "a key has no point"},
		{name: "an area", changed: &leapmuxv1.ComputerRect{X: -750, Y: 450, Width: 500, Height: 200},
			area: &leapmuxv1.MediaPictureArea{X: 0.25, Y: 0.5, Width: 0.5, Height: 0.25}},
		{name: "an area that begins on the other display", changed: &leapmuxv1.ComputerRect{X: -250, Y: 50, Width: 1000, Height: 1600},
			area: &leapmuxv1.MediaPictureArea{X: 0.75, Y: 0, Width: 0.25, Height: 1}},
		{name: "an area on the other display", changed: &leapmuxv1.ComputerRect{X: 0, Y: 50, Width: 1000, Height: 800}},
		{name: "an empty area", changed: &leapmuxv1.ComputerRect{X: -750, Y: 450}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, c, generation := setUpRecording(t, ManagerConfig{})
			m.mu.Lock()
			s := m.sessions["tab"]
			s.activeDisplayID = "left"
			s.displays = []*leapmuxv1.ComputerDisplay{
				{DisplayId: "main", LogicalWidth: 1920, LogicalHeight: 1080},
				{DisplayId: "left", OriginX: -1000, OriginY: 50, LogicalWidth: 1000, LogicalHeight: 800, PhysicalWidth: 2000, PhysicalHeight: 1600},
			}
			m.mu.Unlock()
			_, err := startTestRecording(m, "tab", true, "")
			require.NoError(t, err)
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{ExecuteActionResp: &computeripcv1.ExecuteActionResponse{
					Effect:  &leapmuxv1.ComputerActionEffect{ChangedPercent: 6.4, ChangedRect: tc.changed},
					Pointer: tc.pointer,
				}}}, isAction(request)
			})
			_, err = act(t, m, actorAgent, "agent", generation, testClick())
			require.NoError(t, err)
			timeline := timelineOf(t, m)
			require.Len(t, timeline, 1)
			event := timeline[0]
			assert.Equal(t, tc.x, event.X)
			assert.Equal(t, tc.y, event.Y)
			assert.InDelta(t, 6.4, event.GetChangedPercent(), 0)
			if tc.area == nil {
				assert.Nil(t, event.GetChangedArea())
				return
			}
			got := event.GetChangedArea()
			assert.InDeltaSlice(t, []float64{tc.area.GetX(), tc.area.GetY(), tc.area.GetWidth(), tc.area.GetHeight()},
				[]float64{got.GetX(), got.GetY(), got.GetWidth(), got.GetHeight()}, 1e-9)
		})
	}
}

// The video keeps the size of its first picture, and the companion puts black bars beside a
// display of another shape.
func TestTheTimelineMarksTheRightPlaceAfterAChangeOfTheDisplay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                             string
		firstWidth, firstHeight          float64
		secondWidth, secondHeight        float64
		pointerX, pointerY               float64
		changed                          *leapmuxv1.ComputerRect
		x, y                             float64
		left, top, areaWidth, areaHeight float64
	}{
		{name: "a narrow display after a wide one", firstWidth: 1600, firstHeight: 800, secondWidth: 800, secondHeight: 1600,
			pointerX: 80, pointerY: 800, changed: &leapmuxv1.ComputerRect{X: 400, Y: 400, Width: 400, Height: 800},
			x: 0.4, y: 0.5, left: 0.5, top: 0.25, areaWidth: 0.125, areaHeight: 0.5},
		{name: "a wide display after a narrow one", firstWidth: 800, firstHeight: 1600, secondWidth: 1600, secondHeight: 800,
			pointerX: 800, pointerY: 80, changed: &leapmuxv1.ComputerRect{X: 400, Y: 400, Width: 800, Height: 400},
			x: 0.5, y: 0.4, left: 0.25, top: 0.5, areaWidth: 0.5, areaHeight: 0.125},
		{name: "a smaller display of the same shape", firstWidth: 1600, firstHeight: 800, secondWidth: 800, secondHeight: 400,
			pointerX: 80, pointerY: 200, changed: &leapmuxv1.ComputerRect{Width: 800, Height: 400},
			x: 0.1, y: 0.5, areaWidth: 1, areaHeight: 1},
		{name: "a small square display", firstWidth: 1600, firstHeight: 800, secondWidth: 400, secondHeight: 400,
			pointerX: 0, pointerY: 0, changed: &leapmuxv1.ComputerRect{X: -1000, Y: -1000, Width: 5000, Height: 5000},
			x: 0.25, y: 0, left: 0.25, areaWidth: 0.5, areaHeight: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, c, generation := setUpRecording(t, ManagerConfig{})
			const originX, originY = -3000, 200
			m.mu.Lock()
			m.sessions["tab"].displays = []*leapmuxv1.ComputerDisplay{
				{DisplayId: "disp-1", LogicalWidth: tc.firstWidth, LogicalHeight: tc.firstHeight},
				{DisplayId: "disp-2", OriginX: originX, OriginY: originY, LogicalWidth: tc.secondWidth, LogicalHeight: tc.secondHeight},
			}
			m.mu.Unlock()
			_, err := startTestRecording(m, "tab", true, "")
			require.NoError(t, err)
			watch := openTestWatch(t, m, "tab", "viewer", fullHDConfig())
			clickOn := func(display string, at *leapmuxv1.ComputerPosition, changed *leapmuxv1.ComputerRect) *leapmuxv1.MediaTimelineEvent {
				require.Nil(t, watch.ApplyFeedback(t.Context(), display, nil, nil))
				require.Equal(t, display, m.SessionState("tab").GetActiveDisplayId())
				c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
					return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{ExecuteActionResp: &computeripcv1.ExecuteActionResponse{
						Effect: &leapmuxv1.ComputerActionEffect{ChangedRect: changed}, Pointer: at,
					}}}, isAction(request)
				})
				_, err := act(t, m, actorAgent, "agent", generation, testClick())
				require.NoError(t, err)
				timeline := timelineOf(t, m)
				return timeline[len(timeline)-1]
			}
			changed := proto.CloneOf(tc.changed)
			changed.X, changed.Y = changed.X+originX, changed.Y+originY
			event := clickOn("disp-2", &leapmuxv1.ComputerPosition{X: originX + tc.pointerX, Y: originY + tc.pointerY}, changed)
			area := event.GetChangedArea()
			assert.InDeltaSlice(t, []float64{tc.x, tc.y, tc.left, tc.top, tc.areaWidth, tc.areaHeight},
				[]float64{event.GetX(), event.GetY(), area.GetX(), area.GetY(), area.GetWidth(), area.GetHeight()}, 1e-9)

			event = clickOn("disp-1", &leapmuxv1.ComputerPosition{X: tc.firstWidth / 4, Y: tc.firstHeight / 2}, nil)
			assert.InDeltaSlice(t, []float64{0.25, 0.5}, []float64{event.GetX(), event.GetY()}, 1e-9, "the first display has no bars")
		})
	}
}

func TestTheTimelineHoldsNoPositionOfAnUnknownDisplay(t *testing.T) {
	t.Parallel()
	// The displays of the test companion have no size.
	m, c, generation := setUpRecording(t, ManagerConfig{})
	_, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isAction(request) {
			return nil, false
		}
		reply := c.defaultReply(request)
		reply.GetExecuteActionResp().Pointer = &leapmuxv1.ComputerPosition{X: 1, Y: 1}
		return reply, true
	})
	_, err = act(t, m, actorAgent, "agent", generation, testClick())
	require.NoError(t, err)
	timeline := timelineOf(t, m)
	require.Len(t, timeline, 1)
	assert.Nil(t, timeline[0].X)
}

func TestSetRecordingReturnsTheNewState(t *testing.T) {
	t.Parallel()
	m, _, generation := setUpRecording(t, ManagerConfig{})
	set := func(active bool) *leapmuxv1.ComputerState {
		t.Helper()
		state, err := m.SetRecording(t.Context(), Actor{Kind: actorAgent, ID: "agent"}, &leapmuxv1.SetComputerRecordingRequest{TabId: "tab", SessionGeneration: generation, Active: active})
		require.NoError(t, err)
		assert.Equal(t, generation, state.GetSessionGeneration())
		return state
	}
	assert.NotEmpty(t, set(true).GetActiveRecordingId())
	assert.False(t, set(false).GetRecording())
	assert.False(t, set(false).GetRecording(), "a stop without a recording succeeds")
}

// A user records the work of an agent, so a recording needs no control. An agent needs it.
func TestOnlyAnAgentNeedsControlForARecording(t *testing.T) {
	t.Parallel()
	m, _, generation := setUpRecording(t, ManagerConfig{})
	grantControl(t, m, "tab", controllerLocal, "")
	requireReason(t, setRecording(t, m, actorAgent, "agent", generation, true), reasonLeaseHeld)
	require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, true))
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
}
