package controlipc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strconv"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/service"
)

// TabTunnels is what the tunnel handlers of the tab socket need from the store
// of the tunnel sessions. service.TabTunnelStore implements it.
type TabTunnels interface {
	Open(owner userid.UserID, source service.TabTunnelSource, target service.TabTunnelTarget, session service.TabTunnelSession) (sessionID string, ok bool)
	Lookup(socketID, sessionID string) (*service.TabTunnelEntry, bool)
	End(sessionID string) (stopped bool)
}

// The HTTP/2 flow-control windows of the tab socket.
//
// The streams of one CLI process share one HTTP/2 connection, and each tunnel
// connection of a command is one stream. Go's server gives a connection and
// each stream the same receive buffer by default, so one stream whose handler
// stops reading takes the whole window of its connection: one tunnel target
// that stops reading then stalls every other connection of the command.
//
// The receive buffer of the connection is therefore the receive buffer of one
// stream times the maximum number of streams, in the code and not by hand. A
// stream that does not read holds its own buffer at most, and the others keep
// theirs. The product stays below 4 MiB, which http.HTTP2Config documents as
// the limit of a valid MaxReceiveBufferPerConnection: an invalid value gives
// the default again. Beyond http2MaxConcurrentStreams streams, Go's client
// opens another connection.
const (
	http2MaxConcurrentStreams = 60
	http2StreamReceiveBuffer  = 64 << 10
	http2ConnReceiveBuffer    = http2MaxConcurrentStreams * http2StreamReceiveBuffer
)

// tunnelConnReadSize is the size of the buffer for one read from a tunnel
// target, and so the largest `data` frame that the Worker sends.
const tunnelConnReadSize = 32 << 10

// errNotADataFrame reports a frame of DialTunnelConn after the first one that
// holds no data, such as a second `open` frame.
var errNotADataFrame = errors.New("every frame after the first must be data")

// errTabTunnelsOff answers both tunnel methods on a socket without a store.
func errTabTunnelsOff() error {
	return connect.NewError(connect.CodeUnimplemented, "tab tunnels not configured")
}

// OpenTunnelSession opens a tunnel session for the process of the token and
// holds it while the stream lives. See ControlIPCService.OpenTunnelSession.
func (h *handler) OpenTunnelSession(ctx context.Context, req *leapmuxv1.OpenTunnelSessionRequest, stream leapmuxv1connect.ControlIPCServiceOpenTunnelSessionServerStream) error {
	info, _, ok := tokenFromContext(ctx)
	if !ok {
		return connect.NewError(connect.CodeUnauthenticated, "no token")
	}
	if h.tabTunnels == nil {
		return errTabTunnelsOff()
	}
	session, target, err := h.router.OpenTunnelSession(ctx, info, service.TabTunnelTarget{
		WorkerID: req.GetTargetWorkerId(),
		Addr:     req.GetTargetAddr(),
		Port:     req.GetTargetPort(),
	})
	if err != nil {
		return tunnelConnectError(err)
	}
	// The owner is the user that the session acts as: the Router opens the
	// path to the target and dials as this user.
	source := service.TabTunnelSource{SocketID: h.socketID, TabID: info.TabID, TabType: info.TabType}
	sessionID, ok := h.tabTunnels.Open(h.router.UserID, source, target, session)
	if !ok {
		session.Close()
		return connect.NewError(connect.CodeInternal, "the worker has no owner for a tunnel session")
	}
	log := tunnelLogger(info, sessionID, target)
	log.Info("tab tunnel session opened")

	sendErr := stream.Send(&leapmuxv1.OpenTunnelSessionResponse{
		Event: &leapmuxv1.OpenTunnelSessionResponse_Opened{
			Opened: &leapmuxv1.TunnelSessionOpened{SessionId: sessionID},
		},
	})
	if sendErr == nil {
		select {
		case <-ctx.Done():
		case <-session.Done():
		}
	}
	// End comes before Close. A dial that arrives after End finds no session
	// and answers NotFound, and the client then reads the reason of the end on
	// this stream. A dial that arrives before End finds the session, and reads
	// the reason on its own stream.
	stopped := h.tabTunnels.End(sessionID)
	session.Close()

	switch {
	case sendErr != nil:
		log.Info("tab tunnel session ended", "reason", "the stream failed", "error", sendErr)
		return sendErr
	case ctx.Err() != nil:
		log.Info("tab tunnel session ended", "reason", "the stream ended")
		return ctx.Err()
	}
	ended := tunnelSessionEnded(stopped)
	log.Info("tab tunnel session ended", "reason", tunnelSessionEndLabel(ended))
	return stream.Send(&leapmuxv1.OpenTunnelSessionResponse{
		Event: &leapmuxv1.OpenTunnelSessionResponse_Ended{Ended: ended},
	})
}

