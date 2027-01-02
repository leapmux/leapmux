package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/emulation"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// layoutMetricsAnswer is Chromium's answer to Page.getLayoutMetrics for a
// viewport of clientWidth x clientHeight CSS px scrolled to pageX, pageY, over
// a document of contentWidth x contentHeight.
func layoutMetricsAnswer(pageX, pageY, clientWidth, clientHeight, contentWidth, contentHeight float64) map[string]any {
	visual := map[string]any{"offsetX": 0, "offsetY": 0, "pageX": pageX, "pageY": pageY, "clientWidth": clientWidth, "clientHeight": clientHeight, "scale": 1}
	layout := map[string]any{"pageX": int(pageX), "pageY": int(pageY), "clientWidth": int(clientWidth), "clientHeight": int(clientHeight)}
	content := map[string]any{"x": 0, "y": 0, "width": contentWidth, "height": contentHeight}
	return map[string]any{
		"layoutViewport": layout, "visualViewport": visual, "contentSize": content,
		"cssLayoutViewport": layout, "cssVisualViewport": visual, "cssContentSize": content,
	}
}

// capturedShot is the params of one Page.captureScreenshot.
type capturedShot struct {
	Format  string `json:"format"`
	Quality *int   `json:"quality"`
	Clip    struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
		Scale  float64 `json:"scale"`
	} `json:"clip"`
	CaptureBeyondViewport bool `json:"captureBeyondViewport"`
}

// metricsOverrides reads the params of each Emulation.setDeviceMetricsOverride
// that the browser received.
func metricsOverrides(t *testing.T, f *sessionFixture) []emulation.SetDeviceMetricsOverrideParams {
	t.Helper()
	var out []emulation.SetDeviceMetricsOverrideParams
	for _, c := range f.server.callLog(emulation.CommandSetDeviceMetricsOverride) {
		var params emulation.SetDeviceMetricsOverrideParams
		require.NoError(t, json.Unmarshal(c.params, &params))
		out = append(out, params)
	}
	return out
}

// screenshotCaptures records each Page.captureScreenshot of a session.
type screenshotCaptures struct {
	mu    sync.Mutex
	shots []capturedShot
}

func (c *screenshotCaptures) all() []capturedShot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.shots)
}

// hookScreenshotCaptures answers each capture with the image that imageOf
// returns for its attempt, from 1, and records the capture's params.
func hookScreenshotCaptures(f *sessionFixture, imageOf func(attempt int) []byte) *screenshotCaptures {
	c := &screenshotCaptures{}
	f.server.hook("Page.captureScreenshot", func(params json.RawMessage) (any, error) {
		var shot capturedShot
		if err := json.Unmarshal(params, &shot); err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.shots = append(c.shots, shot)
		attempt := len(c.shots)
		c.mu.Unlock()
		return map[string]any{"data": imageOf(attempt)}, nil
	})
	return c
}

func encodedPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))))
	return buf.Bytes()
}

func encodedJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height)), nil))
	return buf.Bytes()
}

// oversizedPNG is a PNG of width x height whose bytes pass the cap of a
// full-page screenshot: the image's size reads from its header, so the
// padding after the image does not matter.
func oversizedPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	data := encodedPNG(t, width, height)
	return append(data, make([]byte, maxFullPageBytes+1-len(data))...)
}

func TestScreenshotRefusesAnInvalidQueryBeforeItOpens(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-args", "")
	const jpegFormat = leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG
	for name, q := range map[string]*leapmuxv1.BrowserScreenshotQuery{
		"a quality for a PNG":          {Quality: 50},
		"a JPEG quality above 100":     {Format: jpegFormat, Quality: 101},
		"a negative JPEG quality":      {Format: jpegFormat, Quality: -1},
		"a negative maximum width":     {MaxWidth: -1},
		"a negative maximum height":    {MaxHeight: -1},
		"a negative maximum pixels":    {MaxPixels: -1},
		"an element and the full page": {Ref: "e1", FullPage: true},
	} {
		_, _, err := s.Screenshot(t.Context(), "", q, Actor{User: true})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, name)
	}
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "no refused screenshot opened the session")
}

