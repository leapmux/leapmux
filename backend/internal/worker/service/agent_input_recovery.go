package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"google.golang.org/protobuf/proto"
)

// Readiness never authorizes a process replacement. Native work can start
// after the Worker observes idleness, so recovery needs an explicit approval
// that identifies the physical process and its saved conversation.
func (svc *Service) ensureAgentReadyForInput(agentID string) error {
	if err := svc.ensureAgentRunning(agentID, resumeIfConversation, queuedStart); err != nil {
		return err
	}
	return svc.prepareAgentInputProcess(agentID)
}

func processRecoveryRequired(cause error) error {
	return &inputqueue.DeliveryError{
		Err:         fmt.Errorf("%w: Recover login to send queued input. Recovery may interrupt this agent and its subagents: %w", agent.ErrInputProcessRestartRequired, cause),
		Outcome:     inputqueue.DispatchNotReady,
		PauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY,
	}
}

// Release the lifecycle lock before a native request can wait. Revalidate the
// captured registration afterward, so a retired preparation cannot authorize
// input to its replacement.
func (svc *Service) prepareAgentInputProcess(agentID string) error {
	_, err := svc.prepareAgentInputProcessTarget(agentID)
	return err
}

// Retain the prepared registration for recovery's final publication and check.
func (svc *Service) prepareAgentInputProcessTarget(agentID string) (agent.StopTarget, error) {
	provider, release := svc.Agents.LockProvider(agentID)
	if provider == nil {
		release()
		return agent.StopTarget{}, notReadyInput(fmt.Errorf("%w: %s", agent.ErrAgentNotFound, agentID))
	}
	target, err := svc.Agents.CaptureStopTarget(agentID)
	preparer, supports := provider.(agent.InputProcessPreparer)
	if !supports {
		release()
		return target, err
	}
	release()
	if err != nil {
		return target, notReadyInput(err)
	}
	err = preparer.PrepareInputProcess()
	unlock := svc.Agents.LockAgent(agentID)
	current := target.IsCurrent()
	unlock()
	if !current {
		return target, notReadyInput(errors.New("the agent process changed while its input preparation was checked; retry the input"))
	}
	if err != nil && (errors.Is(err, agent.ErrInputProcessRestartRequired) || preparer.InputProcessRecoveryRequired()) {
		if svc.inputProcessRecovery(agentID) == nil {
			return target, fmt.Errorf("agent %s has no stored native session to recover; clear the context to continue", agentID)
		}
		return target, processRecoveryRequired(err)
	}
	return target, err
}

// inputProcessRecovery reads a proposal, not an approval. It performs no
// native I/O and takes no lifecycle lock, so queue publication can call it.
// The approval operation validates every field again under lifecycle ownership.
func (svc *Service) inputProcessRecovery(agentID string) *leapmuxv1.AgentInputProcessRecovery {
	required, instanceID := svc.Agents.InputProcessRecoveryState(agentID)
	if !required || instanceID == "" {
		return nil
	}
	value, exists := svc.Output.rootSinks.Load(agentID)
	if !exists {
		return nil
	}
	source := value.(*agentOutputSink)
	sessionID := source.MessageSessionID()
	if !source.registeredCurrent() || source.outputGeneration <= 0 || sessionID == "" {
		return nil
	}
	return &leapmuxv1.AgentInputProcessRecovery{
		OutputGeneration:  source.outputGeneration,
		AgentSessionId:    sessionID,
		AgentProvider:     source.agentProvider,
		ProcessInstanceId: instanceID,
	}
}

func (svc *Service) queueSnapshotProto(snapshot inputqueue.Snapshot) *leapmuxv1.AgentInputQueueSnapshot {
	result := queueSnapshotProto(snapshot)
	// Allocate before sampling. A slow earlier read must not supersede
	// a later health check just because its response arrives last.
	result.WorkerBootId = svc.PrivateEvents.BootID()
	result.ObservationSequence = svc.queueObservation.Add(1)
	result.ProcessRecovery = svc.inputProcessRecovery(snapshot.AgentID)
	if result.ProcessRecovery != nil {
		for _, item := range result.Items {
			if item.Kind != leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER {
				item.CanSteer = false
				item.CanPreempt = false
			}
		}
	}
	return result
}

