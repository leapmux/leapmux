package cmd

import (
	"context"
	"errors"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// fakeWatchTransport is a streamevents.Transport that records each
// subscription and each revision of its interest, and lets a test push frames
// into the newest one.
type fakeWatchTransport struct {
	mu sync.Mutex
	// openErrs fails the next opens, one error each.
	openErrs []error
	requests []*leapmuxv1.WatchEventsRequest
	onFrame  func(*leapmuxv1.WatchEventsResponse)
	end      context.CancelFunc
	handle   *fakeWatchHandle
	// done closes when the newest subscription ended.
	done chan struct{}
	// opened receives the opening request for each open that succeeded.
	opened chan *leapmuxv1.WatchEventsRequest
	// updated receives the request for each Update call on a handle.
	updated chan *leapmuxv1.WatchEventsRequest
	// cancelled receives one value for each subscription that the caller
	// cancelled via Handle.Cancel.
	cancelled chan struct{}
}

func newFakeWatchTransport() *fakeWatchTransport {
	return &fakeWatchTransport{
		opened:    make(chan *leapmuxv1.WatchEventsRequest, 16),
		updated:   make(chan *leapmuxv1.WatchEventsRequest, 64),
		cancelled: make(chan struct{}, 16),
	}
}

func (t *fakeWatchTransport) OpenWatchEvents(ctx context.Context, req *leapmuxv1.WatchEventsRequest,
	onFrame func(*leapmuxv1.WatchEventsResponse),
) (streamevents.Handle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.openErrs) > 0 {
		err := t.openErrs[0]
		t.openErrs = t.openErrs[1:]
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(done)
	}()
	h := &fakeWatchHandle{transport: t, cancel: cancel, done: done}
	t.requests = append(t.requests, req)
	t.onFrame = onFrame
	t.end = cancel
	t.handle = h
	t.done = done
	t.opened <- req
	return h, nil
}

type fakeWatchHandle struct {
	transport       *fakeWatchTransport
	mu              sync.Mutex
	endErr          error
	cancelledByFeed bool
	cancel          context.CancelFunc
	done            chan struct{}
}

func (h *fakeWatchHandle) Update(req *leapmuxv1.WatchEventsRequest) error {
	select {
	case <-h.done:
		return context.Canceled
	default:
	}
	h.transport.mu.Lock()
	h.transport.requests = append(h.transport.requests, req)
	updated := h.transport.updated
	h.transport.mu.Unlock()
	if updated != nil {
		select {
		case updated <- req:
		default:
		}
	}
	return nil
}

func (h *fakeWatchHandle) Cancel() {
	h.mu.Lock()
	first := !h.cancelledByFeed
	h.cancelledByFeed = true
	h.mu.Unlock()
	h.cancel()
	if first && h.transport.cancelled != nil {
		select {
		case h.transport.cancelled <- struct{}{}:
		default:
		}
	}
}

func (h *fakeWatchHandle) Done() <-chan struct{} { return h.done }
func (h *fakeWatchHandle) EndErr() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.endErr
}

func (t *fakeWatchTransport) endStreamWithErr(err error) {
	t.mu.Lock()
	h := t.handle
	end := t.end
	t.mu.Unlock()
	h.mu.Lock()
	h.endErr = err
	h.mu.Unlock()
	end()
}

// push delivers resp on the newest subscription.
func (t *fakeWatchTransport) push(resp *leapmuxv1.WatchEventsResponse) {
	t.mu.Lock()
	onFrame := t.onFrame
	t.mu.Unlock()
	onFrame(resp)
}

// ack acknowledges the newest subscription, with the rejections given.
func (t *fakeWatchTransport) ack(rejected ...*leapmuxv1.WatchRejection) {
	t.mu.Lock()
	id := t.requests[len(t.requests)-1].GetUpdateId()
	t.mu.Unlock()
	t.push(&leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_UpdateAck{
		UpdateAck: &leapmuxv1.WatchUpdateAck{UpdateId: id, RejectedAgents: rejected},
	}})
}

// endStream ends the newest subscription, as a dropped connection does.
func (t *fakeWatchTransport) endStream() {
	t.endStreamWithErr(nil)
}

func (t *fakeWatchTransport) lastRequest() *leapmuxv1.WatchEventsRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.requests[len(t.requests)-1]
}

