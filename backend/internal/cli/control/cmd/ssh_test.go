package cmd

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/sshworker/sshtest"
	"github.com/leapmux/leapmux/util/version"
)

// fakeGatewayWorker simulates one Worker on an sshGatewayHarness with its own
// E2EE channel dispatcher and SshHostService state.
type fakeGatewayWorker struct {
	mu sync.Mutex

	worker *leapmuxv1.Worker
	info   *leapmuxv1.GetWorkerSystemInfoResponse
	hosts  []*leapmuxv1.SshHost

	// Optional test hooks and gates.
	hangSysInfoCh chan struct{}
	onEnsure      func(ctx context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error)
	onConnect     func(ctx context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error)
	onDelete      func(ctx context.Context, req *leapmuxv1.DeleteSshHostRequest) (*leapmuxv1.DeleteSshHostResponse, error)

	ensureResp       *leapmuxv1.SshHost
	connectResp      *leapmuxv1.SshHost
	testResp         *leapmuxv1.SshTestResult
	trustInspectResp *leapmuxv1.SshHostKeyResult
	trustWriteResp   *leapmuxv1.SshHostKeyResult
	discoverResp     *leapmuxv1.DiscoverSshConfigHostsResponse

	lastEnsureReq       *leapmuxv1.EnsureSshHostRequest
	lastConnectReq      *leapmuxv1.ConnectSshHostRequest
	lastDeleteReq       *leapmuxv1.DeleteSshHostRequest
	lastDisconnectReq   *leapmuxv1.DisconnectSshHostRequest
	ensureCalls         int
	connectCalls        int
	disconnectCalls     int
	deleteCalls         int
	testCalls           int
	lastTrustWrite      bool
	lastTrustExpectedFP string
}

func (gw *fakeGatewayWorker) buildDispatcher() *channel.Dispatcher {
	d := channel.NewDispatcher()
	d.Handle(leapmuxv1connect.WorkerSystemServicePingProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			writeProtoResponse(w, &leapmuxv1.PingResponse{})
		})
	d.Handle(leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, channel.Registration{},
		func(ctx context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			gw.mu.Lock()
			hang := gw.hangSysInfoCh
			info := gw.info
			gw.mu.Unlock()
			if hang != nil {
				select {
				case <-hang:
				case <-ctx.Done():
					_ = w.SendError(int32(codes.DeadlineExceeded), ctx.Err().Error())
					return
				}
			}
			if info == nil {
				info = &leapmuxv1.GetWorkerSystemInfoResponse{Build: version.BuildInfoProto()}
			}
			writeProtoResponse(w, info)
		})
	d.Handle(leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{})
		})
	d.Handle(leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			writeProtoResponse(w, &leapmuxv1.ListAvailableShellsResponse{})
		})
	d.Handle(leapmuxv1connect.SshHostServiceListSshHostsProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			gw.mu.Lock()
			hosts := slices.Clone(gw.hosts)
			gw.mu.Unlock()
			writeProtoResponse(w, &leapmuxv1.ListSshHostsResponse{Hosts: hosts})
		})
	d.Handle(leapmuxv1connect.SshHostServiceGetSshHostProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.GetSshHostRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			defer gw.mu.Unlock()
			for _, h := range gw.hosts {
				if h.GetId() == in.GetId() {
					writeProtoResponse(w, &leapmuxv1.GetSshHostResponse{Host: h})
					return
				}
			}
			_ = w.SendError(int32(codes.NotFound), "ssh host not found")
		})
	d.Handle(leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, channel.Registration{},
		func(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.EnsureSshHostRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			gw.ensureCalls++
			gw.lastEnsureReq = &in
			hook := gw.onEnsure
			respHost := gw.ensureResp
			gw.mu.Unlock()
			if hook != nil {
				resp, err := hook(ctx, &in)
				if err != nil {
					_ = w.SendError(int32(codes.Internal), err.Error())
					return
				}
				writeProtoResponse(w, resp)
				return
			}
			if respHost != nil {
				writeProtoResponse(w, &leapmuxv1.EnsureSshHostResponse{Host: respHost})
				return
			}
			writeProtoResponse(w, &leapmuxv1.EnsureSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       "ssh-1",
					WorkerId: "wrk-1",
					Config:   in.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			})
		})
	d.Handle(leapmuxv1connect.SshHostServiceConnectSshHostProcedure, channel.Registration{},
		func(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.ConnectSshHostRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			gw.connectCalls++
			gw.lastConnectReq = &in
			hook := gw.onConnect
			respHost := gw.connectResp
			gw.mu.Unlock()
			if hook != nil {
				resp, err := hook(ctx, &in)
				if err != nil {
					_ = w.SendError(int32(codes.Internal), err.Error())
					return
				}
				writeProtoResponse(w, resp)
				return
			}
			if respHost != nil {
				writeProtoResponse(w, &leapmuxv1.ConnectSshHostResponse{Host: respHost})
				return
			}
			writeProtoResponse(w, &leapmuxv1.ConnectSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       in.GetId(),
					WorkerId: "wrk-1",
					Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			})
		})
	d.Handle(leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.DisconnectSshHostRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			gw.disconnectCalls++
			gw.lastDisconnectReq = &in
			gw.mu.Unlock()
			writeProtoResponse(w, &leapmuxv1.DisconnectSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:     in.GetId(),
					Config: &leapmuxv1.SshHostConfig{Target: "gpu-box"},
					Status: &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
				},
			})
		})
	d.Handle(leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, channel.Registration{},
		func(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.DeleteSshHostRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			gw.deleteCalls++
			gw.lastDeleteReq = &in
			hook := gw.onDelete
			gw.mu.Unlock()
			if hook != nil {
				resp, err := hook(ctx, &in)
				if err != nil {
					_ = w.SendError(int32(codes.Internal), err.Error())
					return
				}
				writeProtoResponse(w, resp)
				return
			}
			writeProtoResponse(w, &leapmuxv1.DeleteSshHostResponse{})
		})
	d.Handle(leapmuxv1connect.SshHostServiceTestSshHostProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			gw.mu.Lock()
			gw.testCalls++
			res := gw.testResp
			gw.mu.Unlock()
			writeProtoResponse(w, &leapmuxv1.TestSshHostResponse{Result: res})
		})
	d.Handle(leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.TrustSshHostKeyRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			defer gw.mu.Unlock()
			if in.GetTrust() {
				gw.lastTrustWrite = true
				gw.lastTrustExpectedFP = in.GetExpectedHostKeyFingerprint()
				if gw.trustWriteResp != nil {
					writeProtoResponse(w, &leapmuxv1.TrustSshHostKeyResponse{Result: gw.trustWriteResp})
					return
				}
			}
			writeProtoResponse(w, &leapmuxv1.TrustSshHostKeyResponse{Result: gw.trustInspectResp})
		})
	d.Handle(leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			gw.mu.Lock()
			resp := gw.discoverResp
			gw.mu.Unlock()
			if resp == nil {
				resp = &leapmuxv1.DiscoverSshConfigHostsResponse{
					SshAvailable: true,
					SshVersion:   "OpenSSH_9.6",
					Hosts: []*leapmuxv1.SshConfigHost{
						{Alias: "gpu-box", Hostname: "10.0.0.42", User: "alice", Port: 22},
					},
				}
			}
			writeProtoResponse(w, resp)
		})
	return d
}

