package mediarecord

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type fakeCompanionDecoder struct {
	available bool
	calls     []struct {
		startOffsetMs int64
		maxFrames     int32
		targetFPS     int32
	}
	frames []DecodedFrame
	err    error
}

func (f *fakeCompanionDecoder) Available() bool { return f.available }

func (f *fakeCompanionDecoder) DecodeFrames(_ context.Context, _ string, startOffsetMs int64, maxFrames int32, targetFPS int32) ([]DecodedFrame, error) {
	f.calls = append(f.calls, struct {
		startOffsetMs int64
		maxFrames     int32
		targetFPS     int32
	}{startOffsetMs: startOffsetMs, maxFrames: maxFrames, targetFPS: targetFPS})
	if f.err != nil {
		return nil, f.err
	}
	return f.frames, nil
}

func TestFMP4Recorder_MuxingExtractClipAndExactReadRecordingFrame(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	clk.Set(time.UnixMilli(1_000_000))
	dec := &fakeCompanionDecoder{
		available: true,
		frames: []DecodedFrame{{
			OffsetMs:  1500,
			MediaType: "image/jpeg",
			Image:     []byte{0xff, 0xd8, 0xaa, 0xff, 0xd9},
		}},
	}
	rec := NewRecorder(Config{
		RootDir:          t.TempDir(),
		Clock:            clk,
		CompanionDecoder: dec,
	})

	active, err := rec.Start(StartOptions{Kind: BrowserKind,
		TabID:  "tab-fmp4",
		ByUser: true,
		Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4,
	})
	require.NoError(t, err)

	// Fragment 1: 0..2000ms
	rec.AppendFMP4Sample(active, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 0, DurationMs: 500, Keyframe: true, Data: []byte{0, 0, 1, 0x65, 0x34}, EncodedWidth: 1280, EncodedHeight: 720, CodecConfig: []byte{0, 0, 1, 0x67, 0x42, 0, 0x1e, 0, 0, 1, 0x68, 0xee}})
	rec.AppendFMP4Sample(active, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 1000, DurationMs: 1000, Keyframe: false, Data: []byte("p-1")})
	// Fragment 2: 2000..4000ms (triggers flush of fragment 1)
	rec.AppendFMP4Sample(active, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 2000, DurationMs: 1000, Keyframe: true, Data: []byte("idr-2")})
	rec.AppendFMP4Sample(active, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 3000, DurationMs: 1000, Keyframe: false, Data: []byte("p-3")})

	idx0 := rec.AppendStill(active, 0, "image/jpeg", []byte("still-0"))
	idx1 := rec.AppendStill(active, 2000, "image/jpeg", []byte("still-2000"))
	assert.Equal(t, int32(0), idx0)
	assert.Equal(t, int32(1), idx1)

	// Redacted timeline event must scrub raw typed text and secret fields.
	rec.AppendTimeline(active, &leapmuxv1.MediaTimelineEvent{
		OffsetMs: 1200,
		Kind:     "fill",
		Label:    "Fill password",
		Detail:   "super-secret-password",
	})

	rec.Stop(active, "")

	// Read fMP4 chunk + timeline.
	resp, err := rec.ReadRecording(t.Context(), BrowserKind, "tab-fmp4", withTimeline(videoBytes(active.ID(), 0)))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, resp.GetFormat())
	assert.Positive(t, resp.GetVideoBytes())
	assert.Len(t, resp.GetMp4Bytes(), int(resp.GetVideoBytes()), "one read gives the complete video")
	assert.Equal(t, []int64{0, 2000}, resp.GetStillOffsetsMs())
	assert.True(t, resp.GetCompanionDecodeAvailable())
	require.Len(t, resp.GetTimeline(), 1)
	assert.True(t, resp.GetTimeline()[0].GetRedacted())
	assert.Equal(t, redactedToken, resp.GetTimeline()[0].GetDetail())
	assert.NotContains(t, resp.GetTimeline()[0].String(), "super-secret-password")

	// Parse written fMP4 and verify 2 fragments.
	frags := parseTestFMP4(t, resp.GetMp4Bytes()).fragments
	require.Len(t, frags, 2)
	assert.Equal(t, int64(0), frags[0][0].startMs)
	assert.Equal(t, int64(2000), frags[1][0].startMs)

	// ExtractClip for [2000, 4000] yields a valid standalone fMP4 starting at t=0.
	clip, err := rec.ExtractClip(BrowserKind, "tab-fmp4", active.ID(), 2000, 4000, MaxClipBytes)
	require.NoError(t, err)
	clipFrags := parseTestFMP4(t, clip).fragments
	require.Len(t, clipFrags, 1)
	assert.Equal(t, int64(0), clipFrags[0][0].startMs)

	// Exact ReadRecordingFrame:
	// (a) offset_ms with an indexed still gives that still.
	still2000, err := rec.ReadRecordingFrame(t.Context(), BrowserKind, "tab-fmp4", frameByTime(active.ID(), 2000))
	require.NoError(t, err)
	assert.Equal(t, []byte("still-2000"), still2000.GetImage())
	assert.Empty(t, dec.calls, "exact indexed still match must not call companion decode")

	// (b) offset_ms with no indexed still calls companion DecodeFrames(start=1500, max=1, fps=0).
	off1500 := int64(1500)
	decoded1500, err := rec.ReadRecordingFrame(t.Context(), BrowserKind, "tab-fmp4", frameByTime(active.ID(), off1500))
	require.NoError(t, err)
	assert.Equal(t, []byte{0xff, 0xd8, 0xaa, 0xff, 0xd9}, decoded1500.GetImage())
	assert.Equal(t, active.StartUnixMs()+off1500, decoded1500.GetTimeUnixMs())
	require.Len(t, dec.calls, 1)
	assert.Equal(t, int64(1500), dec.calls[0].startOffsetMs)
	assert.Equal(t, int32(1), dec.calls[0].maxFrames)
	assert.Equal(t, int32(0), dec.calls[0].targetFPS)

	// An exact read must not accept the decoder's next frame.
	missing := off1500 - 1
	_, err = rec.ReadRecordingFrame(t.Context(), BrowserKind, "tab-fmp4", frameByTime(active.ID(), missing))
	var missingErr *NotFoundError
	assert.ErrorAs(t, err, &missingErr)

	// (c) Negative offset_ms returns ArgumentError.
	_, err = rec.ReadRecordingFrame(t.Context(), BrowserKind, "tab-fmp4", frameByTime(active.ID(), -1))
	var argErr *ArgumentError
	assert.ErrorAs(t, err, &argErr)

	// (d) Unavailable companion refuses non-still offset_ms instead of substituting an unrelated still!
	dec.available = false
	_, err = rec.ReadRecordingFrame(t.Context(), BrowserKind, "tab-fmp4", frameByTime(active.ID(), off1500))
	var precondErr *FailedPreconditionError
	assert.ErrorAs(t, err, &precondErr)

	// (e) A decoded range validates its start and normalizes target_fps=0 -> 15 (capped at 30).
	dec.available = true
	_, err = rec.ReadRecording(t.Context(), BrowserKind, "tab-fmp4", decodedFrom(active.ID(), -5, 0, 0))
	assert.ErrorAs(t, err, &argErr)

	fbResp, err := rec.ReadRecording(t.Context(), BrowserKind, "tab-fmp4", decodedFrom(active.ID(), 500, 0, 0))
	require.NoError(t, err)
	assert.Empty(t, fbResp.GetMp4Bytes())
	require.Len(t, fbResp.Stills, 1)
	assert.Equal(t, int32(DefaultDecodeFPS), dec.calls[len(dec.calls)-1].targetFPS)

	_, err = rec.ReadRecording(t.Context(), BrowserKind, "tab-fmp4", decodedFrom(active.ID(), 500, 0, 90))
	require.NoError(t, err)
	assert.Equal(t, int32(MaxDecodeFPS), dec.calls[len(dec.calls)-1].targetFPS)
}

