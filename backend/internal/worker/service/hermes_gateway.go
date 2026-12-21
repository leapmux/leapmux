package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const (
	gatewayProvider    = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	reviewUnmatched    = leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_UNMATCHED
	reviewUnverified   = leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_UNVERIFIED
	reviewUnsupported  = leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_UNSUPPORTED
	reviewBusy         = leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_BUSY
	reviewStale        = leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_STALE
	gatewayStale       = leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_STALE
	gatewayBusy        = leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_BUSY
	gatewayUnverified  = leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_UNVERIFIED
	gatewayUnsupported = leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_UNSUPPORTED
	gatewayReady       = leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_READY
	gatewayUnconfirmed = leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_UNCONFIRMED
)

type gatewayRestartState struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	pending *gatewayRestartReview
}

type gatewayViewerEvidence struct {
	binding      agent.GatewayBinding
	registration string
}

type gatewayRestartReview struct {
	token, worker, owner string
	channel              *channel.ChannelLifetime
	expires              time.Time
	review               agent.GatewayReview
	members              map[string]gatewayViewerEvidence
}

func (svc *Service) gatewayOwner(c channel.Caller) bool {
	return c.IsLiveDirectAccount() && c.Allows(leapmuxv1.Scope_SCOPE_WORKER_ADMIN) && !svc.WorkerControl.EphemeralSetup && !svc.shuttingDown.Load() && svc.WorkerID != "" && callerIsWorkerOwner(svc, c.UserID)
}

func (svc *Service) gatewayOperation(c channel.Caller, token string) (context.Context, *gatewayRestartReview, func(), error) {
	state := &svc.gatewayRestart
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.cancel != nil || svc.shuttingDown.Load() {
		return nil, nil, nil, agent.ErrGatewayBusy
	}
	current := state.pending
	if token != "" && (current == nil || current.token != token || current.channel != c.ChannelLifetime || current.worker != svc.WorkerID || current.owner != c.UserID.String()) {
		return nil, nil, nil, agent.ErrGatewayStale
	}
	state.pending = nil
	if token != "" && !svc.Clock.Now().Before(current.expires) {
		return nil, nil, nil, agent.ErrGatewayStale
	}
	ctx, cancel := svc.clockTimeout(bgCtx(), svc.agentStartupTimeout(), "gateway restart")
	state.cancel = cancel
	return ctx, current, func() {
		cancel()
		state.mu.Lock()
		state.cancel = nil
		state.mu.Unlock()
	}, nil
}

