package antigravity

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

const (
	antigravityStreamConnectTimerTag   = "antigravity-stream-connect"
	antigravityStreamReconnectTimerTag = "antigravity-stream-reconnect"
	antigravityChildAttachTimerTag     = "antigravity-child-attach"
	antigravityClearTimerTag           = "antigravity-clear"
	antigravityClearStreamTimerTag     = "antigravity-clear-stream"
	antigravityStopTimerTag            = "antigravity-stop"
	antigravityStreamRetryFirst        = 100 * time.Millisecond
	antigravityStreamRetryMax          = 5 * time.Second
)

// Agent owns one agy process and the language server inside it. Each cascade
// receives live updates through its own HTTP stream.
type Agent struct {
	providerkit.JSONRPCProcess
	sink           agent.ProviderServices
	rpc            antigravityRPC
	workingDir     string
	additionalDirs []string
	workspaces     []string
	homeDir        string
	version        string
	clock          quartz.Clock
	agentDir       *agentdir.Dir
	logPath        string

	streamCtx          context.Context
	streamCancel       context.CancelFunc
	streamWG           *sync.WaitGroup
	inputWG            sync.WaitGroup
	approvalWork       providerkit.CoalescingWork
	accountRefreshWork providerkit.CoalescingWork
	settingsMu         sync.Mutex
	childSetupMu       setupMutex

	// Mu protects streamCtx, streamCancel, streamWG, and every field below.
	// No caller holds Mu across a sink call or an HTTP request.
	sessionID        string
	generation       uint64
	sessionSwitching bool
	root             *cascadeState
	cascades         map[string]*cascadeState
	fatalStreamErr   error
	catalog          antigravityCatalog
	model            string
	effort           string
	mode             string
	autoSettingsPath string
	slashCommands    []listedSlashCommand
}

type cascadeState struct {
	// updateMu serializes applyUpdate against idle interrupt cleanup. Take it before Agent.Mu.
	updateMu     sync.Mutex
	id           string
	sink         agent.ProviderServices
	parent       *cascadeState
	childAgentID string
	generation   uint64
	seededCount  int
	stored       bool
	seenUpdate   bool
	trajectoryID string
	stepCount    int
	steps        map[int]*stepState
	turnSteps    map[int]struct{}
	inputReplies map[string]*inputReply
	childKeys    map[string]*childKey
	background   map[string]backgroundTask
	// Removed tasks stay owned until their close enters the Worker output queue.
	closingBackground map[string]backgroundTask
	// deferredBackgroundCloses holds background-task and child-row closes that
	// arrived while this cascade was idle and not yet fullyIdle. Keeping their
	// registry rows open holds ActiveBackgroundWork across the gap between task
	// completion and the language server's reactive wakeup turn.
	deferredBackgroundCloses map[string]deferredBackgroundClose
	controls                 map[int]*antigravityControl
	planControl              *antigravityControl
	turnPhase                cascadeTurnPhase
	fullyIdle                bool
	sendInFlight             bool
	inputRequestSeq          uint64
	heldErrorStep            json.RawMessage
	interrupted              bool
	interruptGen             uint64
	retryPending             bool
	planPath                 string
	contextWindow            int64
	contextTokens            int64
	rowOpen                  bool
	closed                   bool
	connectErr               error
	streamDone               chan struct{}
	connected                chan struct{}
	connectedOnce            sync.Once

	// A native /compact input starts progress. Its checkpoint carries the same execution ID.
	manualCompactionExecutionID *string

	// canceledExecutionID is the execution that the language server reported
	// canceled (executorTerminationUserCanceled). A runtime cancellation does
	// not pass through interruptCascade, so the end of the turn reads it here
	// (runtimeCanceledLocked). The turn end and each idle frame clear it, so a
	// later frame that repeats the same metadata cannot mark a later step.
	canceledExecutionID string
	// nextChildPosition is the position of the next child that the cascade
	// registers (childKeyLocked).
	nextChildPosition int
	// streamCancel ends the stream worker of the cascade alone
	// (startCascadeWorker), so a workflow agent's stream can close while the
	// rest of the agent streams on (retireLocked).
	streamCancel context.CancelFunc
	// retireAtIdle marks a workflow agent whose workflow ended while the agent
	// still worked, and a swarm worker that a kill ended mid-turn. Its idle
	// frame retires it (retireLocked).
	retireAtIdle bool
	// revivedAt is the time at which the language server created the
	// send_message step that revived this stored child (linkMessageRecipient).
	// The child's stream starts at the first step that the language server
	// created at or after it (revivalBoundary). It is zero for every other
	// cascade.
	revivedAt time.Time
	// swarmTitle is the title that the coordinator of a native swarm gave the
	// swarm with its last finished swarm title step, or the title that a
	// resume read back from the swarm's registry rows. Only a coordinator
	// holds one (swarmCoordinatorLocked).
	swarmTitle string
	// swarmTitleUnread marks a coordinator whose resume could not read the
	// title that the swarm's rows store. A worker row that joins meanwhile takes
	// no label (swarmGroupLabelLocked), so it cannot hide the stored title. A
	// title step, or a resume that finds no stored row, clears it.
	swarmTitleUnread bool
}