// DialTunnelConn carries one TCP connection of a tunnel session of this
// socket. See ControlIPCService.DialTunnelConn.
//
// Only this goroutine calls Send, and it returns only after its own loop
// ended: Go's HTTP/2 server panics on a write after the handler returned. One
// helper goroutine copies from the client to the target. It calls Receive,
// Write and CloseWrite only, and reports its result through clientToTarget.
func (h *handler) DialTunnelConn(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error {
	info, _, ok := tokenFromContext(ctx)
	if !ok {
		return connect.NewError(connect.CodeUnauthenticated, "no token")
	}
	if h.tabTunnels == nil {
		return errTabTunnelsOff()
	}
	first, err := stream.Receive()
	if errors.Is(err, io.EOF) {
		return connect.NewError(connect.CodeInvalidArgument, "the first frame must be open")
	}
	if err != nil {
		return err
	}
	open := first.GetOpen()
	if open == nil {
		return connect.NewError(connect.CodeInvalidArgument, "the first frame must be open")
	}
	// The socket id is this handler's own, never the client's. The store has
	// no lookup without it, so a token of another tab cannot reach the session.
	entry, ok := h.tabTunnels.Lookup(h.socketID, open.GetSessionId())
	if !ok {
		return connect.NewError(connect.CodeNotFound, "unknown tunnel session")
	}
	log := tunnelLogger(info, open.GetSessionId(), entry.Target())

	conn, err := entry.Dial(ctx)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case isDone(entry.Done()):
			return sendSessionEnded(stream, entry)
		}
		return tunnelConnectError(err)
	}
	log.Info("tab tunnel connection opened")
	outcome := bridgeTunnelConn(ctx, stream, entry, conn)
	log.Info("tab tunnel connection ended", "error", outcome)
	return outcome
}

// clientToTarget is the state of the helper goroutine of one connection.
type clientToTarget struct {
	// done ends when the helper ended. err and targetFailed are final then.
	done chan struct{}
	// failed ends, after done, when the helper ended with an error. The order
	// lets a goroutine that failed wakes read the error.
	failed chan struct{}
	// err is nil when the client ended its send side and the write side of
	// the target is closed.
	err error
	// targetFailed says that err is a failed Write or CloseWrite of the
	// target, and not a failure of the stream.
	targetFailed bool
}

// run copies the client's frames to the target until the client ends its send
// side, a frame is not data, the target refuses a write, or the stream fails.
// No queue stands between Receive and Write, so a slow target holds the
// client's Send back through the flow control of the stream.
func (c *clientToTarget) run(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, conn service.TabTunnelConn) {
	c.targetFailed, c.err = copyClientToTarget(stream, conn)
	// done ends first. The end of failed makes the watcher close the
	// connection, which wakes the handler, and the handler then reads err only
	// when done has ended. In the other order, the handler can wake before
	// done ends and report the closed connection in place of this error.
	close(c.done)
	if c.err != nil {
		close(c.failed)
	}
}

func copyClientToTarget(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, conn service.TabTunnelConn) (targetFailed bool, err error) {
	for {
		req, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			// The client half-closed its send side: close the write side of
			// the target, which can still answer.
			if err := conn.CloseWrite(); err != nil {
				return true, err
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
		frame, ok := req.GetFrame().(*leapmuxv1.DialTunnelConnRequest_Data)
		if !ok {
			return false, errNotADataFrame
		}
		if _, err := conn.Write(frame.Data); err != nil {
			return true, err
		}
	}
}

// bridgeTunnelConn copies between the stream and the connection until both
// directions ended, and closes the connection on every path.
func bridgeTunnelConn(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, entry *service.TabTunnelEntry, conn service.TabTunnelConn) error {
	client := &clientToTarget{done: make(chan struct{}), failed: make(chan struct{})}

	// The watcher is the one place that closes the connection. A close
	// unblocks Read on this goroutine and Write on the helper, which is how
	// each early end stops both loops.
	returning := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
		case <-entry.Done():
		case <-client.failed:
		case <-returning:
		}
		_ = conn.Close()
	}()
	defer func() {
		close(returning)
		<-watcherDone
	}()

	if err := stream.Send(&leapmuxv1.DialTunnelConnResponse{
		Event: &leapmuxv1.DialTunnelConnResponse_Opened{Opened: &leapmuxv1.TunnelConnOpened{}},
	}); err != nil {
		return err
	}
	// The helper starts after `opened`, so it never reads a frame of a
	// connection whose first message the client did not get. It can still be
	// blocked in Receive when this function returns. The return ends the
	// request, the Receive then fails, and the helper exits without another
	// call on the stream.
	go client.run(stream, conn)

	targetErr, sendErr := copyTargetToClient(stream, conn)
	if targetErr == nil && sendErr == nil {
		// The target closed its write side. The client can still send, so the
		// stream stays open until the client's send side ends too.
		select {
		case <-client.done:
		case <-entry.Done():
		case <-ctx.Done():
		}
	}
	var clientErr error
	clientTargetFailed := false
	if isDone(client.done) {
		clientErr, clientTargetFailed = client.err, client.targetFailed
	}

	// Each end of the connection is decided here, in this order. The end of
	// the session comes before a failure of the connection, because the end of
	// a session makes Read and Write of its connections fail.
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case isDone(entry.Done()):
		return sendSessionEnded(stream, entry)
	case errors.Is(clientErr, errNotADataFrame):
		return connect.NewError(connect.CodeInvalidArgument, errNotADataFrame.Error())
	case clientTargetFailed:
		return connect.NewError(connect.CodeUnavailable, "write to the tunnel target: "+clientErr.Error()).WithCause(clientErr)
	case targetErr != nil && clientErr == nil:
		return connect.NewError(connect.CodeUnavailable, "read from the tunnel target: "+targetErr.Error()).WithCause(targetErr)
	case sendErr != nil:
		return sendErr
	case clientErr != nil:
		// The stream failed under the helper, and the watcher then closed the
		// connection, which is why a read can have failed too.
		return clientErr
	}
	return nil
}

