package browser

import (
	"context"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/target"
	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"
)

func (s *Session) preparePopup(opening *pageOpening) (*Page, error) {
	s.mu.Lock()
	err := s.pageOpeningErrorLocked(opening)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	attachCtx, cancelAttach := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancelAttach()
	p, err := s.attachPageTarget(attachCtx, opening.proc, opening.target)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if err := s.pageOpeningErrorLocked(opening); err != nil {
		s.mu.Unlock()
		return p, err
	}
	opening.popupPage = p
	if info := opening.targetInfo; info != nil && info.URL != "" {
		p.url, p.title, p.browserTargetURL = info.URL, info.Title, info.URL
	}
	viewport := cloneViewport(s.viewport)
	s.mu.Unlock()
	if p.proc.windowed {
		s.hideNewWindow(attachCtx, p)
		if err := s.syncPageGuard(p); err != nil {
			return p, err
		}
	}
	cancelAttach()

	// A dialog can block a setup reply. Keep that command pending while the
	// user answers, since repeating setup could install the same script twice.
	setupCtx, cancelSetup := context.WithCancelCause(p.ctx)
	defer cancelSetup(nil)
	go p.limitPopupSetup(setupCtx, cancelSetup)
	call := func(ctx context.Context, method string, params, result any) error {
		return p.proc.conn.Call(ctx, p.sessionID, method, params, result)
	}
	if err := p.startWithCalls(setupCtx, viewport, call); err != nil {
		if cause := context.Cause(setupCtx); cause != nil {
			return p, cause
		}
		return p, err
	}

	for {
		s.mu.Lock()
		if err := s.pageOpeningErrorLocked(opening); err != nil {
			s.mu.Unlock()
			return p, err
		}
		if err := context.Cause(setupCtx); err != nil {
			s.mu.Unlock()
			return p, err
		}
		if proto.Equal(viewport, s.viewport) {
			if p.committedURL == "" && p.url == AboutBlank {
				p.committedURL = AboutBlank
			}
			err := s.publishPageLocked(opening, p)
			if err == nil && s.active == "" {
				s.setActivePageLocked(p.id)
			}
			s.mu.Unlock()
			return p, err
		}
		// A viewport change updates the ready pages while this popup waits.
		// Apply the latest viewport before publishing the popup.
		viewport = cloneViewport(s.viewport)
		s.mu.Unlock()
		if err := call(setupCtx, emulation.CommandSetDeviceMetricsOverride, deviceMetrics(viewport), nil); err != nil {
			return p, err
		}
	}
}

// limitPopupSetup gives CDP a setup deadline while the page can answer. An
// open dialog pauses the deadline. Closing it gives the pending reply a full
// response window. Page retirement cancels the wait even during a dialog.
func (p *Page) limitPopupSetup(ctx context.Context, cancel context.CancelCauseFunc) {
	changes, unsubscribe := p.s.Subscribe()
	defer unsubscribe()
	var timer *quartz.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for ctx.Err() == nil {
		p.s.mu.Lock()
		open := p.dialog != nil
		p.s.mu.Unlock()
		if open && timer != nil {
			timer.Stop()
			timer = nil
		} else if !open && timer == nil {
			timer = p.s.m.clock.NewTimer(pageCallTimeout, "browser", "popup-setup")
		}
		var timeout <-chan time.Time
		if timer != nil {
			timeout = timer.C
		}
		select {
		case <-changes:
		case <-ctx.Done():
			return
		case <-timeout:
			timer = nil
			p.s.mu.Lock()
			if p.dialog == nil {
				cancel(context.DeadlineExceeded)
			}
			p.s.mu.Unlock()
		}
	}
}

// popupPreparing keeps raw CDP forwards away from a popup during setup.
func (s *Session) popupPreparing(targetID target.ID) bool {
	if targetID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for opening := range s.pageOpenings {
		if opening.popupPage != nil && opening.target == targetID {
			return true
		}
	}
	return false
}
