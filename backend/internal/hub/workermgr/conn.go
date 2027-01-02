package workermgr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/sendq"
	"google.golang.org/protobuf/proto"
)

const (
	// connDrainMaxFrames and connDrainMaxDuration limit one handler drain turn.
	// A large outbound backlog must yield to receives and ctx.Done.
	// The deferred full Drain on teardown still empties the queue.
	connDrainMaxFrames   = 32
	connDrainMaxDuration = 5 * time.Millisecond
)

// The endpoint names of the two kinds of worker connection, as every log record of a
// WebSocket states them.
const (
	EndpointWorker      = "worker"
	EndpointWorkerMedia = "worker-media"
)

// ErrConnectionClosed is returned when a sender races worker disconnect.
var ErrConnectionClosed = errors.New("worker connection closed")

// ErrChannelShed is returned by Send and SendWait for a frame of a channel that
// the connection's queue shed: the channel held the most queued bytes when the
// queue went over its byte budget, or it is the channel of a later frame that
// arrived before the channel closed. The channel is being closed end to end;
// the connection and every other channel on it stay.
var ErrChannelShed = errors.New("worker connection shed the channel: it held the most queued bytes")

// ErrControlSaturated is returned when SendControl cannot enqueue a control
// frame within the available byte budget. SendControl fences the connection
// before returning it. The distinct error lets shutdown notification reporting
// identify Hub-side saturation instead of a worker that had already disconnected.
var ErrControlSaturated = errors.New("worker connection control queue saturated")

var nextWorkerConnID atomic.Uint64

// Conn represents a connected worker's bidirectional stream. Sends enqueue
// onto a handler-drained queue; the worker stream handler alone holds the
// matching SendPump and is the only goroutine that ever writes.
type Conn struct {
	WorkerID string
	connID   uint64
	// endpoint identifies the kind of this connection in logs: EndpointWorker or
	// EndpointWorkerMedia. Each kind draws from its own pool.
	endpoint string
	// Greeting, when non-nil at Register, is enqueued before the connection is
	// published -- at the head of the queue, with a single handler drain, so
	// it is mechanically the first frame written. Register clears it after a
	// successful enqueue so the live Conn does not retain a second copy.
	Greeting *leapmuxv1.ConnectResponse

	// owner is the account this worker is registered to (Worker.RegisteredBy).
	// The Manager keys its per-account live-connection tally on it, which is why
	// it is fixed at construction and readable but not writable: a caller that
	// could change it between Register and Unregister would decrement a
	// different bucket than the one it incremented, and the cap computed from
	// that tally would drift away from the truth in whichever direction the
	// change went.
	owner string

	ctx        context.Context
	cancel     context.CancelFunc
	cancelOnce sync.Once
	q          *sendq.Writer[*leapmuxv1.ConnectResponse]

	// hello is the WorkerHello the worker opened this stream with, copied at
	// construction and never written afterwards. Handshake answers from it
	// alone, so the keys and the mode a client receives always belong to this
	// one connection.
	hello *leapmuxv1.WorkerHello

	// mediaConn holds the currently attached /ws/worker-media connection paired
	// with this active control stream. Mutated under Manager.mu or swapped to
	// nil when this control connection is fenced/unregistered.
	mediaConn atomic.Pointer[Conn]
}

// SendPump is the worker stream handler's exclusive write capability. The
// registry hands out *Conn, which has no drain method; only the handler holds
// the pump. Sole ownership of the transport write is therefore unforgeable
// rather than a documentation comment -- across package boundaries.
// Same-package tests must keep the pump returned by NewConn rather than
// reconstructing one.
type SendPump struct{ c *Conn }

// Ready returns the queue's wake channel. The handler selects on it and calls
// DrainTurn (or Drain on teardown). Exactly one goroutine may consume it.
func (p *SendPump) Ready() <-chan struct{} { return p.c.q.Wake() }

// DrainTurn writes up to a limited batch of queued frames and returns so the
// handler's select can service receives. Remaining frames re-signal Ready.
func (p *SendPump) DrainTurn() (err error) {
	return p.drain(sendq.DrainLimits{
		MaxFrames:   connDrainMaxFrames,
		MaxDuration: connDrainMaxDuration,
	})
}

// Drain pops and writes every currently queued frame. Returns a non-nil error
// once the queue has given up (write failure or watchdog); give-up already
// fenced and cancelled the conn. Used on stream teardown after the conn is
// removed from the registry, so the final flush cannot race new enqueues.
//
// A panicking Write is recovered here so it cannot escape the handler's drain
// select into an unrecovered crash of the Hub process. Concurrent Drain
// panics are re-raised: they are ownership bugs, not transport failures.
func (p *SendPump) Drain() (err error) {
	return p.drain(sendq.DrainLimits{})
}

