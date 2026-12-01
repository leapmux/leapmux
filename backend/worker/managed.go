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

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/drain"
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
	// DataDir holds the Worker's state.json, pending-registration.json,
	// worker.db, and runtime locks.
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
	// MintRegistrationKey mints a one-time Hub registration key when no reusable
	// state.json or pending-registration.json exists.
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
	workerID         string
	cancelRun        context.CancelFunc
	shutdownDeadline *drain.Deadline
	stopOnce         sync.Once
	runDone          chan struct{}
	runErr           error
	inspector        atomic.Pointer[busywork.Inspector]
}

// WorkerID returns the registered Worker ID.
func (m *ManagedInstance) WorkerID() string {
	if m == nil {
		return ""
	}
	return m.workerID
}

// InspectBusyWork returns active agent and terminal work on this Worker.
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
	}

	readyCh := make(chan struct{})
	var readyOnce sync.Once
	runCfg := RunConfig{
		HubEndpoint:      cfg.HubEndpoint,
		Directory:        lease,
		AuthToken:        state.AuthToken,
		CompositeKey:     compositeKey,
		WorkerID:         state.WorkerID,
		Name:             cfg.Name,
		EncryptionMode:   encMode,
		SshEnabled:       cfg.SshEnabled,
		ControlCLI:       cfg.ControlCLI,
		ShutdownDeadline: shutdownDeadline,
		Drained:          func() {},
		OnBusyWorkInspector: func(fn busywork.Inspector) {
			if fn != nil {
				inst.inspector.Store(&fn)
			}
		},
		OnReady: func() {
			readyOnce.Do(func() { close(readyCh) })
		},
		OnConnectionState: cfg.OnConnectionState,
		OnDeregister: func() error {
			clearErr := workerconfig.ClearRegistration(&workerconfig.Config{DataDir: wcfg.DataDir})
			var cbErr error
			if cfg.OnDeregister != nil {
				cbErr = cfg.OnDeregister()
			}
			return errors.Join(clearErr, cbErr)
		},
	}

	leaseTransferred = true
	go func() {
		defer close(inst.runDone)
		inst.runErr = deps.run(runCtx, runCfg)
	}()

	if deps.beforeSelect != nil {
		deps.beforeSelect()
	}

	select {
	case <-readyCh:
		if err := ctx.Err(); err != nil {
			inst.shutdownDeadline.Start()
			inst.cancelRun()
			<-inst.runDone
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
		inst.shutdownDeadline.Start()
		inst.cancelRun()
		<-inst.runDone
		return nil, ctx.Err()
	}
}

