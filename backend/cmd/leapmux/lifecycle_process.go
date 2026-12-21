package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hub"
	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/worker/browser"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/worker"
)

// The foreground implementations the lifecycle `run` verb dispatches
// to. Each takes the COMMON runtime's root lease through TakeLease --
// the transfer the plan's ownership contract states -- and the mode's
// prepared configuration.

// runHubForeground runs the Hub under the started runtime.
func runHubForeground(ctx context.Context, runtime *lifecycle.Runtime, cfg *hubconfig.Config) error {
	level, err := logging.ParseLevel(cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("invalid log level: %w", err)
	}
	logging.SetLevel(level)

	// The runtime's root lease becomes the hub's lease here.
	server, err := hub.NewServer(cfg, runtime.TakeLease())
	if err != nil {
		return err
	}
	reportAccessURL(runtime, server.AccessURL())

	// Ready closes INSIDE Serve; watch it concurrently and report the
	// runtime's readiness as the Hub's initialization completes.
	readyCtx, cancelReady := context.WithCancel(ctx)
	readyDone := make(chan struct{})
	go func() {
		defer close(readyDone)
		select {
		case <-server.Ready():
			runtime.SetReadiness(lifecycle.ReadinessReady)
		case <-readyCtx.Done():
		}
	}()
	err = server.Serve(ctx)
	cancelReady()
	<-readyDone
	return err
}

func validateWorkerLaunch(cfg *workerconfig.Config) error {
	if err := cfg.ValidateRuntime(); err != nil {
		return fmt.Errorf("validate runtime configuration: %w", err)
	}
	if _, err := logging.ParseLevel(cfg.LogLevel); err != nil {
		return fmt.Errorf("invalid log level: %w", err)
	}
	_, err := cfg.UsableRegistration()
	return err
}

// runWorkerForeground runs the worker under the started runtime. The
// saved registration is the only credential source; registration lives
// in `leapmux daemon worker register`.
func runWorkerForeground(ctx context.Context, runtime *lifecycle.Runtime, cfg *workerconfig.Config) (result error) {
	if err := cfg.ValidateRuntime(); err != nil {
		return fmt.Errorf("validate runtime configuration: %w", err)
	}
	mode, err := cfg.EncryptionModeProto()
	if err != nil {
		return err
	}
	browserWindow, err := cfg.BrowserWindowEnabled()
	if err != nil {
		return fmt.Errorf("validate runtime configuration: %w", err)
	}
	level, err := logging.ParseLevel(cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("invalid log level: %w", err)
	}
	logging.SetLevel(level)

	// The runtime's root lease transfers into worker.Run, which
	// releases it after the database closes.
	lease := runtime.TakeLease()
	defer func() {
		if err := lease.Close(); err != nil && !errors.Is(result, err) {
			result = errors.Join(result, err)
		}
	}()
	if lease == nil || lease.Mode() != lifecycle.RoleWorker {
		// The runtime acquired the directory under the worker role by
		// construction; this guards a future mode mix-up.
		return errors.New("the runtime's lease is not the worker component's")
	}
	canonical, err := lifecycle.CanonicalDir(cfg.DataDir)
	if err != nil {
		return err
	}
	if canonical != lease.Path() {
		return fmt.Errorf("the worker configuration does not match its held data directory")
	}

	state, err := cfg.LoadState()
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	compositeKey, err := state.UsableKeypair()
	if err != nil {
		return err
	}

	runtime.SetRegistration(lifecycle.RegistrationStatus{
		State:    lifecycle.RegistrationRegistered,
		WorkerID: new(state.WorkerID),
		HubURL:   new(state.HubURL),
	})
	runtime.SetReadiness(lifecycle.ReadinessStarting)
	runtime.SetConnection(lifecycle.ConnectionStatus{State: lifecycle.ConnectionConnecting})

	control := runtime.WorkerControl()
	var setVerifier func(lifecycle.WorkerLifecycleVerifier)
	if control.LaunchKind == v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		setVerifier = func(fn lifecycle.WorkerLifecycleVerifier) {
			if fn == nil {
				runtime.SetWorkerLifecycle(nil)
				return
			}
			runtime.SetWorkerLifecycle(sshworker.ReviewedStopHandler(runtime, exe, fn))
		}
	}
	err = worker.Run(ctx, worker.RunConfig{
		OnLifecycleVerifier: setVerifier,
		WorkerControl:       control,
		SshManaged:          control.SshManaged,
		EphemeralSetup:      control.EphemeralSetup,
		HubURL:              state.HubURL,
		Directory:           lease,
		OnReady: func() {
			runtime.SetReadiness(lifecycle.ReadinessReady)
		},
		OnConnectionState: func(state worker.ConnectionState) {
			kind := lifecycle.ConnectionConnected
			var lastErr *string
			if !state.Connected {
				kind = lifecycle.ConnectionDisconnected
				if state.Err != nil {
					lastErr = new(state.Err.Error())
				}
			}
			runtime.SetConnection(lifecycle.ConnectionStatus{State: kind, LastError: lastErr})
		},
		AuthToken:      state.AuthToken,
		HubAuthorityID: state.HubAuthorityID,
		CompositeKey:   compositeKey,
		WorkerID:       state.WorkerID,
		Name:           cfg.Name,

		DBMaxConns:              cfg.DBMaxConns,
		DBCacheSize:             cfg.DBCacheSize,
		DBMmapSize:              cfg.DBMmapSize,
		MaxIncompleteChunked:    cfg.MaxIncompleteChunked,
		MaxMessageSize:          cfg.MaxMessageSize,
		AgentStartupTimeout:     cfg.AgentStartupTimeout,
		APITimeout:              cfg.APITimeout,
		AgentStartupConcurrency: cfg.AgentStartupConcurrency,
		EncryptionMode:          mode,
		UseLoginShell:           cfg.UseLoginShell,
		SshEnabled:              cfg.SshEnabled,
		Browser: browser.Settings{
			Enabled:     cfg.BrowserEnabled,
			Executable:  cfg.BrowserExecutable,
			Download:    cfg.BrowserDownload,
			IdleTimeout: cfg.BrowserIdleTimeout,
			MaxSessions: cfg.BrowserMaxSessions,
			NoSandbox:   cfg.BrowserNoSandbox,
			Window:      browserWindow,
		},
		ControlCLI:           controlCLIExecutable(),
		OnDeregister:         func() error { return clearDeletedWorkerState(cfg) },
		ReconnectWake:        runtime.ReconnectSignal(),
		OnDisplayNameHandler: runtime.SetDisplayNameHandler,
	})
	return reregistrationAdvice(err)
}

