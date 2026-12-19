package hermes

import (
	"context"
	"log/slog"
	"os"

	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// clientEnvNames are the variables that a local client of Hermes passes to a new
// session, from agent/session_client_env.py: the toolchain of the user's shell for
// the commands, and four settings that the user exports for Hermes itself. The
// gateway drops any other name.
var clientEnvNames = []string{
	"PATH", "VIRTUAL_ENV", "GOPATH", "GOROOT", "CARGO_HOME", "RUSTUP_HOME", "JAVA_HOME",
	"CONDA_DEFAULT_ENV", "CONDA_EXE", "CONDA_PREFIX", "CONDA_PYTHON_EXE", "CONDA_SHLVL",
	"NODE_ENV", "NODE_OPTIONS", "NODE_PATH", "NVM_BIN", "NVM_DIR", "NVM_INC", "PYENV_ROOT", "PYENV_VERSION",
	"HERMES_EPHEMERAL_SYSTEM_PROMPT", "HERMES_PREFILL_MESSAGES_FILE", "HERMES_INFERENCE_PROVIDER", "HERMES_ENABLE_PROJECT_PLUGINS",
}

// clientEnv reads the variables from the user's login shell, as Hermes's own
// client reads them, and puts the `leapmux` launcher first on PATH. Without the
// shell's answer it returns nothing, and the session then keeps the environment of
// the gateway.
func clientEnv(ctx context.Context, opts agent.Options, launcherDir string) map[string]string {
	snapshot, result := launch.ShellEnv(ctx, shellenv.Options{
		Shell: opts.Shell, LoginShell: opts.LoginShell, WorkingDir: opts.WorkingDir, Variables: clientEnvNames,
		Env: providerkit.FinalizeAgentEnv(os.Environ(), agent.Options{}),
	})
	if result != launch.ProbeYes {
		slog.Warn("hermes could not read the environment of the login shell; the session keeps the environment of the gateway", "agent_id", opts.AgentID)
		return nil
	}
	values := map[string]string{}
	for name, value := range snapshot.Values {
		if value != "" {
			values[name] = value
		}
	}
	if path := values["PATH"]; path != "" && launcherDir != "" {
		values["PATH"] = launcherDir + string(os.PathListSeparator) + path
	}
	return values
}
