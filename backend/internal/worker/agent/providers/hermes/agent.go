package hermes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Agent is one viewer of one session of the user's Hermes gateway. It owns no
// process: the gateway is shared, and it outlives the agent.
//
// Three locks order its work. Take them in this order:
//
//   - opMu serializes the operations that the user asks for: input, steering, a
//     goal, the settings and a compaction. An interrupt does not take it.
//   - dispatchMu serializes the transcript: the event handler, and the teardown.
//   - mu guards the fields below it. No call to the gateway or to the sink runs
//     under it.
type Agent struct {
	agentID    string
	sink       agent.ProviderServices
	workingDir string
	clock      quartz.Clock
	cli        hermesCLI
	gateway    *gatewayClient
	// controlCLI lets `leapmux` work inside the commands of the session.
	controlCLI *controlCLI

	ctx    context.Context
	cancel context.CancelFunc
	// work runs the reads that an event asks for, off the event handler.
	work providerkit.CoalescingWork

	opMu       sync.Mutex
	dispatchMu sync.Mutex
	// out is the transcript state. dispatchMu guards it.
	out outputState

	mu sync.Mutex
	providerkit.TurnSeq
	sessionID      string
	subscriptionID string
	// cursor is the last event that the agent received, from which a reconnect
	// continues.
	cursor eventCursor
	// turn is the turn that Hermes runs, or nil.
	turn *runningTurn
	// submissions holds each prompt of this agent that Hermes did not finish, by
	// its submission id.
	submissions map[string]*submission
	// prompts holds the admissions that the gateway listed, by admission id. It
	// gives the text of a prompt that another client sent.
	prompts providerkit.CappedMap[string, pendingAdmission]
	// finished holds the admissions that ended, so a response that arrives after
	// the end does not open the turn again.
	finished providerkit.CappedMap[string, struct{}]
	// preparing is true while SendInput prepares a prompt, and compacting while a
	// manual compaction runs. Each one holds the input queue.
	preparing  bool
	compacting bool
	settings   sessionSettings
	catalog    modelCatalog
	controls   map[string]*pendingControl
	children   map[string]*childRun
	// processes holds the registry keys of the background commands that run.
	// processPolling is true while processPoll waits for the next read.
	processes      map[string]struct{}
	ownedProcesses map[string]bool
	processPoll    *quartz.Timer
	processPolling bool
	goal           nativeGoal
	usage          contextReading
	// usageRows holds the last record of each session_model_usage row of the
	// session, by dedup key.
	usageRows   map[string]agent.UsageRecord
	lastCostUSD float64
	hasCostUSD  bool
	// gatewayStatesCost is true after a usage report of the gateway stated the cost.
	// It then wins over the cost in state.db.
	gatewayStatesCost bool
	// usageReread waits for the usage that Hermes writes after the end of a turn. It
	// then sets usageRereadDue.
	usageReread    *quartz.Timer
	usageRereadDue bool
	// usageCumulative holds the last seeded or emitted cumulative totals for the
	// fallback delta tracker when state.db is absent.
	usageCumulative hermesCumulativeCounters
	// latestUsage holds the most recent cumulative usageCounts observed on the wire.
	latestUsage *usageCounts
	// completedUsageTurns queues completed turns for the coalesced async usage reader.
	completedUsageTurns []hermesCompletedTurn
	// usageProfileOverride lets nil-gateway unit tests point at an isolated profile dir.
	usageProfileOverride string
	stopped              bool

	trust providerkit.WorkspaceTrust

	liveCommands      []agent.CommandEntry
	liveCommandsReady bool
	liveCommandsRev   uint64

	discard  atomic.Bool
	failure  error
	done     chan struct{}
	stopOnce sync.Once
}

// Compile-time checks of the optional interfaces. Without one of them the
// manager reports the capability as absent, and no build fails.
var (
	_ agent.Agent              = (*Agent)(nil)
	_ agent.InputSteerer       = (*Agent)(nil)
	_ agent.SteerSurvivor      = (*Agent)(nil)
	_ agent.ContextCompactor   = (*Agent)(nil)
	_ agent.GoalWriter         = (*Agent)(nil)
	_ agent.ChildSteerer       = (*Agent)(nil)
	_ agent.ChildInterrupter   = (*Agent)(nil)
	_ agent.LiveQuotaRefresher = (*Agent)(nil)
	_ agent.LiveCommandCatalog = (*Agent)(nil)
)

