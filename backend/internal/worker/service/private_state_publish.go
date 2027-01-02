package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	maxInlineControlPayloadBytes  = 64 * 1024
	defaultPeerControlOriginLabel = "cli"
	privateSnapshotBatchSize      = 500
)

type terminalLiveSignal struct {
	ptyTitle string
	progress *leapmuxv1.TerminalProgress
}

func validatePrivateClientID(clientID string) error {
	return validate.SyncClientID(clientID)
}

func validatePrivateClientMeta(clientID string, clientSeq uint64) error {
	return validate.SyncClientMeta(clientID, clientSeq)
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

// assembleAgentControlRequest builds one AgentControlRequest proto from a
// resolved response state and optional origin client ID. When capInlinePayload
// is true, payloads larger than 64 KiB are omitted inline with
// payload_truncated=true while always populating ControlPrompt from the full
// payload.
func assembleAgentControlRequest(
	queries *db.Queries,
	plugin agent.Provider,
	agentID string,
	provider leapmuxv1.AgentProvider,
	request agent.ControlRequest,
	claimToken string,
	state leapmuxv1.ControlResponseState,
	originClientID string,
	capInlinePayload bool,
) *leapmuxv1.AgentControlRequest {
	prompt := controlRequestPrompt(queries, plugin, agentID, request)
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
	}
}

// buildAgentControlRequestWithOrigin constructs one AgentControlRequest proto,
// stamping origin_client_id only when the request is PENDING and its deliveryID
// is actively tracked in RAM.
func (svc *Service) buildAgentControlRequestWithOrigin(
	ctx context.Context,
	plugin agent.Provider,
	agentID string,
	provider leapmuxv1.AgentProvider,
	request agent.ControlRequest,
	claimToken string,
	capInlinePayload bool,
) (*leapmuxv1.AgentControlRequest, error) {
	state, deliveryID, stateErr := controlResponseStateWithDeliveryForQueries(ctx, &svc.Output.controls, svc.Queries, agentID, request.RequestID, claimToken)
	var originClientID string
	if deliveryID != "" {
		originClientID, _ = svc.activeControlDeliveryOrigin(deliveryID)
	}
	return assembleAgentControlRequest(svc.Output.queries, plugin, agentID, provider, request, claimToken, state, originClientID, capInlinePayload), stateErr
}

type todoCountSummary struct {
	total      int32
	completed  int32
	inProgress int32
	current    string
}

type agentControlSnapshotKey struct {
	agentID    string
	requestID  string
	claimToken string
}

// buildAgentControlsFromPreloaded builds the active control list for one agent
// from pre-batched SQLite rows so bulk snapshots avoid N+1 queries.
func (svc *Service) buildAgentControlsFromPreloaded(
	agentID string,
	provider leapmuxv1.AgentProvider,
	rows []storedControlRequest,
	awaitingAnswers []db.ControlResponseAnswer,
	answersByKey map[agentControlSnapshotKey]db.ControlResponseAnswer,
	capInlinePayload bool,
) []*leapmuxv1.AgentControlRequest {
	if len(rows) == 0 && len(awaitingAnswers) == 0 {
		return nil
	}
	plugin := svc.Agents.Registry().Plugin(provider)
	seen := make(map[controlRequestInstance]struct{}, len(rows)+len(awaitingAnswers))
	out := make([]*leapmuxv1.AgentControlRequest, 0, len(rows)+len(awaitingAnswers))

	resolvePreloadedState := func(requestID, claimToken string, inLiveRows bool) (leapmuxv1.ControlResponseState, string) {
		if ans, ok := answersByKey[agentControlSnapshotKey{agentID: agentID, requestID: requestID, claimToken: claimToken}]; ok {
			state, convErr := controlDeliveryResponseState(ans.State)
			if convErr != nil {
				slog.Warn("control state conversion failed while building snapshot controls", "agent_id", agentID, "request_id", requestID, "error", convErr)
				return state, ""
			}
			var origin string
			if ans.State == storedStatePending {
				origin, _ = svc.activeControlDeliveryOrigin(ans.DeliveryID)
			}
			return state, origin
		}
		if inLiveRows {
			return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, ""
		}
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, ""
	}

	for _, row := range rows {
		seen[controlRequestInstance{RequestID: row.RequestID, ClaimToken: row.ClaimToken}] = struct{}{}
		state, origin := resolvePreloadedState(row.RequestID, row.ClaimToken, true)
		out = append(out, assembleAgentControlRequest(svc.Output.queries, plugin, agentID, provider, row.controlRequest(), row.ClaimToken, state, origin, capInlinePayload))
	}
	for _, answer := range awaitingAnswers {
		if answer.ByLeapmux {
			continue
		}
		key := controlRequestInstance{RequestID: answer.RequestID, ClaimToken: answer.ClaimToken}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		ansPlugin := svc.Agents.Registry().Plugin(answer.AgentProvider)
		state, origin := resolvePreloadedState(answer.RequestID, answer.ClaimToken, false)
		out = append(out, assembleAgentControlRequest(
			svc.Output.queries, ansPlugin, agentID, answer.AgentProvider,
			storedControlFromAnswer(answer).controlRequest(),
			answer.ClaimToken, state, origin, capInlinePayload,
		))
	}
	return out
}

