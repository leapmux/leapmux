package browser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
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
)

// newManagerAt runs a manager whose browser is an in-process fake, on a data
// directory that a test gives, so a second manager can start on the first
// one's files.
func newManagerAt(t *testing.T, dataDir string, clock quartz.Clock, live func(context.Context) (map[string]struct{}, error)) *sessionFixture {
	t.Helper()
	if clock == nil {
		clock = quartz.NewReal()
	}
	f := &sessionFixture{t: t, server: newFakeCDPServer(), clock: clock, changes: map[string]int{}}
	f.m = NewManager(ManagerConfig{Locate: LocateConfig{DataDir: dataDir}, Clock: clock, LiveTabIDs: live})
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
	require.NoError(t, f.m.recorder.start(t.Context(), s, actor))
	rec := currentRecording(s)
	require.NotNil(t, rec)
	return rec
}

func currentRecording(s *Session) *recording {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recording
}

// frameOf is a JPEG stand-in of size bytes whose content seed sets.
func frameOf(size int, seed byte) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return b
}

func setQuota(r *recorder, quota int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.quota = quota
}

func isRunning(r *recorder, rec *recording) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return rec.running
}

func sizeOf(r *recorder, rec *recording) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return rec.quotaSize()
}

func frameCount(r *recorder, rec *recording) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(rec.offsets)
}

func indexed(r *recorder, rec *recording) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recordings[rec.tabID][rec.id] == rec
}

func totalOf(r *recorder) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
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

// requireIndexMatchesTheDisk asserts that the quota's total is the sum of
// the files of every recording on disk.
func requireIndexMatchesTheDisk(t *testing.T, f *sessionFixture) {
	t.Helper()
	var onDisk int64
	var seen []string
	root := filepath.Join(f.dataDir(), "browser", "recordings")
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		onDisk += info.Size()
		seen = append(seen, fmt.Sprintf("%s=%d", path, info.Size()))
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, os.ErrNotExist) {
		require.NoError(t, walkErr, "walk the recordings on disk")
	}
	r := f.m.recorder
	r.mu.Lock()
	defer r.mu.Unlock()
	var running int64
	for _, byID := range r.recordings {
		for _, rec := range byID {
			if rec.running {
				// The index of a running recording is written at its stop.
				running += int64(len(rec.offsets)) * indexEntrySize
			}
		}
	}
	assert.Equal(t, onDisk+running, r.total, "the quota's index matches the disk; walk saw %v", seen)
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

	first, second := frameOf(100, 1), frameOf(50, 2)
	f.m.recorder.append(rec, first)
	clock.Advance(1500 * time.Millisecond)
	f.m.recorder.append(rec, second)
	clock.Advance(500 * time.Millisecond)
	require.NoError(t, f.m.recorder.stop(s, agentActor))
	assert.Empty(t, s.State().GetRecordingId(), "the stop clears the state's recording")

	dir := filepath.Join(f.dataDir(), "browser", "recordings", "tab-format", rec.id)
	raw, err := os.ReadFile(filepath.Join(dir, recordingFramesFile))
	require.NoError(t, err)
	require.Len(t, raw, 2*frameHeaderSize+150)
	assert.Equal(t, uint64(start.UnixMilli()), binary.BigEndian.Uint64(raw[0:8]))
	assert.Equal(t, uint32(100), binary.BigEndian.Uint32(raw[8:12]))
	assert.Equal(t, first, raw[12:112])
	assert.Equal(t, uint64(start.Add(1500*time.Millisecond).UnixMilli()), binary.BigEndian.Uint64(raw[112:120]))
	assert.Equal(t, uint32(50), binary.BigEndian.Uint32(raw[120:124]))
	assert.Equal(t, second, raw[124:])

	index, err := os.ReadFile(filepath.Join(dir, recordingIndexFile))
	require.NoError(t, err)
	require.Len(t, index, 2*indexEntrySize)
	assert.Equal(t, uint64(0), binary.BigEndian.Uint64(index[0:8]))
	assert.Equal(t, uint64(112), binary.BigEndian.Uint64(index[8:16]))

	var meta recordingMeta
	metaRaw, err := os.ReadFile(filepath.Join(dir, recordingMetaFile))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(metaRaw, &meta))
	assert.Equal(t, recordingMeta{Starter: starterAgent, AgentTabID: "agent-tab", StartUnixMs: start.UnixMilli(), EndUnixMs: start.Add(2 * time.Second).UnixMilli()}, meta)

	list, err := s.Recordings(t.Context())
	require.NoError(t, err)
	require.Len(t, list.GetRecordings(), 1)
	assert.Equal(t, &leapmuxv1.BrowserRecording{
		RecordingId: rec.id, StartUnixMs: start.UnixMilli(), EndUnixMs: start.Add(2 * time.Second).UnixMilli(),
		FrameCount: 2, Bytes: int64(len(raw) + len(index) + len(metaRaw)),
	}, list.GetRecordings()[0])
	requireIndexMatchesTheDisk(t, f)
}

