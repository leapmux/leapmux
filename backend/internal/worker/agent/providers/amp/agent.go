package amp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/util/procutil"
)

// Agent is one Amp session. It SUPERVISES a sequence of `amp` processes rather
// than owning one: Amp exits after an interrupt and after any server error, and
// the thread goes on in the next process (`amp threads continue`). The LeapMux
// agent ends only when Stop runs.
//
// It creates no thread or conversation process until the first message.
// A mode change before the first message needs no restart.
type Agent struct {
	agentID string
	sink    agent.ProviderServices
	launch  launchConfig
	bridge  *permissionBridge
	// dir is the agent's private directory, whose path launch.stateDir holds.
	// Stop removes it.
	dir   *agentdir.Dir
	clock quartz.Clock

	// ctx lives as long as the agent, and every process derives from it. Stop
	// cancels it.
	ctx    context.Context
	cancel context.CancelFunc

	// sendMu serializes the operations that start a process or write a user line:
	// input, steering, and the resume after an unplanned exit. It is never held
	// while a turn runs.
	sendMu sync.Mutex

	// startFn starts one process. Production leaves it nil, which selects
	// startProcess. A test installs a starter of fake processes.
	startFn func(threadID string, config threadConfiguration) (*ampProcess, error)
	// stderrFn reads the stderr of a process that exited. Production leaves it
	// nil, which reads the process's own stderr. A test installs a reader.
	stderrFn func(proc *ampProcess) string
	// exportFn supplies native history in tests. Production runs the export command.
	exportFn func(context.Context, string) ([]byte, error)
	// inspectProcessFn inspects local PID liveness and start token for background
	// shell commands. Production leaves it nil, which calls
	// procutil.InspectLiveProcess; tests inject a deterministic probe.
	inspectProcessFn func(int) procutil.LiveProcessInfo
	// createThreadFn supplies the new native thread in tests.
	createThreadFn func(context.Context, threadConfiguration) (string, error)

	// userEnvMu guards the three fields below. The first process start that
	// reads the user's shell settles them.
	userEnvMu sync.Mutex
	// userEnvRead is true once the shell's values were read.
	userEnvRead bool
	userGetenv  func(string) string
	userHome    string

	// settingsMu serializes setting changes through their persistence. Take it before mu.
	settingsMu sync.Mutex

	// outputMu serializes stdout line handling and idle or teardown open-tool draining.
	// Take it before mu.
	outputMu sync.Mutex

	// mu guards every field below it.
	mu sync.Mutex
	providerkit.TurnSeq

	// proc is the running `amp` process, or nil between processes.
	proc *ampProcess
	// threadID is Amp's thread, the resume handle.
	threadID string
	// awaitThreadInit holds steering until the new executor reports its init.
	awaitThreadInit  bool
	nativeSteers     []*ampSteerSubmission
	reconciling      bool
	importedMessages map[string]bool
	// agentMode is the mode the thread starts with. modeLocked is true once the
	// thread received its first message, after which Amp keeps the mode.
	agentMode string
	// fastMode is true, false, or empty when native resume metadata is unavailable.
	fastMode   string
	modeLocked bool
	// permissionMode decides each permission request when it arrives.
	permissionMode string
	turn           turnState
	turnGeneration uint64
	stopped        bool
	// tools holds the tool calls that started and did not end, by tool-use id.
	tools       map[string]*openTool
	closedSpans providerkit.ClosedSpanSet
	// shells holds the registry row and opaque process start token of each
	// background command of the running process, by PID. See subagent.go.
	shells             map[int]trackedShell
	shellPollerRunning bool
	nextOrder          uint64
	// contextUsage is the last context-usage broadcast, so an unchanged reading
	// is not broadcast again.
	contextUsage map[string]any
	// lastStderr is the stderr of the last process that exited.
	lastStderr string

	shellPollerWG sync.WaitGroup
	replyWorkWG   sync.WaitGroup
	exportWG      sync.WaitGroup
	exportGen     atomic.Uint64
	exportMu      sync.Mutex
	activeExports map[string]*ampInFlightExport

	steerWorkMu      sync.Mutex
	steerWorkQueue   []func()
	steerWorkRunning bool
	steerWorkWG      sync.WaitGroup

	discard atomic.Bool
	// done closes when Stop finishes.
	done     chan struct{}
	stopOnce sync.Once
}

