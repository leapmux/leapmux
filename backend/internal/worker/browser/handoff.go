package browser

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// maxHandoffMessageBytes caps a hand-off's message: the state carries it to
// every viewer, and the user's notification carries it as its body, whose
// limit is the same.
const maxHandoffMessageBytes = 4096

// validateHandoff checks a hand-off's message, which the user reads.
func validateHandoff(h *leapmuxv1.BrowserHandoff) error {
	message := strings.TrimSpace(h.GetMessage())
	switch {
	case message == "":
		return &ArgumentError{Message: "the hand-off needs a message that tells the user what to do"}
	case len(message) > maxHandoffMessageBytes:
		return &ArgumentError{Message: fmt.Sprintf("the hand-off message is %d bytes long; the limit is %d bytes", len(message), maxHandoffMessageBytes)}
	case !utf8.ValidString(message):
		return &ArgumentError{Message: "the hand-off message is not valid UTF-8"}
	}
	return nil
}

// handOff gives control to the user at an agent's request: the controller
// becomes USER, and the state carries the agent's message until the user
// hands back. It is the one way an agent changes the controller. Act runs it
// under the action lock, after the check that the agent controls the tab.
func (s *Session) handOff(ctx context.Context, actor Actor, h *leapmuxv1.BrowserHandoff) (*leapmuxv1.ActOnBrowserResponse, error) {
	if actor.User {
		return nil, &ArgumentError{Message: "a hand-off is an agent's request to the user; take control instead"}
	}
	handoff := &leapmuxv1.BrowserHandoff{Message: strings.TrimSpace(h.GetMessage()), AgentId: actor.AgentTabID}
	s.mu.Lock()
	s.handoff = handoff
	// The hand-off is the agent's action in flight, the one that holds the
	// action lock: giving control away must not cancel it as a take-over
	// cancels an action.
	s.agentCancel = nil
	s.mu.Unlock()
	s.setController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, false)
	if fn := s.m.cfg.OnHandoff; fn != nil {
		fn(ctx, s.tabID, cloneHandoff(handoff))
		// The user can hand back, or the tab can close, before the
		// announcement lands. That end reported nothing, because nothing
		// was announced yet, so report it now.
		s.mu.Lock()
		current := s.handoff == handoff
		if current {
			s.announcedHandoff = handoff
		}
		s.mu.Unlock()
		if !current {
			s.reportHandoffEnded()
		}
	}
	target := &leapmuxv1.BrowserTargetInfo{TabId: s.tabID}
	if p, err := s.page(""); err == nil {
		target = s.targetInfo(p)
	}
	return &leapmuxv1.ActOnBrowserResponse{Target: target}, nil
}

// endHandoffLocked clears the session's hand-off, and reports whether
// OnHandoff announced the hand-off that ended, which reportHandoffEnded then
// reports. s.mu must be held.
func (s *Session) endHandoffLocked() bool {
	announced := s.handoff != nil && s.announcedHandoff == s.handoff
	s.handoff = nil
	s.announcedHandoff = nil
	return announced
}

// reportHandoffEnded tells OnHandoffEnded that the session's hand-off ended.
// It runs outside every lock of the session.
func (s *Session) reportHandoffEnded() {
	if fn := s.m.cfg.OnHandoffEnded; fn != nil {
		fn(s.UserID(), s.tabID)
	}
}

func cloneHandoff(h *leapmuxv1.BrowserHandoff) *leapmuxv1.BrowserHandoff {
	if h == nil {
		return nil
	}
	return &leapmuxv1.BrowserHandoff{Message: h.GetMessage(), AgentId: h.GetAgentId()}
}
