package muse

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func (a *Agent) Interrupt(stop agent.StopContext) error {
	a.stateMu.Lock()
	id := a.sessionID
	state := a.sessions[id]
	turn := ""
	if state != nil {
		turn = state.turnID
	}
	a.stateMu.Unlock()
	if turn == "" {
		var flushedSink agent.ProviderServices
		func() {
			a.dispatcher.mu.Lock()
			defer a.dispatcher.mu.Unlock()
			a.stateMu.Lock()
			id = a.sessionID
			state = a.sessions[id]
			stillIdle := state != nil && !state.retired && state.turnID == ""
			a.stateMu.Unlock()
			if !stillIdle {
				return
			}
			a.retryFinalizations(state)
			a.closeIdleOpenTools(state, agent.MessageCompletionInterrupted)
			flushedSink = state.sink
		}()
		a.drainDeferredOutputActions()
		if flushedSink != nil {
			_ = agent.FlushPendingOutput(flushedSink)
		}
		return nil
	}
	_, err := a.command(methodTurnInterrupt, map[string]any{"sessionId": id, "turnId": turn}, a.APITimeout(), func(raw json.RawMessage, err error) {
		if err == nil {
			a.admitInterrupt(state, turn, raw)
		}
	})
	return err
}

// admitInterrupt records the turn whose interrupt Muse admitted. The observer runs before the
// later native events, so the text item that the interrupt cuts finds the record.
func (a *Agent) admitInterrupt(state *sessionState, turn string, raw json.RawMessage) {
	var reply struct {
		TurnID string `json:"turnId"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.TurnID != turn {
		return
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if state.turnID == turn {
		state.interruptedTurnID = turn
	}
}

func (a *Agent) SendRawInput(input agent.RawInput) error {
	raw, stop := input.Data, input.Stop
	var message frame
	if err := json.Unmarshal(raw, &message); err != nil {
		return err
	}
	if message.Method == methodTurnInterrupt {
		return a.Interrupt(stop)
	}
	switch message.Method {
	case methodApprovalDecide, methodUserInputAnswer, methodUserInputCancel:
		var params map[string]any
		decoder := json.NewDecoder(bytes.NewReader(message.Params))
		decoder.UseNumber()
		if decoder.Decode(&params) != nil {
			return fmt.Errorf("the Muse control answer is invalid")
		}
		var identity controlParams
		if json.Unmarshal(message.Params, &identity) != nil {
			return fmt.Errorf("the Muse control identity is invalid")
		}
		if message.Method == methodApprovalDecide {
			if identity.ApprovalID == "" || identity.UserInputID != "" {
				return fmt.Errorf("the Muse approval answer has an invalid identity")
			}
			identity.Requirement = providerkit.RawFields(message.Params)["requirementId"]
		} else if identity.UserInputID == "" || identity.ApprovalID != "" {
			return fmt.Errorf("the Muse question answer has an invalid identity")
		}
		key, err := controlID(identity)
		if err != nil {
			return err
		}
		var supplied string
		if json.Unmarshal(message.ID, &supplied) != nil || supplied != key {
			return fmt.Errorf("the Muse control answer belongs to another requirement")
		}
		nativeID := identity.ApprovalID
		if nativeID == "" {
			nativeID = identity.UserInputID
		}
		a.stateMu.Lock()
		sessionID := identity.SessionID
		state := a.sessions[sessionID]
		if state != nil {
			// The answer to the approval of a child decides it on the plane of the parent,
			// while the child holds its control.
			sessionID, state = a.approvalOwnerLocked(sessionID, state, approvalFrame{ApprovalID: identity.ApprovalID, SessionID: sessionID})
		}
		a.stateMu.Unlock()
		if err := a.awaitControlPublication(state, nativeID, key); err != nil {
			return err
		}
		a.sendMu.Lock()
		defer func() { a.sendMu.Unlock(); a.drainControls() }()
		a.stateMu.Lock()
		control := controlState{}
		if state != nil {
			control = state.controls[nativeID]
		}
		current := a.currentSessionState(sessionID, state) && control.key == key && control.published && !control.responding
		if current {
			control.responding = true
			state.controls[nativeID] = control
		}
		a.stateMu.Unlock()
		if !current {
			return fmt.Errorf("the Muse control requirement is no longer current")
		}
		_, err = a.command(message.Method, params, a.APITimeout(), nil)
		if err != nil {
			err = providerkit.ClassifyJSONRPCDeliveryError("Muse control answer", err)
		}
		a.finishControlDecision(state, sessionID, nativeID, control, err, false)
		return err
	default:
		return fmt.Errorf("the Muse raw input method %q is unsupported", message.Method)
	}
}
