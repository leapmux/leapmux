package hub

import (
	"context"
	"errors"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func (c *Client) messagingContext(ctx context.Context) (context.Context, error) {
	c.registrationMu.Lock()
	token := c.authToken
	c.registrationMu.Unlock()
	if token == "" {
		return nil, errors.New("the Worker has no Hub credential")
	}
	return withBearerHeader(ctx, token), nil
}

func (c *Client) RenewMessagingListener(ctx context.Context, req *v1.RenewMessagingListenerRequest) (*v1.RenewMessagingListenerResponse, error) {
	ctx, err := c.messagingContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.connector.RenewMessagingListener(ctx, req)
}

func (c *Client) ReleaseMessagingListener(ctx context.Context, req *v1.ReleaseMessagingListenerRequest) error {
	ctx, err := c.messagingContext(ctx)
	if err != nil {
		return err
	}
	_, err = c.connector.ReleaseMessagingListener(ctx, req)
	return err
}

func (c *Client) GetMessagingListener(ctx context.Context, channelID string) (*v1.GetMessagingListenerResponse, error) {
	ctx, err := c.messagingContext(ctx)
	if err != nil {
		return nil, err
	}
	return c.connector.GetMessagingListener(ctx, &v1.GetMessagingListenerRequest{ChannelId: channelID})
}