// Compile-time checks of the optional interfaces this agent implements.
// Manager.SupportsSteering answers false, with no build error, for a provider
// that stops satisfying InputSteerer, so the assertion makes that regression a
// compile error.
var (
	_ agent.Agent        = (*Agent)(nil)
	_ agent.InputSteerer = (*Agent)(nil)
)

// turnState is the turn the agent owes the user a reply for. Guarded by mu.
//
// Amp prints no turn start and no per-turn result, so the worker arms the turn
// when it writes a user line and ends it at the assistant message whose stop
// reason is end_turn, or at the process's `result` line.
type turnState struct {
	active    bool
	startedAt time.Time
	reply     *ampInputReply
	// interruptRequested records that the user stopped the turn, so the exit
	// that the interrupt causes reads as an interruption and not as an error. A
	// `result` that states a failure of Amp's own outranks it (see
	// handleResultLine). The note ends with the turn: the signal itself is
	// ampProcess.interruptSignalled.
	interruptRequested bool
	// assistantMessages counts the assistant lines of the turn, which is what
	// Amp's own `num_turns` counts.
	assistantMessages int
	// lastText is the text of the turn's last assistant message, the `result`
	// that Amp states when a process ends after one turn.
	lastText string
	// toolUses counts the tool results of the turn. The turn-end row carries it
	// together with the calls that the turn outlived (see endTurn).
	toolUses int
	// untrackedFrames counts assistant frames persisted before a post-turn steer
	// echo installed turn.reply.
	untrackedFrames int
}

// openTool is one tool call that started and did not end.
type openTool struct {
	id    string
	name  string
	input json.RawMessage
	// row is the persisted opening row. The worker closes a call that its turn
	// outlived with this row.
	row      []byte
	order    uint64
	subagent bool
	// opened is true once OpenToolSpan returns, so a concurrent permission
	// request waits until the opening row persists and opens its span.
	opened bool
	// matched is true once a permission request claimed this call. A second
	// request for an identical call then takes the next one.
	matched bool
}

// now reads the agent's clock.
func (a *Agent) now() time.Time { return a.clock.Now() }

// AgentID returns the agent's id.
func (a *Agent) AgentID() string { return a.agentID }

// IsStopped reports whether Stop ran.
func (a *Agent) IsStopped() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

// DiscardOutput drops every line the running process prints from now on. The
// service calls it before a stop that a restart follows.
func (a *Agent) DiscardOutput() { a.discard.Store(true) }

func (a *Agent) discarding() bool { return a.discard.Load() }

// Wait blocks until the agent ends. It ends when Stop runs: the agent replaces
// an `amp` process that exits, and does not report the exit here.
func (a *Agent) Wait() error {
	<-a.done
	return nil
}

// Stderr returns the stderr of the running process, or of the last one that
// exited.
func (a *Agent) Stderr() string {
	a.mu.Lock()
	proc, last := a.proc, a.lastStderr
	a.mu.Unlock()
	if proc != nil {
		return proc.Stderr()
	}
	return last
}

// RootPID returns the PID of the running `amp` process, or 0 between
// processes: the agent starts one process for each turn.
func (a *Agent) RootPID() int {
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	if proc == nil {
		return 0
	}
	return proc.RootPID()
}

// HandleOutput handles one line as if the running process printed it. Tests
// drive the agent through it.
func (a *Agent) HandleOutput(content []byte) {
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	a.handleLine(proc, providerkit.ParseLine(content))
}

// SendInput starts a turn with one user message.
func (a *Agent) SendInput(content string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return a.sendInput(nil, content, attachments, nil, id.Generate())
}

// SendInputForSession starts a turn with one user message when the thread it
// specifies is still the current one.
func (a *Agent) SendInputForSession(sessionID, content string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return a.sendInput(&sessionID, content, attachments, nil, id.Generate())
}

// SupportsSteering reports true: Amp takes a steering line during any turn.
func (a *Agent) SupportsSteering() bool { return true }

