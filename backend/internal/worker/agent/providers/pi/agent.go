package pi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// Agent manages a single pi --mode rpc process and its remote procedure call (RPC) transport.
//
// Pi uses JSON Lines (JSONL) with strict line feed (LF) framing.
// It does not use JSON-RPC 2.0. Commands carry an opaque string id.
// Responses echo that id in a flat {type:"response", command, success, data, error} envelope.
// Agent does not embed JSONRPCProcess because the marshal/decode shape differs.
// It shares only the pending-map mechanics through Correlator[string].
type Agent struct {
	resumeOutput *agent.ResumeOutput
	resumeFrames *providerkit.ResumeFrames
	providerkit.Process
	providerkit.Correlator[string]

	// Pi's underlying model provider, for example, "openai-codex".
	// options[OptionProvider] saves it so model-switch RPCs retain the correct provider across restarts.
	provider string

	model            string
	thinkingLevel    string // the selected level, stored as the agent's "effort", or ""; see effectiveThinkingLevel
	workingDir       string
	sink             agent.ProviderServices
	directory        *agentdir.Dir
	sideQuestionText func(string)

	// effectiveThinkingLevel is the level that Pi runs, as get_state and the
	// thinking_level_changed event report it. thinkingLevel is the selection:
	// agent.EffortAuto, a level that someone chose, or "" when nobody chose one. An
	// empty selection stays empty, and the effort group reports this level as its
	// observed value instead, so LeapMux never stores it and Pi's settings keep
	// deciding. Pi has no Auto level, so while Auto is selected Pi reports the level
	// that Auto sends (see nativeThinkingLevel), clamped to the model. A chosen level
	// follows Pi's report, which clamps it to the model. Mu guards both.
	effectiveThinkingLevel string
	// autoRestate runs restateAuto off the reader goroutine. See scheduleAutoRestate.
	autoRestate providerkit.CoalescingWork
	// applyingSettings is true while LeapMux sends its own settings commands. See
	// beginSettingsChange. Guarded by Mu.
	applyingSettings bool

	sessionID   string // Pi's immutable sessionId for this session lifetime (rotates on new_session)
	sessionFile string // Pi's persistent session file path (mutable resume handle)
	sessionMu   sync.Mutex
	// currentTurnActive is true while the turn is open.
	// Each agent_end keeps it true until agent_settled ends all runs and compaction.
	// Interrupt remains available during that interval.
	currentTurnActive bool
	compactionLive    bool
	// Each write attempt retains its own delivery outcome. A failed write removes
	// only that attempt. Attempt IDs continue across turns.
	// Mu protects the ledger and counters. interruptOutput uses its own mutex.
	interruptRequests map[uint64]piInterruptDelivery
	interruptAttempt  uint64
	turnGeneration    uint64
	interruptOutput   piInterruptOutput
	// outputMu serializes dispatched output handling with idle-interrupt and
	// process-exit transcript cleanup. Acquire it before a.Mu and never hold it
	// across interruptOutput.mu, sessionMu, or settleOpenDialogs.
	outputMu         sync.Mutex
	heldDivider      *piHeldDivider
	steers           providerkit.SteerLedger
	steerBridge      *piSteerBridge
	steerBridgeReady bool
	identifiedSteers map[string]agent.SteerResolution
	replyPending     agent.NativeInputReceipt
	replyRun         *piReplyRun
	// turnStartedAt records the first agent_start until agent_settled.
	// The final divider includes all runs and compaction in that interval.
	// A zero value means the worker did not observe the start, so the divider omits duration.
	turnStartedAt time.Time
	// Pi exposes token/cost information in assistant messages and via
	// get_session_stats. Keep the latest normalized snapshot here so persisted
	// message_end / agent_end events can rehydrate the frontend after reconnect.
	sessionCostUsd     float64
	sessionCostKnown   bool
	latestContextUsage map[string]any
	usageGeneration    uint64
	sessionStatsMu     sync.Mutex
	generationBuffer   providerkit.GenerationBuffer
	toolStates         map[string]*piToolState
	closedSpans        providerkit.ClosedSpanSet
	// openBgTasks tracks registry row keys for background Agent and
	// SubagentWorkflow runs so ClearContext, Stop, and Wait close them.
	// Guarded by a.Mu.
	openBgTasks           map[string]struct{}
	nextToolOrder         uint64
	questionDialogs       map[string]*piQuestionSource
	customQuestionAnswers map[piQuestionKey]*piCustomQuestionAnswer
	questionGeneration    uint64
	// openDialogs is the published dialogs that Pi still waits on, so an interrupt
	// can answer each one (see settleOpenDialogs). Guarded by a.Mu.
	openDialogs    map[string]uint64
	dialogRevision uint64
	dialogCancelMu sync.Mutex
	// freshImplementationPending records that a plan menu was answered with
	// the fresh-implementation choice, so the settings dialog that follows is
	// answered by the worker rather than published. Guarded by a.Mu. See
	// fresh_implementation.go.
	freshImplementationPending bool
	goal                       piGoalSync
	extensionCommands          map[string]bool
	liveCommands               []agent.CommandEntry
	liveCommandsReady          bool
	liveCommandsRev            uint64

	availableModels []*agent.ModelInfo
	// modelProviders maps modelID -> underlying provider (e.g.
	// "openai-codex"). Populated alongside availableModels so set_model RPCs
	// can ship the correct {provider, modelId} pair without round-tripping
	// the provider name through user-visible strings.
	modelProviders map[string]string

	// nextReqID mints monotonic ids; we stringify them at register time so
	// the correlator's key type stays narrow even though we generate from
	// an int64 atom.
	nextReqID atomic.Int64

	// toolCallPrompts records toolCallId -> the spawn's FULL prompt (the
	// description above is a one-line label). Held until the background re-key
	// creates the child transcript, so a background Pi subagent's tab opens on
	// the instruction it was given. Dropped with the description on
	// tool_execution_end, and cleared when the session is replaced.
	toolCallPrompts providerkit.PendingPrompts

	// dialogDeadlines withdraws a dialog whose deadline passed. See
	// publishPiDialog.
	dialogDeadlines providerkit.ControlDeadlines
}

