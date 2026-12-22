package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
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
//
// A refusal that proves that the Hub holds nothing for the attempt also
// removes the pending record, so that the next run can use a new key. Every
// other failure keeps the record: the Hub can hold the registration. The next
// run then first recovers it, also when that run has another key.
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
		return nil, fmt.Errorf("the Hub URL %q: %w", commandOptions.hubURL, err)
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
		// supersededKey reports that the run recovered an attempt that used
		// another registration key.
		supersededKey bool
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
			if !huburl.Same(pending.HubURL, commandOptions.hubURL) {
				return pendingAtAnotherHubError(cfg, pending)
			}
			return nil
		},
		SupersedesPending: func(pending *config.PendingRegistration) bool {
			return pending.RegKey != expectedKey
		},
		RemovePendingOnRefusal: func(refusal error) bool {
			return errors.Is(refusal, hub.ErrNothingToRecover)
		},
		// The run with the key of the refused attempt has no other key to
		// register with.
		ReplacePendingOnRefusal: func(error) bool { return false },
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
			supersededKey = opts.RecoverOnly
			return regRes, nil
		},
		BeforePendingCleanup: func(hookCtx context.Context, _ *config.State, _ hub.DurableRegistrationOutcome) error {
			saveCtx, cancelSave := context.WithTimeout(context.WithoutCancel(hookCtx), 10*time.Second)
			defer cancelSave()
			if commandOptions.name != "" {
				return workerdb.SaveDisplayName(saveCtx, cfg.DBPath(), commandOptions.name)
			}
			return workerdb.ClearDisplayName(saveCtx, cfg.DBPath())
		},
	})
	if err != nil {
		if registerFailed {
			return nil, registrationFailure(cfg, commandOptions.hubURL, err)
		}
		if registerSucceeded && errors.Is(err, hub.ErrPendingCleanupFailed) {
			return nil, fmt.Errorf(
				"the Worker registered and its credentials were saved, but the pending record %s could not be removed: %w; rerun `leapmux daemon worker register` to finish the cleanup",
				cfg.PendingPath(), err)
		}
		return nil, err
	}

	switch res.Outcome {
	case hub.DurableOutcomeReusedState:
		return nil, alreadyRegisteredError(res.State)
	case hub.DurableOutcomeFinishedCleanup, hub.DurableOutcomeRecoveredPending, hub.DurableOutcomeRegistered:
		if supersededKey {
			_, _ = fmt.Fprintln(out, "The Hub already held a registration from an earlier attempt of this machine. The command finished it and did not use the new registration key. The Worker belongs to the account that created the earlier key.")
		}
		printWorkerRegistration(out, cfg, commandOptions.name)
		if res.Outcome != hub.DurableOutcomeFinishedCleanup {
			printWorkerNextCommands(out, cfg, commandOptions.configFile, []string{"start", "status"}, nil)
		}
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

// pendingAtAnotherHubError refuses to replace the record of an attempt at
// another Hub. The attempt can have succeeded there, and only the user knows
// whether to finish or to abandon it.
func pendingAtAnotherHubError(cfg *config.Config, pending *config.PendingRegistration) error {
	return cli.Newf(cli.CodeConflict,
		"a pending registration for Hub %s exists in %s; its attempt can have succeeded", pending.HubURL, cfg.PendingPath()).
		WithHint("to finish it, run the command with --hub %s and a registration key of that Hub", pending.HubURL).
		WithHint("to abandon it, delete %s, and run this command again", cfg.PendingPath())
}

// registrationFailure adds the next step to a failed registration. Each step
// works with the pending record that the failure left.
func registrationFailure(cfg *config.Config, hubURL string, err error) error {
	failure := cli.FromError(fmt.Errorf("registration: %w", err))
	switch {
	case errors.Is(err, hub.ErrNothingToRecover):
		// A refused key, and a Worker that was removed after its registration,
		// both need a new key. A full account keeps the key valid, and the
		// message of the Hub states what to do.
		if connect.CodeOf(err) != connect.CodeResourceExhausted {
			failure = failure.WithHint("generate a new registration key in the Register Worker dialog of the Hub, and run the command with it")
		}
	case errors.Is(err, hub.ErrRegistrationRefused):
		failure = failure.
			WithHint("this answer does not show whether the Hub registered the machine; check that %s leads to the Hub, and run the same command again", hubURL).
			WithHint("to abandon the attempt, delete %s, and run the command with a new registration key", cfg.PendingPath())
	default:
		failure = failure.WithHint("run the same command again, or run it with a new registration key; LeapMux first finishes a registration that the Hub already accepted")
	}
	return failure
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
