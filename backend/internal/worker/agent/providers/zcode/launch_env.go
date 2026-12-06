package zcode

import (
	"context"
	"fmt"
	"os/user"
	"runtime"

	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

type zcodeAccountEnvironment struct {
	home                      string
	dataBaseDir               string
	credentials               zcodeCredentialStore
	builtinProviderConfigPath string
}

// resolveZCodeAccountEnvironment probes the finalized shell environment and
// profile to resolve the home directory, data base directory, built-in provider
// config path, and credential store inputs.
func resolveZCodeAccountEnvironment(ctx context.Context, opts agent.Options, environment []string) (zcodeAccountEnvironment, error) {
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	ctx, cancel := context.WithTimeout(ctx, opts.EffectiveStartupTimeout())
	defer cancel()
	snapshot, result := launch.ShellEnv(ctx, shellenv.Options{
		Shell: opts.Shell, LoginShell: opts.LoginShell, WorkingDir: opts.WorkingDir,
		Env: environment, Variables: []string{homeVariable, zcodeCredentialSecretEnv},
		PathVariables: map[string]string{
			zcodeBuiltinProviderConfigEnv: zcodeJSWhitespaceChars,
			zcodeCredentialSecretFileEnv:  "",
			zcodeDataBaseDirEnv:           zcodeJSWhitespaceChars,
		},
	})
	if result != launch.ProbeYes {
		if err := ctx.Err(); err != nil {
			return zcodeAccountEnvironment{}, fmt.Errorf("read the ZCode account environment: %w", err)
		}
		return zcodeAccountEnvironment{}, fmt.Errorf("the ZCode shell did not report its account environment")
	}
	values := snapshot.Values
	home := values[homeVariable]
	if home == "" {
		home = opts.HomeDir
		if current, err := user.Current(); err == nil && current.HomeDir != "" {
			home = current.HomeDir
		}
	}
	dataBaseDir := snapshot.Paths[zcodeDataBaseDirEnv]
	if dataBaseDir == "" {
		dataBaseDir = home
	}
	return zcodeAccountEnvironment{
		home:        home,
		dataBaseDir: dataBaseDir,
		credentials: newZCodeCredentialStore(home, func(key string) string {
			if key == zcodeCredentialSecretFileEnv {
				return snapshot.Paths[zcodeCredentialSecretFileEnv]
			}
			return values[key]
		}),
		builtinProviderConfigPath: snapshot.Paths[zcodeBuiltinProviderConfigEnv],
	}, nil
}
