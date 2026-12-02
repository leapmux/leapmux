// Package mux implements a framed binary stream multiplexer over SSH stdio
// with flow control, half-close, deadlines, keepalive, and JSON control frames.
package mux

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"sync"
	"time"

	"github.com/coder/quartz"
)

const (
	// ProtocolVersion is the binary framing version byte.
	ProtocolVersion uint8 = 1

	// HeaderSize is the fixed big-endian frame header length in bytes.
	HeaderSize = 11

	// MaxPayloadLen is the maximum permitted frame payload size in bytes.
	MaxPayloadLen = 65536

	// InitialWindow is the per-stream initial receive credit window in bytes.
	InitialWindow = 256 * 1024

	// maxSendWindow caps the per-stream flow-control credit to prevent signed
	// overflow and unbounded outbound queueing.
	maxSendWindow = 64 * 1024 * 1024

	// windowUpdateThreshold triggers a FrameWindowUpdate after this many bytes
	// are consumed by the local reader.
	windowUpdateThreshold = 32 * 1024

	// DefaultMaxPreambleBytes caps login-banner preamble discarded before the
	// mux sentinel line.
	DefaultMaxPreambleBytes = 64 * 1024

	// DefaultKeepaliveInterval is the default interval between FramePing probes.
	DefaultKeepaliveInterval = 15 * time.Second

	// DefaultKeepaliveTimeout closes the session when no frame arrives within
	// this duration.
	DefaultKeepaliveTimeout = 45 * time.Second

	// KeepalivePingTimerTag identifies the keepalive ping ticker to quartz.Mock.
	KeepalivePingTimerTag = "mux-keepalive-ping"

	// KeepaliveTimeoutTimerTag identifies the keepalive timeout timer to quartz.Mock.
	KeepaliveTimeoutTimerTag = "mux-keepalive-timeout"

	// StreamReadDeadlineTimerTag identifies stream read deadline timers to quartz.Mock.
	StreamReadDeadlineTimerTag = "mux-stream-read-deadline"

	// StreamWriteDeadlineTimerTag identifies stream write deadline timers to quartz.Mock.
	StreamWriteDeadlineTimerTag = "mux-stream-write-deadline"
)

// Frame types on the mux wire.
const (
	FrameOpen         uint8 = 0x01
	FrameOpenAck      uint8 = 0x02
	FrameData         uint8 = 0x03
	FrameWindowUpdate uint8 = 0x04
	FrameHalfClose    uint8 = 0x05
	FrameClose        uint8 = 0x06
	FramePing         uint8 = 0x07
	FramePong         uint8 = 0x08
	FrameControl      uint8 = 0x09
)

// FrameOpenAck flags.
const (
	FlagOK     uint8 = 0x00
	FlagReject uint8 = 0x01
)

var (
	// ErrSessionClosed reports that the mux session has closed.
	ErrSessionClosed = errors.New("mux: session closed")
	// ErrStreamClosed reports that the stream has closed.
	ErrStreamClosed = errors.New("mux: stream closed")
	// ErrProtocol reports a framing or state violation from the peer.
	ErrProtocol = errors.New("mux: protocol error")
	// ErrPreambleExceeded reports that the preamble exceeded the byte cap.
	ErrPreambleExceeded = errors.New("mux: preamble exceeded limit")
	// ErrPayloadTooLarge reports a frame payload larger than MaxPayloadLen.
	ErrPayloadTooLarge = errors.New("mux: payload exceeds maximum size")
	// ErrKeepaliveTimeout reports that the peer stopped sending frames.
	ErrKeepaliveTimeout = errors.New("mux: keepalive timeout")
)

// SkipPreamble discards up to maxBytes of remote shell output until a line
// starting with sentinel is read, returning the remainder of that line
// (without trailing CR/LF) and a buffered reader positioned at byte 0 of
// binary framing.
func SkipPreamble(r io.Reader, sentinel string, maxBytes int) ([]byte, io.Reader, error) {
	if sentinel == "" {
		return nil, nil, fmt.Errorf("%w: empty sentinel", ErrProtocol)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxPreambleBytes
	}
	br := bufio.NewReaderSize(r, 8192)
	var (
		total int
		line  []byte
	)
	sentinelBytes := []byte(sentinel)
	for {
		b, err := br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(line) > 0 && bytes.HasPrefix(line, sentinelBytes) {
					meta := bytes.TrimSuffix(line[len(sentinelBytes):], []byte{'\r'})
					return append([]byte(nil), meta...), br, nil
				}
				return nil, nil, fmt.Errorf("%w: sentinel %q not found before EOF: %w", ErrProtocol, sentinel, io.ErrUnexpectedEOF)
			}
			return nil, nil, err
		}
		total++
		if b == '\n' {
			if bytes.HasPrefix(line, sentinelBytes) {
				meta := bytes.TrimSuffix(line[len(sentinelBytes):], []byte{'\r'})
				return append([]byte(nil), meta...), br, nil
			}
			line = line[:0]
		} else {
			line = append(line, b)
		}
		if total > maxBytes {
			return nil, nil, fmt.Errorf("%w (%d bytes)", ErrPreambleExceeded, maxBytes)
		}
	}
}

