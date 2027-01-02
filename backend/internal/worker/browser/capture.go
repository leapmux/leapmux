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
	"time"

	"github.com/chromedp/cdproto/emulation"
	cdppage "github.com/chromedp/cdproto/page"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
	// The caller holds castMu.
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
	// endLimit limits the wait for the end of a capture (Page.capture).
	endLimit time.Duration
	// withinViewport omits CaptureBeyondViewport so Chromium keeps the current
	// scrollbars and position:fixed layout intact when the clip lies inside the
	// visible viewport.
	withinViewport bool
}

// captureEndLimit is how long a page waits for the end of a capture that nobody
// waits for any more, before it changes its metrics anyway.
const captureEndLimit = 5 * time.Second

// captureNavigationLimit is how long a page waits for a capture after it opened
// another document. Chromium never ends a capture that lost its page to the new
// document. One that still ends needs less time.
const captureNavigationLimit = 500 * time.Millisecond

// errCaptureLost reports a capture that Chromium did not end in time.
var errCaptureLost = &ActionError{Message: "the browser did not finish the capture, for example because the page opened another document; try again"}

// runningCapture is a capture that Chromium did not end yet.
type runningCapture struct {
	ended chan struct{}
	// navigated is closed when the page opens another document during the capture.
	navigated <-chan struct{}
	cancel    context.CancelFunc
}

