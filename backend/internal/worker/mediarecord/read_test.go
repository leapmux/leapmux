package mediarecord

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// testFormat records two pictures in one of the two formats.
type testFormat struct {
	name   string
	format leapmuxv1.MediaRecordingFormat
	// file holds the pictures.
	file string
}

var testFormats = []testFormat{
	{"mjpeg", leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG, framesFileName},
	{"fmp4", leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, videoFileName},
}

func (f testFormat) record(t *testing.T, store *Recorder, tabID string) *Recording {
	t.Helper()
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: tabID, ByUser: true, Format: f.format})
	require.NoError(t, err)
	t.Cleanup(func() { store.Stop(rec, "") })
	for i, offset := range []int64{0, 2_000} {
		image := bytes.Repeat([]byte{byte(i + 1)}, 5_000)
		if f.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG {
			store.AppendMJPEGFrame(rec, image, rec.StartUnixMs()+offset)
			continue
		}
		require.True(t, store.AppendFMP4Sample(rec, videoSample(offset, true, 5_000)))
		require.Equal(t, int32(i), store.AppendStill(rec, offset, "image/jpeg", image))
	}
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "click"})
	return rec
}

func TestAReadSendsTheStillOffsetsOnlyWithTheTimeline(t *testing.T) {
	t.Parallel()
	for _, format := range testFormats {
		store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
		rec := format.record(t, store, "tab")
		store.Stop(rec, "")
		first, err := store.ReadRecording(t.Context(), BrowserKind, "tab", withTimeline(stillsFrom(rec.ID(), 0, 1)))
		require.NoError(t, err)
		assert.Equal(t, []int64{0, 2_000}, first.GetStillOffsetsMs(), format.name)
		assert.Len(t, first.GetTimeline(), 1, format.name)
		for _, req := range []*leapmuxv1.MediaRecordingRead{stillsFrom(rec.ID(), 1, 0), videoBytes(rec.ID(), 0)} {
			res, err := store.ReadRecording(t.Context(), BrowserKind, "tab", req)
			require.NoError(t, err)
			assert.Empty(t, res.GetStillOffsetsMs(), "%s %+v", format.name, req)
			assert.Empty(t, res.GetTimeline(), "%s %+v", format.name, req)
		}
	}
}

// A read shares the lists of the recording, which still grow.
func TestAReadKeepsItsPicturesWhileTheRecordingGrows(t *testing.T) {
	t.Parallel()
	for _, format := range testFormats {
		store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
		rec := format.record(t, store, "tab")
		writing := finished(func() {
			for i := range int64(200) {
				if format.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG {
					store.AppendMJPEGFrame(rec, binary.BigEndian.AppendUint64(nil, uint64(i)), rec.StartUnixMs()+3_000+i)
				} else {
					store.AppendStill(rec, 3_000+i, "image/jpeg", []byte{byte(i)})
				}
			}
		})
		for range 50 {
			res, err := store.ReadRecording(t.Context(), BrowserKind, "tab", withTimeline(stillsFrom(rec.ID(), 0, 0)))
			require.NoError(t, err)
			assert.GreaterOrEqual(t, len(res.GetStillOffsetsMs()), len(res.GetStills()), format.name)
			assert.Equal(t, []int64{0, 2_000}, res.GetStillOffsetsMs()[:2], format.name)
		}
		// 200 synced still writes + 50 concurrent reads perform real disk I/O, so wait on WallClockContext.
		select {
		case <-writing:
		case <-testutil.WallClockContext(t).Done():
			require.FailNow(t, "timed out waiting for the writer")
		}
		store.Stop(rec, "")
	}
}