// A screenshot of the viewport captures the visible part of the document,
// at a scale that keeps the image within the maximum width in image pixels.
func TestScreenshotOfTheViewportScalesToTheMaximumWidth(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-viewport", "")
	f.open(s)
	var mu sync.Mutex
	metrics := layoutMetricsAnswer(5, 100, 2000, 1000, 2000, 5000)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return metrics, nil
	})
	setMetrics := func(m map[string]any) {
		mu.Lock()
		metrics = m
		mu.Unlock()
	}
	// The fake's image is small: the result's size comes from the image
	// that the browser returns, whatever the clip asked for.
	shotImage := encodedPNG(t, 392, 196)
	shots := hookScreenshotCaptures(f, func(int) []byte { return shotImage })
	overrides := f.server.called(emulation.CommandSetDeviceMetricsOverride)

	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, "image/png", res.GetMimeType())
	assert.Equal(t, shotImage, res.GetImage())
	assert.Equal(t, int32(392), res.GetWidth(), "the size comes from the image")
	assert.Equal(t, int32(196), res.GetHeight())
	require.Len(t, shots.all(), 1)
	shot := shots.all()[0]
	assert.Equal(t, "png", shot.Format)
	assert.Nil(t, shot.Quality, "a PNG has no quality")
	assert.False(t, shot.CaptureBeyondViewport, "a capture beyond the viewport hides the scrollbars, which shifts the page under the clip")
	assert.Equal(t, overrides, f.server.called(emulation.CommandSetDeviceMetricsOverride), "the layout that the user sees stays")
	assert.InDelta(t, 5, shot.Clip.X, 0)
	assert.InDelta(t, 100, shot.Clip.Y, 0, "the clip is in document coordinates")
	assert.InDelta(t, 2000, shot.Clip.Width, 0)
	assert.InDelta(t, 1000, shot.Clip.Height, 0)
	assert.InDelta(t, 1568.0/2000, shot.Clip.Scale, 1e-9)

	setMetrics(layoutMetricsAnswer(0, 0, 800, 600, 800, 600))
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
	require.NoError(t, err)
	assert.InDelta(t, 1, shots.all()[1].Clip.Scale, 0, "a viewport narrower than the maximum is never scaled up")

	// At a device scale factor of 2, each CSS px is two image px.
	_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 1000, Height: 800, DeviceScaleFactor: 2}}}, ActionOptions{})
	require.NoError(t, err)
	setMetrics(layoutMetricsAnswer(0, 0, 1000, 800, 1000, 800))
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{MaxWidth: 500}, Actor{User: true})
	require.NoError(t, err)
	assert.InDelta(t, 0.25, shots.all()[2].Clip.Scale, 1e-9)
}

func TestScreenshotOfJPEGTakesTheDefaultQuality(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-jpeg", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 640, 480, 640, 480), nil
	})
	shotImage := encodedJPEG(t, 64, 48)
	shots := hookScreenshotCaptures(f, func(int) []byte { return shotImage })
	jpegFormat := leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG

	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Format: jpegFormat}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, "image/jpeg", res.GetMimeType())
	assert.Equal(t, int32(64), res.GetWidth())
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Format: jpegFormat, Quality: 1}, Actor{User: true})
	require.NoError(t, err)
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Format: jpegFormat, Quality: 100}, Actor{User: true})
	require.NoError(t, err)

	all := shots.all()
	require.Len(t, all, 3)
	var qualities []int
	for _, shot := range all {
		assert.Equal(t, "jpeg", shot.Format)
		require.NotNil(t, shot.Quality)
		qualities = append(qualities, *shot.Quality)
	}
	assert.Equal(t, []int{defaultJPEGQuality, 1, 100}, qualities, "no quality takes the default; 1 and 100 are valid")
}

// A full-page screenshot above 8 MiB is taken again at a smaller scale until
// it fits. A screenshot of the viewport is never taken again.
func TestScreenshotOfTheFullPageShrinksUntilItFits(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-shrink", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 400, 1000, 800, 3000, 10000), nil
	})
	big := oversizedPNG(t, 30, 100)
	small := encodedPNG(t, 12, 40)
	shots := hookScreenshotCaptures(f, func(attempt int) []byte {
		if attempt == 1 {
			return big
		}
		return small
	})

	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, int32(12), res.GetWidth(), "the image that fits stands")
	assert.Equal(t, small, res.GetImage())
	all := shots.all()
	require.Len(t, all, 2)
	first, second := all[0].Clip, all[1].Clip
	assert.InDelta(t, 0, first.X, 0)
	assert.InDelta(t, 0, first.Y, 0, "the full page starts at the document's top, wherever the viewport is")
	assert.InDelta(t, 3000, first.Width, 0)
	assert.InDelta(t, 10000, first.Height, 0)
	assert.InDelta(t, 1568.0/3000, first.Scale, 1e-9)
	want := first.Scale * math.Sqrt(float64(maxFullPageBytes)/float64(len(big))) * 0.9
	assert.InDelta(t, want, second.Scale, 1e-9, "the side shrinks with the square root of the size, with a margin")

	viewport := hookScreenshotCaptures(f, func(int) []byte { return big })
	res, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
	require.NoError(t, err)
	assert.Len(t, viewport.all(), 1, "only a full-page screenshot is taken again")
	assert.Len(t, res.GetImage(), len(big))
}

