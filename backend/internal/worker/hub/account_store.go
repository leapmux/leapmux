package hub

import (
	"context"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// This file has the five calls of the account store, so the Client is the Hub of
// accountstore.Store. Each one uses the token of the last Connect.

func callAsWorker[Req, Resp any](ctx context.Context, c *Client, call func(context.Context, Req) (Resp, error), req Req) (Resp, error) {
	c.registrationMu.Lock()
	token := c.authToken
	c.registrationMu.Unlock()
	if token == "" {
		var none Resp
		return none, errors.New("hub client: no auth token (call Connect first)")
	}
	return call(withBearerHeader(ctx, token), req)
}

// SyncAccountStore states what this Worker holds, and it returns the next step.
func (c *Client) SyncAccountStore(ctx context.Context, req *leapmuxv1.SyncAccountStoreRequest) (*leapmuxv1.SyncAccountStoreResponse, error) {
	return callAsWorker(ctx, c, c.connector.SyncAccountStore, req)
}

// CommitAccountChange gives a sealed change its position in the order.
func (c *Client) CommitAccountChange(ctx context.Context, req *leapmuxv1.CommitAccountChangeRequest) (*leapmuxv1.CommitAccountChangeResponse, error) {
	return callAsWorker(ctx, c, c.connector.CommitAccountChange, req)
}

// PutAccountCopyPage sends one sealed page of a full copy for another Worker.
func (c *Client) PutAccountCopyPage(ctx context.Context, req *leapmuxv1.PutAccountCopyPageRequest) (*leapmuxv1.PutAccountCopyPageResponse, error) {
	return callAsWorker(ctx, c, c.connector.PutAccountCopyPage, req)
}

// GetAccountCopyPage reads one sealed page of the full copy for this Worker.
func (c *Client) GetAccountCopyPage(ctx context.Context, req *leapmuxv1.GetAccountCopyPageRequest) (*leapmuxv1.GetAccountCopyPageResponse, error) {
	return callAsWorker(ctx, c, c.connector.GetAccountCopyPage, req)
}

// RebuildAccountStore starts the order again from this Worker.
func (c *Client) RebuildAccountStore(ctx context.Context, req *leapmuxv1.RebuildAccountStoreRequest) (*leapmuxv1.RebuildAccountStoreResponse, error) {
	return callAsWorker(ctx, c, c.connector.RebuildAccountStore, req)
}
