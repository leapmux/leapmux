package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// redirectServer serves /start, which redirects to /final.
func redirectServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<title>Final</title><p>arrived</p>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Chromium reports a redirect as a new request under the same id: the
// network ring keeps each hop, the first with the redirect's status.
func TestNetworkRecordsEachHopOfARealRedirect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := redirectServer(t)
	s := h.open("tab-real-redirect", srv.URL+"/start")
	waitState(t, s, "the final page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Final"
	})
	var hops []*leapmuxv1.BrowserNetworkEntry
	integrationEventually(t, "both hops", func() bool {
		res, _, err := s.NetworkList(t.Context(), "", UserCaller, &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true, UrlContains: srv.URL})
		require.NoError(t, err)
		hops = nil
		for _, e := range res.GetEntries() {
			if e.GetUrl() == srv.URL+"/start" || e.GetUrl() == srv.URL+"/final" {
				hops = append(hops, e)
			}
		}
		return len(hops) == 2 && hops[1].GetStatus() == http.StatusOK
	})
	assert.Equal(t, srv.URL+"/start", hops[0].GetUrl())
	assert.Equal(t, int32(http.StatusFound), hops[0].GetStatus(), "the redirect ends the first hop")
	assert.Equal(t, srv.URL+"/final", hops[1].GetUrl())
	assert.Equal(t, hops[0].GetRequestId(), hops[1].GetRequestId(), "both hops share the request id")

	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	got, _, err := s.NetworkGet(ctx, "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: hops[0].GetRequestId(), IncludeBodies: true})
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/final", got.GetEntry().GetUrl(), "the id reads the last hop")
	assert.Contains(t, string(got.GetResponseBody()), "arrived")
}

// requireRedPNG decodes a PNG and requires that each corner and the center
// are red: the image shows the red box and nothing beside it.
func requireRedPNG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	b := img.Bounds()
	for _, pt := range []image.Point{
		{b.Min.X, b.Min.Y}, {b.Max.X - 1, b.Min.Y}, {b.Min.X, b.Max.Y - 1}, {b.Max.X - 1, b.Max.Y - 1},
		{(b.Min.X + b.Max.X) / 2, (b.Min.Y + b.Max.Y) / 2},
	} {
		r, g, bl, _ := img.At(pt.X, pt.Y).RGBA()
		assert.True(t, r>>8 > 200 && g>>8 < 60 && bl>>8 < 60, "the pixel at %v is %d,%d,%d, not red", pt, r>>8, g>>8, bl>>8)
	}
	return img
}