// copyTargetToClient sends the target's bytes to the client until the target
// closes its write side, and then sends `eof`. targetErr is a failed read of
// the target, and sendErr is a failed send to the client. Both are nil after
// `eof`. No queue stands between Read and Send, so a slow client holds the
// target back.
func copyTargetToClient(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, conn service.TabTunnelConn) (targetErr, sendErr error) {
	buf := make([]byte, tunnelConnReadSize)
	for {
		n, readErr := conn.Read(buf)
		if n > 0 {
			// Send marshals the frame before it returns, so the next Read can
			// use the buffer again.
			if err := stream.Send(&leapmuxv1.DialTunnelConnResponse{
				Event: &leapmuxv1.DialTunnelConnResponse_Data{Data: buf[:n]},
			}); err != nil {
				return nil, err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil, stream.Send(&leapmuxv1.DialTunnelConnResponse{
				Event: &leapmuxv1.DialTunnelConnResponse_Eof{Eof: &leapmuxv1.TunnelConnEof{}},
			})
		}
		if readErr != nil {
			return readErr, nil
		}
	}
}

// sendSessionEnded sends `session_ended` with the reason of the end of the
// session of entry, as the last message of a connection's stream.
func sendSessionEnded(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, entry *service.TabTunnelEntry) error {
	return stream.Send(&leapmuxv1.DialTunnelConnResponse{
		Event: &leapmuxv1.DialTunnelConnResponse_SessionEnded{SessionEnded: tunnelSessionEnded(entry.Stopped())},
	})
}

// tunnelSessionEnded builds the reason of the end of a session: `stopped`
// when the user stopped it, and `target_lost` otherwise.
func tunnelSessionEnded(stopped bool) *leapmuxv1.TunnelSessionEnded {
	if stopped {
		return &leapmuxv1.TunnelSessionEnded{
			Reason: &leapmuxv1.TunnelSessionEnded_Stopped{Stopped: &leapmuxv1.TunnelSessionStopped{}},
		}
	}
	return &leapmuxv1.TunnelSessionEnded{
		Reason: &leapmuxv1.TunnelSessionEnded_TargetLost{TargetLost: &leapmuxv1.TunnelSessionTargetLost{}},
	}
}

// tunnelSessionEndLabel states the reason of ended in a log line.
func tunnelSessionEndLabel(ended *leapmuxv1.TunnelSessionEnded) string {
	if ended.GetStopped() != nil {
		return "the user stopped it"
	}
	return "the target was lost"
}

// tunnelConnectError maps a failure to open a session or to dial a connection
// to the error of the stream. A refusal of the Worker that dialed keeps its
// code and its message. Any other failure keeps its Connect code (see
// relayError).
func tunnelConnectError(err error) error {
	var refusal *channelwire.RPCError
	if errors.As(err, &refusal) {
		return refusal.ConnectError()
	}
	return relayError(err)
}

// tokenLogAttr is the log attribute for the tab or the terminal of a token.
// It takes its key from SocketKind.logKey, so a tunnel line and a spawn line
// state a tab under the same key.
func tokenLogAttr(info TokenInfo) slog.Attr {
	if info.TerminalID != "" {
		return slog.String(SocketKindTerminal.logKey(), info.TerminalID)
	}
	return slog.String(SocketKindAgent.logKey(), info.TabID)
}

// tunnelLogger returns the logger for the lines of one session or of one of
// its connections. Each line states the tab or the terminal of the token, the
// target Worker and the target address.
func tunnelLogger(info TokenInfo, sessionID string, target service.TabTunnelTarget) *slog.Logger {
	return slog.With(tokenLogAttr(info), "session_id", sessionID,
		"target_worker_id", target.WorkerID,
		"target", net.JoinHostPort(target.Addr, strconv.FormatUint(uint64(target.Port), 10)))
}

// isDone reports whether done has ended.
func isDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
