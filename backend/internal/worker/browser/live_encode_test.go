package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

const (
	h264Codec = leapmuxv1.MediaCodec_MEDIA_CODEC_H264
	av1Codec  = leapmuxv1.MediaCodec_MEDIA_CODEC_AV1
	jpegCodec = leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG
)

// liveEncode is one call of fakeLiveEncoder.EncodeLive.
type liveEncode struct {
	codec leapmuxv1.MediaCodec
	data  string
	force bool
}

// fakeLiveEncoder behaves as the companion: an encoded picture is the source
// itself, the first picture of a stream is a keyframe, and EndLive ends the streams of
// the tab.
type fakeLiveEncoder struct {
	mu    sync.Mutex
	calls []liveEncode
	open  map[leapmuxv1.MediaCodec]bool
	ended []string
	// gate holds each EncodeLive until it closes. Nil holds none.
	gate chan struct{}
	err  error
	// result is the codec of the encoded pictures, when it differs from the
	// requested one.
	result leapmuxv1.MediaCodec
	// ignoreForce gives a predicted picture although the caller asked for a keyframe.
	ignoreForce bool
	recording   RecordingEncoder
}

func (e *fakeLiveEncoder) EncodeLive(ctx context.Context, _ string, jpeg []byte, codec leapmuxv1.MediaCodec, force bool) (TranscodedFrame, error) {
	e.mu.Lock()
	e.calls = append(e.calls, liveEncode{codec: codec, data: string(jpeg), force: force})
	if e.open == nil {
		e.open = map[leapmuxv1.MediaCodec]bool{}
	}
	keyframe := (force || !e.open[codec]) && !e.ignoreForce
	e.open[codec] = true
	gate, err := e.gate, e.err
	if e.result != leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED {
		codec = e.result
	}
	e.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return TranscodedFrame{}, ctx.Err()
		}
	}
	if err != nil {
		return TranscodedFrame{}, err
	}
	return TranscodedFrame{Codec: codec, Keyframe: keyframe, Data: jpeg}, nil
}

func (e *fakeLiveEncoder) EndLive(tabID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ended = append(e.ended, tabID)
	clear(e.open)
}

func (e *fakeLiveEncoder) StartRecordingEncoder() (RecordingEncoder, error) {
	if e.recording == nil {
		return nil, errors.New("no recording encoder")
	}
	return e.recording, nil
}

func (e *fakeLiveEncoder) encodes() []liveEncode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.calls)
}

func (e *fakeLiveEncoder) openStreams() []leapmuxv1.MediaCodec {
	e.mu.Lock()
	defer e.mu.Unlock()
	var open []leapmuxv1.MediaCodec
	for codec := range e.open {
		open = append(open, codec)
	}
	return open
}

// liveFixture is an open session with a running screencast and a fake encoder.
type liveFixture struct {
	*sessionFixture
	s       *Session
	p       *Page
	encoder *fakeLiveEncoder
	// frames counts the pictures of push, and sent the ones of emitSizedFrame.
	frames int
	sent   atomic.Int32
}

func newLiveFixture(t *testing.T, clock quartz.Clock, tabID string) *liveFixture {
	t.Helper()
	return liveFixtureOf(t, newSessionFixture(t, clock), tabID)
}

func liveFixtureOf(t *testing.T, f *sessionFixture, tabID string) *liveFixture {
	t.Helper()
	<-f.m.sweepDone
	s := f.session(tabID, "")
	f.open(s)
	// A still patch measures the page before its capture.
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, defaultViewportWidth, defaultViewportHeight, defaultViewportWidth, defaultViewportHeight), nil
	})
	l := &liveFixture{sessionFixture: f, s: s, p: pageOf(t, s, "p1"), encoder: &fakeLiveEncoder{}}
	f.m.SetTranscoder(l.encoder)
	return l
}

func liveConfig(stillPatches bool, codecs ...leapmuxv1.MediaCodec) *leapmuxv1.MediaStreamConfig {
	return &leapmuxv1.MediaStreamConfig{SupportedCodecs: codecs, EnableStillPatches: stillPatches}
}