func TestMJPEGRecorder_FullCadenceAndExtractClipRefusal(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	clk.Set(time.UnixMilli(2_000_000))
	root := t.TempDir()
	rec := NewRecorder(Config{RootDir: root, Clock: clk})

	active, err := rec.Start(StartOptions{Kind: BrowserKind,
		TabID:  "tab-mjpeg",
		ByUser: true,
		Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG,
	})
	require.NoError(t, err)

	rec.AppendMJPEGFrame(active, []byte("frame-0"), clk.Now().UnixMilli())
	rec.AppendMJPEGFrame(active, []byte("frame-0"), clk.Now().UnixMilli()) // deduplicated
	clk.Advance(500 * time.Millisecond)
	rec.AppendMJPEGFrame(active, []byte("frame-1"), clk.Now().UnixMilli())
	rec.Stop(active, "")

	// ReadStills returns both distinct frames with total_bytes = 0 and exact still_offsets_ms.
	resp, err := rec.ReadRecording(t.Context(), BrowserKind, "tab-mjpeg", withTimeline(stillsFrom(active.ID(), 0, 0)))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG, resp.GetFormat())
	assert.Equal(t, int64(0), resp.GetVideoBytes())
	assert.Equal(t, []int64{0, 500}, resp.GetStillOffsetsMs())
	require.Len(t, resp.Stills, 2)
	assert.Equal(t, []byte("frame-0"), resp.Stills[0].GetImage())
	assert.Equal(t, []byte("frame-1"), resp.Stills[1].GetImage())
	assert.True(t, resp.StillsEnd)

	// ExtractClip explicitly fails with FailedPrecondition on MJPEG.
	_, err = rec.ExtractClip(BrowserKind, "tab-mjpeg", active.ID(), 0, 500, MaxClipBytes)
	var precondErr *FailedPreconditionError
	require.ErrorAs(t, err, &precondErr)
	assert.Contains(t, precondErr.Message, "recording has no fMP4 video track")

	// Crash recovery reload preserves exact frames and trims a torn trailing frame.
	f, err := os.OpenFile(filepath.Join(active.Dir(), framesFileName), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.Write([]byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0xaa}) // declared 256 bytes, only 1 present
	require.NoError(t, err)
	require.NoError(t, f.Close())

	reloaded := NewRecorder(Config{RootDir: root, Clock: clk})
	reloaded.Load(t.Context())
	frame1, err := reloaded.ReadRecordingFrame(t.Context(), BrowserKind, "tab-mjpeg", frameByIndex(active.ID(), 1))
	require.NoError(t, err)
	assert.Equal(t, []byte("frame-1"), frame1.GetImage())
}