// Config configures a mux Session.
type Config struct {
	// IsServer assigns odd StreamIDs (1, 3, 5, ...) for streams opened by this
	// endpoint (remote _ssh-bridge). When false, this endpoint assigns even
	// StreamIDs (2, 4, 6, ...).
	IsServer bool

	// Clock supplies time for keepalive and stream deadlines. Defaults to
	// quartz.NewReal().
	Clock quartz.Clock

	// KeepaliveInterval controls how often FramePing is sent. Zero uses
	// DefaultKeepaliveInterval; negative disables keepalive.
	KeepaliveInterval time.Duration

	// KeepaliveTimeout closes the session if no frame arrives for this
	// duration. Zero uses DefaultKeepaliveTimeout; negative disables keepalive.
	KeepaliveTimeout time.Duration

	// Closer is optionally closed when the Session closes, unblocking the
	// reader and writer.
	Closer io.Closer

	// OnControl receives each FrameControl payload (StreamID 0) in FIFO order.
	// Callbacks must not block waiting on Session.Done because readLoop drains
	// control callbacks before closing Done on EOF or read error.
	OnControl func(payload []byte)
}

const maxIdleFrameQueueCap = 64

var (
	payloadPool4K  = sync.Pool{New: func() any { b := make([]byte, 4*1024); return &b }}
	payloadPool32K = sync.Pool{New: func() any { b := make([]byte, 32*1024); return &b }}
	payloadPool64K = sync.Pool{New: func() any { b := make([]byte, MaxPayloadLen); return &b }}
)

func borrowPayloadBuf(n int) (*[]byte, []byte) {
	var bp *[]byte
	switch {
	case n <= 4*1024:
		bp = payloadPool4K.Get().(*[]byte)
	case n <= 32*1024:
		bp = payloadPool32K.Get().(*[]byte)
	default:
		bp = payloadPool64K.Get().(*[]byte)
	}
	return bp, (*bp)[:n]
}

func releasePayloadBuf(bp *[]byte) {
	if bp == nil {
		return
	}
	switch cap(*bp) {
	case 4 * 1024:
		payloadPool4K.Put(bp)
	case 32 * 1024:
		payloadPool32K.Put(bp)
	case MaxPayloadLen:
		payloadPool64K.Put(bp)
	}
}

type frame struct {
	frameType uint8
	flags     uint8
	streamID  uint32
	payload   []byte
	pooledBuf *[]byte
	priority  bool
	flushed   chan error
}

type frameQueue struct {
	items []frame
	head  int
}

func (q *frameQueue) push(f frame) {
	q.items = append(q.items, f)
}

func (q *frameQueue) pop() (frame, bool) {
	if q.head >= len(q.items) {
		return frame{}, false
	}
	f := q.items[q.head]
	q.items[q.head] = frame{}
	q.head++
	if q.head == len(q.items) {
		if cap(q.items) > maxIdleFrameQueueCap {
			q.items = nil
		} else {
			q.items = q.items[:0]
		}
		q.head = 0
	} else if q.head >= maxIdleFrameQueueCap && q.head*2 >= len(q.items) {
		n := copy(q.items, q.items[q.head:])
		clear(q.items[n:])
		q.items = q.items[:n]
		q.head = 0
	}
	return f, true
}

func (q *frameQueue) drain(release func(frame)) {
	for q.head < len(q.items) {
		f := q.items[q.head]
		q.items[q.head] = frame{}
		q.head++
		release(f)
	}
	q.items = nil
	q.head = 0
}

// Session multiplexes bidirectional streams and control frames over a single
// byte stream. Session satisfies net.Listener.
type Session struct {
	r                 io.Reader
	w                 io.Writer
	closer            io.Closer
	isServer          bool
	clock             quartz.Clock
	keepaliveInterval time.Duration
	keepaliveTimeout  time.Duration
	onControl         func([]byte)

	mu          sync.Mutex
	closed      bool
	closeErr    error
	nextID      uint32
	streams     map[uint32]*Stream
	openWaiters map[uint32]chan error

	outMu     sync.Mutex
	hiOut     frameQueue
	loOut     frameQueue
	outNotify chan struct{}

	acceptCh   chan *Stream
	controlCh  chan []byte
	activityCh chan struct{}
	doneCh     chan struct{}
	closeOnce  sync.Once

	bgWG      sync.WaitGroup
	controlWG sync.WaitGroup
}

