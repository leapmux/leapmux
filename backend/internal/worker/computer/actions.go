package computer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/tabcreation"
)

// actionOutcome is what the Worker knows about an action after its request ended.
type actionOutcome uint8

const (
	// actionNotSent means that the request never reached the companion.
	actionNotSent actionOutcome = iota
	actionDone
	// actionRefused means that the companion got the request and did not act.
	actionRefused
	// actionUnknown means that no answer arrived, so the action can have run.
	actionUnknown
	// actionInterrupted means that a part of a text arrived, and the rest was not sent or
	// was refused.
	actionInterrupted
)

// auditSuffix ends the audit entry of an action. A reader of the log must see which
// actions had no effect, and which ones can have had one.
func (o actionOutcome) auditSuffix() string {
	switch o {
	case actionRefused:
		return " (refused)"
	case actionUnknown:
		return " (outcome unknown)"
	case actionInterrupted:
		return " (interrupted)"
	default:
		return ""
	}
}

// executeAction runs one action in the companion. admit runs directly before each
// request goes out, so an action that admit refused cannot have run.
func (c *companionConn) executeAction(ctx context.Context, request *computeripcv1.ExecuteActionRequest, admit func() error) (*computeripcv1.ExecuteActionResponse, actionOutcome, error) {
	action := request.GetAction()
	if _, isText := action.GetInput().GetEvent().(*leapmuxv1.ComputerInput_Type); isText {
		return c.typeText(ctx, request, admit)
	}
	reply, outcome, err := c.sendAction(ctx, request, admit)
	if err != nil {
		// The companion types the text of a field that accepts no value.
		outcome, err = stoppedText(outcome, err, 0, action.GetFill().GetText())
	}
	return reply, outcome, err
}

// sendAction runs one action, or one part of a text, with one request.
func (c *companionConn) sendAction(ctx context.Context, request *computeripcv1.ExecuteActionRequest, admit func() error) (*computeripcv1.ExecuteActionResponse, actionOutcome, error) {
	outcome := actionNotSent
	reply, err := c.callAdmitted(ctx, &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_ExecuteAction{ExecuteAction: request},
	}, func() error {
		if err := admit(); err != nil {
			return err
		}
		outcome = actionUnknown
		return nil
	})
	switch {
	case err == nil:
		outcome = actionDone
	case companionRefused(err):
		outcome = actionRefused
	}
	return reply.GetExecuteActionResp(), outcome, err
}

// refusedAlone reports whether err refuses only one action, so the next one of the
// batch can still run.
func refusedAlone(err error) bool {
	var refusal *DomainError
	return errors.As(err, &refusal) && !expectationMismatch(err) &&
		(companionRefused(err) || refusal.Code == codes.InvalidArgument)
}

// Act executes one or more agent/CLI actions on a Computer session.
// Enforces CONTROL policy, non-PrivateEntry, current session_generation, bound-agent
// / lease ownership, and redacted audit logging (never the text of an action).
func (m *Manager) Act(ctx context.Context, actorKind leapmuxv1.ComputerAuditActorKind, actorID string, req *leapmuxv1.ActOnComputerRequest) (*leapmuxv1.ActOnComputerResponse, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}

	sender := actionSender{tabID: req.GetTabId(), generation: req.GetSessionGeneration(), kind: actorKind, id: actorID}
	if err := m.takeControl(ctx, sender); err != nil {
		return nil, err
	}
	m.mu.Lock()
	s, err := m.admitActionLocked(sender)
	comp := m.companion
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if comp == nil {
		return nil, companionUnavailable("computer companion is not connected")
	}
	m.reportUse()

	effects := make([]*leapmuxv1.ComputerActionEffect, 0, len(req.GetActions()))
	for _, action := range req.GetActions() {
		// A pause, a takeover or a rebind during the batch stops the actions that remain.
		if err := m.admitAction(sender); err != nil {
			return nil, err
		}
		reply, outcome, err := m.performAction(ctx, comp, s, sender, action)
		m.recordAction(ctx, sender, action, reply, outcome)
		if err == nil {
			effect := reply.GetEffect()
			if effect == nil {
				effect = &leapmuxv1.ComputerActionEffect{Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED}
			}
			effects = append(effects, effect)
			continue
		}
		// After a part of a text, the next action would act on an incomplete one.
		alone := outcome != actionInterrupted && refusedAlone(err)
		if ctx.Err() != nil || req.GetStopOnError() || expectationMismatch(err) || Interrupted(err) || (outcome == actionNotSent && !alone) {
			return nil, err
		}
		effect := &leapmuxv1.ComputerActionEffect{
			Status:       leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_NONE,
			ErrorMessage: err.Error(),
		}
		effects = append(effects, effect)
		if !alone {
			// The action can have run, so the next one would act on an unknown state.
			effect.Status = leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED
			if admitErr := m.admitAction(sender); admitErr != nil {
				if outcome == actionInterrupted {
					return nil, err // It says also how much of the text arrived.
				}
				return nil, admitErr
			}
			break
		}
	}

	if sender.kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT {
		// The lease counts from the end of the batch, and not from its last start.
		m.RenewAgentLease(req.GetTabId(), actorID)
	}
	return &leapmuxv1.ActOnComputerResponse{Effects: effects, SessionGeneration: req.GetSessionGeneration()}, nil
}

