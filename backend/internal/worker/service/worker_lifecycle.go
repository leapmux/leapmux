package service

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/lifecycle"
)

const (
	restartWorker        = v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART
	stopWorker           = v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP
	refreshWorker        = v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_REFRESH_AND_RESTART
	lifecycleAccepted    = v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_ACCEPTED
	lifecycleStale       = v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_STALE
	lifecycleBusy        = v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_BUSY
	lifecycleUnavailable = v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNAVAILABLE
	lifecycleUnconfirmed = v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNCONFIRMED
	reviewLifetime       = time.Minute
)

var lifecycleID = regexp.MustCompile("^[0-9a-f]{32}$")

type workerLifecycleState struct {
	mu       sync.Mutex
	pending  *workerReview
	cancel   context.CancelFunc
	admitted bool
}

type workerReview struct {
	id, operation, worker, attempt, stage string
	caller                                channel.Caller
	kind                                  v1.WorkerLaunchKind
	action                                v1.WorkerLifecycleAction
	expires                               time.Time
	impact                                *workerImpact
	retire                                func()
}

func (s *workerLifecycleState) clearLocked() {
	if r := s.pending; r != nil {
		s.pending = nil
		r.retire()
	}
}

func (s *workerLifecycleState) invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearLocked()
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *workerLifecycleState) store(svc *Service, r *workerReview) {
	s.clearLocked()
	expire := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pending == r {
			s.clearLocked()
		}
	}
	timer := svc.Clock.AfterFunc(reviewLifetime, expire, "worker lifecycle review")
	unsubscribe := context.AfterFunc(r.caller.ChannelLifetime.Context(), expire)
	r.retire = func() { timer.Stop("worker lifecycle review"); unsubscribe() }
	s.pending = r
}

func (svc *Service) lifecycleOwner(c channel.Caller) bool {
	return c.IsLiveDirectAccount() && c.InitiatingWorkerID == "" && c.Allows(v1.Scope_SCOPE_WORKER_ADMIN) && callerIsWorkerOwner(svc, c.UserID) && svc.WorkerID != "" && !svc.WorkerControl.EphemeralSetup && !svc.shuttingDown.Load()
}

func (svc *Service) reviewableLifecycleActions(c channel.Caller) []v1.WorkerLifecycleAction {
	if !svc.lifecycleOwner(c) {
		return nil
	}
	var actions []v1.WorkerLifecycleAction
	for _, action := range []v1.WorkerLifecycleAction{restartWorker, stopWorker, refreshWorker} {
		if svc.canReviewWorker(action) {
			actions = append(actions, action)
		}
	}
	return actions
}

func (svc *Service) canReviewWorker(action v1.WorkerLifecycleAction) bool {
	control := svc.WorkerControl
	if control.AttemptID == "" {
		return false
	}
	switch control.LaunchKind {
	case v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP:
		return action == stopWorker
	case v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH:
		return control.SshManaged && (action == stopWorker || action == restartWorker || action == refreshWorker)
	case v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_CONTAINER:
		if action != restartWorker {
			return false
		}
	case v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_LOGIN, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_BOOT, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND:
		if action != restartWorker && action != stopWorker {
			return false
		}
	default:
		return false
	}
	return !control.SshManaged && control.Prepare != nil && control.RequestStop != nil
}

// beginLocked serializes inspection and admission. A disconnect cancels
// preparation, but cannot withdraw an operation that already committed.
func (s *workerLifecycleState) beginLocked(ctx context.Context, c channel.Caller) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ChannelLifetime.Context(), cancel)
	s.cancel = cancel
	return ctx, func() {
		stop()
		cancel()
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}
}

func (svc *Service) handleReviewWorkerLifecycle(ctx context.Context, c channel.Caller, req *v1.ReviewWorkerLifecycleRequest, w channel.ResponseWriter) {
	if !svc.lifecycleOwner(c) {
		sendPermissionDenied(w, "only the connected Worker owner can review shutdown")
		return
	}
	if req.AttemptId == "" || req.Action < restartWorker || req.Action > refreshWorker || (req.Action == refreshWorker) != (req.StageId != "") || req.StageId != "" && !lifecycleID.MatchString(req.StageId) {
		sendInvalidArgument(w, "invalid Worker review request")
		return
	}
	response, err := svc.reviewWorker(ctx, c, req, w.MaxPayloadBudget())
	if err != nil {
		sendStatusError(w, err)
		return
	}
	sendProtoResponse(w, response)
}

// reviewWorker inspects the affected work and stores a review of it. It needs no ResponseWriter, because the
// inspection must end before the caller replies: a client can confirm the review, or ask for a new one, as soon as
// it gets the reply, and the Worker refuses both while an inspection is in progress.
func (svc *Service) reviewWorker(ctx context.Context, c channel.Caller, req *v1.ReviewWorkerLifecycleRequest, payloadLimit int) (*v1.ReviewWorkerLifecycleResponse, error) {
	s := &svc.workerLifecycle
	s.mu.Lock()
	if s.admitted || s.cancel != nil || req.AttemptId != svc.WorkerControl.AttemptID || !svc.canReviewWorker(req.Action) {
		s.mu.Unlock()
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: "this Worker cannot perform the requested operation"}
	}
	ctx, finish := s.beginLocked(ctx, c)
	s.mu.Unlock()
	defer finish()
	read, cancel := svc.clockTimeout(ctx, svc.agentAPITimeout(), "inspect Worker lifecycle")
	defer cancel()
	impact, err := svc.inspectWorkerImpact(read)
	if err != nil || read.Err() != nil {
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: "could not verify all affected work"}
	}
	id, err := lifecycle.NewAttemptID()
	if err != nil {
		return nil, &rpcStatusError{code: codes.Internal, message: "cannot create a Worker review", cause: err}
	}
	op, err := lifecycle.NewAttemptID()
	if err != nil {
		return nil, &rpcStatusError{code: codes.Internal, message: "cannot identify the Worker operation", cause: err}
	}
	r := &workerReview{id: id, operation: op, worker: svc.WorkerID, attempt: req.AttemptId, kind: svc.WorkerControl.LaunchKind, caller: c, action: req.Action, stage: req.StageId, impact: impact}
	response := &v1.ReviewWorkerLifecycleResponse{ReviewId: id, OperationId: op, AttemptId: r.attempt, ValidForSeconds: uint32(reviewLifetime / time.Second), Tabs: impact.tabs, BridgeCount: uint32(len(impact.bridges))}
	if payloadLimit > 0 && proto.Size(response) > payloadLimit {
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: "the complete impact exceeds the channel limit"}
	}
	s.mu.Lock()
	if !svc.lifecycleOwner(c) || read.Err() != nil || r.worker != svc.WorkerID || r.attempt != svc.WorkerControl.AttemptID {
		s.mu.Unlock()
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: "the Worker changed during review"}
	}
	r.expires = svc.Clock.Now().Add(reviewLifetime)
	s.store(svc, r)
	s.mu.Unlock()
	return response, nil
}

