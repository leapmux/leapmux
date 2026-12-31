package copilot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// Agent owns one native connection and its current session.
type Agent struct {
	resumeOutput *agent.ResumeOutput
	resumeFrames *providerkit.ResumeFrames
	*copilotConnection
	sink agent.ProviderServices
	opts agent.Options
	// memoryStartText is the start text of the shared memory for the present session.
	// sessionMu protects it.
	memoryStartText string

	// samplingOnce prevents a concurrent stop from creating a replacement sampling context.
	samplingOnce   sync.Once
	samplingCtx    context.Context
	samplingCancel context.CancelFunc

	sessionMu          sync.RWMutex
	stateMu            sync.Mutex
	sessionID          string
	accountIdentityKey string
	// options holds the settings that the session runs. Its effort is the effort that
	// someone chose through LeapMux, "" when nobody chose one:
	//   - A level, once session.create, session.resume or setNativeEffortLevel states it.
	//     The readback then follows the level that the runtime runs for that choice.
	//   - EffortAuto, once the runtime takes a session.model.switchTo with a null
	//     reasoningEffort (switchNativeModel). session.model.getCurrent cannot tell the
	//     model's default apart from a pinned level, so no readback replaces Auto.
	// No readback, model switch or session replacement puts a level that nobody chose
	// into it, so no settings report stores one.
	options optionmap.Map
	// observedEffort is the level that the runtime reports while nobody chose an effort.
	// The agent reports it as the observed value of the effort group, which the Worker
	// never stores.
	observedEffort string
	models         []*agent.ModelInfo
	active         bool
	// A compaction holds a queue turn but does not accept steering. Its request
	// revision also keeps a late reply from clearing a replacement session.
	compactingRevision uint64
	turnOrder          providerkit.TurnSeq
	activityRevision   uint64

	// outputMu serializes the native reader with send acknowledgments, session
	// replacement, and shutdown. It guards the session's output state below.
	outputMu    sync.Mutex
	closing     bool
	children    map[string]*copilotNativeChild
	openTools   map[string]*copilotOpenTool
	closedSpans providerkit.ClosedSpanSet
	// replyCaptures owns the submitted inputs still awaiting native proof.
	// outputMu orders the reader, acknowledgement, and session retirement.
	replyCaptures         map[*copilotReplyCapture]struct{}
	nextReplyCaptureOrder uint64
	// An echo can arrive before its command reply supplies the native ID.
	// Keep the echo and the following events in transcript order until then.
	deferredSteerEvents []copilotDeferredSteerEvent
	deferredSteerBytes  int
	// nextNativeToolOrder numbers the open calls, so a turn that ends with several
	// of them closes each one in the order the runtime opened it.
	nextNativeToolOrder uint64
	// turnToolUses counts the tool calls that the current turn started in the
	// root transcript. The turn end states it and restarts it. outputMu guards it.
	turnToolUses int
	// nativeText accumulates the assistant text the runtime STREAMS.
	//
	// The runtime marks every delta ephemeral and sends the assistant message only
	// once that message is complete, so a turn cut short stored nothing and the answer
	// the reader watched vanished. See closeStreamedNativeText and CP-015.
	nativeText providerkit.GenerationBuffer
	// nativeTextSegments identifies the transcript each accumulating segment belongs to, in
	// the order the runtime opened them, so a turn end writes its rows the way the
	// agent produced them.
	nativeTextSegments []copilotStreamedText
	// retries holds the retry state of each native agent. outputMu guards it.
	retries map[string]*copilotRetry
	// sqlTodos is the last accepted SQL snapshot. outputMu guards it.
	sqlTodos json.RawMessage
	// reasoningSeen prevents an embedded summary and a separate reasoning event
	// from storing the same thought twice. outputMu guards both fields.
	reasoningSeen  map[string]struct{}
	reasoningOrder []string
	// usageSeq numbers fallback live usage records when the runtime omits
	// accounting sequence and event ID. outputMu guards it.
	usageSeq uint64

	controlMu        sync.Mutex
	controls         map[string]*copilotPendingControl
	nextControlOrder uint64
	// workspaceTrust holds the folder-trust question that LeapMux asks for
	// Copilot (folder_trust.go).
	workspaceTrust providerkit.WorkspaceTrust

	// interestMu guards the event-log subscription handles of the CURRENT session.
	// The runtime returns a distinct handle for each registration and keeps the
	// subscription alive until its handle is released, so a replacement that
	// forgot them would leave the old session's interests registered for the life
	// of the process. See CP-009.
	interestMu sync.Mutex
	interests  []string

	goalMu sync.Mutex
	goal   copilotGoalSnapshot

	commandsMu            sync.Mutex
	liveCommands          []agent.CommandEntry
	liveCommandsReady     bool
	liveCommandsAttempted bool
	liveCommandsRev       uint64
	seenCommands          map[string]struct{}
	invokeCommands        map[string]agent.CommandEntry

	// backgroundWork coalesces the work offReader starts. It carries its OWN
	// mutex: its bookkeeping has nothing to do with the session snapshot, the
	// option map or the model catalog that stateMu guards, and riding that lock
	// only widened what a reader must hold in mind to order six of them.
	backgroundWork providerkit.CoalescingWork
}

