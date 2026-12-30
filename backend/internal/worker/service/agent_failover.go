package service

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const (
	failoverPending    = int64(v1.AgentFailoverState_AGENT_FAILOVER_STATE_PENDING)
	failoverStarted    = int64(v1.AgentFailoverState_AGENT_FAILOVER_STATE_FALLBACK_STARTED)
	failoverPublishing = int64(v1.AgentFailoverState_AGENT_FAILOVER_STATE_PUBLICATION_PENDING)
	failoverReplaced   = int64(v1.AgentFailoverState_AGENT_FAILOVER_STATE_HUB_REPLACED)
	failoverCompleted  = int64(v1.AgentFailoverState_AGENT_FAILOVER_STATE_COMPLETED)
	failoverRolledBack = int64(v1.AgentFailoverState_AGENT_FAILOVER_STATE_ROLLED_BACK)
)

var errFailoverOwnerChanged = errors.New("the Worker registration changed during failover")

func (svc *Service) handleFailoverAgent(ctx context.Context, caller channel.Caller, req *v1.FailoverAgentRequest, rule agentRule, sender channel.ResponseWriter) {
	if svc.refuseIfShuttingDown(sender) || refuseUngranted(sender, caller, v1.Scope_SCOPE_WORKSPACE_WRITE) {
		return
	}
	if !tabcreation.ValidTabID(req.GetAgentId()) || !tabcreation.ValidTabID(req.GetRequestId()) {
		sendInvalidArgument(sender, "a valid agent ID and failover request ID are required")
		return
	}
	if svc.ReplacePublishedTab == nil || svc.ListOwnedTabs == nil || svc.HubAuthorityID == "" || svc.WorkerID == "" {
		sendFailedPrecondition(sender, "the Worker has no Hub registration for failover")
		return
	}
	if len(req.GetHandoffNote()) > 16<<10 {
		sendInvalidArgument(sender, "the handoff note exceeds 16 KiB")
		return
	}
	registry := svc.Agents.Registry()
	if _, ok := registry.Registration(req.GetTargetProvider()); !ok {
		sendInvalidArgument(sender, "the replacement must use a registered provider")
		return
	}
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "only the Worker owner can fail over an agent")
		return
	}
	key := db.GetAgentFailoverByRequestIDParams{
		OwnerUserID: owner, WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID, RequestID: req.GetRequestId(),
	}

	// The request lock protects replay. The source creation lock is held only
	// through admission so retirement and archive cleanup can join their work.
	unlockRequest := svc.creations.lock(creationKey{owner, "failover-request:" + req.GetRequestId()})
	defer unlockRequest()
	saved, loadErr := svc.Queries.GetAgentFailoverByRequestID(ctx, key)
	if loadErr != nil && !errors.Is(loadErr, sql.ErrNoRows) {
		sendInternalError(sender, loadErr.Error())
		return
	}
	source, err := svc.resolveLiveAgentAttempt(ctx, caller.UserID, req.GetAgentId())
	if err != nil && (loadErr != nil || len(caller.Agents) != 0) {
		sendNotFoundError(sender, "the source agent is unavailable")
		return
	}
	if source.ID != "" && svc.refuseAgentCall(caller, rule, req, source.ID, sender) {
		return
	}
	captured, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if loadErr == nil {
		if !bytes.Equal(captured, saved.RequestPayload) {
			sendFailedPrecondition(sender, "the failover request ID belongs to a different request")
			return
		}
	} else {
		if refuseArchivedWrite(sender, v1.Scope_SCOPE_AGENT_WRITE, source.WorkspaceArchived, "agent") {
			return
		}
		if source.ClosedAt.Valid || source.ParentAgentID.Valid || source.AgentProvider == req.GetTargetProvider() {
			sendFailedPrecondition(sender, "choose a different provider for a live root agent in an active workspace")
			return
		}
		run, err := runOfTab(ctx, svc.Queries, source.ID)
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		if run != nil && (run.Status == runStarting || run.Status == runWorking) {
			sendFailedPrecondition(sender, "an active Automation agent cannot fail over")
			return
		}
		launch, err := svc.prepareFailoverLaunch(ctx, caller, req)
		if err != nil {
			sendFailedPrecondition(sender, err.Error())
			return
		}
		saved, err = svc.admitAgentFailover(ctx, caller, source, req, captured, launch)
		if err != nil {
			sendFailedPrecondition(sender, err.Error())
			return
		}
		if err := svc.startFailoverSuccessor(svc.creations.ctx, caller.UserID, saved.NewAgentID, req, launch); err != nil {
			if rollbackErr := svc.rollbackAgentFailover(svc.creations.ctx, saved, err.Error()); rollbackErr != nil {
				svc.TriggerTabCreationRecovery()
				sendUnavailable(sender, "the Worker is still rolling back the staged attempt")
				return
			}
			sendFailedPrecondition(sender, err.Error())
			return
		}
		if err := svc.advanceFailoverState(svc.creations.ctx, saved.ID, failoverPending, failoverStarted, ""); err != nil {
			svc.TriggerTabCreationRecovery()
			sendUnavailable(sender, "the Worker has not settled the replacement startup")
			return
		}
		saved.State = failoverStarted
	}
	response, err := svc.settleAgentFailover(svc.creations.ctx, saved)
	if err != nil {
		if _, ok := errors.AsType[*rpcStatusError](err); ok {
			sendStatusError(sender, err)
		} else {
			svc.TriggerTabCreationRecovery()
			sendUnavailable(sender, "the Worker has not settled the failover. Retry the same request to check its result")
		}
		return
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) prepareFailoverLaunch(ctx context.Context, caller channel.Caller, req *v1.FailoverAgentRequest) (*agentCreationRuntime, error) {
	provider := req.GetTargetProvider()
	registry := svc.Agents.Registry()
	explicitPermissions := req.GetPermissionPreset() != v1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED ||
		hasPermissionOption(registry, provider, req.GetOptions())
	if req.GetDefaultPermissions() && explicitPermissions {
		return nil, errors.New("choose either default permissions or an explicit permission setting")
	}
	launchDefaults := svc.launchDefault(ctx, caller, launchDefaultNewAgent)
	requested, err := registry.ApplyPermissionPreset(provider, req.GetPermissionPreset(), req.GetOptions())
	if err != nil {
		return nil, err
	}
	if options, changed := svc.applyDefaultModelAndEffort(ctx, launchDefaults, provider, requested, nil, req.GetDefaultOptions(), nil); changed {
		requested = options
	}
	if err := registry.ValidateLaunchOptions(provider, requested); err != nil {
		return nil, err
	}
	resolved := resolveLaunchOptions(registry, requested, provider, false)
	launch := &agentCreationRuntime{Options: resolved.Options, DefaultedIDs: resolved.DefaultedIDs}
	if !req.GetDefaultPermissions() && !explicitPermissions {
		launch.PreferredPreset = defaultPermissionToPreset(launchDefaults.GetPermission())
	}
	return launch, nil
}

