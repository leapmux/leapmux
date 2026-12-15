package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

const (
	maxPrivateClientIDBytes       = 255
	maxInlineControlPayloadBytes  = 64 * 1024
	defaultPeerControlOriginLabel = "cli"
	privateSnapshotBatchSize      = 500
)

type terminalLiveSignal struct {
	ptyTitle string
	progress *leapmuxv1.TerminalProgress
}

func validatePrivateClientID(clientID string) error {
	if len(clientID) > maxPrivateClientIDBytes {
		return fmt.Errorf("client_id exceeds %d bytes", maxPrivateClientIDBytes)
	}
	if strings.ContainsRune(clientID, '\x00') {
		return errors.New("client_id must not contain NUL bytes")
	}
	return nil
}

func validatePrivateClientMeta(clientID string, clientSeq uint64) error {
	if err := validatePrivateClientID(clientID); err != nil {
		return err
	}
	if clientSeq > math.MaxInt64 {
		return errors.New("client_seq exceeds int64 range")
	}
	return nil
}

// registerActiveControlDelivery records an in-flight control delivery in RAM
// before claimControlResponseAnswer commits, returning an idempotent cleanup
// function. Empty originClientID defaults to "cli" so peers still see an
// active peer indicator.
func (svc *Service) registerActiveControlDelivery(deliveryID, originClientID string) func() {
	if deliveryID == "" {
		return func() {}
	}
	if originClientID == "" {
		originClientID = defaultPeerControlOriginLabel
	}
	svc.activeControlDeliveriesMu.Lock()
	if svc.activeControlDeliveries == nil {
		svc.activeControlDeliveries = make(map[string]string)
	}
	svc.activeControlDeliveries[deliveryID] = originClientID
	svc.activeControlDeliveriesMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			svc.activeControlDeliveriesMu.Lock()
			delete(svc.activeControlDeliveries, deliveryID)
			svc.activeControlDeliveriesMu.Unlock()
		})
	}
}

func (svc *Service) activeControlDeliveryOrigin(deliveryID string) (string, bool) {
	if deliveryID == "" {
		return "", false
	}
	svc.activeControlDeliveriesMu.Lock()
	defer svc.activeControlDeliveriesMu.Unlock()
	origin, ok := svc.activeControlDeliveries[deliveryID]
	return origin, ok
}

func (svc *Service) setTerminalLivePtyTitle(terminalID, title string) {
	svc.terminalLiveSignalsMu.Lock()
	if svc.terminalLiveSignals == nil {
		svc.terminalLiveSignals = make(map[string]terminalLiveSignal)
	}
	cur := svc.terminalLiveSignals[terminalID]
	cur.ptyTitle = title
	svc.terminalLiveSignals[terminalID] = cur
	svc.terminalLiveSignalsMu.Unlock()
}

func (svc *Service) setTerminalLiveProgress(terminalID string, progress *leapmuxv1.TerminalProgress) {
	svc.terminalLiveSignalsMu.Lock()
	if svc.terminalLiveSignals == nil {
		svc.terminalLiveSignals = make(map[string]terminalLiveSignal)
	}
	cur := svc.terminalLiveSignals[terminalID]
	if progress == nil || progress.GetState() == leapmuxv1.TerminalProgress_STATE_UNSPECIFIED {
		cur.progress = nil
	} else {
		cur.progress = proto.CloneOf(progress)
	}
	svc.terminalLiveSignals[terminalID] = cur
	svc.terminalLiveSignalsMu.Unlock()
}

func (svc *Service) clearTerminalLiveSignals(terminalID string) {
	svc.terminalLiveSignalsMu.Lock()
	delete(svc.terminalLiveSignals, terminalID)
	svc.terminalLiveSignalsMu.Unlock()
}

func (svc *Service) terminalLiveSignalOf(terminalID string) terminalLiveSignal {
	svc.terminalLiveSignalsMu.Lock()
	defer svc.terminalLiveSignalsMu.Unlock()
	cur := svc.terminalLiveSignals[terminalID]
	if cur.progress != nil {
		cur.progress = proto.CloneOf(cur.progress)
	}
	return cur
}