// orderedSink keeps native rows and turn-release effects behind pending generation writes.
func (a *Agent) orderedSink() agent.ProviderServices {
	queue := agent.OutputQueueFor(a.sink)
	if queue == nil {
		queue = a.generationBuffer.OutputQueue()
	}
	return agent.NewOrderedProviderServices(queue, a.sink)
}

// sessionIdentityLocked returns the immutable session identity for transcript
// rows, reply correlation, and control validation. It prefers Pi's sessionId
// (which stays constant when Pi moves its JSONL file) and falls back to
// sessionFile only when Pi reports no sessionId. The caller must hold a.Mu.
func (a *Agent) sessionIdentityLocked() string {
	if a.sessionID != "" {
		return a.sessionID
	}
	return a.sessionFile
}

type piSessionIdentityUpdate struct {
	sessionChanged bool
	handleChanged  bool
	sessionID      string
	resumeHandle   string
}

func (u piSessionIdentityUpdate) changed() bool {
	return u.sessionChanged || u.handleChanged
}

func (u piSessionIdentityUpdate) publish(sink agent.SessionServices) {
	if sink == nil {
		return
	}
	if u.sessionChanged && u.sessionID != "" {
		sink.UpdateSessionID(u.sessionID)
	}
	if u.handleChanged && u.resumeHandle != "" {
		sink.UpdateSessionHandle(u.resumeHandle)
	}
}