func ensureManagedRegistration(
	ctx context.Context,
	wcfg *workerconfig.Config,
	hubURL string,
	cfg ManagedConfig,
	deps managedDeps,
) (*workerconfig.State, *noiseutil.CompositeKeypair, error) {
	// Step 1: Load existing state.json and remove any leftover pending record.
	state, err := wcfg.LoadState()
	if err != nil {
		return nil, nil, fmt.Errorf("load worker state: %w", err)
	}
	if state != nil && state.Registered() {
		if state.HubURL != hubURL {
			return nil, nil, fmt.Errorf("worker state belongs to Hub %q, expected %q", state.HubURL, hubURL)
		}
		ck, keyErr := state.UsableKeypair()
		if keyErr != nil {
			return nil, nil, keyErr
		}
		if rmErr := wcfg.RemovePendingRegistration(); rmErr != nil {
			slog.Warn("failed to remove leftover pending registration", "dir", wcfg.DataDir, "error", rmErr)
		}
		return state, ck, nil
	}

	// Step 2 & 3: Recover an interrupted pending-registration.json before minting
	// a fresh key.
	pending, err := wcfg.LoadPendingRegistration()
	if err != nil {
		return nil, nil, fmt.Errorf("load pending registration: %w", err)
	}
	if pending != nil {
		if pending.HubURL != hubURL {
			return nil, nil, fmt.Errorf("pending registration belongs to Hub %q, expected %q", pending.HubURL, hubURL)
		}
		ck, keyErr := pending.CompositeKeypair()
		if keyErr != nil {
			return nil, nil, fmt.Errorf("restore pending keypair: %w", keyErr)
		}
		regOpts, optErr := hub.RegistrationOptionsFromKeypair(pending.AttemptID, pending.RegKey, ck)
		if optErr != nil {
			return nil, nil, optErr
		}
		regOpts.Deadline = deps.registrationDeadline

		res, regErr := deps.register(ctx, cfg.HubEndpoint, regOpts)
		if regErr == nil {
			st := &workerconfig.State{
				HubURL:      hubURL,
				WorkerID:    res.WorkerID,
				AuthToken:   res.AuthToken,
				KeyMaterial: pending.KeyMaterial,
			}
			if saveErr := wcfg.SaveState(st); saveErr != nil {
				return nil, nil, fmt.Errorf("save recovered worker state: %w", saveErr)
			}
			if rmErr := wcfg.RemovePendingRegistration(); rmErr != nil {
				slog.Warn("failed to remove recovered pending registration", "dir", wcfg.DataDir, "error", rmErr)
			}
			return st, ck, nil
		}
		if errors.Is(regErr, hub.ErrRegistrationRefused) {
			if rmErr := wcfg.RemovePendingRegistration(); rmErr != nil {
				slog.Warn("failed to remove refused pending registration", "dir", wcfg.DataDir, "error", rmErr)
			}
			revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, pending.RegKey, deps.revokeTimeout)
			code := connect.CodeOf(regErr)
			if code != connect.CodeUnauthenticated && code != connect.CodeFailedPrecondition {
				return nil, nil, regErr
			}
			// Expired/consumed key or orphaned attempt: fall through to mint fresh.
		} else {
			// Retain pending-registration.json and its key so a retry can reclaim
			// a committed Worker via RecoverRegistration.
			return nil, nil, regErr
		}
	}

	// Step 4: Mint a new registration key, persist pending-registration.json
	// before calling the Hub, and save state.json on success.
	if cfg.MintRegistrationKey == nil {
		return nil, nil, errors.New("worker: ManagedConfig.MintRegistrationKey is required to register this worker")
	}
	regKey, err := cfg.MintRegistrationKey(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("mint registration key: %w", err)
	}
	regKey = strings.TrimSpace(regKey)
	if regKey == "" {
		return nil, nil, errors.New("mint registration key returned an empty key")
	}

	attemptID, err := lifecycle.NewAttemptID()
	if err != nil {
		revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, regKey, deps.revokeTimeout)
		return nil, nil, fmt.Errorf("generate registration attempt id: %w", err)
	}
	newPending := &workerconfig.PendingRegistration{
		AttemptID: attemptID,
		HubURL:    hubURL,
		RegKey:    regKey,
	}
	ck, err := newPending.GenerateKeypair()
	if err != nil {
		revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, regKey, deps.revokeTimeout)
		return nil, nil, fmt.Errorf("generate worker keypair: %w", err)
	}
	if err := deps.savePending(wcfg, newPending); err != nil {
		revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, regKey, deps.revokeTimeout)
		return nil, nil, fmt.Errorf("save pending registration: %w", err)
	}
	regOpts, err := hub.RegistrationOptionsFromKeypair(attemptID, regKey, ck)
	if err != nil {
		_ = wcfg.RemovePendingRegistration()
		revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, regKey, deps.revokeTimeout)
		return nil, nil, err
	}
	regOpts.Deadline = deps.registrationDeadline

	res, regErr := deps.register(ctx, cfg.HubEndpoint, regOpts)
	if regErr != nil {
		if errors.Is(regErr, hub.ErrRegistrationRefused) {
			if rmErr := wcfg.RemovePendingRegistration(); rmErr != nil {
				slog.Warn("failed to remove refused pending registration", "dir", wcfg.DataDir, "error", rmErr)
			}
			revokeRegistrationKeyBestEffort(cfg.RevokeRegistrationKey, regKey, deps.revokeTimeout)
		}
		return nil, nil, regErr
	}

	st := &workerconfig.State{
		HubURL:      hubURL,
		WorkerID:    res.WorkerID,
		AuthToken:   res.AuthToken,
		KeyMaterial: newPending.KeyMaterial,
	}
	if err := wcfg.SaveState(st); err != nil {
		return nil, nil, fmt.Errorf("save worker state: %w", err)
	}
	if rmErr := wcfg.RemovePendingRegistration(); rmErr != nil {
		slog.Warn("failed to remove completed pending registration", "dir", wcfg.DataDir, "error", rmErr)
	}
	return st, ck, nil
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