// runningTurn is one turn of the session. Several parts of the agent read it, so
// mu guards every field.
type runningTurn struct {
	admissionID string
	// generation identifies the turn in a steer, an interrupt and an answer.
	generation int64
	// foreign states that another Hermes client sent the prompt.
	foreign bool
	steers  []sentSteer
}

// submission is one prompt that this agent sent.
type submission struct {
	settled     chan struct{}
	id          string
	admissionID string
	// started states that Hermes began the turn. The turn then holds the input
	// queue, and this entry does not.
	started bool
	// cancel states that the user interrupted the prompt before Hermes accepted it.
	cancel bool
}

var errAgentStopped = errors.New("the Hermes agent is stopped")

// The limits of the two admission maps. A gateway lists few prompts at a time.
const (
	maxKnownPrompts       = 256
	maxFinishedAdmissions = 256
)

func newAgent(opts agent.Options, sink agent.ProviderServices, cli hermesCLI, clock quartz.Clock) *Agent {
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{
		agentID: opts.AgentID, workingDir: opts.WorkingDir, clock: clock, cli: cli,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		submissions:    map[string]*submission{},
		prompts:        providerkit.NewCappedMap[string, pendingAdmission](maxKnownPrompts),
		finished:       providerkit.NewCappedMap[string, struct{}](maxFinishedAdmissions),
		controls:       map[string]*pendingControl{},
		children:       map[string]*childRun{},
		processes:      map[string]struct{}{},
		ownedProcesses: map[string]bool{},
	}
	a.trust.Run = opts.RunTrust
	a.sink = agent.NewModelProgressResetSink(sink)
	a.out.replies.Provider, a.out.replies.AgentID = "hermes", opts.AgentID
	return a
}

// AgentID returns the agent's id.
func (a *Agent) AgentID() string { return a.agentID }

// IsStopped reports whether the agent ended.
func (a *Agent) IsStopped() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

// DiscardOutput drops every event from now on. The service calls it before a
// stop that a restart follows.
func (a *Agent) DiscardOutput() { a.discard.Store(true) }

// Wait blocks until the agent ends: by Stop, or because the gateway stayed
// unreachable.
func (a *Agent) Wait() error {
	<-a.done
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.failure
}

// Stderr returns nothing: no process belongs to the agent. The errors of the
// attach command hold its own stderr.
func (a *Agent) Stderr() string { return "" }

// RootPID returns 0. The gateway is shared, so its process belongs to no agent.
func (a *Agent) RootPID() int { return 0 }

// HandleOutput handles one JSON-RPC frame as if the gateway sent it. Tests drive
// the agent through it.
func (a *Agent) HandleOutput(content []byte) {
	var frame gatewayFrame
	if err := decodeJSON(content, &frame); err != nil {
		slog.Warn("hermes received a frame that is not JSON-RPC", "agent_id", a.agentID, "error", err)
		return
	}
	if frame.Method == "event" {
		if event, ok := decodeEvent(frame.Params); ok {
			a.handleEvent(event)
		}
		return
	}
	if frame.Method != "" && len(frame.ID) > 0 {
		a.handleRequest(gatewayRequest{ID: frame.ID, Method: frame.Method, Params: frame.Params})
	}
}

// session returns the id of the current session.
func (a *Agent) session() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessionID
}

// turnStateLocked derives the published state. The caller holds mu.
//
// The agent owes the user a reply from the moment that it prepares a prompt
// until Hermes ends the turn of that prompt. A turn that nobody typed counts as
// well: Hermes queues a prompt that arrives during it.
func (a *Agent) turnStateLocked() agent.TurnState {
	waiting := a.preparing || a.compacting
	for _, sent := range a.submissions {
		waiting = waiting || !sent.started
	}
	return agent.TurnState{Active: a.turn != nil || waiting, Steerable: a.turn != nil && !waiting}
}

// PublishTurnActive publishes the current turn state again.
func (a *Agent) PublishTurnActive() agent.TurnState {
	a.mu.Lock()
	state, seq := a.turnStateLocked(), a.NextTurnSeq()
	a.mu.Unlock()
	return providerkit.PublishTurnStateTo(a.sink, state, seq)
}

// checkInputLocked reports whether the agent can take a new prompt. The caller
// holds mu.
func (a *Agent) checkInputLocked(expected *string) error {
	if a.stopped {
		return errAgentStopped
	}
	if err := providerkit.CheckInputSession(expected, a.sessionID); err != nil {
		return err
	}
	if a.turnStateLocked().Active {
		return agent.ErrAgentBusy
	}
	return nil
}

