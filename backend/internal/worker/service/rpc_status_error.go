package service

import (
	"errors"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// rpcStatusError is an error with the code and the text of its RPC answer. A function that returns it needs no
// ResponseWriter, so the Worker can also call that function without a client.
type rpcStatusError struct {
	code    codes.Code
	message string
	domain  leapmuxv1.RpcErrorDomain
	reason  leapmuxv1.RpcErrorReason
	// cause tells a caller inside the Worker why the function failed. The client does not get it.
	cause error
}

func (e *rpcStatusError) Error() string { return e.message }
func (e *rpcStatusError) Unwrap() error { return e.cause }

// invalidArgument returns the refusal of a request that no state of the Worker can accept.
func invalidArgument(message string) *rpcStatusError {
	return &rpcStatusError{code: codes.InvalidArgument, message: message}
}

// withStatus gives err the code of an RPC answer. The client reads the text of err.
func withStatus(code codes.Code, err error) error {
	return &rpcStatusError{code: code, message: err.Error(), cause: err}
}

// needsForce marks err as the refusal of a call that would lose work and did not set its force field.
// The reason lets a client offer the force without a comparison of the message.
func needsForce(err error) error {
	return &rpcStatusError{
		code: codes.FailedPrecondition, message: err.Error(),
		reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_FORCE_REQUIRED, cause: err,
	}
}

// sendStatusError answers with the code and the text of err. The code of an error without one is Internal.
func sendStatusError(sender channel.ResponseWriter, err error) {
	status, ok := errors.AsType[*rpcStatusError](err)
	if !ok {
		sendInternalError(sender, err.Error())
		return
	}
	_ = sender.SendErrorWithDetails(int32(status.code), status.message, status.domain, status.reason)
}
