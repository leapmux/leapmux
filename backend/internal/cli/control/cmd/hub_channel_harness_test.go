package cmd

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/sections"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

// hubChannelUser is the identity that the fake hub authenticates a channel as.
// The seeded credential records the same user, because tunnel.OpenChannel
// refuses a channel when the two disagree.
const hubChannelUser = "u-hub"

// hubChannelHarness runs the hub transport of a `leapmux control` command in
// this process. The hub answers its Connect RPCs from a recordingHub and relays
// the /ws/channel frames to a real channel.Manager, which stands in for the
// worker, so the CLI opens a real tunnel.Channel over a real Noise handshake.
//
// startSpawnIPC covers the local-IPC transport, which has no channel. A command
// that shares a channel across its calls needs this harness: only a real
// tunnel.Channel fails a call after Close, and only a real one ends with its
// lifetime context.
type hubChannelHarness struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler
	leapmuxv1connect.UnimplementedWorkspaceServiceHandler
	leapmuxv1connect.UnimplementedLayoutServiceHandler
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler
	leapmuxv1connect.UnimplementedSectionServiceHandler

	url string

	hub *recordingHub
	// titles is the Worker's side of the workspace titles. It starts with the ones of hub.
	titles     *fakeTitles
	key        *noiseutil.CompositeKeypair
	keys       *leapmuxv1.WorkerPublicKeys
	dispatcher *channel.Dispatcher
	// perWorker answers the calls to one Worker in place of dispatcher.
	perWorker map[string]controlipc.LocalDispatcher
	// offline has the Workers to which the Hub opens no channel.
	offline map[string]bool
	// ctx ends with the test, and it ends every relay goroutine.
	ctx              context.Context
	opens            atomic.Int32
	relayFromWorkerA atomic.Bool
	// granted is the grant of the credential. The hub and the worker refuse every call that it does
	// not reach, as the real ones do. startHubChannelHarness sets the grant of the control CLI,
	// which limits nothing.
	granted authscope.ScopeSet

	// onDeregister answers DeregisterWorker.
	onDeregister func(*leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error)
	// onOpenChannel runs at the start of OpenChannel when set.
	onOpenChannel func(context.Context) error

	mu sync.Mutex
	// relays maps a channel id to the socket that carries its frames. The hub
	// learns the socket from the first frame that the client sends on it.
	relays   map[string]*websocket.Conn
	workers  map[string]*channel.Manager
	channels map[string]*channel.Manager
	// opened holds the Worker of each channel, in the order of the opens.
	opened []string
	// dials holds the target of each tunnel connection that a client asked the
	// worker for, in order.
	dials []harnessTunnelDial
}

// harnessTunnelDial is the target of one OpenTunnelConn request.
type harnessTunnelDial struct {
	Addr string
	Port uint32
}

// harnessTunnelRefusal is the message of the refusal with which the worker of
// the harness answers each OpenTunnelConn request. That worker dials no
// target.
const harnessTunnelRefusal = "the worker of the harness dials no target"

// startHubChannelHarness starts the hub and the worker, seeds the credential
// that a command needs to reach them, and clears every LEAPMUX_CONTROL_* value
// that would select the local-IPC transport. A test passes the returned url as
// --hub. disp answers the worker calls of harnessWorkerProcedures. The harness
// answers each tunnel dial itself (see refuseTunnelDial).
func startHubChannelHarness(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher) *hubChannelHarness {
	t.Helper()
	return startHubChannelHarnessWithMode(t, hub, disp, false)
}

func startLocalHubChannelHarness(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher) *hubChannelHarness {
	t.Helper()
	return startHubChannelHarnessWithMode(t, hub, disp, true)
}

var (
	sharedHarnessKeyOnce sync.Once
	sharedHarnessKey     *noiseutil.CompositeKeypair
	sharedHarnessKeys    *leapmuxv1.WorkerPublicKeys
	sharedHarnessKeyErr  error
)

// sharedHarnessCompositeKeypair returns a process-wide read-only composite
// keypair so harness-based tests do not repeat PQ key generation on every case.
func sharedHarnessCompositeKeypair(t *testing.T) (*noiseutil.CompositeKeypair, *leapmuxv1.WorkerPublicKeys) {
	t.Helper()
	sharedHarnessKeyOnce.Do(func() {
		sharedHarnessKey, sharedHarnessKeyErr = noiseutil.GenerateCompositeKeypair()
		if sharedHarnessKeyErr == nil {
			sharedHarnessKeys, sharedHarnessKeyErr = workerkeys.Of(sharedHarnessKey)
		}
	})
	require.NoError(t, sharedHarnessKeyErr)
	return sharedHarnessKey, sharedHarnessKeys
}

