package qoder

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Agent owns one Qoder process and the session it serves.
type Agent struct {
	resumeOutput    *agent.ResumeOutput
	resumeFrames    *providerkit.ResumeFrames
	startupComplete bool // protected by outputMu
	providerkit.Process

	sink      agent.ProviderServices
	opts      agent.Options
	directory *agentdir.Dir

	mu                       sync.Mutex
	sessionID                string
	accountIdentityKey       string
	model                    string
	models                   []qoderModelEntry
	modelsReported           bool
	customModels             []qoderModel
	permissionMode           string
	disabledPermissionModes  []string
	planMode                 bool
	effort                   string   // The effort that someone chose, or "" when nobody chose one.
	observedEffort           string   // The level that the Qoder configuration gives the model while nobody chose one (readConfiguredEffort).
	launchAutoEffort         bool     // The launch stated `auto` for an unset effort, and no model switch followed (qoderLaunchStatesAuto).
	thinking                 string   // The Extended Thinking value at launch; Qoder reads it only then.
	outputStyle              string   // The Output Style value at launch; empty or auto sends no flag.
	outputStyles             []string // The styles that the initialize reply lists, under mu.
	runningOutputStyle       string   // The style that the initialize reply reports, under mu.
	active                   bool
	streamFinished           bool
	inputReply               *inputReply
	queuedSteers             map[string]*inputReply
	turnOrder                providerkit.TurnSeq
	activityRev              uint64
	capabilities             []string
	liveCommands             []agent.CommandEntry
	liveCommandsReady        bool
	liveCommandsRev          uint64
	childStreamMu            sync.Mutex
	childStreams             map[string]*qoderChildStream
	childTaskIDs             map[string]string      // Native task ID of each running task child, by its spawn tool_use_id, under mu.
	droppedShells            map[string]string      // Row key of each background shell that background_tasks_changed dropped before Qoder reported its status, by native task ID, under mu.
	bgTasks                  map[string]qoderBgTask // Non-agent background tasks (such as local_bash), by native task_id, under mu.
	rootStreamKinds          map[int]string         // Native block kinds for live progress, under mu.
	storedInstructionWarning bool
	notifications            map[string]*qoderNotificationState // The empty key identifies the root transcript. Guarded by mu.
	workflows                map[qoderWorkflowKey]*qoderWorkflowRun
	archiveMu                sync.Mutex
	archiveJobs              map[qoderWorkflowKey]*qoderArchiveJob
	archiveStopped           bool
	archiveRetries           sync.WaitGroup

	// interruptRequested records the user's stop for the active turn, under mu.
	// Its result consumes the flag. A turn end without a result clears it also.
	interruptRequested bool

	// outputMu serializes stdout frame dispatch against idle interrupt and exit tool cleanup.
	// Lock order: outputMu -> mu / toolMu.
	outputMu   sync.Mutex
	toolMu     sync.Mutex
	rootTools  providerkit.ToolSpanLedger[qoderOpenTool]
	childTools map[string]*providerkit.ToolSpanLedger[qoderOpenTool]
	outputDone chan struct{}
	finishOnce sync.Once

	controls    providerkit.Correlator[string]
	credentials qoderCredentials

	// usageRefresh wakes refreshUsageLoop. Start creates it, so an agent built
	// without a process sends no quota request. It never changes afterwards.
	usageRefresh chan struct{}
}

type qoderOpenTool struct {
	raw       []byte
	sessionID string
}

var _ agent.Agent = (*Agent)(nil)
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.ChildInterrupter = (*Agent)(nil)

// qoderControlResult is the outcome of one pending control request.
type qoderControlResult struct {
	Success     bool
	SessionID   string
	Error       string
	Mode        string
	RawResponse json.RawMessage
}

