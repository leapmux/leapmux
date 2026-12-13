package letta

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Agent manages one `letta server --listen` process and the one conversation
// LeapMux drives in it.
//
// The process prints two ready lines and then speaks protocol_v2 over one
// WebSocket. The agent embeds Process for the lifecycle and routes
// conversation over the socket (rpc.go), with deltas dispatched in output.go.
type Agent struct {
	providerkit.Process

	sink          agent.ProviderServices
	workingDir    string
	taskLogRoot   string
	taskLogDirect bool
	wsURL         string
	ws            *wsConn
	cancelRuntime context.CancelFunc

	dispatchMu   sync.Mutex
	sendMu       sync.Mutex
	settingsMu   sync.Mutex
	approvalWork providerkit.CoalescingWork
	rpcReplies   providerkit.Correlator[string]
	quotaWork    providerkit.CoalescingWork
	// The output dispatcher serializes quota ownership and publication.
	quotaState   lettaQuotaState
	quotaRetries map[lettaQuotaAccount]time.Time
	// The output dispatcher owns held errors, background shell tracking, and the process-exit boundary.
	heldErrors          map[string][]lettaHeldError
	outputEnded         bool
	finishedTurnIDs     []string
	compactionLive      map[string]bool
	backgroundProcesses map[string]struct{}

	// --- guarded by Mu ---

	agentID          string
	conversationID   string
	turnActive       bool
	inputReply       *inputReply
	manualCompaction *lettaManualCompaction
	transportErr     error
	settings         lettaSettings
	catalog          lettaCatalog
	tools            map[string]*lettaTool
	closedSpans      providerkit.ClosedSpanSet
	toolStarts       uint64
	turnToolCallIDs  map[string]struct{}
	children         map[string]*lettaChild
	generation       providerkit.GenerationBuffer
	retries          map[string]*providerkit.RetryResolution
	// runtimeReady holds the open runtime_start handshake, until the response
	// settles it. Start waits on it before it returns the agent.
	runtimeReady         *runtimeWaiter
	catalogPending       *lettaCatalogPending
	modePending          *lettaModePending
	permissions          map[string]*lettaPendingPermission
	permissionDeliveries map[string]*lettaPermissionDelivery
}

var (
	_ agent.Agent        = (*Agent)(nil)
	_ agent.InputSteerer = (*Agent)(nil)
)

// lettaSendWait limits how long SendInput waits for the server to accept input.
const lettaSendWait = 30 * time.Second

// errAgentStopped reports that the agent's process already ended.
var errAgentStopped = errors.New("the Letta Code server stopped")

// lettaSettings is the live configuration of the conversation.
type lettaSettings struct {
	model         string
	modelProvider string
	// reasoningLevel is the concrete level that the native record reports, or ""
	// when its effort fields are null, empty or absent.
	reasoningLevel string
	// selection is the effort that LeapMux chose: a level, Auto, or "" when nobody
	// chose one. Only LeapMux's own Auto request makes a record with no level read
	// as Auto: a server default can hold nulls too, and nobody chose it. A concrete
	// level that a later readback reports replaces a selected Auto, because the
	// request no longer holds. A record never makes its level a selection.
	selection      string
	permissionMode string
}

// effort is the value of the effort axis, which only a choice gives: "" while
// nobody chose one, Auto while LeapMux's own Auto request holds, and for a chosen
// level the level that the record runs.
func (s lettaSettings) effort() string {
	switch s.selection {
	case "":
		return ""
	case agent.EffortAuto:
		return agent.EffortAuto
	default:
		return s.reasoningLevel
	}
}

// observed is the level that the record runs while nobody chose an effort, or "".
// It is reported beside the effort axis and never stored.
func (s lettaSettings) observed() string {
	if s.selection != "" {
		return ""
	}
	return s.reasoningLevel
}

// lettaCatalog is the model list the server reported.
type lettaCatalog struct {
	models          []lettaModel
	providerAliases map[string]string
}