func (svc *Service) admitAgentFailover(ctx context.Context, caller channel.Caller, source db.Agent, req *v1.FailoverAgentRequest, captured []byte, launch *agentCreationRuntime) (db.AgentFailover, error) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return db.AgentFailover{}, errFailoverOwnerChanged
	}
	unlock := svc.creations.lock(creationKey{owner, source.ID})
	defer unlock()
	record, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner, WorkerID: svc.WorkerID, TabID: source.ID})
	if err != nil || record.TabType != int64(v1.TabType_TAB_TYPE_AGENT) || record.State != creationCommitted || record.TeardownPending ||
		svc.hasFailoverAttempt(ctx, owner, source.ID) {
		return db.AgentFailover{}, errors.New("the source agent has a lifecycle operation in progress")
	}
	fresh, err := svc.getAgentByID(ctx, source.ID)
	if err != nil {
		return db.AgentFailover{}, err
	}
	if fresh.WorkspaceArchived {
		return db.AgentFailover{}, errors.New("agent belongs to an archived workspace")
	}
	if fresh.ClosedAt.Valid || fresh.ReplacedByAgentID != "" {
		return db.AgentFailover{}, errors.New("the source agent is no longer available")
	}
	source = fresh
	hosted, err := svc.failoverInventory(ctx, caller.UserID, source.ID)
	if err != nil {
		return db.AgentFailover{}, err
	}
	if hosted.GetArchiveState() != v1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE {
		return db.AgentFailover{}, errors.New("the Hub does not host the source in an active workspace")
	}
	dirs, err := storedAgentDirectories(source)
	if err != nil {
		return db.AgentFailover{}, err
	}

	launch.Startup.Plan = gitModePlan{Mode: gitModeUseCurrent, WorkingDir: dirs.WorkingDir, PlannedWorkingDir: dirs.WorkingDir}
	runtimePayload, err := encodeCreationRecoveryInputs(launch, caller)
	if err != nil {
		return db.AgentFailover{}, err
	}
	provider := req.GetTargetProvider()
	successorID := id.Generate()
	publication := &v1.TabPublication{
		TabType: v1.TabType_TAB_TYPE_AGENT,
		Creation: &v1.TabCreation{TabId: successorID, Placement: &v1.TabPlacement{
			WorkspaceId: hosted.GetWorkspaceId(), Destination: &v1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
			Insertion: v1.TabInsertion_TAB_INSERTION_LAST,
		}},
		InitiatingAuthority: &v1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
	}
	publicationBytes, err := proto.Marshal(publication)
	if err != nil {
		return db.AgentFailover{}, err
	}
	replacement, err := proto.Marshal(&v1.ReplacePublishedTabRequest{OldTabId: source.ID, Publication: publication})
	if err != nil {
		return db.AgentFailover{}, err
	}
	hash, err := tabcreation.Fingerprint(publication)
	if err != nil {
		return db.AgentFailover{}, err
	}
	extraDirectories, err := json.Marshal(dirs.AdditionalDirs)
	if err != nil {
		return db.AgentFailover{}, err
	}
	operation := db.CreateAgentFailoverParams{
		ID: id.Generate(), RequestID: req.GetRequestId(), OwnerUserID: owner, WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID,
		OldAgentID: source.ID, NewAgentID: successorID, TargetProvider: int64(provider), State: failoverPending, RequestPayload: captured,
	}
	if err := svc.InputQueue.AdmitFailover(ctx, source.ID, func() error {
		return svc.inTransaction(ctx, func(tx *sql.Tx) error {
			q := svc.Queries.WithTx(tx)
			if !callerIsWorkerOwner(svc, caller.UserID) {
				return errFailoverOwnerChanged
			}
			if err := q.CreateAgentFailover(ctx, operation); err != nil {
				return err
			}
			currentSource, err := q.GetAgentByID(ctx, source.ID)
			if err != nil {
				return err
			}
			if err := svc.createAgentRecordWithTranscriptUsing(ctx, q, db.CreateAgentParams{
				ID: successorID, WorkingDir: dirs.WorkingDir, Title: source.Title, TitleAutoGenerated: source.TitleAutoGenerated,
				Options: marshalOptions(launch.Options), AgentProvider: provider, OpenedByAgents: currentSource.OpenedByAgents, OpenedByRun: source.OpenedByRun,
				WorkspaceID: hosted.GetWorkspaceId(), RoleID: source.RoleID, RepositoryRoleInstructions: source.RepositoryRoleInstructions,
				WithoutWorkspaceMemory: source.WithoutWorkspaceMemory,
			}, ""); err != nil {
				return err
			}
			if _, err := q.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: successorID, ScratchID: source.ScratchID, AdditionalDirs: string(extraDirectories)}); err != nil {
				return err
			}
			if _, err := q.SetAgentAttemptOrigin(ctx, db.SetAgentAttemptOriginParams{
				SourceID: source.ID, SuccessorID: successorID, AttemptNumber: source.AttemptNumber + 1,
			}); err != nil {
				return err
			}
			worktree, err := q.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{TabType: v1.TabType_TAB_TYPE_AGENT, TabID: source.ID})
			if err == nil {
				if err := q.AddWorktreeTab(ctx, db.AddWorktreeTabParams{WorktreeID: worktree.ID, TabType: v1.TabType_TAB_TYPE_AGENT, TabID: successorID}); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err := q.InsertTabCreation(ctx, db.InsertTabCreationParams{
				UserID: owner, WorkerID: svc.WorkerID, TabID: successorID, TabType: int64(v1.TabType_TAB_TYPE_AGENT),
				RequestHash: hash, RequestPayload: captured, PublicationPayload: publicationBytes, RuntimePayload: runtimePayload,
				SelectedWorktreeIdentity: record.SelectedWorktreeIdentity, PublicationResult: []byte{}, State: creationPending,
			}); err != nil {
				return err
			}
			note := strings.TrimSpace(req.GetHandoffNote())
			if note != "" {
				if err := svc.InputQueue.StageInitialMessage(ctx, tx, successorID, "", v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
					note, nil, agentMessageSender(caller)); err != nil {
					return err
				}
			}
			_, err = q.SetAgentFailoverPublication(ctx, db.SetAgentFailoverPublicationParams{
				ID: operation.ID, PreviousState: failoverPending, NextState: failoverPending, PublicationRequest: replacement,
			})
			return err
		})
	}); err != nil {
		return db.AgentFailover{}, err
	}
	return svc.Queries.GetAgentFailoverByRequestID(ctx, db.GetAgentFailoverByRequestIDParams{
		OwnerUserID: owner, WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID, RequestID: req.GetRequestId(),
	})
}