// buildAgentControlsList builds the active control list for one agent by
// merging live pending requests (blocking in-memory + SQLite control_requests)
// with unfinalized DELIVERED rows from control_response_answers. Gone PENDING
// or UNCERTAIN answer rows are never resurrected. An answer of LeapMux
// itself is no request of the user, so it stays out of the list.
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
		item, stateErr := svc.buildAgentControlRequestWithOrigin(ctx, plugin, agentID, provider, row.controlRequest(), row.ClaimToken, capInlinePayload)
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
		if answer.ByLeapmux {
			continue
		}
		key := controlRequestInstance{RequestID: answer.RequestID, ClaimToken: answer.ClaimToken}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		ansPlugin := svc.Agents.Registry().Plugin(answer.AgentProvider)
		item, stateErr := svc.buildAgentControlRequestWithOrigin(
			ctx, ansPlugin, agentID, answer.AgentProvider,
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
	owner := svc.agentPublicationOwner(agentID)
	if owner.IsZero() {
		return
	}
	unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS, agentID)
	defer unlock()

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ClosedAt.Valid) {
		svc.PrivateEvents.PublishAgentControls(owner, agentID, nil)
		svc.Notifications.ObservePrompts(owner, agentID, "", "", nil)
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
	svc.Notifications.ObservePrompts(owner, agentID, cmp.Or(row.Title, "Agent needs a response"), notificationTabLink(agentID), controls)
}

// optionValuesForAgent returns the compact map of active option values for a
// from its persisted DB columns and static provider defaults, without sampling
// a live provider catalog (live sampling is owned by OptionGroupsChanged).
func (svc *Service) optionValuesForAgent(a *db.Agent) map[string]string {
	current := parseOptions(a.Options)
	if a.OptionGroups != "" {
		for _, group := range parseOptionGroups(a.OptionGroups) {
			if group == nil || group.GetId() == "" || group.GetCurrentValue() == "" {
				continue
			}
			if _, present := current[group.GetId()]; !present {
				current[group.GetId()] = group.GetCurrentValue()
			}
		}
	}
	if !a.ParentAgentID.Valid && svc.Agents != nil {
		current = resolveProviderDefaults(svc.Agents.Registry(), current, a.AgentProvider)
	}
	for k, v := range current {
		if v == "" {
			delete(current, k)
		}
	}
	if len(current) == 0 {
		return nil
	}
	return current
}

func (svc *Service) agentStateLevel(
	ctx context.Context,
	a *db.Agent,
	rootCache map[string]*db.Agent,
	rootIDCache map[string]string,
	todoCounts map[string]todoCountSummary,
) *leapmuxv1.AgentStateLevel {
	return svc.agentStateLevelWithFacts(ctx, a, agentLevelInputs{
		rootCache: rootCache, rootIDCache: rootIDCache, todoCounts: todoCounts,
		facts: svc.readAgentFacts(ctx, []db.Agent{*a}),
	}, nil)
}

// The bulk read shares these results across agents. Live publication can
// supply just the values it has already read.
type agentLevelInputs struct {
	rootCache   map[string]*db.Agent
	rootIDCache map[string]string
	todoCounts  map[string]todoCountSummary
	facts       agentFacts
	presets     map[leapmuxv1.AgentProvider][]*leapmuxv1.PermissionPreset
}

