package cmd

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
)

const (
	controlsReconnectTimerTag = "request-watch-reconnect"
	controlsBootstrapTimerTag = "request-watch-bootstrap"
)

var (
	errControlsStreamEnded      = cli.Newf(cli.CodeUnavailable, "the Worker ended the control request stream")
	errControlsBootstrapTimeout = cli.Newf(cli.CodeUnavailable, "the Worker did not finish the control request bootstrap within %s", activityBootstrapTimeout)
)

type controlsStreamOutputKind int

const (
	controlsStreamState controlsStreamOutputKind = iota + 1
	controlsStreamDown
	controlsStreamRefused
)

type controlsStreamOutput struct {
	workerID string
	stream   *controlsStream
	kind     controlsStreamOutputKind
	state    *leapmuxv1.AgentControlsState
	err      error
}

// controlsStream keeps one filtered WatchWorkerPrivateEvents stream open for
// WORKER_STATE_DOMAIN_CONTROLS over a fixed set of agent IDs on one Worker.
type controlsStream struct {
	workerID      string
	agentIDs      []string
	openTransport func(ctx context.Context) (streamevents.PrivateTransport, func(), error)
	clock         quartz.Clock
	out           chan<- controlsStreamOutput
}

func (s *controlsStream) send(ctx context.Context, out controlsStreamOutput) bool {
	out.workerID = s.workerID
	out.stream = s
	select {
	case s.out <- out:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *controlsStream) run(ctx context.Context) {
	backoff := newReconnectBackoff(activityReconnectInitial, activityReconnectMax)
	clock := s.clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	for {
		var delivered atomic.Bool
		err := s.subscribeOnce(ctx, clock, &delivered)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errControlsStreamEnded
		}
		if refusedForGood(err) {
			s.send(ctx, controlsStreamOutput{kind: controlsStreamRefused, err: err})
			return
		}
		if !s.send(ctx, controlsStreamOutput{kind: controlsStreamDown, err: err}) {
			return
		}
		timer := clock.NewTimer(backoff.afterSession(delivered.Load()), controlsReconnectTimerTag)
		select {
		case <-ctx.Done():
			timer.Stop(controlsReconnectTimerTag)
			return
		case <-timer.C:
		}
	}
}

func (s *controlsStream) subscribeOnce(ctx context.Context, clock quartz.Clock, delivered *atomic.Bool) error {
	tr, release, err := s.openTransport(ctx)
	if err != nil {
		return err
	}
	defer release()

	sessionCtx, sessionCancel := context.WithCancel(ctx)
	defer sessionCancel()

	booted := make(chan struct{})
	var bootOnce sync.Once
	filter := streamevents.PrivateStreamFilter{
		Domains:  []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS},
		AgentIDs: s.agentIDs,
	}
	stream, err := streamevents.OpenWorkerPrivateStream(sessionCtx, tr, filter, streamevents.PrivateStreamHandlers{
		OnStateUpdate: func(_ uint64, _ uint64, update *leapmuxv1.WorkerStateUpdate) {
			if update == nil {
				return
			}
			switch u := update.GetUpdate().(type) {
			case *leapmuxv1.WorkerStateUpdate_AgentControls:
				if u.AgentControls == nil {
					return
				}
				delivered.Store(true)
				s.send(sessionCtx, controlsStreamOutput{
					kind:  controlsStreamState,
					state: u.AgentControls,
				})
			case *leapmuxv1.WorkerStateUpdate_BootstrapComplete:
				delivered.Store(true)
				bootOnce.Do(func() { close(booted) })
			}
		},
	})
	if err != nil {
		return err
	}
	defer func() {
		sessionCancel()
		stream.Cancel()
		<-stream.Done()
	}()

	var bootTimer *quartz.Timer
	var bootC <-chan time.Time
	select {
	case <-booted:
		booted = nil
	default:
		bootTimer = clock.NewTimer(activityBootstrapTimeout, controlsBootstrapTimerTag)
		defer func() {
			if bootTimer != nil {
				bootTimer.Stop(controlsBootstrapTimerTag)
			}
		}()
		bootC = bootTimer.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-stream.Done():
			return inBandError(stream.EndErr())
		case <-booted:
			if bootTimer != nil {
				bootTimer.Stop(controlsBootstrapTimerTag)
				bootTimer = nil
				bootC = nil
			}
			booted = nil
		case <-bootC:
			select {
			case <-booted:
				bootTimer = nil
				bootC = nil
				booted = nil
			default:
				return errControlsBootstrapTimeout
			}
		}
	}
}

