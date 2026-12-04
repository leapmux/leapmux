// Package setupreply holds the response policy for setup mutations.
package setupreply

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/coder/websocket"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const relayMarker = "leapmux.setup.reply-lost"

// WaitsWhileConnected reports which setup operations can outlast a unary
// response deadline. Caller cancellation and transport closure still end the wait.
func WaitsWhileConnected(method string) bool {
	return method == rpc.WorkerSystemServiceApplySetupProcedure || method == rpc.WorkerSystemServiceResumeSetupProcedure
}

// Lost marks a transport failure after the tunnel sent a setup mutation.
type Lost struct{ Cause error }

func (e *Lost) Error() string { return e.Cause.Error() }
func (e *Lost) Unwrap() error { return e.Cause }

// IsLost reports whether a transport recorded that the mutation was sent.
func IsLost(err error) bool {
	var lost *Lost
	return errors.As(err, &lost)
}

// AfterSend records a lost reply only for Apply and Resume.
func AfterSend(method string, err error) error {
	if WaitsWhileConnected(method) && TransportLost(err) {
		return &Lost{Cause: err}
	}
	return err
}

// TransportLost matches concrete failures that can hide a response. A
// Connect reply from the peer is its verdict, even if it reports a deadline.
func TransportLost(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var verdict *connect.Error
	if errors.As(err, &verdict) && verdict.IsRemote() {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusAbnormalClosure, websocket.StatusNoStatusRcvd:
		return true
	default:
		return false
	}
}

// MarkRelayed preserves the relay's code and message. Connect does not send
// the local error cause, so the IPC reply carries it as an error detail.
func MarkRelayed(verdict *connect.Error, cause error) *connect.Error {
	if !IsLost(cause) {
		return verdict
	}
	detail, err := connectproto.NewErrorDetail(wrapperspb.String(relayMarker))
	if err != nil {
		return verdict
	}
	return verdict.WithDetail(detail)
}

// IsRelayedLoss checks for a reply loss reported by the worker's IPC relay.
func IsRelayedLoss(err error) bool {
	var verdict *connect.Error
	if !errors.As(err, &verdict) || !verdict.IsRemote() {
		return false
	}
	for _, detail := range verdict.Details() {
		value, _ := connectproto.UnmarshalErrorDetail(detail)
		if marker, ok := value.(*wrapperspb.StringValue); ok && marker.GetValue() == relayMarker {
			return true
		}
	}
	return false
}