func TestRecordingSkipsAnUnchangedFrame(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-same", "")
	rec := startRecording(t, f, s, userActor)
	a, b := frameOf(10, 1), frameOf(10, 2)
	for _, frame := range [][]byte{a, a, b, b, a, nil} {
		f.m.recorder.append(rec, frame)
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
	rec := currentRecording(s)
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

	f.m.recorder.append(rec, frameOf(64, 9))
	assert.Equal(t, 3, frameCount(f.m.recorder, rec), "a frame after the stop is dropped")
}

func userIsRecording(s *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recording != nil && s.recording.byUser
}

// quotaFixture holds a manager with a small quota and the recordings of the
// quota cases.
type quotaFixture struct {
	*sessionFixture
	r *recorder
}

func newQuotaFixture(t *testing.T, quota int64) *quotaFixture {
	t.Helper()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	setQuota(f.m.recorder, quota)
	return &quotaFixture{sessionFixture: f, r: f.m.recorder}
}

// recording starts a recording in a new tab and grows it to about size bytes.
func (q *quotaFixture) recording(tabID string, actor Actor, size int64, finished bool) (*Session, *recording) {
	q.t.Helper()
	owner := ""
	if !actor.User {
		owner = actor.AgentTabID
	}
	s := q.session(tabID, owner)
	rec := startRecording(q.t, q.sessionFixture, s, actor)
	q.grow(rec, size)
	if finished {
		require.NoError(q.t, q.r.stop(s, userActor))
	}
	return s, rec
}

// grow appends frames until rec takes at least size bytes.
func (q *quotaFixture) grow(rec *recording, size int64) {
	q.t.Helper()
	for seed := byte(0); sizeOf(q.r, rec) < size; seed++ {
		need := size - sizeOf(q.r, rec) - frameHeaderSize - indexEntrySize
		q.r.append(rec, frameOf(int(max(1, min(need, 1000))), seed))
		require.True(q.t, isRunning(q.r, rec), "the fixture's recording stopped while it grew")
	}
}

func (q *quotaFixture) gone(rec *recording) bool {
	_, err := os.Stat(rec.dir)
	return errors.Is(err, os.ErrNotExist) && !indexed(q.r, rec)
}

func (q *quotaFixture) kept(rec *recording) bool {
	_, err := os.Stat(rec.dir)
	return err == nil && indexed(q.r, rec)
}

func TestRecordingQuotaStopsOnlyARecordingThatAlonePassesIt(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 10_000)
	_, agentFinished := q.recording("tab-a1", agentActor, 1000, true)
	_, userFinished := q.recording("tab-u1", userActor, 1000, true)
	_, agentRunning := q.recording("tab-a2", Actor{AgentTabID: "agent-2"}, 1000, false)
	userTab, big := q.recording("tab-u2", userActor, 1000, false)

	// One frame larger than all that the rule may free.
	q.r.append(big, frameOf(10_000, 7))
	assert.False(t, isRunning(q.r, big), "the recording that alone passes the quota stops")
	assert.Contains(t, userTab.State().GetStatusMessage(), "The recording stopped", "its tab says so")
	assert.True(t, q.kept(agentFinished))
	assert.True(t, q.kept(userFinished))
	assert.True(t, q.kept(agentRunning))
	assert.True(t, isRunning(q.r, agentRunning), "nothing else is touched")
	requireIndexMatchesTheDisk(t, q.sessionFixture)
}

func TestRecordingAUsersFrameStopsAndEvictsAnAgentsRecordingInProgress(t *testing.T) {
	t.Parallel()
	// 400 MB, 95 MB, and a 500 MB quota, at 1/100,000 of the scale.
	q := newQuotaFixture(t, 5000)
	agentTab, agentRunning := q.recording("tab-agent", agentActor, 4000, false)
	_, userFinished := q.recording("tab-user-old", userActor, 950, true)
	_, userNew := q.recording("tab-user-new", userActor, 0, false)
	require.Equal(t, 2, holdCount(q.m))

	for seed := byte(0); seed < 3; seed++ {
		q.r.append(userNew, frameOf(300, seed))
	}
	assert.True(t, isRunning(q.r, userNew), "the user's recording goes on")
	assert.Equal(t, 3, frameCount(q.r, userNew))
	assert.True(t, q.gone(agentRunning), "the agent's recording stopped and was evicted")
	assert.False(t, isRunning(q.r, agentRunning))
	assert.Equal(t, msgRecordingEvicted, agentTab.State().GetStatusMessage())
	assert.Empty(t, agentTab.State().GetRecordingId())
	assert.True(t, q.kept(userFinished), "the user's finished recording remains")
	assert.Equal(t, 1, holdCount(q.m), "the evicted recording released its hold")
	requireIndexMatchesTheDisk(t, q.sessionFixture)
}

func TestRecordingTwoAgentsThatPassTheQuotaStopTheOneWhoseFrameDoesNotFit(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 5000)
	_, first := q.recording("tab-a", Actor{AgentTabID: "agent-a"}, 3000, false)
	_, second := q.recording("tab-b", Actor{AgentTabID: "agent-b"}, 1500, false)
	q.r.append(second, frameOf(1000, 9))
	assert.False(t, isRunning(q.r, second), "the frame that does not fit stops its own recording")
	assert.True(t, isRunning(q.r, first), "an agent's frame never stops another recording")
	assert.True(t, q.kept(first))
	assert.True(t, q.kept(second), "a stopped recording is kept")
}

func TestRecordingAnAgentsFrameNeverEvictsAUsersRecording(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 5000)
	_, userFinished := q.recording("tab-user", userActor, 3000, true)
	_, agentOld := q.recording("tab-agent-old", Actor{AgentTabID: "agent-old"}, 1000, true)
	_, agent := q.recording("tab-agent", agentActor, 500, false)

	// The agents' finished recording makes room for a frame once.
	q.r.append(agent, frameOf(500, 1))
	assert.True(t, isRunning(q.r, agent))
	assert.True(t, q.gone(agentOld), "an agent's frame evicts the agents' finished recordings")
	// Then nothing that the agent may free is left.
	q.r.append(agent, frameOf(2000, 2))
	assert.False(t, isRunning(q.r, agent))
	assert.True(t, q.kept(userFinished), "the user's recording is never evicted for an agent's")
	requireIndexMatchesTheDisk(t, q.sessionFixture)
}

func TestRecordingAUsersFrameEvictsInTheRulesOrder(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 10_000)
	_, userOld := q.recording("tab-u-old", userActor, 1500, true)
	_, agentOld := q.recording("tab-a-old", Actor{AgentTabID: "agent-1"}, 1500, true)
	_, agentSmall := q.recording("tab-a-small", Actor{AgentTabID: "agent-2"}, 1000, false)
	_, agentLarge := q.recording("tab-a-large", Actor{AgentTabID: "agent-3"}, 2000, false)
	_, user := q.recording("tab-u", userActor, 3000, false)

	// Each frame passes the quota by a few hundred bytes, and the first
	// recording of the order frees enough for it.
	before := frameCount(q.r, user)
	q.r.append(user, frameOf(1400, 1))
	assert.True(t, q.gone(agentOld), "first the agents' finished recordings")
	assert.True(t, q.kept(agentLarge) && q.kept(agentSmall) && q.kept(userOld))
	q.r.append(user, frameOf(1400, 2))
	assert.True(t, q.gone(agentLarge), "then the agents' recordings in progress, largest first")
	assert.True(t, q.kept(agentSmall) && q.kept(userOld))
	q.r.append(user, frameOf(1900, 3))
	assert.True(t, q.gone(agentSmall))
	assert.True(t, q.kept(userOld))
	q.r.append(user, frameOf(1400, 4))
	assert.True(t, q.gone(userOld), "last the users' finished recordings")
	assert.True(t, isRunning(q.r, user))
	assert.Equal(t, before+4, frameCount(q.r, user), "every frame of the user's recording was kept")
	requireIndexMatchesTheDisk(t, q.sessionFixture)
}