// SteerRowAtEcho records the queue row when Amp echoes the prompt.
func (*Agent) SteerRowAtEcho() bool { return true }

// SteerSurvivesTurnEnd keeps a late steer in Amp's native queue.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

var _ agent.SteerEchoReporter = (*Agent)(nil)
var _ agent.SteerSurvivor = (*Agent)(nil)

// SteerInput adds a message to the running turn. Amp queues it on its server
// and inserts it at the turn's next interruption point, after the running tool.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return a.sendInput(nil, request.Content, request.Attachments, &request, id.Generate())
}

// sendInput writes one user line.
//
// A plain line during a turn would go to Amp's own server queue and become the
// next turn, out of LeapMux's sight, so the agent refuses a new message while a
// turn runs: the LeapMux input queue owns queueing. A steering line needs the
// turn.
//
// A new turn starts a process when none runs: a new thread for an agent with no
// thread yet, else `amp threads continue`. The agent arms the turn BEFORE the
// write, so the queue holds the next message behind this one from the moment
// it leaves.
func (a *Agent) sendInput(expected *string, content string, attachments []*leapmuxv1.Attachment, steer *agent.SteerRequest, requestID string) (agent.NativeInputReceipt, error) {
	plan, err := providerkit.PlanPDFInput(a.launch.opts.WorkingDir, content, attachments)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	line, err := buildUserLine(plan.Content, plan.Attachments, steer != nil, requestID)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}

	a.mu.Lock()
	if err := providerkit.CheckInputSession(expected, a.threadID); err != nil {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	if a.stopped {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, errAgentStopped
	}
	active, awaitThreadInit := a.turn.active, a.awaitThreadInit
	proc, threadID := a.proc, a.threadID
	turnGeneration := a.turnGeneration
	if steer != nil {
		err = a.checkSteerTargetLocked(proc, threadID, turnGeneration)
	}
	a.mu.Unlock()

	if steer != nil {
		if err != nil {
			return agent.NativeInputReceipt{}, err
		}
		if awaitThreadInit || threadID == "" {
			return agent.NativeInputReceipt{}, agent.ErrSteeringUnsupported
		}
		if err := plan.Write(); err != nil {
			return agent.NativeInputReceipt{}, err
		}
		a.sendMu.Lock()
		defer a.sendMu.Unlock()
		var resolution agent.SteerResolution
		if steer.InputID != "" && steer.AttemptID != "" {
			resolution = agent.SteerResolution{
				InputID: steer.InputID, AttemptID: steer.AttemptID,
				Receipt: agent.NativeInputReceipt{SessionID: threadID, InputID: ampNativeInputID(requestID)},
			}
		}
		submission, err := a.rememberSteer(proc, threadID, turnGeneration, resolution)
		if err != nil {
			return agent.NativeInputReceipt{}, err
		}
		if err := proc.writeLine(line); err != nil && (submission == nil || a.forgetUnconsumedSteer(submission)) {
			return agent.NativeInputReceipt{}, err
		}
		a.bumpExportGen()
		return agent.NativeInputReceipt{}, nil
	}
	if active {
		return agent.NativeInputReceipt{}, agent.ErrAgentBusy
	}

	if expected == nil && threadID != "" {
		expected = &threadID
	}
	a.sendMu.Lock()
	if plan.HasPDFs() {
		if _, _, _, err := a.checkTurnRoute(expected); err != nil {
			a.sendMu.Unlock()
			return agent.NativeInputReceipt{}, err
		}
		a.sendMu.Unlock()
		if err := plan.Write(); err != nil {
			return agent.NativeInputReceipt{}, err
		}
		a.sendMu.Lock()
	}
	defer a.sendMu.Unlock()
	proc, err = a.processForTurn(expected)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	receipt, err := a.reserveTurn(proc, expected, requestID)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if err := proc.writeLine(line); err != nil {
		a.disarmTurn()
		return agent.NativeInputReceipt{}, err
	}
	a.bumpExportGen()
	a.lockMode(proc)
	return receipt, nil
}