// lettaModel groups the native presets that share one model handle.
type lettaModel struct {
	id          string
	displayName string
	variants    []lettaModelVariant
}

type lettaModelVariant struct {
	id           string
	effort       string
	providerType string
}

// lettaTool is one open tool call.
type lettaTool struct {
	id         string
	name       string
	spanID     string
	runID      string
	subagentID string
	// row is the stored row that opened the call. A call that its turn outlives
	// stores it again as its closing row (see closeToolScope).
	row []byte
	// order is the place of the call among the calls that this process started,
	// so the closing rows keep the order in which the calls opened.
	order uint64
	// endStatus is the status that `client_tool_end` stated for the call, and is
	// empty while the call runs.
	endStatus string
}

// ended reports whether `client_tool_end` ended the execution of the call.
func (t *lettaTool) ended() bool {
	return t.endStatus != ""
}

// closingCompletion is the completion that the closing row of an open call
// states, when its scope ends with scopeCompletion. The status of
// `client_tool_end` wins, because it describes this call. A call that never
// ended did not finish, so it ended in error only when its scope did, and was
// interrupted otherwise: a turn that ends normally can still outlive a call.
func (t *lettaTool) closingCompletion(scopeCompletion agent.MessageCompletion) agent.MessageCompletion {
	switch {
	case t.endStatus == contracts.LettaToolStatusError:
		return agent.MessageCompletionError
	case t.endStatus == contracts.LettaToolStatusSuccess:
		return agent.MessageCompletionComplete
	case scopeCompletion == agent.MessageCompletionError:
		return agent.MessageCompletionError
	default:
		return agent.MessageCompletionInterrupted
	}
}

// lettaControlKind is the `type` of a published control request. It tells a
// permission request from a question.
type lettaControlKind string

const (
	lettaControlPermission lettaControlKind = "permission"
	lettaControlAskUser    lettaControlKind = "ask_user"
)

// SendInput delivers a user message to the conversation and returns the client
// message ID that Letta maps to its runs.
//
// It returns once the input frame is written, and never waits for the turn. A
// running turn refuses the input with ErrAgentBusy, so the LeapMux input queue
// holds it; Letta itself would queue it and run it as a new turn after the
// current one, which LeapMux must show as its own turn.
//
// It never sends before the runtime identity exists. Start waits for the
// runtime_start response, and sendInput refuses an empty scope as a backstop:
// the App Server drops a scope-less input without an error.
func (a *Agent) SendInput(content string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return a.sendInput(nil, content, attachments)
}

// SendInputForSession delivers a user message when the conversation it specifies
// is still the current one, and returns its native receipt.
func (a *Agent) SendInputForSession(sessionID, content string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return a.sendInput(&sessionID, content, attachments)
}

// HandleOutput feeds one stdout line into the dispatcher. The App Server
// speaks over its WebSocket; stdout carries the ready line and logs.
func (a *Agent) HandleOutput(content []byte) {
	a.handleFrame(content)
}

// SteerInput is unsupported: Letta queues a mid-turn message as a new turn.
func (a *Agent) SteerInput(agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return agent.NativeInputReceipt{}, agent.ErrSteeringUnsupported
}

// SupportsSteering reports false. Letta queues a mid-turn user message and runs
// it as a NEW turn after the current one ends; it cannot inject into the
// running turn.
func (a *Agent) SupportsSteering() bool { return false }