func (svc *Service) agentStateLevelWithFacts(ctx context.Context, a *db.Agent, inputs agentLevelInputs, projection *privateActivityProjection) *leapmuxv1.AgentStateLevel {
	var rootAgentID string
	var acceptsMessages, acceptsInterrupt bool
	if a.ParentAgentID.Valid {
		plugin := svc.Agents.Registry().Plugin(a.AgentProvider)
		capabilities := plugin.ChildCapabilities(parseOptions(a.Options))
		acceptsMessages = capabilities.AcceptsMessages
		acceptsInterrupt = capabilities.AcceptsInterrupt
		if cached, ok := inputs.rootIDCache[a.ID]; ok && cached != "" {
			rootAgentID = cached
		} else {
			rootAgentID = svc.rootAgentIDFor(ctx, a.ID)
			if inputs.rootIDCache != nil {
				inputs.rootIDCache[a.ID] = rootAgentID
			}
		}
	} else {
		acceptsMessages = true
		acceptsInterrupt = true
		rootAgentID = a.ID
	}

	// Reuse the already-resolved rootAgentID instead of running the recursive
	// GetRootAgentID CTE a second time inside agentProcessRunning.
	live := svc.sampleAgentLiveness(a.ID, func() bool { return svc.agentProcessRunningForRoot(a, rootAgentID) })
	if live.running && !svc.agentMayReportActive(rootAgentID) {
		live.running = false
	}
	derived := deriveAgentStatus(a, live)

	root := a
	if a.ParentAgentID.Valid && rootAgentID != "" && rootAgentID != a.ID {
		if cached, ok := inputs.rootCache[rootAgentID]; ok && cached != nil {
			root = cached
		} else if row, err := svc.Queries.GetAgentByID(ctx, rootAgentID); err == nil {
			rootCopy := row
			root = &rootCopy
			if inputs.rootCache != nil {
				inputs.rootCache[rootAgentID] = root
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

	var activity AgentActivity
	var bgTaskTotal int32
	if projection == nil {
		exact, rows := svc.Output.agentActivityWithRowsCtx(ctx, a.ID, rootAgentID)
		activity = exact
		if !a.ParentAgentID.Valid {
			bgTaskTotal = int32(len(rows))
		}
	} else {
		in := svc.Output.taskActivityInputs(a.ID, rootAgentID, projection.activity[a.ID])
		activity = svc.Output.activityFromInputs(a.ID, rootAgentID, in)
		if !a.ParentAgentID.Valid {
			bgTaskTotal = projection.totals[a.ID]
		}
	}
	publishedState, settleSeq, lastSettleCause, lastSettleToolUses := svc.Output.AgentPublishedActivityMeta(a.ID, activity)

	var todoSummary todoCountSummary
	if cached, ok := svc.Output.CachedTodoCounts(a.ID); ok {
		todoSummary = cached
	} else if inputs.todoCounts != nil {
		todoSummary = inputs.todoCounts[a.ID]
	} else if todos, todoErr := svc.Output.LoadTodos(ctx, a.ID); todoErr == nil {
		todoSummary = summarizeTodoItems(todos)
	}

	var gitToplevel string
	if svc.GitRepos != nil {
		gitToplevel = svc.GitRepos.ToplevelForDir(a.WorkingDir)
	}

	catalog, ok := inputs.presets[a.AgentProvider]
	if !ok {
		catalog = svc.Agents.Registry().PermissionPresets(a.AgentProvider)
		if inputs.presets != nil {
			inputs.presets[a.AgentProvider] = catalog
		}
	}
	var failedTurnSeq uint64
	var failedTurnSummary string
	if !a.ParentAgentID.Valid && !svc.Output.TurnActive(a.ID) {
		if startupError != "" {
			failedTurnSummary = strings.Join(strings.Fields(startupError), " ")
		} else if exited, ok := svc.failoverProcessExits.Load(a.ID); ok {
			failedTurnSeq, failedTurnSummary = exited.(uint64), "The agent process stopped unexpectedly."
		} else if signal, err := svc.Queries.GetLatestAgentTurnSignal(ctx, db.GetLatestAgentTurnSignalParams{
			AgentID: a.ID, AgentError: workerdb.OptionalStorageEnum(leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR),
			TurnEnd: workerdb.OptionalStorageEnum(leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END),
			Failed:  workerdb.OptionalStorageEnum(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR), UserSource: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		}); err == nil && ((signal.Completion != nil && *signal.Completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR) ||
			signal.LandmarkKind != nil && *signal.LandmarkKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR) {
			failedTurnSeq, failedTurnSummary = uint64(signal.Seq), "The agent turn failed."
		}
	}
	level := &leapmuxv1.AgentStateLevel{
		FailedTurnSeq: failedTurnSeq, FailedTurnSummary: failedTurnSummary,
		AgentId:              a.ID,
		Provider:             a.AgentProvider,
		SupportsSideQuestion: svc.Agents.OffersSideQuestion(a.AgentProvider),
		ReplacesAgentId:      a.ReplacesAgentID, ReplacedByAgentId: a.ReplacedByAgentID, AttemptNumber: uint32(a.AttemptNumber),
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
		SupportsFork:           svc.forkCapabilities(a, inputs.facts.turnEnds).UnavailableReason == "",
		SupportsAgentRestart:   svc.supportsAgentRestart(a),
		RoleId:                 a.RoleID,
		WithoutWorkspaceMemory: a.WithoutWorkspaceMemory,
		QuietTurnEnd:           inputs.facts.quiet[a.ID],
		AutomationRunStartedAt: inputs.facts.starts[a.ID],
		ResumeHandle:           a.ResumeHandle,
		PermissionPresets:      catalog,
		ScratchId:              scratchID,
		AdditionalDirs:         additionalDirs,
		CreatedAt:              timefmt.Format(a.CreatedAt.Time),
		MessageSeqHwm:          a.MessageSeqHwm,
		ReadSeq:                a.ReadSeq,
		Goal:                   svc.Output.GoalSnapshotFrom(GoalColumnsOfAgent(*a)).Proto(svc.Output.SupportedGoalActions(a.ID)),
		TodoTotal:              todoSummary.total,
		TodoCompleted:          todoSummary.completed,
		TodoInProgress:         todoSummary.inProgress,
		TodoCurrent:            todoSummary.current,
		BgTaskTotal:            bgTaskTotal,
		BgTaskActive:           activity.ActiveTasks,
		PlanFilePath:           a.PlanFilePath,
		PlanTitle:              a.PlanTitle,
		WorkspaceArchived:      a.WorkspaceArchived,
		OptionValues:           svc.optionValuesForAgent(a),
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
	owner := svc.agentPublicationOwner(agentID)
	if owner.IsZero() {
		return
	}
	unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, agentID)
	defer unlock()

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ClosedAt.Valid) {
		removal := &leapmuxv1.AgentStateRemoved{AgentId: agentID}
		if row.ReplacedByAgentID != "" {
			if _, err := svc.agentAttemptCreation(ctx, owner, agentID); err == nil {
				removal.ReplacedByAgentId = row.ReplacedByAgentID
			}
		}
		svc.PrivateEvents.PublishAgentRemoved(owner, removal)
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read agent for state publish", "agent_id", agentID, "error", err)
		}
		return
	}
	level := svc.agentStateLevel(ctx, &row, nil, nil, nil)
	if svc.shuttingDown.Load() && level.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE {
		return
	}
	svc.PrivateEvents.PublishAgentState(owner, level, clientID, clientSeq)
	if level.GitToplevel == "" && row.WorkingDir != "" && svc.GitRepos != nil {
		svc.GitRepos.TriggerColdDir(row.WorkingDir)
	}
}

// publishAgentTreeState publishes the state of rootID and of each subagent
// below it.
//
// A creation calls it after the rows commit and before the Hub shows the tab.
// Only the Worker holds the title of the tab, so a client that receives the tab
// first shows a generic label. A resume and a fork also copy the subagents of
// their source. A copy can stay idle for good, so nothing else is certain to
// publish it.
func (svc *Service) publishAgentTreeState(ctx context.Context, rootID string) {
	ids, err := svc.Queries.ListAgentTreeIDs(ctx, rootID)
	if err != nil {
		slog.Warn("failed to list the agent tree for state publish", "agent_id", rootID, "error", err)
		return
	}
	for _, id := range ids {
		svc.publishAgentState(ctx, id, "", 0)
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
	shellID := state.shellInstanceID
	if state.status == leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED {
		shellID = state.exitedShellID
	}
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
		ShellInstanceId:   shellID,
		Progress:          liveSig.progress,
		Generation:        generation,
		WorkspaceArchived: rec.WorkspaceArchived,
		ScratchId:         rec.ScratchID,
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
				svc.GitRepos.TriggerColdDir(gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir))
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
		svc.PrivateEvents.PublishTerminalRemoved(owner, &leapmuxv1.TerminalStateRemoved{TerminalId: terminalID, IsQuake: isQuake})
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
	level.AutomationRunStartedAt = svc.terminalRunStarts(ctx, []string{terminalID})[terminalID]
	svc.PrivateEvents.PublishTerminalState(owner, level, clientID, clientSeq)
	if level.GitToplevel == "" && svc.GitRepos != nil {
		svc.GitRepos.TriggerColdDir(gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir))
	}
}

