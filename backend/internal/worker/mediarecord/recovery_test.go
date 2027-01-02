package mediarecord

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// writeFrames writes frames.bin with one frame of each payload, at the times given, and
// returns the offset of each frame.
func writeFrames(t *testing.T, dir string, times []int64, payloads ...[]byte) []int64 {
	t.Helper()
	var raw []byte
	var offsets []int64
	for i, payload := range payloads {
		offsets = append(offsets, int64(len(raw)))
		raw = binary.BigEndian.AppendUint64(raw, uint64(times[i]))
		raw = binary.BigEndian.AppendUint32(raw, uint32(len(payload)))
		raw = append(raw, payload...)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, framesFileName), raw, 0o600))
	return offsets
}

func readFrames(t *testing.T, store *Recorder, tabID, id string, from uint32) (*leapmuxv1.MediaRecordingPage, error) {
	t.Helper()
	return store.ReadRecording(t.Context(), BrowserKind, tabID, withTimeline(stillsFrom(id, from, 0)))
}

func TestBeginSetsTheStartOfARecordingAlsoAfterARestart(t *testing.T) {
	t.Parallel()
	clock, root := testutil.NewQuartzMock(t), t.TempDir()
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab"})
	require.NoError(t, err)
	clock.Advance(2 * time.Second)
	store.Begin(rec)
	begun := clock.Now().UnixMilli()
	store.AppendMJPEGFrame(rec, frameOf(10, 1), begun+100)
	clock.Advance(time.Second)
	store.Stop(rec, "")
	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	for name, r := range map[string]*Recorder{"before the restart": store, "after the restart": reopened} {
		recordings := r.List(BrowserKind, "tab")
		require.Len(t, recordings, 1, name)
		assert.Equal(t, begun, recordings[0].GetStartUnixMs(), name)
		assert.Equal(t, begun+1000, recordings[0].GetEndUnixMs(), name)
		page, err := readFrames(t, r, "tab", rec.id, 0)
		require.NoError(t, err, name)
		assert.Equal(t, int64(100), page.GetStills()[0].GetOffsetMs(), name)
	}
}

func TestARestartLoadsTheRecordingsOnDisk(t *testing.T) {
	t.Parallel()
	first := newQuotaFixture(t, DefaultQuotaBytes)
	userRec := first.recording("tab-user", byUser, 0, false)
	first.appendFrame(userRec, frameOf(1000, 1))
	agentRec := first.recording("tab-agent", "agent", 0, false)
	first.appendFrame(agentRec, frameOf(1000, 2))
	lostRec := first.recording("tab-lost", "agent-lost", 0, false)
	first.appendFrame(lostRec, frameOf(1000, 3))
	first.StopAll(BrowserKind)
	// A recording whose meta.json is gone counts as the user's.
	require.NoError(t, os.Remove(filepath.Join(lostRec.dir, metaFileName)))
	// A crash left the user's recording with a torn last frame.
	torn, err := os.OpenFile(filepath.Join(userRec.dir, framesFileName), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = torn.Write([]byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0xff})
	require.NoError(t, err)
	require.NoError(t, torn.Close())

	second := quotaFixtureAt(t, first.rootDir, DefaultQuotaBytes)
	second.Load(t.Context())
	assertQuotaMatchesTheDisk(t, second.Recorder)
	loadedUser := second.RecordingByID(BrowserKind, "tab-user", userRec.id)
	loadedAgent := second.RecordingByID(BrowserKind, "tab-agent", agentRec.id)
	loadedLost := second.RecordingByID(BrowserKind, "tab-lost", lostRec.id)
	require.NotNil(t, loadedUser)
	require.NotNil(t, loadedAgent)
	require.NotNil(t, loadedLost)
	assert.True(t, loadedUser.byUser)
	assert.False(t, loadedAgent.byUser)
	assert.True(t, loadedLost.byUser, "a recording with no meta.json counts as the user's")
	assert.Len(t, loadedUser.offsets, 1, "the torn frame is cut off")

	// An agent's frame that needs room evicts only the agents' recordings.
	second.setQuota(second.totalBytes() + 500)
	agentNew := second.recording("tab-agent-new", "agent", 0, false)
	second.appendFrame(agentNew, frameOf(1000, 4))
	assert.True(t, second.IsRunning(agentNew))
	assert.True(t, second.gone(loadedAgent))
	assert.True(t, second.kept(loadedUser))
	assert.True(t, second.kept(loadedLost))
	assertQuotaMatchesTheDisk(t, second.Recorder)

	resp, err := readFrames(t, second.Recorder, "tab-user", userRec.id, 0)
	require.NoError(t, err)
	require.Len(t, resp.Stills, 1)
	assert.Equal(t, frameOf(1000, 1), resp.Stills[0].GetImage())
}