// requestWatcher owns its state in the event loop. Discovery, truncated
// payload hydration reads, and alert sends report their results to the loop
// without holding it open.
type requestWatcher struct {
	peer          control.Peer
	coordinator   resolve.SelfInfo
	printer       *cli.Printer
	clock         quartz.Clock
	notify        bool
	openTransport func(ctx context.Context, workerID string) (streamevents.PrivateTransport, func(), error)

	ctx        context.Context
	wg         sync.WaitGroup
	controls   chan controlsStreamOutput
	results    chan func() error
	rpcSlots   chan struct{}
	alertSlots chan struct{}
	workers    map[string]*requestWatchWorker
	tabs       map[string]scopedTab
	seen       map[string]map[string]bool
	started    bool
}

type requestWatchWorker struct {
	id            string
	candidates    []string
	discovery     context.Context
	stopDiscovery context.CancelFunc
	children      map[string]*requestWatchChild
	watchedIDs    []string
	stream        *controlsStream
	stopStream    context.CancelFunc
}

type requestWatchChild struct {
	id       string
	revision uint64
	read     context.Context
	stopRead context.CancelFunc
}

func newRequestWatcher(peer control.Peer, coordinator resolve.SelfInfo, printer *cli.Printer, clock quartz.Clock, notify bool) *requestWatcher {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &requestWatcher{
		peer: peer, coordinator: coordinator, printer: printer, clock: clock, notify: notify,
		controls:   make(chan controlsStreamOutput, 64),
		results:    make(chan func() error),
		rpcSlots:   make(chan struct{}, detailFanoutLimit),
		alertSlots: make(chan struct{}, 1),
		workers:    make(map[string]*requestWatchWorker),
		seen:       make(map[string]map[string]bool),
	}
}

