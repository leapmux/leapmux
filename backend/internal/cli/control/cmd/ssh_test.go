package cmd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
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
	onEnsure  func(ctx context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error)
	onUpdate  func(ctx context.Context, req *leapmuxv1.UpdateSshHostRequest) (*leapmuxv1.UpdateSshHostResponse, error)
	onConnect func(ctx context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error)
	onDelete  func(ctx context.Context, req *leapmuxv1.DeleteSshHostRequest) (*leapmuxv1.DeleteSshHostResponse, error)

	ensureResp       *leapmuxv1.SshHost
	connectResp      *leapmuxv1.SshHost
	testResp         *leapmuxv1.SshTestResult
	trustInspectResp *leapmuxv1.SshHostKeyResult
	trustWriteResp   *leapmuxv1.SshHostKeyResult
	discoverResp     *leapmuxv1.DiscoverSshConfigHostsResponse

	lastEnsureReq       *leapmuxv1.EnsureSshHostRequest
	lastUpdateReq       *leapmuxv1.UpdateSshHostRequest
	lastConnectReq      *leapmuxv1.ConnectSshHostRequest
	lastDeleteReq       *leapmuxv1.DeleteSshHostRequest
	lastDisconnectReq   *leapmuxv1.DisconnectSshHostRequest
	ensureCalls         int
	updateCalls         int
	connectCalls        int
	disconnectCalls     int
	deleteCalls         int
	testCalls           int
	renameCalls         int
	lastRenameName      string
	lastTrustWrite      bool
	lastTrustExpectedFP string
}

func (gw *fakeGatewayWorker) buildDispatcher() *channel.Dispatcher {
	return gw.buildDispatcherWithSysInfo(nil)
}