// watch adds a viewer of the codecs and waits until the screencast restarted for it.
func (l *liveFixture) watch(stillPatches bool, codecs ...leapmuxv1.MediaCodec) *Viewer {
	l.t.Helper()
	v := l.s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	l.t.Cleanup(v.Close)
	v.ApplyUpdate(liveConfig(stillPatches, codecs...), nil)
	// Watch restarts the screencast in a goroutine. This call does it, or waits
	// until that goroutine did.
	l.s.updateScreencast()
	return v
}

// push sends a picture of the page and waits until the page's loop handled it.
func (l *liveFixture) push(data string) {
	l.t.Helper()
	l.frames++
	want := l.frames
	emitFrame(l.sessionFixture, l.p, l.frames, data)
	eventually(l.t, "the acknowledgement of a picture", func() bool {
		return l.server.called("Page.screencastFrameAck") == want
	})
}

// settleEncoder waits until the live encoder has no more work.
func (l *liveFixture) settleEncoder() {
	l.t.Helper()
	eventually(l.t, "the live encoder to become idle", func() bool {
		l.s.mu.Lock()
		defer l.s.mu.Unlock()
		return !l.s.encodeRunning
	})
}

func isKeyframe(frame *leapmuxv1.BrowserMediaFrame) bool {
	return frame.GetPacket().GetVideo().GetKeyframe()
}

func patchPNG(t *testing.T) []byte {
	t.Helper()
	var still bytes.Buffer
	require.NoError(t, png.Encode(&still, image.NewGray(image.Rect(0, 0, 8, 8))))
	return still.Bytes()
}

func TestAnUnchangedPictureOfThePageStartsNoWork(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l := newLiveFixture(t, clock, "tab-static")
	v := l.watch(true, jpegCodec)
	still := patchPNG(t)
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		// Chromium composes the page again for a capture, and sends the picture
		// again to the screencast.
		l.frames++
		emitFrame(l.sessionFixture, l.p, l.frames, "static")
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
	})
	l.push("static")
	first := nextFrame(t, v)
	v.Ack(FrameSeq(first))

	for range 5 {
		clock.Advance(settlePatchDelay).MustWait(t.Context())
	}
	patch := nextFrame(t, v)
	assert.Equal(t, still, patch.GetPacket().GetStillPatch().GetImage(), "the lossless picture arrives")
	v.Ack(FrameSeq(patch))
	assert.Equal(t, 1, l.server.called("Page.captureScreenshot"), "a page that does not change is captured once")
	eventually(t, "both pictures acknowledged to Chromium", func() bool { return l.server.called("Page.screencastFrameAck") == 2 })
	requireNoFrame(t, v)

	// The same picture at another scroll position is news for a viewer, which
	// maps its pointer with the position.
	l.server.emit(l.p.sessionID, "Page.screencastFrame", map[string]any{
		"data":      base64.StdEncoding.EncodeToString([]byte("static")),
		"metadata":  map[string]any{"deviceWidth": 1280, "deviceHeight": 800, "pageScaleFactor": 1, "scrollOffsetY": 90},
		"sessionId": 9,
	})
	assert.InDelta(t, 90, nextFrame(t, v).GetScrollOffsetY(), 0)
}

// emitSizedFrame sends a picture with the size of the page that Chromium puts into its
// metadata. A hook of the fake can call it.
func (l *liveFixture) emitSizedFrame(pageWidth, pageHeight int, data []byte) {
	l.sent.Add(1)
	l.server.emit(l.p.sessionID, "Page.screencastFrame", map[string]any{
		"data":      base64.StdEncoding.EncodeToString(data),
		"metadata":  map[string]any{"deviceWidth": pageWidth, "deviceHeight": pageHeight, "pageScaleFactor": 1, "scrollOffsetY": 25},
		"sessionId": l.sentFrames(),
	})
}

