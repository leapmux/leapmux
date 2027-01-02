// Package bootstrap wires a worker's service, channel manager and
// dispatcher into a running whole.
//
// worker.Run is its one caller, and every way to start a worker goes through
// worker.Run. The sequence once lived in two entry points, `worker.Run` and the
// `leapmux worker` command, which drifted apart while both were maintained by
// hand. The drift was not theoretical: the CLI shipped without
// `svc.ControlIPC`, so `leapmux control` inside an agent it started found no
// socket even though the docs promise one, and `worker.Run` shipped without the
// dispatcher's cleanup binding, so its Shutdown waited on an always-zero
// WaitGroup. Both are the same defect -- a step one entry point performs and the
// other silently omits -- and neither is catchable by a compiler.
//
// So the sequence lives here once. What remains in each caller of worker.Run
// is only what genuinely differs: how it obtains its keypair and token, and how
// it decides to stop.
package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/devtools"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/usage"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/util/drain"
	"golang.org/x/net/http/httpproxy"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// Params is everything Wire needs that worker.Run already knows.
//
// SeedRegisteredBy is the one field that depends on who started the worker: only
// the in-process launchers can read it from their own DB.
type Params struct {
	WorkerControl lifecycle.WorkerControl
	// Ctx limits every background loop Wire starts.
	Ctx    context.Context
	Client *hub.Client
	DB     *sql.DB

	CompositeKey         *noiseutil.CompositeKeypair
	EncryptionMode       leapmuxv1.EncryptionMode
	MaxIncompleteChunked int
	MaxMessageSize       int

	WorkerID     string
	Name         string
	Icon         string
	Color        leapmuxv1.WorkerColor
	HomeDir      string
	DataDir      string
	SetupAccount func(context.Context) (devtools.Account, error)

	// ControlCLI is the absolute path of the program that serves
	// `leapmux control` for this worker. Wire links it into a directory of this
	// worker process (see controlipc.CLIDirectory). Each process that the
	// worker spawns with remote control then receives the link in
	// LEAPMUX_CONTROL_CLI and its directory first on PATH, so the CLI in a tab
	// matches its worker. A login shell's profile can still move or drop the
	// PATH entry; see controlenv.Apply.
	//
	// "" links nothing, and spawns get neither. An entry point passes its own
	// executable only when that executable serves the CLI: the `leapmux`
	// binary does, and the desktop sidecar and a test binary do not.
	ControlCLI string

	// AuthToken is the worker's own credential, used to mint the per-user
	// delegation bearers that cross-worker calls and spawned-agent hub calls
	// present.
	//
	// The hub ADDRESS is deliberately absent: Wire takes it from
	// Client.Endpoint(). A second field here could be pointed somewhere else,
	// or left unset, and the delegation lane would then either fail or open a
	// second connection pool against the same Hub. Reading it off the Client
	// makes both impossible.
	AuthToken      string
	HubAuthorityID string

	// SeedRegisteredBy is a DB-sourced guess at the worker owner. The Hub
	// overrides it on every connect and is the authority; leaving it empty
	// is correct for any worker that has no local copy.
	SeedRegisteredBy string

	AgentStartupTimeout time.Duration
	APITimeout          time.Duration
	// AgentStartupConcurrency caps the agent startups the boot-time resume sweep
	// runs at once (0 = the machine-derived default). Wire applies it to the
	// agent manager, which is the one place that holds it: the sweep reads it
	// back from there. It never limits a spawn the user asked for.
	AgentStartupConcurrency int
	UseLoginShell           bool
	SshEnabled              bool
	// RefuseWorkerCalls refuses the calls of the agents and terminals that run on
	// the owner's other Workers (accept_worker_calls: false).
	RefuseWorkerCalls bool
	SshAuthBroker     sshworker.InteractiveAuthBroker
	// Browser holds the browser flags; Wire builds the browser manager from
	// them.
	Browser browser.Settings
	// DisableComputerIPCListener skips binding the local Unix/Named-Pipe IPC
	// socket in Wire. Production workers leave this false; synctest tests set
	// it true because a real OS listener Accept goroutine is not durably
	// blocked inside a testing/synctest bubble.
	DisableComputerIPCListener bool
	// ModelCatalog decides whether and from where the Worker downloads the model
	// catalog. The zero value never downloads.
	ModelCatalog  modelcatalog.Settings
	HubBridgeDial func(context.Context) (net.Conn, error)
	DirectHubURL  func(context.Context) string
	WakeLock      *wakelock.ActivityTracker
	// ShutdownDeadline ends every wait of Shutdown and WaitHandlers; see
	// lifecycle.ShutdownDrainTimeout. worker.Run creates it and starts it
	// when its run context ends. Nil lets service.New install one that
	// nothing starts.
	ShutdownDeadline *drain.Deadline
}

// Wiring is the assembled worker. Callers own the lifecycle: nothing here
// is started or stopped by Wire beyond the background loops it documents.
//
// Only the Service is exposed. The channel manager and dispatcher are
// fully wired into the Client before Wire returns, so handing them back
// would offer callers a handle on objects whose safe write window has
// already closed -- and worker.Run never wanted one.
type Wiring struct {
	Service *service.Service
	// Resumer is the boot-time agent resume sweep. Exposed so a wiring test can
	// prove the composed background-loop stopper reaches it: both loops share a
	// single stopper field, which is exactly the shape in which the second one
	// comes to be dropped silently.
	Resumer *service.AgentResumer
	// client is retained solely so Shutdown can flush it. Unexported for the
	// same reason the manager and dispatcher are absent: worker.Run already
	// holds the Client it passed in, and a second handle here would only invite
	// a caller to reach past Shutdown.
	client *hub.Client
	// dispatcher is retained solely so Shutdown can close its admission and
	// WaitHandlers can join its handlers. Run holds no dispatcher of its own.
	dispatcher *channel.Dispatcher
	controlIPC *controlipc.Factory
	// endControlIPCLifetime ends the lifetime of the tab sockets (see Wire).
	// Shutdown calls it first.
	endControlIPCLifetime context.CancelFunc
	// reconcileNow is the relay from the delegation store to the orphan
	// reconciler. Kept so a wiring test can prove that Wire binds it, as
	// Resumer is.
	reconcileNow *triggerRelay
	// browserMgr is retained so wiring tests can inspect the shared
	// mediarecord.Recorder wiring without leaking it into callers.
	browserMgr *browser.Manager
}

// triggerRelay forwards Trigger to the orphan reconciler. Wire hands its
// Trigger to the delegation store, which it builds before startBackgroundLoops
// builds the reconciler, so the relay learns the reconciler's Trigger later. A
// Trigger before then does nothing: the reconciler runs a pass as it starts.
type triggerRelay struct {
	target atomic.Pointer[func()]
}

// Trigger runs the bound function, when one is bound.
func (r *triggerRelay) Trigger() {
	if target := r.target.Load(); target != nil {
		(*target)()
	}
}

// bind sets the function that each later Trigger runs.
func (r *triggerRelay) bind(target func()) { r.target.Store(&target) }

// handlerDrainTimeout limits the join of all admitted handlers, including watches.
const handlerDrainTimeout = 5 * time.Second

