package hub

import (
	"context"
	"errors"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func (c *Client) ClaimMailboxEvents(ctx context.Context, limit uint32) ([]*v1.SealedAutomationEvent, error) {
	c.registrationMu.Lock()
	token := c.authToken
	c.registrationMu.Unlock()
	if token == "" {
		return nil, errors.New("the Worker has no Hub credential")
	}
	reply, err := c.connector.ClaimSealedAutomationEvents(withBearerHeader(ctx, token), &v1.ClaimSealedAutomationEventsRequest{Limit: limit})
	if err != nil {
		return nil, err
	}
	return reply.GetEvents(), nil
}

func (c *Client) AckMailboxEvents(ctx context.Context, eventIDs []string) error {
	c.registrationMu.Lock()
	token := c.authToken
	c.registrationMu.Unlock()
	if token == "" {
		return errors.New("the Worker has no Hub credential")
	}
	_, err := c.connector.AckSealedAutomationEvents(withBearerHeader(ctx, token), &v1.AckSealedAutomationEventsRequest{EventIds: eventIDs})
	return err
}
