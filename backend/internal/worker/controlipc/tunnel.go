package controlipc

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/worker/service"
)

// The HTTP/2 stream limit and flow-control windows of the tab socket.
//
// The streams of one CLI process share one HTTP/2 connection, and each tunnel
// connection of a command is one stream. Go's server gives a connection and
// each stream the same receive buffer by default, so one stream whose handler
// stops reading takes the whole window of its connection: one tunnel target
// that stops reading then stalls every other connection of the command.
//
// The receive buffer of one stream must be at least 65,535 bytes (the RFC 9113
// §6.9.2 default initial stream window). Go's HTTP/2 server initializes stream
// 1's inflow window to MaxReceiveBufferPerStream before the client reads or
// acknowledges the server's SETTINGS frame, while Go's HTTP/2 client
// legitimately sends up to 65,535 bytes on stream 1 immediately. A smaller
// value (such as 40 KiB) resets stream 1 with FLOW_CONTROL_ERROR on fresh CLI
// unary calls whose body exceeds the buffer (for example `leapmux artifact
// publish` with a 112 KiB HTML file). 64 KiB also holds one whole tunnel data
// frame of either side (tunnelflow.MaxChunkBytes bytes) with its envelope.
//
// The receive buffer of the connection is therefore the receive buffer of one
// stream times the maximum number of streams, in the code and not by hand. A
// stream that does not read holds its own buffer at most, and the others keep
// theirs. Go's http2 server accepts MaxReceiveBufferPerConnection up to
// math.MaxInt32 (the stalled-target test and connection-window test verify that
// Go honors the full product rather than falling back to the 1 MiB default).
//
// The stream limit must be at least 100. Go's client assumes a limit of 100
// streams on a new connection until it reads the server's SETTINGS, and the
// server refuses each stream above its own limit before then. The client
// cannot retry a refused tunnel stream, because the body of the request is a
// pipe, so the CLI would report a failed dial for that connection. After the
// SETTINGS, Go's client opens another connection beyond
// http2MaxConcurrentStreams streams.
const (
	http2MaxConcurrentStreams = 100
	http2StreamReceiveBuffer  = 64 << 10
	http2ConnReceiveBuffer    = http2MaxConcurrentStreams * http2StreamReceiveBuffer
)

// tunnelConnReadSize is the size of the buffer for one read from a tunnel
// target, and so the largest `data` frame that the Worker sends. The CLI
// splits its writes at the same limit (ipcTunnelFrameSize in
// internal/cli/control/cmd), because both take tunnelflow.MaxChunkBytes, the
// one chunk size of the tunnel data path.
const tunnelConnReadSize = tunnelflow.MaxChunkBytes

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
	// A Worker that stops admits no new session. The session would open a path
	// to its target and publish two lists, only to end at once. A session that
	// opens as the Worker starts to stop still ends through the lifetime below.
	if h.lifetime.Err() != nil {
		return connect.NewError(connect.CodeUnavailable, "the worker is stopping")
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
	entry, ok := h.tabTunnels.Open(h.router.UserID, source, target, session)
	if !ok {
		session.Close()
		return connect.NewError(connect.CodeInternal, "the worker has no owner for a tunnel session")
	}
	sessionID := entry.SessionID()
	log := tunnelLogger(info, sessionID, target)
	log.Info("tab tunnel session opened")

	sendErr := stream.Send(&leapmuxv1.OpenTunnelSessionResponse{
		Event: &leapmuxv1.OpenTunnelSessionResponse_Opened{
			Opened: &leapmuxv1.TunnelSessionOpened{SessionId: sessionID},
		},
	})
	streamEnded := sendErr != nil
	if sendErr == nil {
		// The lifetime ends when the Worker starts to stop, before the socket
		// closes. Nothing else ends a session to this Worker before that close,
		// which ends the stream with no reason.
		select {
		case <-ctx.Done():
			streamEnded = !entry.Stopped() && h.lifetime.Err() == nil && !isDone(session.Done())
		case <-session.Done():
		case <-h.lifetime.Done():
		}
	}
	// MarkStreamEnded and End come before Close. A dial that arrives after End
	// finds no session and answers NotFound, and the client then reads the
	// reason of the end on this stream. A dial that arrives before End finds
	// the session and reads the reason on its own stream — or cancels when
	// streamEnded is set, so a closing socket cannot misreport target_lost.
	if streamEnded {
		entry.MarkStreamEnded()
	}
	h.tabTunnels.End(sessionID)
	session.Close()

	switch {
	case sendErr != nil:
		log.Info("tab tunnel session ended", "reason", "the stream failed", "error", sendErr)
		return sendErr
	case ctx.Err() != nil:
		log.Info("tab tunnel session ended", "reason", "the stream ended")
		return ctx.Err()
	}
	ended := h.sessionEnded(entry)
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
			return h.sendSessionEnded(stream, entry)
		}
		return tunnelConnectError(err)
	}
	log.Info("tab tunnel connection opened")
	outcome := h.bridgeTunnelConn(ctx, stream, entry, conn)
	log.Info("tab tunnel connection ended", "error", outcome)
	return outcome
}