func (gw *fakeGatewayWorker) buildDispatcherWithSysInfo(onSysInfo func(ctx context.Context)) *channel.Dispatcher {
	d := channel.NewDispatcher()
	d.Handle(leapmuxv1connect.WorkerSystemServicePingProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			writeProtoResponse(w, &leapmuxv1.PingResponse{})
		})
	d.Handle(leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, channel.Registration{},
		func(ctx context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			gw.mu.Lock()
			info := gw.info
			gw.mu.Unlock()
			if onSysInfo != nil {
				onSysInfo(ctx)
			}
			if info == nil {
				info = &leapmuxv1.GetWorkerSystemInfoResponse{Build: version.BuildInfoProto()}
			}
			writeProtoResponse(w, info)
		})
	d.Handle(leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.RenameWorkerRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			gw.renameCalls++
			gw.lastRenameName = in.GetName()
			if gw.info != nil {
				gw.info.Name = in.GetName()
			}
			gw.mu.Unlock()
			writeProtoResponse(w, &leapmuxv1.RenameWorkerResponse{Name: in.GetName()})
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
	d.Handle(leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, channel.Registration{},
		func(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.UpdateSshHostRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			gw.mu.Lock()
			gw.updateCalls++
			gw.lastUpdateReq = &in
			hook := gw.onUpdate
			var existingHost *leapmuxv1.SshHost
			for _, h := range gw.hosts {
				if h.GetId() == in.GetId() {
					h.Config = proto.CloneOf(in.GetConfig())
					existingHost = proto.CloneOf(h)
					break
				}
			}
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
			if existingHost == nil {
				state := leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED
				if in.GetConnectNow() {
					state = leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED
				}
				existingHost = &leapmuxv1.SshHost{
					Id:     in.GetId(),
					Config: proto.CloneOf(in.GetConfig()),
					Status: &leapmuxv1.SshHostStatus{State: state},
				}
			} else if in.GetConnectNow() {
				existingHost.Status = &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED}
			}
			writeProtoResponse(w, &leapmuxv1.UpdateSshHostResponse{Host: existingHost})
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

	url              string
	ctx              context.Context
	key              *noiseutil.CompositeKeypair
	keys             *leapmuxv1.WorkerPublicKeys
	opens            atomic.Int32
	listWorkersCalls atomic.Int32

	mu             sync.Mutex
	workers        []*leapmuxv1.Worker
	gateways       map[string]*fakeGatewayWorker
	managers       map[string]*channel.Manager
	relays         map[string]*websocket.Conn
	channels       map[string]*channel.Manager
	channelWorkers map[string]string
	tabs           []*leapmuxv1.WorkspaceTab
	workspaces     []*leapmuxv1.Workspace
	extraWorkers   []*leapmuxv1.Worker // non-gateway workers (e.g. connected SSH workers)

	// Optional hooks for synchronizing parallel worker probes in tests.
	onBeforeGetWorkerHandshake func(ctx context.Context, workerID string)
	onSysInfo                  func(ctx context.Context, workerID string)
	onRelayClose               func(workerID string)

	// Registration key & WorkerManagementService hooks/recordings.
	nextKeySeq     int
	mintedKeys     []string
	extendedKeys   []string
	revokedKeys    []string
	deregistered   []string
	onCreateKey    func(ctx context.Context) (*leapmuxv1.CreateRegistrationKeyResponse, error)
	onExtendKey    func(ctx context.Context, req *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error)
	onRevokeKey    func(ctx context.Context, req *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error)
	onGetWorker    func(ctx context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error)
	accountKey     accountKeyHead
	onDeregister   func(ctx context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error)
	deregisterErr  error
	omitDateHeader bool
	hubDateFn      func() time.Time
}

func startSshGatewayHarness(t *testing.T, gateways []*fakeGatewayWorker, extraWorkers ...*leapmuxv1.Worker) *sshGatewayHarness {
	t.Helper()
	isolateCLIEnv(t)

	key, keys := sharedHarnessCompositeKeypair(t)

	h := &sshGatewayHarness{
		ctx:            t.Context(),
		key:            key,
		keys:           keys,
		gateways:       map[string]*fakeGatewayWorker{},
		managers:       map[string]*channel.Manager{},
		relays:         map[string]*websocket.Conn{},
		channels:       map[string]*channel.Manager{},
		channelWorkers: map[string]string{},
		extraWorkers:   extraWorkers,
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
	leapmuxv1connect.RegisterAccountKeyServiceHandler(cs, &h.accountKey)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(cs, h)
	leapmuxv1connect.RegisterSectionServiceHandler(cs, h)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, cs, connecthttp.WithReadMaxBytes(0))
	mux.HandleFunc(contracts.WSRouteChannel, h.relayFrames)
	rootHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		omitDate := h.omitDateHeader
		dateFn := h.hubDateFn
		h.mu.Unlock()
		if omitDate {
			w.Header()["Date"] = nil
		} else if dateFn != nil {
			w.Header().Set("Date", dateFn().UTC().Format(http.TimeFormat))
		}
		mux.ServeHTTP(w, r)
	})
	srv := hubtransporttest.NewServer(t, rootHandler)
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
	m := channel.NewManager(workerID, h.key, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, h.sendToClient, h.trySendToClient, 0, 0)
	if gw, ok := h.gateways[workerID]; ok {
		m.SetDispatcher(gw.buildDispatcherWithSysInfo(func(ctx context.Context) {
			h.mu.Lock()
			fn := h.onSysInfo
			h.mu.Unlock()
			if fn != nil {
				fn(ctx, workerID)
			}
		}))
	} else {
		d := channel.NewDispatcher()
		d.Handle(leapmuxv1connect.WorkerSystemServicePingProcedure, channel.Registration{},
			func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				writeProtoResponse(w, &leapmuxv1.PingResponse{})
			})
		d.Handle(leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, channel.Registration{},
			func(ctx context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				h.mu.Lock()
				fn := h.onSysInfo
				h.mu.Unlock()
				if fn != nil {
					fn(ctx, workerID)
				}
				writeProtoResponse(w, &leapmuxv1.GetWorkerSystemInfoResponse{
					Name:            workerID,
					SshHostsEnabled: false,
					Build:           version.BuildInfoProto(),
				})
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

	var (
		channelID string
		workerID  string
		manager   *channel.Manager
	)
	defer func() {
		if manager != nil {
			manager.HandleClose(channelID)
		}
		h.mu.Lock()
		onClose := h.onRelayClose
		h.mu.Unlock()
		if onClose != nil && workerID != "" {
			onClose(workerID)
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
			manager = h.channels[channelID]
			workerID = h.channelWorkers[channelID]
			h.mu.Unlock()
			if manager == nil {
				return
			}
		}
		manager.HandleMessage(frame)
	}
}

func (h *sshGatewayHarness) GetWorkerHandshakeParams(ctx context.Context, req *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	h.mu.Lock()
	before := h.onBeforeGetWorkerHandshake
	h.mu.Unlock()
	if before != nil {
		before(ctx, req.GetWorkerId())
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
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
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
	h.channelWorkers[channelID] = req.GetWorkerId()
	h.mu.Unlock()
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
	delete(h.channelWorkers, req.GetChannelId())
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
	h.listWorkersCalls.Add(1)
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

func (h *sshGatewayHarness) GetWorkerPublicKeys(_ context.Context, req *leapmuxv1.GetWorkerPublicKeysRequest) (*leapmuxv1.GetWorkerPublicKeysResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.ContainsFunc(h.workers, func(w *leapmuxv1.Worker) bool { return w.GetId() == req.GetWorkerId() }) {
		return nil, connect.NewError(connect.CodeNotFound, "worker not found")
	}
	return &leapmuxv1.GetWorkerPublicKeysResponse{PublicKeys: h.keys}, nil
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

func (h *sshGatewayHarness) LocateTab(_ context.Context, req *leapmuxv1.LocateTabRequest) (*leapmuxv1.LocateTabResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, tab := range h.tabs {
		if tab.GetTab().GetTabId() == req.GetTabId() {
			return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "tab not found")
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

// The Worker of the host knows the title key also. This computer lacks the key, so the command says
// that it stays, after it removed the host.
// The Worker is gone when the gateway refuses the rest, so nothing else would tell the user about the key.
func TestSshRemove_SaysThatTheTitleKeyStaysAlsoWhenTheHostStays(t *testing.T) {
	gw := newDefaultGateway("gw-1", "Gateway 1", true, &leapmuxv1.SshHost{
		Id: "ssh-rm-1", WorkerId: "wrk-rm-1", Config: &leapmuxv1.SshHostConfig{Target: "rm-box"},
	})
	gw.onDelete = func(context.Context, *leapmuxv1.DeleteSshHostRequest) (*leapmuxv1.DeleteSshHostResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, "the remote host does not answer")
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
	h.accountKey.head = &leapmuxv1.AccountKeyHead{CurrentEpoch: 1, KeyFingerprint: "a key of another device", RotationRequired: true}
	out := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url)
	assert.NotEqual(t, cli.ExitOK, out.Code)
	assert.Contains(t, out.Stderr, "the remote host does not answer")
	assert.Contains(t, out.Stderr, "The Worker was removed, but the title key did not change")
}

func TestSshRemove_SaysWhenTheTitleKeyStays(t *testing.T) {
	gw := newDefaultGateway("gw-1", "Gateway 1", true, &leapmuxv1.SshHost{
		Id: "ssh-rm-1", WorkerId: "wrk-rm-1", Config: &leapmuxv1.SshHostConfig{Target: "rm-box"},
	})
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})
	h.accountKey.head = &leapmuxv1.AccountKeyHead{CurrentEpoch: 1, KeyFingerprint: "a key of another device", RotationRequired: true}

	f := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url).requireFailure(t, cli.CodeInternal)
	assert.Equal(t, "The Worker was removed, but the title key did not change, because this computer does not have it.", f.Message)
	assert.Equal(t, []string{"wrk-rm-1"}, h.deregistered)
	require.NotNil(t, gw.lastDeleteReq, "the host is gone")

	gw.lastDeleteReq = nil
	runControl(t, "ssh", "remove", "rm-box", "--keep-worker", "--hub", h.url).ok(t)
	assert.Len(t, h.deregistered, 1, "without a removal, the key stays without a word")
}

// The gateway is the second Worker of the user. It stays, so it alone receives the new key.
func TestSshRemove_ReplacesTheTitleKey(t *testing.T) {
	const removed, stays = "wrk-rm-1", "gw-1"
	gw := newDefaultGateway(stays, "Gateway 1", true, &leapmuxv1.SshHost{
		Id: "ssh-rm-1", WorkerId: removed, Config: &leapmuxv1.SshHostConfig{Target: "rm-box"},
	})
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: removed})
	storeAccountKey(t, h.url, hubChannelUser)
	oldKey := seal.KeyFingerprint(sealtest.Key())
	h.accountKey.head = &leapmuxv1.AccountKeyHead{CurrentEpoch: 1, KeyFingerprint: oldKey}
	h.onDeregister = func(_ context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
		h.mu.Lock()
		h.workers = slices.DeleteFunc(h.workers, func(w *leapmuxv1.Worker) bool { return w.GetId() == req.GetWorkerId() })
		h.mu.Unlock()
		h.accountKey.requireRotation()
		return &leapmuxv1.DeregisterWorkerResponse{}, nil
	}

	out := runControl(t, "ssh", "remove", "rm-box", "--hub", h.url)
	assert.Equal(t, map[string]any{"id": "ssh-rm-1", "removed": true, "deregister_worker": true, "stop_remote_worker": false}, out.Data(t))
	assert.Empty(t, out.Stderr, "a successful replacement prints no notice")
	assert.Equal(t, []string{removed}, h.deregistered)
	require.NotNil(t, gw.lastDeleteReq, "the host is gone")

	require.Len(t, h.accountKey.advances, 1)
	advance := h.accountKey.advances[0]
	assert.False(t, advance.GetStartOver())
	require.Len(t, advance.GetWorkerKeys(), 1, "no envelope for the removed Worker")
	envelope := advance.GetWorkerKeys()[0]
	require.Equal(t, stays, envelope.GetWorkerId())
	fingerprints := func(keyring *leapmuxv1.AccountMetadataKeyring) []string {
		out := make([]string, len(keyring.GetKeys()))
		for i, key := range keyring.GetKeys() {
			out[i] = seal.KeyFingerprint(key)
		}
		return out
	}
	bothKeys := []string{oldKey, advance.GetKeyFingerprint()}
	plaintext, err := seal.OpenHybrid(h.key, stays, seal.PurposeAccountKeyring, envelope.GetSealedKeyring())
	require.NoError(t, err)
	var sealed leapmuxv1.AccountMetadataKeyring
	require.NoError(t, proto.Unmarshal(plaintext, &sealed))
	assert.Equal(t, bothKeys, fingerprints(&sealed))

	// No Worker of this harness returns a key, so the Recovery Key holds the keys of the file.
	recoveryKey := runControl(t, "workspace", "recovery-key", "export", "--hub", h.url).Data(t)["recovery_key"].(string)
	stored, err := seal.ParseRecoveryKey(recoveryKey)
	require.NoError(t, err)
	assert.Equal(t, bothKeys, fingerprints(stored), "the old key still opens the old titles")
}