type cascadeTurnPhase uint8

const (
	cascadeTurnIdle cascadeTurnPhase = iota
	cascadeTurnActive
	cascadeTurnFinalizing
)

type cascadeTurnStart struct {
	state   *cascadeState
	seq     uint64
	revival *agent.OutputTicket
}

type stepState struct {
	status             string
	executionID        string
	plannerResponse    bool
	replyText          bool
	consumed           bool
	liveOutputAccepted bool
	spanID             string
	text               string
	toolStep           bool
	modelUsage         antigravityModelUsage
	raw                json.RawMessage
	// finish marks the step that ends a workflow agent with its report.
	finish bool
}

// childKind is how a child cascade started. It decides what the child's turn
// owes and which registry group its row joins.
type childKind uint8

const (
	// childSubagent is a child that a subtrajectory, an invoke_subagent result,
	// or a send_message step states, and a stored child that input or a
	// message revives.
	childSubagent childKind = iota
	// childWorkflowAgent is an agent that a run_workflow step started
	// (linkWorkflowAgents). It ends its turn with a finish step
	// (missedFinishLocked).
	childWorkflowAgent
	// childSwarmWorker is a worker of a native swarm, which a swarm add step
	// started (linkAddedSwarmWorkers), or a stored worker that a resume
	// adopted (adoptStoredSwarmWorkers).
	childSwarmWorker
)

// setupMutex is the mutex of childSetupMu, which orders the setup of a child
// with a swarm title and a swarm kill. onWait, when a test stores a hook, runs
// each time Lock finds the mutex held, before Lock waits: no other signal
// states that a caller waits for a setup. Production code stores none.
type setupMutex struct {
	sync.Mutex
	onWait atomic.Pointer[func()]
}

// Lock takes the mutex, and first runs the onWait hook when the mutex is held.
func (m *setupMutex) Lock() {
	if m.TryLock() {
		return
	}
	if hook := m.onWait.Load(); hook != nil {
		(*hook)()
	}
	m.Mutex.Lock()
}