// processForTurn returns the process a new turn writes to, starting one when
// none runs. The caller holds sendMu.
//
// A process that already printed its `result`, or that an interrupt signalled,
// is on its way out, and Amp's server refuses a second executor on the same
// thread ("already open and active in another Amp"). So the new process starts
// only once the old one is gone.
func (a *Agent) processForTurn(expected *string) (*ampProcess, error) {
	proc, threadID, config, err := a.checkTurnRoute(expected)
	if err != nil {
		return nil, err
	}
	if proc != nil {
		return proc, nil
	}
	var settingsPath string
	if threadID == "" {
		threadID, settingsPath, err = a.createReplyThread(config)
		if err != nil {
			return nil, err
		}
	}
	return a.startWithSettings(threadID, config, settingsPath)
}

// checkTurnRoute checks whether an idle agent can start a turn in its
// workspace. The caller holds sendMu.
func (a *Agent) checkTurnRoute(expected *string) (*ampProcess, string, threadConfiguration, error) {
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	if proc != nil && proc.ending() {
		if err := a.awaitExit(proc); err != nil {
			return nil, "", threadConfiguration{}, err
		}
	}
	a.mu.Lock()
	err := a.checkNewTurnLocked(expected)
	proc, threadID := a.proc, a.threadID
	config := threadConfiguration{mode: a.agentMode, fast: a.fastMode == "true"}
	a.mu.Unlock()
	if err != nil {
		return nil, "", threadConfiguration{}, err
	}
	if err := a.checkWorkspace(); err != nil {
		return nil, "", threadConfiguration{}, err
	}
	if proc == nil {
		if err := a.checkUncertainThread(threadID); err != nil {
			return nil, "", threadConfiguration{}, err
		}
	}
	return proc, threadID, config, nil
}

func (a *Agent) checkNewTurnLocked(expected *string) error {
	if err := providerkit.CheckInputSession(expected, a.threadID); err != nil {
		return err
	}
	if a.stopped {
		return errAgentStopped
	}
	if a.turn.active || a.reconciling {
		return agent.ErrAgentBusy
	}
	return nil
}

// start starts one process for threadID, or for a new thread in mode when
// threadID is empty. The caller holds sendMu.
//
// It checks the workspace first, because a process loads the workspace's
// settings and plugins as soon as it starts (see checkWorkspace).
func (a *Agent) start(threadID string, config threadConfiguration) (*ampProcess, error) {
	if err := a.checkWorkspace(); err != nil {
		return nil, err
	}
	if err := a.checkUncertainThread(threadID); err != nil {
		return nil, err
	}
	return a.startWithSettings(threadID, config, "")
}

func (a *Agent) startWithSettings(threadID string, config threadConfiguration, settingsPath string) (*ampProcess, error) {
	if a.startFn != nil {
		return a.startFn(threadID, config)
	}
	return a.startProcess(threadID, config, settingsPath)
}

// awaitExit waits for a process that is on its way out, and for its exit
// handler, and stops the process when it does not go within the API timeout.
func (a *Agent) awaitExit(proc *ampProcess) error {
	timer := a.clock.NewTimer(a.launch.opts.EffectiveAPITimeout(), "amp", "await-exit")
	defer timer.Stop()
	select {
	case <-proc.handled:
		return nil
	case <-timer.C:
		slog.Warn("amp process did not exit, so the agent stops it", "agent_id", a.agentID)
		proc.Stop()
	case <-a.ctx.Done():
		return errAgentStopped
	}
	select {
	case <-proc.handled:
		return nil
	case <-a.ctx.Done():
		return errAgentStopped
	}
}