func TestSshHostKeyTrustAndChangedRefusal(t *testing.T) {
	gw := newDefaultGateway("gw-tofu", "Gateway TOFU", true)
	gw.ensureResp = &leapmuxv1.SshHost{
		Id:     "ssh-2222",
		Config: &leapmuxv1.SshHostConfig{Target: "new-box"},
		Status: &leapmuxv1.SshHostStatus{
			State:     leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
			ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			HostKey: &leapmuxv1.SshHostKeyInfo{
				KeyType:     "ssh-ed25519",
				Fingerprint: "SHA256:pinABC",
			},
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
	assert.True(t, gw.lastConnectReq.GetOptions().GetTrustHostKey())
	assert.Equal(t, "SHA256:pinABC", gw.lastConnectReq.GetOptions().GetExpectedHostKeyFingerprint())

	// Changed host key is refused EVEN with --trust-host-key and ssh trust --yes.
	gw.ensureResp.Status.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:     leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED,
		ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:         "ssh-ed25519",
			Fingerprint:     "SHA256:evilKEY",
			KnownHostsEntry: "[10.0.0.42]:2222",
		},
	}
	changedConnect := runControl(t, "ssh", "connect", "new-box", "--trust-host-key", "--hub", h.url).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, strings.Join(changedConnect.Hints, " "), "ssh-keygen -R")

	changedTrust := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", h.url).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, strings.Join(changedTrust.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	// Unknown host key on `ssh trust --yes` pins exact fingerprint via gateway TrustSshHostKey without calling TestSshHost.
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:     leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:         "ssh-ed25519",
			Fingerprint:     "SHA256:goodKEY",
			KnownHostsEntry: "new-box",
		},
	}
	gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted: true,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:         "ssh-ed25519",
			Fingerprint:     "SHA256:goodKEY",
			KnownHostsEntry: "new-box",
		},
	}
	trustData := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", h.url).Data(t)
	assert.Equal(t, true, trustData["trusted"])
	assert.Equal(t, "SHA256:goodKEY", trustData["fingerprint"])
	assert.True(t, gw.lastTrustWrite)
	assert.Equal(t, "SHA256:goodKEY", gw.lastTrustExpectedFP)
	assert.Zero(t, gw.testCalls, "ssh trust must use TrustSshHostKey, never TestSshHost")

	// Already-trusted host key returns full key metadata from TrustSshHostKey.
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted: false,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:         "ssh-ed25519",
			Fingerprint:     "SHA256:goodKEY",
			KnownHostsEntry: "new-box",
		},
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
	timerTrap := mockClock.Trap().NewTimer(sshRegKeyKeepaliveTimerTag)
	t.Cleanup(timerTrap.Close)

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
	h.hubDateFn = func() time.Time { return mockClock.Now() }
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
		resCh <- cmdResult{out: runControl(t, "ssh", "connect", "slow-upload-box", "--hub", h.url)} //nolint:testifylint // Only a setup command reaches the assertion of runTree.
	}()

	// Wait for the initial keepalive timer and EnsureSshHost entry.
	timerTrap.MustWait(ctx).MustRelease(ctx)
	select {
	case <-ensureEntered:
	case <-ctx.Done():
		t.Fatal("timed out waiting for EnsureSshHost")
	}

	advanceAndWaitNextTimer := func() {
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		timerTrap.MustWait(ctx).MustRelease(ctx)
	}

	// Advance 30s * 6 = 180s (remaining = 120s >= 110s): must NOT extend yet.
	for range 6 {
		advanceAndWaitNextTimer()
	}
	assert.Empty(t, extendedCh, "must not extend while >= 110s remain")

	// Next 30s tick (210s elapsed, remaining = 90s < 110s): triggers first renewal.
	mockClock.Advance(30 * time.Second).MustWait(ctx)
	select {
	case <-extendedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for first ExtendRegistrationKey")
	}
	// Wait until the keeper decodes the response, updates curExpiry, and re-arms
	// the next timer before advancing the mock clock again.
	timerTrap.MustWait(ctx).MustRelease(ctx)

	// Advance 30s * 6 = 180s after renewal (remaining = 120s >= 110s): still no second renewal.
	for range 6 {
		advanceAndWaitNextTimer()
	}
	assert.Empty(t, extendedCh, "must update curExpiry after first renewal")

	// Next 30s tick (remaining = 90s < 110s): triggers second renewal.
	mockClock.Advance(30 * time.Second).MustWait(ctx)
	select {
	case <-extendedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for second ExtendRegistrationKey")
	}
	timerTrap.MustWait(ctx).MustRelease(ctx)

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

		firstFailedCh := make(chan struct{}, 1)
		extendedCh := make(chan time.Time, 2)
		var extendAttempts atomic.Int32

		h := startSshGatewayHarness(t, nil)
		h.hubDateFn = func() time.Time { return mockClock.Now() }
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
		timerTrap := mockClock.Trap().NewTimer(sshRegKeyKeepaliveTimerTag)
		keeper, err := startSshRegKeyKeeper(t.Context(), c, mockClock)
		require.NoError(t, err)
		stopped := false
		t.Cleanup(func() {
			if !stopped {
				keeper.stop(false)
			}
		})
		// Close timerTrap BEFORE keeper.stop runs (t.Cleanup is LIFO) so a
		// failing test never deadlocks keeper.stop on an unreleased trap.
		t.Cleanup(timerTrap.Close)

		timerTrap.MustWait(ctx).MustRelease(ctx)

		// Advance 6 * 30s = 180s (remaining = 120s >= 110s): must not call ExtendRegistrationKey yet.
		for range 6 {
			mockClock.Advance(30 * time.Second).MustWait(ctx)
			timerTrap.MustWait(ctx).MustRelease(ctx)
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
		timerTrap.MustWait(ctx).MustRelease(ctx)

		// Next 30s tick (240s elapsed): must retry instead of stopping the keepalive loop.
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		select {
		case <-extendedCh:
		case <-keeper.done:
			t.Fatal("keepalive goroutine exited on transient CodeFailedPrecondition instead of retrying")
		case <-ctx.Done():
			t.Fatal("timed out waiting for retry ExtendRegistrationKey after CodeFailedPrecondition")
		}
		timerTrap.MustWait(ctx).MustRelease(ctx)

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
		timerTrap := mockClock.Trap().NewTimer(sshRegKeyKeepaliveTimerTag)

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
		t.Cleanup(timerTrap.Close)

		timerTrap.MustWait(ctx).MustRelease(ctx)

		// First tick hits CodeFailedPrecondition immediately because ExpiresAt was omitted.
		mockClock.Advance(30 * time.Second).MustWait(ctx)
		select {
		case <-firstFailedCh:
		case <-ctx.Done():
			t.Fatal("timed out waiting for initial ExtendRegistrationKey attempt")
		}
		timerTrap.MustWait(ctx).MustRelease(ctx)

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
			assert.Empty(t, req.GetOptions().GetRegistrationKey(), "initial call for known worker_id must be keyless")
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
			assert.NotEmpty(t, req.GetOptions().GetRegistrationKey(), "retry must carry freshly minted registration key")
			assert.False(t, req.GetOptions().GetResetStaleRegistration())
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
			assert.Empty(t, req.GetOptions().GetRegistrationKey())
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
			assert.True(t, req.GetOptions().GetResetStaleRegistration(), "stale retry must pass reset_stale_registration=true")
			assert.NotEmpty(t, req.GetOptions().GetRegistrationKey(), "stale retry must mint a fresh registration key")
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

func TestSshGatewaySelectionViaWorkerAndAmbiguity(t *testing.T) {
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
}

func TestDiscoverSshGatewaysKeepsHealthyWorkerAfterSiblingTimesOut(t *testing.T) {
	hung := newDefaultGateway("gw-hung", "Hung GW", false)
	healthy := newDefaultGateway("gw-ok", "Healthy GW", false, &leapmuxv1.SshHost{
		Id:       "ssh-ok-1",
		WorkerId: "wrk-ok-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "fast-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	})
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{hung, healthy})
	client, err := control.NewClient(h.url)
	require.NoError(t, err)

	hungStarted := make(chan struct{})
	healthyStarted := make(chan struct{})
	releaseHealthy := make(chan struct{})
	hungRelayClosed := make(chan struct{})
	h.onSysInfo = func(ctx context.Context, workerID string) {
		if workerID == hung.worker.GetId() {
			close(hungStarted)
			<-ctx.Done()
			return
		}
		close(healthyStarted)
		select {
		case <-releaseHealthy:
		case <-ctx.Done():
		}
	}
	h.onRelayClose = func(workerID string) {
		if workerID == hung.worker.GetId() {
			close(hungRelayClosed)
		}
	}

	clock := testutil.NewQuartzMock(t)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	type discoveryResult struct {
		discovery sshGatewayDiscovery
		err       error
	}
	finished := make(chan discoveryResult, 1)
	go func() {
		discovery, err := discoverSshGatewaysWithOptions(ctx, client, true, 0, workerProbeOptions{
			limit: sshGatewayProbeLimit,
			contextForWorker: func(ctx context.Context, workerID string) (context.Context, context.CancelFunc) {
				if workerID == hung.worker.GetId() {
					return withClockTimeout(ctx, clock, sshGatewayProbeTimeout, "ssh.gateway.probe")
				}
				return context.WithCancel(ctx)
			},
		})
		finished <- discoveryResult{discovery: discovery, err: err}
	}()

	testutil.Receive(t, hungStarted, "the hung Worker to receive its system info request")
	testutil.Receive(t, healthyStarted, "the healthy Worker to receive its system info request")
	clock.Advance(sshGatewayProbeTimeout).MustWait(ctx)
	// Keep the healthy probe in flight until the expired probe closes its relay.
	testutil.Receive(t, hungRelayClosed, "the expired probe to close its relay")
	close(releaseHealthy)

	result := testutil.Receive(t, finished, "gateway discovery to finish")
	require.NoError(t, result.err)
	require.NoError(t, result.discovery.ListErr)
	require.Len(t, result.discovery.Gateways, 1)
	assert.Equal(t, healthy.worker.GetId(), result.discovery.Gateways[0].WorkerID)
	require.Len(t, result.discovery.Hosts, 1)
	assert.Equal(t, "ssh-ok-1", result.discovery.Hosts[0].Host.GetId())
	assert.Equal(t, healthy.worker.GetId(), result.discovery.Hosts[0].Gateway.WorkerID)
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
		State:     leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:     "ssh-ed25519",
			Fingerprint: "SHA256:pinXYZ",
		},
	}
	gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
		ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
		ErrorMessage: "connection refused",
	}
	runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", h.url).requireFailure(t, cli.CodeUnavailable)

	// Explicit TRUSTED response after pinning succeeds without relying on AUTH_FAILED heuristics.
	gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted: true,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:     "ssh-ed25519",
			Fingerprint: "SHA256:pinXYZ",
		},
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

