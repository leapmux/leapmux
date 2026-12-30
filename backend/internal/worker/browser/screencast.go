package browser

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// screencastQuality is the JPEG quality of the frames.
	screencastQuality = 70
	// maxScreencastWidth and maxScreencastHeight cap a frame, in device px.
	maxScreencastWidth  = 2560
	maxScreencastHeight = 1600
	// maxScreencastDPR caps the device pixel ratio used to size screencast frames.
	maxScreencastDPR = 8.0
	// screencastDebounce delays a restart after a viewer's size or the active
	// page changes, so a pane that a drag resizes restarts once.
	screencastDebounce = 200 * time.Millisecond
	// A minimized static page may take much longer to produce its first live
	// frame. Give live capture a chance before requesting a still frame.
	windowFrameSeedDelay = 250 * time.Millisecond
	// maxFramesInFlight is how many frames a viewer may hold unacknowledged.
	maxFramesInFlight = 2
)

// ViewSize is a viewer's pane in CSS px and its device pixel ratio. A pane in
// mid-layout reports 0×0, which counts for no size.
type ViewSize struct {
	Width, Height int
	DPR           float64
}

func (v ViewSize) empty() bool { return v.Width <= 0 || v.Height <= 0 }

func normalizeDPR(dpr float64) float64 {
	if math.IsNaN(dpr) || math.IsInf(dpr, 0) || dpr <= 0 {
		return 1
	}
	if dpr > maxScreencastDPR {
		return maxScreencastDPR
	}
	return dpr
}

func normalizeViewSize(v ViewSize) ViewSize {
	v.DPR = normalizeDPR(v.DPR)
	return v
}

func frameTargetSize(width, height int, dpr float64) (int64, int64) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	dpr = normalizeDPR(dpr)
	w := math.Ceil(float64(width) * dpr)
	h := math.Ceil(float64(height) * dpr)
	outW, outH := int64(maxScreencastWidth), int64(maxScreencastHeight)
	if w < float64(maxScreencastWidth) {
		outW = int64(w)
	}
	if h < float64(maxScreencastHeight) {
		outH = int64(h)
	}
	return outW, outH
}

// Viewer is one watcher of a session's screencast. It never holds more than
// two frames that its stream has not acknowledged: a newer frame replaces
// the one that waits, so a slow stream sees the newest picture, and no path
// queues more frames than that.
type Viewer struct {
	s *Session

	mu       sync.Mutex
	view     ViewSize
	nextSeq  uint64
	inFlight []uint64
	pending  *leapmuxv1.BrowserFrame
	closed   bool

	// frames holds at most one reserved frame. The reservation becomes
	// delivered credit when the stream reader takes it from the channel.
	frames    chan *leapmuxv1.BrowserFrame
	reserved  bool
	closeOnce sync.Once
}

// Watch registers a viewer of the session's active page.
func (s *Session) Watch(view ViewSize) *Viewer {
	v := &Viewer{
		s:      s,
		view:   normalizeViewSize(view),
		frames: make(chan *leapmuxv1.BrowserFrame, 1),
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		v.closeLocal()
		return v
	}
	if s.viewers == nil {
		s.viewers = map[*Viewer]struct{}{}
	}
	s.viewers[v] = struct{}{}
	hasSize := !v.view.empty()
	if hasSize {
		s.castForceRefresh = true
	}
	s.mu.Unlock()
	if hasSize {
		// The first sized viewer starts the screencast at once; a later size
		// change waits for the debounce.
		go s.updateScreencast()
	}
	return v
}

// Frames yields the viewer's frames. It closes when the viewer closes.
func (v *Viewer) Frames() <-chan *leapmuxv1.BrowserFrame { return v.frames }

// Ack acknowledges the frame of seq, and every frame before it. An
// acknowledgement of a seq that the viewer never received is ignored.
func (v *Viewer) Ack(seq uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.recordDeliveryLocked()
	if index := slices.Index(v.inFlight, seq); index >= 0 {
		v.inFlight = slices.Delete(v.inFlight, 0, index+1)
		v.deliverLocked()
	}
}

// Resize revises the viewer's size.
func (v *Viewer) Resize(view ViewSize) {
	view = normalizeViewSize(view)
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	changed := v.view != view
	wasEmpty := v.view.empty()
	v.view = view
	if view.empty() {
		v.pending = nil
		v.takeBackReservationLocked()
	}
	v.mu.Unlock()
	if changed {
		if wasEmpty && !view.empty() {
			v.s.mu.Lock()
			if !v.s.closed {
				v.s.castForceRefresh = true
			}
			v.s.mu.Unlock()
		}
		v.s.scheduleScreencast()
	}
}

