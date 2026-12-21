package servicelaunch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/leapmux/leapmux/lifecycle"
)

// Controller is the shared front half of every native configuration:
// it derives the preview from the saved specification and the live
// native state, applies a consented change under the directory's
// operation lock, and inspects for drift. The platform's Manager does
// the native half.
type Controller struct {
	// Manager is the platform adapter.
	Manager Manager
	// Platform identifies the platform, for the summaries and the elevation
	// description.
	Platform string
	// SaveSpec durably publishes the service specification.
	SaveSpec func(spec lifecycle.ServiceSpec) error
	// ReadSpec loads the saved specification; os.ErrNotExist when none
	// exists.
	ReadSpec func() (lifecycle.ServiceSpec, error)
	// RemoveSpec removes the saved specification.
	RemoveSpec func() error
}

// Preview derives the change a configuration would make. It touches
// nothing: the caller shows Changes and the elevation, and applies only
// after consent.
func (c *Controller) Preview(ctx context.Context, desired lifecycle.ServiceSpec) (ConfigurationChange, error) {
	launch, err := LaunchSpecFromService(desired)
	if err != nil {
		return ConfigurationChange{}, err
	}
	if _, err := launch.LoadEnvironment(); err != nil {
		return ConfigurationChange{}, err
	}
	if err := ctx.Err(); err != nil {
		return ConfigurationChange{}, err
	}
	elevation := DescribeElevation(desired.Startup, c.Platform)
	mechanism := c.mechanism(desired.Startup)

	changes := []string{fmt.Sprintf("Startup: %s", desired.Startup)}
	changes = append(changes,
		fmt.Sprintf("Account: %s (%s)", desired.AccountName, desired.AccountID),
		fmt.Sprintf("Mechanism: %s", mechanism),
		fmt.Sprintf("Definition: %s", c.definitionName(desired)),
		fmt.Sprintf("Executable: %s", desired.Executable),
		fmt.Sprintf("Working directory: %s", desired.WorkingDirectory),
		fmt.Sprintf("Configuration: %s", desired.ConfigFile),
		fmt.Sprintf("Data directory: %s", desired.DataDirectory),
	)
	if desired.EnvironmentFile != nil {
		changes = append(changes, "Environment file: "+*desired.EnvironmentFile)
	}
	if len(desired.RuntimeEnvironment) > 0 {
		changes = append(changes, "Private environment overrides: "+strings.Join(SortedEnvironmentNames(desired.RuntimeEnvironment), ", "))
	}
	if c.Platform == "windows" {
		changes = append(changes, "Windows stores the account password securely for noninteractive startup. LeapMux requests protected input and does not save the password.", elevation.Reason)
	}

	previous, err := c.previousLaunch(launch)
	if err != nil {
		return ConfigurationChange{}, err
	}
	if previous != nil {
		native, err := c.Manager.Inspect(ctx, *previous)
		if err != nil {
			return ConfigurationChange{}, err
		}
		if !native.DefinitionMatches {
			changes = append(changes, "Repair the missing or changed native definition")
		}
		if previous.Startup != desired.Startup {
			changes = append(changes, "Remove the previous "+c.mechanism(previous.Startup)+" before installing the "+mechanism)
			if previous.Startup == lifecycle.StartupBoot || c.Platform == "windows" {
				elevation.Required = true
				elevation.Reason = "Administrator authorization may be needed to remove the previous " + c.mechanism(previous.Startup) + ". " + elevation.Reason
			}
		}
		if !lifecycle.ServiceSpec(*previous).Equal(desired) {
			changes = append(changes, "Stop the instance before changing its startup configuration")
		}
	}
	return ConfigurationChange{
		Spec:              desired,
		NativeSummary:     mechanism,
		RequiresElevation: elevation.Required,
		ElevationReason:   elevation.Reason,
		Changes:           changes,
	}, nil
}

// mechanism states, in the platform's own terms, what a configuration
// with this startup kind installs.
func (c *Controller) mechanism(startup lifecycle.StartupKind) string {
	switch c.Platform {
	case "darwin":
		if startup == lifecycle.StartupBoot {
			return "launchd LaunchDaemon"
		}
		return "launchd LaunchAgent"
	case "linux":
		if startup == lifecycle.StartupBoot {
			return "systemd system service"
		}
		return "systemd user service"
	case "windows":
		if startup == lifecycle.StartupBoot {
			return "Windows service"
		}
		return "Windows noninteractive scheduled task"
	default:
		return "native startup mechanism"
	}
}

func (c *Controller) definitionName(spec lifecycle.ServiceSpec) string {
	if c.Platform == "darwin" {
		return "com.leapmux." + spec.Mode.String() + "." + spec.InstanceID
	}
	name := WindowsServiceName(spec.Mode, spec.InstanceID)
	if c.Platform == "linux" {
		return name + ".service"
	}
	return name
}