// republishTabsForGitDirs re-publishes open agent and terminal state levels
// whose resolved git directory changed toplevel in gitRepoCache so subscribers
// receive the newly resolved GitToplevel without waiting for an unrelated write.
func (svc *Service) republishTabsForGitDirs(dirs []string) {
	if svc == nil || svc.PrivateEvents == nil || len(dirs) == 0 {
		return
	}
	owner := svc.RegisteredBy()
	if owner.IsZero() || !svc.PrivateEvents.HasSubscribers(owner) {
		return
	}
	dirSet := make(map[string]struct{}, len(dirs))
	for _, raw := range dirs {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			dirSet[trimmed] = struct{}{}
		}
	}
	if len(dirSet) == 0 {
		return
	}
	ctx := bgCtx()
	if svc.Queries != nil {
		if agentIDs, err := svc.Queries.ListAllOpenAgentIDs(ctx); err == nil {
			for start := 0; start < len(agentIDs); start += privateSnapshotBatchSize {
				end := min(start+privateSnapshotBatchSize, len(agentIDs))
				rows, batchErr := svc.Queries.ListAgentsByIDs(ctx, agentIDs[start:end])
				if batchErr != nil {
					break
				}
				for i := range rows {
					if _, ok := dirSet[strings.TrimSpace(rows[i].WorkingDir)]; ok {
						svc.publishAgentState(ctx, rows[i].ID, "", 0)
					}
				}
			}
		}
		if termIDs, err := svc.Queries.ListAllOpenTerminalIDs(ctx); err == nil {
			for start := 0; start < len(termIDs); start += privateSnapshotBatchSize {
				end := min(start+privateSnapshotBatchSize, len(termIDs))
				rows, batchErr := svc.Queries.ListTerminalsByIDs(ctx, termIDs[start:end])
				if batchErr != nil {
					break
				}
				for i := range rows {
					rec := terminalRecordFromDB(rows[i])
					workingDir, shellStartDir := rec.WorkingDir, rec.ShellStartDir
					if meta, ok := svc.Terminals.GetMeta(rec.ID); ok {
						if meta.WorkingDir != "" {
							workingDir = meta.WorkingDir
						}
						if meta.ShellStartDir != "" {
							shellStartDir = meta.ShellStartDir
						}
					}
					if dir := strings.TrimSpace(gitutil.ResolveGitDir(shellStartDir, workingDir)); dir != "" {
						if _, ok := dirSet[dir]; ok {
							svc.publishTerminalState(ctx, rec.ID, "", 0)
						}
					}
				}
			}
		}
	}
	if svc.QuakeTerminals != nil {
		for _, q := range svc.QuakeTerminals.ListOpen() {
			rec := terminalRecordFromQuake(q)
			if dir := strings.TrimSpace(gitutil.ResolveGitDir(rec.ShellStartDir, rec.WorkingDir)); dir != "" {
				if _, ok := dirSet[dir]; ok {
					svc.publishTerminalState(ctx, rec.ID, "", 0)
				}
			}
		}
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
			caller.Allows(leapmuxv1.Scope_SCOPE_MEMORY_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_MEMORY_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_WRITE) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_WRITE) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_MEMORY_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) ||
			caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_AGENT) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS:
		return caller.Allows(leapmuxv1.Scope_SCOPE_GIT_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS:
		return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	case leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ)
	case automationsDomain:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ)
	case browserProfilesDomain:
		return caller.IsLiveDirectAccount() && caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ)
	case notificationChannelsDomain:
		return caller.IsLiveDirectAccount() && caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_ADMIN)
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
		*leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision,
		*leapmuxv1.WorkerStateUpdate_AgentCommandsRevision:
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
	case *leapmuxv1.WorkerStateUpdate_ReviewChanged:
		// The review is the work of the user, so it wakes no agent.
		return caller.Allows(leapmuxv1.Scope_SCOPE_GIT_READ) && len(caller.Agents) == 0
	case *leapmuxv1.WorkerStateUpdate_SideChatChanged:
		// A side chat belongs to the user, so it wakes no agent.
		return caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ) && len(caller.Agents) == 0
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRegistered:
		tabType, err := tabPayloadType(v.TabPayloadRegistered.GetPayload())
		if err != nil {
			return false
		}
		return callerReadsTabType(caller, tabType) && browserProfilePayloadVisible(caller, v.TabPayloadRegistered.GetPayload())
	case *leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged:
		return privateDomainAllowed(caller, browserProfilesDomain)
	case *leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged:
		return privateDomainAllowed(caller, notificationChannelsDomain)
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRevoked:
		tabType := v.TabPayloadRevoked.GetTabType()
		// An image is readable with agent:read but closable with file:read.
		// A revocation without a kind carries only a missing tab ID.
		if tabType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED || tabType == leapmuxv1.TabType_TAB_TYPE_IMAGE {
			if caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
				return true
			}
		}
		return callerReadsTabType(caller, tabType)
	case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return callerReadsTabView(caller, v.TabStatusChanged.GetTabType())
	case *leapmuxv1.WorkerStateUpdate_TabTunnelsChanged:
		return caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_AGENT) &&
			callerReadsTabView(caller, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	case *leapmuxv1.WorkerStateUpdate_SshHostsChanged,
		*leapmuxv1.WorkerStateUpdate_AccountStore:
		return caller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
	case *leapmuxv1.WorkerStateUpdate_UserNotificationCleared:
		return notificationDestinationVisible(caller, v.UserNotificationCleared.GetDestination())
	case *leapmuxv1.WorkerStateUpdate_TabCloseFinished:
		return callerMaySeeCloseOutcome(caller, v.TabCloseFinished)
	case *leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady:
		return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	case *leapmuxv1.WorkerStateUpdate_UsageQuota,
		*leapmuxv1.WorkerStateUpdate_UsageLiveActivity:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ)
	case *leapmuxv1.WorkerStateUpdate_Automation,
		*leapmuxv1.WorkerStateUpdate_AutomationRemoved,
		*leapmuxv1.WorkerStateUpdate_AutomationRunsChanged:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ)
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
	case *leapmuxv1.WorkerLiveCommand_AutomationNotice:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ)
	default:
		return false
	}
}

