package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/tunnelflow"
)

// ipcTunnelFrameSize is the largest `data` frame that a stream of the tab path
// sends. It is tunnelflow.MaxChunkBytes, the one chunk size of the tunnel data
// path, which the Worker also reads at. The Worker gives each stream of the
// tab socket a receive buffer that holds one such frame and its envelope, and
// a test of the tab socket checks that against this same constant.
const ipcTunnelFrameSize = tunnelflow.MaxChunkBytes

// ipcTunnelSession is the tunnelSession of a command inside a LeapMux tab. The
// tab's Worker holds the session and carries each of its connections: this
// process holds one server stream for the session, and one bidirectional
// stream for each connection, on the tab's control socket.
//
// Both RPCs use the stream client of the socket, which has no timeout: the
// unary client ends a body after 60 seconds.
type ipcTunnelSession struct {
	client    leapmuxv1connect.ControlIPCServiceClient
	workerID  string
	sessionID string
	// lifeCtx is the life of the session's stream and of every stream of a
	// connection. cancel ends it.
	lifeCtx context.Context
	cancel  context.CancelFunc
	stream  leapmuxv1connect.ControlIPCServiceOpenTunnelSessionClientStream

	// done ends when the session's stream ended. end is final then.
	done chan struct{}
	end  tunnelSessionEnd
}

// openIPCTunnelSession asks the Worker of the tab's control socket for a tunnel
// session to host:port on workerID, and waits for it to open. openCtx limits
// the open only. The session lives on lifeCtx, because both callers cancel
// openCtx as soon as the open returns.
func openIPCTunnelSession(openCtx, lifeCtx context.Context, c *control.WorkerIPCClient, workerID, host string, port uint16) (tunnelSession, error) {
	client, err := c.ControlIPCStreamService()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(lifeCtx)
	// The stream does not live on openCtx, so openCtx ends the wait for the
	// first message by ending the stream.
	stopOpenLimit := context.AfterFunc(openCtx, cancel)
	stream, opened, err := receiveTunnelSessionOpened(ctx, client, &leapmuxv1.OpenTunnelSessionRequest{
		TargetWorkerId: workerID,
		TargetAddr:     host,
		TargetPort:     uint32(port),
	})
	if !stopOpenLimit() {
		cancel()
		return nil, openCtx.Err()
	}
	if err != nil {
		cancel()
		return nil, ipcTunnelOpenError(err)
	}
	s := &ipcTunnelSession{
		client:    client,
		workerID:  workerID,
		sessionID: opened.GetSessionId(),
		lifeCtx:   ctx,
		cancel:    cancel,
		stream:    stream,
		done:      make(chan struct{}),
	}
	go s.watch()
	return s, nil
}

// receiveTunnelSessionOpened opens the session's stream and reads its first
// message, which must be `opened`.
func receiveTunnelSessionOpened(ctx context.Context, client leapmuxv1connect.ControlIPCServiceClient, req *leapmuxv1.OpenTunnelSessionRequest) (leapmuxv1connect.ControlIPCServiceOpenTunnelSessionClientStream, *leapmuxv1.TunnelSessionOpened, error) {
	stream, err := client.OpenTunnelSession(ctx, req)
	if err != nil {
		return stream, nil, err
	}
	first, err := stream.Receive()
	if err != nil {
		_ = stream.Close()
		if errors.Is(err, io.EOF) {
			err = errors.New("the worker ended the tunnel session before it opened")
		}
		return stream, nil, err
	}
	opened := first.GetOpened()
	if opened == nil {
		_ = stream.Close()
		return stream, nil, fmt.Errorf("the worker answered a tunnel session with %T before it opened the session", first.GetEvent())
	}
	if opened.GetSessionId() == "" {
		_ = stream.Close()
		return stream, nil, errors.New("the worker opened a tunnel session with no id")
	}
	return stream, opened, nil
}

// ipcTunnelOpenError maps a failed open of a session. A target that the Worker
// refused keeps the Worker's code and message, as a refused dial does on the
// Hub path. Every other failure is a channel that did not open, so an
// unreachable Worker reads as worker_offline on both transports.
func ipcTunnelOpenError(err error) error {
	if refusal, ok := workerRefusal(err); ok && refusal.Code == int32(connect.CodeInvalidArgument) {
		return refusal
	}
	return &codedRPCError{Code: stageChannelOpenFailed, Cause: err}
}