type childKey struct {
	role        string
	spawnSpanID string
	stored      bool
	idle        bool
	refused     bool
	linked      bool
	state       *cascadeState

	kind childKind
	// groupKey groups the registry row of a workflow agent with the row of its
	// workflow (workflowGroupKey), and the rows of the workers of one native
	// swarm (swarmGroupKey). It is empty for a subagent. groupLabel is the
	// heading that the row of a workflow agent takes. The row of a swarm worker
	// takes the label of its swarm when ensureOneChild writes it
	// (rowLabelLocked). An empty label under a key that the row already stores
	// keeps the stored label.
	groupKey   string
	groupLabel string
	// killed marks a swarm worker that a swarm kill step ended. Its stream is
	// retired, and the Worker never opens it on its own (awaitsOpenLocked).
	// Input to its tab reopens it, as it reopens any retired child.
	killed bool
	// position is the order in which the cascade first registered the child.
	// ensureChildren opens children in this order, so the registry lists the
	// agents of a workflow in the order of its cards.
	position int
	// revivedAt is the creation time of the send_message step that revived a
	// stored child. ensureOneChild hands it to the child's cascade.
	revivedAt time.Time
}

type backgroundTask struct {
	rowKey      string
	title       string
	description string
	stepIndex   int
	slot        int
	// workflow marks the background task of a run_workflow step, whose title
	// is prose and not a command.
	workflow bool
}

type deferredBackgroundClose struct {
	sink      agent.ProviderServices
	rowKey    string
	stepIndex int
	status    bgtask.Status
}

var (
	_ agent.Agent            = (*Agent)(nil)
	_ agent.InputSteerer     = (*Agent)(nil)
	_ agent.ChildSteerer     = (*Agent)(nil)
	_ agent.ChildInterrupter = (*Agent)(nil)
	_ agent.ContextCompactor = (*Agent)(nil)
)

func newAgentState(sink agent.ProviderServices, rpc antigravityRPC, workingDir string, clock quartz.Clock) *Agent {
	if clock == nil {
		clock = quartz.NewReal()
	}
	if rpc.timeout <= 0 {
		rpc.timeout = 30 * time.Second
	}
	sink = agent.NewOrderedProviderServices(sink.OutputQueue(), sink)
	var workspaces []string
	if workingDir != "" {
		workspaces = []string{workingDir}
	}
	a := &Agent{
		sink: sink, rpc: rpc, workingDir: workingDir, workspaces: workspaces,
		clock: clock, streamWG: &sync.WaitGroup{}, cascades: map[string]*cascadeState{}, mode: contracts.AntigravityModeDefault,
	}
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{
		Ctx: context.Background(), ProcessDone: make(chan struct{}), Clock: clock,
	})
	a.streamCtx, a.streamCancel = context.WithCancel(context.Background())
	return a
}

func newCascadeState(id string, sink agent.ProviderServices, generation uint64, stored bool) *cascadeState {
	return &cascadeState{
		id: id, sink: sink, generation: generation, stored: stored,
		steps: map[int]*stepState{}, turnSteps: map[int]struct{}{}, childKeys: map[string]*childKey{},
		background: map[string]backgroundTask{}, closingBackground: map[string]backgroundTask{},
		deferredBackgroundCloses: map[string]deferredBackgroundClose{}, controls: map[int]*antigravityControl{},
		connected: make(chan struct{}),
	}
}

func (a *Agent) installRoot(id string, stored bool) *cascadeState {
	root := newCascadeState(id, a.sink, a.generation, stored)
	a.root = root
	a.sessionID = id
	a.cascades = map[string]*cascadeState{id: root}
	return root
}

func (a *Agent) cascadeInstalledLocked(state *cascadeState) bool {
	return state != nil && a.cascades[state.id] == state
}

func (a *Agent) cascadeInstalled(state *cascadeState) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.cascadeInstalledLocked(state)
}

func (a *Agent) cascadeCurrentLocked(state *cascadeState) bool {
	return a.cascadeInstalledLocked(state) && state.generation == a.generation && !a.StoppedLocked()
}

func (a *Agent) cascadeCurrent(state *cascadeState) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.cascadeCurrentLocked(state)
}

func (a *Agent) acceptsCascadeUpdate(state *cascadeState) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.cascadeCurrentLocked(state) && !state.closed && !a.IsDiscardingOutput()
}

func (a *Agent) startCascadeStream(state *cascadeState) {
	a.startCascadeWorker(state, a.runCascadeStream)
}

