package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const signInTimeout = 15 * time.Second

// CheckSignIn runs `claude auth status --json` and decodes only `loggedIn` and
// `authenticated`. Third-party provider setups return UNSPECIFIED because they
// do not require a Claude account.
func CheckSignIn(ctx context.Context, opts agent.Options) (leapmuxv1.AgentSignInState, error) {
	return checkSignInWith(ctx, opts, claudeLocator)
}

func checkSignInWith(ctx context.Context, opts agent.Options, locator launch.Locator) (leapmuxv1.AgentSignInState, error) {
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if detectThirdPartyProvider(home, opts.WorkingDir) {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
	}
	res, err := providerkit.RunCLIResult(ctx, providerkit.CLIRun{
		Locator:    locator,
		Label:      "Claude Code",
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Args:       []string{"auth", "status", "--json"},
		WorkingDir: opts.WorkingDir,
		Timeout:    signInTimeout,
		MaxOutput:  64 << 10,
	})
	if err != nil {
		// Never copy stdout or stderr into the error: auth status output may include an email address.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, ctxErr
		}
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, errors.New("claude code auth status failed")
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
