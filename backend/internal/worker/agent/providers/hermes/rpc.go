package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/coder/websocket"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The gateway WebSocket, the transport of every request and event.
//
// One connection carries JSON-RPC 2.0 frames in both directions:
//
//   - The Worker's requests and their responses. The Worker picks numeric ids.
//   - Events, which are notifications of the method `event`.
//   - Requests of the gateway, whose ids are strings. The Worker answers each one.
//
// One goroutine does nothing but read, and a second one handles the events and
// the gateway's requests in the order of their arrival. So an event handler can
// call the gateway and wait for the response.
//
// A ticket opens one connection, so a reconnect runs the attach command again.
// That command also starts a gateway that ended.

// gatewayFrame is one inbound JSON-RPC frame.
type gatewayFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *gatewayError   `json:"error"`
}

// gatewayError is the error of a refused request. Reason is the stable word.
type gatewayError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Reason string `json:"reason"`
		Field  string `json:"field"`
		Detail string `json:"detail"`
	} `json:"data"`
	method string
}

func (e *gatewayError) Error() string {
	text := e.Data.Reason
	if text == "" {
		text = e.Message
	}
	if e.Data.Detail != "" {
		text += ": " + e.Data.Detail
	} else if e.Data.Field != "" {
		text += " (" + e.Data.Field + ")"
	}
	return fmt.Sprintf("Hermes refused %s: %s", e.method, text)
}

// refusalReason returns the stable reason of a request that the gateway refused.
func refusalReason(err error) (string, bool) {
	var refused *gatewayError
	if !errors.As(err, &refused) {
		return "", false
	}
	if refused.Data.Reason != "" {
		return refused.Data.Reason, true
	}
	return refused.Message, true
}