// controlCLIExecutable returns this binary, which serves control commands, so
// the Worker that it runs links it for the processes that the Worker spawns
// (see worker.RunConfig.ControlCLI). Under `go run`, the binary is the build
// that `go run` made, which is the code that the Worker runs, and the Worker
// removes its link at shutdown. It returns "" when the system cannot state the
// executable, and the spawns then get no CLI.
func controlCLIExecutable() string {
	executable, err := os.Executable()
	if err != nil {
		slog.Warn("the executable of this process is unknown, so spawned processes get no control CLI", "error", err)
		return ""
	}
	return executable
}

// runSoloForeground runs the combined instance under the started
// runtime: the prepared entry receives the runtime's root lease.
func runSoloForeground(ctx context.Context, runtime *lifecycle.Runtime, prepared *solo.PreparedConfig) error {
	mode := prepared.Role()
	// The runtime's root lease IS the combined root lease: transfer it
	// into the prepared startup, which owns it through the shutdown.
	root := runtime.TakeLease()
	if root == nil || root.Mode() != mode || root.Path() != prepared.DataDirectory() {
		return errors.Join(fmt.Errorf("the runtime's lease does not match the prepared %s launch", mode), root.Close())
	}

	runtime.SetRegistration(lifecycle.RegistrationStatus{State: lifecycle.RegistrationPending})
	runtime.SetConnection(lifecycle.ConnectionStatus{State: lifecycle.ConnectionConnecting})
	inst, err := solo.StartPrepared(ctx, prepared, root)
	if err != nil {
		return err
	}
	reportAccessURL(runtime, inst.AccessURL())
	return waitCombinedForeground(ctx, runtime, inst)
}

// reportAccessURL publishes the address to open in the lifecycle status,
// where start and status read it, and prints it for the console and the
// attempt log. A Hub without a TCP address has none, and prints nothing.
func reportAccessURL(runtime *lifecycle.Runtime, url string) {
	runtime.SetAccessURL(url)
	if url != "" {
		logging.PrintURL(url)
	}
}

type combinedForegroundInstance interface {
	ObserveStartup() (solo.StartupSnapshot, <-chan struct{})
	Startup() solo.StartupSnapshot
	WaitDone() <-chan struct{}
	Stop() error
}

func waitCombinedForeground(ctx context.Context, runtime *lifecycle.Runtime, inst combinedForegroundInstance) error {
	for {
		snapshot, changed := inst.ObserveStartup()
		reportCombinedStartup(runtime, snapshot)
		select {
		case <-changed:
			continue
		case <-ctx.Done():
		case <-inst.WaitDone():
		}
		err := inst.Stop()
		reportCombinedStartup(runtime, inst.Startup())
		return err
	}
}

func reportCombinedStartup(runtime *lifecycle.Runtime, snapshot solo.StartupSnapshot) {
	switch {
	case snapshot.Failure != nil:
		runtime.SetReadiness(lifecycle.ReadinessFailed)
	case snapshot.WorkerPendingSetup:
		runtime.SetReadiness(lifecycle.ReadinessReadyForSetup)
	case snapshot.WorkerReady:
		runtime.SetReadiness(lifecycle.ReadinessReady)
	default:
		runtime.SetReadiness(lifecycle.ReadinessStarting)
	}
	if snapshot.Registration.State != "" {
		runtime.SetRegistration(snapshot.Registration)
	}
	if snapshot.Connection.State != "" {
		runtime.SetConnection(snapshot.Connection)
	}
}
