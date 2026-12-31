package claude

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Agent manages a single Claude Code process.
type Agent struct {
	resumeOutput        *agent.ResumeOutput
	resumeFrames        *providerkit.ResumeFrames
	resumeBudget        time.Duration
	firstInputPending   bool
	providerkit.Process // shared process lifecycle (Stop, Wait, Stderr, etc.)

	model            string
	sessionID        string
	workingDir       string
	homeDir          string
	sink             agent.ProviderServices
	sideQuestionText func(string)

	// Claude Code-specific state.
	contextUsage         *contextUsageSnapshot
	compactionLive       bool
	turnActive           bool
	inputMu              sync.Mutex
	turnEndRevision      uint64
	turnInputRevision    uint64
	inputReply           *claudeInputReply
	pendingSteers        map[string]*claudePendingSteer
	nextSteerOrder       uint64
	inferredTurnEvidence *claudeInferredTurnEvidence
	// sessionStateReported records that this CLI publishes
	// `system`/`session_state_changed`. Once it does, the output heuristic
	// stands down for the life of the process: the CLI states its own turn
	// state, so nothing else needs to be read as evidence of one, and no frame
	// the vendor adds later can start a turn that nothing ends.
	sessionStateReported bool
	nativeBusyRevision   uint64

	// awaitedInputRevision identifies the input whose result the CLI still owes.
	// Zero means the agent awaits no result. An older idle cannot release a queued prompt.
	awaitedInputRevision uint64
	// interruptRequested records that the user stopped the running turn.
	// The result takes the note. An idle report clears any unused note.
	// Guarded by a.Mu. See noteInterruptRequested.
	interruptRequested     bool
	thirdPartyFromSettings bool // third-party LLM provider detected from settings at startup
	// hasGoalCommand records whether the running CLI advertises /goal in its
	// init frame's slash_commands. The command shipped in 2.1.139, so this is
	// read from the process rather than assumed -- see observeSlashCommands.
	// Guarded by a.Mu.
	hasGoalCommand bool
	// goalCommandKnown records whether the init frame arrived at all. Absent is
	// not the same answer as false: before the frame the capability is UNKNOWN,
	// and ObserveGoalCommand must not drop a delivered command for a process
	// that has the feature but has not said so yet. Guarded by a.Mu.
	goalCommandKnown      bool
	liveCommands          []agent.CommandEntry
	liveCommandsReady     bool
	liveCommandsRev       uint64
	terminalSlashCommands map[string]struct{}

	controlReplies          providerkit.Correlator[string]
	heldAPIErrorMu          sync.Mutex
	heldAPIError            *claudeHeldAPIError
	transcripts             claudeTranscriptIndex
	readerFinalReservation  chan struct{}
	finalHoldOnce           sync.Once
	confirmedPermissionMode string
	// prePlanMode is the confirmed mode that the session had when it entered plan mode, or
	// "" when it has none. An approved plan exit returns to it (PlanExitMode).
	prePlanMode string
	// The request identity exists before its first write. A deferred request
	// supplies the displayed mode until its matching reply arrives.
	permissionModeChange *permissionModeChange
	permissionModeMu     sync.Mutex
	incomingControls     map[string]*claudePendingControl
	approvalWork         providerkit.CoalescingWork
	autoCompactWork      providerkit.CoalescingWork
	// autoCompactModel is the model that the last published auto_compact value describes. See publishAutoCompact.
	autoCompactModel string
	// unresolvedSettings records flag axes whose last write had no successful
	// get_settings readback.
	unresolvedSettings map[string]struct{}

	// Settings state from initialize response and runtime updates.
	outputStyle           string
	availableOutputStyles []string
	fastMode              string // "on" / "off"
	alwaysThinking        string // "on" / "off"
	// directory has the start text of the shared memory. It is nil without one.
	directory         *agentdir.Dir
	autoModeAvailable bool
	// chosenEffort is the effort that someone chose: a level, Ultracode or Auto,
	// from the stored options at launch or from an UpdateSettings request. It is
	// "" when nobody chose one, and Claude Code then runs the effortLevel of its
	// settings files. Only a choice is the current value of the effort group,
	// reaches a settings snapshot or a persist map, and is stated to the CLI.
	// Guarded by a.Mu.
	chosenEffort string
	// reportedEffort is the effort that get_settings reported last, decoded by
	// effortFromApplied: a level or Ultracode, never EffortAuto. While nobody
	// chose an effort, it is the observed value of the effort group, which the
	// Worker never stores. Guarded by a.Mu.
	reportedEffort string
	// builtInAutoEffort records that the CLI runs its built-in automatic effort:
	// the last effortLevel that the CLI accepted was null (see
	// builtInAutoFlagSettings). get_settings reports that effort as a concrete
	// level, so refreshSettingsFromAgent reads this field to keep a chosen
	// EffortAuto. sendApplyFlagSettings writes it. Guarded by a.Mu.
	builtInAutoEffort bool

	// availableModels is the model catalog discovered from the initialize
	// response. It is written only during Start's pre-registration
	// startup handshake (convertClaudeModels, then a possible ensureSettledModelListed
	// insert) and never mutated afterward, so reads are safe without a.Mu (callers may
	// already hold it). nil/empty ⇒ fall back to the static claudeCodeAvailableModels
	// catalog.
	availableModels []*agent.ModelInfo
	// Native thinking capabilities stay immutable after startup.
	thinkingOffSupport map[string]bool
	// Mu guards the account-default resolution when the first native readback arrives.
	accountDefaultModel string
	// usageAccount caches the canonical account metadata parsed from initialize.account
	// or get_usage so live usage records and quota observations can attach it. Guarded by a.Mu.
	usageAccount *agent.UsageAccountInfo
	// activeOverageByTier tracks whether each Claude rate-limit tier currently
	// reports active overage consumption from live rate_limit_event frames.
	// Guarded by a.Mu.
	activeOverageByTier map[string]bool
	// usageDedup tracks the highest total tokens emitted per (message.id, requestId)
	// so multi-block streaming assistant frames can update monotonically.
	usageDedupMu sync.Mutex
	usageDedup   providerkit.CappedMap[string, int64]

	// tasks indexes everything this agent knows about a Claude task. It carries
	// its own mutex, so the eight maps no longer contend on Process.Mu --
	// the process-lifecycle lock every provider embeds, which guards `stopped`,
	// the model, and the effort. A value, not a pointer: Agent is
	// built at many sites that do not go through Start, and a nil
	// receiver would be reachable from every one of them.
	tasks       claudeTaskIndex
	outputOrder claudeOutputOrder
	// workflows draws the agent rows of Workflow runs. A value, not a pointer,
	// for the same reason as tasks.
	workflows claudeWorkflowRuns
	openTools claudeOpenToolStore
}