func TestASecondLoadCountsNoRecordingTwice(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, format := range testFormats {
		store := NewRecorder(Config{RootDir: root})
		store.Stop(format.record(t, store, "tab"), "")
	}
	reopened := NewRecorder(Config{RootDir: root})
	for range 2 {
		reopened.Load(t.Context())
		assert.Len(t, reopened.List(BrowserKind, "tab"), 2)
		assertQuotaMatchesTheDisk(t, reopened)
	}
}

// The start's load reads each recording that a crash or a damaged file left
// behind, and skips each directory that no recording made.
func TestALoadReadsWhatADamagedRecordingLeft(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	recDir := func(tab, id string) string {
		dir := filepath.Join(root, string(BrowserKind), tab, id)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		return dir
	}
	agentMeta := func(dir string, start, end int64) {
		raw, err := json.Marshal(Meta{Starter: starterAgent, AgentTabID: "agent-tab", StartUnixMs: start, EndUnixMs: end})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, metaFileName), raw, 0o600))
	}

	garbled := recDir("tab-a", "garbledmeta00001")
	require.NoError(t, os.WriteFile(filepath.Join(garbled, metaFileName), []byte("not json"), 0o600))
	writeFrames(t, garbled, []int64{1000}, frameOf(5, 1))
	// With no readable meta.json, the directory's time is the start.
	require.NoError(t, os.Chtimes(garbled, time.UnixMilli(500), time.UnixMilli(500)))
	stranger := recDir("tab-a", "unknownstarter01")
	strangerMeta := `{"starter":"robot","agent_tab_id":"agent-tab","start_unix_ms":5}`
	require.NoError(t, os.WriteFile(filepath.Join(stranger, metaFileName), []byte(strangerMeta), 0o600))
	require.NoError(t, os.Chtimes(stranger, time.UnixMilli(800), time.UnixMilli(800)))
	noFrames := recDir("tab-a", "noframes00000001")
	agentMeta(noFrames, 7000, 0)
	crashed := recDir("tab-b", "crashed000000001")
	agentMeta(crashed, 100, 0)
	offsets := writeFrames(t, crashed, []int64{150, 250}, frameOf(4, 1), frameOf(6, 2))
	finished := recDir("tab-b", "finished00000001")
	agentMeta(finished, 100, 900)
	writeFrames(t, finished, []int64{150, 250}, frameOf(4, 3), frameOf(6, 4))
	// Directories that no recording made: a name that is no tab id, a name that
	// is no recording id, and a file where a recording's directory would be.
	require.NoError(t, os.MkdirAll(filepath.Join(root, string(BrowserKind), "not a tab", "abcdefghijklmnop"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, string(BrowserKind), "tab-a", "not an id"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, string(BrowserKind), "tab-a", "stray-file"), nil, 0o600))

	store := NewRecorder(Config{RootDir: root})
	store.Load(t.Context())
	assertQuotaMatchesTheDisk(t, store)
	assert.Len(t, store.recordings[recordingTab{BrowserKind, "tab-a"}], 3, "only the three recordings of tab-a")
	assert.Len(t, store.recordings[recordingTab{BrowserKind, "tab-b"}], 2)
	assert.NotContains(t, store.recordings, recordingTab{BrowserKind, "not a tab"})

	g := store.RecordingByID(BrowserKind, "tab-a", "garbledmeta00001")
	require.NotNil(t, g)
	assert.True(t, g.byUser, "a meta.json that does not parse counts as the user's")
	assert.Equal(t, int64(len("not json")), g.metaBytes, "a damaged meta.json still takes room")
	assert.Len(t, g.offsets, 1)
	assert.Equal(t, int64(500), g.StartUnixMs(), "the start is the directory's time")
	assert.Equal(t, int64(1000), g.end, "the end is the time of the last frame")

	u := store.RecordingByID(BrowserKind, "tab-a", "unknownstarter01")
	require.NotNil(t, u)
	assert.True(t, u.byUser, "an unknown starter counts as the user's")
	assert.Empty(t, u.agentTabID, "nothing of a meta.json with an unknown starter is read")
	assert.Equal(t, int64(800), u.StartUnixMs(), "the start is the directory's time, not the unread meta.json's")
	assert.Equal(t, int64(len(strangerMeta)), u.metaBytes)
	assert.Equal(t, u.StartUnixMs(), u.end, "a recording with no frames ends where it starts")

	n := store.RecordingByID(BrowserKind, "tab-a", "noframes00000001")
	require.NotNil(t, n)
	assert.False(t, n.byUser)
	assert.Equal(t, "agent-tab", n.agentTabID)
	assert.Empty(t, n.offsets)
	assert.Equal(t, int64(7000), n.end, "a recording with no frames file ends where it starts")

	c := store.RecordingByID(BrowserKind, "tab-b", "crashed000000001")
	require.NotNil(t, c)
	assert.Equal(t, offsets, c.offsets)
	assert.Equal(t, int64(250), c.end, "a recording without an end ends with its last frame")

	kept := store.RecordingByID(BrowserKind, "tab-b", "finished00000001")
	require.NotNil(t, kept)
	assert.Equal(t, []int64{0, 16}, kept.offsets)
	assert.Equal(t, int64(900), kept.end, "the end of meta.json wins over the last frame's time")
}

