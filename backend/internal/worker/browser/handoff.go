package browser

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
)

// handoffState holds a session's active hand-off request. Guarded by Session.mu.
type handoffState struct {
	handoff *handoffOccurrence
}

type handoffOccurrence struct {
	id        string
	request   *leapmuxv1.BrowserHandoff
	announced bool
}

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
	handoff := &handoffOccurrence{
		id:      id.Generate(),
		request: &leapmuxv1.BrowserHandoff{Message: strings.TrimSpace(h.GetMessage()), AgentId: actor.AgentTabID},
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errSessionClosed
	}
	s.handoff = handoff
	// The hand-off is the agent's action in flight, the one that holds the
	// action lock: giving control away must not cancel it as a take-over
	// cancels an action.
	s.agentCancel = nil
	s.mu.Unlock()
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	if fn := s.m.cfg.OnHandoff; fn != nil {
		s.mu.Lock()
		closed := s.closed
		stillCurrent := !closed && s.handoff == handoff
		s.mu.Unlock()
		if closed {
			return nil, errSessionClosed
		}
		if stillCurrent {
			fn(ctx, s.tabID, handoff.id, proto.CloneOf(handoff.request))
			// The user can hand back, or the tab can close or suspend, before
			// the announcement lands. That end reported nothing, because
			// nothing was announced yet, so report it now.
			s.mu.Lock()
			current := !s.closed && s.handoff == handoff
			if current {
				handoff.announced = true
			}
			s.mu.Unlock()
			if !current {
				s.reportHandoffEnded(handoff.id)
			}
		}
	}
	return &leapmuxv1.ActOnBrowserResponse{Target: s.activeTargetInfo()}, nil
}

// endHandoffLocked clears the session's hand-off and returns the ID of its
// published notification, if any. s.mu must be held.
func (s *Session) endHandoffLocked() string {
	handoff := s.handoff
	s.handoff = nil
	if handoff != nil && handoff.announced {
		return handoff.id
	}
	return ""
}

// reportHandoffEnded tells OnHandoffEnded that the session's hand-off ended.
// It runs outside every lock of the session.
func (s *Session) reportHandoffEnded(handoffID string) {
	if fn := s.m.cfg.OnHandoffEnded; fn != nil {
		fn(s.UserID(), s.tabID, handoffID)
	}
}
