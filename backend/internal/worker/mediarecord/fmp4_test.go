package mediarecord

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// testAVCConfig is an `avcC` configuration record.
var testAVCConfig = []byte{1, 0x42, 0, 0x1e, 0xff, 0xe1, 0, 4, 0x67, 0x42, 0, 0x1e, 1, 0, 2, 0x68, 0xee}

// parsedSample is one sample of a file, as a player reads it: its times come
// from the boxes and its data comes from `mdat`.
type parsedSample struct {
	startMs, endMs int64
	sync           bool
	data           []byte
}

// parsedFMP4 is what an independent reader finds in an fMP4 file. It reads each
// byte, so a hole or a torn box fails the test.
type parsedFMP4 struct {
	init      []byte
	fragments [][]parsedSample
}

func (p parsedFMP4) samples() []parsedSample {
	var all []parsedSample
	for _, fragment := range p.fragments {
		all = append(all, fragment...)
	}
	return all
}

type testBox struct {
	typ  string
	body []byte
}

func parseTestBoxes(t *testing.T, data []byte) []testBox {
	t.Helper()
	var boxes []testBox
	for len(data) > 0 {
		require.GreaterOrEqual(t, len(data), 8, "a box needs a header")
		size := int(binary.BigEndian.Uint32(data))
		require.GreaterOrEqual(t, size, 8, "the size of a box covers its header")
		require.LessOrEqual(t, size, len(data), "a box ends inside its file")
		boxes = append(boxes, testBox{typ: string(data[4:8]), body: data[8:size]})
		data = data[size:]
	}
	return boxes
}

func testBoxBody(t *testing.T, data []byte, typ string) []byte {
	t.Helper()
	for _, box := range parseTestBoxes(t, data) {
		if box.typ == typ {
			return box.body
		}
	}
	t.Fatalf("no %s box", typ)
	return nil
}

func parseTestFMP4(t *testing.T, data []byte) parsedFMP4 {
	t.Helper()
	boxes := parseTestBoxes(t, data)
	require.GreaterOrEqual(t, len(boxes), 2)
	require.Equal(t, "ftyp", boxes[0].typ)
	require.Equal(t, "moov", boxes[1].typ)
	parsed := parsedFMP4{init: data[:16+len(boxes[0].body)+len(boxes[1].body)]}
	fragments := boxes[2:]
	require.Zero(t, len(fragments)%2, "each moof has its mdat")
	for i := 0; i < len(fragments); i += 2 {
		require.Equal(t, "moof", fragments[i].typ)
		require.Equal(t, "mdat", fragments[i+1].typ)
		traf := testBoxBody(t, fragments[i].body, "traf")
		tfdt := testBoxBody(t, traf, "tfdt")
		ticks := binary.BigEndian.Uint64(tfdt[4:])
		trun := testBoxBody(t, traf, "trun")
		count := int(binary.BigEndian.Uint32(trun[4:]))
		media := fragments[i+1].body
		var samples []parsedSample
		for n := range count {
			entry := trun[12+12*n:]
			duration := uint64(binary.BigEndian.Uint32(entry))
			size := int(binary.BigEndian.Uint32(entry[4:]))
			flags := binary.BigEndian.Uint32(entry[8:])
			samples = append(samples, parsedSample{
				startMs: int64(ticks / 90),
				endMs:   int64((ticks + duration) / 90),
				sync:    flags&0x00010000 == 0,
				data:    media[:size],
			})
			media = media[size:]
			ticks += duration
		}
		require.Empty(t, media, "the samples fill the mdat")
		parsed.fragments = append(parsed.fragments, samples)
	}
	return parsed
}

// videoSample is an encoded picture whose payload tells it apart.
func videoSample(offsetMs int64, keyframe bool, size int) FMP4Sample {
	nal := byte(0x41)
	if keyframe {
		nal = 0x65
	}
	data := []byte{0, 0, 0, 1, nal}
	data = binary.BigEndian.AppendUint32(data, uint32(offsetMs)|0x80000000)
	for len(data) < size {
		data = append(data, 0xaa)
	}
	return FMP4Sample{
		Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: offsetMs, Keyframe: keyframe, Data: data,
		EncodedWidth: 640, EncodedHeight: 360, CodecConfig: testAVCConfig,
	}
}

// videoOfSize is a keyframe of another size than the ones of videoSample.
func videoOfSize(offsetMs int64, width, height int) FMP4Sample {
	sample := videoSample(offsetMs, true, 20)
	sample.EncodedWidth, sample.EncodedHeight = width, height
	return sample
}

// sampleOffset is the offset that videoSample stored in the payload.
func sampleOffset(sample parsedSample) int64 {
	return int64(binary.BigEndian.Uint32(sample.data[5:]) &^ 0x80000000)
}

// sampleOffsets lists sampleOffset for each sample.
func sampleOffsets(samples []parsedSample) []int64 {
	offsets := make([]int64, 0, len(samples))
	for _, sample := range samples {
		offsets = append(offsets, sampleOffset(sample))
	}
	return offsets
}

