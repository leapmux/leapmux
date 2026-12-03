package launch

import (
	"context"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// Wrap prepares an invocation in the configured shell after its profile runs,
// wiring the Worker's control CLI PATH step unless spec.ControlCLIVar is
// already set.
func Wrap(ctx context.Context, spec shellwrap.WrapSpec) (*shellwrap.PreparedLaunch, error) {
	if spec.ControlCLIVar == "" {
		spec.ControlCLIVar = controlenv.CLIVariable
	}
	return shellwrap.Wrap(ctx, spec)
}
