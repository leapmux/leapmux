package service

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

var errInvalidControlArgument = errors.New("invalid control argument")

// controlArgumentError wraps a caller-validation refusal while keeping its
// exact message text for tests and user-facing errors.
type controlArgumentError struct {
	msg string
}

func (e controlArgumentError) Error() string { return e.msg }
func (e controlArgumentError) Unwrap() error { return errInvalidControlArgument }

func invalidControlArgument(msg string) error {
	return controlArgumentError{msg: msg}
}

func sendControlError(sender channel.ResponseWriter, err error) {
	if errors.Is(err, errInvalidControlArgument) || errors.Is(err, agent.ErrInvalidControlDecision) {
		sendInvalidArgument(sender, err.Error())
		return
	}
	sendInternalError(sender, err.Error())
}

// controlRequestPrompt reads what one control request asks, through its
// provider, with the rows that the prompt can need (agent.ReadControlPrompt).
// The loaders read a row only when the provider asks for it, so a payload
// that is not a JSON object costs no read.
func controlRequestPrompt(queries *db.Queries, plugin agent.Provider, agentID string, request agent.ControlRequest) *leapmuxv1.ControlPrompt {
	return agent.ReadControlPrompt(plugin, controlRequestInput(queries, plugin, agentID, request))
}

// controlRequestInput is the provider input of one stored control request:
// its payload, and loaders for the two rows that a prompt can need. Each
// loader reads the row when the provider asks for it, so a prompt that needs
// neither costs no read.
func controlRequestInput(queries *db.Queries, plugin agent.Provider, agentID string, request agent.ControlRequest) agent.ControlRequestInput {
	input := agent.NewControlRequestInput(request.Payload)
	input.AgentSessionID = request.AgentSessionID
	if queries == nil {
		return input
	}
	input.Source = func() (agent.MessageContent, bool) {
		if request.SourceSeq <= 0 {
			return agent.MessageContent{}, false
		}
		row, err := queries.GetMessageByAgentIDAndSeq(bgCtx(), db.GetMessageByAgentIDAndSeqParams{AgentID: agentID, Seq: request.SourceSeq})
		return resolvedControlRow(plugin, agentID, row, err, "control request source", "seq", strconv.FormatInt(request.SourceSeq, 10))
	}
	input.SpanRequest = func(spanID string) (agent.MessageContent, bool) {
		if spanID == "" {
			return agent.MessageContent{}, false
		}
		row, err := queries.GetAgentMessageBySpanIDAndSource(bgCtx(), db.GetAgentMessageBySpanIDAndSourceParams{
			AgentID: agentID, AgentSessionID: request.AgentSessionID, SpanID: spanID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		})
		return resolvedControlRow(plugin, agentID, row, err, "control request tool call", "span_id", spanID)
	}
	return input
}

// resolvedControlRow decodes one row that a prompt reads and resolves it
// through the provider (agent.ResolveMessageContent). A row that cannot be
// read reads as absent: the prompt then states less, and the warning says
// why. key and value identify the row in the warning.
func resolvedControlRow(plugin agent.Provider, agentID string, row db.Message, err error, what, key, value string) (agent.MessageContent, bool) {
	if errors.Is(err, sql.ErrNoRows) {
		return agent.MessageContent{}, false
	}
	if err != nil {
		slog.Warn("read the "+what, "agent_id", agentID, key, value, "error", err)
		return agent.MessageContent{}, false
	}
	content, err := decodeStoredRow(row, what)
	if err != nil {
		slog.Warn("decode the "+what, "agent_id", agentID, key, value, "error", err)
		return agent.MessageContent{}, false
	}
	return agent.MessageContent{
		Original:       agent.ResolveMessageContent(plugin, content),
		Supplemental:   content.Supplemental,
		AgentSessionID: content.AgentSessionID,
	}, true
}