// sshGatewayHarness runs an in-process Hub with real Noise_NK E2EE channels to
// zero or more fakeGatewayWorkers for testing Worker-owned CLI SSH flows.
type sshGatewayHarness struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler
	leapmuxv1connect.UnimplementedSystemServiceHandler
	leapmuxv1connect.UnimplementedAuthServiceHandler
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler
	leapmuxv1connect.UnimplementedWorkspaceServiceHandler
	leapmuxv1connect.UnimplementedSectionServiceHandler

	url   string
	ctx   context.Context
	key   *noiseutil.CompositeKeypair
	keys  *leapmuxv1.WorkerPublicKeys
	opens atomic.Int32

	mu           sync.Mutex
	workers      []*leapmuxv1.Worker
	gateways     map[string]*fakeGatewayWorker
	managers     map[string]*channel.Manager
	relays       map[string]*websocket.Conn
	channels     map[string]*channel.Manager
	unbound      map[string]*channel.Manager
	activeRelays int
	sweptUnbound int
	tabs         []*leapmuxv1.WorkspaceTab
	workspaces   []*leapmuxv1.Workspace
	extraWorkers []*leapmuxv1.Worker // non-gateway workers (e.g. connected SSH workers)

	// Optional hooks for testing Hub channel-relay unbind/sweep races.
	sweepUnboundOnLastRelayClose bool
	onOpenChannelAfterRegister   func(workerID string)
	onBeforeGetWorkerHandshake   func(workerID string)
	onNonGatewaySysInfo          func(workerID string)
	onRelayClose                 func(activeRemaining int)

	// Registration key & WorkerManagementService hooks/recordings.
	nextKeySeq    int
	mintedKeys    []string
	extendedKeys  []string
	revokedKeys   []string
	deregistered  []string
	onCreateKey   func(ctx context.Context) (*leapmuxv1.CreateRegistrationKeyResponse, error)
	onExtendKey   func(ctx context.Context, req *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error)
	onRevokeKey   func(ctx context.Context, req *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error)
	onGetWorker   func(ctx context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error)
	onDeregister  func(ctx context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error)
	deregisterErr error
}

func startSshGatewayHarness(t *testing.T, gateways []*fakeGatewayWorker, extraWorkers ...*leapmuxv1.Worker) *sshGatewayHarness {
	t.Helper()
	isolateCLIEnv(t)

	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(key)
	require.NoError(t, err)

	h := &sshGatewayHarness{
		ctx:          t.Context(),
		key:          key,
		keys:         keys,
		gateways:     map[string]*fakeGatewayWorker{},
		managers:     map[string]*channel.Manager{},
		relays:       map[string]*websocket.Conn{},
		channels:     map[string]*channel.Manager{},
		unbound:      map[string]*channel.Manager{},
		extraWorkers: extraWorkers,
	}
	for _, gw := range gateways {
		h.workers = append(h.workers, gw.worker)
		h.gateways[gw.worker.GetId()] = gw
	}
	h.workers = append(h.workers, extraWorkers...)

	t.Cleanup(func() {
		h.mu.Lock()
		mgrs := make([]*channel.Manager, 0, len(h.managers))
		for _, m := range h.managers {
			mgrs = append(mgrs, m)
		}
		h.mu.Unlock()
		for _, m := range mgrs {
			m.CloseAll()
		}
	})

	cs := connect.NewServer()
	leapmuxv1connect.RegisterChannelServiceHandler(cs, h)
	leapmuxv1connect.RegisterSystemServiceHandler(cs, h)
	leapmuxv1connect.RegisterAuthServiceHandler(cs, h)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(cs, h)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(cs, h)
	leapmuxv1connect.RegisterSectionServiceHandler(cs, h)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, cs, connecthttp.WithReadMaxBytes(0))
	mux.HandleFunc(contracts.WSRouteChannel, h.relayFrames)
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)
	h.url = srv.URL

	require.NoError(t, control.SaveCredentials(h.url, control.CredentialFile{
		HubURL:      h.url,
		AccessToken: "lmx_test_ssh_gateway",
		UserID:      hubChannelUser,
		ExpiresAt:   time.Now().Add(time.Hour),
	}))
	return h
}

func (h *sshGatewayHarness) sendToClient(msg *leapmuxv1.ConnectRequest) error {
	frame := msg.GetChannelMessageResp()
	if frame == nil {
		return nil
	}
	h.mu.Lock()
	ws := h.relays[frame.GetChannelId()]
	h.mu.Unlock()
	if ws == nil {
		return fmt.Errorf("no relay socket for channel %q", frame.GetChannelId())
	}
	return channelwire.WriteChannelMessage(h.ctx, ws, frame)
}

func (h *sshGatewayHarness) trySendToClient(msg *leapmuxv1.ConnectRequest) bool {
	return h.sendToClient(msg) == nil
}

func (h *sshGatewayHarness) managerForWorker(workerID string) *channel.Manager {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.managers[workerID]; m != nil {
		return m
	}
	m := channel.NewManager(workerID, h.key, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_CLASSIC, h.sendToClient, h.trySendToClient, 0, 0)
	if gw, ok := h.gateways[workerID]; ok {
		m.SetDispatcher(gw.buildDispatcher())
	} else {
		d := channel.NewDispatcher()
		d.Handle(leapmuxv1connect.WorkerSystemServicePingProcedure, channel.Registration{},
			func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				writeProtoResponse(w, &leapmuxv1.PingResponse{})
			})
		d.Handle(leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, channel.Registration{},
			func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				writeProtoResponse(w, &leapmuxv1.GetWorkerSystemInfoResponse{
					Name:            workerID,
					SshHostsEnabled: false,
					Build:           version.BuildInfoProto(),
				})
				if h.onNonGatewaySysInfo != nil {
					h.onNonGatewaySysInfo(workerID)
				}
			})
		m.SetDispatcher(d)
	}
	h.managers[workerID] = m
	return m
}

func (h *sshGatewayHarness) relayFrames(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contracts.WSSubprotocolChannelRelay}})
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(channelwire.WSReadLimit)

	h.mu.Lock()
	h.activeRelays++
	h.mu.Unlock()

	var channelID string
	var manager *channel.Manager
	defer func() {
		if manager != nil {
			manager.HandleClose(channelID)
		}
		var swept []struct {
			id  string
			mgr *channel.Manager
		}
		h.mu.Lock()
		h.activeRelays--
		remaining := h.activeRelays
		if h.sweepUnboundOnLastRelayClose && remaining == 0 {
			for id, m := range h.unbound {
				delete(h.unbound, id)
				delete(h.channels, id)
				h.sweptUnbound++
				swept = append(swept, struct {
					id  string
					mgr *channel.Manager
				}{id: id, mgr: m})
			}
		}
		onClose := h.onRelayClose
		h.mu.Unlock()
		for _, item := range swept {
			item.mgr.HandleClose(item.id)
		}
		if onClose != nil {
			onClose(remaining)
		}
	}()
	for {
		frame, err := channelwire.ReadChannelMessage(h.ctx, ws)
		if err != nil {
			return
		}
		if channelID == "" {
			channelID = frame.GetChannelId()
			h.mu.Lock()
			h.relays[channelID] = ws
			delete(h.unbound, channelID)
			manager = h.channels[channelID]
			h.mu.Unlock()
			if manager == nil {
				return
			}
		}
		manager.HandleMessage(frame)
	}
}