// A screenshot of an element far down the page scrolls it into view and
// captures exactly its box.
func TestScreenshotOfAnElementFarDownARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>Far</title><style>body{margin:0;background:#fff}</style>
<div style="height:3000px"></div>
<div role="img" aria-label="Red box" style="margin-left:37px;width:120px;height:40px;background:#f00"></div>
<div style="height:600px"></div>`})
	s := h.open("tab-real-element-shot", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Far"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: "Red box"})
	require.NoError(t, err)
	require.Len(t, found.GetElements(), 1)

	shot, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{Ref: found.GetElements()[0].GetRef()}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, "image/png", shot.GetMimeType())
	assert.Equal(t, int32(120), shot.GetWidth())
	assert.Equal(t, int32(40), shot.GetHeight())
	img := requireRedPNG(t, shot.GetImage())
	assert.Equal(t, image.Rect(0, 0, 120, 40), img.Bounds())
}

// Chromium hides the scrollbars when it captures beyond the viewport, which
// makes the page wider. A screenshot of a page with a vertical scrollbar must
// still show each element where the clip expects it.
func TestScreenshotOfARealPageWithAScrollbarIsNotShifted(t *testing.T) {
	t.Parallel()
	requireScreenshotsFitTheScrollbar(t, newHarness(t))
}

func requireScreenshotsFitTheScrollbar(t *testing.T, h *harness) {
	t.Helper()
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Scrollbar</title><style>
body{margin:0;background:#fff}
.box{margin:0 100px 0 auto;background:#f00}
#edge{position:absolute;top:0;right:0;width:50px;height:100%;background:#f00}
#page{position:relative}</style>
<div id="page">
<div id="edge"></div>
<div style="height:100px"></div>
<div class="box" role="img" aria-label="Visible box" style="width:120px;height:40px"></div>
<div style="height:1500px"></div>
<div class="box" role="img" aria-label="Distant box" style="width:120px;height:40px"></div>
<div style="height:1500px"></div>
<div class="box" role="img" aria-label="Tall box" style="width:120px;height:1400px"></div>
<div style="height:100px"></div>
</div>`})
	s := h.open("tab-real-scrollbar-shot", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Scrollbar"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	scrollbar := func() string {
		return evalJSONOn(t, ctx, s, "innerWidth - document.documentElement.clientWidth")
	}
	before := scrollbar()
	require.NotEqual(t, "0", before, "the page has a vertical scrollbar that takes space")

	for _, tc := range []struct {
		name          string
		width, height int32
	}{
		{"Visible box", 120, 40},
		{"Distant box", 120, 40},
		{"Tall box", 120, 1400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: tc.name})
			require.NoError(t, err)
			require.Len(t, found.GetElements(), 1)
			shot, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{Ref: found.GetElements()[0].GetRef()}, Actor{User: true})
			require.NoError(t, err)
			assert.Equal(t, tc.width, shot.GetWidth())
			assert.Equal(t, tc.height, shot.GetHeight())
			requireRedPNG(t, shot.GetImage())
			assert.Equal(t, before, scrollbar(), "the page has its scrollbar again")
		})
	}

	// The red column takes the last 50 px of the page, so it ends at the
	// right edge of the image, and its left edge is 50 px before that.
	for name, query := range map[string]*leapmuxv1.BrowserScreenshotQuery{
		"viewport":  {},
		"full page": {FullPage: true},
	} {
		t.Run(name, func(t *testing.T) {
			shot, _, err := s.Screenshot(ctx, "", query, Actor{User: true})
			require.NoError(t, err)
			img, err := png.Decode(bytes.NewReader(shot.GetImage()))
			require.NoError(t, err)
			b := img.Bounds()
			red := 0
			for x := b.Max.X - 1; x >= b.Min.X; x-- {
				if r, g, _, _ := img.At(x, b.Min.Y+20).RGBA(); r>>8 <= 200 || g>>8 >= 60 {
					break
				}
				red++
			}
			assert.Equal(t, 50, red, "the image %v holds the whole column", b)
			assert.Equal(t, before, scrollbar(), "the page has its scrollbar again")
		})
	}
}

// A page chooses its layout for a phone or a computer also by the size of the screen. A
// browser without a window has a screen of 800 by 600.
func TestTheScreenOfARealPageHasTheSizeOfItsViewport(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": "<!doctype html><title>Screen</title>"})
	s := h.open("tab-real-screen", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	for _, viewport := range []*leapmuxv1.BrowserViewport{
		{Width: 1300, Height: 900, DeviceScaleFactor: 2},
		{Width: 390, Height: 844, DeviceScaleFactor: 3},
	} {
		_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: viewport}}, ActionOptions{})
		require.NoError(t, err)
		assert.JSONEq(t, fmt.Sprintf("[%[1]d, %[2]d, %[1]d, %[2]d]", viewport.GetWidth(), viewport.GetHeight()),
			evalJSONOn(t, ctx, s, "[screen.width, screen.height, innerWidth, innerHeight]"))
	}
}

