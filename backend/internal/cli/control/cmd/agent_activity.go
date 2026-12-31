package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
)

// activityEventKind is what one activityEvent reports.
type activityEventKind int

const (
	// activityLevel is the published state that the Worker reported during
	// stream bootstrap: a state that the agent held at that moment.
	activityLevel activityEventKind = iota + 1
	// activityChange is a change of the published state.
	activityChange
	// activityTurnEnd is the end of one of the agent's turns. A provider can
	// end a turn without a change of the published state.
	activityTurnEnd
	// activityStatusChange is a change of the status of the agent's process.
	activityStatusChange
	// activityInputChanged wakes a read of input status without carrying its content.
	activityInputChanged
	// activityRequests carries a live snapshot of requests ready for an answer.
	activityRequests
	activityReplaced
	// activityClosed reports that the Worker holds no open agent with the id.
	activityClosed
	// activityFailed ends the feed, because it cannot observe the agents.
	activityFailed
)

// activityEvent is one observation of an activity feed.
type activityEvent struct {
	kind          activityEventKind
	agentID       string
	replacementID string
	// state is the published activity of an activityLevel or an
	// activityChange.
	state leapmuxv1.AgentActivityState
	// requests accompanies the initial activity level and live request updates.
	requests waitRequests
	// err is the cause of an activityFailed.
	err error
}

// activityFeedSource is what an activity feed reads from one Worker.
type activityFeedSource struct {
	// openTransport opens a WatchWorkerPrivateEvents transport to the Worker.
	// The function that it returns releases the transport.
	openTransport func(ctx context.Context) (streamevents.PrivateTransport, func(), error)
	// includeRequests subscribes to controls on the same stream as activity.
	includeRequests   bool
	lookupReplacement func(context.Context, string) (string, error)
	// reportReplacementOnly lets a reply wait inspect the previous attempt's
	// receipt before deciding whether to subscribe to the successor.
	reportReplacementOnly bool
	// clock supplies the backoff and bootstrap timeout timers.
	clock quartz.Clock
}

// openFilteredPrivateTransport opens a WatchWorkerPrivateEvents transport to
// workerID over either the local control IPC socket or a Hub E2EE channel.
// The returned cleanup closes an opened E2EE channel and is a no-op for local IPC.
func openFilteredPrivateTransport(ctx context.Context, p control.Peer, workerID string) (streamevents.PrivateTransport, func(), error) {
	switch c := p.(type) {
	case *control.WorkerIPCClient:
		ipc, err := c.ControlIPCStreamService()
		if err != nil {
			return nil, nil, err
		}
		return streamevents.NewLocalIPCTransport(ipc, workerID, slog.Default()), func() {}, nil
	case *control.HubClient:
		openCtx, cancelOpen := rpcDeadline(ctx)
		ch, err := openHubE2EEChannel(openCtx, context.WithoutCancel(ctx), c, workerID)
		cancelOpen()
		if err != nil {
			return nil, nil, err
		}
		return streamevents.NewChannelTransport(ch, slog.Default()), func() { ch.Close() }, nil
	default:
		return nil, nil, fmt.Errorf("unsupported control peer %T", p)
	}
}

// workerActivitySource reads the activity of agents on workerID through c.
func workerActivitySource(c control.Peer, workerID string) activityFeedSource {
	return activityFeedSource{
		openTransport: func(ctx context.Context) (streamevents.PrivateTransport, func(), error) {
			return openFilteredPrivateTransport(ctx, c, workerID)
		},
		clock: quartz.NewReal(),
	}
}

// The backoff between two subscriptions of an activity feed. It matches the
// reconnect backoff of `agent messages --follow`.
const (
	activityReconnectInitial = 250 * time.Millisecond
	activityReconnectMax     = 8 * time.Second
	activityBootstrapTimeout = defaultInnerRPCTimeout
)

// The timers of an activity feed, by their tags for a test clock.
const (
	activityReconnectTimerTag = "activity-feed-reconnect"
	activityBootstrapTimerTag = "activity-feed-bootstrap"
)

var errActivityTargetChanged = errors.New("the watched attempt was replaced")

// errActivityBootstrapTimeout is returned when a WatchWorkerPrivateEvents
// session does not deliver WorkerBootstrapComplete within activityBootstrapTimeout.
var errActivityBootstrapTimeout = cli.Newf(cli.CodeUnavailable, "the Worker did not finish the activity bootstrap within %s", activityBootstrapTimeout)

