package inputqueue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/drain"
)

type unsentChildReservation struct {
	inputID string
	version uint64
	seq     int64
	attempt string
}

type coordinator struct {
	unsentChild *unsentChildReservation
	mu          sync.Mutex
	draining    bool
	dispatches  drain.Counter
	steerPolicy agent.SteerPolicy
	echoSteer   *pendingEchoSteer
	// drainAgain records a drain request that arrived while the drain loop held
	// the flag above. scheduleDrain cannot start a second loop for it, and the
	// running loop released the coordinator lock across a provider call, so the
	// request can carry state that the loop still misses: a turn that ended
	// inside that call, or an item enqueued during it. The loop consumes the
	// request before it stops, and the request dies with the read that answers
	// it.
	drainAgain bool
	// restart identifies the guard that owns the temporary pause.
	// The queue refuses another restart until the guard finishes.
	//
	// This replaces a mutex that BeginPlannedRestart held until Finish. That
	// mutex deadlocked the Worker: Finish runs only after StopAndWaitAgent
	// returns, StopAndWaitAgent waits for the exit goroutine, and a crashed
	// process makes that goroutine call Pause, which took the same mutex. The
	// durable pause_owner column now carries what the mutex protected, so no
	// lock spans a process stop.
	restart *restartGuard
	// preempting counts the provider calls that interrupt a turn for a
	// preemption (see interruptForPreemptionLocked). They hold the drain.
	preempting int
	// A native fork reads the current session until its startup handshake
	// completes. Inputs can queue during that interval but cannot start a turn.
	forkReaders int
	// drainPending records a drain request that a hold refused (see
	// drainHeld). The end of the last hold schedules the drain.
	drainPending bool
	// publications retain committed data until unlocked observer delivery.
	publications []queuePublication
	publishing   bool
	// maturity is the one timer for the earliest scheduled deadline; see
	// maturity.go.
	maturity maturityTimer
	// retired records that the agent closed. A closed agent takes no input,
	// so its queue arms no maturity timer and starts no drain again.
	retired bool
	// advancing holds true while Advance runs for this agent so concurrent
	// Advance calls return the current snapshot instead of racing a steer or
	// resuming behind an in-flight advance.
	advancing bool
}

// pendingEchoSteer retains an early callback until its provider call returns.
// Each caller keeps its own pointer, even when the next steer starts before this call returns.
type pendingEchoSteer struct {
	inputID string
	outcome agent.SteerOutcome
}

type queuePublication struct {
	snapshot    Snapshot
	accepted    []AcceptedTranscript
	afterAccept func()
	failure     *queuePublicationFailure
}

type queuePublicationFailure struct {
	level      slog.Level
	message    string
	attributes []any
}

func cloneQueueSnapshot(snapshot Snapshot) Snapshot {
	snapshot.Items = slices.Clone(snapshot.Items)
	for index := range snapshot.Items {
		snapshot.Items[index].Metadata = slices.Clone(snapshot.Items[index].Metadata)
	}
	return snapshot
}

// drainHeld reports that no drain may dispatch now: a native fork reads the
// session, or an interrupt for a preemption is on its way.
func (c *coordinator) drainHeld() bool { return c.forkReaders != 0 || c.preempting != 0 }

// takeHeldDrain reports whether the end of a hold must schedule the drain that
// the hold refused. The caller holds c.mu.
func (c *coordinator) takeHeldDrain() bool {
	if c.drainHeld() || !c.drainPending {
		return false
	}
	c.drainPending = false
	return !c.retired
}

func (c *coordinator) applyForkHold(snapshot Snapshot) {
	if c.forkReaders == 0 {
		return
	}
	for i := range snapshot.Items {
		item := &snapshot.Items[i]
		item.DispatchesNow = false
		item.CanSteer = false
		item.CanPreempt = false
	}
}

// enqueueSnapshotLocked records one snapshot publication. The caller holds c.mu.
func (m *Manager) enqueueSnapshotLocked(c *coordinator, snapshot Snapshot) {
	c.applyForkHold(snapshot)
	m.enqueuePublicationLocked(c, queuePublication{snapshot: cloneQueueSnapshot(snapshot)})
}

// enqueuePublicationLocked records one publication in commit order and
// re-arms the maturity timer from its snapshot. Every publication that
// carries a snapshot passes through here, so no committed order escapes the
// timer. The caller holds c.mu.
func (m *Manager) enqueuePublicationLocked(c *coordinator, publication queuePublication) {
	c.publications = append(c.publications, publication)
	m.rearmMaturityLocked(c, publication.snapshot)
}

// enqueueFailureLocked retains the failure in drain order. The caller holds c.mu.
func (m *Manager) enqueueFailureLocked(c *coordinator, message string, attributes ...any) {
	m.enqueueLogLocked(c, slog.LevelError, message, attributes...)
}

func (m *Manager) enqueueLogLocked(c *coordinator, level slog.Level, message string, attributes ...any) {
	c.publications = append(c.publications, queuePublication{failure: &queuePublicationFailure{
		level: level, message: message, attributes: slices.Clone(attributes),
	}})
}

func (m *Manager) unlockAndPublish(c *coordinator) {
	c.mu.Unlock()
	m.drainPublications(c)
}

// drainPublications calls observers outside the coordinator and admission leases.
// Reentry leaves delivery to the current drainer.
func (m *Manager) drainPublications(c *coordinator) {
	c.mu.Lock()
	if c.publishing || len(c.publications) == 0 {
		c.mu.Unlock()
		return
	}
	c.publishing = true
	c.mu.Unlock()
	claimed := true
	defer func() {
		if !claimed {
			return
		}
		c.mu.Lock()
		c.publishing = false
		c.mu.Unlock()
	}()
	for {
		c.mu.Lock()
		if len(c.publications) == 0 {
			c.publishing = false
			claimed = false
			c.mu.Unlock()
			return
		}
		publication := c.publications[0]
		c.publications[0] = queuePublication{}
		c.publications = c.publications[1:]
		c.mu.Unlock()
		if publication.failure != nil {
			slog.Log(context.Background(), publication.failure.level, publication.failure.message, publication.failure.attributes...)
			continue
		}
		for _, accepted := range publication.accepted {
			m.observer.InputAccepted(accepted)
		}
		m.observer.QueueChanged(publication.snapshot)
		if publication.afterAccept != nil {
			publication.afterAccept()
		}
	}
}

// ReconcileProviderTurn writes only while the original provider admission remains exact.
func (m *Manager) ReconcileProviderTurn(ctx context.Context, agentID string, admission agent.TurnStateAdmission) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	if admission == nil {
		return Snapshot{}, nil
	}
	state, lease := admission.Acquire()
	if lease == nil {
		return Snapshot{}, nil
	}
	defer lease.Release()
	c := m.coordinator(agentID)
	c.mu.Lock()
	snapshot, changed, err := m.store.setTurnState(ctx, agentID, state, c.steerPolicy.RowAtEcho && !c.steerPolicy.SurvivesTurnEnd)
	if err == nil && changed {
		m.enqueueSnapshotLocked(c, snapshot)
	}
	c.mu.Unlock()
	lease.Release()
	m.drainPublications(c)
	if err != nil {
		return snapshot, err
	}
	m.drainIfReleased(agentID, snapshot)
	return snapshot, nil
}

// PlannedRestart keeps explicit dispatch operations behind one agent restart.
// Automatic drains stay blocked by the durable pause that BeginPlannedRestart
// creates.
type PlannedRestart struct {
	*restartGuard
	resumeQueue bool
}

// InputRecoveryRestart restores the prior pause or settles the replacement
// without clearing a turn the new provider has already started.
type InputRecoveryRestart struct {
	*restartGuard
	previous inputRecoveryPause
}

type restartGuard struct {
	manager     *Manager
	coordinator *coordinator
	agentID     string
	kind        restartKind
	once        sync.Once
	err         error
}

func (g *restartGuard) manual() bool {
	return g != nil && g.kind.manual()
}

type Manager struct {
	store      *Store
	dispatcher Dispatcher
	observer   Observer

	mu           sync.Mutex
	coordinators map[string]*coordinator

	lifecycleMu sync.Mutex
	// activity counts the active queue work that beginActivity admitted. A
	// counter rather than a sync.WaitGroup, so the worker shutdown can wait
	// for it only until its deadline.
	activity  drain.Counter
	stopped   bool
	recovered map[string]struct{}
}

func NewManager(store *Store, dispatcher Dispatcher, observer Observer) *Manager {
	if observer == nil {
		observer = NopObserver{}
	}
	return &Manager{
		store: store, dispatcher: dispatcher, observer: observer,
		coordinators: make(map[string]*coordinator),
		recovered:    make(map[string]struct{}),
	}
}

// mutateAndDrain runs one store mutation under the agent's coordinator lock,
// broadcasts the new snapshot, and then schedules a drain OUTSIDE that lock.
// The order is load-bearing: scheduleDrain takes the same non-reentrant mutex,
// so a copy that called it while holding the lock would deadlock.
//
// A mutation that reports no change broadcasts nothing. The turn signal
// reconciles the queue on every publish of the provider's flag, including the
// many that repeat the state the queue already holds.
func (m *Manager) mutateAndDrain(agentID string, mutate func() (Snapshot, bool, error)) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	snapshot, changed, err := mutate()
	if err == nil && changed {
		m.enqueueSnapshotLocked(c, snapshot)
	}
	m.unlockAndPublish(c)
	if err != nil {
		return snapshot, err
	}
	if changed {
		if !snapshot.Paused || snapshot.SteersAnswerAutomatically || snapshot.preemptionWaits() {
			m.scheduleDrain(agentID)
		}
		return snapshot, nil
	}
	// A mutation that moved nothing still restarts a drain loop that a store
	// error stopped. That loop leaves the items queued with no turn and no
	// pause, and it schedules nothing further, so the queue waits for an event
	// that only a new user action produces. The turn signal repeats often
	// enough to be that event.
	m.drainIfReleased(agentID, snapshot)
	return snapshot, nil
}

// drainIfReleased schedules an unpaused queue with a waiting item.
// An active turn permits a recorded plan replacement or a steerable question answer.
// A preemption that waits for a compaction asks the drain too, because the drain
// decides whether the compaction ended (see interruptAfterCompactionLocked).
//
// The caller must NOT hold the coordinator lock, because scheduleDrain takes
// that same non-reentrant mutex.
func (m *Manager) drainIfReleased(agentID string, snapshot Snapshot) {
	if canDrainAutomatically(snapshot) || snapshot.preemptionWaits() {
		m.scheduleDrain(agentID)
	}
}