func (p *SendPump) drain(lim sendq.DrainLimits) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if sendq.IsConcurrentDrainPanic(r) {
				panic(r)
			}
			slog.Error("recovered from panic draining worker connect stream",
				"worker_id", p.c.WorkerID, "endpoint", p.c.endpoint, "panic", r)
			p.c.Fence()
			err = fmt.Errorf("worker connect stream write panicked: %v", r)
		}
	}()
	return p.c.q.DrainLimited(lim)
}

// ConnConfig is what NewConn builds a worker connection from. Pool, Write,
// OnChannelShed, and Hello are required.
type ConnConfig struct {
	// WorkerID identifies the worker of the connection.
	WorkerID string
	// Owner is the account the worker is registered to (Worker.RegisteredBy),
	// taken here rather than at Register because THIS is where the pool member
	// is created: the connection whose owner nobody recorded is exactly the one
	// the per-account cap in Manager.Register cannot count. An empty owner is
	// not rejected -- the registry must still be able to hold a connection
	// whose registrant is unknown -- but every such connection shares one
	// bucket, so an unknown owner cannot be used to escape the cap.
	Owner string
	// Pool is the byte budget that the connection's queue draws from; see
	// NewConn.
	Pool *sendq.Pool
	// Write writes one frame to the worker's stream. It is injected rather
	// than stored on Conn -- production passes stream.Send, tests pass a
	// capture -- so there is one source of truth about who the writer is.
	Write func(context.Context, *leapmuxv1.ConnectResponse) error
	// OnChannelShed closes a channel that the byte budget shed; see NewConn.
	OnChannelShed func(channelID string)
	// Greeting, when non-nil, becomes Conn.Greeting: the first frame that the
	// connection writes once Register enqueues it.
	Greeting *leapmuxv1.ConnectResponse
	// Hello is the WorkerHello the worker opened the stream with, which the
	// caller has already validated. The Conn keeps its own copy, so a later
	// change to the caller's message cannot change what Handshake reports.
	Hello *leapmuxv1.WorkerHello
}

// MediaConnConfig is what NewMediaConn builds a /ws/worker-media connection
// from. Media connections attach to an existing control Conn rather than
// presenting a WorkerHello or entering the primary registry map.
type MediaConnConfig struct {
	WorkerID      string
	Owner         string
	Pool          *sendq.Pool
	Write         func(context.Context, *leapmuxv1.ConnectResponse) error
	OnChannelShed func(channelID string)
}

// NewMediaConn builds a handler-drained worker media connection paired with an
// active control Conn via Manager.AttachMediaConn. It follows the queue rules of
// NewConn, but its byte budget is the worker MEDIA pool.
func NewMediaConn(ctx context.Context, cancel context.CancelFunc, cfg MediaConnConfig) (*Conn, *SendPump) {
	return newConn(ctx, cancel, ConnConfig{
		WorkerID:      cfg.WorkerID,
		Owner:         cfg.Owner,
		Pool:          cfg.Pool,
		Write:         cfg.Write,
		OnChannelShed: cfg.OnChannelShed,
	}, EndpointWorkerMedia)
}

// NewConn builds a handler-drained worker connection whose context is ctx and
// whose cancel ends it. The returned SendPump is the only way to drain;
// callers that only need to send receive the *Conn.
//
// The byte budget is the WORKER pool -- shared by every worker connection, and
// deliberately not with the frontend relays. Within a pool the admission rule
// reclaims from the largest holder, so one shared budget would let a browser
// tab's backlog take a worker connection down. The two are not interchangeable:
// dropping a tab costs a reconnect and a replay from the DB, while dropping a
// worker discards every user's channels on that machine and this direction has
// no documented replay at all.
//
// The control reserve is narrower still -- per connection, and never subject to
// the pool's threshold. SendControl treats a refusal as grounds to fence the
// worker, so a pool full of somebody else's backlog must not be able to reach
// this connection's guaranteed control allowance.
//
// It is a floor, not a ceiling: once the reserve is SPENT, control competes for
// ordinary pool budget like anything else (see sendq.TryEnqueueControl), so a
// burst larger than the reserve can still be refused because of other members.
// That is the deliberate trade -- refusing there while this connection's own
// data queue sat empty and the pool had room was what turned an absorbable
// burst into a fleet-wide fence.
//
// A wall-clock stall cutoff on a server-to-server link invites a reconnect
// storm under sustained load, so MaxStall is deliberately unset -- the byte
// budget alone acts on a worker that cannot keep up.
//
// The byte budget closes one channel, not the connection. Each channel is a
// lane of the queue (see sendq's lane.go): when the queue goes over its budget,
// or the worker pool reclaims from it, the channel that holds the most queued
// bytes is shed, and OnChannelShed closes it end to end. Only a backlog on the
// connection lane -- frames that belong to no channel -- still fences the
// connection, because then no channel is to blame.
//
// OnChannelShed runs on a goroutine of its own, and the queue refuses the
// channel's frames until it returns. It never runs inline: a Send that sheds
// comes from the channel relay, which holds the sending channel's operation
// lock, and a close takes that lock -- at once on the same channel, or between
// two channels locked in opposite orders.
func NewConn(ctx context.Context, cancel context.CancelFunc, cfg ConnConfig) (*Conn, *SendPump) {
	if cfg.Hello == nil {
		panic("workermgr.NewConn: Hello is required")
	}
	return newConn(ctx, cancel, cfg, EndpointWorker)
}