func TestAReadWithoutARangeIsRefused(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t), CompanionDecoder: &contractDecoder{offsets: []int64{0, 2_000}, image: []byte("jpeg")}})
	rec := testFormats[1].record(t, store, "tab")
	store.Stop(rec, "")
	for _, tc := range []struct {
		name string
		read *leapmuxv1.MediaRecordingRead
		want string
	}{
		{"no range", &leapmuxv1.MediaRecordingRead{RecordingId: rec.ID(), IncludeTimeline: true}, "the range is missing"},
		{"no recording", stillsFrom("", 0, 0), "is not a recording id"},
		{"a negative time", decodedFrom(rec.ID(), -1, 0, 0), "from_offset_ms must not be negative"},
		{"too many stills", stillsFrom(rec.ID(), 0, MaxStillLimit+1), "limit must be at most 120"},
		{"too many decoded pictures", decodedFrom(rec.ID(), 0, MaxStillLimit+1, 0), "limit must be at most 120"},
	} {
		_, err := store.ReadRecording(t.Context(), BrowserKind, "tab", tc.read)
		var argument *ArgumentError
		if assert.ErrorAs(t, err, &argument, tc.name) {
			assert.Contains(t, argument.Message, tc.want, tc.name)
		}
	}
	_, err := store.ReadRecordingFrame(t.Context(), BrowserKind, "tab", &leapmuxv1.MediaRecordingFrameQuery{RecordingId: rec.ID()})
	var argument *ArgumentError
	if assert.ErrorAs(t, err, &argument, "a frame without a selector") {
		assert.Contains(t, argument.Message, "the frame is missing")
	}
	for _, read := range []*leapmuxv1.MediaRecordingRead{
		videoBytes(rec.ID(), 0),
		stillsFrom(rec.ID(), 1, MaxStillLimit),
		stillsFrom(rec.ID(), math.MaxUint32, 0),
		decodedFrom(rec.ID(), 1_000, 3, 5),
		decodedFrom(rec.ID(), 0, 0, math.MaxUint32),
	} {
		_, err := store.ReadRecording(t.Context(), BrowserKind, "tab", read)
		assert.NoError(t, err, "%v", read)
	}
}

func TestAByteOffsetAfterTheVideoGivesTheEnd(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := testFormats[1].record(t, store, "tab")
	store.Stop(rec, "")
	size := uint64(rec.videoBytes)
	for _, offset := range []uint64{size, size + 1, math.MaxInt64, 1 << 63, math.MaxUint64} {
		res, err := store.ReadRecording(t.Context(), BrowserKind, "tab", videoBytes(rec.ID(), offset))
		require.NoError(t, err, "offset %d", offset)
		assert.Equal(t, int64(size), res.GetVideoBytes(), "offset %d", offset)
		assert.Empty(t, res.GetMp4Bytes(), "offset %d", offset)
	}
	last, err := store.ReadRecording(t.Context(), BrowserKind, "tab", videoBytes(rec.ID(), size-1))
	require.NoError(t, err)
	assert.Len(t, last.GetMp4Bytes(), 1)
}

func TestAnUnknownRecordingOfABrowserTabTellsHowToFindOne(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	for kind, want := range map[Kind]string{
		BrowserKind:  "this tab has no recording abc; list them with `leapmux browser record list`",
		ComputerKind: "this tab has no recording abc",
	} {
		_, err := store.ReadRecordingFrame(t.Context(), kind, "tab", frameByIndex("abc", 0))
		var notFound *NotFoundError
		require.ErrorAs(t, err, &notFound)
		assert.Equal(t, want, notFound.Message)
	}
}