// startActivityFeed watches the published activity of agentIDs on one Worker
// until ctx ends or the returned stop function is called, and sends what it
// observes to out. The returned stop function cancels the feed's internal
// context and waits for all feed goroutines to finish. Calling stop multiple
// times is safe.
//
// Each subscription opens a filtered WatchWorkerPrivateEvents stream for
// the selected agents and optionally their controls. The Worker replays an
// authoritative AgentStateLevel for every open target agent followed by
// WorkerBootstrapComplete; any target absent before WorkerBootstrapComplete
// is reported as activityClosed.
//
// A stream that ends subscribes again after a capped backoff, and the
// bootstrap of the new subscription covers any changes that the gap lost.
// When the first subscription fails, or when the Worker refuses the stream
// permanently (such as PermissionDenied), the feed sends activityFailed and ends.
func startActivityFeed(ctx context.Context, source activityFeedSource, agentIDs []string, out chan<- activityEvent) func() {
	feedCtx, feedCancel := context.WithCancel(ctx)
	watched := make(map[string]bool, len(agentIDs))
	for _, id := range agentIDs {
		watched[id] = true
	}
	f := &activityFeed{
		source:   source,
		agentIDs: append([]string(nil), agentIDs...),
		watched:  watched,
		out:      out,
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		f.connect(feedCtx)
	})
	return func() {
		feedCancel()
		wg.Wait()
	}
}

// activityFeed is the state of one startActivityFeed.
type activityFeed struct {
	source   activityFeedSource
	agentIDs []string
	watched  map[string]bool
	out      chan<- activityEvent
}

// trackedAgentState holds the last observed AgentStateLevel fields for one agent
// within a single stream session so unchanged metadata updates do not emit
// duplicate activity or status notifications.
type trackedAgentState struct {
	status    leapmuxv1.AgentStatus
	activity  leapmuxv1.AgentActivityState
	settleSeq uint64
}