// A page that never fits fails after the last attempt.
func TestScreenshotOfTheFullPageStopsAfterItsLastAttempt(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-attempts", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 50000), nil
	})
	big := oversizedPNG(t, 10, 500)
	shots := hookScreenshotCaptures(f, func(int) []byte { return big })
	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
	assert.ErrorContains(t, err, "8 MiB")
	assert.Zero(t, len(res.GetImage()))
	all := shots.all()
	require.Len(t, all, maxScreenshotAttempts)
	for i := 1; i < len(all); i++ {
		assert.Less(t, all[i].Clip.Scale, all[i-1].Clip.Scale, "attempt %d is smaller than the one before", i+1)
	}
}

// A screenshot of an element scrolls it into view first, then reads the
// viewport's offset again, and clips to the element's box in the document.
func TestScreenshotOfAnElementClipsToItsBoxInTheDocument(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-element", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-shot"}}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		if f.server.called("DOM.scrollIntoViewIfNeeded") == 0 {
			return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 3000), nil
		}
		// The scroll into view moved the viewport down the document.
		return layoutMetricsAnswer(7, 300, 1000, 800, 1000, 3000), nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		return map[string]any{"quads": []any{[]any{10, 20, 110, 20, 110, 70, 10, 70}}}, nil
	})
	shotImage := encodedPNG(t, 100, 50)
	shots := hookScreenshotCaptures(f, func(int) []byte { return shotImage })
	ref := assignRef(t, s, "button", "Save", 41)

	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, int32(100), res.GetWidth())
	require.Len(t, shots.all(), 1)
	clip := shots.all()[0].Clip
	assert.InDelta(t, 17, clip.X, 0)
	assert.InDelta(t, 320, clip.Y, 0, "the box is in the viewport; the clip adds the viewport's offset after the scroll")
	assert.InDelta(t, 100, clip.Width, 0)
	assert.InDelta(t, 50, clip.Height, 0)
	assert.InDelta(t, 1, clip.Scale, 0, "an element narrower than the maximum is not scaled")
	methods := methodsOnSession(f.server, p1.sessionID)
	scroll := slices.Index(methods, "DOM.scrollIntoViewIfNeeded")
	require.GreaterOrEqual(t, scroll, 0)
	assert.Equal(t, 1, slices.Index(methods[scroll:], "Page.getLayoutMetrics"), "the offset is read again right after the scroll")
	assert.Contains(t, methods, "Runtime.releaseObject", "the resolved element remote object is released")
}

func TestScreenshotOfAnElementThatCannotBeCapturedFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-element-fails", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 800), nil
	})
	var mu sync.Mutex
	resolveErr, scrollErr := error(nil), error(nil)
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if resolveErr != nil {
			return nil, resolveErr
		}
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-shot"}}, nil
	})
	f.server.hook("DOM.scrollIntoViewIfNeeded", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return nil, scrollErr
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		return map[string]any{"quads": []any{}}, nil
	})
	set := func(resolve, scroll error) {
		mu.Lock()
		resolveErr, scrollErr = resolve, scroll
		mu.Unlock()
	}
	shots := hookScreenshotCaptures(f, func(int) []byte { return nil })
	ref := assignRef(t, s, "button", "Hidden", 42)
	shoot := func() error {
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{User: true})
		return err
	}

	var actionErr *ActionError
	require.ErrorAs(t, shoot(), &actionErr)
	assert.Equal(t, "the element has no size to capture", actionErr.Message)

	set(nil, errors.New("Node does not have a layout object"))
	require.ErrorAs(t, shoot(), &actionErr)
	assert.Equal(t, "the element is not rendered: it has no layout box", actionErr.Message)

	set(errors.New("No node with given id found"), nil)
	require.ErrorIs(t, shoot(), ErrStaleRef)
	assert.Empty(t, shots.all(), "nothing was captured")
}