func (svc *Service) handleApplyWorkerLifecycle(ctx context.Context, c channel.Caller, req *v1.ApplyWorkerLifecycleRequest, w channel.ResponseWriter) {
	if !svc.lifecycleOwner(c) {
		sendPermissionDenied(w, "only the connected Worker owner can confirm shutdown")
		return
	}
	if !lifecycleID.MatchString(req.ReviewId) {
		sendInvalidArgument(w, "invalid Worker review ID")
		return
	}
	_, outcome := svc.applyWorkerReview(ctx, &c, req.ReviewId, "", 0, nil)
	if outcome == lifecycleAccepted {
		defer svc.WorkerControl.RequestStop()
	}
	sendWorkerLifecycleOutcome(w, outcome)
}

// AdmitWorkerLifecycle is reachable only through the launch owner's local
// verifier. The short admission callback must not perform I/O or join a Worker.
func (svc *Service) AdmitWorkerLifecycle(ctx context.Context, reviewID, stageID string, action v1.WorkerLifecycleAction, admit func() error) (string, error) {
	if admit == nil {
		return "", errors.New("missing local Worker admission")
	}
	id, outcome := svc.applyWorkerReview(ctx, nil, reviewID, stageID, action, admit)
	if outcome != lifecycleAccepted {
		return "", errors.New("the Worker review is no longer valid")
	}
	return id, nil
}

func (svc *Service) applyWorkerReview(ctx context.Context, direct *channel.Caller, id, stage string, action v1.WorkerLifecycleAction, admit func() error) (string, v1.WorkerLifecycleOutcome) {
	s := &svc.workerLifecycle
	s.mu.Lock()
	if s.admitted || s.cancel != nil {
		s.mu.Unlock()
		return "", lifecycleBusy
	}
	r := s.pending
	if r == nil || r.id != id || !svc.lifecycleOwner(r.caller) || !svc.Clock.Now().Before(r.expires) {
		s.mu.Unlock()
		return "", lifecycleStale
	}
	local := r.kind == v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP || r.kind == v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH
	if local != (direct == nil) || local && (r.action != action || r.stage != stage) || direct != nil && (direct.ChannelLifetime != r.caller.ChannelLifetime || !direct.UserID.MatchesUser(r.caller.UserID)) {
		s.mu.Unlock()
		return "", lifecycleStale
	}
	s.clearLocked()
	ctx, finish := s.beginLocked(ctx, r.caller)
	s.mu.Unlock()
	defer finish()
	ctx, cancel := svc.clockTimeout(ctx, r.expires.Sub(svc.Clock.Now()), "apply Worker lifecycle")
	defer cancel()
	var reservation *lifecycle.WorkerReservation
	if direct != nil {
		var err error
		reservation, err = svc.WorkerControl.Prepare(ctx, r.action, r.operation)
		if errors.Is(err, lifecycle.ErrOperationInUse) {
			return "", lifecycleBusy
		}
		if err != nil || reservation == nil {
			return "", lifecycleUnavailable
		}
		defer func() {
			if reservation != nil {
				_ = reservation.Abort()
			}
		}()
	}
	impact, err := svc.inspectWorkerImpact(ctx)
	if err != nil || !r.impact.equal(impact) || !svc.commitWorkerReview(ctx, r, admit) {
		return "", lifecycleStale
	}
	if reservation != nil {
		commit := reservation.Commit
		reservation = nil
		if err := commit(); err != nil {
			if errors.Is(err, lifecycle.ErrWorkerCommitRefused) {
				s.mu.Lock()
				s.admitted = false
				s.mu.Unlock()
				return "", lifecycleUnavailable
			}
			return "", lifecycleUnconfirmed
		}
	}
	return r.operation, lifecycleAccepted
}

func (svc *Service) commitWorkerReview(ctx context.Context, r *workerReview, admit func() error) bool {
	svc.ownerChangeMu.Lock()
	defer svc.ownerChangeMu.Unlock()
	svc.lifecycleMu.Lock()
	defer svc.lifecycleMu.Unlock()
	s := &svc.workerLifecycle
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.admitted || !svc.lifecycleOwner(r.caller) || !svc.Clock.Now().Before(r.expires) || r.worker != svc.WorkerID || r.kind != svc.WorkerControl.LaunchKind || r.attempt != svc.WorkerControl.AttemptID || !svc.canReviewWorker(r.action) {
		return false
	}
	if admit != nil && admit() != nil {
		return false
	}
	s.admitted = true
	return true
}