func (h *sshGatewayHarness) GetWorkerHandshakeParams(_ context.Context, req *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	h.mu.Lock()
	before := h.onBeforeGetWorkerHandshake
	h.mu.Unlock()
	if before != nil {
		before(req.GetWorkerId())
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, w := range h.workers {
		if w.GetId() == req.GetWorkerId() && !w.GetOnline() {
			return nil, connect.NewError(connect.CodeUnavailable, "worker is offline")
		}
	}
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           h.keys,
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_CLASSIC,
	}, nil
}

func (h *sshGatewayHarness) OpenChannel(_ context.Context, req *leapmuxv1.OpenChannelRequest) (*leapmuxv1.OpenChannelResponse, error) {
	channelID := "ssh-ch-" + strconv.Itoa(int(h.opens.Add(1)))
	manager := h.managerForWorker(req.GetWorkerId())
	opened := manager.HandleOpen(&leapmuxv1.ChannelOpenRequest{
		ChannelId:        channelID,
		UserId:           hubChannelUser,
		HandshakePayload: req.GetHandshakePayload(),
		MaxMessageSize:   uint64(contracts.MaxMessageSize),
		GrantedScopes:    []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_ALL},
	})
	if reason := opened.GetError(); reason != "" {
		return nil, connect.NewError(connect.CodeInternal, reason)
	}
	h.mu.Lock()
	h.channels[channelID] = manager
	h.unbound[channelID] = manager
	after := h.onOpenChannelAfterRegister
	h.mu.Unlock()
	if after != nil {
		after(req.GetWorkerId())
	}
	return &leapmuxv1.OpenChannelResponse{
		ChannelId:        channelID,
		HandshakePayload: opened.GetHandshakePayload(),
		UserId:           hubChannelUser,
		MaxMessageSize:   opened.GetMaxMessageSize(),
	}, nil
}

func (h *sshGatewayHarness) CloseChannel(_ context.Context, req *leapmuxv1.CloseChannelRequest) (*leapmuxv1.CloseChannelResponse, error) {
	h.mu.Lock()
	manager := h.channels[req.GetChannelId()]
	delete(h.channels, req.GetChannelId())
	delete(h.unbound, req.GetChannelId())
	h.mu.Unlock()
	if manager != nil {
		manager.HandleClose(req.GetChannelId())
	}
	return &leapmuxv1.CloseChannelResponse{}, nil
}

func (h *sshGatewayHarness) GetSystemInfo(_ context.Context, _ *leapmuxv1.GetSystemInfoRequest) (*leapmuxv1.GetSystemInfoResponse, error) {
	return &leapmuxv1.GetSystemInfoResponse{Build: version.BuildInfoProto()}, nil
}

func (h *sshGatewayHarness) GetCurrentUser(_ context.Context, _ *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	return &leapmuxv1.GetCurrentUserResponse{
		SessionReport: &leapmuxv1.SessionReport{
			User: &leapmuxv1.User{Id: hubChannelUser, Username: "alice", IsAdmin: true},
		},
	}, nil
}

func (h *sshGatewayHarness) ListWorkers(_ context.Context, _ *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &leapmuxv1.ListWorkersResponse{Workers: slices.Clone(h.workers)}, nil
}

func (h *sshGatewayHarness) GetWorker(ctx context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
	h.mu.Lock()
	hook := h.onGetWorker
	workers := slices.Clone(h.workers)
	h.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	for _, w := range workers {
		if w.GetId() == req.GetWorkerId() {
			return &leapmuxv1.GetWorkerResponse{Worker: w}, nil
		}
	}
	return &leapmuxv1.GetWorkerResponse{
		Worker: &leapmuxv1.Worker{Id: req.GetWorkerId(), Online: true},
	}, nil
}

func (h *sshGatewayHarness) CreateRegistrationKey(ctx context.Context, _ *leapmuxv1.CreateRegistrationKeyRequest) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
	h.mu.Lock()
	hook := h.onCreateKey
	h.nextKeySeq++
	key := fmt.Sprintf("lmx_reg_test_%d", h.nextKeySeq)
	if hook == nil {
		h.mintedKeys = append(h.mintedKeys, key)
	}
	h.mu.Unlock()
	if hook != nil {
		resp, err := hook(ctx)
		if err == nil && resp != nil {
			h.mu.Lock()
			h.mintedKeys = append(h.mintedKeys, resp.GetRegistrationKey())
			h.mu.Unlock()
		}
		return resp, err
	}
	return &leapmuxv1.CreateRegistrationKeyResponse{
		RegistrationKey: key,
		ExpiresAt:       timestamppb.New(time.Now().Add(5 * time.Minute)),
	}, nil
}

func (h *sshGatewayHarness) ExtendRegistrationKey(ctx context.Context, req *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
	h.mu.Lock()
	h.extendedKeys = append(h.extendedKeys, req.GetRegistrationKey())
	hook := h.onExtendKey
	h.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &leapmuxv1.ExtendRegistrationKeyResponse{
		ExpiresAt: timestamppb.New(time.Now().Add(5 * time.Minute)),
	}, nil
}

func (h *sshGatewayHarness) RevokeRegistrationKey(ctx context.Context, req *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
	h.mu.Lock()
	h.revokedKeys = append(h.revokedKeys, req.GetRegistrationKey())
	hook := h.onRevokeKey
	h.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &leapmuxv1.RevokeRegistrationKeyResponse{}, nil
}

func (h *sshGatewayHarness) DeregisterWorker(ctx context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
	h.mu.Lock()
	h.deregistered = append(h.deregistered, req.GetWorkerId())
	hook := h.onDeregister
	dErr := h.deregisterErr
	h.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	if dErr != nil {
		return nil, dErr
	}
	return &leapmuxv1.DeregisterWorkerResponse{}, nil
}

func (h *sshGatewayHarness) ListWorkspaces(_ context.Context, _ *leapmuxv1.ListWorkspacesRequest) (*leapmuxv1.ListWorkspacesResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &leapmuxv1.ListWorkspacesResponse{Workspaces: slices.Clone(h.workspaces)}, nil
}

func (h *sshGatewayHarness) ListTabs(_ context.Context, _ *leapmuxv1.ListTabsRequest) (*leapmuxv1.ListTabsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &leapmuxv1.ListTabsResponse{Tabs: slices.Clone(h.tabs)}, nil
}

func (h *sshGatewayHarness) ListSections(_ context.Context, _ *leapmuxv1.ListSectionsRequest) (*leapmuxv1.ListSectionsResponse, error) {
	return &leapmuxv1.ListSectionsResponse{}, nil
}

func newDefaultGateway(id, name string, autoReg bool, hosts ...*leapmuxv1.SshHost) *fakeGatewayWorker {
	return &fakeGatewayWorker{
		worker: &leapmuxv1.Worker{
			Id:             id,
			Online:         true,
			AutoRegistered: autoReg,
		},
		info: &leapmuxv1.GetWorkerSystemInfoResponse{
			Name:            name,
			SshHostsEnabled: true,
			SshAvailable:    true,
			Build:           version.BuildInfoProto(),
		},
		hosts: hosts,
	}
}