func TestRecordingThatAReadHoldsIsNeverEvicted(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 5000)
	_, agentOld := q.recording("tab-agent", agentActor, 3000, true)
	_, user := q.recording("tab-user", userActor, 1000, false)
	read, err := q.r.acquireRead("tab-agent", agentOld.id, 0, 1)
	require.NoError(t, err)

	q.r.append(user, frameOf(1500, 1))
	assert.True(t, q.kept(agentOld), "a read recording stays")
	assert.False(t, isRunning(q.r, user), "with nothing else to free, the user's own recording stops")

	q.r.releaseRead(read)
	_, userNext := q.recording("tab-user-2", userActor, 0, false)
	q.r.append(userNext, frameOf(1500, 2))
	assert.True(t, q.gone(agentOld), "once the read ends, the recording can go")
	assert.True(t, isRunning(q.r, userNext))
}

func TestRecordingEvictionRacesNeitherDeadlockNorRecreateADirectory(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 20_000)
	_, agent := q.recording("tab-agent", agentActor, 15_000, false)
	_, user := q.recording("tab-user", userActor, 1000, false)
	ctx := testutil.DeadlineContext(t)

	// The agent appends until its recording stops: by its own frame at the
	// quota, or by the user's eviction. The user's one large frame lands while
	// the agent appends, and needs the agent's room in either order, so the
	// outcome does not depend on the scheduling.
	agentAppending := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		var once sync.Once
		for seed := 0; ctx.Err() == nil && isRunning(q.r, agent); seed++ {
			q.r.append(agent, frameOf(100, byte(seed)))
			once.Do(func() { close(agentAppending) })
		}
		once.Do(func() { close(agentAppending) })
	}()
	go func() {
		defer wg.Done()
		<-agentAppending
		q.r.append(user, frameOf(6000, 1))
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the appends deadlocked")
	}
	require.NoError(t, ctx.Err())

	assert.True(t, isRunning(q.r, user), "the user's recording keeps going")
	assert.False(t, isRunning(q.r, agent))
	assert.True(t, q.gone(agent), "the agent's recording was evicted")
	q.r.append(agent, frameOf(500, 1))
	_, err := os.Stat(agent.dir)
	require.ErrorIs(t, err, os.ErrNotExist, "a late frame of the evicted recording creates nothing")
	assert.Equal(t, 1, holdCount(q.m), "only the user's recording still holds a session")
	require.NoError(t, q.r.stop(q.session("tab-user", ""), userActor))
	assert.Zero(t, holdCount(q.m), "nothing holds the browser now, so the idle stop can run")
	requireIndexMatchesTheDisk(t, q.sessionFixture)
}

func TestRecordingAFailedWriteStopsTheRecordingAndSaysSo(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-disk", "")
	rec := startRecording(t, f, s, userActor)
	f.m.recorder.append(rec, frameOf(10, 1))
	// A file that no longer takes a write stands for a full disk.
	f.m.recorder.mu.Lock()
	require.NoError(t, rec.file.Close())
	f.m.recorder.mu.Unlock()
	f.m.recorder.append(rec, frameOf(10, 2))
	assert.False(t, isRunning(f.m.recorder, rec))
	assert.Equal(t, 1, frameCount(f.m.recorder, rec), "the failed frame is not counted")
	assert.Contains(t, s.State().GetStatusMessage(), "could not write")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING, s.State().GetStatus(), "the session itself does not fail")
}

func TestRecordingANewStartClearsTheStopMessage(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 1000)
	s, rec := q.recording("tab-msg", userActor, 0, false)
	q.r.append(rec, frameOf(2000, 1))
	require.NotEmpty(t, s.State().GetStatusMessage())
	startRecording(t, q.sessionFixture, s, userActor)
	assert.Empty(t, s.State().GetStatusMessage())
}

// readFrames reads a recording through the session.
func readFrames(t *testing.T, s *Session, id string, from, limit int32) (*leapmuxv1.ReadBrowserRecordingResponse, error) {
	t.Helper()
	return s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{TabId: s.TabID(), RecordingId: id, FromIndex: from, Limit: limit})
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
		f.m.recorder.append(rec, frame)
	}

	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 3)
	for i, frame := range resp.GetFrames() {
		assert.Equal(t, int32(i), frame.GetIndex())
		assert.Equal(t, frames[i], frame.GetJpeg())
	}
	assert.True(t, resp.GetEnd())

	resp, err = readFrames(t, s, rec.id, 1, 1)
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 1)
	assert.Equal(t, frames[1], resp.GetFrames()[0].GetJpeg())
	assert.False(t, resp.GetEnd())
	assert.Equal(t, int32(2), resp.GetNextIndex())

	resp, err = readFrames(t, s, rec.id, 2, 10)
	require.NoError(t, err)
	assert.Len(t, resp.GetFrames(), 1, "a read across the end stops at the end")
	assert.True(t, resp.GetEnd())

	resp, err = readFrames(t, s, rec.id, 7, 0)
	require.NoError(t, err)
	assert.Empty(t, resp.GetFrames(), "a read from past the end gives no frame")
	assert.True(t, resp.GetEnd())

	for _, id := range []string{"../x/y", "../tab-other/" + rec.id, "", "a/b"} {
		_, err := readFrames(t, s, id, 0, 0)
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "id %q", id)
	}
	_, err = readFrames(t, other, rec.id, 0, 0)
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound, "another tab's recording id reads nothing")
	for _, limit := range []int32{-1, maxRecordingReadLimit + 1} {
		_, err := readFrames(t, s, rec.id, 0, limit)
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "limit %d", limit)
	}
	_, err = readFrames(t, s, rec.id, -1, 0)
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	r := f.m.recorder
	r.mu.Lock()
	assert.Zero(t, rec.readers, "every read released its registration")
	r.mu.Unlock()
}