func startHubChannelHarnessWithMode(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher, localSocket bool, discovered ...func(http.Handler) string) *hubChannelHarness {
	t.Helper()
	clearRemoteEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "")
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())

	key, keys := sharedHarnessCompositeKeypair(t)

	h := &hubChannelHarness{
		hub: hub, titles: newFakeTitles(hub.workerTitles()), key: key, keys: keys, dispatcher: harnessDispatcher(disp), ctx: t.Context(), granted: authscope.UnscopedGrant(),
		relays: map[string]*websocket.Conn{}, workers: map[string]*channel.Manager{}, channels: map[string]*channel.Manager{},
	}
	h.dispatcher.Handle(leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure, channel.Registration{}, h.refuseTunnelDial)
	for _, procedure := range titleProcedures {
		h.dispatcher.Handle(procedure, channel.Registration{}, granted(procedure, h.titles.DispatchWith))
	}
	t.Cleanup(h.closeWorkers)

	connectServer := connect.NewServer(h.refuseUngranted)
	leapmuxv1connect.RegisterChannelServiceHandler(connectServer, h)
	if hub.account != nil {
		leapmuxv1connect.RegisterWorkspaceServiceHandler(connectServer, service.NewWorkspaceService(hub.account, nil))
		leapmuxv1connect.RegisterSectionServiceHandler(connectServer, service.NewSectionService(hub.account))
	} else {
		leapmuxv1connect.RegisterWorkspaceServiceHandler(connectServer, h)
		leapmuxv1connect.RegisterSectionServiceHandler(connectServer, h)
	}
	leapmuxv1connect.RegisterLayoutServiceHandler(connectServer, h)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(connectServer, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	mux.HandleFunc(contracts.WSRouteChannel, h.relayFrames)
	if len(discovered) > 0 {
		h.url = discovered[0](mux)
		return h
	}
	if localSocket {
		h.url = hubtransporttest.NewSocketServer(t, "local-hub-ch", mux)
	} else {
		h.url = hubtransporttest.NewServer(t, mux).URL
	}

	require.NoError(t, control.SaveCredentials(h.url, control.CredentialFile{
		HubURL: h.url, AccessToken: "lmx_test_secret", UserID: hubChannelUser,
	}))
	return h
}

// harnessWorkerProcedures lists the worker calls that the harness forwards to
// the test's dispatcher. channel.Dispatcher matches a method exactly and has no
// catch-all, so a new procedure under test goes here.
var harnessWorkerProcedures = []string{
	leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure,
	leapmuxv1connect.WorkerDevelopmentServiceCompareWorktreesProcedure,
	leapmuxv1connect.WorkerDevelopmentServiceUploadFilesProcedure,
	leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure,
	leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure,
	leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure,
	leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure,
	leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure,
	leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure,
	leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure,
	leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure,
	leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure,
	leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure,
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure,
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure,
	leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure,
	leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure,
	leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure,
	leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure,
	leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
	leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure,
	leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
	leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure,
	leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure,
	leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure,
	leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure,
	leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure,
	leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
	leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure,
	leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure,
	leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure,
	leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure,
	leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
	leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure,
	leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure,
	leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure,
	leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure,
	leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
	leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure,
	leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure,
	leapmuxv1connect.WorkerFileServiceStatFileProcedure,
	leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure,
	leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure,
	leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure,
	leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
	leapmuxv1connect.WorkerTabServiceOpenNativeAgentTabProcedure,
	leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure,
	leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure,
	leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure,
	leapmuxv1connect.WorkerGitServicePushBranchProcedure,
	leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure,
	leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure,
	leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure,
	leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure,
	leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure,
	leapmuxv1connect.SshHostServiceListSshHostsProcedure,
}

