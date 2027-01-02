package browser

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"sync"
	"testing"
	"time"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestWindowStillOnlySeedsTheCurrentCast(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		duringCapture func(*Session, *Page)
		wantJPEG      string
	}{
		{
			name: "a live frame arrives",
			duringCapture: func(_ *Session, p *Page) {
				p.onScreencastFrame(&cdppage.EventScreencastFrame{Data: []byte("live"), SessionID: 1})
			},
			wantJPEG: "live",
		},
		{
			name: "the active page changes",
			duringCapture: func(s *Session, _ *Page) {
				s.mu.Lock()
				s.setActivePageLocked("")
				s.mu.Unlock()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			f := newSessionFixture(t, clock)
			s := f.session("tab-window-still-race", "")
			f.open(s)
			p := pageOf(t, s, "p1")
			seed := &screencast{page: p, width: 800, height: 600}
			viewer := &Viewer{s: s, view: ViewSize{Width: 800, Height: 600, DPR: 1}, frames: make(chan *leapmuxv1.BrowserMediaFrame, 1)}
			s.mu.Lock()
			s.viewers = map[*Viewer]struct{}{viewer: {}}
			s.cast = *seed
			s.windowFrameSeed = seed
			s.mu.Unlock()
			defer viewer.Close()

			var still bytes.Buffer
			require.NoError(t, jpeg.Encode(&still, image.NewGray(image.Rect(0, 0, 8, 8)), nil))
			f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
				return layoutMetricsAnswer(0, 0, 800, 600, 800, 600), nil
			})
			requested, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
				close(requested)
				<-resume
				return map[string]any{"data": base64.StdEncoding.EncodeToString(still.Bytes())}, nil
			})
			timer := clock.Trap().NewTimer("browser", "first-window-frame")
			defer timer.Close()
			finished := make(chan struct{})
			go func() {
				s.seedWindowFrame(seed)
				close(finished)
			}()
			assert.Equal(t, windowFrameSeedDelay, testutil.WaitForTimer(t, ctx, timer))
			clock.Advance(windowFrameSeedDelay).MustWait(ctx)
			testutil.Receive(t, requested, "the fallback capture to start")
			tc.duringCapture(s, p)
			release()
			testutil.Receive(t, finished, "the fallback capture to finish")
			if tc.wantJPEG != "" {
				assert.Equal(t, tc.wantJPEG, string(frameData(nextFrame(t, viewer))))
				return
			}
			select {
			case <-viewer.Frames():
				t.Fatal("the viewer received a still from the old active page")
			default:
			}
		})
	}
}

// castRecorder records the screencast calls of the fake.
type castRecorder struct {
	mu     sync.Mutex
	starts []map[string]any
	stops  int
}

func recordScreencast(f *sessionFixture) *castRecorder {
	r := &castRecorder{}
	f.server.hook("Page.startScreencast", func(params json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		r.mu.Lock()
		r.starts = append(r.starts, p)
		r.mu.Unlock()
		return nil, nil
	})
	f.server.hook("Page.stopScreencast", func(json.RawMessage) (any, error) {
		r.mu.Lock()
		r.stops++
		r.mu.Unlock()
		return nil, nil
	})
	return r
}

func (r *castRecorder) startCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.starts)
}

func (r *castRecorder) lastStart() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts[len(r.starts)-1]
}

func (r *castRecorder) stopCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stops
}

func emitFrame(f *sessionFixture, p *Page, n int, data string) {
	f.server.emit(p.sessionID, "Page.screencastFrame", map[string]any{
		"data":      base64.StdEncoding.EncodeToString([]byte(data)),
		"metadata":  map[string]any{"offsetTop": 0, "pageScaleFactor": 1, "deviceWidth": 1280, "deviceHeight": 800, "scrollOffsetX": 0, "scrollOffsetY": 25},
		"sessionId": n,
	})
}

func frameData(f *leapmuxv1.BrowserMediaFrame) []byte {
	if f == nil || f.GetPacket() == nil {
		return nil
	}
	switch p := f.GetPacket().GetPacket().(type) {
	case *leapmuxv1.MediaPacket_Video:
		return p.Video.GetData()
	case *leapmuxv1.MediaPacket_StillPatch:
		return p.StillPatch.GetImage()
	default:
		return nil
	}
}

func testMediaFrame(data string) *leapmuxv1.BrowserMediaFrame {
	return &leapmuxv1.BrowserMediaFrame{
		Packet: &leapmuxv1.MediaPacket{
			Packet: &leapmuxv1.MediaPacket_Video{
				Video: &leapmuxv1.MediaVideoFrame{
					Codec:    leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG,
					Keyframe: true,
					Data:     []byte(data),
				},
			},
		},
	}
}

// offerJPEG gives v a newer picture of its page.
func offerJPEG(v *Viewer, frame *leapmuxv1.BrowserMediaFrame) {
	v.mu.Lock()
	serial := v.sourceSerial + 1
	v.mu.Unlock()
	v.showSource(&sourceFrame{frame: frame, serial: serial}, false)
}

func nextFrame(t *testing.T, v *Viewer) *leapmuxv1.BrowserMediaFrame {
	t.Helper()
	frame := testutil.Receive(t, v.Frames(), "a screencast frame")
	require.NotNil(t, frame, "the viewer closed")
	return frame
}

func requireNoFrame(t *testing.T, v *Viewer) {
	t.Helper()
	select {
	case frame := <-v.Frames():
		t.Fatalf("an unexpected frame: seq %d %q", FrameSeq(frame), frameData(frame))
	default:
	}
}

func pendingFrame(v *Viewer) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pending == nil {
		return ""
	}
	return string(frameData(v.pending))
}