// runClock advances clock by d, and stops at each timer before that.
func runClock(t *testing.T, clock *quartz.Mock, d time.Duration) {
	t.Helper()
	for d > 0 {
		step := d
		if next, ok := clock.Peek(); ok {
			step = min(step, next)
		}
		clock.Advance(step).MustWait(t.Context())
		d -= step
	}
}

func (l *liveFixture) castRevision() uint64 {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return l.s.castRevision
}

func (l *liveFixture) sentFrames() int { return l.frames + int(l.sent.Load()) }

func TestAStillPatchShowsThePartOfThePageThatIsVisibleNow(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l := newLiveFixture(t, clock, "tab-still-clip")
	// The scrollbars take 15 px. The metadata of emitFrame has an older scroll position.
	l.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(33, 401, defaultViewportWidth-15, defaultViewportHeight-15, 2000, 5000), nil
	})
	shots := make(chan capturedShot, 1)
	still := patchPNG(t)
	l.server.hook("Page.captureScreenshot", func(raw json.RawMessage) (any, error) {
		var shot capturedShot
		err := json.Unmarshal(raw, &shot)
		shots <- shot
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, err
	})
	l.watch(true, jpegCodec)
	l.push("page")
	clock.Advance(settlePatchDelay).MustWait(t.Context())
	shot := testutil.Receive(t, shots, "the capture")
	assert.Equal(t, "png", shot.Format)
	assert.False(t, shot.CaptureBeyondViewport, "the scrollbars stay as they are")
	assert.Equal(t, [5]float64{33, 401, defaultViewportWidth, defaultViewportHeight, 1},
		[5]float64{shot.Clip.X, shot.Clip.Y, shot.Clip.Width, shot.Clip.Height, shot.Clip.Scale},
		"without the clip, Chromium scales the page, and each click misses its target")
}

// scaledFixture is a liveFixture whose page has a device scale factor of 2. Its
// screencast sends the pictures of the returned function only while it runs, and a new
// one starts with a picture, as in Chromium.
func scaledFixture(t *testing.T, clock quartz.Clock, tabID string) (l *liveFixture, show func(data string), still []byte) {
	t.Helper()
	l = newLiveFixture(t, clock, tabID)
	show, still = l.scale(2)
	return l, show, still
}

func (l *liveFixture) scale(factor float64) (show func(data string), still []byte) {
	t := l.t
	t.Helper()
	require.NoError(t, l.s.setViewport(t.Context(), &leapmuxv1.BrowserViewport{Width: 400, Height: 250, DeviceScaleFactor: factor}))
	var mu sync.Mutex
	running, page := false, ""
	emit := func() {
		if running && page != "" {
			l.emitSizedFrame(400, 250, []byte(page))
		}
	}
	l.server.hook("Page.startScreencast", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		running = true
		emit()
		return nil, nil
	})
	l.server.hook("Page.stopScreencast", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		running = false
		return nil, nil
	})
	show = func(data string) {
		mu.Lock()
		defer mu.Unlock()
		page = data
		emit()
	}
	still = patchPNG(t)
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
	})
	return show, still
}

// waitHandled waits until the page's loop handled each picture. The timer of the still
// patch then runs, so a test can advance its clock.
func (l *liveFixture) waitHandled() {
	l.t.Helper()
	eventually(l.t, "the acknowledgement of each picture", func() bool {
		return l.server.called("Page.screencastFrameAck") == l.sentFrames()
	})
}