func (w *requestWatcher) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer w.wg.Wait()
	defer cancel()
	w.ctx = ctx
	layouts := make(chan map[string]scopedTab, 1)
	layoutDone := make(chan error, 1)
	layout := newEventStream(eventStreamConfig{
		clock: w.clock, hubSession: w.watchLayout(),
		observeTabs: func(ctx context.Context, tabs map[string]scopedTab) error {
			select {
			case layouts <- maps.Clone(tabs):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	w.wg.Go(func() { layoutDone <- layout.run(ctx) })

	for {
		var err error
		select {
		case <-ctx.Done():
			return nil
		case err = <-layoutDone:
			return err
		case tabs := <-layouts:
			err = w.applyLayout(tabs)
		case out := <-w.controls:
			err = w.onControls(out)
		case apply := <-w.results:
			err = w.applyResult(layouts, apply)
		}
		if errors.Is(err, errStreamDone) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// A Hub disconnect can recover while the coordinator's local IPC still
// authenticates. A closed or relaunched coordinator retires that credential.
func (w *requestWatcher) watchLayout() hubSessionFunc {
	stream := hubUserEvents(w.peer, nil)
	identity := targetListing(w.peer, resolveDeps(w.peer)).SelfIdentity
	return func(ctx context.Context, onEvent func(*leapmuxv1.WatchUserEvent) error) error {
		err := stream(ctx, onEvent)
		if ctx.Err() != nil || refusedForGood(err) {
			return err
		}
		identityCtx, cancel := rpcDeadline(ctx)
		defer cancel()
		_, identityErr := identity(identityCtx)
		if errors.Is(identityErr, fs.ErrNotExist) || connect.CodeOf(identityErr) == connect.CodeUnauthenticated ||
			connect.CodeOf(identityErr) == connect.CodePermissionDenied {
			return cli.Wrap(cli.CodeNotLoggedIn, identityErr, "the coordinator's control socket is unavailable")
		}
		return err
	}
}

// Apply already queued changes first. The result may describe a request
// that ended, or an interest that the layout or stream replaced.
func (w *requestWatcher) applyResult(layouts <-chan map[string]scopedTab, apply func() error) error {
	select {
	case tabs := <-layouts:
		if err := w.applyLayout(tabs); err != nil {
			return err
		}
	default:
	}
	for n := len(w.controls); n > 0; n-- {
		if err := w.onControls(<-w.controls); err != nil {
			return err
		}
	}
	return apply()
}

func (w *requestWatcher) applyLayout(tabs map[string]scopedTab) error {
	if _, ok := tabs[w.coordinator.TabID]; !ok {
		return errStreamDone
	}
	w.tabs = tabs
	for childID := range w.seen {
		if _, open := tabs[childID]; !open {
			delete(w.seen, childID)
		}
	}
	candidates := make(map[string][]string)
	for id, tab := range tabs {
		if id != w.coordinator.TabID && tab.Type == leapmuxv1.TabType_TAB_TYPE_AGENT && tab.WorkerID != "" {
			candidates[tab.WorkerID] = append(candidates[tab.WorkerID], id)
		}
	}
	for id, worker := range w.workers {
		if len(candidates[id]) == 0 {
			w.setCandidates(worker, nil)
			delete(w.workers, id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(candidates)) {
		worker := w.workers[id]
		if worker == nil {
			worker = &requestWatchWorker{id: id, children: make(map[string]*requestWatchChild)}
			w.workers[id] = worker
		}
		ids := candidates[id]
		slices.Sort(ids)
		w.setCandidates(worker, ids)
	}
	if w.started {
		return nil
	}
	w.started = true
	return w.emit(streamEvent{Kind: kindStreamReady, TabID: w.coordinator.TabID, Summary: "watching requests from tabs spawned by this agent"})
}

func (w *requestWatcher) setCandidates(worker *requestWatchWorker, ids []string) {
	if slices.Equal(worker.candidates, ids) {
		return
	}
	worker.candidates = ids
	if worker.stopDiscovery != nil {
		worker.stopDiscovery()
		worker.discovery, worker.stopDiscovery = nil, nil
	}
	for id, child := range worker.children {
		if _, present := slices.BinarySearch(ids, id); !present {
			child.cancelRead()
			delete(worker.children, id)
		}
	}
	w.updateInterest(worker)
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(w.ctx)
	worker.discovery, worker.stopDiscovery = ctx, cancel
	w.wg.Go(func() {
		defer cancel()
		var response leapmuxv1.ListAgentsResponse
		err := w.retry(ctx, w.rpcSlots, "discover children on Worker "+worker.id, func(ctx context.Context) error {
			response.Reset()
			return callInnerRPC(ctx, w.peer, worker.id, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
				&leapmuxv1.ListAgentsRequest{SpawnedByAgentIds: []string{w.coordinator.TabID}, LineageOnly: true}, &response)
		})
		w.submit(ctx, func() error {
			if worker.discovery != ctx {
				return nil
			}
			worker.stopDiscovery = nil
			if err != nil {
				return w.printer.Notice("discover children on Worker %s: %v", worker.id, err)
			}
			w.applyChildren(worker, response.GetAgents())
			return nil
		})
	})
}

func (w *requestWatcher) applyChildren(worker *requestWatchWorker, agents []*leapmuxv1.AgentInfo) {
	observed := make(map[string]bool)
	for _, agent := range agents {
		id := agent.GetId()
		if id == w.coordinator.TabID || agent.GetParentAgentId() != "" || agent.GetSpawnedByAgentId() != w.coordinator.TabID {
			continue
		}
		if _, present := slices.BinarySearch(worker.candidates, id); !present {
			continue
		}
		observed[id] = true
		if worker.children[id] == nil {
			worker.children[id] = &requestWatchChild{id: id}
		}
	}
	for id, child := range worker.children {
		if !observed[id] {
			child.cancelRead()
			delete(worker.children, id)
		}
	}
	w.updateInterest(worker)
}

func (w *requestWatcher) transportOpener(workerID string) func(context.Context) (streamevents.PrivateTransport, func(), error) {
	if w.openTransport != nil {
		return func(ctx context.Context) (streamevents.PrivateTransport, func(), error) {
			return w.openTransport(ctx, workerID)
		}
	}
	return func(ctx context.Context) (streamevents.PrivateTransport, func(), error) {
		return openFilteredPrivateTransport(ctx, w.peer, workerID)
	}
}

func (w *requestWatcher) stopWorkerStream(worker *requestWatchWorker) {
	if worker.stopStream != nil {
		worker.stopStream()
		worker.stopStream = nil
	}
	worker.stream = nil
	worker.watchedIDs = nil
}

func (w *requestWatcher) updateInterest(worker *requestWatchWorker) {
	if len(worker.children) == 0 {
		w.stopWorkerStream(worker)
		return
	}
	watchedIDs := slices.Sorted(maps.Keys(worker.children))
	if worker.stream != nil && slices.Equal(worker.watchedIDs, watchedIDs) {
		return
	}
	w.stopWorkerStream(worker)
	worker.watchedIDs = watchedIDs
	ctx, cancel := context.WithCancel(w.ctx)
	stream := &controlsStream{
		workerID:      worker.id,
		agentIDs:      watchedIDs,
		openTransport: w.transportOpener(worker.id),
		clock:         w.clock,
		out:           w.controls,
	}
	worker.stream = stream
	worker.stopStream = cancel
	w.wg.Go(func() { stream.run(ctx) })
}

func needsControlHydration(requests []*leapmuxv1.AgentControlRequest, seen map[string]bool) bool {
	for _, req := range requests {
		if !req.GetPayloadTruncated() {
			continue
		}
		handle := req.GetClaimToken()
		if handle == "" || (!seen[handle] && req.GetResponseState() == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY) {
			return true
		}
	}
	return false
}

func (w *requestWatcher) onControls(out controlsStreamOutput) error {
	worker := w.workers[out.workerID]
	if worker == nil || worker.stream != out.stream {
		return nil
	}
	switch out.kind {
	case controlsStreamState:
		state := out.state
		if state == nil {
			return nil
		}
		child := worker.children[state.GetAgentId()]
		if child == nil {
			return nil
		}
		if needsControlHydration(state.GetRequests(), w.seen[child.id]) {
			w.hydrateRequests(worker, child)
			return nil
		}
		child.revision++
		child.cancelRead()
		return w.reportRequests(child.id, state.GetRequests())
	case controlsStreamDown, controlsStreamRefused:
		for _, child := range worker.children {
			child.cancelRead()
		}
		return w.printer.Notice("request watch on Worker %s: %v", worker.id, out.err)
	}
	return nil
}

func (child *requestWatchChild) cancelRead() {
	if child.stopRead != nil {
		child.stopRead()
		child.read, child.stopRead = nil, nil
	}
}

// hydrateRequests falls back to unary ListControlRequests when an inline
// AgentControlsState carries a request whose raw payload exceeded the inline
// size cap (PayloadTruncated == true).
func (w *requestWatcher) hydrateRequests(worker *requestWatchWorker, child *requestWatchChild) {
	child.revision++
	if child.read != nil {
		return
	}
	ctx, cancel := context.WithCancel(w.ctx)
	child.read, child.stopRead = ctx, cancel
	revision := child.revision
	w.wg.Go(func() {
		defer cancel()
		var response leapmuxv1.ListControlRequestsResponse
		err := w.retry(ctx, w.rpcSlots, "read requests for agent "+child.id, func(ctx context.Context) error {
			response.Reset()
			return callInnerRPC(ctx, w.peer, worker.id, leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure,
				&leapmuxv1.ListControlRequestsRequest{AgentId: child.id}, &response)
		})
		w.submit(ctx, func() error {
			if child.read != ctx {
				return nil
			}
			child.read, child.stopRead = nil, nil
			if revision != child.revision {
				w.hydrateRequests(worker, child)
				return nil
			}
			if err != nil {
				return w.printer.Notice("read requests for agent %s: %v", child.id, err)
			}
			return w.reportRequests(child.id, response.GetRequests())
		})
	})
}

func (w *requestWatcher) reportRequests(childID string, requests []*leapmuxv1.AgentControlRequest) error {
	tab := w.tabs[childID]
	seen := w.seen[childID]
	for _, req := range requests {
		handle := req.GetClaimToken()
		if handle == "" || seen[handle] || req.GetResponseState() != leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY {
			continue
		}
		ev := agentRequestEventFields(tab, controlPromptKind(req.GetPrompt()), !req.GetNonBlocking(), "")
		ev.Request = handle
		if err := w.emit(ev); err != nil {
			return err
		}
		if seen == nil {
			seen = make(map[string]bool)
			w.seen[childID] = seen
		}
		seen[handle] = true
		if w.notify {
			w.wg.Go(func() {
				err := w.retry(w.ctx, w.alertSlots, "notify the coordinator", func(ctx context.Context) error {
					return enqueueRequestAlert(ctx, w.peer, w.coordinator, childID, handle)
				})
				if err != nil {
					w.submit(w.ctx, func() error { return w.printer.Notice("notify the coordinator: %v", err) })
				}
			})
		}
	}
	return nil
}

func (w *requestWatcher) emit(event streamEvent) error {
	event.Time = w.clock.Now().UTC()
	return w.printer.Event(event)
}

func (w *requestWatcher) submit(ctx context.Context, apply func() error) {
	select {
	case w.results <- apply:
	case <-ctx.Done():
	}
}

// retry allows a failed RPC to recover without polling a healthy source.
// Cancellation interrupts both the attempted call and its backoff.
func (w *requestWatcher) retry(ctx context.Context, slots chan struct{}, action string, call func(context.Context) error) error {
	backoff := newReconnectBackoff(activityReconnectInitial, activityReconnectMax)
	for first := true; ; first = false {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		callCtx, cancel := rpcDeadline(ctx)
		err := call(callCtx)
		cancel()
		<-slots
		var recorded *recordedQueuedInputFailure
		if err == nil || ctx.Err() != nil || refusedForGood(err) || errors.As(err, &recorded) {
			return err
		}
		if first {
			w.submit(ctx, func() error { return w.printer.Notice("%s: %v. Retrying.", action, err) })
		}
		timer := w.clock.NewTimer(backoff.afterSession(false), "request-watch-retry")
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop("request-watch-retry")
			return ctx.Err()
		}
	}
}
