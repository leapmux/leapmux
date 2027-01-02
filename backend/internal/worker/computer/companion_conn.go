package computer

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The connection to the companion: requests with their replies, and one-way messages. Each
// envelope has its length in front, as 4 bytes in big-endian order.

type companionConn struct {
	conn net.Conn
	// writeTimeout limits the write of one frame. 0 selects defaultIPCRPCTimeout.
	writeTimeout       time.Duration
	writeOnce          sync.Once
	writeSlot          chan struct{}
	pendingMu          sync.Mutex
	pending            map[uint64]chan *computeripcv1.IpcEnvelope
	nextReqID          atomic.Uint64
	closed             chan struct{}
	closeOnce          sync.Once
	openH264Configured bool // Guarded by Manager.mu.
	// availability is what the companion last reported. It is never nil after the
	// hello. Manager.mu guards the field, and nobody changes the message.
	availability *leapmuxv1.ComputerAvailability
	// managed is true when the Worker started this companion.
	managed bool // Guarded by Manager.mu.
}

func (c *companionConn) close() {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.pendingMu.Unlock()
	})
}

func (c *companionConn) send(env *computeripcv1.IpcEnvelope) error {
	ctx, cancel := context.WithTimeout(context.Background(), defaultIPCRPCTimeout)
	defer cancel()
	return c.sendContext(ctx, env, nil)
}

// sendContext writes env. ctx limits the wait for the write slot and the time of the
// caller, and not the write itself. All sessions share this connection, so a request
// that ends during its write must not damage the stream. The write then finishes
// without the caller. Only an I/O error, or a write that exceeds writeTimeout, closes
// the connection.
//
// admit, when it is not nil, runs directly before the write, and an error of admit
// stops the request. Each change of the controller first changes the state under
// Manager.mu, and then sends its own request through the same write slot. An admitted
// request is thus on the wire before the request of the change, and the companion
// releases the inputs of both. admit can lock Manager.mu, because no code waits for
// the write slot while it holds Manager.mu.
func (c *companionConn) sendContext(ctx context.Context, env *computeripcv1.IpcEnvelope, admit func() error) error {
	frame, err := encodeIPCFrame(env)
	if err != nil {
		return err
	}
	c.writeOnce.Do(func() { c.writeSlot = make(chan struct{}, 1) })
	select {
	case c.writeSlot <- struct{}{}:
	case <-c.closed:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	release := func() { <-c.writeSlot }
	if err := ctx.Err(); err != nil {
		release()
		return err
	}
	if admit != nil {
		if err := admit(); err != nil {
			release()
			return err
		}
	}
	written := make(chan error, 1)
	go func() {
		defer release()
		written <- c.writeFrame(frame)
	}()
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *companionConn) writeFrame(frame []byte) error {
	limit := c.writeTimeout
	if limit <= 0 {
		limit = defaultIPCRPCTimeout
	}
	err := c.conn.SetWriteDeadline(time.Now().Add(limit))
	if err == nil {
		_, err = c.conn.Write(frame)
	}
	if err != nil {
		// No other request can follow an incomplete frame.
		c.close()
	}
	return err
}

func (c *companionConn) call(ctx context.Context, env *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, error) {
	return c.callAdmitted(ctx, env, nil)
}

// callAdmitted sends env only when admit still permits it directly before the write.
// See sendContext.
func (c *companionConn) callAdmitted(ctx context.Context, env *computeripcv1.IpcEnvelope, admit func() error) (*computeripcv1.IpcEnvelope, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultIPCRPCTimeout)
		defer cancel()
	}
	reqID := c.nextReqID.Add(1)
	env.RequestId = reqID
	ch := make(chan *computeripcv1.IpcEnvelope, 1)

	c.pendingMu.Lock()
	select {
	case <-c.closed:
		c.pendingMu.Unlock()
		return nil, newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "computer companion disconnected")
	default:
		c.pending[reqID] = ch
	}
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
	}()
	if err := c.sendContext(ctx, env, admit); err != nil {
		var refusal *DomainError
		switch {
		case errors.As(err, &refusal):
			return nil, refusal
		case ctx.Err() != nil:
			return nil, companionCallContextError(ctx.Err())
		default:
			return nil, companionUnavailable("failed to reach computer companion")
		}
	}

	select {
	case resp, ok := <-ch:
		if !ok || resp == nil {
			return nil, newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "computer companion disconnected")
		}
		if errResp := resp.GetErrorResp(); errResp != nil {
			code := codes.Code(errResp.GetCode())
			if code == codes.OK {
				code = codes.FailedPrecondition
			}
			refusal := newDomainError(code, errResp.GetReason(), errResp.GetMessage())
			refusal.fromCompanion = true
			refusal.typedCharacters = int(errResp.GetTypedCharacters())
			return nil, refusal
		}
		return resp, nil
	case <-c.closed:
		return nil, newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "computer companion disconnected")
	case <-ctx.Done():
		return nil, companionCallContextError(ctx.Err())
	}
}