// buildAgentControlRequestWithOrigin constructs one AgentControlRequest proto,
// stamping origin_client_id only when the request is PENDING and its deliveryID
// is actively tracked in RAM. When capInlinePayload is true, payloads larger
// than 64 KiB are omitted inline with payload_truncated=true while always
// populating the parsed ControlPrompt from the full payload.
func (svc *Service) buildAgentControlRequestWithOrigin(
	plugin agent.Provider,
	agentID string,
	provider leapmuxv1.AgentProvider,
	request agent.ControlRequest,
	claimToken string,
	capInlinePayload bool,
) (*leapmuxv1.AgentControlRequest, error) {
	state, originClientID, stateErr := svc.controlResponseStateAndOrigin(bgCtx(), agentID, request.RequestID, claimToken)
	prompt := controlRequestPrompt(svc.Output.queries, plugin, agentID, request)
	payload := request.Payload
	truncated := false
	if capInlinePayload && len(payload) > maxInlineControlPayloadBytes {
		payload = nil
		truncated = true
	}
	return &leapmuxv1.AgentControlRequest{
		Prompt:           prompt,
		ResponseState:    state,
		AgentSessionId:   request.AgentSessionID,
		RequestId:        request.RequestID,
		Payload:          payload,
		SourceSeq:        request.SourceSeq,
		AgentProvider:    provider,
		ClaimToken:       claimToken,
		NonBlocking:      request.NonBlocking,
		OriginClientId:   originClientID,
		PayloadTruncated: truncated,
	}, stateErr
}

func (svc *Service) controlResponseStateAndOrigin(
	ctx context.Context,
	agentID, requestID, claimToken string,
) (leapmuxv1.ControlResponseState, string, error) {
	answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
	})
	if err == nil {
		state, convErr := controlDeliveryResponseState(answer.State)
		if convErr != nil {
			return state, "", convErr
		}
		var origin string
		if answer.State == storedStatePending {
			origin, _ = svc.activeControlDeliveryOrigin(answer.DeliveryID)
		}
		return state, origin, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", err
	}
	request, found, lookupErr := svc.Output.controls.lookup(ctx, svc.Queries, agentID, requestID)
	if lookupErr != nil {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, "", lookupErr
	}
	if !found || request.ClaimToken != claimToken {
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, "", nil
	}
	return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, "", nil
}

// buildAgentControlsList builds the active control list for one agent by
// merging live pending requests (blocking in-memory + SQLite control_requests)
// with unfinalized DELIVERED rows from control_response_answers. Gone PENDING
// or UNCERTAIN answer rows are never resurrected.
func (svc *Service) buildAgentControlsList(
	ctx context.Context,
	agentID string,
	provider leapmuxv1.AgentProvider,
	capInlinePayload bool,
) ([]*leapmuxv1.AgentControlRequest, error) {
	rows, err := svc.Output.ListControlRequests(ctx, agentID)
	if err != nil {
		return nil, err
	}
	plugin := svc.Agents.Registry().Plugin(provider)
	seen := make(map[controlRequestInstance]struct{}, len(rows))
	out := make([]*leapmuxv1.AgentControlRequest, 0, len(rows))
	for _, row := range rows {
		seen[controlRequestInstance{RequestID: row.RequestID, ClaimToken: row.ClaimToken}] = struct{}{}
		item, stateErr := svc.buildAgentControlRequestWithOrigin(plugin, agentID, provider, row.controlRequest(), row.ClaimToken, capInlinePayload)
		if stateErr != nil {
			slog.Warn("control state read failed while building agent controls", "agent_id", agentID, "request_id", row.RequestID, "error", stateErr)
		}
		out = append(out, item)
	}
	answers, err := svc.Queries.ListControlResponsesAwaitingRecording(ctx, db.ListControlResponsesAwaitingRecordingParams{
		AgentID: agentID,
		State:   storedStateDelivered,
	})
	if err != nil {
		return out, err
	}
	for _, answer := range answers {
		key := controlRequestInstance{RequestID: answer.RequestID, ClaimToken: answer.ClaimToken}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		ansPlugin := svc.Agents.Registry().Plugin(answer.AgentProvider)
		item, stateErr := svc.buildAgentControlRequestWithOrigin(
			ansPlugin, agentID, answer.AgentProvider,
			storedControlFromAnswer(answer).controlRequest(),
			answer.ClaimToken,
			capInlinePayload,
		)
		if stateErr != nil {
			slog.Warn("control answer state read failed while building agent controls", "agent_id", agentID, "request_id", answer.RequestID, "error", stateErr)
		}
		out = append(out, item)
	}
	return out, nil
}

