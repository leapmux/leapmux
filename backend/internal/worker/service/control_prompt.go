package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/spantrack"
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
// its payload, and loaders for the row that a prompt can need. Each loader
// reads the row when the provider asks for it, so a prompt that does not need
// it costs no read.
//
// SpanRequest returns only the source row, and only for the call of that row.
// It never looks for a row by the ID of the call. A model can give a later call
// the ID of an earlier one, and the user would then allow the later call on the
// text of the earlier one. The source row of a request is certain
// (blockingControlRecord.sourceRow).
func controlRequestInput(queries *db.Queries, plugin agent.Provider, agentID string, request agent.ControlRequest) agent.ControlRequestInput {
	if queries == nil {
		request.SourceSeq = 0
	}
	return controlRequestInputFrom(plugin, agentID, request, func() (db.Message, error) {
		return queries.GetMessageByAgentIDAndSeq(bgCtx(), db.GetMessageByAgentIDAndSeqParams{AgentID: agentID, Seq: request.SourceSeq})
	})
}

// controlRequestInputFrom is controlRequestInput with another reader of the source row.
func controlRequestInputFrom(plugin agent.Provider, agentID string, request agent.ControlRequest, read func() (db.Message, error)) agent.ControlRequestInput {
	input := agent.NewControlRequestInput(request.Payload)
	input.AgentSessionID = request.AgentSessionID
	if request.SourceSeq <= 0 {
		return input
	}
	sourceRow := func(accepts func(db.Message) bool) (agent.MessageContent, bool) {
		row, err := read()
		if err == nil && !accepts(row) {
			return agent.MessageContent{}, false
		}
		return resolvedControlRow(plugin, agentID, row, err, "control request source", "seq", strconv.FormatInt(request.SourceSeq, 10))
	}
	input.Source = func() (agent.MessageContent, bool) {
		return sourceRow(func(db.Message) bool { return true })
	}
	input.SpanRequest = func(spanID string) (agent.MessageContent, bool) {
		if spanID == "" {
			return agent.MessageContent{}, false
		}
		return sourceRow(func(row db.Message) bool {
			return row.SpanID == spanID && row.AgentSessionID == request.AgentSessionID && row.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
		})
	}
	return input
}

// runningCall returns the tool call that runs with this ID, or nil when the Worker knows of no such call, as after a
// restart.
func (h *OutputHandler) runningCall(agentID, callID string) *spantrack.Call {
	tracker, _, _ := h.trackers.get(agentID)
	return tracker.RunningCall(callID)
}

// callOfRequest returns the call that a new request about the tool call callID is about. It is unknownCall when the
// program announced the running call again with other arguments, because the request can be about each of the two.
func (h *OutputHandler) callOfRequest(agentID, callID string) *spantrack.Call {
	call := h.runningCall(agentID, callID)
	if call.IsUnclear() {
		return unknownCall
	}
	return call
}

// noteRevisedCall ends the certainty about a running call when its row can state another call now
// (agent.Provider.RevisesCall). It runs before the row changes, so the user never gets the new text under an old claim.
func (s *agentOutputSink) noteRevisedCall(call *spantrack.Call, callID string, before, after agent.MessageContent) {
	if !s.plugin.RevisesCall(before, after) {
		return
	}
	call.MarkUnclear()
	s.h.controls.beginCall(s.agentID, callID, unknownCall)
	s.h.renewLostRequests(s.agentID)
}

// renewLostRequests gives a new claim to each request that lost the call which its prompt stated. A device can still show
// the old prompt, and an answer to it must not count. A repeated call does nothing.
func (h *OutputHandler) renewLostRequests(agentID string) {
	h.renewRequests(agentID, func(record blockingControlRecord) bool { return record.lostRow != 0 }, func(plugin agent.Provider, record blockingControlRecord) (before, after *leapmuxv1.ControlPrompt) {
		request := record.toStored().controlRequest()
		after = controlRequestPrompt(h.queries, plugin, agentID, request)
		request.SourceSeq = record.lostRow
		return controlRequestPrompt(h.queries, plugin, agentID, request), after
	})
}

// renewChangedPrompts gives a new claim to each request that waits for the user, when the new text of its source row
// changes what the prompt says. The new prompt states no call, and an answer to the old one does not count.
//
// It runs after the row changed. A request that arrives at the same moment either shows the new text already, or it
// waits here.
func (h *OutputHandler) renewChangedPrompts(before, after db.Message) {
	h.renewRequests(before.AgentID, func(record blockingControlRecord) bool { return record.sourceRow() == before.Seq }, func(plugin agent.Provider, record blockingControlRecord) (_, _ *leapmuxv1.ControlPrompt) {
		promptOf := func(row db.Message) *leapmuxv1.ControlPrompt {
			return agent.ReadControlPrompt(plugin, controlRequestInputFrom(plugin, before.AgentID, record.toStored().controlRequest(), func() (db.Message, error) { return row, nil }))
		}
		return promptOf(before), promptOf(after)
	})
}