// applyStateResponse populates session/model fields from a get_state response.
//
// The reported thinking level is the level that Pi runs. A chosen level follows it,
// because Pi clamps a level to the model. A selected Auto stays: Pi reports the level
// that Auto runs. An empty selection stays empty: nobody chose the reported level, so
// the agent only observes it (OptionGroups).
func (a *Agent) applyStateResponse(raw json.RawMessage) piSessionIdentityUpdate {
	if len(raw) == 0 {
		return piSessionIdentityUpdate{}
	}
	var state struct {
		Model struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"model"`
		ThinkingLevel string `json:"thinkingLevel"`
		SessionID     string `json:"sessionId"`
		SessionFile   string `json:"sessionFile"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		slog.Warn("pi get_state unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return piSessionIdentityUpdate{}
	}
	a.goal.publishMu.Lock()
	defer a.goal.publishMu.Unlock()
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if state.Model.ID != "" {
		a.model = state.Model.ID
	}
	if state.Model.Provider != "" {
		a.provider = state.Model.Provider
	}
	if state.ThinkingLevel != "" {
		a.effectiveThinkingLevel = state.ThinkingLevel
		if a.thinkingLevel != "" && a.thinkingLevel != agent.EffortAuto {
			a.thinkingLevel = state.ThinkingLevel
		}
	}
	return a.applyPiSessionIdentityLocked(state.SessionID, state.SessionFile)
}

// applyPiSessionIdentityLocked shares native identity handling between state and usage replies.
// The caller holds a.Mu and goal.publishMu.
func (a *Agent) applyPiSessionIdentityLocked(sessionID, sessionFile string) piSessionIdentityUpdate {
	prevIdentity := a.sessionIdentityLocked()
	prevFile := a.sessionFile
	sessionReplaced := sessionID != "" && sessionID != a.sessionID
	// The ID and path identify one session, so a new ID replaces both.
	// Separate guards retained the old path when a reply carried a new ID without a path.
	// UpdateSessionHandle then kept the old session's resume handle.
	// The goal reader's header check rejected that old file indefinitely.
	switch {
	case sessionReplaced:
		a.sessionID = sessionID
		a.sessionFile = sessionFile
	case sessionFile != "":
		a.sessionFile = sessionFile
	}
	newIdentity := a.sessionIdentityLocked()
	sessionChanged := newIdentity != prevIdentity
	handleChanged := sessionReplaced || a.sessionFile != prevFile
	if sessionChanged || handleChanged {
		a.goal.revision++
	}
	return piSessionIdentityUpdate{
		sessionChanged: sessionChanged,
		handleChanged:  handleChanged,
		sessionID:      newIdentity,
		resumeHandle:   a.sessionFile,
	}
}

// SendInput starts a regular Pi prompt. SteerInput sends explicit guidance
// with streamingBehavior:"steer" during an active turn.
func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInputForSession(nil, input, nil))
}

// Agent steers. Manager.SupportsSteering answers false, with no build error, for a
// provider that stops satisfying InputSteerer, so this assertion makes that
// regression a compile error.
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SteerEchoReporter = (*Agent)(nil)
var _ agent.SteerSurvivor = (*Agent)(nil)

func (*Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }

func (*Agent) SteerSurvivesTurnEnd() bool { return true }

// SupportsSteering always reports true. Pi accepts a message with
// streamingBehavior:"steer" during any turn, so the capability needs no
// handshake discovery.
func (a *Agent) SupportsSteering() bool { return true }

func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	_, err := a.sendInputForSession(nil, request.Input(), &request)
	return agent.InputPendingEcho.WithReceipt(agent.NativeInputReceipt{}, err)
}

type piInputDispatch struct {
	receipt agent.NativeInputReceipt
	wait    func() error
}

func (a *Agent) sendInputForSession(expected *string, input agent.Input, steerReq *agent.SteerRequest) (agent.NativeInputReceipt, error) {
	dispatch, err := a.preparePiInput(expected, input, steerReq)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if dispatch.wait != nil {
		err = dispatch.wait()
	}
	return dispatch.receipt, err
}

