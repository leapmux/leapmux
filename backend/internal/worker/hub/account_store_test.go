package hub

import (
	"context"
	"net/http"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
)

// accountStoreHandler answers each of the five calls with a value that only this call has.
type accountStoreHandler struct {
	leapmuxv1connect.UnimplementedWorkerConnectorServiceHandler
	token string
}

func (h *accountStoreHandler) see(ctx context.Context) {
	info, _ := connect.CallInfoForServerContext(ctx)
	h.token = info.RequestHeader().Get("Authorization")
}

func (h *accountStoreHandler) SyncAccountStore(ctx context.Context, _ *leapmuxv1.SyncAccountStoreRequest) (*leapmuxv1.SyncAccountStoreResponse, error) {
	h.see(ctx)
	return &leapmuxv1.SyncAccountStoreResponse{ProposalAccepted: true}, nil
}

func (h *accountStoreHandler) CommitAccountChange(ctx context.Context, _ *leapmuxv1.CommitAccountChangeRequest) (*leapmuxv1.CommitAccountChangeResponse, error) {
	h.see(ctx)
	return &leapmuxv1.CommitAccountChangeResponse{Outcome: &leapmuxv1.CommitAccountChangeResponse_Committed{Committed: &leapmuxv1.CommittedAccountChange{Position: 7}}}, nil
}

func (h *accountStoreHandler) PutAccountCopyPage(ctx context.Context, _ *leapmuxv1.PutAccountCopyPageRequest) (*leapmuxv1.PutAccountCopyPageResponse, error) {
	h.see(ctx)
	return nil, connect.NewError(connect.CodeUnauthenticated, "the worker is removed")
}

func (h *accountStoreHandler) GetAccountCopyPage(ctx context.Context, _ *leapmuxv1.GetAccountCopyPageRequest) (*leapmuxv1.GetAccountCopyPageResponse, error) {
	h.see(ctx)
	return &leapmuxv1.GetAccountCopyPageResponse{Sealed: make([]byte, 2<<20)}, nil
}

func (h *accountStoreHandler) RebuildAccountStore(ctx context.Context, _ *leapmuxv1.RebuildAccountStoreRequest) (*leapmuxv1.RebuildAccountStoreResponse, error) {
	h.see(ctx)
	return &leapmuxv1.RebuildAccountStoreResponse{Rebuilt: true}, nil
}

func TestClient_AccountStoreCalls(t *testing.T) {
	t.Parallel()
	handler := &accountStoreHandler{}
	mux := http.NewServeMux()
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, handler)
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	c := newTestClient(t, hubtransporttest.NewServer(t, mux).URL)
	ctx := t.Context()

	_, err := c.SyncAccountStore(ctx, &leapmuxv1.SyncAccountStoreRequest{})
	require.ErrorContains(t, err, "call Connect first", "without a token, the call never reaches the Hub")
	assert.Empty(t, handler.token)

	c.authToken = "worker-token"
	for name, call := range map[string]func() error{
		"sync": func() error {
			resp, err := c.SyncAccountStore(ctx, &leapmuxv1.SyncAccountStoreRequest{})
			assert.True(t, resp.GetProposalAccepted())
			return err
		},
		"commit": func() error {
			resp, err := c.CommitAccountChange(ctx, &leapmuxv1.CommitAccountChangeRequest{Sealed: make([]byte, 2<<20)})
			assert.EqualValues(t, 7, resp.GetCommitted().GetPosition())
			return err
		},
		"page": func() error {
			resp, err := c.GetAccountCopyPage(ctx, &leapmuxv1.GetAccountCopyPageRequest{})
			assert.Len(t, resp.GetSealed(), 2<<20)
			return err
		},
		"rebuild": func() error {
			resp, err := c.RebuildAccountStore(ctx, &leapmuxv1.RebuildAccountStoreRequest{})
			assert.True(t, resp.GetRebuilt())
			return err
		},
		"a refusal": func() error {
			_, err := c.PutAccountCopyPage(ctx, &leapmuxv1.PutAccountCopyPageRequest{})
			assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
			return nil
		},
	} {
		handler.token = ""
		require.NoError(t, call(), name)
		assert.Equal(t, "Bearer worker-token", handler.token, name)
	}
}