func (svc *Service) startFailoverSuccessor(ctx context.Context, owner userid.UserID, agentID string, req *v1.FailoverAgentRequest, launch *agentCreationRuntime) error {
	row, err := svc.getAgentByID(ctx, agentID)
	if err != nil {
		return err
	}
	dirs, err := storedAgentDirectories(row)
	if err != nil {
		return err
	}
	guards, err := svc.guardSavedAgentDestination(ctx, owner, row)
	if err != nil {
		return err
	}
	defer guards.close()
	startupCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	handle := svc.AgentStartup.begin(agentID, cancel)
	if handle == nil {
		return errors.New("another operation owns the replacement startup")
	}
	opts := svc.launchOptionsForAgent(row, dirs)
	registry := svc.Agents.Registry()
	opts.Options = launch.Options
	opts.RequiredPermissionPreset = registry.PermissionPreset(row.AgentProvider, req.GetPermissionPreset())
	opts.PreferredPermissionPreset = registry.PreferredPermissionPreset(row.AgentProvider, launch.PreferredPreset, req.GetOptions())
	opts.NewSessionDefaultOptionIDs = launch.DefaultedIDs
	if err := guardAgentLaunch(&opts, guards.verify); err != nil {
		svc.AgentStartup.abandon(handle)
		return err
	}
	opts.ConfirmStartupPrompt = func(_ context.Context, prompt agent.StartupPrompt) (bool, error) {
		return false, fmt.Errorf("replacement startup requires confirmation (%s). Start this provider in a separate tab and complete its setup", prompt.Title)
	}
	svc.agentCleanups.claim(agentID)
	launchID := id.Generate()
	opts.ExtraEnv, _, err = svc.spawnControlIPC(string(tabKindAgent), row.ID, "", func(tabID string, cleanup func()) bool {
		return svc.agentCleanups.registerResource(tabID, controlIPCResource{cleanup: cleanup, launchID: launchID})
	}, func() ([]string, func(), error) {
		return svc.spawnAgentControlSocket(AgentSpawnInfo{
			UserID: owner, WorkerID: svc.WorkerID, TabID: row.ID,
			WorkingDir: row.WorkingDir, ControlLaunchID: launchID,
		})
	})
	if err != nil {
		svc.AgentStartup.abandon(handle)
		return err
	}
	svc.runAgentStartup(startupCtx, row, launch.Startup.Plan, opts, handle)
	if svc.Agents.AgentAlive(agentID) {
		return nil
	}
	latest, err := svc.getAgentByID(ctx, agentID)
	if err != nil {
		return err
	}
	return errors.New(cmp.Or(latest.StartupError, "the replacement provider stopped during startup"))
}