func TestScreencastKeepsTwoFramesInFlightAndTheNewestWaiting(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-cast", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the screencast to start", func() bool { return casts.startCount() == 1 })
	start := casts.lastStart()
	assert.Equal(t, "jpeg", start["format"])
	assert.InDelta(t, 70, start["quality"], 0)
	assert.InDelta(t, 800, start["maxWidth"], 0)
	assert.InDelta(t, 600, start["maxHeight"], 0)

	p1 := pageOf(t, s, "p1")
	emitFrame(f, p1, 1, "f1")
	first := nextFrame(t, v)
	assert.Equal(t, uint64(1), FrameSeq(first))
	assert.Equal(t, "f1", string(frameData(first)))
	assert.Equal(t, "p1", first.GetPageId())
	assert.InDelta(t, 25, first.GetScrollOffsetY(), 0)
	emitFrame(f, p1, 2, "f2")
	assert.Equal(t, uint64(2), FrameSeq(nextFrame(t, v)))

	emitFrame(f, p1, 3, "f3")
	emitFrame(f, p1, 4, "f4")
	eventually(t, "the newest frame to wait", func() bool { return pendingFrame(v) == "f4" })
	requireNoFrame(t, v)
	eventually(t, "every frame acknowledged to Chromium", func() bool { return f.server.called("Page.screencastFrameAck") == 4 })

	v.Ack(99)
	requireNoFrame(t, v)
	v.Ack(1)
	third := nextFrame(t, v)
	assert.Equal(t, uint64(3), FrameSeq(third), "each viewer counts its own frames")
	assert.Equal(t, "f4", string(frameData(third)), "the newest waiting frame wins")
	requireNoFrame(t, v)
}

// Chromium encodes two pictures at the same time, and sends each one when it is ready.
func TestScreencastDropsAPictureThatArrivesAfterANewerOne(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-order", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the screencast to start", func() bool { return casts.startCount() == 1 })
	p1 := pageOf(t, s, "p1")
	sent := 0
	emitAt := func(seconds float64, data string) {
		sent++
		f.server.emit(p1.sessionID, "Page.screencastFrame", map[string]any{
			"data":      base64.StdEncoding.EncodeToString([]byte(data)),
			"metadata":  map[string]any{"pageScaleFactor": 1, "deviceWidth": 1280, "deviceHeight": 800, "timestamp": seconds},
			"sessionId": 1,
		})
		eventually(t, "the acknowledgement of each picture", func() bool { return f.server.called("Page.screencastFrameAck") == sent })
	}

	emitAt(5000.050, "new")
	first := nextFrame(t, v)
	assert.Equal(t, "new", string(frameData(first)))
	v.Ack(FrameSeq(first))
	emitAt(5000.033, "old")
	requireNoFrame(t, v)
	s.mu.Lock()
	latest := string(frameData(s.latest.frame))
	s.mu.Unlock()
	assert.Equal(t, "new", latest, "a viewer that joins gets the newest picture")

	emitAt(5000.067, "next")
	next := nextFrame(t, v)
	assert.Equal(t, "next", string(frameData(next)))
	v.Ack(FrameSeq(next))

	// The system can set its clock back. The pictures must continue then.
	emitAt(1400, "after the change of the clock")
	assert.Equal(t, "after the change of the clock", string(frameData(nextFrame(t, v))))
}

func TestScreencastDropsQueuedFramesWhenAViewerCollapses(t *testing.T) {
	t.Parallel()
	for _, count := range []int{1, 3} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := newSessionFixture(t, nil)
			s := f.session("tab-collapse", "")
			v := s.Watch(ViewSize{Width: 800, Height: 600})
			defer v.Close()
			if count == 3 {
				for range 2 {
					offerJPEG(v, testMediaFrame("in flight"))
					nextFrame(t, v)
				}
			}
			offerJPEG(v, testMediaFrame("stale"))
			if count == 1 {
				eventually(t, "the sender waiting for a stream reader", func() bool {
					v.mu.Lock()
					defer v.mu.Unlock()
					return v.reserved
				})
			}
			v.Resize(ViewSize{})
			v.Ack(2)
			requireNoFrame(t, v)
			v.Resize(ViewSize{Width: 800, Height: 600})
			offerJPEG(v, testMediaFrame("fresh"))
			require.Equal(t, "fresh", string(frameData(nextFrame(t, v))))
		})
	}
}

func TestScreencastFollowsTheLargestViewer(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-sizes", "")
	f.open(s)
	small := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer small.Close()
	eventually(t, "the first start", func() bool { return casts.startCount() == 1 })
	large := s.Watch(ViewSize{Width: 1000, Height: 500, DPR: 2})
	defer large.Close()
	eventually(t, "the restart", func() bool { return casts.startCount() == 2 })
	assert.InDelta(t, 2000, casts.lastStart()["maxWidth"], 0)
	assert.InDelta(t, 1000, casts.lastStart()["maxHeight"], 0)

	p1 := pageOf(t, s, "p1")
	emitFrame(f, p1, 1, "both")
	assert.Equal(t, "both", string(frameData(nextFrame(t, small))))
	assert.Equal(t, "both", string(frameData(nextFrame(t, large))))

	huge := s.Watch(ViewSize{Width: 3000, Height: 2000, DPR: 1})
	defer huge.Close()
	eventually(t, "the capped restart", func() bool { return casts.startCount() == 3 })
	assert.InDelta(t, maxScreencastWidth, casts.lastStart()["maxWidth"], 0)
	assert.InDelta(t, maxScreencastHeight, casts.lastStart()["maxHeight"], 0)
}

func TestScreencastRestartsAfterAViewportChange(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-viewport-restart", "")
	f.open(s)
	ctx := testutil.DeadlineContext(t)

	// With no viewer, nothing streams, so a new size restarts nothing.
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Zero(t, casts.startCount())
	assert.Zero(t, casts.stopCount())

	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the first start", func() bool { return casts.startCount() == 1 })
	_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 390, Height: 844}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, casts.stopCount(), "the new size stops the screencast")
	assert.Equal(t, 2, casts.startCount(), "and starts it again, at the viewer's size")
	assert.InDelta(t, 800, casts.lastStart()["maxWidth"], 0)
}