func TestSshConnectNoWaitTrustAndReconnectForcesReconnect(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-conn-1",
		WorkerId: "wrk-conn-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	gw := newDefaultGateway("gw-nowait", "Gateway NoWait", true, saved)
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:     leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:     "ssh-ed25519",
			Fingerprint: "SHA256:pretrust1",
		},
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-conn-1", Online: true})

	// --trust-host-key with --no-wait inspects via TrustSshHostKey, passes expected fingerprint,
	// and preserves the minted registration key on success so async bootstrap can consume it.
	_ = runControl(t, "ssh", "connect", "new-nowait-box", "--trust-host-key", "--no-wait", "--hub", h.url).Data(t)
	require.NotNil(t, gw.lastEnsureReq)
	assert.True(t, gw.lastEnsureReq.GetOptions().GetTrustHostKey())
	assert.Equal(t, "SHA256:pretrust1", gw.lastEnsureReq.GetOptions().GetExpectedHostKeyFingerprint())
	assert.False(t, gw.lastEnsureReq.GetOptions().GetWaitBootstrapped())
	assert.NotEmpty(t, gw.lastEnsureReq.GetOptions().GetRegistrationKey())
	assert.Empty(t, h.revokedKeys, "--no-wait success must not revoke the live registration key")
	assert.Zero(t, gw.testCalls, "preTrustGatewayHostKey must use TrustSshHostKey, never TestSshHost")

	// ssh reconnect uses atomic ForceReconnect on ConnectSshHost instead of DisconnectSshHost + ConnectSshHost.
	gw.disconnectCalls = 0
	gw.connectCalls = 0
	gw.lastConnectReq = nil
	_ = runControl(t, "ssh", "reconnect", "gpu-box", "--hub", h.url).Data(t)
	assert.Equal(t, 0, gw.disconnectCalls)
	assert.Equal(t, 1, gw.connectCalls)
	require.NotNil(t, gw.lastConnectReq)
	assert.True(t, gw.lastConnectReq.GetForceReconnect())
}

