package launch

import (
	"context"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/shellenv"
)

// ShellEnvOptions specifies the shell and the environment that it receives.
type ShellEnvOptions struct {
	Shell      string
	LoginShell bool
	WorkingDir string
	// Env is ordered, with the last duplicate winning. nil inherits the Worker environment.
	Env       []string
	Variables []string
	// PathVariables maps a variable to the characters its consumer trims.
	PathVariables map[string]string
}

// ShellEnv reads a native child's environment and directory after its shell
// profile runs. Executing the worker probe also captures native path conversion
// performed by shells such as Git Bash when they start a Windows executable.
// Requested values travel only through stdout, never arguments or a temporary file.
func ShellEnv(ctx context.Context, opts ShellEnvOptions) (envprobe.Snapshot, ProbeResult) {
	snapshot, ok := shellenv.Probe(ctx, shellenv.Options{
		Shell:         opts.Shell,
		LoginShell:    opts.LoginShell,
		WorkingDir:    opts.WorkingDir,
		Env:           opts.Env,
		Variables:     opts.Variables,
		PathVariables: opts.PathVariables,
	})
	if !ok {
		return envprobe.Snapshot{}, ProbeUnknown
	}
	return snapshot, ProbeYes
}