// WaitHandlers joins the dispatcher's handlers within one shutdown budget,
// which the shutdown deadline caps. The journal remains writable until then.
//
// It lives on Wiring because worker.Run holds no dispatcher. The deferred call
// in Run orders it after client.Stop, so the goodbye still travels on the live
// stream before the handlers that write to it are joined.
func (w *Wiring) WaitHandlers() {
	if w == nil || w.dispatcher == nil {
		// A caller that returns before Wire succeeded has nothing to join.
		return
	}
	// Each wait logs its own expiry (drain.Counter), so the wrapper adds none:
	// one expired wait is one Warn, not two.
	handlersFinished := w.dispatcher.WaitHandlers(w.Service.ShutdownDeadline.Cap(handlerDrainTimeout))
	if handlersFinished {
		slog.Info("worker handlers joined")
	}
	w.Service.FinalizeSemanticEvents(handlersFinished)
	w.Service.CloseSearchDatabases(handlersFinished)
}

// Shutdown drains the worker and then flushes everything that drain wrote to
// the Hub. Both halves, in this order, are the contract -- and it lives here
// rather than in the caller because half of it is silent when omitted.
//
// Service.Shutdown broadcasts the terminal "[Worker disconnected - Press Enter
// to restart]" notice, but Client.Send only ENQUEUES onto the outbound queue.
// An entry point that tore the stream down straight afterwards raced the
// drain goroutine and lost under load, and the loss is invisible:
// sendq.Writer.Close discards the queue and logs nothing, so the browser's
// terminal simply stops. FlushSends limits the teardown behind the drain, and
// the shutdown deadline caps that limit.
func (w *Wiring) Shutdown() {
	// End the tab sockets' lifetime before anything stops, so a tunnel session
	// of a tab states that this worker stops. The Hub can stop this worker for
	// good while p.Ctx is still live, and the sockets close only after the
	// service stopped.
	w.endControlIPCLifetime()
	// Close the dispatcher's admission before anything drains: a handler
	// admitted after the drain started is one the WaitHandlers in worker.Run
	// would miss, and its writes would race the database close.
	w.dispatcher.CloseAdmission()
	if w.client != nil {
		w.client.StopTabSync()
	}
	w.Service.Shutdown()
	if err := w.controlIPC.Close(); err != nil {
		slog.Warn("control IPC shutdown failed", "error", err)
	}
	if w.client == nil {
		return
	}
	if err := w.client.FlushSends(w.Service.ShutdownDeadline.Cap(hub.ShutdownFlushTimeout)); err != nil {
		slog.Warn("shutdown: outbound queue did not drain", "error", err)
	}
}

