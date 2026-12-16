package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

// countingLayoutService is a stand-in LayoutService handler that records
// whether the request ever reached application code. That is the load-bearing
// assertion for the size cap: connect-go must refuse an oversized body while
// READING it, so an over-cap ExecuteLayoutCommands must never be unmarshaled
// or dispatched to the layout engine.
type countingLayoutService struct {
	leapmuxv1connect.UnimplementedLayoutServiceHandler
	calls        int
	lastCommands int
}

func (s *countingLayoutService) ExecuteLayoutCommands(
	_ context.Context,
	req *leapmuxv1.ExecuteLayoutCommandsRequest,
) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	s.calls++
	s.lastCommands = len(req.GetCommands())
	return &leapmuxv1.ExecuteLayoutCommandsResponse{}, nil
}

// executeLayoutCommandsOfSize builds an ExecuteLayoutCommandsRequest whose
// marshaled size is at least `atLeast` bytes by padding the idempotency key.
func executeLayoutCommandsOfSize(atLeast int) *leapmuxv1.ExecuteLayoutCommandsRequest {
	return &leapmuxv1.ExecuteLayoutCommandsRequest{
		Commands: []*leapmuxv1.LayoutCommandEnvelope{
			{IdempotencyKey: strings.Repeat("p", atLeast)},
		},
	}
}

// TestMaxConnectRequestBytes_CapsInboundRequestBodies pins the request-size
// cap every Connect handler on the hub mux is mounted with.
func TestMaxConnectRequestBytes_CapsInboundRequestBodies(t *testing.T) {
	svc := &countingLayoutService{}
	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterLayoutServiceHandler(connectServer, svc)
	mux := http.NewServeMux()
	mountConnect(mux, connectServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client := leapmuxv1connect.NewLayoutServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL, connecthttp.WithReadMaxBytes(0))))

	// Comfortably under the cap (and above connect v2's 4 MiB default):
	// accepted, and the handler sees the real command envelope.
	_, err := client.ExecuteLayoutCommands(context.Background(),
		executeLayoutCommandsOfSize(maxConnectRequestBytes/2))
	require.NoError(t, err, "a legitimate bulk layout request must still be accepted")
	require.Equal(t, 1, svc.calls)
	require.Equal(t, 1, svc.lastCommands, "the under-cap request must arrive intact")

	// Comfortably over it: refused, and application code is never reached.
	_, err = client.ExecuteLayoutCommands(context.Background(),
		executeLayoutCommandsOfSize(maxConnectRequestBytes+(1<<20)))
	require.Error(t, err, "an over-cap request must be refused, not buffered whole")
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err),
		"connect reports an over-limit body as resource_exhausted")
	assert.Equal(t, 1, svc.calls,
		"the oversized body must be rejected while reading -- never unmarshaled and never dispatched")
}

// TestMaxConnectRequestBytes_TracksMaxMessageSize pins that the inbound Connect
// request cap tracks contracts.MaxMessageSize.
func TestMaxConnectRequestBytes_TracksMaxMessageSize(t *testing.T) {
	t.Parallel()
	assert.Equal(t, contracts.MaxMessageSize, maxConnectRequestBytes,
		"the inbound cap tracks contracts.MaxMessageSize; see maxConnectRequestBytes")
	assert.Greater(t, maxConnectRequestBytes, 1<<20,
		"a cap this low would refuse legitimate bulk commands")
}
