package service

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/lifecycle"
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
	for _, tc := range []struct {
		change func(*v1.SshWorkerLifecycleTarget)
		code   connect.Code
	}{
		{func(t *v1.SshWorkerLifecycleTarget) { t.Config.Target = "other" }, connect.CodeFailedPrecondition},
		{func(t *v1.SshWorkerLifecycleTarget) { t.Generation = 0 }, connect.CodeInvalidArgument},
		{func(t *v1.SshWorkerLifecycleTarget) { t.Generation++ }, connect.CodeFailedPrecondition},
		{func(t *v1.SshWorkerLifecycleTarget) { t.WorkerId = svc.WorkerID }, connect.CodeFailedPrecondition},
		{func(t *v1.SshWorkerLifecycleTarget) { t.WorkerId = "other" }, connect.CodeFailedPrecondition},
		{func(t *v1.SshWorkerLifecycleTarget) { t.RuntimeId = "other" }, connect.CodeFailedPrecondition},
	} {
		bad := proto.CloneOf(target)
		tc.change(bad)
		requireReviewedRPCError(t, apply(c, bad), tc.code)
	}
	delegated := c
	delegated.RelayWorkerID = "relay"
	requireReviewedRPCError(t, apply(delegated, target), connect.CodePermissionDenied)
	reader := channel.NewCaller(c.UserID, authscope.MustNew(v1.Scope_SCOPE_WORKER_READ))
	reader.ChannelLifetime = c.ChannelLifetime
	requireReviewedRPCError(t, apply(reader, target), connect.CodePermissionDenied)
	foreign := channel.LocalAgentCaller(userid.MustNew("other"))
	foreign.ChannelLifetime = c.ChannelLifetime
	requireReviewedRPCError(t, apply(foreign, target), connect.CodePermissionDenied)
	var opts sshworker.ConnectOptions
	release := svc.sshHostAccess.begin(id, &opts)
	requireReviewedRPCError(t, apply(c, target), connect.CodeFailedPrecondition)
	select {
	case <-opts.HostInvalidated:
		t.Fatal("a rejected Apply canceled Connect")
	default:
	}
	release()
	const stage = "00000000000000011111222233334444"
	require.Empty(t, send(c, rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, &v1.DiscardSshWorkerRefreshRequest{HostId: id, StageId: stage}).errors)
	requireReviewedRPCError(t, send(c, rpc.WorkerSystemServiceStageSshWorkerRefreshProcedure, &v1.StageSshWorkerRefreshRequest{Target: target, StageId: stage}), connect.CodeFailedPrecondition)
	require.Equal(t, baseline, count())
}

func requireReviewedRPCError(t *testing.T, w *testResponseWriter, code connect.Code) {
	t.Helper()
	require.Len(t, w.errors, 1)
	require.Equal(t, int32(code), w.errors[0].code)
	require.Empty(t, w.responses)
}

const reviewedLifecycleFixtureEnv = "LEAPMUX_TEST_REVIEWED_LIFECYCLE"

func runReviewedLifecycleFixture() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "--worker-preflight":
		pauseReviewedLifecycleFixture("inspection")
		_, err := os.Stdout.WriteString("{\"lifecycle\":true,\"build\":{\"version\":\"private-candidate-version\",\"commitHash\":\"\",\"commitTime\":\"\",\"buildTime\":\"\",\"branch\":\"\"}}\n")
		if err != nil {
			os.Exit(2)
		}
	case "_ssh-bridge":
		var request sshworker.ReviewedLifecycleRequest
		if json.NewDecoder(os.Stdin).Decode(&request) != nil {
			os.Exit(2)
		}
		var reply any = sshworker.BridgeSingleShotReply{OK: true, WorkerID: "private-remote-worker"}
		if request.TransportMode == sshworker.BridgeTransportLifecycle {
			if request.StageID == "" || request.Action != "refresh_and_restart" || request.Build == nil {
				os.Exit(2)
			}
			if err := os.WriteFile(filepath.Join(os.Getenv(reviewedLifecycleFixtureEnv), "mutation-"+request.ReviewID), []byte(request.StageID), 0o600); err != nil {
				os.Exit(2)
			}
			pauseReviewedLifecycleFixture("applied")
			reply = sshworker.ReviewedLifecycleReply{Outcome: "accepted", ReplacementAttemptID: strings.Repeat("9", 32)}
		}
		if json.NewEncoder(os.Stdout).Encode(reply) != nil {
			os.Exit(2)
		}
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func pauseReviewedLifecycleFixture(phase string) {
	data, err := os.ReadFile(filepath.Join(os.Getenv(reviewedLifecycleFixtureEnv), phase+".gate"))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	conn, err := net.DialTimeout("tcp", string(data), 5*time.Second)
	if err != nil {
		os.Exit(2)
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		os.Exit(2)
	}
	_, err = io.Copy(io.Discard, conn)
	if err != nil || conn.Close() != nil {
		os.Exit(2)
	}
}