// New creates and starts a mux Session over r and w.
func New(r io.Reader, w io.Writer, cfg Config) *Session {
	clk := cfg.Clock
	if clk == nil {
		clk = quartz.NewReal()
	}
	interval := cfg.KeepaliveInterval
	if interval == 0 {
		interval = DefaultKeepaliveInterval
	}
	timeout := cfg.KeepaliveTimeout
	if timeout == 0 {
		timeout = DefaultKeepaliveTimeout
	}
	var startID uint32 = 2
	if cfg.IsServer {
		startID = 1
	}

	s := &Session{
		r:                 r,
		w:                 w,
		closer:            cfg.Closer,
		isServer:          cfg.IsServer,
		clock:             clk,
		keepaliveInterval: interval,
		keepaliveTimeout:  timeout,
		onControl:         cfg.OnControl,
		nextID:            startID,
		streams:           make(map[uint32]*Stream),
		openWaiters:       make(map[uint32]chan error),
		outNotify:         make(chan struct{}, 1),
		acceptCh:          make(chan *Stream, 64),
		controlCh:         make(chan []byte, 64),
		activityCh:        make(chan struct{}, 1),
		doneCh:            make(chan struct{}),
	}

	if s.onControl != nil {
		s.controlWG.Add(1)
		go s.controlLoop()
	}

	s.bgWG.Add(2)
	go s.writeLoop()
	go s.readLoop()

	if s.keepaliveInterval > 0 && s.keepaliveTimeout > 0 {
		s.bgWG.Add(1)
		go s.keepaliveLoop()
	}

	return s
}

// Done returns a channel closed when the Session terminates.
func (s *Session) Done() <-chan struct{} {
	return s.doneCh
}

// Err returns the error that closed the Session, or nil if still open.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}

// Addr implements net.Listener.
func (s *Session) Addr() net.Addr {
	return muxAddr{}
}

// Accept implements net.Listener, returning the next peer-initiated stream.
func (s *Session) Accept() (net.Conn, error) {
	select {
	case st := <-s.acceptCh:
		return st, nil
	case <-s.doneCh:
		return nil, s.closedError()
	}
}

// Open opens a new stream to the peer and waits for FrameOpenAck.
func (s *Session) Open(ctx context.Context) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		err := s.closeErr
		s.mu.Unlock()
		if err == nil {
			err = ErrSessionClosed
		}
		return nil, err
	}
	id := s.nextID
	s.nextID += 2
	st := newStream(s, id)
	waiter := make(chan error, 1)
	s.streams[id] = st
	s.openWaiters[id] = waiter
	s.mu.Unlock()

	if err := s.enqueue(frame{
		frameType: FrameOpen,
		streamID:  id,
		priority:  true,
	}); err != nil {
		s.removeStreamAndWaiter(id)
		return nil, err
	}

	select {
	case err := <-waiter:
		if err != nil {
			s.removeStreamAndWaiter(id)
			st.markClosed(err)
			return nil, err
		}
		return st, nil
	case <-ctx.Done():
		s.removeStreamAndWaiter(id)
		st.markClosed(ctx.Err())
		_ = s.enqueue(frame{frameType: FrameClose, streamID: id, priority: true})
		return nil, ctx.Err()
	case <-s.doneCh:
		s.removeStreamAndWaiter(id)
		err := s.closedError()
		st.markClosed(err)
		return nil, err
	}
}

// SendControl sends a FrameControl payload on StreamID 0 and waits until the
// frame is flushed to the underlying writer so a caller that immediately closes
// the session or exits does not drop final control events.
func (s *Session) SendControl(payload []byte) error {
	if len(payload) > MaxPayloadLen {
		return fmt.Errorf("%w: control payload %d bytes", ErrPayloadTooLarge, len(payload))
	}
	cp := append([]byte(nil), payload...)
	flushed := make(chan error, 1)
	if err := s.enqueue(frame{
		frameType: FrameControl,
		streamID:  0,
		payload:   cp,
		priority:  true,
		flushed:   flushed,
	}); err != nil {
		return err
	}
	select {
	case err := <-flushed:
		return err
	case <-s.doneCh:
		select {
		case err := <-flushed:
			return err
		default:
			return s.closedError()
		}
	}
}

// Close terminates the Session and wakes all blocked callers.
func (s *Session) Close() error {
	s.closeWithError(ErrSessionClosed)
	return nil
}

// Wait blocks until all background goroutines exit after Close.
func (s *Session) Wait() {
	s.bgWG.Wait()
	s.controlWG.Wait()
}

func (s *Session) closedError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closeErr != nil {
		return s.closeErr
	}
	return ErrSessionClosed
}