// sendInput writes one input command.
func (a *Agent) sendInput(expected *string, content string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	args, compact := lettaCompactArguments(content)
	compact = compact && len(attachments) == 0
	var payload []any
	var plan providerkit.PDFInput
	var clientMessageID string
	if !compact {
		var err error
		plan, err = providerkit.PlanPDFInput(a.workingDir, content, attachments)
		if err != nil {
			return agent.NativeInputReceipt{}, err
		}
		payload, clientMessageID, err = buildUserMessages(plan.Content, plan.Attachments)
		if err != nil {
			return agent.NativeInputReceipt{}, err
		}
	}

	a.Mu.Lock()
	scope, err := a.inputScopeLocked(expected)
	a.Mu.Unlock()
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if plan.HasPDFs() {
		if err := plan.Write(); err != nil {
			return agent.NativeInputReceipt{}, err
		}
	}

	a.sendMu.Lock()
	defer a.sendMu.Unlock()

	a.Mu.Lock()
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return agent.NativeInputReceipt{}, errAgentStopped
	}
	current, err := a.inputScopeLocked(&scope.ConversationID)
	if err != nil {
		a.Mu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	if current != scope {
		a.Mu.Unlock()
		return agent.NativeInputReceipt{}, agent.ErrInputSessionChanged
	}

	var cmd lettaCommand
	var receipt agent.NativeInputReceipt
	if compact {
		cmd = a.prepareManualCompactionLocked(scope, args)
	} else {
		cmd = a.createMessageCommand(scope, payload)
		receipt = a.beginInputReplyLocked(scope, cmd.RequestID, clientMessageID)
	}
	a.turnActive = true
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.sink.SetTurnState(agent.TurnState{Active: true}, seq)
	// One line per delivered input. The scope fields identify the runtime the
	// frame addresses, which is the difference between a turn and a silent
	// drop on this protocol.
	slog.Info("letta: send input",
		"agent_id", a.AgentID(),
		"request_id", cmd.RequestID,
		"runtime_agent_id", scope.AgentID,
		"runtime_conversation_id", scope.ConversationID,
		"content_len", len(content))
	if err := a.sendCommand(cmd); err != nil {
		slog.Warn("letta: input send failed", "agent_id", a.AgentID(), "error", err)
		if compact {
			a.failManualCompactionSend(cmd.RequestID)
		} else {
			a.Mu.Lock()
			if a.inputReply != nil && a.inputReply.requestID == cmd.RequestID {
				a.inputReply = nil
			}
			a.Mu.Unlock()
			a.setTurnActive(false)
		}
		var writeErr wsWriteError
		if errors.As(err, &writeErr) {
			return agent.NativeInputReceipt{}, fmt.Errorf("%w: Letta did not confirm the input write: %w", agent.ErrDeliveryUncertain, err)
		}
		return agent.NativeInputReceipt{}, err
	}
	return receipt, nil
}

// createMessageCommand returns the `input` command that delivers messages to the
// conversation of scope. Each such input offers the question tool, because the
// tool belongs to no built-in toolset (see lettaClientToolset).
func (a *Agent) createMessageCommand(scope runtimeScope, messages []any) lettaCommand {
	cmd := newLettaCommand("input", a.nextRequestID())
	cmd.Runtime = &scope
	cmd.Payload = map[string]any{
		"kind":           "create_message",
		"messages":       messages,
		"client_toolset": lettaClientToolset(),
	}
	return cmd
}

func (a *Agent) inputScopeLocked(expected *string) (runtimeScope, error) {
	if err := providerkit.CheckInputSession(expected, a.conversationID); err != nil {
		return runtimeScope{}, err
	}
	if a.StoppedLocked() {
		return runtimeScope{}, errAgentStopped
	}
	if a.turnActive {
		return runtimeScope{}, agent.ErrAgentBusy
	}
	scope := runtimeScope{AgentID: a.agentID, ConversationID: a.conversationID}
	// A scope-less input is not a delivery the server can refuse: it is
	// dropped with no reply at all. Fail it here instead.
	if scope.AgentID == "" || scope.ConversationID == "" {
		return runtimeScope{}, errors.New("the worker cannot send input before the Letta runtime identity arrives")
	}

	return scope, nil
}

// runtime returns the ConversationRuntimeScope of this conversation.
func (a *Agent) runtime() runtimeScope {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return runtimeScope{AgentID: a.agentID, ConversationID: a.conversationID}
}