// preparePiInput checks eligibility under the session lock, runs attachment and
// PDF upload preparation outside it, and re-acquires the session lock to
// revalidate state and write the command without waiting for its response.
func (a *Agent) preparePiInput(expected *string, input agent.Input, steerReq *agent.SteerRequest) (piInputDispatch, error) {
	var dispatch piInputDispatch
	steer := steerReq != nil
	attachments := input.Attachments
	a.sessionMu.Lock()
	a.Mu.Lock()
	sessionID := a.sessionIdentityLocked()
	if err := providerkit.CheckInputSession(expected, sessionID); err != nil {
		a.Mu.Unlock()
		a.sessionMu.Unlock()
		return dispatch, err
	}
	if err := a.checkPiInputActivityLocked(steer); err != nil {
		a.Mu.Unlock()
		a.sessionMu.Unlock()
		return dispatch, err
	}
	turnGeneration := a.turnGeneration
	a.Mu.Unlock()
	if instructions, compact := piCompactInstruction(input.Text); compact && !steer {
		defer a.sessionMu.Unlock()
		return a.preparePiCompact(instructions, attachments)
	}
	a.sessionMu.Unlock()

	isSlashCommand := a.isPiExtensionCommand(input.Text) || agent.DefaultIsCommandText(input.Text, nil)
	content := providerkit.JoinMemory(input)
	if input.Memory != "" && isSlashCommand {
		content = providerkit.AppendMemory(input)
	}

	classified := agent.ClassifyAttachments(attachments)
	if err := a.validatePiExtensionCommand(input.Text, classified); err != nil {
		return dispatch, err
	}
	plan, err := providerkit.PlanClassifiedPDFInput(a.workingDir, content, classified)
	if err != nil {
		return dispatch, err
	}
	if err := plan.ValidateRemaining(piProvider{}.ValidateAttachment); err != nil {
		return dispatch, err
	}
	payload, text := piPromptPayload(plan.Content, plan.Attachments, steer)
	if err := plan.Write(); err != nil {
		return dispatch, err
	}

	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.Mu.Lock()
	currentSessionID := a.sessionIdentityLocked()
	switch {
	case a.StoppedLocked():
		err = fmt.Errorf("agent is stopped")
	case steer && (!a.currentTurnActive || turnGeneration != a.turnGeneration || currentSessionID != sessionID):
		err = agent.ErrNoActiveTurn
	case sessionID != "" && currentSessionID != sessionID:
		err = agent.ErrInputSessionChanged
	case expected != nil && providerkit.CheckInputSession(expected, currentSessionID) != nil:
		err = providerkit.CheckInputSession(expected, currentSessionID)
	default:
		err = a.checkPiInputActivityLocked(steer)
		if err == nil && turnGeneration != a.turnGeneration {
			err = agent.ErrAgentBusy
		}
	}
	sessionID = currentSessionID
	bridgeReady := a.steerBridgeReady
	a.Mu.Unlock()
	if err != nil {
		return dispatch, err
	}
	if len(classified) > 0 {
		// The extension catalog can refresh while preparation or upload runs.
		if err := a.validatePiExtensionCommand(input.Text, classified); err != nil {
			return dispatch, err
		}
	}
	extension := a.isPiExtensionCommand(input.Text)
	if steer {
		identifiedSteer := bridgeReady && sessionID != "" && steerReq.InputID != "" && steerReq.AttemptID != ""
		if identifiedSteer && !extension {
			return a.prepareIdentifiedPiSteer(sessionID, *steerReq, payload, text)
		}
		return a.prepareLegacyPiSteer(payload, text)
	}
	if extension {
		return a.preparePiExtensionCommand(payload)
	}
	if sessionID != "" {
		receipt, err := a.sendPiReplyPrompt(sessionID, payload)
		dispatch.receipt = receipt
		return dispatch, err
	}

	// Pi answers preflight with started, queued, or handled. It sends no second reply.
	// The stdin write confirms delivery, so the response wait runs separately.
	return dispatch, a.sendPiCommandDetached(CommandPrompt, payload, func(raw json.RawMessage, err error) {
		if err != nil {
			a.handlePiPromptFailure(err)
		} else if piPromptDisposition(raw) == "handled" {
			a.PublishTurnActive()
		}
	})
}

func (a *Agent) validatePiExtensionCommand(content string, classified []agent.ClassifiedAttachment) error {
	if len(classified) > 0 && a.isPiExtensionCommand(content) {
		return fmt.Errorf("a Pi extension command cannot receive attachment %q", classified[0].Filename)
	}
	return nil
}

// checkPiInputActivityLocked reads input eligibility under Mu.
func (a *Agent) checkPiInputActivityLocked(steer bool) error {
	switch {
	case a.StoppedLocked():
		return fmt.Errorf("agent is stopped")
	case steer && !a.currentTurnActive:
		return agent.ErrNoActiveTurn
	case !steer && (a.currentTurnActive || a.replyPending.InputID != "" || a.replyRun != nil):
		return agent.ErrAgentBusy
	default:
		return nil
	}
}

func (a *Agent) preparePiCompact(instructions string, attachments []*leapmuxv1.Attachment) (piInputDispatch, error) {
	var dispatch piInputDispatch
	if len(attachments) > 0 {
		return dispatch, fmt.Errorf("pi compaction does not accept attachments")
	}
	payload := map[string]any{}
	if instructions != "" {
		payload["customInstructions"] = instructions
	}
	wait, err := a.beginPiCommand(CommandCompact, payload)
	if err != nil {
		return dispatch, err
	}
	dispatch.wait = func() error {
		_, err := wait(0)
		if err != nil {
			a.endPiCompaction()
		}
		// Compaction ends without agent_end. Publish the idle turn after the
		// native compact response so queued input can proceed.
		a.PublishTurnActive()
		return err
	}
	return dispatch, nil
}