// PublishTurnActive republishes the turn flag through the sink.
func (a *Agent) PublishTurnActive() agent.TurnState {
	a.mu.Lock()
	active := a.active
	seq := a.turnOrder.NextTurnSeq()
	a.mu.Unlock()
	return providerkit.PublishTurnStateTo(a.sink, agent.TurnState{Active: active, Steerable: active}, seq)
}

func (a *Agent) setTurnActive(active bool) {
	a.mu.Lock()
	var unfinished *inputReply
	a.active = active
	if !active {
		unfinished, a.inputReply = a.inputReply, nil
		// Clear the stop flag when a turn ends without a result.
		// A stop, process exit, or failed send can cause that end.
		// An interrupt can also arrive after handleResult reads the flag.
		// The next turn must not inherit the flag in any of these cases.
		a.interruptRequested = false
	}
	a.activityRev++
	seq := a.turnOrder.NextTurnSeq()
	a.mu.Unlock()
	a.finishUnprovedInput(unfinished)
	providerkit.PublishTurnStateTo(a.sink, agent.TurnState{Active: active, Steerable: active}, seq)
}

// SendInput delivers one user message over stdin and returns the identity that
// Qoder reports in its command lifecycle.
func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInputForSession(nil, input))
}

// SendInputForSession validates the session while constructing the request and
// returns the identity that Qoder reports in its command lifecycle.
func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInputForSession(&sessionID, input))
}

func (a *Agent) planQoderInput(input agent.Input) (providerkit.PDFInput, any, error) {
	plan, err := providerkit.PlanPDFInput(a.opts.WorkingDir, input.Text, input.Attachments)
	if err != nil {
		return providerkit.PDFInput{}, nil, err
	}
	userContent, err := qoderUserContent(agent.Input{Text: plan.Content, Memory: input.Memory}, plan.Attachments)
	if err != nil {
		return providerkit.PDFInput{}, nil, err
	}
	return plan, userContent, nil
}