func TestTheScreencastStopsForAStillThatChangesTheScaleOfThePage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		scale    float64
		windowed bool
		want     []string
	}{
		"a headless page at scale 1":     {scale: 1, want: []string{"Page.captureScreenshot"}},
		"a headless page at scale 2":     {scale: 2, want: []string{"Page.stopScreencast", "Page.captureScreenshot", "Runtime.evaluate", "Page.startScreencast"}},
		"a page in a window, at scale 1": {scale: 1, windowed: true, want: []string{"Page.stopScreencast", "Page.captureScreenshot", "Runtime.evaluate", "Page.startScreencast"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			fixture := newSessionFixture(t, clock)
			if tc.windowed {
				fixture.startWithWindows()
			}
			l := liveFixtureOf(t, fixture, "tab-still-pause")
			show, still := l.scale(tc.scale)
			v := l.watch(true, jpegCodec)
			show("page")
			v.Ack(FrameSeq(nextFrame(t, v)))
			l.waitHandled()
			methods := []string{"Page.stopScreencast", "Page.captureScreenshot", "Runtime.evaluate", "Page.startScreencast"}
			from := len(l.server.callLog(methods...))
			revision := l.castRevision()
			for range 5 {
				runClock(t, clock, settlePatchDelay)
				l.waitHandled()
			}
			var got []string
			for _, call := range l.server.callLog(methods...)[from:] {
				got = append(got, call.method)
			}
			assert.Equal(t, tc.want, got, "a page that does not change is captured once")
			assert.Equal(t, revision, l.castRevision(), "the encoder continues its stream")
			patch := nextFrame(t, v)
			assert.Equal(t, still, patch.GetPacket().GetStillPatch().GetImage(), "the lossless picture stays after the same picture came again")
			v.Ack(FrameSeq(patch))
			requireNoFrame(t, v)
		})
	}
}

// Chromium sends no picture of some changes that a page makes during a capture.
func TestAChangeOfThePageDuringAStillReachesTheViewerAndTheRecording(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l, show, still := scaledFixture(t, clock, "tab-still-change")
	l.encoder.recording = &recordingBoundaryEncoder{}
	require.NoError(t, l.m.recorder.start(l.s, userActor))
	rec := l.s.currentRecording()
	v := l.watch(true, jpegCodec)
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		show("after")
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
	})
	// next acknowledges each frame as a pane does, because the third one needs credit.
	next := func() *leapmuxv1.BrowserMediaFrame {
		frame := nextFrame(t, v)
		v.Ack(FrameSeq(frame))
		return frame
	}
	show("before")
	assert.Equal(t, "before", string(frameData(next())))
	l.waitHandled()
	clock.Advance(settlePatchDelay).MustWait(t.Context())
	changed := next()
	if changed.GetPacket().GetStillPatch() != nil {
		// The still of the earlier picture can go out before the page's loop handles the
		// change.
		changed = next()
	}
	assert.Equal(t, "after", string(frameData(changed)))
	l.waitHandled()
	rec.drainWriter()
	assert.Equal(t, 2, frameCount(l.m.recorder, rec), "the recording has both pictures of the page")
}

func TestAScreencastThatCannotResumeAfterAStillStartsWithTheNextChange(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l, show, _ := scaledFixture(t, clock, "tab-still-resume")
	v := l.watch(true, jpegCodec)
	show("page")
	v.Ack(FrameSeq(nextFrame(t, v)))
	l.waitHandled()
	l.server.hook("Page.startScreencast", func(json.RawMessage) (any, error) { return nil, errors.New("Unable to start screencast") })
	clock.Advance(settlePatchDelay).MustWait(t.Context())
	starts := l.server.called("Page.startScreencast")
	l.s.updateScreencast()
	assert.Equal(t, starts+1, l.server.called("Page.startScreencast"), "the session does not count the failed screencast as running")
}

func TestAnUnchangedPictureReachesANewViewer(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-static-join")
	first := l.watch(false, jpegCodec)
	l.push("static")
	assert.Equal(t, "static", string(frameData(nextFrame(t, first))))
	second := l.watch(false, jpegCodec)
	l.push("static")
	assert.Equal(t, "static", string(frameData(nextFrame(t, second))))
}