type claudeOpenTool struct {
	raw          []byte
	parentSpanID string
	sessionID    string
}

type claudeOpenToolStore struct {
	mu       sync.Mutex
	root     providerkit.ToolSpanLedger[claudeOpenTool]
	children map[string]*providerkit.ToolSpanLedger[claudeOpenTool]
}

func (s *claudeOpenToolStore) ledgerLocked(childID string, create bool) *providerkit.ToolSpanLedger[claudeOpenTool] {
	if childID == "" {
		return &s.root
	}
	if s.children == nil {
		if !create {
			return nil
		}
		s.children = make(map[string]*providerkit.ToolSpanLedger[claudeOpenTool])
	}
	ledger := s.children[childID]
	if ledger == nil && create {
		ledger = &providerkit.ToolSpanLedger[claudeOpenTool]{}
		s.children[childID] = ledger
	}
	return ledger
}

// open records a non-spawning tool span. Callers supply an immutable raw frame
// slice cloned once per assistant message.
func (s *claudeOpenToolStore) open(childID, spanID, toolName, parentSpanID, sessionID string, raw []byte) {
	if spanID == "" || claudeToolSpawnsSubagent(toolName) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ledger := s.ledgerLocked(childID, true)
	ledger.Open(spanID, toolName, false, claudeOpenTool{
		raw:          raw,
		parentSpanID: parentSpanID,
		sessionID:    sessionID,
	})
}

func (s *claudeOpenToolStore) completeNative(childID, spanID string) {
	if spanID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ledger := s.ledgerLocked(childID, false)
	if ledger == nil {
		return
	}
	ledger.CompleteNative(spanID)
}