var _ agent.Agent = (*Agent)(nil)
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SteerEchoReporter = (*Agent)(nil)
var _ agent.SteerSurvivor = (*Agent)(nil)
var _ agent.ContextCompactor = (*Agent)(nil)

// The keys of the background operations that offReader keeps apart.
const (
	copilotReadGoal           = "goal"
	copilotReadSettings       = "settings"
	copilotApprovePermissions = "approve-permissions"
	copilotCheckFolderTrust   = "folder-trust"
	copilotReadCommands       = "commands"
)

// offReader runs work on its own goroutine, and keeps ONE run of each key in flight.
//
// A dispatch branch that needs a round trip cannot make it inline: the response
// arrives on the reader goroutine that runs the branch, so a direct call would wait
// for itself. The runtime also states that an axis MOVED without stating what it
// became, so a burst of changes would otherwise start a request for each one -- all
// reading the same answer, and finishing in an order the last write cannot be trusted
// to respect.
//
// A request that arrives while a run is in flight therefore does not start a second
// run. It marks the key instead, and one more run follows the current one. That last
// run reads a state no earlier request can precede, so a change the in-flight run
// already passed is never lost.
//
// Each run holds sessionMu for reading, so a session replacement cannot start under
// it, and it does nothing once the process is stopped.
func (a *Agent) offReader(key string, work func()) {
	a.backgroundWork.Run(key, func() { a.runUnderNativeSession(work) })
}

// stopNativeConnection ends the process and drops the state of the session it served.
//
// A path that disposed of its session and could not open another one has nothing to
// roll back to. An agent that kept its process alive there would accept input that can
// never arrive anywhere.
func (a *Agent) stopNativeConnection() {
	a.finishNativeOutput(agent.MessageCompletionInterrupted, bgtask.StatusStopped)
	a.copilotConnection.Stop()
}

func (a *Agent) finishNativeOutput(completion agent.MessageCompletion, taskStatus bgtask.Status) {
	a.outputMu.Lock()
	a.closing = true
	a.finishDeferredSteerEvents()
	a.clearNativeChildren(completion, taskStatus)
	a.clearNativeControls()
	a.discardNativeReplyCaptures()
	a.outputMu.Unlock()
	providerkit.ResetSpansAndProgress(a.sink)
	a.forgetNativeControlEvents()
	a.clearNativeCompaction()
}

func (a *Agent) nativeTurnActive() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.active
}

