package browser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// These values describe the files that the shared recorder writes.
const (
	recordingFramesFile   = "frames.bin"
	recordingMetaFile     = "meta.json"
	frameHeaderSize       = 12
	maxRecordingReadBytes = mediarecord.MaxStillReadBytes
	starterAgent          = "agent"
)

const msgRecordingEvicted = "The recording stopped, and the Worker deleted it to make room for a recording that the user started."

// newManagerAt runs a manager whose browser is an in-process fake, on a data
// directory that a test gives, so a second manager can start on the first
// one's files.
func newManagerAt(t *testing.T, dataDir string, clock quartz.Clock, live func(context.Context) (map[string]struct{}, error)) *sessionFixture {
	t.Helper()
	if clock == nil {
		clock = quartz.NewReal()
	}
	f := &sessionFixture{t: t, server: newFakeCDPServer(), clock: clock, changes: map[string]int{}}
	f.m = startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: dataDir}, Clock: clock, LiveTabIDs: live})
	f.m.startFn = func(context.Context) (*browserProcess, error) {
		return inProcessBrowser(t, f.server, clock), nil
	}
	t.Cleanup(func() { f.m.Shutdown(5 * time.Second) })
	<-f.m.sweepDone
	return f
}

func (f *sessionFixture) dataDir() string { return f.m.cfg.Locate.DataDir }

var (
	userActor  = Actor{User: true}
	agentActor = Actor{AgentTabID: "agent-tab"}
)

// startRecording starts a recording of s through the recorder, as the
// `record start` action does after it opened the session.
func startRecording(t *testing.T, f *sessionFixture, s *Session, actor Actor) *recording {
	t.Helper()
	require.NoError(t, f.m.recorder.start(s, actor))
	rec := s.currentRecording()
	require.NotNil(t, rec)
	return rec
}

func appendRecordingFrame(r *recorder, rec *recording, jpeg []byte) {
	r.append(rec, recordingFrame{jpeg: jpeg, capturedUnixMs: r.m.clock.Now().UnixMilli()})
}

// frameOf is a JPEG stand-in of size bytes whose content seed sets.
func frameOf(size int, seed byte) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return b
}

func isRunning(r *recorder, rec *recording) bool {
	return r.store.IsRunning(rec.rec)
}

func frameCount(r *recorder, rec *recording) int {
	for _, summary := range r.store.List(mediarecord.BrowserKind, filepath.Base(filepath.Dir(rec.dir))) {
		if summary.GetRecordingId() == rec.id {
			return int(summary.GetFrameCount())
		}
	}
	return 0
}

// withQuota gives the manager a recorder with a small quota.
func withQuota(quota int64) func(*ManagerConfig) {
	return func(cfg *ManagerConfig) {
		cfg.Recorder = mediarecord.NewRecorder(mediarecord.Config{RootDir: filepath.Join(cfg.Locate.DataDir, "recordings"), Quota: quota, Clock: cfg.Clock})
	}
}

// holdCount is the number of holds of every tab.
func holdCount(m *Manager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := 0
	for _, n := range m.holds {
		total += n
	}
	return total
}

// requireListsMatchTheDisk asserts that the list of each tab gives the size of its files.
func requireListsMatchTheDisk(t *testing.T, f *sessionFixture) {
	t.Helper()
	root := filepath.Join(f.dataDir(), "recordings", "browser")
	tabs, err := os.ReadDir(root)
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(t, err)
	}
	for _, tab := range tabs {
		var onDisk, listed int64
		require.NoError(t, filepath.WalkDir(filepath.Join(root, tab.Name()), func(_ string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err == nil {
				onDisk += info.Size()
			}
			return err
		}))
		for _, summary := range f.m.recorder.store.List(mediarecord.BrowserKind, tab.Name()) {
			listed += summary.Bytes
		}
		assert.Equal(t, onDisk, listed, "the recordings of %s", tab.Name())
	}
}

func TestRecordingFrameFormatAndFiles(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	clock.Set(start)
	f := newSessionFixture(t, clock)
	<-f.m.sweepDone
	s := f.session("tab-format", "agent-tab")
	rec := startRecording(t, f, s, agentActor)
	assert.Equal(t, rec.id, s.State().GetRecordingId())
	assert.Len(t, rec.id, 16)
	assert.Equal(t, filepath.Join(f.dataDir(), "recordings", "browser", s.tabID, rec.id), rec.dir)

	first, second := frameOf(100, 1), frameOf(50, 2)
	appendRecordingFrame(f.m.recorder, rec, first)
	clock.Advance(1500 * time.Millisecond)
	appendRecordingFrame(f.m.recorder, rec, second)
	clock.Advance(500 * time.Millisecond)
	require.NoError(t, f.m.recorder.stop(s, agentActor))
	assert.Empty(t, s.State().GetRecordingId(), "the stop clears the state's recording")

	dir := filepath.Join(f.dataDir(), "recordings", "browser", "tab-format", rec.id)
	raw, err := os.ReadFile(filepath.Join(dir, recordingFramesFile))
	require.NoError(t, err)
	require.Len(t, raw, 2*frameHeaderSize+150)
	assert.Equal(t, uint64(start.UnixMilli()), binary.BigEndian.Uint64(raw[0:8]))
	assert.Equal(t, uint32(100), binary.BigEndian.Uint32(raw[8:12]))
	assert.Equal(t, first, raw[12:112])
	assert.Equal(t, uint64(start.Add(1500*time.Millisecond).UnixMilli()), binary.BigEndian.Uint64(raw[112:120]))
	assert.Equal(t, uint32(50), binary.BigEndian.Uint32(raw[120:124]))
	assert.Equal(t, second, raw[124:])

	var meta mediarecord.Meta
	metaRaw, err := os.ReadFile(filepath.Join(dir, recordingMetaFile))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(metaRaw, &meta))
	assert.Equal(t, mediarecord.Meta{Starter: starterAgent, AgentTabID: "agent-tab", StartUnixMs: start.UnixMilli(), EndUnixMs: start.Add(2 * time.Second).UnixMilli(), Format: "mjpeg"}, meta)

	list := s.Recordings()
	require.Len(t, list.GetRecordings(), 1)
	assert.Equal(t, &leapmuxv1.MediaRecordingSummary{
		RecordingId: rec.id, StartUnixMs: start.UnixMilli(), EndUnixMs: start.Add(2 * time.Second).UnixMilli(),
		FrameCount: 2, StillCount: 2, Bytes: int64(len(raw) + len(metaRaw)),
		Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG,
	}, list.GetRecordings()[0])
	requireListsMatchTheDisk(t, f)
}