// Wire assembles the worker and starts its background loops. The caller
// is responsible for calling Wiring.Shutdown before closing the database
// and tearing down the stream, and for connecting the Client.
//
// Ordering here is load-bearing, and each step says why:
//
//	channel manager -> service -> cross-Worker client -> media recorder
//	  -> browser manager -> Computer manager -> dispatcher -> remote IPC -> register
//	  -> publish the manager to the connect loop
//
// The media recorder comes before both managers, because they share its one
// quota. The Computer manager comes last, because it then gives its video encoder
// and its decoder to the browser manager.
//
// Nothing the connect loop can reach is published until every handler is
// registered behind it.
func Wire(p Params) *Wiring {
	// FIRST, before any side effect: PrepareAgentDirs starts a background sweep
	// and newCrossWorker starts delegation.RunJanitor, so a keypair without a
	// complete key set must fail before either can run. A restored or
	// generated keypair always yields a complete set, so this is a wiring
	// mistake, and Wire already panics on those.
	keys, err := workerkeys.Of(p.CompositeKey)
	if err != nil {
		panic(fmt.Sprintf("bootstrap: %v", err))
	}

	// Built first because the service needs it for channel-session
	// lookups. Its close callback is attached below, once there is a
	// service for it to reach.
	channelMgr := channel.NewManager(
		p.WorkerID, p.CompositeKey, p.EncryptionMode, p.Client.Send, p.Client.TrySendOrReset, p.MaxMessageSize, p.MaxIncompleteChunked,
	)
	channelMgr.SetRefuseRelays(p.RefuseWorkerCalls)

	// Raise producer ceilings with the configured payload budget so a
	// raised max_message_size is not receive-side-only.
	agent.ConfigureMaxMessageSize(p.MaxMessageSize)

	// The agent manager starts every provider the composition root lists.
	// Its exit handler is installed below, once there is a service for it to
	// reach, and before anything can start an agent.
	agents := agent.NewManager(providers.Registry(), nil)

	// Each agent that keeps private files gets a directory of its own. The
	// sweep of the directories that ended workers left starts here, in the
	// background, for every provider that states them. It ends what their
	// agents left running. A new directory waits
	// for the sweep of its parent, so no agent starts beside those leftovers.
	// The call fails only for a wiring mistake that NewRegistry already refuses.
	if err := agents.PrepareAgentDirs(p.Ctx, p.DataDir); err != nil {
		panic(fmt.Sprintf("bootstrap: %v", err))
	}

	p.Client.SetHubAuthority(p.HubAuthorityID)
	svc := service.New(service.Config{
		LifecycleInventory: func(ctx context.Context, owner userid.UserID, workerID string) (*service.LifecycleInventory, error) {
			var evidence service.LifecycleInventory
			_, err := loadTabInventory(ctx, p.DB, owner, workerID, &evidence)
			if err != nil {
				return nil, err
			}
			if len(evidence.AgentRoots) > 0 {
				owned, err := p.Client.ListOwnedTabsForWorker(ctx)
				if err != nil {
					return nil, err
				}
				if err := evidence.VerifyHosting(owner, owned); err != nil {
					return nil, err
				}
			}
			return &evidence, nil
		},
		WorkerControl: p.WorkerControl,
		CheckNotificationWorkspace: func(ctx context.Context, workspaceID string) error {
			return p.Client.CheckNotificationWorkspace(ctx, p.AuthToken, workspaceID)
		},
		ResolveTabPublication: func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
			return p.Client.ResolveTabPublication(ctx, p.AuthToken, request)
		},
		HubAuthorityID: p.HubAuthorityID,
		ReplacePublishedTab: func(ctx context.Context, request *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
			return p.Client.ReplacePublishedTab(ctx, p.AuthToken, request)
		},
		PublishTab: func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			return p.Client.PublishTab(ctx, p.AuthToken, request)
		},
		CancelTabPublication: func(ctx context.Context, request *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			return p.Client.CancelTabPublication(ctx, p.AuthToken, request, mode)
		},
		ReserveCheckoutPin: func(ctx context.Context) (*leapmuxv1.ReserveCheckoutPinResponse, error) {
			return p.Client.ReserveCheckoutPin(ctx, p.AuthToken)
		},
		CheckPinRetirement: func(ctx context.Context, ids []string) (*leapmuxv1.CheckPinRetirementResponse, error) {
			return p.Client.CheckPinRetirement(ctx, p.AuthToken, ids)
		},
		CheckTabRetirement: func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
			return p.Client.CheckTabRetirement(ctx, p.AuthToken, tabs)
		},
		PlaceNativeAgentTab: func(ctx context.Context, request *leapmuxv1.PlaceNativeAgentTabRequest) (*leapmuxv1.PublishedTab, error) {
			return p.Client.PlaceNativeAgentTab(ctx, p.AuthToken, request)
		},
		RetireNativeAgentTabs: func(ctx context.Context, root *leapmuxv1.TabIdent) error {
			return p.Client.RetireNativeAgentTabs(ctx, p.AuthToken, root)
		},
		CreateAutomationWorkspace: func(ctx context.Context, workspaceID string) error {
			return p.Client.CreateAutomationWorkspace(ctx, p.AuthToken, workspaceID)
		},
		DeleteAutomationWorkspace: func(ctx context.Context, workspaceID string) error {
			return p.Client.DeleteAutomationWorkspace(ctx, p.AuthToken, workspaceID)
		},
		ListAutomationWorkspaces: func(ctx context.Context, workspaceIDs []string) ([]*leapmuxv1.AutomationWorkspace, error) {
			return p.Client.ListAutomationWorkspaces(ctx, p.AuthToken, workspaceIDs)
		},
		ListOwnedTabs:      p.Client.ListOwnedTabsForWorker,
		HubConnected:       p.Client.Connected,
		Channels:           channelMgr,
		Send:               p.Client.Send,
		DB:                 p.DB,
		Agents:             agents,
		Terminals:          p.Client.TerminalManager(),
		Clock:              p.Client.Clock(),
		HomeDir:            p.HomeDir,
		DataDir:            p.DataDir,
		WorkerID:           p.WorkerID,
		Name:               p.Name,
		Icon:               p.Icon,
		Color:              p.Color,
		ControlCLI:         p.ControlCLI,
		SetupAccount:       p.SetupAccount,
		SetupCommandSource: devtools.StableWorkerCLI(p.ControlCLI, p.DataDir),

		HubEndpoint:          p.Client.Endpoint(),
		EncryptionMode:       encryptionModeString(p.EncryptionMode),
		SeedRegisteredBy:     p.SeedRegisteredBy,
		AgentStartupTimeout:  p.AgentStartupTimeout,
		APITimeout:           p.APITimeout,
		UseLoginShell:        p.UseLoginShell,
		SshEnabled:           p.SshEnabled,
		SshAuthBroker:        p.SshAuthBroker,
		BrowserEnabled:       p.Browser.Enabled,
		ModelCatalogSettings: p.ModelCatalog,
		HubBridgeDial:        p.HubBridgeDial,
		DirectHubURL:         p.DirectHubURL,
		WakeLock:             p.WakeLock,
		MaxMessageSize:       p.MaxMessageSize,
		ShutdownDeadline:     p.ShutdownDeadline,
	})
	svc.EnableSemanticEvents()
	// The delegation store reports a refused tab to the orphan reconciler,
	// which startBackgroundLoops builds later.
	reconcileNow := &triggerRelay{}
	// Built before the browser manager, whose routed sessions reach their
	// network Worker through it, and before the control IPC factory, which
	// relays the tabs' calls to sibling Workers through it.
	siblings := newCrossWorker(p, reconcileNow.Trigger)
	// The pins of the sibling Workers have one store, so a removed pin counts for both users.
	svc.SetUpAccountStore(service.AccountStoreParams{
		Hub: p.Client, Sealer: accountstore.NewSealer(p.CompositeKey), Keys: keys, Pins: siblings.accountPins(), Connected: p.Client.Connected,
	})
	svc.ConfigureNotifications(p.Ctx, p.Client, newMessagingActionResolver(p.WorkerID, svc, siblings.client))
	if siblings.delegation != nil && svc.Messaging != nil {
		siblings.delegation.AllowMessagingListener = svc.Messaging.HasActiveListener
	}
	p.Client.OnMessagingListenerAssignment = svc.Messaging.Assignment
	svc.ConfigureAutomationWebhooks(p.Client, p.CompositeKey)
	p.Client.OnAutomationNudge = svc.NoteAutomationNudge
	// One egress dialer for every browser egress path: the sessions of this
	// Worker's browser, and a browser_egress tunnel open, through which a
	// routed session of a sibling Worker reaches this Worker's network. It
	// reads the environment's proxy settings once, here: Go's
	// http.ProxyFromEnvironment caches them per process too.
	egress := browser.NewEgressDialer(httpproxy.FromEnvironment().ProxyFunc())
	svc.BrowserEgress = egress
	// Construct ONE Worker-wide mediarecord.Recorder (500 MB quota) shared by
	// both Browser and Computer Use tabs. Reap orphaned directories for each
	// tab type, then load the recordings once. The load runs before the handlers
	// register, so no read finds a recording absent and no close loses its
	// deletion. It reads only the structure of each file: a store at its quota
	// needs less than 0.2 s on an SSD.
	var sharedRecorder *mediarecord.Recorder
	if p.DataDir != "" {
		sharedRecorder = mediarecord.NewRecorder(mediarecord.Config{
			RootDir: filepath.Join(p.DataDir, "recordings"),
			Quota:   mediarecord.DefaultQuotaBytes,
			Clock:   p.Client.Clock(),
		})
		reapOrphanMediaRecordings(p.Ctx, svc.Queries, sharedRecorder)
		sharedRecorder.Load(p.Ctx)
	} else {
		sharedRecorder = mediarecord.NewRecorder(mediarecord.Config{
			Quota: mediarecord.DefaultQuotaBytes,
			Clock: p.Client.Clock(),
		})
	}
	browserMgr := newBrowserManager(p, svc, egress, siblings.client, sharedRecorder)
	svc.SetBrowserManager(browserMgr)
	if err := svc.StartComputerManager(computer.ManagerConfig{
		DataDir:                   p.DataDir,
		DeferListener:             p.DisableComputerIPCListener,
		EnableCompanionSupervisor: !p.DisableComputerIPCListener,
		Recorder:                  sharedRecorder,
	}); err != nil {
		slog.Warn("computer use manager unavailable", "error", err)
	} else {
		browserMgr.SetTranscoder(svc.Computer.BrowserFrameTranscoder())
	}
	agents.SetModelFactsLookup(func(provider leapmuxv1.AgentProvider, model string) agent.ModelFacts {
		catalog := svc.ModelCatalog.Catalog()
		return agent.ModelFacts{
			ContextWindow: catalog.ContextWindow(agents.Registry().ModelCatalogProvider(provider), model),
			Vendor:        catalog.Vendor(model),
		}
	})
	usageEngine, err := usage.NewEngine(usage.EngineConfig{
		SQLDB:             p.DB,
		Catalog:           svc.ModelCatalog,
		Registry:          agents.Registry(),
		Clock:             p.Client.Clock(),
		HomeDir:           p.HomeDir,
		LiveLookup:        svc.LiveQuotaRefresherForProvider,
		WorkspaceHintFunc: svc.UsageWorkspaceHint,
	})
	if err != nil {
		panic(fmt.Sprintf("bootstrap: usage engine: %v", err))
	}
	svc.SetUsageEngine(usageEngine)
	if err := terminal.ReapInitialCommandLaunches(p.DataDir); err != nil {
		slog.Warn("remove abandoned terminal command handoffs failed", "error", err)
	}
	svc.RestoreState()
	// Before the first loop starts a program or a queue, because a run that was interrupted must not go on.
	svc.DecideRunsAfterRestart(p.Ctx)

	// WatchEvents stream teardown owns UnwatchAll via watchSession.OnCancel
	// (stream cancel / channel releaseAll). Do not also wire UnwatchAll here
	// -- two paths to one effect that can disagree.
	// When a channel opens, record its negotiated payload budget on the
	// agent stdout scanners; release on close so the live ceiling rises
	// back to the worker configured budget once no channels remain (and
	// so Hub reject-after-accept teardown undoes an Observe that raced
	// ahead of registration commit).
	channelMgr.SetOnNegotiatedMaxMessageSize(agent.ObserveNegotiatedMaxMessageSize)
	channelMgr.SetOnReleasedMaxMessageSize(agent.ReleaseNegotiatedMaxMessageSize)
	channelMgr.SetOnReleasedAllMaxMessageSizes(agent.ReleaseAllNegotiatedMaxMessageSizes)

	// Drop pending control_requests on every subprocess exit (graceful
	// stop, crash, worker tear-down) so request_ids bound to the exited
	// subprocess don't reappear stale on resume. This fires on a
	// RELAUNCH's old-process stop too, so it must NOT run the full
	// ClearAgentRuntimeState: that clears the in-memory notification
	// thread (and to-do/span trackers), which must survive a relaunch so
	// two settings-change notifications bracketing a model/effort switch
	// stay in one thread and consolidate. Permanent teardown does the full
	// cleanup via its own ClearAgentRuntimeState call.
	agents.SetOnExit(svc.HandleAgentProcessExit)

	// Cap concurrent BACKGROUND agent startups. Applied here, before
	// SetChannelMgr below makes the manager reachable from the connect loop, so
	// no spawn can be holding a permit from the pool this replaces.
	//
	// The manager is the one source of truth for the number: the resume sweep
	// asks it (Manager.StartupConcurrency) rather than re-resolving the config
	// value, so the sweep's fan-out cannot drift from the pool it queues in
	// front of when one of these wiring lines is missed.
	agents.SetStartupConcurrency(p.AgentStartupConcurrency)

	dispatcher := channel.NewDispatcher()
	// The lifetime of the tab sockets ends with p.Ctx at a stop signal, and at
	// the start of Shutdown at a stop for good. Either way it ends before
	// Shutdown closes the sockets.
	controlIPCLifetime, endControlIPCLifetime := context.WithCancel(p.Ctx)
	controlIPC := newControlIPCFactory(p, svc, dispatcher, controlIPCLifetime, siblings)
	svc.ControlIPC = controlIPC
	svc.Search = service.NewSearchEngine(p.DataDir, p.DB, agents.Registry())
	if owner := svc.RegisteredBy(); !owner.IsZero() {
		if err := svc.Search.ApplyOwner(p.Ctx, owner); err != nil {
			slog.Warn("bootstrap: initial search owner apply failed", "error", err)
		}
	}

	// Binds svc.Cleanup as the tracked-dispatch drain as well as
	// registering the handlers -- see service.RegisterAll.
	service.RegisterAll(dispatcher, svc)
	channelMgr.SetDispatcher(dispatcher)

	// Only now is the manager reachable from the connect loop.
	p.Client.SetChannelMgr(channelMgr)
	// Advertise the channel mode and the complete registered key bundle in
	// the Worker hello.
	p.Client.EncryptionMode = p.EncryptionMode
	p.Client.PublicKeys = keys

	// The Hub owns workers.registered_by and re-delivers it on every
	// connect, so the worker never caches it. It arrives before any
	// ChannelOpen on the same stream, hence before any handler that requires
	// the owner can run. startBackgroundLoops installs the handler
	// (nudgeOnNewOwner over the service's ApplyWorkerIdentity), so the drift
	// warning and the empty-owner refusal are shared by every worker.
	// Refresh managed shell scripts and unmodified skills once at startup before
	// startBackgroundLoops launches AgentResumer (which waits on SetupStartupDone).
	svc.StartSetupRefresh(p.Ctx)
	resumer := startBackgroundLoops(p, svc, reconcileNow)

	return &Wiring{
		Service:               svc,
		Resumer:               resumer,
		client:                p.Client,
		dispatcher:            dispatcher,
		controlIPC:            controlIPC,
		endControlIPCLifetime: endControlIPCLifetime,
		reconcileNow:          reconcileNow,
		browserMgr:            browserMgr,
	}
}