// listControlRequests lists the requests that the agent waits on, each with
// its prompt and its response state, plus any unfinalized DELIVERED rows from
// control_response_answers whose request row already disappeared (preserving
// full payload bytes for lazy "Copy JSON" without resurrecting gone PENDING or
// UNCERTAIN rows).
func (svc *Service) listControlRequests(dbAgent db.Agent) (*leapmuxv1.ListControlRequestsResponse, error) {
	requests, err := svc.buildAgentControlsList(bgCtx(), dbAgent.ID, dbAgent.AgentProvider, false)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.ListControlRequestsResponse{Requests: requests}, nil
}

// unanswerableControlRequest refuses a decision about a request whose prompt
// states a fault (leapmuxv1.ControlPayloadFault): no decision answers it.
func unanswerableControlRequest() error {
	return agent.InvalidControlDecision("LeapMux cannot read this request, so it takes no answer; stop the agent instead")
}

// answerControl answers one request instance. The provider builds the
// answer for a decision and verifies native permission choices against
// the offered options. The Worker then claims, delivers and records it.
//
// A request that is gone, or an instance that the Worker retired, answers
// with its state and no error, as RecordControlResponse does for it. A failed
// read also answers with the state, which reads the row again and states its
// own failure. A stored request whose payload disagrees with its key
// (storedControlRequestRefusal) answers with its state and the refusal, as
// the claim path refuses an answer. So each error that this returns is the
// caller's: a missing request ID, a decision about a request whose prompt
// states a fault, or a decision that does not answer the prompt.
func (svc *Service) answerControl(dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest) (*leapmuxv1.AnswerControlResponse, error) {
	return svc.answerControlBy(dbAgent, r, false)
}

// answerControlBy is answerControl. byLeapMux marks an answer that LeapMux gives in place of the user.
func (svc *Service) answerControlBy(dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest, byLeapMux bool) (*leapmuxv1.AnswerControlResponse, error) {
	if r.GetRequestId() == "" {
		return nil, invalidControlArgument("the control request ID is missing")
	}
	if r.GetClaimToken() == "" {
		return nil, invalidControlArgument("the control request claim token is missing")
	}
	if err := validatePrivateClientID(r.GetClientId()); err != nil {
		return nil, invalidControlArgument(err.Error())
	}
	native := r.GetNativeResponse()
	if (r.GetDecision() == nil) == (native == nil) {
		return nil, invalidControlArgument("supply exactly one control decision or native response")
	}
	if native != nil && len(native.GetContent()) == 0 {
		return nil, invalidControlArgument("the native response is empty")
	}
	finish, err := svc.admitAgentMutation(bgCtx(), dbAgent)
	if errors.Is(err, errAgentPublicationClosed) {
		state, readErr := closedControlResponseState(bgCtx(), svc.Queries, dbAgent.ID, r.GetRequestId(), r.GetClaimToken())
		if readErr != nil {
			return nil, readErr
		}
		answeredBefore, readErr := svc.answeredBefore(dbAgent, r, "")
		if readErr != nil {
			return nil, readErr
		}
		return &leapmuxv1.AnswerControlResponse{State: state, AnsweredBefore: answeredBefore}, nil
	}
	if err != nil {
		return nil, err
	}
	defer finish()
	if existing, answerErr := svc.Queries.GetControlResponseAnswer(bgCtx(), db.GetControlResponseAnswerParams{
		AgentID: dbAgent.ID, RequestID: r.GetRequestId(), ClaimToken: r.GetClaimToken(),
	}); answerErr == nil {
		opErr := svc.resumeControlResponseFinalization(bgCtx(), existing)
		state, errText := svc.reportControlResponseState(dbAgent, r.GetRequestId(), r.GetClaimToken(), opErr)
		return &leapmuxv1.AnswerControlResponse{State: state, Error: errText, AnsweredBefore: !svc.isStoredAnswer(dbAgent, existing, r)}, nil
	} else if !errors.Is(answerErr, sql.ErrNoRows) {
		return nil, answerErr
	}
	row, found, err := svc.Output.LookupControlRequest(bgCtx(), dbAgent.ID, r.GetRequestId())
	if err != nil {
		state, stateErr := controlResponseState(bgCtx(), svc.Output, dbAgent.ID, r.GetRequestId(), r.GetClaimToken())
		return svc.controlAnswerResponse(dbAgent, r, "", state, errors.Join(err, stateErr).Error()), nil
	}
	if !found || row.ClaimToken != r.GetClaimToken() {
		state, stateErr := controlResponseState(bgCtx(), svc.Output, dbAgent.ID, r.GetRequestId(), r.GetClaimToken())
		errText := ""
		if stateErr != nil {
			errText = stateErr.Error()
		}
		return svc.controlAnswerResponse(dbAgent, r, "", state, errText), nil
	}
	plugin := svc.Agents.Registry().Plugin(dbAgent.AgentProvider)
	// A payload that is no JSON object states its fault, which is the refusal.
	// Any other payload must agree with its key before a provider reads it.
	if _, unreadable := agent.UnreadableControlPrompt(row.Payload); unreadable {
		return nil, unanswerableControlRequest()
	}
	meta := storedControlRequestMetadata(row)
	if refusal := storedControlRequestRefusal(plugin, dbAgent.ID, meta); refusal != nil {
		state, errText := svc.reportControlResponseState(dbAgent, row.RequestID, row.ClaimToken, refusal)
		return svc.controlAnswerResponse(dbAgent, r, "", state, errText), nil
	}
	reqInput := controlRequestInput(svc.Queries, plugin, dbAgent.ID, row.controlRequest())
	prompt := agent.ReadControlPrompt(plugin, reqInput)
	if prompt.GetUnreadable() != leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNSPECIFIED {
		// The provider does not recognize the request (agent.UnrecognizedControlPrompt).
		return nil, unanswerableControlRequest()
	}
	chosen, err := chooseWorkerAnswer(plugin, meta, reqInput, prompt, r)
	if err != nil {
		return nil, err
	}
	chosen.deliveryID, chosen.observedRequest, chosen.byLeapMux = id.Generate(), &meta, byLeapMux
	state, errText, err := svc.deliverControlAnswer(dbAgent, row.RequestID, chosen)
	if err != nil {
		return nil, err
	}
	return svc.controlAnswerResponse(dbAgent, r, chosen.deliveryID, state, errText), nil
}

