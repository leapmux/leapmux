package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/worker/browser"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/worker/busywork"
)

const (
	managedRegistrationTimeout = 30 * time.Second
	managedRevokeKeyTimeout    = 10 * time.Second
)

// ManagedConfig configures an in-process managed Worker started through
// StartManaged. It exposes only public types so external modules such as
// desktop/go can embed a standalone Worker without importing internal packages.
type ManagedConfig struct {
	InstanceID string
	// DataDir holds the Worker's credentials.json, worker.db, and directory
	// ownership lock (pending-registration.json lives in its paired state dir).
	DataDir string
	// HubEndpoint is the cookie-free Hub transport endpoint. The Hub URL is
	// derived from HubEndpoint.URL().
	HubEndpoint *hubtransport.Endpoint
	// Name sets the Worker display name (empty falls back to LEAPMUX_WORKER_NAME
	// or the host name).
	Name string
	// ControlCLI is the absolute path of the bundled leapmux CLI executable.
	ControlCLI string
	// EncryptionMode sets the E2EE channel encryption mode. Unspecified defaults
	// to ENCRYPTION_MODE_POST_QUANTUM.
	EncryptionMode leapmuxv1.EncryptionMode
	// SshEnabled enables Worker-hosted SshHostService supervision.
	SshEnabled bool
	// RefuseWorkerCalls refuses the calls of the agents and terminals that run on
	// the owner's other Workers. It is the value at the start;
	// ManagedInstance.SetRefuseWorkerCalls changes it while the Worker runs.
	RefuseWorkerCalls bool
	// SshAuthBroker, when non-nil, wires the Desktop sidecar's interactive SSH
	// authentication broker into the managed Worker's SSH supervisor.
	SshAuthBroker sshworker.InteractiveAuthBroker
	// MintRegistrationKey mints a one-time Hub registration key when no reusable
	// credentials.json or pending-registration.json exists.
	MintRegistrationKey func(ctx context.Context) (registrationKey string, err error)
	// RevokeRegistrationKey revokes a minted key best-effort when registration
	// fails before reaching the Hub or after a permanent Hub refusal.
	RevokeRegistrationKey func(ctx context.Context, registrationKey string) error
	// OnConnectionState reports Hub connection transitions.
	OnConnectionState func(ConnectionState)
	// OnDeregister runs after local registration files are cleared when the Hub
	// permanently deregisters or deletes this Worker.
	OnDeregister func() error
}

// ManagedInstance represents a running managed Worker started by StartManaged.
type ManagedInstance struct {
	verifier         atomic.Pointer[lifecycle.WorkerLifecycleVerifier]
	workerID         string
	cancelRun        context.CancelFunc
	shutdownDeadline *drain.Deadline
	stopOnce         sync.Once
	runDone          chan struct{}
	reconnectWake    chan struct{}
	runErr           error
	inspector        atomic.Pointer[busywork.Inspector]
	setRefuseCalls   atomic.Pointer[func(refuse bool)]
}

// WorkerID returns the registered Worker ID.
func (m *ManagedInstance) WorkerID() string {
	if m == nil {
		return ""
	}
	return m.workerID
}

// WakeReconnect requests an immediate Hub retry. Concurrent requests share
// one pending wake. Only this instance's runner can consume it.
func (m *ManagedInstance) WakeReconnect() {
	if m == nil {
		return
	}
	select {
	case <-m.runDone:
		return
	default:
	}
	select {
	case m.reconnectWake <- struct{}{}:
	default:
	}
}

// SetRefuseWorkerCalls changes ManagedConfig.RefuseWorkerCalls while the Worker
// runs. It ends no agent and no terminal of this Worker. A refusal ends the
// channels that the owner's other Workers hold open.
func (m *ManagedInstance) SetRefuseWorkerCalls(refuse bool) {
	if m == nil {
		return
	}
	if set := m.setRefuseCalls.Load(); set != nil {
		(*set)(refuse)
	}
}

// InspectBusyWork returns active agent, terminal, and side chat work on this Worker.
func (m *ManagedInstance) InspectBusyWork(ctx context.Context) busywork.Snapshot {
	if m == nil {
		return busywork.Snapshot{}
	}
	fn := m.inspector.Load()
	if fn == nil || *fn == nil {
		return busywork.Snapshot{}
	}
	return (*fn)(ctx)
}

// Stop requests graceful Worker shutdown, waits until worker.Run releases its
// database and DirectoryLease, and returns worker.Run's final error. Safe to
// call concurrently or repeatedly.
func (m *ManagedInstance) Stop() error {
	if m == nil {
		return nil
	}
	m.stopOnce.Do(func() {
		m.shutdownDeadline.Start()
		m.cancelRun()
	})
	<-m.runDone
	return m.runErr
}