// crossWorker is the Worker's client of its sibling Workers and the delegation
// store that authenticates it. Both are nil when the pin store is unavailable.
type crossWorker struct {
	client     *crossworker.Client
	delegation *crossworker.DelegationStore
	pins       *tofupins.Store
}

// accountPins returns the pins for the account store. A nil interface says that the file is
// out of use, while a nil pointer in an interface would not.
func (c crossWorker) accountPins() accountstore.Pins {
	if c.pins == nil {
		return nil
	}
	return c.pins
}

// newCrossWorker builds the client of the sibling Workers: the tab sockets
// relay calls through it, and a routed browser session reaches its network
// Worker through it.
//
// Cross-worker calls use TOFU pin storage in the worker data dir;
// failures there are non-fatal -- the worker still serves its own agents
// over the existing E2EE channel, so a missing pin store degrades sibling
// dispatch rather than the whole feature.
func newCrossWorker(p Params, onTabRefused func()) crossWorker {
	pins, pinErr := crossworker.NewPinStore(p.DataDir)
	if pinErr != nil {
		slog.Warn("cross-worker pin store unavailable; sibling-worker calls disabled", "error", pinErr)
		return crossWorker{}
	}
	delegation := crossworker.NewDelegationStore(p.Client.Endpoint(), p.AuthToken, p.WorkerID)
	// The mint's issued_for_tab_id comes from the worker's OWN open-tab tables,
	// which are the authority on what this machine hosts. Wired as a closure so
	// crossworker keeps no dependency on the worker DB -- the same shape
	// TabSyncProvider below uses, and for the same reason.
	delegation.LiveTab = liveTabForMint(db.New(p.DB))
	// A tab row that the Hub purged while this worker was offline makes the
	// Hub refuse every mint and renewal that states it, until the orphan
	// reconciler closes the row. A refused tab runs the reconciler at once
	// instead of at its next hourly pass.
	delegation.OnTabRefused = onTabRefused
	// Defense-in-depth: a periodic sweep drops cached delegation rows
	// whose access token has expired AND whose refcount fell to zero
	// through an abnormal Release path. The healthy lifecycle
	// (Acquire -> GetBearer -> Release) already keeps the cache
	// limited; this catches orphans.
	go delegation.RunJanitor(p.Ctx, time.Hour)
	// A channel that a delegation token opened lives no longer than the
	// token. The renewer moves the expiry of each token that a live spawn
	// refers to, so a tunnel of a tab stays open while the tab does.
	go delegation.RunRenewer(p.Ctx, crossworker.DelegationRenewInterval)
	return crossWorker{
		client:     crossworker.New(p.Ctx, p.Client.Endpoint(), pins, delegation),
		delegation: delegation,
		pins:       pins,
	}
}