// chooseWorkerAnswer builds the answer that the call r gives to the request of meta.
func chooseWorkerAnswer(plugin agent.Provider, meta controlResponseRequestMetadata, request agent.ControlRequestInput, prompt *leapmuxv1.ControlPrompt, r *leapmuxv1.AnswerControlRequest) (workerAnswer, error) {
	input := agent.ControlAnswerInput{
		Request:   request,
		RequestID: meta.RequestID,
		Prompt:    prompt,
		Decision:  r.GetDecision(),
	}
	chosen := workerAnswer{claimToken: r.GetClaimToken(), originClientID: r.GetClientId()}
	var answer agent.ControlAnswer
	var err error
	if native := r.GetNativeResponse(); native != nil {
		answer, input.Decision, err = matchNativePermissionAnswer(plugin, input, native.GetContent())
		chosen.nativeContent = native.GetContent()
	} else {
		answer, err = plugin.AnswerControlRequest(input)
	}
	if err != nil {
		return workerAnswer{}, err
	}
	if answer.FollowUp != "" {
		chosen.followUp = agent.FeedbackFollowUp(answer.FollowUp)
	}
	chosen.planApproval = answer.PlanApproval
	if controlprompt.AsksSecret(prompt) {
		if err := redactWorkerAnswer(plugin, meta, input, answer, &chosen); err != nil {
			return workerAnswer{}, err
		}
	} else {
		chosen.content = answer.Content
		chosen.decision = deliveredControlDecision(plugin, meta, input, answer)
	}
	return chosen, nil
}

var errControlGroupConflict = errors.New("one or more questions are no longer pending")

type preparedGroupAnswer struct {
	requestID      string
	claimToken     string
	meta           controlResponseRequestMetadata
	plan           controlResponsePlan
	submitted      []byte
	storedDecision []byte
}