func piPromptPayload(content string, classified []agent.ClassifiedAttachment, steer bool) (map[string]any, string) {
	var messageBuilder strings.Builder
	if content != "" {
		messageBuilder.WriteString(content)
	}
	images := make([]map[string]any, 0)
	isArgFreeSkill := strings.HasPrefix(content, "/skill:") && !strings.ContainsAny(content, " \t\r\n")
	for _, attachment := range classified {
		switch attachment.Kind {
		case contracts.AttachmentMediaKindText:
			if messageBuilder.Len() > 0 {
				if isArgFreeSkill {
					messageBuilder.WriteString(" \n\n")
					isArgFreeSkill = false
				} else {
					messageBuilder.WriteString("\n\n")
				}
			}
			messageBuilder.WriteString(providerkit.BuildInlineTextAttachmentBlock(attachment))
		case contracts.AttachmentMediaKindImage:
			images = append(images, map[string]any{
				"type":     "image",
				"data":     base64.StdEncoding.EncodeToString(attachment.Data),
				"mimeType": attachment.MIMEType,
			})
		case contracts.AttachmentMediaKindPdf, contracts.AttachmentMediaKindBinary, contracts.AttachmentMediaKindAudio:
			// Pi's prompt payload carries text and images only, so the
			// attachment is omitted rather than sent as junk text.
		}
	}

	text := messageBuilder.String()
	payload := map[string]any{
		"message": text,
	}
	if len(images) > 0 {
		payload["images"] = images
	}
	if steer {
		payload["streamingBehavior"] = StreamingBehaviorSteer
	} else {
		payload["streamingBehavior"] = StreamingBehaviorFollowUp
	}
	return payload, text
}

func (a *Agent) prepareLegacyPiSteer(payload map[string]any, text string) (piInputDispatch, error) {
	var dispatch piInputDispatch
	ticket := a.steers.Add(text)
	wait, err := a.beginPiCommand(CommandPrompt, payload)
	if err != nil {
		a.forgetPiSteer(ticket)
		return dispatch, err
	}
	dispatch.wait = func() error {
		raw, err := wait(a.APITimeout())
		if err != nil {
			a.forgetPiSteer(ticket)
			if _, ok := errors.AsType[*piCommandRefusal](err); ok {
				return err
			}
			return fmt.Errorf("%w: Pi did not confirm steer delivery: %v", agent.ErrDeliveryUncertain, err)
		}
		if piPromptDisposition(raw) == "handled" {
			a.steers.Echo(ticket)
			a.steers.Settle(a.orderedSink())
		}
		return nil
	}
	return dispatch, nil
}

func (a *Agent) preparePiExtensionCommand(payload map[string]any) (piInputDispatch, error) {
	var dispatch piInputDispatch
	wait, err := a.beginPiCommand(CommandPrompt, payload)
	if err != nil {
		return dispatch, err
	}
	dispatch.wait = func() error {
		_, err := wait(0)
		// Commands can finish without agent_end. Settle this dispatch before returning.
		a.PublishTurnActive()
		return err
	}
	return dispatch, nil
}

func (a *Agent) forgetPiSteer(ticket providerkit.SteerTicket) {
	a.steers.Forget(ticket)
	a.steers.Settle(a.orderedSink())
}

func (a *Agent) handlePiPromptFailure(err error) {
	if a.IsStopped() {
		// Stop owns incomplete-output persistence. A detached waiter can fail
		// after the process closes, but that is not a second visible error.
		return
	}
	// A preflight refusal owns no output. Another native run may already be active.
	slog.Error("pi prompt failed", "agent_id", a.AgentID(), "error", err)
	a.orderedSink().PersistLeapMuxNotification(map[string]any{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: err.Error(),
	})
	a.PublishTurnActive()
}