func TestAPageOfStillsStaysWithinTheReadLimit(t *testing.T) {
	t.Parallel()
	for _, format := range testFormats {
		store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
		rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", ByUser: true, Format: format.format})
		require.NoError(t, err)
		add := func(i int64, image []byte) {
			if format.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG {
				store.AppendMJPEGFrame(rec, image, rec.StartUnixMs()+i*100)
			} else {
				require.GreaterOrEqual(t, store.AppendStill(rec, i*100, "image/jpeg", image), int32(0))
			}
		}
		// Without the list of the offsets, both fit in one page.
		half := make([]byte, MaxStillReadBytes/2-100)
		add(0, half)
		add(1, append([]byte{1}, half[1:]...))
		for i := range int64(300) {
			add(2+i, binary.BigEndian.AppendUint64(nil, uint64(i)))
		}
		store.Stop(rec, "")
		for from, pages := 0, 0; ; pages++ {
			require.Less(t, pages, 10)
			res, err := store.ReadRecording(t.Context(), BrowserKind, "tab", withTimeline(stillsFrom(rec.ID(), uint32(from), MaxStillLimit)))
			require.NoError(t, err)
			require.NotEmpty(t, res.Stills)
			assert.LessOrEqual(t, proto.Size(res), MaxStillReadBytes, "%s from %d", format.name, from)
			from += len(res.Stills)
			if res.StillsEnd {
				assert.Equal(t, 302, from, format.name)
				break
			}
		}
	}
}

// The fields beside the picture count also. Here the pictures alone fit in one page.
func TestTheReadLimitCountsEachFieldOfAStill(t *testing.T) {
	t.Parallel()
	const stills = 4
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	for i := range int64(stills) {
		require.GreaterOrEqual(t, store.AppendStill(rec, i*100, "image/jpeg", frameOf((MaxStillReadBytes-60)/stills, byte(i))), int32(0))
	}
	store.Stop(rec, "")
	page, err := store.ReadRecording(t.Context(), BrowserKind, "tab", stillsFrom(rec.ID(), 0, 0))
	require.NoError(t, err)
	assert.Len(t, page.GetStills(), stills-1)
	assert.False(t, page.GetStillsEnd())
	assert.LessOrEqual(t, proto.Size(page), MaxStillReadBytes)
}

func TestAStillThatNoReadCanReturnIsNotStored(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	assert.Equal(t, int32(-1), store.AppendStill(rec, 0, "image/jpeg", make([]byte, MaxStillReadBytes)))
	assert.True(t, store.IsRunning(rec), "the video goes on")
	assert.Equal(t, bytesOnDisk(t, rec.Dir()), store.totalBytes())
	assert.Equal(t, int32(0), store.AppendStill(rec, 0, "image/jpeg", make([]byte, MaxStillReadBytes-100)))
	still, err := store.ReadRecordingFrame(t.Context(), BrowserKind, "tab", frameByIndex(rec.ID(), 0))
	require.NoError(t, err)
	assert.LessOrEqual(t, proto.Size(&leapmuxv1.MediaRecordingPage{Stills: []*leapmuxv1.MediaRecordedStill{still}}), MaxStillReadBytes)
}

func TestADecodedPictureWithoutATypeIsAJPEG(t *testing.T) {
	t.Parallel()
	decoder := &fakeCompanionDecoder{available: true, frames: []DecodedFrame{{OffsetMs: 500, Image: []byte("jpeg")}}}
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t), CompanionDecoder: decoder})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(500, true, 20)))
	store.Stop(rec, "")
	page, err := store.ReadRecording(t.Context(), BrowserKind, "tab", decodedFrom(rec.ID(), 0, 0, 0))
	require.NoError(t, err)
	exact, err := store.ReadRecordingFrame(t.Context(), BrowserKind, "tab", frameByTime(rec.ID(), 500))
	require.NoError(t, err)
	require.Len(t, page.Stills, 1)
	for _, still := range []*leapmuxv1.MediaRecordedStill{page.Stills[0], exact} {
		assert.Equal(t, "image/jpeg", still.GetMediaType())
		assert.Equal(t, rec.StartUnixMs()+500, still.GetTimeUnixMs())
	}
}