// send delivers ev to the consumer. It returns false when ctx ended first.
func (f *activityFeed) send(ctx context.Context, ev activityEvent) bool {
	select {
	case f.out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// connect keeps one subscription open until ctx ends.
func (f *activityFeed) connect(ctx context.Context) {
	if len(f.agentIDs) == 0 {
		return
	}
	backoff := newReconnectBackoff(activityReconnectInitial, activityReconnectMax)
	clock := f.source.clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	// subscribed turns true once a subscription received WorkerBootstrapComplete.
	// From then on a failed or timed-out subscription is a gap that the next
	// one covers, unless the Worker refused the stream permanently.
	var subscribed atomic.Bool
	for {
		var delivered atomic.Bool
		err := f.subscribeOnce(ctx, clock, &delivered, func() { subscribed.Store(true) })
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errActivityTargetChanged) {
			continue
		}
		if (err != nil && !subscribed.Load()) || refusedForGood(err) {
			f.send(ctx, activityEvent{kind: activityFailed, err: err})
			return
		}
		timer := clock.NewTimer(backoff.afterSession(delivered.Load()), activityReconnectTimerTag)
		select {
		case <-ctx.Done():
			timer.Stop(activityReconnectTimerTag)
			return
		case <-timer.C:
		}
	}
}

// subscribeOnce opens one filtered WatchWorkerPrivateEvents stream and returns
// when its stream ends or when WorkerBootstrapComplete does not arrive within
// activityBootstrapTimeout. onSubscribed runs once bootstrap completes.
// delivered records whether the session completed bootstrap or delivered live
// events.
func (f *activityFeed) subscribeOnce(ctx context.Context, clock quartz.Clock, delivered *atomic.Bool, onSubscribed func()) error {
	transport, release, err := f.source.openTransport(ctx)
	if err != nil {
		return err
	}
	defer release()

	sessionCtx, sessionCancel := context.WithCancel(ctx)
	defer sessionCancel()

	booted := make(chan struct{})
	var (
		bootstrapped bool
		bootRequests = make(map[string]waitRequests)
		tracked      = make(map[string]trackedAgentState, len(f.agentIDs))
	)
	emit := func(ev activityEvent) bool {
		return f.send(sessionCtx, ev)
	}

	redirect := make(chan activityEvent, len(f.agentIDs))
	replaced := make(map[string]bool)
	reportReplacement := func(id, successor string) {
		if replaced[id] {
			return
		}
		replaced[id] = true
		ev := activityEvent{kind: activityReplaced, agentID: id, replacementID: successor}
		if f.source.reportReplacementOnly {
			emit(ev)
			return
		}
		select {
		case redirect <- ev:
		case <-sessionCtx.Done():
		}
	}
	reportClosed := func(id, successor string) bool {
		if replaced[id] {
			return sessionCtx.Err() == nil
		}
		if successor == "" && f.source.lookupReplacement != nil {
			var err error
			successor, err = f.source.lookupReplacement(sessionCtx, id)
			if err != nil {
				if sessionCtx.Err() != nil {
					return false
				}
				return emit(activityEvent{kind: activityFailed, err: err})
			}
		}
		if successor != "" && successor != id {
			reportReplacement(id, successor)
			return sessionCtx.Err() == nil
		}
		return emit(activityEvent{kind: activityClosed, agentID: id})
	}

	inputChanged := func(id string) {
		// The initial level already triggers a queue read. An earlier signal
		// could apply the new queue to stale activity from before reconnect.
		if bootstrapped && f.watched[id] {
			delivered.Store(true)
			emit(activityEvent{kind: activityInputChanged, agentID: id})
		}
	}

	filter := streamevents.PrivateStreamFilter{
		Domains:  []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS},
		AgentIDs: f.agentIDs,
	}
	if f.source.includeRequests {
		filter.Domains = append(filter.Domains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	}
	stream, err := streamevents.OpenWorkerPrivateStream(sessionCtx, transport, filter, streamevents.PrivateStreamHandlers{
		OnStateUpdate: func(_ uint64, _ uint64, update *leapmuxv1.WorkerStateUpdate) {
			if update == nil {
				return
			}
			switch u := update.GetUpdate().(type) {
			case *leapmuxv1.WorkerStateUpdate_AgentControls:
				id := u.AgentControls.GetAgentId()
				if !f.source.includeRequests || !f.watched[id] {
					return
				}
				requests := readyWaitRequests(u.AgentControls.GetRequests())
				if !bootstrapped {
					// The Worker can send either domain first. Deliver both
					// together so an idle level cannot hide a ready question.
					bootRequests[id] = requests
					return
				}
				delivered.Store(true)
				if len(requests) > 0 {
					emit(activityEvent{kind: activityRequests, agentID: id, requests: requests})
				}
			case *leapmuxv1.WorkerStateUpdate_AgentState:
				level := u.AgentState
				id := level.GetAgentId()
				if !f.watched[id] || replaced[id] {
					return
				}
				if successor := level.GetReplacedByAgentId(); successor != "" && successor != id {
					reportReplacement(id, successor)
					return
				}
				next := trackedAgentState{
					status:    level.GetStatus(),
					activity:  level.GetPublishedActivityState(),
					settleSeq: level.GetSettleSeq(),
				}
				prev, ok := tracked[id]
				tracked[id] = next
				if !bootstrapped {
					return
				}
				delivered.Store(true)
				if !ok {
					emit(activityEvent{kind: activityChange, agentID: id, state: next.activity})
					return
				}
				if next.activity != prev.activity || next.settleSeq != prev.settleSeq {
					if !emit(activityEvent{kind: activityChange, agentID: id, state: next.activity}) {
						return
					}
				}
				if next.status != prev.status {
					emit(activityEvent{kind: activityStatusChange, agentID: id})
				}
			case *leapmuxv1.WorkerStateUpdate_AgentRemoved:
				id := u.AgentRemoved.GetAgentId()
				if !f.watched[id] {
					return
				}
				delete(tracked, id)
				if successor := u.AgentRemoved.GetReplacedByAgentId(); successor != "" && successor != id {
					reportReplacement(id, successor)
					return
				}
				if !bootstrapped {
					delete(bootRequests, id)
					return
				}
				delivered.Store(true)
				reportClosed(id, "")
			case *leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision:
				inputChanged(u.AgentInputQueueRevision.GetAgentId())
			case *leapmuxv1.WorkerStateUpdate_BootstrapComplete:
				if bootstrapped {
					return
				}
				bootstrapped = true
				delivered.Store(true)
				onSubscribed()
				close(booted)
				for _, id := range f.agentIDs {
					if st, ok := tracked[id]; ok {
						if !emit(activityEvent{kind: activityLevel, agentID: id, state: st.activity, requests: bootRequests[id]}) {
							return
						}
					} else if !reportClosed(id, "") {
						return
					}
				}
				bootRequests = nil
			}
		},
		OnCommand: func(_ uint64, _ uint64, cmd *leapmuxv1.WorkerLiveCommand) {
			if cmd == nil {
				return
			}
			switch c := cmd.GetCommand().(type) {
			case *leapmuxv1.WorkerLiveCommand_AgentTurnEnd:
				id := c.AgentTurnEnd.GetAgentId()
				if !f.watched[id] {
					return
				}
				if bootstrapped {
					delivered.Store(true)
				}
				emit(activityEvent{kind: activityTurnEnd, agentID: id})
			case *leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged:
				inputChanged(c.AgentInputReplyChanged.GetAgentId())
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
		bootTimer = clock.NewTimer(activityBootstrapTimeout, activityBootstrapTimerTag)
		defer func() {
			if bootTimer != nil {
				bootTimer.Stop(activityBootstrapTimerTag)
			}
		}()
		bootC = bootTimer.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case change := <-redirect:
			sessionCancel()
			stream.Cancel()
			<-stream.Done()
			delete(f.watched, change.agentID)
			if f.watched[change.replacementID] {
				f.agentIDs = slices.DeleteFunc(f.agentIDs, func(id string) bool { return id == change.agentID })
			} else {
				for i, id := range f.agentIDs {
					if id == change.agentID {
						f.agentIDs[i] = change.replacementID
						break
					}
				}
				f.watched[change.replacementID] = true
			}
			f.send(ctx, change)
			return errActivityTargetChanged
		case <-stream.Done():
			return inBandError(stream.EndErr())
		case <-booted:
			if bootTimer != nil {
				bootTimer.Stop(activityBootstrapTimerTag)
				bootTimer = nil
				bootC = nil
			}
			booted = nil
		case <-bootC:
			// Bootstrap completion that arrived concurrently with the timer wins.
			select {
			case <-booted:
				bootTimer = nil
				bootC = nil
				booted = nil
			default:
				return errActivityBootstrapTimeout
			}
		}
	}
}