// gatewayEvent is one event. Raw is the parameter object as the gateway sent it,
// which is what the Worker stores as a transcript row.
type gatewayEvent struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"session_id"`
	Payload     json.RawMessage `json:"payload"`
	Seq         int64           `json:"seq"`
	ReplayEpoch string          `json:"replay_epoch"`
	// Generation identifies the running turn, and is 0 for an event of no turn.
	Generation  int64           `json:"execution_generation"`
	AdmissionID string          `json:"admission_id"`
	Raw         json.RawMessage `json:"-"`
}

// gatewayRequest is one request of the gateway. ID is the raw JSON string.
type gatewayRequest struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// errGatewayLost ends a request whose connection failed before its response
// arrived. The gateway may have run the request anyway.
var errGatewayLost = errors.New("the connection to the Hermes gateway was lost")

// errGatewayClosed refuses a request after close.
var errGatewayClosed = errors.New("the Hermes gateway connection is closed")

// The limits of the connection.
const (
	// gatewayReadLimit caps one frame. A snapshot carries the whole conversation.
	// Hermes's own client allows 8 MiB, and its page budget for a history is 3 MiB.
	gatewayReadLimit = 64 << 20
	// gatewayWriteTimeout limits one frame that the Worker writes. An attached
	// file travels in one frame.
	gatewayWriteTimeout = 30 * time.Second
	// Leave room for control replies when the handler is waiting on a request.
	// Exceeding this budget disconnects the stream so replay can catch up.
	gatewayQueueBytes = gatewayReadLimit
	// gatewayPingInterval is the time between two keep-alive requests.
	gatewayPingInterval = 30 * time.Second
	// The wait before a reconnect starts at gatewayFirstBackoff, doubles after each
	// failure, and stays at gatewayMaxBackoff. After gatewayReconnectLimit without
	// a connection the agent ends, and the user's next message starts it again.
	gatewayFirstBackoff   = 250 * time.Millisecond
	gatewayMaxBackoff     = 10 * time.Second
	gatewayReconnectLimit = 3 * time.Minute
)

// The handler dispatches events and requests in frame order. The reader
// and reconnect goroutine report connection state separately.
type gatewayHooks struct {
	event   func(gatewayEvent)
	request func(gatewayRequest)
	// resumed runs after a reconnect, before the agent's own requests continue. It
	// uses the socket that completed the handshake.
	resumed func(ctx context.Context, conn *websocket.Conn) error
	// failed reports that the client gave up.
	failed func(error)
}

// gatewayClient owns the connection of one agent.
type gatewayClient struct {
	// dial runs the attach command and opens one connection.
	dial    func(ctx context.Context) (*websocket.Conn, attachment, error)
	hooks   gatewayHooks
	clock   quartz.Clock
	agentID string
	timeout time.Duration

	wake        chan struct{}
	queue       []gatewayWork
	queuedBytes int
	workers     sync.WaitGroup

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	conn   *websocket.Conn
	// ready is closed while conn can take the agent's requests. A reconnect
	// replaces it.
	ready   chan struct{}
	closed  bool
	failure error
	nextID  int64
	pending map[int64]*pendingCall
	// instance identifies the gateway process of the current connection.
	instance  string
	profileID string
}

// pendingCall is one request that waits for its response. observe, when set,
// runs on the reader goroutine before any later frame is read.
type pendingCall struct {
	done    chan gatewayFrame
	observe func(json.RawMessage)
}

func newGatewayClient(agentID string, dial func(context.Context) (*websocket.Conn, attachment, error), hooks gatewayHooks, clock quartz.Clock, timeout time.Duration) *gatewayClient {
	return &gatewayClient{
		dial: dial, hooks: hooks, clock: clock, agentID: agentID, timeout: timeout,
		wake: make(chan struct{}, 1), ready: make(chan struct{}), pending: map[int64]*pendingCall{},
	}
}

// dialGateway returns the dialer of the installed CLI: a fresh ticket for each
// connection, and no Origin header, which the gateway refuses from a local client.
func dialGateway(cli hermesCLI, startTimeout time.Duration) func(context.Context) (*websocket.Conn, attachment, error) {
	return func(ctx context.Context) (*websocket.Conn, attachment, error) {
		verdict, err := cli.attach(ctx, startTimeout)
		if err != nil {
			return nil, attachment{}, err
		}
		address, err := verdict.endpoint()
		if err != nil {
			return nil, attachment{}, err
		}
		endpoint, err := providerkit.NewHTTPEndpoint(address.origin, nil)
		if err != nil {
			return nil, attachment{}, err
		}
		dialCtx, cancel := context.WithTimeout(ctx, gatewayWriteTimeout)
		defer cancel()
		conn, err := endpoint.OpenWebSocket(dialCtx, address.path, &websocket.DialOptions{Subprotocols: verdict.Protocols})
		if err != nil {
			return nil, attachment{}, fmt.Errorf("open the Hermes gateway connection: %w", err)
		}
		if conn.Subprotocol() != gatewaySubprotocol {
			_ = conn.CloseNow()
			return nil, attachment{}, errors.New("the Hermes gateway did not select " + gatewaySubprotocol)
		}
		return conn, verdict, nil
	}
}

// start opens the first connection. Every goroutine of the client runs until
// close runs or parent ends.
func (c *gatewayClient) start(parent, startup context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	c.mu.Lock()
	c.ctx, c.cancel = ctx, cancel
	c.mu.Unlock()
	conn, verdict, err := c.dial(startup)
	if err != nil {
		cancel()
		return err
	}
	if !c.adopt(conn, verdict) {
		cancel()
		return errGatewayClosed
	}
	c.workers.Add(2)
	go func() { defer c.workers.Done(); c.runHandler(ctx) }()
	go func() { defer c.workers.Done(); c.runReader(ctx, conn) }()
	if err := c.handshake(startup, conn); err != nil {
		c.close()
		return err
	}
	c.markReady(conn)
	c.workers.Go(func() { ; c.runKeepAlive(ctx) })
	return nil
}

func (c *gatewayClient) adopt(conn *websocket.Conn, verdict attachment) bool {
	conn.SetReadLimit(gatewayReadLimit)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = conn.CloseNow()
		return false
	}
	c.conn, c.instance, c.profileID = conn, verdict.Endpoint.InstanceID, verdict.Endpoint.ProfileID
	return true
}

// markReady lets the agent's requests through, while conn is still current.
func (c *gatewayClient) markReady(conn *websocket.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == conn && !isClosed(c.ready) {
		close(c.ready)
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// handshake declares what the Worker can answer, and checks that the gateway
// accepts the session source. Without the declaration the gateway fails a sudo
// password, a secret and a batch of questions at once.
func (c *gatewayClient) handshake(ctx context.Context, conn *websocket.Conn) error {
	if err := c.callNowObserved(ctx, conn, methodCapabilities, map[string]any{"server_requests": true}, nil, nil); err != nil {
		return err
	}
	var described struct {
		SessionCreate struct {
			Sources []string `json:"sources"`
		} `json:"session_create"`
	}
	if err := c.callNowObserved(ctx, conn, methodDescribe, map[string]any{}, &described, nil); err != nil {
		return err
	}
	if slices.Contains(described.SessionCreate.Sources, sessionSource) {
		return nil
	}
	return errors.New("this Hermes gateway does not accept a session of a local terminal client")
}

// close ends the client. It returns at once, and repeats are safe.
func (c *gatewayClient) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	cancel, conn := c.cancel, c.conn
	c.conn = nil
	pending := c.takePendingLocked()
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.CloseNow()
	}
	for _, call := range pending {
		close(call.done)
	}
}

// wait blocks until every goroutine of the client returned.
func (c *gatewayClient) wait() { c.workers.Wait() }

func (c *gatewayClient) takePendingLocked() map[int64]*pendingCall {
	pending := c.pending
	c.pending = map[int64]*pendingCall{}
	return pending
}

// profile returns the path of the profile home that the gateway serves.
func (c *gatewayClient) profile() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.profileID
}

// call sends one request and decodes its result into out, which may be nil. It
// waits for a reconnect that is in progress, within the deadline of ctx.
func (c *gatewayClient) call(ctx context.Context, method string, params, out any) error {
	return c.callObserved(ctx, method, params, out, nil)
}

// callObserved is call with an observer of the raw result, which runs before the
// client reads any later frame.
func (c *gatewayClient) callObserved(ctx context.Context, method string, params, out any, observe func(json.RawMessage)) error {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	for {
		conn, ready, err := c.usableConnection()
		if err != nil {
			return err
		}
		if conn != nil {
			return c.exchange(ctx, conn, method, params, out, observe)
		}
		select {
		case <-ready:
		case <-c.done():
			return errGatewayClosed
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", method, errGatewayLost)
		}
	}
}

// usableConnection returns the connection that can take the agent's requests. While
// no connection can, conn is nil, and ready closes at the next change. One lock covers
// the readiness and the connection: a caller that checks ready after it read the
// connection can see the end of a reconnect, and still hold the lost connection.
func (c *gatewayClient) usableConnection() (conn *websocket.Conn, ready <-chan struct{}, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.failure != nil:
		return nil, nil, c.failure
	case c.closed:
		return nil, nil, errGatewayClosed
	case !isClosed(c.ready):
		return nil, c.ready, nil
	default:
		return c.conn, c.ready, nil
	}
}

// callNowObserved sends a request on the connection being initialized.
func (c *gatewayClient) callNowObserved(ctx context.Context, conn *websocket.Conn, method string, params, out any, observe func(json.RawMessage)) error {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.exchange(ctx, conn, method, params, out, observe)
}

func (c *gatewayClient) done() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx == nil {
		return nil
	}
	return c.ctx.Done()
}

// withTimeout limits a request whose caller states no deadline.
func (c *gatewayClient) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, limited := ctx.Deadline(); limited || c.timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, c.timeout)
}

func (c *gatewayClient) exchange(ctx context.Context, conn *websocket.Conn, method string, params, out any, observe func(json.RawMessage)) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errGatewayClosed
	}
	if conn == nil || c.conn != conn {
		c.mu.Unlock()
		return errGatewayLost
	}
	c.nextID++
	id := c.nextID
	call := &pendingCall{done: make(chan gatewayFrame, 1), observe: observe}
	c.pending[id] = call
	c.mu.Unlock()
	if err := c.writeTo(conn, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.forget(id)
		return fmt.Errorf("%s: %w", method, err)
	}
	select {
	case frame, ok := <-call.done:
		if !ok {
			return fmt.Errorf("%s: %w", method, errGatewayLost)
		}
		if frame.Error != nil {
			frame.Error.method = method
			return frame.Error
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(frame.Result, out); err != nil {
			return fmt.Errorf("decode the Hermes result of %s: %w", method, err)
		}
		return nil
	case <-ctx.Done():
		c.forget(id)
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

func (c *gatewayClient) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// respond answers one request of the gateway.
func (c *gatewayClient) respond(id json.RawMessage, result any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

// refuse answers a request that the Worker does not support.
func (c *gatewayClient) refuse(id json.RawMessage) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
		"code": rpcMethodNotFound, "message": "LeapMux does not support this request",
	}})
}

// write sends one frame. The deadline comes from the client's context and never
// from the caller's: coder/websocket closes the whole connection when the
// context of a write ends, and the connection carries the agent's session.
func (c *gatewayClient) write(frame any) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	return c.writeTo(conn, frame)
}

func (c *gatewayClient) writeTo(conn *websocket.Conn, frame any) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return fmt.Errorf("encode a Hermes gateway frame: %w", err)
	}
	c.mu.Lock()
	closed, clientCtx := c.closed, c.ctx
	c.mu.Unlock()
	if closed {
		return errGatewayClosed
	}
	if conn == nil {
		return errGatewayLost
	}
	ctx, cancel := context.WithTimeout(clientCtx, gatewayWriteTimeout)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("%w: %w", errGatewayLost, err)
	}
	return nil
}

type gatewayWork struct {
	run   func()
	bytes int
}

// enqueue never waits for the handler. The handler can be waiting for an
// RPC response that only the reader can deliver.
func (c *gatewayClient) enqueue(work func()) bool { return c.queueFrame(0, work) }

func (c *gatewayClient) queueFrame(size int, work func()) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.queuedBytes+size > gatewayQueueBytes {
		return false
	}
	c.queue = append(c.queue, gatewayWork{work, size})
	c.queuedBytes += size
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return true
}

func (c *gatewayClient) runHandler(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		}
		for ctx.Err() == nil {
			c.mu.Lock()
			if len(c.queue) == 0 {
				c.mu.Unlock()
				break
			}
			work := c.queue[0]
			c.queue[0] = gatewayWork{}
			c.queue = c.queue[1:]
			c.queuedBytes -= work.bytes
			c.mu.Unlock()
			work.run()
		}
	}
}

// runKeepAlive sends a request that the gateway answers, so neither side holds
// a connection that died without notice.
func (c *gatewayClient) runKeepAlive(ctx context.Context) {
	ticker := c.clock.NewTicker(gatewayPingInterval, "hermes", "keep-alive")
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.mu.Lock()
			conn, ready := c.conn, isClosed(c.ready)
			c.mu.Unlock()
			if conn == nil || !ready {
				continue
			}
			if err := c.callNowObserved(ctx, conn, methodPing, map[string]any{}, nil, nil); err != nil && ctx.Err() == nil {
				if errors.Is(err, context.DeadlineExceeded) {
					_ = conn.CloseNow()
				}
				slog.Debug("hermes gateway keep-alive failed", "agent_id", c.agentID, "error", err)
			}
		}
	}
}

// runReader reads until the connection fails, then connects again. It returns
// when the client closes, or when no connection works for gatewayReconnectLimit.
func (c *gatewayClient) runReader(ctx context.Context, conn *websocket.Conn) {
	var retry reconnectBudget
	for {
		err := c.readFrames(ctx, conn)
		worked := c.dropConnection(conn)
		if ctx.Err() != nil || c.gaveUp() {
			return
		}
		if now := c.clock.Now(); worked || retry.backoff == 0 {
			retry = reconnectBudget{deadline: now.Add(gatewayReconnectLimit), backoff: gatewayFirstBackoff}
		} else if !now.Before(retry.deadline) {
			c.giveUp(fmt.Errorf("the Hermes gateway closes each new connection: %w", err))
			return
		}
		slog.Warn("hermes gateway connection lost; reconnecting", "agent_id", c.agentID, "error", err)
		next, err := c.reconnect(ctx, &retry)
		if err != nil {
			if ctx.Err() == nil {
				c.giveUp(fmt.Errorf("the Hermes gateway is not reachable: %w", err))
			}
			return
		}
		conn = next
	}
}

// reconnectBudget is the wait before the next attempt, and when the attempts end.
// A connection renews it only after it carried the session: a gateway that closes
// each new connection at once must not start the attach command without an end.
type reconnectBudget struct {
	deadline time.Time
	backoff  time.Duration
}

// dropConnection fails every request that waits on conn, and makes later
// requests wait for the next connection. It reports whether conn carried the
// session.
func (c *gatewayClient) dropConnection(conn *websocket.Conn) (worked bool) {
	_ = conn.CloseNow()
	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	if worked = isClosed(c.ready); worked {
		c.ready = make(chan struct{})
	}
	pending := c.takePendingLocked()
	c.mu.Unlock()
	for _, call := range pending {
		close(call.done)
	}
	return worked
}

func (c *gatewayClient) gaveUp() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failure != nil
}

func (c *gatewayClient) giveUp(err error) {
	c.mu.Lock()
	c.failure = err
	ready := c.ready
	if !isClosed(ready) {
		close(ready)
	}
	c.mu.Unlock()
	if c.hooks.failed != nil {
		c.hooks.failed(err)
	}
}

// reconnect opens a connection and makes it ready for the agent.
func (c *gatewayClient) reconnect(ctx context.Context, retry *reconnectBudget) (*websocket.Conn, error) {
	timer := c.clock.NewTimer(retry.backoff, "hermes", "reconnect")
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		retry.backoff = min(retry.backoff*2, gatewayMaxBackoff)
		conn, verdict, err := c.dial(ctx)
		if err == nil {
			if !c.adopt(conn, verdict) {
				return nil, errGatewayClosed
			}
			c.resume(ctx, conn)
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !c.clock.Now().Before(retry.deadline) {
			return nil, err
		}
		slog.Debug("hermes gateway reconnect failed", "agent_id", c.agentID, "error", err)
		timer.Reset(retry.backoff, "hermes", "reconnect")
	}
}

// resume restores the session on a new connection, beside the reader that
// delivers its responses. A lost connection makes the reader try again. A
// refusal of the gateway is final, for example for a session that another
// client deleted, so the client gives up.
func (c *gatewayClient) resume(ctx context.Context, conn *websocket.Conn) {
	c.workers.Go(func() {
		err := c.handshake(ctx, conn)
		if err == nil && c.hooks.resumed != nil {
			err = c.hooks.resumed(ctx, conn)
		}
		if err == nil {
			c.markReady(conn)
			return
		}
		if ctx.Err() == nil {
			slog.Warn("hermes gateway session did not resume", "agent_id", c.agentID, "error", err)
			if _, refused := refusalReason(err); refused {
				c.giveUp(err)
			}
		}
		_ = conn.CloseNow()
	})
}

// readFrames reads until the connection fails.
func (c *gatewayClient) readFrames(ctx context.Context, conn *websocket.Conn) error {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var frame gatewayFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			slog.Warn("hermes gateway sent a frame that is not JSON-RPC", "agent_id", c.agentID, "error", err)
			continue
		}
		switch {
		case frame.Method == "":
			c.deliver(frame)
		case frame.Method == "event":
			event, ok := decodeEvent(frame.Params)
			if !ok {
				slog.Warn("hermes gateway sent an event that cannot be read", "agent_id", c.agentID)
				continue
			}
			if !c.queueFrame(len(data), func() { c.hooks.event(event) }) {
				return errors.New("the Hermes event queue is full or closed")
			}
		case len(frame.ID) > 0:
			request := gatewayRequest{ID: frame.ID, Method: frame.Method, Params: frame.Params}
			if !c.queueFrame(len(data), func() { c.hooks.request(request) }) {
				return errors.New("the Hermes request queue is full or closed")
			}
		default:
			slog.Debug("hermes gateway sent an unknown notification", "agent_id", c.agentID, "method", frame.Method)
		}
	}
}

func decodeEvent(raw json.RawMessage) (gatewayEvent, bool) {
	var event gatewayEvent
	if json.Unmarshal(raw, &event) != nil || event.Type == "" {
		return gatewayEvent{}, false
	}
	event.Raw = raw
	return event, true
}

// deliver hands a response to the request that waits for it.
func (c *gatewayClient) deliver(frame gatewayFrame) {
	var id int64
	if json.Unmarshal(frame.ID, &id) != nil {
		slog.Warn("hermes gateway sent a response to an unknown request", "agent_id", c.agentID)
		return
	}
	c.mu.Lock()
	call := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if call == nil {
		return
	}
	if call.observe != nil && frame.Error == nil {
		call.observe(frame.Result)
	}
	call.done <- frame
}

// giveUp also closes ready. The connection can still exist until the
// failure callback returns, so readiness alone cannot prove membership.
func (c *gatewayClient) binding() (agent.GatewayBinding, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.conn == nil || c.ctx == nil || c.ctx.Err() != nil || c.failure != nil || !isClosed(c.ready) || c.profileID == "" || c.instance == "" {
		return agent.GatewayBinding{}, false
	}
	return agent.GatewayBinding{InstanceID: c.instance, ProfileID: c.profileID}, true
}