func TestSshReconnect_StaleDisconnectedStateStillForcesReconnect(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-stale-1",
		WorkerId: "wrk-stale-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "stale-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
	}
	gw := newDefaultGateway("gw-stale-reconn", "Stale Reconn GW", true, saved)
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-stale-1", Online: true})

	_ = runControl(t, "ssh", "reconnect", "stale-box", "--hub", h.url).Data(t)
	assert.Equal(t, 0, gw.disconnectCalls)
	assert.Equal(t, 1, gw.connectCalls)
	require.NotNil(t, gw.lastConnectReq)
	assert.True(t, gw.lastConnectReq.GetForceReconnect(), "reconnect must set ForceReconnect even when ListSshHosts reported DISCONNECTED")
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
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `-f`)
}

func TestHostKeyUnknownCLIError_OnlySuggestsTrustFlagWhenCommandDeclaresIt(t *testing.T) {
	t.Parallel()

	root := NewCommand()
	sshConnectCmd, _, err := root.Find([]string{"ssh", "connect"})
	require.NoError(t, err)
	fileListCmd, _, err := root.Find([]string{"file", "list"})
	require.NoError(t, err)

	errWithFlag := hostKeyUnknownCLIError(&cli.Invocation{Command: sshConnectCmd}, "gpu-box", "ssh-ed25519", "SHA256:abc")
	var cliErr *cli.Error
	require.ErrorAs(t, errWithFlag, &cliErr)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), "--trust-host-key")

	errWithoutFlag := hostKeyUnknownCLIError(&cli.Invocation{Command: fileListCmd}, "gpu-box", "ssh-ed25519", "SHA256:abc")
	cliErr = nil
	require.ErrorAs(t, errWithoutFlag, &cliErr)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `leapmux ssh trust gpu-box`)
	assert.NotContains(t, strings.Join(cliErr.Hints, " "), "--trust-host-key")
}