func TestRecordingReadStopsBefore8MiB(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-big", "")
	rec := startRecording(t, f, s, userActor)
	for seed := byte(0); seed < 4; seed++ {
		f.m.recorder.append(rec, frameOf(3<<20, seed))
	}
	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	assert.Len(t, resp.GetFrames(), 2, "a third 3 MiB frame would pass 8 MiB")
	assert.False(t, resp.GetEnd())
	assert.Equal(t, int32(2), resp.GetNextIndex())
	assert.Less(t, proto.Size(resp), maxRecordingReadBytes)

	resp, err = readFrames(t, s, rec.id, resp.GetNextIndex(), 0)
	require.NoError(t, err)
	assert.Len(t, resp.GetFrames(), 2)
	assert.True(t, resp.GetEnd())
}

func TestRecordingAManagerRestartLoadsTheRecordingsOnDisk(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	first := newManagerAt(t, dataDir, nil, nil)
	userTab := first.session("tab-user", "")
	agentTab := first.session("tab-agent", "agent-tab")
	lostTab := first.session("tab-lost", "agent-lost")
	userRec := startRecording(t, first, userTab, userActor)
	first.m.recorder.append(userRec, frameOf(1000, 1))
	agentRec := startRecording(t, first, agentTab, agentActor)
	first.m.recorder.append(agentRec, frameOf(1000, 2))
	lostRec := startRecording(t, first, lostTab, Actor{AgentTabID: "agent-lost"})
	first.m.recorder.append(lostRec, frameOf(1000, 3))
	first.m.Shutdown(5 * time.Second)
	// A recording whose meta.json is gone counts as the user's.
	require.NoError(t, os.Remove(filepath.Join(lostRec.dir, recordingMetaFile)))
	// A crash left the user's recording with no index and a torn last frame.
	require.NoError(t, os.Remove(filepath.Join(userRec.dir, recordingIndexFile)))
	torn, err := os.OpenFile(filepath.Join(userRec.dir, recordingFramesFile), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = torn.Write([]byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0xff})
	require.NoError(t, err)
	require.NoError(t, torn.Close())

	second := newManagerAt(t, dataDir, nil, nil)
	r := second.m.recorder
	requireIndexMatchesTheDisk(t, second)
	r.mu.Lock()
	loadedUser := r.recordings["tab-user"][userRec.id]
	loadedAgent := r.recordings["tab-agent"][agentRec.id]
	loadedLost := r.recordings["tab-lost"][lostRec.id]
	r.mu.Unlock()
	require.NotNil(t, loadedUser)
	require.NotNil(t, loadedAgent)
	require.NotNil(t, loadedLost)
	assert.True(t, loadedUser.byUser)
	assert.False(t, loadedAgent.byUser)
	assert.True(t, loadedLost.byUser, "a recording with no meta.json counts as the user's")
	assert.Len(t, loadedUser.offsets, 1, "the torn frame is cut off")
	_, err = os.Stat(filepath.Join(userRec.dir, recordingIndexFile))
	require.NoError(t, err, "the load rebuilt the index")
	total := totalOf(r)

	// An agent's frame that needs room evicts only the agents' recordings.
	setQuota(r, total+500)
	agentNew := startRecording(t, second, second.session("tab-agent-new", "agent-tab"), agentActor)
	r.append(agentNew, frameOf(1000, 4))
	assert.True(t, isRunning(r, agentNew))
	q := &quotaFixture{sessionFixture: second, r: r}
	assert.True(t, q.gone(loadedAgent))
	assert.True(t, q.kept(loadedUser))
	assert.True(t, q.kept(loadedLost))
	requireIndexMatchesTheDisk(t, second)

	resp, err := readFrames(t, second.session("tab-user", ""), userRec.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 1)
	assert.Equal(t, frameOf(1000, 1), resp.GetFrames()[0].GetJpeg())
}

func TestRecordingTheCloseOfATabDeletesItsRecordings(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	first := newManagerAt(t, dataDir, nil, nil)
	closing := startRecording(t, first, first.session("tab-closing", ""), userActor)
	first.m.recorder.append(closing, frameOf(100, 1))
	kept := startRecording(t, first, first.session("tab-kept", ""), userActor)
	first.m.recorder.append(kept, frameOf(100, 2))
	first.m.Shutdown(5 * time.Second)

	// A Worker restart: no session is registered for either tab.
	second := newManagerAt(t, dataDir, nil, nil)
	_, registered := second.m.Registered("tab-closing")
	require.False(t, registered)
	second.m.CloseSession(userid.MustNew("user-1"), "tab-closing")
	_, err := os.Stat(filepath.Join(dataDir, "browser", "recordings", "tab-closing"))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(kept.dir)
	require.NoError(t, err, "no other tab's recording is touched")
	requireIndexMatchesTheDisk(t, second)

	// A close of a tab whose recording runs stops it first.
	s := second.session("tab-running", "")
	running := startRecording(t, second, s, userActor)
	second.m.recorder.append(running, frameOf(100, 3))
	second.m.CloseSession(s.UserID(), "tab-running")
	assert.False(t, isRunning(second.m.recorder, running))
	assert.Zero(t, holdCount(second.m))
	_, err = os.Stat(running.dir)
	require.ErrorIs(t, err, os.ErrNotExist)
	requireIndexMatchesTheDisk(t, second)
}

func TestRecordingFailedTabCleanupChargesOnlyTheRemainingFiles(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-cleanup", "")
	rec := startRecording(t, f, s, userActor)
	r := f.m.recorder
	r.append(rec, frameOf(100, 1))
	r.removeAll = func(dir string) error {
		if !assert.Equal(t, filepath.Dir(rec.dir), dir) {
			return errors.New("unexpected cleanup path")
		}
		if err := os.Remove(filepath.Join(rec.dir, recordingIndexFile)); err != nil {
			return err
		}
		return os.ErrPermission
	}

	f.m.CloseSession(s.UserID(), "tab-cleanup")
	assert.False(t, isRunning(r, rec))
	assert.Zero(t, holdCount(f.m))
	assert.FileExists(t, filepath.Join(rec.dir, recordingFramesFile))
	assert.NoFileExists(t, filepath.Join(rec.dir, recordingIndexFile))
	assert.Positive(t, totalOf(r), "the remaining files still take quota")
	requireIndexMatchesTheDisk(t, f)
	list, err := r.list(t.Context(), "tab-cleanup")
	require.NoError(t, err)
	assert.Empty(t, list, "the closed tab's recordings are hidden")
	_, err = r.acquireRead("tab-cleanup", rec.id, 0, 1)
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)

	r.removeAll = os.RemoveAll
	f.m.CloseSession(s.UserID(), "tab-cleanup")
	assert.NoDirExists(t, rec.dir)
	assert.Zero(t, totalOf(r))
}