func agentFrame(agentID string, event *leapmuxv1.AgentEvent) *leapmuxv1.WatchEventsResponse {
	event.AgentId = agentID
	return &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: event}}
}

// fakeActivityPrivateTransport is a streamevents.PrivateTransport that records
// each WatchWorkerPrivateEvents subscription and lets a test push Option 1b
// frames or terminate the newest stream.
type fakeActivityPrivateTransport struct {
	mu       sync.Mutex
	openErrs []error
	requests []*leapmuxv1.WatchWorkerPrivateEventsRequest
	onEvent  func(*leapmuxv1.WorkerPrivateEvent)
	end      context.CancelFunc
	handle   *fakeActivityPrivateHandle
	done     chan struct{}
	opened   chan *leapmuxv1.WatchWorkerPrivateEventsRequest
}

func newFakeActivityPrivateTransport() *fakeActivityPrivateTransport {
	return &fakeActivityPrivateTransport{
		opened: make(chan *leapmuxv1.WatchWorkerPrivateEventsRequest, 16),
	}
}

func (t *fakeActivityPrivateTransport) OpenWorkerPrivateEvents(
	ctx context.Context,
	req *leapmuxv1.WatchWorkerPrivateEventsRequest,
	onEvent func(*leapmuxv1.WorkerPrivateEvent),
) (streamevents.PrivateStreamHandle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.openErrs) > 0 {
		err := t.openErrs[0]
		t.openErrs = t.openErrs[1:]
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(done)
	}()
	h := &fakeActivityPrivateHandle{cancel: cancel, done: done}
	t.requests = append(t.requests, req)
	t.onEvent = onEvent
	t.end = cancel
	t.handle = h
	t.done = done
	t.opened <- req
	return h, nil
}

type fakeActivityPrivateHandle struct {
	mu     sync.Mutex
	endErr error
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *fakeActivityPrivateHandle) Cancel()               { h.cancel() }
func (h *fakeActivityPrivateHandle) Done() <-chan struct{} { return h.done }
func (h *fakeActivityPrivateHandle) EndErr() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.endErr
}

func (t *fakeActivityPrivateTransport) push(evt *leapmuxv1.WorkerPrivateEvent) {
	t.mu.Lock()
	onEvent := t.onEvent
	t.mu.Unlock()
	onEvent(evt)
}

func (t *fakeActivityPrivateTransport) endStreamWithErr(err error) {
	t.mu.Lock()
	h := t.handle
	end := t.end
	t.mu.Unlock()
	h.mu.Lock()
	h.endErr = err
	h.mu.Unlock()
	end()
}

func (t *fakeActivityPrivateTransport) endStream() {
	t.endStreamWithErr(nil)
}

func (t *fakeActivityPrivateTransport) currentDone() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done
}

func activityStateUpdateEvent(update *leapmuxv1.WorkerStateUpdate) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: update},
	}
}

func activityLiveCommandEvent(cmd *leapmuxv1.WorkerLiveCommand) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_Command{Command: cmd},
	}
}

func activityAgentStateEvent(agentID string, status leapmuxv1.AgentStatus, state leapmuxv1.AgentActivityState, settleSeq uint64) *leapmuxv1.WorkerPrivateEvent {
	return activityStateUpdateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentState{
			AgentState: &leapmuxv1.AgentStateLevel{
				AgentId:                agentID,
				Status:                 status,
				PublishedActivityState: state,
				SettleSeq:              settleSeq,
			},
		},
	})
}

func activityAgentRemovedEvent(agentID string) *leapmuxv1.WorkerPrivateEvent {
	return activityStateUpdateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentRemoved{
			AgentRemoved: &leapmuxv1.AgentStateRemoved{AgentId: agentID},
		},
	})
}

func activityQueueRevisionEvent(agentID string, revision uint64) *leapmuxv1.WorkerPrivateEvent {
	return activityStateUpdateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision{
			AgentInputQueueRevision: &leapmuxv1.AgentInputQueueRevisionLevel{
				AgentId:  agentID,
				Revision: revision,
			},
		},
	})
}

func activityBootstrapCompleteEvent() *leapmuxv1.WorkerPrivateEvent {
	return activityStateUpdateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
			BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{},
		},
	})
}

func activityTurnEndEvent(agentID string) *leapmuxv1.WorkerPrivateEvent {
	return activityLiveCommandEvent(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{
			AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: agentID},
		},
	})
}

