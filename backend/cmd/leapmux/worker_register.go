package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"runtime"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/httpsec"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/util/termsanitize"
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
//  3. Without a key on standard input, the machine shows a code and waits until
//     a user approves it. The approval makes the key of this run valid.
//  4. A pending attempt record -- the identity, the endpoint, the key,
//     and the complete keypair -- is durably published BEFORE the key is
//     used.
//  5. The registration protocol runs, recovering a committed attempt
//     whose response was lost.
//  6. The registered state is durably published, and only then is the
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
	Icon      string `json:"icon,omitempty"`
	Color     string `json:"color,omitempty"`
	HubURL    string `json:"hub_url"`
	StatePath string `json:"state_path"`
	// ApprovedBy is the username that approved this machine. A registration with a key
	// omits it.
	ApprovedBy string `json:"approved_by,omitempty"`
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
		// registerErr is the error of the last registration request. The run can
		// continue after the refusal of an earlier attempt, and then end with
		// another error.
		registerErr       error
		registerSucceeded bool
		// supersededKey reports that the run recovered an attempt that used
		// another registration key.
		supersededKey bool
		approvedBy    string
	)
	suppliedKey := strings.TrimSpace(commandOptions.registrationKey)
	needsApproval := suppliedKey == ""
	effectiveName := commandOptions.name
	effectiveIcon := commandOptions.icon
	if effectiveIcon == "" {
		effectiveIcon = workerdb.DefaultIconForOS(runtime.GOOS)
	}
	effectiveColor := commandOptions.color
	if effectiveColor == leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED {
		effectiveColor = workerdb.RandomWorkerColor()
	}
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
			return !needsApproval && pending.RegKey != suppliedKey
		},
		RemovePendingOnRefusal: func(refusal error) bool {
			return errors.Is(refusal, hub.ErrNothingToRecover)
		},
		// The run with the key of the refused attempt has no other key to
		// register with. A run without a key asks for a new approval, except when the
		// account is full: the Hub would refuse the new key for the same reason.
		ReplacePendingOnRefusal: func(refusal error) bool {
			return needsApproval && errors.Is(refusal, hub.ErrNothingToRecover) && connect.CodeOf(refusal) != connect.CodeResourceExhausted
		},
		AcquireKey: func(acquireCtx context.Context) (string, error) {
			if !needsApproval {
				return suppliedKey, nil
			}
			approved, err := hub.AwaitRegistrationApproval(acquireCtx, endpoint, hub.RegistrationApprovalOptions{
				RequestDeadline: commandOptions.timeout,
				Prompt:          func(prompt hub.RegistrationApprovalPrompt) { printApprovalPrompt(approvalOut(printer), prompt) },
			})
			if err != nil {
				return "", approvalFailure(err)
			}
			approvedBy = termsanitize.SingleLine(approved.ApprovedBy)
			_, _ = fmt.Fprintf(out, "Approved by %s.\n", approvedBy)
			return approved.Key, nil
		},
		RegistrationDeadline: commandOptions.timeout,
		Register: func(regCtx context.Context, ep *hubtransport.Endpoint, opts hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			regRes, regErr := hub.Register(regCtx, ep, opts)
			registerErr = regErr
			if regErr != nil {
				return nil, regErr
			}
			registerSucceeded = true
			supersededKey = opts.RecoverOnly
			return regRes, nil
		},
		BeforePendingCleanup: func(hookCtx context.Context, _ *config.State, outcome hub.DurableRegistrationOutcome) error {
			saveCtx, cancelSave := context.WithTimeout(context.WithoutCancel(hookCtx), 10*time.Second)
			defer cancelSave()
			if outcome == hub.DurableOutcomeFinishedCleanup {
				name, appearance, ensureErr := workerdb.EnsureRegistrationSettings(
					saveCtx,
					cfg.DBPath(),
					runtime.GOOS,
					commandOptions.name,
					commandOptions.icon,
					commandOptions.color,
				)
				if ensureErr != nil {
					return ensureErr
				}
				effectiveName = name
				effectiveIcon = appearance.Icon
				effectiveColor = appearance.Color
				return nil
			}
			return workerdb.SaveRegistrationSettings(saveCtx, cfg.DBPath(), effectiveName, effectiveIcon, effectiveColor)
		},
	})
	if err != nil {
		if registerErr != nil && errors.Is(err, registerErr) {
			return nil, registrationFailure(cfg, commandOptions.hubURL, needsApproval, err)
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
		printWorkerRegistration(out, cfg, effectiveName, effectiveIcon, contracts.WorkerColorSlug[effectiveColor])
		if res.Outcome != hub.DurableOutcomeFinishedCleanup {
			printWorkerNextCommands(out, cfg, commandOptions.configFile, []string{"start", "status"}, nil)
		}
		return &workerRegisterResult{
			Status:    "registered",
			WorkerID:  res.State.WorkerID,
			Name:      effectiveName,
			Icon:      effectiveIcon,
			Color:     contracts.WorkerColorSlug[effectiveColor],
			HubURL:    res.State.HubURL,
			StatePath: cfg.StatePath(), ApprovedBy: approvedBy,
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
		WithHint("to finish it, run the command with --hub %s", pending.HubURL).
		WithHint("to abandon it, delete %s, and run this command again", cfg.PendingPath())
}

// registrationFailure adds the next step to a failed registration. Each step
// works with the pending record that the failure left.
func registrationFailure(cfg *config.Config, hubURL string, needsApproval bool, err error) error {
	failure := cli.FromError(fmt.Errorf("registration: %w", err))
	switch {
	case errors.Is(err, hub.ErrNothingToRecover):
		// A refused key, and a Worker that was removed after its registration,
		// both need a new key. A full account keeps the key valid, and the
		// message of the Hub states what to do.
		switch {
		case connect.CodeOf(err) == connect.CodeResourceExhausted:
		case needsApproval:
			failure = failure.WithHint("run the same command again, and approve the new code")
		default:
			failure = failure.WithHint("create a new key with `leapmux worker key create`, and run the command with it")
		}
	case errors.Is(err, hub.ErrRegistrationRefused):
		failure = failure.
			WithHint("this answer does not show whether the Hub registered the machine; check that %s leads to the Hub, and run the same command again", hubURL).
			WithHint("to abandon the attempt, delete %s, and run the command again", cfg.PendingPath())
	default:
		failure = failure.WithHint("run the same command again; LeapMux first finishes a registration that the Hub already accepted")
	}
	return failure
}

// approvalOut returns where the prompt goes. Machine-readable output takes standard
// output, and the user still needs the code.
func approvalOut(printer *cli.Printer) io.Writer {
	if printer != nil && printer.Format != cli.FormatText {
		return lifecycleErrOut(printer)
	}
	return lifecycleProseOut(printer)
}

// printApprovalPrompt tells the user how to approve this machine. The Hub sends the
// address and the code, so they lose every character that controls the terminal.
func printApprovalPrompt(w io.Writer, prompt hub.RegistrationApprovalPrompt) {
	validity := "1 minute"
	if minutes := int(prompt.ExpiresIn.Round(time.Minute) / time.Minute); minutes > 1 {
		validity = fmt.Sprintf("%d minutes", minutes)
	}
	code, address := termsanitize.SingleLine(prompt.UserCode), termsanitize.SingleLine(prompt.URL)
	if address == "" {
		_, _ = fmt.Fprintf(w, "To approve this machine, open Register Worker in LeapMux, and enter the code:\n\n    Code: %s\n\n", code)
	} else {
		_, _ = fmt.Fprintf(w, `Open this address in a browser %s, and approve this machine:

    %s

    Code: %s

You can also open Register Worker in LeapMux, and enter the code.
`, whereAddressWorks(address), address, code)
	}
	_, _ = fmt.Fprintf(w, "Waiting for the approval. The code expires in %s…\n", validity)
}

// whereAddressWorks states which browser can open the address of an approval. The Hub
// can build the address from the host that this command used, and a loopback host leads
// to the Hub only from this computer.
func whereAddressWorks(address string) string {
	if parsed, err := url.Parse(address); err == nil {
		host := parsed.Hostname()
		if httpsec.IsLocalhostName(host) || net.ParseIP(host).IsLoopback() {
			return "on this computer"
		}
	}
	return "on any device"
}

// approvalFailure adds the next step to an approval that did not happen. Nothing was
// saved, and the Hub holds nothing.
func approvalFailure(err error) error {
	if errors.Is(err, hub.ErrApprovalDenied) || errors.Is(err, hub.ErrApprovalExpired) {
		return cli.FromError(err).WithHint("run the same command again to get a new code")
	}
	return err
}

func printWorkerRegistration(w io.Writer, cfg *config.Config, name, icon, color string) {
	_, _ = fmt.Fprintln(w, "Worker registered.")
	if name != "" {
		_, _ = fmt.Fprintf(w, "Worker name: %s\n", name)
	}
	if icon != "" {
		_, _ = fmt.Fprintf(w, "Worker icon: %s\n", icon)
	}
	if color != "" {
		_, _ = fmt.Fprintf(w, "Worker color: %s\n", color)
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
