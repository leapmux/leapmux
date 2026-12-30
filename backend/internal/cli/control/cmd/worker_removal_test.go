package cmd

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// lastAccountCopy is the refusal of the Hub to remove the only machine with the titles and the
// shared memory. TestWorkerDeregister_KeepsTheOnlyCopy of cmd/leapmux reads the real one.
func lastAccountCopy(t *testing.T) error {
	t.Helper()
	reason := &leapmuxv1.RpcError{Reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_LAST_ACCOUNT_COPY}
	value, err := proto.Marshal(reason)
	require.NoError(t, err)
	return connect.NewError(connect.CodeFailedPrecondition, "no other machine holds them").
		WithDetail(&connect.ErrorDetail{Type: string(reason.ProtoReflect().Descriptor().FullName()), Value: value})
}

// accountStoreDispatcher is a machine with changes that did not reach the Hub.
type accountStoreDispatcher struct{ waiting uint32 }

func (d *accountStoreDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	if req.GetMethod() != leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure {
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	writeProtoResponse(w, &leapmuxv1.GetAccountStoreResponse{Level: &leapmuxv1.AccountStoreLevel{WaitingChanges: d.waiting}})
}

func requireOnlyCopyFailure(t *testing.T, out cliOutcome) {
	t.Helper()
	f := out.requireFailure(t, cli.CodeConflict)
	assert.Equal(t, "no other machine holds them", f.Message)
	assert.Equal(t, []string{"start another of your machines and wait until it has a copy, or repeat the command with --remove-only-copy"}, f.Hints)
}

// The commands that remove a machine never accept the loss of the only copy by themselves, and
// their failure gives the flag. The fourth command, "leapmux daemon worker deregister", stands
// in cmd/leapmux.
func TestWorkerRemoval_KeepsTheOnlyCopy(t *testing.T) {
	const unsent = "1 change on this machine did not reach your other machines. It is lost for them."

	t.Run("worker deregister", func(t *testing.T) {
		disp := &accountStoreDispatcher{waiting: 1}
		h := startHubChannelHarness(t, &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-1", Online: true, RegisteredBy: hubChannelUser}}}, disp)
		var accepted []bool
		h.onDeregister = func(req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
			assert.Equal(t, "worker-1", req.GetWorkerId())
			accepted = append(accepted, req.GetAcceptLastCopy())
			if !req.GetAcceptLastCopy() {
				return nil, lastAccountCopy(t)
			}
			return &leapmuxv1.DeregisterWorkerResponse{}, nil
		}
		out := runControl(t, "worker", "deregister", "--hub", h.url, "worker-1")
		requireOnlyCopyFailure(t, out)
		assert.Contains(t, out.Stderr, unsent)
		out = runControl(t, "worker", "deregister", "--hub", h.url, "worker-1", "--remove-only-copy")
		assert.Contains(t, out.Stderr, unsent)
		assert.Equal(t, map[string]any{"id": "worker-1", "deregistered": true, "unsent_changes": float64(1)}, out.Data(t))
		assert.Equal(t, []bool{false, true}, accepted)

		disp.waiting = 0
		out = runControl(t, "worker", "deregister", "--hub", h.url, "worker-1", "--remove-only-copy")
		assert.NotContains(t, out.Stderr, "did not reach")
		assert.EqualValues(t, 0, out.Data(t)["unsent_changes"])
	})

	t.Run("ssh remove", func(t *testing.T) {
		gw := newDefaultGateway("gw-1", "Gateway 1", true, &leapmuxv1.SshHost{
			Id: "ssh-rm-1", WorkerId: "wrk-rm-1", Config: &leapmuxv1.SshHostConfig{Target: "rm-box"},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
		var accepted []bool
		h.onDeregister = func(_ context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
			accepted = append(accepted, req.GetAcceptLastCopy())
			if !req.GetAcceptLastCopy() {
				return nil, lastAccountCopy(t)
			}
			return &leapmuxv1.DeregisterWorkerResponse{}, nil
		}
		requireOnlyCopyFailure(t, runControl(t, "ssh", "remove", "rm-box", "--hub", h.url))
		assert.Nil(t, gw.lastDeleteReq, "the host stays also")
		data := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url, "--remove-only-copy").Data(t)
		assert.Equal(t, true, data["removed"])
		assert.NotContains(t, data, "unsent_changes", "nobody could ask the machine")
		assert.Equal(t, []bool{false, true}, accepted)
		f := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url, "--remove-only-copy", "--keep-worker").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--keep-worker")
	})

	t.Run("admin worker deregister", func(t *testing.T) {
		hub := &fakeAdminHub{}
		var accepted []bool
		hub.onDeregisterWorker = func(req *leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest) error {
			accepted = append(accepted, req.GetAcceptLastCopy())
			if !req.GetAcceptLastCopy() {
				return lastAccountCopy(t)
			}
			return nil
		}
		url := startAdminHub(t, hub)
		workerID := fullTestID("worker-other")
		requireOnlyCopyFailure(t, runControl(t, "admin", "worker", "deregister", "--hub", url, workerID))
		data := runControl(t, "admin", "worker", "deregister", "--hub", url, workerID, "--remove-only-copy").Data(t)
		assert.Equal(t, map[string]any{"deregistered": workerID}, data)
		assert.Equal(t, []bool{false, true}, accepted)
	})
}