// harnessDispatcher answers the Ping that tunnel.OpenChannel sends to verify a
// new session, and forwards harnessWorkerProcedures to disp. The Ping stays out
// of disp, so a dispatcher records only the calls of the command under test.
func harnessDispatcher(disp controlipc.LocalDispatcher) *channel.Dispatcher {
	dispatcher := channel.NewDispatcher()
	dispatcher.Handle(leapmuxv1connect.WorkerSystemServicePingProcedure, channel.Registration{},
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			_ = w.SendResponse(channelwire.NewPayloadResponse(nil))
		})
	if disp == nil {
		return dispatcher
	}
	for _, procedure := range slices.Concat(harnessWorkerProcedures, automationProcedures()) {
		dispatcher.Handle(procedure, channel.Registration{}, granted(procedure, disp.DispatchWith))
	}
	// A close waits for its outcome on the Worker's private events, so the
	// harness forwards that stream too. Without it, a close under the harness
	// could not subscribe, and would resubscribe until its client wait passed.
	dispatcher.Handle(leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
	dispatcher.Handle(leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
	return dispatcher
}

// scopeOf returns the scope that the protocol declares for procedure.
func scopeOf(procedure string) leapmuxv1.Scope {
	method, _ := rpcaccess.Lookup(procedure)
	return method.Access.GetScope()
}

// granted refuses a call that the grant of its caller does not reach, as the registrar of the worker
// does.
func granted(procedure string, handle channel.HandlerFunc) channel.HandlerFunc {
	return func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		if scope := scopeOf(procedure); !caller.Allows(scope) {
			_ = w.SendError(int32(codes.PermissionDenied), authscope.NotGrantedDenial(scope))
			return
		}
		handle(ctx, caller, req, w)
	}
}

// refuseUngranted is granted for the hub.
func (h *hubChannelHarness) refuseUngranted(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		if scope := scopeOf(spec.Procedure); !h.granted.IsUnscoped() && !h.granted.Allows(scope) {
			return connect.NewError(connect.CodePermissionDenied, authscope.NotGrantedDenial(scope))
		}
		ctx = auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(hubChannelUser)})
		return next(ctx, spec, stream)
	}
}

// channelOpens returns how many channels the hub opened, each of which is one
// Noise handshake.
func (h *hubChannelHarness) channelOpens() int {
	return int(h.opens.Load())
}

// openedWorkers returns the Worker of each channel that the Hub opened.
func (h *hubChannelHarness) openedWorkers() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.opened)
}

// startAccountHub starts a Hub with real workspaces and sections, and signs this computer in there.
// The Workers worker-A and worker-B are online, and both give the same titles.
func startAccountHub(t *testing.T) *hubChannelHarness {
	t.Helper()
	isolateCLIEnv(t)
	st := hubtestutil.OpenTestStore(t)
	require.NoError(t, st.Users().Create(t.Context(), store.CreateUserParams{ID: hubChannelUser, Username: "alice", FirstCredentialExempt: true}))
	require.NoError(t, sections.InitDefaults(t.Context(), st, userid.MustNew(hubChannelUser)))
	h := startHubChannelHarness(t, &recordingHub{account: st, workers: onlineWorkers("worker-A", "worker-B")}, nil)
	t.Setenv("LEAPMUX_HUB", h.url)
	return h
}

// refuseTunnelDial records the target of an OpenTunnelConn request, and
// refuses the request as a worker does when it cannot reach the target. The
// record comes first, so a client that received the refusal finds its target
// in tunnelDials.
func (h *hubChannelHarness) refuseTunnelDial(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	var open leapmuxv1.OpenTunnelConnRequest
	if err := proto.Unmarshal(req.GetPayload(), &open); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	h.mu.Lock()
	h.dials = append(h.dials, harnessTunnelDial{Addr: open.GetTargetAddr(), Port: open.GetTargetPort()})
	h.mu.Unlock()
	_ = w.SendError(int32(codes.Unavailable), harnessTunnelRefusal)
}

// tunnelDials returns the target of each tunnel dial that the worker received,
// in order.
func (h *hubChannelHarness) tunnelDials() []harnessTunnelDial {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.dials)
}

