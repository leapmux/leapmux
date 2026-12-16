// Package controlipctest holds the test doubles for the two tunnel
// destinations of a tab socket's Router: a sibling Worker and this Worker's
// own network. The tests of the tab socket and the tests of the CLI that
// talks to it share them. Its name ends in "test", so it counts as test
// support: only test files may import it (see testutil.IsTestSupportPackage).
package controlipctest

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/service"
)

// PipeConn is a service.TabTunnelConn that a test holds the other end of. It
// is made of two net.Pipe pairs, one for each direction, so that CloseWrite
// closes only the direction that the connection writes to. One net.Pipe cannot
// do that.
//
// A pipe has no buffer: a Write blocks until the other end reads. A test of a
// target that stops reading relies on that. A TCP pair is no substitute,
// because the kernel buffers its bytes.
type PipeConn struct {
	read  net.Conn
	write net.Conn

	writeErr      atomic.Pointer[error]
	closeWriteErr atomic.Pointer[error]

	mu         sync.Mutex
	writeSizes []int

	closed    chan struct{}
	closeOnce sync.Once
}

// PipeTarget is the target's end of a PipeConn.
type PipeTarget struct {
	read  net.Conn
	write net.Conn
	conn  *PipeConn
}

// NewPipeConn returns a connection and the target's end of it.
func NewPipeConn() (*PipeConn, *PipeTarget) {
	workerRead, targetWrite := net.Pipe()
	targetRead, workerWrite := net.Pipe()
	conn := &PipeConn{read: workerRead, write: workerWrite, closed: make(chan struct{})}
	return conn, &PipeTarget{read: targetRead, write: targetWrite, conn: conn}
}

func (c *PipeConn) Read(p []byte) (int, error) { return c.read.Read(p) }

func (c *PipeConn) Write(p []byte) (int, error) {
	if err := c.writeErr.Load(); err != nil {
		return 0, *err
	}
	c.mu.Lock()
	c.writeSizes = append(c.writeSizes, len(p))
	c.mu.Unlock()
	return c.write.Write(p)
}

// CloseWrite closes the direction that the connection writes to. The target
// then reads io.EOF, and can still write.
func (c *PipeConn) CloseWrite() error {
	if err := c.closeWriteErr.Load(); err != nil {
		return *err
	}
	return c.write.Close()
}

// Close closes both directions.
func (c *PipeConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	_ = c.read.Close()
	return c.write.Close()
}

// WriteSizes returns the size of each Write so far.
func (c *PipeConn) WriteSizes() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int(nil), c.writeSizes...)
}

// Read reads the bytes that the connection wrote.
func (p *PipeTarget) Read(b []byte) (int, error) { return p.read.Read(b) }

// Write writes bytes for the connection to read.
func (p *PipeTarget) Write(b []byte) (int, error) { return p.write.Write(b) }

// CloseWrite closes the target's write side. The connection then reads io.EOF,
// and can still write.
func (p *PipeTarget) CloseWrite() error { return p.write.Close() }

// Conn returns the connection of this target.
func (p *PipeTarget) Conn() *PipeConn { return p.conn }

// FailRead makes the Read of the connection fail with an error that is not
// io.EOF, as a reset of the target does.
func (p *PipeTarget) FailRead() { _ = p.conn.read.Close() }

// FailWrite makes each later Write of the connection fail with err.
func (p *PipeTarget) FailWrite(err error) { p.conn.writeErr.Store(&err) }

// FailCloseWrite makes each later CloseWrite of the connection fail with err,
// as the half-close of a connection that the target reset does.
func (p *PipeTarget) FailCloseWrite(err error) { p.conn.closeWriteErr.Store(&err) }

// AwaitClosed waits until the connection was closed.
func (p *PipeTarget) AwaitClosed(t *testing.T) {
	t.Helper()
	testutil.Receive(t, p.conn.closed, "the tunnel connection to close")
}

// SiblingOpen is one call of SiblingTunnels.OpenTunnelSession.
type SiblingOpen struct {
	WorkerID string
	UserID   string
	Addr     string
	Port     uint32
}

// SiblingTunnels is a double for the opener of a tunnel session to a sibling
// Worker (controlipc.SiblingTunnelOpener). Each session that it opens is a
// SiblingSession.
type SiblingTunnels struct {
	// OpenErr, when set, fails each open.
	OpenErr error
	// OnOpen, when set, runs in each open before the session exists. An error
	// fails the open.
	OnOpen func(ctx context.Context) error
	// Dial, when set, replaces the Dial of each session.
	Dial func(ctx context.Context, session *SiblingSession) (service.TabTunnelConn, error)

	mu       sync.Mutex
	opens    []SiblingOpen
	sessions chan *SiblingSession
}

// NewSiblingTunnels returns a double whose sessions dial pipe connections.
func NewSiblingTunnels() *SiblingTunnels {
	return &SiblingTunnels{sessions: make(chan *SiblingSession, 64)}
}