func TestAViewerWithoutCreditGetsTheNewestPictureLater(t *testing.T) {
	t.Parallel()
	for name, stillPatches := range map[string]bool{"without still patches": false, "with still patches": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			l := newLiveFixture(t, clock, "tab-behind")
			still := patchPNG(t)
			l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
				return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
			})
			v := l.watch(stillPatches, h264Codec)
			l.push("first")
			eventually(t, "the first picture encoded", func() bool { return len(l.encoder.encodes()) == 1 })
			l.push("skipped")
			l.push("final")
			// The page changes no more. The viewer did not read the first picture yet.
			if stillPatches {
				clock.Advance(settlePatchDelay).MustWait(t.Context())
				require.Equal(t, 1, l.server.called("Page.captureScreenshot"))
			}
			first := nextFrame(t, v)
			assert.Equal(t, "first", string(frameData(first)))
			v.Ack(FrameSeq(first))
			final := nextFrame(t, v)
			assert.Equal(t, "final", string(frameData(final)))
			assert.Equal(t, h264Codec, final.GetPacket().GetVideo().GetCodec())
			assert.False(t, isKeyframe(final), "the encoder continued from the picture that the viewer has")
			v.Ack(FrameSeq(final))
			if stillPatches {
				patch := nextFrame(t, v)
				assert.Equal(t, still, patch.GetPacket().GetStillPatch().GetImage())
				v.Ack(FrameSeq(patch))
			}
			requireNoFrame(t, v)
		})
	}
}

func TestAKeyframeRequestOnAStaticPageSendsThePictureAgain(t *testing.T) {
	t.Parallel()
	for name, codec := range map[string]leapmuxv1.MediaCodec{"video": h264Codec, "jpeg": jpegCodec} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			l := newLiveFixture(t, clock, "tab-lost-picture")
			still := patchPNG(t)
			l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
				return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
			})
			v := l.watch(true, codec)
			l.push("static")
			frame := nextFrame(t, v)
			v.Ack(FrameSeq(frame))
			clock.Advance(settlePatchDelay).MustWait(t.Context())
			patch := nextFrame(t, v)
			require.NotNil(t, patch.GetPacket().GetStillPatch())

			v.ApplyUpdate(nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: FrameSeq(patch), RequestKeyframe: true})
			again := nextFrame(t, v)
			assert.Equal(t, "static", string(frameData(again)))
			assert.True(t, isKeyframe(again))
			v.Ack(FrameSeq(again))
			clock.Advance(settlePatchDelay).MustWait(t.Context())
			assert.NotNil(t, nextFrame(t, v).GetPacket().GetStillPatch(), "the lossless picture follows again")
		})
	}
}

// A page whose decoder gives up a codec sends its new codecs and a request for a keyframe
// together. A keyframe in the old codec is of no use to it.
func TestANewCodecWithAKeyframeRequestGivesAKeyframeInThatCodec(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-gave-up-codec")
	v := l.watch(false, av1Codec, h264Codec)
	l.push("static")
	first := nextFrame(t, v)
	require.Equal(t, av1Codec, first.GetPacket().GetVideo().GetCodec())
	v.Ack(FrameSeq(first))
	l.settleEncoder()

	v.ApplyUpdate(liveConfig(false, h264Codec), &leapmuxv1.MediaFeedback{RequestKeyframe: true})
	next := nextFrame(t, v)
	assert.Equal(t, h264Codec, next.GetPacket().GetVideo().GetCodec())
	assert.True(t, isKeyframe(next))
	assert.Equal(t, "static", string(frameData(next)))
	v.Ack(FrameSeq(next))
	l.settleEncoder()
	requireNoFrame(t, v)
	assert.Len(t, l.encoder.encodes(), 2, "no encode in the codec that the page gave up")
}

func TestAnUpdateWithoutAReportKeepsTheDepthOfTheDecodeQueue(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-full-decoder")
	v := l.watch(false, h264Codec)
	l.push("one")
	first := nextFrame(t, v)
	v.ApplyUpdate(nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: FrameSeq(first), DecodeQueueDepth: maxAdaptiveFramesInFlight})
	v.ApplyUpdate(liveConfig(false, h264Codec), nil)
	l.push("two")
	l.settleEncoder()
	requireNoFrame(t, v)
	v.ApplyUpdate(nil, &leapmuxv1.MediaFeedback{})
	assert.Equal(t, "two", string(frameData(nextFrame(t, v))))
}