// ClearContext starts a fresh Pi session in-place.
//
// Pi's new_session response only includes a cancellation flag; we follow it
// with a get_state to pick up the new sessionFile path.
//
// The new session takes its model and its thinking level from the Pi settings, as a
// new process does, so the selected model and level are stated again before that read
// (see restateSelection), and each axis that still differs afterwards is published.
func (a *Agent) ClearContext(string) (string, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	end := a.beginSettingsChange()
	defer end()
	a.Mu.Lock()
	prior := a.settingsValuesLocked()
	a.Mu.Unlock()
	raw, err := a.sendPiCommand(CommandNewSession, nil, a.APITimeout())
	if err != nil {
		return "", err
	}
	var response struct {
		Cancelled *bool `json:"cancelled"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", fmt.Errorf("read Pi new_session response: %w", err)
	}
	if response.Cancelled == nil {
		return "", fmt.Errorf("the Pi new_session response has no cancellation status")
	}
	if *response.Cancelled {
		return "", agent.ErrContextClearCancelled
	}
	a.steers.DropAll()
	a.steers.Settle(a.orderedSink())
	a.dropIdentifiedPiSteers()
	a.endPiCompaction()
	a.restateSelection(prior)
	stateRaw, err := a.sendPiCommand(CommandGetState, nil, a.APITimeout())
	if err != nil {
		return "", fmt.Errorf("read the new Pi session: %w", err)
	}
	a.flushPiGeneration(agent.MessageCompletionInterrupted)
	a.persistIncompletePiTools(agent.MessageCompletionInterrupted)
	a.closeOpenBgTasks(bgtask.StatusStopped)
	a.settleHeldPiTurn(agent.MessageCompletionInterrupted)
	a.applyStateResponse(stateRaw)
	a.publishSettingsSince(prior)
	a.Mu.Lock()
	a.currentTurnActive = false
	a.interruptRequests = nil
	a.turnGeneration++
	// Drop the turn's start mark with the session. agent_start takes a mark only
	// when the agent holds none, so that a retried run keeps the turn's original
	// start. A mark that survived the turn this clear replaced would then make
	// the NEXT turn's divider report the time since the old turn began.
	a.turnStartedAt = time.Time{}
	a.sessionCostUsd = 0
	a.sessionCostKnown = false
	a.latestContextUsage = nil
	a.usageGeneration++
	// Drop the per-tool-call side tables with the session.
	// Only tool_execution_end also removes those records.
	// It never arrives for a call that the replaced session still ran.
	// Without this reset, the process retains that spawn prompt indefinitely.
	// A reused tool-call ID would also open the new transcript with the old instruction.
	clear(a.toolStates)
	a.closedSpans.Reset()
	a.clearPiQuestionStateLocked()
	// The plan menu this mark refers to died with the replaced session.
	a.freshImplementationPending = false
	a.nextToolOrder = 0
	a.toolCallPrompts.Clear()
	sessionID, sessionFile := a.sessionIdentityLocked(), a.sessionFile
	a.Mu.Unlock()
	a.PublishTurnActive()
	// The session was replaced. Clear all live spans and progress before the next turn.
	providerkit.ResetSpansAndProgress(a.sink)
	if sessionID == "" {
		return "", fmt.Errorf("the new Pi session has no handle")
	}
	a.sink.UpdateSessionID(sessionID)
	if sessionFile != "" {
		a.sink.UpdateSessionHandle(sessionFile)
	}
	// The replacement session can load a different extension set, so the catalog is
	// stale with the session.
	go a.refreshPiGoalControl()
	return sessionID, nil
}

// restateSelection states the selected model and level to a new session, which runs
// the model and the level of the Pi settings. The model goes first, because set_model
// takes the level of the settings. A refused model leaves the model of the settings,
// which the next state read records. An empty selection states no level, so the new
// session runs the level of the settings, which the agent observes. A refused level
// drops the selection, and the agent then observes the level that Pi runs: a selected
// Auto must not stay on a session that does not run it. The caller holds sessionMu, so
// this sends no state read of its own.
func (a *Agent) restateSelection(selected piSettingsValues) {
	timeout := a.APITimeout()
	if selected.model != "" {
		if err := a.stateModel(selected.model, selected.provider, timeout); err != nil {
			slog.Warn("pi set_model for the new session failed; showing the model that Pi runs",
				"agent_id", a.AgentID(), "model", selected.model, "error", err)
		}
	}
	if selected.effort == "" {
		return
	}
	if err := a.stateThinkingLevel(selected.effort, timeout); err != nil {
		slog.Warn("pi set_thinking_level for the new session failed; showing the level that Pi runs",
			"agent_id", a.AgentID(), "level", selected.effort, "error", err)
		a.Mu.Lock()
		if a.thinkingLevel == selected.effort {
			a.thinkingLevel = ""
		}
		a.Mu.Unlock()
	}
}

func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInputForSession(&sessionID, input, nil))
}