func TestSshCommandsGatewayLifecycleAndWorkerBinaryRejection(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-1111",
		WorkerId: "wrk-1111",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box", DisplayName: "GPU Box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	gw := newDefaultGateway("gw-local-1", "Local Gateway", true, saved)
	gw.testResp = &leapmuxv1.SshTestResult{
		Reachable:      true,
		RemoteOs:       "linux",
		RemoteArch:     "arm64",
		DetectedAgents: []string{"claude", "codex"},
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-1111", Online: true})

	// list & get
	listData := runControl(t, "ssh", "list", "--hub", h.url).Data(t)
	hostsList := listData["hosts"].([]any)
	require.Len(t, hostsList, 1)
	assert.Equal(t, "gw-local-1", hostsList[0].(map[string]any)["gateway_worker_id"])

	getData := runControl(t, "ssh", "get", "GPU Box", "--hub", h.url).Data(t)
	assert.Equal(t, "ssh-1111", getData["id"])
	assert.Equal(t, "connected", getData["state"])

	// --worker-binary rejected with exit code 2 (usage) when routing through a gateway Worker.
	res := runControl(t, "ssh", "connect", "gpu-box", "--worker-binary", "/tmp/custom", "--hub", h.url)
	assert.Equal(t, cli.ExitUsage, res.Code)
	assert.Contains(t, strings.Join(res.requireFailure(t, cli.CodeUsage).Hints, " "), "LEAPMUX_SSH_WORKER_BINARY")

	// connect, disconnect, reconnect, test, config list, remove (--keep-worker)
	connData := runControl(t, "ssh", "connect", "gpu-box", "--name", "GPU Box", "--hub", h.url).Data(t)
	assert.Equal(t, "connected", connData["state"])
	// Warm existing Worker in ListWorkers must connect keyless without minting a registration key.
	assert.Empty(t, h.mintedKeys, "existing live worker_id must connect keyless")

	discData := runControl(t, "ssh", "disconnect", "gpu-box", "--stop-worker", "--hub", h.url).Data(t)
	assert.Equal(t, "disconnected", discData["state"])
	require.NotNil(t, gw.lastDisconnectReq)
	assert.True(t, gw.lastDisconnectReq.GetStopRemoteWorker())

	reconnData := runControl(t, "ssh", "reconnect", "gpu-box", "--hub", h.url).Data(t)
	assert.Equal(t, "connected", reconnData["state"])

	testData := runControl(t, "ssh", "test", "gpu-box", "--hub", h.url).Data(t)
	assert.Equal(t, true, testData["reachable"])
	assert.Equal(t, "linux", testData["remote_os"])

	cfgData := runControl(t, "ssh", "config", "list", "--hub", h.url).Data(t)
	assert.Equal(t, true, cfgData["ssh_available"])
	require.Len(t, cfgData["hosts"].([]any), 1)

	rmData := runControl(t, "ssh", "remove", "gpu-box", "--keep-worker", "--hub", h.url).Data(t)
	assert.Equal(t, true, rmData["removed"])
	assert.Equal(t, false, rmData["deregister_worker"])
	require.NotNil(t, gw.lastDeleteReq)
	assert.Empty(t, h.deregistered, "--keep-worker must not call Hub DeregisterWorker")
}

func TestSshRemove_HubFirstDeregisterOrderAndNotFoundTolerance(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-rm-1",
		WorkerId: "wrk-rm-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "rm-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	gw := newDefaultGateway("gw-1", "Gateway 1", true, saved)
	var order []string
	var orderMu sync.Mutex
	record := func(step string) {
		orderMu.Lock()
		order = append(order, step)
		orderMu.Unlock()
	}
	gw.onDelete = func(_ context.Context, _ *leapmuxv1.DeleteSshHostRequest) (*leapmuxv1.DeleteSshHostResponse, error) {
		record("worker.DeleteSshHost")
		return &leapmuxv1.DeleteSshHostResponse{}, nil
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
	h.onDeregister = func(_ context.Context, _ *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
		record("hub.DeregisterWorker")
		return &leapmuxv1.DeregisterWorkerResponse{}, nil
	}

	rmData := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url).Data(t)
	assert.Equal(t, true, rmData["removed"])
	assert.Equal(t, true, rmData["deregister_worker"])
	assert.Equal(t, []string{"hub.DeregisterWorker", "worker.DeleteSshHost"}, order)

	// Retry when Hub DeregisterWorker returns NotFound still deletes the host on the gateway.
	order = nil
	h.onDeregister = func(_ context.Context, _ *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
		record("hub.DeregisterWorker(NotFound)")
		return nil, connect.NewError(connect.CodeNotFound, "already deregistered")
	}
	rmRetry := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url).Data(t)
	assert.Equal(t, true, rmRetry["removed"])
	assert.Equal(t, []string{"hub.DeregisterWorker(NotFound)", "worker.DeleteSshHost"}, order)
}

func TestSshHostKeyTrustAndChangedRefusal(t *testing.T) {
	gw := newDefaultGateway("gw-tofu", "Gateway TOFU", true)
	gw.ensureResp = &leapmuxv1.SshHost{
		Id:     "ssh-2222",
		Config: &leapmuxv1.SshHostConfig{Target: "new-box"},
		Status: &leapmuxv1.SshHostStatus{
			State:              leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
			ErrorCode:          leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			HostKeyType:        "ssh-ed25519",
			HostKeyFingerprint: "SHA256:pinABC",
		},
	}
	gw.connectResp = &leapmuxv1.SshHost{
		Id:       "ssh-2222",
		WorkerId: "wrk-2222",
		Config:   &leapmuxv1.SshHostConfig{Target: "new-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})

	// Without --trust-host-key non-interactively, refuses with hint and revokes minted key.
	t.Setenv("LEAPMUX_CONTROL_NO_PROMPT", "1")
	failOut := runControl(t, "ssh", "connect", "new-box", "--hub", h.url).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, failOut.Message, "SHA256:pinABC")
	assert.Contains(t, strings.Join(failOut.Hints, " "), "leapmux ssh trust new-box")
	require.Len(t, h.mintedKeys, 1)
	assert.Equal(t, h.mintedKeys, h.revokedKeys, "failed connect must revoke minted registration key")

	// With --trust-host-key, pins the exact presented fingerprint.
	okData := runControl(t, "ssh", "connect", "new-box", "--trust-host-key", "--hub", h.url).Data(t)
	assert.Equal(t, "connected", okData["state"])
	require.NotNil(t, gw.lastConnectReq)
	assert.True(t, gw.lastConnectReq.GetTrustHostKey())
	assert.Equal(t, "SHA256:pinABC", gw.lastConnectReq.GetExpectedHostKeyFingerprint())

	// Changed host key is refused EVEN with --trust-host-key and ssh trust --yes.
	gw.ensureResp.Status.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED,
		ErrorCode:              leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:evilKEY",
		HostKeyKnownHostsEntry: "[10.0.0.42]:2222",
	}
	changedConnect := runControl(t, "ssh", "connect", "new-box", "--trust-host-key", "--hub", h.url).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, strings.Join(changedConnect.Hints, " "), "ssh-keygen -R")

	changedTrust := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", h.url).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, strings.Join(changedTrust.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	// Unknown host key on `ssh trust --yes` pins exact fingerprint via gateway TrustSshHostKey without calling TestSshHost.
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode:              leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:goodKEY",
		HostKeyKnownHostsEntry: "new-box",
	}
	gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted:           true,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:goodKEY",
		HostKeyKnownHostsEntry: "new-box",
	}
	trustData := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", h.url).Data(t)
	assert.Equal(t, true, trustData["trusted"])
	assert.Equal(t, "SHA256:goodKEY", trustData["fingerprint"])
	assert.True(t, gw.lastTrustWrite)
	assert.Equal(t, "SHA256:goodKEY", gw.lastTrustExpectedFP)
	assert.Zero(t, gw.testCalls, "ssh trust must use TrustSshHostKey, never TestSshHost")

	// Already-trusted host key returns full key metadata from TrustSshHostKey.
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted:           false,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:goodKEY",
		HostKeyKnownHostsEntry: "new-box",
	}
	alreadyData := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", h.url).Data(t)
	assert.Equal(t, true, alreadyData["trusted"])
	assert.Equal(t, true, alreadyData["already_trusted"])
	assert.Equal(t, "ssh-ed25519", alreadyData["key_type"])
	assert.Equal(t, "SHA256:goodKEY", alreadyData["fingerprint"])
}

