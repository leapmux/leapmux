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
	"log/slog"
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
	// scrollbars and position:fixed layout intact when the clip lies inside the
	// visible viewport.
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
	var e *element
	if ref := q.GetRef(); ref != "" {
		if e, err = p.resolveRef(ctx, ref); err != nil {
			return nil, target, err
		}
		defer e.release(ctx)
	}
	clip, withinViewport, err := p.screenshotClip(ctx, q, e, actor)
	if err != nil {
		return nil, target, err
	}
	if !withinViewport {
		// CaptureBeyondViewport hides the scrollbars, which lays the page out
		// again. Hide them before the clip is measured, so that the clip and
		// the image have the same layout. The paused screencast keeps the
		// change from the viewers, and its lock keeps two captures apart.
		if pauseMode == capturePauseScreencast {
			resume, pauseErr := p.pauseScreencastForCrop(ctx)
			if pauseErr != nil {
				return nil, target, fmt.Errorf("capture the screenshot: %w", pauseErr)
			}
			defer resume()
			pauseMode = captureScreencastAlreadyPaused
		}
		showScrollbars, hideErr := p.hideScrollbars(ctx)
		if hideErr != nil {
			return nil, target, fmt.Errorf("hide the scrollbars: %w", hideErr)
		}
		defer showScrollbars()
		if clip, _, err = p.measureClip(ctx, q, e); err != nil {
			return nil, target, err
		}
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
		withinViewport:   withinViewport,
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
			params := deviceMetrics(vp)
			if resizeErr := p.call(actx, emulation.CommandSetDeviceMetricsOverride, params, nil); resizeErr != nil {
				mayHaveMutated, classified := classifyViewportResizeError(p.id, resizeErr)
				if mayHaveMutated {
					mutated = true
					p.rememberMetricsOverride(params)
				}
				return classified
			}
			p.rememberMetricsOverride(params)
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
	clip, withinViewport, err := p.measureClip(ctx, &leapmuxv1.BrowserScreenshotQuery{}, nil)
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
		withinViewport:   withinViewport,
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

// hideScrollbars hides the scrollbars of the page until the returned function
// runs. The caller must defer that function, and must hold castMu
// (pauseScreencastForCrop) until it returns.
func (p *Page) hideScrollbars(ctx context.Context) (show func(), err error) {
	width, err := layoutClientWidth(ctx, p.call)
	if err != nil {
		return nil, err
	}
	show = func() {
		showCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
		defer cancel()
		err := p.restoreScrollbars(showCtx, p.call, width)
		if errors.Is(err, errDialogOpen) {
			// Chromium runs the commands when the dialog closes.
			go func() { _ = p.restoreScrollbars(p.ctx, p.callDirect, width) }()
		} else if err != nil {
			slog.Debug("browser: show the scrollbars again", "page_id", p.id, "error", err)
		}
	}
	if err := hideScrollbarsNow(ctx, p.call); err != nil {
		// Chromium can run a command whose answer the caller did not wait for.
		show()
		return nil, err
	}
	return show, nil
}

// hideScrollbarsNow hides the scrollbars and lays the page out again.
// Emulation.setScrollbarsHidden alone changes no layout: Chromium applies it
// with the next capture beyond the viewport.
func hideScrollbarsNow(ctx context.Context, call func(ctx context.Context, method string, params, result any) error) error {
	if err := call(ctx, emulation.CommandSetScrollbarsHidden, &emulation.SetScrollbarsHiddenParams{Hidden: true}, nil); err != nil {
		return err
	}
	return call(ctx, cdppage.CommandCaptureScreenshot, &cdppage.CaptureScreenshotParams{
		Format:                cdppage.CaptureScreenshotFormatJpeg,
		Quality:               ptrconv.Ptr(int64(1)),
		Clip:                  &cdppage.Viewport{Width: 1, Height: 1, Scale: 1},
		CaptureBeyondViewport: ptrconv.Ptr(true),
	}, nil)
}

// restoreScrollbars shows the scrollbars and lays the page out with them.
// Page.captureScreenshot with captureBeyondViewport sets Chromium's
// hide_scrollbars preference and leaves it set, so a further capture cannot
// show the scrollbars again. Clearing the device metrics override drops that
// preference; the page's own override is applied again so the viewport stays.
// Chromium's hideScrollbars setting only invalidates paint, and the metrics
// commands can return before the layout with scrollbars is visible, so the
// restore repeats until the layout viewport is as wide as it was before the
// hide. width is that earlier CSS visual viewport width.
func (p *Page) restoreScrollbars(ctx context.Context, call func(ctx context.Context, method string, params, result any) error, width float64) error {
	if err := call(ctx, emulation.CommandSetScrollbarsHidden, &emulation.SetScrollbarsHiddenParams{Hidden: false}, nil); err != nil {
		return err
	}
	// A dialog restore waits on the page context, which has no deadline.
	// Bound the layout wait once Chromium can answer again.
	waitCtx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, pageCallTimeout)
		defer cancel()
	}
	for {
		if err := p.layoutWithScrollbars(waitCtx, call); err != nil {
			return err
		}
		got, err := layoutClientWidth(waitCtx, call)
		if err != nil {
			return err
		}
		if got == width {
			return nil
		}
		if err := waitCtx.Err(); err != nil {
			return fmt.Errorf("the page did not lay out with its scrollbars: %w", err)
		}
	}
}

