package hub

import (
	"context"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// WithArtifactViewerRevocations fetches proofs outside the registration lock.
// It applies them under the same lock as identity delivery and token
// replacement, so a delayed reply cannot release a new registration's pins.
func (c *Client) WithArtifactViewerRevocations(ctx context.Context, tabIDs []string, apply func(*leapmuxv1.CheckArtifactViewerRevocationsResponse) error) error {
	c.registrationMu.Lock()
	token, generation := c.authToken, c.registrationGeneration
	c.registrationMu.Unlock()
	if token == "" {
		return errors.New("artifact viewer proofs require a registered Worker")
	}
	reply, err := c.connector.CheckArtifactViewerRevocations(withBearerHeader(ctx, token),
		&leapmuxv1.CheckArtifactViewerRevocationsRequest{TabIds: tabIDs})
	if err != nil {
		return err
	}
	c.registrationMu.Lock()
	defer c.registrationMu.Unlock()
	if c.registrationGeneration != generation {
		return errors.New("the Worker registration changed during the artifact viewer proof request")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return apply(reply)
}