func sameInputProcessRecovery(left, right *leapmuxv1.AgentInputProcessRecovery) bool {
	return left != nil && right != nil && left.OutputGeneration == right.OutputGeneration &&
		left.AgentSessionId == right.AgentSessionId && left.AgentProvider == right.AgentProvider &&
		left.ProcessInstanceId == right.ProcessInstanceId
}

func inputRecoveryProviderValid(provider leapmuxv1.AgentProvider) bool {
	_, exists := leapmuxv1.AgentProvider_name[int32(provider)]
	return exists && provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
}

func (svc *Service) listAgentInputRecoveries(provider leapmuxv1.AgentProvider) ([]*leapmuxv1.AgentInputRecoveryTarget, error) {
	if !inputRecoveryProviderValid(provider) {
		return nil, fmt.Errorf("%w: a valid agent provider is required", inputqueue.ErrInvalidInput)
	}
	var targets []*leapmuxv1.AgentInputRecoveryTarget
	for _, agentID := range svc.Agents.ListAgentIDs() {
		recovery := svc.inputProcessRecovery(agentID)
		if recovery == nil || recovery.AgentProvider != provider {
			continue
		}
		row, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read an agent for login recovery: %w", err)
		}
		if row.ClosedAt.Valid || row.WorkspaceArchived || row.ParentAgentID.Valid {
			continue
		}
		targets = append(targets, &leapmuxv1.AgentInputRecoveryTarget{AgentId: agentID, Title: row.Title, Recovery: recovery})
	}
	slices.SortFunc(targets, func(left, right *leapmuxv1.AgentInputRecoveryTarget) int {
		return cmp.Or(strings.Compare(left.Title, right.Title), strings.Compare(left.AgentId, right.AgentId))
	})
	return targets, nil
}

// recoverAgentInputProcess consumes one explicit approval. A different physical
// registration or native conversation invalidates that approval.
// The caller approves interruption of parent and child work, including work
// whose native notification has not arrived. Failed turns are never replayed.
func (svc *Service) recoverAgentInputProcess(agentID string, approved *leapmuxv1.AgentInputProcessRecovery) (returnErr error) {
	if approved == nil || approved.OutputGeneration <= 0 || approved.AgentSessionId == "" || approved.ProcessInstanceId == "" || !inputRecoveryProviderValid(approved.AgentProvider) {
		return fmt.Errorf("%w: recovery must identify a process, conversation, and provider", inputqueue.ErrInvalidInput)
	}
	// Process health joins the queue snapshot without living in its store.
	// Advance the revision even after a refusal so clients discard stale targets.
	defer func() {
		if _, err := svc.InputQueue.RefreshSnapshot(bgCtx(), agentID); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("refresh input after login recovery: %w", err))
		}
	}()
	var restart *inputqueue.InputRecoveryRestart
	var preparedTarget agent.StopTarget
	oldProcessEnded := false
	defer func() {
		if restart == nil {
			return
		}
		if oldProcessEnded {
			svc.publishReplacementTurn(agentID, preparedTarget)
		}
		unlock := svc.Agents.LockAgent(agentID)
		defer unlock()
		if !oldProcessEnded {
			returnErr = errors.Join(returnErr, restart.FinishInputRecovery(bgCtx(), false, 0))
			return
		}
		returnErr = svc.finishPreparedReplacement(agentID, preparedTarget, returnErr, func(reason leapmuxv1.AgentInputQueuePauseReason) error {
			return restart.FinishInputRecovery(bgCtx(), true, reason)
		})
	}()
	err := func() error {
		unlock := svc.Agents.LockAgent(agentID)
		defer unlock()
		if !sameInputProcessRecovery(approved, svc.inputProcessRecovery(agentID)) {
			return fmt.Errorf("%w: the agent process or conversation changed; reopen Recover Login", inputqueue.ErrConflict)
		}
		target, err := svc.Agents.CaptureStopTarget(agentID)
		if err != nil {
			return err
		}
		row, err := svc.readAgentForStart(agentID)
		if err != nil {
			return err
		}
		if row.ParentAgentID.Valid || row.AgentProvider != approved.AgentProvider || storedSessionID(row) != approved.AgentSessionId || svc.Output.currentOutputGeneration(agentID) != approved.OutputGeneration {
			return fmt.Errorf("%w: the stored recovery target changed; reopen Recover Login", inputqueue.ErrConflict)
		}
		restart, err = svc.InputQueue.BeginInputRecovery(bgCtx(), agentID)
		if err != nil {
			return err
		}
		snapshot, err := svc.InputQueue.Snapshot(bgCtx(), agentID)
		if err != nil {
			return err
		}
		for _, item := range snapshot.Items {
			if item.State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING {
				return fmt.Errorf("%w: an input is still being delivered; wait for it to finish and approve recovery again", inputqueue.ErrConflict)
			}
		}
		changed, err := svc.Queries.MarkAgentResumedForInputRecovery(bgCtx(), db.MarkAgentResumedForInputRecoveryParams{
			AgentID: agentID, AgentSessionID: approved.AgentSessionId,
		})
		if err != nil {
			return fmt.Errorf("record the input recovery resume intent: %w", err)
		}
		if changed != 1 || !target.IsCurrent() || svc.Output.currentOutputGeneration(agentID) != approved.OutputGeneration {
			return fmt.Errorf("%w: the recovery target changed before replacement", inputqueue.ErrConflict)
		}
		svc.Agents.StopAndWaitAgent(agentID)
		oldProcessEnded = true
		return nil
	}()
	if err != nil {
		return err
	}
	if err := svc.ensureAgentRunning(agentID, resumeStoredSession, queuedStart); err != nil {
		return err
	}
	preparedTarget, returnErr = svc.prepareAgentInputProcessTarget(agentID)
	return returnErr
}

func registerAgentInputRecoveryHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentInputServiceListAgentInputRecoveriesProcedure, dispatchPlain,
		func(_ context.Context, _ channel.Caller, request *leapmuxv1.ListAgentInputRecoveriesRequest, sender channel.ResponseWriter) {
			targets, err := svc.listAgentInputRecoveries(request.GetAgentProvider())
			if sendQueueError(sender, err) {
				return
			}
			sendProtoResponse(sender, &leapmuxv1.ListAgentInputRecoveriesResponse{Targets: targets})
		})
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure, dispatchPlain,
		func(_ context.Context, caller channel.Caller, request *leapmuxv1.RecoverAgentInputProcessRequest, sender channel.ResponseWriter) {
			agentID := request.GetAgentId()
			_, err := svc.actOnQueue(bgCtx(), caller, agentID, func() (inputqueue.Snapshot, error) {
				// The program of an ended run is closed, so there is nothing to recover. A new program starts
				// with the input that waits, and it signs in again.
				may, err := svc.mayStartProgram(bgCtx(), agentID)
				if err != nil {
					return inputqueue.Snapshot{}, err
				}
				if !may {
					waiting, err := svc.InputQueue.Snapshot(bgCtx(), agentID)
					if err == nil && len(waiting.Items) == 0 {
						err = svc.refuseProgramStart(bgCtx(), caller, agentID)
					}
					return waiting, err
				}
				return inputqueue.Snapshot{}, svc.recoverAgentInputProcess(agentID, request.GetRecovery())
			})
			if sendReplacementError(sender, err) || sendQueueError(sender, err) {
				return
			}
			snapshot, err := svc.InputQueue.Snapshot(bgCtx(), agentID)
			if sendQueueError(sender, err) {
				return
			}
			sendProtoResponse(sender, &leapmuxv1.RecoverAgentInputProcessResponse{Snapshot: svc.queueSnapshotProto(snapshot)})
		})
}

// currentHostedAgent resolves a queue entry to the exact ordinary root the
// current Worker registration owns. Native queues inherit only that root's
// proven hosting.
func (svc *Service) currentHostedAgent(ctx context.Context, agentID string) (bool, error) {
	return svc.hostedAgentForRegistration(ctx, agentID, svc.RegisteredBy(), svc.WorkerID)
}

