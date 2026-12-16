package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/tunnel"
)

type watchRejectionDisposition uint8

const (
	watchRejectionRetry watchRejectionDisposition = iota
	watchRejectionNotFound
	watchRejectionFailed
)

func classifyWatchRejection(noun, id string, reason leapmuxv1.WatchRejectionReason) (watchRejectionDisposition, error) {
	switch reason {
	case leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED:
		return watchRejectionRetry, nil
	case leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND:
		return watchRejectionNotFound, nil
	case leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_FORBIDDEN:
		return watchRejectionFailed, cli.Newf(cli.CodePermissionDenied, "the credential may not watch %s %s", noun, id)
	default:
		// The protocol reads an unknown reason as durable.
		return watchRejectionFailed, cli.Newf(cli.CodeInternal, "the Worker refused to watch %s %s (%s)", noun, id, reason.String())
	}
}

type sharedWorkerChannelEntry struct {
	workerID string
	ch       *tunnel.Channel
	refs     int
	opening  chan struct{}
	openErr  error
}

// sharedWorkerChannels multiplexes concurrent streams and unary calls to the
// same Worker over one ref-counted Noise_NK E2EE channel in hub-bound mode.
// Each consumer acquires a reference and releases it independently; closing a
// single refused or stopped stream leaves sibling streams on the same channel
// undisturbed.
type sharedWorkerChannels struct {
	hub  *control.HubClient
	open func(opCtx, lifeCtx context.Context, workerID string) (*tunnel.Channel, error)

	mu      sync.Mutex
	entries map[string]*sharedWorkerChannelEntry
}

func newSharedWorkerChannels(p control.Peer) *sharedWorkerChannels {
	hub, ok := p.(*control.HubClient)
	if !ok {
		return nil
	}
	return &sharedWorkerChannels{
		hub:     hub,
		open:    hub.OpenE2EEChannel,
		entries: make(map[string]*sharedWorkerChannelEntry),
	}
}

func (p *sharedWorkerChannels) acquire(ctx context.Context, workerID string) (*tunnel.Channel, func(), error) {
	if workerID == "" {
		return nil, nil, errors.New("worker_id required for hub-bound mode")
	}
	p.mu.Lock()
	for {
		entry := p.entries[workerID]
		if entry != nil && entry.ch != nil {
			if entry.ch.Context().Err() == nil {
				entry.refs++
				p.mu.Unlock()
				return entry.ch, p.releaseFunc(entry), nil
			}
			// Detach a dead channel so existing holders can still release it
			// without interfering with the fresh channel we open below.
			delete(p.entries, workerID)
			entry = nil
		}
		if entry != nil && entry.opening != nil {
			wait := entry.opening
			p.mu.Unlock()
			select {
			case <-wait:
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
			p.mu.Lock()
			if entry.openErr != nil {
				err := entry.openErr
				p.mu.Unlock()
				return nil, nil, err
			}
			continue
		}
		entry = &sharedWorkerChannelEntry{workerID: workerID, opening: make(chan struct{})}
		p.entries[workerID] = entry
		p.mu.Unlock()

		openCtx, cancelOpen := rpcDeadline(ctx)
		// Channel lifetime is governed by ref-counting, not any single
		// consumer's stream context, so stopping one stream does not tear down
		// sibling streams sharing the same Worker channel.
		ch, err := p.open(openCtx, context.Background(), workerID)
		cancelOpen()

		p.mu.Lock()
		if err != nil {
			if p.entries[workerID] == entry {
				delete(p.entries, workerID)
			}
			// Do not poison sibling waiters with this caller's own context
			// cancellation; let them retry the open with their own context.
			if ctx.Err() != nil {
				close(entry.opening)
				entry.opening = nil
				p.mu.Unlock()
				return nil, nil, ctx.Err()
			}
			wrapped := &codedRPCError{Code: stageChannelOpenFailed, Cause: err}
			entry.openErr = wrapped
			close(entry.opening)
			entry.opening = nil
			p.mu.Unlock()
			return nil, nil, wrapped
		}
		if ctx.Err() != nil {
			if p.entries[workerID] == entry {
				delete(p.entries, workerID)
			}
			close(entry.opening)
			entry.opening = nil
			p.mu.Unlock()
			ch.Close()
			return nil, nil, ctx.Err()
		}
		entry.ch = ch
		entry.refs = 1
		close(entry.opening)
		entry.opening = nil
		p.mu.Unlock()
		return ch, p.releaseFunc(entry), nil
	}
}

func (p *sharedWorkerChannels) releaseFunc(entry *sharedWorkerChannelEntry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			entry.refs--
			shouldClose := entry.refs == 0
			if shouldClose && p.entries[entry.workerID] == entry {
				delete(p.entries, entry.workerID)
			}
			ch := entry.ch
			p.mu.Unlock()
			if shouldClose && ch != nil {
				ch.Close()
			}
		})
	}
}