func TestScreencastMovesToANewActivePageAfterTheDebounce(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	casts := recordScreencast(f)
	s := f.session("tab-switch", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the first start", func() bool { return casts.startCount() == 1 })
	debounce := clock.Trap().AfterFunc("browser", "screencast")
	defer debounce.Close()

	opened := make(chan error, 1)
	go func() {
		opened <- s.pageAction(ctx, &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW})
	}()
	call := debounce.MustWait(ctx)
	assert.Equal(t, screencastDebounce, call.Duration)
	call.MustRelease(ctx)
	require.NoError(t, <-opened)
	assert.Equal(t, 1, casts.startCount(), "the restart waits for the debounce")
	clock.Advance(screencastDebounce).MustWait(ctx)
	eventually(t, "the restart on p2", func() bool { return casts.startCount() == 2 })
	assert.Equal(t, 1, casts.stopCount())

	// A frame of the page that the screencast left reaches no viewer.
	emitFrame(f, pageOf(t, s, "p1"), 7, "stale")
	emitFrame(f, pageOf(t, s, "p2"), 1, "fresh")
	frame := nextFrame(t, v)
	assert.Equal(t, "fresh", string(frameData(frame)))
	assert.Equal(t, "p2", frame.GetPageId())
}

func TestScreencastWaitsForAViewerWithASize(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	casts := recordScreencast(f)
	s := f.session("tab-layout", "")
	f.open(s)
	debounce := clock.Trap().AfterFunc("browser", "screencast")
	defer debounce.Close()
	v := s.Watch(ViewSize{})
	defer v.Close()
	// Watch updates the screencast in a goroutine; an update here applies the
	// same state, and returns only after it called the browser or chose not to.
	s.updateScreencast()
	assert.Zero(t, casts.startCount(), "a pane in mid-layout has no size")
	go v.Resize(ViewSize{Width: 640, Height: 480, DPR: 1})
	debounce.MustWait(ctx).MustRelease(ctx)
	clock.Advance(screencastDebounce).MustWait(ctx)
	eventually(t, "the start after the resize", func() bool { return casts.startCount() == 1 })
	assert.InDelta(t, 640, casts.lastStart()["maxWidth"], 0)
	emitFrame(f, pageOf(t, s, "p1"), 1, "sized")
	assert.Equal(t, "sized", string(frameData(nextFrame(t, v))), "the stream stayed open")
}

func TestScreencastAViewerThatDoesNotReadBlocksNoOther(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-slow", "")
	f.open(s)
	stuck := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer stuck.Close()
	reader := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer reader.Close()
	eventually(t, "the screencast", func() bool { return casts.startCount() >= 1 })
	p1 := pageOf(t, s, "p1")
	for n := 1; n <= 6; n++ {
		emitFrame(f, p1, n, fmt.Sprintf("frame %d", n))
		frame := nextFrame(t, reader)
		reader.Ack(FrameSeq(frame))
	}
}

func TestScreencastStopsWhenTheLastViewerLeaves(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-leave", "")
	f.open(s)
	a := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	b := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	eventually(t, "the screencast", func() bool { return casts.startCount() >= 1 })
	// Settle both Watch updates before measuring leave stops; the second Watch
	// requests a forced refresh so the joining viewer receives an authoritative frame.
	s.updateScreencast()
	stopsBefore := casts.stopCount()
	a.Close()
	// Close updates the screencast in a goroutine; an update here applies the
	// same state, and returns only after it called the browser or chose not to.
	s.updateScreencast()
	assert.Equal(t, stopsBefore, casts.stopCount(), "one viewer keeps it running")
	b.Close()
	eventually(t, "the stop", func() bool { return casts.stopCount() == stopsBefore+1 })
	_, open := <-b.Frames()
	assert.False(t, open, "a closed viewer's frames end")
}

