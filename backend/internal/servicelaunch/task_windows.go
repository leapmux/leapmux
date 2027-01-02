//go:build windows

package servicelaunch

import (
	"context"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/lifecycle"
)

// The interactive task runs under the selected user's existing desktop token.
// The scheduler stores no password or separate batch logon for it.
type windowsTaskManager struct {
	anyLoginStartup

	inspectTask func(context.Context, LaunchSpec) (NativeStatus, error)
	upsertTask  func(context.Context, LaunchSpec) error
	startTask   func(context.Context, LaunchSpec) error
	removeTask  func(context.Context, LaunchSpec) error
	elevate     func(context.Context, nativeOperationRequest) error
	stopRuntime func(context.Context, lifecycle.Role, string) (bool, error)
}

func newWindowsTaskManager() *windowsTaskManager {
	return &windowsTaskManager{
		inspectTask: inspectWindowsTask, upsertTask: upsertWindowsTask,
		startTask: startWindowsTask, removeTask: removeWindowsTask, elevate: runElevatedOperation, stopRuntime: lifecycle.Stop,
	}
}

func (m *windowsTaskManager) Inspect(ctx context.Context, spec LaunchSpec) (NativeStatus, error) {
	if err := validateWindowsLaunch(ctx, spec, lifecycle.StartupLogin); err != nil {
		return NativeStatus{}, err
	}
	return m.inspectTask(ctx, spec)
}

func (m *windowsTaskManager) Install(ctx context.Context, spec LaunchSpec) error {
	if err := validateWindowsLaunch(ctx, spec, lifecycle.StartupLogin); err != nil {
		return err
	}
	if _, err := spec.LoadEnvironment(); err != nil {
		return err
	}
	err := m.upsertTask(ctx, spec)
	if credentialErrorCode(err) == 5 {
		// Only a previously registered task can require permission to repair.
		current, inspectErr := m.inspectTask(ctx, spec)
		if inspectErr == nil && current.Installed {
			return m.elevate(ctx, nativeOperationRequest{Operation: nativeInstallTask, Spec: spec})
		}
	}
	return err
}

func (m *windowsTaskManager) Start(ctx context.Context, spec LaunchSpec) error {
	if err := validateWindowsLaunch(ctx, spec, lifecycle.StartupLogin); err != nil {
		return err
	}
	if _, err := spec.LoadEnvironment(); err != nil {
		return err
	}
	return m.startTask(ctx, spec)
}

func (m *windowsTaskManager) Stop(ctx context.Context, spec LaunchSpec) error {
	if err := validateWindowsLaunch(ctx, spec, lifecycle.StartupLogin); err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		native, err := m.inspectTask(ctx, spec)
		if err != nil {
			return err
		}
		if !native.Running {
			return nil
		}
		held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(spec.DataDirectory))
		if err != nil {
			return err
		}
		if held {
			_, err := m.stopRuntime(ctx, spec.Mode, spec.DataDirectory)
			return err
		}
		// Task Scheduler's Stop terminates the process. Wait for the common
		// control interface instead, so startup and database shutdown join.
		select {
		case <-ctx.Done():
			return fmt.Errorf("the scheduled task has not published its shutdown interface: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (m *windowsTaskManager) Remove(ctx context.Context, spec LaunchSpec) error {
	if err := validateWindowsLaunch(ctx, spec, lifecycle.StartupLogin); err != nil {
		return err
	}
	err := m.removeTask(ctx, spec)
	if credentialErrorCode(err) == 5 {
		return m.elevate(ctx, nativeOperationRequest{Operation: nativeRemoveTask, Spec: spec})
	}
	return err
}

func (m *windowsTaskManager) Diagnose(ctx context.Context, spec LaunchSpec) ([]string, error) {
	status, err := m.Inspect(ctx, spec)
	if err != nil {
		return nil, err
	}
	notes := []string{"Windows scheduled task: " + taskName(spec), "Native state: " + status.State}
	if status.Failure != "" {
		notes = append(notes, status.Failure)
	}
	if !status.DefinitionMatches {
		notes = append(notes, "The native definition differs from the saved specification; run enable to repair it.")
	}
	return notes, nil
}
