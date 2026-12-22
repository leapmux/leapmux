package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"

	// The decoders read a screenshot's size.
	_ "image/jpeg"
	_ "image/png"
	"math"

	"github.com/chromedp/cdproto/emulation"
	cdppage "github.com/chromedp/cdproto/page"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/worker/artifact"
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
	// captureShrinkMargin shrinks the next capture scale past the exact
	// predicted ratio so the retry is likely to fit.
	captureShrinkMargin = 0.9
)

// screencastPauseMode declares how captureClip interacts with the session's
// active viewer screencast.
type screencastPauseMode int

const (
	// capturePauseScreencast stops an active viewer screencast before
	// capturing and resumes it afterwards.
	capturePauseScreencast screencastPauseMode = iota
	// captureScreencastAlreadyPaused indicates the caller already paused the
	// screencast across a multi-capture operation (e.g. viewport matrix).
	captureScreencastAlreadyPaused
	// captureDuringScreencast captures without pausing the active screencast
	// (e.g. seeding an initial static window frame while screencast starts).
	captureDuringScreencast
)

type captureClipOptions struct {
	clip             *cdppage.Viewport
	format           cdppage.CaptureScreenshotFormat
	quality          *int64
	dsfOverride      float64
	maxWidth         float64
	maxHeight        int32
	maxPixels        int64
	maxBytes         int
	maxAttempts      int
	decodeDimensions bool
	minScaledSide    float64
	pauseMode        screencastPauseMode
	fullPage         bool
	// withinViewport omits CaptureBeyondViewport so Chromium keeps the current
	// scrollbars and position:fixed layout intact when cropping an already
	// visible element (e.g. element picker preview crops).
	withinViewport bool
}

// errCaptureScaleExhausted reports that captureClip could not satisfy its
// pixel or byte limits within maxAttempts (or minScaledSide).
var errCaptureScaleExhausted = errors.New("capture scale exhausted")