func filterIDsByAllowlist(ids []string, allow map[string]bool) []string {
	if len(allow) == 0 {
		return ids
	}
	filtered := make([]string, 0, min(len(ids), len(allow)))
	for _, id := range ids {
		if allow[id] {
			filtered = append(filtered, id)
		}
	}
	return filtered
}

// buildPrivateEventsSnapshot collects the initial state levels for a
// WatchWorkerPrivateEvents subscription without spawning any git subprocesses.
// Capture domain versions before each read so the subscriber can distinguish
// redundant updates from newer publications. SnapshotAndSubscribe checks
// the caller's visibility for every level before delivery.
func (svc *Service) buildPrivateEventsSnapshot(
	ctx context.Context,
	caller channel.Caller,
	opts PrivateSubscribeOptions,
) (PrivateSnapshotResult, error) {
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
		versions, rev := svc.PrivateEvents.captureDomainVersions(d)
		maps.Copy(res.Versions, versions)
		if d == leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS {
			res.payloadCaptureRev = rev
		}
	}
	appendUpdate := func(u *leapmuxv1.WorkerStateUpdate) {
		if u == nil {
			return
		}
		res.Updates = append(res.Updates, u)
	}
	failSnapshot := func(op string, err error) (PrivateSnapshotResult, error) {
		if ctx.Err() == nil {
			slog.Warn("private snapshot: "+op+" failed", "error", err)
		}
		return PrivateSnapshotResult{}, fmt.Errorf("%s: %w", op, err)
	}

	// 1. Worker identity.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO)
		name, icon, color := svc.Identity()
		appendUpdate(workerIdentityStateUpdate(name, icon, color))
	}
	if svc.AccountStore != nil && wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE)
		appendUpdate(accountStoreUpdate(svc.AccountStore.Level(ctx)))
	}
	if wantDomain(automationsDomain) && svc.Queries != nil {
		captureVersions(automationsDomain)
		levels, err := svc.automations.levelsForSnapshot(ctx)
		if err != nil {
			return failSnapshot("list the Automations", err)
		}
		for _, level := range levels {
			appendUpdate(automationUpdate(level))
		}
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
			return failSnapshot("list open agent IDs", err)
		}
		openAgentIDs = filterIDsByAllowlist(ids, opts.AgentIDs)
		if (needAgents || needControls) && len(openAgentIDs) > 0 {
			for start := 0; start < len(openAgentIDs); start += privateSnapshotBatchSize {
				end := min(start+privateSnapshotBatchSize, len(openAgentIDs))
				batch, batchErr := svc.Queries.ListAgentsByIDs(ctx, openAgentIDs[start:end])
				if batchErr != nil {
					return failSnapshot("list agents batch", batchErr)
				}
				openAgents = append(openAgents, batch...)
			}
		}
	}

	if needAgents && len(openAgents) > 0 {
		rootCache, rootIDCache := svc.privateAgentRoots(ctx, openAgents)
		projection, err := svc.loadPrivateActivity(ctx, openAgents, rootIDCache)
		if err != nil {
			return failSnapshot("read agent activity", err)
		}
		res.activityIncomplete = projection.incomplete
		// Batch-read todo counts for cold agents not yet cached in RAM.
		var coldTodoIDs []string
		for i := range openAgents {
			if _, cached := svc.Output.CachedTodoCounts(openAgents[i].ID); !cached {
				coldTodoIDs = append(coldTodoIDs, openAgents[i].ID)
			}
		}
		var todoCounts map[string]todoCountSummary
		if len(coldTodoIDs) > 0 && svc.Queries != nil {
			todoCounts = make(map[string]todoCountSummary, len(coldTodoIDs))
			for start := 0; start < len(coldTodoIDs); start += privateSnapshotBatchSize {
				end := min(start+privateSnapshotBatchSize, len(coldTodoIDs))
				rows, todoErr := svc.Queries.ListTodoCountsByAgentIDs(ctx, db.ListTodoCountsByAgentIDsParams{
					DeletedStatus:    leapmuxv1.TodoStatus_TODO_STATUS_DELETED,
					SkippedStatus:    leapmuxv1.TodoStatus_TODO_STATUS_SKIPPED,
					CompletedStatus:  leapmuxv1.TodoStatus_TODO_STATUS_COMPLETED,
					InProgressStatus: leapmuxv1.TodoStatus_TODO_STATUS_IN_PROGRESS,
					AgentIds:         coldTodoIDs[start:end],
				})
				if todoErr != nil {
					return failSnapshot("batch todo counts", todoErr)
				}
				for _, r := range rows {
					todoCounts[r.AgentID] = todoCountSummary{
						total:      int32(r.Total),
						completed:  int32(r.Completed),
						inProgress: int32(r.InProgress),
						current:    r.CurrentTodo,
					}
				}
			}
		}

		inputs := agentLevelInputs{
			rootCache: rootCache, rootIDCache: rootIDCache, todoCounts: todoCounts,
			facts: svc.readAgentFacts(ctx, openAgents), presets: opts.presets,
		}
		var coldGitDirs []string
		for i := range openAgents {
			if err := ctx.Err(); err != nil {
				return failSnapshot("build agent levels", err)
			}
			level := svc.agentStateLevelWithFacts(ctx, &openAgents[i], inputs, projection)
			appendUpdate(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level},
			})
			if level.GitToplevel == "" && openAgents[i].WorkingDir != "" {
				coldGitDirs = append(coldGitDirs, openAgents[i].WorkingDir)
			}
		}
		if len(coldGitDirs) > 0 && svc.GitRepos != nil {
			svc.GitRepos.TriggerColdDirs(coldGitDirs)
		}
	}

	if needControls && len(openAgents) > 0 {
		agentIDs := make([]string, len(openAgents))
		for i := range openAgents {
			agentIDs[i] = openAgents[i].ID
		}
		controlsByAgent, ctrlErr := svc.Output.controls.listByAgentIDs(ctx, svc.Queries, agentIDs)
		awaitingByAgent := make(map[string][]db.ControlResponseAnswer)
		var awaitingErr error
		for start := 0; start < len(agentIDs) && ctrlErr == nil; start += privateSnapshotBatchSize {
			end := min(start+privateSnapshotBatchSize, len(agentIDs))
			rows, err := svc.Queries.ListControlResponsesAwaitingRecordingByAgentIDs(ctx, db.ListControlResponsesAwaitingRecordingByAgentIDsParams{
				AgentIds: agentIDs[start:end],
				State:    storedStateDelivered,
			})
			if err != nil {
				awaitingErr = err
				break
			}
			for _, r := range rows {
				awaitingByAgent[r.AgentID] = append(awaitingByAgent[r.AgentID], r)
			}
		}
		if ctrlErr != nil || awaitingErr != nil {
			return failSnapshot("batch controls", errors.Join(ctrlErr, awaitingErr))
		}
		// Only fetch answer rows for agents that actually have live or awaiting controls.
		var activeControlAgentIDs []string
		for i := range openAgents {
			aid := openAgents[i].ID
			if len(controlsByAgent[aid]) > 0 || len(awaitingByAgent[aid]) > 0 {
				activeControlAgentIDs = append(activeControlAgentIDs, aid)
			}
		}
		answersByKey := make(map[agentControlSnapshotKey]db.ControlResponseAnswer)
		for start := 0; start < len(activeControlAgentIDs); start += privateSnapshotBatchSize {
			end := min(start+privateSnapshotBatchSize, len(activeControlAgentIDs))
			rows, err := svc.Queries.ListControlResponseAnswersByAgentIDs(ctx, activeControlAgentIDs[start:end])
			if err != nil {
				return failSnapshot("batch control answers", err)
			}
			for _, r := range rows {
				answersByKey[agentControlSnapshotKey{agentID: r.AgentID, requestID: r.RequestID, claimToken: r.ClaimToken}] = r
			}
		}
		for i := range openAgents {
			aid := openAgents[i].ID
			controls := svc.buildAgentControlsFromPreloaded(aid, openAgents[i].AgentProvider, controlsByAgent[aid], awaitingByAgent[aid], answersByKey, true)
			if len(controls) == 0 {
				continue
			}
			appendUpdate(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
					AgentControls: &leapmuxv1.AgentControlsState{
						AgentId:  aid,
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
			return failSnapshot("list open terminal IDs", err)
		}
		openTerminalIDs = filterIDsByAllowlist(ids, opts.TerminalIDs)
		if needTerminals && len(openTerminalIDs) > 0 {
			var coldGitDirs []string
			for start := 0; start < len(openTerminalIDs); start += privateSnapshotBatchSize {
				end := min(start+privateSnapshotBatchSize, len(openTerminalIDs))
				batch, batchErr := svc.Queries.ListTerminalsByIDs(ctx, openTerminalIDs[start:end])
				if batchErr != nil {
					return failSnapshot("list terminals batch", batchErr)
				}
				starts := svc.terminalRunStarts(ctx, openTerminalIDs[start:end])
				for i := range batch {
					rec := terminalRecordFromDB(batch[i])
					level := svc.terminalStateLevel(&rec, 0)
					level.AutomationRunStartedAt = starts[rec.ID]
					appendUpdate(&leapmuxv1.WorkerStateUpdate{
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
				svc.GitRepos.TriggerColdDirs(coldGitDirs)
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
				appendUpdate(&leapmuxv1.WorkerStateUpdate{
					Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level},
				})
				if level.GitToplevel == "" {
					if dir := gitutil.ResolveGitDir(level.ShellStartDir, level.WorkingDir); dir != "" {
						coldQuakeDirs = append(coldQuakeDirs, dir)
					}
				}
			}
			if len(coldQuakeDirs) > 0 && svc.GitRepos != nil {
				svc.GitRepos.TriggerColdDirs(coldQuakeDirs)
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
			return failSnapshot("read tab attention", err)
		}
		for _, item := range attItems {
			appendUpdate(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_TabAttention{TabAttention: item},
			})
		}
	}

	// Git repo cache (purely in-memory O(1), zero git commands).
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS) && svc.GitRepos != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS)
		for _, repo := range svc.GitRepos.Snapshot() {
			appendUpdate(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_GitRepo{GitRepo: repo},
			})
		}
	}

	// Tab payloads.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS) && svc.TabPayloads != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
		payloads, err := svc.TabPayloads.readPayloadSnapshot(ctx, caller.UserID, opts.PriorityTabID, func(kind leapmuxv1.TabType) bool {
			return callerReadsTabType(caller, kind)
		})
		if err != nil {
			return failSnapshot("snapshot tab payloads", err)
		}
		res.payloadsIncomplete = payloads.incomplete
		res.priorityPayloadPresent = payloads.priorityPresent
		for _, u := range payloads.updates {
			if browserProfilePayloadVisible(caller, u.GetTabPayloadRegistered().GetPayload()) {
				appendUpdate(u)
			}
		}
	}
	if wantDomain(browserProfilesDomain) {
		captureVersions(browserProfilesDomain)
		appendUpdate(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged{BrowserProfilesChanged: &leapmuxv1.BrowserProfilesChanged{}}})
	}
	if wantDomain(notificationChannelsDomain) {
		captureVersions(notificationChannelsDomain)
		appendUpdate(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged{NotificationChannelsChanged: &leapmuxv1.NotificationChannelsChanged{}}})
	}

	// Tab statuses.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES) && svc.TabStatuses != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES)
		for _, u := range svc.TabStatuses.snapshotFor(caller.UserID) {
			appendUpdate(u)
		}
	}

	// Tab tunnels.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS) && svc.TabTunnels != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS)
		for _, u := range svc.TabTunnels.snapshotFor(caller.UserID) {
			appendUpdate(u)
		}
	}

	// SSH hosts.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
		sshUpdates, err := svc.snapshotSshHostsForPrivateEvents(ctx, caller.UserID)
		if err != nil {
			return failSnapshot("snapshot ssh hosts", err)
		}
		for _, u := range sshUpdates {
			appendUpdate(u)
		}
	}

	// Tab close outcomes.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES) && svc.closeOutcomes != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES)
		for _, u := range svc.closeOutcomes.replay(caller.UserID) {
			appendUpdate(u)
		}
	}

	// Artifact revision subscription readiness.
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS) &&
		isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS)
		appendUpdate(&leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady{
				ArtifactRevisionSubscriptionReady: &leapmuxv1.ArtifactRevisionSubscriptionReady{},
			},
		})
	}

	// Usage quotas and live activity (SQLite + in-memory LiveTracker only; zero subprocesses).
	if wantDomain(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE) && svc.Usage != nil {
		captureVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE)
		quotaLevel, err := svc.Usage.CurrentQuotaStateLevel(ctx)
		if err != nil {
			return failSnapshot("snapshot usage quotas", err)
		}
		appendUpdate(&leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{
				UsageQuota: quotaLevel,
			},
		})
		appendUpdate(&leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_UsageLiveActivity{
				UsageLiveActivity: svc.Usage.CurrentLiveActivityLevel(),
			},
		})
	}

	return res, nil
}