// The scrollbars return also when the viewport has the size that the browser
// gives the view without an override. Clearing the override changes no size
// then, so it causes no layout that could show them.
func TestScreenshotOfARealPageWithTheBrowsersOwnViewSizeKeepsTheScrollbar(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Own size</title><body style="margin:0"><div style="height:5000px"></div>`})
	s := h.open("tab-real-scrollbar-own-size", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Own size"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, pageOf(t, s, "").call(ctx, emulation.CommandClearDeviceMetricsOverride, nil, nil))
	var size [2]int32
	require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, "[innerWidth, innerHeight]")), &size))
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: size[0], Height: size[1], DeviceScaleFactor: 1}}}, ActionOptions{})
	require.NoError(t, err)
	scrollbar := func() string {
		return evalJSONOn(t, ctx, s, "innerWidth - document.documentElement.clientWidth")
	}
	before := scrollbar()
	require.NotEqual(t, "0", before, "the page has a vertical scrollbar that takes space")

	// A layout that something else causes can bring the scrollbar back, so
	// one screenshot does not show a restore that causes none.
	for i := range 5 {
		_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		require.NoError(t, err)
		require.Equal(t, before, scrollbar(), "the page has its scrollbar again after screenshot %d", i+1)
	}
	assert.JSONEq(t, fmt.Sprintf("[%d, %d]", size[0], size[1]), evalJSONOn(t, ctx, s, "[innerWidth, innerHeight]"), "the viewport stays")
}

// The scrollbars of the elements inside the page are hidden in the image too,
// and they return with the one of the page.
func TestScreenshotOfARealPageHidesTheScrollbarsOfItsElements(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Inner</title><style>body{margin:0;background:#f00}
#scroller{width:300px;height:200px;overflow-y:scroll}</style>
<div id="scroller"><div style="height:2000px"></div></div><div style="height:3000px"></div>`})
	s := h.open("tab-real-scrollbar-inner", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Inner"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	scrollbar := func() string {
		return evalJSONOn(t, ctx, s, "(e => e.offsetWidth - e.clientWidth)(document.getElementById('scroller'))")
	}
	before := scrollbar()
	require.NotEqual(t, "0", before, "the element has a vertical scrollbar that takes space")
	evalJSONOn(t, ctx, s, "document.getElementById('scroller').scrollTop = 500")

	shot, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
	require.NoError(t, err)
	img, err := png.Decode(bytes.NewReader(shot.GetImage()))
	require.NoError(t, err)
	for y := range 200 {
		for x := 270; x < 300; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			require.True(t, r>>8 > 200 && g>>8 < 60 && b>>8 < 60, "the pixel at %d,%d is %d,%d,%d, not the red page", x, y, r>>8, g>>8, b>>8)
		}
	}
	assert.Equal(t, before, scrollbar(), "the element has its scrollbar again")
	assert.Equal(t, "500", evalJSONOn(t, ctx, s, "document.getElementById('scroller').scrollTop"), "the element keeps its scroll position")
}

// Chromium ends a capture with the size that the page had when the capture
// started. A viewport change that comes during the capture must still win.
func TestViewportChangeDuringAScreenshotOfARealPageStays(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Resize</title><body style="margin:0"><div style="height:3000px"></div>`})
	s := h.open("tab-real-resize-shot", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Resize"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	width := int32(900)
	for name, query := range map[string]*leapmuxv1.BrowserScreenshotQuery{
		"viewport":  {},
		"full page": {FullPage: true},
	} {
		// The delays spread the changes over the time that a capture takes.
		for _, delay := range []time.Duration{0, 20 * time.Millisecond, 40 * time.Millisecond, 60 * time.Millisecond} {
			width++
			shot := make(chan error, 1)
			go func() {
				_, _, err := s.Screenshot(ctx, "", query, Actor{User: true})
				shot <- err
			}()
			<-time.After(delay)
			_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: width, Height: 700, DeviceScaleFactor: 1}}}, ActionOptions{})
			require.NoError(t, err)
			require.NoError(t, <-shot)
			assert.JSONEq(t, fmt.Sprintf("[%d, 700]", width), evalJSONOn(t, ctx, s, "[innerWidth, innerHeight]"), "%s, viewport change after %v", name, delay)
		}
	}
}

// Chromium runs a capture to its end after its request was cancelled. That end
// must undo neither the next viewport nor the return of the scrollbars.
func TestViewportChangeAfterACancelledScreenshotOfARealPageStays(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Cancel</title><body style="margin:0"><div style="height:3000px"></div>`})
	s := h.open("tab-real-cancelled-shot", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Cancel"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	const state = "[innerWidth, innerHeight, innerWidth - document.documentElement.clientWidth]"
	var before [3]int32
	require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, state)), &before))
	require.NotZero(t, before[2], "the page has a vertical scrollbar that takes space")
	width := int32(900)
	for name, query := range map[string]*leapmuxv1.BrowserScreenshotQuery{
		"viewport":  {},
		"full page": {FullPage: true},
	} {
		for _, limit := range []time.Duration{15 * time.Millisecond, 30 * time.Millisecond, 45 * time.Millisecond, 60 * time.Millisecond} {
			width++
			shotCtx, stop := context.WithTimeout(ctx, limit)
			_, _, err := s.Screenshot(shotCtx, "", query, Actor{User: true})
			stop()
			if err != nil {
				require.ErrorIs(t, err, context.DeadlineExceeded)
			}
			_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: width, Height: 700, DeviceScaleFactor: 1}}}, ActionOptions{})
			require.NoError(t, err)
			// A capture that still ran would end in this time.
			<-time.After(200 * time.Millisecond)
			assert.JSONEq(t, fmt.Sprintf("[%d, 700, %d]", width, before[2]), evalJSONOn(t, ctx, s, state), "%s, cancelled after %v", name, limit)
		}
	}
}