func TestSshConnect_RegistrationKeyKeepaliveMultiTickAndDeferredRevoke(t *testing.T) {
	mockClock := testutil.NewQuartzMock(t)
	origClock := sshKeyClock
	sshKeyClock = mockClock
	t.Cleanup(func() { sshKeyClock = origClock })

	ctx := testutil.DeadlineContext(t)
	tickerTrap := mockClock.Trap().NewTicker(sshRegKeyKeepaliveTimerTag)
	t.Cleanup(tickerTrap.Close)

	ensureEntered := make(chan struct{})
	releaseEnsure := make(chan struct{})
	extendedCh := make(chan time.Time, 4)

	gw := newDefaultGateway("gw-keepalive", "Keepalive GW", true)
	gw.onEnsure = func(callCtx context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
		close(ensureEntered)
		select {
		case <-releaseEnsure:
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
		return &leapmuxv1.EnsureSshHostResponse{
			Host: &leapmuxv1.SshHost{
				Id:       "ssh-long",
				WorkerId: "wrk-long",
				Config:   req.GetConfig(),
				Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
			},
		}, nil
	}

	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
	h.onCreateKey = func(_ context.Context) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
		return &leapmuxv1.CreateRegistrationKeyResponse{
			RegistrationKey: "lmx_reg_keepalive_1",
			ExpiresAt:       timestamppb.New(mockClock.Now().Add(5 * time.Minute)),
		}, nil
	}
	h.onExtendKey = func(_ context.Context, _ *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
		nextExp := mockClock.Now().Add(5 * time.Minute)
		extendedCh <- nextExp
		return &leapmuxv1.ExtendRegistrationKeyResponse{
			ExpiresAt: timestamppb.New(nextExp),
		}, nil
	}

	type cmdResult struct {
		out cliOutcome
	}
	resCh := make(chan cmdResult, 1)
	go func() {
		resCh <- cmdResult{out: runControl(t, "ssh", "connect", "slow-upload-box", "--hub", h.url)}
	}()

	// Wait for ticker registration and EnsureSshHost entry.
	tickerTrap.MustWait(ctx).MustRelease(ctx)
	select {
	case <-ensureEntered:
	case <-ctx.Done():
		t.Fatal("timed out waiting for EnsureSshHost")
	}

	// Advance 30s * 6 = 180s (remaining = 120s >= 110s): must NOT extend yet.
	for range 6 {
		mockClock.Advance(30 * time.Second).MustWait(ctx)
	}
	assert.Empty(t, extendedCh, "must not extend while >= 110s remain")

	// Next 30s tick (210s elapsed, remaining = 90s < 110s): triggers first renewal.
	mockClock.Advance(30 * time.Second).MustWait(ctx)
	select {
	case <-extendedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for first ExtendRegistrationKey")
	}

	// Advance 30s * 6 = 180s after renewal (remaining = 120s >= 110s): still no second renewal.
	for range 6 {
		mockClock.Advance(30 * time.Second).MustWait(ctx)
	}
	assert.Empty(t, extendedCh, "must update curExpiry after first renewal")

	// Next 30s tick (remaining = 90s < 110s): triggers second renewal.
	mockClock.Advance(30 * time.Second).MustWait(ctx)
	select {
	case <-extendedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for second ExtendRegistrationKey")
	}

	close(releaseEnsure)
	res := <-resCh
	data := res.out.Data(t)
	assert.Equal(t, "connected", data["state"])

	h.mu.Lock()
	assert.Equal(t, []string{"lmx_reg_keepalive_1", "lmx_reg_keepalive_1"}, h.extendedKeys)
	assert.Equal(t, []string{"lmx_reg_keepalive_1"}, h.revokedKeys, "best-effort revoke runs on stop after synchronous connect")
	h.mu.Unlock()
}

func TestSshRegKeyKeeper_RetriesOnFailedPreconditionAndStopsOnNotFound(t *testing.T) {
	t.Run("transient FailedPrecondition retries on next tick and keeps extending", func(t *testing.T) {
		mockClock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		tickerTrap := mockClock.Trap().NewTicker(sshRegKeyKeepaliveTimerTag)
		t.Cleanup(tickerTrap.Close)

		firstFailedCh := make(chan struct{}, 1)
		extendedCh := make(chan time.Time, 2)
		var extendAttempts atomic.Int32

		h := startSshGatewayHarness(t, nil)
		h.onCreateKey = func(_ context.Context) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
			return &leapmuxv1.CreateRegistrationKeyResponse{
				RegistrationKey: "lmx_reg_skew_1",
				ExpiresAt:       timestamppb.New(mockClock.Now().Add(5 * time.Minute)),
			}, nil
		}
		h.onExtendKey = func(_ context.Context, _ *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
			if extendAttempts.Add(1) == 1 {
				firstFailedCh <- struct{}{}
				return nil, connect.NewError(connect.CodeFailedPrecondition, "extension not allowed yet")
			}
			nextExp := mockClock.Now().Add(5 * time.Minute)
			extendedCh <- nextExp
			return &leapmuxv1.ExtendRegistrationKeyResponse{
				ExpiresAt: timestamppb.New(nextExp),
			}, nil
		}

		c, err := control.NewClient(h.url)
		require.NoError(t, err)
		keeper, err := startSshRegKeyKeeper(t.Context(), c, mockClock)
		require.NoError(t, err)
		stopped := false
		t.Cleanup(func() {
			if !stopped {
				keeper.stop(false)
			}
		})

		tickerTrap.MustWait(ctx).MustRelease(ctx)

		// Advance 6 * 30s = 180s (remaining = 120s >= 110s): must not call ExtendRegistrationKey yet.
		for range 6 {
			mockClock.Advance(30 * time.Second).MustWait(ctx)
		}
		assert.Zero(t, extendAttempts.Load(), "must not extend while >= 110s remain")

		// Next 30s tick (210s elapsed, remaining = 90s < 110s): first attempt hits
		// CodeFailedPrecondition (e.g. CLI clock ahead of Hub clock).
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		select {
		case <-firstFailedCh:
		case <-ctx.Done():
			t.Fatal("timed out waiting for initial ExtendRegistrationKey attempt")
		}

		// Next 30s tick (240s elapsed): must retry instead of stopping the keepalive loop.
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		select {
		case <-extendedCh:
		case <-keeper.done:
			t.Fatal("keepalive goroutine exited on transient CodeFailedPrecondition instead of retrying")
		case <-ctx.Done():
			t.Fatal("timed out waiting for retry ExtendRegistrationKey after CodeFailedPrecondition")
		}

		stopped = true
		keeper.stop(true)

		h.mu.Lock()
		assert.Equal(t, []string{"lmx_reg_skew_1", "lmx_reg_skew_1"}, h.extendedKeys)
		assert.Equal(t, []string{"lmx_reg_skew_1"}, h.revokedKeys)
		h.mu.Unlock()
	})

	t.Run("missing expires_at retries after FailedPrecondition and stops on NotFound", func(t *testing.T) {
		mockClock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		tickerTrap := mockClock.Trap().NewTicker(sshRegKeyKeepaliveTimerTag)
		t.Cleanup(tickerTrap.Close)

		firstFailedCh := make(chan struct{}, 1)
		notFoundCh := make(chan struct{}, 1)
		releaseNotFound := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseNotFound) }) }
		t.Cleanup(closeRelease)

		var extendAttempts atomic.Int32
		h := startSshGatewayHarness(t, nil)
		h.onCreateKey = func(_ context.Context) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
			return &leapmuxv1.CreateRegistrationKeyResponse{
				RegistrationKey: "lmx_reg_noexp_1",
			}, nil
		}
		h.onExtendKey = func(callCtx context.Context, _ *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
			if extendAttempts.Add(1) == 1 {
				firstFailedCh <- struct{}{}
				return nil, connect.NewError(connect.CodeFailedPrecondition, "extension not allowed yet")
			}
			notFoundCh <- struct{}{}
			select {
			case <-releaseNotFound:
			case <-callCtx.Done():
				return nil, callCtx.Err()
			}
			return nil, connect.NewError(connect.CodeNotFound, "registration key not found")
		}

		c, err := control.NewClient(h.url)
		require.NoError(t, err)
		keeper, err := startSshRegKeyKeeper(t.Context(), c, mockClock)
		require.NoError(t, err)
		t.Cleanup(func() { keeper.stop(false) })

		tickerTrap.MustWait(ctx).MustRelease(ctx)

		// First tick hits CodeFailedPrecondition immediately because ExpiresAt was omitted.
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		select {
		case <-firstFailedCh:
		case <-ctx.Done():
			t.Fatal("timed out waiting for initial ExtendRegistrationKey attempt")
		}

		// Second tick must still run and reach the NotFound handler before stopping.
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		select {
		case <-notFoundCh:
		case <-keeper.done:
			t.Fatal("keepalive goroutine exited on CodeFailedPrecondition before retry")
		case <-ctx.Done():
			t.Fatal("timed out waiting for retry ExtendRegistrationKey after CodeFailedPrecondition")
		}

		closeRelease()
		select {
		case <-keeper.done:
		case <-ctx.Done():
			t.Fatal("keepalive goroutine did not stop after CodeNotFound")
		}

		h.mu.Lock()
		assert.Equal(t, []string{"lmx_reg_noexp_1", "lmx_reg_noexp_1"}, h.extendedKeys)
		h.mu.Unlock()
	})
}

