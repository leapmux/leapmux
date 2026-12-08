// Package cdp speaks the Chrome DevTools Protocol to a browser that the Worker
// started with --remote-debugging-pipe.
//
// DecodeEvent and Call decode with cdproto's JSON layer, the one that its
// generated types are written for.
//
// Each message is one JSON object followed by a NUL byte. One connection
// multiplexes flat sessions (Target.setAutoAttach with flatten: true): a
// command or an event that belongs to a target carries its sessionId, and the
// browser's own messages carry none.
//
// The package owns only the transport and the routing. The typed parameters
// and results come from github.com/chromedp/cdproto, and every policy lives in
// the browser package above it.
package cdp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	cdpjson "github.com/chromedp/cdproto/cdp/jsonv2"
)

// MaxMessageBytes is the largest message that the connection accepts. A
// larger one fails the connection: a screenshot of a very large page is the
// biggest legitimate message, and the screenshot path caps it far below this.
const MaxMessageBytes = 256 << 20

const (
	maxQueuedEvents     = 16_384
	maxQueuedEventBytes = 32 << 20
)

var errEventQueueFull = errors.New("cdp: event stream queue limit exceeded")

// ErrClosed is the error of a call on a connection that ended.
var ErrClosed = errors.New("cdp: connection closed")

// Error is a command that the browser answered with an error.
type Error struct {
	Code    int64
	Message string
	Data    string
}

func (e *Error) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("cdp: %s (%d): %s", e.Message, e.Code, e.Data)
	}
	return fmt.Sprintf("cdp: %s (%d)", e.Message, e.Code)
}

// DecodeEvent decodes an event's parameters into out, usually a cdproto
// event type.
func DecodeEvent(event Event, out any) error { return cdpjson.Unmarshal(event.Params, out) }

// Event is one event that the browser sent. A stream that StartTo uses also carries call
// responses. A response has a nonzero ID and empty Method and Params.
type Event struct {
	// SessionID is the session of the target that sent it; empty for the
	// browser itself.
	SessionID string
	Method    string
	Params    json.RawMessage

	// ID is the id that StartTo returned for the call; 0 for an event.
	ID int64
	// Result is the result of a response that succeeded.
	Result json.RawMessage
	// Err is the browser's error of a response that failed; nil otherwise.
	Err *Error
}

// IsResponse reports whether the event is the response of a call that
// StartTo wrote.
func (e Event) IsResponse() bool { return e.ID != 0 }

type outgoing struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type writeRequest struct {
	ctx     context.Context
	stop    <-chan struct{}
	payload []byte
	done    chan error
}