// wasForceClosed reports whether spanID was force-closed by interrupt or
// teardown. It returns false for spans that are currently open, workflow spans
// released early by task_started, and spans never tracked in the ledger (such
// as spawning Agent/Task calls).
func (s *claudeOpenToolStore) wasForceClosed(childID, spanID string) bool {
	if spanID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wasForceClosedLocked(childID, spanID)
}

func (s *claudeOpenToolStore) wasForceClosedLocked(childID, spanID string) bool {
	ledger := s.ledgerLocked(childID, false)
	if ledger == nil {
		return false
	}
	return ledger.WasClosed(spanID)
}

// allToolResultsForceClosed reports whether blocks contains at least one
// tool_result block, contains no non-tool_result blocks, and every tool_use_id
// that it refers to was already force-closed by interrupt or teardown (excluding
// workflow spans released early by task_started, whose native tool_result
// must still persist).
func (s *claudeOpenToolStore) allToolResultsForceClosed(childID string, blocks []contentBlock) bool {
	if len(blocks) == 0 {
		return false
	}
	var ids []string
	for _, block := range blocks {
		if block.Type != "tool_result" || block.ToolUseID == "" {
			return false
		}
		ids = append(ids, block.ToolUseID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if !s.wasForceClosedLocked(childID, id) {
			return false
		}
	}
	return true
}

func (s *claudeOpenToolStore) markWorkflowSpanReleased(spanID string) {
	if spanID == "" {
		return
	}
	s.mu.Lock()
	s.root.Delete(spanID)
	s.mu.Unlock()
}

func (s *claudeOpenToolStore) drain(childID string) []providerkit.OpenToolEntry[claudeOpenTool] {
	s.mu.Lock()
	defer s.mu.Unlock()
	ledger := s.ledgerLocked(childID, false)
	if ledger == nil {
		return nil
	}
	return ledger.DrainAll()
}

func (s *claudeOpenToolStore) forgetChild(childID string) {
	if childID == "" {
		return
	}
	s.mu.Lock()
	delete(s.children, childID)
	s.mu.Unlock()
}

func (s *claudeOpenToolStore) reset() {
	s.mu.Lock()
	s.root = providerkit.ToolSpanLedger[claudeOpenTool]{}
	clear(s.children)
	s.mu.Unlock()
}

func (s *claudeOpenToolStore) drainAllChildren() map[string][]providerkit.OpenToolEntry[claudeOpenTool] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.children) == 0 {
		return nil
	}
	drained := make(map[string][]providerkit.OpenToolEntry[claudeOpenTool], len(s.children))
	for childID, ledger := range s.children {
		if entries := ledger.DrainAll(); len(entries) > 0 {
			drained[childID] = entries
		}
	}
	return drained
}

func claudeBuildClosingRow(entry providerkit.OpenToolEntry[claudeOpenTool]) (agent.MessageContent, agent.SpanInfo, bool) {
	if len(entry.Data.raw) == 0 {
		return agent.MessageContent{}, agent.SpanInfo{}, false
	}
	return agent.MessageContent{
		Original:       bytes.Clone(entry.Data.raw),
		AgentSessionID: entry.Data.sessionID,
	}, agent.SpanInfo{
		SpanID:       entry.SpanID,
		ParentSpanID: entry.Data.parentSpanID,
		SpanType:     entry.SpanType,
		Closing:      true,
	}, true
}

func (a *Agent) closeClaudeToolsOnSink(sink agent.ProviderServices, entries []providerkit.OpenToolEntry[claudeOpenTool], completion agent.MessageCompletion, discarding bool) {
	if sink == nil {
		return
	}
	if !discarding && len(entries) > 0 {
		providerkit.CloseToolSpans(sink, entries, completion, claudeBuildClosingRow)
	}
	providerkit.ResetSpansAndProgress(sink)
}

func (a *Agent) Stop() {
	a.Process.Stop()
	a.finishClaudeProcessExit()
}

func (a *Agent) Wait() error {
	err := a.Process.Wait()
	a.finishClaudeProcessExit()
	providerkit.RemoveAgentDir("claude", a.AgentID(), a.directory)
	return err
}