func TestSshConnect_RegistrationRequiredAndStaleStateRecovery(t *testing.T) {
	t.Run("keyless connect retries once on REGISTRATION_REQUIRED with freshly minted key", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-regreq",
			WorkerId: "wrk-existing",
			Config:   &leapmuxv1.SshHostConfig{Target: "regreq-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
		}
		gw := newDefaultGateway("gw-1", "Gateway 1", true, saved)
		gw.onEnsure = func(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
			assert.Empty(t, req.GetRegistrationKey(), "initial call for known worker_id must be keyless")
			return &leapmuxv1.EnsureSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:     "ssh-regreq",
					Config: req.GetConfig(),
					Status: &leapmuxv1.SshHostStatus{
						State:     leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
						ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED,
					},
				},
			}, nil
		}
		gw.onConnect = func(_ context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error) {
			assert.NotEmpty(t, req.GetRegistrationKey(), "retry must carry freshly minted registration key")
			assert.False(t, req.GetResetStaleRegistration())
			return &leapmuxv1.ConnectSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       req.GetId(),
					WorkerId: "wrk-reregistered",
					Config:   saved.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-existing", Online: false})

		data := runControl(t, "ssh", "connect", "regreq-box", "--hub", h.url).Data(t)
		assert.Equal(t, "connected", data["state"])
		assert.Equal(t, "wrk-reregistered", data["worker_id"])
		assert.Len(t, h.mintedKeys, 1)
		assert.Equal(t, 1, gw.ensureCalls)
		assert.Equal(t, 1, gw.connectCalls)
	})

	t.Run("stale cached worker triggers GetWorker NotFound and one-shot reset_stale_registration retry", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-stale",
			WorkerId: "wrk-stale-old",
			Config:   &leapmuxv1.SshHostConfig{Target: "stale-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
		}
		gw := newDefaultGateway("gw-1", "Gateway 1", true, saved)
		gw.onEnsure = func(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
			// Known in ListWorkers at start, so EnsureSshHost starts keyless.
			assert.Empty(t, req.GetRegistrationKey())
			return &leapmuxv1.EnsureSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       "ssh-stale",
					WorkerId: "wrk-stale-old",
					Config:   req.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		gw.onConnect = func(_ context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error) {
			assert.True(t, req.GetResetStaleRegistration(), "stale retry must pass reset_stale_registration=true")
			assert.NotEmpty(t, req.GetRegistrationKey(), "stale retry must mint a fresh registration key")
			return &leapmuxv1.ConnectSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       req.GetId(),
					WorkerId: "wrk-fresh-new",
					Config:   saved.GetConfig(),
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-stale-old", Online: false})
		h.onGetWorker = func(_ context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
			if req.GetWorkerId() == "wrk-stale-old" {
				return nil, connect.NewError(connect.CodeNotFound, "worker deregistered")
			}
			return &leapmuxv1.GetWorkerResponse{
				Worker: &leapmuxv1.Worker{Id: req.GetWorkerId(), Online: true},
			}, nil
		}

		data := runControl(t, "ssh", "connect", "stale-box", "--hub", h.url).Data(t)
		assert.Equal(t, "connected", data["state"])
		assert.Equal(t, "wrk-fresh-new", data["worker_id"])
		assert.Len(t, h.mintedKeys, 1)
		assert.Equal(t, 1, gw.connectCalls)
	})
}