func TestScreencastForceRefreshesOnQuickResumeFromEmptySize(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	casts := recordScreencast(f)
	s := f.session("tab-quick-resume", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the initial start", func() bool { return casts.startCount() == 1 })

	debounce := clock.Trap().AfterFunc("browser", "screencast")
	defer debounce.Close()

	// Hide (0x0) and resume (800x600) within the 200ms debounce window.
	go v.Resize(ViewSize{})
	debounce.MustWait(ctx).MustRelease(ctx)
	v.Resize(ViewSize{Width: 800, Height: 600, DPR: 1})
	assert.Equal(t, 1, casts.startCount(), "restart waits for debounce")

	clock.Advance(screencastDebounce).MustWait(ctx)
	eventually(t, "the forced restart on resume", func() bool { return casts.startCount() == 2 })
	assert.Equal(t, 1, casts.stopCount())

	emitFrame(f, pageOf(t, s, "p1"), 1, "quick-resume")
	assert.Equal(t, "quick-resume", string(frameData(nextFrame(t, v))))
}

func TestScreencastResumesAfterTheLastViewerPausesPastDebounce(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	casts := recordScreencast(f)
	s := f.session("tab-paused", "")
	f.open(s)
	size := ViewSize{Width: 800, Height: 600, DPR: 1}
	v := s.Watch(size)
	defer v.Close()
	eventually(t, "the initial start", func() bool { return casts.startCount() == 1 })
	page := pageOf(t, s, "p1")
	emitFrame(f, page, 1, "before")
	before := nextFrame(t, v)
	v.Ack(FrameSeq(before))

	// The same viewer stays connected while Chromium stops sending frames.
	v.Resize(ViewSize{})
	clock.Advance(screencastDebounce).MustWait(ctx)
	require.Equal(t, 1, casts.stopCount())
	require.Equal(t, 1, casts.startCount())

	v.Resize(size)
	clock.Advance(screencastDebounce).MustWait(ctx)
	require.Equal(t, 2, casts.startCount())
	emitFrame(f, page, 2, "after")
	after := nextFrame(t, v)
	assert.Greater(t, FrameSeq(after), FrameSeq(before))
	assert.Equal(t, "after", string(frameData(after)))
}

func TestScreencastForceRefreshesWhenResumingOrWatchingAlongsideAnotherConsumer(t *testing.T) {
	t.Parallel()

	t.Run("resume during active recording", func(t *testing.T) {
		t.Parallel()
		clock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		f := newSessionFixture(t, clock)
		casts := recordScreencast(f)
		s := f.session("tab-resume-recording", "")
		f.open(s)

		// Call setViewport and record directly so Act's effects timer does not block on the mock clock.
		require.NoError(t, s.setViewport(ctx, &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 1}))
		_, err := s.record(ctx, Actor{User: true}, &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START})
		require.NoError(t, err)
		require.Equal(t, 1, casts.startCount(), "recording starts screencast at matching viewport size")
		// Drain the debounce timer armed by s.changed() before s.updateScreencast() inside record().
		clock.Advance(screencastDebounce).MustWait(ctx)
		s.updateScreencast()

		v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		defer v.Close()
		eventually(t, "the viewer start during recording", func() bool { return casts.startCount() == 2 })

		// Collapsing to 0x0 falls back to the recording at 800x600 (want == have).
		debounce := clock.Trap().AfterFunc("browser", "screencast")
		defer debounce.Close()
		go v.Resize(ViewSize{})
		debounce.MustWait(ctx).MustRelease(ctx)
		clock.Advance(screencastDebounce).MustWait(ctx)
		s.updateScreencast()
		startsBeforeResume := casts.startCount()
		stopsBeforeResume := casts.stopCount()

		// Resuming to 800x600 forces a restart despite want == have and delivers a live frame.
		go v.Resize(ViewSize{Width: 800, Height: 600, DPR: 1})
		debounce.MustWait(ctx).MustRelease(ctx)
		clock.Advance(screencastDebounce).MustWait(ctx)
		eventually(t, "the forced restart when resuming during recording", func() bool { return casts.startCount() == startsBeforeResume+1 })
		assert.Equal(t, stopsBeforeResume+1, casts.stopCount())

		emitFrame(f, pageOf(t, s, "p1"), 1, "resumed-recording")
		assert.Equal(t, "resumed-recording", string(frameData(nextFrame(t, v))))

		_, err = s.record(ctx, Actor{User: true}, &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP})
		require.NoError(t, err)
	})

	t.Run("resume alongside second viewer", func(t *testing.T) {
		t.Parallel()
		clock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		f := newSessionFixture(t, clock)
		casts := recordScreencast(f)
		s := f.session("tab-multi-resume", "")
		f.open(s)

		first := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		defer first.Close()
		eventually(t, "the initial start", func() bool { return casts.startCount() == 1 })

		// A second viewer joining at the same size forces a restart so a static page
		// delivers an authoritative frame to the newly connected viewer.
		second := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		defer second.Close()
		eventually(t, "the restart for the second viewer", func() bool { return casts.startCount() == 2 })

		// Pausing the second viewer to 0x0 keeps the cast running for the first viewer;
		// resuming the second viewer forces another restart despite want == have.
		debounce := clock.Trap().AfterFunc("browser", "screencast")
		defer debounce.Close()
		go second.Resize(ViewSize{})
		debounce.MustWait(ctx).MustRelease(ctx)
		clock.Advance(screencastDebounce).MustWait(ctx)
		s.updateScreencast()
		startsBeforeResume := casts.startCount()
		stopsBeforeResume := casts.stopCount()

		go second.Resize(ViewSize{Width: 800, Height: 600, DPR: 1})
		debounce.MustWait(ctx).MustRelease(ctx)
		clock.Advance(screencastDebounce).MustWait(ctx)
		eventually(t, "the forced restart when second viewer resumes", func() bool { return casts.startCount() == startsBeforeResume+1 })
		assert.Equal(t, stopsBeforeResume+1, casts.stopCount())

		emitFrame(f, pageOf(t, s, "p1"), 1, "resumed-second")
		assert.Equal(t, "resumed-second", string(frameData(nextFrame(t, second))))
		assert.Equal(t, "resumed-second", string(frameData(nextFrame(t, first))))
	})

	t.Run("close and reopen during active recording", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		f := newSessionFixture(t, nil)
		casts := recordScreencast(f)
		s := f.session("tab-reopen-recording", "")
		f.open(s)

		_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 1}}}, ActionOptions{})
		require.NoError(t, err)
		_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}}}, ActionOptions{})
		require.NoError(t, err)
		require.Equal(t, 1, casts.startCount())

		first := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		eventually(t, "the initial viewer start", func() bool { return casts.startCount() == 2 })

		// Closing the viewer leaves the recording running at 800x600 (want == have).
		first.Close()
		s.updateScreencast()
		startsBeforeReopen := casts.startCount()
		stopsBeforeReopen := casts.stopCount()

		// Reopening via Watch forces a restart and delivers a live frame to the reopened viewer.
		reopened := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		defer reopened.Close()
		eventually(t, "the forced restart when reopening during recording", func() bool { return casts.startCount() == startsBeforeReopen+1 })
		assert.Equal(t, stopsBeforeReopen+1, casts.stopCount())

		emitFrame(f, pageOf(t, s, "p1"), 1, "reopened-recording")
		assert.Equal(t, "reopened-recording", string(frameData(nextFrame(t, reopened))))

		_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP}}}, ActionOptions{})
		require.NoError(t, err)
	})

	t.Run("close and reopen alongside second viewer", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		casts := recordScreencast(f)
		s := f.session("tab-reopen-second-viewer", "")
		f.open(s)

		other := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		defer other.Close()
		eventually(t, "the initial viewer start", func() bool { return casts.startCount() == 1 })

		first := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		eventually(t, "the second viewer start", func() bool { return casts.startCount() == 2 })

		// Closing one viewer leaves the other running at 800x600 (want == have).
		first.Close()
		s.updateScreencast()
		startsBeforeReopen := casts.startCount()
		stopsBeforeReopen := casts.stopCount()

		// Reopening via Watch forces a restart and delivers a live frame to the reopened viewer.
		reopened := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
		defer reopened.Close()
		eventually(t, "the forced restart when reopening alongside second viewer", func() bool { return casts.startCount() == startsBeforeReopen+1 })
		assert.Equal(t, stopsBeforeReopen+1, casts.stopCount())

		emitFrame(f, pageOf(t, s, "p1"), 1, "reopened-second")
		assert.Equal(t, "reopened-second", string(frameData(nextFrame(t, reopened))))
		assert.Equal(t, "reopened-second", string(frameData(nextFrame(t, other))))
	})
}

func TestScreencastViewersCloseWithTheSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-gone", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	f.m.CloseSession(s.key.UserID, "tab-gone")
	assert.Nil(t, testutil.Receive(t, v.Frames(), "the viewer to close with its session"))
}

// With no viewer, a recording in progress streams the page at its viewport's
// size in device pixels. A viewer with a size takes over, even a smaller one,
// and when it leaves, the recording's size returns.
func TestScreencastOfARecordingFollowsTheViewportUntilAViewerComes(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-cast-record", "")
	f.open(s)
	ctx := testutil.DeadlineContext(t)
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 2}}}, ActionOptions{})
	require.NoError(t, err)
	require.Zero(t, casts.startCount(), "nothing streams before the recording")

	_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}}}, ActionOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, casts.startCount(), "the record action starts the screencast before it returns")
	assert.InDelta(t, 1600, casts.lastStart()["maxWidth"], 0, "the viewport's width in device pixels")
	assert.InDelta(t, 1200, casts.lastStart()["maxHeight"], 0)

	v := s.Watch(ViewSize{Width: 400, Height: 300, DPR: 1})
	eventually(t, "the viewer's restart", func() bool { return casts.startCount() == 2 })
	assert.InDelta(t, 400, casts.lastStart()["maxWidth"], 0, "a viewer's size replaces the viewport's")
	assert.InDelta(t, 300, casts.lastStart()["maxHeight"], 0)

	v.Close()
	eventually(t, "the recording's restart", func() bool { return casts.startCount() == 3 })
	assert.InDelta(t, 1600, casts.lastStart()["maxWidth"], 0)
	assert.Equal(t, 2, casts.stopCount(), "each restart stops the screencast before it")

	_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP}}}, ActionOptions{})
	require.NoError(t, err)
	eventually(t, "the stop of a screencast that nothing wants", func() bool { return casts.stopCount() == 3 })
	assert.Equal(t, 3, casts.startCount())
}

// A viewer that states no pixel ratio counts as a ratio of 1.
func TestScreencastViewerWithNoPixelRatioCountsAsOne(t *testing.T) {
	t.Parallel()
	for _, dpr := range []float64{0, -2} {
		f := newSessionFixture(t, nil)
		casts := recordScreencast(f)
		s := f.session("tab-cast-dpr", "")
		f.open(s)
		v := s.Watch(ViewSize{Width: 641, Height: 479, DPR: dpr})
		eventually(t, "the start", func() bool { return casts.startCount() == 1 })
		assert.InDelta(t, 641, casts.lastStart()["maxWidth"], 0, "ratio %v", dpr)
		assert.InDelta(t, 479, casts.lastStart()["maxHeight"], 0, "ratio %v", dpr)
		v.Close()
	}
	// A fractional ratio rounds the device size up.
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-cast-fraction", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 101, Height: 51, DPR: 1.5})
	defer v.Close()
	eventually(t, "the start", func() bool { return casts.startCount() == 1 })
	assert.InDelta(t, 152, casts.lastStart()["maxWidth"], 0, "151.5 rounds up")
	assert.InDelta(t, 77, casts.lastStart()["maxHeight"], 0, "76.5 rounds up")
}

// A start that the browser refuses leaves no screencast behind, so the next
// update tries again instead of keeping a screencast that never ran.
func TestScreencastRetriesAStartThatFailed(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	var mu sync.Mutex
	attempts, stops := 0, 0
	f.server.hook("Page.startScreencast", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		if attempts == 1 {
			return nil, errors.New("Not attached to an active page")
		}
		return nil, nil
	})
	f.server.hook("Page.stopScreencast", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		stops++
		return nil, nil
	})
	count := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return attempts, stops
	}
	s := f.session("tab-cast-retry", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the failed start", func() bool { a, _ := count(); return a == 1 })
	// The update that Watch began may still hold the screencast's lock; this
	// one waits for it.
	s.updateScreencast()
	a, st := count()
	assert.Equal(t, 2, a, "the next update starts the screencast again")
	assert.Zero(t, st, "a screencast that never started is not stopped")
	s.updateScreencast()
	a, _ = count()
	assert.Equal(t, 2, a, "a screencast that runs is not started again")
}

// A viewer in mid-layout takes no frame, while a viewer with a size takes
// each one.
func TestScreencastAViewerWithNoSizeTakesNoFrame(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-cast-empty", "")
	f.open(s)
	sized := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer sized.Close()
	empty := s.Watch(ViewSize{Width: 800, Height: 0, DPR: 1})
	defer empty.Close()
	eventually(t, "the screencast", func() bool { return casts.startCount() >= 1 })
	p1 := pageOf(t, s, "p1")
	emitFrame(f, p1, 1, "one")
	assert.Equal(t, "one", string(frameData(nextFrame(t, sized))))
	emitFrame(f, p1, 2, "two")
	assert.Equal(t, "two", string(frameData(nextFrame(t, sized))))
	// The page handles its events in order, so the offers of the first frame
	// ended before the second frame arrived.
	empty.mu.Lock()
	defer empty.mu.Unlock()
	assert.Nil(t, empty.pending, "no frame waits for the viewer with no size")
	assert.Empty(t, empty.inFlight, "no frame went to the viewer with no size")
}