func TestRecordingSkipsAnUnchangedFrame(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-same", "")
	rec := startRecording(t, f, s, userActor)
	a, b := frameOf(10, 1), frameOf(10, 2)
	for _, frame := range [][]byte{a, a, b, b, a, nil} {
		appendRecordingFrame(f.m.recorder, rec, frame)
	}
	assert.Equal(t, 3, frameCount(f.m.recorder, rec), "only a frame that differs from the one before it is kept")
}

func TestRecordingStartStopRules(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-rules", "agent-tab")
	f.open(s)
	record := func(actor Actor, op leapmuxv1.BrowserRecordOperation) error {
		_, err := s.Act(t.Context(), actor, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: op}}}, ActionOptions{})
		return err
	}
	start, stop := leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START, leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP

	// The agents control; the user's start is exempt from the controller rule.
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller())
	require.NoError(t, record(userActor, start), "a user records while an agent controls")
	requireActionRefused(t, record(userActor, start), msgAlreadyRecording)
	requireActionRefused(t, record(agentActor, stop), msgUserStartedRecording)
	requireActionRefused(t, record(Actor{AgentTabID: "stranger"}, stop), msgUserStartedRecording)
	assert.True(t, userIsRecording(s))
	assert.Equal(t, 1, f.server.called("Page.startScreencast"), "a recording runs the screencast with no viewer")
	require.NoError(t, record(userActor, stop))
	assert.False(t, userIsRecording(s))
	requireActionRefused(t, record(userActor, stop), msgNotRecording)

	// An agent records its own work while the user controls.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	require.NoError(t, record(agentActor, start))
	assert.False(t, userIsRecording(s), "the agent started this one")
	require.NoError(t, record(agentActor, stop))

	err := record(userActor, leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_UNSPECIFIED)
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)

	// Each call reached the activity log, with its outcome.
	entries := activityEntries(t, s, 0)
	require.NotEmpty(t, entries)
	assert.Equal(t, "record stop", entries[0].GetVerb())
	assert.Equal(t, msgUserStartedRecording, entries[0].GetResult())
}

func TestRecordingKeepsTheScreencastAndAppendsItsFrames(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-cast", "")
	f.open(s)
	_, err := s.Act(t.Context(), userActor, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}}}, ActionOptions{})
	require.NoError(t, err)
	rec := s.currentRecording()
	require.NotNil(t, rec)
	assert.Equal(t, 1, holdCount(f.m), "a recording in progress holds the session")

	p := pageOf(t, s, "")
	for i := range 3 {
		f.server.emit(p.sessionID, "Page.screencastFrame", map[string]any{"data": frameOf(64, byte(i)), "sessionId": i + 1})
	}
	eventually(t, "three recorded frames", func() bool { return frameCount(f.m.recorder, rec) == 3 })

	_, err = s.Act(t.Context(), userActor, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Zero(t, holdCount(f.m), "the stop releases the hold")
	eventually(t, "the screencast that ran only for the recording stops", func() bool { return f.server.called("Page.stopScreencast") >= 1 })

	appendRecordingFrame(f.m.recorder, rec, frameOf(64, 9))
	assert.Equal(t, 3, frameCount(f.m.recorder, rec), "a frame after the stop is dropped")
}

func userIsRecording(s *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recording != nil && s.recording.byUser
}

func TestRecordingThatIsEvictedTellsItsTabAndReleasesItsHold(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil, withQuota(5_000))
	<-f.m.sweepDone
	r := f.m.recorder
	agentTab := f.session("tab-agent", "agent-tab")
	evicted := startRecording(t, f, agentTab, agentActor)
	for seed := range byte(4) {
		appendRecordingFrame(r, evicted, frameOf(1_000, seed))
	}
	userTab := f.session("tab-user", "")
	kept := startRecording(t, f, userTab, userActor)
	require.Equal(t, 2, holdCount(f.m))

	appendRecordingFrame(r, kept, frameOf(1_000, 9))
	assert.True(t, isRunning(r, kept))
	assert.False(t, isRunning(r, evicted))
	// The recorder reports an eviction from a goroutine.
	eventually(t, "the end of the evicted recording", func() bool { return holdCount(f.m) == 1 })
	eventually(t, "the message of the tab", func() bool { return agentTab.State().GetStatusMessage() == msgRecordingEvicted })
	assert.Empty(t, agentTab.State().GetRecordingId())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING, agentTab.State().GetStatus(), "the session itself does not fail")
	require.NoError(t, r.stop(userTab, userActor))
	assert.Zero(t, holdCount(f.m), "nothing holds the browser now, so the idle stop can run")
}

func TestRecordingANewStartClearsTheStopMessage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil, withQuota(1_000))
	<-f.m.sweepDone
	s := f.session("tab-msg", "")
	rec := startRecording(t, f, s, userActor)
	appendRecordingFrame(f.m.recorder, rec, frameOf(2_000, 1))
	require.Contains(t, s.State().GetStatusMessage(), "The recording stopped", "its tab says so")
	startRecording(t, f, s, userActor)
	assert.Empty(t, s.State().GetStatusMessage())
}