func TestSshGatewaySelection_ViaWorkerMultiGatewayAmbiguityAndHangingWorker(t *testing.T) {
	t.Run("prefers sole auto_registered gateway when two gateways exist", func(t *testing.T) {
		gwAuto := newDefaultGateway("gw-auto", "Solo Local", true)
		gwOther := newDefaultGateway("gw-remote", "Dev Laptop", false)
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gwAuto, gwOther})

		data := runControl(t, "ssh", "connect", "brand-new", "--hub", h.url).Data(t)
		assert.Equal(t, "gw-auto", data["gateway_worker_id"])
		assert.Equal(t, 1, gwAuto.ensureCalls)
		assert.Zero(t, gwOther.ensureCalls)
	})

	t.Run("returns CodeAmbiguousTarget when multiple non-auto gateways exist and routes with --via-worker", func(t *testing.T) {
		gw1 := newDefaultGateway("gw-1111", "Laptop A", false)
		gw2 := newDefaultGateway("gw-2222", "Laptop B", false)
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw1, gw2})

		f := runControl(t, "ssh", "connect", "brand-new", "--hub", h.url).requireFailure(t, cli.CodeAmbiguousTarget)
		assert.Contains(t, strings.Join(f.Hints, " "), "--via-worker")
		assert.Len(t, f.Candidates, 2)

		data := runControl(t, "ssh", "connect", "brand-new", "--via-worker", "name:Laptop B", "--hub", h.url).Data(t)
		assert.Equal(t, "gw-2222", data["gateway_worker_id"])
		assert.Zero(t, gw1.ensureCalls)
		assert.Equal(t, 1, gw2.ensureCalls)
	})

	t.Run("duplicate existing host across gateways returns CodeAmbiguousTarget until narrowed with --via-worker", func(t *testing.T) {
		gw1 := newDefaultGateway("gw-1111", "Laptop A", false, &leapmuxv1.SshHost{
			Id:       "ssh-a1",
			WorkerId: "wrk-a1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box", DisplayName: "GPU Box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		})
		gw2 := newDefaultGateway("gw-2222", "Laptop B", false, &leapmuxv1.SshHost{
			Id:       "ssh-b1",
			WorkerId: "wrk-b1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box", DisplayName: "GPU Box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw1, gw2})

		f := runControl(t, "ssh", "get", "gpu-box", "--hub", h.url).requireFailure(t, cli.CodeAmbiguousTarget)
		assert.Contains(t, strings.Join(f.Hints, " "), "--via-worker")
		assert.Len(t, f.Candidates, 2)

		narrowed := runControl(t, "ssh", "get", "gpu-box", "--via-worker", "gw-2222", "--hub", h.url).Data(t)
		assert.Equal(t, "ssh-b1", narrowed["id"])
		assert.Equal(t, "gw-2222", narrowed["gateway_worker_id"])
	})

	t.Run("--via-worker refuses offline Worker and ssh_hosts_enabled=false Worker", func(t *testing.T) {
		gwOffline := newDefaultGateway("gw-offline", "Offline GW", false)
		gwOffline.worker.Online = false
		gwDisabled := newDefaultGateway("gw-disabled", "Disabled GW", false)
		gwDisabled.info.SshHostsEnabled = false
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gwOffline, gwDisabled})

		runControl(t, "ssh", "list", "--via-worker", "gw-offline", "--hub", h.url).requireFailure(t, cli.CodeWorkerOffline)
		fDisabled := runControl(t, "ssh", "list", "--via-worker", "gw-disabled", "--hub", h.url).requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, fDisabled.Message, "ssh_hosts_enabled=false")
	})

	t.Run("hanging Worker times out in discoverSshGateways without stalling ssh list", func(t *testing.T) {
		origTimeout := sshGatewayProbeTimeout
		sshGatewayProbeTimeout = 150 * time.Millisecond
		t.Cleanup(func() { sshGatewayProbeTimeout = origTimeout })

		hangCh := make(chan struct{})
		t.Cleanup(func() { close(hangCh) })

		gwHung := newDefaultGateway("gw-hung", "Hung GW", false)
		gwHung.hangSysInfoCh = hangCh

		gwHealthy := newDefaultGateway("gw-ok", "Healthy GW", false, &leapmuxv1.SshHost{
			Id:       "ssh-ok-1",
			WorkerId: "wrk-ok-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "fast-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gwHung, gwHealthy})

		data := runControl(t, "ssh", "list", "--hub", h.url).Data(t)
		hosts := data["hosts"].([]any)
		require.Len(t, hosts, 1)
		assert.Equal(t, "ssh-ok-1", hosts[0].(map[string]any)["id"])
	})
}

func TestViaWorkerFlagRejectedOnOfflineAndLocalCommands(t *testing.T) {
	isolateCLIEnv(t)
	rejected := [][]string{
		{"ssh", "bridge", "gpu-box", "--via-worker", "gw-1"},
		{"guide", "--via-worker", "gw-1"},
		{"context", "show", "--via-worker", "gw-1"},
		{"context", "use", "--hub", "https://hub.example.test", "--via-worker", "gw-1"},
		{"context", "clear", "--via-worker", "gw-1"},
		{"skill", "show", "leapmux", "--via-worker", "gw-1"},
		{"skill", "diff", "leapmux", "--via-worker", "gw-1"},
		{"skill", "list", "--via-worker", "gw-1"},
		{"skill", "install", "--via-worker", "gw-1"},
		{"skill", "uninstall", "--via-worker", "gw-1"},
	}
	for _, args := range rejected {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "--via-worker")
		})
	}
}

func TestSshInsideTabSandboxRefusesAll8NonReadOnlySubcommands(t *testing.T) {
	t.Run("ssh list and ssh get succeed read-only inside a tab", func(t *testing.T) {
		isolateCLIEnv(t)
		gw := newDefaultGateway("worker-A", "Tab GW", true, &leapmuxv1.SshHost{
			Id:       "ssh-tab-1",
			WorkerId: "wrk-ssh-tab",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box", DisplayName: "GPU Box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		})
		disp := gw.buildDispatcher()
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		}
		startSpawnIPC(t, hub, disp)

		listData := runControl(t, "ssh", "list").Data(t)
		hosts := listData["hosts"].([]any)
		require.Len(t, hosts, 1)
		assert.Equal(t, "ssh-tab-1", hosts[0].(map[string]any)["id"])

		getData := runControl(t, "ssh", "get", "gpu-box").Data(t)
		assert.Equal(t, "ssh-tab-1", getData["id"])
		assert.Equal(t, "wrk-ssh-tab", getData["worker_id"])
	})

	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv(controlenv.SocketVariable, "unix:/tmp/fake-tab.sock")
	t.Setenv(controlenv.TokenVariable, "tok")

	blocked := [][]string{
		{"ssh", "connect", "gpu-box"},
		{"ssh", "disconnect", "gpu-box"},
		{"ssh", "reconnect", "gpu-box"},
		{"ssh", "remove", "gpu-box"},
		{"ssh", "test", "gpu-box"},
		{"ssh", "config", "list"},
		{"ssh", "trust", "gpu-box", "--yes"},
		{"ssh", "bridge", "gpu-box"},
	}
	for _, args := range blocked {
		t.Run(args[1], func(t *testing.T) {
			failure := runControl(t, args...).requireFailure(t, cli.CodePermissionDenied)
			assert.Contains(t, failure.Message, "not allowed inside a LeapMux tab")
		})
	}
}

func TestSshTrustGateway_NonHostKeyErrorsFailAndTrustedStateSucceeds(t *testing.T) {
	gw := newDefaultGateway("gw-trust", "Trust GW", true)
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
		ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT,
		ErrorMessage: "connection timed out",
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})

	// Non-host-key error on initial inspect must fail, never report AlreadyTrusted.
	timeoutFail := runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", h.url).requireFailure(t, cli.CodeTimeout)
	assert.Contains(t, timeoutFail.Message, "timed out")

	// Initial HOST_KEY_UNKNOWN followed by UNREACHABLE on write must also fail.
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:              leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode:          leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKeyType:        "ssh-ed25519",
		HostKeyFingerprint: "SHA256:pinXYZ",
	}
	gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
		ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
		ErrorMessage: "connection refused",
	}
	runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", h.url).requireFailure(t, cli.CodeUnavailable)

	// Explicit TRUSTED response after pinning succeeds without relying on AUTH_FAILED heuristics.
	gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:              leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted:       true,
		HostKeyType:        "ssh-ed25519",
		HostKeyFingerprint: "SHA256:pinXYZ",
	}
	trusted := runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", h.url).Data(t)
	assert.Equal(t, true, trusted["trusted"])
	assert.Equal(t, "SHA256:pinXYZ", trusted["fingerprint"])
}