// publishAgentControls reloads the active controls for agentID and publishes
// AgentControlsState onto PrivateEvents under the entity publish stripe.
func (svc *Service) publishAgentControls(ctx context.Context, agentID string) {
	if svc == nil || svc.PrivateEvents == nil || svc.Queries == nil || agentID == "" {
		return
	}
	owner := svc.RegisteredBy()
	if owner.IsZero() {
		return
	}
	unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS, agentID)
	defer unlock()

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ClosedAt.Valid) {
		svc.PrivateEvents.PublishAgentControls(owner, agentID, nil)
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read agent for controls publish", "agent_id", agentID, "error", err)
		}
		return
	}
	controls, err := svc.buildAgentControlsList(ctx, agentID, row.AgentProvider, true)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to build agent controls state", "agent_id", agentID, "error", err)
		}
		return
	}
	svc.PrivateEvents.PublishAgentControls(owner, agentID, controls)
}

func (svc *Service) agentStateLevel(ctx context.Context, a *db.Agent, rootCache map[string]*db.Agent) *leapmuxv1.AgentStateLevel {
	var rootAgentID string
	var acceptsMessages, acceptsInterrupt bool
	if a.ParentAgentID.Valid {
		plugin := svc.Agents.Registry().Plugin(a.AgentProvider)
		capabilities := plugin.ChildCapabilities(parseOptions(a.Options))
		acceptsMessages = capabilities.AcceptsMessages
		acceptsInterrupt = capabilities.AcceptsInterrupt
		rootAgentID = svc.rootAgentIDFor(ctx, a.ID)
	} else {
		acceptsMessages = true
		acceptsInterrupt = true
		rootAgentID = a.ID
	}

	live := svc.agentLivenessOf(a)
	if live.running && !svc.agentMayReportActive(rootAgentID) {
		live.running = false
	}
	derived := deriveAgentStatus(a, live)

	root := a
	if a.ParentAgentID.Valid && rootAgentID != "" && rootAgentID != a.ID {
		if cached, ok := rootCache[rootAgentID]; ok && cached != nil {
			root = cached
		} else if row, err := svc.Queries.GetAgentByID(ctx, rootAgentID); err == nil {
			rootCopy := row
			root = &rootCopy
			if rootCache != nil {
				rootCache[rootAgentID] = root
			}
		}
	}

	startupError := derived.startupError
	var scratchID string
	var additionalDirs []string
	roots, err := storedAgentDirectories(*root)
	if err != nil {
		startupError = err.Error()
	} else {
		scratchID = roots.ScratchID
		additionalDirs = roots.AdditionalDirs
	}

	activity, bgRows := svc.Output.agentActivityWithRowsCtx(ctx, a.ID, rootAgentID)
	publishedState, settleSeq, lastSettleCause, lastSettleToolUses := svc.Output.AgentPublishedActivityMeta(a.ID, rootAgentID)

	var todoTotal, todoCompleted int32
	if todos, todoErr := svc.Output.LoadTodos(ctx, a.ID); todoErr == nil {
		todoTotal = int32(len(todos))
		for i := range todos {
			if todos[i].Status == todoevents.StatusCompleted {
				todoCompleted++
			}
		}
	}

	var bgTaskTotal int32
	if !a.ParentAgentID.Valid {
		bgTaskTotal = int32(len(bgRows))
	}

	var gitToplevel string
	if svc.GitRepos != nil {
		gitToplevel = svc.GitRepos.ToplevelForDir(a.WorkingDir)
	}

	level := &leapmuxv1.AgentStateLevel{
		AgentId:                a.ID,
		Provider:               a.AgentProvider,
		Status:                 derived.status,
		PublishedActivityState: publishedState,
		SettleSeq:              settleSeq,
		LastSettleCause:        lastSettleCause,
		LastSettleToolUses:     lastSettleToolUses,
		Title:                  a.Title,
		TitleAutoGenerated:     a.TitleAutoGenerated != 0,
		WorkingDir:             a.WorkingDir,
		GitToplevel:            gitToplevel,
		AgentSessionId:         a.AgentSessionID,
		SpawnedByAgentId:       a.SpawnedByAgentID,
		StartupError:           startupError,
		StartupMessage:         derived.startupMessage,
		StartupPrompt:          derived.startupPrompt,
		AcceptsMessages:        acceptsMessages,
		AcceptsInterrupt:       acceptsInterrupt,
		RootAgentId:            rootAgentID,
		QueuedInputDispatch:    svc.queuedInputDispatch(a, live.running),
		ForkedFromAgentId:      a.ForkedFromAgentID,
		SupportsFork:           svc.agentSupportsFork(a),
		ResumeHandle:           a.ResumeHandle,
		PermissionPresets:      svc.Agents.Registry().PermissionPresets(a.AgentProvider),
		ScratchId:              scratchID,
		AdditionalDirs:         additionalDirs,
		CreatedAt:              timefmt.Format(a.CreatedAt.Time),
		MessageSeqHwm:          a.MessageSeqHwm,
		ReadSeq:                a.ReadSeq,
		Goal:                   svc.Output.GoalSnapshotFrom(GoalColumnsOfAgent(*a)).Proto(svc.Output.SupportedGoalActions(a.ID)),
		TodoTotal:              todoTotal,
		TodoCompleted:          todoCompleted,
		BgTaskTotal:            bgTaskTotal,
		BgTaskActive:           activity.ActiveTasks,
		PlanFilePath:           a.PlanFilePath,
		PlanTitle:              a.PlanTitle,
		WorkspaceArchived:      a.WorkspaceArchived,
	}
	if a.ParentAgentID.Valid {
		level.ParentAgentId = a.ParentAgentID.String
		level.SpawnSpanId = a.SpawnSpanID
		level.ProviderChildKey = a.ProviderChildKey
		level.BackgroundTaskStatus = leapmuxv1.BackgroundTaskStatus(activity.TaskStatus)
	}
	if a.PendingPermissionPreset.Valid {
		preset := leapmuxv1.PermissionPresetKind(a.PendingPermissionPreset.Int64)
		level.PendingPermissionPreset = &preset
	}
	if a.ReadAt.Valid {
		level.ReadAtMs = a.ReadAt.Time.UnixMilli()
	}
	return level
}