func (s *Session) closeWithError(cause error) {
	if cause == nil {
		cause = ErrSessionClosed
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.closeErr = cause
		streams := make([]*Stream, 0, len(s.streams))
		for _, st := range s.streams {
			streams = append(streams, st)
		}
		clear(s.streams)
		waiters := make([]chan error, 0, len(s.openWaiters))
		for _, w := range s.openWaiters {
			waiters = append(waiters, w)
		}
		clear(s.openWaiters)
		s.mu.Unlock()

		close(s.doneCh)
		if s.closer != nil {
			_ = s.closer.Close()
		}
		for _, w := range waiters {
			select {
			case w <- cause:
			default:
			}
		}
		for _, st := range streams {
			st.markClosed(cause)
		}
		// Wake writeLoop so it exits promptly.
		select {
		case s.outNotify <- struct{}{}:
		default:
		}
	})
}

func (s *Session) removeStreamAndWaiter(id uint32) {
	s.mu.Lock()
	delete(s.streams, id)
	delete(s.openWaiters, id)
	s.mu.Unlock()
}

func (s *Session) removeStream(id uint32) {
	s.mu.Lock()
	delete(s.streams, id)
	s.mu.Unlock()
}

func (s *Session) enqueue(f frame) error {
	s.mu.Lock()
	closed := s.closed
	err := s.closeErr
	s.mu.Unlock()
	if closed {
		if err == nil {
			err = ErrSessionClosed
		}
		return err
	}

	s.outMu.Lock()
	if f.priority {
		s.hiOut.push(f)
	} else {
		s.loOut.push(f)
	}
	s.outMu.Unlock()

	select {
	case s.outNotify <- struct{}{}:
	default:
	}
	return nil
}

func (s *Session) popOutbound() (frame, bool) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if f, ok := s.hiOut.pop(); ok {
		return f, true
	}
	return s.loOut.pop()
}

func (s *Session) drainOutbound(cause error) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	release := func(f frame) {
		releasePayloadBuf(f.pooledBuf)
		if f.flushed != nil {
			select {
			case f.flushed <- cause:
			default:
			}
		}
	}
	s.hiOut.drain(release)
	s.loOut.drain(release)
}