// A frame whose length runs past the end of frames.bin is damaged: the read
// fails instead of sending the bytes after it.
func TestAReadOfADamagedFrameFails(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, DefaultQuotaBytes)
	rec := q.recording("tab-damaged", byUser, 0, false)
	q.appendFrame(rec, frameOf(10, 1))
	q.appendFrame(rec, frameOf(10, 2))
	q.Stop(rec, "")
	frames, err := os.OpenFile(filepath.Join(rec.dir, framesFileName), os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = frames.WriteAt([]byte{0xff, 0xff, 0xff, 0xff}, 8)
	require.NoError(t, err)
	require.NoError(t, frames.Close())

	_, err = readFrames(t, q.Recorder, "tab-damaged", rec.id, 0)
	require.ErrorContains(t, err, "frame 0 of recording is damaged")
	resp, err := readFrames(t, q.Recorder, "tab-damaged", rec.id, 1)
	require.NoError(t, err, "a read past the damaged frame still works")
	require.Len(t, resp.Stills, 1)
	assert.Equal(t, frameOf(10, 2), resp.Stills[0].GetImage())
	assert.Zero(t, q.readersOf(rec), "a failed read releases its recording")
}

func TestAReadRefusesAnOversizedFrameAlreadyOnDisk(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, string(BrowserKind), "tab-huge", "huge")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	writeFrames(t, dir, []int64{5, 6}, frameOf(10, 1), frameOf(MaxStillReadBytes+1, 2))
	store := NewRecorder(Config{RootDir: root})
	store.Load(t.Context())

	first, err := readFrames(t, store, "tab-huge", "huge", 0)
	require.NoError(t, err)
	require.Len(t, first.Stills, 1)
	assert.False(t, first.StillsEnd)

	resp, err := readFrames(t, store, "tab-huge", "huge", 1)
	require.ErrorContains(t, err, "frame 1 of recording is too large")
	assert.Nil(t, resp)
}

func TestAScanOfFramesEndsWithItsContext(t *testing.T) {
	t.Parallel()
	file := virtualFrames{frames: 100, pictureBytes: 20}
	reads := &readCounter{file: file}
	offsets, _, valid, last, err := scanMJPEGFrames(t.Context(), reads, file.size())
	require.NoError(t, err)
	assert.Len(t, offsets, 100)
	assert.Equal(t, file.size(), valid)
	assert.Equal(t, int64(1000+100-1), last)
	assert.Less(t, reads.calls, 5, "100 small frames (~3.2 KiB) need at most a couple of reads")

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, _, _, err = scanMJPEGFrames(canceled, reads, file.size())
	require.ErrorIs(t, err, context.Canceled)
}