// canDrainAutomatically selects work that the store must validate again before delivery.
func canDrainAutomatically(snapshot Snapshot) bool {
	head := snapshot.HeadIndex()
	if head < 0 {
		return false
	}
	// A head whose scheduled instant has not arrived does not drain. The
	// maturity timer's edge is what re-enables the drain.
	if snapshot.Items[head].ReorderGroup != "" {
		return false
	}
	if snapshot.Paused {
		return snapshot.SteersAnswerAutomatically
	}
	backgroundBlocked := blockedByBackgroundWork(snapshot.ActiveBackgroundWork, snapshot.BypassBackgroundWorkInputID, snapshot.Items[head].OrderingMetadata)
	return (!snapshot.ActiveTurn && !backgroundBlocked) || snapshot.Items[head].requiresContextReplacement() || snapshot.SteersAnswerAutomatically
}

// alwaysChanged adapts a store call whose every success moves the queue. The
// changed Boolean belongs to the two calls that reconcile against a signal the
// provider repeats; for an explicit user action the answer is always yes.
func alwaysChanged(mutate func() (Snapshot, error)) func() (Snapshot, bool, error) {
	return func() (Snapshot, bool, error) {
		snapshot, err := mutate()
		return snapshot, true, err
	}
}

func (m *Manager) beginActivity() bool {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	if m.stopped {
		return false
	}
	m.activity.Add()
	return true
}

// beginDrainActivity is beginActivity for a drain. It also refuses an agent
// whose recovered queue still waits for DrainRecovered.
func (m *Manager) beginDrainActivity(agentID string) bool {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	if m.stopped {
		return false
	}
	if _, held := m.recovered[agentID]; held {
		return false
	}
	m.activity.Add()
	return true
}

func (m *Manager) endActivity() {
	m.activity.Done()
}

func (m *Manager) isStopped() bool {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	return m.stopped
}

// Stop refuses new queue work and returns the channel that closes once active
// work ends, so the caller can join it with a limit of its own.
// An active dispatch finishes its current item. Maturity timers are stopped
// without holding lifecycleMu while a coordinator lock is taken: a maturity
// callback in flight holds beginActivity's registration, so the join below
// covers it, and one that has not started finds admission closed.
//
// The channel is sampled after admission closed, so no Add can follow it:
// beginActivity refuses under the same lock that set stopped.
func (m *Manager) Stop() <-chan struct{} {
	m.lifecycleMu.Lock()
	m.stopped = true
	m.lifecycleMu.Unlock()
	m.mu.Lock()
	coordinators := make([]*coordinator, 0, len(m.coordinators))
	for _, c := range m.coordinators {
		coordinators = append(coordinators, c)
	}
	m.mu.Unlock()
	for _, c := range coordinators {
		c.mu.Lock()
		stopMaturityLocked(c)
		c.mu.Unlock()
	}
	return m.activity.DoneChan()
}

// StopAndWait closes queue admission and then joins active work.
func (m *Manager) StopAndWait() {
	<-m.Stop()
}

// stopRoundAndUnlock ends one pass of the drain loop, releases the coordinator
// lock, and reports whether the loop stops. A drain request that arrived during
// the provider call is news that the loop still misses, so the loop repeats for
// it instead of stopping. Nothing else can take that request, because
// scheduleDrain refused to start a second loop while this one held the draining
// flag.
//
// The repeat has a limit: it happens once for each request, and each request
// costs one scheduleDrain call from a real state change.
//
// The caller must hold c.mu. This method releases it on every path.
func (c *coordinator) stopRoundAndUnlock() bool {
	defer c.mu.Unlock()
	if c.drainAgain {
		c.drainAgain = false
		return false
	}
	c.draining = false
	return true
}

func (m *Manager) stopRoundAndPublish(c *coordinator) bool {
	stopped := c.stopRoundAndUnlock()
	m.drainPublications(c)
	return stopped
}

func (m *Manager) coordinator(agentID string) *coordinator {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.coordinators[agentID]
	if c == nil {
		c = &coordinator{}
		m.coordinators[agentID] = c
	}
	return c
}

// refuseUnacceptedKind rejects a kind that this agent can never take, BEFORE
// the mutation opens its write transaction.
//
// The test must not run inside that transaction. The dispatcher answers it
// from the agents table, and SQLite admits one writer, so a read issued on a
// second connection while the mutation holds the write lock waits for a
// transaction that waits for the read.
func (m *Manager) refuseUnacceptedKind(agentID string, kind leapmuxv1.AgentInputKind) error {
	if m.dispatcher == nil || m.dispatcher.AcceptsKind(agentID, kind) {
		return nil
	}
	return fmt.Errorf("%w: this agent does not accept that input", ErrInvalidInput)
}

// mutateLocked runs one store mutation under the agent's coordinator lock and
// broadcasts the new snapshot when the mutation changed the durable state.
//
// It never drains, and the name says so: a caller whose mutation can release
// the queue uses mutateAndDrain, or schedules the drain itself AFTER it
// unlocks. scheduleDrain takes this same non-reentrant mutex, so a drain from
// inside the locked section deadlocks the Worker.
func (m *Manager) mutateLocked(agentID string, mutate func() (Snapshot, bool, error)) (Snapshot, error) {
	return m.mutateAdmitted(agentID, nil, mutate)
}

// mutateAdmitted keeps a captured provider owner current through the commit.
// Observer delivery runs after both the coordinator and owner lease release.
func (m *Manager) mutateAdmitted(agentID string, admission agent.AutoRetryAdmission, mutate func() (Snapshot, bool, error)) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	var lease agent.AutoRetryLease
	if admission != nil {
		lease = admission.Acquire()
		if lease == nil {
			return Snapshot{}, nil
		}
	}
	c := m.coordinator(agentID)
	c.mu.Lock()
	defer func() {
		c.mu.Unlock()
		if lease != nil {
			lease.Release()
		}
		m.drainPublications(c)
	}()
	snapshot, changed, err := mutate()
	if err == nil && changed {
		m.enqueueSnapshotLocked(c, snapshot)
	}
	return snapshot, err
}

func (m *Manager) Enqueue(ctx context.Context, input NewItem) (Snapshot, error) {
	return m.EnqueueWithMutation(ctx, input, nil)
}

