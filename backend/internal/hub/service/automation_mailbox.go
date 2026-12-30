package service

import (
	"context"
	"errors"
	"io"
	"net/http"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
)

const (
	AutomationDoorbellRoute = "POST " + contracts.AutomationDoorbellPath
	AutomationMailboxRoute  = "POST " + contracts.AutomationMailboxPath
)

func (s *WorkerConnectorService) AutomationWebhookHandler(validator *auth.TokenValidator, nudger *ReconcileNudger, mailbox bool) http.Handler {
	required := v1.Scope_SCOPE_AUTOMATION_FIRE
	if mailbox {
		required = v1.Scope_SCOPE_AUTOMATION_DEPOSIT
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		user, err := auth.AuthenticateHTTP(ctx, r, auth.HTTPAuthOpts{Validator: validator})
		switch {
		case errors.Is(err, auth.ErrHTTPUnauthenticated):
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "a valid bearer is required", http.StatusUnauthorized)
			return
		case err != nil:
			http.Error(w, "authentication failed", http.StatusInternalServerError)
			return
		case !user.Scopes.Allows(required):
			http.Error(w, authscope.NotGrantedDenial(required), http.StatusForbidden)
			return
		}
		workerID, automationID, eventID := r.PathValue("worker_id"), r.PathValue("automation_id"), r.PathValue("event_id")
		if !tabcreation.ValidTabID(workerID) || !tabcreation.ValidTabID(automationID) || !tabcreation.ValidTabID(eventID) {
			http.Error(w, "invalid worker, automation, or event ID", http.StatusBadRequest)
			return
		}
		worker, err := s.store.Workers().GetOwned(ctx, store.GetOwnedWorkerParams{UserID: user.ID, WorkerID: workerID})
		if errors.Is(err, store.ErrNotFound) || err == nil && worker.DeletedAt != nil {
			http.Error(w, "Worker not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "could not read the Worker", http.StatusInternalServerError)
			return
		}
		triggerID := id.Generate()
		nudge := &v1.AutomationNudge{AutomationId: automationID, EventId: eventID, MailboxPending: mailbox, TriggerId: triggerID}
		if mailbox {
			s.depositAutomationEvent(w, r, store.SealedAutomationEvent{
				ID: triggerID, Owner: user.ID, WorkerID: workerID, AutomationID: automationID, EventID: eventID, CreatedAt: s.clock.Now(),
			}, func() { nudger.NudgeAutomation(workerID, nudge) })
			return
		}
		if r.Body != nil {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 0))
			if err != nil || len(body) != 0 {
				http.Error(w, "the Doorbell expects an empty body", http.StatusBadRequest)
				return
			}
		}
		if !nudger.NudgeAutomation(workerID, nudge) {
			http.Error(w, "the Worker cannot accept a Doorbell event", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
}

func (s *WorkerConnectorService) depositAutomationEvent(w http.ResponseWriter, r *http.Request, event store.SealedAutomationEvent, onCommit func()) {
	if r.Body == nil || r.ContentLength > seal.AutomationWebhookMaxEnvelope {
		http.Error(w, "invalid sealed webhook envelope", http.StatusBadRequest)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, seal.AutomationWebhookMaxEnvelope))
	if err != nil {
		http.Error(w, "invalid sealed webhook envelope", http.StatusBadRequest)
		return
	}
	event.Payload = payload
	switch err := store.DepositAutomationEvent(r.Context(), s.store, event); {
	case errors.Is(err, store.ErrInvalidArgument):
		http.Error(w, "invalid sealed webhook envelope", http.StatusBadRequest)
	case errors.Is(err, store.ErrAutomationMailboxFull):
		w.Header().Set("Retry-After", "60")
		http.Error(w, "the automation mailbox is full", http.StatusTooManyRequests)
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "Worker not found", http.StatusNotFound)
	case err != nil:
		http.Error(w, "could not save the webhook", http.StatusInternalServerError)
	default:
		onCommit()
		w.WriteHeader(http.StatusAccepted)
	}
}

func (s *WorkerConnectorService) ClaimSealedAutomationEvents(ctx context.Context, req *v1.ClaimSealedAutomationEventsRequest) (*v1.ClaimSealedAutomationEventsResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	limit := req.GetLimit()
	if limit == 0 || limit > seal.AutomationMailboxBatch {
		limit = seal.AutomationMailboxBatch
	}
	events, err := s.store.AutomationMailbox().Claim(ctx, owner, worker.ID, s.clock.Now(), int32(limit))
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	reply := &v1.ClaimSealedAutomationEventsResponse{Events: make([]*v1.SealedAutomationEvent, 0, len(events))}
	for _, event := range events {
		reply.Events = append(reply.Events, &v1.SealedAutomationEvent{
			Id: event.ID, AutomationId: event.AutomationID, EventId: event.EventID, SealedPayload: event.Payload,
			CreatedAt: timestamppb.New(event.CreatedAt), ExpiresAt: timestamppb.New(event.ExpiresAt),
		})
	}
	return reply, nil
}

func (s *WorkerConnectorService) AckSealedAutomationEvents(ctx context.Context, req *v1.AckSealedAutomationEventsRequest) (*v1.AckSealedAutomationEventsResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	ids := req.GetEventIds()
	if len(ids) > seal.AutomationMailboxBatch {
		return nil, connect.NewError(connect.CodeInvalidArgument, "acknowledge at most 64 webhook events at a time")
	}
	for _, id := range ids {
		if !tabcreation.ValidTabID(id) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "invalid mailbox event ID")
		}
	}
	count, err := s.store.AutomationMailbox().Ack(ctx, owner, worker.ID, ids)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &v1.AckSealedAutomationEventsResponse{AckedCount: uint32(count)}, nil
}
