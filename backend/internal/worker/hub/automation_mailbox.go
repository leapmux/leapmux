package hub

import (
	"context"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func (c *Client) ClaimMailboxEvents(ctx context.Context, limit uint32) ([]*v1.SealedAutomationEvent, error) {
	ctx, err := c.messagingContext(ctx)
	if err != nil {
		return nil, err
	}
	reply, err := c.connector.ClaimSealedAutomationEvents(ctx, &v1.ClaimSealedAutomationEventsRequest{Limit: limit})
	if err != nil {
		return nil, err
	}
	return reply.GetEvents(), nil
}

func (c *Client) AckMailboxEvents(ctx context.Context, eventIDs []string) error {
	ctx, err := c.messagingContext(ctx)
	if err != nil {
		return err
	}
	_, err = c.connector.AckSealedAutomationEvents(ctx, &v1.AckSealedAutomationEventsRequest{EventIds: eventIDs})
	return err
}