func (svc *Service) advanceFailoverState(ctx context.Context, operationID string, from, to int64, message string) error {
	changed, err := svc.Queries.UpdateAgentFailoverState(ctx, db.UpdateAgentFailoverStateParams{
		ID: operationID, PreviousState: from, NextState: to, ErrorText: message,
	})
	if err == nil && changed != 1 {
		return errors.New("the failover state changed before it could advance")
	}
	return err
}

func (svc *Service) hasFailoverAttempt(ctx context.Context, ownerID, attemptID string) bool {
	if svc.HubAuthorityID == "" {
		return false
	}
	owner, ok := userid.New(ownerID)
	if !ok {
		return true
	}
	_, err := svc.Queries.FindActiveAgentFailoverForAttempt(ctx, db.FindActiveAgentFailoverForAttemptParams{
		OwnerUserID: owner.String(), WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID, AgentID: attemptID,
	})
	return !errors.Is(err, sql.ErrNoRows)
}

func (svc *Service) failoverRegistrationMatches(row db.AgentFailover) bool {
	owner, ok := userid.New(row.OwnerUserID)
	return ok && callerIsWorkerOwner(svc, owner) && svc.WorkerID == row.WorkerID && svc.HubAuthorityID == row.HubAuthorityID
}

func (svc *Service) failoverInventory(ctx context.Context, owner userid.UserID, agentID string) (*v1.WorkerTabState, error) {
	result, err := svc.ListOwnedTabs(ctx)
	if err != nil {
		return nil, err
	}
	if !owner.Matches(result.GetOwnerUserId()) || !callerIsWorkerOwner(svc, owner) {
		return nil, errFailoverOwnerChanged
	}
	for _, hosted := range result.GetTabStates() {
		if hosted.GetTab().GetTabId() == agentID && hosted.GetTab().GetTabType() == v1.TabType_TAB_TYPE_AGENT {
			return hosted, nil
		}
	}
	return nil, nil
}