// newControlIPCFactory builds the per-agent local-IPC factory backing the
// `leapmux control` CLI. siblings relays the tabs' calls to sibling Workers;
// without its client, a tab reaches only this Worker.
func newControlIPCFactory(p Params, svc *service.Service, dispatcher *channel.Dispatcher, lifetime context.Context, siblings crossWorker) *controlipc.Factory {
	delegation := siblings.delegation
	var hubStreams controlipc.HubStreamer
	var hubBridge controlipc.HubBridge
	var delegationLifecycle controlipc.DelegationLifecycle
	if delegation != nil {
		delegationLifecycle = delegation
		hubStreams = controlipc.NewHubEventStreamer(p.Client.Endpoint(), delegation)
		// HubBridge mirrors HubStreamer for unary hub-bound RPCs
		// (workspace/tab/tile/layout). Wired with the same delegation
		// store so streaming and unary share a single user -> bearer cache
		// and one revoke path.
		hubBridge = controlipc.NewHubUnaryBridge(p.Client.Endpoint(), delegation)
		svc.LocateBrowserAgent = func(ctx context.Context, owner userid.UserID, agentID string) (string, error) {
			payload, err := proto.Marshal(&leapmuxv1.LocateTabRequest{TabId: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT})
			if err != nil {
				return "", err
			}
			data, err := hubBridge.CallHub(ctx, owner, leapmuxv1connect.WorkspaceServiceLocateTabProcedure, payload)
			if err != nil {
				return "", err
			}
			var response leapmuxv1.LocateTabResponse
			if err := proto.Unmarshal(data, &response); err != nil {
				return "", err
			}
			tab := response.GetTab()
			if tab.GetTab().GetTabId() != agentID || tab.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT || tab.GetWorkerId() == "" {
				return "", errors.New("the Hub could not locate the bound agent")
			}
			return tab.GetWorkerId(), nil
		}
	}

	factory := &controlipc.Factory{
		WorkerID:             p.WorkerID,
		Dispatcher:           dispatcher,
		CrossWorker:          siblings.client,
		HubBridge:            hubBridge,
		HubStreams:           hubStreams,
		Streams:              svc,
		ArtifactRelayRefusal: svc.ArtifactRelayRefusal,
		CallSource:           svc.CallSource,
		LocalTunnels:         svc,
		TabTunnels:           svc.TabTunnels,
		Delegation:           delegationLifecycle,
		OwnerUsername:        svc.OwnerUsername,
		HubURL:               p.Client.Endpoint().URL(),
		// The tab sockets close only after the service stopped, so a tunnel
		// session of a tab reads the end of this lifetime to state that this
		// Worker stops.
		Lifetime: lifetime,
	}
	if err := factory.PrepareSocketDirectory(p.DataDir); err != nil {
		slog.Warn("control socket directory unavailable", "data_directory", p.DataDir, "error", err)
	}
	// A failure here degrades only the CLI: the spawns keep their remote control
	// and advertise no LEAPMUX_CONTROL_CLI.
	if p.ControlCLI != "" {
		if err := factory.PrepareCLIDirectory(p.DataDir, p.ControlCLI); err != nil {
			slog.Warn("control CLI unavailable to spawned processes", "executable", p.ControlCLI, "data_directory", p.DataDir, "error", err)
		}
	}
	return factory
}

// liveTabForMint answers "a tab this worker currently hosts" for the delegation
// mint and its renewal: an open agent, terminal, or BROWSER tab, preferring a
// tab of a workspace that is not archived, then an agent to a terminal, and a
// terminal to a BROWSER tab. A BROWSER tab qualifies because a Worker whose
// only tab of the user is a routed BROWSER tab must still mint the bearer that
// the tab's route to its network Worker needs. FILE and IMAGE tabs never do.
//
// The hub validates "does this worker own that tab", so the mint needs ONE tab
// that the hub still holds. Not every open row qualifies: the hub purges a
// deleted workspace without telling this worker, and the orphan reconciler
// closes the worker's rows only on its next pass. Until then such a row 403s
// every mint and renewal that states it. A workspace that the user archived
// and then deleted, as "Empty archive" does, leaves ARCHIVED rows behind on a
// worker that missed the delete, so the picker states an archived tab only
// when this worker hosts no other tab (see GetOpenTabIDForMint). The order
// does not help with a workspace that was deleted without an archive while
// this worker was offline; only the reconciler's pass closes such a row. A
// refused tab therefore runs that pass at once (DelegationStore.OnTabRefused),
// so the row closes after the reconciler's grace period, not at its next
// hourly pass.
//
// Reading the tab live is what removed the shadow set Acquire/Release used to
// maintain -- a second source of truth for the same fact that could outlive
// the tab it named and 403 every subsequent mint.
//
// The query selects ROOT agents only (plus open terminals and browser tabs):
// the hub 403s a child id ("tab not owned by calling worker"), and the mint
// backoff would loop to a permanent failure. Quake terminals live strictly in
// memory, so every open row in terminals is a real tab that the Hub tracks.
//
// A read error answers "none": the caller turns that into a mint failure the
// backoff retries, which is the same shape a not-yet-propagated tab already takes.
func liveTabForMint(queries *db.Queries) crossworker.LiveTabProvider {
	return func() (string, bool) {
		id, err := queries.GetOpenTabIDForMint(context.Background(), int64(leapmuxv1.TabType_TAB_TYPE_BROWSER))
		if err != nil {
			return "", false
		}
		return id, true
	}
}