// SendInput starts a turn with one user message.
func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInput(nil, input))
}

// SendInputForSession starts a turn when sessionID is still the current session.
func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInput(&sessionID, input))
}

func (a *Agent) sendInput(expected *string, input agent.Input) (agent.NativeInputReceipt, error) {
	// A compaction holds opMu until it ends, so a busy agent refuses first.
	a.mu.Lock()
	err := a.checkInputLocked(expected)
	a.mu.Unlock()
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.mu.Lock()
	if err := a.checkInputLocked(expected); err != nil {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	a.preparing = true
	sessionID := a.sessionID
	a.mu.Unlock()
	a.PublishTurnActive()
	receipt, err := a.deliverInput(sessionID, input)
	a.mu.Lock()
	a.preparing = false
	a.mu.Unlock()
	a.PublishTurnActive()
	return receipt, err
}

// deliverInput sends one prompt, or runs the Hermes command that it holds. The
// caller holds opMu.
func (a *Agent) deliverInput(sessionID string, input agent.Input) (agent.NativeInputReceipt, error) {
	content := input.Text
	if len(input.Attachments) == 0 {
		text, done, err := a.runSlashCommand(sessionID, content)
		if err != nil || done {
			return agent.NativeInputReceipt{}, err
		}
		content = text
	}
	prompt, err := a.preparePrompt(sessionID, content, input.Attachments)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if input.Memory != "" {
		joined := providerkit.JoinInertMemory(agent.Input{Text: prompt.text, Memory: input.Memory}, memoryReferences)
		// Hermes writes a note about a file into the text, such as where a recording stands, and the
		// separate text for the model replaces that note.
		if len(prompt.attachments) == 0 && utf8.RuneCountInString(joined) <= apiTextLimit {
			prompt.apiText = joined
		} else {
			prompt.text = joined
		}
	}
	return a.submitPrompt(sessionID, prompt)
}

// apiTextLimit is the longest text for the model that Hermes takes beside the shown text, in
// characters. It has no such limit for the shown text.
const apiTextLimit = 1_000_000

// promptInput is the content of one prompt, in Hermes's form.
type promptInput struct {
	text string
	// apiText is what the model reads in place of text, and it is empty when both are the
	// same. Hermes stores and shows only text.
	apiText     string
	attachments []nativeAttachment
}

// submitPrompt submits one prompt and follows its admission. The caller holds
// opMu.
//
// The response of Hermes holds the admission, and so do the events of the turn.
// Either one can arrive first. So the agent registers the submission
// before the request leaves, and the gateway's list of prompts links the two.
func (a *Agent) submitPrompt(sessionID string, prompt promptInput) (agent.NativeInputReceipt, error) {
	sent := &submission{id: id.Generate(), settled: make(chan struct{})}
	defer close(sent.settled)
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, errAgentStopped
	}
	a.submissions[sent.id] = sent
	a.mu.Unlock()
	a.dispatchMu.Lock()
	a.out.replies.BeginStart()
	a.dispatchMu.Unlock()

	params := map[string]any{
		"session_id": sessionID, "submission_id": sent.id, "text": prompt.text,
		// One request then carries every question of a clarify call.
		"clarify_batch": true,
	}
	if prompt.apiText != "" {
		params["api_text"] = prompt.apiText
	}
	if len(prompt.attachments) > 0 {
		params["attachments"] = prompt.attachments
	}
	var admitted admissionReceipt
	err := a.gateway.call(a.ctx, methodPromptSubmit, params, &admitted)
	if err == nil && admitted.AdmissionID == "" {
		err = errors.New("the accepted prompt has no admission")
	}
	if err != nil {
		return a.settleFailedSubmission(sessionID, sent, err)
	}
	receipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: sent.id, TurnID: admitted.AdmissionID}
	a.dispatchMu.Lock()
	a.out.replies.FinishStart(admitted.AdmissionID, receipt, a.sink)
	a.dispatchMu.Unlock()
	a.mu.Lock()
	a.admitLocked(sent, admitted.AdmissionID)
	cancelNow := sent.cancel && !a.finished.Has(admitted.AdmissionID) && !a.stopped
	a.mu.Unlock()
	if cancelNow {
		a.cancelSubmission(a.ctx, sessionID, admitted.AdmissionID)
	}
	return receipt, nil
}

// admitLocked links a submission to its admission, and accounts for a turn that
// already began or ended. The caller holds mu.
func (a *Agent) admitLocked(sent *submission, admissionID string) {
	sent.admissionID = admissionID
	if a.finished.Has(admissionID) {
		delete(a.submissions, sent.id)
		return
	}
	if a.turn != nil && a.turn.admissionID == admissionID {
		sent.started = true
		a.turn.foreign = false
	}
}

