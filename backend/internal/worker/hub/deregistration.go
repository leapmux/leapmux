package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
)

// Deregister removes the worker its token identifies from the Hub. The
// request has no worker ID on purpose: the token is the only identity, so
// a caller cannot specify another worker. The Hub refuses the only machine
// with the workspace titles and the shared memory, unless acceptLastCopy
// says that the user accepts the loss.
//
// The caller removes its LOCAL credentials only after this succeeds. An
// uncertain outcome -- a transport failure, a cancellation, an
// authentication refusal -- returns an error and the credentials stay,
// because an arbitrary authentication failure is never proof that the
// deletion happened. A repeated call is safe: the Hub accepts one for
// the same retained deleted row, so a retry whose first half succeeded
// completes the second half instead of wedging.
func Deregister(ctx context.Context, endpoint *hubtransport.Endpoint, token string, acceptLastCopy bool) error {
	return deregisterWithClient(ctx, newConnectorClient(endpoint), token, acceptLastCopy)
}

func deregisterWithClient(ctx context.Context, client leapmuxv1connect.WorkerConnectorServiceClient, token string, acceptLastCopy bool) error {
	callCtx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+token)
	if _, err := client.DeregisterSelf(callCtx, &leapmuxv1.DeregisterSelfRequest{AcceptLastCopy: acceptLastCopy}); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("deregistration was cancelled before the hub confirmed it: %w", errors.Join(ctx.Err(), err))
		}
		return fmt.Errorf("the hub did not confirm the deregistration: %w", err)
	}
	slog.Info("the hub removed this worker")
	return nil
}
