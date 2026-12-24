package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

const (
	// defaultWaitTimeout and maxWaitTimeout are WaitForBrowserRequest's
	// timeout_ms default and maximum.
	defaultWaitTimeout = 30 * time.Second
	maxWaitTimeout     = 120 * time.Second
	// waitPoll spaces the checks of a condition that the page's script state
	// decides, such as its text.
	waitPoll = 100 * time.Millisecond
)

// waitCondition is one condition of WaitForBrowserRequest.
type waitCondition struct {
	// needsPage is false for a condition of the session alone.
	needsPage bool
	// polled conditions are checked every waitPoll; the others at each
	// state change.
	polled bool
	check  func(ctx context.Context, s *Session, p *Page) (bool, error)
}

// Wait waits until a condition holds, or until the timeout passes, which
// returns met = false and no error.
func (s *Session) Wait(ctx context.Context, req *leapmuxv1.WaitForBrowserRequest) (*leapmuxv1.WaitForBrowserResponse, error) {
	timeoutMs, err := limitOf(req.GetTimeoutMs(), int(defaultWaitTimeout.Milliseconds()), int(maxWaitTimeout.Milliseconds()), "timeout_ms")
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond
	clock := s.m.clock
	start := clock.Now()
	if delay, ok := req.GetCondition().(*leapmuxv1.WaitForBrowserRequest_DelayMs); ok {
		return s.waitDelay(ctx, delay.DelayMs, timeout)
	}
	cond, err := conditionOf(req)
	if err != nil {
		return nil, err
	}
	waitCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	deadline := clock.NewTimer(timeout, "browser", "wait")
	defer deadline.Stop()
	go func() {
		select {
		case <-deadline.C:
			cancel(context.DeadlineExceeded)
		case <-waitCtx.Done():
		}
	}()

	var p *Page
	var pageClosed error
	result := func(met bool, err error) (*leapmuxv1.WaitForBrowserResponse, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if p != nil && p.ctx.Err() != nil {
			return nil, pageClosed
		}
		elapsed := clock.Since(start)
		if met && err == nil {
			return s.waitResult(p, true, elapsed), nil
		}
		isTimeoutErr := errors.Is(err, context.DeadlineExceeded) || (errors.Is(err, context.Canceled) && errors.Is(context.Cause(waitCtx), context.DeadlineExceeded))
		if err != nil && !isTimeoutErr {
			return nil, err
		}
		if elapsed >= timeout || errors.Is(context.Cause(waitCtx), context.DeadlineExceeded) {
			return s.waitResult(p, false, elapsed), nil
		}
		if err != nil {
			return nil, err
		}
		return s.waitResult(p, met, elapsed), nil
	}
	if cond.needsPage {
		if err := s.EnsureOpen(waitCtx); err != nil {
			return result(false, err)
		}
		if p, err = s.page(req.GetTarget().GetPageId()); err != nil {
			return result(false, err)
		}
		pageClosed = &NotFoundError{Message: fmt.Sprintf("browser page %s closed while waiting", p.id)}
		stopWatchingPage := context.AfterFunc(p.ctx, func() { cancel(pageClosed) })
		defer stopWatchingPage()
	}
	var changes <-chan struct{}
	if !cond.polled {
		notifications, unsubscribe := s.Subscribe()
		defer unsubscribe()
		changes = notifications
	}
	for {
		if waitCtx.Err() != nil {
			return result(false, context.Cause(waitCtx))
		}
		met, err := cond.check(waitCtx, s, p)
		if met || err != nil {
			return result(met, err)
		}
		if err := s.waitForChange(waitCtx, changes, cond.polled); err != nil {
			return result(false, err)
		}
	}
}

