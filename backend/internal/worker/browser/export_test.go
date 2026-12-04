package browser

import (
	"context"
	"sort"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/input"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
)

// The helpers below let the real-browser tests of package browser_test drive
// a page before the session's own actions exist (Item 14): a test-only file
// of package browser is the one place that reaches the unexported page.

// HandleDialogForTest answers the open dialog of a session's active page.
func HandleDialogForTest(ctx context.Context, s *Session, accept bool) error {
	p, err := s.page("")
	if err != nil {
		return err
	}
	return p.proc.conn.Call(ctx, p.sessionID, cdppage.CommandHandleJavaScriptDialog, &cdppage.HandleJavaScriptDialogParams{Accept: accept}, nil)
}

// ClickForTest clicks the active page at a point of its viewport. The click
// goes past the page's input guard (window.go), as a click that a person
// gives a shown window does, so a page that ignores input drops it.
func ClickForTest(ctx context.Context, s *Session, x, y float64) error {
	p, err := s.page("")
	if err != nil {
		return err
	}
	for _, kind := range []input.DispatchMouseEventType{input.DispatchMouseEventTypeMousePressed, input.DispatchMouseEventTypeMouseReleased} {
		if err := p.call(ctx, input.CommandDispatchMouseEvent, &input.DispatchMouseEventParams{Type: kind, X: x, Y: y, Button: input.MouseButtonLeft, Buttons: 1, ClickCount: 1}, nil); err != nil {
			return err
		}
	}
	return nil
}

// WindowStateForTest reads the state of the active page's window, such as
// "minimized" or "normal", from the browser.
func WindowStateForTest(ctx context.Context, s *Session) (string, error) {
	p, err := s.page("")
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	windowID := p.windowID
	s.mu.Unlock()
	var got cdpbrowser.GetWindowBoundsResult
	if err := p.proc.conn.Call(ctx, "", cdpbrowser.CommandGetWindowBounds, &cdpbrowser.GetWindowBoundsParams{WindowID: windowID}, &got); err != nil {
		return "", err
	}
	if got.Bounds == nil {
		return "", nil
	}
	return string(got.Bounds.WindowState), nil
}

// IgnoresInputForTest reports whether the session set the input guard on the
// active page.
func IgnoresInputForTest(s *Session) bool {
	p, err := s.page("")
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return p.ignoringInput
}

// CloseTargetForTest closes a page's target in the browser, as the user who
// closes its window does, past the session's own close of a page.
func CloseTargetForTest(ctx context.Context, s *Session, pageID string) error {
	p, err := s.page(pageID)
	if err != nil {
		return err
	}
	return p.proc.conn.Call(ctx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: p.targetID}, nil)
}

// ContextIDForTest is the session's browser context id.
func ContextIDForTest(s *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.contextID)
}

// PageTargetIDForTest is the target id of a page of a session, and
// PageSessionIDForTest is the id of the session's own CDP session on it.
func PageTargetIDForTest(s *Session, pageID string) string {
	p, err := s.page(pageID)
	if err != nil {
		return ""
	}
	return string(p.targetID)
}

func PageSessionIDForTest(s *Session, pageID string) string {
	p, err := s.page(pageID)
	if err != nil {
		return ""
	}
	return p.sessionID
}

// ChildKindsForTest lists the kinds of a page's auto-attached child targets,
// such as "iframe" and "worker", sorted.
func ChildKindsForTest(s *Session, pageID string) []string {
	p, err := s.page(pageID)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kinds := make([]string, 0, len(p.children))
	for _, child := range p.children {
		kinds = append(kinds, child.kind)
	}
	sort.Strings(kinds)
	return kinds
}

// SyncWindowKeepAliveForTest waits for the minimized page's keep-alive cast.
func SyncWindowKeepAliveForTest(s *Session) {
	s.updateKeepAlive()
}
