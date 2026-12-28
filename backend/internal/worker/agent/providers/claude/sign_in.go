package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// CheckSignIn runs `claude auth status --json` and decodes only `loggedIn` and
// `authenticated`. Third-party provider setups return UNSPECIFIED because they
// do not require a Claude account.
func CheckSignIn(ctx context.Context, opts agent.Options) (leapmuxv1.AgentSignInState, error) {
	return checkSignInWith(ctx, opts, claudeLocator)
}

func checkSignInWith(ctx context.Context, opts agent.Options, locator launch.Locator) (leapmuxv1.AgentSignInState, error) {
	ctx, cancel := context.WithTimeout(ctx, providerkit.SignInTimeout)
	defer cancel()

	getenv := os.Getenv
	if snapshot, result := launch.ShellEnv(ctx, shellenv.Options{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Variables:  thirdPartyProviderEnvVars,
	}); result == launch.ProbeYes {
		values := snapshot.Values
		getenv = func(key string) string { return values[key] }
	}
	if detectThirdPartyProviderWithEnv(opts.EffectiveHomeDir(), opts.WorkingDir, getenv) {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
	}
	res, err := providerkit.RunSignInCLI(
		ctx,
		locator,
		"Claude Code",
		opts,
		[]string{"auth", "status", "--json"},
		64<<10,
		"claude code auth status failed",
	)
	if err != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, err
	}
	var status struct {
		LoggedIn      *bool `json:"loggedIn"`
		Authenticated *bool `json:"authenticated"`
	}
	if json.Unmarshal(res.Stdout, &status) != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, errors.New("could not decode Claude Code auth status")
	}
	if (status.LoggedIn != nil && *status.LoggedIn) || (status.Authenticated != nil && *status.Authenticated) {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, nil
	}
	if status.LoggedIn != nil || status.Authenticated != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, nil
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
}