// captureClip captures a viewport clip through Page.captureScreenshot,
// applying DSF-aware scaling, CaptureBeyondViewport (unless withinViewport is
// set), explicit screencast pause handling, and an area-based shrink loop
// until pixel and byte limits are satisfied.
func (p *Page) captureClip(ctx context.Context, opts captureClipOptions) ([]byte, image.Config, error) {
	clip := *opts.clip
	dsf := opts.dsfOverride
	if dsf <= 0 {
		p.s.mu.Lock()
		dsf = p.s.viewport.GetDeviceScaleFactor()
		p.s.mu.Unlock()
	}
	if dsf <= 0 {
		dsf = 1
	}
	scale := 1.0
	if opts.maxWidth > 0 {
		scale = math.Min(scale, opts.maxWidth/(clip.Width*dsf))
	}
	if opts.maxHeight > 0 {
		scale = math.Min(scale, float64(opts.maxHeight)/(clip.Height*dsf))
	}
	if opts.maxPixels > 0 {
		scale = math.Min(scale, math.Sqrt(float64(opts.maxPixels)/(clip.Width*clip.Height*dsf*dsf)))
	}
	clip.Scale = scale

	if opts.pauseMode == capturePauseScreencast {
		resume, err := p.pauseScreencastForCrop(ctx)
		if err != nil {
			return nil, image.Config{}, err
		}
		defer resume()
	}

	var captureBeyondViewport *bool
	if !opts.withinViewport {
		captureBeyondViewport = ptrconv.Ptr(true)
	}
	maxAttempts := max(1, opts.maxAttempts)
	for attempt := 1; ; attempt++ {
		var shot cdppage.CaptureScreenshotResult
		if err := p.call(ctx, cdppage.CommandCaptureScreenshot, &cdppage.CaptureScreenshotParams{
			Format:                opts.format,
			Quality:               opts.quality,
			Clip:                  &clip,
			CaptureBeyondViewport: captureBeyondViewport,
		}, &shot); err != nil {
			return nil, image.Config{}, err
		}
		data := shot.Data
		var config image.Config
		if opts.decodeDimensions {
			var err error
			config, _, err = image.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				return nil, image.Config{}, fmt.Errorf("read the screenshot's size: %w", err)
			}
		}
		bytesOver := opts.maxBytes > 0 && len(data) > opts.maxBytes
		widthOver := opts.decodeDimensions && opts.maxWidth > 0 && float64(config.Width) > opts.maxWidth
		heightOver := opts.decodeDimensions && opts.maxHeight > 0 && int32(config.Height) > opts.maxHeight
		pixelsOver := opts.decodeDimensions && opts.maxPixels > 0 && int64(config.Width)*int64(config.Height) > opts.maxPixels
		if !bytesOver && !widthOver && !heightOver && !pixelsOver {
			return data, config, nil
		}
		if attempt == maxAttempts {
			if bytesOver {
				if opts.fullPage && opts.maxBytes == maxFullPageBytes {
					return nil, config, &ActionError{Message: "the full-page screenshot still exceeds 8 MiB after scaling"}
				}
				return nil, config, fmt.Errorf("%w: %w", errCaptureScaleExhausted, &ActionError{Message: fmt.Sprintf("the screenshot still exceeds %d bytes after scaling", opts.maxBytes)})
			}
			return nil, config, fmt.Errorf("%w: %w", errCaptureScaleExhausted, &ActionError{Message: "the screenshot still exceeds the requested pixel limits after scaling"})
		}
		// Image size grows roughly with pixel area, so the side shrinks with
		// the square root plus a safety margin.
		ratio := 1.0
		if bytesOver {
			ratio = math.Min(ratio, math.Sqrt(float64(opts.maxBytes)/float64(len(data)))*captureShrinkMargin)
		}
		if widthOver {
			ratio = math.Min(ratio, (opts.maxWidth/float64(config.Width))*0.95)
		}
		if heightOver {
			ratio = math.Min(ratio, (float64(opts.maxHeight)/float64(config.Height))*0.95)
		}
		if pixelsOver {
			ratio = math.Min(ratio, math.Sqrt(float64(opts.maxPixels)/float64(int64(config.Width)*int64(config.Height)))*0.95)
		}
		clip.Scale *= ratio
		if opts.minScaledSide > 0 && (clip.Width*clip.Scale < opts.minScaledSide || clip.Height*clip.Scale < opts.minScaledSide) {
			return nil, config, errCaptureScaleExhausted
		}
	}
}

func parseScreenshotFormatAndQuality(rawFormat leapmuxv1.BrowserImageFormat, rawQuality int32) (cdppage.CaptureScreenshotFormat, string, *int64, error) {
	switch rawFormat {
	case leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_UNSPECIFIED, leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_PNG:
		if rawQuality != 0 {
			return "", "", nil, &ArgumentError{Message: "quality applies to a JPEG screenshot only"}
		}
		return cdppage.CaptureScreenshotFormatPng, "image/png", nil, nil
	case leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG:
		value := int64(rawQuality)
		if value == 0 {
			value = defaultJPEGQuality
		}
		if value < 1 || value > 100 {
			return "", "", nil, &ArgumentError{Message: "quality must be between 1 and 100"}
		}
		return cdppage.CaptureScreenshotFormatJpeg, "image/jpeg", &value, nil
	default:
		return "", "", nil, &ArgumentError{Message: "unsupported screenshot image format"}
	}
}

// Screenshot captures the viewport, one element, or the full page, scaled to
// at most max_width pixels wide and optional max_height / max_pixels limits.
func (s *Session) Screenshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, actor Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	maxBytes := contracts.MaxArtifactSourceBytes
	if q.GetFullPage() {
		maxBytes = maxFullPageBytes
	}
	return s.screenshotWithMaxBytes(ctx, pageID, q, actor, maxBytes)
}

func (s *Session) screenshotWithMaxBytes(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, actor Actor, maxBytes int) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	return s.screenshotWithOptions(ctx, pageID, q, actor, maxBytes, 0, capturePauseScreencast)
}