func (a *Agent) finishClaudeProcessExit() {
	a.joinFinalHoldReservation()
	a.retireClaudeInputReply()
	a.withdrawControls()
	completion := a.ProcessExitCompletion()
	discarding := a.IsDiscardingOutput()
	if a.sink != nil {
		a.closeClaudeToolsOnSink(a.sink, a.openTools.drain(""), completion, discarding)
		drainedChildren := a.openTools.drainAllChildren()
		childIDs := make([]string, 0, len(drainedChildren))
		for childID := range drainedChildren {
			childIDs = append(childIDs, childID)
		}
		slices.Sort(childIDs)
		for _, childID := range childIDs {
			a.closeClaudeToolsOnSink(a.sink.ChildSink(childID), drainedChildren[childID], completion, discarding)
			a.openTools.forgetChild(childID)
		}
	}
}

func (a *Agent) liveClaudeOutput() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.liveClaudeOutputLocked()
}

func (a *Agent) liveClaudeOutputLocked() bool {
	if a.StoppedLocked() || a.ProcessExitedLocked() {
		return false
	}
	select {
	case <-a.ProcessDone():
		return false
	default:
		return true
	}
}

// Interrupt aborts the current turn by sending the Claude Code
// interrupt control_request. This matches the wire format the
// frontend's buildInterruptRequest produced before the dedicated RPC,
// and the receiving claudeProvider.IsInterrupt detects:
//
//	{"type":"control_request","request_id":"...",
//	 "request":{"subtype":"interrupt"}}
//
// The call returns the underlying error when the process exited or the stop prevents delivery.
// Claude Code acknowledges an interrupt outside a turn without an error.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	if a.IsStopped() {
		return fmt.Errorf("agent is stopped")
	}
	// Noted BEFORE the request goes out, the way every other provider notes its
	// own stop. The reader goroutine hands the acknowledgement to the wait below
	// and reads the NEXT line at once, and that line is the `result` of the turn
	// the interrupt just aborted -- so a note taken after the wait races the
	// native result handler that spends it, and loses whenever the reader wins.
	// The turn then reads as the failure its subtype claims.
	//
	// A failed send leaves the note standing, because the failure that reaches
	// here is a control TIMEOUT far more often than a lost write, and the CLI
	// that answered late still aborted the turn. The note costs nothing if it is
	// wrong: an idle report drops an unused note.
	wasActive := a.noteInterruptRequested()
	// Use the agent's own context so a process exit unblocks the
	// wait. APITimeout caps how long we hold the caller; the control
	// protocol itself is fast (single round-trip).
	_, err := a.sendControlAndWait(a.Context(), `{"subtype":"interrupt"}`, a.APITimeout())
	if err == nil && !wasActive {
		a.closeIdleOpenRootTools()
	}
	return err
}

func (a *Agent) closeIdleOpenRootTools() {
	if a.sink == nil {
		return
	}
	done := make(chan struct{})
	var doneOnce sync.Once
	finish := func() {
		doneOnce.Do(func() { close(done) })
	}
	route, err := a.reserveRoutedClaudeRootOutput("close idle Claude open tools", func(func()) claudeRootSequence {
		destination := a.rootTranscript()
		base := destination.capture(agent.MessageContent{}, agent.SpanInfo{})
		spans := agent.TranscriptFrameSpans(base, destination.sink)
		isCurrent := func() bool {
			return a.rootDestinationIsCurrent(destination, base)
		}
		var drained bool
		var pending []claudeClosingToolOp
		return func(sequence agent.TranscriptSequence) error {
			if !drained {
				if !isCurrent() {
					finish()
					return nil
				}
				a.Mu.Lock()
				active := a.turnActive
				a.Mu.Unlock()
				if active {
					finish()
					return nil
				}
				drained = true
				entries := a.openTools.drain("")
				if len(entries) == 0 {
					finish()
					return nil
				}
				pending = makeClaudeClosingToolOps(entries)
			}
			if err := a.persistClaudeClosingToolsInSequence(sequence, destination, spans, isCurrent, &pending, agent.MessageCompletionInterrupted); err != nil {
				return err
			}
			resetClaudeSpansAndProgress(destination, spans, isCurrent, false)
			finish()
			return nil
		}
	})
	if err != nil {
		a.reportClaudeSequenceError("close idle Claude open tools", err)
		return
	}
	route()
	timeout := a.APITimeout()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := a.Clock().NewTimer(timeout, "claude idle interrupt close")
	defer timer.Stop("claude idle interrupt close")
	var ctxDone <-chan struct{}
	if ctx := a.Context(); ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case <-done:
	case <-ctxDone:
	case <-timer.C:
	}
}

