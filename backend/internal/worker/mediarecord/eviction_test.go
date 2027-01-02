package mediarecord

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// byUser is the starter of a recording that no agent started.
const byUser = ""

// quotaFixture is a recorder with a small quota, and the reason of each recording that it
// ended by itself.
type quotaFixture struct {
	*Recorder
	t *testing.T

	reasonMu sync.Mutex
	reasons  map[string]string
}

func newQuotaFixture(t *testing.T, quota int64) *quotaFixture {
	t.Helper()
	return quotaFixtureAt(t, t.TempDir(), quota)
}

func quotaFixtureAt(t *testing.T, root string, quota int64) *quotaFixture {
	t.Helper()
	q := &quotaFixture{t: t, Recorder: NewRecorder(Config{RootDir: root, Quota: quota}), reasons: map[string]string{}}
	// Close open recording files before t.TempDir removes the directory (required on Windows).
	t.Cleanup(func() {
		q.StopAll(BrowserKind)
		q.StopAll(ComputerKind)
	})
	return q
}

// recording starts a recording of a Browser tab and grows it to about size bytes. agent is
// the agent that starts it, or byUser.
func (q *quotaFixture) recording(tabID, agent string, size int64, finished bool) *Recording {
	q.t.Helper()
	rec, err := q.Start(StartOptions{Kind: BrowserKind, TabID: tabID, ByUser: agent == byUser, AgentTabID: agent, OnStop: func(reason string) {
		q.reasonMu.Lock()
		defer q.reasonMu.Unlock()
		q.reasons[tabID] = reason
	}})
	require.NoError(q.t, err)
	for seed := byte(0); q.sizeOf(rec) < size; seed++ {
		need := size - q.sizeOf(rec) - frameHeaderSize
		q.appendFrame(rec, frameOf(int(max(1, min(need, 1000))), seed))
		require.True(q.t, q.IsRunning(rec), "the recording stopped while it grew")
	}
	if finished {
		q.Stop(rec, "")
	}
	return rec
}

func (q *quotaFixture) appendFrame(rec *Recording, jpeg []byte) {
	q.AppendMJPEGFrame(rec, jpeg, q.clock.Now().UnixMilli())
}

// reason is why the recording of the tab ended. An eviction reports it from a goroutine.
func (q *quotaFixture) reason(tabID string) string {
	q.t.Helper()
	var reason string
	testutil.RequireEventually(q.t, func() bool {
		q.reasonMu.Lock()
		defer q.reasonMu.Unlock()
		var ended bool
		reason, ended = q.reasons[tabID]
		return ended
	}, "the end of the recording of %s", tabID)
	return reason
}

func (q *quotaFixture) gone(rec *Recording) bool {
	_, err := os.Stat(rec.dir)
	return errors.Is(err, os.ErrNotExist) && q.RecordingByID(BrowserKind, rec.tab.id, rec.id) != rec
}

func (q *quotaFixture) kept(rec *Recording) bool {
	_, err := os.Stat(rec.dir)
	return err == nil && q.RecordingByID(BrowserKind, rec.tab.id, rec.id) == rec
}