func TestScreenshotOfAPageThatCannotBeCapturedFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-page-fails", "")
	f.open(s)
	var mu sync.Mutex
	var metrics any
	var metricsErr error
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return metrics, metricsErr
	})
	setMetrics := func(m any, err error) {
		mu.Lock()
		metrics, metricsErr = m, err
		mu.Unlock()
	}
	var capture []byte
	var captureErr error
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return map[string]any{"data": capture}, captureErr
	})
	setCapture := func(data []byte, err error) {
		mu.Lock()
		capture, captureErr = data, err
		mu.Unlock()
	}
	shoot := func(q *leapmuxv1.BrowserScreenshotQuery) error {
		_, _, err := s.Screenshot(t.Context(), "", q, Actor{User: true})
		return err
	}

	setMetrics(layoutMetricsAnswer(0, 0, 1000, 800, 0, 0), nil)
	var actionErr *ActionError
	require.ErrorAs(t, shoot(&leapmuxv1.BrowserScreenshotQuery{FullPage: true}), &actionErr)
	assert.Equal(t, "the page has no content to capture", actionErr.Message)

	noViewport := layoutMetricsAnswer(0, 0, 1000, 800, 1000, 800)
	delete(noViewport, "cssVisualViewport")
	setMetrics(noViewport, nil)
	require.EqualError(t, shoot(&leapmuxv1.BrowserScreenshotQuery{}), "the page reports no viewport")

	setMetrics(nil, errors.New("Target closed"))
	err := shoot(&leapmuxv1.BrowserScreenshotQuery{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read the page's size")

	setMetrics(layoutMetricsAnswer(0, 0, 1000, 800, 1000, 800), nil)
	setCapture(nil, errors.New("Unable to capture screenshot"))
	err = shoot(&leapmuxv1.BrowserScreenshotQuery{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "capture the screenshot")
	assert.Contains(t, err.Error(), "Unable to capture screenshot")

	setCapture([]byte("not an image"), nil)
	err = shoot(&leapmuxv1.BrowserScreenshotQuery{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read the screenshot's size")
}

func TestScreenshotOfAnOffScreenElementRefusesToScrollWhileUserControls(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-user-scroll-guard", "")
	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	p1 := pageOf(t, s, "p1")
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-offscreen"}}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 3000), nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		// Off-screen below the 800px viewport.
		return map[string]any{"quads": []any{[]any{10, 1200, 110, 1200, 110, 1250, 10, 1250}}}, nil
	})
	shotImage := encodedPNG(t, 100, 50)
	hookScreenshotCaptures(f, func(int) []byte { return shotImage })
	ref := assignRef(t, s, "button", "Save", 43)

	_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{AgentTabID: "agent-1"})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	methods := methodsOnSession(f.server, p1.sessionID)
	assert.NotContains(t, methods, "DOM.scrollIntoViewIfNeeded")
	assert.Contains(t, methods, "Runtime.releaseObject")
}

func TestScreenshotClampsTallFullPageToMaxHeightAndMaxPixels(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-raster-bounds", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1568, 900, 1568, 12000), nil
	})
	// Attempt 1 returns an image slightly taller than maxHeight; attempt 2 fits.
	tall := encodedPNG(t, 1000, 8200)
	fit := encodedPNG(t, 900, 7500)
	shots := hookScreenshotCaptures(f, func(attempt int) []byte {
		if attempt == 1 {
			return tall
		}
		return fit
	})

	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{
		FullPage:  true,
		MaxWidth:  8192,
		MaxHeight: 8192,
		MaxPixels: 16_777_216,
	}, Actor{User: true})
	require.NoError(t, err)
	assert.LessOrEqual(t, res.GetWidth(), int32(8192))
	assert.LessOrEqual(t, res.GetHeight(), int32(8192))
	assert.LessOrEqual(t, int64(res.GetWidth())*int64(res.GetHeight()), int64(16_777_216))
	all := shots.all()
	require.Len(t, all, 2)
	wantScale := math.Min(8192.0/12000.0, math.Sqrt(16_777_216.0/(1568.0*12000.0)))
	assert.InDelta(t, wantScale, all[0].Clip.Scale, 1e-9, "initial scale clamps by height and pixel area")
	assert.Less(t, all[1].Clip.Scale, all[0].Clip.Scale, "post-decode oversize triggers scale-down retry")
}

