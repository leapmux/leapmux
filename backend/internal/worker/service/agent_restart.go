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
	target, stopped, err := svc.Agents.RestartTarget(agentID)
	if err != nil {
		return err
	}
	if !stopped && !target.SettingsReady() {
		return errors.New("send a message to verify the saved session before changing settings")
	}
	if snap, ok := svc.AgentStartup.readSnapshot(agentID); ok && snap.manualRestart {
		return errors.New("the agent is restarting. Wait for startup to finish")
	}
	return nil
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

func (svc *Service) requireCommittedAgentCreation(ctx context.Context, id string) error {
	owner := svc.RegisteredBy()
	if owner.IsZero() || svc.WorkerID == "" {
		return inputqueue.ErrConflict
	}
	key := db.GetTabCreationParams{UserID: owner.String(), WorkerID: svc.WorkerID, TabID: id}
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

func (svc *Service) restartRoot(ctx context.Context, id string) (db.Agent, error) {
	row, err := svc.readOpenAgentForLaunch(id)
	if err != nil {
		return row, err
	}
	if !svc.supportsAgentRestart(&row) {
		return row, fmt.Errorf("%w: this tab has no independent process", inputqueue.ErrConflict)
	}
	if err = svc.requireCommittedAgentCreation(ctx, id); err != nil {
		return row, err
	}
	if err = svc.requireCurrentHostedAgent(id); err != nil {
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

func sameRestartSession(a, b db.Agent) bool {
	return a.AgentProvider == b.AgentProvider && a.ID == b.ID && a.ParentAgentID == b.ParentAgentID && a.AgentSessionID == b.AgentSessionID &&
		a.PendingResumeSessionID == b.PendingResumeSessionID && a.SelectedFileSessionID == b.SelectedFileSessionID && a.FailedResumeHandle == b.FailedResumeHandle &&
		a.PendingForkHandle == b.PendingForkHandle && a.PendingForkSeq == b.PendingForkSeq && a.ForkedFromAgentID == b.ForkedFromAgentID
}

// The caller retains lifecycle ownership through the observation. Only final
// admission passes a commit function. It runs after the activity locks release.
func (svc *Service) observeRestart(ctx context.Context, row db.Agent, commit func(*restartObservation) error) (*restartObservation, error) {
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
	if !sameRestartSession(row, latest) || row.ResumeHandle != latest.ResumeHandle || facts.OutputGeneration != h.currentOutputGeneration(id) {
		return nil, errRestartActivity
	}
	o.row = latest
	if stopped {
		if svc.Agents.HasAgent(id) {
			return nil, errRestartActivity
		}
	} else {
		s := o.sink
		if s.agentProvider != row.AgentProvider || s.outputGeneration != facts.OutputGeneration || !s.registeredCurrent() || s.processOutputRetired.Load() || !s.ownsControlPublisher() || !s.currentMessageSessionFact().sameLifetime(o.session) || o.session.id != row.AgentSessionID || !target.IsCurrent() {
			return nil, errRestartActivity
		}
		if err = h.restartActivity(o, sample); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if commit != nil {
		if err = commit(o); err != nil {
			return nil, err
		}
	}
	return o, nil
}

func (svc *Service) inspectAgentRestart(ctx context.Context, id string) (*leapmuxv1.InspectAgentRestartResponse, error) {
	unlock, ok := svc.Agents.TryLockAgent(id)
	if !ok {
		return nil, errRestartActivity
	}
	defer unlock()
	row, err := svc.restartRoot(ctx, id)
	if err != nil {
		return nil, err
	}
	o, err := svc.observeRestart(ctx, row, nil)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.InspectAgentRestartResponse{Snapshot: o.snapshot, Title: o.row.Title}, nil
}

func sendRestartError(sender channel.ResponseWriter, err error) {
	if sendReplacementError(sender, err) {
		return
	}
	switch {
	case errors.Is(err, errAgentNotHosted), errors.Is(err, errRestartActivity), errors.Is(err, inputqueue.ErrConflict), errors.Is(err, inputqueue.ErrPlannedRestart), isLaunchInterruptedError(err), errors.Is(err, errNativeSessionAlreadyOpen), errors.Is(err, errResumeChanged):
		sendFailedPrecondition(sender, err.Error())
	default:
		slog.Error("agent restart failed", "error", err)
		sendInternalError(sender, "the Worker could not check the agent")
	}
}

func (svc *Service) handleInspectAgentRestart(ctx context.Context, _ channel.Caller, r *leapmuxv1.InspectAgentRestartRequest, sender channel.ResponseWriter) {
	reply, err := svc.inspectAgentRestart(ctx, r.AgentId)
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
		return errAgentClosedDuringLaunch
	}
	return nil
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
	_ = sender.SendErrorWithDetails(int32(codes.FailedPrecondition), failure.Error(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, failure.reason)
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
	reply, err := svc.restartAgent(ctx, r)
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

func (o *restartObservation) checkApproval(approval *leapmuxv1.AgentRestartConfirmation) (*leapmuxv1.RestartAgentResponse, error) {
	if approval != nil {
		if !proto.Equal(approval, o.snapshot) {
			return nil, &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, errRestartActivity}
		}
	} else if o.busy() {
		return &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: o.snapshot}}, nil
	}
	return nil, nil
}

type restartQueue struct {
	id, key string
	guard   *inputqueue.PlannedRestart
	ready   bool
}

type manualRestart struct {
	svc                         *Service
	original                    *restartObservation
	claim                       *startupEntry
	ctx                         context.Context
	cancel                      context.CancelFunc
	queues                      []*restartQueue
	held                        map[string]bool
	replacement                 agent.StopTarget
	sink                        *agentOutputSink
	stopped, ready, keepProcess bool
	priorFailure                string
}

const (
	pauseStopped = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
	pauseLogin   = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY
)

func (svc *Service) restartQueueSnapshot(ctx context.Context, id, root string) (inputqueue.Snapshot, error) {
	if id != root {
		if err := svc.InputQueue.SettleUnsentChild(ctx, id); err != nil {
			return inputqueue.Snapshot{}, err
		}
	}
	snapshot, err := svc.InputQueue.Snapshot(ctx, id)
	if err != nil {
		return snapshot, err
	}
	for _, item := range snapshot.Items {
		if item.State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING {
			return snapshot, fmt.Errorf("%w: an input is being delivered", inputqueue.ErrConflict)
		}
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
		snapshot, err := svc.restartQueueSnapshot(ctx, id, root)
		if err != nil {
			return err
		}
		if !acquire || op.held[id] {
			continue
		}
		if id != root && len(snapshot.Items) == 0 && !snapshot.ActiveTurn && snapshot.PauseReason != pauseStopped && snapshot.PauseReason != pauseLogin {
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
		_, err = svc.restartQueueSnapshot(ctx, id, root)
	}
	return err
}

func (op *manualRestart) releaseQueues(reason leapmuxv1.AgentInputQueuePauseReason) ([]string, error) {
	var paused []string
	var result error
	for i := len(op.queues) - 1; i >= 0; i-- {
		q := op.queues[i]
		child := q.id != op.original.row.ID
		queueReason := reason
		if child && op.stopped && (!op.ready || !q.ready) {
			queueReason = pauseStopped
		}
		result = errors.Join(result, q.guard.FinishInputRecovery(bgCtx(), op.stopped, queueReason))
		if child && op.ready && !q.ready {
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

func (svc *Service) restartAgent(ctx context.Context, r *leapmuxv1.RestartAgentRequest) (reply *leapmuxv1.RestartAgentResponse, err error) {
	id := r.AgentId
	unlock, ok := svc.Agents.TryLockAgent(id)
	if !ok {
		return nil, errRestartActivity
	}
	defer func() { unlock() }()
	row, err := svc.restartRoot(ctx, id)
	if err != nil {
		return nil, err
	}
	finish, err := svc.admitAgentMutation(ctx, row)
	if err != nil {
		return nil, err
	}
	defer finish()
	original, err := svc.observeRestart(ctx, row, nil)
	if err != nil {
		return nil, err
	}
	op := &manualRestart{svc: svc, original: original, held: make(map[string]bool), priorFailure: row.StartupError}
	if err = op.holdRestartQueues(ctx, false); err != nil {
		return nil, err
	}
	if reply, err = original.checkApproval(r.Approval); reply != nil || err != nil {
		return reply, err
	}
	roots, err := storedAgentDirectories(row)
	if err == nil {
		err = svc.verifyAgentDirectories(ctx, roots)
	}
	if err == nil {
		err = svc.verifyTabWorktreeForLaunch(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, id, roots.WorkingDir)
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
	defer svc.AgentStartup.finishEntry(op.claim)
	defer func() {
		if !op.keepProcess {
			op.cancel()
		}
		if !op.ready {
			err = errors.Join(err, op.rollback(err))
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
	var challenge *leapmuxv1.RestartAgentResponse
	_, err = svc.observeRestart(ctx, row, func(current *restartObservation) error {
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
	label := agentStartupLabel("Restarting", row.AgentProvider)
	svc.AgentStartup.setMessage(id, label)
	svc.broadcastAgentStarting(&row, label, nil, nil)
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
	unlock = func() {}
	defer func() { unlock = svc.Agents.LockAgent(id) }()
	return op.finishManualRestart(row)
}

func (op *manualRestart) launch() (db.Agent, error) {
	svc := op.svc
	old := op.original
	id := old.row.ID
	lock := svc.Output.transcriptMutationMutex(id)
	lock.RLock()
	row, err := svc.readOpenAgentForLaunch(id)
	same := sameRestartSession(old.row, row) && (old.sink == nil || old.sink.currentMessageSessionFact().sameLifetime(old.session))
	lock.RUnlock()
	if err != nil {
		return row, err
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
	opts.ConfirmStartupPrompt = svc.relaunchStartupPromptConfirmer(id, op.claim)
	if err := restartFixturePrompt(op.ctx, row.Title, opts.ConfirmStartupPrompt); err != nil {
		return row, err
	}
	op.sink, err = svc.Output.newRootSink(id, row.AgentProvider, true)
	if err != nil {
		return row, err
	}
	if opts.Session.IsResume() {
		opts.ResumeOutput = svc.resumeDecision(op.ctx, op.cancel, op.sink, row)
	}
	confirmed, _, err := svc.mintAndLaunchReportingStep(op.ctx, "restart", opts, agent.NewProviderServices(op.sink), svc.startAgent, controlRequired)
	if err != nil {
		return row, err
	}
	op.replacement, err = svc.Agents.CaptureStopTarget(id)
	if err != nil {
		return row, err
	}
	current, err := svc.validateLaunchedAgent(id)
	if err != nil {
		return row, err
	}
	if opts.ResumeOutput != nil {
		admitted, delayed, proofErr := opts.ResumeOutput.Decision()
		if proofErr != nil {
			return current, proofErr
		}
		if delayed {
			return current, nil
		}
		if !admitted {
			return current, agent.ErrResumeUnverified
		}
	}
	return svc.persistConfirmedStartupSettings(id, row.AgentProvider, opts.Options, confirmed)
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
	if cause == nil {
		cause = errors.New("the replacement did not complete")
	}
	cause = svc.classifyHoldLaunchError(op.claim, cause)
	interrupted := isLaunchInterruptedError(cause) || svc.shuttingDown.Load()
	if op.stopped {
		if op.replacement.IsCurrent() {
			svc.Agents.StopAndWaitAgent(id)
		}
		if !svc.Agents.HasAgent(id) {
			svc.agentCleanups.retire(id)
		}
	}
	_, queueErr := op.releaseQueues(pauseStopped)
	if interrupted {
		svc.AgentStartup.succeed(id, op.claim)
		return queueErr
	}
	if op.stopped {
		failure := errors.Join(cause, queueErr)
		saveErr := svc.setRestartError(id, failure.Error())
		svc.AgentStartup.fail(op.claim, failure.Error())
		svc.broadcastAgentFailed(&row, failure.Error(), nil)
		return &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, errors.Join(failure, saveErr)}
	}
	if op.original.sink != nil {
		op.original.sink.holdRestartStatus(false)
	}
	if op.priorFailure != "" {
		svc.AgentStartup.fail(op.claim, op.priorFailure)
		svc.broadcastAgentFailed(&row, op.priorFailure, nil)
	} else {
		svc.AgentStartup.succeed(id, op.claim)
		if svc.Agents.AgentAlive(id) {
			svc.broadcastAgentActive(&row, nil)
		} else {
			svc.broadcastAgentInactive(&row)
		}
	}
	return errors.Join(queueErr, op.wakeChildren())
}

func (op *manualRestart) checkReplacement() error {
	if op.ctx.Err() != nil || op.svc.shuttingDown.Load() {
		return op.svc.classifyHoldLaunchError(op.claim, context.Canceled)
	}
	if !op.replacement.IsCurrent() || !op.sink.registeredCurrent() {
		return errors.New("the replacement process exited or changed")
	}
	_, err := op.svc.readOpenAgentForLaunch(op.original.row.ID)
	return err
}

func (op *manualRestart) finishManualRestart(row db.Agent) (*leapmuxv1.RestartAgentResponse, error) {
	id, svc := row.ID, op.svc
	prepared, prepareErr := svc.prepareAgentInputProcessTarget(id)
	if prepared.InstanceID() != op.replacement.InstanceID() {
		return nil, errRestartActivity
	}
	svc.publishReplacementTurn(id, prepared)
	for {
		for _, q := range op.queues {
			if q.id != id {
				q.ready = prepareErr == nil && prepared.ChildRouteReady(q.key)
			}
		}
		unlock := svc.Agents.LockAgent(id)
		missing, reply, err := func() ([]string, *leapmuxv1.RestartAgentResponse, error) {
			defer unlock()
			if err := op.checkReplacement(); err != nil {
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
			op.ready, op.keepProcess = true, true
			op.sink.holdRestartStatus(false)
			var paused []string
			var queueErr error
			preparation := svc.finishPreparedReplacement(id, prepared, prepareErr, func(reason leapmuxv1.AgentInputQueuePauseReason) error {
				paused, queueErr = op.releaseQueues(reason)
				return queueErr
			})
			if err = op.checkReplacement(); err != nil {
				return nil, nil, err
			}
			svc.broadcastAgentActive(&row, nil)
			_, refreshErr := svc.InputQueue.RefreshSnapshot(bgCtx(), id)
			if err = errors.Join(queueErr, refreshErr, op.wakeChildren()); err != nil {
				return nil, nil, &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, fmt.Errorf("the agent started but its queue could not resume: %w", err)}
			}
			if preparation != nil {
				return nil, nil, preparation
			}
			return nil, &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_Restarted{Restarted: svc.buildAgentActiveStatus(&row, nil)}, IdentityPending: !prepared.SettingsReady(), PausedChildIds: paused}, nil
		}()
		if len(missing) == 0 || err != nil {
			return reply, err
		}
		for _, child := range missing {
			if err = op.holdQueue(op.ctx, child, true); err != nil {
				return nil, err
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
		return nil, err
	}
	tx, err := svc.DB.BeginTx(op.ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	ids, err := inputqueue.ListQueuedAgentIDsInTreeTx(op.ctx, tx, id)
	if err != nil {
		return nil, err
	}
	missing := slices.DeleteFunc(ids, func(id string) bool { return op.held[id] })
	if len(missing) > 0 {
		return missing, nil
	}
	if !op.replacement.IsCurrent() || op.ctx.Err() != nil {
		return nil, errRestartActivity
	}
	svc.AgentStartup.succeed(id, op.claim)
	return nil, tx.Rollback()
}