func TestTheQuotaStopsOnlyARecordingThatAlonePassesIt(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 10_000)
	agentFinished := q.recording("tab-a1", "agent-1", 1000, true)
	userFinished := q.recording("tab-u1", byUser, 1000, true)
	agentRunning := q.recording("tab-a2", "agent-2", 1000, false)
	big := q.recording("tab-u2", byUser, 1000, false)

	// One frame larger than all that the rule may free.
	q.appendFrame(big, frameOf(10_000, 7))
	assert.False(t, q.IsRunning(big), "the recording that alone passes the quota stops")
	assert.Contains(t, q.reason("tab-u2"), "The recording stopped")
	assert.True(t, q.kept(agentFinished))
	assert.True(t, q.kept(userFinished))
	assert.True(t, q.kept(agentRunning))
	assert.True(t, q.IsRunning(agentRunning), "nothing else is touched")
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestAUsersFrameStopsAndEvictsAnAgentsRecordingInProgress(t *testing.T) {
	t.Parallel()
	// 400 MB, 95 MB, and a 500 MB quota, at 1/100,000 of the scale.
	q := newQuotaFixture(t, 5000)
	agentRunning := q.recording("tab-agent", "agent", 4000, false)
	userFinished := q.recording("tab-user-old", byUser, 950, true)
	userNew := q.recording("tab-user-new", byUser, 0, false)

	for seed := range byte(3) {
		q.appendFrame(userNew, frameOf(300, seed))
	}
	assert.True(t, q.IsRunning(userNew), "the user's recording goes on")
	assert.Equal(t, 3, q.frameCount(userNew))
	assert.True(t, q.gone(agentRunning), "the agent's recording stopped and was evicted")
	assert.False(t, q.IsRunning(agentRunning))
	assert.Equal(t, "The recording stopped, and the Worker deleted it to make room for a recording that the user started.", q.reason("tab-agent"))
	assert.True(t, q.kept(userFinished), "the user's finished recording remains")
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestTwoAgentsThatPassTheQuotaStopTheOneWhoseFrameDoesNotFit(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 5000)
	first := q.recording("tab-a", "agent-a", 3000, false)
	second := q.recording("tab-b", "agent-b", 1500, false)
	q.appendFrame(second, frameOf(1000, 9))
	assert.False(t, q.IsRunning(second), "the frame that does not fit stops its own recording")
	assert.True(t, q.IsRunning(first), "an agent's frame never stops another recording")
	assert.True(t, q.kept(first))
	assert.True(t, q.kept(second), "a stopped recording is kept")
}

func TestAnAgentsFrameNeverEvictsAUsersRecording(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 5000)
	userFinished := q.recording("tab-user", byUser, 3000, true)
	agentOld := q.recording("tab-agent-old", "agent-old", 1000, true)
	agent := q.recording("tab-agent", "agent", 500, false)

	// The agents' finished recording makes room for a frame once.
	q.appendFrame(agent, frameOf(500, 1))
	assert.True(t, q.IsRunning(agent))
	assert.True(t, q.gone(agentOld), "an agent's frame evicts the agents' finished recordings")
	// Then nothing that the agent may free is left.
	q.appendFrame(agent, frameOf(2000, 2))
	assert.False(t, q.IsRunning(agent))
	assert.True(t, q.kept(userFinished), "the user's recording is never evicted for an agent's")
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestAUsersFrameEvictsInTheRulesOrder(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 10_000)
	userOld := q.recording("tab-u-old", byUser, 1500, true)
	agentOld := q.recording("tab-a-old", "agent-1", 1500, true)
	agentSmall := q.recording("tab-a-small", "agent-2", 1000, false)
	agentLarge := q.recording("tab-a-large", "agent-3", 2000, false)
	user := q.recording("tab-u", byUser, 3000, false)

	// Each frame passes the quota by a few hundred bytes, and the first
	// recording of the order frees enough for it.
	before := q.frameCount(user)
	q.appendFrame(user, frameOf(1400, 1))
	assert.True(t, q.gone(agentOld), "first the agents' finished recordings")
	assert.True(t, q.kept(agentLarge) && q.kept(agentSmall) && q.kept(userOld))
	q.appendFrame(user, frameOf(1400, 2))
	assert.True(t, q.gone(agentLarge), "then the agents' recordings in progress, largest first")
	assert.True(t, q.kept(agentSmall) && q.kept(userOld))
	q.appendFrame(user, frameOf(1900, 3))
	assert.True(t, q.gone(agentSmall))
	assert.True(t, q.kept(userOld))
	q.appendFrame(user, frameOf(1400, 4))
	assert.True(t, q.gone(userOld), "last the users' finished recordings")
	assert.True(t, q.IsRunning(user))
	assert.Equal(t, before+4, q.frameCount(user), "every frame of the user's recording was kept")
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestTheRecordingsOfBothKindsShareTheQuota(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 9_000)
	browser := q.recording("tab-browser", byUser, 4_000, true)
	older, err := q.Start(StartOptions{Kind: ComputerKind, TabID: "tab-computer", ByUser: true})
	require.NoError(t, err)
	q.appendFrame(older, frameOf(4_000, 1))
	q.Stop(older, "")
	newer, err := q.Start(StartOptions{Kind: ComputerKind, TabID: "tab-computer", ByUser: true})
	require.NoError(t, err)
	q.appendFrame(newer, frameOf(4_000, 2))
	q.Stop(newer, "")
	assert.True(t, q.gone(browser), "the oldest recording goes, also when it is of the other kind")
	assert.Len(t, q.List(ComputerKind, "tab-computer"), 2)
	assert.LessOrEqual(t, q.totalBytes(), int64(9_000))
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestARecordingThatAReadHoldsIsNeverEvicted(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 5000)
	agentOld := q.recording("tab-agent", "agent", 3000, true)
	user := q.recording("tab-user", byUser, 1000, false)
	_, releaseRead, _, err := q.pinForRead(BrowserKind, "tab-agent", agentOld.id)
	require.NoError(t, err)

	q.appendFrame(user, frameOf(1500, 1))
	assert.True(t, q.kept(agentOld), "a read recording stays")
	assert.False(t, q.IsRunning(user), "with nothing else to free, the user's own recording stops")

	releaseRead()
	userNext := q.recording("tab-user-2", byUser, 0, false)
	q.appendFrame(userNext, frameOf(1500, 2))
	assert.True(t, q.gone(agentOld), "once the read ends, the recording can go")
	assert.True(t, q.IsRunning(userNext))
}