// noteInterruptRequested records that the USER stopped the running turn, so the
// `result` that ends it can carry LeapMux's own completion.
//
// The command-line interface reports an interrupted turn as
// `subtype: error_during_execution` with `is_error: true`, which is the same shape it
// uses for a genuine failure, and its `errors` array carries its own diagnostics. The
// subtype therefore cannot tell the two apart. LeapMux can: it asked for the stop.
//
// The note does not mark the turn alone. The CLI can end the turn before it reads
// the stop, and that turn keeps its own outcome. The `result` marks the turn only when
// it also states the abort: see messageEnvelope.statesAbortedTurn.
//
// The note is taken only while a turn is running. Claude acknowledges an interrupt
// sent outside a turn and sends no `result` for it, so a note taken there would wait
// and then mislabel the NEXT turn's outcome.
func (a *Agent) noteInterruptRequested() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.turnActive {
		a.interruptRequested = true
		return true
	}
	return false
}

// SendInput writes a user message to the agent's stdin.
func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendClaudeInput(nil, input))
}

// PublishTurnActive republishes the Worker-visible turn state from turnActive,
// the single source. Call it after EVERY critical section that writes that
// field.
//
// It re-reads rather than taking a value, so a caller cannot publish something
// the field does not say, and a missing call is the only way the two can drift.
// Never called with a.Mu held: the sink broadcasts, and a broadcast can block on
// a slow transport.
//
// seq comes from the SAME critical section that reads the flag. Two goroutines
// reach the sink unordered -- the reader that ends a turn, and the drain that a
// refusal answers -- so without it the older value can land second and latch a
// turn that is over.
func (a *Agent) PublishTurnActive() agent.TurnState {
	return a.publishTurnActive(a.sink)
}

func (a *Agent) publishTurnActive(sink agent.TurnServices) agent.TurnState {
	a.Mu.Lock()
	active := a.turnActive
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	return providerkit.PublishSteerableTurnActiveTo(sink, active, seq)
}

// armTurn records a turn that the CLI runs and this Worker did not start. The
// output handler calls it for root output that only a live turn produces.
//
// It publishes on the rising edge alone. Every assistant message of one turn
// reaches it, and the publish reconciles the Worker's input queue, so a
// streaming turn would otherwise repeat that work once per message block.
func (a *Agent) armTurn() {
	a.Mu.Lock()
	if !a.liveClaudeOutputLocked() {
		a.Mu.Unlock()
		return
	}
	already := a.turnActive
	a.turnActive = true
	a.Mu.Unlock()
	if already {
		return
	}
	a.PublishTurnActive()
}

// publishesSessionState reports whether this CLI stated its own turn state at
// least once.
func (a *Agent) publishesSessionState() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.sessionStateReported
}

// prepareSessionIdle applies the CLI's idle state at the current output position.
//
// An idle is stale after a later native busy state or while a sent input awaits its result.
// Claude can emit idle before it reads that input. Accepting that idle would release the queue into the new turn.
// The returned operation retains any unfinished reports for an output retry.
func (a *Agent) prepareSessionIdle(busyRevision uint64, sink agent.ProviderServices, observedSteers []*claudePendingSteer) func() error {
	a.Mu.Lock()
	if a.awaitedInputRevision != 0 || a.nativeBusyRevision != busyRevision {
		a.Mu.Unlock()
		return nil
	}
	pending := a.takeObservedClaudeSteersLocked(observedSteers)
	retired := a.disarmTurnLocked()
	a.Mu.Unlock()
	reports := make([]func() error, 0, len(pending))
	for _, steer := range pending {
		reports = append(reports, sink.CaptureSteerResolution(steer.unconfirmedResolution()))
	}
	return func() error {
		for len(reports) > 0 {
			if err := reports[0](); err != nil {
				return err
			}
			reports[0] = nil
			reports = reports[1:]
		}
		a.cancelControls(retired)
		a.publishTurnActive(sink)
		return nil
	}
}

// disarmTurnLocked keeps the idle check and the turn change under the same lock.
func (a *Agent) disarmTurnLocked() map[string]string {
	a.turnActive = false
	return a.recordClaudeResultEdgeLocked()
}