func (f *SiblingTunnels) OpenTunnelSession(ctx context.Context, userID userid.UserID, target service.TabTunnelTarget) (service.TabTunnelSession, error) {
	f.mu.Lock()
	f.opens = append(f.opens, SiblingOpen{WorkerID: target.WorkerID, UserID: userID.String(), Addr: target.Addr, Port: target.Port})
	f.mu.Unlock()
	if f.OnOpen != nil {
		if err := f.OnOpen(ctx); err != nil {
			return nil, err
		}
	}
	if f.OpenErr != nil {
		// A nil interface, never a typed nil session.
		return nil, f.OpenErr
	}
	session := &SiblingSession{
		done:    make(chan struct{}),
		closed:  make(chan struct{}),
		targets: make(chan *PipeTarget, 64),
		dial:    f.Dial,
	}
	f.sessions <- session
	return session, nil
}

// Opens returns each open so far.
func (f *SiblingTunnels) Opens() []SiblingOpen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SiblingOpen(nil), f.opens...)
}

// NextSession waits for the next session that the double opened.
func (f *SiblingTunnels) NextSession(t *testing.T) *SiblingSession {
	t.Helper()
	return testutil.Receive(t, f.sessions, "the sibling double to open a session")
}

// SiblingSession is a service.TabTunnelSession of SiblingTunnels.
type SiblingSession struct {
	done chan struct{}
	once sync.Once
	// closed ends at the first Close.
	closed    chan struct{}
	closeOnce sync.Once
	closes    atomic.Int32
	targets   chan *PipeTarget
	dial      func(ctx context.Context, session *SiblingSession) (service.TabTunnelConn, error)
}

// Dial returns a new PipeConn, and gives its target's end to NextTarget.
func (s *SiblingSession) Dial(ctx context.Context) (service.TabTunnelConn, error) {
	if s.dial != nil {
		return s.dial(ctx, s)
	}
	conn, target := NewPipeConn()
	s.targets <- target
	return conn, nil
}

func (s *SiblingSession) Done() <-chan struct{} { return s.done }

func (s *SiblingSession) Close() {
	s.closes.Add(1)
	s.closeOnce.Do(func() { close(s.closed) })
	s.Lose()
}

// Lose ends Done without a Close, as a channel that the hub or the sibling
// closed does.
func (s *SiblingSession) Lose() { s.once.Do(func() { close(s.done) }) }

// Closes returns the number of Close calls.
func (s *SiblingSession) Closes() int { return int(s.closes.Load()) }

// NextTarget waits for the target's end of the next connection that the
// session dialed.
func (s *SiblingSession) NextTarget(t *testing.T) *PipeTarget {
	t.Helper()
	return testutil.Receive(t, s.targets, "the session to dial a connection")
}

// PendingTargets returns the number of connections that the session dialed and
// that no NextTarget call took yet.
func (s *SiblingSession) PendingTargets() int { return len(s.targets) }

// AwaitClosed waits until Close ran.
func (s *SiblingSession) AwaitClosed(t *testing.T) {
	t.Helper()
	testutil.Receive(t, s.closed, "the session to close")
}

// LocalDial is one call of LocalTunnels.DialLocalTunnel.
type LocalDial struct {
	Caller channel.Caller
	Addr   string
	Port   uint32
}

// LocalTunnels is a double for the dialer of this Worker's own network
// (controlipc.LocalTunnelDialer). It dials the address over TCP with no check,
// and answers a failed dial as the Worker does.
type LocalTunnels struct {
	// Err, when set, fails each dial.
	Err error

	mu    sync.Mutex
	dials []LocalDial
}

func (f *LocalTunnels) DialLocalTunnel(ctx context.Context, caller channel.Caller, targetAddr string, targetPort uint32) (service.TabTunnelConn, error) {
	f.mu.Lock()
	f.dials = append(f.dials, LocalDial{Caller: caller, Addr: targetAddr, Port: targetPort})
	f.mu.Unlock()
	if f.Err != nil {
		return nil, f.Err
	}
	addr := service.TunnelTargetAddress(targetAddr, targetPort)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, &channelwire.RPCError{Code: int32(codes.Internal), Message: "dial " + addr + ": " + err.Error()}
	}
	return conn.(*net.TCPConn), nil
}

// Dials returns each dial so far.
func (f *LocalTunnels) Dials() []LocalDial {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]LocalDial(nil), f.dials...)
}

// TabTunnelLists returns a channel that receives the session list of each
// TabTunnelsChanged event of owner on bus. It returns after the bus holds the
// subscriber, so no event of the test can pass before it.
func TabTunnelLists(t *testing.T, bus *service.PrivateEventsBus, owner userid.UserID) <-chan []*leapmuxv1.TabTunnelInfo {
	t.Helper()
	lists := make(chan []*leapmuxv1.TabTunnelInfo, 256)
	registered := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = bus.SnapshotAndSubscribe(ctx, owner, service.PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) (service.PrivateSnapshotResult, error) {
				close(registered)
				return service.PrivateSnapshotResult{}, nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if changed := evt.GetStateUpdate().GetTabTunnelsChanged(); changed != nil {
					lists <- changed.GetSessions()
				}
				return nil
			})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	testutil.Receive(t, registered, "the bus to register the subscriber of the tab tunnel lists")
	return lists
}
