package controlipctest

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// SourceOfToken is the CallSource of a Router whose test has no Worker service. It states what the control token of the
// tab holds, and no Automation run.
func SourceOfToken(_ context.Context, caller channel.Caller) (*leapmuxv1.CallSource, error) {
	return channel.CallSourceOf(caller), nil
}