// evalOnPage gives the JSON of an expression. Unlike evalJSONOn, it runs no action, so it
// waits for no effects. It is empty after an error, as while a document opens.
func evalOnPage(ctx context.Context, p *Page, expression string) string {
	var out runtime.EvaluateResult
	if err := p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: expression, ReturnByValue: new(true)}, &out); err != nil || out.Result == nil {
		return ""
	}
	return string(out.Result.Value)
}

// Chromium never ends a capture that starts directly before the page opens another
// document, and it keeps the metrics of the capture. A click must reach its target
// also then, and it must not wait for the full time of a capture.
func TestClicksOfARealPageArriveAfterACaptureDuringANavigation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const form = `<title>form</title><input id="email" style="position:absolute;left:50px;top:200px;width:200px;height:40px">`
	srv := servePages(t, map[string]string{"/": form})
	// Another site gives the page another process, as most navigations do.
	sites := []string{srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)}
	// A run stops when it has enough lost captures, and fails when it has none. A busy host
	// loses fewer of them, so a run without one goes on for longer.
	const maxRounds, maxRoundsWithoutLoss, enough = 12, 60, 4
	for name, capture := range map[string]func(ctx context.Context, s *Session, p *Page) error{
		// Without a clip, Chromium scales the page, so a metric that stays moves the click.
		"a capture that scales the page": func(ctx context.Context, s *Session, p *Page) error {
			if err := s.castMu.Lock(ctx); err != nil {
				return err
			}
			defer s.castMu.Unlock()
			_, err := p.capture(ctx, &cdppage.CaptureScreenshotParams{Format: cdppage.CaptureScreenshotFormatPng}, captureEndLimit)
			return err
		},
		"a full-page screenshot": func(ctx context.Context, s *Session, _ *Page) error {
			_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
			return err
		},
		"a viewport matrix": func(ctx context.Context, s *Session, _ *Page) error {
			_, err := s.CaptureViewportMatrixImages(ctx, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{Viewports: []*leapmuxv1.BrowserViewport{{Width: 1440, Height: 900, DeviceScaleFactor: 1}}})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := h.open("tab-capture-navigation-"+strings.ReplaceAll(name, " ", "-"), sites[0]+"/")
			ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
			defer cancel()
			require.NoError(t, s.setViewport(ctx, &leapmuxv1.BrowserViewport{Width: 390, Height: 600, DeviceScaleFactor: 3}))
			p := pageOf(t, s, "")
			captureStarted := make(chan struct{}, 1)
			hook := func() {
				select {
				case captureStarted <- struct{}{}:
				default:
				}
			}
			p.onCaptureStart.Store(&hook)
			t.Cleanup(func() { p.onCaptureStart.Store(nil) })
			lost, rounds := 0, 0
			for lost < enough && (rounds < maxRounds || (lost == 0 && rounds < maxRoundsWithoutLoss)) {
				rounds++
				// Drain any stale signal before launching the next capture.
				select {
				case <-captureStarted:
				default:
				}
				captured := make(chan error, 1)
				started := time.Now()
				go func() { captured <- capture(ctx, s, p) }()
				// Wait until Page.captureScreenshot is about to run so extra setup calls
				// (such as resizing a viewport matrix) cannot push capture past the navigation.
				var err error
				var finishedEarly bool
				select {
				case <-captureStarted:
					time.Sleep(time.Duration(2*(rounds%4)) * time.Millisecond)
				case err = <-captured:
					finishedEarly = true
				case <-ctx.Done():
					require.NoError(t, ctx.Err())
				}
				site := sites[rounds%2]
				require.NoError(t, p.call(ctx, cdppage.CommandNavigate, &cdppage.NavigateParams{URL: site + "/"}, nil))
				// Chromium can also refuse a capture while the page changes its process.
				if !finishedEarly {
					err = <-captured
				}
				if errors.Is(err, errCaptureLost) {
					lost++
					assert.Less(t, time.Since(started), captureEndLimit, "a navigation ends the wait sooner")
				}
				integrationEventually(t, "the page to load", func() bool {
					return evalOnPage(ctx, p, "document.readyState === 'complete' && !!document.getElementById('email') && location.origin") == `"`+site+`"`
				})
				require.NoError(t, s.ApplyInput(ctx, "viewer", uint64(rounds), append(mouseClickBatch(150, 220),
					&leapmuxv1.BrowserInputEvent{Event: &leapmuxv1.BrowserInputEvent_InsertText{InsertText: "hi"}})))
				require.Equal(t, `"hi"`, evalOnPage(ctx, p, "document.getElementById('email').value"), "navigation %d, %d lost captures", rounds, lost)
				assert.Equal(t, "[390,600,3]", evalOnPage(ctx, p, "[innerWidth, innerHeight, devicePixelRatio]"), "the page has its own viewport")
			}
			t.Logf("%d of %d captures were lost", lost, rounds)
			require.Positive(t, lost, "no capture lost its page in %d navigations, so this run shows nothing about lost captures", rounds)
		})
	}
}