// readFrames reads the pictures of a recording and its timeline through the session.
func readFrames(t *testing.T, s *Session, id string, from, limit uint32) (*leapmuxv1.MediaRecordingPage, error) {
	t.Helper()
	return s.ReadRecording(t.Context(), &leapmuxv1.MediaRecordingRead{
		RecordingId:     id,
		IncludeTimeline: true,
		Range:           &leapmuxv1.MediaRecordingRead_Stills{Stills: &leapmuxv1.MediaRecordingStillRange{FromIndex: from, Limit: limit}},
	})
}

// decodeFrom asks the companion for the pictures of a recording from offsetMs on.
func decodeFrom(id string, offsetMs int64) *leapmuxv1.MediaRecordingRead {
	return &leapmuxv1.MediaRecordingRead{
		RecordingId: id,
		Range:       &leapmuxv1.MediaRecordingRead_Decoded{Decoded: &leapmuxv1.MediaRecordingDecodedRange{FromOffsetMs: offsetMs}},
	}
}

func stillAtIndex(id string, index uint32) *leapmuxv1.MediaRecordingFrameQuery {
	return &leapmuxv1.MediaRecordingFrameQuery{RecordingId: id, Frame: &leapmuxv1.MediaRecordingFrameQuery_StillIndex{StillIndex: index}}
}

func pictureAtTime(id string, offsetMs int64) *leapmuxv1.MediaRecordingFrameQuery {
	return &leapmuxv1.MediaRecordingFrameQuery{RecordingId: id, Frame: &leapmuxv1.MediaRecordingFrameQuery_OffsetMs{OffsetMs: offsetMs}}
}

func TestRecordingReads(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-read", "")
	other := f.session("tab-other", "")
	rec := startRecording(t, f, s, userActor)
	frames := [][]byte{frameOf(10, 1), frameOf(20, 2), frameOf(30, 3)}
	for _, frame := range frames {
		appendRecordingFrame(f.m.recorder, rec, frame)
	}

	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, resp.GetStills(), 3)
	assert.Equal(t, leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG, resp.GetFormat())
	assert.Len(t, resp.GetStillOffsetsMs(), 3)
	for i, frame := range resp.GetStills() {
		assert.Equal(t, int32(i), frame.GetIndex())
		assert.Equal(t, frames[i], frame.GetImage())
		assert.Equal(t, "image/jpeg", frame.GetMediaType())
	}
	assert.True(t, resp.GetStillsEnd())

	resp, err = readFrames(t, s, rec.id, 1, 1)
	require.NoError(t, err)
	require.Len(t, resp.GetStills(), 1)
	assert.Equal(t, frames[1], resp.GetStills()[0].GetImage())
	assert.False(t, resp.GetStillsEnd())

	resp, err = readFrames(t, s, rec.id, 2, 10)
	require.NoError(t, err)
	assert.Len(t, resp.GetStills(), 1, "a read across the end stops at the end")
	assert.True(t, resp.GetStillsEnd())

	resp, err = readFrames(t, s, rec.id, 7, 0)
	require.NoError(t, err)
	assert.Empty(t, resp.GetStills(), "a read from past the end gives no frame")
	assert.True(t, resp.GetStillsEnd())

	for _, id := range []string{"../x/y", "../tab-other/" + rec.id, "", "a/b"} {
		_, err := readFrames(t, s, id, 0, 0)
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "id %q", id)
	}
	_, err = readFrames(t, other, rec.id, 0, 0)
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound, "another tab's recording id reads nothing")
	var argErr *ArgumentError
	_, err = readFrames(t, s, rec.id, 0, mediarecord.MaxStillLimit+1)
	require.ErrorAs(t, err, &argErr)
	_, err = s.ReadRecording(t.Context(), &leapmuxv1.MediaRecordingRead{RecordingId: rec.id})
	require.ErrorAs(t, err, &argErr, "a read needs a range")
}

func TestRecordingReadStopsBefore8MiB(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-big", "")
	rec := startRecording(t, f, s, userActor)
	for seed := range byte(4) {
		appendRecordingFrame(f.m.recorder, rec, frameOf(3<<20, seed))
	}
	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	assert.Len(t, resp.GetStills(), 2, "a third 3 MiB frame would pass 8 MiB")
	assert.False(t, resp.GetStillsEnd())
	assert.Less(t, proto.Size(resp), maxRecordingReadBytes)

	resp, err = readFrames(t, s, rec.id, uint32(len(resp.GetStills())), 0)
	require.NoError(t, err)
	assert.Len(t, resp.GetStills(), 2)
	assert.True(t, resp.GetStillsEnd())
}

func TestRecordingTheCloseOfATabDeletesItsRecordings(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	first := newManagerAt(t, dataDir, nil, nil)
	closing := startRecording(t, first, first.session("tab-closing", ""), userActor)
	appendRecordingFrame(first.m.recorder, closing, frameOf(100, 1))
	kept := startRecording(t, first, first.session("tab-kept", ""), userActor)
	appendRecordingFrame(first.m.recorder, kept, frameOf(100, 2))
	first.m.Shutdown(5 * time.Second)

	// A Worker restart: no session is registered for either tab.
	second := newManagerAt(t, dataDir, nil, nil)
	_, registered := second.m.Registered("tab-closing")
	require.False(t, registered)
	second.m.CloseSession(userid.MustNew("user-1"), "tab-closing")
	_, err := os.Stat(filepath.Join(dataDir, "recordings", "browser", "tab-closing"))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(kept.dir)
	require.NoError(t, err, "no other tab's recording is touched")
	requireListsMatchTheDisk(t, second)

	// A close of a tab whose recording runs stops it first.
	s := second.session("tab-running", "")
	running := startRecording(t, second, s, userActor)
	appendRecordingFrame(second.m.recorder, running, frameOf(100, 3))
	second.m.CloseSession(s.UserID(), "tab-running")
	assert.False(t, isRunning(second.m.recorder, running))
	assert.Zero(t, holdCount(second.m))
	_, err = os.Stat(running.dir)
	require.ErrorIs(t, err, os.ErrNotExist)
	requireListsMatchTheDisk(t, second)
}

