package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

var errResumeChanged = errors.New("the selected session changed. Check the session before restarting")

func (svc *Service) checkRestartFile(row db.Agent, handle string) error {
	id, file, err := svc.Agents.Registry().Plugin(row.AgentProvider).ResumeFileIdentity(handle)
	if err != nil {
		return err
	}
	if !file {
		return nil
	}
	expected := row.AgentSessionID
	if expected == "" {
		expected = row.SelectedFileSessionID
	}
	if expected == "" || expected == handle || expected != id {
		return errResumeChanged
	}
	return nil
}

// claimFailedResume also checks pending claims retained by an earlier restart.
// The caller verifies any file before taking the transcript lock.
func (svc *Service) claimFailedResume(ctx context.Context, row db.Agent) error {
	handle := row.FailedResumeHandle
	if handle == "" {
		handle = row.PendingResumeSessionID
	}
	if handle == "" {
		return errResumeChanged
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if err := svc.checkResumeOwnership(ctx, q, row.AgentProvider, row.ID, handle, row.SelectedFileSessionID); err != nil {
		return err
	}
	for _, key := range resumeKeys(handle, row.SelectedFileSessionID) {
		newer, err := q.HasNewerSessionOwner(ctx, db.HasNewerSessionOwnerParams{SourceID: row.ID, Handle: key})
		if err != nil {
			return err
		}
		if newer {
			return errResumeChanged
		}
	}
	if row.FailedResumeHandle != "" {
		n, err := q.ClaimFailedAgentResume(ctx, db.ClaimFailedAgentResumeParams{ID: row.ID, Handle: handle, SelectedFileSessionID: row.SelectedFileSessionID})
		if sqlitedb.IsUniqueConstraint(err) {
			return errNativeSessionAlreadyOpen
		}
		if err != nil {
			return err
		}
		if n != 1 {
			return errResumeChanged
		}
	}
	return tx.Commit()
}

func (svc *Service) checkRestartMutation(agentID string) error {
	_, err := svc.admitRestartMutation(agentID, changeSettings)
	return err
}

type restartMutation uint8

const (
	changeSettings restartMutation = iota
	changePermission
	interruptProcess
)

// The caller holds the lifecycle lock through admission.
func (svc *Service) admitRestartMutation(agentID string, mutation restartMutation) (agent.StopTarget, error) {
	capture := svc.Agents.RestartTarget
	if mutation == changePermission {
		capture = svc.Agents.PermissionTarget
	}
	target, stopped, err := capture(agentID)
	if err != nil {
		return agent.StopTarget{}, err
	}
	if mutation != interruptProcess && !stopped && !target.SettingsReady() {
		return agent.StopTarget{}, errors.New("send a message to verify the saved session before changing settings")
	}
	if snap, ok := svc.AgentStartup.readSnapshot(agentID); ok && snap.manualRestart {
		return agent.StopTarget{}, errors.New("the agent is restarting. Wait for startup to finish")
	}
	return target, nil
}

// A settings update releases lifecycle ownership between the optimistic
// write and live application. Cover that interval without serializing edits.
func (svc *Service) trackSettingsUpdate(agentID string) func() {
	svc.lifecycleMu.Lock()
	if svc.settingsUpdates == nil {
		svc.settingsUpdates = make(map[string]int)
	}
	svc.settingsUpdates[agentID]++
	svc.lifecycleMu.Unlock()
	return func() {
		svc.lifecycleMu.Lock()
		defer svc.lifecycleMu.Unlock()
		svc.settingsUpdates[agentID]--
		if svc.settingsUpdates[agentID] == 0 {
			delete(svc.settingsUpdates, agentID)
		}
	}
}

func (svc *Service) settingsUpdatePending(agentID string) bool {
	svc.lifecycleMu.Lock()
	defer svc.lifecycleMu.Unlock()
	return svc.settingsUpdates[agentID] != 0
}

func (svc *Service) supportsAgentRestart(a *db.Agent) bool {
	registration, known := svc.Agents.Registry().Registration(a.AgentProvider)
	return !a.ParentAgentID.Valid && known && registration.SharedGateway == nil
}

type restartRegistration struct {
	owner    userid.UserID
	workerID string
}

func (r restartRegistration) verify(svc *Service) error {
	if r.workerID == "" || r.workerID != svc.WorkerID || !callerIsWorkerOwner(svc, r.owner) {
		return errAgentNotHosted
	}
	return nil
}

// A restart can still be settling its queues after the Hub changes the
// Worker owner. Never publish the previous registration's state to its successor.
func (svc *Service) agentPublicationOwner(id string) userid.UserID {
	value, ok := svc.restartOwners.Load(id)
	if !ok {
		return svc.RegisteredBy()
	}
	registration := value.(restartRegistration)
	if registration.verify(svc) != nil {
		return userid.UserID{}
	}
	return registration.owner
}

func (svc *Service) requireCommittedAgentCreation(ctx context.Context, id string) error {
	registration := restartRegistration{svc.RegisteredBy(), svc.WorkerID}
	if registration.owner.IsZero() || registration.workerID == "" {
		return inputqueue.ErrConflict
	}
	return svc.requireCommittedAgentCreationForRegistration(ctx, id, registration)
}

func (svc *Service) requireCommittedAgentCreationForRegistration(ctx context.Context, id string, registration restartRegistration) error {
	key := db.GetTabCreationParams{UserID: registration.owner.String(), WorkerID: registration.workerID, TabID: id}
	row, err := svc.readTabCreationIdentity(ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if row.State != creationCommitted || row.TeardownPending || row.TabType != int64(leapmuxv1.TabType_TAB_TYPE_AGENT) {
		return fmt.Errorf("%w: the agent tab has no committed creation", inputqueue.ErrConflict)
	}
	svc.creations.mu.Lock()
	active := svc.creations.flights[creationKey{owner: key.UserID, tabID: id}] != nil
	svc.creations.mu.Unlock()
	if active || svc.AgentStartup.hasUnfinishedClaim(id) {
		return fmt.Errorf("%w: the agent is starting", inputqueue.ErrConflict)
	}
	return nil
}

func (svc *Service) restartRoot(ctx context.Context, id string, registration restartRegistration) (db.Agent, error) {
	if err := registration.verify(svc); err != nil {
		return db.Agent{}, err
	}
	row, err := svc.readOpenAgentForLaunch(id)
	if err != nil {
		return row, err
	}
	if !svc.supportsAgentRestart(&row) {
		return row, fmt.Errorf("%w: this tab has no independent process", inputqueue.ErrConflict)
	}
	if err = svc.requireCommittedAgentCreationForRegistration(ctx, id, registration); err != nil {
		return row, err
	}
	if err = svc.requireRestartHosting(ctx, id, registration); err != nil {
		return row, err
	}
	svc.lifecycleMu.Lock()
	_, pending := svc.nativeTurnRestarts[id]
	svc.lifecycleMu.Unlock()
	if svc.shuttingDown.Load() || pending || svc.settingsUpdatePending(id) {
		return row, fmt.Errorf("%w: the agent is changing", inputqueue.ErrConflict)
	}
	return row, ctx.Err()
}

func (svc *Service) requireRestartHosting(ctx context.Context, id string, registration restartRegistration) error {
	ctx, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	defer cancel()
	allowed, err := svc.hostedAgentForRegistration(ctx, id, registration.owner, registration.workerID)
	if err != nil {
		return err
	}
	if !allowed {
		return errAgentNotHosted
	}
	return registration.verify(svc)
}

func sameRestartSession(a, b db.Agent) bool {
	return a.AgentProvider == b.AgentProvider && a.ID == b.ID && a.ParentAgentID == b.ParentAgentID && a.AgentSessionID == b.AgentSessionID &&
		a.PendingResumeSessionID == b.PendingResumeSessionID && a.SelectedFileSessionID == b.SelectedFileSessionID && a.FailedResumeHandle == b.FailedResumeHandle &&
		a.PendingForkHandle == b.PendingForkHandle && a.PendingForkSeq == b.PendingForkSeq && a.ForkedFromAgentID == b.ForkedFromAgentID
}

func (o *restartObservation) currentRuntime() bool {
	s := o.sink
	return s.agentProvider == o.row.AgentProvider && s.outputGeneration == o.snapshot.OutputGeneration &&
		s.registeredCurrent() && !s.processOutputRetired.Load() && s.ownsControlPublisher() && o.target.IsCurrent()
}

// The caller retains lifecycle ownership through the observation. Only final
// admission passes a commit function. It runs after the activity locks release.
func (svc *Service) observeRestart(ctx context.Context, row db.Agent, approval *leapmuxv1.AgentRestartConfirmation, commit func(*restartObservation) error) (*restartObservation, error) {
	id := row.ID
	target, stopped, err := svc.Agents.RestartTarget(id)
	if err != nil {
		return nil, errRestartActivity
	}
	h := svc.Output
	facts := &leapmuxv1.AgentRestartConfirmation{AgentId: id, AgentProvider: row.AgentProvider, Stopped: stopped, ProcessInstanceId: target.InstanceID(), AgentSessionId: row.AgentSessionID, OutputGeneration: h.currentOutputGeneration(id)}
	o := &restartObservation{row: row, target: target, snapshot: facts}
	var sample restartActivitySample
	if !stopped {
		current, exists := h.rootSinks.Load(id)
		if !exists || facts.OutputGeneration <= 0 {
			return nil, errRestartActivity
		}
		o.sink = current.(*agentOutputSink)
		o.session = o.sink.currentMessageSessionFact()
		facts.SessionLifetimeId = o.session.lifetime.id
		sample, err = h.sampleRestartActivity(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	mutation := h.transcriptMutationMutex(id)
	mutation.Lock()
	defer mutation.Unlock()
	latest, err := svc.readOpenAgentForLaunch(id)
	if err != nil {
		return nil, err
	}
	generation := h.currentOutputGeneration(id)
	if !sameRestartSession(row, latest) || row.ResumeHandle != latest.ResumeHandle || facts.OutputGeneration != generation {
		if approval != nil && (approval.AgentId != latest.ID || approval.AgentProvider != latest.AgentProvider ||
			approval.AgentSessionId != latest.AgentSessionID || approval.OutputGeneration != generation) {
			return nil, staleRestartApproval()
		}
		return nil, errRestartActivity
	}
	o.row = latest
	if stopped {
		if svc.Agents.HasAgent(id) {
			return nil, errRestartActivity
		}
	} else {
		s := o.sink
		if !o.currentRuntime() {
			return nil, errRestartActivity
		}
		session := s.currentMessageSessionFact()
		if session.id != latest.AgentSessionID {
			return nil, errRestartActivity
		}
		if !session.sameLifetime(o.session) {
			if approval != nil && approval.SessionLifetimeId != session.lifetime.id {
				return nil, staleRestartApproval()
			}
			return nil, errRestartActivity
		}
		queueTurnActive, err := svc.InputQueue.RestartTurnActive(ctx, id)
		if err != nil {
			return nil, err
		}
		if err = h.restartActivity(o, sample, queueTurnActive, func() bool { return h.hasOpenRootSpans(id) }); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if !stopped && !o.currentRuntime() {
		return nil, errRestartActivity
	}
	if commit != nil {
		if err = commit(o); err != nil {
			return nil, err
		}
	}
	return o, nil
}

func (svc *Service) inspectAgentRestart(ctx context.Context, id string) (*leapmuxv1.InspectAgentRestartResponse, error) {
	return svc.inspectAgentRestartForRegistration(ctx, id, restartRegistration{svc.RegisteredBy(), svc.WorkerID})
}

func (svc *Service) inspectAgentRestartForRegistration(ctx context.Context, id string, registration restartRegistration) (*leapmuxv1.InspectAgentRestartResponse, error) {
	unlock, ok := svc.Agents.TryLockAgent(id)
	if !ok {
		return nil, errRestartActivity
	}
	defer unlock()
	row, err := svc.restartRoot(ctx, id, registration)
	if err != nil {
		return nil, err
	}
	o, err := svc.observeRestart(ctx, row, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := registration.verify(svc); err != nil {
		return nil, err
	}
	return &leapmuxv1.InspectAgentRestartResponse{Snapshot: o.snapshot, Title: o.row.Title}, nil
}

func sendRestartError(sender channel.ResponseWriter, err error) {
	if sendReplacementError(sender, err) {
		return
	}
	if status, ok := errors.AsType[*rpcStatusError](err); ok {
		sendStatusError(sender, status)
		return
	}
	switch {
	case errors.Is(err, errAgentNotHosted), errors.Is(err, inputqueue.ErrManagerStopped), errors.Is(err, errRestartActivity), errors.Is(err, inputqueue.ErrConflict), errors.Is(err, inputqueue.ErrPlannedRestart), isLaunchInterruptedError(err), errors.Is(err, errNativeSessionAlreadyOpen), errors.Is(err, errResumeChanged):
		sendFailedPrecondition(sender, err.Error())
	default:
		slog.Error("agent restart failed", "error", err)
		sendInternalError(sender, "the Worker could not check the agent")
	}
}

func (svc *Service) handleInspectAgentRestart(ctx context.Context, caller channel.Caller, r *leapmuxv1.InspectAgentRestartRequest, sender channel.ResponseWriter) {
	reply, err := svc.inspectAgentRestartForRegistration(ctx, r.AgentId, restartRegistration{caller.UserID, svc.WorkerID})
	if err != nil {
		sendRestartError(sender, err)
		return
	}
	sendProtoResponse(sender, reply)
}

func (svc *Service) setRestartError(id, message string) error {
	n, err := svc.Queries.SetAgentRestartError(bgCtx(), db.SetAgentRestartErrorParams{ID: id, StartupError: message})
	if err != nil {
		return err
	}
	if n != 1 {
		if _, err = svc.readOpenAgentForLaunch(id); err != nil {
			return err
		}
		return errRestartActivity
	}
	return nil
}

// replacementStoreFault retains the underlying error for Worker diagnostics.
type replacementStoreFault struct {
	message string
	cause   error
}

func (e *replacementStoreFault) Error() string { return e.cause.Error() }
func (e *replacementStoreFault) Unwrap() error { return e.cause }

func restartStoreFailure(message string, err error) error {
	if err == nil || isLaunchInterruptedError(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &replacementStoreFault{message, err}
}

func replacementDiagnostic(err error) string {
	if fault, ok := errors.AsType[*replacementStoreFault](err); ok {
		return fault.message
	}
	return err.Error()
}

type replacementError struct {
	reason leapmuxv1.RpcErrorReason
	cause  error
}

func (e *replacementError) Error() string { return e.cause.Error() }
func (e *replacementError) Unwrap() error { return e.cause }

func sendReplacementError(sender channel.ResponseWriter, err error) bool {
	var failure *replacementError
	if !errors.As(err, &failure) {
		return false
	}
	code := codes.FailedPrecondition
	if _, ok := errors.AsType[*replacementStoreFault](err); ok {
		code = codes.Internal
		slog.Error("agent replacement storage failed", "error", err)
	}
	_ = sender.SendErrorWithDetails(int32(code), replacementDiagnostic(err), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, failure.reason)
	return true
}

func (svc *Service) handleRestartAgent(ctx context.Context, caller channel.Caller, r *leapmuxv1.RestartAgentRequest, sender channel.ResponseWriter) {
	if caller.SourceTabID != "" && caller.SourceTabID == r.AgentId && !r.AllowSelf {
		sendFailedPrecondition(sender, "restarting the calling agent requires --allow-self")
		return
	}
	if a := r.Approval; a != nil && !validRestartApproval(a) {
		sendInvalidArgument(sender, "the restart approval is incomplete or inconsistent")
		return
	}
	// While an old program of the run stops, a new one could not start beside it.
	if err := svc.awaitStopOfRun(ctx, r.AgentId); err != nil {
		sendRestartError(sender, err)
		return
	}
	reply, err := svc.restartAgentForRegistration(ctx, r, restartRegistration{caller.UserID, svc.WorkerID}, func() error {
		return svc.continueRunForRestart(bgCtx(), caller, r.AgentId)
	})
	if err != nil {
		sendRestartError(sender, err)
		return
	}
	sendProtoResponse(sender, reply)
}

func validRestartApproval(a *leapmuxv1.AgentRestartConfirmation) bool {
	if a.AgentId == "" || !inputRecoveryProviderValid(a.AgentProvider) {
		return false
	}
	if a.Stopped {
		return a.ProcessInstanceId == "" && a.SessionLifetimeId == "" && a.OutputGeneration >= 0 && a.TurnSequence == 0 && !a.TurnActive && !a.OtherWork && !a.BackgroundWork && !a.PromptPending
	}
	return a.ProcessInstanceId != "" && a.SessionLifetimeId != "" && a.OutputGeneration > 0
}

func staleRestartApproval() error {
	return &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, errRestartActivity}
}

func (o *restartObservation) checkApproval(approval *leapmuxv1.AgentRestartConfirmation) (*leapmuxv1.RestartAgentResponse, error) {
	if approval != nil {
		if !proto.Equal(approval, o.snapshot) {
			return nil, staleRestartApproval()
		}
	} else if o.busy() {
		return &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: o.snapshot}}, nil
	}
	return nil, nil
}

type restartQueue struct {
	id, key string
	guard   *inputqueue.InputRecoveryRestart
	ready   bool
}

type manualRestart struct {
	svc              *Service
	registration     restartRegistration
	original         *restartObservation
	claim            *startupEntry
	ctx              context.Context
	cancel           context.CancelFunc
	queues           []*restartQueue
	held             map[string]bool
	replacement      agent.StopTarget
	sink             *agentOutputSink
	stopped, settled bool
	priorFailure     string
}

const (
	pauseStopped = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
	pauseLogin   = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY
)

func (svc *Service) restartQueueSnapshot(ctx context.Context, id, root string, rejectGuard bool) (inputqueue.RestartState, error) {
	if id != root {
		if err := svc.InputQueue.SettleUnsentChild(ctx, id); err != nil {
			return inputqueue.RestartState{}, err
		}
	}
	snapshot, err := svc.InputQueue.RestartSnapshot(ctx, id, rejectGuard)
	if err != nil {
		return snapshot, err
	}
	if snapshot.Dispatching {
		return snapshot, fmt.Errorf("%w: an input is being delivered", inputqueue.ErrConflict)
	}
	return snapshot, nil
}

func (op *manualRestart) holdRestartQueues(ctx context.Context, acquire bool) error {
	root := op.original.row.ID
	svc := op.svc
	ids, err := svc.Queries.ListAgentTreeIDs(ctx, root)
	if err != nil {
		return err
	}
	slices.Sort(ids)
	for _, id := range ids {
		snapshot, err := svc.restartQueueSnapshot(ctx, id, root, !op.held[id])
		if err != nil {
			return err
		}
		if !acquire || op.held[id] {
			continue
		}
		if id != root && !snapshot.HasItems && !snapshot.ActiveTurn && snapshot.PauseReason != pauseStopped && snapshot.PauseReason != pauseLogin {
			continue
		}
		if err = op.holdQueue(ctx, id, false); err != nil {
			return err
		}
	}
	return nil
}

func (op *manualRestart) holdQueue(ctx context.Context, id string, late bool) error {
	svc := op.svc
	root := op.original.row.ID
	q := &restartQueue{id: id}
	if id != root {
		route, err := svc.queueChildRouteRow(id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if route.OwnerAgentID == root && route.ChildAgentID == id {
			q.key = route.RowKey
		}
		svc.restartOwners.Store(id, op.registration)
		defer func() {
			if !op.held[id] {
				svc.restartOwners.Delete(id)
			}
		}()
	}
	var err error
	if late {
		q.guard, err = svc.InputQueue.BeginLateChildRestart(ctx, id)
	} else {
		q.guard, err = svc.InputQueue.BeginManualRestart(ctx, id)
	}
	if err != nil {
		return err
	}
	op.held[id] = true
	op.queues = append(op.queues, q)
	if late {
		if err = q.guard.WaitForRestartDispatch(ctx); err != nil {
			return err
		}
		_, err = svc.restartQueueSnapshot(ctx, id, root, false)
	}
	return err
}

func (op *manualRestart) releaseQueues(reason leapmuxv1.AgentInputQueuePauseReason, replacementReady bool) ([]string, error) {
	var paused []string
	var result error
	for _, q := range slices.Backward(op.queues) {
		child := q.id != op.original.row.ID
		queueReason := reason
		if child && op.stopped && (!replacementReady || !q.ready) {
			queueReason = pauseStopped
		}
		result = errors.Join(result, q.guard.FinishInputRecovery(bgCtx(), op.stopped, queueReason))
		if child && replacementReady && !q.ready {
			s, err := op.svc.InputQueue.Snapshot(bgCtx(), q.id)
			result = errors.Join(result, err)
			if s.PauseReason == pauseStopped && len(s.Items) > 0 {
				paused = append(paused, q.id)
			}
		}
	}
	op.queues = nil
	slices.Sort(paused)
	return paused, result
}

func (op *manualRestart) admitRestartSession(ctx context.Context, current *restartObservation) error {
	row := current.row
	if op.ctx.Err() != nil || op.svc.shuttingDown.Load() {
		return errWorkerShuttingDown
	}
	if !sameRestartSession(row, op.original.row) || !current.snapshot.Stopped && (!current.target.IsCurrent() || !current.session.sameLifetime(op.original.session)) {
		return errResumeChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if row.PendingForkHandle != "" {
		if row.ForkedFromAgentID == "" || storedResumeHandle(row) != "" || row.FailedResumeHandle != "" {
			return errResumeChanged
		}
	} else if row.AgentSessionID != "" {
		n, err := op.svc.Queries.MarkAgentRestartResume(ctx, db.MarkAgentRestartResumeParams{ID: row.ID, SessionID: row.AgentSessionID})
		if err != nil {
			return err
		}
		if n != 1 {
			return errResumeChanged
		}
	} else if row.PendingResumeSessionID != "" || row.FailedResumeHandle != "" {
		if err := op.svc.claimFailedResume(ctx, row); err != nil {
			return err
		}
		if row.FailedResumeHandle != "" {
			row.PendingResumeSessionID, row.FailedResumeHandle = row.FailedResumeHandle, ""
		}
	}
	current.row = row
	op.original = current
	return nil
}

func (svc *Service) restartAgent(ctx context.Context, r *leapmuxv1.RestartAgentRequest) (*leapmuxv1.RestartAgentResponse, error) {
	return svc.restartAgentForRegistration(ctx, r, restartRegistration{svc.RegisteredBy(), svc.WorkerID}, func() error { return nil })
}

// restartAgentForRegistration calls continueRun after every check passed, and before it stops the old program.
// An error of it ends the restart, and nothing changed.
func (svc *Service) restartAgentForRegistration(ctx context.Context, r *leapmuxv1.RestartAgentRequest, registration restartRegistration, continueRun func() error) (reply *leapmuxv1.RestartAgentResponse, err error) {
	id := r.AgentId
	unlock, ok := svc.Agents.TryLockAgent(id)
	if !ok {
		return nil, errRestartActivity
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	row, err := svc.restartRoot(ctx, id, registration)
	if err != nil {
		return nil, err
	}
	finish, err := svc.admitAgentMutation(ctx, row)
	if err != nil {
		return nil, err
	}
	defer finish()
	original, err := svc.observeRestart(ctx, row, r.Approval, nil)
	if err != nil {
		return nil, err
	}
	op := &manualRestart{svc: svc, registration: registration, original: original, held: make(map[string]bool), priorFailure: row.StartupError}
	if err = op.holdRestartQueues(ctx, false); err != nil {
		return nil, err
	}
	if err = registration.verify(svc); err != nil {
		return nil, err
	}
	if reply, err = original.checkApproval(r.Approval); reply != nil || err != nil {
		return reply, err
	}
	roots, err := storedAgentDirectories(row)
	if err == nil && roots.ScratchID == "" {
		err = svc.verifyAgentDirectories(ctx, roots)
	}
	var guards *directoryGuards
	defer func() { guards.close() }()
	if err == nil {
		guards, err = svc.guardSavedAgentDestination(ctx, registration.owner, row)
	}
	if err == nil {
		err = svc.checkRestartFile(row, cmp.Or(storedResumeHandle(row), row.FailedResumeHandle))
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", inputqueue.ErrConflict, err)
	}
	if previous, ok := svc.AgentStartup.readSnapshot(id); ok {
		op.priorFailure = cmp.Or(previous.startupError, op.priorFailure)
	}
	op.ctx, op.cancel = context.WithCancel(bgCtx())
	op.claim = svc.AgentStartup.beginManualRestart(id, op.cancel)
	if op.claim == nil {
		op.cancel()
		return nil, errRestartActivity
	}
	op.claim.destinationGuards = guards
	guards = nil
	svc.restartOwners.Store(id, registration)
	defer func() {
		for child := range op.held {
			if child != id {
				svc.restartOwners.Delete(child)
			}
		}
		svc.restartOwners.Delete(id)
	}()
	defer svc.AgentStartup.finishEntry(op.claim)
	defer func() {
		if !op.settled {
			if unlock == nil {
				unlock = svc.Agents.LockAgent(id)
			}
			op.cancel()
			err = op.rollback(err)
		}
	}()
	if original.sink != nil {
		original.sink.holdRestartStatus(true)
	}
	if err = op.holdRestartQueues(ctx, true); err != nil {
		return nil, err
	}
	if err = op.holdRestartQueues(ctx, false); err != nil {
		return nil, err
	}
	if err = svc.requireRestartHosting(ctx, id, registration); err != nil {
		return nil, err
	}
	var challenge *leapmuxv1.RestartAgentResponse
	_, err = svc.observeRestart(ctx, row, r.Approval, func(current *restartObservation) error {
		svc.ownerChangeMu.Lock()
		defer svc.ownerChangeMu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := registration.verify(svc); err != nil {
			return err
		}
		var approvalErr error
		challenge, approvalErr = current.checkApproval(r.Approval)
		if challenge != nil || approvalErr != nil {
			return approvalErr
		}
		if original.snapshot.ProcessInstanceId != current.snapshot.ProcessInstanceId || original.snapshot.OutputGeneration != current.snapshot.OutputGeneration {
			return errRestartActivity
		}
		return op.admitRestartSession(ctx, current)
	})
	if err != nil || challenge != nil {
		return challenge, err
	}
	if err = continueRun(); err != nil {
		return nil, err
	}
	label := agentStartupLabel("Restarting", row.AgentProvider)
	svc.AgentStartup.setMessage(id, label)
	svc.broadcastAgentStarting(&row, label, nil, nil)
	if err = op.claim.destinationGuards.verify(); err != nil {
		return nil, err
	}
	if !original.snapshot.Stopped {
		svc.Agents.StopAndWaitAgent(id)
	}
	op.stopped = true
	row, err = op.launch()
	if err != nil {
		return nil, err
	}
	// Preparation and child route observations can call back into the Worker.
	unlock()
	unlock = nil
	reply, unlock, err = op.finishManualRestart(row.ID)
	return reply, err
}

func (op *manualRestart) launch() (db.Agent, error) {
	svc := op.svc
	old := op.original
	id := old.row.ID
	lock := svc.Output.transcriptMutationMutex(id)
	lock.RLock()
	row, err := svc.readAgentForStart(id)
	same := sameRestartSession(old.row, row) && (old.sink == nil || old.sink.currentMessageSessionFact().sameLifetime(old.session))
	lock.RUnlock()
	if err != nil {
		return row, restartStoreFailure("the Worker could not read the agent for replacement", err)
	}
	if !same {
		return row, errResumeChanged
	}
	if err = svc.checkRestartFile(row, storedResumeHandle(row)); err != nil {
		return row, err
	}
	opts, release, err := svc.storedLaunchOptions(row, resumeStoredSession.sessionID(svc, row), nil)
	if err != nil {
		return row, err
	}
	if release != nil {
		defer release()
	}
	opts.SkipGitExclude = true
	opts.ConfirmStartupPrompt = svc.relaunchStartupPromptConfirmer(id, op.claim)
	op.sink, err = svc.Output.newRootSink(id, row.AgentProvider, true)
	if err != nil {
		return row, restartStoreFailure("the Worker could not read the saved session", err)
	}
	if opts.Session.IsResume() {
		opts.ResumeOutput = svc.resumeDecision(op.ctx, op.cancel, op.sink, row)
	}
	launch := svc.guardedAgentLauncher(op.claim.destinationGuards, svc.agentLauncher())
	confirmed, _, err := svc.mintAndLaunchReportingStep(op.ctx, "restart", opts, agent.NewProviderServices(op.sink), launch, &op.registration)
	if err != nil {
		return row, err
	}
	op.replacement, err = svc.Agents.CaptureStopTarget(id)
	if err != nil {
		return row, err
	}
	current, err := svc.validateLaunchedAgent(id)
	if err != nil {
		return row, restartStoreFailure("the Worker could not read the agent after launch", err)
	}
	if opts.ResumeOutput != nil {
		admitted, _, proofErr := opts.ResumeOutput.Decision()
		if proofErr != nil {
			return current, proofErr
		}
		if opts.ResumeOutput.SettingsDeferred() {
			return current, nil
		}
		if !admitted {
			return current, agent.ErrResumeUnverified
		}
	}
	current, err = svc.persistConfirmedStartupSettings(id, row.AgentProvider, opts.Options, confirmed)
	if err != nil {
		return current, &replacementStoreFault{"the Worker could not save the replacement settings", err}
	}
	return current, nil
}

func (op *manualRestart) wakeChildren() error {
	id := op.original.row.ID
	ids, err := inputqueue.ListQueuedAgentIDsInTreeTx(bgCtx(), op.svc.DB, id)
	if err != nil {
		return err
	}
	for _, child := range ids {
		if child != id && !op.held[child] {
			op.svc.InputQueue.NotifyDependencyReady(child)
		}
	}
	return nil
}

// rollback restores the prior claim before stop. After stop the same
// cleanup records a retryable failure and keeps undelivered work paused.
func (op *manualRestart) rollback(cause error) error {
	svc := op.svc
	row := op.original.row
	id := row.ID
	queuesReleased := op.queues == nil
	if op.stopped {
		if op.replacement.IsCurrent() {
			svc.Agents.StopAndWaitAgent(id)
		}
		if !svc.Agents.HasAgent(id) {
			svc.agentCleanups.retire(id)
		}
	}
	_, queueErr := op.releaseQueues(pauseStopped, false)
	if interruption := op.interruption(cause); interruption != nil {
		svc.AgentStartup.succeed(id, op.claim)
		return errors.Join(interruption, queueErr)
	}
	if op.stopped {
		if queuesReleased && !svc.Agents.HasAgent(id) {
			// Queue settlement may have released dispatch before the replacement
			// exit became visible. Pause the queues again without replacing an
			// independent pause.
			for queueID := range op.held {
				_, err := svc.InputQueue.Pause(bgCtx(), queueID, pauseStopped)
				queueErr = errors.Join(queueErr, err)
			}
		}
		if cause == nil {
			cause = errors.New("the replacement did not complete")
		}
		if queueErr != nil {
			queueErr = &replacementStoreFault{"the Worker could not settle the agent input queue", queueErr}
		}
		failure := errors.Join(cause, queueErr)
		diagnostic := replacementDiagnostic(failure)
		saveErr := op.persistFailure(diagnostic)
		if interruption := op.interruption(saveErr); interruption != nil {
			svc.AgentStartup.succeed(id, op.claim)
			return errors.Join(interruption, queueErr)
		}
		if svc.AgentStartup.recordFailure(op.claim, diagnostic) {
			if op.registration.verify(svc) == nil {
				svc.broadcastAgentFailed(&row, diagnostic, nil)
			}
		} else if interruption := op.interruption(nil); interruption != nil {
			return errors.Join(interruption, queueErr)
		}
		if saveErr != nil {
			saveErr = &replacementStoreFault{"the Worker could not save the restart failure", saveErr}
		}
		return &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, errors.Join(saveErr, failure)}
	}
	if op.original.sink != nil {
		op.original.sink.holdRestartStatus(false)
	}
	if op.priorFailure != "" {
		if svc.AgentStartup.recordFailure(op.claim, op.priorFailure) && op.registration.verify(svc) == nil {
			svc.broadcastAgentFailed(&row, op.priorFailure, nil)
		}
	} else {
		svc.AgentStartup.succeed(id, op.claim)
		if op.registration.verify(svc) != nil {
			return errors.Join(cause, queueErr)
		}
		if svc.Agents.AgentAlive(id) {
			svc.broadcastAgentActive(&row, nil)
		} else {
			svc.broadcastAgentInactive(&row)
		}
	}
	return errors.Join(cause, queueErr, op.wakeChildren())
}

// The SQL write can wait behind another writer. Hold the lifecycle and
// claim locks only for the commit decision, so an interruption can win
// while the write is waiting without changing the previous diagnostic.
func (op *manualRestart) persistFailure(diagnostic string) error {
	svc := op.svc
	ctx := bgCtx()
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	n, err := svc.Queries.WithTx(tx).SetAgentRestartError(ctx, db.SetAgentRestartErrorParams{
		ID: op.claim.id, StartupError: diagnostic,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		if err := tx.Rollback(); err != nil {
			return err
		}
		if _, err := svc.readOpenAgentForLaunch(op.claim.id); err != nil {
			return err
		}
		return errRestartActivity
	}
	svc.lifecycleMu.Lock()
	defer svc.lifecycleMu.Unlock()
	startup := svc.AgentStartup
	startup.mu.Lock()
	defer startup.mu.Unlock()
	switch {
	case op.claim.closeRaced || startup.closeInProgress[op.claim.id] > 0:
		return errAgentClosedDuringLaunch
	case op.claim.archiveStopped:
		return errAgentArchivedDuringLaunch
	case op.claim.runEnded:
		return errRunMayNotStart
	case op.claim.shutdownStopped || startup.promptsClosed || svc.shuttingDown.Load():
		return errWorkerShuttingDown
	case startup.inflight[op.claim.id] != op.claim:
		return errRestartActivity
	}
	return tx.Commit()
}

func (op *manualRestart) interruption(cause error) error {
	if cause == nil {
		cause = context.Canceled
	}
	cause = op.svc.classifyHoldLaunchError(op.claim, cause)
	if isLaunchInterruptedError(cause) {
		return cause
	}
	if op.svc.shuttingDown.Load() {
		return errWorkerShuttingDown
	}
	return nil
}

func (op *manualRestart) requireCurrentReplacement() error {
	if interruption := op.interruption(nil); interruption != nil {
		return interruption
	}
	if err := op.registration.verify(op.svc); err != nil {
		return err
	}
	if op.ctx.Err() != nil {
		return op.ctx.Err()
	}
	if !op.replacement.IsCurrent() || !op.sink.registeredCurrent() {
		return errors.New("the replacement process exited or changed")
	}
	return nil
}

func (op *manualRestart) readCurrentReplacement() (db.Agent, error) {
	if err := op.requireCurrentReplacement(); err != nil {
		return db.Agent{}, err
	}
	current, err := op.svc.readOpenAgentForLaunch(op.original.row.ID)
	if err != nil {
		return db.Agent{}, restartStoreFailure("the Worker could not read the replacement", err)
	}
	return current, op.requireCurrentReplacement()
}

// On completion, return the held lifecycle lock so a failed replacement
// settles before a queue drain can admit a cold start.
func (op *manualRestart) finishManualRestart(id string) (*leapmuxv1.RestartAgentResponse, func(), error) {
	svc := op.svc
	// Readiness can wait for a native response until the process exits.
	// Shutdown waits for the queue guard before its general process stop.
	stopOnCancel := context.AfterFunc(op.ctx, func() {
		unlock := svc.Agents.LockAgent(id)
		defer unlock()
		if op.replacement.IsCurrent() {
			svc.Agents.StopAgent(id)
		}
	})
	defer stopOnCancel()
	var unlock func()
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	prepared, prepareErr := svc.prepareAgentInputProcessTarget(id)
	if prepared.InstanceID() != op.replacement.InstanceID() {
		return nil, nil, errRestartActivity
	}
	svc.publishReplacementTurn(id, prepared)
	for {
		for _, q := range op.queues {
			if q.id != id {
				q.ready = prepareErr == nil && prepared.ChildRouteReady(q.key)
			}
		}
		unlock = svc.Agents.LockAgent(id)
		missing, reply, err := func() ([]string, *leapmuxv1.RestartAgentResponse, error) {
			if _, err := op.readCurrentReplacement(); err != nil {
				return nil, nil, err
			}
			for _, q := range op.queues {
				if !q.ready {
					continue
				}
				route, err := svc.queueChildRouteRow(q.id)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, nil, err
				}
				q.ready = route.OwnerAgentID == id && route.RowKey == q.key && route.ChildAgentID == q.id
			}
			missing, err := op.releaseStartup()
			if err != nil || len(missing) > 0 {
				return missing, nil, err
			}

			var paused []string
			var queueErr error
			preparation := svc.finishPreparedReplacement(id, prepared, prepareErr, func(reason leapmuxv1.AgentInputQueuePauseReason) error {
				paused, queueErr = op.releaseQueues(reason, true)
				return queueErr
			})
			current, err := op.readCurrentReplacement()
			if err != nil {
				return nil, nil, err
			}
			active := svc.buildAgentActiveStatus(&current, nil)
			if err := op.requireCurrentReplacement(); err != nil {
				return nil, nil, err
			}
			op.settled = true
			op.sink.holdRestartStatus(false)
			svc.broadcastStatusChange(&current, active)
			_, refreshErr := svc.InputQueue.RefreshSnapshot(bgCtx(), id)
			if err = errors.Join(queueErr, refreshErr, op.wakeChildren()); err != nil {
				return nil, nil, &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, &replacementStoreFault{"the agent started but its queue could not resume", err}}
			}
			if preparation != nil {
				return nil, nil, preparation
			}
			success := &leapmuxv1.AgentRestartSuccess{ActiveStatus: active, IdentityPending: !prepared.SettingsReady(), PausedChildIds: paused}
			return nil, &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_Restarted{Restarted: success}}, nil
		}()
		if len(missing) == 0 || err != nil {
			finalUnlock := unlock
			unlock = nil
			return reply, finalUnlock, err
		}
		unlock()
		unlock = nil
		for _, child := range missing {
			if err = op.holdQueue(op.ctx, child, true); err != nil {
				return nil, nil, err
			}
		}
	}
}

// An enqueue commits either before this inventory or after the claim
// ends. Only newly discovered child queues require another observation.
func (op *manualRestart) releaseStartup() ([]string, error) {
	svc := op.svc
	id := op.original.row.ID
	if err := svc.setRestartError(id, ""); err != nil {
		return nil, restartStoreFailure("the Worker could not clear the restart failure", err)
	}
	const diagnostic = "the Worker could not check the replacement queues"
	tx, err := svc.DB.BeginTx(op.ctx, nil)
	if err != nil {
		return nil, restartStoreFailure(diagnostic, err)
	}
	defer func() { _ = tx.Rollback() }()
	ids, err := inputqueue.ListQueuedAgentIDsInTreeTx(op.ctx, tx, id)
	if err != nil {
		return nil, restartStoreFailure(diagnostic, err)
	}
	missing := slices.DeleteFunc(ids, func(id string) bool { return op.held[id] })
	if len(missing) > 0 {
		return missing, nil
	}
	if !op.replacement.IsCurrent() || op.ctx.Err() != nil {
		return nil, errRestartActivity
	}
	svc.AgentStartup.succeed(id, op.claim)
	return nil, restartStoreFailure(diagnostic, tx.Rollback())
}
