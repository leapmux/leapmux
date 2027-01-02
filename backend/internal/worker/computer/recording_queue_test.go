package computer

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// The recorder releases its lock while it deletes files, and keeps it during a write. So each
// test needs both disks to find a wait for the lock.
const (
	slowDeletion = "a deletion that takes long"
	slowWrite    = "a write that takes long"
)

func eachBusyDisk(t *testing.T, test func(t *testing.T, disk string)) {
	t.Helper()
	for _, disk := range []string{slowDeletion, slowWrite} {
		t.Run(disk, func(t *testing.T) {
			t.Parallel()
			test(t, disk)
		})
	}
}

// recordOnABusyDisk returns a session of the user whose recording waits for the disk until
// release.
func recordOnABusyDisk(t *testing.T, disk string, cfg ManagerConfig) (m *Manager, c *testCompanion, generation uint64, release func()) {
	t.Helper()
	started, held := make(chan struct{}), make(chan struct{})
	release = sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	start := sync.OnceFunc(func() { close(started) })
	recorderConfig := mediarecord.Config{RootDir: t.TempDir()}
	if disk == slowWrite {
		recorderConfig.Sync = func(f *os.File) error {
			start()
			<-held
			return f.Sync()
		}
	} else {
		recorderConfig.Quota = 5_500
		recorderConfig.RemoveAll = func(dir string) error {
			start()
			<-held
			return os.RemoveAll(dir)
		}
	}
	cfg.Recorder = mediarecord.NewRecorder(recorderConfig)
	if disk == slowDeletion {
		// The picture below needs the room of this recording.
		old, err := cfg.Recorder.Start(mediarecord.StartOptions{Kind: mediarecord.BrowserKind, TabID: "other"})
		require.NoError(t, err)
		cfg.Recorder.AppendMJPEGFrame(old, make([]byte, 4096), time.Now().UnixMilli())
		cfg.Recorder.Stop(old, "test")
	}
	m, c, generation = setUpRecording(t, cfg)
	id, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	if disk == slowWrite {
		c.send(videoChunk(id, generation, time.Now().UnixMilli(), true, 2048))
	} else {
		c.sendStill(id, generation, make([]byte, 2048))
	}
	await(t, started)
	return m, c, generation, release
}

// requireSoon waits for an operation that must not wait for the disk.
func requireSoon(t *testing.T, ended <-chan error, what string) {
	t.Helper()
	select {
	case err := <-ended:
		require.NoError(t, err, what)
	case <-time.After(time.Second):
		t.Fatal(what + " takes too long")
	}
}

// requireWaits finds an operation that does not wait for the disk.
func requireWaits(t *testing.T, ended <-chan error, what string) {
	t.Helper()
	select {
	case err := <-ended:
		t.Fatalf("%s does not wait for the disk: %v", what, err)
	case <-time.After(50 * time.Millisecond):
	}
}

func openVirtual(m *Manager, tabID string) <-chan error {
	return inBackground(func() error {
		_, err := m.OpenSession(context.Background(), SessionOptions{TabID: tabID, Mode: modeVirtual, BoundAgentID: "agent"})
		return err
	})
}

func TestARecordingThatWaitsForTheDiskDelaysNoPause(t *testing.T) {
	t.Parallel()
	eachBusyDisk(t, func(t *testing.T, disk string) {
		m, c, generation, release := recordOnABusyDisk(t, disk, ManagerConfig{})
		go c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
		assert.Eventually(t, func() bool { return m.SessionState("tab").GetStatus() == statusAwaitingHandback }, time.Second, 5*time.Millisecond,
			"the session must pause while the disk is busy")
		release()
	})
}

func TestARecordingThatWaitsForTheDiskDelaysNoReply(t *testing.T) {
	t.Parallel()
	eachBusyDisk(t, func(t *testing.T, disk string) {
		m, c, generation, release := recordOnABusyDisk(t, disk, ManagerConfig{})
		rec := recordingOf(m)
		requireSoon(t, inBackground(func() error {
			_, err := act(t, m, actorAgent, "agent", generation, testClick())
			return err
		}), "the reply to a click")
		pauseByStopShortcut(t, m, c, "tab")
		release()
		rec.writes.Wait()
		reply, err := m.ReadRecording(t.Context(), readStills("tab", rec.ID()))
		require.NoError(t, err)
		require.Len(t, reply.GetTimeline(), 1, "a pause drops no entry of an action that ran")
		assert.Equal(t, "click", reply.GetTimeline()[0].GetLabel())
	})
}