func TestAPictureKeepsTheFormThatItsConfigurationStates(t *testing.T) {
	t.Parallel()
	nalu := append([]byte{0x65}, bytes.Repeat([]byte{0xaa}, 299)...)
	// A NAL unit of 300 bytes has the length 0x0000012c, which starts like Annex B.
	lengthPrefixed := append(binary.BigEndian.AppendUint32(nil, uint32(len(nalu))), nalu...)
	annexB := append([]byte{0, 0, 0, 1}, nalu...)
	parameterSets := []byte{0, 0, 0, 1, 0x67, 0x42, 0, 0x1e, 0, 0, 0, 1, 0x68, 0xee}
	for _, tc := range []struct {
		name         string
		config, data []byte
	}{
		{"a configuration record", testAVCConfig, lengthPrefixed},
		{"parameter sets with start codes", parameterSets, annexB},
	} {
		store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
		rec := startVideo(t, store, "tab")
		for _, offset := range []int64{0, 100} {
			// The form holds also for the pictures without a configuration.
			sample := FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: offset, Keyframe: offset == 0, Data: tc.data}
			if offset == 0 {
				sample.CodecConfig = tc.config
			}
			require.True(t, store.AppendFMP4Sample(rec, sample), tc.name)
		}
		store.Stop(rec, "")
		samples := readVideo(t, rec).samples()
		require.Len(t, samples, 2, tc.name)
		assert.Equal(t, lengthPrefixed, samples[0].data, tc.name)
		assert.Equal(t, lengthPrefixed, samples[1].data, tc.name)
		assert.True(t, bytes.Contains(readVideo(t, rec).init, append([]byte("avcC"), testAVCConfig...)), tc.name)
	}
}

func TestAVideoThatTheFileCannotHoldStopsTheRecording(t *testing.T) {
	t.Parallel()
	h264, hevc := leapmuxv1.MediaCodec_MEDIA_CODEC_H264, leapmuxv1.MediaCodec_MEDIA_CODEC_HEVC_444
	picture := []byte{0, 0, 0, 1, 0x65, 0x34}
	for _, tc := range []struct {
		name    string
		samples []FMP4Sample
		stored  int
		reason  string
	}{
		{"HEVC parameter sets with start codes", []FMP4Sample{{Codec: hevc, Keyframe: true, Data: picture, CodecConfig: []byte{0, 0, 0, 1, 0x40, 1}}}, 0, "video format"},
		{"a keyframe without parameter sets", []FMP4Sample{{Codec: h264, Keyframe: true, Data: picture}}, 0, "video format"},
		{"a codec that is no video", []FMP4Sample{{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG, Keyframe: true, Data: picture}}, 0, "video format"},
		{"another codec later", []FMP4Sample{videoSample(0, true, 20), {Codec: hevc, OffsetMs: 100, Keyframe: true, Data: picture}}, 1, "changed its codec"},
		{"another width later", []FMP4Sample{videoSample(0, true, 20), videoSample(100, false, 20), videoOfSize(200, 480, 360)}, 2, "one video file holds one size"},
		{"another height later", []FMP4Sample{videoSample(0, true, 20), videoOfSize(100, 640, 640)}, 1, "one video file holds one size"},
	} {
		store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
		var reasons []string
		rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, OnStop: func(reason string) {
			reasons = append(reasons, reason)
		}})
		require.NoError(t, err)
		last := len(tc.samples) - 1
		for i, sample := range tc.samples {
			assert.Equal(t, i < last, store.AppendFMP4Sample(rec, sample), tc.name)
		}
		assert.False(t, store.IsRunning(rec), tc.name)
		if assert.Len(t, reasons, 1, tc.name) {
			assert.Contains(t, reasons[0], tc.reason, tc.name)
		}
		if tc.stored > 0 {
			assert.Len(t, readVideo(t, rec).samples(), tc.stored, "%s: the pictures before it stay", tc.name)
		}
	}
}

