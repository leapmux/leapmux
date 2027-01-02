package mediarecord

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// bytesOnDisk is the size of every file below dir.
func bytesOnDisk(t *testing.T, dir string) int64 {
	t.Helper()
	var total int64
	require.NoError(t, filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		total += info.Size()
		return err
	}))
	return total
}

func summaryOf(t *testing.T, store *Recorder, tabID string) *leapmuxv1.MediaRecordingSummary {
	t.Helper()
	list := store.List(BrowserKind, tabID)
	require.Len(t, list, 1)
	return list[0]
}

func TestStaticScreenReachesTheDiskWithinTheFragmentDuration(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	root := t.TempDir()
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	clock.Advance(DefaultFragmentDurationMs * time.Millisecond).MustWait(t.Context())

	// The Worker ends here without a stop.
	video := readVideo(t, rec)
	require.Len(t, video.fragments, 1, "the picture is safe although no other one follows")
	assert.Equal(t, int64(2_000), video.fragments[0][0].endMs)

	// The next picture comes much later. The one before it stays on screen until then.
	clock.Advance(8 * time.Second).MustWait(t.Context())
	require.True(t, store.AppendFMP4Sample(rec, videoSample(10_000, false, 20)))
	clock.Advance(time.Second).MustWait(t.Context())
	require.True(t, store.AppendFMP4Sample(rec, videoSample(11_000, false, 20)))
	clock.Advance(2 * time.Second).MustWait(t.Context())
	clock.Advance(7 * time.Second).MustWait(t.Context())
	store.Stop(rec, "")

	samples := readVideo(t, rec).samples()
	require.Len(t, samples, 3)
	assert.Equal(t, []int64{0, 10_000, 11_000}, []int64{samples[0].startMs, samples[1].startMs, samples[2].startMs})
	assert.Equal(t, []int64{10_000, 11_000, 20_000}, []int64{samples[0].endMs, samples[1].endMs, samples[2].endMs},
		"each picture lasts until the next one, and the last one until the stop")

	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	res, err := reopened.ReadRecording(t.Context(), BrowserKind, "tab", videoBytes(rec.ID(), 0))
	require.NoError(t, err)
	assert.Equal(t, int64(20_000), res.GetDurationMs())
}

func TestMotionWithRegularKeyframesStartsEachFragmentWithOne(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: clock})
	rec := startVideo(t, store, "tab")
	// The keyframes come a little later than the fragment duration.
	for offset := int64(0); offset < 20_000; offset += 50 {
		require.True(t, store.AppendFMP4Sample(rec, videoSample(offset, offset%2_050 == 0, 20)))
		clock.Advance(50 * time.Millisecond).MustWait(t.Context())
	}
	store.Stop(rec, "")
	fragments := readVideo(t, rec).fragments
	require.Len(t, fragments, 10)
	for i, fragment := range fragments {
		assert.True(t, fragment[0].sync, "fragment %d", i)
	}
}

func TestSampleTimesNeverGoBack(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	for i, offset := range []int64{-5, 100, 40, 40, 4_000, 3_900} {
		sample := videoSample(int64(i), i == 0 || i == 4, 20)
		sample.OffsetMs = offset
		require.True(t, store.AppendFMP4Sample(rec, sample), "sample %d", i)
	}
	store.Stop(rec, "")
	samples := readVideo(t, rec).samples()
	require.Len(t, samples, 6)
	for i, sample := range samples {
		assert.Greater(t, sample.endMs, sample.startMs, "sample %d", i)
		if i > 0 {
			assert.Equal(t, samples[i-1].endMs, sample.startMs, "sample %d", i)
		}
	}
}

func TestStopAfterARefusedFragmentWritesNoLaterOne(t *testing.T) {
	t.Parallel()
	const quota = 5_000
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: quota, Clock: testutil.NewQuartzMock(t)})
	var reason string
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, OnStop: func(r string) { reason = r }})
	require.NoError(t, err)
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 1_500)))
	require.True(t, store.AppendFMP4Sample(rec, videoSample(2_000, true, 4_000)))
	assert.False(t, store.AppendFMP4Sample(rec, videoSample(4_000, true, 600)), "the fragment of 2000 ms does not fit")

	assert.False(t, store.IsRunning(rec))
	assert.Contains(t, reason, "take all of their")
	assert.LessOrEqual(t, store.totalBytes(), int64(quota))
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), store.totalBytes())
	assert.Equal(t, []int64{0}, sampleOffsets(readVideo(t, rec).samples()), "no picture follows the one that is missing")
}