func (m *Manager) admitAction(sender actionSender) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.admitActionLocked(sender)
	return err
}

// performAction runs one action of a batch, and shows the viewers where it acted.
func (m *Manager) performAction(ctx context.Context, comp *companionConn, s *computerSession, sender actionSender, action *leapmuxv1.ComputerAction) (*computeripcv1.ExecuteActionResponse, actionOutcome, error) {
	// An action of another batch must not get between two parts of a text.
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	reply, outcome, err := comp.executeAction(ctx, &computeripcv1.ExecuteActionRequest{
		TabId:             sender.tabID,
		SessionGeneration: sender.generation,
		Action:            action,
		VerifyEffect:      true,
	}, func() error { return m.admitDesktopAction(sender) })
	if err != nil {
		return nil, outcome, err
	}
	if point := reply.GetPointer(); point != nil {
		m.showAgentPointer(sender, point, action.GetClick() != nil)
	}
	return reply, outcome, nil
}

// recordAction writes an action that ran or that can have run to the audit log and to
// the timeline of the recording. The text of an action never gets there.
func (m *Manager) recordAction(ctx context.Context, sender actionSender, action *leapmuxv1.ComputerAction, reply *computeripcv1.ExecuteActionResponse, outcome actionOutcome) {
	if outcome == actionNotSent {
		return
	}
	summary := summarizeAction(action)
	m.recordAudit(ctx, auditEntry{
		actor: Actor{Kind: sender.kind, ID: sender.id}, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION,
		tabID: sender.tabID, app: summary.app, detail: summary.String() + outcome.auditSuffix(), generation: sender.generation,
	})
	m.appendActionToTimeline(sender.tabID, summary, reply, outcome)
}

// showAgentPointer shows the viewers where an action of the agent acted. Nobody gets
// the point during Private Entry or after a pause.
func (m *Manager) showAgentPointer(sender actionSender, point *leapmuxv1.ComputerPosition, click bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sender.tabID]
	if s == nil || s.generation != sender.generation || s.privateEntry || s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
		return
	}
	event := &leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{Media: &leapmuxv1.MediaPacket{
		Packet: &leapmuxv1.MediaPacket_Cursor{Cursor: &leapmuxv1.MediaCursorUpdate{
			Visible:           true,
			X:                 point.GetX(),
			Y:                 point.GetY(),
			AgentCursor:       true,
			AgentLabel:        controllerLabel(leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT),
			AgentClick:        click,
			SessionGeneration: s.generation,
		}},
	}}}
	for _, w := range s.watchers {
		if w.streamConfig.GetSeparateCursor() {
			w.tryEnqueue(event)
		}
	}
}

// SendViewerInput forwards low-latency human viewer input from the controlling
// viewer, renewing the VIEWER/PrivateEntry lease and suppressing raw
// keycap text during PrivateEntry.
func (m *Manager) SendViewerInput(ctx context.Context, actorID string, req *leapmuxv1.SendComputerInputRequest) (*leapmuxv1.SendComputerInputResponse, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	viewerID := strings.TrimSpace(req.GetViewerId())
	if viewerID == "" {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "viewer_id is required")
	}

	sender := viewerInputSender{tabID: req.GetTabId(), generation: req.GetSessionGeneration(), viewerID: viewerID}
	m.mu.Lock()
	s, err := m.admitViewerInputLocked(sender)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	s.leaseExpiresAt = m.clock.Now().Add(m.viewerLeaseTTLLocked(s))
	isPrivate := s.privateEntry
	comp := m.companion
	m.mu.Unlock()

	if comp == nil {
		return nil, companionUnavailable("computer companion is not connected")
	}
	m.reportUse()
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	// The authority can change while this batch waits for another one, between two events
	// of the batch, and while an event waits for the connection.
	admit := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		s, err := m.admitViewerInputLocked(sender)
		if err != nil {
			return err
		}
		if s.privateEntry != isPrivate {
			return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, "Private Entry state changed during input batch")
		}
		return nil
	}
	ran := 0
	// The events that ran before a failure count also.
	defer func() { m.countInput(ctx, sender, actorID, ran, isPrivate) }()
	for _, event := range req.GetEvents() {
		_, outcome, err := comp.executeAction(ctx, &computeripcv1.ExecuteActionRequest{
			TabId:             sender.tabID,
			SessionGeneration: sender.generation,
			Action:            computeraction.Input(event),
		}, admit)
		if outcome != actionNotSent && outcome != actionRefused {
			ran++
		}
		if err != nil {
			return nil, err
		}
		if isPrivate {
			m.showPrivateKeycap(sender, event)
		} else {
			m.showKeycap(sender, event)
		}
	}
	return &leapmuxv1.SendComputerInputResponse{}, nil
}

// showKeycap shows a pressed key to the viewers. A key that can enter text shows as
// redacted.
func (m *Manager) showKeycap(sender viewerInputSender, event *leapmuxv1.ComputerInput) {
	if key := event.GetPress(); key != nil {
		label := keyLabel(key)
		m.emitKeycap(sender.tabID, sender.generation, label, label == "")
	}
}

