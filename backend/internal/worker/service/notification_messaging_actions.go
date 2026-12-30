package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
)

const messagingAnswerClientID = "messaging-channel"

// ResolveLocalMessagingAction applies a messaging action from the local Worker's
// own listener through the exact same Hub-lease and AccountStore verification
// boundary as a cross-Worker relayed call.
func (svc *Service) ResolveLocalMessagingAction(ctx context.Context, req *leapmuxv1.ResolveMessagingActionRequest) (*leapmuxv1.ResolveMessagingActionResponse, error) {
	resp, code, err := svc.resolveMessagingAction(ctx, svc.WorkerID, req)
	if err == nil {
		return resp, nil
	}
	if isPreAdmissionCode(code) {
		return nil, messaging.Refusal{}
	}
	return nil, err
}

func isPreAdmissionCode(code codes.Code) bool {
	switch code {
	case codes.PermissionDenied, codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
		return true
	default:
		return false
	}
}

func (svc *Service) handleResolveMessagingAction(ctx context.Context, caller channel.Caller, req *leapmuxv1.ResolveMessagingActionRequest, sender channel.ResponseWriter) {
	resp, code, err := svc.resolveMessagingAction(ctx, caller.RelayWorkerID, req)
	if err != nil {
		_ = sender.SendError(int32(code), err.Error())
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) verifyMessagingActionListener(ctx context.Context, listenerWorkerID string, req *leapmuxv1.ResolveMessagingActionRequest) (codes.Code, error) {
	if svc.MessagingHub == nil || svc.AccountStore == nil {
		return codes.Unavailable, errors.New("messaging listener verification is unavailable")
	}
	lease, err := svc.MessagingHub.GetMessagingListener(ctx, req.GetChannelId())
	if err != nil {
		return codes.Unavailable, errors.New("could not verify the messaging listener lease")
	}
	if lease.GetWorkerId() == "" ||
		lease.GetWorkerId() != listenerWorkerID ||
		lease.GetLeaseId() != req.GetLeaseId() ||
		lease.GetConfigRevision() == 0 ||
		lease.GetConfigRevision() != req.GetConfigRevision() {
		return codes.PermissionDenied, errors.New("the messaging listener lease is no longer active")
	}
	objectID := seal.MessagingChannelObjectPrefix + req.GetChannelId()
	loadChannel := func() (accountstore.Version, bool, error) {
		view, err := svc.AccountStore.View(ctx)
		if err != nil {
			return accountstore.Version{}, false, err
		}
		version, ok := view.Object(objectID)
		return version, ok, nil
	}
	version, ok, err := loadChannel()
	if err != nil {
		return codes.Unavailable, errors.New("could not read messaging channel configuration")
	}
	if !ok || version.Object.GetRevision() < lease.GetConfigRevision() {
		svc.refreshAccountStore(ctx)
		version, ok, err = loadChannel()
		if err != nil {
			return codes.Unavailable, errors.New("could not refresh messaging channel configuration")
		}
	}
	if !ok || version.Object.GetDeleted() || version.Object.GetMessagingChannel() == nil {
		return codes.FailedPrecondition, errors.New("the messaging channel is no longer active")
	}
	if version.Object.GetRevision() != lease.GetConfigRevision() {
		return codes.FailedPrecondition, errors.New("the messaging channel configuration changed")
	}
	cfg := version.Object.GetMessagingChannel()
	if !cfg.GetEnabled() {
		return codes.FailedPrecondition, errors.New("the messaging channel is disabled")
	}
	if cfg.GetTargetChannelId() != req.GetExternalDestinationId() {
		return codes.PermissionDenied, errors.New("the action destination does not match the messaging channel")
	}
	if !slices.Contains(cfg.GetAllowedUserIds(), req.GetExternalUserId()) {
		return codes.PermissionDenied, errors.New("this external user is not allowed to answer prompts")
	}
	return codes.OK, nil
}

func (svc *Service) resolveMessagingAction(ctx context.Context, listenerWorkerID string, req *leapmuxv1.ResolveMessagingActionRequest) (*leapmuxv1.ResolveMessagingActionResponse, codes.Code, error) {
	if listenerWorkerID == "" ||
		req.GetToken() == "" ||
		req.GetChannelId() == "" ||
		req.GetExternalUserId() == "" ||
		req.GetExternalDestinationId() == "" ||
		req.GetLeaseId() == "" ||
		req.GetConfigRevision() == 0 {
		return nil, codes.InvalidArgument, errors.New("incomplete messaging action request")
	}
	if err := seal.ValidateObjectID(seal.MessagingChannelObjectPrefix + req.GetChannelId()); err != nil {
		return nil, codes.InvalidArgument, errors.New("invalid messaging channel ID")
	}
	// Verify the channel, active Hub lease, and committed config BEFORE reading the action token or touching the prompt.
	if code, err := svc.verifyMessagingActionListener(ctx, listenerWorkerID, req); err != nil {
		return nil, code, err
	}
	if svc.Notifications == nil {
		return nil, codes.Unavailable, errors.New("notification dispatcher is unavailable")
	}
	actionRow, err := svc.Notifications.Action(ctx, req.GetToken(), req.GetChannelId())
	if errors.Is(err, notify.ErrActionUnavailable) {
		return nil, codes.NotFound, errors.New("this messaging action is invalid or expired")
	}
	if err != nil {
		return nil, codes.Unavailable, errors.New("could not load the messaging action")
	}
	dbAgent, err := svc.getAgentByID(ctx, actionRow.AgentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codes.NotFound, errors.New("the agent for this action no longer exists")
	}
	if err != nil {
		return nil, codes.Internal, errors.New("could not load the agent for this action")
	}
	if dbAgent.WorkspaceArchived {
		return nil, codes.FailedPrecondition, errors.New("agent belongs to an archived workspace")
	}
	// If this exact claim already has a durable answer record (for example, a duplicate click
	// or retry after a lost reply), return its recorded state without issuing a second decision.
	if existing, answerErr := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
		AgentID: dbAgent.ID, RequestID: actionRow.RequestID, ClaimToken: actionRow.ClaimToken,
	}); answerErr == nil {
		opErr := svc.resumeControlResponseFinalization(bgCtx(), existing)
		state, _ := svc.reportControlResponseState(dbAgent, actionRow.RequestID, actionRow.ClaimToken, opErr)
		answeredBefore := svc.messagingAnsweredBefore(dbAgent, existing, actionRow)
		return &leapmuxv1.ResolveMessagingActionResponse{
			ResolvedSummary: messagingResolvedSummary(state, answeredBefore),
			AnsweredBefore:  answeredBefore,
			State:           state,
		}, codes.OK, nil
	} else if !errors.Is(answerErr, sql.ErrNoRows) {
		return nil, codes.Internal, errors.New("could not read the control response state")
	}
	row, found, err := svc.Output.LookupControlRequest(ctx, dbAgent.ID, actionRow.RequestID)
	if err != nil {
		return nil, codes.Internal, errors.New("could not look up the pending control request")
	}
	if !found || row.ClaimToken != actionRow.ClaimToken {
		state, stateErr := controlResponseState(ctx, svc.Output, dbAgent.ID, actionRow.RequestID, actionRow.ClaimToken)
		if stateErr != nil {
			return nil, codes.Internal, errors.New("could not read the control request state")
		}
		return &leapmuxv1.ResolveMessagingActionResponse{
			ResolvedSummary: messagingResolvedSummary(state, true),
			AnsweredBefore:  true,
			State:           state,
		}, codes.OK, nil
	}
	plugin := svc.Agents.Registry().Plugin(dbAgent.AgentProvider)
	prompt := controlRequestPrompt(svc.Queries, plugin, dbAgent.ID, row.controlRequest())
	if controlprompt.AsksSecret(prompt) {
		return nil, codes.PermissionDenied, errors.New("secret prompts can only be answered in LeapMux")
	}
	decision, err := buildMessagingControlDecision(prompt, actionRow.Action, actionRow.OptionValue)
	if err != nil {
		return nil, codes.FailedPrecondition, errors.New("this prompt cannot be answered from a messaging channel")
	}
	var admitCode codes.Code
	answerResp, err := svc.answerControlWithAdmission(ctx, dbAgent, &leapmuxv1.AnswerControlRequest{
		AgentId:    dbAgent.ID,
		RequestId:  actionRow.RequestID,
		ClaimToken: actionRow.ClaimToken,
		Decision:   decision,
		ClientId:   messagingAnswerClientID,
	}, false, func(admitCtx context.Context) error {
		code, verifyErr := svc.verifyMessagingActionListener(admitCtx, listenerWorkerID, req)
		if verifyErr != nil {
			admitCode = code
			return verifyErr
		}
		freshAgent, agentErr := svc.getAgentByID(admitCtx, dbAgent.ID)
		if errors.Is(agentErr, sql.ErrNoRows) {
			admitCode = codes.NotFound
			return errors.New("the agent for this action no longer exists")
		}
		if agentErr != nil {
			admitCode = codes.Internal
			return errors.New("could not load the agent for this action")
		}
		if freshAgent.WorkspaceArchived {
			admitCode = codes.FailedPrecondition
			return errors.New("agent belongs to an archived workspace")
		}
		return nil
	})
	if err != nil {
		if admitCode != codes.OK {
			return nil, admitCode, err
		}
		if errors.Is(err, errInvalidControlArgument) || errors.Is(err, agent.ErrInvalidControlDecision) {
			return nil, codes.FailedPrecondition, err
		}
		return nil, codes.Unavailable, errors.New("could not apply the messaging action")
	}
	state := answerResp.GetState()
	if state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY ||
		state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED {
		return nil, codes.FailedPrecondition, errors.New(sanitizeMessagingActionError(answerResp.GetError()))
	}
	return &leapmuxv1.ResolveMessagingActionResponse{
		ResolvedSummary: messagingResolvedSummary(state, answerResp.GetAnsweredBefore()),
		AnsweredBefore:  answerResp.GetAnsweredBefore(),
		State:           state,
	}, codes.OK, nil
}