func TestEvictionRacesNeitherDeadlockNorRecreateADirectory(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 20_000)
	agent := q.recording("tab-agent", "agent", 15_000, false)
	user := q.recording("tab-user", byUser, 1000, false)
	ctx := testutil.DeadlineContext(t)

	// The agent appends until its recording stops: by its own frame at the
	// quota, or by the user's eviction. The user's one large frame lands while
	// the agent appends, and needs the agent's room in either order, so the
	// outcome does not depend on the scheduling.
	agentAppending := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		var once sync.Once
		for seed := 0; ctx.Err() == nil && q.IsRunning(agent); seed++ {
			q.appendFrame(agent, frameOf(100, byte(seed)))
			once.Do(func() { close(agentAppending) })
		}
		once.Do(func() { close(agentAppending) })
	})
	wg.Go(func() {
		<-agentAppending
		q.appendFrame(user, frameOf(6000, 1))
	})
	select {
	case <-finished(wg.Wait):
	case <-ctx.Done():
		t.Fatal("the appends deadlocked")
	}
	require.NoError(t, ctx.Err())

	assert.True(t, q.IsRunning(user), "the user's recording keeps going")
	assert.False(t, q.IsRunning(agent))
	assert.True(t, q.gone(agent), "the agent's recording was evicted")
	q.appendFrame(agent, frameOf(500, 1))
	_, err := os.Stat(agent.dir)
	require.ErrorIs(t, err, os.ErrNotExist, "a late frame of the evicted recording creates nothing")
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