// capture runs one Page.captureScreenshot. The caller holds castMu, and gives a clip:
// without one, Chromium scales the page during the capture, and each click then misses
// its target.
//
// Chromium ends a capture by giving the page the metrics that it had when the
// capture started. It does so even when ctx ended or a dialog opened, and
// capture returned early. So the page remembers the capture, and waitForCapture
// keeps each later change of the metrics behind its real end.
//
// A caller that captures while the screencast runs sets endLimit. After that time,
// capture fails with errCaptureLost. Input waits for castMu during the capture, and
// without the limit it waits again for its end. Zero sets no limit.
func (p *Page) capture(ctx context.Context, params *cdppage.CaptureScreenshotParams, endLimit time.Duration) ([]byte, error) {
	if err := p.waitForCapture(ctx); err != nil {
		return nil, err
	}
	dialog := p.openDialogSignal()
	select {
	case <-dialog:
		return nil, errDialogOpen
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	var limit <-chan time.Time
	if endLimit > 0 {
		timer := p.s.m.clock.NewTimer(endLimit, "browser", "live-capture")
		defer timer.Stop()
		limit = timer.C
	}
	captureCtx, cancel := context.WithCancel(p.ctx)
	running := &runningCapture{ended: make(chan struct{}), navigated: p.navigationSignal(), cancel: cancel}
	p.running = running
	if hook := p.onCaptureStart.Load(); hook != nil {
		(*hook)()
	}
	var shot cdppage.CaptureScreenshotResult
	var err error
	go func() {
		defer cancel()
		defer close(running.ended)
		err = p.callDirect(captureCtx, cdppage.CommandCaptureScreenshot, params, &shot)
	}()
	if waitErr := p.awaitCapture(ctx, dialog, limit); waitErr != nil {
		return nil, waitErr
	}
	return shot.Data, err
}

// waitForCapture waits until Chromium ended the last capture of the page, at
// most for captureEndLimit. It fails when ctx ends or a dialog opens first: a
// dialog can hold a capture back until it closes. The caller holds castMu.
func (p *Page) waitForCapture(ctx context.Context) error {
	if p.running == nil {
		return nil
	}
	select {
	case <-p.running.ended:
		p.running = nil
		return nil
	default:
	}
	limit := p.s.m.clock.NewTimer(captureEndLimit, "browser", "capture-end")
	defer limit.Stop()
	if err := p.awaitCapture(ctx, p.openDialogSignal(), limit.C); err != nil && !errors.Is(err, errCaptureLost) {
		return err
	}
	return nil
}

// lockLayout waits for the running capture of the page, and keeps the next one away
// until unlock runs. A capture beyond the viewport hides the scrollbars, which moves the
// content. So input at a point needs the lock from the measurement of the point to the
// last event there. It fails with errDialogOpen when a dialog holds the capture back.
// Lock it after actionMu, and call nothing that locks castMu before unlock.
//
// The next still patch waits until the pointer rests for pointerRestDelay, and unlock starts
// this time. The lock also notes the input, so a still that waits for castMu at the same
// time lets the input go first.
func (p *Page) lockLayout(ctx context.Context) (unlock func(), err error) {
	p.s.notePointer()
	if err := p.s.castMu.Lock(ctx); err != nil {
		return nil, err
	}
	if err := p.waitForCapture(ctx); err != nil {
		p.s.castMu.Unlock()
		return nil, err
	}
	return func() {
		p.s.notePointer()
		p.s.castMu.Unlock()
	}, nil
}

func (s *Session) notePointer() {
	s.mu.Lock()
	s.pointerAt = s.m.clock.Now()
	s.mu.Unlock()
}

// awaitCapture waits for the end of the running capture. After limit, it gives the
// capture up and returns errCaptureLost. The caller holds castMu.
func (p *Page) awaitCapture(ctx context.Context, dialog <-chan struct{}, limit <-chan time.Time) error {
	navigated := p.running.navigated
	for {
		select {
		case <-p.running.ended:
			p.running = nil
			return nil
		case <-navigated:
			navigated = nil
			timer := p.s.m.clock.NewTimer(captureNavigationLimit, "browser", "capture-navigation")
			defer timer.Stop()
			limit = timer.C
		case <-limit:
			p.abandonCapture()
			return errCaptureLost
		case <-dialog:
			p.deferViewport()
			return errDialogOpen
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// deferViewport makes the page set its viewport again when its dialog closes. The answer
// to the dialog can open another document, and the capture that the dialog interrupted
// then never ends. Chromium keeps the metrics of such a capture.
func (p *Page) deferViewport() {
	p.deferMetrics(func() {
		if p.pendingViewport == nil {
			p.pendingViewport = proto.CloneOf(p.s.viewport)
		}
	})
}

// abandonCapture gives up the running capture, and sets the metrics of the page
// again. Chromium changes them for a capture, and a capture that never ends would
// keep them: each click then misses its target. A later change of the metrics can
// overlap a capture that ends after all. The caller holds castMu.
func (p *Page) abandonCapture() {
	slog.Warn("browser: a capture did not end in time", "tab_id", p.s.tabID, "page_id", p.id)
	p.running.cancel()
	p.running = nil
	p.s.mu.Lock()
	metrics := p.metricsOverride
	p.s.mu.Unlock()
	if metrics == nil {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
	defer cancel()
	err := p.call(ctx, emulation.CommandSetDeviceMetricsOverride, metrics, nil)
	if errors.Is(err, errDialogOpen) {
		p.deferViewport()
	} else if err != nil {
		slog.Warn("browser: restore the size of the page after a lost capture", "tab_id", p.s.tabID, "page_id", p.id, "error", err)
	}
}

// overrideMetrics changes the device metrics of an open page after the last
// capture of the page ended. The caller holds castMu.
func (p *Page) overrideMetrics(ctx context.Context, params *emulation.SetDeviceMetricsOverrideParams) error {
	if err := p.waitForCapture(ctx); err != nil {
		return err
	}
	return p.call(ctx, emulation.CommandSetDeviceMetricsOverride, params, nil)
}

// errCaptureScaleExhausted reports that captureClip could not satisfy its
// pixel or byte limits within maxAttempts (or minScaledSide).
var errCaptureScaleExhausted = errors.New("capture scale exhausted")

// captureClip captures a viewport clip through Page.captureScreenshot,
// applying DSF-aware scaling, CaptureBeyondViewport (unless withinViewport is
// set), explicit screencast pause handling, and an area-based shrink loop
// until pixel and byte limits are satisfied.
func (p *Page) captureClip(ctx context.Context, opts captureClipOptions) ([]byte, image.Config, error) {
	if opts.pauseMode == capturePauseScreencast {
		resume, err := p.pauseScreencastForCrop(ctx)
		if err != nil {
			return nil, image.Config{}, err
		}
		defer resume()
	}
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

	var captureBeyondViewport *bool
	if !opts.withinViewport {
		captureBeyondViewport = new(true)
	}
	maxAttempts := max(1, opts.maxAttempts)
	for attempt := 1; ; attempt++ {
		data, err := p.capture(ctx, &cdppage.CaptureScreenshotParams{
			Format:                opts.format,
			Quality:               opts.quality,
			Clip:                  &clip,
			CaptureBeyondViewport: captureBeyondViewport,
		}, opts.endLimit)
		if err != nil {
			return nil, image.Config{}, err
		}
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
	if e != nil {
		if err := p.scrollToCapture(ctx, q, e, actor); err != nil {
			return nil, target, err
		}
	}
	// The lock of the paused screencast keeps the viewport as it is from here
	// to the end of the capture, so the clip fits the image.
	if pauseMode == capturePauseScreencast {
		resume, pauseErr := p.pauseScreencastForCrop(ctx)
		if pauseErr != nil {
			return nil, target, fmt.Errorf("capture the screenshot: %w", pauseErr)
		}
		defer resume()
	}
	clip, withinViewport, err := p.measureClip(ctx, q, e)
	if err != nil {
		return nil, target, err
	}
	if !withinViewport {
		// CaptureBeyondViewport hides the scrollbars, which lays the page out
		// again. Hide them before the clip is measured, so that the clip and
		// the image have the same layout. The paused screencast keeps the
		// change from the viewers.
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
		pauseMode:        captureScreencastAlreadyPaused,
		fullPage:         q.GetFullPage(),
		withinViewport:   withinViewport,
	})
	if err != nil {
		if actionErr, ok := errors.AsType[*ActionError](err); ok {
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
			if resizeErr := p.overrideMetrics(actx, params); resizeErr != nil {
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

// captureViewport captures the visible part of the page for a still patch, as the
// screencast shows it. The result is a PNG, which has no loss. A page with photos can
// reach channelwire.MaxStillPictureBytes with it, and the result is then a JPEG, which
// can reach the limit also. The caller holds castMu, and the screencast goes on.
func (p *Page) captureViewport(ctx context.Context) ([]byte, leapmuxv1.StillImageFormat, error) {
	measureCtx, cancel := context.WithTimeout(ctx, captureEndLimit)
	defer cancel()
	// The position comes from the page, because the scroll position that Chromium sends
	// with a picture can be an old one.
	clip, _, err := p.measureClip(measureCtx, &leapmuxv1.BrowserScreenshotQuery{}, nil)
	if err != nil {
		return nil, 0, err
	}
	// The picture of the screencast includes the scrollbars, and the measured clip does not.
	metrics := p.currentMetricsOverride()
	clip.Width, clip.Height = float64(metrics.Width), float64(metrics.Height)
	opts := captureClipOptions{
		clip:           clip,
		format:         cdppage.CaptureScreenshotFormatPng,
		pauseMode:      captureDuringScreencast,
		endLimit:       captureEndLimit,
		withinViewport: true,
	}
	data, _, err := p.captureClip(ctx, opts)
	if err != nil || len(data) < channelwire.MaxStillPictureBytes {
		return data, leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_PNG, err
	}
	opts.format, opts.quality = cdppage.CaptureScreenshotFormatJpeg, new(stillJPEGQuality)
	data, _, err = p.captureClip(ctx, opts)
	return data, leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_JPEG, err
}

// captureWindowFrame captures the same visible region the user sees, limited
// to the requested screencast dimensions. The capture gets the full time of a page
// call, because it can be the only picture that a static page gives to a viewer.
func (p *Page) captureWindowFrame(ctx context.Context, maxWidth, maxHeight int64) (*leapmuxv1.BrowserMediaFrame, error) {
	measureCtx, cancel := context.WithTimeout(ctx, pageCallTimeout)
	defer cancel()
	clip, withinViewport, err := p.measureClip(measureCtx, &leapmuxv1.BrowserScreenshotQuery{}, nil)
	if err != nil {
		return nil, err
	}
	if clip.Width < 1 || clip.Height < 1 {
		return nil, fmt.Errorf("the page has no visible viewport")
	}
	data, _, err := p.captureClip(ctx, captureClipOptions{
		clip:             clip,
		format:           cdppage.CaptureScreenshotFormatJpeg,
		quality:          new(int64(screencastQuality)),
		maxWidth:         float64(maxWidth),
		maxHeight:        int32(min(maxHeight, math.MaxInt32)),
		maxAttempts:      1,
		decodeDimensions: true,
		pauseMode:        captureDuringScreencast,
		endLimit:         pageCallTimeout,
		withinViewport:   withinViewport,
	})
	if err != nil {
		if errors.Is(err, errCaptureScaleExhausted) {
			return nil, fmt.Errorf("the window frame exceeds the requested size")
		}
		return nil, err
	}
	return &leapmuxv1.BrowserMediaFrame{
		PageId:          p.id,
		Packet:          newJPEGPacket(data, p.s.m.clock.Now().UnixMicro(), clip.Width, clip.Height),
		DeviceWidth:     clip.Width,
		DeviceHeight:    clip.Height,
		PageScaleFactor: 1,
		ScrollOffsetX:   clip.X,
		ScrollOffsetY:   clip.Y,
	}, nil
}

// hideScrollbars hides the scrollbars of the page until the returned function
// runs. The caller must defer that function, and must hold castMu
// (pauseScreencastForCrop) until it returns.
func (p *Page) hideScrollbars(ctx context.Context) (show func(), err error) {
	show = func() {
		showCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
		defer cancel()
		err := p.setScrollbarsHidden(showCtx, false)
		if errors.Is(err, errDialogOpen) {
			p.deferMetrics(func() { p.pendingScrollbars = true })
		} else if err != nil {
			slog.Debug("browser: show the scrollbars again", "page_id", p.id, "error", err)
		}
	}
	if err := p.setScrollbarsHidden(ctx, true); err != nil {
		// Chromium can run a command whose answer the caller did not wait for.
		show()
		return nil, err
	}
	return show, nil
}

// setScrollbarsHidden hides or shows the scrollbars of the page and of its
// elements. The caller holds castMu.
//
// Emulation.setScrollbarsHidden changes a setting but causes no layout, so the
// page keeps its present scrollbars until something lays it out. A change of
// the scrollbar type of the metrics override lays out each scroller that
// overflows or has a scrollbar. That is enough to hide the scrollbars.
//
// It is not enough to show them. A capture beyond the viewport lays the page
// out as a whole document. The page itself then counts as a scroller that does
// not overflow, and Chromium does not correct that after the capture. So the
// page also needs a view of another size, and a layout at that size: Chromium
// can combine two size changes without a layout between them.
func (p *Page) setScrollbarsHidden(ctx context.Context, hidden bool) error {
	err := p.call(ctx, emulation.CommandSetScrollbarsHidden, &emulation.SetScrollbarsHiddenParams{Hidden: hidden}, nil)
	override := p.currentMetricsOverride()
	if hidden {
		if err != nil {
			return err
		}
		override.ScrollbarType = emulation.SetDeviceMetricsOverrideScrollbarTypeOverlay
		return p.overrideMetrics(ctx, override)
	}
	override.Height++
	// Send each command also after an error, so that a failed one leaves the
	// page neither the overlay type nor the other height.
	return errors.Join(
		err,
		p.overrideMetrics(ctx, override),
		// Chromium lays the page out to answer this command.
		p.call(ctx, cdppage.CommandGetLayoutMetrics, nil, nil),
		p.overrideMetrics(ctx, p.currentMetricsOverride()),
	)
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

// scrollToCapture scrolls the element e of a screenshot into view. An agent's
// screenshot of an element that lies inside the viewport does not scroll, so
// it also works while the user controls the browser.
func (p *Page) scrollToCapture(ctx context.Context, q *leapmuxv1.BrowserScreenshotQuery, e *element, actor Actor) error {
	if !actor.User {
		_, withinViewport, err := p.measureClip(ctx, q, e)
		if err != nil || withinViewport {
			return err
		}
	}
	err := p.s.withActionLock(ctx, actor, actor.User, e.scrollIntoView)
	var refused *RefusedError
	if !actor.User && errors.As(err, &refused) && refused.Message == msgUserControls {
		return &RefusedError{Message: "cannot scroll the page to capture an element while the user controls the browser"}
	}
	return err
}