func (s *Session) screenshotWithOptions(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, actor Actor, maxBytes int, dsfOverride float64, pauseMode screencastPauseMode) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	format, mime, quality, err := parseScreenshotFormatAndQuality(q.GetFormat(), q.GetQuality())
	if err != nil {
		return nil, target, err
	}
	maxWidth := float64(q.GetMaxWidth())
	switch {
	case maxWidth < 0:
		return nil, target, &ArgumentError{Message: "max_width must not be negative"}
	case maxWidth == 0:
		maxWidth = defaultScreenshotWidth
	}
	maxHeight := q.GetMaxHeight()
	if maxHeight < 0 {
		return nil, target, &ArgumentError{Message: "max_height must not be negative"}
	}
	maxPixels := q.GetMaxPixels()
	if maxPixels < 0 {
		return nil, target, &ArgumentError{Message: "max_pixels must not be negative"}
	}
	if q.GetRef() != "" && q.GetFullPage() {
		return nil, target, &ArgumentError{Message: "a screenshot is of an element or of the full page, not both"}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, target, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, target, err
	}
	target = s.targetInfo(p)
	clip, err := p.screenshotClip(ctx, q, actor)
	if err != nil {
		return nil, target, err
	}
	data, config, err := p.captureClip(ctx, captureClipOptions{
		clip:             clip,
		format:           format,
		quality:          quality,
		dsfOverride:      dsfOverride,
		maxWidth:         maxWidth,
		maxHeight:        maxHeight,
		maxPixels:        maxPixels,
		maxBytes:         maxBytes,
		maxAttempts:      maxScreenshotAttempts,
		decodeDimensions: true,
		pauseMode:        pauseMode,
		fullPage:         q.GetFullPage(),
	})
	if err != nil {
		var actionErr *ActionError
		if errors.As(err, &actionErr) {
			return nil, target, actionErr
		}
		return nil, target, fmt.Errorf("capture the screenshot: %w", err)
	}
	return &leapmuxv1.BrowserScreenshotResult{Image: data, MimeType: mime, Width: int32(config.Width), Height: int32(config.Height)}, target, nil
}

// ViewportShot holds one viewport capture inside ViewportMatrixData.
type ViewportShot struct {
	Viewport *leapmuxv1.BrowserViewport
	Shot     *leapmuxv1.BrowserScreenshotResult
	PageURL  string
}

// ViewportMatrixData holds the structured viewport captures collected by
// Session.CaptureViewportMatrixImages for downstream Markdown report assembly.
type ViewportMatrixData struct {
	Target  *leapmuxv1.BrowserTargetInfo
	PageURL string
	Shots   []ViewportShot
}

func defaultViewportMatrixPresets() []*leapmuxv1.BrowserViewport {
	return []*leapmuxv1.BrowserViewport{
		{Width: 1440, Height: 900, DeviceScaleFactor: 1},
		{Width: 1280, Height: 800, DeviceScaleFactor: 1},
		{Width: 390, Height: 844, DeviceScaleFactor: 1},
	}
}

