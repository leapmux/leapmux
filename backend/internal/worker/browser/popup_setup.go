package browser

import (
	"context"
	"errors"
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
	p.preparing = true
	p.metadataRevision = opening.metadataRevision
	if info := opening.targetInfo; info != nil && info.URL != "" {
		p.url, p.title = info.URL, stripNUL(info.Title)
	}
	if opening.browserTargetURL != "" {
		p.browserTargetURL = opening.browserTargetURL
	}
	delete(s.pageOpenings, opening)
	s.pages[p.id] = p
	viewport := proto.CloneOf(s.viewport)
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
	if err := p.startSetup(setupCtx, viewport, false); err != nil {
		if cause := context.Cause(setupCtx); cause != nil {
			return p, cause
		}
		return p, err
	}

	for {
		s.mu.Lock()
		if p.stopped || s.pages[p.id] != p {
			s.mu.Unlock()
			return p, errors.New("the page closed before setup finished")
		}
		if err := context.Cause(setupCtx); err != nil {
			s.mu.Unlock()
			return p, err
		}
		if proto.Equal(viewport, s.viewport) {
			if p.committedURL == "" && p.url == AboutBlank {
				p.committedURL = AboutBlank
			}
			p.preparing = false
			if s.active == "" {
				s.setActivePageLocked(p.id)
			}
			if s.active == p.id && p.committedURL != "" {
				s.url = p.committedURL
			}
			s.mu.Unlock()
			return p, nil
		}
		// A viewport change updates the ready pages while this popup waits.
		// Apply the latest viewport before publishing the popup.
		viewport = proto.CloneOf(s.viewport)
		s.mu.Unlock()
		params := deviceMetrics(viewport)
		if err := p.proc.conn.Call(setupCtx, p.sessionID, emulation.CommandSetDeviceMetricsOverride, params, nil); err != nil {
			if cause := context.Cause(setupCtx); cause != nil {
				return p, cause
			}
			return p, err
		}
		p.rememberMetricsOverride(params)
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

// popupPreparing keeps raw CDP forwards away from a popup (or any child target
// attached to it) during setup.
func (s *Session) popupPreparing(targetID target.ID) bool {
	if targetID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for opening := range s.pageOpenings {
		if opening.target == targetID {
			return true
		}
	}
	for _, p := range s.pages {
		if !p.preparing {
			continue
		}
		if p.targetID == targetID {
			return true
		}
		for _, child := range p.children {
			if child.targetID == targetID {
				return true
			}
		}
	}
	return false
}