func (svc *Service) rollbackAgentFailover(ctx context.Context, row db.AgentFailover, message string) error {
	if !svc.failoverRegistrationMatches(row) {
		return errFailoverOwnerChanged
	}
	tab := &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_AGENT, TabId: row.NewAgentID}
	_, disposition := svc.closeRetiredTabWithPreproof(ctx, row.OwnerUserID, tab, keepWorktreeChoice, nil, requireFailoverRollback, true)
	if disposition != retirementComplete {
		return errors.New("the Worker has not finished closing the staged agent")
	}
	if err := svc.advanceFailoverState(ctx, row.ID, row.State, failoverRolledBack, message); err != nil {
		return err
	}
	svc.InputQueue.NotifyDependencyReady(row.OldAgentID)
	return nil
}

func (svc *Service) settleAgentFailover(ctx context.Context, row db.AgentFailover) (*v1.FailoverAgentResponse, error) {
	owner, ok := userid.New(row.OwnerUserID)
	if !ok || !svc.failoverRegistrationMatches(row) {
		return nil, errFailoverOwnerChanged
	}
	if row.State == failoverCompleted {
		response := &v1.FailoverAgentResponse{}
		return response, proto.Unmarshal(row.ResponsePayload, response)
	}
	if row.State == failoverRolledBack {
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: row.ErrorText}
	}
	if row.State == failoverPending {
		message := "replacement startup was interrupted before publication"
		if err := svc.rollbackAgentFailover(ctx, row, message); err != nil {
			return nil, err
		}
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: message}
	}
	if row.State == failoverStarted {
		if err := svc.advanceFailoverState(ctx, row.ID, failoverStarted, failoverPublishing, ""); err != nil {
			return nil, err
		}
		row.State = failoverPublishing
	}
	hubReceipt := &v1.ReplacePublishedTabResponse{}
	if row.State == failoverPublishing || len(row.ResponsePayload) == 0 {
		request := &v1.ReplacePublishedTabRequest{}
		if err := proto.Unmarshal(row.PublicationRequest, request); err != nil {
			return nil, err
		}
		var err error
		hubReceipt, err = svc.ReplacePublishedTab(ctx, request)
		if err != nil {
			if row.State == failoverPublishing && refusedPublication(err) != nil {
				if rollbackErr := svc.rollbackAgentFailover(ctx, row, err.Error()); rollbackErr != nil {
					return nil, rollbackErr
				}
				return nil, &rpcStatusError{code: codes.FailedPrecondition, message: err.Error()}
			}
			return nil, err
		}
		if hubReceipt.GetTab().GetTab().GetTabId() != row.NewAgentID || hubReceipt.GetTab().GetTab().GetTabType() != v1.TabType_TAB_TYPE_AGENT {
			return nil, errors.New("the Hub returned an unexpected replacement identity")
		}
		if !svc.failoverRegistrationMatches(row) {
			return nil, errFailoverOwnerChanged
		}
		if row.State == failoverPublishing {
			published, err := proto.Marshal(&v1.PublishTabResponse{Outcome: &v1.PublishTabResponse_Published{Published: hubReceipt.GetTab()}})
			if err != nil {
				return nil, err
			}
			if err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
				q := svc.Queries.WithTx(tx)
				changed, err := q.PublishTabCreation(ctx, db.PublishTabCreationParams{
					UserID: owner.String(), WorkerID: row.WorkerID, TabID: row.NewAgentID, State: creationPublished,
					State_2: creationPending, PublicationResult: published,
				})
				if err := expectFailoverWrite(changed, err); err != nil {
					return err
				}
				return expectFailoverWrite(q.UpdateAgentFailoverState(ctx, db.UpdateAgentFailoverStateParams{
					ID: row.ID, PreviousState: failoverPublishing, NextState: failoverReplaced,
				}))
			}); err != nil {
				return nil, err
			}
			row.State = failoverReplaced
		}
	}

	response, err := svc.settleFailoverTransfer(ctx, owner, row, hubReceipt.GetReparentedChildren())
	if err != nil {
		return nil, err
	}
	sourceTab := &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_AGENT, TabId: row.OldAgentID}
	if _, disposition := svc.closeRetiredTabWithPreproof(ctx, owner.String(), sourceTab, keepWorktreeChoice, nil, requireFailoverRetirement, true); disposition != retirementComplete {
		return nil, errors.New("the previous attempt has not finished closing")
	}

	observation := svc.beginArchiveObservation()
	defer observation.done()
	hosted, err := svc.failoverInventory(ctx, owner, row.NewAgentID)
	if err != nil {
		return nil, err
	}
	newTab := &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_AGENT, TabId: row.NewAgentID}
	if hosted == nil {
		if _, disposition := svc.closeRetiredTabWithPreproof(ctx, owner.String(), newTab, keepWorktreeChoice, nil, requireFailoverRetirement, true); disposition != retirementComplete {
			return nil, errors.New("the retired replacement has not finished closing")
		}
	} else {
		if _, err := svc.applyObservedTabArchiveState(ctx, hosted.GetArchiveState(), owner, []*v1.TabIdent{newTab}, observation); err != nil {
			return nil, err
		}
	}
	successor, err := svc.getAgentByID(ctx, row.NewAgentID)
	if err != nil {
		return nil, err
	}
	response.Agent = svc.agentToProto(&successor, svc.agentLivenessOf(&successor), nil)
	payload, err := proto.Marshal(response)
	if err != nil {
		return nil, err
	}
	if err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		if !svc.failoverRegistrationMatches(row) {
			return errFailoverOwnerChanged
		}
		q := svc.Queries.WithTx(tx)
		if hosted != nil {
			if err := expectFailoverWrite(q.CompletePublishedTabCreation(ctx, db.CompletePublishedTabCreationParams{
				UserID: owner.String(), WorkerID: row.WorkerID, TabID: row.NewAgentID, State: creationCommitted, State_2: creationPublished,
			})); err != nil {
				return err
			}
		}
		return expectFailoverWrite(q.FinishAgentFailover(ctx, db.FinishAgentFailoverParams{
			ID: row.ID, PreviousState: failoverReplaced, CompletedState: failoverCompleted, ResponsePayload: payload,
		}))
	}); err != nil {
		return nil, err
	}
	if hosted.GetArchiveState() == v1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE {
		svc.InputQueue.NotifyDependencyReady(row.NewAgentID)
	}
	svc.publishAgentTreeState(ctx, row.NewAgentID)
	return response, nil
}

