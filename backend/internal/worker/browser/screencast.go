package browser

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	cdppage "github.com/chromedp/cdproto/page"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// screencastQuality is the JPEG quality of the frames.
	screencastQuality = 70
	// maxScreencastWidth and maxScreencastHeight cap a frame, in device px.
	maxScreencastWidth  = 2560
	maxScreencastHeight = 1600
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
		view:   view,
		frames: make(chan *leapmuxv1.BrowserFrame, 1),
	}
	s.mu.Lock()
	if s.viewers == nil {
		s.viewers = map[*Viewer]struct{}{}
	}
	s.viewers[v] = struct{}{}
	s.mu.Unlock()
	// The first viewer starts the screencast at once; a later size change
	// waits for the debounce.
	go s.updateScreencast()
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
	v.mu.Lock()
	changed := v.view != view
	v.view = view
	if view.empty() {
		v.pending = nil
		v.takeBackReservationLocked()
	}
	v.mu.Unlock()
	if changed {
		v.s.scheduleScreencast()
	}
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
		v.s.mu.Unlock()
		go v.s.updateScreencast()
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
		dpr := view.DPR
		if dpr <= 0 {
			dpr = 1
		}
		width = max(width, int64(math.Ceil(float64(view.Width)*dpr)))
		height = max(height, int64(math.Ceil(float64(view.Height)*dpr)))
	}
	if width == 0 && s.recording != nil && s.viewport != nil {
		scale := s.viewport.GetDeviceScaleFactor()
		if scale <= 0 {
			scale = 1
		}
		width = int64(math.Ceil(float64(s.viewport.GetWidth()) * scale))
		height = int64(math.Ceil(float64(s.viewport.GetHeight()) * scale))
	}
	page := s.pages[s.active]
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
	if s.castScheduled || (!s.castWantedLocked() && s.cast.page == nil) {
		s.mu.Unlock()
		return
	}
	s.castScheduled = true
	s.mu.Unlock()
	timer := s.m.clock.AfterFunc(screencastDebounce, func() {
		s.mu.Lock()
		s.castScheduled = false
		s.castTimer = nil
		s.mu.Unlock()
		s.updateScreencast()
	}, "browser", "screencast")
	s.mu.Lock()
	if s.castScheduled {
		// The timer has not fired yet: keep it, so a close can stop it.
		s.castTimer = timer
	}
	s.mu.Unlock()
}

// updateScreencast starts, restarts, or stops the screencast so that it
// matches what the viewers and a recording in progress want
// (wantedScreencastLocked). castMu serializes the updates, so the start and
// the stop calls of two updates never interleave.
func (s *Session) updateScreencast() {
	s.applyScreencast(false)
}

// restartScreencast stops and starts the wanted screencast, so Chromium sends
// a frame of the page as it is now. A change of the device metrics needs it:
// Chromium does not always send a frame after one, and a page that changes
// nothing by itself then shows a frame of the old size.
func (s *Session) restartScreencast() {
	s.applyScreencast(true)
}

// applyScreencast makes the screencast match the wanted one. With force, it
// restarts a screencast that already matches. A page runs one screencast at a
// time, so a viewer's screencast replaces the page's keep-alive screencast,
// and the keep-alive one starts again when the viewers leave (window.go).
func (s *Session) applyScreencast(force bool) {
	s.castMu.Lock()
	defer s.castMu.Unlock()
	s.applyScreencastLocked(force)
}

func (s *Session) applyScreencastLocked(force bool) {
	defer s.applyKeepAliveLocked()
	s.mu.Lock()
	want := s.wantedScreencastLocked()
	have := s.cast
	if want == have && !force {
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
		_ = have.page.call(ctx, cdppage.CommandStopScreencast, nil, nil)
	}
	if want.page != nil {
		if keepAlive {
			// Chromium refuses to start a screencast while one is already
			// active. Stop the minimized window's keep-alive cast first.
			if err := want.page.proc.conn.Call(ctx, want.page.sessionID, cdppage.CommandStopScreencast, nil, nil); err != nil {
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
		if err := want.page.call(ctx, cdppage.CommandStartScreencast, &cdppage.StartScreencastParams{
			Format:        cdppage.StartScreencastFormatJpeg,
			Quality:       ptr(int64(screencastQuality)),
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
	if err := p.call(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil {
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
		s.applyScreencastLocked(false)
	}, nil
}

// seedWindowFrame supplies a viewer's first image if the minimized window
// stays static. An actual frame or a new cast invalidates the still image.
func (s *Session) seedWindowFrame(seed *screencast) {
	timer := s.m.clock.NewTimer(windowFrameSeedDelay, "browser", "first-window-frame")
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-seed.page.ctx.Done():
		return
	}
	s.mu.Lock()
	needed := s.windowFrameSeed == seed && s.pages[s.active] == seed.page && len(s.viewers) > 0
	s.mu.Unlock()
	if !needed {
		return
	}
	ctx, cancel := context.WithTimeout(seed.page.ctx, pageCallTimeout)
	defer cancel()
	frame, err := seed.page.captureWindowFrame(ctx, seed.width, seed.height)
	if err != nil {
		slog.Debug("browser: capture the initial window frame", "error", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.windowFrameSeed != seed || s.pages[s.active] != seed.page {
		return
	}
	s.windowFrameSeed = nil
	for viewer := range s.viewers {
		viewer.offer(frame)
	}
}

// onScreencastFrame acknowledges a frame to Chromium at once, offers it to
// every viewer, and appends it to the recording in progress. It never waits
// for a viewer: each viewer takes the frame into its one-slot mailbox.
func (p *Page) onScreencastFrame(ev *cdppage.EventScreencastFrame) {
	// The acknowledgement goes without waiting for its answer, so the page's
	// event loop never blocks on it.
	if _, err := p.proc.conn.Start(p.sessionID, cdppage.CommandScreencastFrameAck, &cdppage.ScreencastFrameAckParams{SessionID: ev.SessionID}); err != nil {
		return
	}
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
		// Outside the session's lock: the recorder's lock comes first.
		p.s.m.recorder.append(recording, ev.Data)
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
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	for _, v := range viewers {
		v.Close()
	}
}
