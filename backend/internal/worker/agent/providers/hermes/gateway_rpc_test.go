//go:build linux || darwin

package hermes

import (
	"context"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type gatewayRPCReply struct {
	channel.ResponseWriter
	t       *testing.T
	payload []byte
}

func (w *gatewayRPCReply) SendResponse(resp *leapmuxv1.InnerRpcResponse) error {
	w.payload = resp.GetPayload()
	return nil
}

func (w *gatewayRPCReply) SendError(code int32, message string) error {
	w.t.Fatalf("gateway RPC failed (%d): %s", code, message)
	return nil
}

func (w *gatewayRPCReply) SendErrorWithDetails(code int32, message string, _ leapmuxv1.RpcErrorDomain, _ leapmuxv1.RpcErrorReason) error {
	return w.SendError(code, message)
}

func (w *gatewayRPCReply) ChannelID() string { return "" }

func newGatewayRPCFixture(t *testing.T, home string, op gatewayOperator) (func() *leapmuxv1.ReviewHermesGatewayRestartResponse, func(string) leapmuxv1.GatewayRestartOutcome) {
	t.Helper()
	db, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), db))
	reg := Registration()
	reg.SharedGateway = op
	registry, err := agent.NewRegistry(reg)
	require.NoError(t, err)
	const worker = "gateway-fixture"
	send := func(*leapmuxv1.ConnectRequest) error { return nil }
	channels := channel.NewManager(worker, nil, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, send, nil, 0, 0)
	svc := service.New(service.Config{
		HomeDir: home, DB: db, WorkerID: worker, SeedRegisteredBy: "fixture-owner",
		Channels: channels, Send: send, Agents: agent.NewManager(registry, nil), Terminals: terminal.NewManager(),
		PublishTab: func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			t.Fatal("gateway approval published a tab")
			return nil, nil
		},
		ResolveTabPublication: func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
			t.Fatal("a Worker shortcut must not resolve a tab")
			return nil, nil
		},
		CancelTabPublication: func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			t.Fatal("gateway approval cancelled a tab publication")
			return 0, nil
		},
	})
	t.Cleanup(svc.Shutdown)
	dispatcher := channel.NewDispatcher()
	service.RegisterAll(dispatcher, svc)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	invoke := func(procedure string, req, response proto.Message) {
		t.Helper()
		raw, err := proto.Marshal(req)
		require.NoError(t, err)
		reply := &gatewayRPCReply{t: t}
		dispatcher.DispatchWith(t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: raw}, reply)
		require.NotEmpty(t, reply.payload)
		require.NoError(t, proto.Unmarshal(reply.payload, response))
	}
	review := func() *leapmuxv1.ReviewHermesGatewayRestartResponse {
		t.Helper()
		response := &leapmuxv1.ReviewHermesGatewayRestartResponse{}
		invoke(leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure, &leapmuxv1.ReviewHermesGatewayRestartRequest{WorkerShortcut: true}, response)
		return response
	}
	submit := func(token string) leapmuxv1.GatewayRestartOutcome {
		t.Helper()
		response := &leapmuxv1.RestartHermesGatewayResponse{}
		invoke(leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure, &leapmuxv1.RestartHermesGatewayRequest{ReviewId: token}, response)
		return response.GetOutcome()
	}
	return review, submit
}