func (svc *Service) settleFailoverTransfer(ctx context.Context, owner userid.UserID, row db.AgentFailover, reparentedChildren uint32) (*v1.FailoverAgentResponse, error) {
	unlock := svc.creations.lock(creationKey{owner.String(), failoverControlAncestryKey})
	defer unlock()
	response := &v1.FailoverAgentResponse{ReplacedAgentId: row.OldAgentID}
	if len(row.ResponsePayload) != 0 {
		if err := proto.Unmarshal(row.ResponsePayload, response); err != nil {
			return nil, err
		}
	} else {
		response.ReparentedChildren = reparentedChildren
		if err := svc.transferFailoverState(ctx, row, response); err != nil {
			return nil, err
		}
	}
	if ipc, ok := svc.ControlIPC.(interface {
		RewriteCallingAgent(userid.UserID, string, string, channel.CallingAgent)
	}); ok {
		ipc.RewriteCallingAgent(owner, row.WorkerID, row.OldAgentID, channel.CallingAgent{ID: row.NewAgentID, Provider: v1.AgentProvider(row.TargetProvider)})
	}
	return response, nil
}

func expectFailoverWrite(changed int64, err error) error {
	if err == nil && changed != 1 {
		return errors.New("the failover journal no longer matches its operation")
	}
	return err
}