func TestScreenshotRefNoScrollAllowAndErrorPathsUnderUserControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-user-paths", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-elem"}}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 100, 1000, 800, 1000, 3000), nil
	})
	var mu sync.Mutex
	var quadsResp any = map[string]any{"quads": []any{[]any{10, 20, 110, 20, 110, 70, 10, 70}}}
	var quadsErr error
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return quadsResp, quadsErr
	})
	setQuads := func(resp any, err error) {
		mu.Lock()
		quadsResp, quadsErr = resp, err
		mu.Unlock()
	}
	shotImage := encodedPNG(t, 100, 50)
	hookScreenshotCaptures(f, func(int) []byte { return shotImage })
	ref := assignRef(t, s, "button", "Save", 44)
	agent := Actor{AgentTabID: "agent-1"}
	user := Actor{User: true}

	// (a) Agent under USER control with element inside viewport succeeds with zero scroll.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, agent)
	require.NoError(t, err)
	assert.Equal(t, int32(100), res.GetWidth())
	assert.NotContains(t, methodsOnSession(f.server, p1.sessionID), "DOM.scrollIntoViewIfNeeded")

	// (b1) Agent under USER control with "Could not compute content quads." returns ActionError with zero scroll.
	setQuads(nil, errors.New("Could not compute content quads."))
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, agent)
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr)
	assert.Equal(t, "the element is not rendered: it has no layout box", actionErr.Message)
	assert.NotContains(t, methodsOnSession(f.server, p1.sessionID), "DOM.scrollIntoViewIfNeeded")

	// (b2) Agent under USER control with empty quads returns ActionError with zero scroll.
	setQuads(map[string]any{"quads": []any{}}, nil)
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, agent)
	require.ErrorAs(t, err, &actionErr)
	assert.Equal(t, "the element has no size to capture", actionErr.Message)
	assert.NotContains(t, methodsOnSession(f.server, p1.sessionID), "DOM.scrollIntoViewIfNeeded")

	// (c) User under USER control with off-screen element scrolls and succeeds.
	setQuads(map[string]any{"quads": []any{[]any{10, 1200, 110, 1200, 110, 1250, 10, 1250}}}, nil)
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, user)
	require.NoError(t, err)
	assert.Contains(t, methodsOnSession(f.server, p1.sessionID), "DOM.scrollIntoViewIfNeeded")

	// (d) Agent under AGENT control with off-screen element scrolls and succeeds.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	beforeScrolls := f.server.called("DOM.scrollIntoViewIfNeeded")
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, agent)
	require.NoError(t, err)
	assert.Equal(t, beforeScrolls+1, f.server.called("DOM.scrollIntoViewIfNeeded"))
	assert.GreaterOrEqual(t, f.server.called("Runtime.releaseObject"), 5, "every ref screenshot releases its remote object")
}

func TestScreenshotRetriesWhenDecodedWidthExceedsMaxWidth(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-width-retry", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 800, 600, 800, 600), nil
	})
	widePNG := encodedPNG(t, 1200, 400)
	fitPNG := encodedPNG(t, 500, 200)
	shots := hookScreenshotCaptures(f, func(attempt int) []byte {
		if attempt == 1 {
			return widePNG
		}
		return fitPNG
	})
	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{MaxWidth: 600}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, int32(500), res.GetWidth())
	all := shots.all()
	require.Len(t, all, 2, "must retry when decoded width exceeds max_width")
	assert.Less(t, all[1].Clip.Scale, all[0].Clip.Scale)

	// Exceeding max_width on every attempt fails after maxScreenshotAttempts.
	stuckShots := hookScreenshotCaptures(f, func(int) []byte { return widePNG })
	_, _, err = s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{MaxWidth: 600}, Actor{User: true})
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr)
	assert.Contains(t, actionErr.Message, "exceeds the requested pixel limits")
	assert.Len(t, stuckShots.all(), maxScreenshotAttempts)
}

func TestScreenshotOfOffScreenRefCancelsWhenUserTakesControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-take-control-race", "")
	f.open(s)
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-offscreen"}}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 3000), nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		return map[string]any{"quads": []any{[]any{10, 1400, 110, 1400, 110, 1450, 10, 1450}}}, nil
	})
	scrollStarted := make(chan struct{})
	scrollRelease := make(chan struct{})
	t.Cleanup(sync.OnceFunc(func() { close(scrollRelease) }))
	f.server.hook("DOM.scrollIntoViewIfNeeded", func(json.RawMessage) (any, error) {
		close(scrollStarted)
		<-scrollRelease
		return nil, nil
	})
	hookScreenshotCaptures(f, func(int) []byte { return encodedPNG(t, 100, 50) })
	ref := assignRef(t, s, "button", "BelowFold", 45)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)

	done := make(chan error, 1)
	go func() {
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{AgentTabID: "agent-1"})
		done <- err
	}()
	<-scrollStarted
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	err := <-done
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, msgUserTookControl, refused.Message)
}

func TestScreenshotRefPostScrollErrors(t *testing.T) {
	t.Parallel()
	t.Run("missing visual viewport after scroll", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-shot-post-scroll-novp", "")
		f.open(s)
		f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-elem"}}, nil
		})
		f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
			if f.server.called("DOM.scrollIntoViewIfNeeded") == 0 {
				return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 3000), nil
			}
			noVP := layoutMetricsAnswer(0, 0, 1000, 800, 1000, 3000)
			delete(noVP, "cssVisualViewport")
			return noVP, nil
		})
		ref := assignRef(t, s, "button", "Save", 46)
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{User: true})
		require.EqualError(t, err, "the page reports no viewport")
	})

	t.Run("unrendered element after scroll returns ActionError", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-shot-post-scroll-noquads", "")
		f.open(s)
		f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-elem"}}, nil
		})
		f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
			return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 3000), nil
		})
		f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
			return nil, errors.New("Could not compute content quads.")
		})
		ref := assignRef(t, s, "button", "Gone", 47)
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{User: true})
		var actionErr *ActionError
		require.ErrorAs(t, err, &actionErr)
		assert.Equal(t, "the element is not rendered: it has no layout box", actionErr.Message)
	})
}