// PublishTurnActive republishes the Worker-visible turn state.
//
// A model turn accepts session.send with mode:"immediate". A compaction holds
// the queue while its summary RPC runs, but it does not accept a steer.
func (a *Agent) PublishTurnActive() agent.TurnState {
	a.stateMu.Lock()
	state := a.nativeTurnStateLocked()
	sequence := a.turnOrder.NextTurnSeq()
	a.stateMu.Unlock()
	return providerkit.PublishTurnStateTo(a.sink, state, sequence)
}

// nativeTurnStateLocked separates a model turn from a compaction RPC. A model
// turn accepts an immediate steer; a compaction keeps the queue busy alone.
// The caller holds stateMu.
func (a *Agent) nativeTurnStateLocked() agent.TurnState {
	return agent.TurnState{
		Active:    a.active || a.compactingRevision != 0,
		Steerable: a.active && a.compactingRevision == 0,
	}
}

func (a *Agent) setNativeTurnActive(active bool) bool {
	a.stateMu.Lock()
	previous := a.active
	a.active = active
	a.activityRevision++
	state := a.nativeTurnStateLocked()
	sequence := a.turnOrder.NextTurnSeq()
	a.stateMu.Unlock()
	providerkit.PublishTurnStateTo(a.sink, state, sequence)
	return previous
}

func (a *Agent) rejectNativeInput(revision uint64) {
	a.stateMu.Lock()
	if revision != a.activityRevision {
		a.stateMu.Unlock()
		return
	}
	a.active = false
	state := a.nativeTurnStateLocked()
	sequence := a.turnOrder.NextTurnSeq()
	a.stateMu.Unlock()
	providerkit.PublishTurnStateTo(a.sink, state, sequence)
}

func (a *Agent) clearNativeCompaction() {
	a.stateMu.Lock()
	a.compactingRevision = 0
	a.stateMu.Unlock()
}

func (a *Agent) finishNativeCompaction(revision uint64) {
	a.stateMu.Lock()
	if a.compactingRevision != revision {
		a.stateMu.Unlock()
		return
	}
	a.compactingRevision = 0
	if a.activityRevision == revision {
		a.active = false
	}
	state := a.nativeTurnStateLocked()
	sequence := a.turnOrder.NextTurnSeq()
	a.stateMu.Unlock()
	providerkit.PublishTurnStateTo(a.sink, state, sequence)
}

// copilotBlobAttachments encodes attachments as the inline `blob` attachments of
// `session.send`. The echo of the message states them again
// (reportUnreadDocuments).
func copilotBlobAttachments(attachments []*leapmuxv1.Attachment) []map[string]string {
	classified := agent.ClassifyAttachments(attachments)
	blobs := make([]map[string]string, 0, len(classified))
	for _, attachment := range classified {
		blobs = append(blobs, map[string]string{
			"type": copilotAttachmentBlob, "displayName": attachment.Filename, "mimeType": attachment.MIMEType,
			"data": base64.StdEncoding.EncodeToString(attachment.Data),
		})
	}
	return blobs
}

func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return a.sendNativeInput(nil, input)
}