func activityInputReplyEvent(agentID string) *leapmuxv1.WorkerPrivateEvent {
	return activityLiveCommandEvent(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged{
			AgentInputReplyChanged: &leapmuxv1.AgentInputReplyEvent{AgentId: agentID},
		},
	})
}

const (
	idle    = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
	working = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	waiting = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER
)

// startTestFeed starts a feed over tr with clock for its bootstrap timeout and
// reconnects, and returns the channel of its events. Cleanup stops the feed
// and waits for its goroutines.
func startTestFeed(t *testing.T, ctx context.Context, tr *fakeActivityPrivateTransport, clock quartz.Clock, agentIDs ...string) <-chan activityEvent {
	t.Helper()
	out := make(chan activityEvent, 16)
	stop := startActivityFeed(ctx, activityFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) { return tr, func() {}, nil },
		clock:         clock,
	}, agentIDs, out)
	t.Cleanup(stop)
	return out
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatal("timed out waiting for the next value")
		var zero T
		return zero
	}
}

// requireNoEvent fails when the feed sent an event that the test did not
// expect. The feed sends from goroutines, so this checks once after the
// steps that would send it returned.
func requireNoEvent(t *testing.T, events <-chan activityEvent) {
	t.Helper()
	select {
	case ev := <-events:
		t.Fatalf("unexpected event %+v", ev)
	default:
	}
}

func TestActivityFeed_SendsTheLevelOfEachAgentOnBootstrapComplete(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, testutil.NewQuartzMock(t), "a-1", "a-2")

	req := receive(t, ctx, tr.opened)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS}, req.GetDomains())
	assert.Equal(t, []string{"a-1", "a-2"}, req.GetAgentIds())

	// Levels buffered during bootstrap do not emit until BootstrapComplete, and
	// updates for unwatched agents are ignored.
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 1))
	tr.push(activityAgentStateEvent("other", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	requireNoEvent(t, events)

	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: idle}, receive(t, ctx, events))
	assert.Equal(t, activityEvent{kind: activityClosed, agentID: "a-2"}, receive(t, ctx, events),
		"an agent absent before BootstrapComplete is reported as closed")

	// A duplicate BootstrapComplete on the same session emits nothing.
	tr.push(activityBootstrapCompleteEvent())
	requireNoEvent(t, events)
}

func TestActivityFeed_HandlesBootstrapRemovalAndPostBootstrapChanges(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, testutil.NewQuartzMock(t), "a-1", "a-2")
	receive(t, ctx, tr.opened)

	// An agent that replays then closes before BootstrapComplete is reported closed.
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	tr.push(activityAgentStateEvent("a-2", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 1))
	tr.push(activityAgentRemovedEvent("a-2"))
	requireNoEvent(t, events)

	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: working}, receive(t, ctx, events))
	assert.Equal(t, activityEvent{kind: activityClosed, agentID: "a-2"}, receive(t, ctx, events))

	// Metadata-only update with unchanged status, activity, and settleSeq emits nothing.
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	requireNoEvent(t, events)

	// Activity transition emits activityChange.
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 2))
	assert.Equal(t, activityEvent{kind: activityChange, agentID: "a-1", state: idle}, receive(t, ctx, events))

	// Same published activity with an incremented settleSeq emits activityChange
	// so coalesced idle->working->idle bursts still wake waiters.
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 3))
	assert.Equal(t, activityEvent{kind: activityChange, agentID: "a-1", state: idle}, receive(t, ctx, events))

	// Status-only change emits activityStatusChange.
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE, idle, 3))
	assert.Equal(t, activityEvent{kind: activityStatusChange, agentID: "a-1"}, receive(t, ctx, events))

	// Live AgentRemoved emits activityClosed.
	tr.push(activityAgentRemovedEvent("a-1"))
	assert.Equal(t, activityEvent{kind: activityClosed, agentID: "a-1"}, receive(t, ctx, events))

	// A watched agent that appears after bootstrap emits activityChange.
	tr.push(activityAgentStateEvent("a-2", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	assert.Equal(t, activityEvent{kind: activityChange, agentID: "a-2", state: working}, receive(t, ctx, events))
	requireNoEvent(t, events)
}

func TestActivityFeed_ForwardsTurnEndsInputChangesAndStatusChanges(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, testutil.NewQuartzMock(t), "a-1")
	receive(t, ctx, tr.opened)

	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: working}, receive(t, ctx, events))

	// Unwatched commands and unrelated state updates are ignored.
	tr.push(activityTurnEndEvent("other"))
	tr.push(activityQueueRevisionEvent("other", 4))
	tr.push(activityInputReplyEvent("other"))
	tr.push(activityTurnEndEvent("a-1"))
	tr.push(activityQueueRevisionEvent("a-1", 2))
	tr.push(activityInputReplyEvent("a-1"))
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, working, 1))

	assert.Equal(t, activityEvent{kind: activityTurnEnd, agentID: "a-1"}, receive(t, ctx, events))
	assert.Equal(t, activityEvent{kind: activityInputChanged, agentID: "a-1"}, receive(t, ctx, events))
	assert.Equal(t, activityEvent{kind: activityInputChanged, agentID: "a-1"}, receive(t, ctx, events))
	assert.Equal(t, activityEvent{kind: activityStatusChange, agentID: "a-1"}, receive(t, ctx, events))
	requireNoEvent(t, events)
}