func TestRecordingTheShutdownStopsEveryRecording(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	rec := startRecording(t, f, f.session("tab-shutdown", ""), userActor)
	appendRecordingFrame(f.m.recorder, rec, frameOf(100, 1))
	f.m.Shutdown(5 * time.Second)
	assert.False(t, isRunning(f.m.recorder, rec))
	assert.Zero(t, holdCount(f.m))
	raw, err := os.ReadFile(filepath.Join(rec.dir, recordingMetaFile))
	require.NoError(t, err)
	var meta mediarecord.Meta
	require.NoError(t, json.Unmarshal(raw, &meta))
	assert.Positive(t, meta.EndUnixMs, "the stop wrote the end")
}

func TestRecordingStartSweepRemovesOnlyTheDirectoriesOfTabsWithNoRow(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	var dirs []string
	for _, kind := range TabDirKinds {
		for _, tab := range []string{"tab-live", "tab-dead"} {
			dir, err := TabDir(dataDir, kind, tab)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "x"), 0o700))
			dirs = append(dirs, dir)
		}
		// A name that TabDir never makes stays.
		require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "browser", string(kind), "not a tab"), 0o700))
	}
	live := func(context.Context) (map[string]struct{}, error) {
		return map[string]struct{}{"tab-live": {}}, nil
	}
	newManagerAt(t, dataDir, nil, live)
	for _, dir := range dirs {
		_, err := os.Stat(dir)
		if filepath.Base(dir) == "tab-live" {
			require.NoError(t, err, dir)
		} else {
			require.ErrorIs(t, err, os.ErrNotExist, dir)
		}
	}
	for _, kind := range TabDirKinds {
		_, err := os.Stat(filepath.Join(dataDir, "browser", string(kind), "not a tab"))
		require.NoError(t, err)
	}

	// A failure to list the live tabs removes nothing.
	failing := func(context.Context) (map[string]struct{}, error) { return nil, errors.New("database closed") }
	dir, err := TabDir(dataDir, TabDirKinds[0], "tab-unknown")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	newManagerAt(t, dataDir, nil, failing)
	_, err = os.Stat(dir)
	require.NoError(t, err)
}

func TestRecordingNeedsADataDirectory(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil, func(cfg *ManagerConfig) { cfg.Locate.DataDir = "" })
	<-f.m.sweepDone
	s := f.session("tab-no-data", "")
	err := f.m.recorder.start(s, userActor)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "no data directory")
	assert.Nil(t, s.currentRecording())
	assert.Zero(t, holdCount(f.m), "a refused start holds nothing")
	assert.Empty(t, s.Recordings().GetRecordings())
}

func TestRecordingStartOfAClosedSessionIsRefused(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-closed", "")
	f.m.CloseSession(s.UserID(), "tab-closed")
	require.ErrorIs(t, f.m.recorder.start(s, userActor), errSessionClosed)
	assert.Zero(t, holdCount(f.m))
	_, err := os.Stat(filepath.Join(f.dataDir(), "recordings", "browser", "tab-closed"))
	assert.ErrorIs(t, err, os.ErrNotExist, "a refused start creates no directory")
}

func TestRecordingStopsBeforeWritingAFrameAboveTheReadCap(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-huge", "")
	rec := startRecording(t, f, s, userActor)
	appendRecordingFrame(f.m.recorder, rec, frameOf(10, 1))
	appendRecordingFrame(f.m.recorder, rec, frameOf(maxRecordingReadBytes-1, 2))
	appendRecordingFrame(f.m.recorder, rec, frameOf(10, 3))

	assert.False(t, isRunning(f.m.recorder, rec))
	assert.Contains(t, s.State().GetStatusMessage(), "too large to read")
	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, resp.GetStills(), 1)
	assert.Equal(t, frameOf(10, 1), resp.GetStills()[0].GetImage())
	assert.True(t, resp.GetStillsEnd())
	requireListsMatchTheDisk(t, f)
}

// A recording takes the frames of the page that the screencast shows: a
// frame of another page, such as a new page before the debounce moved the
// screencast to it, is acknowledged and dropped.
func TestRecordingTakesOnlyTheFramesOfThePageThatTheScreencastShows(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-record-pages", "")
	f.open(s)
	<-f.m.sweepDone
	rec := startRecording(t, f, s, userActor)
	s.updateScreencast()
	require.Equal(t, 1, f.server.called("Page.startScreencast"))
	debounce := clock.Trap().AfterFunc("browser", "screencast")
	defer debounce.Close()
	opened := make(chan error, 1)
	go func() {
		opened <- s.pageAction(ctx, &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW})
	}()
	debounce.MustWait(ctx).MustRelease(ctx)
	require.NoError(t, <-opened)
	p1, p2 := pageOf(t, s, "p1"), pageOf(t, s, "p2")
	acks := func(p *Page) int {
		n := 0
		for _, call := range f.server.callLog("Page.screencastFrameAck") {
			if call.sessionID == p.sessionID {
				n++
			}
		}
		return n
	}

	// A page handles its events in order, so once the second frame is
	// acknowledged, the first one is handled whole.
	f.server.emit(p2.sessionID, "Page.screencastFrame", map[string]any{"data": frameOf(16, 1), "sessionId": 1})
	f.server.emit(p2.sessionID, "Page.screencastFrame", map[string]any{"data": frameOf(16, 2), "sessionId": 2})
	eventually(t, "both frames of the new page acknowledged", func() bool { return acks(p2) == 2 })
	assert.Zero(t, frameCount(f.m.recorder, rec), "a frame of a page that the screencast does not show is dropped")

	f.server.emit(p1.sessionID, "Page.screencastFrame", map[string]any{"data": frameOf(16, 3), "sessionId": 3})
	eventually(t, "the shown page's frame", func() bool { return frameCount(f.m.recorder, rec) == 1 })

	clock.Advance(screencastDebounce).MustWait(ctx)
	eventually(t, "the screencast to move", func() bool { return f.server.called("Page.startScreencast") == 2 })
	f.server.emit(p2.sessionID, "Page.screencastFrame", map[string]any{"data": frameOf(16, 4), "sessionId": 4})
	eventually(t, "the new page's frame", func() bool { return frameCount(f.m.recorder, rec) == 2 })
}