// CompactContext asks the native runtime to summarize the current session.
// The RPC can take a model turn, so the response ends the active state after
// the request leaves this method. The runtime supplies the transcript notices.
func (a *Agent) CompactContext() error {
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	if a.IsStopped() {
		return fmt.Errorf("the Copilot process is stopped")
	}
	a.stateMu.Lock()
	if a.active || a.compactingRevision != 0 {
		a.stateMu.Unlock()
		return agent.ErrAgentBusy
	}
	sessionID := a.sessionID
	if sessionID == "" {
		a.stateMu.Unlock()
		return fmt.Errorf("the Copilot session is unavailable")
	}
	a.active = true
	a.activityRevision++
	revision := a.activityRevision
	a.compactingRevision = revision
	a.stateMu.Unlock()
	a.PublishTurnActive()

	params, err := json.Marshal(map[string]any{"sessionId": sessionID, "trigger": "manual"})
	if err != nil {
		a.finishNativeCompaction(revision)
		return fmt.Errorf("encode Copilot compaction request: %w", err)
	}
	err = a.SendDetachedRequest("session.history.compact", params, providerkit.DetachedRequestOptions{}, func(raw json.RawMessage, requestErr error) {
		a.sessionMu.RLock()
		defer a.sessionMu.RUnlock()
		defer a.finishNativeCompaction(revision)
		if a.IsStopped() || a.currentNativeSessionID() != sessionID {
			return
		}
		if requestErr != nil {
			a.reportNativeCompactionError(requestErr)
			return
		}
		var result struct {
			Success *bool `json:"success"`
		}
		if json.Unmarshal(raw, &result) != nil || result.Success == nil {
			a.reportNativeCompactionError(fmt.Errorf("the Copilot runtime returned no valid compaction result"))
			return
		}
		if !*result.Success {
			a.reportNativeCompactionError(fmt.Errorf("the Copilot runtime did not compact the context"))
		}
	})
	if err != nil {
		providerkit.EndCompaction(a.sink)
		a.finishNativeCompaction(revision)
		return providerkit.ClassifyJSONRPCDeliveryError("session.history.compact", err)
	}
	return nil
}

func (a *Agent) reportNativeCompactionError(err error) {
	providerkit.EndCompaction(a.sink)
	a.sink.PersistLeapMuxNotification(map[string]any{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: fmt.Sprintf("Copilot could not compact the context: %v", err),
	})
}

func (a *Agent) sendNativeInput(expected *string, input agent.Input) (delivery agent.InputDelivery, sendErr error) {
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	if a.IsStopped() {
		return delivery, fmt.Errorf("the Copilot process is stopped")
	}
	if _, _, isSlash := agent.LeadingSlashCommand(input.Text); isSlash {
		a.ensureCommandsLoaded()
	}
	a.stateMu.Lock()
	if err := providerkit.CheckInputSession(expected, a.sessionID); err != nil {
		a.stateMu.Unlock()
		return delivery, err
	}
	if a.active || a.compactingRevision != 0 {
		a.stateMu.Unlock()
		return delivery, agent.ErrAgentBusy
	}
	if a.sessionID == "" {
		a.stateMu.Unlock()
		return delivery, fmt.Errorf("the Copilot session is unavailable")
	}
	a.active = true
	a.activityRevision++
	revision := a.activityRevision
	fleet := a.fleetOnLocked()
	sessionID := a.sessionID
	a.stateMu.Unlock()
	a.PublishTurnActive()
	if !fleet {
		if handled, commandDelivery, err := a.tryInvokeNativeCommand(sessionID, input, false, revision); handled {
			return commandDelivery, err
		}
	}
	values := copilotSendValues(input)
	if fleet {
		delete(values, copilotDisplayPrompt) // The request of a fleet has no such member.
		return agent.InputStartedTurn.WithReceipt(agent.NativeInputReceipt{}, a.startFleetTurn(values, revision))
	}
	capture := a.beginNativeReplyCapture(sessionID)
	defer func() {
		if sendErr != nil {
			a.discardNativeReplyCapture(capture)
		}
	}()
	raw, err := a.requestNativeSession("send", values)
	if err != nil {
		if _, ok := errors.AsType[*providerkit.JSONRPCResponseError](err); ok {
			a.rejectNativeInput(revision)
		}
		return delivery, providerkit.ClassifyJSONRPCDeliveryError("session.send", err)
	}
	var response struct {
		MessageID string `json:"messageId"`
	}
	if json.Unmarshal(raw, &response) != nil || response.MessageID == "" {
		return delivery, fmt.Errorf("%w: Copilot omitted the delivered message ID", agent.ErrDeliveryUncertain)
	}
	return agent.InputDelivery{Disposition: agent.InputStartedTurn, Receipt: a.acceptNativeReplyCapture(capture, response.MessageID)}, nil
}