func TestActivityFeed_FailsWhenTheFirstSubscriptionFails(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	refused := errors.New("the worker is offline")
	tr := newFakeActivityPrivateTransport()
	tr.openErrs = []error{refused}
	events := startTestFeed(t, ctx, tr, clock, "a-1")

	ev := receive(t, ctx, events)
	assert.Equal(t, activityFailed, ev.kind)
	assert.ErrorIs(t, ev.err, refused)
	_, running := clock.Peek()
	assert.False(t, running, "a failed first open must not arm a reconnect timer")
}

func TestActivityFeed_EndsOnUpfrontPermissionDenied(t *testing.T) {
	t.Parallel()
	t.Run("on initial open", func(t *testing.T) {
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		clock := testutil.NewQuartzMock(t)
		tr := newFakeActivityPrivateTransport()
		tr.openErrs = []error{connect.NewError(connect.CodePermissionDenied, "scope agents required")}
		events := startTestFeed(t, ctx, tr, clock, "a-1")

		ev := receive(t, ctx, events)
		assert.Equal(t, activityFailed, ev.kind)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(ev.err).Code)
		_, running := clock.Peek()
		assert.False(t, running, "upfront PermissionDenied must not arm a reconnect timer")
	})

	t.Run("on reconnect after an earlier bootstrap", func(t *testing.T) {
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		clock := testutil.NewQuartzMock(t)
		reconnectTimer := clock.Trap().NewTimer(activityReconnectTimerTag)
		defer reconnectTimer.Close()
		tr := newFakeActivityPrivateTransport()
		events := startTestFeed(t, ctx, tr, clock, "a-1")

		receive(t, ctx, tr.opened)
		tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
		tr.push(activityBootstrapCompleteEvent())
		assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: working}, receive(t, ctx, events))

		tr.mu.Lock()
		tr.openErrs = []error{connect.NewError(connect.CodePermissionDenied, "scope revoked")}
		tr.mu.Unlock()
		tr.endStream()
		delay := testutil.WaitForTimer(t, ctx, reconnectTimer)
		clock.Advance(delay).MustWait(ctx)

		ev := receive(t, ctx, events)
		assert.Equal(t, activityFailed, ev.kind)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(ev.err).Code)
		_, running := clock.Peek()
		assert.False(t, running, "PermissionDenied on reconnect must end the feed without retrying")
	})
}

func TestActivityFeed_EndsOnPermanentStreamRefusal(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, clock, "a-1")
	receive(t, ctx, tr.opened)

	// Simulate an in-band PermissionDenied stream refusal after open.
	tr.endStreamWithErr(&channelwire.RPCError{Code: 7, Message: "only the worker owner can watch events"})

	ev := receive(t, ctx, events)
	assert.Equal(t, activityFailed, ev.kind)
	assert.Equal(t, cli.CodePermissionDenied, cli.FromError(ev.err).Code)
	_, running := clock.Peek()
	assert.False(t, running, "a permanent refusal must not arm a reconnect timer")
}