func TestTheTailOfAStopEvictsLikeEveryOtherWrite(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 6_000, Clock: testutil.NewQuartzMock(t)})
	old := startVideo(t, store, "old")
	require.True(t, store.AppendFMP4Sample(old, videoSample(0, true, 3_000)))
	store.Stop(old, "")
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 3_000)))
	store.Stop(rec, "")
	assert.Empty(t, store.List(BrowserKind, "old"))
	assert.Len(t, readVideo(t, rec).samples(), 1)
	assert.LessOrEqual(t, store.totalBytes(), int64(6_000))
}

func TestAPartialWriteLeavesNoHoleInTheVideo(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	require.True(t, store.AppendFMP4Sample(rec, videoSample(2_000, true, 20)))
	// A write that ends early, and the cut that follows it.
	_, err := rec.videoFile.Seek(rec.videoBytes, io.SeekStart)
	require.NoError(t, err)
	_, err = rec.videoFile.Write(make([]byte, 40))
	require.NoError(t, err)
	require.NoError(t, rec.videoFile.Truncate(rec.videoBytes))
	store.Stop(rec, "")

	assert.Len(t, readVideo(t, rec).samples(), 2, "a reader accepts every byte of the file")
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), store.totalBytes())
}

func TestAFailedVideoWriteStopsTheRecordingAtItsLastFragment(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	var reason string
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, OnStop: func(r string) { reason = r }})
	require.NoError(t, err)
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	require.True(t, store.AppendFMP4Sample(rec, videoSample(2_000, true, 20)))
	require.NoError(t, rec.videoFile.Close())
	assert.False(t, store.AppendFMP4Sample(rec, videoSample(4_000, true, 20)))

	assert.False(t, store.IsRunning(rec))
	assert.Contains(t, reason, "could not write it")
	assert.Len(t, readVideo(t, rec).samples(), 1)
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), store.totalBytes())
	assert.Equal(t, int32(1), summaryOf(t, store, "tab").FrameCount, "only stored pictures count")
}

func TestACrashKeepsTheStillsAndTheFrameCountOfAVideo(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	require.Equal(t, int32(0), store.AppendStill(rec, 0, "image/jpeg", bytes.Repeat([]byte{1}, 50_000)))
	require.True(t, store.AppendFMP4Sample(rec, videoSample(2_000, true, 20)))
	require.Equal(t, int32(1), store.AppendStill(rec, 2_000, "image/png", bytes.Repeat([]byte{2}, 50_000)))
	// The crash interrupted the write of a third still.
	require.NoError(t, os.WriteFile(filepath.Join(rec.Dir(), stillsDirName, "000002-4000.jpg.tmp123"), []byte("torn"), 0o600))

	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), reopened.totalBytes(), "every file counts against the quota")
	assert.Equal(t, int32(1), summaryOf(t, reopened, "tab").FrameCount, "one fragment reached the disk")

	res, err := reopened.ReadRecording(t.Context(), BrowserKind, "tab", withTimeline(stillsFrom(rec.ID(), 0, 0)))
	require.NoError(t, err)
	assert.Equal(t, []int64{0, 2_000}, res.GetStillOffsetsMs())
	require.Len(t, res.GetStills(), 2)
	assert.Equal(t, "image/jpeg", res.GetStills()[0].GetMediaType())
	assert.Equal(t, "image/png", res.GetStills()[1].GetMediaType())
	assert.Equal(t, rec.StartUnixMs()+2_000, res.GetStills()[1].GetTimeUnixMs())
	assert.Equal(t, bytes.Repeat([]byte{2}, 50_000), res.GetStills()[1].GetImage())
	assert.Equal(t, int64(2_000), res.GetDurationMs())
}