// startParallelProbeHarness builds a 4-worker Hub harness (1 online gateway,
// 2 online non-gateways, 1 offline worker) with deterministic barriers that
// verify two properties of probeOnlineWorkers:
//  1. Sibling probes run concurrently (gw-real and wrk-non-gw-2 meet inside
//     GetWorkerSystemInfo before either returns).
//  2. The first probe closes its relay immediately on completion instead of
//     holding an extra anchor relay open until the full probe batch ends.
func startParallelProbeHarness(t *testing.T) (*sshGatewayHarness, *control.HubClient) {
	t.Helper()

	gw := newDefaultGateway("gw-real", "Real GW", true, &leapmuxv1.SshHost{
		Id:       "ssh-1",
		WorkerId: "wrk-non-gw-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	})
	nonGw1 := &leapmuxv1.Worker{Id: "wrk-non-gw-1", Online: true}
	nonGw2 := &leapmuxv1.Worker{Id: "wrk-non-gw-2", Online: true}
	offline := &leapmuxv1.Worker{Id: "wrk-offline", Online: false}

	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, nonGw1, nonGw2, offline)

	nonGw1Started := make(chan struct{})
	var nonGw1StartOnce sync.Once
	nonGw1RelayClosed := make(chan struct{})
	var nonGw1CloseOnce sync.Once
	bothSiblingsInFlight := make(chan struct{})
	var siblingsInFlight atomic.Int32

	// Hold gw-real and wrk-non-gw-2 until wrk-non-gw-1 has opened its channel
	// and entered GetWorkerSystemInfo, so wrk-non-gw-1 is guaranteed to be the
	// first channel opened.
	h.onBeforeGetWorkerHandshake = func(ctx context.Context, workerID string) {
		if workerID == "gw-real" || workerID == "wrk-non-gw-2" {
			select {
			case <-nonGw1Started:
			case <-ctx.Done():
			}
		}
	}
	h.onSysInfo = func(ctx context.Context, workerID string) {
		if workerID == "wrk-non-gw-1" {
			nonGw1StartOnce.Do(func() { close(nonGw1Started) })
			return
		}
		if workerID == "gw-real" || workerID == "wrk-non-gw-2" {
			if siblingsInFlight.Add(1) == 2 {
				close(bothSiblingsInFlight)
			}
			select {
			case <-bothSiblingsInFlight:
			case <-ctx.Done():
				return
			}
			// Wait for wrk-non-gw-1's relay to close while sibling probes are
			// still active; holding an anchor relay would block here until
			// timeout.
			select {
			case <-nonGw1RelayClosed:
			case <-ctx.Done():
			}
		}
	}
	h.onRelayClose = func(workerID string) {
		if workerID == "wrk-non-gw-1" {
			nonGw1CloseOnce.Do(func() { close(nonGw1RelayClosed) })
		}
	}

	c, err := control.NewClient(h.url)
	require.NoError(t, err)
	return h, c
}

func TestDiscoverSshGateways_ProbesOnlineWorkersInParallel(t *testing.T) {
	h, c := startParallelProbeHarness(t)

	disc, err := discoverSshGatewaysFull(t.Context(), c, true)
	require.NoError(t, err)
	require.Len(t, disc.Gateways, 1)
	assert.Equal(t, "gw-real", disc.Gateways[0].WorkerID)
	require.Len(t, disc.Hosts, 1)
	assert.Equal(t, "ssh-1", disc.Hosts[0].Host.GetId())
	assert.Equal(t, int32(3), h.opens.Load(), "must dial each online worker once and skip offline workers")
}

func TestSshConnect_UpdatesExistingGatewayHostOnFlagChange(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-existing-1",
		WorkerId: "wrk-existing-1",
		Config: &leapmuxv1.SshHostConfig{
			Target:        "gpu-box",
			DisplayName:   "GPU Box",
			User:          "alice",
			Port:          22,
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		},
		Status: &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
	}
	gw := newDefaultGateway("gw-upd", "Update GW", true, saved)
	gw.onUpdate = func(_ context.Context, req *leapmuxv1.UpdateSshHostRequest) (*leapmuxv1.UpdateSshHostResponse, error) {
		gw.mu.Lock()
		cfg := proto.CloneOf(gw.hosts[0].GetConfig())
		gw.mu.Unlock()
		return &leapmuxv1.UpdateSshHostResponse{
			Host: &leapmuxv1.SshHost{
				Id:       req.GetId(),
				WorkerId: "wrk-existing-1",
				Config:   cfg,
				Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
			},
		}, nil
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-existing-1", Online: true})

	// 1. Display-only flag changes (--name, --auto-connect) must call a single
	// atomic UpdateSshHost(ConnectNow=true) without minting an unnecessary key
	// or issuing a separate ConnectSshHost RPC.
	data0 := runControl(t, "ssh", "connect", "gpu-box",
		"--name", "GPU Display Only",
		"--auto-connect",
		"--hub", h.url,
	).Data(t)
	assert.Equal(t, "ssh-existing-1", data0["id"])
	assert.Equal(t, "GPU Display Only", data0["name"])
	assert.Equal(t, true, data0["auto_connect"])

	gw.mu.Lock()
	assert.Equal(t, 1, gw.updateCalls, "display-only update on existing host must call UpdateSshHost atomically")
	assert.Zero(t, gw.ensureCalls, "updated existing host must not call EnsureSshHost")
	assert.Zero(t, gw.connectCalls, "atomic UpdateSshHost(ConnectNow=true) must not issue a separate ConnectSshHost RPC")
	require.NotNil(t, gw.lastUpdateReq)
	assert.True(t, gw.lastUpdateReq.GetConnectNow())
	assert.True(t, gw.lastUpdateReq.GetOptions().GetWaitBootstrapped())
	assert.Empty(t, gw.lastUpdateReq.GetOptions().GetRegistrationKey(), "display-only update on known online worker must not mint a registration key")
	gw.mu.Unlock()

	// 2. Connection flag changes (--proxy-jump, --forward-agent) must call
	// UpdateSshHost(ConnectNow=true) with a proactively minted registration key
	// and zero separate ConnectSshHost RPC.
	data := runControl(t, "ssh", "connect", "gpu-box",
		"--name", "GPU Updated",
		"--proxy-jump", "bastion",
		"--auto-connect",
		"--forward-agent",
		"--hub", h.url,
	).Data(t)
	assert.Equal(t, "ssh-existing-1", data["id"])
	assert.Equal(t, "GPU Updated", data["name"])
	assert.Equal(t, true, data["auto_connect"])
	assert.Equal(t, true, data["forward_agent"])

	gw.mu.Lock()
	assert.Equal(t, 2, gw.updateCalls, "updated connection flags on existing host must call UpdateSshHost")
	assert.Zero(t, gw.ensureCalls, "updated existing host must not call EnsureSshHost")
	assert.Zero(t, gw.connectCalls, "atomic UpdateSshHost(ConnectNow=true) must not issue a separate ConnectSshHost RPC")
	require.NotNil(t, gw.lastUpdateReq)
	assert.Equal(t, "ssh-existing-1", gw.lastUpdateReq.GetId())
	assert.True(t, gw.lastUpdateReq.GetConnectNow())
	assert.True(t, gw.lastUpdateReq.GetOptions().GetWaitBootstrapped())
	assert.NotEmpty(t, gw.lastUpdateReq.GetOptions().GetRegistrationKey(), "connection-field change must proactively mint a registration key")
	assert.Equal(t, "GPU Updated", gw.lastUpdateReq.GetConfig().GetDisplayName())
	assert.Equal(t, "bastion", gw.lastUpdateReq.GetConfig().GetProxyJump())
	assert.True(t, gw.lastUpdateReq.GetConfig().GetAutoConnect())
	assert.True(t, gw.lastUpdateReq.GetConfig().GetForwardAgent())
	gw.mu.Unlock()

	// 3. Target-changing flags (--user, --port) must update and connect the existing
	// host in place atomically via UpdateSshHost(ConnectNow=true).
	data2 := runControl(t, "ssh", "connect", "GPU Updated", "--user", "bob", "--port", "2222", "--hub", h.url).Data(t)
	assert.Equal(t, "ssh-existing-1", data2["id"])
	assert.Equal(t, "bob@gpu-box:2222", data2["target"])

	gw.mu.Lock()
	assert.Equal(t, 3, gw.updateCalls, "updated --user/--port on existing host must call UpdateSshHost")
	assert.Zero(t, gw.ensureCalls, "updated --user/--port must not call EnsureSshHost")
	assert.Zero(t, gw.connectCalls, "atomic UpdateSshHost(ConnectNow=true) must not issue a separate ConnectSshHost RPC")
	assert.True(t, gw.lastUpdateReq.GetConnectNow())
	assert.Equal(t, "bob", gw.lastUpdateReq.GetConfig().GetUser())
	assert.Equal(t, int32(2222), gw.lastUpdateReq.GetConfig().GetPort())
	gw.mu.Unlock()

	// 4. Async --no-wait --trust-host-key on updated existing host passes
	// TrustHostKey + ExpectedHostKeyFingerprint directly in UpdateSshHostRequest.Options.
	gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State: leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		HostKey: &leapmuxv1.SshHostKeyInfo{
			KeyType:     "ssh-ed25519",
			Fingerprint: "SHA256:pretrusted-update-fp",
		},
	}
	_ = runControl(t, "ssh", "connect", "GPU Updated", "--port", "2223", "--no-wait", "--trust-host-key", "--hub", h.url).Data(t)
	gw.mu.Lock()
	assert.Equal(t, 4, gw.updateCalls)
	assert.Zero(t, gw.connectCalls)
	assert.True(t, gw.lastUpdateReq.GetConnectNow())
	assert.False(t, gw.lastUpdateReq.GetOptions().GetWaitBootstrapped())
	assert.True(t, gw.lastUpdateReq.GetOptions().GetTrustHostKey())
	assert.Equal(t, "SHA256:pretrusted-update-fp", gw.lastUpdateReq.GetOptions().GetExpectedHostKeyFingerprint())
	gw.mu.Unlock()
}

func TestSshTrustLocal_NonHostKeyErrorFailsWithoutRedundantProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script runs on Unix")
	}

	binDir := t.TempDir()
	callLog := filepath.Join(t.TempDir(), "ssh-calls.log")
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"  if [ \"$arg\" = \"-G\" ]; then\n" +
		"    printf 'hostname unreachable.example\\nport 22\\n'\n" +
		"    exit 0\n" +
		"  fi\n" +
		"done\n" +
		"echo \"$*\" >> " + strconv.Quote(callLog) + "\n" +
		"echo 'ssh: connect to host unreachable.example port 22: Connection refused' >&2\n" +
		"exit 255\n"
	testutil.WriteExecutable(t, filepath.Join(binDir, "ssh"), script)

	h := startSshGatewayHarness(t, nil)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	f := runControl(t, "ssh", "trust", "unreachable.example", "--yes", "--hub", h.url).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, strings.ToLower(f.Message), "refused")

	logBytes, err := os.ReadFile(callLog)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
	assert.Len(t, lines, 1, "non-host-key failure must not trigger a redundant ProbeHostKey SSH connection; calls=%v", lines)
}