func startVideo(t *testing.T, store *Recorder, tabID string) *Recording {
	t.Helper()
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: tabID, ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	// Close open recording files before t.TempDir removes the directory (required on Windows).
	t.Cleanup(func() { store.Stop(rec, "") })
	return rec
}

func readVideo(t *testing.T, rec *Recording) parsedFMP4 {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(rec.Dir(), videoFileName))
	require.NoError(t, err)
	return parseTestFMP4(t, raw)
}

func TestVideoTrackUsesASampleEntryThatEveryPlayerDecodes(t *testing.T) {
	t.Parallel()
	for codec, want := range map[leapmuxv1.MediaCodec]string{
		leapmuxv1.MediaCodec_MEDIA_CODEC_H264:                      "avc1",
		leapmuxv1.MediaCodec_MEDIA_CODEC_H264_CONSTRAINED_BASELINE: "avc1",
		leapmuxv1.MediaCodec_MEDIA_CODEC_HEVC_444:                  "hvc1",
		leapmuxv1.MediaCodec_MEDIA_CODEC_AV1:                       "av01",
	} {
		muxer, err := NewFMP4Muxer(codec, 640, 360, testAVCConfig)
		require.NoError(t, err)
		moov := testBoxBody(t, muxer.InitSegment(), "moov")
		stbl := testBoxBody(t, testBoxBody(t, testBoxBody(t, testBoxBody(t, moov, "trak"), "mdia"), "minf"), "stbl")
		entries := parseTestBoxes(t, testBoxBody(t, stbl, "stsd")[8:])
		require.Len(t, entries, 1)
		assert.Equal(t, want, entries[0].typ, "codec %v", codec)
	}
}

func TestClipStartsAtAKeyframe(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	// An encoder that gives one keyframe only: every later fragment starts
	// with a predicted picture.
	for offset := int64(0); offset <= 12_000; offset += 500 {
		require.True(t, store.AppendFMP4Sample(rec, videoSample(offset, offset == 0, 20)))
	}
	store.Stop(rec, "")
	require.Greater(t, len(readVideo(t, rec).fragments), 2)

	clip, err := store.ExtractClip(BrowserKind, "tab", rec.ID(), 5_000, 9_000, 0)
	require.NoError(t, err)
	samples := parseTestFMP4(t, clip).samples()
	require.NotEmpty(t, samples)
	assert.True(t, samples[0].sync, "a decoder needs a keyframe first")
	assert.Zero(t, samples[0].startMs, "a clip starts at 0")
	assert.Equal(t, int64(0), sampleOffset(samples[0]))
	assert.GreaterOrEqual(t, sampleOffset(samples[len(samples)-1]), int64(8_500))
	assert.Less(t, sampleOffset(samples[len(samples)-1]), int64(12_000))
}

func TestClipStartsAtTheNearestEarlierKeyframe(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	for offset := int64(0); offset <= 12_000; offset += 500 {
		require.True(t, store.AppendFMP4Sample(rec, videoSample(offset, offset%2_000 == 0, 20)))
	}
	store.Stop(rec, "")
	clip, err := store.ExtractClip(BrowserKind, "tab", rec.ID(), 5_000, 7_000, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{4_000, 4_500, 5_000, 5_500, 6_000, 6_500, 7_000, 7_500}, sampleOffsets(parseTestFMP4(t, clip).samples()),
		"no earlier picture than necessary")
}

func TestClipOfAStaticIntervalShowsThePictureThatWasOnScreen(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: clock})
	rec := startVideo(t, store, "tab")
	for _, offset := range []int64{0, 500, 10_000, 10_500} {
		require.True(t, store.AppendFMP4Sample(rec, videoSample(offset, offset == 0 || offset == 10_000, 20)))
	}
	store.Stop(rec, "")
	video := readVideo(t, rec)
	require.Len(t, video.fragments, 2)
	assert.Equal(t, int64(10_000), video.fragments[0][1].endMs, "a picture lasts until the next one")

	clip, err := store.ExtractClip(BrowserKind, "tab", rec.ID(), 4_000, 14_000, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{0, 500, 10_000, 10_500}, sampleOffsets(parseTestFMP4(t, clip).samples()))

	_, err = store.ExtractClip(BrowserKind, "tab", rec.ID(), 50_000, 60_000, 0)
	assert.NoError(t, err, "a clip after the last picture shows the last picture")
}

func TestClipBeforeTheFirstPictureIsNotFound(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	require.True(t, store.AppendFMP4Sample(rec, videoSample(5_000, true, 20)))
	store.Stop(rec, "")
	for _, end := range []int64{0, 1_000, 5_000} {
		_, err := store.ExtractClip(BrowserKind, "tab", rec.ID(), 0, end, 0)
		var notFound *NotFoundError
		assert.ErrorAs(t, err, &notFound, "end %d", end)
	}
	_, err := store.ExtractClip(BrowserKind, "tab", rec.ID(), 0, 5_001, 0)
	assert.NoError(t, err)
}