// A dialog that opens while the scrollbars are hidden blocks the restore. The
// restore does not wait for it, and Chromium shows the scrollbars when the
// dialog closes.
func TestHiddenScrollbarsOfARealPageReturnAfterADialog(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Dialog</title><body style="margin:0"><div style="height:3000px"></div>`})
	s := h.open("tab-real-scrollbar-dialog", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Dialog"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	p := pageOf(t, s, "")
	scrollbar := func() string {
		return evalJSONOn(t, ctx, s, "innerWidth - document.documentElement.clientWidth")
	}
	before := scrollbar()
	require.NotEqual(t, "0", before, "the page has a vertical scrollbar that takes space")

	resume, err := p.pauseScreencastForCrop(ctx)
	require.NoError(t, err)
	show, err := p.hideScrollbars(ctx)
	require.NoError(t, err)
	assert.Equal(t, "0", scrollbar(), "the scrollbar is hidden")
	// A synchronous alert pauses evaluation. Wait for the dialog signal
	// directly so the CDP reply cannot race a timer that opens the dialog.
	err = p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: "alert('Hello')"}, nil)
	require.ErrorIs(t, err, errDialogOpen)
	waitState(t, s, "the dialog", func(st *leapmuxv1.BrowserState) bool { return st.GetDialog() != nil })
	started := time.Now()
	show()
	resume()
	assert.Less(t, time.Since(started), pageCallTimeout, "the restore does not wait for the dialog")

	_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}}}, ActionOptions{})
	require.NoError(t, err)
	eventually(t, "the page has its scrollbar again", func() bool { return scrollbar() == before })
}