func (a *Agent) recordClaudeResultEdgeLocked() map[string]string {
	a.turnEndRevision++
	// A stop note cannot carry into a later result or turn.
	a.interruptRequested = false
	return a.takeControlsLocked(func(record *claudePendingControl) bool { return record.agentID == "" })
}

// Agent steers. Manager.SupportsSteering answers false, with no build error, for a
// provider that stops satisfying InputSteerer, so this assertion makes that
// regression a compile error.
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SteerEchoReporter = (*Agent)(nil)
var _ agent.SteerSurvivor = (*Agent)(nil)

func (*Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }
func (*Agent) SteerSurvivesTurnEnd() bool               { return true }

// SupportsSteering always reports true. The Claude Code stream-json protocol
// accepts a priority:"next" user message during any turn, so the capability
// needs no handshake discovery.
func (a *Agent) SupportsSteering() bool { return true }

// SteerInput writes the input as a priority:"next" user message. Claude Code
// folds such a message into the running turn as a queued command, and that fold
// keeps only the text blocks and the image blocks (the queued_command
// attachment of 2.1.289). A PDF would lose its document block there. SteerInput
// therefore refuses an input that carries a file other than a text file or an
// image as unsupported, and the worker sends that input as the next turn, where
// the CLI reads every block. The refusal depends on the input alone, so it
// comes before the turn check.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	if !a.resumeOutput.SettingsReady() {
		return agent.InputDelivery{}, agent.ErrSteeringUnsupported
	}
	classified := agent.ClassifyAttachments(request.Attachments)
	for _, attachment := range classified {
		if attachment.Kind != contracts.AttachmentMediaKindText && attachment.Kind != contracts.AttachmentMediaKindImage {
			return agent.InputDelivery{}, fmt.Errorf("%w: a steered turn of Claude Code keeps text and images only, so %q goes in the next turn",
				agent.ErrSteeringUnsupported, attachment.Filename)
		}
	}
	return agent.InputPendingEcho.WithReceipt(agent.NativeInputReceipt{}, a.steerClaudeInput(request, classified))
}

func marshalClaudeUserInput(inputID, priority string, input agent.Input, classified []agent.ClassifiedAttachment) ([]byte, error) {
	msg := UserInputMessage{
		Type:     MessageTypeUser,
		UUID:     inputID,
		Priority: priority,
		Message: UserInputContent{
			Role: "user",
		},
	}
	if len(classified) == 0 && input.Memory == "" {
		// Plain text uses the protocol's string content. A list that holds only
		// nil entries carries no attachment, so it is plain text too.
		msg.Message.Content = input.Text
	} else {
		msg.Message.Content = buildClaudeContentBlocks(input, classified)
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("marshal input: %w", err)
	}
	return append(data, '\n'), nil
}

