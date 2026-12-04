package browser

import (
	"bytes"
	"context"
	"fmt"
	"image"

	// The decoders read a screenshot's size.
	_ "image/jpeg"
	_ "image/png"
	"math"

	cdppage "github.com/chromedp/cdproto/page"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// defaultScreenshotWidth is BrowserScreenshotQuery.max_width's default:
	// the widest image that a vision model reads without scaling it again.
	defaultScreenshotWidth = 1568
	// defaultJPEGQuality is BrowserScreenshotQuery.quality's default.
	defaultJPEGQuality = 80
	// maxFullPageBytes caps a full-page screenshot; a larger one is scaled
	// down until it fits.
	maxFullPageBytes = 8 << 20
	// maxScreenshotAttempts limits the captures of one full-page screenshot.
	maxScreenshotAttempts = 6
)

// Screenshot captures the viewport, one element, or the full page, scaled to
// at most max_width pixels wide.
func (s *Session) Screenshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery) (*leapmuxv1.BrowserScreenshotResult, error) {
	format, mime := cdppage.CaptureScreenshotFormatPng, "image/png"
	var quality *int64
	if q.GetFormat() == leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG {
		format, mime = cdppage.CaptureScreenshotFormatJpeg, "image/jpeg"
		value := int64(q.GetQuality())
		if value == 0 {
			value = defaultJPEGQuality
		}
		if value < 1 || value > 100 {
			return nil, &ArgumentError{Message: "quality must be between 1 and 100"}
		}
		quality = &value
	} else if q.GetQuality() != 0 {
		return nil, &ArgumentError{Message: "quality applies to a JPEG screenshot only"}
	}
	maxWidth := float64(q.GetMaxWidth())
	switch {
	case maxWidth < 0:
		return nil, &ArgumentError{Message: "max_width must not be negative"}
	case maxWidth == 0:
		maxWidth = defaultScreenshotWidth
	}
	if q.GetRef() != "" && q.GetFullPage() {
		return nil, &ArgumentError{Message: "a screenshot is of an element or of the full page, not both"}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, err
	}
	clip, err := p.screenshotClip(ctx, q)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	dsf := s.viewport.GetDeviceScaleFactor()
	s.mu.Unlock()
	if dsf <= 0 {
		dsf = 1
	}
	clip.Scale = math.Min(1, maxWidth/(clip.Width*dsf))
	var data []byte
	for attempt := 1; ; attempt++ {
		var shot cdppage.CaptureScreenshotResult
		if err := p.call(ctx, cdppage.CommandCaptureScreenshot, &cdppage.CaptureScreenshotParams{
			Format: format, Quality: quality, Clip: clip, CaptureBeyondViewport: ptr(true),
		}, &shot); err != nil {
			return nil, fmt.Errorf("capture the screenshot: %w", err)
		}
		data = shot.Data
		if !q.GetFullPage() || len(data) <= maxFullPageBytes || attempt == maxScreenshotAttempts {
			break
		}
		// The size of an image grows with its area, so the side shrinks with
		// the square root, and a margin makes the next try likely to fit.
		clip.Scale *= math.Sqrt(float64(maxFullPageBytes)/float64(len(data))) * 0.9
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("read the screenshot's size: %w", err)
	}
	return &leapmuxv1.BrowserScreenshotResult{Image: data, MimeType: mime, Width: int32(config.Width), Height: int32(config.Height)}, nil
}

// screenshotClip is the region of a screenshot in document coordinates.
func (p *Page) screenshotClip(ctx context.Context, q *leapmuxv1.BrowserScreenshotQuery) (*cdppage.Viewport, error) {
	var metrics cdppage.GetLayoutMetricsResult
	if err := p.call(ctx, cdppage.CommandGetLayoutMetrics, nil, &metrics); err != nil {
		return nil, fmt.Errorf("read the page's size: %w", err)
	}
	visual := metrics.CSSVisualViewport
	if visual == nil {
		return nil, fmt.Errorf("the page reports no viewport")
	}
	switch {
	case q.GetFullPage():
		size := metrics.CSSContentSize
		if size == nil || size.Width < 1 || size.Height < 1 {
			return nil, &ActionError{Message: "the page has no content to capture"}
		}
		return &cdppage.Viewport{Width: size.Width, Height: size.Height, Scale: 1}, nil
	case q.GetRef() != "":
		e, err := p.resolveRef(ctx, q.GetRef())
		if err != nil {
			return nil, err
		}
		if err := e.scrollIntoView(ctx); err != nil {
			return nil, err
		}
		// The page may have scrolled: read the viewport's offset again.
		if err := p.call(ctx, cdppage.CommandGetLayoutMetrics, nil, &metrics); err != nil || metrics.CSSVisualViewport == nil {
			return nil, fmt.Errorf("read the page's size: %w", err)
		}
		visual = metrics.CSSVisualViewport
		box, err := e.box(ctx)
		if err != nil {
			return nil, err
		}
		if box == nil {
			return nil, &ActionError{Message: "the element has no size to capture"}
		}
		return &cdppage.Viewport{X: box.GetX() + visual.PageX, Y: box.GetY() + visual.PageY, Width: box.GetWidth(), Height: box.GetHeight(), Scale: 1}, nil
	default:
		return &cdppage.Viewport{X: visual.PageX, Y: visual.PageY, Width: visual.ClientWidth, Height: visual.ClientHeight, Scale: 1}, nil
	}
}