func TestReadRecordingFrame(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	first := newManagerAt(t, dataDir, nil, nil)
	s1 := first.session("tab-rec-frame", "")
	rec := startRecording(t, first, s1, userActor)
	appendRecordingFrame(first.m.recorder, rec, frameOf(32, 1))
	appendRecordingFrame(first.m.recorder, rec, frameOf(32, 2))
	first.m.Shutdown(5 * time.Second)

	// A later Worker reads the recording while no browser runs.
	second := newManagerAt(t, dataDir, nil, func(context.Context) (map[string]struct{}, error) {
		return map[string]struct{}{"tab-rec-frame": {}}, nil
	})
	s2 := second.session("tab-rec-frame", "")
	frame, err := s2.ReadRecordingFrame(t.Context(), stillAtIndex(rec.id, 1))
	require.NoError(t, err)
	assert.Equal(t, int32(1), frame.GetIndex())
	assert.Equal(t, frameOf(32, 2), frame.GetImage())

	var notFound *NotFoundError
	_, err = s2.ReadRecordingFrame(t.Context(), stillAtIndex(rec.id, 2))
	require.ErrorAs(t, err, &notFound)
	_, err = s2.ReadRecordingFrame(t.Context(), stillAtIndex("rec-missing", 0))
	require.ErrorAs(t, err, &notFound)
	var argErr *ArgumentError
	_, err = s2.ReadRecordingFrame(t.Context(), stillAtIndex("../bad", 0))
	require.ErrorAs(t, err, &argErr)
	assert.Zero(t, second.server.called("Target.createBrowserContext"), "a read of a recording starts no browser")
}

func TestReadRecordingChunkAndExtractClipValidation(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newManagerAt(t, t.TempDir(), clock, nil)
	s := f.session("tab-rec-seek", "")
	rec := startRecording(t, f, s, userActor)

	for i := range 10 {
		if i > 0 {
			clock.Advance(100 * time.Millisecond)
		}
		appendRecordingFrame(f.m.recorder, rec, frameOf(32, byte(i+1)))
	}
	require.NoError(t, f.m.recorder.stop(s, userActor))

	// 1. An MJPEG recording has no video bytes, and it gives the time of each picture.
	page, err := s.ReadRecording(t.Context(), &leapmuxv1.MediaRecordingRead{
		RecordingId:     rec.id,
		IncludeTimeline: true,
		Range:           &leapmuxv1.MediaRecordingRead_Video{Video: &leapmuxv1.MediaRecordingVideoRange{}},
	})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG, page.GetFormat())
	assert.Zero(t, page.GetVideoBytes())
	assert.Empty(t, page.GetMp4Bytes())
	require.Len(t, page.GetStillOffsetsMs(), 10)
	assert.Equal(t, int64(600), page.GetStillOffsetsMs()[6])

	// 2. ExtractRecordingClip explicitly fails on MJPEG with RefusedError (FailedPrecondition).
	var refErr *RefusedError
	_, _, err = s.ExtractRecordingClip(rec.id, 0, 500, 10<<20)
	require.ErrorAs(t, err, &refErr)
	assert.Contains(t, err.Error(), "no fMP4 video track")

	// 3. A time before the start, and a request for no picture, are invalid.
	var argErr *ArgumentError
	_, err = s.ReadRecording(t.Context(), decodeFrom(rec.id, -1))
	require.ErrorAs(t, err, &argErr)
	_, err = s.ReadRecordingFrame(t.Context(), pictureAtTime(rec.id, -1))
	require.ErrorAs(t, err, &argErr)
	_, err = s.ReadRecordingFrame(t.Context(), &leapmuxv1.MediaRecordingFrameQuery{RecordingId: rec.id})
	require.ErrorAs(t, err, &argErr)
}

func TestRecordingQueueKeepsFramesInOrderAndUsesCaptureTime(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	clock.Set(time.UnixMilli(1_000_000))
	f := newSessionFixture(t, clock)
	s := f.session("tab-queued-motion", "")
	rec := startRecording(t, f, s, userActor)
	// Queue several frames while the writer is stalled. Read only after
	// releasing it so the capture clock differs from the write clock.
	release := holdWrites(t, rec)
	var acknowledged []int
	for i := range 5 {
		rec.enqueue(recordingFrame{jpeg: frameOf(5<<20, byte(i+1)), capturedUnixMs: clock.Now().UnixMilli()}, func() { acknowledged = append(acknowledged, i) })
		clock.Advance(time.Millisecond).MustWait(t.Context())
	}
	assert.Equal(t, []int{0, 1, 2}, acknowledged, "a full queue tells Chromium to wait, and takes each frame")
	release()
	require.NoError(t, f.m.recorder.stop(s, userActor))
	assert.Equal(t, []int{0, 1, 2, 3, 4}, acknowledged)
	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{0, 1, 2, 3, 4}, resp.GetStillOffsetsMs())
}

// holdWrites makes the writes of rec wait until release runs, as a slow disk does.
func holdWrites(t *testing.T, rec *recording) (release func()) {
	t.Helper()
	started, held := make(chan struct{}), make(chan struct{})
	rec.writes.Push(0, func() { close(started); <-held }, nil)
	<-started
	release = sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	return release
}

func TestRecordingThatStoppedReleasesTheScreencast(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil, withQuota(1_000))
	<-f.m.sweepDone
	s := f.session("tab-full-queue", "")
	rec := startRecording(t, f, s, userActor)
	release := holdWrites(t, rec)
	acknowledged := 0
	acknowledge := func() { acknowledged++ }
	for i := range 5 {
		rec.enqueue(recordingFrame{jpeg: frameOf(6<<20, byte(i+1)), capturedUnixMs: int64(i)}, acknowledge)
	}
	require.Equal(t, 2, acknowledged)
	// The first frame passes the quota, so the recording stops with frames in its queue.
	release()
	rec.writes.Wait()
	require.False(t, isRunning(f.m.recorder, rec))
	assert.Equal(t, 5, acknowledged, "the viewers need the screencast after the recording")
	rec.enqueue(recordingFrame{jpeg: frameOf(6<<20, 9)}, acknowledge)
	assert.Equal(t, 6, acknowledged, "a late frame waits for nobody")
}

