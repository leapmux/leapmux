package service

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

func controlResponseState(ctx context.Context, output *OutputHandler, agentID, requestID, claimToken string) (leapmuxv1.ControlResponseState, error) {
	return controlResponseStateForQueries(ctx, &output.controls, output.queries, agentID, requestID, claimToken)
}

func controlResponseStateForQueries(ctx context.Context, controls *controlRequestStore, queries *db.Queries, agentID, requestID, claimToken string) (leapmuxv1.ControlResponseState, error) {
	state, _, err := controlResponseStateWithDeliveryForQueries(ctx, controls, queries, agentID, requestID, claimToken)
	return state, err
}

func controlResponseStateWithDeliveryForQueries(ctx context.Context, controls *controlRequestStore, queries *db.Queries, agentID, requestID, claimToken string) (leapmuxv1.ControlResponseState, string, error) {
	answer, err := queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
	})
	if err == nil {
		state, convErr := controlDeliveryResponseState(answer.State)
		if convErr != nil {
			return state, "", convErr
		}
		if answer.State == storedStatePending {
			return state, answer.DeliveryID, nil
		}
		return state, "", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", err
	}
	request, found, lookupErr := controls.lookup(ctx, queries, agentID, requestID)
	if lookupErr != nil {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", lookupErr
	}
	if !found || request.ClaimToken != claimToken {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, "", nil
	}
	return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, "", nil
}

func storedControlResponseState(ctx context.Context, queries *db.Queries, agentID, requestID, claimToken string) (leapmuxv1.ControlResponseState, error) {
	answer, err := queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
	})
	if err != nil {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, err
	}
	return controlDeliveryResponseState(answer.State)
}

func closedControlResponseState(ctx context.Context, queries *db.Queries, agentID, requestID, claimToken string) (leapmuxv1.ControlResponseState, error) {
	state, err := storedControlResponseState(ctx, queries, agentID, requestID, claimToken)
	if errors.Is(err, sql.ErrNoRows) {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, nil
	}
	return state, err
}

// controlAnswerResponse reports state to the caller of r, and whose answer it describes. Another client can
// store its answer at any moment before the claim of this call, so each state needs this second look.
// ownDeliveryID: see answeredBefore.
//
// A failed read is no refusal of the call, because the agent can have the answer already. Nobody knows then
// whose answer counts, so the response says that it is another one, and nothing follows it.
func (svc *Service) controlAnswerResponse(dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest, ownDeliveryID string, state leapmuxv1.ControlResponseState, errText string) *leapmuxv1.AnswerControlResponse {
	answeredBefore, err := svc.answeredBefore(dbAgent, r, ownDeliveryID)
	if err != nil {
		answeredBefore, errText = true, cmp.Or(errText, fmt.Sprintf("read whose answer counts: %v", err))
	}
	return &leapmuxv1.AnswerControlResponse{State: state, Error: errText, AnsweredBefore: answeredBefore}
}