// Wait blocks until the managed Worker exits and releases its DirectoryLease.
func (m *ManagedInstance) Wait() error {
	if m == nil {
		return nil
	}
	<-m.runDone
	return m.runErr
}

type managedDeps struct {
	register             func(ctx context.Context, endpoint *hubtransport.Endpoint, opts hub.RegistrationOptions) (*hub.RegistrationResult, error)
	run                  func(ctx context.Context, cfg RunConfig) error
	savePending          func(wcfg *workerconfig.Config, p *workerconfig.PendingRegistration) error
	beforeSelect         func()
	registrationDeadline time.Duration
	revokeTimeout        time.Duration
}

func defaultManagedDeps() managedDeps {
	return managedDeps{
		register: hub.Register,
		run:      Run,
		savePending: func(wcfg *workerconfig.Config, p *workerconfig.PendingRegistration) error {
			return wcfg.SavePendingRegistration(p)
		},
		registrationDeadline: managedRegistrationTimeout,
		revokeTimeout:        managedRevokeKeyTimeout,
	}
}

// StartManaged acquires the Worker directory lease, loads or registers Worker
// credentials with pending-registration recovery, launches worker.Run in the
// background, and waits until the Worker is locally ready.
func StartManaged(ctx context.Context, cfg ManagedConfig) (*ManagedInstance, error) {
	return startManaged(ctx, cfg, defaultManagedDeps())
}

func startManaged(ctx context.Context, cfg ManagedConfig, deps managedDeps) (*ManagedInstance, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		return nil, errors.New("worker: ManagedConfig.DataDir is required")
	}
	if cfg.HubEndpoint == nil {
		return nil, errors.New("worker: ManagedConfig.HubEndpoint is required")
	}
	hubURL := strings.TrimSpace(cfg.HubEndpoint.URL())
	if hubURL == "" {
		return nil, errors.New("worker: ManagedConfig.HubEndpoint has an empty URL")
	}
	encMode := cfg.EncryptionMode
	if encMode == leapmuxv1.EncryptionMode_ENCRYPTION_MODE_UNSPECIFIED {
		encMode = leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM
	}
	if _, err := noiseutil.ProtocolNameForMode(encMode); err != nil {
		return nil, fmt.Errorf("worker: invalid ManagedConfig.EncryptionMode: %w", err)
	}
	if deps.registrationDeadline <= 0 {
		deps.registrationDeadline = managedRegistrationTimeout
	}
	if deps.revokeTimeout <= 0 {
		deps.revokeTimeout = managedRevokeKeyTimeout
	}

	canonical, err := lifecycle.CanonicalDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("worker: canonicalize data directory %s: %w", dataDir, err)
	}
	lease, err := lifecycle.AcquireDirectory(
		lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, canonical),
		lifecycle.RoleWorker,
		canonical,
	)
	if err != nil {
		return nil, err
	}
	leaseTransferred := false
	defer func() {
		if !leaseTransferred {
			_ = lease.Close()
		}
	}()

	wcfg := &workerconfig.Config{DataDir: lease.Path()}
	state, compositeKey, err := ensureManagedRegistration(ctx, wcfg, hubURL, cfg, deps)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	runCtx, cancelRun := context.WithCancel(context.WithoutCancel(ctx))
	shutdownDeadline := drain.NewDeadline(quartz.NewReal(), lifecycle.ShutdownDrainTimeout)
	inst := &ManagedInstance{
		workerID:         state.WorkerID,
		cancelRun:        cancelRun,
		shutdownDeadline: shutdownDeadline,
		runDone:          make(chan struct{}),
		reconnectWake:    make(chan struct{}, 1),
	}

	readyCh := make(chan struct{})
	var readyOnce sync.Once
	// Capture only the fields needed by OnDeregister so the long-lived closure
	// does not retain ManagedConfig's registration callbacks or *workerconfig.Config.
	leaseDataDir := wcfg.DataDir
	onDeregister := cfg.OnDeregister
	// The Desktop's local Worker runs on the user's own machine, so its
	// browser gives each page a window that the user can show
	// (--browser-window auto).
	browserSettings := browser.DefaultSettings()
	browserSettings.Window = workerconfig.BrowserWindowAuto.Enabled(true)
	runCfg := RunConfig{
		WorkerControl: lifecycle.WorkerControl{LaunchKind: leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: cfg.InstanceID},
		OnLifecycleVerifier: func(fn lifecycle.WorkerLifecycleVerifier) {
			if fn == nil {
				inst.verifier.Store(nil)
			} else {
				inst.verifier.Store(&fn)
			}
		},
		HubEndpoint:          cfg.HubEndpoint,
		Directory:            lease,
		AuthToken:            state.AuthToken,
		HubAuthorityID:       state.HubAuthorityID,
		CompositeKey:         compositeKey,
		WorkerID:             state.WorkerID,
		Name:                 cfg.Name,
		EncryptionMode:       encMode,
		UseLoginShell:        true,
		SshEnabled:           cfg.SshEnabled,
		RefuseWorkerCalls:    cfg.RefuseWorkerCalls,
		OnWorkerCallsHandler: func(set func(refuse bool)) { inst.setRefuseCalls.Store(&set) },
		SshAuthBroker:        cfg.SshAuthBroker,
		Browser:              browserSettings,
		ModelCatalog:         modelcatalog.DefaultSettings(),
		ControlCLI:           cfg.ControlCLI,
		ShutdownDeadline:     shutdownDeadline,
		Drained:              func() {},
		OnBusyWorkInspector: func(fn busywork.Inspector) {
			if fn != nil {
				inst.inspector.Store(&fn)
			}
		},
		OnReady: func() {
			readyOnce.Do(func() { close(readyCh) })
		},
		ReconnectWake:     inst.reconnectWake,
		OnConnectionState: cfg.OnConnectionState,
		OnDeregister: func() error {
			clearErr := workerconfig.ClearRegistration(&workerconfig.Config{DataDir: leaseDataDir})
			var cbErr error
			if onDeregister != nil {
				cbErr = onDeregister()
			}
			return errors.Join(clearErr, cbErr)
		},
	}

	leaseTransferred = true
	runFn := deps.run
	go func() {
		defer close(inst.runDone)
		inst.runErr = runFn(runCtx, runCfg)
	}()

	if deps.beforeSelect != nil {
		deps.beforeSelect()
	}

	select {
	case <-readyCh:
		if err := ctx.Err(); err != nil {
			_ = inst.Stop()
			return nil, err
		}
		return inst, nil
	case <-inst.runDone:
		inst.cancelRun()
		if inst.runErr != nil {
			return nil, inst.runErr
		}
		return nil, errors.New("worker exited before becoming ready")
	case <-ctx.Done():
		_ = inst.Stop()
		return nil, ctx.Err()
	}
}