func (svc *Service) transferFailoverState(ctx context.Context, row db.AgentFailover, response *v1.FailoverAgentResponse) error {
	owner, ok := userid.New(row.OwnerUserID)
	if !ok {
		return errFailoverOwnerChanged
	}
	browserRows, err := svc.Queries.ListWorkerTabPayloadsByUserAndType(ctx, db.ListWorkerTabPayloadsByUserAndTypeParams{
		UserID: owner.String(), TabType: int64(v1.TabType_TAB_TYPE_BROWSER),
	})
	if err != nil {
		return err
	}
	slices.SortFunc(browserRows, func(a, b db.WorkerTabPayload) int { return cmp.Compare(a.TabID, b.TabID) })
	browserUnlocks := make([]func(), 0, len(browserRows))
	defer func() {
		for _, unlock := range slices.Backward(browserUnlocks) {
			unlock()
		}
	}()
	for _, browserRow := range browserRows {
		browserUnlocks = append(browserUnlocks, svc.browserTabs.lock(browserRow.TabID))
	}
	updatedBrowsers := make(map[string]*v1.TabPayload)
	err = svc.InputQueue.MigrateQueueForFailover(ctx, row.OldAgentID, row.NewAgentID, func(tx *sql.Tx, transfer inputqueue.FailoverQueueTransfer) error {
		if !svc.failoverRegistrationMatches(row) {
			return errFailoverOwnerChanged
		}
		q := svc.Queries.WithTx(tx)
		if err := expectFailoverWrite(q.SetAgentAttemptSuccessor(ctx, db.SetAgentAttemptSuccessorParams{
			SourceID: row.OldAgentID, SuccessorID: row.NewAgentID,
		})); err != nil {
			return err
		}
		if err := svc.rewriteFailoverChildAncestry(ctx, q, owner, row); err != nil {
			return err
		}
		for _, candidate := range browserRows {
			browserRow, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner.String(), TabID: candidate.TabID})
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			payload, err := decodeTabPayload(browserRow.Payload)
			if err != nil {
				return err
			}
			browserPayload := payload.GetBrowser()
			if browserPayload.GetOwnerTabId() != row.OldAgentID && browserPayload.GetBoundAgentId() != row.OldAgentID {
				continue
			}
			if browserPayload.GetRevision() == math.MaxUint64 {
				return errors.New("the browser tab revision has reached its limit")
			}
			if session := svc.registeredBrowserSession(owner, browserRow.TabID); session != nil {
				session.SetController(v1.BrowserController_BROWSER_CONTROLLER_USER)
			}
			svc.browserTabs.cancelUses(owner, browserRow.TabID, errBrowserClosing, func(use *browserUse) bool { return use.delegated })
			if browserPayload.GetOwnerTabId() == row.OldAgentID {
				browserPayload.OwnerTabId = row.NewAgentID
			}
			if browserPayload.GetBoundAgentId() == row.OldAgentID {
				browserPayload.BoundAgentId = row.NewAgentID
			}
			browserPayload.Revision++
			encoded, err := proto.Marshal(payload)
			if err != nil {
				return err
			}
			if err := expectFailoverWrite(q.UpdateWorkerTabPayload(ctx, db.UpdateWorkerTabPayloadParams{
				UserID: owner.String(), TabID: browserRow.TabID, Payload: encoded,
			})); err != nil {
				return err
			}
			updatedBrowsers[browserRow.TabID] = payload
		}
		response.MigratedQueueItems = uint32(transfer.Migrated)
		response.UndeliveredQueueItems = uint32(transfer.Undelivered)
		payload, err := proto.Marshal(response)
		if err != nil {
			return err
		}
		return expectFailoverWrite(q.RecordAgentFailoverTransfer(ctx, db.RecordAgentFailoverTransferParams{
			ID: row.ID, ExpectedState: failoverReplaced, ResponsePayload: payload,
		}))
	})
	if err != nil {
		return err
	}
	for tabID, payload := range updatedBrowsers {
		if p := payload.GetBrowser(); p.GetProfileId() != "" {
			if session := svc.registeredBrowserSession(owner, tabID); session != nil {
				session.SetProfileBinding(p.GetBoundAgentId())
			}
		}
		svc.TabPayloads.publishRegistered(owner, tabID, payload)
	}
	return nil
}