// An acknowledgement of a frame acknowledges every frame before it.
func TestScreencastAckOfALaterFrameAcknowledgesTheEarlierOnes(t *testing.T) {
	t.Parallel()
	// The window grows with the round trip. On the real clock, a busy machine makes it larger
	// than two frames.
	f := newSessionFixture(t, testutil.NewQuartzMock(t))
	casts := recordScreencast(f)
	s := f.session("tab-cast-ack", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the screencast", func() bool { return casts.startCount() == 1 })
	p1 := pageOf(t, s, "p1")
	emitFrame(f, p1, 1, "f1")
	assert.Equal(t, uint64(1), FrameSeq(nextFrame(t, v)))
	emitFrame(f, p1, 2, "f2")
	assert.Equal(t, uint64(2), FrameSeq(nextFrame(t, v)))
	emitFrame(f, p1, 3, "f3")
	eventually(t, "the third frame to wait", func() bool { return pendingFrame(v) == "f3" })

	v.Ack(2)
	assert.Equal(t, "f3", string(frameData(nextFrame(t, v))), "both frames left, so the waiting one goes")
	emitFrame(f, p1, 4, "f4")
	fourth := nextFrame(t, v)
	assert.Equal(t, uint64(4), FrameSeq(fourth), "the second of two free places takes a frame with no acknowledgement")
	emitFrame(f, p1, 5, "f5")
	eventually(t, "the fifth frame to wait", func() bool { return pendingFrame(v) == "f5" })

	// A repeated acknowledgement of a frame that already left changes nothing.
	v.Ack(2)
	requireNoFrame(t, v)
	v.Ack(4)
	assert.Equal(t, "f5", string(frameData(nextFrame(t, v))))
}

// A resize to the size that the viewer has restarts nothing; another size
// schedules a restart after the debounce.
func TestScreencastResizeToTheSameSizeSchedulesNothing(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	casts := recordScreencast(f)
	s := f.session("tab-cast-same", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the first start", func() bool { return casts.startCount() == 1 })

	v.Resize(ViewSize{Width: 800, Height: 600, DPR: 1})
	s.mu.Lock()
	scheduled := s.castScheduled
	s.mu.Unlock()
	assert.False(t, scheduled, "the same size schedules no restart")

	debounce := clock.Trap().AfterFunc("browser", "screencast")
	defer debounce.Close()
	go v.Resize(ViewSize{Width: 800, Height: 600, DPR: 2})
	call := debounce.MustWait(ctx)
	assert.Equal(t, screencastDebounce, call.Duration)
	call.MustRelease(ctx)
	clock.Advance(screencastDebounce).MustWait(ctx)
	eventually(t, "the restart at the new ratio", func() bool { return casts.startCount() == 2 })
	assert.InDelta(t, 1600, casts.lastStart()["maxWidth"], 0)
}

// A viewer's second close changes nothing, and a closed viewer takes no
// frame.
func TestScreencastViewerCloseIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-cast-close", "")
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	v.Close()
	v.Close()
	_, open := <-v.Frames()
	assert.False(t, open)
	offerJPEG(v, testMediaFrame("late"))
	assert.Empty(t, pendingFrame(v))
	s.mu.Lock()
	_, registered := s.viewers[v]
	s.mu.Unlock()
	assert.False(t, registered)
}

func TestScreencastAcknowledgesOnlyDeliveredFrames(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	v := f.session("tab-frame-handoff", "").Watch(ViewSize{Width: 800, Height: 600})
	defer v.Close()
	jpeg := testMediaFrame("frame")
	offerJPEG(v, jpeg)
	first := nextFrame(t, v)
	offerJPEG(v, jpeg)
	eventually(t, "the second frame waiting for a reader", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.pending == nil
	})
	v.Ack(FrameSeq(first) + 1)
	second := nextFrame(t, v)
	offerJPEG(v, jpeg)
	requireNoFrame(t, v)
	v.Ack(FrameSeq(second))
	assert.Equal(t, FrameSeq(second)+1, FrameSeq(nextFrame(t, v)))
}

func TestScreencastNormalizesNonFiniteAndExtremeDPR(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 1.0, normalizeDPR(math.NaN()))
	assert.Equal(t, 1.0, normalizeDPR(math.Inf(1)))
	assert.Equal(t, 1.0, normalizeDPR(math.Inf(-1)))
	assert.Equal(t, 1.0, normalizeDPR(0))
	assert.Equal(t, 1.0, normalizeDPR(-2))
	assert.Equal(t, maxScreencastDPR, normalizeDPR(100))
	assert.Equal(t, 2.5, normalizeDPR(2.5))

	w, h := frameTargetSize(math.MaxInt, math.MaxInt, 8.0)
	assert.Equal(t, int64(maxScreencastWidth), w)
	assert.Equal(t, int64(maxScreencastHeight), h)

	w, h = frameTargetSize(800, 600, math.NaN())
	assert.Equal(t, int64(800), w)
	assert.Equal(t, int64(600), h)

	// Repeated Resize with NaN DPR normalizes to 1.0 and does not treat NaN != NaN as a change.
	clock := testutil.NewQuartzMock(t)
	f := newSessionFixture(t, clock)
	casts := recordScreencast(f)
	s := f.session("tab-cast-nan", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: math.NaN()})
	defer v.Close()
	eventually(t, "initial cast with normalized DPR", func() bool { return casts.startCount() == 1 })
	assert.InDelta(t, 800, casts.lastStart()["maxWidth"], 0)

	v.Resize(ViewSize{Width: 800, Height: 600, DPR: math.NaN()})
	s.mu.Lock()
	scheduled := s.castScheduled
	s.mu.Unlock()
	assert.False(t, scheduled, "repeated NaN DPR must normalize to 1.0 and not reschedule")
}

// Session.Watch on a closed session must return an already-closed viewer
// without inserting it into s.viewers.
func TestScreencastWatchOnClosedSessionReturnsClosedViewer(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-watch-closed", "")
	s.close()

	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	select {
	case _, open := <-v.Frames():
		assert.False(t, open, "Watch on a closed session must return a closed viewer")
	default:
		t.Fatal("Watch on a closed session returned an open viewer channel")
	}
	s.mu.Lock()
	_, registered := s.viewers[v]
	s.mu.Unlock()
	assert.False(t, registered, "Watch on a closed session must not insert viewer into s.viewers")
}

// scheduleScreencast racing with session close must stop the timer instead of
// storing it in s.castTimer after closeViewers ran.
func TestScreencastScheduleRacingWithCloseStopsTimer(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-cast-close-race", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "initial screencast", func() bool { return f.server.called("Page.startScreencast") == 1 })

	debounce := clock.Trap().AfterFunc("browser", "screencast")
	defer debounce.Close()

	schedDone := make(chan struct{})
	go func() {
		v.Resize(ViewSize{Width: 1024, Height: 768, DPR: 1})
		close(schedDone)
	}()
	call := debounce.MustWait(ctx)
	// Close the session while scheduleScreencast is inside clock.AfterFunc outside s.mu.
	s.close()
	call.MustRelease(ctx)
	<-schedDone

	s.mu.Lock()
	leakedTimer := s.castTimer
	leakedScheduled := s.castScheduled
	s.mu.Unlock()
	assert.Nil(t, leakedTimer, "scheduleScreencast must not store castTimer after session close")
	assert.False(t, leakedScheduled, "castScheduled must be cleared after session close")
}