func (v *Viewer) closeLocal() {
	v.closeOnce.Do(func() {
		v.mu.Lock()
		v.closed = true
		v.pending = nil
		v.takeBackReservationLocked()
		close(v.frames)
		v.mu.Unlock()
	})
}

// Close leaves the screencast. The last viewer that leaves stops it, unless a
// recording in progress keeps it running.
func (v *Viewer) Close() {
	v.closeOnce.Do(func() {
		v.mu.Lock()
		v.closed = true
		v.pending = nil
		v.takeBackReservationLocked()
		close(v.frames)
		v.mu.Unlock()
		v.s.mu.Lock()
		delete(v.s.viewers, v)
		closed := v.s.closed
		v.s.mu.Unlock()
		if !closed {
			go v.s.updateScreencast()
		}
	})
}

func (v *Viewer) size() ViewSize {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.view
}

// offer replaces any unread frame. Only a frame that the reader took uses
// delivered credit, so a slow reader gets the latest waiting frame.
func (v *Viewer) offer(frame *leapmuxv1.BrowserFrame) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.view.empty() {
		return
	}
	v.takeBackReservationLocked()
	v.pending = frame
	v.deliverLocked()
}

func (v *Viewer) recordDeliveryLocked() {
	if v.reserved && len(v.frames) == 0 {
		v.nextSeq++
		v.inFlight = append(v.inFlight, v.nextSeq)
		v.reserved = false
	}
}

func (v *Viewer) takeBackReservationLocked() {
	if v.reserved {
		select {
		case <-v.frames:
			v.reserved = false
		default:
			v.recordDeliveryLocked()
		}
	}
}

func (v *Viewer) deliverLocked() {
	if v.closed || v.reserved || v.pending == nil || len(v.inFlight) >= maxFramesInFlight {
		return
	}
	frame := cloneFrame(v.pending)
	frame.Seq = v.nextSeq + 1
	v.pending = nil
	v.reserved = true
	v.frames <- frame
}

func cloneFrame(f *leapmuxv1.BrowserFrame) *leapmuxv1.BrowserFrame {
	return &leapmuxv1.BrowserFrame{
		PageId:          f.GetPageId(),
		Jpeg:            f.GetJpeg(),
		DeviceWidth:     f.GetDeviceWidth(),
		DeviceHeight:    f.GetDeviceHeight(),
		PageScaleFactor: f.GetPageScaleFactor(),
		OffsetTop:       f.GetOffsetTop(),
		ScrollOffsetX:   f.GetScrollOffsetX(),
		ScrollOffsetY:   f.GetScrollOffsetY(),
	}
}

// screencastState holds the session's screencast viewers, active stream, and
// debounce timer. viewers, cast, castForceRefresh, castScheduled, castTimer,
// and windowFrameSeed are guarded by Session.mu.
//
// castMu serializes everything that changes the picture of a page as Chromium
// composes it: the start and the stop of a screencast, each capture, and each
// change of the device metrics of an open page. A capture must not overlap a
// change of the metrics: Chromium ends each capture with the metrics that the
// page had when the capture started. Lock castMu after actionMu and before mu.
type screencastState struct {
	castMu           sync.Mutex
	viewers          map[*Viewer]struct{}
	cast             screencast
	castForceRefresh bool
	castScheduled    bool
	castTimer        *quartz.Timer
	windowFrameSeed  *screencast
}

// screencast is what the session asks Chromium to stream: a page, and the
// largest frame that a viewer wants.
// See https://github.com/leapmux/leapmux/issues/749 for video streaming alternatives.
type screencast struct {
	page          *Page
	width, height int64
}

// castWantedLocked reports whether anything wants the screencast: a viewer,
// or a recording in progress, which keeps it running with no viewer.
func (s *Session) castWantedLocked() bool {
	return len(s.viewers) > 0 || s.recording != nil
}

