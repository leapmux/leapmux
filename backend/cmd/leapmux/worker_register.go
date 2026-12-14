package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/huburl"
)

// registerWorker registers the worker and exits. It never starts the
// worker and never configures a service.
//
// The durable order is the whole design:
//
//  0. The Hub URL parses, so a URL the transport cannot use writes nothing.
//  1. The data directory exists and is owned by this instance.
//  2. The operation lock serializes this command against every other
//     lifecycle command of the same directory.
//  3. A pending attempt record -- the identity, the endpoint, the key,
//     and the complete keypair -- is durably published BEFORE any
//     network request.
//  4. The registration protocol runs, recovering a committed attempt
//     whose response was lost.
//  5. The registered state is durably published, and only then is the
//     pending record removed. A failure in between leaves the pending
//     record as the recovery material of the NEXT run.
type workerRegisterResult struct {
	Status    string `json:"status"`
	WorkerID  string `json:"worker_id"`
	Name      string `json:"name,omitempty"`
	HubURL    string `json:"hub_url"`
	StatePath string `json:"state_path"`
}

func registerWorker(ctx context.Context, printer *cli.Printer, cfg *config.Config, commandOptions workerRegisterOptions, files workerRegistrationFiles, printBanner func(string)) (*workerRegisterResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := lifecycleProseOut(printer)
	if printer == nil || printer.Format == cli.FormatText {
		printBanner("worker")
	}
	logging.Setup()

	// Parse the endpoint before anything is written. A pending record for a
	// URL that the transport cannot use would block the corrected command as
	// a conflicting attempt. Every later request goes to this endpoint: a
	// reused pending record must name the same URL (checked below).
	endpoint, err := hubtransport.New(commandOptions.hubURL)
	if err != nil {
		return nil, fmt.Errorf("hub URL %q: %w", commandOptions.hubURL, err)
	}
	defer endpoint.CloseIdleConnections()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}

	// The data lease and the operation lock together are what the
	// registration changes its credentials under: the lease keeps every
	// other mode and instance out of this directory, the lock keeps
	// every other lifecycle command out of this transaction.
	canonical, err := lifecycle.CanonicalDir(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, canonical), lifecycle.RoleWorker, canonical)
	if err != nil {
		return nil, fmt.Errorf("acquire the data directory: %w", err)
	}
	release, err := lifecycle.OperationLock(canonical)
	if err != nil {
		_ = lease.Close()
		return nil, err
	}
	defer release()
	defer func() { _ = lease.Close() }()

	var (
		registerFailed    bool
		registerSucceeded bool
	)
	expectedKey := strings.TrimSpace(commandOptions.registrationKey)
	res, err := hub.EnsureDurableRegistration(ctx, hub.DurableRegistrationOptions{
		Config:                cfg,
		Store:                 files,
		Endpoint:              endpoint,
		TargetHubURL:          commandOptions.hubURL,
		RejectIncompleteState: true,
		OnExistingStateHubMismatch: func(*config.State) (hub.ExistingStateMismatchAction, error) {
			return hub.ExistingStateMismatchReuse, nil
		},
		VerifyPendingAgreesWithState: true,
		StrictPendingCleanup:         true,
		ValidatePending: func(pending *config.PendingRegistration) error {
			if !huburl.Same(pending.HubURL, commandOptions.hubURL) || pending.RegKey != expectedKey {
				// Never silently replace a conflicting pending identity: the
				// operator must decide whether the old attempt is abandoned.
				return fmt.Errorf(
					"a pending registration for hub %s already exists in %s; it belongs to an attempt that may already have succeeded -- rerun the same command to recover it, or delete the file to abandon it",
					pending.HubURL, cfg.PendingPath())
			}
			return nil
		},
		RetainPendingOnRefusal: true,
		AcquireKey: func(context.Context) (string, error) {
			return commandOptions.registrationKey, nil
		},
		RegistrationDeadline: commandOptions.timeout,
		Register: func(regCtx context.Context, ep *hubtransport.Endpoint, opts hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			regRes, regErr := hub.Register(regCtx, ep, opts)
			if regErr != nil {
				registerFailed = true
				return nil, regErr
			}
			registerSucceeded = true
			return regRes, nil
		},
	})
	if err != nil {
		if registerFailed {
			failure := cli.FromError(fmt.Errorf("registration: %w", err))
			if failure.Code == cli.CodeNotLoggedIn {
				// The registration key is the credential of this call.
				failure = failure.WithHint("generate a new registration key in the Register worker dialog of the Hub, and run the command with it")
			}
			return nil, failure
		}
		if registerSucceeded && errors.Is(err, hub.ErrPendingCleanupFailed) {
			return nil, fmt.Errorf(
				"the worker registered and its credentials were saved, but the pending record %s could not be removed: %w; rerun `leapmux daemon worker register` to finish the cleanup",
				cfg.PendingPath(), err)
		}
		return nil, err
	}

	switch res.Outcome {
	case hub.DurableOutcomeReusedState:
		return nil, alreadyRegisteredError(res.State)
	case hub.DurableOutcomeFinishedCleanup:
		if commandOptions.name != "" {
			if err := saveRegisteredWorkerName(ctx, cfg, commandOptions.name); err != nil {
				return nil, err
			}
		}
		printWorkerRegistration(out, cfg, commandOptions.name)
		return &workerRegisterResult{
			Status:    "registered",
			WorkerID:  res.State.WorkerID,
			Name:      commandOptions.name,
			HubURL:    res.State.HubURL,
			StatePath: cfg.StatePath(),
		}, nil
	case hub.DurableOutcomeRecoveredPending, hub.DurableOutcomeRegistered:
		if commandOptions.name != "" {
			if err := saveRegisteredWorkerName(ctx, cfg, commandOptions.name); err != nil {
				return nil, err
			}
		}
		printWorkerRegistration(out, cfg, commandOptions.name)
		printWorkerNextCommands(out, cfg, commandOptions.configFile, []string{"start", "status"}, nil)
		return &workerRegisterResult{
			Status:    "registered",
			WorkerID:  res.State.WorkerID,
			Name:      commandOptions.name,
			HubURL:    res.State.HubURL,
			StatePath: cfg.StatePath(),
		}, nil
	default:
		return nil, fmt.Errorf("unexpected registration outcome %d", res.Outcome)
	}
}