// completedControlGroup returns the response for a group whose items all have a completed answer under
// one shared input, and nil for every other group. The caller can repeat its own call, or somebody
// else can have answered the group before.
func (svc *Service) completedControlGroup(dbAgent db.Agent, r *leapmuxv1.AnswerControlGroupRequest) (*leapmuxv1.AnswerControlGroupResponse, error) {
	sharedInput, answeredBefore := "", false
	for _, item := range r.GetItems() {
		existing, err := svc.Queries.GetControlResponseAnswer(bgCtx(), db.GetControlResponseAnswerParams{
			AgentID: dbAgent.ID, RequestID: item.GetRequestId(), ClaimToken: item.GetClaimToken(),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if existing.State != storedStateCompleted || existing.InputID == "" || sharedInput != "" && sharedInput != existing.InputID {
			return nil, nil
		}
		sharedInput = existing.InputID
		answeredBefore = answeredBefore || !svc.isStoredAnswer(dbAgent, existing, &leapmuxv1.AnswerControlRequest{
			RequestId: item.GetRequestId(), ClaimToken: item.GetClaimToken(), Decision: item.GetDecision(), ClientId: r.GetClientId(),
		})
	}
	return &leapmuxv1.AnswerControlGroupResponse{
		State:          leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
		AnsweredBefore: answeredBefore,
	}, nil
}

// answerControlGroup answers one or more pending non-blocking question
// requests of dbAgent atomically so their answers reach the agent as a single
// queued QUESTION_ANSWER response.
func (svc *Service) answerControlGroup(dbAgent db.Agent, r *leapmuxv1.AnswerControlGroupRequest) (*leapmuxv1.AnswerControlGroupResponse, error) {
	items := r.GetItems()
	if len(items) == 0 {
		return nil, invalidControlArgument("supply at least one control request to answer")
	}
	if err := validatePrivateClientID(r.GetClientId()); err != nil {
		return nil, invalidControlArgument(err.Error())
	}
	if len(items) == 1 {
		item := items[0]
		resp, err := svc.answerControl(dbAgent, &leapmuxv1.AnswerControlRequest{
			AgentId:    r.GetAgentId(),
			RequestId:  item.GetRequestId(),
			ClaimToken: item.GetClaimToken(),
			Decision:   item.GetDecision(),
			ClientId:   r.GetClientId(),
		})
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.AnswerControlGroupResponse{State: resp.GetState(), Error: resp.GetError(), AnsweredBefore: resp.GetAnsweredBefore()}, nil
	}

	seenRequestIDs := make(map[string]struct{}, len(items))
	for _, item := range items {
		reqID := item.GetRequestId()
		if reqID == "" {
			return nil, invalidControlArgument("the control request ID is missing")
		}
		if item.GetClaimToken() == "" {
			return nil, invalidControlArgument("the control request claim token is missing")
		}
		if item.GetDecision() == nil {
			return nil, invalidControlArgument("each grouped control item requires a decision")
		}
		if _, dup := seenRequestIDs[reqID]; dup {
			return nil, invalidControlArgument("duplicate control request ID in group")
		}
		seenRequestIDs[reqID] = struct{}{}
	}

	finish, err := svc.admitAgentMutation(bgCtx(), dbAgent)
	if errors.Is(err, errAgentPublicationClosed) {
		if completed, readErr := svc.completedControlGroup(dbAgent, r); completed != nil || readErr != nil {
			return completed, readErr
		}
		return &leapmuxv1.AnswerControlGroupResponse{
			State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED,
			Error: errRetiredControlFollowUp.Error(),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	defer finish()

	if completed, err := svc.completedControlGroup(dbAgent, r); completed != nil || err != nil {
		return completed, err
	}

	plugin := svc.Agents.Registry().Plugin(dbAgent.AgentProvider)
	prepared := make([]preparedGroupAnswer, 0, len(items))
	replyItems := make([]agent.QuestionReplyItem, 0, len(items))
	answerTexts := make([]string, 0, len(items))
	groupSessionID := ""

	for _, item := range items {
		row, found, err := svc.Output.LookupControlRequest(bgCtx(), dbAgent.ID, item.GetRequestId())
		if err != nil {
			return &leapmuxv1.AnswerControlGroupResponse{
				State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED,
				Error: err.Error(),
			}, nil
		}
		if !found || row.ClaimToken != item.GetClaimToken() {
			return &leapmuxv1.AnswerControlGroupResponse{
				State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED,
				Error: errControlGroupConflict.Error(),
			}, nil
		}
		if !row.NonBlocking {
			return nil, invalidControlArgument("grouped answers require non-blocking question requests")
		}
		if row.AgentSessionID == "" {
			return nil, invalidControlArgument("the question request has no session")
		}
		if groupSessionID == "" {
			groupSessionID = row.AgentSessionID
		} else if row.AgentSessionID != groupSessionID {
			return nil, invalidControlArgument("grouped questions must belong to the same session")
		}
		if _, unreadable := agent.UnreadableControlPrompt(row.Payload); unreadable {
			return nil, unanswerableControlRequest()
		}
		meta := storedControlRequestMetadata(row)
		if refusal := storedControlRequestRefusal(plugin, dbAgent.ID, meta); refusal != nil {
			return &leapmuxv1.AnswerControlGroupResponse{
				State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED,
				Error: refusal.Error(),
			}, nil
		}
		reqInput := controlRequestInput(svc.Queries, plugin, dbAgent.ID, row.controlRequest())
		prompt := agent.ReadControlPrompt(plugin, reqInput)
		if prompt.GetUnreadable() != leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNSPECIFIED {
			return nil, unanswerableControlRequest()
		}
		if controlprompt.AsksSecret(prompt) {
			return nil, invalidControlArgument("grouped answers do not accept secret prompts")
		}
		input := agent.ControlAnswerInput{
			Request:   reqInput,
			RequestID: row.RequestID,
			Prompt:    prompt,
			Decision:  item.GetDecision(),
		}
		answer, err := plugin.AnswerControlRequest(input)
		if err != nil {
			return nil, err
		}
		if answer.FollowUp != "" || answer.PlanApproval != nil {
			return nil, invalidControlArgument("grouped answers require question-answer follow-ups only")
		}
		plan := resolveControlResponsePlan(plugin, meta, answer.Content, nil)
		if plan.resolution.Withhold {
			return nil, plan.resolution.Refusal()
		}
		if !plan.resolution.LeapMuxOwned || plan.resolution.FollowUp.Kind != leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER || !plan.resolution.FollowUp.Valid() {
			return nil, invalidControlArgument("grouped answers require LeapMux-owned non-blocking question answers")
		}
		if err := inputqueue.ValidateContent(plan.resolution.FollowUp.Kind, plan.resolution.FollowUp.Text, nil); err != nil {
			return nil, invalidControlArgument(fmt.Sprintf("validate the response input: %v", err))
		}
		decision := deliveredControlDecision(plugin, meta, input, answer)
		storedDecision, err := encodeControlDecision(decision)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, preparedGroupAnswer{
			requestID:      row.RequestID,
			claimToken:     row.ClaimToken,
			meta:           meta,
			plan:           plan,
			submitted:      answer.Content,
			storedDecision: storedDecision,
		})
		replyItems = append(replyItems, agent.QuestionReplyItem{
			RequestPayload: meta.Payload,
			Answer:         plan.resolution.FollowUp.Text,
		})
		answerTexts = append(answerTexts, plan.resolution.FollowUp.Text)
	}

	combinedText := strings.Join(answerTexts, " · ")
	if err := inputqueue.ValidateContent(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, combinedText, nil); err != nil {
		return nil, invalidControlArgument(fmt.Sprintf("validate the grouped response input: %v", err))
	}
	if _, err := plugin.QuestionReply(replyItems); err != nil {
		return nil, invalidControlArgument(err.Error())
	}

	sharedInputID := id.Generate()
	st, _, release := svc.Output.lockControlMutation(dbAgent.ID, "")
	publication := controlPublication{}
	defer func() {
		if release != nil {
			svc.Output.finishControlPublication(st, dbAgent.ID, "", publication, release)
		}
	}()

	_, err = svc.InputQueue.EnqueueWithMutation(bgCtx(), inputqueue.NewItem{
		ID: sharedInputID, AgentID: dbAgent.ID,
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER,
		Text: combinedText,
	}, func(tx *sql.Tx) error {
		queries := svc.Queries.WithTx(tx)
		live, err := queries.CanWatchAgentHistory(bgCtx(), dbAgent.ID)
		if err != nil {
			return err
		}
		if !live {
			return errRetiredControlFollowUp
		}
		currentAgent, err := queries.GetAgentByID(bgCtx(), dbAgent.ID)
		if err != nil {
			return err
		}
		if currentAgent.AgentSessionID != groupSessionID {
			return fmt.Errorf("%w: the original provider session is no longer active", agent.ErrInputSessionChanged)
		}
		for i, entry := range prepared {
			deliveryID := id.Generate()
			claimed, err := queries.ClaimControlDelivery(bgCtx(), db.ClaimControlDeliveryParams{
				ID:          deliveryID,
				AgentID:     dbAgent.ID,
				Kind:        leapmuxv1.ControlDeliveryKind_CONTROL_DELIVERY_KIND_CONTROL_RESPONSE,
				OperationID: entry.requestID,
				InstanceID:  entry.claimToken,
				State:       storedStateCompleted,
			})
			if err != nil {
				return err
			}
			if claimed == 0 {
				return errControlGroupConflict
			}
			stored, err := queries.StoreControlResponseAnswer(bgCtx(), db.StoreControlResponseAnswerParams{
				DeliveryID:      deliveryID,
				AgentID:         dbAgent.ID,
				RequestID:       entry.requestID,
				ClaimToken:      entry.claimToken,
				RequestPayload:  entry.meta.Payload,
				ResponseContent: entry.submitted,
				ResolvedContent: entry.plan.resolution.Content,
				SourceSeq:       entry.meta.SourceSeq,
				ReservedSeq:     0,
				SpanLines:       "[]",
				FollowUp:        entry.plan.resolution.FollowUp.Text,
				FollowUpKind:    entry.plan.resolution.FollowUp.Kind,
				FollowUpOrder:   int64(i),
				NonBlocking:     true,
				AgentSessionID:  entry.meta.AgentSessionID,
				InputID:         sharedInputID,
				Decision:        entry.storedDecision,
				ClientID:        r.GetClientId(),
			})
			if err != nil {
				return err
			}
			if stored == 0 {
				return errControlGroupConflict
			}
			if _, err := queries.DeleteObservedControlRequest(bgCtx(), db.DeleteObservedControlRequestParams{
				AgentID:        dbAgent.ID,
				RequestID:      entry.requestID,
				ClaimToken:     entry.claimToken,
				RequestPayload: entry.meta.Payload,
				AgentSessionID: entry.meta.AgentSessionID,
			}); errors.Is(err, sql.ErrNoRows) {
				return errControlGroupConflict
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errControlGroupConflict) || errors.Is(err, errRetiredControlFollowUp) || errors.Is(err, agent.ErrInputSessionChanged) {
		return &leapmuxv1.AnswerControlGroupResponse{
			State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED,
			Error: err.Error(),
		}, nil
	}
	if err != nil {
		return nil, err
	}

	for _, entry := range prepared {
		publication.enqueueCancellation(svc.Output, dbAgent.ID, entry.requestID, entry.claimToken)
	}
	unlock := release
	release = nil
	svc.Output.finishControlPublication(st, dbAgent.ID, "", publication, unlock)
	svc.InputQueue.NotifyDependencyReady(dbAgent.ID)
	return &leapmuxv1.AnswerControlGroupResponse{
		State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
	}, nil
}
