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

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
			viewer := &Viewer{s: s, view: ViewSize{Width: 800, Height: 600, DPR: 1}, frames: make(chan *leapmuxv1.BrowserFrame, 1)}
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
				assert.Equal(t, tc.wantJPEG, string(nextFrame(t, viewer).GetJpeg()))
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

func nextFrame(t *testing.T, v *Viewer) *leapmuxv1.BrowserFrame {
	t.Helper()
	frame := testutil.Receive(t, v.Frames(), "a screencast frame")
	require.NotNil(t, frame, "the viewer closed")
	return frame
}

func requireNoFrame(t *testing.T, v *Viewer) {
	t.Helper()
	select {
	case frame := <-v.Frames():
		t.Fatalf("an unexpected frame: seq %d %q", frame.GetSeq(), frame.GetJpeg())
	default:
	}
}

func pendingFrame(v *Viewer) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pending == nil {
		return ""
	}
	return string(v.pending.GetJpeg())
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
	assert.Equal(t, uint64(1), first.GetSeq())
	assert.Equal(t, "f1", string(first.GetJpeg()))
	assert.Equal(t, "p1", first.GetPageId())
	assert.InDelta(t, 25, first.GetScrollOffsetY(), 0)
	emitFrame(f, p1, 2, "f2")
	assert.Equal(t, uint64(2), nextFrame(t, v).GetSeq())

	emitFrame(f, p1, 3, "f3")
	emitFrame(f, p1, 4, "f4")
	eventually(t, "the newest frame to wait", func() bool { return pendingFrame(v) == "f4" })
	requireNoFrame(t, v)
	eventually(t, "every frame acknowledged to Chromium", func() bool { return f.server.called("Page.screencastFrameAck") == 4 })

	v.Ack(99)
	requireNoFrame(t, v)
	v.Ack(1)
	third := nextFrame(t, v)
	assert.Equal(t, uint64(3), third.GetSeq(), "each viewer counts its own frames")
	assert.Equal(t, "f4", string(third.GetJpeg()), "the newest waiting frame wins")
	requireNoFrame(t, v)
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
					v.offer(&leapmuxv1.BrowserFrame{Jpeg: []byte("in flight")})
					nextFrame(t, v)
				}
			}
			v.offer(&leapmuxv1.BrowserFrame{Jpeg: []byte("stale")})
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
			v.offer(&leapmuxv1.BrowserFrame{Jpeg: []byte("fresh")})
			require.Equal(t, "fresh", string(nextFrame(t, v).GetJpeg()))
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
	assert.Equal(t, "both", string(nextFrame(t, small).GetJpeg()))
	assert.Equal(t, "both", string(nextFrame(t, large).GetJpeg()))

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
	assert.Equal(t, "fresh", string(frame.GetJpeg()))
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
	assert.Equal(t, "sized", string(nextFrame(t, v).GetJpeg()), "the stream stayed open")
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
		emitFrame(f, p1, n, "frame")
		frame := nextFrame(t, reader)
		reader.Ack(frame.GetSeq())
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
	assert.Equal(t, "quick-resume", string(nextFrame(t, v).GetJpeg()))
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
	v.Ack(before.GetSeq())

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
	assert.Greater(t, after.GetSeq(), before.GetSeq())
	assert.Equal(t, "after", string(after.GetJpeg()))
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
		assert.Equal(t, "resumed-recording", string(nextFrame(t, v).GetJpeg()))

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
		assert.Equal(t, "resumed-second", string(nextFrame(t, second).GetJpeg()))
		assert.Equal(t, "resumed-second", string(nextFrame(t, first).GetJpeg()))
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
		assert.Equal(t, "reopened-recording", string(nextFrame(t, reopened).GetJpeg()))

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
		assert.Equal(t, "reopened-second", string(nextFrame(t, reopened).GetJpeg()))
		assert.Equal(t, "reopened-second", string(nextFrame(t, other).GetJpeg()))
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
	assert.Equal(t, "one", string(nextFrame(t, sized).GetJpeg()))
	emitFrame(f, p1, 2, "two")
	assert.Equal(t, "two", string(nextFrame(t, sized).GetJpeg()))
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
	f := newSessionFixture(t, nil)
	casts := recordScreencast(f)
	s := f.session("tab-cast-ack", "")
	f.open(s)
	v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer v.Close()
	eventually(t, "the screencast", func() bool { return casts.startCount() == 1 })
	p1 := pageOf(t, s, "p1")
	emitFrame(f, p1, 1, "f1")
	assert.Equal(t, uint64(1), nextFrame(t, v).GetSeq())
	emitFrame(f, p1, 2, "f2")
	assert.Equal(t, uint64(2), nextFrame(t, v).GetSeq())
	emitFrame(f, p1, 3, "f3")
	eventually(t, "the third frame to wait", func() bool { return pendingFrame(v) == "f3" })

	v.Ack(2)
	assert.Equal(t, "f3", string(nextFrame(t, v).GetJpeg()), "both frames left, so the waiting one goes")
	emitFrame(f, p1, 4, "f4")
	fourth := nextFrame(t, v)
	assert.Equal(t, uint64(4), fourth.GetSeq(), "the second of two free places takes a frame with no acknowledgement")
	emitFrame(f, p1, 5, "f5")
	eventually(t, "the fifth frame to wait", func() bool { return pendingFrame(v) == "f5" })

	// A repeated acknowledgement of a frame that already left changes nothing.
	v.Ack(2)
	requireNoFrame(t, v)
	v.Ack(4)
	assert.Equal(t, "f5", string(nextFrame(t, v).GetJpeg()))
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
	v.offer(&leapmuxv1.BrowserFrame{Jpeg: []byte("late")})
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
	jpeg := &leapmuxv1.BrowserFrame{Jpeg: []byte("frame")}
	v.offer(jpeg)
	first := nextFrame(t, v)
	v.offer(jpeg)
	eventually(t, "the second frame waiting for a reader", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.pending == nil
	})
	v.Ack(first.GetSeq() + 1)
	second := nextFrame(t, v)
	v.offer(jpeg)
	requireNoFrame(t, v)
	v.Ack(second.GetSeq())
	assert.Equal(t, second.GetSeq()+1, nextFrame(t, v).GetSeq())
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