func saveRegisteredWorkerName(ctx context.Context, cfg *config.Config, name string) (result error) {
	sqlDB, err := workerdb.Open(cfg.DBPath(), sqlitedb.Config{})
	if err != nil {
		return fmt.Errorf("open worker db to save name: %w", err)
	}
	defer func() {
		if closeErr := sqlDB.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close worker db after saving name: %w", closeErr))
		}
	}()
	if err := workerdb.Migrate(ctx, sqlDB); err != nil {
		return fmt.Errorf("migrate worker db to save name: %w", err)
	}
	if err := workerdbqueries.New(sqlDB).SetWorkerDisplayName(ctx, name); err != nil {
		return fmt.Errorf("save worker display name: %w", err)
	}
	return nil
}

func printWorkerRegistration(w io.Writer, cfg *config.Config, name string) {
	_, _ = fmt.Fprintln(w, "Worker registered.")
	if name != "" {
		_, _ = fmt.Fprintf(w, "Worker name: %s\n", name)
	}
	_, _ = fmt.Fprintf(w, "Credentials saved to %s\n", cfg.StatePath())
}

// printWorkerNextCommands prints the commands that act on this Worker next,
// selected by its configuration file and its data directory. A saved service
// adds serviceVerbs. A data directory that cannot be resolved prints nothing,
// because the credential command already succeeded.
func printWorkerNextCommands(w io.Writer, cfg *config.Config, configFile string, verbs, serviceVerbs []string) {
	dataDirectory, err := lifecycle.CanonicalDir(cfg.DataDir)
	if err != nil {
		return
	}
	printSelectedNextCommandsTo(w, "worker", configFile, dataDirectory, nativeController, verbs, serviceVerbs)
}