func TestAViewerThatEnablesStillPatchesOnAStaticPageGetsOne(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l := newLiveFixture(t, clock, "tab-late-config")
	still := patchPNG(t)
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
	})
	v := l.watch(false, jpegCodec)
	l.push("static")
	v.Ack(FrameSeq(nextFrame(t, v)))
	v.ApplyUpdate(liveConfig(true, jpegCodec), nil)
	clock.Advance(settlePatchDelay).MustWait(t.Context())
	assert.Equal(t, still, frameData(nextFrame(t, v)))
}

func TestARefusedPictureForcesNoKeyframe(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-slow-link")
	v := l.watch(false, h264Codec)
	var delivered []string
	for _, group := range [][]string{{"1", "2", "3"}, {"4", "5", "6"}, {"7", "8", "9"}} {
		for _, data := range group {
			l.push(data)
		}
		for {
			var frame *leapmuxv1.BrowserMediaFrame
			select {
			case frame = <-v.Frames():
			case <-time.After(50 * time.Millisecond):
			}
			if frame == nil {
				break
			}
			delivered = append(delivered, string(frameData(frame)))
			v.Ack(FrameSeq(frame))
		}
	}
	calls := l.encoder.encodes()
	require.NotEmpty(t, calls)
	for i, call := range calls {
		assert.Equal(t, i == 0, call.force, "encode %d of %q", i, call.data)
	}
	require.NotEmpty(t, delivered)
	assert.Equal(t, "9", delivered[len(delivered)-1])
}

func TestAViewerThatMissedAnEncodedPictureResumesAtAKeyframe(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-two-speeds")
	slow, fast := l.watch(false, h264Codec), l.watch(false, h264Codec)
	l.push("1")
	assert.True(t, isKeyframe(nextFrame(t, fast)))
	// The slow viewer does not read, so the encoder advances without it.
	l.push("2")
	second := nextFrame(t, fast)
	assert.False(t, isKeyframe(second))
	first := nextFrame(t, slow)
	assert.Equal(t, "1", string(frameData(first)))
	slow.Ack(FrameSeq(first))
	resumed := nextFrame(t, slow)
	assert.Equal(t, "2", string(frameData(resumed)), "the page is static now")
	assert.True(t, isKeyframe(resumed))
	requireNoFrame(t, fast)

	// The keyframe for the slow viewer moved the encoder on.
	fast.Ack(FrameSeq(second))
	slow.Ack(FrameSeq(resumed))
	l.push("3")
	assert.True(t, isKeyframe(nextFrame(t, fast)))
	assert.True(t, isKeyframe(nextFrame(t, slow)))
	assert.Len(t, l.encoder.encodes(), 4, "one encode serves both viewers")
}

func TestAStalledEncoderDelaysNoOtherEventOfThePage(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-stalled")
	l.encoder.gate = make(chan struct{})
	release := sync.OnceFunc(func() { close(l.encoder.gate) })
	defer release()
	video, jpeg := l.watch(false, h264Codec), l.watch(false, jpegCodec)
	l.push("one")
	eventually(t, "the encoder to start", func() bool { return len(l.encoder.encodes()) == 1 })
	l.server.emit(l.p.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "now"})
	eventuallyWithin(t, 2*time.Second, "the dialog while the encoder is busy", func() bool { return l.p.Dialog() != nil })
	assert.Equal(t, "one", string(frameData(nextFrame(t, jpeg))))
	l.push("two")
	assert.Equal(t, "two", string(frameData(nextFrame(t, jpeg))), "a JPEG viewer does not wait for the encoder")

	release()
	first := nextFrame(t, video)
	assert.Equal(t, "one", string(frameData(first)))
	video.Ack(FrameSeq(first))
	assert.Equal(t, "two", string(frameData(nextFrame(t, video))))
}