func TestScreenshotCapsNonFullPageToArtifactSourceBytes(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-nonfull-cap", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	base := encodedPNG(t, 16, 16)
	overArtifact := append(append([]byte(nil), base...), make([]byte, contracts.MaxArtifactSourceBytes+1-len(base))...)
	small := encodedPNG(t, 8, 8)
	shots := hookScreenshotCaptures(f, func(attempt int) []byte {
		if attempt == 1 {
			return overArtifact
		}
		return small
	})
	res, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, small, res.GetImage())
	all := shots.all()
	require.Len(t, all, 2, "viewport screenshot exceeding MaxArtifactSourceBytes must scale down and retry")
	assert.Less(t, all[1].Clip.Scale, all[0].Clip.Scale)
}

func TestScreenshotPausesScreencastAroundCapture(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-shot-pause-cast", "")
	f.open(s)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 2400), nil
	})
	viewer := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	defer viewer.Close()
	eventually(t, "screencast started", func() bool {
		return f.server.called("Page.startScreencast") >= 1
	})

	beforeStops := f.server.called("Page.stopScreencast")
	beforeStarts := f.server.called("Page.startScreencast")
	var stopsDuringCapture int
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		stopsDuringCapture = f.server.called("Page.stopScreencast")
		return map[string]any{"data": base64.StdEncoding.EncodeToString(encodedPNG(t, 16, 16))}, nil
	})

	_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, beforeStops+1, stopsDuringCapture, "screencast must stop before Page.captureScreenshot")
	assert.Equal(t, beforeStarts+1, f.server.called("Page.startScreencast"), "screencast must resume after Page.captureScreenshot")
}

// scrollbarPage is a fake page whose vertical scrollbar takes 15 of 1000 CSS
// px. Like Chromium, it lays itself out only when something reads its layout
// and one of these changed since the last layout:
//   - The size of the view.
//   - The scrollbar type, unless a capture beyond the viewport laid the page
//     out as a whole document. The page then does not count as a scroller.
//
// Emulation.setScrollbarsHidden alone causes no layout.
type scrollbarPage struct {
	mu            sync.Mutex
	hidden        bool     // Emulation.setScrollbarsHidden
	overlay       bool     // the scrollbar type of the metrics override
	size          [2]int64 // the size of the metrics override
	laidOutSize   [2]int64
	laidOutHidden bool // whether the present layout has no scrollbar
	typeChanged   bool // a changed scrollbar type waits for a layout
	wholeDocument bool // whether a capture made the present layout
	shots         []capturedShot
	hideErr       error // the answer to a hide, which still takes effect
	captureErr    error
	onCapture     func()
}

func hookScrollbarPage(t *testing.T, f *sessionFixture) *scrollbarPage {
	t.Helper()
	initial := metricsOverrides(t, f)
	require.NotEmpty(t, initial, "the page has its first metrics override")
	last := initial[len(initial)-1]
	size := [2]int64{last.Width, last.Height}
	sp := &scrollbarPage{size: size, laidOutSize: size}
	img := encodedPNG(t, 10, 10)
	f.server.hook(emulation.CommandSetScrollbarsHidden, func(raw json.RawMessage) (any, error) {
		var params emulation.SetScrollbarsHiddenParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		sp.hidden = params.Hidden
		return nil, nil
	})
	f.server.hook(emulation.CommandSetDeviceMetricsOverride, func(raw json.RawMessage) (any, error) {
		var params emulation.SetDeviceMetricsOverrideParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		overlay := params.ScrollbarType == emulation.SetDeviceMetricsOverrideScrollbarTypeOverlay
		sp.mu.Lock()
		defer sp.mu.Unlock()
		sp.size = [2]int64{params.Width, params.Height}
		if overlay != sp.overlay {
			sp.overlay = overlay
			sp.typeChanged = !sp.wholeDocument
		}
		if overlay {
			return nil, sp.hideErr
		}
		return nil, nil
	})
	f.server.hook("Page.captureScreenshot", func(params json.RawMessage) (any, error) {
		var shot capturedShot
		if err := json.Unmarshal(params, &shot); err != nil {
			return nil, err
		}
		sp.mu.Lock()
		if shot.CaptureBeyondViewport {
			sp.laidOutSize, sp.laidOutHidden = sp.size, true
			sp.typeChanged, sp.wholeDocument = false, true
		}
		sp.shots = append(sp.shots, shot)
		onCapture, err := sp.onCapture, sp.captureErr
		sp.mu.Unlock()
		if onCapture != nil {
			onCapture()
		}
		return map[string]any{"data": img}, err
	})
	width := func() float64 {
		if sp.layoutHasScrollbar() {
			return 985
		}
		return 1000
	}
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, width(), 800, width(), 3000), nil
	})
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-tall"}}, nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		// A centered element of 100 x 1200 CSS px.
		x := (width() - 100) / 2
		return map[string]any{"quads": []any{[]any{x, 10, x + 100, 10, x + 100, 1210, x, 1210}}}, nil
	})
	return sp
}