func TestRecordingFailedIndexWriteReleasesTheReservationAtStopAndLoad(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	f := newManagerAt(t, dataDir, nil, nil)
	s := f.session("tab-index", "")
	rec := startRecording(t, f, s, userActor)
	f.m.recorder.append(rec, frameOf(100, 1))
	requireIndexMatchesTheDisk(t, f)
	// A directory at index.bin prevents the atomic file replacement on all platforms.
	require.NoError(t, os.Mkdir(filepath.Join(rec.dir, recordingIndexFile), 0o700))
	require.NoError(t, f.m.recorder.stop(s, userActor))
	requireIndexMatchesTheDisk(t, f)
	list, err := f.m.recorder.list(t.Context(), "tab-index")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, totalOf(f.m.recorder), list[0].GetBytes())

	f.m.Shutdown(5 * time.Second)
	reloaded := newManagerAt(t, dataDir, nil, nil)
	<-reloaded.m.sweepDone
	requireIndexMatchesTheDisk(t, reloaded)
}

func TestRecordingTheShutdownStopsEveryRecording(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	rec := startRecording(t, f, f.session("tab-shutdown", ""), userActor)
	f.m.recorder.append(rec, frameOf(100, 1))
	f.m.Shutdown(5 * time.Second)
	assert.False(t, isRunning(f.m.recorder, rec))
	assert.Zero(t, holdCount(f.m))
	_, err := os.Stat(filepath.Join(rec.dir, recordingIndexFile))
	require.NoError(t, err, "the stop wrote the index")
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
	dir, err := TabDir(dataDir, TabDirRecordings, "tab-unknown")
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
	err := f.m.recorder.start(t.Context(), s, userActor)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "no data directory")
	assert.Nil(t, currentRecording(s))
	assert.Zero(t, holdCount(f.m), "a refused start holds nothing")
	list, err := s.Recordings(t.Context())
	require.NoError(t, err)
	assert.Empty(t, list.GetRecordings())
}

func TestRecordingStartOfAClosedSessionIsRefused(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-closed", "")
	f.m.CloseSession(s.UserID(), "tab-closed")
	require.ErrorIs(t, f.m.recorder.start(t.Context(), s, userActor), errSessionClosed)
	assert.Zero(t, holdCount(f.m))
	_, err := os.Stat(filepath.Join(f.dataDir(), "browser", "recordings", "tab-closed"))
	assert.ErrorIs(t, err, os.ErrNotExist, "a refused start creates no directory")
}

// A start, a list, and a read wait for the manager's start to load the
// recordings on disk, and give up when the caller's context ends first.
func TestRecordingCallsWaitForTheLoadOfTheRecordingsOnDisk(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	clock := quartz.NewReal()
	f := &sessionFixture{t: t, server: newFakeCDPServer(), clock: clock, changes: map[string]int{}}
	f.m = NewManager(ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}, Clock: clock, LiveTabIDs: func(ctx context.Context) (map[string]struct{}, error) {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return map[string]struct{}{}, nil
	}})
	f.m.startFn = func(context.Context) (*browserProcess, error) { return inProcessBrowser(t, f.server, clock), nil }
	t.Cleanup(func() { f.m.Shutdown(5 * time.Second) })
	s := f.session("tab-wait", "")

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, f.m.recorder.start(ended, s, userActor), context.Canceled)
	_, err := s.Recordings(ended)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.ReadRecording(ended, &leapmuxv1.ReadBrowserRecordingRequest{RecordingId: "abcdefghijklmnop"})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, currentRecording(s))

	release()
	ctx := testutil.DeadlineContext(t)
	require.NoError(t, f.m.recorder.start(ctx, s, userActor), "the start goes on once the load ends")
	list, err := s.Recordings(ctx)
	require.NoError(t, err)
	assert.Len(t, list.GetRecordings(), 1)
}

// A frame whose length runs past the end of frames.bin is damaged: the read
// fails instead of sending the bytes after it.
func TestRecordingReadOfADamagedFrameFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-damaged", "")
	rec := startRecording(t, f, s, userActor)
	f.m.recorder.append(rec, frameOf(10, 1))
	f.m.recorder.append(rec, frameOf(10, 2))
	require.NoError(t, f.m.recorder.stop(s, userActor))
	frames, err := os.OpenFile(filepath.Join(rec.dir, recordingFramesFile), os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = frames.WriteAt([]byte{0xff, 0xff, 0xff, 0xff}, 8)
	require.NoError(t, err)
	require.NoError(t, frames.Close())

	_, err = readFrames(t, s, rec.id, 0, 0)
	require.ErrorContains(t, err, "frame 0 of the recording is damaged")
	resp, err := readFrames(t, s, rec.id, 1, 0)
	require.NoError(t, err, "a read past the damaged frame still works")
	require.Len(t, resp.GetFrames(), 1)
	assert.Equal(t, frameOf(10, 2), resp.GetFrames()[0].GetJpeg())
	r := f.m.recorder
	r.mu.Lock()
	assert.Zero(t, rec.readers, "a failed read released its registration")
	r.mu.Unlock()
}

func TestRecordingStopsBeforeWritingAFrameAboveTheReadCap(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-huge", "")
	rec := startRecording(t, f, s, userActor)
	f.m.recorder.append(rec, frameOf(10, 1))
	f.m.recorder.append(rec, frameOf(maxRecordingReadBytes-1, 2))
	f.m.recorder.append(rec, frameOf(10, 3))

	assert.False(t, isRunning(f.m.recorder, rec))
	assert.Contains(t, s.State().GetStatusMessage(), "too large to read")
	resp, err := readFrames(t, s, rec.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 1)
	assert.Equal(t, frameOf(10, 1), resp.GetFrames()[0].GetJpeg())
	assert.True(t, resp.GetEnd())
	requireIndexMatchesTheDisk(t, f)
}