func (a *Agent) startCascadeWorker(state *cascadeState, work func(context.Context, *cascadeState)) bool {
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed || a.streamCtx.Err() != nil || a.IsDiscardingOutput() {
		a.Mu.Unlock()
		return false
	}
	if state.streamDone != nil {
		select {
		case <-state.streamDone:
		default:
			a.Mu.Unlock()
			return false
		}
	}
	done := make(chan struct{})
	state.streamDone = done
	ctx, cancel := context.WithCancel(a.streamCtx)
	state.streamCancel = cancel
	group := a.streamWG
	group.Add(1)
	a.Mu.Unlock()
	go func() {
		defer group.Done()
		defer close(done)
		defer cancel()
		work(ctx, state)
	}()
	return true
}

func (a *Agent) runCascadeStream(ctx context.Context, state *cascadeState) {
	a.runCascadeStreamFrom(ctx, state, nil)
}

func (a *Agent) runCascadeStreamFrom(ctx context.Context, state *cascadeState, initial *preparedStateStream) {
	defer func() {
		if initial != nil {
			_ = initial.body.Close()
		}
	}()
	delay := antigravityStreamRetryFirst
	emptyAttempts := 0
	undecodable := 0
	for {
		if ctx.Err() != nil {
			return
		}
		a.Mu.Lock()
		current := a.cascades[state.id] == state && state.generation == a.generation && !state.closed
		startIndex := a.firstOpenIndexLocked(state)
		a.Mu.Unlock()
		if !current {
			return
		}
		firstOnAttempt := true
		apply := func(update agentStateUpdate) error {
			first := firstOnAttempt
			firstOnAttempt = false
			if err := a.applyUpdate(state, update, first); err != nil {
				return err
			}
			return nil
		}
		var delivered bool
		var err error
		if initial != nil {
			delivered, err = initial.consume(apply)
			initial = nil
		} else {
			delivered, err = a.rpc.consumeStream(ctx, state.id, startIndex, apply)
		}
		if ctx.Err() != nil {
			return
		}
		if isUndecodableFrame(err) {
			undecodable++
			if undecodable >= 10 {
				a.fatalCascade(state, err)
				return
			}
		} else {
			undecodable = 0
		}
		fatal := isStreamFatalOpen(err) || isStreamNotFound(err) || isFrameOversized(err)
		if !fatal {
			if delivered {
				emptyAttempts = 0
				delay = antigravityStreamRetryFirst
			} else {
				emptyAttempts++
				statusErr := a.rpc.status(ctx)
				if statusErr != nil && emptyAttempts >= 5 || statusErr == nil && emptyAttempts >= 30 {
					fatal = true
					if statusErr != nil {
						err = statusErr
					}
				}
			}
		}
		if fatal {
			a.fatalCascade(state, err)
			return
		}
		slog.Debug("antigravity stream ended; reconnecting", "agent_id", a.AgentID(), "cascade_id", state.id, "error", err, "delay", delay)
		timer := a.clock.NewTimer(delay, antigravityStreamReconnectTimerTag)
		select {
		case <-ctx.Done():
			timer.Stop(antigravityStreamReconnectTimerTag)
			return
		case <-a.ProcessDone():
			timer.Stop(antigravityStreamReconnectTimerTag)
			return
		case <-timer.C:
		}
		delay = min(delay*2, antigravityStreamRetryMax)
	}
}

