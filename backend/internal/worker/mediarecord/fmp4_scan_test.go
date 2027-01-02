package mediarecord

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// countingReaderAt counts the bytes that a reader asks for.
type countingReaderAt struct {
	io.ReaderAt
	bytes int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.bytes += int64(len(p))
	return c.ReaderAt.ReadAt(p, off)
}

// muxVideo builds a file with a fragment for each list of samples.
func muxVideo(t *testing.T, fragments ...[]FMP4Sample) []byte {
	t.Helper()
	muxer, err := NewFMP4Muxer(leapmuxv1.MediaCodec_MEDIA_CODEC_H264, 640, 360, testAVCConfig)
	require.NoError(t, err)
	video := muxer.InitSegment()
	for _, samples := range fragments {
		for _, sample := range samples {
			muxer.AddSample(sample)
		}
		size := muxer.pendingBytes()
		fragment := muxer.FlushFragment()
		require.Len(t, fragment, int(size))
		video = append(video, fragment...)
	}
	return video
}

func TestScanReadsTheStructureAndNotThePictures(t *testing.T) {
	t.Parallel()
	var fragments [][]FMP4Sample
	for i := range int64(32) {
		fragments = append(fragments, []FMP4Sample{videoSample(i*2_000, true, 200_000), videoSample(i*2_000+1_000, false, 100_000)})
	}
	video := muxVideo(t, fragments...)
	reader := &countingReaderAt{ReaderAt: bytes.NewReader(video)}
	layout, err := scanFMP4(reader, int64(len(video)))
	require.NoError(t, err)
	assert.Less(t, reader.bytes, int64(len(video)/100))

	assert.Equal(t, int64(len(video)), layout.validBytes)
	require.Len(t, layout.fragments, 32)
	last := layout.fragments[31]
	assert.Equal(t, int64(len(video)), last.offset+last.size)
	assert.Equal(t, []int64{62_000, 63_000}, last.sampleOffsetsMs)
	assert.Equal(t, int64(62_000), last.startMs)
	assert.Equal(t, int64(63_000+defaultSampleDurationMs), last.endMs)
	assert.Len(t, layout.sampleOffsetsMs(), 64)
}

func TestScanReportsWhereADecoderCanStart(t *testing.T) {
	t.Parallel()
	video := muxVideo(t,
		[]FMP4Sample{videoSample(0, true, 20), videoSample(100, false, 20)},
		[]FMP4Sample{videoSample(200, false, 20), videoSample(300, true, 20)},
	)
	layout, err := scanFMP4(bytes.NewReader(video), int64(len(video)))
	require.NoError(t, err)
	require.Len(t, layout.fragments, 2)
	assert.True(t, layout.fragments[0].startsWithSync)
	assert.False(t, layout.fragments[1].startsWithSync, "a later keyframe of the fragment does not help a decoder that starts at its first sample")
}

func TestScanStopsAtAnIncompleteFragment(t *testing.T) {
	t.Parallel()
	video := muxVideo(t, []FMP4Sample{videoSample(0, true, 20)}, []FMP4Sample{videoSample(100, true, 20)})
	whole, err := scanFMP4(bytes.NewReader(video), int64(len(video)))
	require.NoError(t, err)
	second := whole.fragments[1].offset
	for size := second; size < int64(len(video)); size++ {
		layout, err := scanFMP4(bytes.NewReader(video[:size]), size)
		require.NoError(t, err, "size %d", size)
		assert.Equal(t, second, layout.validBytes, "size %d", size)
		assert.Len(t, layout.fragments, 1, "size %d", size)
	}
	// A crash can extend a file before its data arrives.
	hole := append(bytes.Clone(video), make([]byte, 4_096)...)
	layout, err := scanFMP4(bytes.NewReader(hole), int64(len(hole)))
	require.NoError(t, err)
	assert.Equal(t, int64(len(video)), layout.validBytes)
}

func TestScanRefusesAFileThatIsNoRecordedVideo(t *testing.T) {
	t.Parallel()
	video := muxVideo(t, []FMP4Sample{videoSample(0, true, 20)})
	layout, err := scanFMP4(bytes.NewReader(video), int64(len(video)))
	require.NoError(t, err)
	fragment := video[layout.initBytes:]
	ftyp := video[:binary.BigEndian.Uint32(video)]
	otherFlags := bytes.Replace(bytes.Clone(video), []byte("trun\x00\x00\x07\x01"), []byte("trun\x00\x00\x02\x01"), 1)
	tooManySamples := bytes.Replace(bytes.Clone(video), []byte("trun\x00\x00\x07\x01\x00\x00\x00\x01"), []byte("trun\x00\x00\x07\x01\xff\xff\xff\xff"), 1)
	for name, data := range map[string][]byte{
		"empty":                       nil,
		"text":                        []byte("this is no video at all"),
		"no moov":                     ftyp,
		"a fragment before the moov":  append(bytes.Clone(ftyp), fragment...),
		"other fields of the samples": otherFlags,
		"more samples than the box":   tooManySamples,
	} {
		_, err := scanFMP4(bytes.NewReader(data), int64(len(data)))
		assert.Error(t, err, name)
	}
}

func TestABoxHeaderCanHoldALargeSize(t *testing.T) {
	t.Parallel()
	large := func(size uint64) []byte {
		return binary.BigEndian.AppendUint64([]byte{0, 0, 0, 1, 'm', 'd', 'a', 't'}, size)
	}
	header, ok := parseBoxHeader(large(5 << 30))
	require.True(t, ok)
	assert.Equal(t, boxHeader{typ: "mdat", size: 5 << 30, headerBytes: 16}, header)
	for _, size := range []uint64{0, 15, math.MaxInt64 + 1, math.MaxUint64} {
		_, ok := parseBoxHeader(large(size))
		assert.False(t, ok, "size %d", size)
	}
	_, ok = parseBoxHeader(large(16)[:12])
	assert.False(t, ok, "an incomplete header")
}

func TestThePictureAtATimeIsTheLastOneThatStarted(t *testing.T) {
	t.Parallel()
	offsets := []int64{100, 200, 300}
	for offset, want := range map[int64]int{0: 0, 99: 0, 100: 0, 199: 0, 200: 1, 299: 1, 300: 2, math.MaxInt64: 2} {
		assert.Equal(t, want, sampleAt(offsets, offset), "offset %d", offset)
	}
	assert.Equal(t, 0, firstSampleAfter(offsets, 99))
	assert.Equal(t, 1, firstSampleAfter(offsets, 100))
	assert.Equal(t, 3, firstSampleAfter(offsets, 300))
}

func TestADurationFitsItsField(t *testing.T) {
	t.Parallel()
	assert.Equal(t, uint32(90), durationTicks(0))
	assert.Equal(t, uint32(90), durationTicks(-5))
	assert.Equal(t, uint32(180_000), durationTicks(2_000))
	assert.Equal(t, uint32(math.MaxUint32), durationTicks(14*3_600_000))
}