func TestRecorder_UserVsAgentQuotaEviction(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	clk.Set(time.UnixMilli(3_000_000))
	rec := NewRecorder(Config{RootDir: t.TempDir(), Quota: 2048, Clock: clk})

	agentRec, err := rec.Start(StartOptions{Kind: BrowserKind,
		TabID:      "tab-1",
		ByUser:     false,
		AgentTabID: "agent-1",
		Format:     leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG,
	})
	require.NoError(t, err)
	rec.AppendMJPEGFrame(agentRec, make([]byte, 1200), clk.Now().UnixMilli())
	rec.Stop(agentRec, "")

	userRec, err := rec.Start(StartOptions{Kind: BrowserKind,
		TabID:  "tab-2",
		ByUser: true,
		Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG,
	})
	require.NoError(t, err)
	// Appending 1200 bytes to user recording must evict finished agent recording.
	rec.AppendMJPEGFrame(userRec, make([]byte, 1200), clk.Now().UnixMilli())
	rec.Stop(userRec, "")

	assert.Empty(t, rec.List(BrowserKind, "tab-1"), "finished agent recording must be evicted for user recording")
	assert.Len(t, rec.List(BrowserKind, "tab-2"), 1)
}

func TestFMP4RecorderWaitsForAnEncodedKeyframe(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir()})
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "recording", Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	before, err := store.ReadRecording(t.Context(), BrowserKind, rec.tab.id, videoBytes(rec.ID(), 0))
	require.NoError(t, err)
	assert.Empty(t, before.GetMp4Bytes())
	store.AppendFMP4Sample(rec, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 5, Data: []byte{0, 0, 1, 0x41, 0x23}})
	unconfigured, err := store.ReadRecording(t.Context(), BrowserKind, rec.tab.id, videoBytes(rec.ID(), 0))
	require.NoError(t, err)
	assert.Empty(t, unconfigured.GetMp4Bytes())

	keyframe := []byte{0, 0, 0, 1, 0x67, 0x42, 0, 0x1e, 0, 0, 1, 0x68, 0xee, 0, 0, 1, 0x65, 0x34}
	store.AppendFMP4Sample(rec, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 10, Keyframe: true, Data: keyframe})
	store.Stop(rec, "")
	after, err := store.ReadRecording(t.Context(), BrowserKind, rec.tab.id, videoBytes(rec.ID(), 0))
	require.NoError(t, err)
	video := parseTestFMP4(t, after.GetMp4Bytes())
	require.Len(t, video.samples(), 1)
	assert.Equal(t, int64(10), video.samples()[0].startMs)
	assert.True(t, bytes.Contains(video.init, []byte{'a', 'v', 'c', 'C', 1, 0x42, 0, 0x1e, 0xff, 0xe1, 0, 4, 0x67, 0x42, 0, 0x1e, 1, 0, 2, 0x68, 0xee}))
	assert.True(t, bytes.HasSuffix(video.samples()[0].data, []byte{0, 0, 0, 2, 0x65, 0x34}))
}