// publishAgentState reloads the latest committed agent row under its publish
// stripe and publishes AgentStateLevel (or AgentStateRemoved if closed/gone)
// to PrivateEvents.
func (svc *Service) publishAgentState(ctx context.Context, agentID, clientID string, clientSeq uint64) {
	if svc == nil || svc.PrivateEvents == nil || svc.Queries == nil || agentID == "" {
		return
	}
	owner := svc.RegisteredBy()
	if owner.IsZero() {
		return
	}
	unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, agentID)
	defer unlock()

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ClosedAt.Valid) {
		svc.PrivateEvents.PublishAgentRemoved(owner, agentID)
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read agent for state publish", "agent_id", agentID, "error", err)
		}
		return
	}
	level := svc.agentStateLevel(ctx, &row, nil)
	svc.PrivateEvents.PublishAgentState(owner, level, clientID, clientSeq)
	if level.GitToplevel == "" && row.WorkingDir != "" && svc.GitRepos != nil {
		svc.GitRepos.TriggerRefresh(row.WorkingDir)
	}
}

func (svc *Service) terminalStateLevel(rec *terminalRecord, generation uint64) *leapmuxv1.TerminalStateLevel {
	title := rec.Title
	workingDir := rec.WorkingDir
	shellStartDir := rec.ShellStartDir
	if meta, ok := svc.Terminals.GetMeta(rec.ID); ok {
		if meta.Title != "" {
			title = meta.Title
		}
		if meta.WorkingDir != "" {
			workingDir = meta.WorkingDir
		}
		if meta.ShellStartDir != "" {
			shellStartDir = meta.ShellStartDir
		}
	}
	state := svc.deriveTerminalStatus(rec)
	liveSig := svc.terminalLiveSignalOf(rec.ID)
	var gitToplevel string
	if svc.GitRepos != nil {
		gitToplevel = svc.GitRepos.ToplevelForDir(gitutil.ResolveGitDir(shellStartDir, workingDir))
	}
	return &leapmuxv1.TerminalStateLevel{
		TerminalId:        rec.ID,
		IsQuake:           rec.IsQuake,
		Status:            state.status,
		ExitCode:          state.exitCode,
		Title:             title,
		PtyTitle:          liveSig.ptyTitle,
		WorkingDir:        workingDir,
		ShellStartDir:     shellStartDir,
		GitToplevel:       gitToplevel,
		Shell:             rec.Shell,
		StartupError:      state.startupError,
		StartupMessage:    state.startupMessage,
		ShellInstanceId:   state.shellInstanceID,
		Progress:          liveSig.progress,
		Generation:        generation,
		WorkspaceArchived: rec.WorkspaceArchived,
	}
}