func reviewedLifecycleFixtureGate(t *testing.T, home, phase string) func() net.Conn {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	path := filepath.Join(home, phase+".gate")
	require.NoError(t, os.WriteFile(path, []byte(listener.Addr().String()), 0o600))
	return func() net.Conn {
		t.Helper()
		require.NoError(t, listener.SetDeadline(time.Now().Add(45*time.Second)))
		conn, err := listener.Accept()
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, os.Remove(path))
		return conn
	}
}

func TestReviewedSshWorkerSuccessAndPrivateLogs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SSH fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	exe, err := os.Executable()
	require.NoError(t, err)
	home := t.TempDir()
	ssh := filepath.Join(home, "ssh")
	testutil.WriteExecutable(t, ssh, `#!/bin/sh
export LEAPMUX_TEST_REVIEWED_LIFECYCLE="${0%/*}"
export HOME="$LEAPMUX_TEST_REVIEWED_LIFECYCLE"
for command do :; done
printf '%s
' invocation >> "$HOME/runs"
exec /bin/sh -c "$command"
`)
	dir := filepath.Join(home, "private-remote-directory")
	cache := filepath.Join(dir, "bin", "1.2.3")
	require.NoError(t, os.MkdirAll(cache, 0o700))
	require.NoError(t, os.Symlink(exe, filepath.Join(cache, "leapmux")))
	svc, dispatch := setupSshTestService(t, "https://hub.example.test", true, nil)
	clock := testutil.NewQuartzMock(t)
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Clock: clock, Runner: &sshworker.Runner{SSHBinary: ssh}, LocalBinaryPath: exe, Version: "1.2.3",
		PersistWorkerID: svc.persistSshHostWorkerID, OnStatusChange: svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	require.NoError(t, svc.sshSupervisor.Shutdown(ctx))
	svc.sshSupervisor = sup

	created := decodeQueueResponse(t, dispatchSshRPC(t, dispatch, rpc.SshHostServiceCreateSshHostProcedure, &v1.CreateSshHostRequest{Config: &v1.SshHostConfig{
		Target: "private-ssh-target", RemoteDataDir: dir, TransportMode: v1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
	}}), &v1.CreateSshHostResponse{})
	id := created.Host.Id
	host := decodeQueueResponse(t, dispatchSshRPC(t, dispatch, rpc.SshHostServiceConnectSshHostProcedure, &v1.ConnectSshHostRequest{
		Id: id, Options: &v1.SshConnectOptions{WaitBootstrapped: true},
	}), &v1.ConnectSshHostResponse{}).Host
	require.Equal(t, v1.SshHostState_SSH_HOST_STATE_CONNECTED, host.Status.State)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	submit := func(request *v1.InnerRpcRequest) *testResponseWriter {
		w := newTestWriter()
		dispatch.DispatchWith(ctx, caller, request, w)
		return w
	}
	request := func(method string, req proto.Message) *v1.InnerRpcRequest {
		t.Helper()
		data, err := proto.Marshal(req)
		require.NoError(t, err)
		return &v1.InnerRpcRequest{Method: method, Payload: data}
	}
	send := func(method string, req proto.Message) *testResponseWriter {
		return submit(request(method, req))
	}
	receive := func(reply <-chan *testResponseWriter) *testResponseWriter {
		t.Helper()
		select {
		case out := <-reply:
			return out
		case <-ctx.Done():
			t.Fatal("gateway RPC did not complete")
			return nil
		}
	}

	target := &v1.SshWorkerLifecycleTarget{HostId: id, Config: host.Config, WorkerId: host.WorkerId, RuntimeId: host.Status.RuntimeId, Generation: host.Status.Generation, AttemptId: strings.Repeat("a", 32)}
	logs := testutil.CaptureDefaultLogger(t)
	const first = "00000000000000019999aaaabbbbcccc"
	const second = "00000000000000029999aaaabbbbcccc"
	const third = "00000000000000039999aaaabbbbcccc"
	const reviewID = "aabbaabbaabbaabbaabbaabbaabbaabb"
	stage := func(id string) *v1.BuildInfo {
		ready := decodeQueueResponse(t, send(rpc.WorkerSystemServiceStageSshWorkerRefreshProcedure, &v1.StageSshWorkerRefreshRequest{Target: target, StageId: id}), &v1.StageSshWorkerRefreshResponse{})
		require.Equal(t, "private-candidate-version", ready.Build.GetVersion())
		return ready.Build
	}
	stagedPaths := func() []string {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join(dir, ".refresh-*"))
		require.NoError(t, err)
		return paths
	}
	inspect := reviewedLifecycleFixtureGate(t, home, "inspection")
	stageReply := make(chan *testResponseWriter, 1)
	stageRequest := request(rpc.WorkerSystemServiceStageSshWorkerRefreshProcedure, &v1.StageSshWorkerRefreshRequest{Target: target, StageId: first})
	go func() { stageReply <- submit(stageRequest) }()
	inspection := inspect()
	require.Len(t, stagedPaths(), 1)
	clock.Advance(61 * time.Second).MustWait(t.Context())
	select {
	case <-stageReply:
		t.Fatal("Stage returned before candidate inspection completed")
	default:
	}
	require.NoError(t, inspection.Close())
	delayed := decodeQueueResponse(t, receive(stageReply), &v1.StageSshWorkerRefreshResponse{})
	require.Equal(t, "private-candidate-version", delayed.Build.GetVersion())
	decodeQueueResponse(t, send(rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, &v1.DiscardSshWorkerRefreshRequest{HostId: id, StageId: first}), &v1.DiscardSshWorkerRefreshResponse{})
	require.Empty(t, stagedPaths())
	build := stage(second)
	apply := &v1.ApplySshWorkerLifecycleRequest{Target: target, StageId: second, RefreshBuild: proto.CloneOf(build), Action: refreshWorker, ReviewId: reviewID}
	apply.RefreshBuild.Version = "different-build"
	outcome := func() v1.WorkerLifecycleOutcome {
		return decodeQueueResponse(t, send(rpc.WorkerSystemServiceApplySshWorkerLifecycleProcedure, apply), &v1.ApplySshWorkerLifecycleResponse{}).Outcome
	}
	require.Equal(t, lifecycleUnavailable, outcome())
	require.NoFileExists(t, filepath.Join(home, "mutation-"+reviewID))
	apply.RefreshBuild = build
	awaitMutation := reviewedLifecycleFixtureGate(t, home, "applied")
	applyReply := make(chan *testResponseWriter, 1)
	applyRequest := request(rpc.WorkerSystemServiceApplySshWorkerLifecycleProcedure, apply)
	go func() { applyReply <- submit(applyRequest) }()
	mutation := awaitMutation()
	requireReviewedRPCError(t, send(rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, &v1.DiscardSshWorkerRefreshRequest{HostId: id, StageId: second}), connect.CodeFailedPrecondition)
	require.NoError(t, mutation.Close())
	require.Equal(t, lifecycleAccepted, decodeQueueResponse(t, receive(applyReply), &v1.ApplySshWorkerLifecycleResponse{}).Outcome)
	require.Equal(t, lifecycleUnavailable, outcome())
	require.Empty(t, stagedPaths())
	mutations, err := filepath.Glob(filepath.Join(home, "mutation-*"))
	require.NoError(t, err)
	require.Len(t, mutations, 1)
	content, err := os.ReadFile(mutations[0])
	require.NoError(t, err)
	require.Equal(t, second, string(content))
	runs, err := os.ReadFile(filepath.Join(home, "runs"))
	require.NoError(t, err)
	require.Equal(t, 3, strings.Count(string(runs), "\n"), "Connect and two Stage calls each open one SSH session")

	stage(third)
	require.Len(t, stagedPaths(), 1)
	refreshedHost := decodeQueueResponse(t, dispatchSshRPC(t, dispatch, rpc.SshHostServiceConnectSshHostProcedure, &v1.ConnectSshHostRequest{
		Id: id, Options: &v1.SshConnectOptions{WaitBootstrapped: true}, ForceReconnect: true,
	}), &v1.ConnectSshHostResponse{}).Host
	require.Greater(t, refreshedHost.Status.Generation, host.Status.Generation)
	require.Empty(t, stagedPaths())
	decodeQueueResponse(t, send(rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, &v1.DiscardSshWorkerRefreshRequest{HostId: id, StageId: third}), &v1.DiscardSshWorkerRefreshResponse{})
	runs, err = os.ReadFile(filepath.Join(home, "runs"))
	require.NoError(t, err)
	require.Equal(t, 5, strings.Count(string(runs), "\n"), "supersession joins the third stage before opening one new connection")

	var stops atomic.Int32
	svc.WorkerControl = lifecycle.WorkerControl{
		LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND, AttemptID: fixtureInstance,
		Prepare: func(context.Context, v1.WorkerLifecycleAction, string) (*lifecycle.WorkerReservation, error) {
			return &lifecycle.WorkerReservation{Commit: func() error { return nil }, Abort: func() error { return nil }}, nil
		}, RequestStop: func() { stops.Add(1) },
	}
	const privateTab = "private-published-tab"
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return &LifecycleInventory{Tabs: []*v1.TabIdent{{TabId: privateTab, TabType: v1.TabType_TAB_TYPE_FILE}}}, nil
	}
	receipt := decodeQueueResponse(t, send(rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, &v1.ReviewWorkerLifecycleRequest{
		Action: stopWorker, AttemptId: fixtureInstance,
	}), &v1.ReviewWorkerLifecycleResponse{})
	require.Equal(t, lifecycleAccepted, decodeQueueResponse(t, send(rpc.WorkerSystemServiceApplyWorkerLifecycleProcedure, &v1.ApplyWorkerLifecycleRequest{ReviewId: receipt.ReviewId}), &v1.ApplyWorkerLifecycleResponse{}).Outcome)
	require.EqualValues(t, 1, stops.Load())
	for _, method := range []string{rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, rpc.WorkerSystemServiceApplyWorkerLifecycleProcedure,
		rpc.WorkerSystemServiceStageSshWorkerRefreshProcedure, rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, rpc.WorkerSystemServiceApplySshWorkerLifecycleProcedure} {
		require.Contains(t, logs.String(), "method="+method+" status=OK")
	}
	logLines := logs.String()
	for _, private := range []string{receipt.ReviewId, receipt.OperationId, first, second, third, reviewID, privateTab, build.Version} {
		require.NotContains(t, logLines, private)
	}
	for line := range strings.SplitSeq(logLines, "\n") {
		if strings.Contains(line, "msg=\"private ") {
			require.NotContains(t, line, dir)
			require.NotContains(t, line, target.Config.Target)
		}
	}
}