func (a *Agent) applyUpdate(state *cascadeState, update agentStateUpdate, firstOnAttempt bool) error {
	state.updateMu.Lock()
	defer state.updateMu.Unlock()
	queue := a.sink.OutputQueue()
	// The metadata can carry the whole cascade config, so it is read before
	// the agent-wide lock.
	termination, terminated := readExecutorTermination(update.ExecutorMetadata)
	a.Mu.Lock()
	if a.IsDiscardingOutput() || a.cascades[state.id] != state || state.generation != a.generation || state.closed {
		a.Mu.Unlock()
		return nil
	}
	firstEver := !state.seenUpdate
	state.seenUpdate = true
	// The first frame of a revived child starts at its revival boundary, so
	// each step in it belongs to the turn that the message started, even when
	// the turn ended before the stream opened (revivalBoundary).
	revivedFrame := firstEver && !state.revivedAt.IsZero()
	if update.TrajectoryID != "" {
		if update.TrajectoryID != state.trajectoryID {
			state.stepCount = 0
		}
		state.trajectoryID = update.TrajectoryID
	}
	patch := update.MainTrajectory.StepsUpdate
	if patch.TotalLength > 0 {
		state.stepCount = patch.TotalLength
	}
	if terminated {
		state.canceledExecutionID = ""
		if termination.Reason == executorTerminationUserCanceled {
			state.canceledExecutionID = termination.ExecutionID
		}
	}
	for _, childID := range slices.Sorted(maps.Keys(update.Subtrajectories)) {
		child := update.Subtrajectories[childID]
		record := state.childKeyLocked(childID, child.Metadata.SubagentSpec.Role)
		if record == nil {
			continue
		}
		if firstEver && state.stored {
			record.stored = true
			record.idle = child.Status == cascadeStatusIdle
		}
	}
	var start *cascadeTurnStart
	flushDeferred := false
	switch update.Status {
	case cascadeStatusRunning, cascadeStatusBusy:
		state.fullyIdle = false
		start = a.beginTurnLocked(state, queue)
		flushDeferred = len(state.deferredBackgroundCloses) > 0
	case cascadeStatusIdle:
		state.fullyIdle = update.FullyIdle
		flushDeferred = update.FullyIdle && len(state.deferredBackgroundCloses) > 0
	}
	a.Mu.Unlock()
	a.publishTurnStart(start)
	if flushDeferred {
		a.flushDeferredBackgroundCloses(state)
	}

	removedBackground := a.applyBackgroundTasksPatch(state, update.BackgroundTasks, firstOnAttempt)

	order := patch.orderedPositions()
	for position := range min(len(patch.Indices), len(patch.Steps)) {
		if order != nil {
			position = order[position]
		}
		raw := patch.Steps[position]
		if !a.acceptsCascadeUpdate(state) {
			return nil
		}
		index := patch.Indices[position]
		a.Mu.Lock()
		if index < state.seededCount {
			a.Mu.Unlock()
			continue
		}
		previous := state.steps[index]
		if previous != nil && previous.consumed {
			a.Mu.Unlock()
			if step, err := decodeStep(raw); err == nil {
				a.Mu.Lock()
				if state.steps[index] == previous && previous.consumed {
					previous.modelUsage = step.Metadata.ModelUsage
				}
				a.Mu.Unlock()
			} else {
				slog.Warn("antigravity decode consumed step failed", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", err)
			}
			continue
		}
		isNew := previous == nil
		if previous == nil {
			previous = &stepState{}
			state.steps[index] = previous
		}
		a.Mu.Unlock()
		step, err := decodeStep(raw)
		if isNew && (state.parent == nil || revivedFrame || (update.Status != "" && update.Status != cascadeStatusIdle) || (update.Status == "" && err == nil && isOpenStepStatus(step.Status))) {
			a.beginTurn(state)
		}
		if !a.acceptsCascadeUpdate(state) {
			return nil
		}
		a.Mu.Lock()
		state.turnSteps[index] = struct{}{}
		a.Mu.Unlock()
		if err != nil {
			slog.Warn("antigravity decode step failed; persisting raw step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", err)
			if err := a.persistUnknownStep(state, index, raw); err != nil {
				return err
			}
			continue
		}
		if err := a.applyStep(state, index, step, raw); err != nil {
			return err
		}
	}

	if err := a.finishRemovedBackgroundTasks(state, removedBackground); err != nil {
		return err
	}

	if !a.acceptsCascadeUpdate(state) {
		return nil
	}
	if update.ExecutionStatus.ModelRequest != nil {
		a.noteModelRetry(state, update.ExecutionStatus.ModelRequest)
	}
	if !a.acceptsCascadeUpdate(state) {
		return nil
	}
	if update.ContextWindowUsage != nil {
		a.publishContextUsage(state, update.ContextWindowUsage)
	}
	if !a.acceptsCascadeUpdate(state) {
		return nil
	}
	// Open newly registered children before an idle frame ends the turn so their
	// running registry rows hold ActiveBackgroundWork before ActiveTurn clears.
	// A cascade that retired still opens children that its last frame registered.
	a.ensureChildren(state)
	if update.Status == cascadeStatusIdle {
		a.Mu.Lock()
		canEnd := a.cascadeCurrentLocked(state) && (update.FullyIdle || a.hasActiveBackgroundHoldLocked(state))
		a.Mu.Unlock()
		if canEnd {
			if err := a.endTurn(state, agent.MessageCompletionComplete); err != nil {
				return err
			}
			if err := a.closeIdleChildOnUpdate(state); err != nil {
				return err
			}
		}
		if update.FullyIdle {
			a.flushDeferredBackgroundCloses(state)
		}
		// The idle frame ends whatever execution its metadata states. A later
		// frame that repeats the metadata must not mark a step that the idle
		// cascade persists, such as the end of a background task.
		a.Mu.Lock()
		if canEnd {
			state.canceledExecutionID = ""
		}
		var retire context.CancelFunc
		if state.retireAtIdle {
			retire = state.retireLocked()
		}
		a.Mu.Unlock()
		if retire != nil {
			retire()
		}
	}
	a.Mu.Lock()
	if a.cascadeCurrentLocked(state) && !state.closed && state.connectErr == nil {
		state.connectedOnce.Do(func() { close(state.connected) })
	}
	a.Mu.Unlock()
	return nil
}

// runtimeCanceledLocked reports whether the language server canceled the
// execution that ended the cascade's turn. The language server cancels a
// child itself when the parent kills the workflow that started it, or when a
// stop of the parent cancels the tree, and the child's row must then close as
// stopped, not as succeeded.
//
// The turn's last step states the execution that ended it. A cancellation of
// an earlier execution says nothing about how the turn ended: the turn can
// continue in a new execution after one ended. A turn with no step of any
// execution has nothing that contradicts the cancellation, as when the parent
// kills a workflow before its agent states a step. The caller holds a.Mu.
func (state *cascadeState) runtimeCanceledLocked() bool {
	if state.canceledExecutionID == "" {
		return false
	}
	last, lastExecution := -1, ""
	for index := range state.turnSteps {
		if record := state.steps[index]; record != nil && record.executionID != "" && index > last {
			last, lastExecution = index, record.executionID
		}
	}
	return lastExecution == "" || lastExecution == state.canceledExecutionID
}

func (a *Agent) firstOpenIndexLocked(state *cascadeState) int {
	for index := state.seededCount; ; index++ {
		step := state.steps[index]
		if step == nil {
			return index
		}
		if step.consumed {
			continue
		}
		// A reconnect skips an open background step, because its task reports
		// its end (finishRemovedBackgroundTasks).
		if backgroundTaskCoversStepLocked(state, index) && isOpenStepStatus(step.status) && step.liveOutputAccepted {
			continue
		}
		return index
	}
}

func (a *Agent) beginTurn(state *cascadeState) {
	queue := a.sink.OutputQueue()
	a.Mu.Lock()
	start := a.beginTurnLocked(state, queue)
	a.Mu.Unlock()
	a.publishTurnStart(start)
}

func (a *Agent) beginTurnLocked(state *cascadeState, queue *agent.OutputQueue) *cascadeTurnStart {
	if !a.cascadeCurrentLocked(state) || state.turnPhase != cascadeTurnIdle || state.closed {
		return nil
	}
	state.turnPhase = cascadeTurnActive
	state.fullyIdle = false
	state.sendInFlight = false
	state.interrupted = false
	state.planPath = ""
	state.turnSteps = map[int]struct{}{}
	start := &cascadeTurnStart{state: state, seq: a.NextTurnSeq()}
	if state.parent != nil {
		wasDeferred := false
		for ancestor := state.parent; ancestor != nil; ancestor = ancestor.parent {
			if _, ok := ancestor.deferredBackgroundCloses[state.id]; ok {
				delete(ancestor.deferredBackgroundCloses, state.id)
				wasDeferred = true
			}
		}
		if !state.rowOpen && !wasDeferred {
			sink, rowKey := a.sink, state.id
			start.revival = queue.Append(agent.OutputWrite{
				ScopeID: rowKey, RetainedBytes: len(rowKey), Label: "revive an Antigravity subagent",
				Run: func() error { return sink.ReviveBackgroundTask(rowKey) },
			})[0]
		}
		state.rowOpen = true
	}
	return start
}

func (a *Agent) publishTurnStart(start *cascadeTurnStart) {
	if start == nil {
		return
	}
	if start.revival != nil {
		if queue := start.revival.Queue(); queue != nil {
			a.flushBackgroundTaskWrites(queue)
		}
	}
	state := start.state
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed || a.IsDiscardingOutput() {
		a.Mu.Unlock()
		return
	}
	snapshot := a.turnStateLocked(state)
	hasDeferred := len(state.deferredBackgroundCloses) > 0
	a.Mu.Unlock()
	providerkit.PublishTurnStateTo(state.sink, snapshot, start.seq)
	if hasDeferred {
		a.flushDeferredBackgroundCloses(state)
	}
	if state.parent == nil && a.acceptsCascadeUpdate(state) {
		a.sink.ReportProgress(agent.ResetModelProgress())
	}
}

func (state *cascadeState) awaitsWakeupLocked() bool {
	return state.seenUpdate && state.turnPhase == cascadeTurnIdle && !state.fullyIdle
}

func (state *cascadeState) deferBackgroundCloseLocked(sink agent.ProviderServices, rowKey string, stepIndex int, status bgtask.Status) {
	if existing, ok := state.deferredBackgroundCloses[rowKey]; ok &&
		status == bgtask.StatusEndedWithUnknownOutcome &&
		existing.status != bgtask.StatusEndedWithUnknownOutcome {
		return
	}
	state.deferredBackgroundCloses[rowKey] = deferredBackgroundClose{
		sink: sink, rowKey: rowKey, stepIndex: stepIndex, status: status,
	}
}

func (a *Agent) hasActiveBackgroundHoldLocked(state *cascadeState) bool {
	if len(state.background) > 0 || len(state.deferredBackgroundCloses) > 0 {
		return true
	}
	for _, record := range state.childKeys {
		child := record.state
		if child == nil {
			continue
		}
		if child.rowOpen || a.hasActiveBackgroundHoldLocked(child) {
			return true
		}
	}
	return false
}

func (a *Agent) idleWakeupAncestorLocked(state *cascadeState) *cascadeState {
	for ancestor := state.parent; ancestor != nil; ancestor = ancestor.parent {
		if a.cascadeCurrentLocked(ancestor) && !ancestor.closed && ancestor.awaitsWakeupLocked() {
			return ancestor
		}
	}
	return nil
}

func (a *Agent) flushDeferredBackgroundCloses(state *cascadeState) map[string]struct{} {
	a.Mu.Lock()
	if !a.cascadeInstalledLocked(state) || len(state.deferredBackgroundCloses) == 0 {
		a.Mu.Unlock()
		return nil
	}
	pending := make([]deferredBackgroundClose, 0, len(state.deferredBackgroundCloses))
	flushed := make(map[string]struct{}, len(state.deferredBackgroundCloses))
	for _, item := range state.deferredBackgroundCloses {
		pending = append(pending, item)
		flushed[item.rowKey] = struct{}{}
	}
	clear(state.deferredBackgroundCloses)
	slices.SortFunc(pending, func(left, right deferredBackgroundClose) int {
		return cmp.Compare(left.rowKey, right.rowKey)
	})
	var queues []*agent.OutputQueue
	for _, item := range pending {
		queue := item.sink.OutputQueue()
		queue.Append(backgroundTaskCloseWrite(item.sink, item.rowKey, item.status))
		if !slices.Contains(queues, queue) {
			queues = append(queues, queue)
		}
	}
	a.Mu.Unlock()
	for _, queue := range queues {
		a.flushBackgroundTaskWrites(queue)
	}
	return flushed
}

func (a *Agent) turnStateLocked(state *cascadeState) agent.TurnState {
	if !a.cascadeCurrentLocked(state) {
		return agent.TurnState{}
	}
	return agent.TurnState{
		Active:    state.turnPhase != cascadeTurnIdle || state.sendInFlight,
		Steerable: state.turnPhase == cascadeTurnActive && !state.closed && !a.sessionSwitching && a.streamCtx.Err() == nil && !a.IsDiscardingOutput(),
	}
}

func (a *Agent) PublishTurnActive() agent.TurnState {
	a.Mu.Lock()
	state, seq := a.turnStateLocked(a.root), a.NextTurnSeq()
	a.Mu.Unlock()
	return providerkit.PublishTurnStateTo(a.sink, state, seq)
}

func (a *Agent) HandleOutput(content []byte) {
	var update agentStateUpdate
	if err := json.Unmarshal(content, &update); err != nil {
		slog.Warn("antigravity test update is unreadable", "error", err)
		return
	}
	a.Mu.Lock()
	root := a.root
	a.Mu.Unlock()
	if root != nil {
		_ = a.applyUpdate(root, update, false)
	}
}

func (a *Agent) childState(childKey string) (*cascadeState, error) {
	a.installRegisteredChild(childKey)
	a.Mu.Lock()
	state := a.cascades[childKey]
	if !a.cascadeCurrentLocked(state) {
		a.Mu.Unlock()
		return nil, agent.ErrChildRouteNotReady
	}
	connected, ctx := state.connected, a.streamCtx
	a.Mu.Unlock()
	timer := a.clock.NewTimer(a.APITimeout(), antigravityChildAttachTimerTag)
	defer timer.Stop(antigravityChildAttachTimerTag)
	select {
	case <-connected:
		a.Mu.Lock()
		defer a.Mu.Unlock()
		if !a.cascadeCurrentLocked(state) || state.connected != connected {
			return nil, agent.ErrChildRouteNotReady
		}
		if state.connectErr != nil {
			return nil, state.connectErr
		}
		return state, nil
	case <-timer.C:
		return nil, agent.ErrChildRouteNotReady
	case <-ctx.Done():
		return nil, fmt.Errorf("agent is stopped")
	}
}

func (a *Agent) ActiveChildTurnState(childKey string) agent.TurnState {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.turnStateLocked(a.cascades[childKey])
}

func (a *Agent) SupportsSteering() bool     { return true }
func (a *Agent) SteerSurvivesTurnEnd() bool { return true }

func isInputNotRegistered(err error) bool {
	return providerkit.IsHTTPStatus(err, 500) && strings.Contains(strings.ToLower(streamErrorText(err)), "input not registered")
}

// SendRawInput delivers the Worker's answer to one control request instance
// (executeControlReply). The language server takes no other raw frame.
func (a *Agent) SendRawInput(input agent.RawInput) error {
	return a.executeControlReply(input.Data, input.ControlInstanceID)
}