// clientToTarget is the state of the helper goroutine of one connection.
type clientToTarget struct {
	// done ends when the helper ended. err is final then.
	done chan struct{}
	// failed ends, after done, when the helper ended with an error. This order
	// lets the handler read err after the watcher wakes on failed.
	failed chan struct{}
	// err is nil when the client ended its send side and the write side of
	// the target is closed. A *targetWriteError is a failed Write or
	// CloseWrite of the target, and not a failure of the stream.
	err error
}

// targetWriteError is a failed Write or CloseWrite of the tunnel target.
type targetWriteError struct{ err error }

func (e *targetWriteError) Error() string { return "write to the tunnel target: " + e.err.Error() }

func (e *targetWriteError) Unwrap() error { return e.err }

// run copies the client's frames to the target until the client ends its send
// side, a frame is not data, the target refuses a write, or the stream fails.
// No queue stands between Receive and Write, so a slow target holds the
// client's Send back through the flow control of the stream.
func (c *clientToTarget) run(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, conn service.TabTunnelConn) {
	c.err = copyClientToTarget(stream, conn)
	// done ends first. The end of failed makes the watcher close the
	// connection, which wakes the handler, and the handler then reads err only
	// when done has ended. In the other order, the handler can wake before
	// done ends and report the closed connection in place of this error.
	close(c.done)
	if c.err != nil {
		close(c.failed)
	}
}

func copyClientToTarget(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, conn service.TabTunnelConn) error {
	for {
		req, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			// The client half-closed its send side: close the write side of
			// the target, which can still answer.
			if err := conn.CloseWrite(); err != nil {
				return &targetWriteError{err: err}
			}
			return nil
		}
		if err != nil {
			return err
		}
		frame, ok := req.GetFrame().(*leapmuxv1.DialTunnelConnRequest_Data)
		if !ok {
			return errNotADataFrame
		}
		if _, err := conn.Write(frame.Data); err != nil {
			return &targetWriteError{err: err}
		}
	}
}

// bridgeTunnelConn copies between the stream and the connection until both
// directions ended, and closes the connection on every path.
//
// It does not watch the lifetime of the handler. At a stop of the Worker, the
// handler of the session closes the session, and that ends entry.Done.
func (h *handler) bridgeTunnelConn(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, entry *service.TabTunnelEntry, conn service.TabTunnelConn) error {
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
	if isDone(client.done) {
		clientErr = client.err
	}
	var writeErr *targetWriteError

	// Each end of the connection is decided here, in this order. The end of
	// the session comes before a failure of the connection, because the end of
	// a session makes Read and Write of its connections fail.
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case isDone(entry.Done()):
		return h.sendSessionEnded(stream, entry)
	case errors.Is(clientErr, errNotADataFrame):
		return connect.NewError(connect.CodeInvalidArgument, errNotADataFrame.Error())
	case errors.As(clientErr, &writeErr):
		return connect.NewError(connect.CodeUnavailable, writeErr.Error()).WithCause(writeErr.err)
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
// session of entry, as the last message of a connection's stream. When the
// session's own stream ended first (such as a closing tab control socket),
// it cancels the connection stream instead of reporting target_lost.
func (h *handler) sendSessionEnded(stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream, entry *service.TabTunnelEntry) error {
	if entry.StreamEnded() {
		return context.Canceled
	}
	return stream.Send(&leapmuxv1.DialTunnelConnResponse{
		Event: &leapmuxv1.DialTunnelConnResponse_SessionEnded{SessionEnded: h.sessionEnded(entry)},
	})
}

// sessionEnded builds the reason of the end of the session of entry, after the
// session ended:
//
//   - `stopped` when the user stopped it.
//   - `worker_stopping` when the lifetime of the handler ended. A stop of the
//     Worker ends that lifetime first, and only then closes the channels to
//     the sibling Workers, so a session whose channel closed at the stop reads
//     this reason and never `target_lost`.
//   - `target_lost` otherwise.
//
// Stop marks the entry before it closes the session, and the mark stays after
// End removed the entry, so a reader that wakes on the end of the session reads
// the mark.
func (h *handler) sessionEnded(entry *service.TabTunnelEntry) *leapmuxv1.TunnelSessionEnded {
	reason := leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_TARGET_LOST
	switch {
	case entry.Stopped():
		reason = leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_STOPPED
	case h.lifetime.Err() != nil:
		reason = leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_WORKER_STOPPING
	}
	return &leapmuxv1.TunnelSessionEnded{Reason: reason}
}

// tunnelSessionEndLabel states the reason of ended in a log line.
func tunnelSessionEndLabel(ended *leapmuxv1.TunnelSessionEnded) string {
	switch ended.GetReason() {
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_STOPPED:
		return "the user stopped it"
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_TARGET_LOST:
		return "the target was lost"
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_WORKER_STOPPING:
		return "the worker is stopping"
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_UNSPECIFIED:
	}
	return ended.GetReason().String()
}

// tunnelConnectError maps a failure to open a session or to dial a connection
// to the error of the stream. A refusal of the Worker that dialed keeps its
// code and its message. Any other failure keeps its Connect code (see
// relayError).
func tunnelConnectError(err error) error {
	if refusal, ok := errors.AsType[*channelwire.RPCError](err); ok {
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
		"target", service.TunnelTargetAddress(target.Addr, target.Port))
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