func TestAFailedEncodeFallsBackToJPEG(t *testing.T) {
	t.Parallel()
	for name, configure := range map[string]func(*fakeLiveEncoder){
		"an error":                           func(e *fakeLiveEncoder) { e.err = errors.New("the encoder failed") },
		"no keyframe although one is needed": func(e *fakeLiveEncoder) { e.ignoreForce = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLiveFixture(t, nil, "tab-fallback")
			configure(l.encoder)
			v := l.watch(false, h264Codec)
			l.push("one")
			frame := nextFrame(t, v)
			assert.Equal(t, "one", string(frameData(frame)))
			assert.Equal(t, jpegCodec, frame.GetPacket().GetVideo().GetCodec())
			v.Ack(FrameSeq(frame))

			l.encoder.mu.Lock()
			l.encoder.err, l.encoder.ignoreForce = nil, false
			l.encoder.mu.Unlock()
			l.push("two")
			frame = nextFrame(t, v)
			assert.Equal(t, h264Codec, frame.GetPacket().GetVideo().GetCodec())
			assert.True(t, isKeyframe(frame), "the video resumes at a keyframe")
		})
	}
}

func TestTheLastViewerOfAnEncodedStreamEndsIt(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(*liveFixture, *Viewer){
		"the viewer closes":       func(_ *liveFixture, v *Viewer) { v.Close() },
		"the pane hides":          func(_ *liveFixture, v *Viewer) { v.Resize(ViewSize{}) },
		"the viewer goes to JPEG": func(_ *liveFixture, v *Viewer) { v.ApplyUpdate(liveConfig(false, jpegCodec), nil) },
		"the tab closes":          func(l *liveFixture, _ *Viewer) { l.m.CloseSession(l.s.UserID(), l.s.TabID()) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLiveFixture(t, nil, "tab-end-live")
			v, other := l.watch(false, h264Codec), l.watch(false, h264Codec)
			l.push("one")
			nextFrame(t, v)
			nextFrame(t, other)
			other.Close()
			l.push("two")
			nextFrame(t, v)
			assert.Equal(t, []leapmuxv1.MediaCodec{h264Codec}, l.encoder.openStreams(), "the stream has a viewer")

			leave(l, v)
			eventuallyWithin(t, 2*time.Second, "the end of the stream", func() bool { return len(l.encoder.openStreams()) == 0 })
			l.encoder.mu.Lock()
			defer l.encoder.mu.Unlock()
			assert.Equal(t, []string{"tab-end-live"}, l.encoder.ended)
		})
	}
}

func TestTheEndOfOneCodecKeepsTheOtherOneDecodable(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-two-codecs")
	h264, av1 := l.watch(false, h264Codec), l.watch(false, av1Codec)
	l.push("one")
	assert.True(t, isKeyframe(nextFrame(t, h264)))
	assert.True(t, isKeyframe(nextFrame(t, av1)))
	h264.Close()
	eventuallyWithin(t, 2*time.Second, "the end of the streams of the tab", func() bool { return len(l.encoder.openStreams()) == 0 })
	l.push("two")
	frame := nextFrame(t, av1)
	assert.Equal(t, "two", string(frameData(frame)))
	assert.True(t, isKeyframe(frame), "the remaining viewer resumes at a keyframe of the new encoder")
	assert.Equal(t, []leapmuxv1.MediaCodec{av1Codec}, l.encoder.openStreams())
}

func TestAStalledEncodeAfterTheLastViewerOpensNoStreamAgain(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-late-encode")
	l.encoder.gate = make(chan struct{})
	v := l.watch(false, h264Codec)
	l.push("one")
	eventually(t, "the encoder to start", func() bool { return len(l.encoder.encodes()) == 1 })
	v.Close()
	close(l.encoder.gate)
	eventuallyWithin(t, 2*time.Second, "the end of the stream", func() bool { return len(l.encoder.openStreams()) == 0 })
	l.s.updateScreencast()
	assert.Len(t, l.encoder.encodes(), 1)
}

// eventuallyWithin is eventually with a limit for a state that a defect delays.
func eventuallyWithin(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	require.Eventually(t, cond, limit, 5*time.Millisecond, "timed out waiting for %s", what)
}