func TestAVideoContinuesWithEachPictureThatTheFileCanHold(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	unknown, predicted := videoOfSize(200, 0, 0), videoSample(300, false, 20)
	predicted.EncodedWidth, predicted.EncodedHeight = 0, 0
	for i, sample := range []FMP4Sample{videoOfSize(0, 640, 360), videoOfSize(100, 640, 360), unknown, predicted} {
		assert.True(t, store.AppendFMP4Sample(rec, sample), "sample %d", i)
	}
	store.Stop(rec, "")
	assert.Len(t, readVideo(t, rec).samples(), 4)

	// The header of a track holds 65535 at most, so two larger sizes are equal in the file.
	rec = startVideo(t, store, "wide")
	assert.True(t, store.AppendFMP4Sample(rec, videoOfSize(0, 70_000, 360)))
	assert.True(t, store.AppendFMP4Sample(rec, videoOfSize(100, 70_000, 360)))
}

func TestTheQuotaMatchesTheDiskInEachFormat(t *testing.T) {
	t.Parallel()
	for _, format := range testFormats {
		root := t.TempDir()
		clock := testutil.NewQuartzMock(t)
		store := NewRecorder(Config{RootDir: root, Clock: clock})
		rec := format.record(t, store, "tab")
		store.Stop(rec, "")
		assert.Equal(t, bytesOnDisk(t, root), store.totalBytes(), "%s: after a stop", format.name)

		reopened := NewRecorder(Config{RootDir: root, Clock: clock})
		reopened.Load(t.Context())
		assert.Equal(t, bytesOnDisk(t, root), reopened.totalBytes(), "%s: after a restart", format.name)

		// The cleanup of a closed tab removes a part of the files and then fails.
		reopened.setRemoveAll(func(string) error {
			return errors.Join(os.RemoveAll(filepath.Join(rec.Dir(), stillsDirName)), os.Remove(filepath.Join(rec.Dir(), timelineFileName)), os.ErrPermission)
		})
		reopened.ForgetTab(BrowserKind, "tab")
		assert.Equal(t, bytesOnDisk(t, root), reopened.totalBytes(), "%s: after a failed cleanup", format.name)
	}
}

func TestALoadChargesTheFilesThatItCannotRead(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the permission bits do not stop this user")
	}
	for _, format := range testFormats {
		for _, tc := range []struct {
			name     string
			damage   func(t *testing.T, path string)
			pictures int
		}{
			{"no read permission", func(t *testing.T, path string) {
				require.NoError(t, os.Chmod(path, 0))
			}, 0},
			{"an incomplete end in a read-only file", func(t *testing.T, path string) {
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				require.NoError(t, os.Truncate(path, int64(len(raw)-1)))
				require.NoError(t, os.Chmod(path, 0o400))
			}, 1},
		} {
			name := format.name + ": " + tc.name
			root := t.TempDir()
			clock := testutil.NewQuartzMock(t)
			store := NewRecorder(Config{RootDir: root, Clock: clock})
			rec := format.record(t, store, "tab")
			store.Stop(rec, "")
			require.NoError(t, os.RemoveAll(filepath.Join(rec.Dir(), stillsDirName)))
			tc.damage(t, filepath.Join(rec.Dir(), format.file))

			reopened := NewRecorder(Config{RootDir: root, Clock: clock})
			reopened.Load(t.Context())
			assert.Equal(t, bytesOnDisk(t, root), reopened.totalBytes(), name)
			assert.Equal(t, int32(tc.pictures), summaryOf(t, reopened, "tab").FrameCount, name)
		}
	}
}

func TestARecordingWithDamagedMetadataBelongsToTheUser(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", AgentTabID: "agent"})
	require.NoError(t, err)
	store.AppendMJPEGFrame(rec, []byte("frame"), rec.StartUnixMs())
	store.Stop(rec, "")
	require.NoError(t, os.WriteFile(filepath.Join(rec.Dir(), metaFileName), []byte(`{"starter":`), 0o600))
	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	loaded := reopened.RecordingByID(BrowserKind, "tab", rec.ID())
	require.NotNil(t, loaded)
	assert.True(t, loaded.ByUser())
	assert.Empty(t, loaded.agentTabID)
	assert.Equal(t, bytesOnDisk(t, root), reopened.totalBytes())
}