// layoutHasScrollbar lays the page out when that is necessary, and reports
// whether it has its scrollbar.
func (sp *scrollbarPage) layoutHasScrollbar() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.typeChanged || sp.size != sp.laidOutSize {
		sp.laidOutSize, sp.laidOutHidden = sp.size, sp.hidden || sp.overlay
		sp.typeChanged, sp.wholeDocument = false, false
	}
	return !sp.laidOutHidden
}

func (sp *scrollbarPage) onlyShot(t *testing.T) capturedShot {
	t.Helper()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	require.Len(t, sp.shots, 1)
	return sp.shots[0]
}

// A capture beyond the viewport has no scrollbars, so its clip comes from the
// layout without them, and the page gets them back in every case.
func TestScreenshotBeyondTheViewportMeasuresThePageWithoutScrollbars(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T, tab string) (*Session, *scrollbarPage) {
		t.Helper()
		f := newSessionFixture(t, nil)
		s := f.session(tab, "")
		f.open(s)
		return s, hookScrollbarPage(t, f)
	}

	t.Run("full page", func(t *testing.T) {
		t.Parallel()
		s, sp := open(t, "tab-shot-bar-full")
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		require.NoError(t, err)
		shot := sp.onlyShot(t)
		assert.True(t, shot.CaptureBeyondViewport)
		assert.InDelta(t, 1000, shot.Clip.Width, 0, "the clip includes the width that the scrollbar had")
		assert.True(t, sp.layoutHasScrollbar())
	})

	t.Run("element taller than the viewport", func(t *testing.T) {
		t.Parallel()
		s, sp := open(t, "tab-shot-bar-tall")
		ref := assignRef(t, s, "group", "Tall", 60)
		s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{Ref: ref}, Actor{AgentTabID: "agent-1"})
		require.NoError(t, err)
		shot := sp.onlyShot(t)
		assert.True(t, shot.CaptureBeyondViewport)
		assert.InDelta(t, 450, shot.Clip.X, 0, "the element is centered in the page without a scrollbar")
		assert.True(t, sp.layoutHasScrollbar())
	})

	t.Run("failed capture", func(t *testing.T) {
		t.Parallel()
		s, sp := open(t, "tab-shot-bar-fail")
		sp.captureErr = errors.New("Unable to capture screenshot")
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		require.ErrorContains(t, err, "Unable to capture screenshot")
		assert.True(t, sp.layoutHasScrollbar())
	})

	t.Run("cancelled request", func(t *testing.T) {
		t.Parallel()
		s, sp := open(t, "tab-shot-bar-cancel")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// The answer waits for the end of the screenshot. Otherwise it can
		// reach the request before the cancellation does.
		returned := make(chan struct{})
		sp.onCapture = func() {
			cancel()
			<-returned
		}
		_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		close(returned)
		require.ErrorIs(t, err, context.Canceled)
		assert.True(t, sp.layoutHasScrollbar(), "the restore does not depend on the request")
	})

	t.Run("scrollbars that cannot be hidden", func(t *testing.T) {
		t.Parallel()
		s, sp := open(t, "tab-shot-bar-hide-fail")
		sp.hideErr = errors.New("Internal error")
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		require.ErrorContains(t, err, "hide the scrollbars")
		sp.mu.Lock()
		assert.Empty(t, sp.shots, "an image with the wrong layout is never taken")
		sp.mu.Unlock()
		assert.True(t, sp.layoutHasScrollbar(), "a hide that failed can still have taken effect")
	})
}