func TestScreencastStartsStopsAndPausesWhileJavaScriptDialogIsOpen(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-cast-dialog-open", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{
		"type":    "alert",
		"message": "blocking dialog",
	})
	eventually(t, "dialog recorded", func() bool { return p1.Dialog() != nil })

	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	eventually(t, "screencast starts while dialog is open", func() bool {
		return f.server.called("Page.startScreencast") >= 1
	})

	beforeStops := f.server.called("Page.stopScreencast")
	beforeStarts := f.server.called("Page.startScreencast")
	resume, err := p1.pauseScreencastForCrop(t.Context())
	require.NoError(t, err, "pauseScreencastForCrop must succeed while dialog is open")
	assert.Equal(t, beforeStops+1, f.server.called("Page.stopScreencast"))
	resume()
	assert.Equal(t, beforeStarts+1, f.server.called("Page.startScreencast"))

	stopsBeforeClose := f.server.called("Page.stopScreencast")
	v.Close()
	eventually(t, "screencast stops while dialog is open", func() bool {
		return f.server.called("Page.stopScreencast") == stopsBeforeClose+1
	})
}

func TestScreencastDoesNotStartForAViewerWithoutASize(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-state-only", "")
	f.open(s)
	empty := s.Watch(ViewSize{})
	defer empty.Close()
	s.updateScreencast()
	assert.Zero(t, casts.startCount())
}

func viewerWindow(v *Viewer) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.windowLocked()
}

func TestTheFrameWindowFollowsTheMeasuredRoundTrip(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		roundTrip time.Duration
		fps       int32
		want      int
	}{
		{"a viewer on the same host", 0, 30, defaultMaxFramesInFlight},
		{"a near viewer", 20 * time.Millisecond, 30, defaultMaxFramesInFlight},
		{"a distant viewer", 100 * time.Millisecond, 30, 4},
		{"a distant viewer of few pictures", 100 * time.Millisecond, 5, defaultMaxFramesInFlight},
		{"a very slow connection", 2 * time.Second, 30, maxAdaptiveFramesInFlight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			l := newLiveFixture(t, clock, "tab-round-trip")
			v := l.watch(false, jpegCodec)
			// A round trip of the client changes nothing.
			v.ApplyUpdate(
				&leapmuxv1.MediaStreamConfig{MaxFps: tc.fps, SupportedCodecs: []leapmuxv1.MediaCodec{jpegCodec}},
				&leapmuxv1.MediaFeedback{EstimatedRttMs: 5_000},
			)
			assert.Equal(t, defaultMaxFramesInFlight, viewerWindow(v), "before the first acknowledgement")
			l.push("1")
			first := nextFrame(t, v)
			clock.Advance(tc.roundTrip).MustWait(t.Context())
			v.ApplyUpdate(nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: FrameSeq(first)})
			assert.Equal(t, tc.want, viewerWindow(v))

			for i := range tc.want {
				l.push(fmt.Sprintf("more-%d", i))
				nextFrame(t, v)
			}
			l.push("too much")
			requireNoFrame(t, v)
		})
	}
}

func TestOneSlowAcknowledgementChangesTheWindowLittle(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l := newLiveFixture(t, clock, "tab-round-trip-smooth")
	v := l.watch(false, jpegCodec)
	acknowledge := func(i int, roundTrip time.Duration) {
		l.push(fmt.Sprintf("picture-%d", i))
		frame := nextFrame(t, v)
		clock.Advance(roundTrip).MustWait(t.Context())
		v.Ack(FrameSeq(frame))
	}
	for i := range 4 {
		acknowledge(i, 40*time.Millisecond)
	}
	require.Equal(t, 3, viewerWindow(v))
	acknowledge(4, 240*time.Millisecond)
	assert.Equal(t, 3, viewerWindow(v), "one slow acknowledgement")
	for i := range 30 {
		acknowledge(5+i, 240*time.Millisecond)
	}
	assert.Equal(t, maxAdaptiveFramesInFlight, viewerWindow(v), "a connection that stays slow")
}

func TestAnAcknowledgementReleasesEachEarlierFrame(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	l := newLiveFixture(t, clock, "tab-cumulative")
	v := l.watch(false, jpegCodec)
	l.push("0")
	first := nextFrame(t, v)
	clock.Advance(100 * time.Millisecond).MustWait(t.Context())
	v.Ack(FrameSeq(first))
	var seqs []uint64
	for i := range 4 {
		l.push(fmt.Sprintf("picture-%d", i))
		seqs = append(seqs, FrameSeq(nextFrame(t, v)))
	}
	v.ApplyUpdate(nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: seqs[1]})
	v.mu.Lock()
	defer v.mu.Unlock()
	require.Len(t, v.inFlight, 2)
	assert.Equal(t, seqs[2], v.inFlight[0].seq)
	assert.Equal(t, seqs[3], v.inFlight[1].seq)
}