// wantedScreencastLocked is the screencast that the viewers want: the
// active page at the largest viewer's size times its pixel ratio, capped.
// With no viewer that has a size, a recording in progress wants the page at
// its viewport's size; nothing else wants a screencast then.
func (s *Session) wantedScreencastLocked() screencast {
	var width, height int64
	for v := range s.viewers {
		view := v.size()
		if view.empty() {
			continue
		}
		w, h := frameTargetSize(view.Width, view.Height, view.DPR)
		width = max(width, w)
		height = max(height, h)
	}
	if width == 0 && s.recording != nil && s.viewport != nil {
		width, height = frameTargetSize(int(s.viewport.GetWidth()), int(s.viewport.GetHeight()), s.viewport.GetDeviceScaleFactor())
	}
	page := s.readyPageLocked(s.active)
	if width == 0 || page == nil {
		return screencast{}
	}
	return screencast{page: page, width: min(width, maxScreencastWidth), height: min(height, maxScreencastHeight)}
}

// scheduleScreencast restarts the screencast after the debounce, when the
// viewers' sizes or the active page changed. The timer is made outside the
// session's lock: a clock may block in AfterFunc, as a test's trap does, and
// nothing else may wait on the lock meanwhile.
func (s *Session) scheduleScreencast() {
	s.mu.Lock()
	if s.closed || s.castScheduled || (!s.castWantedLocked() && s.cast.page == nil) {
		s.mu.Unlock()
		return
	}
	s.castScheduled = true
	s.mu.Unlock()
	timer := s.m.clock.AfterFunc(screencastDebounce, func() {
		s.mu.Lock()
		s.castScheduled = false
		s.castTimer = nil
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			s.updateScreencast()
		}
	}, "browser", "screencast")
	s.mu.Lock()
	stop := false
	if s.closed {
		s.castScheduled = false
		stop = true
	} else if s.castScheduled {
		// The timer has not fired yet: keep it, so a close can stop it.
		s.castTimer = timer
	}
	s.mu.Unlock()
	if stop {
		timer.Stop()
	}
}

// updateScreencast starts, restarts, or stops the screencast so that it
// matches what the viewers and a recording in progress want
// (wantedScreencastLocked). castMu serializes the updates, so the start and
// the stop calls of two updates never interleave.
func (s *Session) updateScreencast() {
	s.castMu.Lock()
	defer s.castMu.Unlock()
	s.applyScreencastLocked(false)
}

// applyScreencastLocked makes the screencast match the wanted one. A page runs
// one screencast at a time, so a viewer's screencast replaces the page's
// keep-alive screencast, and the keep-alive one starts again when the viewers
// leave (window.go).
//
// With force, it restarts a screencast that already matches, so Chromium sends
// a frame of the page as it is now. A change of the device metrics needs it:
// Chromium does not always send a frame after one, and a page that changes
// nothing by itself then shows a frame of the old size. The caller holds
// castMu.
func (s *Session) applyScreencastLocked(force bool) {
	defer s.applyKeepAliveLocked()
	s.mu.Lock()
	want := s.wantedScreencastLocked()
	have := s.cast
	forceRefresh := force || s.castForceRefresh
	s.castForceRefresh = false
	if want == have && !forceRefresh {
		s.mu.Unlock()
		return
	}
	keepAlive := want.page != nil && want.page.keepAlive
	s.cast = screencast{}
	s.windowFrameSeed = nil
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if have.page != nil {
		_ = have.page.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil)
	}
	if want.page != nil {
		if keepAlive {
			// Chromium refuses to start a screencast while one is already
			// active. Stop the minimized window's keep-alive cast first.
			if err := want.page.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil {
				slog.Debug("browser: stop the keep-alive screencast for a viewer", "tab_id", s.tabID, "page_id", want.page.id, "error", err)
				return
			}
		}
		s.mu.Lock()
		want.page.keepAlive = false
		s.cast = want
		var seed *screencast
		if want.page.proc.windowed && len(s.viewers) > 0 {
			seed = &want
			s.windowFrameSeed = seed
		}
		s.mu.Unlock()
		if err := want.page.callDirect(ctx, cdppage.CommandStartScreencast, &cdppage.StartScreencastParams{
			Format:        cdppage.StartScreencastFormatJpeg,
			Quality:       new(int64(screencastQuality)),
			MaxWidth:      want.width,
			MaxHeight:     want.height,
			EveryNthFrame: 1,
		}, nil); err != nil {
			// The next change tries again.
			s.mu.Lock()
			if s.cast == want {
				s.cast = screencast{}
				s.windowFrameSeed = nil
			}
			s.mu.Unlock()
		} else if seed != nil {
			go s.seedWindowFrame(seed)
		}
	}
}