// gatedRecordingEncoder holds each encode until its gate closes.
type gatedRecordingEncoder struct {
	recordingBoundaryEncoder
	gate chan struct{}
}

func (e *gatedRecordingEncoder) Encode(data []byte, offset int64, force bool) (mediarecord.FMP4Sample, []byte, error) {
	<-e.gate
	return e.recordingBoundaryEncoder.Encode(data, offset, force)
}

func TestRecordingStalledEncoderDelaysNoOtherEventOfThePage(t *testing.T) {
	t.Parallel()
	encoder := &gatedRecordingEncoder{gate: make(chan struct{})}
	release := sync.OnceFunc(func() { close(encoder.gate) })
	defer release()
	l := newLiveFixture(t, nil, "tab-stalled-recording")
	l.encoder.recording = encoder
	require.NoError(t, l.m.recorder.start(l.s, userActor))
	l.s.updateScreencast()
	for i := range 5 {
		emitFrame(l.sessionFixture, l.p, i+1, string(frameOf(5<<20, byte(i+1))))
	}
	l.server.emit(l.p.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "now"})
	eventuallyWithin(t, 5*time.Second, "the dialog while the recording waits for its encoder", func() bool { return l.p.Dialog() != nil })
	assert.Less(t, l.server.called("Page.screencastFrameAck"), 5, "Chromium must wait for the recording")
	release()
	eventuallyWithin(t, 5*time.Second, "the held acknowledgements", func() bool { return l.server.called("Page.screencastFrameAck") == 5 })
	eventually(t, "every frame in the recording", func() bool { return frameCount(l.m.recorder, l.s.currentRecording()) == 5 })
}

func TestRecordingBesideAViewerOfAStaticPageGetsItsPicture(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-static-recording", "")
	f.open(s)
	// The viewer and the recording want the same screencast.
	require.NoError(t, s.setViewport(t.Context(), &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 1}))
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	s.updateScreencast()
	p := pageOf(t, s, "p1")
	emitFrame(f, p, 1, "static")
	nextFrame(t, v)
	starts := casts.startCount()

	_, err := s.record(t.Context(), userActor, &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START})
	require.NoError(t, err)
	assert.Equal(t, starts+1, casts.startCount(), "a new screencast sends the picture of a static page")
	emitFrame(f, p, 2, "static")
	rec := s.currentRecording()
	require.NotNil(t, rec)
	eventually(t, "the picture in the recording", func() bool { return frameCount(f.m.recorder, rec) == 1 })
}

func TestRecordingForcesAKeyframeForEachFragment(t *testing.T) {
	t.Parallel()
	store := mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir()})
	r := &recorder{store: store}
	active, err := store.Start(mediarecord.StartOptions{TabID: "keyframes", Kind: mediarecord.BrowserKind, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	defer store.Stop(active, "")
	// This encoder gives a keyframe only on request.
	encoder := &recordingBoundaryEncoder{}
	rec := &recording{rec: active, enc: encoder, writes: mediarecord.NewWriteQueue()}
	defer rec.writes.Discard(nil)
	for offset := int64(0); offset <= 12_000; offset += 300 {
		r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs() + offset, jpeg: frameOf(2_000, 1)})
	}
	assert.Equal(t, []int64{0, 2_100, 4_200, 6_300, 8_400, 10_200}, encoder.forced, "a still at 10200 ms also gives a keyframe")
	clip, err := store.ExtractClip(mediarecord.BrowserKind, "keyframes", active.ID(), 7_000, 8_000, 0)
	require.NoError(t, err)
	full, err := store.ExtractClip(mediarecord.BrowserKind, "keyframes", active.ID(), 0, 8_000, 0)
	require.NoError(t, err)
	assert.Less(t, len(clip), len(full)/2, "a clip needs no earlier fragment")
}

type recordingBoundaryEncoder struct {
	forced []int64
	// during runs inside the next Encode.
	during func()
}

func (e *recordingBoundaryEncoder) Encode(data []byte, offset int64, force bool) (mediarecord.FMP4Sample, []byte, error) {
	if force {
		e.forced = append(e.forced, offset)
	}
	if e.during != nil {
		e.during()
	}
	return mediarecord.FMP4Sample{
		OffsetMs: offset, Keyframe: force, Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264,
		EncodedWidth: 16, EncodedHeight: 16, CodecConfig: []byte{1, 66, 0, 10, 255, 225, 0, 4, 103, 66, 0, 10, 1, 0, 2, 104, 1}, Data: data,
	}, data, nil
}

func (*recordingBoundaryEncoder) Close() error { return nil }

// endingRecordingEncoder fails from the picture failsAt on, as the encoder of a companion
// that ended.
type endingRecordingEncoder struct {
	recordingBoundaryEncoder
	failsAt int
	closed  int
}

func (e *endingRecordingEncoder) Encode(data []byte, offset int64, force bool) (mediarecord.FMP4Sample, []byte, error) {
	if e.failsAt--; e.failsAt < 0 {
		return mediarecord.FMP4Sample{}, nil, errors.New("computer companion is not connected")
	}
	return e.recordingBoundaryEncoder.Encode(data, offset, force)
}

func (e *endingRecordingEncoder) Close() error {
	e.closed++
	return nil
}