func (svc *Service) publishTerminalState(ctx context.Context, terminalID, clientID string, clientSeq uint64) {
	if svc == nil || svc.PrivateEvents == nil || terminalID == "" {
		return
	}
	owner := svc.RegisteredBy()
	if owner.IsZero() {
		return
	}
	unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, terminalID)
	defer unlock()

	if svc.QuakeTerminals != nil {
		if q, ok := svc.QuakeTerminals.Get(terminalID); ok {
			rec := terminalRecordFromQuake(q)
			level := svc.terminalStateLevel(&rec, q.generation)
			svc.PrivateEvents.PublishTerminalState(owner, level, clientID, clientSeq)
			if level.GitToplevel == "" && svc.GitRepos != nil {
				svc.GitRepos.TriggerRefresh(gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir))
			}
			return
		}
	}
	if svc.Queries == nil {
		return
	}
	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ClosedAt.Valid) {
		isQuake := svc.QuakeTerminals != nil && svc.QuakeTerminals.IsKnownQuake(terminalID)
		svc.PrivateEvents.PublishTerminalRemoved(owner, terminalID, isQuake)
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read terminal for state publish", "terminal_id", terminalID, "error", err)
		}
		return
	}
	rec := terminalRecordFromDB(row)
	level := svc.terminalStateLevel(&rec, 0)
	svc.PrivateEvents.PublishTerminalState(owner, level, clientID, clientSeq)
	if level.GitToplevel == "" && svc.GitRepos != nil {
		svc.GitRepos.TriggerRefresh(gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir))
	}
}

// privateDomainAllowed reports whether caller holds the required read scope to
// explicitly request domain in WatchWorkerPrivateEventsRequest.domains.
func privateDomainAllowed(caller channel.Caller, domain leapmuxv1.WorkerStateDomain) bool {
	switch domain {
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS:
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_AGENT)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS:
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION:
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_AGENT) ||
			callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_WRITE) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_WRITE) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_AGENT) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_GIT_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS:
		return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	default:
		return false
	}
}

// privateEventVisible reports whether this stream's caller may see evt.
// Every WorkerStateUpdate and WorkerLiveCommand variant has an explicit rule;
// unknown or empty variants fail closed. TestPrivateEventVisibleCoversEveryEventKind
// enforces completeness by reflection over both oneofs.
func privateEventVisible(caller channel.Caller, evt *leapmuxv1.WorkerPrivateEvent) bool {
	if evt == nil {
		return false
	}
	switch payload := evt.GetPayload().(type) {
	case *leapmuxv1.WorkerPrivateEvent_StateUpdate:
		return stateUpdateVisible(caller, payload.StateUpdate)
	case *leapmuxv1.WorkerPrivateEvent_Command:
		return liveCommandVisible(caller, payload.Command)
	default:
		return false
	}
}

