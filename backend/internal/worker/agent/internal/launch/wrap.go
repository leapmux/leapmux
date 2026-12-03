package launch

import (
	"context"
	"os/exec"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// Type aliases forwarding the shared shell wrapping types so all callers in
// package agent and providers/* keep their existing signatures unchanged.
type (
	Spec               = shellwrap.Spec
	WrapSpec           = shellwrap.WrapSpec
	ObservationRequest = shellwrap.ObservationRequest
	EnvGatedArgs       = shellwrap.EnvGatedArgs
	PreparedLaunch     = shellwrap.PreparedLaunch
	Diagnostics        = shellwrap.Diagnostics
	LimitedBuffer      = shellwrap.LimitedBuffer
)

// ErrNoCandidate reports that the launch shell completed selection without finding a command.
var ErrNoCandidate = shellwrap.ErrNoCandidate

// ShellCommands prepares an ordered choice without consulting the profile.
func ShellCommands(names ...string) Spec {
	return shellwrap.ShellCommands(names...)
}

// RefreshCommandPath updates this child process from the saved Windows PATH.
func RefreshCommandPath(cmd *exec.Cmd) error {
	return shellwrap.RefreshCommandPath(cmd)
}

// Wrap prepares an invocation in the configured shell after its profile runs,
// wiring the Worker's control CLI PATH step unless spec.ControlCLIVar is
// already set.
func Wrap(ctx context.Context, spec WrapSpec) (*PreparedLaunch, error) {
	if spec.ControlCLIVar == "" {
		spec.ControlCLIVar = controlenv.CLIVariable
	}
	return shellwrap.Wrap(ctx, spec)
}