// An eviction that cannot remove a recording's files keeps the recording in
// the index, so the index keeps matching the disk, and the frame that needed
// the room stops its own recording.
func TestAnEvictionThatCannotRemoveStopsTheFrame(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a directory's mode does not stop a removal on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root removes files whatever the directory's mode")
	}
	q := newQuotaFixture(t, 5000)
	agentOld := q.recording("tab-agent", "agent", 3000, true)
	user := q.recording("tab-user", byUser, 1000, false)
	require.NoError(t, os.Chmod(agentOld.dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(agentOld.dir, 0o700) })

	q.appendFrame(user, frameOf(1500, 1))
	assert.True(t, q.kept(agentOld), "the recording that could not be removed stays in the index")
	assert.False(t, q.IsRunning(user), "the frame still did not fit")
	assert.Contains(t, q.reason("tab-user"), "The recording stopped: the recordings on this Worker take all of their")
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestAFailedFrameWriteStopsTheRecording(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, DefaultQuotaBytes)
	rec := q.recording("tab-disk", byUser, 0, false)
	q.appendFrame(rec, frameOf(10, 1))
	// A file that no longer takes a write stands for a full disk.
	require.NoError(t, rec.framesFile.Close())
	q.appendFrame(rec, frameOf(10, 2))
	assert.False(t, q.IsRunning(rec))
	assert.Equal(t, 1, q.frameCount(rec), "the failed frame is not counted")
	assert.Contains(t, q.reason("tab-disk"), "could not write")
}

func TestAFailedTabCleanupChargesOnlyTheRemainingFiles(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, DefaultQuotaBytes)
	rec := q.recording("tab-cleanup", byUser, 0, false)
	q.appendFrame(rec, frameOf(100, 1))
	q.setRemoveAll(func(dir string) error {
		if !assert.Equal(t, filepath.Dir(rec.dir), dir) {
			return errors.New("unexpected cleanup path")
		}
		if err := os.Remove(filepath.Join(rec.dir, metaFileName)); err != nil {
			return err
		}
		return os.ErrPermission
	})

	q.ForgetTab(BrowserKind, "tab-cleanup")
	assert.False(t, q.IsRunning(rec))
	assert.FileExists(t, filepath.Join(rec.dir, framesFileName))
	assert.NoFileExists(t, filepath.Join(rec.dir, metaFileName))
	assert.Positive(t, q.totalBytes(), "the remaining files still take quota")
	assertQuotaMatchesTheDisk(t, q.Recorder)
	assert.Empty(t, q.List(BrowserKind, "tab-cleanup"), "the closed tab's recordings are hidden")
	_, _, _, err := q.pinForRead(BrowserKind, "tab-cleanup", rec.id)
	require.ErrorAs(t, err, new(*NotFoundError))

	q.setRemoveAll(os.RemoveAll)
	q.ForgetTab(BrowserKind, "tab-cleanup")
	assert.NoDirExists(t, rec.dir)
	assert.Zero(t, q.totalBytes())
}

// The deletion of the files during a read would make the read fail.
func TestTheCloseOfATabWaitsForItsReaders(t *testing.T) {
	t.Parallel()
	reading, release := make(chan struct{}), make(chan struct{})
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t), CompanionDecoder: decodeFunc(func(videoPath string, offsetMs int64) ([]DecodedFrame, error) {
		close(reading)
		<-release
		video, err := os.ReadFile(videoPath)
		return []DecodedFrame{{OffsetMs: offsetMs, Image: video}}, err
	})})
	rec := testFormats[1].record(t, store, "tab")
	store.Stop(rec, "")
	video, err := os.ReadFile(filepath.Join(rec.dir, videoFileName))
	require.NoError(t, err)

	var frame *leapmuxv1.MediaRecordedStill
	var readErr error
	// No still is at 7 ms, so the read needs the decoder.
	read := finished(func() {
		frame, readErr = store.ReadRecordingFrame(t.Context(), BrowserKind, "tab", frameByTime(rec.id, 7))
	})
	testutil.Receive(t, reading, "the read")
	assert.Equal(t, 1, store.readersOf(rec), "a read holds its recording")
	closing := finished(func() { store.ForgetTab(BrowserKind, "tab") })
	testutil.RequireEventually(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return rec.closedTab
	}, "the begin of the close")
	select {
	case <-closing:
		close(release)
		testutil.Receive(t, read, "the read")
		t.Fatalf("the close returned during the read: %v", readErr)
	case <-time.After(25 * time.Millisecond):
	}

	close(release)
	testutil.Receive(t, read, "the read")
	require.NoError(t, readErr, "the files stay until the read ends")
	assert.Equal(t, video, frame.GetImage())
	testutil.Receive(t, closing, "the end of the close")
	assert.NoDirExists(t, rec.dir)
}

