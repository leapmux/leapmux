package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// ---- Navigation -------------------------------------------------------------

// navigateAndWait loads a URL and waits until the main frame commits it and
// reaches stage, up to 30 s; an empty stage waits for the commit alone. A
// navigation that fails fails with Chromium's error.
func (p *Page) navigateAndWait(ctx context.Context, url, stage string) error {
	before, _ := p.navigationCounts()
	var result cdppage.NavigateResult
	if err := p.call(ctx, cdppage.CommandNavigate, &cdppage.NavigateParams{URL: url}, &result); err != nil {
		return err
	}
	if result.ErrorText != "" {
		return &ActionError{Message: fmt.Sprintf("%s did not load: %s", url, result.ErrorText)}
	}
	if result.LoaderID == "" {
		// A navigation within the document, such as to a fragment.
		return nil
	}
	return p.waitForLoad(ctx, stage, func() bool {
		return p.hasCommittedLoaderSinceLocked(result.LoaderID, before)
	}, nil, true)
}

// navigationCounts returns the main frame's committed and same-document
// navigation counters.
func (p *Page) navigationCounts() (navigations, sameDoc uint64) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.navigations, p.sameDocNavigations
}

// waitForLoad waits for the requested main-frame commit and lifecycle stage.
// The predicates run under the session lock. A same-document history move
// leaves the lifecycle unchanged.
func (p *Page) waitForLoad(ctx context.Context, stage string, committed func() bool, sameDocument func() bool, requireCommit bool) error {
	changes, unsubscribe := p.s.Subscribe()
	defer unsubscribe()
	timer := p.s.m.clock.NewTimer(navigationTimeout, "browser", "load")
	defer timer.Stop()
	for {
		p.s.mu.Lock()
		done := (committed() && (stage == "" || p.lifecycle[stage])) || (sameDocument != nil && sameDocument())
		stopped := p.stopped
		p.s.mu.Unlock()
		if done || stopped {
			return nil
		}
		select {
		case <-changes:
		case <-timer.C:
			if requireCommit {
				p.s.mu.Lock()
				didCommit := committed()
				p.s.mu.Unlock()
				if !didCommit {
					return &ActionError{Message: "the requested document did not commit before the navigation timed out"}
				}
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// history goes back, forward, reloads, or stops the page.
func (p *Page) history(ctx context.Context, step leapmuxv1.BrowserHistoryStep) error {
	before, beforeSameDoc := p.navigationCounts()
	committed := func() bool { return p.navigations > before }
	switch step {
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_STOP:
		return p.call(ctx, cdppage.CommandStopLoading, nil, nil)
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD:
		if err := p.call(ctx, cdppage.CommandReload, &cdppage.ReloadParams{}, nil); err != nil {
			return err
		}
	default:
		var history cdppage.GetNavigationHistoryResult
		if err := p.call(ctx, cdppage.CommandGetNavigationHistory, nil, &history); err != nil {
			return err
		}
		index := history.CurrentIndex - 1
		if step == leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD {
			index = history.CurrentIndex + 1
		}
		if index < 0 || index >= int64(len(history.Entries)) {
			if step == leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD {
				return &ActionError{Message: "the page has no later page to go forward to"}
			}
			return &ActionError{Message: "the page has no earlier page to go back to"}
		}
		entry := history.Entries[index]
		before, beforeSameDoc = p.navigationCounts()
		if err := p.call(ctx, cdppage.CommandNavigateToHistoryEntry, &cdppage.NavigateToHistoryEntryParams{EntryID: entry.ID}, nil); err != nil {
			return err
		}
		return p.waitForLoad(ctx, "DOMContentLoaded", committed, func() bool {
			return p.sameDocNavigations > beforeSameDoc && p.url == entry.URL
		}, false)
	}
	return p.waitForLoad(ctx, "DOMContentLoaded", committed, nil, false)
}

// ---- Pages and the viewport -------------------------------------------------

// pageAction opens, selects, or closes a page of the session.
func (s *Session) pageAction(ctx context.Context, a *leapmuxv1.BrowserPageAction) error {
	switch a.GetOperation() {
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW:
		_, err := s.openPage(ctx, a.GetUrl(), true)
		return err
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT:
		return s.selectPage(a.GetPageId())
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE:
		return s.closePage(ctx, a.GetPageId())
	default:
		return &ArgumentError{Message: "the page operation is missing: new, select, or close"}
	}
}

// openPage opens a page of the session at url (about:blank when empty), and
// makes it the active page when activate is true. A session holds at most
// MaxPages pages.
func (s *Session) openPage(ctx context.Context, url string, activate bool) (*Page, error) {
	s.mu.Lock()
	proc, contextID := s.proc, s.contextID
	if s.closed || proc == nil {
		s.mu.Unlock()
		return nil, errSessionClosed
	}
	if len(s.pages)+len(s.pageOpenings) >= MaxPages {
		s.mu.Unlock()
		return nil, &LimitError{Message: fmt.Sprintf("a browser tab holds at most %d pages; close one first", MaxPages)}
	}
	opening := s.reservePageLocked(proc)
	s.mu.Unlock()
	defer s.releasePageSlot(opening)
	p, err := s.createPage(ctx, opening, contextID, url)
	if err != nil {
		s.discardFailedPage(ctx, opening, p)
		return nil, err
	}
	s.mu.Lock()
	err = context.Cause(ctx)
	if err == nil {
		err = s.publishPageLocked(opening, p)
	}
	if err != nil {
		s.mu.Unlock()
		s.discardFailedPage(ctx, opening, p)
		return nil, err
	}
	refreshTitle := p.hasLoadedTitleStageLocked()
	if activate || s.active == "" {
		s.setActivePageLocked(p.id)
	}
	// A new page ends what the reopen of a last page said, such as that the
	// tab has no page (reopenLastPage).
	s.clearReopenStatusLocked()
	s.mu.Unlock()
	if refreshTitle {
		p.scheduleTitleRefresh()
	}
	s.syncInputGuard()
	s.changed()
	return p, nil
}

// selectPage makes a page the session's active page.
func (s *Session) selectPage(pageID string) error {
	s.mu.Lock()
	if s.selectablePageLocked(pageID) == nil {
		s.mu.Unlock()
		return &NotFoundError{Message: fmt.Sprintf("the browser tab has no page %s", pageID)}
	}
	s.setActivePageLocked(pageID)
	s.mu.Unlock()
	s.changed()
	return nil
}

// closePage closes a page of the session. The last page stays: closing the
// tab closes it.
func (s *Session) closePage(ctx context.Context, pageID string) error {
	s.mu.Lock()
	p := s.readyPageLocked(pageID)
	switch {
	case p == nil:
		s.mu.Unlock()
		return &NotFoundError{Message: fmt.Sprintf("the browser tab has no page %s", pageID)}
	case s.readyPageCountLocked() == 1:
		s.mu.Unlock()
		return &LimitError{Message: "a browser tab keeps at least one page; close the tab instead"}
	}
	s.mu.Unlock()
	var closed struct {
		Success *bool `json:"success"`
	}
	if err := p.proc.conn.Call(ctx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: p.targetID}, &closed); err != nil {
		return fmt.Errorf("close browser page %s: %w", pageID, err)
	}
	if closed.Success != nil && !*closed.Success {
		return &ActionError{Message: fmt.Sprintf("Chromium refused to close page %s", pageID)}
	}
	// Chromium can send targetDestroyed before or after its reply.
	s.onTargetDestroyed(p.proc, p.targetID, pageClosed)
	return nil
}

// classifyViewportResizeError reports whether a failed
// Emulation.setDeviceMetricsOverride call may still have mutated the page's
// viewport, and wraps err with page-specific context.
func classifyViewportResizeError(pageID string, err error) (mayHaveMutated bool, classified error) {
	var protocolErr *cdpconn.Error
	var refusedErr *RefusedError
	mayHaveMutated = !errors.As(err, &protocolErr) && !errors.As(err, &refusedErr)
	if errors.Is(err, errDialogOpen) {
		return mayHaveMutated, &RefusedError{Message: fmt.Sprintf("answer the dialog on page %s before changing the viewport", pageID)}
	}
	return mayHaveMutated, fmt.Errorf("resize page %s: %w", pageID, err)
}

// setViewport applies a viewport to every ready page of the session, after the
// captures that run now.
func (s *Session) setViewport(ctx context.Context, v *leapmuxv1.BrowserViewport) error {
	if err := s.applyViewport(ctx, v); err != nil {
		return err
	}
	s.changed()
	return nil
}

func (s *Session) applyViewport(ctx context.Context, v *leapmuxv1.BrowserViewport) error {
	if err := s.castMu.Lock(ctx); err != nil {
		return context.Cause(ctx)
	}
	defer s.castMu.Unlock()
	viewport := proto.CloneOf(v)
	if viewport.GetDeviceScaleFactor() == 0 {
		viewport.DeviceScaleFactor = 1
	}
	s.mu.Lock()
	previous, proc := s.viewport, s.proc
	s.mu.Unlock()
	applied := make(map[*Page]bool)
	var appliedPages []*Page
	for {
		s.mu.Lock()
		if err := context.Cause(ctx); err != nil {
			s.mu.Unlock()
			return s.restoreViewport(ctx, proc, previous, appliedPages, err)
		}
		if s.proc != proc || s.closed {
			s.mu.Unlock()
			return errSessionSuspended
		}
		var next *Page
		for _, p := range s.readyPagesLocked() {
			if !applied[p] {
				next = p
				break
			}
		}
		if next == nil {
			if s.readyPageCountLocked() == 0 {
				s.mu.Unlock()
				return &NotFoundError{Message: "the browser pages closed during the viewport change"}
			}
			// Popup setup compares its metrics with this value under the
			// same lock before publishing. Include pages it published while
			// the update was in progress.
			s.viewport = viewport
			for _, p := range appliedPages {
				p.pendingViewport = nil
			}
			s.mu.Unlock()
			break
		}
		s.mu.Unlock()
		params := deviceMetrics(viewport)
		if err := next.overrideMetrics(ctx, params); err != nil {
			s.mu.Lock()
			stillOpen := s.readyPageLocked(next.id) == next
			s.mu.Unlock()
			if !stillOpen {
				continue
			}
			mayHaveMutated, resizeErr := classifyViewportResizeError(next.id, err)
			if mayHaveMutated {
				// Without a reply, Chromium may have applied the request.
				appliedPages = append(appliedPages, next)
				next.rememberMetricsOverride(params)
			}
			return s.restoreViewport(ctx, proc, previous, appliedPages, resizeErr)
		}
		next.rememberMetricsOverride(params)
		s.mu.Lock()
		next.pendingViewport = nil
		s.mu.Unlock()
		applied[next] = true
		appliedPages = append(appliedPages, next)
	}
	// Chromium does not always send a frame after a change of the metrics.
	s.applyScreencastLocked(true)
	return nil
}

// restoreViewport gives pages their previous viewport after updateErr. The
// caller holds castMu.
func (s *Session) restoreViewport(ctx context.Context, proc *browserProcess, previous *leapmuxv1.BrowserViewport, pages []*Page, updateErr error) error {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
	defer cancel()
	for _, p := range pages {
		s.mu.Lock()
		stillOpen := s.readyPageLocked(p.id) == p && p.proc == proc
		hasDialog := p.dialog != nil
		if stillOpen && hasDialog {
			p.pendingViewport = proto.CloneOf(previous)
		}
		s.mu.Unlock()
		if !stillOpen || hasDialog {
			continue
		}
		params := deviceMetrics(previous)
		if err := p.overrideMetrics(restoreCtx, params); err != nil {
			if errors.Is(err, errDialogOpen) {
				p.deferMetrics(func() { p.pendingViewport = proto.CloneOf(previous) })
				continue
			}
			s.mu.Lock()
			stillOpen := s.readyPageLocked(p.id) == p && p.proc == proc
			s.mu.Unlock()
			if stillOpen {
				s.suspendOn(proc, "The browser stopped because its viewport could not be restored.")
				return errors.Join(updateErr, fmt.Errorf("restore the viewport of page %s: %w", p.id, err))
			}
			continue
		}
		p.rememberMetricsOverride(params)
	}
	return updateErr
}

// ---- Select popup -----------------------------------------------------------

// answerSelectPopup sets the options that the user picked in a <select> popup
// by 0-based DOM option index, through the same path as the select action, and
// closes the popup. Setting dismissed (or sending no indices for a
// single-select) dismisses the popup without changing the <select>.
func (s *Session) answerSelectPopup(ctx context.Context, a *leapmuxv1.BrowserSelectPopupAnswer) error {
	s.mu.Lock()
	pop := s.popup
	if pop == nil || pop.world == nil || pop.state.GetPopupId() != a.GetPopupId() {
		s.mu.Unlock()
		return &NotFoundError{Message: "the <select> popup is no longer open"}
	}
	multiple := pop.state.GetMultiple()
	s.mu.Unlock()
	if a.GetDismissed() || (!multiple && len(a.GetIndices()) == 0) {
		s.dismissSelectPopup(pop)
		return nil
	}
	quoted, _ := json.Marshal(pop.localID)
	var result runtime.EvaluateResult
	if err := pop.page.callOn(ctx, pop.world.key.sessionID, runtime.CommandEvaluate, &runtime.EvaluateParams{
		Expression:      "globalThis.__leapmuxPopupElement(" + string(quoted) + ")",
		UniqueContextID: pop.world.uniqueID,
	}, &result); err != nil {
		return err
	}
	if result.Result == nil || result.Result.ObjectID == "" {
		s.dismissSelectPopup(pop)
		return &ActionError{Message: "the <select> of the popup is gone from the page"}
	}
	e := &element{p: pop.page, sessionID: pop.world.key.sessionID, objectID: result.Result.ObjectID}
	defer e.release(ctx)
	if err := e.selectIndices(ctx, a.GetIndices(), pop.localID); err != nil {
		var notFound *NotFoundError
		if errors.Is(err, errDialogOpen) || errors.As(err, &notFound) {
			s.dismissSelectPopup(pop)
		}
		return err
	}
	s.dismissSelectPopup(pop)
	return nil
}

func (s *Session) dismissSelectPopup(pop *popup) {
	s.mu.Lock()
	if s.popup != pop {
		s.mu.Unlock()
		return
	}
	s.popup = nil
	s.mu.Unlock()
	s.changed()
}