// renewRequests gives a new claim to each blocking request that matches and whose two prompts differ. The user keeps the
// claim of a request whose prompt says the same, such as one that states every argument itself.
func (h *OutputHandler) renewRequests(agentID string, match func(blockingControlRecord) bool, prompts func(agent.Provider, blockingControlRecord) (before, after *leapmuxv1.ControlPrompt)) {
	if len(h.controls.blockingWhere(agentID, match)) == 0 {
		return
	}
	st, scope, release := h.lockControlMutationRetainingEntry(agentID, "")
	publication, renewed := controlPublication{}, false
	for _, record := range h.controls.blockingWhere(agentID, match) {
		if before, after := prompts(record.publisher.(*agentOutputSink).plugin, record); !samePrompt(before, after) {
			renewed = h.renewControl(st, scope, record, &publication) || renewed
			continue
		}
		h.controls.updateBlocking(agentID, record.RequestID, record.ClaimToken, func(record *blockingControlRecord) { record.lostRow = 0 })
	}
	if !renewed {
		release()
		return
	}
	h.finishControlPublication(st, agentID, "", publication, release)
}

// renewControl takes the call from a request, and shows the request to the user under a new claim. The caller holds the
// control mutation. It returns false for a request that keeps its claim.
//
// A request with an answer keeps its claim, because the Worker finds the request by the claim of the answer. The answer
// counts for the prompt that the user saw. When the delivery fails, the request waits again, and it gets its new claim
// then (Service.processControlAnswer).
func (h *OutputHandler) renewControl(st *agentActivity, scope *activityScope, record blockingControlRecord, publication *controlPublication) bool {
	state, err := controlResponseState(bgCtx(), h, record.AgentID, record.RequestID, record.ClaimToken)
	if err != nil {
		publication.recordFailure("could not read the control response state", "agent_id", record.AgentID, "request_id", record.RequestID, "error", err)
	}
	if state != leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY {
		h.controls.updateBlocking(record.AgentID, record.RequestID, record.ClaimToken, (*blockingControlRecord).loseCall)
		return false
	}
	renewed, ok := h.controls.updateBlocking(record.AgentID, record.RequestID, record.ClaimToken, func(record *blockingControlRecord) {
		record.call, record.lostRow, record.ClaimToken = unknownCall, 0, id.Generate()
		// LeapMux answers only the command that it read.
		record.hidden, record.answering = false, false
	})
	if !ok {
		return false
	}
	scope = st.controlScope(record.RequestID, scope)
	publication.enqueueCancellation(h, record.AgentID, record.RequestID, record.ClaimToken)
	h.showControl(st, scope, renewed, publication)
	return true
}

// samePrompt reports whether two prompts say the same. The spaces and the order of the members in a JSON text say
// nothing, and a change of another part of the row can change both.
func samePrompt(a, b *leapmuxv1.ControlPrompt) bool {
	return proto.Equal(withJSONDigests(a), withJSONDigests(b))
}

// withJSONDigests returns a copy of a prompt with a digest in the place of each JSON text (agent.JSONCanonicalDigest).
// The name of the field of such a text ends with "_json".
func withJSONDigests(prompt *leapmuxv1.ControlPrompt) *leapmuxv1.ControlPrompt {
	prompt = proto.CloneOf(prompt)
	var visit func(message protoreflect.Message)
	visit = func(message protoreflect.Message) {
		message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
			switch {
			case field.IsMap(): // No prompt has one.
			case field.IsList():
				for i := 0; field.Message() != nil && i < value.List().Len(); i++ {
					visit(value.List().Get(i).Message())
				}
			case field.Message() != nil:
				visit(value.Message())
			case strings.HasSuffix(string(field.Name()), "_json"):
				if digest, err := agent.JSONCanonicalDigest([]byte(value.String())); err == nil {
					message.Set(field, protoreflect.ValueOfString(string(digest[:])))
				}
			}
			return true
		})
	}
	visit(prompt.ProtoReflect())
	return prompt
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
// with its state and no error, as RecordControlResponse does for it. Each of
// these failures answers with the state and the error text:
//
//   - A failed read of the request. The state reads the row again and states
//     its own failure.
//   - A stored request whose payload disagrees with its key
//     (storedControlRequestRefusal), as the claim path refuses an answer.
//   - A failure to save the attached files, for example in a deleted working
//     directory. The request still waits for an answer.
//
// When this returns an error, it delivered no answer. The error is one of:
//
//   - A mistake of the caller: an incomplete request, a decision about a
//     request whose prompt states a fault, or a decision that does not answer
//     the prompt
//   - A failed admission, or a failed read of a stored answer
//   - A secret that the Worker cannot keep out of the stored answer
//     (redactWorkerAnswer)
func (svc *Service) answerControl(dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest) (*leapmuxv1.AnswerControlResponse, error) {
	return svc.answerControlBy(dbAgent, r, false)
}