// answeredBefore reports whether the request instance of the call r has a stored answer that is not the
// one of this call (AnswerControlResponse.answered_before). ownDeliveryID is the delivery that this call
// claimed, or "" for a call that claimed none.
func (svc *Service) answeredBefore(dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest, ownDeliveryID string) (bool, error) {
	stored, err := svc.Queries.GetControlResponseAnswer(bgCtx(), db.GetControlResponseAnswerParams{
		AgentID: dbAgent.ID, RequestID: r.GetRequestId(), ClaimToken: r.GetClaimToken(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return stored.DeliveryID != ownDeliveryID && !svc.isStoredAnswer(dbAgent, stored, r), nil
}

// isStoredAnswer reports whether the call r gives the stored answer again: the same client, and the same
// answer. The Worker builds the answer of the call a second time and compares it, because it stores an
// answer in the form of the provider, and a secret only as a placeholder. A client without an ID never
// counts as the same one.
func (svc *Service) isStoredAnswer(dbAgent db.Agent, stored db.ControlResponseAnswer, r *leapmuxv1.AnswerControlRequest) bool {
	if stored.ByLeapmux || r.GetClientId() == "" || stored.ClientID != r.GetClientId() {
		return false
	}
	plugin := svc.Agents.Registry().Plugin(stored.AgentProvider)
	meta := storedAnswerRequestMetadata(stored)
	request := controlRequestInput(svc.Queries, plugin, dbAgent.ID, meta.controlRequest())
	chosen, err := chooseWorkerAnswer(plugin, meta, request, agent.ReadControlPrompt(plugin, request), r)
	if err != nil {
		return false
	}
	decision, err := encodeControlDecision(chosen.decision)
	if err != nil {
		return false
	}
	content := chosen.content
	if chosen.nativeContent != nil {
		content = chosen.nativeContent
	}
	return bytes.Equal(content, stored.ResponseContent) && bytes.Equal(decision, stored.Decision)
}

// recordControlResponse finishes recording a response that the Worker already
// delivered for one request instance, and reports the state of the instance.
// It sends nothing to the agent. A request with no saved response only
// reports its state.
func (svc *Service) recordControlResponse(currentAgent db.Agent, request *leapmuxv1.RecordControlResponseRequest) (*leapmuxv1.RecordControlResponseResponse, error) {
	requestID, claimToken := request.GetRequestId(), request.GetClaimToken()
	if requestID == "" {
		return nil, invalidControlArgument("the control request ID is missing")
	}
	finish, err := svc.admitAgentMutation(bgCtx(), currentAgent)
	if errors.Is(err, errAgentPublicationClosed) {
		state, readErr := closedControlResponseState(bgCtx(), svc.Queries, currentAgent.ID, requestID, claimToken)
		if readErr != nil {
			return nil, readErr
		}
		return &leapmuxv1.RecordControlResponseResponse{State: state}, nil
	}
	if err != nil {
		return nil, err
	}
	defer finish()
	var operationErr error
	answer, err := svc.Queries.GetControlResponseAnswer(bgCtx(), db.GetControlResponseAnswerParams{
		AgentID: currentAgent.ID, RequestID: requestID, ClaimToken: claimToken,
	})
	if err == nil {
		operationErr = svc.resumeControlResponseFinalization(bgCtx(), answer)
	} else if !errors.Is(err, sql.ErrNoRows) {
		operationErr = err
	}
	state, errText := svc.reportControlResponseState(currentAgent, requestID, claimToken, operationErr)
	return &leapmuxv1.RecordControlResponseResponse{State: state, Error: errText}, nil
}

// deliverControlAnswer delivers answer for one request instance and reports
// the state of the instance. The answer must address requestID, the request
// that AnswerControl read and the provider answered.
func (svc *Service) deliverControlAnswer(currentAgent db.Agent, requestID string, answer workerAnswer) (leapmuxv1.ControlResponseState, string, error) {
	if requestID == "" {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", invalidControlArgument("the control request ID is missing")
	}
	if decodedID := svc.Agents.Registry().Plugin(currentAgent.AgentProvider).ControlResponseRequestID(answer.content); decodedID != requestID {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", invalidControlArgument(fmt.Sprintf("the answer addresses the request %q, not %q", decodedID, requestID))
	}
	err := svc.processControlAnswer(currentAgent, answer)
	if refusal, ok := errors.AsType[controlAdmissionRefusal](err); ok {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", refusal
	}
	state, errText := svc.reportControlResponseState(currentAgent, requestID, answer.claimToken, err)
	return state, errText, nil
}

type controlAdmissionRefusal struct{ err error }

func (e controlAdmissionRefusal) Error() string { return e.err.Error() }
func (e controlAdmissionRefusal) Unwrap() error { return e.err }

// reportControlResponseState reads the state of one request instance after
// an operation on it, joins the operation's failure with a failure to read
// the state, and publishes the state to every watcher.
//
// An answer to an instance that the provider or the Worker replaced
// (agent.ErrControlInstanceReplaced) is a silent refusal once that instance
// reads canceled, as processControlAnswer's refusal of a retired instance is.
// The reader's card of the instance is gone then, and the new instance has a
// card of its own, so no failure is left to show. While the instance still
// waits, the refusal keeps its text, because its card stays.
func (svc *Service) reportControlResponseState(currentAgent db.Agent, requestID, claimToken string, operationErr error) (leapmuxv1.ControlResponseState, string) {
	state, stateErr := controlResponseState(bgCtx(), svc.Output, currentAgent.ID, requestID, claimToken)
	if stateErr == nil && state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED && errors.Is(operationErr, agent.ErrControlInstanceReplaced) {
		operationErr = nil
	}
	var errText string
	if err := errors.Join(operationErr, stateErr); err != nil {
		errText = err.Error()
	}
	if stateErr == nil && state >= leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN {
		svc.Notifications.ResolvePrompt(
			svc.agentPublicationOwner(currentAgent.ID),
			notify.Claim{AgentID: currentAgent.ID, RequestID: requestID, Token: claimToken},
			state,
		)
	}
	svc.publishAgentControls(bgCtx(), currentAgent.ID)
	return state, errText
}

func controlDeliveryResponseState(state leapmuxv1.ControlDeliveryState) (leapmuxv1.ControlResponseState, error) {
	switch state {
	case storedStatePending:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, nil
	case storedStateUncertain:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, nil
	case storedStateDelivered:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, nil
	case storedStateCompleted:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, nil
	default:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, fmt.Errorf("unknown control delivery state %d", state)
	}
}