func TestActivityFeed_ReconnectCombinesRequestsAndActivity(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	timer := clock.Trap().NewTimer(activityReconnectTimerTag)
	defer timer.Close()
	tr := newFakeActivityPrivateTransport()
	events := make(chan activityEvent, 16)
	stop := startActivityFeed(ctx, activityFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) { return tr, func() {}, nil },
		clock:         clock, includeRequests: true,
	}, []string{"a-1"}, events)
	defer stop()
	req := receive(t, ctx, tr.opened)
	assert.ElementsMatch(t, []leapmuxv1.WorkerStateDomain{
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS,
	}, req.GetDomains())
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 1))
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, level("a-1", idle), receive(t, ctx, events))
	tr.endStream()
	clock.Advance(testutil.WaitForTimer(t, ctx, timer)).MustWait(ctx)
	receive(t, ctx, tr.opened)

	// A queue revision must not let the previous idle level win during
	// reconnect. The replacement claim is the only one still ready.
	tr.push(activityQueueRevisionEvent("a-1", 3))
	tr.push(activityInputReplyEvent("a-1"))
	tr.push(controlsStateEvent("a-1", pendingRequest("old", permissionPrompt())))
	tr.push(controlsStateEvent("a-1", pendingRequest("new", planPrompt())))
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 2))
	requireNoEvent(t, events)
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: working,
		requests: waitRequests{{ID: "new", Kind: "plan", Blocking: true}}}, receive(t, ctx, events))
	tr.push(controlsStateEvent("other", pendingRequest("other", permissionPrompt())))
	tr.push(controlsStateEvent("a-1"))
	requireNoEvent(t, events)
}

// A stream that ends subscribes again, and the bootstrap of the new
// subscription covers the gap. A failed subscription after the first one is a
// gap too: it waits a longer backoff instead of ending the feed.
func TestActivityFeed_SubscribesAgainAfterTheStreamEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	newTimer := clock.Trap().NewTimer(activityReconnectTimerTag)
	defer newTimer.Close()
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, clock, "a-1")

	receive(t, ctx, tr.opened)
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: working}, receive(t, ctx, events))

	tr.mu.Lock()
	tr.openErrs = []error{errors.New("the connection dropped")}
	tr.mu.Unlock()
	tr.endStream()
	first := testutil.WaitForTimer(t, ctx, newTimer)
	assert.Equal(t, activityReconnectInitial, first, "a stream that delivered something waits the shortest backoff")
	clock.Advance(first).MustWait(ctx)

	second := testutil.WaitForTimer(t, ctx, newTimer)
	assert.Equal(t, 2*activityReconnectInitial, second, "a failed subscription grows the backoff")
	requireNoEvent(t, events)
	clock.Advance(second).MustWait(ctx)

	receive(t, ctx, tr.opened)
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 2))
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: idle}, receive(t, ctx, events))
}

// The feed ends its subscription with its context.
func TestActivityFeed_StopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	tr := newFakeActivityPrivateTransport()
	startTestFeed(t, ctx, tr, testutil.NewQuartzMock(t), "a-1")
	receive(t, ctx, tr.opened)
	done := tr.currentDone()

	cancel()
	receive(t, testutil.DeadlineContext(t), done)
}

func TestActivityFeed_StopIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeActivityPrivateTransport()
	out := make(chan activityEvent, 16)
	stop := startActivityFeed(ctx, activityFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) { return tr, func() {}, nil },
		clock:         testutil.NewQuartzMock(t),
	}, []string{"a-1"}, out)

	receive(t, ctx, tr.opened)
	done := tr.currentDone()

	// Calling stop cancels the feed's internal context and waits for all
	// goroutines to exit. A second call is a no-op.
	stop()
	receive(t, ctx, done)
	stop()
}

func TestActivityFeed_FailsWhenFirstSessionBootstrapTimesOut(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	bootTimer := clock.Trap().NewTimer(activityBootstrapTimerTag)
	defer bootTimer.Close()
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, clock, "a-1")

	receive(t, ctx, tr.opened)
	streamDone := tr.currentDone()
	assert.Equal(t, activityBootstrapTimeout, testutil.WaitForTimer(t, ctx, bootTimer))

	clock.Advance(activityBootstrapTimeout).MustWait(ctx)

	ev := receive(t, ctx, events)
	assert.Equal(t, activityFailed, ev.kind)
	assert.ErrorIs(t, ev.err, errActivityBootstrapTimeout)
	assert.Equal(t, cli.CodeUnavailable, cli.FromError(ev.err).Code)
	receive(t, ctx, streamDone)
	_, running := clock.Peek()
	assert.False(t, running, "first-session bootstrap timeout must fail fast without scheduling a reconnect")
}