// CaptureViewportMatrixImages resizes the target page through each requested
// viewport, captures a screenshot at each size, restores the original viewport
// under an uncanceled context, and returns structured image captures for
// downstream Markdown report assembly.
func (s *Session) CaptureViewportMatrixImages(
	ctx context.Context,
	pageID string,
	actor Actor,
	q *leapmuxv1.BrowserViewportMatrixQuery,
) (*ViewportMatrixData, error) {
	viewports := q.GetViewports()
	if len(viewports) > artifact.MaxBrowserViewportMatrixCount {
		return nil, &ArgumentError{Message: fmt.Sprintf("viewport_matrix accepts at most %d viewports", artifact.MaxBrowserViewportMatrixCount)}
	}
	if len(viewports) == 0 {
		viewports = defaultViewportMatrixPresets()
	}
	format := q.GetFormat()
	if format == leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_UNSPECIFIED {
		format = leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG
	}
	if _, _, _, valErr := parseScreenshotFormatAndQuality(format, q.GetQuality()); valErr != nil {
		return nil, valErr
	}
	validated := make([]*leapmuxv1.BrowserViewport, len(viewports))
	for i, vp := range viewports {
		if valErr := validateViewport(vp); valErr != nil {
			return nil, valErr
		}
		cloned := proto.CloneOf(vp)
		if cloned.GetDeviceScaleFactor() == 0 {
			cloned.DeviceScaleFactor = 1
		}
		validated[i] = cloned
	}

	var result *ViewportMatrixData
	err := s.withActionLock(ctx, actor, false, func(actx context.Context) (lockErr error) {
		if lockErr = s.EnsureOpen(actx); lockErr != nil {
			return lockErr
		}
		p, pageErr := s.page(pageID)
		if pageErr != nil {
			return pageErr
		}
		target := s.targetInfo(p)

		// Pause the screencast once around the matrix loop so transient
		// viewport resizes neither flicker to viewers nor restart per viewport.
		resumeScreencast, pauseErr := p.pauseScreencastForCrop(actx)
		if pauseErr != nil {
			return pauseErr
		}
		defer resumeScreencast()

		s.mu.Lock()
		savedViewport := proto.CloneOf(s.viewport)
		proc := s.proc
		s.mu.Unlock()

		mutated := false
		defer func() {
			if !mutated {
				return
			}
			lockErr = s.restoreViewport(ctx, proc, savedViewport, []*Page{p}, lockErr)
		}()

		// Reserve base64 expansion (~4/3) plus JSON framing overhead so the final
		// report fits within contracts.MaxArtifactMarkupBytes.
		rawBudgetTotal := contracts.MaxArtifactMarkupBytes*3/4 - (256 << 10)
		perViewportBudget := max(64<<10, rawBudgetTotal/len(validated))

		sanitizedURL := SanitizeProvenanceURL(target.GetUrl())
		shots := make([]ViewportShot, 0, len(validated))
		for _, vp := range validated {
			if resizeErr := p.call(actx, emulation.CommandSetDeviceMetricsOverride, deviceMetrics(vp), nil); resizeErr != nil {
				mayHaveMutated, classified := classifyViewportResizeError(p.id, resizeErr)
				if mayHaveMutated {
					mutated = true
				}
				return classified
			}
			mutated = true
			pixelWidth := int64(math.Ceil(float64(vp.GetWidth()) * vp.GetDeviceScaleFactor()))
			shotQuery := &leapmuxv1.BrowserScreenshotQuery{
				FullPage:  q.GetFullPage(),
				Format:    format,
				Quality:   q.GetQuality(),
				MaxWidth:  int32(min(pixelWidth, int64(contracts.MaxArtifactRasterDimension))),
				MaxHeight: int32(contracts.MaxArtifactRasterDimension),
				MaxPixels: int64(contracts.MaxArtifactRasterPixels),
			}
			shot, shotTarget, shotErr := s.screenshotWithOptions(actx, p.id, shotQuery, actor, perViewportBudget, vp.GetDeviceScaleFactor(), captureScreencastAlreadyPaused)
			if shotErr != nil {
				return shotErr
			}
			if shotTarget != nil {
				target = shotTarget
				sanitizedURL = SanitizeProvenanceURL(shotTarget.GetUrl())
			}
			shots = append(shots, ViewportShot{
				Viewport: vp,
				Shot:     shot,
				PageURL:  sanitizedURL,
			})
		}

		result = &ViewportMatrixData{
			Target:  target,
			PageURL: sanitizedURL,
			Shots:   shots,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// captureWindowFrame captures the same visible region the user sees, limited
// to the requested screencast dimensions.
func (p *Page) captureWindowFrame(ctx context.Context, maxWidth, maxHeight int64) (*leapmuxv1.BrowserFrame, error) {
	clip, err := p.screenshotClip(ctx, &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
	if err != nil {
		return nil, err
	}
	if clip.Width < 1 || clip.Height < 1 {
		return nil, fmt.Errorf("the page has no visible viewport")
	}
	data, _, err := p.captureClip(ctx, captureClipOptions{
		clip:             clip,
		format:           cdppage.CaptureScreenshotFormatJpeg,
		quality:          ptrconv.Ptr(int64(screencastQuality)),
		maxWidth:         float64(maxWidth),
		maxHeight:        int32(min(maxHeight, math.MaxInt32)),
		maxAttempts:      1,
		decodeDimensions: true,
		pauseMode:        captureDuringScreencast,
	})
	if err != nil {
		if errors.Is(err, errCaptureScaleExhausted) {
			return nil, fmt.Errorf("the window frame exceeds the requested size")
		}
		return nil, err
	}
	return &leapmuxv1.BrowserFrame{
		PageId: p.id, Jpeg: data, DeviceWidth: clip.Width, DeviceHeight: clip.Height,
		PageScaleFactor: 1, ScrollOffsetX: clip.X, ScrollOffsetY: clip.Y,
	}, nil
}

// screenshotClip is the region of a screenshot in document coordinates.
func (p *Page) screenshotClip(ctx context.Context, q *leapmuxv1.BrowserScreenshotQuery, actor Actor) (*cdppage.Viewport, error) {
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
		defer e.release(ctx)
		if !actor.User {
			box, err := e.box(ctx)
			if cdpErrorIs(err, "Could not compute content quads.") {
				return nil, &ActionError{Message: "the element is not rendered: it has no layout box"}
			}
			if err != nil {
				return nil, err
			}
			if box == nil {
				return nil, &ActionError{Message: "the element has no size to capture"}
			}
			if box.GetX() >= 0 && box.GetY() >= 0 && box.GetX()+box.GetWidth() <= visual.ClientWidth && box.GetY()+box.GetHeight() <= visual.ClientHeight {
				return &cdppage.Viewport{X: box.GetX() + visual.PageX, Y: box.GetY() + visual.PageY, Width: box.GetWidth(), Height: box.GetHeight(), Scale: 1}, nil
			}
		}
		var clip *cdppage.Viewport
		err = p.s.withActionLock(ctx, actor, actor.User, func(actx context.Context) error {
			if err := e.scrollIntoView(actx); err != nil {
				return err
			}
			// The page may have scrolled: read the viewport's offset again.
			var postMetrics cdppage.GetLayoutMetricsResult
			if err := p.call(actx, cdppage.CommandGetLayoutMetrics, nil, &postMetrics); err != nil {
				return fmt.Errorf("read the page's size: %w", err)
			}
			if postMetrics.CSSVisualViewport == nil {
				return fmt.Errorf("the page reports no viewport")
			}
			visual = postMetrics.CSSVisualViewport
			box, err := e.box(actx)
			if cdpErrorIs(err, "Could not compute content quads.") {
				return &ActionError{Message: "the element is not rendered: it has no layout box"}
			}
			if err != nil {
				return err
			}
			if box == nil {
				return &ActionError{Message: "the element has no size to capture"}
			}
			clip = &cdppage.Viewport{X: box.GetX() + visual.PageX, Y: box.GetY() + visual.PageY, Width: box.GetWidth(), Height: box.GetHeight(), Scale: 1}
			return nil
		})
		if err != nil {
			if !actor.User {
				var refused *RefusedError
				if errors.As(err, &refused) && refused.Message == msgUserControls {
					return nil, &RefusedError{Message: "cannot scroll the page to capture an element while the user controls the browser"}
				}
			}
			return nil, err
		}
		return clip, nil
	default:
		return &cdppage.Viewport{X: visual.PageX, Y: visual.PageY, Width: visual.ClientWidth, Height: visual.ClientHeight, Scale: 1}, nil
	}
}