// sendToClient relays one frame from the worker to the client's socket.
func (h *hubChannelHarness) sendToClient(msg *leapmuxv1.ConnectRequest) error {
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

// notifyLatestChannelClosed sends the same notification the Hub sends when a Worker disconnects.
func (h *hubChannelHarness) notifyLatestChannelClosed() error {
	channelID := "channel-" + strconv.Itoa(h.channelOpens())
	return h.sendToClient(&leapmuxv1.ConnectRequest{
		Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{ChannelMessageResp: channelwire.CloseNotification(channelID)},
	})
}

func (h *hubChannelHarness) trySendToClient(msg *leapmuxv1.ConnectRequest) bool {
	return h.sendToClient(msg) == nil
}

func (h *hubChannelHarness) managerForWorker(workerID string) *channel.Manager {
	h.mu.Lock()
	defer h.mu.Unlock()
	if manager := h.workers[workerID]; manager != nil {
		return manager
	}
	manager := channel.NewManager(workerID, h.key, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, h.sendToClient, h.trySendToClient, 0, 0)
	dispatcher := h.dispatcher
	if own := h.perWorker[workerID]; own != nil {
		dispatcher = harnessDispatcher(own)
		for _, procedure := range titleProcedures {
			dispatcher.Handle(procedure, channel.Registration{}, granted(procedure, h.titles.DispatchWith))
		}
	}
	manager.SetDispatcher(dispatcher)
	h.workers[workerID] = manager
	return manager
}

func (h *hubChannelHarness) closeWorkers() {
	h.mu.Lock()
	workers := make([]*channel.Manager, 0, len(h.workers))
	for _, manager := range h.workers {
		workers = append(workers, manager)
	}
	h.mu.Unlock()
	for _, manager := range workers {
		manager.CloseAll()
	}
}

// closeChannelSockets closes the socket of each channel that a client opened,
// as the hub does for a worker that went offline. The client's channel then
// ends. closeWorkers does not do that: it closes the worker's sessions and
// leaves each socket open.
func (h *hubChannelHarness) closeChannelSockets() {
	h.mu.Lock()
	relays := make([]*websocket.Conn, 0, len(h.relays))
	for _, ws := range h.relays {
		relays = append(relays, ws)
	}
	h.mu.Unlock()
	for _, ws := range relays {
		_ = ws.CloseNow()
	}
}

// relayFrames serves /ws/channel. It hands every frame of one socket to the
// worker, and it closes the worker's session when the socket ends.
func (h *hubChannelHarness) relayFrames(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contracts.WSSubprotocolChannelRelay}})
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(channelwire.WSReadLimit)

	var channelID string
	var manager *channel.Manager
	defer func() {
		if manager != nil {
			manager.HandleClose(channelID)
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
			h.mu.Unlock()
			if manager == nil {
				return
			}
		}
		manager.HandleMessage(frame)
	}
}

func (h *hubChannelHarness) GetWorkerHandshakeParams(context.Context, *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	if err := h.hub.refuseChannelOpen; err != nil {
		return nil, err
	}
	return &leapmuxv1.GetWorkerHandshakeParamsResponse{
		Keys:           h.keys,
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
	}, nil
}

func (h *hubChannelHarness) OpenChannel(ctx context.Context, req *leapmuxv1.OpenChannelRequest) (*leapmuxv1.OpenChannelResponse, error) {
	if h.onOpenChannel != nil {
		if err := h.onOpenChannel(ctx); err != nil {
			return nil, err
		}
	}
	if h.offline[req.GetWorkerId()] {
		return nil, connect.NewError(connect.CodeUnavailable, "the Worker is offline")
	}
	channelID := "channel-" + strconv.Itoa(int(h.opens.Add(1)))
	manager := h.managerForWorker(req.GetWorkerId())
	h.mu.Lock()
	h.opened = append(h.opened, req.GetWorkerId())
	h.mu.Unlock()
	var relayWorkerID string
	if h.relayFromWorkerA.Load() {
		relayWorkerID = "worker-A"
	}
	chClass := req.GetChannelClass()
	if chClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_UNSPECIFIED {
		chClass = leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL
	}
	opened := manager.HandleOpen(&leapmuxv1.ChannelOpenRequest{
		ChannelId:        channelID,
		UserId:           hubChannelUser,
		HandshakePayload: req.GetHandshakePayload(),
		MaxMessageSize:   uint64(contracts.MaxMessageSize),
		RelayWorkerId:    relayWorkerID,
		GrantedScopes:    authscope.ScopesToWire(h.granted),
		ChannelClass:     chClass,
	})
	if reason := opened.GetError(); reason != "" {
		return nil, connect.NewError(connect.CodeInternal, reason)
	}
	h.mu.Lock()
	h.channels[channelID] = manager
	h.mu.Unlock()
	return &leapmuxv1.OpenChannelResponse{
		ChannelId:        channelID,
		HandshakePayload: opened.GetHandshakePayload(),
		UserId:           hubChannelUser,
		MaxMessageSize:   opened.GetMaxMessageSize(),
	}, nil
}

func (h *hubChannelHarness) CloseChannel(_ context.Context, req *leapmuxv1.CloseChannelRequest) (*leapmuxv1.CloseChannelResponse, error) {
	h.mu.Lock()
	manager := h.channels[req.GetChannelId()]
	delete(h.channels, req.GetChannelId())
	h.mu.Unlock()
	if manager != nil {
		manager.HandleClose(req.GetChannelId())
	}
	return &leapmuxv1.CloseChannelResponse{}, nil
}

func (h *hubChannelHarness) GetWorkspace(ctx context.Context, req *leapmuxv1.GetWorkspaceRequest) (*leapmuxv1.GetWorkspaceResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure, req, &leapmuxv1.GetWorkspaceResponse{})
}