func (state *gatewayRestartState) shutdown() {
	state.mu.Lock()
	cancel := state.cancel
	state.pending = nil
	state.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func gatewayReviewFailure(err error) leapmuxv1.GatewayReviewRefusal {
	switch {
	case errors.Is(err, agent.ErrGatewayBusy):
		return reviewBusy
	case errors.Is(err, agent.ErrGatewayStale):
		return reviewStale
	case errors.Is(err, agent.ErrGatewayUnsupported):
		return reviewUnsupported
	default:
		return reviewUnverified
	}
}

func gatewayOutcome(err error) leapmuxv1.GatewayRestartOutcome {
	switch {
	case errors.Is(err, agent.ErrGatewayBusy):
		return gatewayBusy
	case errors.Is(err, agent.ErrGatewayStale):
		return gatewayStale
	case errors.Is(err, agent.ErrGatewayUnsupported):
		return gatewayUnsupported
	case errors.Is(err, agent.ErrGatewayUnconfirmed):
		return gatewayUnconfirmed
	default:
		return gatewayUnverified
	}
}

func (svc *Service) reviewGatewayViewers(ctx context.Context, ids []string) (map[string]gatewayViewerEvidence, error) {
	viewers := make(map[string]gatewayViewerEvidence)
	for batch := range slices.Chunk(ids, privateSnapshotBatchSize) {
		rows, err := svc.Queries.ListAgentsByIDs(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.ParentAgentID.Valid || row.WorkspaceArchived || row.ClosedAt.Valid || row.AgentProvider != gatewayProvider {
				continue
			}
			if err := svc.requireCommittedAgentCreation(ctx, row.ID); err != nil {
				if errors.Is(err, inputqueue.ErrConflict) {
					continue
				}
				return nil, err
			}
			hosted, err := svc.currentHostedAgent(ctx, row.ID)
			if err != nil {
				return nil, err
			}
			if !hosted {
				continue
			}
			binding, registration, ok := svc.Agents.GatewayViewerBinding(row.ID)
			if ok {
				viewers[row.ID] = gatewayViewerEvidence{binding, registration}
			}
		}
	}
	return viewers, nil
}

func (svc *Service) verifyGatewayViewers(ctx context.Context, review *gatewayRestartReview) error {
	now, err := svc.reviewGatewayViewers(ctx, slices.Collect(maps.Keys(review.members)))
	if err != nil {
		return agent.ErrGatewayUnverified
	}
	if !maps.Equal(now, review.members) {
		return agent.ErrGatewayStale
	}
	return nil
}

func (svc *Service) handleReviewHermesGatewayRestart(ctx context.Context, c channel.Caller, r *leapmuxv1.ReviewHermesGatewayRestartRequest, w channel.ResponseWriter) {
	if !svc.gatewayOwner(c) {
		sendPermissionDenied(w, "the connected Worker owner must review the gateway")
		return
	}
	candidates := r.CandidateAgentIds
	if len(deduplicateNonEmpty(candidates)) != len(candidates) || len(candidates) == 0 && !r.WorkerShortcut || r.OriginAgentId != "" && (r.WorkerShortcut || !slices.Contains(candidates, r.OriginAgentId)) {
		sendInvalidArgument(w, "gateway candidates must identify distinct tabs and include the originating tab")
		return
	}
	refuse := func(reason leapmuxv1.GatewayReviewRefusal) {
		sendProtoResponse(w, &leapmuxv1.ReviewHermesGatewayRestartResponse{Result: &leapmuxv1.ReviewHermesGatewayRestartResponse_Refusal{Refusal: reason}})
	}
	operation, _, finish, refusal := svc.gatewayOperation(c, "")
	if refusal != nil {
		refuse(gatewayReviewFailure(refusal))
		return
	}
	defer finish()
	read, cancel := context.WithCancel(operation)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	defer context.AfterFunc(c.ChannelLifetime.Context(), cancel)()
	viewers, err := svc.reviewGatewayViewers(read, candidates)
	if err != nil {
		refuse(reviewUnverified)
		return
	}
	if !r.WorkerShortcut && (len(viewers) == 0 || r.OriginAgentId != "" && viewers[r.OriginAgentId].registration == "") {
		refuse(reviewUnmatched)
		return
	}
	reg, _ := svc.Agents.Registry().Registration(gatewayProvider)
	if reg.SharedGateway == nil {
		refuse(reviewUnsupported)
		return
	}
	review, err := reg.SharedGateway.Review(read, svc.baseAgentOptions("", svc.HomeDir, gatewayProvider))
	if err != nil {
		refuse(gatewayReviewFailure(err))
		return
	}
	receipt := &gatewayRestartReview{token: id.Generate(), owner: c.UserID.String(), worker: svc.WorkerID, channel: c.ChannelLifetime, expires: svc.Clock.Now().Add(time.Minute), review: review, members: make(map[string]gatewayViewerEvidence)}
	response := &leapmuxv1.GatewayRestartReceipt{ReviewId: receipt.token, Service: review.Service, HasSharedCleanup: review.SharedCleanup, InstanceKey: review.InstanceKey}
	profiles := make(map[string]*leapmuxv1.GatewayRestartProfile)
	for _, p := range review.Profiles {
		if profiles[p.ProfileID] != nil || p.ProfileID == "" || p.Label == "" {
			refuse(reviewUnverified)
			return
		}
		profile := &leapmuxv1.GatewayRestartProfile{Label: p.Label}
		profiles[p.ProfileID] = profile
		response.Profiles = append(response.Profiles, profile)
	}
	for id, evidence := range viewers {
		profile := profiles[evidence.binding.ProfileID]
		if profile == nil || evidence.binding.InstanceID != review.InstanceKey {
			continue
		}
		receipt.members[id] = evidence
		profile.AgentIds = append(profile.AgentIds, id)
	}
	if !r.WorkerShortcut && (len(receipt.members) == 0 || r.OriginAgentId != "" && receipt.members[r.OriginAgentId].registration == "") {
		refuse(reviewUnmatched)
		return
	}
	for _, profile := range response.Profiles {
		slices.Sort(profile.AgentIds)
	}
	if err = svc.verifyGatewayViewers(read, receipt); err != nil {
		refuse(gatewayReviewFailure(err))
		return
	}
	if !svc.gatewayOwner(c) || read.Err() != nil {
		refuse(reviewStale)
		return
	}
	svc.gatewayRestart.mu.Lock()
	svc.gatewayRestart.pending = receipt
	svc.gatewayRestart.mu.Unlock()
	sendProtoResponse(w, &leapmuxv1.ReviewHermesGatewayRestartResponse{Result: &leapmuxv1.ReviewHermesGatewayRestartResponse_Reviewed{Reviewed: response}})
}

func (svc *Service) handleRestartHermesGateway(ctx context.Context, c channel.Caller, r *leapmuxv1.RestartHermesGatewayRequest, w channel.ResponseWriter) {
	if !svc.gatewayOwner(c) {
		sendPermissionDenied(w, "the connected Worker owner must restart the gateway")
		return
	}
	if strings.TrimSpace(r.ReviewId) == "" {
		sendInvalidArgument(w, "a gateway review is required")
		return
	}
	reply := func(outcome leapmuxv1.GatewayRestartOutcome) {
		sendProtoResponse(w, &leapmuxv1.RestartHermesGatewayResponse{Outcome: outcome})
	}
	operation, receipt, finish, refusal := svc.gatewayOperation(c, r.ReviewId)
	if refusal != nil {
		reply(gatewayOutcome(refusal))
		return
	}
	defer finish()
	reg, _ := svc.Agents.Registry().Registration(gatewayProvider)
	if reg.SharedGateway == nil {
		reply(gatewayUnsupported)
		return
	}
	inspection, cancelInspection := context.WithCancel(operation)
	defer cancelInspection()
	// Admission transfers cancellation authority to the Worker. Serialize
	// that transition with both caller cancellation callbacks.
	var admissionMu sync.Mutex
	admitted := false
	cancelBeforeAdmission := func() {
		admissionMu.Lock()
		defer admissionMu.Unlock()
		if !admitted {
			cancelInspection()
		}
	}
	defer context.AfterFunc(ctx, cancelBeforeAdmission)()
	defer context.AfterFunc(c.ChannelLifetime.Context(), cancelBeforeAdmission)()
	if ctx.Err() != nil || !svc.gatewayOwner(c) {
		reply(gatewayStale)
		return
	}
	err := reg.SharedGateway.Restart(inspection, svc.baseAgentOptions("", svc.HomeDir, gatewayProvider), receipt.review, func() error {
		if err := svc.verifyGatewayViewers(inspection, receipt); err != nil {
			return err
		}
		admissionMu.Lock()
		defer admissionMu.Unlock()
		svc.ownerChangeMu.Lock()
		defer svc.ownerChangeMu.Unlock()
		if admitted || inspection.Err() != nil || ctx.Err() != nil || !svc.gatewayOwner(c) || svc.WorkerID != receipt.worker || !svc.Clock.Now().Before(receipt.expires) {
			return agent.ErrGatewayStale
		}
		admitted = true
		return nil
	})
	admissionMu.Lock()
	wasAdmitted := admitted
	admissionMu.Unlock()
	if !wasAdmitted && (ctx.Err() != nil || c.ChannelLifetime.Err() != nil) {
		reply(gatewayStale)
		return
	}
	if err != nil {
		reply(gatewayOutcome(err))
		return
	}
	if !wasAdmitted {
		reply(gatewayUnverified)
		return
	}
	reply(gatewayReady)
}