func TestTheListCountsThePicturesOfAVideo(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec := startVideo(t, store, "tab")
	for i := range int64(60) {
		require.True(t, store.AppendFMP4Sample(rec, videoSample(i*100, i%20 == 0, 20)))
	}
	store.AppendStill(rec, 0, "image/jpeg", []byte("still"))
	assert.Equal(t, int32(60), summaryOf(t, store, "tab").FrameCount, "while it runs")
	store.Stop(rec, "")
	assert.Equal(t, int32(60), summaryOf(t, store, "tab").FrameCount)

	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	assert.Equal(t, int32(60), summaryOf(t, reopened, "tab").FrameCount, "after a restart")

	// A host without an encoder records stills only.
	stills := startVideo(t, store, "stills")
	store.AppendStill(stills, 0, "image/jpeg", []byte("one"))
	store.AppendStill(stills, 100, "image/jpeg", []byte("two"))
	store.Stop(stills, "")
	assert.Equal(t, int32(2), summaryOf(t, store, "stills").FrameCount)
}

func TestAFailedCleanupChargesOnlyTheRemainingStills(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	store.AppendStill(rec, 0, "image/jpeg", make([]byte, 50_000))
	store.setRemoveAll(func(string) error {
		return errors.Join(os.RemoveAll(filepath.Join(rec.Dir(), stillsDirName)), os.ErrPermission)
	})
	store.ForgetTab(BrowserKind, "tab")
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), store.totalBytes())
}

// contractDecoder follows the contract of DecodeRecordingFramesResponse: it
// returns the pictures at or after the start, spaced by the frame rate.
type contractDecoder struct {
	offsets []int64
	image   []byte
	starts  []int64
}

func (*contractDecoder) Available() bool { return true }

func (d *contractDecoder) DecodeFrames(_ context.Context, _ string, start int64, maxFrames, fps int32) ([]DecodedFrame, error) {
	d.starts = append(d.starts, start)
	due := start
	var frames []DecodedFrame
	for _, offset := range d.offsets {
		if offset < due {
			continue
		}
		if len(frames) == int(maxFrames) {
			break
		}
		frames = append(frames, DecodedFrame{OffsetMs: offset, MediaType: "image/jpeg", Image: d.image})
		if fps > 0 {
			due = offset + max(1_000/int64(fps), 33)
		}
	}
	if len(frames) == 0 {
		return nil, &NotFoundError{Message: "no frame at or after the start"}
	}
	return frames, nil
}

func newDecodeFixture(t *testing.T, image []byte, offsets ...int64) (*contractDecoder, func(from int64, limit uint32) *leapmuxv1.MediaRecordingPage) {
	t.Helper()
	decoder := &contractDecoder{offsets: offsets, image: image}
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t), CompanionDecoder: decoder})
	rec := startVideo(t, store, "tab")
	for i, offset := range offsets {
		require.True(t, store.AppendFMP4Sample(rec, videoSample(offset, i == 0, 20)))
	}
	store.Stop(rec, "")
	return decoder, func(from int64, limit uint32) *leapmuxv1.MediaRecordingPage {
		t.Helper()
		res, err := store.ReadRecording(t.Context(), BrowserKind, "tab", decodedFrom(rec.ID(), from, limit, 0))
		require.NoError(t, err)
		return res
	}
}

func TestDecodedPlaybackShowsThePictureThatWasOnScreen(t *testing.T) {
	t.Parallel()
	decoder, read := newDecodeFixture(t, []byte("jpeg"), 500, 10_000)
	for _, tc := range []struct {
		name        string
		from, start int64
		end         bool
	}{
		{"before the first picture", 0, 500, false},
		{"at the first picture", 500, 500, false},
		{"in a static interval", 5_000, 500, false},
		{"after the last picture", 60_000, 10_000, true},
	} {
		res := read(tc.from, 1)
		assert.Equal(t, tc.start, decoder.starts[len(decoder.starts)-1], tc.name)
		require.Len(t, res.GetStills(), 1, tc.name)
		assert.Equal(t, tc.start, res.GetStills()[0].GetOffsetMs(), tc.name)
		assert.Equal(t, tc.end, res.StillsEnd, tc.name)
	}
	assert.Equal(t, int64(10_000), read(5_000, 1).NextOffsetMs, "the next page starts at the next picture")
}

func TestDecodedPlaybackEndsWithTheLastPicture(t *testing.T) {
	t.Parallel()
	// A full page that holds every picture is the last page.
	offsets := make([]int64, DefaultStillLimit)
	for i := range offsets {
		offsets[i] = int64(i) * 100
	}
	_, read := newDecodeFixture(t, []byte("jpeg"), offsets...)
	assert.True(t, read(0, 0).StillsEnd)

	// The frame rate skips the last picture, which stays on screen until the end.
	_, read = newDecodeFixture(t, []byte("jpeg"), 0, 1_000, 1_020)
	first := read(0, 0)
	require.Len(t, first.Stills, 2)
	require.False(t, first.StillsEnd)
	assert.Equal(t, int64(1_020), first.NextOffsetMs)
	last := read(first.NextOffsetMs, 0)
	require.Len(t, last.Stills, 1)
	assert.Equal(t, int64(1_020), last.Stills[0].GetOffsetMs())
	assert.True(t, last.StillsEnd)
}