// buildUserMessages encodes a user message as Letta's MessageCreate list. The
// message states a fresh id (see newLettaClientMessageID), so the worker knows
// the echo of the message when Letta Code queues it.
func buildUserMessages(content string, classified []agent.ClassifiedAttachment) ([]any, string, error) {
	blocks := []any{}
	text := strings.TrimSpace(content)
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for _, attachment := range classified {
		if attachment.Kind == contracts.AttachmentMediaKindPdf {
			return nil, "", fmt.Errorf("the Letta message needs a saved path for PDF %q", attachment.Filename)
		}
		if err := (lettaProvider{}).ValidateAttachment(attachment); err != nil {
			return nil, "", err
		}
		if attachment.Kind == contracts.AttachmentMediaKindImage {
			blocks = append(blocks, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": attachment.MIMEType,
					"data":       attachment.Data,
				},
			})
			continue
		}
		if s := strings.TrimSpace(string(attachment.Data)); s != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": s})
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": ""})
	}
	clientMessageID := newLettaClientMessageID()
	return []any{map[string]any{
		"role":                    "user",
		"content":                 blocks,
		lettaClientMessageIDField: clientMessageID,
	}}, clientMessageID, nil
}

// setTurnActive changes the turn flag and reserves its publication sequence under the same lock.
// A repeated state produces no publication.
func (a *Agent) setTurnActive(active bool) {
	a.Mu.Lock()
	var retired *inputReply
	if !active {
		retired, a.inputReply = a.inputReply, nil
	}
	if a.turnActive == active {
		a.Mu.Unlock()
		a.retireUnprovedInput(retired)
		return
	}
	a.turnActive = active
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.retireUnprovedInput(retired)
	a.sink.SetTurnState(agent.TurnState{Active: active}, seq)
}

// PublishTurnActive republishes the turn flag through the sink.
func (a *Agent) PublishTurnActive() agent.TurnState {
	a.Mu.Lock()
	state := agent.TurnState{Active: a.turnActive, Steerable: false}
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.sink.SetTurnState(state, seq)
	return state
}

// Interrupt aborts the running turn with abort_message.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	// A new input must not reach the socket between the active check and the abort write.
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	a.Mu.Lock()
	active := a.turnActive
	compacting := a.manualCompaction != nil
	a.Mu.Unlock()
	if compacting && active {
		// Native execute_command runs outside the loop that abort_message cancels.
		// Its abort receipt reports aborted=false while the summarizer continues.
		return &agent.InterruptUnavailableError{Message: "the Letta Code process cannot interrupt compaction; wait for it to finish or close the agent"}
	}
	if !active {
		a.dispatchMu.Lock()
		defer a.dispatchMu.Unlock()
		a.Mu.Lock()
		stillIdle := !a.StoppedLocked() && !a.turnActive
		a.Mu.Unlock()
		if !stillIdle {
			return nil
		}
		a.closeToolScope("", a.sink, agent.MessageCompletionInterrupted)
		providerkit.ResetSpansAndProgress(a.sink)
		return nil
	}
	cmd := newLettaCommand("abort_message", a.nextRequestID())
	scope := a.runtime()
	cmd.Runtime = &scope
	return a.sendCommand(cmd)
}

// ClearContext starts a fresh conversation. Letta has no in-process clear that
// LeapMux can address, so this reports unsupported and the worker restarts.
func (a *Agent) ClearContext() (string, error) {
	return "", agent.ErrContextClearUnsupported
}

// Stop ends the process.
func (a *Agent) Stop() {
	a.Process.Stop()
	a.finishOutputAfterExit(a.ProcessExitCompletion())
	a.withdrawPermissions()
}

// Wait retires permissions when the native server exits without a turn-end frame.
func (a *Agent) Wait() error {
	err := a.Process.Wait()
	a.finishOutputAfterExit(a.ProcessExitCompletion())
	a.withdrawPermissions()
	a.Mu.Lock()
	transportErr := a.transportErr
	a.Mu.Unlock()
	return errors.Join(err, transportErr)
}

// nextRequestID issues a command correlation id.
func (a *Agent) nextRequestID() string {
	return fmt.Sprintf("leapmux-%d", a.NextTurnSeq())
}