// A missed priority read costs only early display. The complete pass follows it.
func (svc *Service) readPrivatePriority(ctx context.Context, caller channel.Caller, opts PrivateSubscribeOptions) *leapmuxv1.WorkerStateUpdate {
	id := opts.PriorityTabID
	allowed := func(domain leapmuxv1.WorkerStateDomain, ids map[string]bool) bool {
		return id != "" && ctx.Err() == nil && (len(opts.Domains) == 0 || opts.Domains[domain]) && (len(ids) == 0 || ids[id]) && privateDomainAllowed(caller, domain)
	}
	if allowed(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, opts.AgentIDs) {
		rows, err := svc.Queries.ListAgentsByIDs(ctx, []string{id})
		if err == nil && len(rows) == 1 {
			cache, roots := svc.privateAgentRoots(ctx, rows)
			projection, err := svc.loadPrivateActivity(ctx, rows, roots)
			if err != nil {
				return nil
			}
			level := svc.agentStateLevelWithFacts(ctx, &rows[0], agentLevelInputs{
				rootCache: cache, rootIDCache: roots, facts: svc.readAgentFacts(ctx, rows), presets: opts.presets,
			}, projection)
			return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level}}
		}
	}
	if allowed(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, opts.TerminalIDs) {
		rows, err := svc.terminalCatalog().listByIDs(ctx, []string{id})
		if err == nil && len(rows) == 1 {
			var generation uint64
			if rows[0].IsQuake {
				if !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
					return nil
				}
				q, ok := svc.QuakeTerminals.Get(id)
				if !ok {
					return nil
				}
				rows[0] = terminalRecordFromQuake(q)
				generation = q.generation
			}
			level := svc.terminalStateLevel(&rows[0], generation)
			if !rows[0].IsQuake {
				level.AutomationRunStartedAt = svc.terminalRunStarts(ctx, []string{id})[id]
			}
			return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level}}
		}
	}
	if svc.TabPayloads != nil && allowed(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, nil) {
		payload, err := svc.TabPayloads.getForCaller(ctx, caller, id)
		if err != nil {
			return nil
		}
		details, err := svc.TabPayloads.viewerDetails(ctx, caller.UserID, payload)
		if err == nil {
			return tabPayloadRegisteredUpdate(id, payload, details.artifact(payload), details.group(payload))
		}
	}
	return nil
}
