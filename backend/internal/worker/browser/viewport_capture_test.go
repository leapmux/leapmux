package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// overlapWait is how long a fake browser waits for a command that must not
// reach it. A longer wait only makes a missing lock easier to find.
const overlapWait = 100 * time.Millisecond

const (
	newWidth  = 900
	newHeight = 700
)

// clippingPage is a fake page that has the metrics of its last override. Like
// Chromium, a capture with a clip ends with the metrics that the page had when
// the capture started, so it undoes an override that arrives in between. It
// also runs to its end when nobody waits for its answer any more.
type clippingPage struct {
	mu      sync.Mutex
	metrics emulation.SetDeviceMetricsOverrideParams
	shots   []capturedShot

	// captured gets a value when a capture starts, and each capture ends after
	// endCaptures is closed.
	captured    chan struct{}
	endCaptures chan struct{}
	// resized gets a value when an override with newWidth arrives, and it takes
	// effect after applyResize is closed.
	resized     chan struct{}
	applyResize chan struct{}
	// measured gets a value when something reads the layout.
	measured chan struct{}
}

func hookClippingPage(t *testing.T, f *sessionFixture) *clippingPage {
	t.Helper()
	const more = 32 // more values than any test causes, so no hook blocks
	cp := &clippingPage{
		metrics:  metricsOf(defaultViewportWidth, defaultViewportHeight),
		captured: make(chan struct{}, more), endCaptures: make(chan struct{}),
		resized: make(chan struct{}, more), applyResize: make(chan struct{}),
		measured: make(chan struct{}, more),
	}
	f.server.hook(emulation.CommandSetDeviceMetricsOverride, func(raw json.RawMessage) (any, error) {
		var params emulation.SetDeviceMetricsOverrideParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		if params.Width == newWidth {
			cp.resized <- struct{}{}
			<-cp.applyResize
		}
		cp.setMetrics(params)
		return nil, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		m := cp.present()
		cp.measured <- struct{}{}
		return layoutMetricsAnswer(0, 0, float64(m.Width), float64(m.Height), float64(m.Width), 3000), nil
	})
	still := base64.StdEncoding.EncodeToString(encodedJPEG(t, 8, 8))
	f.server.hook("Page.captureScreenshot", func(raw json.RawMessage) (any, error) {
		var shot capturedShot
		if err := json.Unmarshal(raw, &shot); err != nil {
			return nil, err
		}
		before := cp.present()
		cp.mu.Lock()
		cp.shots = append(cp.shots, shot)
		cp.mu.Unlock()
		cp.captured <- struct{}{}
		<-cp.endCaptures
		cp.setMetrics(before)
		return map[string]any{"data": still}, nil
	})
	return cp
}

func (cp *clippingPage) setMetrics(metrics emulation.SetDeviceMetricsOverrideParams) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.metrics = metrics
}

func (cp *clippingPage) present() emulation.SetDeviceMetricsOverrideParams {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return cp.metrics
}

// metricsOf is the metrics override of a viewport, with the scrollbars of the
// platform.
func metricsOf(width, height int64) emulation.SetDeviceMetricsOverrideParams {
	return emulation.SetDeviceMetricsOverrideParams{Width: width, Height: height, DeviceScaleFactor: 1}
}

// noneWithin checks that ch gets no value during overlapWait.
func noneWithin(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Error(what)
	case <-time.After(overlapWait):
	}
}

// openClippingPage opens a session on a clippingPage. The returned functions
// let the captures and the resizes finish, at the latest when the test ends.
func openClippingPage(t *testing.T) (s *Session, cp *clippingPage, endCaptures, applyResize func()) {
	t.Helper()
	f := newSessionFixture(t, nil)
	s = f.session("tab-clipping", "")
	f.open(s)
	cp = hookClippingPage(t, f)
	endCaptures = sync.OnceFunc(func() { close(cp.endCaptures) })
	applyResize = sync.OnceFunc(func() { close(cp.applyResize) })
	t.Cleanup(endCaptures)
	t.Cleanup(applyResize)
	return s, cp, endCaptures, applyResize
}

func changeViewport(t *testing.T, s *Session) {
	t.Helper()
	_, err := s.Act(testutil.DeadlineContext(t), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{
		Viewport: &leapmuxv1.BrowserViewport{Width: newWidth, Height: newHeight, DeviceScaleFactor: 1},
	}}, ActionOptions{})
	assert.NoError(t, err)
}