// pauseScreencastForCrop stops the viewer stream before Chromium captures an
// element. A clipped screenshot temporarily resizes Chromium's compositor
// surface, which would otherwise send the crop to viewers as a live frame.
// The caller must defer resume, so a failed capture also restores the stream.
func (p *Page) pauseScreencastForCrop(ctx context.Context) (func(), error) {
	s := p.s
	s.castMu.Lock()
	s.mu.Lock()
	active := s.cast.page == p
	s.mu.Unlock()
	if !active {
		return s.castMu.Unlock, nil
	}
	if err := p.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil {
		s.applyScreencastLocked(true)
		s.castMu.Unlock()
		return nil, err
	}
	s.mu.Lock()
	s.cast = screencast{}
	s.windowFrameSeed = nil
	s.mu.Unlock()
	return func() {
		defer s.castMu.Unlock()
		// A capture that nobody waits for any more can still show the crop.
		_ = p.waitForCapture(s.m.ctx)
		s.applyScreencastLocked(false)
	}, nil
}

// seedWindowFrame supplies a viewer's first image if the minimized window
// stays static. An actual frame or a new cast invalidates the still image.
func (s *Session) seedWindowFrame(seed *screencast) {
	if err := sleep(seed.page.ctx, s.m.clock, windowFrameSeedDelay, "browser", "first-window-frame"); err != nil {
		return
	}
	frame := s.captureSeedFrame(seed)
	if frame == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.windowFrameSeed != seed || s.readyPageLocked(s.active) != seed.page {
		return
	}
	s.windowFrameSeed = nil
	for viewer := range s.viewers {
		viewer.offer(frame)
	}
}

// captureSeedFrame captures the still image of seed; nil when no viewer needs
// it any more, or when the capture fails.
func (s *Session) captureSeedFrame(seed *screencast) *leapmuxv1.BrowserFrame {
	s.castMu.Lock()
	defer s.castMu.Unlock()
	s.mu.Lock()
	needed := s.windowFrameSeed == seed && s.readyPageLocked(s.active) == seed.page && len(s.viewers) > 0
	s.mu.Unlock()
	if !needed {
		return nil
	}
	ctx, cancel := context.WithTimeout(seed.page.ctx, pageCallTimeout)
	defer cancel()
	frame, err := seed.page.captureWindowFrame(ctx, seed.width, seed.height)
	if err != nil {
		slog.Debug("browser: capture the initial window frame", "error", err)
		return nil
	}
	return frame
}

// onScreencastFrame acknowledges a frame to Chromium at once, offers it to
// every viewer, and appends it to the recording in progress. It never waits
// for a viewer: each viewer takes the frame into its one-slot mailbox.
func (p *Page) onScreencastFrame(ev *cdppage.EventScreencastFrame) {
	// The acknowledgement goes without waiting for its answer, so the page's
	// event loop never blocks on it. Forget removes it from pending immediately
	// so closed pages cannot leak entries in the shared connection's table.
	pending, err := p.proc.conn.Start(p.sessionID, cdppage.CommandScreencastFrameAck, &cdppage.ScreencastFrameAckParams{SessionID: ev.SessionID})
	if err != nil {
		return
	}
	pending.Forget()
	frame := &leapmuxv1.BrowserFrame{PageId: p.id, Jpeg: ev.Data}
	if m := ev.Metadata; m != nil {
		frame.DeviceWidth, frame.DeviceHeight = m.DeviceWidth, m.DeviceHeight
		frame.PageScaleFactor, frame.OffsetTop = m.PageScaleFactor, m.OffsetTop
		frame.ScrollOffsetX, frame.ScrollOffsetY = m.ScrollOffsetX, m.ScrollOffsetY
	}
	p.s.mu.Lock()
	if p.s.cast.page != p {
		p.s.mu.Unlock()
		// A frame of a page that the screencast left.
		return
	}
	p.s.windowFrameSeed = nil
	for v := range p.s.viewers {
		v.offer(frame)
	}
	recording := p.s.recording
	p.s.mu.Unlock()
	if recording != nil {
		// Enqueue for the recording's writer goroutine so Page.loop never
		// blocks on SHA-256, Worker-wide recorder.mu, disk I/O, or eviction.
		recording.enqueue(ev.Data)
	}
}

// closeViewers ends every viewer of a session that closed.
func (s *Session) closeViewers() {
	s.mu.Lock()
	viewers := make([]*Viewer, 0, len(s.viewers))
	for v := range s.viewers {
		viewers = append(viewers, v)
	}
	timer := s.castTimer
	s.castTimer = nil
	s.castScheduled = false
	s.castForceRefresh = false
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	for _, v := range viewers {
		v.Close()
	}
}