// startBackgroundLoops starts every periodic task the worker owns. All of them
// stop with p.Ctx, and Shutdown stops them earlier when it comes first.
func startBackgroundLoops(p Params, svc *service.Service, reconcileNow *triggerRelay) *service.AgentResumer {
	queries := db.New(p.DB)

	// Read one cancellable database snapshot. A failed read sends no completed
	// inventory, because omission from a completed report permits deletion.
	p.Client.TabSyncProvider = func(ctx context.Context) (*leapmuxv1.WorkerTabInventory, error) {
		if err := svc.PrepareTabInventory(ctx); err != nil {
			return nil, err
		}
		inventory, err := loadTabInventory(ctx, p.DB, svc.RegisteredBy(), svc.WorkerID, nil)
		if err != nil {
			return nil, err
		}
		svc.TriggerTabCreationRecovery()
		return inventory, nil
	}

	resumer := svc.AgentResumer()

	// Periodic reconciler: applies authoritative archive state and drops local
	// rows that the Hub no longer owns. It runs once at startup and every hour
	// after that. The context stops it.
	reconciler := service.NewOrphanReconciler(
		queries,
		func(rctx context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
			return p.Client.ListOwnedTabsForWorker(rctx)
		},
		service.OrphanReconcilerOptions{
			// Clean dead tab links. Preserve every Git directory and branch.
			CleanupWorktreeLinks:   svc.CleanupOrphanWorktreeLinks,
			DrainTabTeardowns:      svc.DrainPendingTabTeardowns,
			ReconcileCheckoutPins:  svc.ReconcileCheckoutPins,
			BeginTabReconciliation: svc.BeginTabReconciliation,
			ListOpenQuakeTerminals: svc.QuakeTerminals.ListOpen,

			ResumeAgents: func(agentIDs []string) { resumer.Schedule(p.Ctx, agentIDs) },
			// The resumer proves current hosting separately for every process
			// and recovered queue. An unrelated pending teardown cannot delay it.
			//
			// The engine of the Automations looks at its runs first: a run that did nothing yet goes on, and the pause of
			// an ended run must be there before a queue starts.
			OnArchiveObserved: func() {
				svc.WatchAutomationRuns(p.Ctx)
				resumer.Start(p.Ctx)
			},
			OnConverged: svc.TriggerTabCreationRecovery,
		},
	)
	go reconciler.Run(p.Ctx)

	// The periodic loops take a context of their own, so that Shutdown can stop
	// them while p.Ctx is live. The orphan sweep periodically reclaims in-memory
	// agent tracker state orphaned by a closed/deleted agent that never routed
	// through a cleanup path (the per-exit handler keeps the state for a possible
	// relaunch).
	loops := newPeriodicLoops(p.Ctx)
	loops.start("the wait for the end of the setup", func(ctx context.Context) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			select {
			case <-ctx.Done():
			case <-svc.SetupStartupDone():
				reconciler.Trigger()
			}
		}()
		return done
	})
	// Hard-delete agents and terminals closed longer than retention, and
	// inputs removed from a queue longer than the queue's own retention.
	loops.start("the retention cleanup", svc.StartCleanupLoop)
	if svc.Search != nil {
		loops.start("the search index", svc.Search.StartBackgroundLoop)
	}
	loops.start("the orphan sweep", svc.StartOrphanSweepLoop)
	loops.start("the passages of the memory", svc.StartMemoryPassageLoop)
	loops.start("the usage prune", svc.StartUsagePruneLoop)
	loops.start("the model catalog", svc.ModelCatalog.Start)
	var triggerArtifactViewerProofs func()
	loops.start("the artifact viewers", func(ctx context.Context) (done <-chan struct{}) {
		triggerArtifactViewerProofs, done = svc.StartArtifactViewerReconciler(ctx, p.Client.WithArtifactViewerRevocations)
		return done
	})
	loops.start("the account store", svc.AccountStore.Start)
	if svc.Messaging != nil {
		loops.start("the messaging channels", func(ctx context.Context) <-chan struct{} {
			go svc.Messaging.Run(ctx)
			return svc.Messaging.Done()
		})
	}
	loops.start("the Automations", svc.StartAutomationLoop)
	loops.start("the workspaces of the Automations", svc.StartAutomationWorkspaceLoop)
	loops.start("the cleanup of old Automation runs", svc.StartAutomationCleanupLoop)

	// Hand Shutdown a way to stop every loop. Their teardowns are not registered
	// with svc.Cleanup, a deregistered worker calls Shutdown BEFORE p.Ctx ends,
	// and a canceled loop still finishes its current pass. So without this a
	// nudge-triggered pass, a resume sweep that still has candidates left, or a
	// retention pass could write when the caller closes the DB.
	//
	// The resumer stops FIRST: it starts agents, and each start runs DB reads and
	// registers a remote-IPC cleanup. Stopping the reconciler first would leave
	// that work running past the point Shutdown believes the loops are quiet.
	svc.SetStopBackgroundLoops(func(deadline *drain.Deadline) {
		resumer.Stop(deadline)
		reconciler.Stop(deadline)
		loops.stop(deadline)
	})

	// Nudge the reconciler the moment the Hub identifies this worker's owner,
	// and only then (see nudgeOnNewOwner).
	//
	// A pass can read the Hub before the Worker receives its owner. The
	// resumer cannot admit those agents yet, so receiving the owner triggers
	// another pass even when the previous pass completed.
	applyIdentity := nudgeOnNewOwner(svc, reconciler.Trigger)
	p.Client.OnWorkerIdentity = func(identity *leapmuxv1.WorkerIdentity) bool {
		hasOwner := applyIdentity(identity)
		if hasOwner {
			triggerArtifactViewerProofs()
			svc.AccountStore.Trigger()
		}
		return hasOwner
	}

	// The Hub's connect-time WorkerTabInventory reply only signals that the
	// hub has finished its side of the reconciliation; trigger the
	// worker-side reconciler so this worker converges on every reconnect
	// (not just on the hourly tick).
	p.Client.OnTabSyncResponse = func(*leapmuxv1.WorkerTabInventoryResponse) {
		reconciler.Trigger()
	}

	// The Hub also nudges mid-session, when a layout command or the deletion of a
	// workspace closes a tab this worker hosts. A close whose E2EE RPC failed
	// reaches this worker through the reconciler only, which otherwise runs
	// hourly. The agent subprocess would keep running (and burning tokens) until
	// the next tick.
	p.Client.OnReconcileNudge = func() {
		reconciler.Trigger()
		triggerArtifactViewerProofs()
		svc.TriggerAutomationWorkspaces()
	}

	// Another machine changed the account store, or it needs a copy.
	p.Client.OnAccountStoreNudge = svc.AccountStore.Trigger

	// The delegation store reports a tab that the Hub refused (see Wire).
	reconcileNow.bind(reconciler.Trigger)

	return resumer
}

// periodicLoops are the loops that Shutdown ends and waits for. A loop that Shutdown does
// not know can write into the closed database, so start is the only way to add one.
type periodicLoops struct {
	ctx    context.Context
	cancel context.CancelFunc
	loops  []periodicLoop
}

type periodicLoop struct {
	name    string
	stopped <-chan struct{}
}

func newPeriodicLoops(ctx context.Context) *periodicLoops {
	ctx, cancel := context.WithCancel(ctx)
	return &periodicLoops{ctx: ctx, cancel: cancel}
}

// start starts a loop and registers it in one step. loop returns the channel that closes
// when the loop ended, after its context. The log uses name when the loop does not end.
func (l *periodicLoops) start(name string, loop func(context.Context) <-chan struct{}) {
	l.loops = append(l.loops, periodicLoop{name: name, stopped: loop(l.ctx)})
}

// stop ends every loop and waits until each returned, but not past deadline (nil waits
// without a limit). A canceled loop finishes the pass in progress, and the caller closes the
// database that the pass uses.
func (l *periodicLoops) stop(deadline *drain.Deadline) {
	l.cancel()
	for _, loop := range l.loops {
		deadline.Wait(loop.stopped, "shutdown deadline passed while a periodic worker loop still ran a pass; abandoning "+loop.name)
	}
}

// nudgeOnNewOwner returns the WorkerIdentity handler that applies each identity
// the Hub delivers, and runs nudge only when the delivery stored a new owner.
// The handler reports whether the worker holds an owner after the delivery, which
// the client's identity watchdog reads.
//
// An owner that arrives, or that changes, is what the resume sweep waits for.
// The Hub also re-delivers the identity on every account change of the owner,
// such as a rename or an elevation, and a re-delivery for the same owner
// unblocks nothing, so it starts no pass. A refused identity, one with an empty
// owner, stores nothing and starts no pass either.
//
// A refusal keeps an owner that the worker holds, seeded or delivered earlier, and
// the owner gate still admits that owner. A forced reconnect could not improve on
// that, and it would drop every browser channel of this worker on each greeting.
// So the handler reports the owner, not the outcome of this delivery.
func nudgeOnNewOwner(svc *service.Service, nudge func()) func(*leapmuxv1.WorkerIdentity) bool {
	return func(identity *leapmuxv1.WorkerIdentity) bool {
		outcome := svc.ApplyWorkerIdentity(identity)
		if outcome == service.IdentityNewOwner {
			nudge()
		}
		return !svc.RegisteredBy().IsZero()
	}
}

