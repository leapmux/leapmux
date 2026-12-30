package service

import (
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/grpc/codes"
)

// creationAbortedError identifies a proven rejection, cancellation, or unusable
// publication. Observation failures must never use this type. Clients can finish
// local attempt bookkeeping after this response without deleting canonical tabs.
type creationAbortedError struct{ message string }

func (e *creationAbortedError) Error() string { return e.message }

// Only a proven refusal before commit permits a new request identity.
func sendCreationRefused(sender channel.ResponseWriter, message string) {
	_ = sender.SendErrorWithDetails(int32(codes.FailedPrecondition), message, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED)
}

// sendOpenerRefused answers with the error of refuseOpenerOfEndedRun.
func sendOpenerRefused(sender channel.ResponseWriter, err error) {
	if _, ok := errors.AsType[*rpcStatusError](err); ok {
		sendCreationRefused(sender, err.Error())
		return
	}
	sendInternalError(sender, err.Error())
}

func sendCreationError(sender channel.ResponseWriter, err error) {
	if _, ok := errors.AsType[*creationAbortedError](err); ok {
		_ = sender.SendError(int32(codes.Aborted), err.Error())
		return
	}
	sendFailedPrecondition(sender, err.Error())
}