// showPrivateKeycap shows the viewer in Private Entry that a key arrived, and never
// which one.
func (m *Manager) showPrivateKeycap(sender viewerInputSender, event *leapmuxv1.ComputerInput) {
	switch event.GetEvent().(type) {
	case *leapmuxv1.ComputerInput_Press, *leapmuxv1.ComputerInput_Type:
		m.emitKeycap(sender.tabID, sender.generation, "", true)
	}
}

// actionSummary describes an action without the text that it enters.
type actionSummary struct {
	verb, target string
	// app is the application of an action that selects one.
	app string
	// redacted is true when the action enters text or can enter text.
	redacted bool
}

const redactedTarget = "[redacted]"

func (s actionSummary) String() string {
	return strings.TrimSpace(s.verb + " " + s.target)
}

// summarizeAction hides everything that it does not know. The compiler does not report a
// missing case, so a new action must not show its text in a log by default.
func summarizeAction(action *leapmuxv1.ComputerAction) actionSummary {
	summary := actionSummary{verb: computeraction.Verb(action)}
	switch a := action.GetAction().(type) {
	case *leapmuxv1.ComputerAction_Input:
		summary.target, summary.redacted = summarizeInput(a.Input)
	case *leapmuxv1.ComputerAction_Click:
		summary.target = targetLabel(a.Click.GetTarget())
	case *leapmuxv1.ComputerAction_Drag:
		summary.target = targetLabel(a.Drag.GetFrom())
	case *leapmuxv1.ComputerAction_Menu:
		// An item can be the name of a document, so the entry shows only that a menu was used.
	case *leapmuxv1.ComputerAction_AppOpen:
		summary.app = a.AppOpen
	case *leapmuxv1.ComputerAction_AppFocus:
		summary.app = a.AppFocus
	case *leapmuxv1.ComputerAction_AppQuit:
		summary.app = a.AppQuit
	case *leapmuxv1.ComputerAction_AppRun:
		// An argument can be a secret, and a directory can tell who the user is.
		if args := a.AppRun.GetArgs(); len(args) > 0 {
			summary.target = "program=" + args[0][strings.LastIndexAny(args[0], `/\`)+1:]
		}
	case *leapmuxv1.ComputerAction_WindowFocus:
		summary.target = "window=" + a.WindowFocus
	case *leapmuxv1.ComputerAction_WindowMove:
		summary.target = "window=" + a.WindowMove.GetWindowId()
	case *leapmuxv1.ComputerAction_WindowResize:
		summary.target = "window=" + a.WindowResize.GetWindowId()
	case *leapmuxv1.ComputerAction_WindowClose:
		summary.target = "window=" + a.WindowClose
	default:
		// A fill and the clipboard, and each later action. Not even the length of a text,
		// because it tells something about a secret.
		summary.target, summary.redacted = redactedTarget, true
	}
	if summary.app != "" {
		summary.target = "app=" + summary.app
	}
	return summary
}

// summarizeInput hides everything that it does not know, as summarizeAction does.
func summarizeInput(input *leapmuxv1.ComputerInput) (target string, redacted bool) {
	var key *leapmuxv1.ComputerKeyInput
	switch event := input.GetEvent().(type) {
	case *leapmuxv1.ComputerInput_Move:
		return targetLabel(event.Move), false
	case *leapmuxv1.ComputerInput_MouseDown:
		return targetLabel(event.MouseDown.GetTarget()), false
	case *leapmuxv1.ComputerInput_MouseUp:
		return targetLabel(event.MouseUp.GetTarget()), false
	case *leapmuxv1.ComputerInput_Scroll:
		return targetLabel(event.Scroll.GetTarget()), false
	case *leapmuxv1.ComputerInput_Press:
		key = event.Press
	case *leapmuxv1.ComputerInput_KeyDown:
		key = event.KeyDown
	case *leapmuxv1.ComputerInput_KeyUp:
		key = event.KeyUp
	}
	if label := keyLabel(key); label != "" {
		return "key=" + label, false
	}
	return redactedTarget, true
}

// targetLabel is empty for an action without a target, such as a scroll at the pointer.
func targetLabel(target *leapmuxv1.ComputerTarget) string {
	point := func(x, y float64) string { return fmt.Sprintf("(%.0f,%.0f)", x, y) }
	switch t := target.GetTarget().(type) {
	case *leapmuxv1.ComputerTarget_RefId:
		return "ref=" + t.RefId
	case *leapmuxv1.ComputerTarget_LinePart:
		// The text of the part is content of the screen.
		return "ref=" + t.LinePart.GetRefId()
	case *leapmuxv1.ComputerTarget_Desktop:
		return point(t.Desktop.GetX(), t.Desktop.GetY())
	case *leapmuxv1.ComputerTarget_Shot:
		return point(t.Shot.GetX(), t.Shot.GetY())
	case *leapmuxv1.ComputerTarget_Normalized:
		return point(t.Normalized.GetX(), t.Normalized.GetY())
	default:
		return ""
	}
}