// workerFeedSource configures how a workerFeed opens its
// WatchWorkerPrivateEvents stream to one Worker.
type workerFeedSource struct {
	// openTransport opens a PrivateTransport to the Worker. The returned
	// release function frees any underlying channel reference.
	openTransport func(ctx context.Context) (streamevents.PrivateTransport, func(), error)
	// filter is the upfront WatchWorkerPrivateEvents domain and entity filter.
	filter streamevents.PrivateStreamFilter
	// clock supplies the reconnect and bootstrap timers.
	clock quartz.Clock
}

// openWorkerPrivateTransport opens a streamevents.PrivateTransport to workerID
// over either a shared E2EE channel, a direct E2EE channel, or local control IPC.
func openWorkerPrivateTransport(
	ctx context.Context,
	p control.Peer,
	workerID string,
	channels *sharedWorkerChannels,
) (streamevents.PrivateTransport, func(), error) {
	if channels != nil {
		ch, releaseChannel, err := channels.acquire(ctx, workerID)
		if err != nil {
			return nil, nil, err
		}
		return streamevents.NewChannelTransport(ch, slog.Default()), releaseChannel, nil
	}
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
		return streamevents.NewChannelTransport(ch, slog.Default()), ch.Close, nil
	default:
		return nil, nil, fmt.Errorf("unsupported control peer %T", p)
	}
}

// workerFeedSourceWithChannels builds a workerFeedSource for workerID through c,
// sharing one E2EE channel per Worker when channels is non-nil.
func workerFeedSourceWithChannels(c control.Peer, workerID string, channels *sharedWorkerChannels) workerFeedSource {
	return workerFeedSource{
		openTransport: func(ctx context.Context) (streamevents.PrivateTransport, func(), error) {
			return openWorkerPrivateTransport(ctx, c, workerID, channels)
		},
		clock: quartz.NewReal(),
	}
}

// feedOutputKind classifies one delivery from a workerFeed into eventStream.
type feedOutputKind int

const (
	// feedSessionStarted announces the beginning of a new WatchWorkerPrivateEvents
	// session before its bootstrap frames arrive.
	feedSessionStarted feedOutputKind = iota + 1
	// feedEvent carries one WorkerPrivateEvent frame in wire order.
	feedEvent
	// feedBootstrapComplete marks the end of the session's initial state snapshot.
	feedBootstrapComplete
	// feedDown reports that the stream cannot deliver now. When retrying is true,
	// the feed retries after backoff or wakeUp.
	feedDown
	// feedRefused reports that the Worker refused the stream permanently.
	feedRefused
)

// feedOutput is one output of a workerFeed in wire order.
type feedOutput struct {
	feed     *workerFeed
	workerID string
	session  int
	kind     feedOutputKind
	event    *leapmuxv1.WorkerPrivateEvent
	boot     *leapmuxv1.WorkerBootstrapComplete
	err      error
	retrying bool
}

// Timer tags of a workerFeed for deterministic test clocks.
const (
	feedReconnectTimerTag = "events-feed-reconnect"
	feedBootstrapTimerTag = "events-feed-bootstrap"
)

// watchBootstrapTimeout is how long a Worker can take to deliver
// WorkerBootstrapComplete before the stream reports it unavailable. The feed
// keeps waiting on the open stream so a late bootstrap still brings it live.
const watchBootstrapTimeout = defaultInnerRPCTimeout

// errNoWatchBootstrap is reported when a Worker does not complete bootstrap in time.
var errNoWatchBootstrap = cli.Newf(cli.CodeUnavailable, "the worker did not complete bootstrap within %s", watchBootstrapTimeout)

// errWatchEnded is reported when a Worker ends the stream without an error.
var errWatchEnded = cli.Newf(cli.CodeUnavailable, "the worker ended the watch")

// workerFeed maintains one WatchWorkerPrivateEvents stream to a single Worker.
// A stream that ends reconnects after a capped backoff, or immediately when
// wakeUp runs.
type workerFeed struct {
	workerID    string
	source      workerFeedSource
	out         chan<- feedOutput
	noReconnect bool

	// wake holds at most one token signaling that the Worker may be reachable again.
	wake chan struct{}
}