func TestFMP4RecorderTruncatesOnlyTheTornFragment(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := NewRecorder(Config{RootDir: dir})
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "recording", Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	store.AppendFMP4Sample(rec, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, Keyframe: true, Data: []byte{0, 0, 1, 0x67, 0x42, 0, 0x1e, 0, 0, 1, 0x68, 0xee, 0, 0, 1, 0x65, 0x34}})
	store.AppendFMP4Sample(rec, FMP4Sample{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, OffsetMs: 2000, Keyframe: true, Data: []byte{0, 0, 1, 0x65, 0x45}})
	store.Stop(rec, "")

	path := filepath.Join(rec.Dir(), videoFileName)
	complete, err := os.ReadFile(path)
	require.NoError(t, err)
	layout, err := scanFMP4(bytes.NewReader(complete), int64(len(complete)))
	require.NoError(t, err)
	require.Len(t, layout.fragments, 2)
	// A crash leaves a complete moof and only a prefix of its mdat.
	require.NoError(t, os.Truncate(path, int64(len(complete)-1)))
	reopened := NewRecorder(Config{RootDir: dir})
	reopened.Load(t.Context())
	restored, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, complete[:layout.fragments[1].offset], restored)
	res, err := reopened.ReadRecording(t.Context(), BrowserKind, rec.tab.id, videoBytes(rec.ID(), 0))
	require.NoError(t, err)
	assert.Equal(t, restored, res.GetMp4Bytes())
	assert.Equal(t, int64(len(restored)), res.GetVideoBytes())
	assert.Equal(t, layout.fragments[0].endMs, res.GetDurationMs())
}

func TestExtractClipIncludesTheExactTenMiBLimit(t *testing.T) {
	t.Parallel()
	muxer, err := NewFMP4Muxer(leapmuxv1.MediaCodec_MEDIA_CODEC_H264, 1280, 720, testAVCConfig)
	require.NoError(t, err)
	init := muxer.InitSegment()
	sample := FMP4Sample{Keyframe: true, DurationMs: 33}
	overhead := len(init) + len(buildFragment(1, 0, []FMP4Sample{sample}))
	for _, total := range []int{MaxClipBytes, MaxClipBytes + 1} {
		sample.Data = make([]byte, total-overhead)
		video := append(append([]byte(nil), init...), buildFragment(1, 0, []FMP4Sample{sample})...)
		path := filepath.Join(t.TempDir(), videoFileName)
		require.NoError(t, os.WriteFile(path, video, 0o600))
		clip, err := ExtractClipFromFile(path, 0, 33, MaxClipBytes+1)
		if total == MaxClipBytes {
			require.NoError(t, err)
			assert.Len(t, clip, MaxClipBytes)
		} else {
			var limitErr *FailedPreconditionError
			assert.ErrorAs(t, err, &limitErr)
		}
	}
}

func TestRecordingKindsSeparateTheSameTabID(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewRecorder(Config{RootDir: root})
	browser, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "same"})
	require.NoError(t, err)
	computer, err := store.Start(StartOptions{Kind: ComputerKind, TabID: "same"})
	require.NoError(t, err)
	store.AppendMJPEGFrame(browser, []byte("browser-frame"), browser.StartUnixMs())
	store.AppendMJPEGFrame(computer, []byte("computer-frame"), computer.StartUnixMs())
	store.Stop(browser, "")
	store.Stop(computer, "")

	reopened := NewRecorder(Config{RootDir: root})
	reopened.Load(t.Context())
	_, err = reopened.ReadRecordingFrame(t.Context(), ComputerKind, browser.tab.id, frameByIndex(browser.ID(), 0))
	var notFound *NotFoundError
	assert.ErrorAs(t, err, &notFound)
	reopened.ForgetTab(BrowserKind, browser.tab.id)
	assert.NoDirExists(t, browser.Dir())
	assert.DirExists(t, computer.Dir())
	frame, err := reopened.ReadRecordingFrame(t.Context(), ComputerKind, computer.tab.id, frameByIndex(computer.ID(), 0))
	require.NoError(t, err)
	assert.Equal(t, []byte("computer-frame"), frame.GetImage())
}