// newConn builds a control or a media connection. endpoint identifies the kind in
// logs. Only a control connection has a Hello, which NewConn checks.
func newConn(ctx context.Context, cancel context.CancelFunc, cfg ConnConfig, endpoint string) (*Conn, *SendPump) {
	if cfg.Pool == nil {
		panic("workermgr.NewConn: Pool is required")
	}
	if cfg.Write == nil {
		panic("workermgr.NewConn: Write is required")
	}
	if cfg.OnChannelShed == nil {
		panic("workermgr.NewConn: OnChannelShed is required")
	}
	workerID, onChannelShed := cfg.WorkerID, cfg.OnChannelShed
	c := &Conn{
		WorkerID: workerID,
		connID:   nextWorkerConnID.Add(1),
		endpoint: endpoint,
		Greeting: cfg.Greeting,
		owner:    cfg.Owner,
		ctx:      ctx,
		cancel:   cancel,
		hello:    proto.CloneOf(cfg.Hello),
	}
	c.q = sendq.NewUnstarted(ctx, sendq.Config[*leapmuxv1.ConnectResponse]{
		Write: cfg.Write,
		Size: func(m *leapmuxv1.ConnectResponse) int {
			return proto.Size(m)
		},
		Pool: cfg.Pool,
		// A relayed ChannelMessage rides its channel's lane. Every other payload
		// (greeting, channel open, close, nudge, inventory) belongs to no
		// channel, so it rides the connection lane, which is never shed.
		Lane: func(m *leapmuxv1.ConnectResponse) string {
			return m.GetChannelMessage().GetChannelId()
		},
		OnLaneShed: func(channelID string, reason sendq.GiveUpReason, frames int, bytes int64) {
			slog.Warn("worker connect stream shed a channel that held the most queued bytes",
				"worker_id", workerID, "endpoint", endpoint, "channel_id", channelID,
				"reason", reason.Label(), "frames", frames, "bytes", bytes)
			go func() {
				onChannelShed(channelID)
				c.q.ForgetLane(channelID)
			}()
		},
		ControlReserve: sendq.DefaultControlReserve,
		FrameOverhead:  sendq.DefaultFrameOverhead,
		WriteTimeout:   sendq.DefaultWriteTimeout,
		OnGiveUp: func(reason sendq.GiveUpReason, err error) {
			if reason == sendq.GiveUpWriteError && ctx.Err() != nil {
				slog.Debug("worker stream write ended with its connection context", "worker_id", workerID, "endpoint", endpoint, "error", err)
				c.Fence()
				return
			}
			slog.Warn("worker connect stream writer gave up; fencing",
				"worker_id", workerID, "endpoint", endpoint, "reason", reason.Label(), "error", err)
			c.Fence()
		},
		OnDiscard: func(frames int, bytes int64) {
			slog.Debug("worker connect stream discarded queued frames",
				"worker_id", workerID, "endpoint", endpoint, "frames", frames, "bytes", bytes)
		},
	})
	return c, &SendPump{c: c}
}

// ConnID returns the process-unique monotonic identifier assigned to this
// worker connection instance.
func (c *Conn) ConnID() uint64 {
	if c == nil {
		return 0
	}
	return c.connID
}

// Owner returns the account this worker is registered to, as recorded at
// construction. Read-only by design -- see the owner field. Safe for concurrent
// use because it never changes.
func (c *Conn) Owner() string { return c.owner }

// Send enqueues a data-path frame. Over budget sheds the channel that holds
// the most queued bytes, and returns ErrChannelShed when that is the frame's
// own channel; only when the connection lane holds the most does it give up,
// fence the conn, and return ErrConnectionClosed. Non-blocking: a parked drain
// write does not stall this call. Used by the frontend→worker channel relay;
// recovery from a shed is the frontend reopening the channel -- there is no
// documented replay for this direction.
func (c *Conn) Send(msg *leapmuxv1.ConnectResponse) error {
	if err := c.q.Enqueue(msg); err != nil {
		if errors.Is(err, sendq.ErrLaneShed) {
			return ErrChannelShed
		}
		return ErrConnectionClosed
	}
	return nil
}