func (svc *Service) messagingAnsweredBefore(dbAgent db.Agent, existing db.ControlResponseAnswer, actionRow db.MessagingActionToken) bool {
	if existing.ByLeapmux || existing.ClientID != messagingAnswerClientID {
		return true
	}
	plugin := svc.Agents.Registry().Plugin(existing.AgentProvider)
	meta := storedAnswerRequestMetadata(existing)
	prompt := controlRequestPrompt(svc.Queries, plugin, dbAgent.ID, meta.controlRequest())
	decision, err := buildMessagingControlDecision(prompt, actionRow.Action, actionRow.OptionValue)
	if err != nil {
		return true
	}
	answerReq := &leapmuxv1.AnswerControlRequest{
		AgentId:    dbAgent.ID,
		RequestId:  actionRow.RequestID,
		ClaimToken: actionRow.ClaimToken,
		Decision:   decision,
		ClientId:   messagingAnswerClientID,
	}
	return !svc.isStoredAnswer(dbAgent, existing, answerReq)
}

func sanitizeMessagingActionError(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !utf8.ValidString(trimmed) || strings.ContainsFunc(trimmed, unicode.IsControl) || utf8.RuneCountInString(trimmed) > 256 {
		return "this prompt cannot be answered from a messaging channel"
	}
	return trimmed
}

func buildMessagingControlDecision(prompt *leapmuxv1.ControlPrompt, action, optionValue string) (*leapmuxv1.ControlDecision, error) {
	switch action {
	case "approve":
		return controlprompt.ApproveDecision(prompt)
	case "deny":
		return controlprompt.DenyDecision(prompt)
	case "answer":
		return controlprompt.AnswerDecision(prompt, optionValue)
	default:
		return nil, errors.New("unknown messaging action")
	}
}

func messagingResolvedSummary(state leapmuxv1.ControlResponseState, answeredBefore bool) string {
	if answeredBefore && (state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED ||
		state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED) {
		return "This request was already answered."
	}
	return messaging.DispositionText(state)
}