type incoming struct {
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	SessionID string          `json:"sessionId"`
	Error     *struct {
		Code    int64           `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

type response struct {
	result json.RawMessage
	err    error
}

// pendingCall is where the response of a call goes: the reply channel of a
// call that Start wrote, or the stream of a call that StartTo wrote.
type pendingCall struct {
	reply  chan response
	stream *EventStream
}

// Conn is one CDP connection over two pipes. Its methods are safe for
// concurrent use.
type Conn struct {
	r io.ReadCloser
	w io.WriteCloser

	// writes hands each message to the sole writer. A cancelled sender can
	// leave without waiting for a previous write to finish.
	writes chan writeRequest

	mu      sync.Mutex
	nextID  int64
	pending map[int64]pendingCall
	// streams lists, for each session, the streams that follow it. A stream
	// can follow several sessions.
	streams map[string][]*EventStream
	// subscribers owns the streams even when they follow no session.
	subscribers map[*EventStream]struct{}
	err         error

	done      chan struct{}
	closeOnce sync.Once

	// maxMessage is MaxMessageBytes; a test lowers it.
	maxMessage int

	// dispatchStreams is a reusable scratch buffer owned by readLoop's
	// dispatch path so incoming events do not allocate per message.
	dispatchStreams []*EventStream
}

// NewConn starts reading r. Writes go to w. The connection owns both and
// closes them when it ends.
func NewConn(r io.ReadCloser, w io.WriteCloser) *Conn {
	return newConn(r, w, MaxMessageBytes)
}

func newConn(r io.ReadCloser, w io.WriteCloser, maxMessage int) *Conn {
	c := &Conn{
		r:           r,
		w:           w,
		writes:      make(chan writeRequest),
		pending:     make(map[int64]pendingCall),
		streams:     make(map[string][]*EventStream),
		subscribers: make(map[*EventStream]struct{}),
		done:        make(chan struct{}),
		maxMessage:  maxMessage,
	}
	go c.readLoop()
	go c.writeLoop()
	return c
}

// Done is closed when the connection ends: Close, a read or write failure, or
// a message that breaks the framing.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err returns why the connection ended, or nil while it runs.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection. Every pending call fails with ErrClosed, and every
// event stream ends. Close may run more than once.
func (c *Conn) Close() error {
	c.fail(ErrClosed)
	return nil
}

// Call sends method with params to the session (empty for the browser) and
// waits for the response, the end of ctx, or the end of the connection. A
// non-nil result receives the response's result. A browser error returns an
// *Error. When ctx ends first, the call forgets its id, so a late response is
// dropped instead of reaching another call.
func (c *Conn) Call(ctx context.Context, sessionID, method string, params, result any) error {
	return c.CallUntil(ctx, nil, sessionID, method, params, result)
}

// CallUntil also stops when stop closes. The writer skips a stopped command
// that it has yet to begin and finishes the framing of a write already underway.
func (c *Conn) CallUntil(ctx context.Context, stop <-chan struct{}, sessionID, method string, params, result any) error {
	pending, err := c.start(ctx, stop, sessionID, method, params)
	if err != nil {
		return err
	}
	return pending.WaitUntil(ctx, stop, result)
}

// Pending is a call whose message the connection wrote and whose response
// it has not read yet.
type Pending struct {
	c      *Conn
	id     int64
	method string
	reply  chan response
}

// Start writes a call and returns without waiting for its response; Wait
// reads the response. The calls that one goroutine starts reach the browser
// in that order, so a goroutine can send a sequence that the browser must
// process in order without waiting for each answer. A target that waits for
// its debugger needs that: it answers Runtime.enable only after
// Runtime.runIfWaitingForDebugger lets it run.
func (c *Conn) Start(sessionID, method string, params any) (*Pending, error) {
	return c.StartContext(context.Background(), sessionID, method, params)
}

// StartContext is Start with a context for queueing and writing the command.
func (c *Conn) StartContext(ctx context.Context, sessionID, method string, params any) (*Pending, error) {
	return c.start(ctx, nil, sessionID, method, params)
}

// StartUntil is StartContext that also stops with ErrStopped when stop closes.
func (c *Conn) StartUntil(ctx context.Context, stop <-chan struct{}, sessionID, method string, params any) (*Pending, error) {
	return c.start(ctx, stop, sessionID, method, params)
}

func (c *Conn) start(ctx context.Context, stop <-chan struct{}, sessionID, method string, params any) (*Pending, error) {
	reply := make(chan response, 1)
	id, err := c.send(ctx, stop, pendingCall{reply: reply}, sessionID, method, params)
	if err != nil {
		return nil, err
	}
	return &Pending{c: c, id: id, method: method, reply: reply}, nil
}

// StartTo writes a call whose response the stream s receives, as an Event
// whose ID is the id that StartTo returns. The connection's reader puts
// the response into s in the order of the connection, among the events of
// the sessions that s follows, so a caller that relays both keeps the order
// in which the browser sent them. A response that arrives after s closed is
// dropped. params may be a json.RawMessage, which is written as it is.
func (c *Conn) StartTo(ctx context.Context, s *EventStream, sessionID, method string, params any) (int64, error) {
	if s == nil || s.conn != c {
		return 0, errors.New("cdp: the event stream belongs to a different connection or is missing")
	}
	return c.send(ctx, s.done, pendingCall{stream: s}, sessionID, method, params)
}

// send registers the call's destination, then writes the call.
func (c *Conn) send(ctx context.Context, stop <-chan struct{}, call pendingCall, sessionID, method string, params any) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return 0, err
	}
	if signalClosed(stop) {
		c.mu.Unlock()
		return 0, ErrStopped
	}
	c.nextID++
	id := c.nextID
	c.pending[id] = call
	c.mu.Unlock()

	if err := c.write(ctx, stop, outgoing{ID: id, Method: method, Params: params, SessionID: sessionID}); err != nil {
		c.forget(id)
		return 0, err
	}
	return id, nil
}

// ErrStopped reports that a call stopped when its stop channel closed.
var ErrStopped = errors.New("cdp: the wait for the response stopped")

// Wait waits for the call's response, the end of ctx, or the end of the
// connection, with Call's rules.
func (p *Pending) Wait(ctx context.Context, result any) error {
	return p.WaitUntil(ctx, nil, result)
}

// WaitUntil is Wait that also ends, with ErrStopped, when stop closes. The
// call's id is forgotten then, so its late response reaches no other call.
func (p *Pending) WaitUntil(ctx context.Context, stop <-chan struct{}, result any) error {
	select {
	case resp := <-p.reply:
		if signalClosed(stop) {
			return ErrStopped
		}
		if resp.err != nil {
			return resp.err
		}
		if result != nil && len(resp.result) > 0 {
			if err := cdpjson.Unmarshal(resp.result, result); err != nil {
				return fmt.Errorf("cdp: decode the result of %s: %w", p.method, err)
			}
		}
		return nil
	case <-ctx.Done():
		p.c.forget(p.id)
		return ctx.Err()
	case <-stop:
		p.c.forget(p.id)
		return ErrStopped
	case <-p.c.done:
		p.c.forget(p.id)
		return p.c.Err()
	}
}

// Forget removes a pending call from the connection's table without waiting
// for its reply, for callers that abort before calling Wait.
func (p *Pending) Forget() {
	if p != nil && p.c != nil {
		p.c.forget(p.id)
	}
}

func (c *Conn) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func signalClosed(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	default:
		return false
	}
}

func (c *Conn) write(ctx context.Context, stop <-chan struct{}, msg outgoing) error {
	// cdproto's JSON layer, not encoding/json: a cdproto type can hold a raw
	// JSON value (runtime.CallArgument.Value), which encoding/json would
	// write as base64.
	payload, err := cdpjson.Marshal(msg)
	if err != nil {
		return fmt.Errorf("cdp: encode %s: %w", msg.Method, err)
	}
	req := writeRequest{ctx: ctx, stop: stop, payload: append(payload, 0), done: make(chan error, 1)}
	select {
	case c.writes <- req:
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
		return ErrStopped
	case <-c.done:
		return c.Err()
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
		return ErrStopped
	case <-c.done:
		return c.Err()
	}
}

func (c *Conn) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case req := <-c.writes:
			if err := req.ctx.Err(); err != nil {
				req.done <- err
				continue
			}
			if signalClosed(req.stop) {
				req.done <- ErrStopped
				continue
			}
			// Once the writer begins a frame, finish it even if its
			// caller cancelled. The next frame needs the NUL separator.
			n, err := c.w.Write(req.payload)
			if err == nil && n != len(req.payload) {
				err = io.ErrShortWrite
			}
			if err != nil {
				if errors.Is(err, io.ErrClosedPipe) || isPeerPipeClosed(err) {
					err = fmt.Errorf("%w: %w", ErrClosed, err)
				}
				err = fmt.Errorf("cdp: write: %w", err)
				c.fail(err)
			}
			req.done <- err
		}
	}
}

// Subscribe returns a stream of the events of one session (empty for the
// browser). Several streams of one session each receive every event. The
// reader never waits for a subscriber. If its queue fills, the connection
// ends with an error. Follow adds the events of another session to the stream.
func (c *Conn) Subscribe(sessionID string) *EventStream {
	return c.SubscribeWithOverflow(sessionID, nil)
}

// SubscribeWithOverflow returns a stream like Subscribe, with an optional
// per-stream overflow callback. When onOverflow is non-nil and the stream's
// queue fills, only this stream ends and unsubscribes while onOverflow runs
// asynchronously, leaving the shared connection and every other stream intact.
func (c *Conn) SubscribeWithOverflow(sessionID string, onOverflow func()) *EventStream {
	s := &EventStream{
		conn:       c,
		sessions:   map[string]struct{}{},
		notify:     make(chan struct{}, 1),
		done:       make(chan struct{}),
		onOverflow: onOverflow,
	}
	c.mu.Lock()
	if c.err != nil {
		s.end(false)
	} else {
		c.subscribers[s] = struct{}{}
		c.followLocked(s, sessionID)
	}
	c.mu.Unlock()
	return s
}

// followLocked lists s among the streams of sessionID, once.
func (c *Conn) followLocked(s *EventStream, sessionID string) {
	if _, ok := s.sessions[sessionID]; ok {
		return
	}
	s.sessions[sessionID] = struct{}{}
	c.streams[sessionID] = append(c.streams[sessionID], s)
}

// unfollowLocked takes s out of the streams of sessionID.
func (c *Conn) unfollowLocked(s *EventStream, sessionID string) {
	if _, ok := s.sessions[sessionID]; !ok {
		return
	}
	delete(s.sessions, sessionID)
	list := c.streams[sessionID]
	for i, candidate := range list {
		if candidate == s {
			list = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(c.streams, sessionID)
	} else {
		c.streams[sessionID] = list
	}
}

// unsubscribe takes s out of every session that it follows, and forgets
// the calls whose responses go to it, so their late responses reach nothing.
func (c *Conn) unsubscribe(s *EventStream) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		// fail already dropped every stream and every pending call.
		return
	}
	delete(c.subscribers, s)
	for sessionID := range s.sessions {
		c.unfollowLocked(s, sessionID)
	}
	for id, call := range c.pending {
		if call.stream == s {
			delete(c.pending, id)
		}
	}
}

// fail ends the connection with err, once: it fails every pending call, ends
// every stream, and closes both pipes.
func (c *Conn) fail(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		pending := c.pending
		c.pending = nil
		subscribers := c.subscribers
		c.subscribers = nil
		c.streams = nil
		c.mu.Unlock()
		close(c.done)
		for _, call := range pending {
			// A call of StartTo needs nothing: its stream ends below.
			if call.reply != nil {
				call.reply <- response{err: err}
			}
		}
		for s := range subscribers {
			s.end(false)
		}
		_ = c.w.Close()
		_ = c.r.Close()
	})
}

func (c *Conn) readLoop() {
	reader := bufio.NewReaderSize(c.r, 64<<10)
	var message []byte
	for {
		chunk, err := reader.ReadSlice(0)
		// +1 for the NUL that ends a message.
		if len(message)+len(chunk) > c.maxMessage+1 {
			c.fail(fmt.Errorf("cdp: a message is larger than %d bytes", c.maxMessage))
			return
		}
		message = append(message, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = ErrClosed
			}
			c.fail(fmt.Errorf("cdp: read: %w", err))
			return
		}
		c.dispatch(bytes.TrimSuffix(message, []byte{0}))
		// Keep a small buffer for the next message, but never pin the memory
		// of a rare large one, such as a full-page screenshot.
		if cap(message) > 1<<20 {
			message = nil
		} else {
			message = message[:0]
		}
	}
}

func (c *Conn) dispatch(raw []byte) {
	var msg incoming
	if err := json.Unmarshal(raw, &msg); err != nil {
		c.fail(fmt.Errorf("cdp: decode a message: %w", err))
		return
	}
	if msg.ID != 0 {
		c.mu.Lock()
		call, ok := c.pending[msg.ID]
		delete(c.pending, msg.ID)
		c.mu.Unlock()
		if !ok {
			// The caller gave up; nothing waits for this response.
			return
		}
		var cdpErr *Error
		if msg.Error != nil {
			cdpErr = &Error{
				Code:    msg.Error.Code,
				Message: msg.Error.Message,
				Data:    decodeErrorData(msg.Error.Data),
			}
		}
		// Unmarshal already gave each RawMessage its own copy of the bytes.
		result := msg.Result
		if cdpErr != nil {
			result = nil
		}
		if call.stream != nil {
			c.push(call.stream, Event{SessionID: msg.SessionID, ID: msg.ID, Result: result, Err: cdpErr})
			return
		}
		if cdpErr != nil {
			call.reply <- response{err: cdpErr}
			return
		}
		call.reply <- response{result: result}
		return
	}
	if msg.Method == "" {
		return
	}
	event := Event{SessionID: msg.SessionID, Method: msg.Method, Params: msg.Params}
	c.mu.Lock()
	c.dispatchStreams = append(c.dispatchStreams[:0], c.streams[msg.SessionID]...)
	streams := c.dispatchStreams
	c.mu.Unlock()
	for _, s := range streams {
		if !c.push(s, event) {
			break
		}
	}
	clear(streams)
	c.dispatchStreams = streams[:0]
}

// decodeErrorData converts a JSON-RPC error.data value into a string without
// rejecting non-string payloads such as objects, arrays, or numbers.
func decodeErrorData(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return text
	}
	return string(trimmed)
}

func (c *Conn) push(s *EventStream, event Event) bool {
	if s.push(event) {
		return true
	}
	if s.onOverflow != nil {
		s.endOverflow()
		c.unsubscribe(s)
		s.overflowOnce.Do(func() { go s.onOverflow() })
		return true
	}
	s.end(true)
	c.fail(errEventQueueFull)
	return false
}

// EventStream is the events of the sessions that it follows, and the
// responses of the calls that StartTo sent to it, in the order the browser
// sent them, through a queue that never blocks the connection's reader.
type EventStream struct {
	conn *Conn
	// sessions are the sessions that the stream follows; the connection's
	// mutex guards it.
	sessions map[string]struct{}

	onOverflow   func()
	overflowOnce sync.Once

	mu         sync.Mutex
	queue      []Event
	head       int
	count      int
	queueBytes int
	overflowed bool
	notify     chan struct{}
	done       chan struct{}
}

// Follow adds the events of a session to the stream, from the next message
// that the connection reads. It does nothing on a stream that ended.
func (s *EventStream) Follow(sessionID string) {
	c := s.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || signalClosed(s.done) {
		return
	}
	c.followLocked(s, sessionID)
}

// Unfollow stops the events of a session. The events that the stream
// already queued stay in it.
func (s *EventStream) Unfollow(sessionID string) {
	c := s.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	c.unfollowLocked(s, sessionID)
}

func (e Event) payloadBytes() int {
	size := len(e.Method) + len(e.SessionID) + len(e.Params) + len(e.Result)
	if e.Err != nil {
		size += len(e.Err.Message) + len(e.Err.Data)
	}
	return size
}

// maxRetainedEventQueueCap caps the ring buffer kept after draining so a
// large burst does not pin memory once the stream goes idle.
const maxRetainedEventQueueCap = 256

// push returns false when delivering an event would exhaust the queue. An
// empty stream can take one large response up to the transport message limit.
func (s *EventStream) push(event Event) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if signalClosed(s.done) {
		return true
	}
	size := event.payloadBytes()
	if s.count >= maxQueuedEvents || (s.count > 0 && s.queueBytes+size > min(maxQueuedEventBytes, s.conn.maxMessage)) {
		return false
	}
	if s.count == len(s.queue) {
		nextCap := min(max(8, len(s.queue)*2), maxQueuedEvents)
		grown := make([]Event, nextCap)
		if s.count > 0 {
			first := copy(grown, s.queue[s.head:])
			copy(grown[first:], s.queue[:s.head])
		}
		s.queue = grown
		s.head = 0
	}
	tail := (s.head + s.count) % len(s.queue)
	s.queue[tail] = event
	s.count++
	s.queueBytes += size
	s.wake()
	return true
}

func (s *EventStream) end(dropQueue bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if dropQueue {
		s.queue = nil
		s.head = 0
		s.count = 0
		s.queueBytes = 0
	}
	if !signalClosed(s.done) {
		close(s.done)
	}
}

func (s *EventStream) endOverflow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overflowed = true
	s.queue = nil
	s.head = 0
	s.count = 0
	s.queueBytes = 0
	if !signalClosed(s.done) {
		close(s.done)
	}
}

// Overflowed reports whether this stream ended because its queue filled.
func (s *EventStream) Overflowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overflowed
}

func (s *EventStream) wake() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// Next returns the next event. It returns false when the stream ended (Close,
// or the end of the connection) and the queue is empty, or when ctx ends.
func (s *EventStream) Next(ctx context.Context) (Event, bool) {
	for {
		s.mu.Lock()
		if event, ok := s.popLocked(); ok {
			s.mu.Unlock()
			return event, true
		}
		ended := signalClosed(s.done)
		s.mu.Unlock()
		if ended {
			return Event{}, false
		}
		select {
		case <-s.notify:
		case <-s.done:
		case <-ctx.Done():
			return Event{}, false
		}
	}
}

// TryNext returns the oldest queued event without waiting; false when none
// is queued.
func (s *EventStream) TryNext() (Event, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.popLocked()
}

func (s *EventStream) popLocked() (Event, bool) {
	if s.count == 0 {
		return Event{}, false
	}
	event := s.queue[s.head]
	s.queue[s.head] = Event{}
	s.head = (s.head + 1) % len(s.queue)
	s.count--
	s.queueBytes -= event.payloadBytes()
	if s.count == 0 {
		s.head = 0
		if len(s.queue) > maxRetainedEventQueueCap {
			s.queue = nil
		}
	}
	return event, true
}

// Close ends the stream and drops its queue. The connection stops delivering
// to it, and forgets the calls whose responses go to it.
func (s *EventStream) Close() {
	// ended is set first: a Follow that runs during the close then adds
	// nothing that the unsubscribe below would miss.
	s.end(true)
	s.conn.unsubscribe(s)
}
