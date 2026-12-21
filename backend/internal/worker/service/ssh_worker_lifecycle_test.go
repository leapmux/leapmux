package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/sshworker"
)

func TestReviewedSshWorker(t *testing.T) {
	t.Parallel()
	svc, d, id, count := setupForceHost(t, nil, nil)
	connected := dispatchSshRPC(t, d, rpc.SshHostServiceConnectSshHostProcedure, &v1.ConnectSshHostRequest{Id: id, Options: &v1.SshConnectOptions{WaitBootstrapped: true}})
	require.Empty(t, connected.errors)
	var resp v1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(connected.responses[0].GetPayload(), &resp))
	host := resp.Host
	require.Equal(t, v1.SshHostState_SSH_HOST_STATE_CONNECTED, host.Status.State)
	c := channel.LocalAgentCaller(svc.RegisteredBy())
	c.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	target := &v1.SshWorkerLifecycleTarget{HostId: id, Config: host.Config, WorkerId: host.WorkerId, RuntimeId: host.Status.RuntimeId, Generation: host.Status.Generation, AttemptId: strings.Repeat("a", 32)}
	send := func(c channel.Caller, method string, msg proto.Message) *testResponseWriter {
		payload, err := proto.Marshal(msg)
		require.NoError(t, err)
		w := newTestWriter()
		d.DispatchWith(context.Background(), c, &v1.InnerRpcRequest{Method: method, Payload: payload}, w)
		return w
	}
	baseline := count()
	apply := func(c channel.Caller, t *v1.SshWorkerLifecycleTarget) *testResponseWriter {
		return send(c, rpc.WorkerSystemServiceApplySshWorkerLifecycleProcedure, &v1.ApplySshWorkerLifecycleRequest{Target: t, Action: stopWorker, ReviewId: strings.Repeat("b", 32)})
	}
	for _, change := range []func(*v1.SshWorkerLifecycleTarget){
		func(t *v1.SshWorkerLifecycleTarget) { t.Config.Target = "other" },
		func(t *v1.SshWorkerLifecycleTarget) { t.Generation = 0 },
		func(t *v1.SshWorkerLifecycleTarget) { t.Generation++ },
		func(t *v1.SshWorkerLifecycleTarget) { t.WorkerId = svc.WorkerID },
		func(t *v1.SshWorkerLifecycleTarget) { t.WorkerId = "other" },
		func(t *v1.SshWorkerLifecycleTarget) { t.RuntimeId = "other" },
	} {
		bad := proto.CloneOf(target)
		change(bad)
		require.NotEmpty(t, apply(c, bad).errors)
	}
	delegated := c
	delegated.RelayWorkerID = "relay"
	require.NotEmpty(t, apply(delegated, target).errors)
	var opts sshworker.ConnectOptions
	release := svc.sshHostAccess.begin(id, &opts)
	require.NotEmpty(t, apply(c, target).errors)
	select {
	case <-opts.HostInvalidated:
		t.Fatal("a rejected Apply canceled Connect")
	default:
	}
	release()
	const stage = "00000000000000011111222233334444"
	require.Empty(t, send(c, rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, &v1.DiscardSshWorkerRefreshRequest{HostId: id, StageId: stage}).errors)
	require.NotEmpty(t, send(c, rpc.WorkerSystemServiceStageSshWorkerRefreshProcedure, &v1.StageSshWorkerRefreshRequest{Target: target, StageId: stage}).errors)
	require.Equal(t, baseline, count())
}