// Each of these operations holds policyMu, so a wait for the disk would delay every tab.
func TestARecordingThatWaitsForTheDiskDelaysNoOtherOperation(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(m *Manager, generation uint64) error{
		"the stop of the recording": func(m *Manager, generation uint64) error {
			_, err := m.SetRecording(context.Background(), Actor{Kind: actorViewer, ID: "user-1"}, &leapmuxv1.SetComputerRecordingRequest{TabId: "tab", SessionGeneration: generation})
			return err
		},
		"the close of the tab":          func(m *Manager, _ uint64) error { return m.CloseSession(context.Background(), "tab", Actor{}) },
		"the suspension of the session": func(m *Manager, _ uint64) error { return m.SuspendSession(context.Background(), "tab") },
		"a failover":                    func(m *Manager, _ uint64) error { m.PauseForFailover(context.Background(), "tab"); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachBusyDisk(t, func(t *testing.T, disk string) {
				m, c, generation, release := recordOnABusyDisk(t, disk, ManagerConfig{})
				ended := inBackground(func() error { return end(m, generation) })
				require.Eventually(t, func() bool { return !m.SessionState("tab").GetRecording() }, testWait, time.Millisecond)
				requireSoon(t, openVirtual(m, "virtual"), "the open of another tab")
				if name != "the stop of the recording" {
					_, runs := c.sessionGeneration("tab")
					assert.False(t, runs, "the capture must stop while the disk is busy")
				}
				release()
				require.NoError(t, await(t, ended))
			})
		})
	}
}

// startOnABusyDisk starts a recording in the tab "second" while the recording of another tab
// writes. entered gets a value when the start reaches AdmitRecordingStart.
func startOnABusyDisk(t *testing.T) (m *Manager, c *testCompanion, started <-chan error, entered <-chan struct{}, release func()) {
	t.Helper()
	admitted := make(chan struct{})
	m, c, _, release = recordOnABusyDisk(t, slowWrite, ManagerConfig{AdmitRecordingStart: func(_ context.Context, tabID string, start func() error) error {
		if tabID == "second" {
			close(admitted)
		}
		return start()
	}})
	require.NoError(t, await(t, openVirtual(m, "second")))
	state := m.SessionState("second")
	started = inBackground(func() error {
		_, err := m.SetRecording(context.Background(), Actor{Kind: actorViewer, ID: "user-1"}, &leapmuxv1.SetComputerRecordingRequest{
			TabId: "second", SessionGeneration: state.GetSessionGeneration(), Active: true,
		})
		return err
	})
	requireWaits(t, started, "the start of a recording")
	return m, c, started, admitted, release
}

func TestAStartOfARecordingThatWaitsForTheDiskDelaysNoOtherOperation(t *testing.T) {
	t.Parallel()
	m, _, started, entered, release := startOnABusyDisk(t)
	requireSoon(t, openVirtual(m, "third"), "the open of another tab")
	select {
	case <-entered:
		t.Error("the service holds the lock of the tab in AdmitRecordingStart, so the start must not wait there")
	default:
	}
	release()
	require.NoError(t, await(t, started))
	await(t, entered)
	assert.True(t, m.SessionState("second").GetRecording())
}

// A start of a desktop in another tab holds policyMu for some seconds.
func TestARecordingBeginsAfterItsStartWaitedForALock(t *testing.T) {
	t.Parallel()
	for name, wait := range map[string]func(t *testing.T, m *Manager, clock *quartz.Mock, start func() error) error{
		"the lock of the tab": func(_ *testing.T, _ *Manager, clock *quartz.Mock, start func() error) error {
			clock.Advance(time.Second)
			return start()
		},
		"policyMu": func(t *testing.T, m *Manager, clock *quartz.Mock, start func() error) error {
			m.policyMu.Lock()
			started := inBackground(start)
			select {
			case err := <-started:
				m.policyMu.Unlock()
				t.Errorf("the start does not wait for policyMu: %v", err)
				return err
			case <-time.After(50 * time.Millisecond):
			}
			clock.Advance(time.Second)
			m.policyMu.Unlock()
			return <-started
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := quartz.NewMock(t)
			var m *Manager
			m, c, generation := setUpRecording(t, ManagerConfig{Clock: clock, AdmitRecordingStart: func(_ context.Context, _ string, start func() error) error {
				return wait(t, m, clock, start)
			}})
			requested := clock.Now().UnixMilli()
			id, err := startTestRecording(m, "tab", true, "")
			require.NoError(t, err)
			c.send(videoChunk(id, generation, clock.Now().UnixMilli(), true, 100))
			settle(t, m)
			_, err = act(t, m, actorAgent, "agent", generation, testClick())
			require.NoError(t, err)
			assert.Zero(t, timelineOf(t, m)[0].GetOffsetMs())
			clock.Advance(500 * time.Millisecond)
			_, err = m.SetRecording(t.Context(), Actor{Kind: actorViewer, ID: "user-1"}, &leapmuxv1.SetComputerRecordingRequest{TabId: "tab", SessionGeneration: generation})
			require.NoError(t, err)
			recordings, err := m.Recordings("tab")
			require.NoError(t, err)
			require.Len(t, recordings, 1)
			assert.Equal(t, requested+1000, recordings[0].GetStartUnixMs())
			assert.Equal(t, requested+1500, recordings[0].GetEndUnixMs())
			_, _, err = m.ExtractRecordingClip("tab", id, 0, 400, 0)
			require.NoError(t, err, "the recording has a picture from its first moment")
		})
	}
}