// copilotDisplayPrompt is the text of a message that the runtime shows.
const copilotDisplayPrompt = "displayPrompt"

// copilotSendValues returns what session.send and session.fleet.start take of an input. The runtime
// shows displayPrompt, and it takes the name of a new session from it.
func copilotSendValues(input agent.Input) map[string]any {
	values := map[string]any{"prompt": providerkit.JoinMemory(input)}
	if input.Memory != "" {
		values[copilotDisplayPrompt] = input.Text
	}
	if len(input.Attachments) > 0 {
		values["attachments"] = copilotBlobAttachments(input.Attachments)
	}
	return values
}

// startFleetTurn starts a new turn as a fleet request, which tells the model to
// dispatch subagents in parallel to do the work. Copilot answers whether the
// request started; a request that did not start ends the turn that the send
// began. The caller holds sessionMu for reading.
func (a *Agent) startFleetTurn(values map[string]any, revision uint64) error {
	raw, err := a.requestNativeSession("fleet.start", values)
	if err != nil {
		err = providerkit.ClassifyJSONRPCDeliveryError("session.fleet.start", err)
		if !errors.Is(err, agent.ErrDeliveryUncertain) {
			a.rejectNativeInput(revision)
		}
		return err
	}
	var response struct {
		Started *bool `json:"started"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Started == nil {
		return fmt.Errorf("%w: Copilot omitted whether the fleet request started", agent.ErrDeliveryUncertain)
	}
	if !*response.Started {
		a.rejectNativeInput(revision)
		return fmt.Errorf("copilot did not start the fleet request")
	}
	return nil
}

// SupportsSteering reports true outside compaction. An ordinary Copilot turn
// accepts session.send with mode:"immediate"; a summary RPC does not.
func (a *Agent) SupportsSteering() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.compactingRevision == 0
}

// SteerDisposition writes the queue row when Copilot echoes the prompt.
func (*Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }

// SteerSurvivesTurnEnd keeps a late steer in Copilot's native queue.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

// SteerInput injects a user message into the RUNNING turn with Copilot's
// SendMode "immediate".
//
// The turn's activity bookkeeping is NOT touched: the turn this steers is the
// one already recorded active, and a rejected steer must not read as the turn
// ending. Contrast sendNativeInput, which owns the idle->active transition
// and therefore owns the revision it can roll back.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	var delivery agent.InputDelivery
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	if a.IsStopped() {
		return delivery, fmt.Errorf("agent is stopped")
	}
	a.stateMu.Lock()
	sessionID := a.sessionID
	if sessionID == "" {
		a.stateMu.Unlock()
		return delivery, fmt.Errorf("the Copilot session is unavailable")
	}
	active := a.active
	compacting := a.compactingRevision != 0
	a.stateMu.Unlock()
	if compacting {
		return delivery, agent.ErrAgentBusy
	}
	if !active {
		return delivery, agent.ErrNoActiveTurn
	}
	if _, _, isSlash := agent.LeadingSlashCommand(request.Content); isSlash {
		a.ensureCommandsLoaded()
		if handled, commandDelivery, err := a.tryInvokeNativeCommand(sessionID, request.Input(), true, 0); handled {
			return commandDelivery, err
		}
	}
	values := copilotSendValues(request.Input())
	values["mode"] = "immediate"
	var capture *copilotReplyCapture
	if request.InputID != "" && request.AttemptID != "" {
		capture = a.beginNativeSteerCapture(sessionID, request)
	}
	accepted := false
	defer func() {
		if !accepted && capture != nil {
			a.discardNativeReplyCapture(capture)
		}
	}()
	raw, err := a.requestNativeSession("send", values)
	if err != nil {
		return delivery, providerkit.ClassifyJSONRPCDeliveryError("session.send", err)
	}
	var response struct {
		MessageID string `json:"messageId"`
	}
	if json.Unmarshal(raw, &response) != nil || response.MessageID == "" {
		return delivery, fmt.Errorf("%w: Copilot omitted the delivered message ID", agent.ErrDeliveryUncertain)
	}
	accepted = true
	if capture != nil {
		a.acceptNativeReplyCapture(capture, response.MessageID)
	}
	// Ordinary steers return no native IDs. The queue holds
	// the row until the echo resolves it with its native receipt.
	return agent.InputDelivery{Disposition: agent.InputPendingEcho}, nil
}

// Interrupt aborts the running turn with Copilot's own `session.abort`.
//
// A stopped agent REFUSES, the way every other provider in the roster refuses.
// The worker's InterruptAgent handler reads that refusal as "not running" and
// says so; a nil here reported a stop that never happened, and the handler then
// withdrew the prompts of a process that had already gone.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	if a.IsStopped() {
		return fmt.Errorf("agent is stopped")
	}
	for _, pending := range a.pendingNativeSteerWithdrawals() {
		if a.withdrawNativeSteer(pending.messageID, pending.prompt) {
			a.dropUnreadNativeSteer(pending.capture)
		}
	}
	_, err := a.requestNativeSession("abort", nil)
	if err != nil {
		return err
	}
	if !a.nativeTurnActive() {
		a.outputMu.Lock()
		if !a.nativeTurnActive() && !a.closing {
			a.closeOpenNativeTools(nil, agent.MessageCompletionInterrupted)
			providerkit.ResetSpansAndProgress(a.sink)
		}
		a.outputMu.Unlock()
	}
	return nil
}

func (a *Agent) withdrawNativeSteer(messageID, prompt string) bool {
	raw, err := a.requestNativeSession("queue.withdrawMessage", map[string]any{
		"messageId": messageID, "expectedPrompt": prompt,
	})
	if err != nil {
		slog.Warn("withdraw a Copilot steer before the stop", "agent_id", a.AgentID(), "error", err)
		return false
	}
	var response struct {
		Removed *bool `json:"removed"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Removed == nil {
		slog.Warn("Copilot returned no steer withdrawal result", "agent_id", a.AgentID())
		return false
	}
	return *response.Removed
}

func (a *Agent) Stop() {
	a.NoteIntentionalStop()
	a.samplingContext()
	a.samplingCancel()
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.outputMu.Lock()
	a.closing = true
	a.outputMu.Unlock()
	if !a.IsStopped() && a.currentNativeSessionID() != "" {
		// Release the subscriptions before the suspend, while the session still
		// accepts session work. A suspended session accepts a release as well
		// (CP-009), but the order that needs no exception is the simpler rule.
		a.releaseNativeControlEvents()
		params, err := json.Marshal(map[string]string{"sessionId": a.currentNativeSessionID()})
		if err == nil {
			_, err = a.SendRequest("session.suspend", params, 2*time.Second)
		}
		if err != nil {
			slog.Debug("Suspend Copilot before process exit", "agent_id", a.AgentID(), "error", err)
		}
	}
	a.copilotConnection.Stop()
	completion := a.ProcessExitCompletion()
	a.finishNativeOutput(completion, agent.IncompleteTaskStatus(completion))
	a.setNativeTurnActive(false)
}

func (a *Agent) Wait() error {
	err := a.copilotConnection.Wait()
	completion := a.ProcessExitCompletion()
	a.finishNativeOutput(completion, agent.IncompleteTaskStatus(completion))
	a.setNativeTurnActive(false)
	return err
}

func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return a.sendNativeInput(&sessionID, input)
}

// samplingContext supplies one cancellation scope for sampling on this process.
// Stop cancels it before it takes sessionMu. Native shutdown keeps the process context.
func (a *Agent) samplingContext() context.Context {
	a.samplingOnce.Do(func() {
		a.samplingCtx, a.samplingCancel = context.WithCancel(a.Context())
	})
	return a.samplingCtx
}