func TestARecordingEndsWithItsReasonWhenItsEncoderEnds(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSessionFixture(t, clock)
	<-f.m.sweepDone
	encoder := &endingRecordingEncoder{failsAt: 2}
	f.m.SetTranscoder(&fakeLiveEncoder{recording: encoder})
	s := f.session("tab-encoder-ended", "")
	rec := startRecording(t, f, s, userActor)
	acknowledged := 0
	release := holdWrites(t, rec)
	for i := range 4 {
		rec.enqueue(recordingFrame{jpeg: frameOf(100, byte(i)), capturedUnixMs: clock.Now().UnixMilli()}, func() { acknowledged++ })
		clock.Advance(time.Millisecond).MustWait(t.Context())
	}
	release()
	rec.writes.Wait()
	assert.False(t, isRunning(f.m.recorder, rec))
	assert.Nil(t, s.currentRecording())
	assert.Equal(t, 2, frameCount(f.m.recorder, rec), "the pictures before the end stay")
	assert.Equal(t, 4, acknowledged, "the viewers still use the screencast")
	assert.Equal(t, 1, encoder.closed)
	assert.Equal(t, "The recording stopped because LeapMux Computer Use ended or could not encode a frame.", s.State().GetStatusMessage())
}

func TestRecordingActionBoundaryFollowsCaptureTime(t *testing.T) {
	t.Parallel()
	store := mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir()})
	r := &recorder{store: store}
	active, err := store.Start(mediarecord.StartOptions{TabID: "boundary", Kind: mediarecord.BrowserKind, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	defer store.Stop(active, "")
	encoder := &recordingBoundaryEncoder{}
	rec := &recording{rec: active, enc: encoder, writes: mediarecord.NewWriteQueue()}
	defer rec.writes.Discard(nil)
	appendAt := func(offset int64) {
		r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs() + offset, jpeg: []byte{1, 2, 3}})
	}
	appendAt(0)
	// Actions can finish in the opposite order from their timestamps.
	for _, at := range []int64{40, 20} {
		r.recordAction(rec, &leapmuxv1.BrowserActivityEntry{Verb: "click", TimeUnixMs: active.StartUnixMs() + at})
	}
	// The writer still has a frame that predates both actions.
	for _, at := range []int64{10, 20, 30, 45, 50} {
		appendAt(at)
	}
	assert.Equal(t, []int64{0, 20, 45}, encoder.forced)
}

func TestABurstOfActionsForcesOneStill(t *testing.T) {
	t.Parallel()
	store := mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir()})
	r := &recorder{store: store}
	active, err := store.Start(mediarecord.StartOptions{TabID: "burst", Kind: mediarecord.BrowserKind, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	defer store.Stop(active, "")
	encoder := &recordingBoundaryEncoder{}
	rec := &recording{rec: active, enc: encoder, writes: mediarecord.NewWriteQueue()}
	defer rec.writes.Discard(nil)
	act := func(at int64) {
		r.recordAction(rec, &leapmuxv1.BrowserActivityEntry{Verb: "click", TimeUnixMs: active.StartUnixMs() + at})
	}
	appendAt := func(offset int64) {
		r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs() + offset, jpeg: []byte{1, 2, 3}})
	}
	appendAt(0)
	for at := range int64(20) {
		act(10 + at)
	}
	for _, at := range []int64{30, 31, 32} {
		appendAt(at)
	}
	assert.Equal(t, []int64{0, 30}, encoder.forced, "one picture shows the effect of each action")
	assert.Equal(t, int32(2), store.List(mediarecord.BrowserKind, "burst")[0].GetStillCount())

	// An action that ends during the encode happened before the picture, but the
	// recording learns of it later. The next picture shows it.
	act(35)
	encoder.during = func() {
		encoder.during = nil
		act(36)
	}
	for _, at := range []int64{40, 41, 42} {
		appendAt(at)
	}
	assert.Equal(t, []int64{0, 30, 40, 41}, encoder.forced)
}

// The store holds its lock while another recording writes to a slow disk.
func TestARecordingBeginsAfterItsStartWaitedForTheDisk(t *testing.T) {
	t.Parallel()
	writing, held := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	defer release()
	began := sync.OnceFunc(func() { close(writing) })
	clock := quartz.NewMock(t)
	f := newSessionFixture(t, clock, func(cfg *ManagerConfig) {
		cfg.Recorder = mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir(), Clock: clock, Sync: func(file *os.File) error {
			began()
			<-held
			return file.Sync()
		}})
	})
	<-f.m.sweepDone
	s := f.session("tab-start", "")
	store := f.m.recorder.store
	other, err := store.Start(mediarecord.StartOptions{TabID: "other", Kind: mediarecord.BrowserKind})
	require.NoError(t, err)
	go store.AppendMJPEGFrame(other, frameOf(100, 1), clock.Now().UnixMilli())
	testutil.Receive(t, writing, "the write of the other recording")
	started := make(chan error, 1)
	go func() { started <- f.m.recorder.start(s, userActor) }()
	select {
	case err := <-started:
		t.Fatalf("the start does not wait for the disk: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	clock.Advance(time.Millisecond)
	release()
	require.NoError(t, testutil.Receive(t, started, "the start"))
	assert.Equal(t, clock.Now().UnixMilli(), s.currentRecording().rec.StartUnixMs())
}

// An action waits for its entry, and the store holds its lock during each write.
func TestAnActionInARecordingWaitsForNoWriteOfThePictures(t *testing.T) {
	t.Parallel()
	writing, held := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	defer release()
	began := sync.OnceFunc(func() { close(writing) })
	store := mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir(), Sync: func(f *os.File) error {
		began()
		<-held
		return f.Sync()
	}})
	r := &recorder{store: store}
	active, err := store.Start(mediarecord.StartOptions{TabID: "busy", Kind: mediarecord.BrowserKind, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	rec := &recording{rec: active, enc: &recordingBoundaryEncoder{}, writes: mediarecord.NewWriteQueue()}
	rec.writes.Push(1, func() { r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs(), jpeg: []byte{1}}) }, nil)
	testutil.Receive(t, writing, "the write of the picture")
	acted := make(chan struct{})
	go func() {
		defer close(acted)
		r.recordAction(rec, &leapmuxv1.BrowserActivityEntry{Verb: "click", TimeUnixMs: active.StartUnixMs() + 10})
	}()
	testutil.Receive(t, acted, "the entry of the action while the disk is busy")
	rec.writes.Discard(func() { store.Stop(active, "") })
	release()
	rec.writes.Wait()
	page, err := store.ReadRecording(t.Context(), mediarecord.BrowserKind, "busy", &leapmuxv1.MediaRecordingRead{
		RecordingId: active.ID(), IncludeTimeline: true, Range: &leapmuxv1.MediaRecordingRead_Stills{Stills: &leapmuxv1.MediaRecordingStillRange{Limit: 1}},
	})
	require.NoError(t, err)
	require.Len(t, page.GetTimeline(), 1, "the end of a recording drops no entry of an action that ran")
	assert.Equal(t, "click", page.GetTimeline()[0].GetLabel())
}