// SendWait enqueues a data-path frame, parking until the byte budget frees,
// ctx ends, or the writer closes. Used by request/response RPCs (ChannelOpen,
// the DEREGISTER instruction) that must not compete with the tiny-control
// reserve and can afford to wait. A frame of a shed channel returns
// ErrChannelShed.
func (c *Conn) SendWait(ctx context.Context, msg *leapmuxv1.ConnectResponse) error {
	if err := c.q.EnqueueWait(ctx, msg); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if errors.Is(err, sendq.ErrLaneShed) {
			return ErrChannelShed
		}
		return ErrConnectionClosed
	}
	return nil
}

// SendControl tries to enqueue a reserved-budget control frame (greeting,
// shutdown, channel close, reconcile nudge, tab sync). Closed →
// ErrConnectionClosed. Reserve gone → Fence + ErrControlSaturated, matching
// the worker's TrySendOrReset policy: a peer that cannot accept control is
// discarded so reconnect recovers handshake/teardown rather than leaving a
// half-live session. A nil return only means the frame was queued.
func (c *Conn) SendControl(msg *leapmuxv1.ConnectResponse) error {
	if c.q.IsClosed() {
		return ErrConnectionClosed
	}
	if !c.q.TryEnqueueControl(msg) {
		if c.q.IsClosed() {
			return ErrConnectionClosed
		}
		c.Fence()
		return ErrControlSaturated
	}
	return nil
}

// Flush blocks until every frame enqueued before the call has been handed to
// the transport (or the queue has closed / given up). It is a pure observer
// -- it never writes -- so it adds no second writer alongside the handler pump.
// Its only escape besides a drain is the caller's deadline or a fence; every
// caller MUST pass a bounded context. ErrConnectionClosed means the queue
// tore down before delivery -- not success.
//
// A write-error give-up Fences this conn (OnGiveUp), which cancels the writer
// context Flush may be selecting on. sendq usually returns ErrClosed once
// torn down; if Flush still surfaces that cancel/deadline, map it to
// ErrConnectionClosed only when GaveUp is set -- not every error.
func (c *Conn) Flush(ctx context.Context) error {
	if err := c.q.Flush(ctx); err != nil {
		if errors.Is(err, sendq.ErrClosed) {
			return ErrConnectionClosed
		}
		if c.GaveUp() && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return ErrConnectionClosed
		}
		return err
	}
	return nil
}

// Done closes when the connection is fenced, the queue gives up, or the
// request context ends.
func (c *Conn) Done() <-chan struct{} {
	return c.ctx.Done()
}

// MediaConn returns the /ws/worker-media connection currently attached to this
// control connection, or nil when none is attached.
func (c *Conn) MediaConn() *Conn {
	if c == nil {
		return nil
	}
	return c.mediaConn.Load()
}

// Fence rejects future enqueues and cancels the connection handler without
// waiting for a drain already in progress. Returns promptly: there is no lock
// to wait on. Manager replacement and handler teardown both use this. Idempotent.
func (c *Conn) Fence() {
	c.q.Close()
	c.cancelOnce.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
	})
	if mc := c.mediaConn.Swap(nil); mc != nil {
		mc.Fence()
	}
}

// GaveUp reports whether the HUB abandoned this connection's queue -- a write
// timeout, a blown byte budget, pool pressure -- as opposed to the worker
// disconnecting on its own.
//
// Both end with a closed Done() and make later sends return ErrConnectionClosed,
// so neither the error value nor the channel can tell them apart. The queue
// records the cause as it closes (see sendq.Writer.GaveUp), which is early
// enough for a racing Flush to see it -- the OnGiveUp callback is not.
// classifyNotifyErr reads this to keep a Hub-side failure from being filed as
// "the worker had already left".
func (c *Conn) GaveUp() bool {
	return c.q.GaveUp()
}

// WritePanicked reports whether a transport Write panic latched this
// connection's queue closed without giveUp. classifyNotifyErr reads it so a
// panicking stream is filed as Hub-side failure, not "worker already gone".
func (c *Conn) WritePanicked() bool {
	return c.q.WritePanicked()
}

// Handshake returns the parameters a client needs to open a Noise_NK channel
// to this connection: the keys and the encryption mode of its WorkerHello. It
// returns a fresh message on every call, so a caller may keep or change it.
// Safe for concurrent use: the hello is never written after construction.
func (c *Conn) Handshake() *leapmuxv1.GetWorkerHandshakeParamsResponse {
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           proto.CloneOf(c.hello.GetKeys()),
		EncryptionMode: c.hello.GetEncryptionMode(),
	}
}