// reserveTurn checks the route and marks the new turn active under the same lock.
func (a *Agent) reserveTurn(proc *ampProcess, expected *string, requestID string) (agent.NativeInputReceipt, error) {
	now := a.now()
	a.mu.Lock()
	if err := a.checkNewTurnLocked(expected); err != nil {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	if a.proc != proc || proc.ending() {
		a.mu.Unlock()
		return agent.NativeInputReceipt{}, errProcessExited
	}
	a.startTurnLocked(now)
	var receipt agent.NativeInputReceipt
	if requestID != "" && a.threadID != "" {
		receipt = agent.NativeInputReceipt{SessionID: a.threadID, InputID: ampNativeInputID(requestID)}
		a.turn.reply = &ampInputReply{receipt: receipt}
	}
	a.mu.Unlock()
	a.sink.ReportProgress(agent.ResetModelProgress())
	a.PublishTurnActive()
	return receipt, nil
}

// startTurnLocked gives each turn an identity before it accepts output.
func (a *Agent) startTurnLocked(now time.Time) {
	a.turnGeneration++
	a.turn = turnState{active: true, startedAt: now}
}

// disarmTurn releases a turn whose line never reached Amp.
func (a *Agent) disarmTurn() {
	a.mu.Lock()
	a.turn = turnState{}
	a.mu.Unlock()
	a.PublishTurnActive()
}

// lockMode records that the thread received its first message. Amp keeps the
// mode and speed from here on, so both groups turn read-only, and the settings view
// learns it at once.
//
// The mode locks at the value that proc started the thread in. A change that
// landed while proc started does not reach the thread, so it must not show.
func (a *Agent) lockMode(proc *ampProcess) {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	a.mu.Lock()
	changed := !a.modeLocked
	a.modeLocked = true
	if changed && proc.config.mode != "" {
		a.agentMode = proc.config.mode
		a.fastMode = strconv.FormatBool(proc.config.fast)
	}
	threadID := a.threadID
	a.mu.Unlock()
	if changed {
		a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
		a.sink.BroadcastStatusActive(threadID)
	}
}

// PublishTurnActive republishes the turn flag. A turn always takes steering.
func (a *Agent) PublishTurnActive() agent.TurnState {
	a.mu.Lock()
	state := agent.TurnState{
		Active:    a.turn.active || a.reconciling,
		Steerable: a.turn.active && !a.reconciling && !a.awaitThreadInit && a.threadID != "" && a.proc != nil && !a.proc.ending(),
	}
	seq := a.NextTurnSeq()
	a.mu.Unlock()
	a.sink.SetTurnState(state, seq)
	return state
}

// Interrupt stops the running turn.
//
// Amp takes no interrupt line: SIGINT makes the CLI send its cancel to the
// server, print an error `result`, and EXIT. The next message resumes the
// thread in a new process. The agent stops a process that ignores the signal
// after the API timeout, and on a platform that cannot send the signal
// (Windows) it stops the process at once. A stop cannot tell Amp's server to
// cancel, so the server can finish the turn with no executor attached.
// The exit handler reads native history to recover pending steers and their replies.
//
// When no turn runs, it cancels pending permission requests, closes open tool
// calls as interrupted, and resets spans and progress.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return errAgentStopped
	}
	if !a.turn.active {
		a.mu.Unlock()
		a.outputMu.Lock()
		defer a.outputMu.Unlock()
		a.mu.Lock()
		if a.stopped {
			a.mu.Unlock()
			return errAgentStopped
		}
		stillIdle := !a.turn.active
		a.mu.Unlock()
		if stillIdle {
			a.bridge.cancelAll(errTurnInterrupted)
			a.drainAndResetOpenTools(agent.MessageCompletionInterrupted)
		}
		return nil
	}
	a.turn.interruptRequested = true
	proc := a.proc
	a.mu.Unlock()

	// Amp withdraws nothing it leased, and the helpers it started die with it,
	// so the banners of this turn go now rather than when the exit arrives.
	a.bridge.cancelAll(errTurnInterrupted)
	if proc == nil {
		// No process runs, so nothing can end the turn by itself: the exit
		// handler releases the process only after it ends the turn, and the
		// resume after an error starts a process with no turn.
		return nil
	}
	proc.markEnding()
	if err := proc.signalInterrupt(); err != nil {
		slog.Info("amp interrupt signal failed, so the agent stops the process", "agent_id", a.agentID, "error", err)
		go proc.Stop()
		return nil
	}
	go a.stopIfStillRunning(proc)
	return nil
}

// stopIfStillRunning stops a process that an interrupt signalled and that did
// not exit within the API timeout.
func (a *Agent) stopIfStillRunning(proc *ampProcess) {
	timer := a.clock.NewTimer(a.launch.opts.EffectiveAPITimeout(), "amp", "interrupt-escalation")
	defer timer.Stop()
	select {
	case <-proc.ProcessDone():
	case <-a.ctx.Done():
	case <-timer.C:
		slog.Warn("amp ignored the interrupt, so the agent stops the process", "agent_id", a.agentID)
		proc.Stop()
	}
}