func TestWorkerLifecycleImpactRejectsReplacedBridgeWithEqualCount(t *testing.T) {
	t.Parallel()
	svc, d, id, calls := setupForceHost(t, nil, nil)
	connectHost := func(force bool) *v1.SshHost {
		t.Helper()
		return decodeQueueResponse(t, dispatchSshRPC(t, d, rpc.SshHostServiceConnectSshHostProcedure, &v1.ConnectSshHostRequest{
			Id: id, Options: &v1.SshConnectOptions{WaitBootstrapped: true}, ForceReconnect: force,
		}), &v1.ConnectSshHostResponse{}).Host
	}
	first := connectHost(false)
	require.Equal(t, v1.SshHostState_SSH_HOST_STATE_CONNECTED, first.Status.State)
	svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return &LifecycleInventory{}, nil
	}
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	read := func() *v1.ReviewWorkerLifecycleResponse {
		t.Helper()
		w := newTestWriter()
		svc.handleReviewWorkerLifecycle(t.Context(), caller, &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}, w)
		receipt := decodeQueueResponse(t, w, &v1.ReviewWorkerLifecycleResponse{})
		require.EqualValues(t, 1, receipt.BridgeCount)
		return receipt
	}
	stale := read()
	next := connectHost(true)
	require.Equal(t, v1.SshHostState_SSH_HOST_STATE_CONNECTED, next.Status.State)
	require.Greater(t, next.Status.Generation, first.Status.Generation)
	require.Equal(t, 2, calls())
	var commits int
	admit := func() error { commits++; return nil }
	_, err := svc.AdmitWorkerLifecycle(t.Context(), stale.ReviewId, "", stopWorker, admit)
	require.Error(t, err)
	require.Zero(t, commits)
	_, err = svc.AdmitWorkerLifecycle(t.Context(), read().ReviewId, "", stopWorker, admit)
	require.NoError(t, err)
	require.Equal(t, 1, commits)
}