func (h *hubChannelHarness) CreateWorkspace(ctx context.Context, req *leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceCreateWorkspaceProcedure, req, &leapmuxv1.CreateWorkspaceResponse{})
}

func (h *hubChannelHarness) MoveWorkspace(ctx context.Context, req *leapmuxv1.MoveWorkspaceRequest) (*leapmuxv1.MoveWorkspaceResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceMoveWorkspaceProcedure, req, &leapmuxv1.MoveWorkspaceResponse{})
}

func (h *hubChannelHarness) DeleteWorkspace(ctx context.Context, req *leapmuxv1.DeleteWorkspaceRequest) (*leapmuxv1.DeleteWorkspaceResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure, req, &leapmuxv1.DeleteWorkspaceResponse{})
}

func (h *hubChannelHarness) LocateTab(ctx context.Context, req *leapmuxv1.LocateTabRequest) (*leapmuxv1.LocateTabResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceLocateTabProcedure, req, &leapmuxv1.LocateTabResponse{})
}

func (h *hubChannelHarness) LocateTile(ctx context.Context, req *leapmuxv1.LocateTileRequest) (*leapmuxv1.LocateTileResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceLocateTileProcedure, req, &leapmuxv1.LocateTileResponse{})
}

func (h *hubChannelHarness) GetLayoutSnapshot(ctx context.Context, req *leapmuxv1.GetLayoutSnapshotRequest) (*leapmuxv1.GetLayoutSnapshotResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure, req, &leapmuxv1.GetLayoutSnapshotResponse{})
}

func (h *hubChannelHarness) ExecuteLayoutCommands(ctx context.Context, req *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	response, err := answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure, req, &leapmuxv1.ExecuteLayoutCommandsResponse{})
	if err != nil {
		return nil, err
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	raw, err := marshalCommandFixture(payload, response)
	if err != nil {
		return nil, err
	}
	return response, proto.Unmarshal(raw, response)
}

func (h *hubChannelHarness) CloseArtifactViewer(ctx context.Context, req *leapmuxv1.CloseArtifactViewerRequest) (*leapmuxv1.CloseArtifactViewerResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.LayoutServiceCloseArtifactViewerProcedure, req, &leapmuxv1.CloseArtifactViewerResponse{})
}

func (h *hubChannelHarness) GetWorker(ctx context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure, req, &leapmuxv1.GetWorkerResponse{})
}

// The list calls that resolve a short target, answered by the same stub.

func (h *hubChannelHarness) ListWorkspaces(ctx context.Context, req *leapmuxv1.ListWorkspacesRequest) (*leapmuxv1.ListWorkspacesResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, req, &leapmuxv1.ListWorkspacesResponse{})
}

func (h *hubChannelHarness) ListArchivedWorkspaces(ctx context.Context, req *leapmuxv1.ListArchivedWorkspacesRequest) (*leapmuxv1.ListArchivedWorkspacesResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceListArchivedWorkspacesProcedure, req, &leapmuxv1.ListArchivedWorkspacesResponse{})
}

func (h *hubChannelHarness) ListTabs(ctx context.Context, req *leapmuxv1.ListTabsRequest) (*leapmuxv1.ListTabsResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkspaceServiceListTabsProcedure, req, &leapmuxv1.ListTabsResponse{})
}

func (h *hubChannelHarness) ListWorkers(ctx context.Context, req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.WorkerManagementServiceListWorkersProcedure, req, &leapmuxv1.ListWorkersResponse{})
}

func (h *hubChannelHarness) DeregisterWorker(_ context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
	return h.onDeregister(req)
}

func (h *hubChannelHarness) ListSections(ctx context.Context, req *leapmuxv1.ListSectionsRequest) (*leapmuxv1.ListSectionsResponse, error) {
	return answerFromRecordingHub(ctx, h.hub, leapmuxv1connect.SectionServiceListSectionsProcedure, req, &leapmuxv1.ListSectionsResponse{})
}

// answerFromRecordingHub answers one typed hub RPC through hub, the stub that
// the local-IPC harness asks, so a test states one hub for both transports.
func answerFromRecordingHub[Out proto.Message](ctx context.Context, hub *recordingHub, procedure string, in proto.Message, out Out) (Out, error) {
	payload, err := proto.Marshal(in)
	if err != nil {
		return out, connect.NewError(connect.CodeInternal, err.Error())
	}
	answer, err := hub.CallInner(ctx, userid.MustNew(hubChannelUser), procedure, payload)
	if err != nil {
		return out, err
	}
	if err := proto.Unmarshal(answer, out); err != nil {
		return out, connect.NewError(connect.CodeInternal, err.Error())
	}
	return out, nil
}