func newWorkerFeed(workerID string, source workerFeedSource, out chan<- feedOutput) *workerFeed {
	if source.clock == nil {
		source.clock = quartz.NewReal()
	}
	return &workerFeed{
		workerID: workerID,
		source:   source,
		out:      out,
		wake:     make(chan struct{}, 1),
	}
}

// start runs the feed until ctx ends or the Worker refuses the stream.
func (f *workerFeed) start(ctx context.Context, wg *sync.WaitGroup) {
	wg.Go(func() { f.connect(ctx) })
}

// wakeUp ends the backoff wait between two sessions so a Worker that came
// online is watched immediately.
func (f *workerFeed) wakeUp() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *workerFeed) send(ctx context.Context, out feedOutput) bool {
	out.feed = f
	out.workerID = f.workerID
	select {
	case f.out <- out:
		return true
	case <-ctx.Done():
		return false
	}
}

func (f *workerFeed) connect(ctx context.Context) {
	backoff := newReconnectBackoff(activityReconnectInitial, activityReconnectMax)
	for session := 1; ; session++ {
		if !f.send(ctx, feedOutput{kind: feedSessionStarted, session: session}) {
			return
		}
		delivered, err := f.runSession(ctx, session)
		if ctx.Err() != nil {
			return
		}
		// A wake that arrived while the session ran does not shorten the backoff
		// wait after it ends. eventStream wakes only feeds it knows are down,
		// which it learns from the feedDown below.
		select {
		case <-f.wake:
		default:
		}
		if err == nil || errors.Is(err, io.EOF) {
			err = errWatchEnded
		}
		if refusedForGood(err) {
			f.send(ctx, feedOutput{kind: feedRefused, session: session, err: err})
			return
		}
		if f.noReconnect {
			f.send(ctx, feedOutput{kind: feedDown, session: session, err: err, retrying: false})
			return
		}
		if !f.send(ctx, feedOutput{kind: feedDown, session: session, err: err, retrying: true}) {
			return
		}
		timer := f.source.clock.NewTimer(backoff.afterSession(delivered), feedReconnectTimerTag)
		select {
		case <-ctx.Done():
			timer.Stop(feedReconnectTimerTag)
			return
		case <-timer.C:
		case <-f.wake:
			timer.Stop(feedReconnectTimerTag)
		}
	}
}

func (f *workerFeed) runSession(ctx context.Context, session int) (bool, error) {
	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	tr, release, err := f.source.openTransport(sessionCtx)
	if err != nil {
		return false, err
	}
	defer release()

	bootTimer := f.source.clock.NewTimer(watchBootstrapTimeout, feedBootstrapTimerTag)
	stopBootTimer := func() {
		if bootTimer != nil {
			bootTimer.Stop(feedBootstrapTimerTag)
			bootTimer = nil
		}
	}
	defer stopBootTimer()

	var delivered atomic.Bool
	var bootMu sync.Mutex
	var bootstrapped bool
	bootDone := make(chan struct{})
	var bootDoneOnce sync.Once

	stream, err := streamevents.OpenWorkerPrivateStream(sessionCtx, tr, f.source.filter, streamevents.PrivateStreamHandlers{
		OnEvent: func(evt *leapmuxv1.WorkerPrivateEvent) {
			delivered.Store(true)
			if boot := evt.GetStateUpdate().GetBootstrapComplete(); boot != nil {
				bootMu.Lock()
				already := bootstrapped
				if !already {
					bootstrapped = true
					f.send(sessionCtx, feedOutput{kind: feedBootstrapComplete, session: session, boot: boot})
				}
				bootMu.Unlock()
				if !already {
					bootDoneOnce.Do(func() { close(bootDone) })
				}
				return
			}
			f.send(sessionCtx, feedOutput{kind: feedEvent, session: session, event: evt})
		},
	})
	if err != nil {
		return false, err
	}
	defer func() {
		cancelSession()
		stream.Cancel()
		<-stream.Done()
	}()

	for {
		var bootDeadline <-chan time.Time
		var waitBoot <-chan struct{}
		if bootTimer != nil {
			bootDeadline = bootTimer.C
			waitBoot = bootDone
		}
		select {
		case <-ctx.Done():
			return delivered.Load(), nil
		case <-waitBoot:
			stopBootTimer()
		case <-bootDeadline:
			bootTimer = nil
			bootMu.Lock()
			already := bootstrapped
			var sent bool
			if !already {
				sent = f.send(sessionCtx, feedOutput{kind: feedDown, session: session, err: errNoWatchBootstrap, retrying: true})
			}
			bootMu.Unlock()
			if !already && !sent {
				return delivered.Load(), nil
			}
		case <-stream.Done():
			return delivered.Load(), stream.EndErr()
		}
	}
}
