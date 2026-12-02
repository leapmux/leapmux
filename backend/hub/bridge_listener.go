package hub

import (
	"context"
	"net"
	"sync"
)

type bridgePipeAddr struct{}

func (bridgePipeAddr) Network() string { return "ssh-bridge-pipe" }
func (bridgePipeAddr) String() string  { return "ssh-bridge-pipe" }

// pipeListener is an in-process net.Listener backed by net.Pipe(), exposed
// through (*Server).BridgeDial for in-process callers (Solo's local Worker and
// the CLI's ephemeral Hub) that bridge remote SSH Workers. It is strictly
// excluded from Server's localIPC listener set so BaseContext never attaches
// peer.WithLocalIPC to bridged connections.
type pipeListener struct {
	acceptCh chan net.Conn
	closedCh chan struct{}
	once     sync.Once

	mu       sync.Mutex
	accepted map[*trackedPipeConn]struct{}
}

func newPipeListener() *pipeListener {
	return &pipeListener{
		acceptCh: make(chan net.Conn),
		closedCh: make(chan struct{}),
		accepted: make(map[*trackedPipeConn]struct{}),
	}
}

// Dial opens one full-duplex in-memory net.Pipe() pair, hands the server half to
// Accept, and returns the client half to the caller.
func (l *pipeListener) Dial(ctx context.Context) (net.Conn, error) {
	clientConn, serverConn := net.Pipe()
	tracked := &trackedPipeConn{Conn: serverConn, ln: l}

	l.mu.Lock()
	select {
	case <-l.closedCh:
		l.mu.Unlock()
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, net.ErrClosed
	default:
		l.accepted[tracked] = struct{}{}
	}
	l.mu.Unlock()

	select {
	case l.acceptCh <- tracked:
		return clientConn, nil
	case <-l.closedCh:
		l.untrack(tracked)
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		l.untrack(tracked)
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, ctx.Err()
	}
}

// Accept waits for the next dialed connection or returns net.ErrClosed once
// Close has been called.
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.acceptCh:
		return conn, nil
	case <-l.closedCh:
		return nil, net.ErrClosed
	}
}

// Close stops accepting new connections without closing already-accepted
// connections so http.Server.Shutdown can drain active requests cleanly.
func (l *pipeListener) Close() error {
	l.once.Do(func() {
		close(l.closedCh)
	})
	return nil
}

// CloseAccepted force-closes every accepted connection still open on this
// listener (including hijacked WebSocket streams that http.Server.Close no
// longer tracks).
func (l *pipeListener) CloseAccepted() {
	l.mu.Lock()
	conns := make([]*trackedPipeConn, 0, len(l.accepted))
	for c := range l.accepted {
		conns = append(conns, c)
	}
	clear(l.accepted)
	l.mu.Unlock()

	for _, c := range conns {
		_ = c.Conn.Close()
	}
}

// Addr returns the synthetic non-IPC address for this listener.
func (l *pipeListener) Addr() net.Addr { return bridgePipeAddr{} }

func (l *pipeListener) untrack(c *trackedPipeConn) {
	l.mu.Lock()
	delete(l.accepted, c)
	l.mu.Unlock()
}

type trackedPipeConn struct {
	net.Conn
	ln        *pipeListener
	closeOnce sync.Once
}

func (c *trackedPipeConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.ln.untrack(c)
		err = c.Conn.Close()
	})
	return err
}
