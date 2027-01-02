package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/lifecycle"
)

func validateLifecycleSelection(configuration *lifecycleConfiguration) error {
	return lifecycle.ValidateDirectorySelection(configuration.role, configuration.dataDirectory)
}

func observeLifecycleModeWithController(ctx context.Context, configuration *lifecycleConfiguration, newController nativeControllerFactory) (lifecycle.Status, error) {
	if err := validateLifecycleSelection(configuration); err != nil {
		return lifecycle.Status{}, err
	}
	status, observeErr := lifecycle.Observe(ctx, configuration.dataDirectory)
	if observeErr != nil && !errors.Is(observeErr, lifecycle.ErrUnresponsive) {
		status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{Kind: "error", Title: "Runtime observation", Body: observeErr.Error()})
	}
	if status.Mode == nil {
		status.Mode = new(configuration.role.String())
	}
	if status.InstanceID == nil {
		status.InstanceID = new(lifecycle.NewInstanceID(lifecycle.CurrentAccountID(), configuration.role, configuration.dataDirectory).String())
	}
	if configuration.role == lifecycle.RoleWorker {
		registration, registrationErr := configuration.readRegistration()
		status.Registration = registration
		if registrationErr != nil {
			status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{
				Kind: "error", Title: "Saved registration", Body: registrationErr.Error(),
			})
		}
	}
	if directory := configuration.workerDataDirectory(); directory != "" {
		digest, digestErr := savedWorkerKeyDigest(directory)
		status.WorkerKeySHA256 = digest
		// The registration above already reports the unusable credentials of a
		// Worker. Solo and dev report no registration, so this is their report.
		if digestErr != nil && configuration.role != lifecycle.RoleWorker {
			status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{
				Kind: "error", Title: "Worker key", Body: digestErr.Error(),
			})
		}
	}
	status, nativeErr := reconcileNativeStatus(ctx, configuration.role, configuration.dataDirectory, status, newController)
	observeErr = errors.Join(observeErr, nativeErr)
	if configuration.role == lifecycle.RoleWorker && observeErr == nil && (status.Process.State == lifecycle.ProcessStopped || status.Process.State == lifecycle.ProcessFailed || status.Process.State == lifecycle.ProcessStarting) {
		supervised, err := lifecycle.ProbeLockAt(lifecycle.PathsOf(configuration.dataDirectory).WorkerSupervisorLock())
		if err != nil {
			return status, err
		}
		if supervised {
			if status.Attempt.Error != nil {
				appendFailureDiagnostics(&status, "Previous Worker attempt failed", "Previous Worker attempt log")
			}
			status.Process = lifecycle.ProcessStatus{State: lifecycle.ProcessStarting}
			status.Readiness = new(lifecycle.ReadinessStarting)
			status.Attempt = lifecycle.AttemptStatus{}
			status.URL = nil
		}
	}
	if status.Process.State == lifecycle.ProcessFailed {
		appendFailureDiagnostics(&status, "Process failed", "Recent process logs")
	}
	return status, observeErr
}

func appendFailureDiagnostics(status *lifecycle.Status, failureTitle, logTitle string) {
	if status.Attempt.Error != nil {
		status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{
			Kind: "error", Title: failureTitle, Body: *status.Attempt.Error,
		})
	}
	if status.Attempt.LogPath != nil {
		excerpt, excerptErr := lifecycle.ReadExcerpt(*status.Attempt.LogPath)
		if excerptErr != nil {
			status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{
				Kind: "error", Title: "Read process log", Body: excerptErr.Error(), Source: status.Attempt.LogPath,
			})
		} else if excerpt != "" {
			status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{
				Kind: "log", Title: logTitle, Body: excerpt, Source: status.Attempt.LogPath,
			})
		}
	}
}