func TestAnActionStillThatWasNotStoredComesWithTheNextPicture(t *testing.T) {
	t.Parallel()
	store := mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir()})
	r := &recorder{store: store}
	active, err := store.Start(mediarecord.StartOptions{TabID: "retry", Kind: mediarecord.BrowserKind, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	defer store.Stop(active, "")
	encoder := &recordingBoundaryEncoder{}
	rec := &recording{rec: active, enc: encoder, writes: mediarecord.NewWriteQueue()}
	defer rec.writes.Discard(nil)
	r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs(), jpeg: []byte{1}})
	r.recordAction(rec, &leapmuxv1.BrowserActivityEntry{Verb: "click", TimeUnixMs: active.StartUnixMs() + 10})
	r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs() + 20, jpeg: make([]byte, mediarecord.MaxStillReadBytes)})
	r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs() + 30, jpeg: []byte{2}})
	r.append(rec, recordingFrame{capturedUnixMs: active.StartUnixMs() + 40, jpeg: []byte{3}})
	assert.Equal(t, []int64{0, 20, 30}, encoder.forced)
	assert.Equal(t, int32(2), store.List(mediarecord.BrowserKind, "retry")[0].GetStillCount())
}

// The race detector finds an access to the recording of a session outside its lock.
func TestAStopBesideTheEndOfARecordingIsSafe(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-stop-race", "")
	for range 50 {
		rec := startRecording(t, f, s, userActor)
		var wg sync.WaitGroup
		wg.Go(func() { f.m.recorder.store.Stop(rec.rec, "the quota is full") })
		wg.Go(func() { f.m.recorder.stopSession(s) })
		wg.Go(func() {
			for range 20 {
				var refused *RefusedError
				if err := f.m.recorder.stop(s, userActor); err != nil {
					assert.ErrorAs(t, err, &refused)
				}
			}
		})
		wg.Wait()
		eventually(t, "the end of the recording", func() bool { return s.currentRecording() == nil })
	}
}

// failingDecoder is a companion that answers no decode.
type failingDecoder struct{ err error }

func (failingDecoder) Available() bool { return true }

func (d failingDecoder) DecodeFrames(context.Context, string, int64, int32, int32) ([]mediarecord.DecodedFrame, error) {
	return nil, d.err
}

func TestExtractRecordingClipGivesTheStartOfTheRecording(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-clip", "")
	f.m.SetTranscoder(&fakeLiveEncoder{recording: &recordingBoundaryEncoder{}})
	rec := startRecording(t, f, s, userActor)
	begin := rec.rec.StartUnixMs()
	for offset := int64(0); offset <= 1_000; offset += 100 {
		f.m.recorder.append(rec, recordingFrame{capturedUnixMs: begin + offset, jpeg: frameOf(100, 1)})
	}
	require.NoError(t, f.m.recorder.stop(s, userActor))
	clip, start, err := s.ExtractRecordingClip(rec.id, 300, 700, mediarecord.MaxClipBytes)
	require.NoError(t, err)
	assert.NotEmpty(t, clip)
	assert.Equal(t, begin, start)
	_, _, err = s.ExtractRecordingClip("absent", 0, 100, mediarecord.MaxClipBytes)
	assert.ErrorAs(t, err, new(*NotFoundError))
}

func TestAFailedDecodeKeepsTheKindOfItsError(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-decode-error", "")
	f.m.SetTranscoder(&fakeLiveEncoder{recording: &recordingBoundaryEncoder{}})
	rec := startRecording(t, f, s, userActor)
	// The still is at 0 ms, so a request for 7 ms needs the decoder.
	f.m.recorder.append(rec, recordingFrame{jpeg: frameOf(100, 1), capturedUnixMs: rec.rec.StartUnixMs()})
	require.NoError(t, f.m.recorder.stop(s, userActor))
	for _, tc := range []struct {
		name string
		err  error
		want any
	}{
		{"no companion", &mediarecord.UnavailableError{Message: "gone"}, new(*UnavailableError)},
		{"no picture", &mediarecord.NotFoundError{Message: "none"}, new(*NotFoundError)},
		{"a bad request", &mediarecord.ArgumentError{Message: "bad"}, new(*ArgumentError)},
		{"a refusal", &mediarecord.FailedPreconditionError{Message: "no"}, new(*RefusedError)},
		{"a wrapped refusal", fmt.Errorf("decode: %w", &mediarecord.FailedPreconditionError{Message: "no"}), new(*RefusedError)},
	} {
		f.m.recorder.store.SetCompanionDecoder(failingDecoder{err: tc.err})
		_, err := s.ReadRecording(t.Context(), decodeFrom(rec.id, 0))
		assert.ErrorAs(t, err, tc.want, "%s: a page", tc.name)
		_, err = s.ReadRecordingFrame(t.Context(), pictureAtTime(rec.id, 7))
		assert.ErrorAs(t, err, tc.want, "%s: one picture", tc.name)
	}
	f.m.recorder.store.SetCompanionDecoder(failingDecoder{err: context.DeadlineExceeded})
	_, err := s.ReadRecording(t.Context(), decodeFrom(rec.id, 0))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