func (svc *Service) rewriteFailoverChildAncestry(ctx context.Context, q *db.Queries, ownerID userid.UserID, row db.AgentFailover) error {
	owner, ok := userid.OwnerFilter(ownerID)
	if !ok {
		return errFailoverOwnerChanged
	}
	replacement := channel.CallingAgent{ID: row.NewAgentID, Provider: v1.AgentProvider(row.TargetProvider)}
	replace := func(ancestry channel.CallingAgents) bool {
		for i := range ancestry {
			if ancestry[i].ID == row.OldAgentID {
				ancestry[i] = replacement
				return true
			}
		}
		return false
	}
	agents, err := q.ListFailoverAgentAncestry(ctx, db.ListFailoverAgentAncestryParams{
		OwnerUserID: owner, WorkerID: row.WorkerID, TabType: int64(v1.TabType_TAB_TYPE_AGENT),
	})
	if err != nil {
		return err
	}
	for _, child := range agents {
		if replace(child.OpenedByAgents) {
			if err := q.RewriteFailoverAgentAncestry(ctx, db.RewriteFailoverAgentAncestryParams{ID: child.ID, OpenedByAgents: child.OpenedByAgents}); err != nil {
				return err
			}
		}
	}
	terminals, err := q.ListFailoverTerminalAncestry(ctx, db.ListFailoverTerminalAncestryParams{
		OwnerUserID: owner, WorkerID: row.WorkerID, TabType: int64(v1.TabType_TAB_TYPE_TERMINAL),
	})
	if err != nil {
		return err
	}
	for _, child := range terminals {
		if replace(child.OpenedByAgents) {
			if err := q.RewriteFailoverTerminalAncestry(ctx, db.RewriteFailoverTerminalAncestryParams{ID: child.ID, OpenedByAgents: child.OpenedByAgents}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (svc *Service) recoverAgentFailovers(ctx context.Context, ownerID string) error {
	if svc.HubAuthorityID == "" || svc.ReplacePublishedTab == nil || svc.ListOwnedTabs == nil {
		return nil
	}
	owner, ok := userid.New(ownerID)
	if !ok {
		return errFailoverOwnerChanged
	}
	rows, err := svc.Queries.ListActiveAgentFailovers(ctx, db.ListActiveAgentFailoversParams{
		OwnerUserID: owner.String(), WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID,
	})
	if err != nil {
		return err
	}
	var failures error
	for _, row := range rows {
		unlock := svc.creations.lock(creationKey{owner.String(), "failover-request:" + row.RequestID})
		current, err := svc.Queries.GetAgentFailoverByRequestID(ctx, db.GetAgentFailoverByRequestIDParams{
			OwnerUserID: owner.String(), WorkerID: row.WorkerID, HubAuthorityID: row.HubAuthorityID, RequestID: row.RequestID,
		})
		if err == nil {
			_, err = svc.settleAgentFailover(ctx, current)
		}
		unlock()
		if err != nil {
			if _, ok := errors.AsType[*rpcStatusError](err); !ok {
				failures = errors.Join(failures, err)
			}
		}
	}
	return failures
}