func takeScreenshot(t *testing.T, s *Session, q *leapmuxv1.BrowserScreenshotQuery) {
	t.Helper()
	_, _, err := s.Screenshot(testutil.DeadlineContext(t), "", q, Actor{User: true})
	assert.NoError(t, err)
}

// Each capture has a clip, so each one can undo a viewport change that reaches
// the browser before the capture ends. The change waits for the capture.
func TestViewportChangeWaitsForARunningCapture(t *testing.T) {
	t.Parallel()
	for name, capture := range map[string]func(t *testing.T, s *Session, p *Page){
		"viewport": func(t *testing.T, s *Session, _ *Page) {
			takeScreenshot(t, s, &leapmuxv1.BrowserScreenshotQuery{})
		},
		"full page": func(t *testing.T, s *Session, _ *Page) {
			takeScreenshot(t, s, &leapmuxv1.BrowserScreenshotQuery{FullPage: true})
		},
		"pick crop": func(t *testing.T, _ *Session, p *Page) {
			assert.NotEmpty(t, p.cropPNG(testutil.DeadlineContext(t), &leapmuxv1.BrowserRect{X: 10, Y: 10, Width: 50, Height: 20}))
		},
		"first window frame": func(_ *testing.T, s *Session, p *Page) {
			seed := &screencast{page: p, width: 800, height: 600}
			viewer := &Viewer{s: s, view: ViewSize{Width: 800, Height: 600, DPR: 1}, frames: make(chan *leapmuxv1.BrowserFrame, 1)}
			s.mu.Lock()
			s.viewers = map[*Viewer]struct{}{viewer: {}}
			s.cast = *seed
			s.windowFrameSeed = seed
			s.mu.Unlock()
			defer viewer.Close()
			s.seedWindowFrame(seed)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, cp, endCaptures, applyResize := openClippingPage(t)
			applyResize()
			var wg sync.WaitGroup
			wg.Go(func() { capture(t, s, pageOf(t, s, "")) })
			testutil.Receive(t, cp.captured, "the capture to start")
			wg.Go(func() { changeViewport(t, s) })
			noneWithin(t, cp.resized, "the viewport change reached the browser during the capture")
			endCaptures()
			wg.Wait()
			assert.Equal(t, metricsOf(newWidth, newHeight), cp.present(), "the page has the new viewport")
		})
	}
}

// Chromium runs a capture to its end also when its request was cancelled. A
// viewport change waits for that end, and so does the return of the scrollbars.
func TestViewportChangeWaitsForACancelledCapture(t *testing.T) {
	t.Parallel()
	for name, q := range map[string]*leapmuxv1.BrowserScreenshotQuery{
		"viewport":  {},
		"full page": {FullPage: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, cp, endCaptures, applyResize := openClippingPage(t)
			applyResize()
			ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
			defer cancel()
			var wg sync.WaitGroup
			wg.Go(func() {
				_, _, err := s.Screenshot(ctx, "", q, Actor{User: true})
				assert.ErrorIs(t, err, context.Canceled)
			})
			testutil.Receive(t, cp.captured, "the capture to start")
			cancel()
			wg.Go(func() { changeViewport(t, s) })
			noneWithin(t, cp.resized, "the viewport change reached the browser during the cancelled capture")
			endCaptures()
			wg.Wait()
			assert.Equal(t, metricsOf(newWidth, newHeight), cp.present(), "the page has the new viewport and its scrollbars")
		})
	}
}

// A second capture would take the metrics of the first one for those of the
// page, so it waits for the end of a cancelled one too.
func TestCaptureWaitsForACancelledCapture(t *testing.T) {
	t.Parallel()
	s, cp, endCaptures, _ := openClippingPage(t)
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
		assert.ErrorIs(t, err, context.Canceled)
	})
	testutil.Receive(t, cp.captured, "the first capture to start")
	cancel()
	wg.Go(func() { takeScreenshot(t, s, &leapmuxv1.BrowserScreenshotQuery{}) })
	noneWithin(t, cp.captured, "the second capture started during the first one")
	endCaptures()
	wg.Wait()
	assert.Len(t, cp.shots, 2)
}

// A dialog ends the wait for a capture, not the capture. The scrollbars return
// after both the dialog and the capture ended.
func TestScrollbarsReturnAfterACaptureThatADialogInterrupted(t *testing.T) {
	t.Parallel()
	s, cp, endCaptures, _ := openClippingPage(t)
	p := pageOf(t, s, "")
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _, err := s.Screenshot(testutil.DeadlineContext(t), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		assert.ErrorIs(t, err, errDialogOpen)
	})
	testutil.Receive(t, cp.captured, "the capture to start")
	p.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT})
	wg.Wait()
	p.setDialog(nil)
	<-time.After(overlapWait)
	_, scrollbars := pendingMetrics(p)
	assert.True(t, scrollbars, "the scrollbars wait for the end of the capture")
	endCaptures()
	eventually(t, "the scrollbars to return", func() bool {
		_, scrollbars := pendingMetrics(p)
		return !scrollbars
	})
	assert.Equal(t, metricsOf(defaultViewportWidth, defaultViewportHeight), cp.present())
}