func stateUpdateVisible(caller channel.Caller, u *leapmuxv1.WorkerStateUpdate) bool {
	if u == nil {
		return false
	}
	switch v := u.GetUpdate().(type) {
	case *leapmuxv1.WorkerStateUpdate_BootstrapComplete:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
	case *leapmuxv1.WorkerStateUpdate_WorkerIdentity:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
	case *leapmuxv1.WorkerStateUpdate_AgentState,
		*leapmuxv1.WorkerStateUpdate_AgentRemoved,
		*leapmuxv1.WorkerStateUpdate_AgentControls,
		*leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision:
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_AGENT)
	case *leapmuxv1.WorkerStateUpdate_TerminalState:
		if v.TerminalState.GetIsQuake() {
			return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) &&
				callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
		}
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case *leapmuxv1.WorkerStateUpdate_TerminalRemoved:
		if v.TerminalRemoved.GetIsQuake() {
			return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) &&
				callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
		}
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case *leapmuxv1.WorkerStateUpdate_TabAttention:
		tabType := v.TabAttention.GetTab().GetTabType()
		if !isAttentionTabType(tabType) {
			return false
		}
		return callerReadsTabType(caller, tabType)
	case *leapmuxv1.WorkerStateUpdate_GitRepo:
		return caller.Allows(leapmuxv1.Scope_SCOPE_GIT_READ)
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRegistered:
		tabType, err := tabPayloadType(v.TabPayloadRegistered.GetPayload())
		if err != nil {
			return false
		}
		return callerReadsTabType(caller, tabType)
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRevoked:
		tabType := v.TabPayloadRevoked.GetTabType()
		if tabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_ARTIFACT)
		}
		if tabType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ)
		}
		return callerReadsTabType(caller, tabType) || caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ)
	case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return callerReadsTabView(caller, v.TabStatusChanged.GetTabType())
	case *leapmuxv1.WorkerStateUpdate_TabTunnelsChanged:
		return caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_AGENT) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case *leapmuxv1.WorkerStateUpdate_SshHostsChanged:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
	case *leapmuxv1.WorkerStateUpdate_UserNotificationCleared:
		return notificationDestinationVisible(caller, v.UserNotificationCleared.GetDestination())
	case *leapmuxv1.WorkerStateUpdate_TabCloseFinished:
		return callerMaySeeCloseOutcome(caller, v.TabCloseFinished)
	case *leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady:
		return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	default:
		return false
	}
}

func liveCommandVisible(caller channel.Caller, c *leapmuxv1.WorkerLiveCommand) bool {
	if c == nil {
		return false
	}
	switch v := c.GetCommand().(type) {
	case *leapmuxv1.WorkerLiveCommand_QuakePanelCommand:
		return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) &&
			callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case *leapmuxv1.WorkerLiveCommand_UserNotification:
		return notificationDestinationVisible(caller, v.UserNotification.GetDestination())
	case *leapmuxv1.WorkerLiveCommand_TabRevealCommand:
		return callerReadsTabView(caller, v.TabRevealCommand.GetTabType())
	case *leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged:
		return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	case *leapmuxv1.WorkerLiveCommand_AgentTurnEnd,
		*leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged:
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_AGENT)
	case *leapmuxv1.WorkerLiveCommand_TerminalSignal:
		if v.TerminalSignal.GetIsQuake() {
			return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) &&
				callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
		}
		return callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	default:
		return false
	}
}