func TestAPageOfDecodedPicturesStaysWithinTheReadLimit(t *testing.T) {
	t.Parallel()
	offsets := make([]int64, DefaultStillLimit)
	for i := range offsets {
		offsets[i] = int64(i) * 100
	}
	_, read := newDecodeFixture(t, make([]byte, 1<<20), offsets...)
	var got []int64
	for from, pages := int64(0), 0; ; pages++ {
		require.Less(t, pages, 10)
		res := read(from, 0)
		assert.LessOrEqual(t, proto.Size(res), MaxStillReadBytes)
		for _, still := range res.GetStills() {
			got = append(got, still.GetOffsetMs())
		}
		if res.StillsEnd {
			break
		}
		from = res.NextOffsetMs
	}
	assert.Equal(t, offsets, got, "the pages hold each picture once")
}

func TestARecordingWithoutVideoOffersNoDecoder(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t), CompanionDecoder: &contractDecoder{}})
	rec := startVideo(t, store, "tab")
	store.AppendStill(rec, 0, "image/jpeg", []byte("still"))
	store.Stop(rec, "")
	res, err := store.ReadRecording(t.Context(), BrowserKind, "tab", videoBytes(rec.ID(), 0))
	require.NoError(t, err)
	assert.False(t, res.GetCompanionDecodeAvailable())
	_, err = store.ReadRecording(t.Context(), BrowserKind, "tab", decodedFrom(rec.ID(), 0, 0, 0))
	var refused *FailedPreconditionError
	assert.ErrorAs(t, err, &refused)
}

// blockedRemoval is an eviction whose deletion of files waits for release.
type blockedRemoval struct {
	started chan string
	release func()
}

func blockRemovals(t *testing.T, store *Recorder) blockedRemoval {
	t.Helper()
	started, permit := make(chan string, 4), make(chan struct{})
	release := sync.OnceFunc(func() { close(permit) })
	t.Cleanup(release)
	store.setRemoveAll(func(dir string) error {
		started <- dir
		<-permit
		return os.RemoveAll(dir)
	})
	return blockedRemoval{started: started, release: release}
}

// finished runs fn and closes the channel when it returns.
func finished(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

func TestAnEvictionBlocksNoOtherRecording(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 10_000, Clock: testutil.NewQuartzMock(t)})
	old := startVideo(t, store, "old")
	require.True(t, store.AppendFMP4Sample(old, videoSample(0, true, 5_000)))
	store.Stop(old, "")
	other := startVideo(t, store, "other")
	require.True(t, store.AppendFMP4Sample(other, videoSample(0, true, 100)))
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 6_000)))

	removal := blockRemovals(t, store)
	evicting := finished(func() { store.AppendFMP4Sample(rec, videoSample(2_000, true, 100)) })
	assert.Equal(t, old.Dir(), testutil.Receive(t, removal.started, "the eviction"))

	testutil.Receive(t, finished(func() {
		assert.True(t, store.AppendFMP4Sample(other, videoSample(2_000, true, 100)))
		assert.Len(t, store.List(BrowserKind, "other"), 1)
		store.Stop(other, "")
	}), "the work of another recording during the eviction")
	_, _, _, err := store.pinForRead(BrowserKind, "old", old.ID())
	var notFound *NotFoundError
	assert.ErrorAs(t, err, &notFound, "no reader opens files that go away")
	select {
	case <-evicting:
		t.Fatal("the write must wait for its room")
	default:
	}

	removal.release()
	testutil.Receive(t, evicting, "the end of the eviction")
	assert.True(t, store.IsRunning(rec))
	store.Stop(rec, "")
	assert.Equal(t, []int64{0, 2_000}, sampleOffsets(readVideo(t, rec).samples()))
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes())
}