// A capture that never ends holds back a viewport change for a limited time.
func TestViewportChangeDoesNotWaitForeverForACapture(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-clipping-stuck", "")
	f.open(s)
	cp := hookClippingPage(t, f)
	defer close(cp.endCaptures)
	close(cp.applyResize)
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
		assert.ErrorIs(t, err, context.Canceled)
	})
	testutil.Receive(t, cp.captured, "the capture to start")
	cancel()
	wg.Wait()

	timer := clock.Trap().NewTimer("browser", "capture-end")
	defer timer.Close()
	// Not through Act, which waits for more timers of the clock.
	changed := make(chan error, 1)
	go func() {
		changed <- s.setViewport(testutil.DeadlineContext(t), &leapmuxv1.BrowserViewport{Width: newWidth, Height: newHeight})
	}()
	assert.Equal(t, captureEndLimit, testutil.WaitForTimer(t, testutil.DeadlineContext(t), timer))
	clock.Advance(captureEndLimit).MustWait(testutil.DeadlineContext(t))
	require.NoError(t, testutil.Receive(t, changed, "the viewport change"))
	assert.Equal(t, metricsOf(newWidth, newHeight), cp.present())
}

// The viewport that a dialog held back follows the same rule as an action.
func TestDeferredViewportWaitsForARunningCapture(t *testing.T) {
	t.Parallel()
	s, cp, endCaptures, applyResize := openClippingPage(t)
	applyResize()
	p := pageOf(t, s, "")
	var wg sync.WaitGroup
	wg.Go(func() { takeScreenshot(t, s, &leapmuxv1.BrowserScreenshotQuery{}) })
	testutil.Receive(t, cp.captured, "the capture to start")
	s.mu.Lock()
	p.pendingViewport = &leapmuxv1.BrowserViewport{Width: newWidth, Height: newHeight, DeviceScaleFactor: 1}
	s.mu.Unlock()
	wg.Go(p.applyPendingMetrics)
	noneWithin(t, cp.resized, "the deferred viewport reached the browser during the capture")
	endCaptures()
	wg.Wait()
	assert.Equal(t, metricsOf(newWidth, newHeight), cp.present(), "the page has the deferred viewport")
}

// A screenshot that starts during a viewport change measures its region after
// the change, so the image shows the page in its new size.
func TestScreenshotMeasuresThePageAfterARunningViewportChange(t *testing.T) {
	t.Parallel()
	for name, q := range map[string]*leapmuxv1.BrowserScreenshotQuery{
		"viewport":  {},
		"full page": {FullPage: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, cp, endCaptures, applyResize := openClippingPage(t)
			endCaptures()
			var wg sync.WaitGroup
			wg.Go(func() { changeViewport(t, s) })
			testutil.Receive(t, cp.resized, "the viewport change to start")
			wg.Go(func() { takeScreenshot(t, s, q) })
			noneWithin(t, cp.measured, "the screenshot measured the page during the viewport change")
			applyResize()
			wg.Wait()
			require.Len(t, cp.shots, 1)
			assert.InDelta(t, newWidth, cp.shots[0].Clip.Width, 0)
			assert.Equal(t, metricsOf(newWidth, newHeight), cp.present())
		})
	}
}

// Input of the user goes to the page while a capture runs.
func TestUserInputDoesNotWaitForARunningCapture(t *testing.T) {
	t.Parallel()
	s, cp, endCaptures, _ := openClippingPage(t)
	var wg sync.WaitGroup
	wg.Go(func() { takeScreenshot(t, s, &leapmuxv1.BrowserScreenshotQuery{FullPage: true}) })
	testutil.Receive(t, cp.captured, "the capture to start")
	require.NoError(t, s.ApplyInput(testutil.DeadlineContext(t), "viewer", 1, textBatch("a")), "the input ends while the capture still runs")
	endCaptures()
	wg.Wait()
}

func pendingMetrics(p *Page) (viewport, scrollbars bool) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.pendingViewport != nil, p.pendingScrollbars
}