func (a *Agent) sendClaudeInput(expected *string, input agent.Input) (agent.NativeInputReceipt, error) {
	defer a.PublishTurnActive()
	inputID := uuid.NewString()
	data, err := marshalClaudeUserInput(inputID, "", input, agent.ClassifyAttachments(input.Attachments))
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	// Serialize input writes without blocking state updates or Stop on the process mutex.
	a.inputMu.Lock()
	unlock := sync.OnceFunc(a.inputMu.Unlock)
	defer unlock()
	if a.firstInputPending {
		return agent.NativeInputReceipt{}, agent.ErrAgentBusy
	}
	verify := false
	if a.resumeFrames != nil {
		select {
		case <-a.resumeFrames.Done():
			verify = !a.resumeOutput.SettingsReady()
		default:
			verify = true
		}
	}
	if verify {
		if _, _, err := a.resumeOutput.Decision(); err != nil {
			return agent.NativeInputReceipt{}, err
		}
	}

	a.Mu.Lock()
	if err := providerkit.CheckInputSession(expected, a.sessionID); err != nil {
		a.Mu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return agent.NativeInputReceipt{}, fmt.Errorf("agent is stopped")
	}
	inferredTurnPending := !a.sessionStateReported && a.inferredTurnEvidence != nil && a.inferredTurnEvidence.pending > 0
	if a.turnActive || inferredTurnPending {
		a.Mu.Unlock()
		return agent.NativeInputReceipt{}, agent.ErrAgentBusy
	}
	endRevision := a.turnEndRevision
	a.turnInputRevision++
	a.awaitedInputRevision = a.turnInputRevision
	retired := a.inputReply
	a.inputReply = nil
	var reply *claudeInputReply
	if a.sessionID != "" {
		reply = &claudeInputReply{receipt: agent.NativeInputReceipt{SessionID: a.sessionID, InputID: inputID}}
		a.inputReply = reply
	}
	a.Mu.Unlock()
	a.retireUnprovedClaudeReply(retired)
	if verify {
		a.firstInputPending = true
		defer func() { a.inputMu.Lock(); a.firstInputPending = false; a.inputMu.Unlock() }()
		timer := a.Clock().NewTimer(a.resumeBudget, "Claude resume proof")
		defer timer.Stop("Claude resume proof")
		written, err := a.EnqueueStdin(data)
		unlock()
		if err == nil {
			err = a.awaitResumeDelivery(written, timer.C)
		}
		if err != nil {
			a.Mu.Lock()
			if a.inputReply == reply {
				a.inputReply = nil
			}
			if a.awaitedInputRevision == a.turnInputRevision {
				a.awaitedInputRevision = 0
			}
			a.Mu.Unlock()
			return agent.NativeInputReceipt{}, err
		}
	}
	var writeErr error
	if !verify {
		writeErr = a.WriteStdin(data)
	}
	a.Mu.Lock()
	var receipt agent.NativeInputReceipt
	if reply != nil {
		if writeErr == nil || reply.acknowledged {
			receipt = reply.receipt
		} else if a.inputReply == reply {
			a.inputReply = nil
		}
	}
	delivered := writeErr == nil || receipt.InputID != ""
	if a.turnEndRevision == endRevision {
		if delivered && !a.StoppedLocked() {
			a.turnActive = true
		} else if !a.turnActive {
			a.awaitedInputRevision = 0
		}
	}
	a.Mu.Unlock()
	if !delivered {
		return agent.NativeInputReceipt{}, fmt.Errorf("write stdin: %w", writeErr)
	}
	return receipt, nil
}

func (a *Agent) awaitResumeDelivery(written <-chan error, expired <-chan time.Time) error {
	drained, canceled := a.resumeFrames.Done(), a.Context().Done()
	for written != nil || drained != nil {
		select {
		case err := <-written:
			if err != nil {
				a.resumeOutput.Reject(err)
				return err
			}
			written = nil
			continue
		case <-drained:
			drained = nil
		case <-expired:
			a.resumeOutput.Reject(agent.ErrResumeUnverified)
			expired = nil
		case <-canceled:
			a.resumeOutput.Reject(a.Context().Err())
			canceled = nil
		}
		if !a.resumeOutput.SettingsReady() {
			// A completed write can prove that zero bytes reached the pipe.
			// Never wait for a blocked writer after cancellation or timeout.
			select {
			case err := <-written:
				if err != nil {
					return err
				}
			default:
			}
			return agent.ErrDeliveryUncertain
		}
	}
	return nil
}

func (a *Agent) checkClaudeSteerStateLocked() error {
	if a.StoppedLocked() {
		return fmt.Errorf("agent is stopped")
	}
	if !a.turnActive {
		return agent.ErrNoActiveTurn
	}
	if a.sessionID == "" {
		return agent.ErrInputSessionChanged
	}
	return nil
}