// Publication and lifecycle review read the same inventory. Only publication
// prepares recovery. Review also checks ownership in this transaction.
func loadTabInventory(ctx context.Context, database *sql.DB, owner userid.UserID, workerID string, review *service.LifecycleInventory) (*leapmuxv1.WorkerTabInventory, error) {
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)
	inventory, err := BuildTabSync(ctx, q, owner, workerID)
	if err != nil {
		return nil, err
	}
	if review != nil {
		if err := review.Load(ctx, q, owner, workerID, inventory.Tabs, inventory.agents); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return inventory.WorkerTabInventory, nil
}

// TabSnapshot keeps the unfiltered agent rows beside the publication
// inventory. Lifecycle review checks ownership in the same transaction.
type TabSnapshot struct {
	*leapmuxv1.WorkerTabInventory
	agents []db.ListHostedAgentIDsForTabSyncRow
}

// BuildTabSync enumerates every hosted tab and every tab with an unfinished
// close from the caller's database snapshot.
// Every read and conversion must succeed before the client sends any segment.
// The Hub can delete unchanged admission-time candidates omitted from a completed
// report, so a missing tab type or a partial read could delete a user's tabs.
// It also deletes the receipt of a closed tab that the report omits, and a close
// without its receipt can never finish.
// The client sends nothing after failure and retries on a later connection.
func BuildTabSync(ctx context.Context, queries *db.Queries, owner userid.UserID, workerID string) (*TabSnapshot, error) {
	// The report carries no user axis on the wire, so the hub attributes ALL of it
	// to the connecting worker's registrant. Refusing an unminted owner is what
	// keeps that attribution honest: without one we cannot tell whose file tabs
	// these are, and reporting them anyway is how a foreign row would suppress a
	// tombstone the real owner's tab was due.
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK {
		return nil, errors.New("tab sync: no registered owner yet")
	}

	unfinishedCloses, err := queries.ListUnfinishedTabCloses(ctx, db.ListUnfinishedTabClosesParams{
		UserID: validatedOwner, WorkerID: workerID,
		CancelRequestedState: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCEL_REQUESTED),
	})
	if err != nil {
		return nil, fmt.Errorf("list unfinished tab closes: %w", err)
	}
	// Every unfinished close still needs the publication receipt of its tab. Only
	// an admitted one leaves the hosted tabs: until the Hub confirms a
	// cancellation, the tab can still be live there.
	var closing []*leapmuxv1.TabIdent
	excluded := make(map[leapmuxv1.TabType]map[string]struct{})
	for _, row := range unfinishedCloses {
		kind := leapmuxv1.TabType(row.TabType)
		closing = append(closing, &leapmuxv1.TabIdent{TabType: kind, TabId: row.TabID})
		if !row.Admitted {
			continue
		}
		if excluded[kind] == nil {
			excluded[kind] = make(map[string]struct{})
		}
		excluded[kind][row.TabID] = struct{}{}
	}

	// ONE read of worker_tab_payloads, bucketed by kind, for every
	// payload-backed branch below. The switch runs once per TabType, so a
	// per-branch read scanned the whole table again for each kind and threw
	// away the rows of the other -- O(kinds x rows) on a path that runs on
	// every hub connect and reconnect, and that grows with each payload-backed
	// kind added later.
	payloadIDs, err := payloadTabIDsByType(ctx, queries, owner)
	if err != nil {
		return nil, fmt.Errorf("list payload-backed tab ids: %w", err)
	}

	var agents []db.ListHostedAgentIDsForTabSyncRow
	var tabs []*leapmuxv1.TabIdent
	// One default-less switch over every TabType, so `exhaustive` (enabled in
	// .golangci.yml) fails the BUILD when a type is added. That matters more here
	// than almost anywhere: the hub tombstones every owned tab this report omits,
	// so a forgotten case silently deletes the user's tabs of that type on every
	// reconnect. Three hand-written loops with nothing tying them to the enum is
	// exactly how the FILE case came to be missing.
	for _, tabType := range []leapmuxv1.TabType{
		leapmuxv1.TabType_TAB_TYPE_AGENT,
		leapmuxv1.TabType_TAB_TYPE_TERMINAL,
		leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_IMAGE,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
		leapmuxv1.TabType_TAB_TYPE_BROWSER,
		leapmuxv1.TabType_TAB_TYPE_USAGE,
		leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
		leapmuxv1.TabType_TAB_TYPE_MEMORY,
		leapmuxv1.TabType_TAB_TYPE_AUTOMATION,
		leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT,
		leapmuxv1.TabType_TAB_TYPE_OVERVIEW,
		leapmuxv1.TabType_TAB_TYPE_SEARCH,
		leapmuxv1.TabType_TAB_TYPE_COMPUTER,
		leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED,
	} {
		var ids []string
		var err error
		switch tabType {
		case leapmuxv1.TabType_TAB_TYPE_AGENT:
			agents, err = queries.ListHostedAgentIDsForTabSync(ctx)
			for _, row := range agents {
				if _, fenced := excluded[tabType][row.RootID]; !fenced {
					ids = append(ids, row.AgentID)
				}
			}
		case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			ids, err = queries.ListAllOpenTerminalIDs(ctx)
		case leapmuxv1.TabType_TAB_TYPE_FILE,
			leapmuxv1.TabType_TAB_TYPE_IMAGE,
			leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
			leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
			leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
			leapmuxv1.TabType_TAB_TYPE_BROWSER,
			leapmuxv1.TabType_TAB_TYPE_USAGE,
			leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
			leapmuxv1.TabType_TAB_TYPE_MEMORY,
			leapmuxv1.TabType_TAB_TYPE_AUTOMATION,
			leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT,
			leapmuxv1.TabType_TAB_TYPE_OVERVIEW,
			leapmuxv1.TabType_TAB_TYPE_SEARCH,
			leapmuxv1.TabType_TAB_TYPE_COMPUTER:
			// Worker publication supplies the canonical worker_id for payload tabs.
			// The validator requires it on live tabs, so layout_tabs includes
			// them and ListOwnedByWorker returns them across tab types. Omitting this
			// case tombstoned every FILE tab on the Worker on every reconnect.
			//
			// The payload table uses (user_id, tab_id). Scope these rows to the owner.
			// ClearState removes credentials.json while worker.db persists, so another
			// owner's rows can outlive deregistration.
			//
			// Report the stored kind. An incorrect kind leaves the corresponding
			// captured canonical record unreported, so inventory completion could
			// retire it.
			ids = payloadIDs[tabType]
		case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
			// Not a hostable tab type; nothing to report.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list %s ids: %w", tabType, err)
		}
		for _, id := range ids {
			if _, fenced := excluded[tabType][id]; fenced {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			tabs = append(tabs, &leapmuxv1.TabIdent{TabType: tabType, TabId: id})
		}
	}

	return &TabSnapshot{WorkerTabInventory: &leapmuxv1.WorkerTabInventory{Tabs: tabs, ClosingTabs: closing}, agents: agents}, nil
}

// payloadTabIDsByType returns owner's tab ids grouped by payload-backed kind,
// from ONE read of the table. Rows belonging to a different user are dropped.
// See the FILE/IMAGE branch of BuildTabSync for why the owner filter matters.
//
// Grouped rather than filtered per kind: the caller asks once per TabType, and
// re-reading the whole table for each one scanned every IMAGE row to answer for
// FILE and every FILE row to answer for IMAGE.
func payloadTabIDsByType(ctx context.Context, queries *db.Queries, owner userid.UserID) (map[leapmuxv1.TabType][]string, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return map[leapmuxv1.TabType][]string{}, nil
	}
	rows, err := queries.ListWorkerTabPayloadIDsByUser(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	ids := make(map[leapmuxv1.TabType][]string)
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tabType := leapmuxv1.TabType(row.TabType)
		ids[tabType] = append(ids[tabType], row.TabID)
	}
	return ids, nil
}