// A dialog that opens during a capture blocks the restore of the scrollbars.
// They return when the dialog closes, and the page keeps its own metrics.
func TestScrollbarsReturnAfterADialogThatOpenedDuringACapture(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-dialog", "")
	f.open(s)
	p := pageOf(t, s, "")
	sp := hookScrollbarPage(t, f)
	before := metricsOverrides(t, f)
	// Only the dialog ends the capture: its answer waits for that end.
	returned := make(chan struct{})
	sp.onCapture = func() {
		f.server.emit(p.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "wait"})
		<-returned
	}
	_, _, err := s.Screenshot(testutil.DeadlineContext(t), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
	close(returned)
	require.ErrorIs(t, err, errDialogOpen)
	_, scrollbars := pendingMetrics(p)
	assert.True(t, scrollbars, "the scrollbars wait for the dialog")

	f.server.emit(p.sessionID, "Page.javascriptDialogClosed", map[string]any{"result": true})
	eventually(t, "the scrollbars to return", func() bool {
		_, scrollbars := pendingMetrics(p)
		return !scrollbars
	})
	assert.True(t, sp.layoutHasScrollbar())
	after := metricsOverrides(t, f)
	assert.Equal(t, before[len(before)-1], after[len(after)-1], "the page keeps its own metrics")
}

// A dialog can close before the page records what it blocked. No close starts
// that work then, so the record starts it.
func TestDeferredMetricsStartWhenTheDialogAlreadyClosed(t *testing.T) {
	t.Parallel()
	s, cp, _, applyResize := openClippingPage(t)
	applyResize()
	p := pageOf(t, s, "")
	p.deferMetrics(func() {
		p.pendingViewport = &leapmuxv1.BrowserViewport{Width: newWidth, Height: newHeight, DeviceScaleFactor: 1}
		p.pendingScrollbars = true
	})
	eventually(t, "both changes", func() bool {
		viewport, scrollbars := pendingMetrics(p)
		return !viewport && !scrollbars
	})
	assert.Equal(t, metricsOf(newWidth, newHeight), cp.present(), "the scrollbars return at the size of the deferred viewport")
}

// A second dialog that opens while the page makes the deferred changes holds
// the rest back until it closes too.
func TestDeferredMetricsWaitForASecondDialog(t *testing.T) {
	t.Parallel()
	s, cp, _, applyResize := openClippingPage(t)
	p := pageOf(t, s, "")
	alert := &leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT}
	p.setDialog(alert)
	p.deferMetrics(func() {
		p.pendingViewport = &leapmuxv1.BrowserViewport{Width: newWidth, Height: newHeight, DeviceScaleFactor: 1}
		p.pendingScrollbars = true
	})
	noneWithin(t, cp.resized, "a change reached the page while its dialog was open")

	p.setDialog(nil)
	testutil.Receive(t, cp.resized, "the deferred viewport")
	p.setDialog(alert)
	applyResize()
	// The action lock is free again when the first attempt ended.
	s.actionMu.Lock()
	_, scrollbars := pendingMetrics(p)
	s.actionMu.Unlock()
	assert.True(t, scrollbars, "the scrollbars wait for the second dialog")

	p.setDialog(nil)
	eventually(t, "both changes", func() bool {
		viewport, scrollbars := pendingMetrics(p)
		return !viewport && !scrollbars
	})
	assert.Equal(t, metricsOf(newWidth, newHeight), cp.present())
}

// A deferred viewport that the browser refuses does not keep the scrollbars
// hidden.
func TestDeferredScrollbarsReturnWhenTheDeferredViewportFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-deferred-refused", "")
	f.open(s)
	p := pageOf(t, s, "")
	f.server.hook(emulation.CommandSetDeviceMetricsOverride, func(raw json.RawMessage) (any, error) {
		var params emulation.SetDeviceMetricsOverrideParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		if params.Width == newWidth {
			return nil, errors.New("Internal error")
		}
		return nil, nil
	})
	p.deferMetrics(func() {
		p.pendingViewport = &leapmuxv1.BrowserViewport{Width: newWidth, Height: newHeight, DeviceScaleFactor: 1}
		p.pendingScrollbars = true
	})
	eventually(t, "the scrollbars to return", func() bool {
		_, scrollbars := pendingMetrics(p)
		return !scrollbars
	})
	viewport, _ := pendingMetrics(p)
	assert.True(t, viewport, "the refused viewport stays pending")
	after := metricsOverrides(t, f)
	assert.Equal(t, metricsOf(defaultViewportWidth, defaultViewportHeight), after[len(after)-1])
}