func (a *Agent) steerClaudeInput(request agent.SteerRequest, classified []agent.ClassifiedAttachment) error {
	defer a.PublishTurnActive()
	// Fast-check turn state before base64-encoding attachments or marshaling stdin.
	a.Mu.Lock()
	if err := a.checkClaudeSteerStateLocked(); err != nil {
		a.Mu.Unlock()
		return err
	}
	a.Mu.Unlock()

	inputID := uuid.NewString()
	data, err := marshalClaudeUserInput(inputID, "next", request.Input(), classified)
	if err != nil {
		return err
	}

	a.inputMu.Lock()
	defer a.inputMu.Unlock()

	a.Mu.Lock()
	if err := a.checkClaudeSteerStateLocked(); err != nil {
		a.Mu.Unlock()
		return err
	}
	endRevision := a.turnEndRevision
	a.turnInputRevision++
	inputRevision := a.turnInputRevision
	var steer *claudePendingSteer
	if request.InputID != "" && request.AttemptID != "" {
		a.nextSteerOrder++
		steer = &claudePendingSteer{
			order: a.nextSteerOrder,
			resolution: agent.SteerResolution{
				InputID: request.InputID, AttemptID: request.AttemptID,
				Receipt: agent.NativeInputReceipt{SessionID: a.sessionID, InputID: inputID},
			},
		}
		if a.pendingSteers == nil {
			a.pendingSteers = make(map[string]*claudePendingSteer)
		}
		a.pendingSteers[inputID] = steer
	}
	a.Mu.Unlock()

	writeErr := a.WriteStdin(data)
	a.Mu.Lock()
	delivered := writeErr == nil || (steer != nil && steer.acknowledged)
	if steer != nil {
		if delivered {
			if !steer.acknowledged {
				stillPending := a.pendingSteers[inputID] == steer && !a.StoppedLocked() &&
					a.sessionID == steer.resolution.Receipt.SessionID &&
					(a.turnActive || a.turnEndRevision == endRevision)
				if !stillPending {
					if a.pendingSteers[inputID] == steer {
						delete(a.pendingSteers, inputID)
					}
					a.Mu.Unlock()
					return fmt.Errorf("%w: Claude turn settled while writing steer", agent.ErrDeliveryUncertain)
				}
				steer.written = true
			}
		} else if a.pendingSteers[inputID] == steer {
			delete(a.pendingSteers, inputID)
		}
	}
	if delivered && !a.StoppedLocked() && a.turnEndRevision == endRevision {
		// Do not wait again for a result that arrived during the write.
		a.awaitedInputRevision = inputRevision
	}
	a.Mu.Unlock()
	if !delivered {
		return fmt.Errorf("%w: write Claude steer: %w", agent.ErrDeliveryUncertain, writeErr)
	}
	return nil
}

// buildClaudeContentBlocks converts the input and its classified attachments
// into Claude Code's content block array.
//
// The shared memory comes first, in a block of its own: Claude Code's title
// readers skip a block that opens with a tag (see claudeContextMarkup).
//
// Then comes every attachment, in the order that the user attached it, and the
// prompt text comes last. Claude Code reads the prompt of an array message from
// its LAST block, and only when that block is text (processUserInputBase). The
// prompt controls this per-prompt work:
//   - The slash-command dispatch.
//   - The @-mention and skill-mention expansion.
//   - The "ultrathink" keyword.
//
// A prompt before the attachments makes the CLI do that work incorrectly. The
// model still receives every block. The failure depends on the last block:
//   - An image or a document gives no prompt, so the CLI skips the work.
//   - A text attachment makes the CLI do the work on the attached file instead
//     of on the prompt.
//
// Claude Code's own producers use the same order. Its handler for inbound file
// attachments puts the images before the text, and it adds @-path references to
// the last text block.
//
// An empty prompt adds no text block. The CLI sends the blocks to the Messages
// API, and that API refuses an empty text block.
func buildClaudeContentBlocks(input agent.Input, classified []agent.ClassifiedAttachment) []any {
	blocks := make([]any, 0, len(classified)+2)
	text := func(content string) {
		if content != "" {
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": content,
			})
		}
	}
	text(input.Memory)
	for _, attachment := range classified {
		blocks = append(blocks, claudeAttachmentBlock(attachment))
	}
	text(input.Text)
	return blocks
}

// claudeAttachmentBlock converts one attachment into its content block: a text
// block for a text file, a document block for a PDF, and an image block for an
// image. ValidateAttachment refuses a binary file before it reaches here.
func claudeAttachmentBlock(attachment agent.ClassifiedAttachment) map[string]any {
	switch attachment.Kind {
	case contracts.AttachmentMediaKindText:
		return map[string]any{
			"type": "text",
			"text": providerkit.BuildInlineTextAttachmentBlock(attachment),
		}
	case contracts.AttachmentMediaKindPdf:
		return claudeBase64Block("document", attachment)
	default:
		return claudeBase64Block("image", attachment)
	}
}

// claudeBase64Block carries the bytes of one attachment in a block of
// blockType, with a base64 source.
func claudeBase64Block(blockType string, attachment agent.ClassifiedAttachment) map[string]any {
	return map[string]any{
		"type": blockType,
		"source": map[string]any{
			"type":       "base64",
			"media_type": attachment.MIMEType,
			"data":       base64.StdEncoding.EncodeToString(attachment.Data),
		},
	}
}

func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendClaudeInput(&sessionID, input))
}