// encryptionModeString maps the validated Worker mode to the SSH launch flag.
func encryptionModeString(mode leapmuxv1.EncryptionMode) string {
	name, err := workerconfig.EncryptionModeName(mode)
	if err != nil {
		panic(err)
	}
	return name
}

// newBrowserManager builds the manager of the Worker's BROWSER tabs from the
// browser flags. egress is the Worker's one browser egress dialer. siblings
// opens the route of a session whose tab specifies a network Worker. Without
// a pin store, routed sessions are unavailable.
func newBrowserManager(p Params, svc *service.Service, egress *browser.EgressDialer, siblings *crossworker.Client, sharedRecorder *mediarecord.Recorder) *browser.Manager {
	settings := p.Browser
	var openRoute browser.OpenRouteFunc
	if siblings != nil {
		openRoute = openTunnelRoute(siblings)
	}
	m, err := browser.NewManager(browser.ManagerConfig{
		Locate: browser.LocateConfig{
			ExplicitPath:  settings.Executable,
			DataDir:       p.DataDir,
			AllowDownload: settings.Download,
		},
		IdleTimeout: settings.IdleTimeout,
		MaxSessions: settings.MaxSessions,
		NoSandbox:   settings.NoSandbox,
		Window:      settings.Window,
		Clock:       p.Client.Clock(),
		Dialer:      egress,
		OpenRoute:   openRoute,
		// The service writes the page URL and title from its session's changes.
		OnSessionChange: svc.BrowserSessionChanged,
		LiveTabIDs:      browserLiveTabIDs(svc.Queries),
		// The service notifies the user of a handoff and clears it when it ends.
		OnHandoff:      svc.BrowserHandoffRequested,
		OnHandoffEnded: svc.BrowserHandoffEnded,
		Recorder:       sharedRecorder,
	})
	if err != nil {
		panic(fmt.Sprintf("bootstrap: browser manager: %v", err))
	}
	return m
}

// openTunnelRoute opens the route of a routed browser session: one tunnel
// session to the network Worker, as the user, on a channel of its own.
func openTunnelRoute(siblings *crossworker.Client) browser.OpenRouteFunc {
	return func(ctx context.Context, userID userid.UserID, networkWorkerID string) (browser.Route, error) {
		session, err := siblings.OpenTunnelSession(ctx, networkWorkerID, userID)
		if err != nil {
			return nil, err
		}
		return tunnelRoute{session: session}, nil
	}
}

// tunnelRoute is a browser.Route over one tunnel session to the network
// Worker. Each connection is a browser egress dial: the network Worker applies
// the browser egress policy and states the class of the address that it
// reached. A *tunnel.Conn is a net.Conn, as the tab tunnels already use it.
type tunnelRoute struct {
	session *crossworker.TunnelSession
}

func (r tunnelRoute) Dial(ctx context.Context, host string, port uint16, pin browser.EgressPin) (net.Conn, browser.EgressPin, error) {
	egress := &leapmuxv1.BrowserTunnelEgress{RequiredClass: pin.Class.TunnelAddressClass()}
	if pin.LoopbackAddress.IsValid() {
		egress.RequiredLoopbackAddress = pin.LoopbackAddress.String()
	}
	conn, err := r.session.DialWithOptions(ctx, host, uint32(port), tunnel.DialOptions{BrowserEgress: egress})
	if err != nil {
		return nil, browser.EgressPin{}, err
	}
	return conn, browser.EgressPin{
		Class:           browser.AddressClassOfTunnel(conn.AddressClass()),
		LoopbackAddress: conn.LoopbackAddress(),
	}, nil
}

func (r tunnelRoute) Done() <-chan struct{} { return r.session.Done() }

func (r tunnelRoute) Close() { r.session.Close() }

func newMessagingActionResolver(selfWorkerID string, svc *service.Service, siblings *crossworker.Client) messaging.Resolver {
	return func(ctx context.Context, targetWorkerID string, req *leapmuxv1.ResolveMessagingActionRequest) (*leapmuxv1.ResolveMessagingActionResponse, error) {
		if targetWorkerID == selfWorkerID {
			return svc.ResolveLocalMessagingAction(ctx, req)
		}
		if siblings == nil {
			return nil, errors.New("cross-worker client unavailable")
		}
		owner := svc.RegisteredBy()
		if owner.IsZero() {
			return nil, errors.New("worker owner unknown")
		}
		payload, err := proto.Marshal(req)
		if err != nil {
			return nil, err
		}
		data, err := siblings.CallInner(ctx, targetWorkerID, owner, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
			Payload: payload,
		})
		if err != nil {
			if rpcErr, ok := errors.AsType[*channelwire.RPCError](err); ok {
				switch codes.Code(rpcErr.Code) {
				case codes.PermissionDenied, codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
					return nil, messaging.Refusal{}
				default:
				}
			}
			return nil, err
		}
		var reply leapmuxv1.ResolveMessagingActionResponse
		if err := proto.Unmarshal(data, &reply); err != nil {
			return nil, err
		}
		return &reply, nil
	}
}

// browserLiveTabIDs lists the tabs that have a BROWSER payload row, of every
// user: the browser manager's start removes the per-tab directories of every
// other tab.
func browserLiveTabIDs(queries *db.Queries) func(ctx context.Context) (map[string]struct{}, error) {
	return func(ctx context.Context) (map[string]struct{}, error) {
		return liveTabIDs(ctx, queries, leapmuxv1.TabType_TAB_TYPE_BROWSER)
	}
}

// liveTabIDs returns the IDs of the tabs that have a payload row of tabType.
func liveTabIDs(ctx context.Context, queries *db.Queries, tabType leapmuxv1.TabType) (map[string]struct{}, error) {
	tabIDs, err := queries.ListWorkerTabPayloadIDsByType(ctx, int64(tabType))
	if err != nil {
		return nil, err
	}
	live := make(map[string]struct{}, len(tabIDs))
	for _, tabID := range tabIDs {
		live[tabID] = struct{}{}
	}
	return live, nil
}

// reapOrphanMediaRecordings removes recordings whose kind and tab ID have no
// matching Worker tab payload. Preserve both kinds if either query fails.
func reapOrphanMediaRecordings(ctx context.Context, queries *db.Queries, recorder *mediarecord.Recorder) {
	liveByKind := make(map[mediarecord.Kind]map[string]struct{})
	for _, kind := range []struct {
		kind    mediarecord.Kind
		tabType leapmuxv1.TabType
	}{
		{mediarecord.BrowserKind, leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{mediarecord.ComputerKind, leapmuxv1.TabType_TAB_TYPE_COMPUTER},
	} {
		live, err := liveTabIDs(ctx, queries, kind.tabType)
		if err != nil {
			slog.Warn("mediarecord: list live tabs for recording cleanup", "tab_type", kind.tabType, "error", err)
			return
		}
		liveByKind[kind.kind] = live
	}
	for kind, live := range liveByKind {
		recorder.ReapOrphans(kind, live)
	}
}