func reconcileNativeStatus(ctx context.Context, role lifecycle.Role, root string, status lifecycle.Status, newController nativeControllerFactory) (lifecycle.Status, error) {
	controller, err := newController(role.String(), root)
	if err != nil {
		return status, err
	}
	spec, err := controller.ReadSpec()
	if errors.Is(err, os.ErrNotExist) {
		status.Configured, status.Startup = false, nil
		return status, nil
	}
	var native servicelaunch.NativeStatus
	if err == nil {
		status.Startup = new(spec.Startup)
		var launch servicelaunch.LaunchSpec
		launch, err = servicelaunch.LaunchSpecFromService(spec)
		if err == nil {
			native, err = controller.Manager.Inspect(ctx, launch)
		}
	}
	status.Configured = err == nil && native.Installed && native.DefinitionMatches
	if err != nil {
		status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{Kind: "error", Title: "Native configuration", Body: err.Error()})
		return status, err
	}
	if !native.Installed {
		status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{Kind: "native", Title: "Native configuration", Body: "The native definition is missing. Run enable to repair the saved configuration."})
	} else if !native.DefinitionMatches {
		status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{Kind: "native", Title: "Native configuration", Body: "The native definition differs from the saved configuration. Run enable to repair it."})
	}
	// A live application owns its readiness and shutdown state. Native evidence
	// describes startup only while no application holds the runtime lock.
	if status.Process.State == lifecycle.ProcessStopped || status.Process.State == lifecycle.ProcessFailed {
		if native.Running {
			status.Process.State = lifecycle.ProcessStarting
			status.Readiness = new(lifecycle.ReadinessStarting)
			if native.PID > 0 {
				status.Process.PID = new(native.PID)
			}
		} else if native.Failure != "" {
			status.Process.State = lifecycle.ProcessFailed
			status.Readiness = new(lifecycle.ReadinessFailed)
			status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{Kind: "native", Title: "Native startup failure", Body: native.Failure})
			return status, fmt.Errorf("%w: %s", errNativeStartupFailed, native.Failure)
		}
	}
	return status, nil
}

// errStoppedExit and errUnresponsiveExit carry the exit statuses of `status`:
// cli.ExitStopped (8) for a stopped instance (distinct from ExitAuth = 3),
// and 1 for one that failed or does not answer. The report already printed,
// so the root prints nothing more.
var (
	errNativeStartupFailed = errors.New("native startup failed")
	errStoppedExit         = &cli.ExitStatus{Code: cli.ExitStopped}
	errUnresponsiveExit    = &cli.ExitStatus{Code: 1}
)

// executeModeStatus reports process state and relevant diagnostics. Exit
// code 8 (cli.ExitStopped) reports a stopped instance. A registered,
// disconnected worker remains running and returns exit code 0.
func executeModeStatus(ctx context.Context, printer *cli.Printer, line lifecycleCommandLine, deps modeDependencies) error {
	mode := line.mode()
	configuration, options, err := openLifecycleCommand(printer, line, deps)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, options.timeout)
	defer cancel()
	status, observeErr := observeLifecycleModeWithController(ctx, configuration, deps.controller)
	addServicePermissions(ctx, &status, configuration, deps)
	if printer != nil && printer.Format != cli.FormatText {
		// The report is the result of the command, so it takes the envelope
		// of every other --json result: {"data": <status>} (or ndjson/tsv).
		if err := printer.Result(status); err != nil {
			return err
		}
	} else {
		out := lifecycleProseOut(printer)
		printStatusReport(out, mode, status, "")
		verbs, serviceVerbs := statusNextCommands(status)
		printSelectedNextCommandsTo(out, mode, configuration.configurationFile, configuration.dataDirectory, deps.controller, verbs, serviceVerbs)
	}
	if observeErr != nil || status.Process.State == lifecycle.ProcessFailed {
		return errUnresponsiveExit
	}
	if status.Process.State == lifecycle.ProcessStopped {
		return errStoppedExit
	}
	return nil
}

// observeNativeStartupWithController observes application startup, including
// native evidence before the application publishes its control interface.
func observeNativeStartupWithController(ctx context.Context, configuration *lifecycleConfiguration, newController nativeControllerFactory) (lifecycle.Status, error) {
	if err := validateLifecycleSelection(configuration); err != nil {
		return lifecycle.Status{}, err
	}
	status, err := lifecycle.Observe(ctx, configuration.dataDirectory)
	if status.Process.State == lifecycle.ProcessStopped || status.Process.State == lifecycle.ProcessFailed {
		var nativeErr error
		status, nativeErr = reconcileNativeStatus(ctx, configuration.role, configuration.dataDirectory, status, newController)
		err = errors.Join(err, nativeErr)
	}
	return status, err
}