func TestSshRegKeyKeeper_NormalizesHubClockSkew(t *testing.T) {
	for _, tc := range []struct {
		name           string
		hubOffset      time.Duration
		sendDateHeader bool
	}{
		{name: "with Hub Date header when client clock lags 5m behind Hub", hubOffset: 5 * time.Minute, sendDateHeader: true},
		{name: "without Hub Date header when client clock lags 5m behind Hub", hubOffset: 5 * time.Minute, sendDateHeader: false},
		{name: "with Hub Date header when client clock leads 5m ahead of Hub", hubOffset: -5 * time.Minute, sendDateHeader: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockClock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)

			extendedCh := make(chan struct{}, 4)
			h := startSshGatewayHarness(t, nil)
			h.omitDateHeader = !tc.sendDateHeader
			if tc.sendDateHeader {
				h.hubDateFn = func() time.Time { return mockClock.Now().Add(tc.hubOffset) }
			}
			h.onCreateKey = func(_ context.Context) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
				hubNow := mockClock.Now().Add(tc.hubOffset)
				return &leapmuxv1.CreateRegistrationKeyResponse{
					RegistrationKey: "lmx_reg_skew_norm",
					ExpiresAt:       timestamppb.New(hubNow.Add(5 * time.Minute)),
				}, nil
			}
			h.onExtendKey = func(_ context.Context, _ *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
				hubNow := mockClock.Now().Add(tc.hubOffset)
				extendedCh <- struct{}{}
				return &leapmuxv1.ExtendRegistrationKeyResponse{
					ExpiresAt: timestamppb.New(hubNow.Add(5 * time.Minute)),
				}, nil
			}

			c, err := control.NewClient(h.url)
			require.NoError(t, err)
			timerTrap := mockClock.Trap().NewTimer(sshRegKeyKeepaliveTimerTag)
			keeper, err := startSshRegKeyKeeper(t.Context(), c, mockClock)
			require.NoError(t, err)
			t.Cleanup(func() { keeper.stop(false) })
			t.Cleanup(timerTrap.Close)

			timerTrap.MustWait(ctx).MustRelease(ctx)

			// Advance 6 * 30s = 180s (Hub remaining = 120s >= 110s): must not extend yet.
			for range 6 {
				mockClock.Advance(30 * time.Second).MustWait(ctx)
				timerTrap.MustWait(ctx).MustRelease(ctx)
			}
			assert.Empty(t, extendedCh, "must not extend while >= 110s remain on Hub")

			// 7th tick (210s elapsed, Hub remaining = 90s < 110s): MUST renew before Hub 5m expiry.
			mockClock.Advance(30 * time.Second).MustWait(ctx)
			select {
			case <-extendedCh:
			case <-ctx.Done():
				t.Fatal("expected ExtendRegistrationKey at 210s despite clock skew")
			}
			timerTrap.MustWait(ctx).MustRelease(ctx)
		})
	}
}

func TestSshBridge_RejectsLocalIPCHubSocket(t *testing.T) {
	isolateCLIEnv(t)
	localHub := "unix:" + filepath.Join(t.TempDir(), "solo.sock")
	f := runControl(t, "ssh", "bridge", "gpu-box", "--hub", localHub).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "local-IPC Hub")
}

func TestSshGatewayFlows_ReuseSingleE2EEChannel(t *testing.T) {
	t.Run("ssh list --via-worker shares one channel for GetWorkerSystemInfo and ListSshHosts", func(t *testing.T) {
		gw := newDefaultGateway("gw-via-1", "Via GW", true, &leapmuxv1.SshHost{
			Id:       "ssh-via-1",
			WorkerId: "wrk-via-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		})
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})

		_ = runControl(t, "ssh", "list", "--via-worker", "gw-via-1", "--hub", h.url).Data(t)
		assert.Equal(t, int32(1), h.opens.Load(), "--via-worker ssh list must share one E2EE channel")
	})

	t.Run("ssh reconnect sends ForceReconnect on ConnectSshHost without DisconnectSshHost", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-reconn-1",
			WorkerId: "wrk-reconn-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		}
		gw := newDefaultGateway("gw-reconn-1", "Reconn GW", true, saved)
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-reconn-1", Online: true})

		_ = runControl(t, "ssh", "reconnect", "gpu-box", "--via-worker", "gw-reconn-1", "--hub", h.url).Data(t)
		assert.Equal(t, 0, gw.disconnectCalls)
		assert.Equal(t, 1, gw.connectCalls)
		require.NotNil(t, gw.lastConnectReq)
		assert.True(t, gw.lastConnectReq.GetForceReconnect())
		// 1 channel for listManagedSshHosts(--via-worker) + 1 channel for ConnectSshHost = 2 total.
		assert.Equal(t, int32(2), h.opens.Load(), "ssh reconnect must open one channel to list and one channel to connect")
	})

	t.Run("ssh update sends ForceReconnect, RestartWorker, and RefreshBinary on ConnectSshHost", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-upd-1",
			WorkerId: "wrk-upd-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		}
		gw := newDefaultGateway("gw-upd-1", "Upd GW", true, saved)
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-upd-1", Online: true})

		_ = runControl(t, "ssh", "update", "gpu-box", "--via-worker", "gw-upd-1", "--hub", h.url).Data(t)
		assert.Equal(t, 1, gw.connectCalls)
		require.NotNil(t, gw.lastConnectReq)
		assert.True(t, gw.lastConnectReq.GetForceReconnect())
		assert.True(t, gw.lastConnectReq.GetRestartWorker())
		assert.True(t, gw.lastConnectReq.GetRefreshBinary())

		_ = runControl(t, "ssh", "update", "gpu-box", "--restart-only", "--via-worker", "gw-upd-1", "--hub", h.url).Data(t)
		assert.Equal(t, 2, gw.connectCalls)
		assert.True(t, gw.lastConnectReq.GetForceReconnect())
		assert.True(t, gw.lastConnectReq.GetRestartWorker())
		assert.False(t, gw.lastConnectReq.GetRefreshBinary())

		f := runControl(t, "ssh", "update", "gpu-box", "--worker-binary", "/tmp/bin", "--via-worker", "gw-upd-1", "--hub", h.url).Failure(t)
		assert.Equal(t, cli.CodeUsage, f.Code)

		// Reject --restart-only combined with --worker-binary even before gateway/local dispatch.
		fBoth := runControl(t, "ssh", "update", "gpu-box", "--restart-only", "--worker-binary", "/tmp/bin", "--hub", h.url).Failure(t)
		assert.Equal(t, cli.CodeUsage, fBoth.Code)
		assert.Contains(t, fBoth.Message, "--restart-only")
	})

	t.Run("ssh reconnect retry after REGISTRATION_REQUIRED omits ForceReconnect to allow parked-session handoff", func(t *testing.T) {
		saved := &leapmuxv1.SshHost{
			Id:       "ssh-reconn-reg",
			WorkerId: "wrk-reconn-reg",
			Config:   &leapmuxv1.SshHostConfig{Target: "reconn-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		}
		gw := newDefaultGateway("gw-reconn-reg", "Reconn Reg GW", true, saved)
		var reqs []*leapmuxv1.ConnectSshHostRequest
		gw.onConnect = func(_ context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error) {
			reqs = append(reqs, req)
			if len(reqs) == 1 {
				return &leapmuxv1.ConnectSshHostResponse{
					Host: &leapmuxv1.SshHost{
						Id:     saved.Id,
						Config: saved.Config,
						Status: &leapmuxv1.SshHostStatus{
							State:     leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
							ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED,
						},
					},
				}, nil
			}
			return &leapmuxv1.ConnectSshHostResponse{
				Host: &leapmuxv1.SshHost{
					Id:       saved.Id,
					WorkerId: saved.WorkerId,
					Config:   saved.Config,
					Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
				},
			}, nil
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "wrk-reconn-reg", Online: true})

		_ = runControl(t, "ssh", "reconnect", "reconn-box", "--via-worker", "gw-reconn-reg", "--hub", h.url).Data(t)
		require.Len(t, reqs, 2)
		assert.True(t, reqs[0].GetForceReconnect(), "initial reconnect must request ForceReconnect")
		assert.False(t, reqs[1].GetForceReconnect(), "REGISTRATION_REQUIRED retry must omit ForceReconnect so parked awaitingReg session hands off")
		assert.NotEmpty(t, reqs[1].GetOptions().GetRegistrationKey())
	})

	t.Run("ssh trust --yes shares one channel across inspect and trust write", func(t *testing.T) {
		gw := newDefaultGateway("gw-trust-reuse", "Trust Reuse GW", true)
		gw.trustInspectResp = &leapmuxv1.SshHostKeyResult{
			State:     leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
			ErrorCode: leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			HostKey: &leapmuxv1.SshHostKeyInfo{
				KeyType:     "ssh-ed25519",
				Fingerprint: "SHA256:reuseFP",
			},
		}
		gw.trustWriteResp = &leapmuxv1.SshHostKeyResult{
			State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
			NewlyTrusted: true,
			HostKey: &leapmuxv1.SshHostKeyInfo{
				KeyType:     "ssh-ed25519",
				Fingerprint: "SHA256:reuseFP",
			},
		}
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})

		data := runControl(t, "ssh", "trust", "new-box", "--yes", "--via-worker", "gw-trust-reuse", "--hub", h.url).Data(t)
		assert.Equal(t, true, data["trusted"])
		// 1 channel for resolveGatewayForTarget(--via-worker) + 1 shared channel for inspect + trust = 2 total.
		assert.Equal(t, int32(2), h.opens.Load(), "ssh trust must reuse one E2EE channel across inspect and trust RPCs")
	})
}

