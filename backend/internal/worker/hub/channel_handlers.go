package hub

import (
	"context"
	"log/slog"
	"sync"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const channelOpenCapacity = 8

type channelOpenJob struct {
	requestID string
	request   *leapmuxv1.ChannelOpenRequest
	attempt   channel.OpenAttempt
}

type channelOpenExecutor struct {
	ctx      context.Context
	manager  *channel.Manager
	jobs     chan channelOpenJob
	slots    chan struct{}
	done     chan struct{}
	mu       sync.Mutex
	attempts map[channel.OpenAttempt]struct{}
	handle   func(*leapmuxv1.ChannelOpenRequest, channel.OpenAttempt) *leapmuxv1.ChannelOpenResponse
	send     func(*leapmuxv1.ConnectRequest) controlSendOutcome
}

func newChannelOpenExecutor(
	ctx context.Context,
	manager *channel.Manager,
	send func(*leapmuxv1.ConnectRequest) controlSendOutcome,
) *channelOpenExecutor {
	executor := &channelOpenExecutor{
		ctx: ctx, manager: manager,
		jobs:     make(chan channelOpenJob, channelOpenCapacity),
		slots:    make(chan struct{}, channelOpenCapacity),
		done:     make(chan struct{}),
		attempts: make(map[channel.OpenAttempt]struct{}),
		handle:   manager.HandleOpenAttempt,
		send:     send,
	}
	go executor.run()
	return executor
}

func (e *channelOpenExecutor) track(attempt channel.OpenAttempt) {
	e.mu.Lock()
	e.attempts[attempt] = struct{}{}
	e.mu.Unlock()
}

func (e *channelOpenExecutor) untrack(attempt channel.OpenAttempt) {
	e.mu.Lock()
	delete(e.attempts, attempt)
	e.mu.Unlock()
}

func (e *channelOpenExecutor) response(requestID string, response *leapmuxv1.ChannelOpenResponse) controlSendOutcome {
	return e.send(&leapmuxv1.ConnectRequest{
		RequestId: requestID,
		Payload: &leapmuxv1.ConnectRequest_ChannelOpenResp{
			ChannelOpenResp: response,
		},
	})
}

func (e *channelOpenExecutor) enqueue(requestID string, req *leapmuxv1.ChannelOpenRequest) {
	attempt, ok := e.manager.ReserveOpenWithClass(req.GetChannelId(), req.GetChannelClass())
	if !ok {
		e.response(requestID, rejectChannelOpen(req.GetChannelId(), "channel id already active", leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE))
		return
	}
	e.track(attempt)
	select {
	case e.slots <- struct{}{}:
	default:
		e.manager.CancelOpen(attempt)
		e.untrack(attempt)
		slog.Warn("rejecting channel open: Worker handshake capacity exhausted",
			"channel_id", req.GetChannelId(), "request_id", requestID)
		e.response(requestID, rejectChannelOpen(req.GetChannelId(), "worker channel handshake capacity exhausted", leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RESOURCE_EXHAUSTED))
		return
	}
	select {
	case e.jobs <- channelOpenJob{requestID: requestID, request: req, attempt: attempt}:
	case <-e.ctx.Done():
		<-e.slots
		e.manager.CancelOpen(attempt)
		e.untrack(attempt)
	}
}

func (e *channelOpenExecutor) run() {
	defer close(e.done)
	for {
		select {
		case <-e.ctx.Done():
			return
		case job := <-e.jobs:
			if e.ctx.Err() != nil {
				e.manager.CancelOpen(job.attempt)
				e.untrack(job.attempt)
				<-e.slots
				return
			}
			response := e.handle(job.request, job.attempt)
			e.untrack(job.attempt)
			if e.ctx.Err() == nil {
				e.response(job.requestID, response)
			}
			<-e.slots
		}
	}
}

func (e *channelOpenExecutor) stop() {
	e.mu.Lock()
	attempts := make([]channel.OpenAttempt, 0, len(e.attempts))
	for attempt := range e.attempts {
		attempts = append(attempts, attempt)
	}
	e.attempts = make(map[channel.OpenAttempt]struct{})
	e.mu.Unlock()
	for _, attempt := range attempts {
		e.manager.CancelOpen(attempt)
	}
}

func rejectChannelOpen(channelID, message string, code leapmuxv1.ChannelOpenErrorCode) *leapmuxv1.ChannelOpenResponse {
	return channelwire.NewChannelOpenError(channelID, message, code)
}

func (c *Client) handleChannelOpen(requestID string, req *leapmuxv1.ChannelOpenRequest) {
	if c.channelMgr == nil {
		slog.Warn("channel open received but no channel manager configured")
		return
	}

	// Direct test and non-stream callers use this synchronous fallback. The live
	// stream routes opens through channelOpenExecutor so crypto never blocks its
	// receive loop. trySendControl still keeps network I/O off this path.
	resp := c.channelMgr.HandleOpen(req)
	if c.trySendControl(&leapmuxv1.ConnectRequest{
		RequestId: requestID,
		Payload: &leapmuxv1.ConnectRequest_ChannelOpenResp{
			ChannelOpenResp: resp,
		},
	}) == controlSaturated {
		slog.Warn("dropped channel open response: connect writer over budget; resetting connection",
			"channel_id", req.GetChannelId(),
			"request_id", requestID,
		)
	}
}

func (c *Client) handleChannelMessage(msg *leapmuxv1.ChannelMessage) {
	if c.channelMgr == nil {
		slog.Warn("channel message received but no channel manager configured")
		return
	}

	c.channelMgr.HandleMessage(msg)
}

func (c *Client) handleChannelClose(notification *leapmuxv1.ChannelCloseNotification) {
	if c.channelMgr == nil {
		return
	}

	c.channelMgr.HandleClose(notification.GetChannelId())
}