func TestAPauseWhileAStartWaitsForTheDiskLeavesNoRecording(t *testing.T) {
	t.Parallel()
	m, c, started, _, release := startOnABusyDisk(t)
	c.sendAuthority("second", m.SessionState("second").GetSessionGeneration(), false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
	require.Eventually(t, func() bool { return m.SessionState("second").GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)
	release()
	require.Error(t, await(t, started))
	assert.False(t, m.SessionState("second").GetRecording())
	assert.Empty(t, m.recorder.List(mediarecord.ComputerKind, "second"))
	assert.Len(t, c.requestsWhere(isRecordingStart), 1, "only the first tab records")
}

func TestAShutdownWaitsForTheLastWriteOfARecording(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{CompanionShutdownTimeout: testWait})
	id, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	started, held := make(chan struct{}), make(chan struct{})
	recordingOf(m).writes.Push(0, func() { close(started); <-held }, nil)
	await(t, started)
	c.sendStill(id, generation, smallStill)
	settle(t, m)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		shutDown(m)
	}()
	require.Eventually(t, func() bool { return m.SessionState("tab") == nil }, testWait, time.Millisecond)
	select {
	case <-ended:
		t.Error("the Worker ended before the last write")
	case <-time.After(50 * time.Millisecond):
	}
	close(held)
	await(t, ended)
	recordings := m.recorder.List(mediarecord.ComputerKind, "tab")
	require.Len(t, recordings, 1)
	assert.EqualValues(t, 1, recordings[0].StillCount)
	assert.NotZero(t, recordings[0].EndUnixMs)
}

// videoChunk is a picture of the recording of the tab "tab".
func videoChunk(recordingID string, generation uint64, capturedUnixMs int64, keyframe bool, bytes int) *computeripcv1.IpcEnvelope {
	return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_RecordingMediaChunk{
		RecordingMediaChunk: &computeripcv1.RecordingMediaChunkEvent{
			TabId: "tab", RecordingId: recordingID, SessionGeneration: generation,
			Packet: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{Video: &leapmuxv1.MediaVideoFrame{
				CapturedUnixUs: capturedUnixMs * 1000, Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, Keyframe: keyframe,
				CodecConfig: []byte{1, 0x42, 0xe0, 0x1f, 0xff, 0xe1, 0}, EncodedWidth: 640, EncodedHeight: 360, Data: make([]byte, bytes),
			}}},
		},
	}}
}

func TestAFullQueueLosesPicturesOnlyUntilTheNextKeyframe(t *testing.T) {
	t.Parallel()
	m, _, generation := setUpRecording(t, ManagerConfig{})
	id, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	rec, companion := recordingOf(m), presentCompanion(m)
	started, held := make(chan struct{}), make(chan struct{})
	rec.writes.Push(0, func() { close(started); <-held }, nil)
	await(t, started)
	send := func(offsetMs int64, keyframe bool, bytes int) {
		m.handleCompanionEvent(companion, videoChunk(id, generation, rec.StartUnixMs()+offsetMs, keyframe, bytes))
	}
	send(0, true, 9<<20)
	send(33, false, 9<<20)
	send(66, false, 100)
	close(held)
	waitForRecordingWrites(t, m, "tab")
	send(100, false, 100)
	send(133, true, 100)
	send(166, false, 100)
	waitForRecordingWrites(t, m, "tab")
	assert.EqualValues(t, 4, m.recorder.List(mediarecord.ComputerKind, "tab")[0].FrameCount, "0, 33, 133 and 166 ms; each other picture depends on the lost one")
}