func (svc *Service) hostedAgentForRegistration(ctx context.Context, agentID string, owner userid.UserID, workerID string) (bool, error) {
	if owner.IsZero() || workerID == "" {
		return false, nil
	}
	rootID, err := svc.Queries.GetRootAgentID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	root, err := svc.Queries.GetAgentLifecycleMeta(ctx, rootID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (root.ParentAgentID.Valid || root.ClosedAt.Valid || root.WorkspaceArchived)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	row, err := svc.readTabCreationIdentity(ctx, db.GetTabCreationParams{UserID: owner.String(), WorkerID: workerID, TabID: rootID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.TabType != int64(leapmuxv1.TabType_TAB_TYPE_AGENT) || row.TeardownPending ||
		(row.State != creationCommitted && row.State != creationPublished) {
		return false, nil
	}
	if root.ReplacesAgentID != "" {
		if svc.ListOwnedTabs == nil || svc.hasFailoverAttempt(ctx, owner.String(), rootID) {
			return false, nil
		}
		hosted, err := svc.failoverInventory(ctx, owner, rootID)
		return hosted.GetArchiveState() == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, err
	}
	publication := &leapmuxv1.TabPublication{}
	if err := proto.Unmarshal(row.PublicationPayload, publication); err != nil {
		return false, err
	}
	if publication.GetCreation().GetTabId() != rootID || publication.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT {
		return false, errors.New("the saved agent publication has a different identity")
	}
	observation, err := svc.ResolveTabPublication(ctx, publication)
	if err != nil {
		return false, err
	}
	resolvedTab := observation.GetReceipt().GetPublished().GetTab()
	return resolvedTab.GetTabId() == rootID && resolvedTab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT &&
		observation.GetPresence() == leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED &&
		observation.GetArchiveState() == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, nil
}

var errAgentNotHosted = errors.New("the agent is unavailable on the current Worker registration")

func (svc *Service) requireCurrentHostedAgent(agentID string) error {
	ctx, cancel := context.WithTimeout(bgCtx(), svc.creationAttemptTimeout())
	defer cancel()
	allowed, err := svc.currentHostedAgent(ctx, agentID)
	if err != nil {
		return notReadyInput(err)
	}
	if !allowed {
		return notReadyInput(errAgentNotHosted)
	}
	return nil
}

func (svc *Service) publishReplacementTurn(id string, target agent.StopTarget) {
	provider, release := svc.Agents.LockProvider(id)
	release()
	if provider != nil && target.IsCurrent() {
		provider.PublishTurnActive()
	}
}

func (svc *Service) replacementPauseReason(id string, err error) leapmuxv1.AgentInputQueuePauseReason {
	if err == nil {
		return leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED
	}
	if required, _ := svc.Agents.InputProcessRecoveryState(id); required {
		return pauseLogin
	}
	return pauseStopped
}

func (svc *Service) classifyReplacementFailure(id string, target agent.StopTarget, err error) error {
	var fault *replacementStoreFault
	if !errors.As(err, &fault) && errors.Is(err, agent.ErrInputProcessRestartRequired) && target.IsCurrent() {
		if proposal := svc.inputProcessRecovery(id); proposal != nil && proposal.ProcessInstanceId == target.InstanceID() {
			return &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_LOGIN_REQUIRED, err}
		}
	}
	return &replacementError{leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, err}
}

// The caller owns the lifecycle lock. A resume can restore a live turn,
// so the provider publishes its turn before this final queue release.
func (svc *Service) finishPreparedReplacement(id string, target agent.StopTarget, preparation error, finish func(leapmuxv1.AgentInputQueuePauseReason) error) error {
	verify := func() error {
		if !target.IsCurrent() {
			return notReadyInput(errors.New("the replacement process exited or changed before preparation completed"))
		}
		_, err := svc.readOpenAgentForLaunch(id)
		return restartStoreFailure("the Worker could not read the replacement", err)
	}
	if preparation == nil {
		preparation = verify()
	}
	reason := svc.replacementPauseReason(id, preparation)
	if err := finish(reason); err != nil {
		message := "the Worker could not settle the agent input queue"
		if target.IsCurrent() {
			message = "the agent started but its queue could not resume"
		}
		preparation = errors.Join(preparation, &replacementStoreFault{message, err})
	}
	if preparation == nil {
		preparation = verify()
	}
	if preparation != nil {
		return svc.classifyReplacementFailure(id, target, preparation)
	}
	return nil
}