// layoutWithScrollbars forces Chromium to lay the page out after the
// scrollbars are shown. Clearing the override drops a stuck hide_scrollbars
// preference; the page's own override keeps the session viewport.
func (p *Page) layoutWithScrollbars(ctx context.Context, call func(ctx context.Context, method string, params, result any) error) error {
	if err := call(ctx, emulation.CommandClearDeviceMetricsOverride, nil, nil); err != nil {
		return err
	}
	params := p.currentMetricsOverride()
	if err := call(ctx, emulation.CommandSetDeviceMetricsOverride, params, nil); err != nil {
		return err
	}
	p.rememberMetricsOverride(params)
	return nil
}

// layoutClientWidth is the CSS visual viewport width, which shrinks by a
// classic scrollbar's gutter and stays the same with overlay scrollbars.
func layoutClientWidth(ctx context.Context, call func(ctx context.Context, method string, params, result any) error) (float64, error) {
	var metrics cdppage.GetLayoutMetricsResult
	if err := call(ctx, cdppage.CommandGetLayoutMetrics, nil, &metrics); err != nil {
		return 0, err
	}
	if metrics.CSSVisualViewport == nil {
		return 0, fmt.Errorf("the page reports no viewport")
	}
	return metrics.CSSVisualViewport.ClientWidth, nil
}

// measureClip is the region of a screenshot in document coordinates, in the
// present layout of the page: the element e, the full page, or the viewport.
// withinViewport reports whether the whole region lies inside the visible viewport.
func (p *Page) measureClip(ctx context.Context, q *leapmuxv1.BrowserScreenshotQuery, e *element) (clip *cdppage.Viewport, withinViewport bool, err error) {
	var metrics cdppage.GetLayoutMetricsResult
	if err := p.call(ctx, cdppage.CommandGetLayoutMetrics, nil, &metrics); err != nil {
		return nil, false, fmt.Errorf("read the page's size: %w", err)
	}
	visual := metrics.CSSVisualViewport
	if visual == nil {
		return nil, false, fmt.Errorf("the page reports no viewport")
	}
	switch {
	case q.GetFullPage():
		size := metrics.CSSContentSize
		if size == nil || size.Width < 1 || size.Height < 1 {
			return nil, false, &ActionError{Message: "the page has no content to capture"}
		}
		return &cdppage.Viewport{Width: size.Width, Height: size.Height, Scale: 1}, size.Width <= visual.ClientWidth && size.Height <= visual.ClientHeight, nil
	case e != nil:
		box, err := e.box(ctx)
		if cdpErrorIs(err, "Could not compute content quads.") {
			return nil, false, &ActionError{Message: "the element is not rendered: it has no layout box"}
		}
		if err != nil {
			return nil, false, err
		}
		if box == nil {
			return nil, false, &ActionError{Message: "the element has no size to capture"}
		}
		withinViewport = box.GetX() >= 0 && box.GetY() >= 0 && box.GetX()+box.GetWidth() <= visual.ClientWidth && box.GetY()+box.GetHeight() <= visual.ClientHeight
		return &cdppage.Viewport{X: box.GetX() + visual.PageX, Y: box.GetY() + visual.PageY, Width: box.GetWidth(), Height: box.GetHeight(), Scale: 1}, withinViewport, nil
	default:
		return &cdppage.Viewport{X: visual.PageX, Y: visual.PageY, Width: visual.ClientWidth, Height: visual.ClientHeight, Scale: 1}, true, nil
	}
}

// screenshotClip is measureClip after it scrolled the element e into view. An
// agent's screenshot of an element that lies inside the viewport does not
// scroll, so it also works while the user controls the browser.
func (p *Page) screenshotClip(ctx context.Context, q *leapmuxv1.BrowserScreenshotQuery, e *element, actor Actor) (clip *cdppage.Viewport, withinViewport bool, err error) {
	if e == nil || !actor.User {
		clip, withinViewport, err = p.measureClip(ctx, q, e)
		if err != nil || withinViewport || e == nil {
			return clip, withinViewport, err
		}
	}
	err = p.s.withActionLock(ctx, actor, actor.User, func(actx context.Context) (err error) {
		if err := e.scrollIntoView(actx); err != nil {
			return err
		}
		// The page may have scrolled: read the box and the viewport's offset again.
		clip, withinViewport, err = p.measureClip(actx, q, e)
		return err
	})
	if err != nil {
		if !actor.User {
			var refused *RefusedError
			if errors.As(err, &refused) && refused.Message == msgUserControls {
				return nil, false, &RefusedError{Message: "cannot scroll the page to capture an element while the user controls the browser"}
			}
		}
		return nil, false, err
	}
	return clip, withinViewport, nil
}
