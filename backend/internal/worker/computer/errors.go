package computer

import (
	"errors"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// DomainError carries a gRPC status code, RpcErrorReason, and safe message so
// WorkerComputerService maps Manager errors directly onto Connect/gRPC details.
type DomainError struct {
	Code    codes.Code
	Reason  leapmuxv1.RpcErrorReason
	Message string
	// fromCompanion is true when the companion answered a request with this error.
	fromCompanion bool
	// typedCharacters is the number of the characters that arrived of a text that the
	// companion stopped.
	typedCharacters int
}

func (e *DomainError) Error() string { return e.Message }

// expectationMismatch reports whether the focused application or window is not the
// one that the action expects.
func expectationMismatch(err error) bool {
	var refusal *DomainError
	return errors.As(err, &refusal) && refusal.Reason == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH
}

// companionRefused reports whether the companion refused a request, so the request
// had no effect. The effect is unknown after each other error of a companion call.
func companionRefused(err error) bool {
	var refusal *DomainError
	return errors.As(err, &refusal) && refusal.fromCompanion && refusal.Code != codes.DeadlineExceeded
}

func newDomainError(code codes.Code, reason leapmuxv1.RpcErrorReason, msg string) *DomainError {
	return &DomainError{Code: code, Reason: reason, Message: msg}
}