func (s *Session) writeLoop() {
	defer func() {
		s.drainOutbound(s.closedError())
		s.bgWG.Done()
	}()
	bw := bufio.NewWriterSize(s.w, 64*1024)
	var hdr [HeaderSize]byte
	for {
		f, ok := s.popOutbound()
		if !ok {
			if bw.Buffered() > 0 {
				if err := bw.Flush(); err != nil {
					s.closeWithError(err)
					return
				}
			}
			select {
			case <-s.outNotify:
				continue
			case <-s.doneCh:
				return
			}
		}

		hdr[0] = ProtocolVersion
		hdr[1] = f.frameType
		hdr[2] = f.flags
		binary.BigEndian.PutUint32(hdr[3:7], f.streamID)
		binary.BigEndian.PutUint32(hdr[7:11], uint32(len(f.payload)))

		if err := writeAll(bw, hdr[:]); err != nil {
			releasePayloadBuf(f.pooledBuf)
			if f.flushed != nil {
				f.flushed <- err
			}
			s.closeWithError(err)
			return
		}
		if len(f.payload) > 0 {
			err := writeAll(bw, f.payload)
			releasePayloadBuf(f.pooledBuf)
			if err != nil {
				if f.flushed != nil {
					f.flushed <- err
				}
				s.closeWithError(err)
				return
			}
		} else {
			releasePayloadBuf(f.pooledBuf)
		}
		if f.flushed != nil {
			err := bw.Flush()
			f.flushed <- err
			if err != nil {
				s.closeWithError(err)
				return
			}
		}
	}
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func (s *Session) readLoop() {
	defer s.bgWG.Done()
	var readErr error
	defer func() {
		// Drain all received control frames before closing doneCh so callers
		// selecting on control delivery vs Session.Done observe final control
		// events emitted immediately before peer EOF.
		if s.onControl != nil {
			close(s.controlCh)
			s.controlWG.Wait()
		}
		if readErr != nil {
			s.closeWithError(readErr)
		}
	}()

	var hdr [HeaderSize]byte
	scratch := make([]byte, MaxPayloadLen)
	for {
		if _, err := io.ReadFull(s.r, hdr[:]); err != nil {
			readErr = err
			return
		}
		ver := hdr[0]
		ft := hdr[1]
		flags := hdr[2]
		streamID := binary.BigEndian.Uint32(hdr[3:7])
		payloadLen := binary.BigEndian.Uint32(hdr[7:11])

		if ver != ProtocolVersion {
			readErr = fmt.Errorf("%w: unsupported version %d", ErrProtocol, ver)
			return
		}
		if payloadLen > MaxPayloadLen {
			readErr = fmt.Errorf("%w: %d bytes", ErrPayloadTooLarge, payloadLen)
			return
		}

		var payload []byte
		if payloadLen > 0 {
			payload = scratch[:payloadLen]
			if _, err := io.ReadFull(s.r, payload); err != nil {
				readErr = err
				return
			}
		}

		select {
		case s.activityCh <- struct{}{}:
		default:
		}

		if err := s.dispatchFrame(ft, flags, streamID, payload); err != nil {
			readErr = err
			return
		}
	}
}

func (s *Session) dispatchFrame(ft, flags uint8, streamID uint32, payload []byte) error {
	switch ft {
	case FrameOpen:
		return s.handleOpen(streamID)
	case FrameOpenAck:
		return s.handleOpenAck(flags, streamID, payload)
	case FrameData:
		return s.handleData(streamID, payload)
	case FrameWindowUpdate:
		return s.handleWindowUpdate(streamID, payload)
	case FrameHalfClose:
		return s.handleHalfClose(streamID)
	case FrameClose:
		return s.handleClose(streamID)
	case FramePing:
		if streamID != 0 {
			return fmt.Errorf("%w: FramePing must use streamID 0", ErrProtocol)
		}
		return s.enqueue(frame{
			frameType: FramePong,
			streamID:  0,
			payload:   append([]byte(nil), payload...),
			priority:  true,
		})
	case FramePong:
		if streamID != 0 {
			return fmt.Errorf("%w: FramePong must use streamID 0", ErrProtocol)
		}
		return nil
	case FrameControl:
		if streamID != 0 {
			return fmt.Errorf("%w: FrameControl must use streamID 0", ErrProtocol)
		}
		if s.onControl != nil {
			cp := append([]byte(nil), payload...)
			select {
			case s.controlCh <- cp:
			case <-s.doneCh:
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown frame type 0x%02x", ErrProtocol, ft)
	}
}

func (s *Session) handleOpen(streamID uint32) error {
	if streamID == 0 {
		return fmt.Errorf("%w: FrameOpen streamID 0", ErrProtocol)
	}
	// Peer parity check: server uses odd IDs, so peer opens even IDs (and vice versa).
	peerIsOdd := streamID%2 == 1
	if s.isServer && peerIsOdd || !s.isServer && !peerIsOdd {
		return fmt.Errorf("%w: FrameOpen wrong parity for streamID %d", ErrProtocol, streamID)
	}

	// Never block readLoop when Accept() is not draining: readLoop is the sole
	// producer for acceptCh, so checking capacity before sending FrameOpenAck
	// guarantees a non-blocking send below and cleanly rejects overflow opens.
	if len(s.acceptCh) >= cap(s.acceptCh) {
		_ = s.enqueue(frame{
			frameType: FrameOpenAck,
			flags:     FlagReject,
			streamID:  streamID,
			payload:   []byte("accept queue full"),
			priority:  true,
		})
		return nil
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	if _, exists := s.streams[streamID]; exists {
		s.mu.Unlock()
		return fmt.Errorf("%w: duplicate streamID %d", ErrProtocol, streamID)
	}
	st := newStream(s, streamID)
	s.streams[streamID] = st
	s.mu.Unlock()

	if err := s.enqueue(frame{
		frameType: FrameOpenAck,
		flags:     FlagOK,
		streamID:  streamID,
		priority:  true,
	}); err != nil {
		s.removeStream(streamID)
		st.markClosed(err)
		return nil
	}

	select {
	case s.acceptCh <- st:
	case <-s.doneCh:
		s.removeStream(streamID)
		st.markClosed(s.closedError())
	default:
		// Defensive fallback: reject cleanly if acceptCh filled unexpectedly.
		s.removeStream(streamID)
		st.markClosed(ErrStreamClosed)
		_ = s.enqueue(frame{frameType: FrameClose, streamID: streamID, priority: true})
	}
	return nil
}

func (s *Session) handleOpenAck(flags uint8, streamID uint32, payload []byte) error {
	if streamID == 0 {
		return fmt.Errorf("%w: FrameOpenAck streamID 0", ErrProtocol)
	}
	s.mu.Lock()
	waiter, ok := s.openWaiters[streamID]
	delete(s.openWaiters, streamID)
	if flags == FlagReject {
		delete(s.streams, streamID)
	}
	s.mu.Unlock()

	if !ok {
		// Stream may have been cancelled by ctx.Done before Ack arrived.
		return nil
	}
	var openErr error
	if flags == FlagReject {
		msg := string(payload)
		if msg == "" {
			msg = "remote rejected stream open"
		}
		openErr = errors.New(msg)
	} else if flags != FlagOK {
		return fmt.Errorf("%w: invalid FrameOpenAck flags 0x%02x", ErrProtocol, flags)
	}
	select {
	case waiter <- openErr:
	default:
	}
	return nil
}

func (s *Session) handleData(streamID uint32, payload []byte) error {
	if streamID == 0 {
		return fmt.Errorf("%w: FrameData streamID 0", ErrProtocol)
	}
	s.mu.Lock()
	st := s.streams[streamID]
	s.mu.Unlock()
	if st == nil {
		// Peer may have data in flight after local Close; ignore silently.
		return nil
	}
	return st.deliverData(payload)
}

func (s *Session) handleWindowUpdate(streamID uint32, payload []byte) error {
	if streamID == 0 || len(payload) != 4 {
		return fmt.Errorf("%w: invalid FrameWindowUpdate", ErrProtocol)
	}
	delta := binary.BigEndian.Uint32(payload)
	if delta == 0 {
		return nil
	}
	if delta > math.MaxInt32 {
		return fmt.Errorf("%w: FrameWindowUpdate delta %d exceeds limit", ErrProtocol, delta)
	}
	s.mu.Lock()
	st := s.streams[streamID]
	s.mu.Unlock()
	if st == nil {
		return nil
	}
	return st.addSendWindow(int(delta))
}

func (s *Session) handleHalfClose(streamID uint32) error {
	if streamID == 0 {
		return fmt.Errorf("%w: FrameHalfClose streamID 0", ErrProtocol)
	}
	s.mu.Lock()
	st := s.streams[streamID]
	s.mu.Unlock()
	if st == nil {
		return nil
	}
	st.markRemoteHalfClosed()
	return nil
}

func (s *Session) handleClose(streamID uint32) error {
	if streamID == 0 {
		return fmt.Errorf("%w: FrameClose streamID 0", ErrProtocol)
	}
	s.mu.Lock()
	st := s.streams[streamID]
	delete(s.streams, streamID)
	s.mu.Unlock()
	if st == nil {
		return nil
	}
	st.markRemoteClosed()
	return nil
}

func (s *Session) controlLoop() {
	defer s.controlWG.Done()
	for payload := range s.controlCh {
		s.onControl(payload)
	}
}

func (s *Session) keepaliveLoop() {
	defer s.bgWG.Done()
	ticker := s.clock.NewTicker(s.keepaliveInterval, KeepalivePingTimerTag)
	defer ticker.Stop(KeepalivePingTimerTag)
	timeoutTimer := s.clock.NewTimer(s.keepaliveTimeout, KeepaliveTimeoutTimerTag)
	defer timeoutTimer.Stop(KeepaliveTimeoutTimerTag)

	var seq uint64
	for {
		select {
		case <-s.doneCh:
			return
		case <-s.activityCh:
			timeoutTimer.Reset(s.keepaliveTimeout)
		case <-ticker.C:
			seq++
			var nonce [8]byte
			binary.BigEndian.PutUint64(nonce[:], seq)
			_ = s.enqueue(frame{
				frameType: FramePing,
				streamID:  0,
				payload:   nonce[:],
				priority:  true,
			})
		case <-timeoutTimer.C:
			s.closeWithError(ErrKeepaliveTimeout)
			return
		}
	}
}

// Stream is a single multiplexed bidirectional connection implementing net.Conn
// and half-close semantics.
type Stream struct {
	session *Session
	id      uint32

	writeMu sync.Mutex

	mu               sync.Mutex
	readBuf          bytes.Buffer
	recvWindow       int
	pendingWindow    int
	sendWindow       int
	remoteHalfClosed bool
	remoteClosed     bool
	localHalfClosed  bool
	localClosed      bool
	closeErr         error
	readDeadline     time.Time
	writeDeadline    time.Time
	readNotify       chan struct{}
	writeNotify      chan struct{}
	readDeadlineCh   chan struct{}
	writeDeadlineCh  chan struct{}
}

func newStream(s *Session, id uint32) *Stream {
	return &Stream{
		session:         s,
		id:              id,
		recvWindow:      InitialWindow,
		sendWindow:      InitialWindow,
		readNotify:      make(chan struct{}, 1),
		writeNotify:     make(chan struct{}, 1),
		readDeadlineCh:  make(chan struct{}),
		writeDeadlineCh: make(chan struct{}),
	}
}

type waitOutcome int

const (
	waitNotified waitOutcome = iota
	waitDeadlineExceeded
	waitSessionClosed
)

func (st *Stream) waitForSignal(notify <-chan struct{}, dl time.Time, dlCh <-chan struct{}, timerTag string) waitOutcome {
	var timer *quartz.Timer
	var timerC <-chan time.Time
	if !dl.IsZero() {
		rem := dl.Sub(st.session.clock.Now())
		if rem <= 0 {
			return waitDeadlineExceeded
		}
		timer = st.session.clock.NewTimer(rem, timerTag)
		timerC = timer.C
		defer timer.Stop(timerTag)
	}
	select {
	case <-notify:
		return waitNotified
	case <-dlCh:
		return waitNotified
	case <-timerC:
		return waitDeadlineExceeded
	case <-st.session.doneCh:
		return waitSessionClosed
	}
}

func (st *Stream) signalReadLocked() {
	select {
	case st.readNotify <- struct{}{}:
	default:
	}
}

func (st *Stream) signalWriteLocked() {
	select {
	case st.writeNotify <- struct{}{}:
	default:
	}
}

func (st *Stream) deliverData(payload []byte) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.localClosed {
		return nil
	}
	if st.remoteHalfClosed || st.remoteClosed {
		return fmt.Errorf("%w: data after remote close on stream %d", ErrProtocol, st.id)
	}
	if len(payload) > st.recvWindow {
		return fmt.Errorf("%w: receive window exceeded on stream %d (%d > %d)", ErrProtocol, st.id, len(payload), st.recvWindow)
	}
	st.recvWindow -= len(payload)
	_, _ = st.readBuf.Write(payload)
	st.signalReadLocked()
	return nil
}

func (st *Stream) addSendWindow(delta int) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if delta <= 0 || int64(st.sendWindow)+int64(delta) > maxSendWindow {
		return fmt.Errorf("%w: send window overflow on stream %d", ErrProtocol, st.id)
	}
	st.sendWindow += delta
	st.signalWriteLocked()
	return nil
}

func (st *Stream) markRemoteHalfClosed() {
	st.mu.Lock()
	st.remoteHalfClosed = true
	st.signalReadLocked()
	st.mu.Unlock()
}

func (st *Stream) markRemoteClosed() {
	st.mu.Lock()
	st.remoteClosed = true
	st.remoteHalfClosed = true
	st.signalReadLocked()
	st.signalWriteLocked()
	st.mu.Unlock()
}

func (st *Stream) markClosed(err error) {
	st.mu.Lock()
	st.localClosed = true
	st.localHalfClosed = true
	st.remoteClosed = true
	st.remoteHalfClosed = true
	if st.closeErr == nil {
		st.closeErr = err
	}
	st.signalReadLocked()
	st.signalWriteLocked()
	st.mu.Unlock()
}

// Read reads buffered stream data, returning os.ErrDeadlineExceeded when the
// read deadline expires.
func (st *Stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		st.mu.Lock()
		dl := st.readDeadline
		dlCh := st.readDeadlineCh
		if !dl.IsZero() && !dl.After(st.session.clock.Now()) {
			st.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		}
		if st.readBuf.Len() > 0 {
			n, _ := st.readBuf.Read(p)
			st.pendingWindow += n
			var credit uint32
			if st.pendingWindow >= windowUpdateThreshold || (st.recvWindow < windowUpdateThreshold && st.pendingWindow > 0) {
				credit = uint32(st.pendingWindow)
				st.recvWindow += st.pendingWindow
				st.pendingWindow = 0
			}
			closed := st.localClosed || st.remoteClosed
			st.mu.Unlock()

			if credit > 0 && !closed {
				var buf [4]byte
				binary.BigEndian.PutUint32(buf[:], credit)
				_ = st.session.enqueue(frame{
					frameType: FrameWindowUpdate,
					streamID:  st.id,
					payload:   buf[:],
					priority:  true,
				})
			}
			return n, nil
		}
		if st.closeErr != nil && !errors.Is(st.closeErr, io.EOF) {
			err := st.closeErr
			st.mu.Unlock()
			return 0, err
		}
		if st.remoteHalfClosed || st.remoteClosed {
			st.mu.Unlock()
			return 0, io.EOF
		}
		if st.localClosed {
			st.mu.Unlock()
			return 0, net.ErrClosed
		}
		st.mu.Unlock()

		switch st.waitForSignal(st.readNotify, dl, dlCh, StreamReadDeadlineTimerTag) {
		case waitNotified:
		case waitDeadlineExceeded:
			return 0, os.ErrDeadlineExceeded
		case waitSessionClosed:
			// Drain any final buffered bytes before reporting EOF/closed error.
			st.mu.Lock()
			hasData := st.readBuf.Len() > 0
			closeErr := st.closeErr
			remoteEnd := st.remoteHalfClosed || st.remoteClosed
			st.mu.Unlock()
			if hasData {
				continue
			}
			if closeErr != nil && !errors.Is(closeErr, io.EOF) {
				return 0, closeErr
			}
			if remoteEnd {
				return 0, io.EOF
			}
			if err := st.session.closedError(); err != nil && !errors.Is(err, io.EOF) {
				return 0, err
			}
			return 0, io.EOF
		}
	}
}

// Write sends data over the stream respecting peer receive window and write
// deadlines.
func (st *Stream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for written < len(p) {
		st.writeMu.Lock()
		st.mu.Lock()
		if st.localClosed || st.localHalfClosed || st.remoteClosed {
			err := st.closeErr
			st.mu.Unlock()
			st.writeMu.Unlock()
			if err == nil {
				err = ErrStreamClosed
			}
			return written, err
		}
		dl := st.writeDeadline
		dlCh := st.writeDeadlineCh
		if !dl.IsZero() && !dl.After(st.session.clock.Now()) {
			st.mu.Unlock()
			st.writeMu.Unlock()
			return written, os.ErrDeadlineExceeded
		}
		if st.sendWindow > 0 {
			chunkLen := len(p) - written
			if chunkLen > MaxPayloadLen {
				chunkLen = MaxPayloadLen
			}
			if chunkLen > st.sendWindow {
				chunkLen = st.sendWindow
			}
			st.sendWindow -= chunkLen
			st.mu.Unlock()

			bp, chunk := borrowPayloadBuf(chunkLen)
			copy(chunk, p[written:written+chunkLen])

			err := st.session.enqueue(frame{
				frameType: FrameData,
				streamID:  st.id,
				payload:   chunk,
				pooledBuf: bp,
				priority:  false,
			})
			st.writeMu.Unlock()
			if err != nil {
				releasePayloadBuf(bp)
				return written, err
			}
			written += chunkLen
			continue
		}
		st.mu.Unlock()
		st.writeMu.Unlock()

		switch st.waitForSignal(st.writeNotify, dl, dlCh, StreamWriteDeadlineTimerTag) {
		case waitNotified:
		case waitDeadlineExceeded:
			return written, os.ErrDeadlineExceeded
		case waitSessionClosed:
			return written, st.session.closedError()
		}
	}
	return written, nil
}

// HalfClose closes the local write direction of the stream while keeping the
// read direction open until the peer sends FrameHalfClose or FrameClose.
func (st *Stream) HalfClose() error {
	st.writeMu.Lock()
	defer st.writeMu.Unlock()

	st.mu.Lock()
	if st.localClosed || st.localHalfClosed {
		st.mu.Unlock()
		return nil
	}
	st.localHalfClosed = true
	st.signalWriteLocked()
	st.mu.Unlock()

	return st.session.enqueue(frame{
		frameType: FrameHalfClose,
		streamID:  st.id,
		priority:  false,
	})
}

// CloseWrite is an alias for HalfClose satisfying net.TCPConn / net.UnixConn
// half-close conventions.
func (st *Stream) CloseWrite() error {
	return st.HalfClose()
}

// Close immediately closes both directions of the stream.
func (st *Stream) Close() error {
	st.mu.Lock()
	alreadyClosed := st.localClosed
	st.localClosed = true
	st.localHalfClosed = true
	if st.closeErr == nil {
		st.closeErr = net.ErrClosed
	}
	st.signalReadLocked()
	st.signalWriteLocked()
	st.mu.Unlock()

	if alreadyClosed {
		return nil
	}
	st.session.removeStream(st.id)
	_ = st.session.enqueue(frame{
		frameType: FrameClose,
		streamID:  st.id,
		priority:  false,
	})
	return nil
}

// LocalAddr implements net.Conn.
func (st *Stream) LocalAddr() net.Addr { return muxAddr{} }

// RemoteAddr implements net.Conn.
func (st *Stream) RemoteAddr() net.Addr { return muxAddr{} }

// SetDeadline implements net.Conn.
func (st *Stream) SetDeadline(t time.Time) error {
	st.mu.Lock()
	st.readDeadline = t
	st.writeDeadline = t
	close(st.readDeadlineCh)
	st.readDeadlineCh = make(chan struct{})
	close(st.writeDeadlineCh)
	st.writeDeadlineCh = make(chan struct{})
	st.mu.Unlock()
	return nil
}

// SetReadDeadline implements net.Conn.
func (st *Stream) SetReadDeadline(t time.Time) error {
	st.mu.Lock()
	st.readDeadline = t
	close(st.readDeadlineCh)
	st.readDeadlineCh = make(chan struct{})
	st.mu.Unlock()
	return nil
}

// SetWriteDeadline implements net.Conn.
func (st *Stream) SetWriteDeadline(t time.Time) error {
	st.mu.Lock()
	st.writeDeadline = t
	close(st.writeDeadlineCh)
	st.writeDeadlineCh = make(chan struct{})
	st.mu.Unlock()
	return nil
}

type muxAddr struct{}

func (muxAddr) Network() string { return "ssh-mux" }
func (muxAddr) String() string  { return "ssh-mux" }