func (a *Agent) sendInputForSession(expected *string, input agent.Input) (agent.NativeInputReceipt, error) {
	if a.IsStopped() {
		return agent.NativeInputReceipt{}, fmt.Errorf("the Qoder process is stopped")
	}
	plan, userContent, err := a.planQoderInput(input)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	sessionID, _, err := a.readInputAdmission(expected, false)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	var commandID string
	var receipt agent.NativeInputReceipt
	var reply *inputReply
	if sessionID != "" {
		id, err := uuid.NewRandom()
		if err != nil {
			return agent.NativeInputReceipt{}, fmt.Errorf("create the Qoder command ID: %w", err)
		}
		commandID = id.String()
		receipt = agent.NativeInputReceipt{SessionID: sessionID, InputID: commandID, TurnID: commandID}
		reply = &inputReply{receipt: receipt, writeState: inputWritePending}
	}
	raw, err := marshalUserFrame(userContent, commandID)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if err := plan.Write(); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	a.mu.Lock()
	if err := a.checkInputAdmission(expected, sessionID, false); err != nil {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	if reply != nil {
		a.inputReply = reply
	}
	a.active = true
	a.activityRev++
	a.mu.Unlock()
	a.PublishTurnActive()

	err = a.SendRawInput(agent.RawInput{Data: raw})
	a.completeInputWrite(reply, err == nil)
	if err != nil {
		a.abandonInputReply(reply)
		return agent.NativeInputReceipt{}, err
	}
	return receipt, nil
}

func (a *Agent) readInputAdmission(expected *string, steer bool) (string, uint64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := providerkit.CheckInputSession(expected, a.sessionID); err != nil {
		return "", 0, err
	}
	return a.sessionID, a.activityRev, a.checkInputAdmission(expected, a.sessionID, steer)
}

// The caller holds mu. An upload can outlast the stream or the target turn.
func (a *Agent) checkInputAdmission(expected *string, sessionID string, steer bool) error {
	if a.IsStopped() {
		return fmt.Errorf("the Qoder process is stopped")
	}
	if a.streamFinished {
		return fmt.Errorf("the Qoder process has ended")
	}
	if steer {
		if !a.active || a.sessionID != sessionID {
			return agent.ErrNoActiveTurn
		}
		return nil
	}
	if expected != nil {
		if err := providerkit.CheckInputSession(expected, a.sessionID); err != nil {
			return err
		}
	} else if sessionID != "" && a.sessionID != sessionID {
		return agent.ErrInputSessionChanged
	}
	if a.active {
		return agent.ErrAgentBusy
	}
	return nil
}

// marshalUserFrame encodes one stream-json user frame that carries content.
func marshalUserFrame(content any, commandID string) ([]byte, error) {
	return json.Marshal(UserInputMessage{
		Type:    contracts.QoderFrameKindUser,
		UUID:    commandID,
		Message: UserInputContent{Role: "user", Content: content},
	})
}

// qoderUserContent builds the content of one stream-json user frame. A prompt
// without attachments stays a plain string.
//
// Qoder reads the last content block as the prompt text, and only when that
// block is a text block. Qoder runs its per-prompt work on that text alone:
//
//   - The @-mention reads.
//   - The slash-command check.
//   - The skill listing.
//   - The plan-mode and goal reminders.
//   - The hook outputs.
//   - The to-do reminders.
//
// Thus each attachment goes first, in the order that the user attached it,
// and the prompt text goes last. An image last gives Qoder no prompt text,
// and Qoder then skips all of that work on the turn. A text attachment last
// makes Qoder read the attached file as the prompt.
//
// The prompt text block stays when the text is empty. Qoder then reads an
// empty prompt text and still runs its per-prompt work.
//
// The shared memory comes first, in a block of its own. Qoder's title readers skip a
// block that opens with a tag (see classifyQoderText).
func qoderUserContent(input agent.Input, classified []agent.ClassifiedAttachment) (any, error) {
	if len(classified) == 0 && input.Memory == "" {
		return input.Text, nil
	}
	blocks := make([]any, 0, len(classified)+2)
	if input.Memory != "" {
		blocks = append(blocks, qoderTextBlock{Type: "text", Text: input.Memory})
	}
	for _, attachment := range classified {
		if err := (qoderProvider{}).ValidateAttachment(attachment); err != nil {
			return nil, err
		}
		switch attachment.Kind {
		case contracts.AttachmentMediaKindText:
			blocks = append(blocks, qoderTextBlock{Type: "text", Text: providerkit.BuildInlineTextAttachmentBlock(attachment)})
		case contracts.AttachmentMediaKindImage:
			blocks = append(blocks, qoderImageBlock{
				Type: "image",
				Source: qoderImageSource{
					Type: "base64", MediaType: attachment.MIMEType,
					Data: base64.StdEncoding.EncodeToString(attachment.Data),
				},
			})
		default:
			return nil, fmt.Errorf("qoder CLI cannot send the attachment %s", attachment.Filename)
		}
	}
	return append(blocks, qoderTextBlock{Type: "text", Text: input.Text}), nil
}

// SupportsSteering reports Qoder's native input support during an active turn.
// The runtime accepts these user frames without capability discovery.
func (a *Agent) SupportsSteering() bool { return true }

// SteerDisposition puts the input in the transcript when Qoder reads it.
func (*Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }

// SteerSurvivesTurnEnd keeps a steer pending while another command finishes.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

// SteerInput sends one user frame during the active turn, with its attachments.
// Qoder keeps queued content unchanged and reads it when the queued prompt starts its own turn.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	if a.IsStopped() {
		return agent.InputDelivery{}, fmt.Errorf("the Qoder process is stopped")
	}
	plan, userContent, err := a.planQoderInput(request.Input())
	if err != nil {
		return agent.InputDelivery{}, err
	}
	sessionID, activityRev, err := a.readInputAdmission(nil, true)
	if err != nil {
		return agent.InputDelivery{}, err
	}
	if request.AttemptID != "" && sessionID == "" {
		return agent.InputDelivery{}, fmt.Errorf("the Qoder session is not initialized")
	}
	if err := plan.Write(); err != nil {
		return agent.InputDelivery{}, err
	}
	commandID, steer, err := a.prepareQueuedSteer(request, sessionID, activityRev)
	if err != nil {
		return agent.InputDelivery{}, err
	}
	raw, err := marshalUserFrame(userContent, commandID)
	if err == nil {
		err = a.SendRawInput(agent.RawInput{Data: raw})
	}
	mayHaveReachedQoder := err == nil || errors.Is(err, agent.ErrDeliveryUncertain)
	a.completeInputWrite(steer, mayHaveReachedQoder)
	if !mayHaveReachedQoder {
		a.forgetQueuedSteer(commandID, steer)
	}
	if err != nil {
		return agent.InputDelivery{}, err
	}
	return agent.InputDelivery{Disposition: agent.InputPendingEcho}, nil
}