// The overrides that hide the scrollbars and show them again start from the
// size and the scale that the page has at that time, and end with them.
func TestScreenshotBeyondTheViewportKeepsTheMetricsOfThePage(t *testing.T) {
	t.Parallel()
	const overlay = emulation.SetDeviceMetricsOverrideScrollbarTypeOverlay
	metrics := func(width, height int64, scale float64, scrollbar emulation.SetDeviceMetricsOverrideScrollbarType) emulation.SetDeviceMetricsOverrideParams {
		return emulation.SetDeviceMetricsOverrideParams{
			Width: width, Height: height, DeviceScaleFactor: scale, ScrollbarType: scrollbar,
			ScreenWidth: width, ScreenHeight: height,
		}
	}
	// taller makes only the page one pixel taller, which shows the scrollbars again.
	taller := func(params emulation.SetDeviceMetricsOverrideParams) emulation.SetDeviceMetricsOverrideParams {
		params.Height++
		return params
	}
	fullPage := func(t *testing.T, s *Session) {
		t.Helper()
		_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		require.NoError(t, err)
	}

	t.Run("viewport of the session", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-shot-metrics", "")
		f.open(s)
		sp := hookScrollbarPage(t, f)
		require.NoError(t, s.setViewport(t.Context(), &leapmuxv1.BrowserViewport{Width: 900, Height: 600, DeviceScaleFactor: 2}))
		before := len(metricsOverrides(t, f))
		fullPage(t, s)
		fullPage(t, s)
		assert.Equal(t, []emulation.SetDeviceMetricsOverrideParams{
			metrics(900, 600, 2, overlay), taller(metrics(900, 600, 2, "")), metrics(900, 600, 2, ""),
			metrics(900, 600, 2, overlay), taller(metrics(900, 600, 2, "")), metrics(900, 600, 2, ""),
		}, metricsOverrides(t, f)[before:], "the changes of one screenshot do not stay for the next one")
		assert.True(t, sp.layoutHasScrollbar())
	})

	t.Run("commands that fail while the scrollbars return", func(t *testing.T) {
		t.Parallel()
		for _, method := range []string{emulation.CommandSetScrollbarsHidden, cdppage.CommandGetLayoutMetrics} {
			t.Run(method, func(t *testing.T) {
				t.Parallel()
				f := newSessionFixture(t, nil)
				s := f.session("tab-shot-metrics-fail", "")
				f.open(s)
				sp := hookScrollbarPage(t, f)
				sp.onCapture = func() {
					f.server.hook(method, func(json.RawMessage) (any, error) { return nil, errors.New("Internal error") })
				}
				before := metricsOverrides(t, f)
				fullPage(t, s)
				after := metricsOverrides(t, f)
				require.Greater(t, len(after), len(before))
				assert.Equal(t, before[len(before)-1], after[len(after)-1], "the page keeps its own metrics")
			})
		}
	})

	t.Run("viewports of a matrix", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-shot-metrics-matrix", "")
		f.open(s)
		sp := hookScrollbarPage(t, f)
		before := len(metricsOverrides(t, f))
		_, err := s.CaptureViewportMatrixImages(t.Context(), "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
			FullPage:  true,
			Viewports: []*leapmuxv1.BrowserViewport{{Width: 700, Height: 500, DeviceScaleFactor: 1}, {Width: 390, Height: 844, DeviceScaleFactor: 3}},
		})
		require.NoError(t, err)
		assert.Equal(t, []emulation.SetDeviceMetricsOverrideParams{
			metrics(700, 500, 1, ""), metrics(700, 500, 1, overlay), taller(metrics(700, 500, 1, "")), metrics(700, 500, 1, ""),
			metrics(390, 844, 3, ""), metrics(390, 844, 3, overlay), taller(metrics(390, 844, 3, "")), metrics(390, 844, 3, ""),
			metrics(defaultViewportWidth, defaultViewportHeight, 1, ""),
		}, metricsOverrides(t, f)[before:])
		assert.True(t, sp.layoutHasScrollbar())
	})
}

// A full page of exactly the viewport's size has nothing beyond the viewport,
// so its capture keeps the layout. One pixel more needs the other capture.
func TestScreenshotOfAFullPageThatFitsTheViewportKeepsItsLayout(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		width, height float64
		beyond        bool
	}{
		"exactly the viewport": {1000, 800, false},
		"one pixel higher":     {1000, 801, true},
		"one pixel wider":      {1001, 800, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-shot-fits", "")
			f.open(s)
			f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
				return layoutMetricsAnswer(0, 0, 1000, 800, tc.width, tc.height), nil
			})
			img := encodedPNG(t, 10, 10)
			shots := hookScreenshotCaptures(f, func(int) []byte { return img })
			overrides := f.server.called(emulation.CommandSetDeviceMetricsOverride)
			_, _, err := s.Screenshot(t.Context(), "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
			require.NoError(t, err)
			require.Len(t, shots.all(), 1)
			assert.Equal(t, tc.beyond, shots.all()[0].CaptureBeyondViewport)
			assert.Equal(t, tc.beyond, f.server.called(emulation.CommandSetDeviceMetricsOverride) > overrides, "only a capture beyond the viewport changes the scrollbars")
		})
	}
}