func TestScreencastChecksCreditBeforeEncodingAndResyncsASlowViewer(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-live-credits")
	slow, fast := l.watch(false, h264Codec), l.watch(false, h264Codec)

	l.push("sync")
	assert.True(t, isKeyframe(nextFrame(t, fast)))
	l.push("only-fast")
	onlyFast := nextFrame(t, fast)
	assert.False(t, isKeyframe(onlyFast))
	l.push("no-credit")
	l.settleEncoder()
	assert.Len(t, l.encoder.encodes(), 2, "the encoder must not advance without viewer credit")
	initialSlow := nextFrame(t, slow)
	assert.Equal(t, "sync", string(frameData(initialSlow)), "the unread keyframe must not be replaced by a delta")

	slow.Ack(FrameSeq(initialSlow))
	resynced := nextFrame(t, slow)
	assert.Equal(t, "no-credit", string(frameData(resynced)))
	assert.True(t, isKeyframe(resynced))
	fast.Ack(FrameSeq(onlyFast))
	caughtUp := nextFrame(t, fast)
	assert.Equal(t, "no-credit", string(frameData(caughtUp)))
	assert.True(t, isKeyframe(caughtUp), "the encoder advanced for the slow viewer")
	fast.Ack(FrameSeq(caughtUp))

	// The companion can return H.264 when the requested AV1 encoder is
	// unavailable. The viewer still advertises H.264.
	l.encoder.mu.Lock()
	l.encoder.result = h264Codec
	l.encoder.mu.Unlock()
	fast.ApplyUpdate(liveConfig(false, av1Codec, h264Codec), nil)
	l.push("compatible-fallback")
	compatible := nextFrame(t, fast)
	assert.Equal(t, h264Codec, compatible.GetPacket().GetVideo().GetCodec())
	assert.True(t, isKeyframe(compatible))
	fast.Ack(FrameSeq(compatible))
	l.push("compatible-delta")
	assert.False(t, isKeyframe(nextFrame(t, fast)))
}

// A viewer with credit takes the keyframe that another one needs, so the next
// picture is small for both.
func TestAViewerWithCreditJoinsTheKeyframeOfAnother(t *testing.T) {
	t.Parallel()
	l := newLiveFixture(t, nil, "tab-join")
	slow, fast := l.watch(false, h264Codec), l.watch(false, h264Codec)
	l.push("1")
	fast.Ack(FrameSeq(nextFrame(t, fast)))
	l.push("2")
	fast.Ack(FrameSeq(nextFrame(t, fast)))
	first := nextFrame(t, slow)
	slow.Ack(FrameSeq(first))
	for _, v := range []*Viewer{slow, fast} {
		frame := nextFrame(t, v)
		assert.Equal(t, "2", string(frameData(frame)))
		assert.True(t, isKeyframe(frame))
		v.Ack(FrameSeq(frame))
	}
	l.push("3")
	assert.False(t, isKeyframe(nextFrame(t, slow)))
	assert.False(t, isKeyframe(nextFrame(t, fast)))
}

func TestAFrameCopySharesItsImageAndNothingElse(t *testing.T) {
	t.Parallel()
	view := func(packet *leapmuxv1.MediaPacket) *leapmuxv1.BrowserMediaFrame {
		frame := &leapmuxv1.BrowserMediaFrame{Packet: packet}
		fillFields(t, frame.ProtoReflect())
		return frame
	}
	video := &leapmuxv1.MediaVideoFrame{}
	fillFields(t, video.ProtoReflect())
	patch := &leapmuxv1.MediaStillPatch{}
	fillFields(t, patch.ProtoReflect())
	for _, frame := range []*leapmuxv1.BrowserMediaFrame{
		view(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{Video: video}}),
		view(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_StillPatch{StillPatch: patch}}),
		{PageId: "without a packet"},
		{},
	} {
		before := proto.CloneOf(frame)
		clone := cloneMediaFrame(frame)
		assert.True(t, proto.Equal(frame, clone), "%v", clone)
		if len(frameData(frame)) == 0 {
			continue
		}
		assert.Same(t, &frameData(frame)[0], &frameData(clone)[0], "the image has one copy in memory")
		setFrameSeq(clone, 99)
		clone.PageId = "changed"
		assert.True(t, proto.Equal(before, frame), "a change of the copy changes no other frame")
	}
}

// fillFields sets each scalar field of m to a value other than its default, so that
// a copy that misses a field differs.
func fillFields(t *testing.T, m protoreflect.Message) {
	t.Helper()
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		require.False(t, field.IsList() || field.IsMap(), "%s: extend fillFields", field.Name())
		n := int32(i + 1)
		switch field.Kind() {
		case protoreflect.BoolKind:
			m.Set(field, protoreflect.ValueOfBool(true))
		case protoreflect.EnumKind:
			m.Set(field, protoreflect.ValueOfEnum(1))
		case protoreflect.Int32Kind:
			m.Set(field, protoreflect.ValueOfInt32(n))
		case protoreflect.Int64Kind:
			m.Set(field, protoreflect.ValueOfInt64(int64(n)))
		case protoreflect.Uint32Kind:
			m.Set(field, protoreflect.ValueOfUint32(uint32(n)))
		case protoreflect.Uint64Kind:
			m.Set(field, protoreflect.ValueOfUint64(uint64(n)))
		case protoreflect.DoubleKind:
			m.Set(field, protoreflect.ValueOfFloat64(float64(n)))
		case protoreflect.StringKind:
			m.Set(field, protoreflect.ValueOfString(fmt.Sprint(n)))
		case protoreflect.BytesKind:
			m.Set(field, protoreflect.ValueOfBytes([]byte{byte(n), 1, 2}))
		case protoreflect.MessageKind:
			require.True(t, m.Has(field), "%s: the test sets each message itself", field.Name())
		default:
			require.Fail(t, "extend fillFields", "%s has the kind %s", field.Name(), field.Kind())
		}
	}
}

func TestAJPEGPacketHoldsTheSizeOfItsPicture(t *testing.T) {
	t.Parallel()
	var picture bytes.Buffer
	require.NoError(t, jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 12, 8)), nil))
	for _, tc := range []struct {
		name          string
		data          []byte
		width, height int32
	}{
		{"a picture", picture.Bytes(), 12, 8},
		{"no picture", []byte("frame"), 0, 0},
		{"an incomplete header", picture.Bytes()[:6], 0, 0},
		{"no bytes", nil, 0, 0},
	} {
		video := newJPEGPacket(tc.data, 5, 640, 480).GetVideo()
		assert.Equal(t, []int32{tc.width, tc.height, tc.width, tc.height}, []int32{video.GetEncodedWidth(), video.GetEncodedHeight(), video.GetSourceWidth(), video.GetSourceHeight()}, tc.name)
		assert.Equal(t, []float64{640, 480}, []float64{video.GetLogicalWidth(), video.GetLogicalHeight()}, tc.name)
		assert.Equal(t, tc.data, video.GetData(), tc.name)
		assert.Equal(t, int64(5), video.GetCapturedUnixUs(), tc.name)
	}
}