// StageInitialMessage writes the first input for a root agent created in tx. Its
// kind is USER_MESSAGE, or AUTOMATION for the instruction of an Automation.
// The new agent is private to tx, so the queue needs no coordinator lock or
// publication. When inputID is blank, a fresh ID is generated; otherwise the
// caller-supplied ID is validated and stored verbatim. The caller wakes the
// queue after it records the startup outcome.
func (m *Manager) StageInitialMessage(ctx context.Context, tx *sql.Tx, agentID, inputID string, kind leapmuxv1.AgentInputKind, text string, attachments []Attachment, sender *AgentSender) error {
	itemID := strings.TrimSpace(inputID)
	if itemID == "" {
		itemID = id.Generate()
	}
	prepared, err := m.store.prepareNewItemForEnqueue(NewItem{
		ID: itemID, AgentID: agentID, Kind: kind,
		Sender: sender, Text: text, Attachments: attachments,
		ReclassifyOnEdit: kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	if err != nil {
		return err
	}
	_, err = enqueuePreparedItemWithEphemeral(ctx, tx, prepared.item, prepared.key, m.store.now(), nil)
	return err
}

// EnqueueReportingAdded is Enqueue that also reports whether this call added the
// item. A repeat of an item that the queue holds, or that it already delivered,
// adds nothing and reports false. A caller that must act once for each item acts
// only on true. apply, when it is not nil, runs in the same transaction, also for
// a repeat.
func (m *Manager) EnqueueReportingAdded(ctx context.Context, input NewItem, apply func(*sql.Tx) error) (Snapshot, bool, error) {
	snapshot, receipt, err := m.enqueue(ctx, input, effectOf(apply))
	return snapshot, receipt.Added, err
}

// EnqueueWithReceipt returns the queue snapshot and the verified outcome
// of the enqueue, including an accepted input's transcript sequence.
func (m *Manager) EnqueueWithReceipt(ctx context.Context, input NewItem) (Snapshot, EnqueueReceipt, error) {
	return m.enqueue(ctx, input, nil)
}

// EnqueueWithMutation commits the queued input and related database changes together.
// The callback must not commit the transaction or perform provider I/O.
func (m *Manager) EnqueueWithMutation(ctx context.Context, input NewItem, apply func(*sql.Tx) error) (Snapshot, error) {
	snapshot, _, err := m.enqueue(ctx, input, effectOf(apply))
	return snapshot, err
}

func (m *Manager) enqueue(ctx context.Context, input NewItem, apply enqueueEffect) (Snapshot, EnqueueReceipt, error) {
	// Prepare and hash once outside the coordinator lock: classification
	// rewrites slash commands and agent-sent messages into their stored kind,
	// and hashing attachments reads up to MaxItemBytes.
	prepared, err := m.store.prepareNewItemForEnqueue(input)
	if err != nil {
		return Snapshot{}, EnqueueReceipt{}, err
	}
	if err := m.refuseUnacceptedKind(prepared.item.AgentID, prepared.item.Kind); err != nil {
		return Snapshot{}, EnqueueReceipt{}, err
	}
	// mutateAndDrain can refuse before it calls the store, and then nothing was
	// added.
	var receipt EnqueueReceipt
	snapshot, err := m.mutateAndDrain(prepared.item.AgentID, alwaysChanged(func() (Snapshot, error) {
		inner, innerReceipt, innerErr := m.store.enqueuePrepared(ctx, prepared, apply)
		receipt = innerReceipt
		return inner, innerErr
	}))
	return snapshot, receipt, err
}

// HoldForkSource prevents dispatch between the transcript snapshot and the
// native fork. Never hold the coordinator mutex across provider I/O.
func (m *Manager) HoldForkSource(ctx context.Context, agentID string) (func(), error) {
	if !m.beginActivity() {
		return nil, ErrManagerStopped
	}
	defer m.endActivity()
	if !validateIdentity(agentID) {
		return nil, ErrInvalidInput
	}
	// Check existence before allocating a permanent coordinator for a client-supplied ID.
	m.mu.Lock()
	c := m.coordinators[agentID]
	m.mu.Unlock()
	if c == nil {
		if err := m.store.checkForkSource(ctx, agentID); err != nil {
			return nil, err
		}
		c = m.coordinator(agentID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.restart != nil || c.advancing {
		return nil, ErrConflict
	}
	// A dispatch may have started while we acquired the coordinator.
	if err := m.store.checkForkSource(ctx, agentID); err != nil {
		return nil, err
	}
	c.forkReaders++
	return sync.OnceFunc(func() {
		c.mu.Lock()
		c.forkReaders--
		resume := c.takeHeldDrain()
		c.mu.Unlock()
		if resume {
			m.scheduleDrain(agentID)
		}
	}), nil
}

func (m *Manager) Snapshot(ctx context.Context, agentID string) (Snapshot, error) {
	snapshot, _, err := m.SnapshotWithRestart(ctx, agentID)
	return snapshot, err
}

// SnapshotWithRestart is Snapshot, and it also reports whether LeapMux replaces the program of the agent now. Both
// come from one moment. A restart pauses the queue with the reason of a stopped agent, so a reader of the reason
// alone would take each restart for a failure.
func (m *Manager) SnapshotWithRestart(ctx context.Context, agentID string) (snapshot Snapshot, restarting bool, err error) {
	if !m.beginActivity() {
		return Snapshot{}, false, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot, err = m.store.Snapshot(ctx, agentID)
	if err == nil {
		c.applyForkHold(snapshot)
		// A plain read is an arm point too: time moved since the last one, so
		// a deadline may have come due while its timer still waits.
		m.rearmMaturityLocked(c, snapshot)
	}
	return snapshot, c.restart != nil, err
}

// SnapshotIn is Snapshot in the transaction of the caller, so it also has the
// changes of this transaction, such as the ones of EndAgentWork. It takes no
// lock of the queue. The members that only the memory knows are empty: who edits
// an item, and whether the turn accepts a steer.
func (m *Manager) SnapshotIn(ctx context.Context, tx *sql.Tx, agentID string) (Snapshot, error) {
	return snapshotTx(ctx, tx, agentID, m.store.now(), nil, m.store.currentCreationScope(), m.store.canSteerTextFn())
}

// GetItem returns a snapshot and the full un-truncated text of inputID from
// one consistent read without acquiring a mutating edit lease.
func (m *Manager) GetItem(ctx context.Context, agentID, inputID string) (Snapshot, string, error) {
	if !m.beginActivity() {
		return Snapshot{}, "", ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	defer c.mu.Unlock()
	snap, text, err := m.store.GetItem(ctx, agentID, inputID)
	if err != nil {
		return Snapshot{}, "", err
	}
	c.applyForkHold(snap)
	m.rearmMaturityLocked(c, snap)
	return snap, text, nil
}

func (m *Manager) BeginEdit(ctx context.Context, agentID, inputID, clientID string, takeover bool) (Snapshot, string, []Attachment, error) {
	if !m.beginActivity() {
		return Snapshot{}, "", nil, ErrManagerStopped
	}
	defer m.endActivity()
	var text string
	var attachments []Attachment
	snapshot, err := m.mutateLocked(agentID, m.publicQueueMutation(ctx, agentID, func() (Snapshot, error) {
		var inner Snapshot
		var innerErr error
		inner, text, attachments, innerErr = m.store.BeginEdit(ctx, agentID, inputID, clientID, takeover)
		return inner, innerErr
	}))
	return snapshot, text, attachments, err
}

func (m *Manager) Update(ctx context.Context, request UpdateRequest) (Snapshot, error) {
	// An edit can reclassify the item, so the new text can carry a kind this
	// agent cannot take. Store.Update refuses it below on a stale read only;
	// this refuses it before the write transaction opens.
	kind, err := m.store.KindAfterEdit(ctx, request.AgentID, request.InputID, request.Text)
	if err == nil {
		err = m.refuseUnacceptedKind(request.AgentID, kind)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Snapshot{}, err
	}
	return m.mutateAndDrain(request.AgentID, m.publicQueueMutation(ctx, request.AgentID, func() (Snapshot, error) {
		return m.store.Update(ctx, request)
	}))
}

func (m *Manager) CancelEdit(ctx context.Context, agentID, inputID, clientID string) (Snapshot, error) {
	return m.mutateAndDrain(agentID, m.publicQueueMutation(ctx, agentID, func() (Snapshot, error) {
		return m.store.CancelEdit(ctx, agentID, inputID, clientID)
	}))
}

func (m *Manager) Delete(ctx context.Context, agentID, inputID string) (Snapshot, error) {
	return m.mutateAndDrain(agentID, m.publicQueueMutation(ctx, agentID, func() (Snapshot, error) {
		return m.store.Delete(ctx, agentID, inputID)
	}))
}

func (m *Manager) Move(ctx context.Context, agentID, inputID, beforeInputID string) (Snapshot, error) {
	return m.mutateAndDrain(agentID, m.publicQueueMutation(ctx, agentID, func() (Snapshot, error) {
		return m.store.Move(ctx, agentID, inputID, beforeInputID)
	}))
}

// publicQueueMutation runs after the queue coordinator is locked. Internal
// archive and retirement operations never enter this admission path.
func (m *Manager) publicQueueMutation(ctx context.Context, agentID string, mutate func() (Snapshot, error)) func() (Snapshot, bool, error) {
	return func() (Snapshot, bool, error) {
		if err := m.store.checkFailoverMutationAdmission(ctx, agentID); err != nil {
			return Snapshot{}, false, err
		}
		snapshot, err := mutate()
		return snapshot, true, err
	}
}

func (m *Manager) SetPaused(ctx context.Context, agentID string, paused bool) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	reason := leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED
	if paused {
		reason = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL
	}
	c.mu.Lock()
	if err := m.store.checkFailoverMutationAdmission(ctx, agentID); err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	var snapshot Snapshot
	var err error
	if !paused && c.restart.manual() {
		c.mu.Unlock()
		return Snapshot{}, ErrPlannedRestart
	}
	if !paused && c.restart == nil {
		snapshot, err = m.store.resumeWithNoRestart(ctx, agentID)
	} else {
		snapshot, err = m.store.SetPaused(ctx, agentID, paused, reason)
	}
	if err == nil {
		m.enqueueSnapshotLocked(c, snapshot)
	}
	m.unlockAndPublish(c)
	if err == nil && !paused {
		m.scheduleDrain(agentID)
	}
	return snapshot, err
}

func (m *Manager) RefreshSnapshot(ctx context.Context, agentID string) (Snapshot, error) {
	return m.mutateLocked(agentID, alwaysChanged(func() (Snapshot, error) {
		return m.store.RefreshSnapshot(ctx, agentID)
	}))
}

func (m *Manager) Pause(ctx context.Context, agentID string, reason leapmuxv1.AgentInputQueuePauseReason) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	return m.mutateLocked(agentID, alwaysChanged(func() (Snapshot, error) {
		return m.store.Pause(ctx, agentID, reason)
	}))
}

// PauseForArchive stops automatic dispatch before an archived agent process
// stops. It preserves a pause that another cause created.
func (m *Manager) PauseForArchive(ctx context.Context, agentID string) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	return m.mutateLocked(agentID, func() (Snapshot, bool, error) {
		return m.store.PauseForArchive(ctx, agentID)
	})
}

// ResumeAfterArchive resumes only a pause that PauseForArchive created.
func (m *Manager) ResumeAfterArchive(ctx context.Context, agentID string) (Snapshot, error) {
	return m.mutateAndDrain(agentID, func() (Snapshot, bool, error) {
		return m.store.ResumeAfterArchive(ctx, agentID)
	})
}

// TurnEnded and TurnStarted reconcile the queue against the turn state that the
// agent's provider publishes. The provider owns the flag and its optional
// steering classification. Its own SendInput refuses input from the same flag.
// The queue follows that state instead of keeping a second answer.
//
// Both are idempotent, because a provider republishes the unchanged value
// freely. A call that moves nothing broadcasts nothing.
func (m *Manager) TurnEnded(ctx context.Context, agentID string) (Snapshot, error) {
	c := m.coordinator(agentID)
	return m.mutateAndDrain(agentID, func() (Snapshot, bool, error) {
		return m.store.TurnEnded(ctx, agentID, c.steerPolicy.RowAtEcho && !c.steerPolicy.SurvivesTurnEnd)
	})
}

// TurnAbandoned clears a turn that no dispatch owns. A process boundary calls
// it: a process that starts or exits runs no turn, and a turn the agent process
// reported has no other end once that process is gone. See
// Store.AbandonUnownedTurn for why a turn a dispatch owns is left alone.
func (m *Manager) TurnAbandoned(ctx context.Context, agentID string) (Snapshot, error) {
	return m.mutateAndDrain(agentID, func() (Snapshot, bool, error) {
		return m.store.AbandonUnownedTurn(ctx, agentID)
	})
}

func (m *Manager) TurnStarted(ctx context.Context, agentID string, steerable bool) (Snapshot, error) {
	return m.mutateAndDrain(agentID, func() (Snapshot, bool, error) {
		return m.store.TurnStarted(ctx, agentID, steerable)
	})
}

// BackgroundWorkChanged refreshes queued metadata and drains once active
// background work finishes and unblocks automatic dispatch.
func (m *Manager) BackgroundWorkChanged(ctx context.Context, agentID string) (Snapshot, error) {
	return m.mutateAndDrain(agentID, func() (Snapshot, bool, error) {
		return m.store.RefreshForBackgroundWork(ctx, agentID)
	})
}

// BackgroundWorkChangedTree reconciles every agent in rootAgentID's tree that
// currently holds queued input. ListQueuedAgentIDsInTree runs outside any
// coordinator lock so lock order stays acyclic.
func (m *Manager) BackgroundWorkChangedTree(ctx context.Context, rootAgentID string) error {
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	agentIDs, err := m.store.ListQueuedAgentIDsInTree(ctx, rootAgentID)
	if err != nil {
		return err
	}
	var errs error
	for _, agentID := range agentIDs {
		if _, err := m.BackgroundWorkChanged(ctx, agentID); err != nil && !errors.Is(err, ErrManagerStopped) {
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

func (m *Manager) Retry(ctx context.Context, agentID, inputID string, confirmUncertain bool) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	check := func() error {
		if c.restart != nil {
			return ErrPlannedRestart
		}
		if c.retired || c.forkReaders != 0 {
			return ErrConflict
		}
		return m.store.checkFailoverMutationAdmission(ctx, agentID)
	}
	c.mu.Lock()
	if err := check(); err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	before, err := m.store.Snapshot(ctx, agentID)
	c.mu.Unlock()
	if err != nil {
		return Snapshot{}, err
	}
	// The provider can reenter the queue. The revision makes its unlocked
	// observation valid only for the same queue state.
	if m.dispatcher == nil || m.dispatcher.LoginRecoveryRequired(agentID) {
		return Snapshot{}, ErrConflict
	}
	c.mu.Lock()
	if err := check(); err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	c.dispatches.Add()
	defer c.dispatches.Done()
	snapshot, err := m.store.retryAtRevision(ctx, agentID, inputID, confirmUncertain, &before.Revision)
	if err != nil {
		m.unlockAndPublish(c)
		return Snapshot{}, err
	}
	m.enqueueSnapshotLocked(c, snapshot)
	prepared, snapshot, err := m.store.PrepareRetry(ctx, agentID)
	if err != nil || prepared == nil {
		m.unlockAndPublish(c)
		if err == nil {
			m.drainIfReleased(agentID, snapshot)
		}
		return snapshot, err
	}
	m.enqueueSnapshotLocked(c, snapshot)
	// The store reserved the item as DISPATCHING, so no other caller can take
	// it. Release the lock for the provider call: it can stop and relaunch the
	// agent process, and the exit goroutine that a stop wakes needs this same
	// lock to pause the queue.
	m.unlockAndPublish(c)
	ready, result, dispatchErr := m.executeDispatch(ctx, *prepared)
	c.mu.Lock()
	if dispatchErr != nil {
		snapshot, storeErr := m.recordDispatchFailure(c, ctx, ready, dispatchErr)
		m.unlockAndPublish(c)
		if storeErr != nil {
			return snapshot, storeErr
		}
		// A busy refusal returns the item to an OPEN queue, and the turn that
		// refused it delivers it. A turn that ended inside the provider call
		// leaves no later edge, so only this drain moves the item.
		m.drainIfReleased(agentID, snapshot)
		return snapshot, nil
	}
	snapshot, _, err = m.acceptDispatch(c, ctx, ready, result)
	if err != nil {
		m.unlockAndPublish(c)
		return Snapshot{}, err
	}
	m.unlockAndPublish(c)
	// Retry lifted the delivery pause, so the items behind the retried head
	// must dispatch too. Without this the queue stalls with no visible reason.
	m.scheduleDrain(agentID)
	return snapshot, nil
}

// executeDispatch runs optional two-phase context replacement and post-clear
// slot reservation before calling Dispatcher.Dispatch. The caller must NOT hold
// c.mu while calling executeDispatch.
func (m *Manager) executeDispatch(ctx context.Context, prepared PreparedDispatch) (PreparedDispatch, DispatchResult, error) {
	if prepared.NeedsContextPreparation {
		if err := m.dispatcher.PrepareContext(prepared.Item); err != nil {
			return prepared, DispatchResult{}, err
		}
		reserved, err := m.store.ReservePrepared(ctx, prepared)
		if err != nil {
			return prepared, DispatchResult{}, &DeliveryError{
				Err:         err,
				Outcome:     DispatchNotReady,
				PauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT,
			}
		}
		prepared = reserved
	}
	result, err := m.dispatcher.Dispatch(prepared.Item)
	return prepared, result, err
}

// finishPreparedBypassLocked dispatches an already-prepared background-work
// bypass item via Dispatcher.Dispatch, records its outcome, releases c.mu,
// publishes queued snapshots, and schedules the follow-up drain. The caller
// must hold c.mu on entry; c.mu is released on every return path, and the
// provider call runs outside it.
func (m *Manager) finishPreparedBypassLocked(
	c *coordinator,
	ctx context.Context,
	agentID string,
	prepared PreparedDispatch,
	snapshot Snapshot,
) (Snapshot, error) {
	m.enqueueSnapshotLocked(c, snapshot)
	m.unlockAndPublish(c)

	ready, result, dispatchErr := m.executeDispatch(ctx, prepared)

	c.mu.Lock()
	var finished Snapshot
	var err error
	if dispatchErr != nil {
		finished, err = m.recordDispatchFailure(c, ctx, ready, dispatchErr)
	} else {
		finished, _, err = m.acceptDispatch(c, ctx, ready, result)
	}
	m.unlockAndPublish(c)
	if err == nil {
		m.drainIfReleased(agentID, finished)
	}
	return finished, err
}

func (c *coordinator) manualRestartActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restart.manual()
}

// Steer prepares output ordering, delivers one input, and applies the provider's echo policy.
func (m *Manager) Steer(ctx context.Context, agentID, inputID string) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	if c.manualRestartActive() {
		return Snapshot{}, ErrPlannedRestart
	}
	supported := m.dispatcher != nil && m.dispatcher.SupportsSteering(agentID)
	c.mu.Lock()
	if err := m.store.checkFailoverMutationAdmission(ctx, agentID); err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	if c.restart.manual() {
		c.mu.Unlock()
		return Snapshot{}, ErrPlannedRestart
	}
	if !supported {
		c.mu.Unlock()
		return Snapshot{}, ErrSteeringUnsupported
	}
	if c.retired || c.forkReaders != 0 {
		c.mu.Unlock()
		return Snapshot{}, ErrConflict
	}
	c.dispatches.Add()
	c.mu.Unlock()
	defer c.dispatches.Done()
	policy, err := m.dispatcher.SteerPolicy(agentID)
	if err != nil {
		return Snapshot{}, err
	}
	c.mu.Lock()
	peek, err := m.store.Snapshot(ctx, agentID)
	if err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	if peek.ActiveTurn {
		// PrepareSteer may flush output sinks that re-enter Manager, so keep
		// c.mu unlocked across it.
		c.mu.Unlock()
		m.dispatcher.PrepareSteer(agentID)
		c.mu.Lock()
	}
	return m.steerLocked(c, ctx, agentID, inputID, policy)
}

// steerLocked steers inputID into the running turn with the provider's steer
// policy: it reserves the input, hands it to the provider outside c.mu, and
// records the outcome. Steer and Advance share it. The caller holds c.mu,
// which steerLocked releases on every return path.
func (m *Manager) steerLocked(c *coordinator, ctx context.Context, agentID, inputID string, policy agent.SteerPolicy) (Snapshot, error) {
	if c.forkReaders != 0 {
		m.unlockAndPublish(c)
		return Snapshot{}, ErrConflict
	}
	if c.restart.manual() {
		m.unlockAndPublish(c)
		return Snapshot{}, ErrPlannedRestart
	}
	// An exit can settle a reserved echo as uncertain before Steer runs.
	if admission, ok := m.dispatcher.(ChildSteerAdmission); ok && policy.RowAtEcho {
		if err := admission.CheckChildSteer(agentID); err != nil {
			m.unlockAndPublish(c)
			return Snapshot{}, err
		}
	}
	prepared, snapshot, err := m.store.PrepareSteer(ctx, agentID, inputID, policy.RowAtEcho)
	if err != nil {
		m.unlockAndPublish(c)
		return Snapshot{}, err
	}
	if prepared == nil {
		// prepare states every steering refusal as an error, so this guard
		// only keeps a nil dispatch out of the provider call.
		m.unlockAndPublish(c)
		return snapshot, ErrSteeringState
	}
	if !prepared.Steering {
		return m.finishPreparedBypassLocked(c, ctx, agentID, *prepared, snapshot)
	}
	c.steerPolicy = policy
	var echo *pendingEchoSteer
	if policy.RowAtEcho {
		echo = &pendingEchoSteer{inputID: inputID}
		c.echoSteer = echo
	}
	m.enqueueSnapshotLocked(c, snapshot)
	m.unlockAndPublish(c)

	result, steerErr := m.dispatcher.Steer(prepared.Item)
	c.mu.Lock()
	finished, outcome, postDrain, retErr := m.finishSteerLocked(c, ctx, *prepared, result, steerErr, echo, policy)
	if retErr == nil && outcome == steerTurnEnded && !finished.ActiveTurn && finished.ActiveBackgroundWork {
		bypassPrepared, bypassSnap, bypassErr := m.store.prepareBypass(ctx, agentID, inputID, dispatchBypassSteer)
		if bypassErr == nil {
			return m.finishPreparedBypassLocked(c, ctx, agentID, *bypassPrepared, bypassSnap)
		}
		if !errors.Is(bypassErr, ErrSteeringState) {
			m.unlockAndPublish(c)
			return Snapshot{}, bypassErr
		}
	}
	m.unlockAndPublish(c)
	if retErr == nil || errors.Is(retErr, ErrSteeringUnsupported) {
		m.runSteerPostDrain(agentID, finished, postDrain)
	}
	return finished, retErr
}

type steerOutcome uint8

const (
	steerAccepted steerOutcome = iota
	steerTurnEnded
	steerFailed
)

type steerPostDrain uint8

const (
	steerDrainNone steerPostDrain = iota
	steerDrainIfIdle
	steerDrainAlways
)

// finishSteer records the result for manual and automatic steering. echo and
// policy are the in-flight steer's echo tracker and the provider policy that
// Steer read, or nil and the zero value when the provider writes its row at
// once.
func (m *Manager) finishSteer(c *coordinator, ctx context.Context, prepared PreparedDispatch, result DispatchResult, err error, echo *pendingEchoSteer, policy agent.SteerPolicy) (Snapshot, error) {
	c.mu.Lock()
	snapshot, _, postDrain, retErr := m.finishSteerLocked(c, ctx, prepared, result, err, echo, policy)
	m.unlockAndPublish(c)
	if retErr == nil || errors.Is(retErr, ErrSteeringUnsupported) {
		m.runSteerPostDrain(prepared.Item.AgentID, snapshot, postDrain)
	}
	return snapshot, retErr
}

func (m *Manager) runSteerPostDrain(agentID string, snapshot Snapshot, postDrain steerPostDrain) {
	switch postDrain {
	case steerDrainNone:
	case steerDrainAlways:
		m.drainIfReleased(agentID, snapshot)
	case steerDrainIfIdle:
		if !snapshot.ActiveTurn {
			m.drainIfReleased(agentID, snapshot)
		}
	}
}

// finishSteerLocked stores the steer result under c.mu without releasing it,
// so Advance can decide whether to resume in the same lock hold.
func (m *Manager) finishSteerLocked(c *coordinator, ctx context.Context, prepared PreparedDispatch, result DispatchResult, err error, echo *pendingEchoSteer, policy agent.SteerPolicy) (Snapshot, steerOutcome, steerPostDrain, error) {
	agentID, inputID := prepared.Item.AgentID, prepared.Item.ID
	if c.echoSteer == echo {
		c.echoSteer = nil
	}
	if echo != nil && (echo.outcome == agent.SteerOutcomeEchoed || echo.outcome == agent.SteerOutcomeUncertain) {
		if err != nil {
			m.enqueueLogLocked(c, slog.LevelWarn, "provider reported an error after the steer outcome", "agent_id", agentID, "error", err)
		}
		snapshot, snapshotErr := m.store.Snapshot(ctx, agentID)
		outcome := steerAccepted
		if echo.outcome == agent.SteerOutcomeUncertain {
			outcome = steerFailed
		}
		return snapshot, outcome, steerDrainNone, snapshotErr
	}
	if echo != nil && echo.outcome == agent.SteerOutcomeDropped {
		err = ErrTurnEnded
	}
	if errors.Is(err, ErrSteeringUnsupported) {
		snapshot, storeErr := m.store.RequeuePrepared(ctx, agentID, inputID)
		if storeErr != nil {
			return Snapshot{}, steerFailed, steerDrainNone, storeErr
		}
		m.enqueueSnapshotLocked(c, snapshot)
		// The refusal keeps the provider's reason, which the reader reads.
		return snapshot, steerFailed, steerDrainIfIdle, err
	}
	turnEnded := errors.Is(err, ErrTurnEnded)
	if err != nil && !turnEnded {
		snapshot, storeErr := m.recordDispatchFailure(c, ctx, prepared, err)
		if storeErr != nil {
			return snapshot, steerFailed, steerDrainNone, storeErr
		}
		return snapshot, steerFailed, steerDrainIfIdle, nil
	}
	rowAtEchoSteer := policy.RowAtEcho && !controlReplyKind(prepared.Item.Kind) && !result.NativeReceipt.CompletedWithoutTurn
	hasNativeReceipt := result.NativeReceipt.SessionID != "" || result.NativeReceipt.InputID != "" || result.NativeReceipt.TurnID != ""
	if !turnEnded && rowAtEchoSteer && hasNativeReceipt {
		snapshot, storeErr := m.recordDispatchFailure(c, ctx, prepared, &DeliveryError{
			Outcome: DispatchUncertain,
			Err:     fmt.Errorf("RowAtEcho steer returned a synchronous native input receipt"),
		})
		if storeErr != nil {
			return snapshot, steerFailed, steerDrainNone, storeErr
		}
		return snapshot, steerFailed, steerDrainIfIdle, nil
	}
	// For non-RowAtEcho providers, a native receipt or synchronous command
	// completion confirms acceptance even if the target turn ended while
	// dispatch waited. Sending that input again would duplicate it.
	confirmedAdmission := !rowAtEchoSteer && ((result.NativeReceipt.SessionID != "" && result.NativeReceipt.InputID != "") || result.NativeReceipt.CompletedWithoutTurn)
	if !turnEnded && !policy.SurvivesTurnEnd && !confirmedAdmission {
		current, storeErr := m.store.Snapshot(ctx, agentID)
		if storeErr != nil {
			return Snapshot{}, steerFailed, steerDrainNone, storeErr
		}
		turnEnded = !current.ActiveTurn
	}
	if turnEnded {
		snapshot, storeErr := m.store.RequeuePrepared(ctx, agentID, inputID)
		if storeErr != nil {
			return Snapshot{}, steerFailed, steerDrainNone, storeErr
		}
		m.enqueueSnapshotLocked(c, snapshot)
		return snapshot, steerTurnEnded, steerDrainIfIdle, nil
	}
	result.StartsTurn = true
	result.Steering = true
	var snapshot Snapshot
	var persisted bool
	// A control reply's row is LeapMux's own record, accepted at the steer:
	// a provider may repeat a steered answer at its own echo long after the
	// model call that holds it, and the answer's row must not wait for that.
	if rowAtEchoSteer {
		snapshot, persisted, err = m.holdForEcho(c, ctx, prepared)
	} else {
		snapshot, persisted, err = m.acceptDispatch(c, ctx, prepared, result)
	}
	if err != nil {
		return Snapshot{}, steerFailed, steerDrainNone, err
	}
	outcome := steerAccepted
	if !persisted {
		outcome = steerFailed
	}
	return snapshot, outcome, steerDrainAlways, nil
}

// AcceptEchoedSteers commits the oldest echoed inputs and publishes their rows in order.
func (m *Manager) AcceptEchoedSteers(ctx context.Context, agentID string, count int) (Snapshot, error) {
	if count <= 0 {
		return m.Snapshot(ctx, agentID)
	}
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	inFlightID := ""
	if c.echoSteer != nil && c.echoSteer.outcome == agent.SteerOutcomePending {
		inFlightID = c.echoSteer.inputID
	}
	rows, inFlight, snapshot, err := m.store.AcceptEchoedSteers(ctx, agentID, count, inFlightID)
	if err == nil {
		if inFlight {
			c.echoSteer.outcome = agent.SteerOutcomeEchoed
		}
		if len(rows) > 0 {
			for index := range rows {
				rows[index].Content = slices.Clone(rows[index].Content)
			}
			m.enqueuePublicationLocked(c, queuePublication{snapshot: cloneQueueSnapshot(snapshot), accepted: rows})
		}
		if len(rows) < count {
			m.enqueueLogLocked(c, slog.LevelWarn, "steer echo count exceeds pending inputs", "agent_id", agentID, "reported", count, "accepted", len(rows))
		}
	}
	m.unlockAndPublish(c)
	if err == nil {
		m.drainIfReleased(agentID, snapshot)
	}
	return snapshot, err
}

// RequeueDroppedSteers returns dropped inputs to the queue without a transcript row.
func (m *Manager) RequeueDroppedSteers(ctx context.Context, agentID string, count int) (Snapshot, error) {
	if count <= 0 {
		return m.Snapshot(ctx, agentID)
	}
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	snapshot, requeued, err := m.store.RequeueUnechoedSteers(ctx, agentID, count)
	if err == nil {
		if requeued > 0 {
			m.enqueueSnapshotLocked(c, snapshot)
		}
		// A drop can precede the provider reply. Keep it until Steer can requeue that dispatch.
		if requeued < count && c.echoSteer != nil && c.echoSteer.outcome == agent.SteerOutcomePending {
			c.echoSteer.outcome = agent.SteerOutcomeDropped
			requeued++
		}
		if requeued < count {
			m.enqueueLogLocked(c, slog.LevelWarn, "steer drop count exceeds pending inputs", "agent_id", agentID, "reported", count, "requeued", requeued)
		}
	}
	m.unlockAndPublish(c)
	if err == nil {
		m.drainIfReleased(agentID, snapshot)
	}
	return snapshot, err
}

// ResolveUnechoedSteers pauses unproved deliveries. A negative count selects all pending inputs at process exit.
func (m *Manager) ResolveUnechoedSteers(ctx context.Context, agentID string, count int) (Snapshot, error) {
	if count == 0 {
		return m.Snapshot(ctx, agentID)
	}
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	inFlightID := ""
	if c.echoSteer != nil && c.echoSteer.outcome == agent.SteerOutcomePending {
		inFlightID = c.echoSteer.inputID
	}
	snapshot, resolved, inFlight, err := m.store.ResolveUnechoedSteers(ctx, agentID, count, inFlightID)
	if err == nil {
		if inFlight {
			c.echoSteer.outcome = agent.SteerOutcomeUncertain
		}
		if resolved > 0 {
			m.enqueueSnapshotLocked(c, snapshot)
		}
		if count > resolved {
			m.enqueueLogLocked(c, slog.LevelWarn, "uncertain steer count exceeds pending inputs", "agent_id", agentID, "reported", count, "resolved", resolved)
		}
	}
	m.unlockAndPublish(c)
	return snapshot, err
}

// holdForEcho keeps the accepted input or records uncertain delivery if that write fails.
// The Boolean reports whether the input stayed held for echo (false on FailDispatch fallback).
// The caller holds c.mu.
func (m *Manager) holdForEcho(c *coordinator, ctx context.Context, prepared PreparedDispatch) (Snapshot, bool, error) {
	snapshot, err := m.store.HoldForEcho(ctx, prepared)
	if err != nil {
		uncertain := fmt.Errorf("provider accepted the steer but echo tracking failed: %w", err)
		var failErr error
		snapshot, failErr = m.store.FailDispatch(ctx, prepared.Item.AgentID, prepared.Item.ID, uncertain, true)
		if failErr != nil {
			return Snapshot{}, false, errors.Join(err, failErr)
		}
		m.enqueueSnapshotLocked(c, snapshot)
		return snapshot, false, nil
	}
	m.enqueueSnapshotLocked(c, snapshot)
	return snapshot, true, nil
}

// PreemptResult holds the queue after a preemption and whether the provider
// accepted an interrupt request. A preemption that waits for a compaction
// requests none, and its item carries PreemptsAfterCompaction.
type PreemptResult struct {
	Snapshot
	InterruptRequested bool
}

// Preempt interrupts the agent's active turn so the specified queued item is
// sent as the next ordinary dispatch. While a compaction runs, it interrupts
// nothing and waits for the end of the compaction (see preemption.go).
//
// Nothing is delivered here -- the item stays queued, and the drain that the
// provider's turn-end publish triggers is what sends it. That drain is also why
// the item is only validated, never reserved: a reserved head is invisible to
// PrepareDispatch, and a cancel whose turn-end lands before a requeue would
// strand it.
func (m *Manager) Preempt(ctx context.Context, agentID, inputID string) (PreemptResult, error) {
	if !m.beginActivity() {
		return PreemptResult{}, ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	if c.manualRestartActive() {
		return PreemptResult{}, ErrPlannedRestart
	}
	supported := m.dispatcher != nil && m.dispatcher.SupportsPreemption(agentID)
	c.mu.Lock()
	if err := m.store.checkFailoverMutationAdmission(ctx, agentID); err != nil {
		c.mu.Unlock()
		return PreemptResult{}, err
	}
	if c.restart.manual() {
		c.mu.Unlock()
		return PreemptResult{}, ErrPlannedRestart
	}
	if !supported {
		c.mu.Unlock()
		return PreemptResult{}, ErrPreemptionUnsupported
	}
	if c.retired || c.forkReaders != 0 {
		c.mu.Unlock()
		return PreemptResult{}, ErrConflict
	}
	c.dispatches.Add()
	defer c.dispatches.Done()
	return m.preemptLocked(c, ctx, agentID, inputID)
}

// preemptLocked atomically validates the preemption of inputID, and then does
// one of three things: it dispatches inputID directly (when only background
// work holds the queue), it leaves the preemption to wait (while a compaction
// runs), or it interrupts the active turn. The caller must hold c.mu on entry;
// c.mu is released on every return path.
func (m *Manager) preemptLocked(c *coordinator, ctx context.Context, agentID, inputID string) (PreemptResult, error) {
	prepared, snapshot, err := m.store.PreparePreempt(ctx, agentID, inputID, m.dispatcher.CompactionRuns(agentID))
	if err != nil {
		m.unlockAndPublish(c)
		return PreemptResult{Snapshot: snapshot}, err
	}
	if prepared != nil {
		snapshot, err = m.finishPreparedBypassLocked(c, ctx, agentID, *prepared, snapshot)
		return PreemptResult{Snapshot: snapshot}, err
	}
	if snapshot.preemptionWaits() {
		m.enqueueSnapshotLocked(c, snapshot)
		m.unlockAndPublish(c)
		return PreemptResult{Snapshot: snapshot}, nil
	}
	// Whatever the interrupt did, the queue's own drain owns the delivery: an
	// interrupt that already ended the turn is caught by the drain below, and one
	// still settling is reported by the provider's turn-end publish.
	snapshot, interrupted, err := m.interruptForPreemptionLocked(c, ctx, agentID, inputID, snapshot, false)
	resume := c.takeHeldDrain()
	m.unlockAndPublish(c)
	if resume {
		m.scheduleDrain(agentID)
	} else {
		m.drainIfReleased(agentID, snapshot)
	}
	return PreemptResult{Snapshot: snapshot, InterruptRequested: interrupted}, err
}

func hasDispatchingItem(snapshot Snapshot) bool {
	for i := range snapshot.Items {
		if snapshot.Items[i].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING {
			return true
		}
	}
	return false
}

// steerTarget returns the index of the row that an advance steers, or -1.
func steerTarget(snapshot Snapshot, supportsSteer, recoveryRequired bool) int {
	if !supportsSteer {
		return -1
	}
	return advanceTarget(snapshot, recoveryRequired, func(item SnapshotItem) bool { return item.CanSteer })
}

// preemptTarget returns the index of the row that an advance preempts for, or
// -1. While a preemption waits for a compaction, the advance has nothing to do:
// the waiting row offers no Preempt, and a preemption for the next row would
// take the place that the user gave to the waiting one.
func preemptTarget(snapshot Snapshot, supportsPreempt, recoveryRequired bool) int {
	if !supportsPreempt || snapshot.preemptionWaits() {
		return -1
	}
	return advanceTarget(snapshot, recoveryRequired, func(item SnapshotItem) bool { return item.CanPreempt })
}

// advanceTarget returns the first row that offers the action, or -1. While
// login recovery blocks the queue, only a question answer may go first.
//
// The browser's queueAdvanceAction finds the same first row, and it does not
// call Advance when the drain dispatches that row now. So the keyboard chord
// never acts on a row other than the one the browser chose.
func advanceTarget(snapshot Snapshot, recoveryRequired bool, offered func(SnapshotItem) bool) int {
	return slices.IndexFunc(snapshot.Items, func(item SnapshotItem) bool {
		return offered(item) &&
			(!recoveryRequired || item.Kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER)
	})
}

// Advance performs one keyboard advance step against the agent's input queue.
//
// A steer and a preemption never go through a pause, so the step resumes a
// paused queue first, and then acts on the first row that offers Steer or
// Preempt (see advanceTarget), which the store moves to the head first:
//   - Resume a paused queue, unless login recovery holds it: then return the
//     current snapshot, so that the client can open the approval dialog.
//   - Steer the first row that offers Steer.
//   - Otherwise, when the agent cannot steer at this moment, preempt for the
//     first row that offers Preempt, as Preempt does. For an agent that can
//     steer, the step never interrupts a turn: the user asks for that with a
//     Preempt of its own.
//
// A crash or a failed delivery during the steer pauses the queue again by its
// own path, so the resume never relaunches a process that just failed.
//
// hasRecovery reads whether the agent currently carries a login-recovery
// proposal. Advance calls it outside c.mu so lock ordering stays acyclic.
func (m *Manager) Advance(ctx context.Context, agentID string, hasRecovery func(string) bool) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()

	c := m.coordinator(agentID)
	c.mu.Lock()
	if err := m.store.checkFailoverMutationAdmission(ctx, agentID); err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	if c.retired || c.restart.manual() || c.advancing || c.forkReaders != 0 {
		snapshot, err := m.store.Snapshot(ctx, agentID)
		c.applyForkHold(snapshot)
		c.mu.Unlock()
		return snapshot, err
	}
	c.advancing = true
	c.dispatches.Add()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.advancing = false
		c.mu.Unlock()
		c.dispatches.Done()
	}()

	return m.advanceClaimed(ctx, agentID, c, hasRecovery)
}

// resumeBeforeAdvance resumes a paused queue before an advance steers or
// preempts, because neither goes through a pause. It leaves alone a queue that
// login recovery, a planned restart, or the end of an Automation run holds, and a
// queue whose dispatch is in flight, where the advance does nothing at all. It
// reports whether it resumed.
func (m *Manager) resumeBeforeAdvance(ctx context.Context, agentID string, c *coordinator, recoveryRequired bool) (bool, error) {
	if recoveryRequired {
		return false, nil
	}
	c.mu.Lock()
	if c.retired || c.restart != nil {
		c.mu.Unlock()
		return false, nil
	}
	snapshot, err := m.store.Snapshot(ctx, agentID)
	if err != nil || !snapshot.Paused || hasDispatchingItem(snapshot) ||
		snapshot.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY ||
		snapshot.PauseReason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED {
		c.mu.Unlock()
		return false, err
	}
	resumed, err := m.store.resumeWithNoRestart(ctx, agentID)
	if err != nil {
		m.unlockAndPublish(c)
		return false, err
	}
	m.enqueueSnapshotLocked(c, resumed)
	m.unlockAndPublish(c)
	return true, nil
}

func (m *Manager) advanceClaimed(ctx context.Context, agentID string, c *coordinator, hasRecovery func(string) bool) (Snapshot, error) {
	supportsSteer := m.dispatcher != nil && m.dispatcher.SupportsSteering(agentID)
	supportsPreempt := !supportsSteer && m.dispatcher != nil && m.dispatcher.SupportsPreemption(agentID)
	recoveryAtStart := hasRecovery != nil && hasRecovery(agentID)
	var steerPolicy agent.SteerPolicy
	if supportsSteer {
		var err error
		if steerPolicy, err = m.dispatcher.SteerPolicy(agentID); err != nil {
			return Snapshot{}, err
		}
	}
	resumed, err := m.resumeBeforeAdvance(ctx, agentID, c, recoveryAtStart)
	if err != nil {
		return Snapshot{}, err
	}
	if resumed {
		// The resume released the queue. Its drain runs after the advance's own
		// step, outside c.mu, so that the step acts on the queue it read.
		defer m.scheduleDrain(agentID)
	}
	if supportsSteer {
		c.mu.Lock()
		skipPeek := c.retired || c.restart != nil
		var peek Snapshot
		if !skipPeek {
			peek, err = m.store.Snapshot(ctx, agentID)
		}
		c.mu.Unlock()
		if err != nil {
			return Snapshot{}, err
		}
		if !skipPeek && !hasDispatchingItem(peek) && peek.ActiveTurn && steerTarget(peek, supportsSteer, recoveryAtStart) >= 0 {
			// PrepareSteer may flush output sinks that re-enter Manager, so
			// c.mu stays unlocked across it.
			m.dispatcher.PrepareSteer(agentID)
			recoveryAtStart = hasRecovery != nil && hasRecovery(agentID)
		}
	}

	c.mu.Lock()
	snapshot, err := m.store.Snapshot(ctx, agentID)
	if err != nil {
		c.mu.Unlock()
		return Snapshot{}, err
	}
	m.rearmMaturityLocked(c, snapshot)
	if c.retired || c.restart != nil || hasDispatchingItem(snapshot) {
		c.mu.Unlock()
		return snapshot, nil
	}
	if target := steerTarget(snapshot, supportsSteer, recoveryAtStart); target >= 0 {
		return m.steerLocked(c, ctx, agentID, snapshot.Items[target].ID, steerPolicy)
	}
	if target := preemptTarget(snapshot, supportsPreempt, recoveryAtStart); target >= 0 {
		result, err := m.preemptLocked(c, ctx, agentID, snapshot.Items[target].ID)
		return result.Snapshot, err
	}
	c.mu.Unlock()
	return snapshot, nil
}

// BeginPlannedRestart pauses automatic dispatch before a provider replacement.
// The pause carries pauseOwnerPlannedRestart, so Retry and Steer refuse to
// write into the stopping process and Finish resumes only its own pause.
//
// This guard holds NO lock across the restart. It held one before, and that
// deadlocked the Worker whenever the old process crashed during the stop: the
// exit goroutine calls Pause, Pause took the guard's lock, and the stop waits
// for that same exit goroutine.
func (m *Manager) BeginPlannedRestart(ctx context.Context, agentID string) (*PlannedRestart, error) {
	r := &PlannedRestart{}
	guard, err := m.beginRestart(ctx, agentID, restartPlanned, func() (Snapshot, bool, error) {
		snapshot, resume, err := m.store.pauseForPlannedRestart(ctx, agentID)
		r.resumeQueue = resume
		return snapshot, resume, err
	})
	if err != nil {
		return nil, err
	}
	r.restartGuard = guard
	return r, nil
}

// BeginInputRecovery keeps recovery's pause authority until the replacement
// prepares. A crash or a user pause takes that authority before finalization.
func (m *Manager) BeginInputRecovery(ctx context.Context, agentID string) (*InputRecoveryRestart, error) {
	return m.beginRecovery(ctx, agentID, restartRecovery)
}

type restartKind uint8

const (
	restartPlanned restartKind = iota
	restartRecovery
	restartManual
	restartLateChild
)

func (m *Manager) BeginLateChildRestart(ctx context.Context, agentID string) (*InputRecoveryRestart, error) {
	return m.beginRecovery(ctx, agentID, restartLateChild)
}

// The guard prevents new dispatches before we sample the counter.
func (r *InputRecoveryRestart) WaitForRestartDispatch(ctx context.Context) error {
	select {
	case <-r.coordinator.dispatches.DoneChan():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (kind restartKind) manual() bool { return kind == restartManual || kind == restartLateChild }

func (m *Manager) BeginManualRestart(ctx context.Context, agentID string) (*InputRecoveryRestart, error) {
	return m.beginRecovery(ctx, agentID, restartManual)
}

func (m *Manager) beginRecovery(ctx context.Context, agentID string, kind restartKind) (*InputRecoveryRestart, error) {
	reason := leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY
	if kind.manual() {
		reason = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
	}
	r := &InputRecoveryRestart{}
	guard, err := m.beginRestart(ctx, agentID, kind, func() (Snapshot, bool, error) {
		snapshot, previous, err := m.store.pauseForInputRecovery(ctx, agentID, reason)
		r.previous = previous
		return snapshot, true, err
	})
	if err != nil {
		return nil, err
	}
	r.restartGuard = guard
	return r, nil
}

func (m *Manager) beginRestart(ctx context.Context, agentID string, kind restartKind, pause func() (Snapshot, bool, error)) (*restartGuard, error) {
	if !m.beginActivity() {
		return nil, ErrManagerStopped
	}
	c := m.coordinator(agentID)
	c.mu.Lock()
	var refusal error
	switch {
	case c.forkReaders != 0:
		refusal = ErrConflict
	case c.restart != nil:
		refusal = ErrPlannedRestart
	case kind == restartLateChild && c.retired:
		refusal = ErrConflict
	case kind == restartManual:
		if c.retired || c.advancing || c.preempting != 0 {
			refusal = ErrConflict
			break
		}
		snapshot, err := m.store.restartState(ctx, agentID)
		if err != nil {
			refusal = err
		} else if snapshot.Dispatching {
			refusal = ErrConflict
		}
	}
	if refusal == nil {
		refusal = m.store.checkFailoverMutationAdmission(ctx, agentID)
	}
	if refusal != nil {
		c.mu.Unlock()
		m.endActivity()
		return nil, refusal
	}
	snapshot, changed, err := pause()
	if err != nil {
		m.unlockAndPublish(c)
		m.endActivity()
		return nil, err
	}
	guard := &restartGuard{manager: m, coordinator: c, agentID: agentID, kind: kind}
	c.restart = guard
	if changed {
		m.enqueueSnapshotLocked(c, snapshot)
	}
	m.unlockAndPublish(c)
	return guard, nil
}

// Finish clears an old turn that cannot send another end signal. A process
// replacement or an already observed native turn end makes oldTurnEnded true.
// A successful replacement restores only this guard's temporary pause.
func (r *PlannedRestart) Finish(ctx context.Context, oldTurnEnded, restartSucceeded bool) error {
	if r == nil {
		return nil
	}
	return r.finish(func() (Snapshot, bool, error) {
		resumeQueue := r.resumeQueue && (!oldTurnEnded || restartSucceeded)
		return r.manager.store.finishPlannedRestart(ctx, r.agentID, oldTurnEnded, resumeQueue)
	})
}

// FinishInputRecovery preserves current turn state and releases only the
// recovery's own pause. An unspecified failure reason means success.
func (r *InputRecoveryRestart) FinishInputRecovery(ctx context.Context, oldProcessEnded bool, failureReason leapmuxv1.AgentInputQueuePauseReason) error {
	if r == nil {
		return nil
	}
	return r.finish(func() (Snapshot, bool, error) {
		return r.manager.store.finishInputRecovery(ctx, r.agentID, r.previous, oldProcessEnded, failureReason)
	})
}

func (r *restartGuard) finish(mutate func() (Snapshot, bool, error)) error {
	var snapshot Snapshot
	var shouldDrain, finished bool
	r.once.Do(func() {
		r.coordinator.mu.Lock()
		r.coordinator.restart = nil
		// A failed transaction can leave the durable marker behind. The guard
		// still ended; explicit resume or a new recovery can repair that marker.
		var changed bool
		var err error
		snapshot, changed, err = mutate()
		if err == nil && changed {
			r.manager.enqueueSnapshotLocked(r.coordinator, snapshot)
		}
		shouldDrain = err == nil && changed
		r.coordinator.mu.Unlock()
		r.err = err
		finished = true
	})
	if finished {
		defer r.manager.endActivity()
	}
	r.manager.drainPublications(r.coordinator)
	if shouldDrain {
		r.manager.drainIfReleased(r.agentID, snapshot)
	}
	return r.err
}

func (m *Manager) Recover(ctx context.Context, admit func(context.Context, string) (bool, error)) error {
	if err := m.RecoverState(ctx, nil); err != nil {
		return err
	}
	return m.DrainRecovered(ctx, admit)
}

// RetireAgent ends the queue's work for an agent that closed. It cancels the
// agent's pending automatic retries, stops its maturity timer, and refuses
// every later arm and drain, so a scheduled item of a closed agent never
// matures into a dispatch that fails and pauses the queue.
//
// Call it after closed_at is stamped. The scheduler refuses a closed agent
// from that commit on, so no retry can appear after this cancellation, and
// one that a late provider report created before it is removed here.
//
// Retirement is permanent. A closed agent ID never takes input again,
// because reopening a tab creates a new agent with a copy of the transcript.
func (m *Manager) RetireAgent(ctx context.Context, agentID string) error {
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(agentID)
	c.mu.Lock()
	c.retired = true
	c.unsentChild = nil
	stopMaturityLocked(c)
	snapshot, changed, err := m.store.cancelAutoRetries(ctx, agentID, autoRetryKinds...)
	m.store.ClearEphemeralState(agentID)
	if err == nil && changed {
		m.enqueueSnapshotLocked(c, snapshot)
	}
	m.unlockAndPublish(c)
	return err
}

// WaitForRetiredDispatch joins input dispatch admitted before RetireAgent.
// It includes effects that publish after the coordinator releases its lock.
func (m *Manager) WaitForRetiredDispatch(ctx context.Context, agentID string) error {
	c := m.coordinator(agentID)
	select {
	case <-c.dispatches.DoneChan():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RecoverState reconciles interrupted persisted state without dispatching
// queued input. Bootstrap uses it before the Worker receives its owner and
// supplies beforeRecover to sweep active background tasks inside the same
// SQLite write transaction.
func (m *Manager) RecoverState(ctx context.Context, beforeRecover func(context.Context, *sql.Tx) error) error {
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	snapshots, err := m.store.Recover(ctx, beforeRecover)
	if err != nil {
		return err
	}
	// Install every hold before any timer or observer can start a drain.
	// Release lifecycleMu before taking a coordinator lock.
	m.lifecycleMu.Lock()
	if !m.stopped {
		for _, snapshot := range snapshots {
			if !snapshot.Paused {
				m.recovered[snapshot.AgentID] = struct{}{}
			}
		}
	}
	m.lifecycleMu.Unlock()
	for i := range snapshots {
		c := m.coordinator(snapshots[i].AgentID)
		c.mu.Lock()
		m.enqueueSnapshotLocked(c, snapshots[i])
		m.unlockAndPublish(c)
	}
	return nil
}

// DrainRecovered starts each recovered, unpaused queue once bootstrap confirms
// that the Hub still owns its agent tab and supplies the Worker owner.
func (m *Manager) DrainRecovered(ctx context.Context, admit func(context.Context, string) (bool, error)) error {
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	m.lifecycleMu.Lock()
	agentIDs := make([]string, 0, len(m.recovered))
	for agentID := range m.recovered {
		agentIDs = append(agentIDs, agentID)
	}
	m.lifecycleMu.Unlock()
	var drainErr error
	for _, agentID := range agentIDs {
		allowed, err := admit(ctx, agentID)
		if err != nil {
			drainErr = errors.Join(drainErr, fmt.Errorf("check recovered queue %s: %w", agentID, err))
			continue
		}
		if !allowed {
			continue
		}
		c := m.coordinator(agentID)
		c.mu.Lock()
		snapshot, err := m.store.Snapshot(ctx, agentID)
		if err == nil {
			m.lifecycleMu.Lock()
			delete(m.recovered, agentID)
			m.lifecycleMu.Unlock()
			m.rearmMaturityLocked(c, snapshot)
		}
		c.mu.Unlock()
		if err != nil {
			drainErr = errors.Join(drainErr, fmt.Errorf("read recovered queue %s: %w", agentID, err))
			continue
		}
		if !snapshot.Paused && len(snapshot.Items) > 0 {
			m.scheduleDrain(agentID)
		}
	}
	return drainErr
}

// NotifyDependencyReady checks queued input after an external dependency becomes ready.
// Normal pause and delivery checks still apply.
func (m *Manager) NotifyDependencyReady(agentID string) {
	m.scheduleDrain(agentID)
}

// NotifyInputReady checks the original source before scheduling a queue pass.
// It changes no native turn or provisional input reservation.
func (m *Manager) NotifyInputReady(agentID string, admission agent.InputReadinessAdmission) {
	if admission != nil {
		m.scheduleDrainFrom(agentID, admission)
	}
}

// scheduleDrain starts the agent's drain loop, or records a request for the
// loop that already runs. It is the one admission point of every automatic
// dispatch, so it holds the two refusals that no source of drains may bypass:
// a recovered queue waits for DrainRecovered, which confirms the Worker owner
// and the Hub's tab, and a retired (closed) agent takes no input at all.
func (m *Manager) scheduleDrain(agentID string) {
	m.scheduleDrainFrom(agentID, nil)
}

func (m *Manager) scheduleDrainFrom(agentID string, admission agent.InputReadinessAdmission) {
	if !m.beginDrainActivity(agentID) {
		return
	}
	var lease agent.InputReadinessLease
	if admission != nil {
		lease = admission.Acquire()
		if lease == nil {
			m.endActivity()
			return
		}
		defer func() {
			if lease != nil {
				lease.Release()
			}
		}()
	}
	c := m.coordinator(agentID)
	c.mu.Lock()
	if c.retired || c.restart.manual() {
		c.mu.Unlock()
		m.endActivity()
		return
	}
	// The running loop takes the request, also while a hold applies: it records
	// the request for the end of the hold.
	if c.draining {
		c.drainAgain = true
		c.mu.Unlock()
		m.endActivity()
		return
	}
	if c.drainHeld() {
		c.drainPending = true
		c.mu.Unlock()
		m.endActivity()
		return
	}
	c.draining = true
	c.dispatches.Add()
	c.mu.Unlock()
	if lease != nil {
		lease.Release()
		lease = nil
	}
	go func() {
		defer m.endActivity()
		defer c.dispatches.Done()
		m.drain(agentID, c)
	}()
}

// drain delivers queued input until the queue empties or a turn starts.
//
// The coordinator lock covers the store calls only. It is NEVER held across
// dispatcher.Dispatch, and that rule is load-bearing three times over. Dispatch
// stops and relaunches the agent process for a clear or a plan execution, and
// the exit goroutine that a stop wakes calls Pause, which takes this same lock:
// holding it deadlocks the Worker. Dispatch also waits for the provider to
// acknowledge the turn, and the provider's reader goroutine reports that turn
// through TurnStarted, which takes this lock too. And every queue RPC, down to
// a plain list, waits behind it.
//
// Releasing the lock is safe because the store already reserved the item:
// PrepareDispatch commits state = DISPATCHING with active_turn = 1, and Accept
// re-checks both before it writes the transcript, so no concurrent caller can
// take or deliver the same item twice.
func (m *Manager) drain(agentID string, c *coordinator) {
	for {
		c.mu.Lock()
		if m.isStopped() || c.drainHeld() {
			c.drainPending = c.drainPending || c.drainHeld()
			c.draining = false
			c.drainAgain = false
			m.unlockAndPublish(c)
			return
		}
		// The read below answers every drain request made so far, so a request
		// recorded before it is spent. Only one that arrives during the provider
		// call carries news that this loop still misses.
		c.drainAgain = false
		policy, policyErr := m.dispatcher.SteerPolicy(agentID)
		if policyErr != nil {
			m.enqueueFailureLocked(c, "read the agent input queue steering policy", "agent_id", agentID, "error", policyErr)
			c.draining = false
			m.unlockAndPublish(c)
			return
		}
		// The steer-row policy decides the reservation: a question answer that
		// the active turn steers holds its row for the provider's echo, exactly
		// as a manual steer does.
		prepared, snapshot, err := m.store.PrepareDispatch(context.Background(), agentID, policy.RowAtEcho)
		if err != nil {
			m.enqueueFailureLocked(c, "agent input queue prepare failed", "agent_id", agentID, "error", err)
			c.draining = false
			m.unlockAndPublish(c)
			return
		}
		if prepared == nil && m.interruptAfterCompactionLocked(c, context.Background(), agentID, snapshot) {
			// A turn that ended during the interrupt asked for this loop again. One
			// that still ends asks for the next loop.
			if m.stopRoundAndPublish(c) {
				return
			}
			continue
		}
		if prepared == nil {
			// The refused head leaves the durable order unchanged, but the
			// read is still an arm point, because time moved since the last.
			m.rearmMaturityLocked(c, snapshot)
			c.draining = false
			m.unlockAndPublish(c)
			return
		}
		m.enqueueSnapshotLocked(c, snapshot)
		m.unlockAndPublish(c)

		if prepared.Steering {
			// Mirror Steer: the provider policy owns the row timing, and the
			// echo tracker is what a later report resolves.
			m.dispatcher.PrepareSteer(agentID)
			c.mu.Lock()
			c.steerPolicy = policy
			var echo *pendingEchoSteer
			if policy.RowAtEcho {
				echo = &pendingEchoSteer{inputID: prepared.Item.ID}
				c.echoSteer = echo
			}
			c.mu.Unlock()
			var result DispatchResult
			steerErr := ErrSteeringUnsupported
			if m.dispatcher.SupportsSteering(agentID) {
				result, steerErr = m.dispatcher.Steer(prepared.Item)
			}
			_, finishErr := m.finishSteer(c, context.Background(), *prepared, result, steerErr, echo, policy)
			c.mu.Lock()
			if finishErr != nil && !errors.Is(finishErr, ErrSteeringUnsupported) {
				m.enqueueFailureLocked(c, "agent input queue steering persistence failed", "agent_id", agentID, "error", finishErr)
			}
			if m.stopRoundAndPublish(c) {
				return
			}
			continue
		}

		ready, result, dispatchErr := m.executeDispatch(context.Background(), *prepared)

		c.mu.Lock()
		if dispatchErr != nil {
			snapshot, storeErr := m.recordDispatchFailure(c, context.Background(), ready, dispatchErr)
			if storeErr != nil {
				m.enqueueFailureLocked(c, "agent input queue failure persistence failed", "agent_id", agentID, "input_id", ready.Item.ID, "error", storeErr)
			} else if snapshot.SteersAnswerAutomatically {
				// A busy ordinary dispatch can reveal a turn that accepts this answer.
				c.drainAgain = true
			}
			if m.stopRoundAndPublish(c) {
				return
			}
			continue
		}
		snapshot, persisted, err := m.acceptDispatch(c, context.Background(), ready, result)
		if err != nil {
			m.enqueueFailureLocked(c, "agent input queue acceptance persistence failed", "agent_id", agentID, "input_id", ready.Item.ID, "error", err)
			if m.stopRoundAndPublish(c) {
				return
			}
			continue
		}
		// The COMMITTED state decides, not the dispatch's own report. A turn
		// that ended while the provider call ran cleared the flag, and the
		// scheduleDrain it fired found this loop still marked draining and did
		// nothing -- so reading result.StartsTurn here left the queue holding
		// the rest of its items with no turn to wait for.
		if !persisted || !canDrainAutomatically(snapshot) {
			if m.stopRoundAndPublish(c) {
				return
			}
			continue
		}
		m.unlockAndPublish(c)
	}
}

func (m *Manager) acceptDispatch(c *coordinator, ctx context.Context, prepared PreparedDispatch, result DispatchResult) (Snapshot, bool, error) {
	transcript, snapshot, err := m.store.Accept(ctx, prepared, result)
	if err == nil {
		transcript.Content = slices.Clone(transcript.Content)
		transcript.SupplementalContent = slices.Clone(transcript.SupplementalContent)
		m.enqueuePublicationLocked(c, queuePublication{snapshot: cloneQueueSnapshot(snapshot),
			accepted: []AcceptedTranscript{transcript}, afterAccept: result.AfterAccept})
		return snapshot, true, nil
	}
	uncertainErr := fmt.Errorf("provider accepted input but transcript persistence failed: %w", err)
	snapshot, failErr := m.store.FailDispatch(ctx, prepared.Item.AgentID, prepared.Item.ID, uncertainErr, true)
	if failErr != nil {
		return Snapshot{}, false, errors.Join(err, failErr)
	}
	m.enqueueSnapshotLocked(c, snapshot)
	return snapshot, false, nil
}

// recordDispatchFailure stores the outcome of a dispatch that the provider
// refused. DispatchOutcome distinguishes delivery failures, busy turns, pending
// admission and unavailable processes. Each outcome has its own store operation.
func (m *Manager) recordDispatchFailure(c *coordinator, ctx context.Context, prepared PreparedDispatch, dispatchErr error) (Snapshot, error) {
	item := prepared.Item
	outcome := dispatchOutcome(dispatchErr)
	var record func() (Snapshot, error)
	switch outcome {
	case DispatchPending:
		record = func() (Snapshot, error) {
			return m.store.RequeuePending(ctx, item.AgentID, item.ID)
		}
	case DispatchBusy:
		activeTurnSteerable := false
		if deliveryErr, ok := errors.AsType[*DeliveryError](dispatchErr); ok {
			activeTurnSteerable = deliveryErr.ActiveTurnSteerable
		}
		record = func() (Snapshot, error) {
			return m.store.RequeueBusy(ctx, item.AgentID, item.ID, activeTurnSteerable)
		}
	case DispatchNotReady:
		// The pause carries the caller's own reason, because the reader reads it.
		// A provider that is not ready yet means AGENT_STOPPED; a failed read of
		// the worker's own store does not.
		reason := leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
		var notReady *DeliveryError
		if errors.As(dispatchErr, &notReady) && notReady.PauseReason != leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED {
			reason = notReady.PauseReason
		}
		record = func() (Snapshot, error) {
			return m.store.RequeueAndPause(ctx, item.AgentID, item.ID, dispatchErr, reason)
		}
	case DispatchUncertain:
		record = func() (Snapshot, error) {
			return m.store.FailDispatch(ctx, item.AgentID, item.ID, dispatchErr, true)
		}
	case DispatchFailed:
		record = func() (Snapshot, error) {
			return m.store.FailDispatch(ctx, item.AgentID, item.ID, dispatchErr, false)
		}
	}
	snapshot, err := record()
	if err != nil {
		if !c.retired && outcome == DispatchPending && errors.Is(dispatchErr, ErrChildRestartPending) && (prepared.ReservedSeq > 0 || item.SteerAttemptID != "") {
			c.unsentChild = &unsentChildReservation{inputID: item.ID, version: item.Version, seq: prepared.ReservedSeq, attempt: item.SteerAttemptID}
		}
		return Snapshot{}, err
	}
	m.enqueueSnapshotLocked(c, snapshot)
	return snapshot, nil
}

// SettleUnsentChild completes only a failed requeue of a local refusal.
// An unknown native outcome must stay in the ordinary recovery path.
func (m *Manager) SettleUnsentChild(ctx context.Context, agentID string) error {
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	c := m.existingCoordinator(agentID)
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.retired || c.unsentChild == nil {
		c.unsentChild = nil
		c.mu.Unlock()
		return nil
	}
	snapshot, changed, err := m.store.settleUnsentChild(ctx, agentID, *c.unsentChild)
	if err == nil {
		c.unsentChild = nil
		if changed {
			m.enqueueSnapshotLocked(c, snapshot)
		}
	}
	m.unlockAndPublish(c)
	return err
}

// AdmitFailover excludes dispatch and restart while the Worker records ownership
// of the source. The durable failover record protects the queue after admission.
func (m *Manager) AdmitFailover(ctx context.Context, sourceID string, claim func() error) error {
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	c := m.coordinator(sourceID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.retired || c.restart != nil || c.forkReaders != 0 || c.advancing || c.preempting != 0 {
		return ErrConflict
	}
	select {
	case <-c.dispatches.DoneChan():
	default:
		return ErrConflict
	}
	state, err := m.store.restartState(ctx, sourceID)
	if err != nil {
		return err
	}
	if state.Dispatching {
		return ErrConflict
	}
	return claim()
}

// MigrateQueueForFailover commits the queue with the caller's other attempt
// updates while both coordinator locks exclude dispatch.
func (m *Manager) MigrateQueueForFailover(ctx context.Context, sourceID, successorID string, finish func(*sql.Tx, FailoverQueueTransfer) error) error {
	if sourceID == successorID {
		return ErrInvalidInput
	}
	if !m.beginActivity() {
		return ErrManagerStopped
	}
	defer m.endActivity()
	firstID, secondID := sourceID, successorID
	if firstID > secondID {
		firstID, secondID = secondID, firstID
	}
	first, second := m.coordinator(firstID), m.coordinator(secondID)
	first.mu.Lock()
	defer first.mu.Unlock()
	second.mu.Lock()
	defer second.mu.Unlock()
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	transfer, err := m.store.MigrateQueueForFailover(ctx, tx, sourceID, successorID)
	if err != nil {
		return err
	}
	if err := finish(tx, transfer); err != nil {
		return err
	}
	return tx.Commit()
}