// Interrupt aborts the running turn with Qoder's own interrupt control request.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	if a.IsStopped() {
		return fmt.Errorf("the Qoder process is stopped")
	}
	a.mu.Lock()
	sessionID, active := a.sessionID, a.active
	a.mu.Unlock()
	body, err := json.Marshal(map[string]any{
		"subtype":    contracts.QoderControlRequestSubtypeInterrupt,
		"session_id": sessionID,
	})
	if err != nil {
		return err
	}
	// Record the stop before the send. Qoder can return the aborted result as soon as it reads the request.
	// The reader consumes the flag for that result.
	// A flag set after the send could arrive too late and leave the turn marked as failed.
	a.noteInterruptRequested()
	if err := a.sendControlFire(string(body)); err != nil {
		// The request never reached Qoder, so no `result` answers it.
		a.takeInterruptRequest()
		return err
	}
	if !active {
		a.outputMu.Lock()
		a.mu.Lock()
		stillIdle := !a.active && !a.StoppedLocked()
		a.mu.Unlock()
		if stillIdle {
			a.closeOpenToolsForTarget(a.sink, "", agent.MessageCompletionInterrupted, false)
			providerkit.ResetSpansAndProgress(a.sink)
		}
		a.outputMu.Unlock()
	}
	return nil
}

// noteInterruptRequested records the user's stop so the native result carries an interrupted completion.
//
// qodercli 1.1.65 reports an aborted turn as `subtype: error_during_execution`
// with `is_error: true` and `errors: ["Operation aborted"]`. It uses the same
// subtype and flag for a genuine failure, so the frame alone cannot tell the
// two apart. LeapMux can, because LeapMux sent the stop.
//
// Record the flag only while a turn runs.
// Qoder acknowledges an interrupt outside a turn but sends no result for it.
// A flag set there would incorrectly mark the next turn as interrupted.
func (a *Agent) noteInterruptRequested() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active {
		a.interruptRequested = true
	}
}

// takeInterruptRequest reads and clears the user's stop flag for the turn that ends now.
func (a *Agent) takeInterruptRequest() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	interrupted := a.interruptRequested
	a.interruptRequested = false
	return interrupted
}

// Stop terminates the process.
func (a *Agent) Stop() {
	a.NoteIntentionalStop()
	a.Process.Stop()
	a.stopWorkflowArchiveRetries()
	if a.outputDone != nil {
		<-a.outputDone
	}
	a.finishStream()
}

// Wait waits for the process to exit.
func (a *Agent) Wait() error {
	err := a.Process.Wait()
	a.stopWorkflowArchiveRetries()
	if a.outputDone != nil {
		<-a.outputDone
	}
	a.finishStream()
	if a.directory != nil {
		err = errors.Join(err, a.directory.Close())
	}
	return err
}

// ClearContext starts a fresh session. Qoder keeps no in-process clear, so the
// service restarts the agent.
func (a *Agent) ClearContext(string) (string, error) {
	return "", agent.ErrContextClearUnsupported
}
