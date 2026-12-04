package browser

import (
	"context"
	"math"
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

	// wake is the one-slot mailbox of the viewer's goroutine.
	wake   chan struct{}
	frames chan *leapmuxv1.BrowserFrame
	done   chan struct{}
	once   sync.Once
}

// Watch registers a viewer of the session's active page.
func (s *Session) Watch(view ViewSize) *Viewer {
	v := &Viewer{
		s:      s,
		view:   view,
		wake:   make(chan struct{}, 1),
		frames: make(chan *leapmuxv1.BrowserFrame),
		done:   make(chan struct{}),
	}
	s.mu.Lock()
	if s.viewers == nil {
		s.viewers = map[*Viewer]struct{}{}
	}
	s.viewers[v] = struct{}{}
	s.mu.Unlock()
	go v.run()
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
	known := false
	for _, s := range v.inFlight {
		if s == seq {
			known = true
			break
		}
	}
	if known {
		kept := v.inFlight[:0]
		for _, s := range v.inFlight {
			if s > seq {
				kept = append(kept, s)
			}
		}
		v.inFlight = kept
	}
	v.mu.Unlock()
	if known {
		v.signal()
	}
}

// Resize revises the viewer's size.
func (v *Viewer) Resize(view ViewSize) {
	v.mu.Lock()
	changed := v.view != view
	v.view = view
	v.mu.Unlock()
	if changed {
		v.s.scheduleScreencast()
		v.signal()
	}
}

// Close leaves the screencast. The last viewer that leaves stops it, unless a
// recording in progress keeps it running.
func (v *Viewer) Close() {
	v.once.Do(func() {
		v.mu.Lock()
		v.closed = true
		v.pending = nil
		v.mu.Unlock()
		close(v.done)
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

func (v *Viewer) signal() {
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

// offer hands a frame to the viewer without waiting: it replaces the frame
// that waits, and the viewer's goroutine sends it when fewer than two are in
// flight. A viewer with no size takes no frame.
func (v *Viewer) offer(frame *leapmuxv1.BrowserFrame) {
	v.mu.Lock()
	if v.closed || v.view.empty() {
		v.mu.Unlock()
		return
	}
	v.pending = frame
	v.mu.Unlock()
	v.signal()
}

// run sends the waiting frame whenever the viewer has room, until it closes.
func (v *Viewer) run() {
	defer close(v.frames)
	for {
		select {
		case <-v.wake:
		case <-v.done:
			return
		}
		for {
			v.mu.Lock()
			if v.closed || v.pending == nil || len(v.inFlight) >= maxFramesInFlight {
				v.mu.Unlock()
				break
			}
			v.nextSeq++
			frame := cloneFrame(v.pending)
			frame.Seq = v.nextSeq
			v.inFlight = append(v.inFlight, frame.Seq)
			v.pending = nil
			v.mu.Unlock()
			select {
			case v.frames <- frame:
			case <-v.done:
				return
			}
		}
	}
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
	defer s.applyKeepAliveLocked()
	s.mu.Lock()
	want := s.wantedScreencastLocked()
	have := s.cast
	if want == have && !force {
		s.mu.Unlock()
		return
	}
	s.cast = want
	if want.page != nil {
		// The start below replaces the page's keep-alive screencast.
		want.page.keepAlive = false
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if have.page != nil {
		_ = have.page.call(ctx, cdppage.CommandStopScreencast, nil, nil)
	}
	if want.page != nil {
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
			}
			s.mu.Unlock()
		}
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
	current := p.s.cast.page == p
	viewers := make([]*Viewer, 0, len(p.s.viewers))
	for v := range p.s.viewers {
		viewers = append(viewers, v)
	}
	recording := p.s.recording
	p.s.mu.Unlock()
	if !current {
		// A frame of a page that the screencast left.
		return
	}
	for _, v := range viewers {
		v.offer(frame)
	}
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
