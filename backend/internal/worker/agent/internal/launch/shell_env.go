package launch

import (
	"context"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/shellenv"
)

// ShellEnvOptions specifies the shell and the environment that it receives.
type ShellEnvOptions = shellenv.Options

// ShellEnv reads a native child's environment and directory after its shell
// profile runs. Executing the worker probe also captures native path conversion
// performed by shells such as Git Bash when they start a Windows executable.
// Requested values travel only through stdout, never arguments or a temporary file.
func ShellEnv(ctx context.Context, opts ShellEnvOptions) (envprobe.Snapshot, ProbeResult) {
	snapshot, ok := shellenv.Probe(ctx, opts)
	if !ok {
		return envprobe.Snapshot{}, ProbeUnknown
	}
	return snapshot, ProbeYes
}