// previousLaunch uses the selected runtime fields for repair only after
// verifying that the saved definition belongs to this exact instance.
func (c *Controller) previousLaunch(desired LaunchSpec) (*LaunchSpec, error) {
	current, err := c.ReadSpec()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("servicelaunch: read the previous specification: %w", err)
	}
	if current.InstanceID != desired.InstanceID || current.Mode != desired.Mode || current.AccountID != desired.AccountID || current.AccountName != desired.AccountName || current.DataDirectory != desired.DataDirectory {
		return nil, errors.New("servicelaunch: cannot replace a different saved native identity")
	}
	if _, err := lifecycle.ParseStartupKind(string(current.Startup)); err != nil {
		return nil, fmt.Errorf("servicelaunch: repair the previous startup mode before replacing its mechanism: %w", err)
	}
	previous, err := LaunchSpecFromService(current)
	if err != nil {
		previous = desired
		previous.Startup = current.Startup
	}
	return &previous, nil
}

// Apply performs a consented change: durably save the specification,
// then install the native definition from it. A failure between the two
// leaves a saved specification the next Apply repairs -- the
// specification is the source the native definition is generated from.
func (c *Controller) Apply(ctx context.Context, desired lifecycle.ServiceSpec) error {
	launch, err := LaunchSpecFromService(desired)
	if err != nil {
		return err
	}
	if _, err := launch.LoadEnvironment(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	previous, err := c.previousLaunch(launch)
	if err != nil {
		return err
	}
	// Reject a different operation before removing the old definition or saving the new one.
	if prepared, ok := c.Manager.(*preparedManager); ok && !prepared.permitsChange(previous, launch) {
		return errUnprepared
	}
	switching := previous != nil && previous.Startup != launch.Startup
	if switching {
		native, err := c.Manager.Inspect(ctx, *previous)
		if err != nil {
			return err
		}
		if native.Running {
			return errors.New("servicelaunch: stop the instance before changing its startup configuration")
		}
	}
	native, err := c.Manager.Inspect(ctx, launch)
	if err != nil {
		return err
	}
	if native.Running {
		if previous != nil && lifecycle.ServiceSpec(*previous).Equal(desired) && native.Installed && native.DefinitionMatches {
			if c.Platform == "windows" {
				return errors.New("stop the instance and run enable again to refresh its Windows credentials")
			}
			return nil
		}
		return errors.New("servicelaunch: stop the instance before changing its startup configuration")
	}
	if switching {
		// Preserve the saved selection until removal succeeds.
		if err := c.Manager.Remove(ctx, *previous); err != nil {
			return fmt.Errorf("servicelaunch: remove the previous startup mechanism: %w", err)
		}
	}
	if err := c.SaveSpec(desired); err != nil {
		return fmt.Errorf("servicelaunch: save the service specification: %w", err)
	}
	if err := c.Manager.Install(ctx, launch); err != nil {
		return fmt.Errorf("servicelaunch: install the %s: %w", c.mechanism(desired.Startup), err)
	}
	return nil
}

// Inspect reports the combined state: the saved specification and the
// native definition's view of it. A saved specification whose native
// definition is missing or changed is DRIFT, reported as such rather
// than assumed complete.
func (c *Controller) Inspect(ctx context.Context) (lifecycle.ServiceSpec, NativeStatus, error) {
	spec, err := c.ReadSpec()
	if err != nil {
		return lifecycle.ServiceSpec{}, NativeStatus{}, err
	}
	launch, err := LaunchSpecFromService(spec)
	if err != nil {
		return spec, NativeStatus{}, err
	}
	native, err := c.Manager.Inspect(ctx, launch)
	if err != nil {
		return spec, NativeStatus{}, err
	}
	// The MANAGER owns the drift verdict: only it can read the installed
	// native definition and compare it with the launch spec the
	// controller derived.
	return spec, native, nil
}

// Remove uninstalls the native definition and the saved specification.
// The caller has already refused while an instance runs or starts.
func (c *Controller) Remove(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	spec, err := c.ReadSpec()
	if err != nil {
		return err
	}
	launch, err := LaunchSpecFromService(spec)
	if err != nil {
		return err
	}
	native, err := c.Manager.Inspect(ctx, launch)
	if err != nil {
		return err
	}
	if native.Running {
		return fmt.Errorf("the native process is running or starting; stop it before disabling startup")
	}
	if err := c.Manager.Remove(ctx, launch); err != nil {
		return fmt.Errorf("servicelaunch: remove the %s: %w", c.mechanism(spec.Startup), err)
	}
	return c.RemoveSpec()
}

// SortedEnvironmentNames lists a spec's environment names, sorted.
func SortedEnvironmentNames(env map[string]string) []string {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