func TestSshTrustLocal_PinsUnknownHostKeyViaSshtest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH local trust test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh binary not found in PATH")
	}

	sshSrv, err := sshtest.New(sshtest.Options{User: "alice"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sshSrv.Close() })
	tmpDir := t.TempDir()
	cfgPath, _, knownHosts, err := sshSrv.WriteSSHConfig(tmpDir, "local-trust-box")
	require.NoError(t, err)

	// Zero online SSH gateways -> falls back to local OpenSSH trust.
	h := startSshGatewayHarness(t, nil)
	t.Setenv("LEAPMUX_SSH_CONFIG", cfgPath)
	t.Setenv("LEAPMUX_SSH_KNOWN_HOSTS", knownHosts)

	first := runControl(t, "ssh", "trust", "local-trust-box", "--yes", "--hub", h.url).Data(t)
	assert.Equal(t, true, first["trusted"])
	assert.Equal(t, sshSrv.HostKeyFingerprint(), first["fingerprint"])

	second := runControl(t, "ssh", "trust", "local-trust-box", "--yes", "--hub", h.url).Data(t)
	assert.Equal(t, true, second["already_trusted"])
}

func TestSshConnectNoWaitTrustAndReconnectDisconnectsFirst(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-conn-1",
		WorkerId: "wrk-conn-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	gw := newDefaultGateway("gw-nowait", "Gateway NoWait", true, saved)
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:              leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode:          leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKeyType:        "ssh-ed25519",
		HostKeyFingerprint: "SHA256:pretrust1",
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-conn-1", Online: true})

	// --trust-host-key with --no-wait inspects via TrustSshHostKey, passes expected fingerprint,
	// and preserves the minted registration key on success so async bootstrap can consume it.
	_ = runControl(t, "ssh", "connect", "new-nowait-box", "--trust-host-key", "--no-wait", "--hub", h.url).Data(t)
	require.NotNil(t, gw.lastEnsureReq)
	assert.True(t, gw.lastEnsureReq.GetTrustHostKey())
	assert.Equal(t, "SHA256:pretrust1", gw.lastEnsureReq.GetExpectedHostKeyFingerprint())
	assert.False(t, gw.lastEnsureReq.GetWaitBootstrapped())
	assert.NotEmpty(t, gw.lastEnsureReq.GetRegistrationKey())
	assert.Empty(t, h.revokedKeys, "--no-wait success must not revoke the live registration key")
	assert.Zero(t, gw.testCalls, "preTrustGatewayHostKey must use TrustSshHostKey, never TestSshHost")

	// ssh reconnect on an already-connected host disconnects first before reconnecting.
	gw.disconnectCalls = 0
	gw.connectCalls = 0
	_ = runControl(t, "ssh", "reconnect", "gpu-box", "--hub", h.url).Data(t)
	assert.Equal(t, 1, gw.disconnectCalls)
	assert.Equal(t, 1, gw.connectCalls)
}

func TestSshZeroGatewayDisconnectRequiresStopWorker(t *testing.T) {
	h := startSshGatewayHarness(t, nil)

	st, err := control.DefaultLocalSshHostStore()
	require.NoError(t, err)
	saved, err := st.Upsert(h.url, hubChannelUser, &leapmuxv1.SshHostConfig{
		Target:        "dist-box",
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	})
	require.NoError(t, err)
	require.NoError(t, st.SetWorkerID(h.url, hubChannelUser, saved.GetId(), "wrk-dist-1"))

	// Zero-gateway ssh disconnect without --stop-worker returns actionable usage error.
	f := runControl(t, "ssh", "disconnect", "dist-box", "--hub", h.url).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, strings.Join(f.Hints, " "), "--stop-worker")
}

func TestHostKeyChangedCLIError_UsesResolvedKnownHostsEntryAndQuotesBrackets(t *testing.T) {
	t.Parallel()

	errWithEntry := hostKeyChangedCLIError("devbox", "[10.0.0.42]:2222", "ssh-ed25519", "SHA256:abc")
	var cliErr *cli.Error
	require.ErrorAs(t, errWithEntry, &cliErr)
	assert.Equal(t, cli.CodePermissionDenied, cliErr.Code)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	errFallback := hostKeyChangedCLIError("alice@10.0.0.42:2222", "", "ssh-ed25519", "SHA256:abc")
	cliErr = nil
	require.ErrorAs(t, errFallback, &cliErr)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	errDefaultPort := hostKeyChangedCLIError("alice@10.0.0.42:22", "", "ssh-ed25519", "SHA256:abc")
	cliErr = nil
	require.ErrorAs(t, errDefaultPort, &cliErr)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `ssh-keygen -R 10.0.0.42`)
}

// Regression test for parallel discoverSshGatewaysFull probes racing with the
// Hub's UnbindUserAndCleanup unbound-channel sweep: when a non-gateway probe
// finishes and closes its /ws/channel relay while a sibling gateway probe sits
// between OpenChannel (unbound channel registered) and /ws/channel dial, the
// closing probe must never drop the user's active relay count to zero and sweep
// the sibling's channel.
func TestDiscoverSshGateways_KeepsRelayAnchorAcrossParallelProbes(t *testing.T) {
	gw := newDefaultGateway("gw-real", "Real GW", true, &leapmuxv1.SshHost{
		Id:       "ssh-1",
		WorkerId: "wrk-non-gw-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	})
	nonGw1 := &leapmuxv1.Worker{Id: "wrk-non-gw-1", Online: true}
	nonGw2 := &leapmuxv1.Worker{Id: "wrk-non-gw-2", Online: true}

	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, nonGw1, nonGw2)
	h.sweepUnboundOnLastRelayClose = true

	nonGw1Done := make(chan struct{})
	var nonGw1Once sync.Once
	firstRelayClosed := make(chan struct{})
	var firstCloseOnce sync.Once
	gwOpenRegistered := make(chan struct{})
	var gwOpenOnce sync.Once

	h.onNonGatewaySysInfo = func(workerID string) {
		if workerID == "wrk-non-gw-1" {
			// Ensure gw-real has already registered its unbound channel before
			// non-gw-1 finishes its probe, then allow non-gw-2 to start.
			select {
			case <-gwOpenRegistered:
			case <-time.After(5 * time.Second):
			}
			nonGw1Once.Do(func() { close(nonGw1Done) })
		}
	}
	h.onBeforeGetWorkerHandshake = func(workerID string) {
		if workerID == "wrk-non-gw-2" {
			// Hold non-gw-2 until non-gw-1 finishes so if non-gw-1 closes its
			// relay without an anchor, activeRelays drops to 0 and sweeps gw-real.
			select {
			case <-nonGw1Done:
			case <-time.After(5 * time.Second):
			}
		}
	}
	h.onOpenChannelAfterRegister = func(workerID string) {
		if workerID == "gw-real" {
			gwOpenOnce.Do(func() { close(gwOpenRegistered) })
			// Hold gw-real between OpenChannel and /ws/channel dial until at
			// least one sibling relay closes.
			select {
			case <-firstRelayClosed:
			case <-time.After(5 * time.Second):
			}
		}
	}
	h.onRelayClose = func(_ int) {
		firstCloseOnce.Do(func() { close(firstRelayClosed) })
	}

	c, err := control.NewClient(h.url)
	require.NoError(t, err)

	disc, err := discoverSshGatewaysFull(t.Context(), c, true)
	require.NoError(t, err)
	require.Len(t, disc.Gateways, 1, "gateway probe must survive sibling relay closes")
	assert.Equal(t, "gw-real", disc.Gateways[0].WorkerID)
	require.Len(t, disc.Hosts, 1)
	assert.Equal(t, "ssh-1", disc.Hosts[0].Host.GetId())

	h.mu.Lock()
	swept := h.sweptUnbound
	h.mu.Unlock()
	assert.Equal(t, 0, swept, "parallel probes must keep an active relay anchor so no unbound channel is swept")
}