func TestRecordingRefusesToReadAnOversizedFrameAlreadyOnDisk(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "browser", "recordings", "tab-huge", "huge")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	writeRecordingFrames(t, dir, []int64{5, 6}, frameOf(10, 1), frameOf(maxRecordingReadBytes+1, 2))
	f := newManagerAt(t, dataDir, nil, nil)
	s := f.session("tab-huge", "")

	first, err := readFrames(t, s, "huge", 0, 0)
	require.NoError(t, err)
	require.Len(t, first.GetFrames(), 1)
	assert.Equal(t, int32(1), first.GetNextIndex())
	assert.False(t, first.GetEnd())

	resp, err := readFrames(t, s, "huge", first.GetNextIndex(), 0)
	require.ErrorContains(t, err, "frame 1 of the recording is too large")
	assert.Nil(t, resp)
}

// writeRecordingFrames writes frames.bin with one frame of each payload, at
// the times given, and returns the offset of each frame.
func writeRecordingFrames(t *testing.T, dir string, times []int64, payloads ...[]byte) []int64 {
	t.Helper()
	var raw []byte
	var offsets []int64
	for i, payload := range payloads {
		offsets = append(offsets, int64(len(raw)))
		raw = binary.BigEndian.AppendUint64(raw, uint64(times[i]))
		raw = binary.BigEndian.AppendUint32(raw, uint32(len(payload)))
		raw = append(raw, payload...)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, recordingFramesFile), raw, 0o600))
	return offsets
}

// The start's load reads each recording that a crash or a damaged file left
// behind, and skips each directory that no recording made.
func TestRecordingLoadReadsWhatADamagedRecordingLeft(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "browser", "recordings")
	recDir := func(tab, id string) string {
		dir := filepath.Join(root, tab, id)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		return dir
	}
	agentMeta := func(dir string, start, end int64) {
		raw, err := json.Marshal(recordingMeta{Starter: starterAgent, AgentTabID: "agent-tab", StartUnixMs: start, EndUnixMs: end})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, recordingMetaFile), raw, 0o600))
	}

	garbled := recDir("tab-a", "garbledmeta00001")
	require.NoError(t, os.WriteFile(filepath.Join(garbled, recordingMetaFile), []byte("not json"), 0o600))
	writeRecordingFrames(t, garbled, []int64{1000}, frameOf(5, 1))
	// With no readable meta.json, the directory's time is the start.
	require.NoError(t, os.Chtimes(garbled, time.UnixMilli(500), time.UnixMilli(500)))
	stranger := recDir("tab-a", "unknownstarter01")
	strangerMeta := `{"starter":"robot","agent_tab_id":"agent-tab","start_unix_ms":5}`
	require.NoError(t, os.WriteFile(filepath.Join(stranger, recordingMetaFile), []byte(strangerMeta), 0o600))
	require.NoError(t, os.Chtimes(stranger, time.UnixMilli(800), time.UnixMilli(800)))
	noFrames := recDir("tab-a", "noframes00000001")
	agentMeta(noFrames, 7000, 0)
	staleIndex := recDir("tab-b", "staleindex000001")
	agentMeta(staleIndex, 100, 0)
	offsets := writeRecordingFrames(t, staleIndex, []int64{150, 250}, frameOf(4, 1), frameOf(6, 2))
	require.NoError(t, writeRecordingIndex(staleIndex, []int64{0, 3}))
	matching := recDir("tab-b", "matchingindex001")
	agentMeta(matching, 100, 900)
	writeRecordingFrames(t, matching, []int64{150, 250}, frameOf(4, 3), frameOf(6, 4))
	require.NoError(t, writeRecordingIndex(matching, []int64{0, 16}))
	// Directories that no recording made: a name that is no tab id, a name that
	// is no recording id, and a file where a recording's directory would be.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "not a tab", "abcdefghijklmnop"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "tab-a", "not an id"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "tab-a", "stray-file"), nil, 0o600))

	f := newManagerAt(t, dataDir, nil, nil)
	r := f.m.recorder
	requireIndexMatchesTheDisk(t, f)
	r.mu.Lock()
	defer r.mu.Unlock()
	assert.Len(t, r.recordings["tab-a"], 3, "only the three recordings of tab-a")
	assert.Len(t, r.recordings["tab-b"], 2)
	assert.NotContains(t, r.recordings, "not a tab")

	g := r.recordings["tab-a"]["garbledmeta00001"]
	require.NotNil(t, g)
	assert.True(t, g.byUser, "a meta.json that does not parse counts as the user's")
	assert.Equal(t, int64(len("not json")), g.metaBytes, "a damaged meta.json still takes room")
	assert.Len(t, g.offsets, 1)
	assert.Equal(t, int64(500), g.start, "the start is the directory's time")
	assert.Equal(t, int64(1000), g.end, "the end is the time of the last frame")

	u := r.recordings["tab-a"]["unknownstarter01"]
	require.NotNil(t, u)
	assert.True(t, u.byUser, "an unknown starter counts as the user's")
	assert.Empty(t, u.agentTabID, "nothing of a meta.json with an unknown starter is read")
	assert.Equal(t, int64(800), u.start, "the start is the directory's time, not the unread meta.json's")
	assert.Equal(t, int64(len(strangerMeta)), u.metaBytes)
	assert.Equal(t, u.start, u.end, "a recording with no frames ends where it starts")

	n := r.recordings["tab-a"]["noframes00000001"]
	require.NotNil(t, n)
	assert.False(t, n.byUser)
	assert.Equal(t, "agent-tab", n.agentTabID)
	assert.Empty(t, n.offsets)
	assert.Equal(t, int64(7000), n.end, "a recording with no frames file ends where it starts")

	stale := r.recordings["tab-b"]["staleindex000001"]
	require.NotNil(t, stale)
	assert.Equal(t, offsets, stale.offsets, "an index that does not match frames.bin is rebuilt")
	assert.Equal(t, int64(250), stale.end)
	rebuilt, err := os.ReadFile(filepath.Join(staleIndex, recordingIndexFile))
	require.NoError(t, err)
	assert.Equal(t, uint64(offsets[1]), binary.BigEndian.Uint64(rebuilt[indexEntrySize:]), "the rebuilt index is written")

	kept := r.recordings["tab-b"]["matchingindex001"]
	require.NotNil(t, kept)
	assert.Equal(t, []int64{0, 16}, kept.offsets)
	assert.Equal(t, int64(900), kept.end, "the end of meta.json wins over the last frame's time")
}