func companionCallContextError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return newDomainError(codes.DeadlineExceeded, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "computer companion timed out")
	}
	return err
}

func streamConfigRequest(tabID string, generation uint64, displayID string, config watcherStreamConfig) *computeripcv1.IpcEnvelope {
	return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdateStreamConfig{
		UpdateStreamConfig: &computeripcv1.UpdateStreamConfigRequest{
			TabId: tabID, SessionGeneration: generation, DisplayId: displayID,
			StreamConfig: config.primary, LowTierConfig: config.low,
		},
	}}
}

// updateStreamConfig keeps the present display.
func (c *companionConn) updateStreamConfig(tabID string, generation uint64, config watcherStreamConfig) {
	_ = c.send(streamConfigRequest(tabID, generation, "", config))
}

// selectDisplay changes the display that a session shows and controls. It returns after
// the companion shows that display.
func (c *companionConn) selectDisplay(ctx context.Context, tabID string, generation uint64, displayID string, config watcherStreamConfig) error {
	reply, err := c.call(ctx, streamConfigRequest(tabID, generation, displayID, config))
	if err != nil {
		return err
	}
	if reply.GetUpdateStreamConfigResp() == nil {
		return companionUnavailable("The companion did not confirm the display.")
	}
	return nil
}

func (c *companionConn) sendMediaFeedback(tabID string, generation uint64, lowTier bool, feedback *leapmuxv1.MediaFeedback) {
	_ = c.send(&computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_MediaFeedback{
			MediaFeedback: &computeripcv1.MediaFeedbackPush{
				TabId: tabID, SessionGeneration: generation, LowTier: lowTier, Feedback: feedback,
			},
		},
	})
}

func policyRequest(hotkey, openH264Path string) *computeripcv1.IpcEnvelope {
	return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdatePolicy{
		UpdatePolicy: &computeripcv1.UpdatePolicyRequest{PanicHotkey: hotkey, Openh264Path: openH264Path},
	}}
}

// updatePolicy closes the connection when the companion does not confirm the policy. It
// could otherwise keep the old stop shortcut, which is the only local stop.
func (c *companionConn) updatePolicy(ctx context.Context, hotkey string) error {
	err := c.sendPolicy(ctx, hotkey, "")
	if err != nil {
		c.close()
	}
	return err
}

func encodeIPCFrame(env *computeripcv1.IpcEnvelope) ([]byte, error) {
	frame, err := proto.MarshalOptions{}.MarshalAppend(make([]byte, 4), env)
	if err != nil {
		return nil, err
	}
	size := len(frame) - 4
	if size > maxIPCFrameBytes {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED,
			fmt.Sprintf("the request is too large for the computer companion: %d bytes, and the limit is %d", size, maxIPCFrameBytes))
	}
	binary.BigEndian.PutUint32(frame, uint32(size))
	return frame, nil
}

func writeIPCEnvelope(w io.Writer, env *computeripcv1.IpcEnvelope) error {
	frame, err := encodeIPCFrame(env)
	if err != nil {
		return err
	}
	_, err = w.Write(frame)
	return err
}

func readIPCEnvelope(r io.Reader) (*computeripcv1.IpcEnvelope, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(hdr[:])
	if size == 0 || size > maxIPCFrameBytes {
		return nil, fmt.Errorf("invalid ipc frame length: %d", size)
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	var env computeripcv1.IpcEnvelope
	if err := proto.Unmarshal(buf, &env); err != nil {
		return nil, err
	}
	return &env, nil
}