func TestListManagedSshHosts_ZeroGatewaySkipsDuplicateListWorkers(t *testing.T) {
	h := startSshGatewayHarness(t, nil, &leapmuxv1.Worker{Id: "wrk-dist-1", Online: true})
	st, err := control.DefaultLocalSshHostStore()
	require.NoError(t, err)
	saved, err := st.Upsert(h.url, hubChannelUser, &leapmuxv1.SshHostConfig{Target: "dist-box"})
	require.NoError(t, err)
	require.NoError(t, st.SetWorkerID(h.url, hubChannelUser, saved.GetId(), "wrk-dist-1"))

	data := runControl(t, "ssh", "list", "--hub", h.url).Data(t)
	hosts := data["hosts"].([]any)
	require.Len(t, hosts, 1)
	assert.Equal(t, "connected", hosts[0].(map[string]any)["state"])
	assert.Equal(t, int32(1), h.listWorkersCalls.Load(), "zero-gateway ssh list must not paginate ListWorkers twice")
}

func TestCompleteSshTargets_LimitsProbesAndPrioritizesAutoRegistered(t *testing.T) {
	gwAuto := newDefaultGateway("gw-z-auto", "Auto GW", true, &leapmuxv1.SshHost{
		Id:       "ssh-auto-1",
		WorkerId: "wrk-auto-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "auto-box", DisplayName: "Auto Box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	})
	extras := make([]*leapmuxv1.Worker, 0, 10)
	for i := range 10 {
		extras = append(extras, &leapmuxv1.Worker{
			Id:     fmt.Sprintf("wrk-a-%02d", i),
			Online: true,
		})
	}
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gwAuto}, extras...)

	root := NewCommand()
	cmd, _, err := root.Find([]string{"ssh", "get"})
	require.NoError(t, err)
	require.NoError(t, root.PersistentFlags().Set("hub", h.url))

	const slowWorkerID = "wrk-a-00"
	var probedMu sync.Mutex
	var probedWorkerIDs []string
	slowProbeStarted := make(chan struct{})
	h.mu.Lock()
	h.onBeforeGetWorkerHandshake = func(_ context.Context, workerID string) {
		probedMu.Lock()
		probedWorkerIDs = append(probedWorkerIDs, workerID)
		probedMu.Unlock()
	}
	h.onSysInfo = func(ctx context.Context, workerID string) {
		if workerID == slowWorkerID {
			close(slowProbeStarted)
			<-ctx.Done()
		}
	}
	h.mu.Unlock()

	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	candidates := make(chan []string, 1)
	go func() {
		result, _ := completeSshTargetsWithin(ctx, cmd, "", false, func(ctx context.Context, workerID string) (context.Context, context.CancelFunc) {
			if workerID == slowWorkerID {
				return withClockTimeout(ctx, clock, sshCompletionProbeTimeout, "ssh.completion.probe")
			}
			return context.WithCancel(ctx)
		})
		candidates <- result
	}()

	testutil.Receive(t, slowProbeStarted, "the slow Worker to receive its system info request")
	clock.Advance(sshCompletionProbeTimeout).MustWait(ctx)
	assert.ElementsMatch(t, []string{"Auto Box\tauto-box (connected)", "auto-box\tconnected"},
		testutil.Receive(t, candidates, "SSH completion candidates"))
	probedMu.Lock()
	defer probedMu.Unlock()
	assert.ElementsMatch(t, []string{gwAuto.worker.GetId(), slowWorkerID, "wrk-a-01", "wrk-a-02"}, probedWorkerIDs)
	assert.Equal(t, int32(4), h.opens.Load())
}

func TestCanPromptSshInteractive_HonorsFormatStdinAndNoPrompt(t *testing.T) {
	t.Run("rejects non-text output format", func(t *testing.T) {
		inv := &cli.Invocation{
			Printer: &cli.Printer{Format: cli.FormatJSON},
			Stdin:   strings.NewReader("y\n"),
		}
		assert.False(t, canPromptSshInteractive(inv))
	})

	t.Run("rejects non-file stdin", func(t *testing.T) {
		inv := &cli.Invocation{
			Printer: &cli.Printer{Format: cli.FormatText},
			Stdin:   strings.NewReader("y\n"),
		}
		assert.False(t, canPromptSshInteractive(inv))
	})

	t.Run("rejects when LEAPMUX_CONTROL_NO_PROMPT is set", func(t *testing.T) {
		t.Setenv("LEAPMUX_CONTROL_NO_PROMPT", "1")
		r, w, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = r.Close()
			_ = w.Close()
		})
		inv := &cli.Invocation{
			Printer: &cli.Printer{Format: cli.FormatText},
			Stdin:   r,
		}
		assert.False(t, canPromptSshInteractive(inv))
		assert.False(t, control.PromptsAllowedFor(r))
	})
}
