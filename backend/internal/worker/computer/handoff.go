package computer

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// maxHandoffMessageBytes caps the message of a handoff: the state carries it to every
// viewer, and the notification of the user carries it as its body, whose limit is the same.
const maxHandoffMessageBytes = 4096

// Handoff is one request of an agent for the help of the user. It ends when an agent has
// control again, when the session pauses or ends, and when the tab gets another agent.
type Handoff struct {
	// ID identifies the request. A later one of the same tab has another ID.
	ID     string
	TabID  string
	UserID userid.UserID
	// AgentID is the tab of the agent that asks.
	AgentID string
	Message string
}

// handoffMessage checks the reason that an agent gives, which the user reads.
func handoffMessage(reason string) (string, error) {
	message := strings.TrimSpace(reason)
	problem := ""
	switch {
	case message == "":
		problem = "the handoff needs a message that tells the user what to do"
	case len(message) > maxHandoffMessageBytes:
		problem = fmt.Sprintf("the handoff message is %d bytes long; the limit is %d bytes", len(message), maxHandoffMessageBytes)
	default:
		return message, nil
	}
	return "", newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, problem)
}

// beginHandoffLocked replaces an earlier request of the session.
func (m *Manager) beginHandoffLocked(s *computerSession, agentID, message string) {
	m.endHandoffLocked(s)
	handoff := Handoff{ID: id.Generate(), TabID: s.tabID, UserID: s.userID, AgentID: agentID, Message: message}
	s.handoff = &handoff
	if m.cfg.OnHandoff != nil {
		m.callHookLocked(func() { m.cfg.OnHandoff(m.ctx, handoff) })
	}
}

func (m *Manager) endHandoffLocked(s *computerSession) {
	if s.handoff == nil {
		return
	}
	handoff := *s.handoff
	s.handoff = nil
	if m.cfg.OnHandoffEnded != nil {
		m.callHookLocked(func() { m.cfg.OnHandoffEnded(handoff) })
	}
}

// HandOff ends the control of the agent, because it needs the help of a user. Also an agent
// that could take control by itself then waits for the user. HandOff reports success only when
// the companion released the inputs of the agent.
func (m *Manager) HandOff(ctx context.Context, actor Actor, req *leapmuxv1.HandOffComputerRequest) (*leapmuxv1.ComputerState, error) {
	if !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	message, err := handoffMessage(req.GetReason())
	if err != nil {
		return nil, err
	}
	sender := actionSender{tabID: req.GetTabId(), generation: req.GetSessionGeneration(), kind: actor.Kind, id: actor.ID}
	if err := m.takeControl(ctx, sender); err != nil {
		return nil, err
	}
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	// A viewer can take control while this waits for policyMu.
	s, err := m.admitActionLocked(sender)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	revocation := m.revokeControlLocked(s)
	m.beginHandoffLocked(s, actor.ID, message)
	m.broadcastStateLocked(s)
	state := m.stateSnapshotLocked(s, "", false)
	m.mu.Unlock()
	err = m.finishControlRevocation(ctx, revocation, Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, ID: actor.ID},
		leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_HANDOFF, "Asked a user to take control")
	if err != nil {
		return nil, err
	}
	return state, nil
}