// A hold that stays keeps the recording from each eviction and from the close of its tab.
func TestARecordingThatNeverBeganLeavesNothing(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 1<<20)
	rec := q.recording("tab", byUser, 2_000, false)
	other := q.recording("other", byUser, 2_000, false)
	q.Discard(rec)
	assert.True(t, q.gone(rec))
	assert.True(t, q.kept(other))
	assert.True(t, q.IsRunning(other))
	assertQuotaMatchesTheDisk(t, q.Recorder)
	q.appendFrame(rec, frameOf(10, 1))
	q.Discard(rec)
	assert.True(t, q.gone(rec), "a late picture makes no file")
}

func TestTheDiscardOfARecordingBesideTheCloseOfItsTabWaitsForTheDeletion(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, 1<<20)
	rec := q.recording("tab", byUser, 2_000, false)
	deleting, release := make(chan struct{}), make(chan struct{})
	deletions := 0
	q.setRemoveAll(func(dir string) error {
		deletions++
		close(deleting)
		<-release
		return os.RemoveAll(dir)
	})
	closed := finished(func() { q.ForgetTab(BrowserKind, "tab") })
	testutil.Receive(t, deleting, "the deletion")
	discarded := finished(func() { q.Discard(rec) })
	select {
	case <-discarded:
		t.Error("the discard returned before the files were gone")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	testutil.Receive(t, closed, "the end of the close")
	testutil.Receive(t, discarded, "the end of the discard")
	assert.True(t, q.gone(rec))
	assert.Equal(t, 1, deletions)
	assertQuotaMatchesTheDisk(t, q.Recorder)
}

func TestEachReadReleasesItsRecording(t *testing.T) {
	t.Parallel()
	q := newQuotaFixture(t, DefaultQuotaBytes)
	rec := q.recording("tab", byUser, 0, false)
	for seed := range byte(3) {
		q.appendFrame(rec, frameOf(10, seed))
	}
	q.Stop(rec, "")
	other := q.recording("tab-other", byUser, 0, true)
	page := func(tabID, id string, from, limit uint32) error {
		_, err := q.ReadRecording(t.Context(), BrowserKind, tabID, withTimeline(stillsFrom(id, from, limit)))
		return err
	}
	frame := func(query *leapmuxv1.MediaRecordingFrameQuery) error {
		_, err := q.ReadRecordingFrame(t.Context(), BrowserKind, "tab", query)
		return err
	}
	for _, tc := range []struct {
		name string
		err  error
		want any
	}{
		{"a page", page("tab", rec.id, 0, 0), nil},
		{"a page across the end", page("tab", rec.id, 2, 10), nil},
		{"a page after the end", page("tab", rec.id, 7, 0), nil},
		{"a limit above the largest one", page("tab", rec.id, 0, MaxStillLimit+1), new(*ArgumentError)},
		{"a recording of another tab", page("tab", other.id, 0, 0), new(*NotFoundError)},
		{"a path in place of an ID", page("tab", "../tab-other/"+other.id, 0, 0), new(*ArgumentError)},
		{"a frame", frame(frameByIndex(rec.id, 1)), nil},
		{"a frame after the last one", frame(frameByIndex(rec.id, 3)), new(*NotFoundError)},
		{"a time without a frame", frame(frameByTime(rec.id, 99_999)), new(*NotFoundError)},
		{"a negative time", frame(frameByTime(rec.id, -1)), new(*ArgumentError)},
		{"an unknown recording", frame(frameByIndex("rec-missing", 0)), new(*NotFoundError)},
	} {
		if tc.want == nil {
			assert.NoError(t, tc.err, tc.name)
		} else {
			assert.ErrorAs(t, tc.err, tc.want, tc.name)
		}
	}
	assert.Zero(t, q.readersOf(rec))
	assert.Zero(t, q.readersOf(other))
}