// An eviction that cannot remove a recording's files keeps the recording in
// the index, so the index keeps matching the disk, and the frame that needed
// the room stops its own recording.
func TestRecordingAnEvictionThatCannotRemoveStopsTheFrame(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a directory's mode does not stop a removal on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root removes files whatever the directory's mode")
	}
	q := newQuotaFixture(t, 5000)
	_, agentOld := q.recording("tab-agent", agentActor, 3000, true)
	userTab, user := q.recording("tab-user", userActor, 1000, false)
	require.NoError(t, os.Chmod(agentOld.dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(agentOld.dir, 0o700) })

	q.r.append(user, frameOf(1500, 1))
	assert.True(t, q.kept(agentOld), "the recording that could not be removed stays in the index")
	assert.False(t, isRunning(q.r, user), "the frame still did not fit")
	assert.Contains(t, userTab.State().GetStatusMessage(), "The recording stopped: the recordings on this Worker take all of their")
	requireIndexMatchesTheDisk(t, q.sessionFixture)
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
	first.m.recorder.append(rec, frameOf(32, 1))
	first.m.recorder.append(rec, frameOf(32, 2))
	first.m.Shutdown(5 * time.Second)

	// Re-open on a fresh manager whose startup sweep is controlled by LiveTabIDs so
	// we verify ReadRecordingFrame blocks on sweepDone (and honors context
	// cancellation) without ever calling EnsureOpen.
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	sweepEntered := make(chan struct{})
	var enterOnce sync.Once
	clock := quartz.NewReal()
	second := &sessionFixture{t: t, server: newFakeCDPServer(), clock: clock, changes: map[string]int{}}
	second.m = NewManager(ManagerConfig{
		Locate: LocateConfig{DataDir: dataDir},
		Clock:  clock,
		LiveTabIDs: func(ctx context.Context) (map[string]struct{}, error) {
			enterOnce.Do(func() { close(sweepEntered) })
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return map[string]struct{}{"tab-rec-frame": {}}, nil
		},
	})
	second.m.startFn = func(context.Context) (*browserProcess, error) {
		return inProcessBrowser(t, second.server, clock), nil
	}
	t.Cleanup(func() { second.m.Shutdown(5 * time.Second) })
	s2 := second.session("tab-rec-frame", "")

	ctx := testutil.DeadlineContext(t)
	select {
	case <-sweepEntered:
	case <-ctx.Done():
		t.Fatal("startup sweep did not start")
	}

	// While sweepDone is still open, a canceled context unblocks immediately.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s2.ReadRecordingFrame(canceledCtx, rec.id, 1)
	require.ErrorIs(t, err, context.Canceled, "ReadRecordingFrame must wait on sweepDone and honor cancellation")

	var (
		readersDuringRead int
		readHookCalls     int
	)
	second.m.recorder.onReadFrame = func(r *recording) {
		second.m.recorder.mu.Lock()
		readersDuringRead = r.readers
		readHookCalls++
		second.m.recorder.mu.Unlock()
	}

	type frameResult struct {
		frame *leapmuxv1.BrowserRecordedFrame
		err   error
	}
	done := make(chan frameResult, 1)
	go func() {
		frame, readErr := s2.ReadRecordingFrame(ctx, rec.id, 1)
		done <- frameResult{frame: frame, err: readErr}
	}()

	release()
	var res frameResult
	select {
	case res = <-done:
	case <-ctx.Done():
		t.Fatal("ReadRecordingFrame did not unblock after sweepDone closed")
	}
	require.NoError(t, res.err)
	assert.Equal(t, int32(1), res.frame.GetIndex())
	assert.Equal(t, frameOf(32, 2), res.frame.GetJpeg())
	assert.Equal(t, 1, readHookCalls)
	assert.Equal(t, 1, readersDuringRead, "ReadRecordingFrame must pin rec.readers while reading")
	assert.Zero(t, second.server.called("Target.createBrowserContext"), "ReadRecordingFrame must not call EnsureOpen")

	second.m.recorder.mu.Lock()
	loaded := second.m.recorder.recordings["tab-rec-frame"][rec.id]
	require.NotNil(t, loaded)
	assert.Zero(t, loaded.readers, "ReadRecordingFrame must release rec.readers after reading")
	second.m.recorder.mu.Unlock()

	var notFound *NotFoundError
	_, err = s2.ReadRecordingFrame(ctx, rec.id, 2)
	require.ErrorAs(t, err, &notFound)
	second.m.recorder.mu.Lock()
	assert.Zero(t, loaded.readers, "out-of-range ReadRecordingFrame must release rec.readers")
	second.m.recorder.mu.Unlock()

	_, err = s2.ReadRecordingFrame(ctx, "rec-missing", 0)
	require.ErrorAs(t, err, &notFound)

	var argErr *ArgumentError
	_, err = s2.ReadRecordingFrame(ctx, "../bad", 0)
	require.ErrorAs(t, err, &argErr)
	assert.Zero(t, second.server.called("Target.createBrowserContext"), "ReadRecordingFrame must never call EnsureOpen")
}