// waitForChange waits for a state change, the next poll, or cancellation.
func (s *Session) waitForChange(ctx context.Context, changes <-chan struct{}, polled bool) error {
	var poll <-chan time.Time
	if polled {
		timer := s.m.clock.NewTimer(waitPoll, "browser", "wait-poll")
		defer timer.Stop()
		poll = timer.C
	}
	select {
	case <-changes:
		return nil
	case <-poll:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) waitResult(p *Page, met bool, elapsed time.Duration) *leapmuxv1.WaitForBrowserResponse {
	return &leapmuxv1.WaitForBrowserResponse{
		Met:       met,
		ElapsedMs: elapsed.Milliseconds(),
		Target:    s.targetInfo(p),
	}
}

// waitDelay pauses for the delay, at most the timeout.
func (s *Session) waitDelay(ctx context.Context, delayMs int32, timeout time.Duration) (*leapmuxv1.WaitForBrowserResponse, error) {
	if delayMs < 0 {
		return nil, &ArgumentError{Message: "delay_ms must not be negative"}
	}
	delay := time.Duration(delayMs) * time.Millisecond
	pause := min(delay, timeout)
	if err := sleep(ctx, s.m.clock, pause, "browser", "wait"); err != nil {
		return nil, err
	}
	return s.waitResult(nil, delay <= timeout, pause), nil
}

// conditionOf reads the condition of a request.
func conditionOf(req *leapmuxv1.WaitForBrowserRequest) (waitCondition, error) {
	switch c := req.GetCondition().(type) {
	case *leapmuxv1.WaitForBrowserRequest_Text:
		if c.Text == "" {
			return waitCondition{}, &ArgumentError{Message: "the text to wait for is empty"}
		}
		return waitCondition{needsPage: true, polled: true, check: textCheck(c.Text, true)}, nil
	case *leapmuxv1.WaitForBrowserRequest_TextGone:
		if c.TextGone == "" {
			return waitCondition{}, &ArgumentError{Message: "the text to wait for is empty"}
		}
		return waitCondition{needsPage: true, polled: true, check: textCheck(c.TextGone, false)}, nil
	case *leapmuxv1.WaitForBrowserRequest_UrlContains:
		if c.UrlContains == "" {
			return waitCondition{}, &ArgumentError{Message: "the URL substring to wait for is empty"}
		}
		return waitCondition{needsPage: true, check: func(_ context.Context, _ *Session, p *Page) (bool, error) {
			return strings.Contains(p.URL(), c.UrlContains), nil
		}}, nil
	case *leapmuxv1.WaitForBrowserRequest_Selector:
		if strings.TrimSpace(c.Selector) == "" {
			return waitCondition{}, &ArgumentError{Message: "the selector is empty"}
		}
		return waitCondition{needsPage: true, polled: true, check: selectorCheck(c.Selector)}, nil
	case *leapmuxv1.WaitForBrowserRequest_Load:
		stage := loadStage(c.Load)
		return waitCondition{needsPage: true, check: func(_ context.Context, s *Session, p *Page) (bool, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return p.lifecycle[stage], nil
		}}, nil
	case *leapmuxv1.WaitForBrowserRequest_AgentControl:
		if !c.AgentControl {
			return waitCondition{}, &ArgumentError{Message: "agent_control must be true"}
		}
		return waitCondition{check: func(_ context.Context, s *Session, _ *Page) (bool, error) {
			s.mu.Lock()
			closed := s.closed
			controller := s.controller
			s.mu.Unlock()
			if closed {
				return false, errSessionClosed
			}
			return controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, nil
		}}, nil
	default:
		return waitCondition{}, &ArgumentError{Message: "the wait has no condition"}
	}
}

func loadStage(state leapmuxv1.BrowserLoadState) string {
	switch state {
	case leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_DOM_CONTENT_LOADED:
		return "DOMContentLoaded"
	case leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_NETWORK_IDLE:
		return "networkIdle"
	default:
		return "load"
	}
}

// textCheck polls the page's visible text in LeapMux's world. A check that
// fails while the page navigates reads as not met; the next poll reads the
// new document.
func textCheck(text string, present bool) func(context.Context, *Session, *Page) (bool, error) {
	quoted, _ := json.Marshal(text)
	expression := "((document.body && document.body.innerText) || '').includes(" + string(quoted) + ")"
	return func(ctx context.Context, _ *Session, p *Page) (bool, error) {
		var found bool
		if err := p.isolatedEval(ctx, expression, &found); err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if errors.Is(err, errDialogOpen) || errors.Is(err, cdpconn.ErrClosed) {
				return false, err
			}
			return false, nil
		}
		return found == present, nil
	}
}

// selectorCheck polls for a visible element that matches a selector.
func selectorCheck(selector string) func(context.Context, *Session, *Page) (bool, error) {
	quoted, _ := json.Marshal(selector)
	expression := `(() => {
	` + elementVisibilityJS + `
	for (const element of document.querySelectorAll(` + string(quoted) + `)) {
		if (isVisible(element)) return true;
	}
	return false;
})()`
	return func(ctx context.Context, _ *Session, p *Page) (bool, error) {
		var visible bool
		err := p.isolatedEval(ctx, expression, &visible)
		var action *ActionError
		if errors.As(err, &action) && strings.Contains(action.Message, "SyntaxError") {
			return false, &ArgumentError{Message: fmt.Sprintf("the selector %s is not valid: %s", selector, action.Message)}
		}
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if errors.Is(err, errDialogOpen) || errors.Is(err, cdpconn.ErrClosed) {
				return false, err
			}
			return false, nil
		}
		return visible, nil
	}
}