type managedRegistrationStore struct {
	*workerconfig.Config
	savePending func(wcfg *workerconfig.Config, p *workerconfig.PendingRegistration) error
}

func (s managedRegistrationStore) SavePendingRegistration(p *workerconfig.PendingRegistration) error {
	if s.savePending != nil {
		return s.savePending(s.Config, p)
	}
	return s.Config.SavePendingRegistration(p)
}

func ensureManagedRegistration(
	ctx context.Context,
	wcfg *workerconfig.Config,
	hubURL string,
	cfg ManagedConfig,
	deps managedDeps,
) (*workerconfig.State, *noiseutil.CompositeKeypair, error) {
	res, err := hub.EnsureDurableRegistration(ctx, hub.DurableRegistrationOptions{
		Config:               wcfg,
		Store:                managedRegistrationStore{Config: wcfg, savePending: deps.savePending},
		Endpoint:             cfg.HubEndpoint,
		TargetHubURL:         hubURL,
		SameHubURL:           huburl.Same,
		RequireUsableKeypair: true,
		AcquireKey: func(acquireCtx context.Context) (string, error) {
			if cfg.MintRegistrationKey == nil {
				return "", errors.New("worker: ManagedConfig.MintRegistrationKey is required to register this worker")
			}
			regKey, mintErr := cfg.MintRegistrationKey(acquireCtx)
			if mintErr != nil {
				return "", fmt.Errorf("mint registration key: %w", mintErr)
			}
			regKey = strings.TrimSpace(regKey)
			if regKey == "" {
				return "", errors.New("mint registration key returned an empty key")
			}
			return regKey, nil
		},
		OnRefusedKey: func(_ context.Context, key string, _ error) {
			revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, key, deps.revokeTimeout)
		},
		RegistrationDeadline: deps.registrationDeadline,
		Register:             deps.register,
	})
	if err != nil {
		return nil, nil, err
	}
	return res.State, res.CompositeKey, nil
}

func revokeRegistrationKeyBestEffort(
	revoke func(ctx context.Context, registrationKey string) error,
	key string,
	timeout time.Duration,
) {
	if revoke == nil || key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := revoke(ctx, key); err != nil {
		slog.Warn("failed to revoke registration key", "error", err)
	}
}

func (m *ManagedInstance) AdmitReviewedStop(ctx context.Context, reviewID string, admit func() error) error {
	fn := m.verifier.Load()
	if fn == nil {
		return lifecycle.ErrInstanceStopping
	}
	_, err := (*fn)(ctx, reviewID, "", leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP, admit)
	return err
}