// ClearContext refuses: one Amp process serves one thread, and the service
// restarts the agent with no resume handle, which starts a new thread at the
// next message.
func (a *Agent) ClearContext() (string, error) { return "", agent.ErrContextClearUnsupported }

// Stop ends the agent: it withdraws every permission request, interrupts and
// stops the running process, closes whatever the process left open, and
// removes the agent's own directory.
func (a *Agent) Stop() {
	a.stopOnce.Do(a.stop)
	<-a.done
}

func (a *Agent) stop() {
	a.mu.Lock()
	a.stopped = true
	proc, threadID := a.proc, a.threadID
	if proc != nil {
		proc.NoteIntentionalStop()
	}
	// Amp can answer an accepted shutdown signal with an error result.
	// Mark that result as interrupted before sending the signal.
	if a.turn.active && (proc == nil || proc.IntentionalStopRequested()) {
		a.turn.interruptRequested = true
	}
	a.mu.Unlock()

	a.cancel()
	a.bridge.close(errAgentStopped)
	completion := agent.MessageCompletionInterrupted
	shellStatus := bgtask.StatusStopped
	if proc != nil {
		proc.markEnding()
		// Give a live runtime a chance to stop the active turn before
		// Process.Stop closes stdin and reaps the process.
		if proc.IntentionalStopRequested() {
			if err := proc.signalInterrupt(); err != nil {
				slog.Debug("amp stop signal failed", "agent_id", a.agentID, "error", err)
			}
		}
		proc.Stop()
		<-proc.handled
		completion = proc.ProcessExitCompletion()
		shellStatus = processShellExitStatus(proc)
	}
	a.shellPollerWG.Wait()
	var message string
	if proc != nil && completion == agent.MessageCompletionError {
		message = exitMessage(proc, threadID, a.exitStderr(proc))
	}
	a.outputMu.Lock()
	if proc != nil && completion == agent.MessageCompletionError {
		a.endTurn(true, func(turn turnState) (agent.MessageCompletion, []byte, bool) {
			if turn.interruptRequested {
				return agent.MessageCompletionInterrupted, errorResultLine(threadID, interruptedMessage), true
			}
			return agent.MessageCompletionError, errorResultLine(threadID, message), true
		})
	} else {
		a.endTurn(true, func(turnState) (agent.MessageCompletion, []byte, bool) { return completion, nil, true })
	}
	a.drainAndResetOpenTools(completion)
	a.outputMu.Unlock()
	a.steerWorkWG.Wait()
	a.replyWorkWG.Wait()
	a.exportWG.Wait()
	a.retireStoppedTrackedSteers()
	a.closeAllShellRows(shellStatus)
	providerkit.RemoveAgentDir("amp", a.agentID, a.dir)
	close(a.done)
}

// errAgentStopped refuses work for an agent that Stop ended.
var errAgentStopped = errors.New("agent is stopped")

// errTurnInterrupted answers a permission request whose turn the user stopped.
var errTurnInterrupted = errors.New("the user interrupted the turn")

// errProcessExited reports that Amp's process exited.
var errProcessExited = errors.New("the Amp process exited")

// errTurnEnded answers a permission request that outlived its turn.
var errTurnEnded = errors.New("the turn ended")

// exitStderr reads the stderr of a process that exited. The read can wait for
// the stderr drain (see providerkit.Process.Stderr).
func (a *Agent) exitStderr(proc *ampProcess) string {
	if a.stderrFn != nil {
		return a.stderrFn(proc)
	}
	return proc.Stderr()
}

// describeExit states why a process ended, for a transcript row: the exit code,
// and stderr, what the process wrote to its stderr.
func describeExit(proc *ampProcess, stderr string) string {
	message := proc.ProcessExitError().Error()
	if stderr := trimStderr(stderr); stderr != "" {
		message = fmt.Sprintf("%s: %s", message, stderr)
	}
	return message
}