func TestAStopDuringAnEvictionKeepsEachPictureInOrder(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 10_000, Clock: testutil.NewQuartzMock(t)})
	old := startVideo(t, store, "old")
	require.True(t, store.AppendFMP4Sample(old, videoSample(0, true, 5_000)))
	store.Stop(old, "")
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 6_000)))

	removal := blockRemovals(t, store)
	evicting := finished(func() { store.AppendFMP4Sample(rec, videoSample(2_000, true, 100)) })
	testutil.Receive(t, removal.started, "the eviction")
	stopping := finished(func() { store.Stop(rec, "") })
	removal.release()
	testutil.Receive(t, evicting, "the write")
	testutil.Receive(t, stopping, "the stop")

	assert.False(t, store.IsRunning(rec))
	assert.Contains(t, [][]int64{{0}, {0, 2_000}}, sampleOffsets(readVideo(t, rec).samples()),
		"the picture that needed the room is in the file, and the later one only after it")
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes())
}

func TestTwoWritersShareTheRoomOfOneEviction(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 10_000, Clock: testutil.NewQuartzMock(t)})
	old := startVideo(t, store, "old")
	require.True(t, store.AppendFMP4Sample(old, videoSample(0, true, 5_000)))
	store.Stop(old, "")
	first, second := startVideo(t, store, "first"), startVideo(t, store, "second")
	require.True(t, store.AppendFMP4Sample(first, videoSample(0, true, 3_000)))
	require.True(t, store.AppendFMP4Sample(second, videoSample(0, true, 3_000)))

	removal := blockRemovals(t, store)
	writes := []<-chan struct{}{finished(func() { store.AppendFMP4Sample(first, videoSample(2_000, true, 100)) })}
	testutil.Receive(t, removal.started, "the eviction")
	writes = append(writes, finished(func() { store.AppendFMP4Sample(second, videoSample(2_000, true, 100)) }))
	removal.release()
	for _, write := range writes {
		testutil.Receive(t, write, "a write")
	}
	assert.True(t, store.IsRunning(first), "the room arrives for the first writer")
	assert.True(t, store.IsRunning(second), "and for the second one, which did not evict")
	assert.Empty(t, store.List(BrowserKind, "old"))
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes())
}

func TestTheCloseOfATabWaitsForItsEviction(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 10_000, Clock: testutil.NewQuartzMock(t)})
	old := startVideo(t, store, "old")
	require.True(t, store.AppendFMP4Sample(old, videoSample(0, true, 5_000)))
	store.Stop(old, "")
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 6_000)))

	removal := blockRemovals(t, store)
	evicting := finished(func() { store.AppendFMP4Sample(rec, videoSample(2_000, true, 100)) })
	testutil.Receive(t, removal.started, "the eviction")
	closing := finished(func() { store.ForgetTab(BrowserKind, "old") })
	select {
	case <-closing:
		t.Fatal("the close returned while files of the tab remain")
	case <-time.After(25 * time.Millisecond):
	}
	removal.release()
	testutil.Receive(t, evicting, "the write")
	testutil.Receive(t, closing, "the close")
	assert.NoDirExists(t, filepath.Dir(old.Dir()))
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes())
}

func TestAStillNameHoldsItsIndexOffsetAndType(t *testing.T) {
	t.Parallel()
	for _, still := range []storedStill{
		newStoredStill(0, 0, ""),
		newStoredStill(12, 34_567, "image/jpeg"),
		newStoredStill(1_234_567, 1_234_567_890, "image/png"),
	} {
		parsed, ok := parseStillName(still.name)
		require.True(t, ok, still.name)
		assert.Equal(t, still, parsed)
	}
	assert.Equal(t, "000012-34567.jpg", newStoredStill(12, 34_567, "").name)
	for _, name := range []string{"", "000000.jpg", "000000-5.jpg.tmp1234", "000000--5.jpg", "0-5.jpg", "000000-5.gif", "x000000-5.jpg", "000000-9999999999999999999.jpg"} {
		_, ok := parseStillName(name)
		assert.False(t, ok, name)
	}
}

func TestStillsLoadInTheOrderOfTheirIndex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stills, size, err := readStillsDir(dir)
	require.NoError(t, err, "an MJPEG recording has no stills directory")
	assert.Empty(t, stills)
	assert.Zero(t, size)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, stillsDirName, "directory"), 0o700))
	// The order of the names differs from the order of the indexes above 999999.
	for _, index := range []int{1_000_000, 200_000, 7} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, stillsDirName, newStoredStill(index, int64(index), "").name), []byte("12345"), 0o600))
	}
	stills, size, err = readStillsDir(dir)
	require.NoError(t, err)
	require.Len(t, stills, 3)
	assert.Equal(t, []int{7, 200_000, 1_000_000}, []int{stills[0].index, stills[1].index, stills[2].index})
	assert.Equal(t, int64(15), size)
}