func TestActivityFeed_ReconnectsWhenReconnectSessionBootstrapTimesOut(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	bootTimer := clock.Trap().NewTimer(activityBootstrapTimerTag)
	defer bootTimer.Close()
	reconnectTimer := clock.Trap().NewTimer(activityReconnectTimerTag)
	defer reconnectTimer.Close()
	tr := newFakeActivityPrivateTransport()
	events := startTestFeed(t, ctx, tr, clock, "a-1")

	// Session 1 completes bootstrap and delivers the initial level.
	receive(t, ctx, tr.opened)
	assert.Equal(t, activityBootstrapTimeout, testutil.WaitForTimer(t, ctx, bootTimer))
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: working}, receive(t, ctx, events))

	// Session 1 drops; feed backs off and opens session 2.
	tr.endStream()
	firstBackoff := testutil.WaitForTimer(t, ctx, reconnectTimer)
	assert.Equal(t, activityReconnectInitial, firstBackoff)
	clock.Advance(firstBackoff).MustWait(ctx)

	// Session 2 never finishes bootstrap; timeout cancels it and triggers backoff reconnect.
	receive(t, ctx, tr.opened)
	session2Done := tr.currentDone()
	assert.Equal(t, activityBootstrapTimeout, testutil.WaitForTimer(t, ctx, bootTimer))
	clock.Advance(activityBootstrapTimeout).MustWait(ctx)

	receive(t, ctx, session2Done)
	requireNoEvent(t, events)
	secondBackoff := testutil.WaitForTimer(t, ctx, reconnectTimer)
	assert.Equal(t, 2*activityReconnectInitial, secondBackoff, "an unbootstrapped reconnect session grows the backoff")
	clock.Advance(secondBackoff).MustWait(ctx)

	// Session 3 completes bootstrap and delivers the updated level cleanly.
	receive(t, ctx, tr.opened)
	assert.Equal(t, activityBootstrapTimeout, testutil.WaitForTimer(t, ctx, bootTimer))
	tr.push(activityAgentStateEvent("a-1", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 2))
	tr.push(activityBootstrapCompleteEvent())
	assert.Equal(t, activityEvent{kind: activityLevel, agentID: "a-1", state: idle}, receive(t, ctx, events))
}

func TestFakeWatchHandle_UpdateRecordsRequestForAck(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	tr := newFakeWatchTransport()
	var acks []*leapmuxv1.WatchUpdateAck
	h, err := tr.OpenWatchEvents(ctx, &leapmuxv1.WatchEventsRequest{UpdateId: 1}, func(resp *leapmuxv1.WatchEventsResponse) {
		if ack := resp.GetUpdateAck(); ack != nil {
			acks = append(acks, ack)
		}
	})
	require.NoError(t, err)
	defer h.Cancel()

	require.NoError(t, h.Update(&leapmuxv1.WatchEventsRequest{UpdateId: 7}))
	assert.Equal(t, uint64(7), tr.lastRequest().GetUpdateId())

	tr.ack()
	require.Len(t, acks, 1)
	assert.Equal(t, uint64(7), acks[0].GetUpdateId())
}

func TestActivityFeed_ResubscribesToTheReplacement(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeActivityPrivateTransport()
	events := make(chan activityEvent, 4)
	stop := startActivityFeed(ctx, activityFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) {
			return tr, func() {}, nil
		},
		lookupReplacement: func(_ context.Context, id string) (string, error) {
			if id == "previous" {
				return "replacement", nil
			}
			return "", nil
		},
	}, []string{"previous"}, events)
	defer stop()
	require.Equal(t, []string{"previous"}, receive(t, ctx, tr.opened).GetAgentIds())
	tr.push(activityAgentStateEvent("previous", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 1))
	tr.push(activityBootstrapCompleteEvent())
	require.Equal(t, activityEvent{kind: activityLevel, agentID: "previous", state: working}, receive(t, ctx, events))
	tr.push(activityAgentRemovedEvent("previous"))
	require.Equal(t, activityEvent{kind: activityReplaced, agentID: "previous", replacementID: "replacement"}, receive(t, ctx, events))
	require.Equal(t, []string{"replacement"}, receive(t, ctx, tr.opened).GetAgentIds())
	tr.push(activityAgentStateEvent("replacement", leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, idle, 1))
	tr.push(activityBootstrapCompleteEvent())
	require.Equal(t, activityEvent{kind: activityLevel, agentID: "replacement", state: idle}, receive(t, ctx, events))
}