// buildPrivateEventsSnapshot assembles the initial Option 1b bootstrap snapshot
// for WatchWorkerPrivateEvents. Immediately before reading each domain's store,
// it snapshots PrivateEvents.SnapshotDomainVersions(domain) so SnapshotAndSubscribe
// can replay only mutations committed after that domain's read. It performs
// batched SQLite reads (never N+1) and runs zero git subprocesses.
func (svc *Service) buildPrivateEventsSnapshot(
	ctx context.Context,
	caller channel.Caller,
	opts PrivateSubscribeOptions,
) PrivateSnapshotResult {
	res := PrivateSnapshotResult{
		Versions: make(map[privateStateKey]uint64),
	}
	wantDomain := func(d leapmuxv1.WorkerStateDomain) bool {
		if len(opts.Domains) > 0 && !opts.Domains[d] {
			return false
		}
		return privateDomainAllowed(caller, d)
	}
	captureVersions := func(d leapmuxv1.WorkerStateDomain) {
		maps.Copy(res.Versions, svc.PrivateEvents.SnapshotDomainVersions(d))
	}
	appendVisible := func(u *leapmuxv1.WorkerStateUpdate) {
		if u == nil {
			return
		}
		if opts.Visible != nil {
			probe := &leapmuxv1.WorkerPrivateEvent{
				Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: u},
			}
			if !opts.Visible(probe) {
				return
			}
		}
		res.Updates = append(res.Updates, u)
	}

	// 1. Worker identity.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO)
		appendVisible(&leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_WorkerIdentity{
				WorkerIdentity: &leapmuxv1.WorkerIdentityState{Name: svc.DisplayName()},
			},
		})
	}

	// Determine open agent and terminal IDs once if any of AGENTS / CONTROLS /
	// TERMINALS / ATTENTION need them.
	needAgents := wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	needControls := wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	needTerminals := wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS)
	needAttention := wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION)

	var openAgentIDs []string
	var openAgents []db.Agent
	if (needAgents || needControls || (needAttention && callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_AGENT))) && svc.Queries != nil {
		if needAgents {
			captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
		}
		if needControls {
			captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
		}
		ids, err := svc.Queries.ListAllOpenAgentIDs(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("private snapshot: list open agent IDs failed", "error", err)
			}
		} else {
			if len(opts.AgentIDs) > 0 {
				filtered := make([]string, 0, min(len(ids), len(opts.AgentIDs)))
				for _, id := range ids {
					if opts.AgentIDs[id] {
						filtered = append(filtered, id)
					}
				}
				ids = filtered
			}
			openAgentIDs = ids
			if (needAgents || needControls) && len(openAgentIDs) > 0 {
				for start := 0; start < len(openAgentIDs); start += privateSnapshotBatchSize {
					end := min(start+privateSnapshotBatchSize, len(openAgentIDs))
					batch, batchErr := svc.Queries.ListAgentsByIDs(ctx, openAgentIDs[start:end])
					if batchErr != nil {
						if ctx.Err() == nil {
							slog.Warn("private snapshot: list agents batch failed", "error", batchErr)
						}
						break
					}
					openAgents = append(openAgents, batch...)
				}
			}
		}
	}

	if needAgents && len(openAgents) > 0 {
		rootCache := make(map[string]*db.Agent, len(openAgents))
		for i := range openAgents {
			if !openAgents[i].ParentAgentID.Valid {
				rootCache[openAgents[i].ID] = &openAgents[i]
			}
		}
		var coldGitDirs []string
		for i := range openAgents {
			level := svc.agentStateLevel(ctx, &openAgents[i], rootCache)
			appendVisible(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level},
			})
			if level.GitToplevel == "" && openAgents[i].WorkingDir != "" {
				coldGitDirs = append(coldGitDirs, openAgents[i].WorkingDir)
			}
		}
		if len(coldGitDirs) > 0 && svc.GitRepos != nil {
			svc.GitRepos.TriggerDirs(coldGitDirs)
		}
	}

	if needControls && len(openAgents) > 0 {
		for i := range openAgents {
			controls, err := svc.buildAgentControlsList(ctx, openAgents[i].ID, openAgents[i].AgentProvider, true)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("private snapshot: build agent controls failed", "agent_id", openAgents[i].ID, "error", err)
				}
				continue
			}
			if len(controls) == 0 {
				continue
			}
			appendVisible(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
					AgentControls: &leapmuxv1.AgentControlsState{
						AgentId:  openAgents[i].ID,
						Requests: controls,
					},
				},
			})
		}
	}

	// Terminals (SQLite open rows + in-memory Quake terminals when caller holds
	// both terminal:read and file:read).
	var openTerminalIDs []string
	if (needTerminals || (needAttention && callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL))) && svc.Queries != nil {
		if needTerminals {
			captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS)
		}
		ids, err := svc.Queries.ListAllOpenTerminalIDs(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("private snapshot: list open terminal IDs failed", "error", err)
			}
		} else {
			if len(opts.TerminalIDs) > 0 {
				filtered := make([]string, 0, min(len(ids), len(opts.TerminalIDs)))
				for _, id := range ids {
					if opts.TerminalIDs[id] {
						filtered = append(filtered, id)
					}
				}
				ids = filtered
			}
			openTerminalIDs = ids
			if needTerminals && len(openTerminalIDs) > 0 {
				var coldGitDirs []string
				for start := 0; start < len(openTerminalIDs); start += privateSnapshotBatchSize {
					end := min(start+privateSnapshotBatchSize, len(openTerminalIDs))
					batch, batchErr := svc.Queries.ListTerminalsByIDs(ctx, openTerminalIDs[start:end])
					if batchErr != nil {
						if ctx.Err() == nil {
							slog.Warn("private snapshot: list terminals batch failed", "error", batchErr)
						}
						break
					}
					for i := range batch {
						rec := terminalRecordFromDB(batch[i])
						level := svc.terminalStateLevel(&rec, 0)
						appendVisible(&leapmuxv1.WorkerStateUpdate{
							Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level},
						})
						if level.GitToplevel == "" {
							if dir := gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir); dir != "" {
								coldGitDirs = append(coldGitDirs, dir)
							}
						}
					}
				}
				if len(coldGitDirs) > 0 && svc.GitRepos != nil {
					svc.GitRepos.TriggerDirs(coldGitDirs)
				}
			}
		}
		if needTerminals && svc.QuakeTerminals != nil &&
			caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) &&
			callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL) {
			var coldQuakeDirs []string
			for _, q := range svc.QuakeTerminals.ListOpen() {
				if len(opts.TerminalIDs) > 0 && !opts.TerminalIDs[q.ID] {
					continue
				}
				rec := terminalRecordFromQuake(q)
				level := svc.terminalStateLevel(&rec, q.generation)
				appendVisible(&leapmuxv1.WorkerStateUpdate{
					Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level},
				})
				if level.GitToplevel == "" {
					if dir := gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir); dir != "" {
						coldQuakeDirs = append(coldQuakeDirs, dir)
					}
				}
			}
			if len(coldQuakeDirs) > 0 && svc.GitRepos != nil {
				svc.GitRepos.TriggerDirs(coldQuakeDirs)
			}
		}
	}

	// Needs Attention rows for ALL open agent and terminal tabs (including
	// already-acknowledged rows where ack_seq == attention_seq).
	if needAttention {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION)
		var attAgentIDs, attTermIDs []string
		if callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_AGENT) {
			attAgentIDs = openAgentIDs
		}
		if callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL) {
			attTermIDs = openTerminalIDs
		}
		attItems, err := svc.SnapshotTabAttention(ctx, attAgentIDs, attTermIDs)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("private snapshot: read tab attention failed", "error", err)
			}
		} else {
			for _, item := range attItems {
				appendVisible(&leapmuxv1.WorkerStateUpdate{
					Update: &leapmuxv1.WorkerStateUpdate_TabAttention{TabAttention: item},
				})
			}
		}
	}

	// Git repo cache (purely in-memory O(1), zero git commands).
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS) && svc.GitRepos != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS)
		for _, repo := range svc.GitRepos.Snapshot() {
			appendVisible(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_GitRepo{GitRepo: repo},
			})
		}
	}

	// Tab payloads.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS) && svc.TabPayloads != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
		payloads, err := svc.TabPayloads.SnapshotForOwner(ctx, caller.UserID)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("failed to read the tab payloads for a private-event bootstrap", "error", err)
			}
		} else {
			for _, u := range payloads {
				appendVisible(u)
			}
		}
	}

	// Tab statuses.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES) && svc.TabStatuses != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES)
		for _, u := range svc.TabStatuses.snapshotFor(caller.UserID) {
			appendVisible(u)
		}
	}

	// Tab tunnels.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS) && svc.TabTunnels != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS)
		for _, u := range svc.TabTunnels.snapshotFor(caller.UserID) {
			appendVisible(u)
		}
	}

	// SSH hosts.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
		for _, u := range svc.snapshotSshHostsForPrivateEvents(ctx, caller.UserID) {
			appendVisible(u)
		}
	}

	// Tab close outcomes.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES) && svc.closeOutcomes != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES)
		for _, u := range svc.closeOutcomes.replay(caller.UserID) {
			appendVisible(u)
		}
	}

	// Artifact revision subscription readiness.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS) &&
		isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS)
		appendVisible(&leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady{
				ArtifactRevisionSubscriptionReady: &leapmuxv1.ArtifactRevisionSubscriptionReady{},
			},
		})
	}

	return res
}