// settleFailedSubmission decides what a failed submit means. A refusal of the
// gateway sent nothing. After a lost connection Hermes may run the prompt, unless
// its list of prompts proves the admission.
func (a *Agent) settleFailedSubmission(sessionID string, sent *submission, cause error) (agent.NativeInputReceipt, error) {
	a.mu.Lock()
	admitted := sent.admissionID
	if admitted == "" {
		delete(a.submissions, sent.id)
	}
	a.mu.Unlock()
	receipt := agent.NativeInputReceipt{}
	if admitted != "" {
		receipt = agent.NativeInputReceipt{SessionID: sessionID, InputID: sent.id, TurnID: admitted}
	}
	a.dispatchMu.Lock()
	a.out.replies.FinishStart(admitted, receipt, a.sink)
	a.dispatchMu.Unlock()
	if admitted != "" {
		return receipt, nil
	}
	if _, refused := refusalReason(cause); refused {
		return receipt, cause
	}
	return receipt, fmt.Errorf("%w: %w", agent.ErrDeliveryUncertain, cause)
}

// SupportsSteering reports that Hermes takes a message during a turn.
func (a *Agent) SupportsSteering() bool { return !a.IsStopped() }

// SteerSurvivesTurnEnd is true because Hermes delivers an accepted steer itself:
// the running turn reads it at its next step, or one more step of the same turn
// answers it. The agent hands back a steer that a stopped turn dropped.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

// SteerInput adds a message to the running turn.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	steer, err := a.prepareSteer(request)
	if err != nil {
		return agent.InputDelivery{}, err
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.dispatchMu.Lock()
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		a.dispatchMu.Unlock()
		return agent.InputDelivery{}, errAgentStopped
	}
	turn, sessionID := a.turn, a.sessionID
	if turn == nil || !a.turnStateLocked().Steerable {
		a.mu.Unlock()
		a.dispatchMu.Unlock()
		return agent.InputDelivery{}, agent.ErrNoActiveTurn
	}
	generation, admissionID := turn.generation, turn.admissionID
	// Register the steer before it leaves: the turn can end before the response.
	turn.steers = append(turn.steers, steer)
	a.mu.Unlock()
	receipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: id.Generate(), TurnID: admissionID}
	resolve := a.out.replies.ReserveSteerBoundary(admissionID, receipt, a.sink)
	a.dispatchMu.Unlock()

	var answer struct {
		Status string `json:"status"`
	}
	err = a.gateway.call(a.ctx, methodSessionSteer, map[string]any{
		"session_id": sessionID, "execution_generation": generation, "text": steer.text,
	}, &answer)
	accepted := err == nil && answer.Status == steerStatusQueued
	a.dispatchMu.Lock()
	resolve(accepted)
	a.dispatchMu.Unlock()
	if accepted {
		return agent.InputAdmitted.WithReceipt(receipt, nil)
	}
	a.mu.Lock()
	turn.steers = withoutSteer(turn.steers, request.InputID)
	a.mu.Unlock()
	if err == nil {
		// The turn still ran, and its agent no longer took input.
		return agent.InputDelivery{}, agent.ErrNoActiveTurn
	}
	if reason, refused := refusalReason(err); refused {
		if reason == reasonStaleGeneration {
			return agent.InputDelivery{}, agent.ErrNoActiveTurn
		}
		return agent.InputDelivery{}, err
	}
	return agent.InputDelivery{}, fmt.Errorf("%w: %w", agent.ErrDeliveryUncertain, err)
}

func withoutSteer(steers []sentSteer, inputID string) []sentSteer {
	kept := make([]sentSteer, 0, len(steers))
	for _, steer := range steers {
		if steer.InputID != inputID {
			kept = append(kept, steer)
		}
	}
	return kept
}

// ClearContext is unsupported, so the Worker starts a new agent with a new
// session. Hermes can also empty a session in place, but the user would then
// lose the conversation: the ended session stays in Hermes's own history.
func (a *Agent) ClearContext(string) (string, error) { return "", agent.ErrContextClearUnsupported }

// SendRawInput delivers the answer of a control request.
func (a *Agent) SendRawInput(input agent.RawInput) error { return a.answerControl(input) }

func (a *Agent) GatewayBinding() (agent.GatewayBinding, bool) {
	return a.gateway.binding()
}