// answerControlBy is answerControl. byLeapMux marks an answer that LeapMux gives in place of the user.
func (svc *Service) answerControlBy(dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest, byLeapMux bool) (*leapmuxv1.AnswerControlResponse, error) {
	return svc.answerControlWithAdmission(bgCtx(), dbAgent, r, byLeapMux, nil)
}

func (svc *Service) answerControlWithAdmission(ctx context.Context, dbAgent db.Agent, r *leapmuxv1.AnswerControlRequest, byLeapMux bool, admission func(context.Context) error) (*leapmuxv1.AnswerControlResponse, error) {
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
	finish, err := svc.admitAgentMutation(ctx, dbAgent)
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
	input := agent.ControlAnswerInput{
		Request:   reqInput,
		RequestID: meta.RequestID,
		Prompt:    prompt,
		Decision:  r.GetDecision(),
	}
	uploadBatch, err := stageControlAttachments(dbAgent.WorkingDir, []agent.ControlAnswerInput{input})
	if errors.Is(err, agent.ErrInvalidControlDecision) {
		return nil, err
	}
	if err != nil {
		// The request still waits, so its state lets the user answer without the files.
		state, errText := svc.reportControlResponseState(dbAgent, row.RequestID, row.ClaimToken, err)
		return svc.controlAnswerResponse(dbAgent, r, "", state, errText), nil
	}
	if err := validateDecisionText(input.Decision); err != nil {
		return nil, err
	}
	chosen, err := chooseWorkerAnswer(plugin, meta, reqInput, prompt, r)
	if err != nil {
		return nil, err
	}
	// A batch has a directory only when the decision had files. A question states
	// in its prompt whether it takes them, but a refusal can lose them here.
	if uploadBatch.Dir() != "" && r.GetDecision().GetQuestion() == nil && controlFeedback(chosen.decision) == "" {
		return nil, agent.InvalidControlDecision("this prompt does not accept refusal attachments")
	}
	chosen.deliveryID, chosen.observedRequest, chosen.uploadBatch, chosen.byLeapMux = id.Generate(), &meta, uploadBatch, byLeapMux
	if admission != nil {
		chosen.preclaimContext = ctx
		chosen.admit = func() error { return admission(ctx) }
	}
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

// unsentGroupAnswer reports a failure of the Worker that stored and sent no
// answer of the group, so every request still waits for one.
func unsentGroupAnswer(err error) *leapmuxv1.AnswerControlGroupResponse {
	return &leapmuxv1.AnswerControlGroupResponse{
		State: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Error: err.Error(),
	}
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
// queued QUESTION_ANSWER response. A failure to save the attached files or to
// queue the answers reports READY with the error text, because every request
// still waits.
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
	metas := make([]controlResponseRequestMetadata, 0, len(items))
	inputs := make([]agent.ControlAnswerInput, 0, len(items))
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
		metas = append(metas, meta)
		inputs = append(inputs, agent.ControlAnswerInput{
			Request:   reqInput,
			RequestID: row.RequestID,
			Prompt:    prompt,
			Decision:  item.GetDecision(),
		})
	}

	uploadBatch, err := stageControlAttachments(dbAgent.WorkingDir, inputs)
	if errors.Is(err, agent.ErrInvalidControlDecision) {
		return nil, err
	}
	if err != nil {
		return unsentGroupAnswer(err), nil
	}

	prepared := make([]preparedGroupAnswer, 0, len(inputs))
	replyItems := make([]agent.QuestionReplyItem, 0, len(inputs))
	answerTexts := make([]string, 0, len(inputs))

	for i, input := range inputs {
		meta := metas[i]
		if err := validateDecisionText(input.Decision); err != nil {
			return nil, err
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
			requestID:      meta.RequestID,
			claimToken:     meta.ClaimToken,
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

	discardUploads, err := writeControlUploads(uploadBatch, "agent_id", dbAgent.ID)
	if err != nil {
		return unsentGroupAnswer(err), nil
	}
	keepUploads := false
	defer func() {
		if !keepUploads {
			discardUploads()
		}
	}()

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
		// The commit is the last step of the enqueue, so nothing was stored.
		return unsentGroupAnswer(err), nil
	}
	keepUploads = true

	for _, entry := range prepared {
		if svc.Notifications != nil {
			svc.Notifications.ResolvePrompt(
				svc.RegisteredBy(),
				notify.Claim{AgentID: dbAgent.ID, RequestID: entry.requestID, Token: entry.claimToken},
				leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
			)
		}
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