func TestReadRecordingFromTimeUnixMs(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newManagerAt(t, t.TempDir(), clock, nil)
	s := f.session("tab-rec-seek", "")
	rec := startRecording(t, f, s, userActor)

	// Record 10 frames spaced 100ms apart starting at t0.
	t0 := clock.Now().UnixMilli()
	for i := range 10 {
		if i > 0 {
			clock.Advance(100 * time.Millisecond)
		}
		f.m.recorder.append(rec, frameOf(32, byte(i+1)))
	}
	require.NoError(t, f.m.recorder.stop(s, userActor))

	// 1. Validation: negative from_time_unix_ms or both from_index and from_time_unix_ms rejected.
	var argErr *ArgumentError
	_, err := s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    rec.id,
		FromTimeUnixMs: -1,
	})
	require.ErrorAs(t, err, &argErr)

	_, err = s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    rec.id,
		FromIndex:      1,
		FromTimeUnixMs: t0 + 200,
	})
	require.ErrorAs(t, err, &argErr)

	// 2. Timestamp before frame 0 returns frame 0.
	resp, err := s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    rec.id,
		FromTimeUnixMs: t0 - 500,
		Limit:          3,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 3)
	assert.Equal(t, int32(0), resp.GetFrames()[0].GetIndex())
	assert.Equal(t, int32(3), resp.GetNextIndex())
	assert.False(t, resp.GetEnd())

	// 3. Timestamp between frames 6 and 7 starts at frame 6 (last frame <= target).
	resp, err = s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    rec.id,
		FromTimeUnixMs: t0 + 650,
		Limit:          3,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 3)
	assert.Equal(t, int32(6), resp.GetFrames()[0].GetIndex())
	assert.Equal(t, t0+600, resp.GetFrames()[0].GetTimeUnixMs())
	assert.Equal(t, int32(9), resp.GetNextIndex())
	assert.False(t, resp.GetEnd())

	// 4. Exact frame timestamp lands on that frame.
	resp, err = s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    rec.id,
		FromTimeUnixMs: t0 + 400,
		Limit:          2,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 2)
	assert.Equal(t, int32(4), resp.GetFrames()[0].GetIndex())
	assert.Equal(t, int32(6), resp.GetNextIndex())
	assert.False(t, resp.GetEnd())

	// 5. Timestamp past the last frame returns the last frame and sets end=true.
	resp, err = s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    rec.id,
		FromTimeUnixMs: t0 + 99_000,
		Limit:          10,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetFrames(), 1)
	assert.Equal(t, int32(9), resp.GetFrames()[0].GetIndex())
	assert.Equal(t, int32(10), resp.GetNextIndex())
	assert.True(t, resp.GetEnd())

	// 6. Empty recording returns empty frames and end=true.
	emptyRec := startRecording(t, f, s, userActor)
	require.NoError(t, f.m.recorder.stop(s, userActor))
	resp, err = s.ReadRecording(t.Context(), &leapmuxv1.ReadBrowserRecordingRequest{
		TabId:          s.TabID(),
		RecordingId:    emptyRec.id,
		FromTimeUnixMs: t0 + 500,
	})
	require.NoError(t, err)
	assert.Empty(t, resp.GetFrames())
	assert.True(t, resp.GetEnd())
}

// recorder.forgetTab must wait for active readers (rec.readers > 0) before
// deleting the tab's recording directory, so concurrent ReadRecordingFrame
// calls succeed instead of failing with os.ErrNotExist.
func TestRecorderForgetTabWaitsForActiveReaders(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	<-f.m.sweepDone
	s := f.session("tab-forget-read", "")
	f.open(s)
	rec := startRecording(t, f, s, userActor)
	f.m.recorder.append(rec, frameOf(32, 1))
	require.NoError(t, f.m.recorder.stop(s, userActor))

	readEntered := make(chan struct{})
	releaseRead := make(chan struct{})
	f.m.recorder.onReadFrame = func(*recording) {
		close(readEntered)
		<-releaseRead
	}

	type readOutcome struct {
		frame *leapmuxv1.BrowserRecordedFrame
		err   error
	}
	readDone := make(chan readOutcome, 1)
	go func() {
		frame, err := s.ReadRecordingFrame(t.Context(), rec.id, 0)
		readDone <- readOutcome{frame: frame, err: err}
	}()
	<-readEntered

	forgetDone := make(chan struct{})
	go func() {
		f.m.recorder.forgetTab("tab-forget-read")
		close(forgetDone)
	}()
	// Wait until forgetTab marks closedTab=true under r.mu.
	eventually(t, "forgetTab to mark recording closed", func() bool {
		f.m.recorder.mu.Lock()
		defer f.m.recorder.mu.Unlock()
		return rec.closedTab
	})
	// forgetTab must not have deleted the directory while reader is active.
	select {
	case <-forgetDone:
		close(releaseRead)
		out := <-readDone
		t.Fatalf("forgetTab returned while rec.readers > 0 (read err=%v)", out.err)
	default:
	}

	close(releaseRead)
	out := <-readDone
	require.NoError(t, out.err, "active ReadRecordingFrame must succeed while forgetTab waits")
	assert.Equal(t, frameOf(32, 1), out.frame.GetJpeg())

	select {
	case <-forgetDone:
	case <-time.After(5 * time.Second):
		t.Fatal("forgetTab did not finish after reader released")
	}
	assert.NoDirExists(t, rec.dir)
}

type countingReaderAt struct {
	data  []byte
	reads int
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.reads++
	if off < 0 || off >= int64(len(c.data)) {
		return 0, io.EOF
	}
	n := copy(p, c.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// scanFrames must batch consecutive small frame headers within its 4 KiB
// window instead of issuing one ReadAt per frame, and must honor cancellation.
func TestScanFramesBatchesSmallFramesAndRespectsCancellation(t *testing.T) {
	t.Parallel()
	const frameCount = 100
	const payloadSize = 20
	var raw []byte
	var hdr [frameHeaderSize]byte
	for i := range frameCount {
		binary.BigEndian.PutUint64(hdr[0:8], uint64(1000+i))
		binary.BigEndian.PutUint32(hdr[8:12], payloadSize)
		raw = append(raw, hdr[:]...)
		raw = append(raw, make([]byte, payloadSize)...)
	}
	r := &countingReaderAt{data: raw}
	offsets, valid, lastTime, err := scanFrames(t.Context(), r, int64(len(raw)))
	require.NoError(t, err)
	assert.Len(t, offsets, frameCount)
	assert.Equal(t, int64(len(raw)), valid)
	assert.Equal(t, int64(1000+frameCount-1), lastTime)
	assert.Less(t, r.reads, 5, "100 small frames (~3.2 KiB) must be scanned in at most a couple of buffered ReadAt calls")

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, _, err = scanFrames(canceled, r, int64(len(raw)))
	require.ErrorIs(t, err, context.Canceled)
}