// watch reads the session's stream until it ends, and then ends Done. The
// Worker states the reason of an end that it decided in an `ended` message. A
// stream that ends without one ended because the socket closed.
func (s *ipcTunnelSession) watch() {
	defer close(s.done)
	end := tunnelEndSocketClosed
	for {
		msg, err := s.stream.Receive()
		if err != nil {
			break
		}
		if ended := msg.GetEnded(); ended != nil {
			end = tunnelSessionEndOf(ended)
		}
	}
	s.end = end
}

// tunnelSessionEndOf maps the reason that the Worker states for the end of a
// session. A reason that this CLI does not know reads as a lost target.
func tunnelSessionEndOf(ended *leapmuxv1.TunnelSessionEnded) tunnelSessionEnd {
	switch ended.GetReason() {
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_STOPPED:
		return tunnelEndStopped
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_WORKER_STOPPING:
		return tunnelEndWorkerStopping
	case leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_TARGET_LOST,
		leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_UNSPECIFIED:
		return tunnelEndTargetLost
	}
	return tunnelEndTargetLost
}

func (s *ipcTunnelSession) Done() <-chan struct{} { return s.done }

func (s *ipcTunnelSession) EndError() error {
	return tunnelSessionEndError(s.end, s.workerID)
}

// Close ends the session's stream. The Worker then closes the session and
// every connection of it.
func (s *ipcTunnelSession) Close() {
	s.cancel()
	_ = s.stream.Close()
}

// Dial opens one connection of the session and waits for its first message.
// ctx limits only that wait: the stream lives on the life of the session,
// because the caller cancels ctx as soon as Dial returns.
func (s *ipcTunnelSession) Dial(ctx context.Context) (tunnelStream, error) {
	streamCtx, cancel := context.WithCancel(s.lifeCtx)
	stream, err := s.client.DialTunnelConn(streamCtx)
	if err != nil {
		mapped := ipcTunnelStreamError(streamCtx, err, s.workerID)
		cancel()
		return nil, mapped
	}
	conn := &ipcTunnelStream{stream: stream, ctx: streamCtx, cancel: cancel, workerID: s.workerID}
	stopDialLimit := context.AfterFunc(ctx, conn.close)
	first, err := conn.open(s.sessionID)
	if !stopDialLimit() {
		conn.close()
		return nil, ctx.Err()
	}
	if err != nil {
		// Map the failure before the close ends the stream's context.
		mapped := ipcTunnelStreamError(streamCtx, err, s.workerID)
		notFound := isRemoteConnectCode(err, connect.CodeNotFound)
		conn.close()
		if notFound {
			return nil, s.endOfRemovedSession(ctx)
		}
		return nil, mapped
	}
	switch event := first.GetEvent().(type) {
	case *leapmuxv1.DialTunnelConnResponse_Opened:
		return conn, nil
	case *leapmuxv1.DialTunnelConnResponse_SessionEnded:
		conn.close()
		return nil, tunnelSessionEndError(tunnelSessionEndOf(event.SessionEnded), s.workerID)
	default:
		conn.close()
		return nil, fmt.Errorf("the worker answered a tunnel dial with %T before it opened the connection", event)
	}
}

