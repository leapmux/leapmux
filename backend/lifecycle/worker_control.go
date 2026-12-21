package lifecycle

import (
	"context"
	"errors"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// WorkerControl describes this process. Only a supervised child can reserve
// a replacement or an exit over its inherited pipes.
type WorkerControl struct {
	LaunchKind                    v1.WorkerLaunchKind
	AttemptID, RestartOperationID string
	SshManaged, EphemeralSetup    bool
	Prepare                       func(context.Context, v1.WorkerLifecycleAction, string) (*WorkerReservation, error)
	RequestStop                   func()
}

// ErrWorkerCommitRefused means the supervisor declined shutdown for this
// reservation. A failed exchange has an uncertain outcome.
var ErrWorkerCommitRefused = errors.New("the Worker supervisor refused to commit shutdown")

type WorkerReservation struct {
	Commit func() error
	Abort  func() error
}

// WorkerLifecycleVerifier admits one reviewed operation on its original
// embedded or detached instance.
type WorkerLifecycleVerifier func(ctx context.Context, reviewID, stageID string, action v1.WorkerLifecycleAction, admit func() error) (operationID string, err error)