func TestAnUnreadableVideoStillCountsAgainstTheQuota(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec := startVideo(t, store, "tab")
	store.Stop(rec, "")
	require.NoError(t, os.WriteFile(filepath.Join(rec.Dir(), videoFileName), []byte("this is no video at all"), 0o600))
	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), reopened.totalBytes())
	assert.Zero(t, summaryOf(t, reopened, "tab").FrameCount)
}

func TestAnEvictionThatFailsTriesTheNextRecording(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 10_000, Clock: clock})
	var old []*Recording
	for _, tab := range []string{"first", "second"} {
		rec := startVideo(t, store, tab)
		require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 3_000)))
		store.Stop(rec, "")
		old = append(old, rec)
	}
	store.setRemoveAll(func(dir string) error {
		if dir == old[0].Dir() {
			return os.ErrPermission
		}
		return os.RemoveAll(dir)
	})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 5_000)))
	require.True(t, store.AppendFMP4Sample(rec, videoSample(2_000, true, 20)))
	assert.Len(t, store.List(BrowserKind, "first"), 1, "the recording that stays on disk stays in the list")
	assert.Empty(t, store.List(BrowserKind, "second"))
	assert.True(t, store.IsRunning(rec))
	store.Stop(rec, "")
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes())
}

func TestAStopEndsTheIdleFlush(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: clock})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	store.Stop(rec, "")
	before, err := os.ReadFile(filepath.Join(rec.Dir(), videoFileName))
	require.NoError(t, err)
	// The mock clock refuses this step while a timer waits.
	clock.Advance(time.Hour).MustWait(t.Context())
	after, err := os.ReadFile(filepath.Join(rec.Dir(), videoFileName))
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// A picture that was captured before the idle flush can arrive after it.
func TestALatePictureEndsTheOneThatTheIdleFlushWrote(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: clock})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	clock.Advance(DefaultFragmentDurationMs * time.Millisecond).MustWait(t.Context())
	require.True(t, store.AppendFMP4Sample(rec, videoSample(1_900, false, 20)))
	store.Stop(rec, "")
	samples := readVideo(t, rec).samples()
	require.Len(t, samples, 2)
	assert.Equal(t, int64(1_900), samples[0].endMs, "two pictures never overlap")
	assert.Equal(t, int64(1_900), samples[1].startMs)
	assert.Equal(t, int64(2_000), samples[1].endMs)
}

// The observer of a stop takes the lock of its manager, whose holder can wait for
// room in the recorder.
func TestTheCloseOfATabNotifiesBeforeItDeletes(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: 9_000, Clock: testutil.NewQuartzMock(t)})
	other := startVideo(t, store, "other")
	require.True(t, store.AppendFMP4Sample(other, videoSample(0, true, 5_000)))
	var manager sync.Mutex
	manager.Lock()
	notified := make(chan struct{})
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, OnStop: func(string) {
		close(notified)
		manager.Lock()
		defer manager.Unlock()
	}})
	require.NoError(t, err)
	require.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 3_000)))
	require.True(t, store.AppendFMP4Sample(rec, videoSample(2_000, true, 20)))
	closing := finished(func() { store.ForgetTab(BrowserKind, "tab") })
	testutil.Receive(t, notified, "the observer")

	// The holder of the manager's lock writes. It must not wait for the close.
	testutil.Receive(t, finished(func() { store.Stop(other, "") }), "the write of the holder")
	manager.Unlock()
	testutil.Receive(t, closing, "the close")
	assert.NoDirExists(t, rec.Dir())
}

func TestAFailedTimelineWriteKeepsTheRecording(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "first"})
	require.NoError(t, rec.timelineFile.Close())
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "lost"})
	assert.True(t, store.AppendFMP4Sample(rec, videoSample(0, true, 20)))
	assert.True(t, store.IsRunning(rec))
	store.Stop(rec, "")
	events := timelineOf(t, store, rec)
	require.Len(t, events, 1)
	assert.Equal(t, "first", events[0].GetLabel())
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), store.totalBytes())
}