// endOfRemovedSession returns the reason of the session's end after the Worker
// answered a dial with NotFound. The Worker answers NotFound only after its
// handler removed the session from its store, and that handler then ends the
// session's stream with the reason, so the wait cannot hang. ctx limits it
// also.
func (s *ipcTunnelSession) endOfRemovedSession(ctx context.Context) error {
	select {
	case <-s.done:
		return s.EndError()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ipcTunnelStream is one connection of an ipcTunnelSession: a bidirectional
// stream on the tab's control socket.
//
// A Connect client stream allows one goroutine in Send and one in Receive.
// Read and Write can run on two goroutines, which is that case. Close can run
// on a third one: it calls neither Send nor Receive.
type ipcTunnelStream struct {
	stream   leapmuxv1connect.ControlIPCServiceDialTunnelConnClientStream
	ctx      context.Context
	cancel   context.CancelFunc
	workerID string

	closeOnce sync.Once

	// pending is the rest of a frame that was larger than the caller's buffer.
	// readErr is the final result of the read side. Only Read uses them.
	pending []byte
	readErr error
}

// open sends the `open` frame and returns the first message of the stream. A
// stream that ends with no message gives io.EOF, which Dial maps as every
// other failure of the stream.
func (s *ipcTunnelStream) open(sessionID string) (*leapmuxv1.DialTunnelConnResponse, error) {
	err := s.stream.Send(&leapmuxv1.DialTunnelConnRequest{
		Frame: &leapmuxv1.DialTunnelConnRequest_Open{Open: &leapmuxv1.DialTunnelConnOpen{SessionId: sessionID}},
	})
	// A Send that fails with io.EOF says only that the Worker ended the
	// stream. Receive returns what the Worker sent.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return s.stream.Receive()
}

// Read returns the bytes that the target sent. It returns io.EOF after the
// target closed its write side, and after a stream that ended with no error.
// When the session ended under the connection, it returns the error of that
// end. Each result that ends the stream is final: a later Read returns it
// again.
func (s *ipcTunnelStream) Read(p []byte) (int, error) {
	for len(s.pending) == 0 {
		if s.readErr != nil {
			return 0, s.readErr
		}
		msg, err := s.stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) && s.ctx.Err() == nil {
				s.readErr = io.EOF
			} else {
				s.readErr = ipcTunnelStreamError(s.ctx, err, s.workerID)
			}
			return 0, s.readErr
		}
		switch event := msg.GetEvent().(type) {
		case *leapmuxv1.DialTunnelConnResponse_Data:
			s.pending = event.Data
		case *leapmuxv1.DialTunnelConnResponse_Eof:
			s.readErr = io.EOF
		case *leapmuxv1.DialTunnelConnResponse_SessionEnded:
			s.readErr = tunnelSessionEndError(tunnelSessionEndOf(event.SessionEnded), s.workerID)
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

// Write sends p in `data` frames of at most ipcTunnelFrameSize. When the Worker
// already ended the stream, it returns io.EOF: the reader of the stream then
// gets the reason.
func (s *ipcTunnelStream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), ipcTunnelFrameSize)]
		err := s.stream.Send(&leapmuxv1.DialTunnelConnRequest{
			Frame: &leapmuxv1.DialTunnelConnRequest_Data{Data: chunk},
		})
		if err != nil {
			if errors.Is(err, io.EOF) && s.ctx.Err() == nil {
				return written, io.EOF
			}
			return written, ipcTunnelStreamError(s.ctx, err, s.workerID)
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

// CloseWrite half-closes the send side. The Worker then closes the write side
// of the target, which can still answer.
func (s *ipcTunnelStream) CloseWrite() error {
	return s.stream.CloseSend()
}

// Close ends the stream. A second call does nothing.
//
// It does not wait for the Worker. A caller that needs its last write
// delivered calls CloseWrite and reads to io.EOF first, as pipeBidirectional
// and bridgeStdioToConn do.
func (s *ipcTunnelStream) Close() error {
	s.close()
	return nil
}

// close cancels the stream's context and closes the Connect stream. The cancel
// alone does not reach the Worker: Go's HTTP/2 client does not act on a
// cancelled context while the request body of a stream is open and idle, and a
// bidirectional stream keeps it open. The Connect stream's Close closes the
// request body and the response body, and is safe beside Send and Receive.
func (s *ipcTunnelStream) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.stream.Close()
	})
}

// ipcTunnelStreamError maps a failure of a connection's stream, for Dial, Read
// and Write alike:
//
//  1. The stream's own context ended: net.ErrClosed. The caller closed it.
//  2. The Worker refused the stream: the refusal that workerRefusal returns,
//     as the Hub path gives.
//  3. Any other failure, Canceled included: the tab's control socket closed.
//     A socket that closes its connection first gives a transport failure.
func ipcTunnelStreamError(streamCtx context.Context, err error, workerID string) error {
	if streamCtx.Err() != nil {
		return net.ErrClosed
	}
	if refusal, ok := workerRefusal(err); ok {
		return refusal
	}
	return tunnelSessionEndError(tunnelEndSocketClosed, workerID)
}

// workerRefusal returns err as a *channelwire.RPCError, with the code and the
// message that the Worker sent, when the Worker sent err with a code other
// than Canceled. The Worker sends Canceled only for a request that its closing
// socket cancelled. ok is false for every other err, and so for a Connect
// error that this side made, such as a response that does not decode.
//
// A lost connection is remote too: connect-go reports it as Unavailable and
// keeps the transport error, such as an unexpected EOF, as the cause. The
// Worker sends only a code and a message. A cause stays in this process, so a
// verdict the Worker sent has none.
func workerRefusal(err error) (refusal *channelwire.RPCError, ok bool) {
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || !connectErr.IsRemote() || connectErr.Code() == connect.CodeCanceled || connectErr.Unwrap() != nil {
		return nil, false
	}
	return &channelwire.RPCError{Code: int32(connectErr.Code()), Message: connectErr.Message()}, true
}

// isRemoteConnectCode reports whether err is a refusal of the Worker with
// code.
func isRemoteConnectCode(err error, code connect.Code) bool {
	refusal, ok := workerRefusal(err)
	return ok && refusal.Code == int32(code)
}
