package commandcode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const signInTimeout = 15 * time.Second

// CheckSignIn runs `command-code status --json` and decodes only
// `authenticated`. Local-only setups return UNSPECIFIED.
func CheckSignIn(ctx context.Context, opts agent.Options) (leapmuxv1.AgentSignInState, error) {
	return checkSignInWith(ctx, opts, commandcodeLocator)
}

func checkSignInWith(ctx context.Context, opts agent.Options, locator launch.Locator) (leapmuxv1.AgentSignInState, error) {
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()

	getenv := os.Getenv
	if snapshot, result := launch.ShellEnv(ctx, shellenv.Options{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Variables:  []string{"CMD_LOCAL_ONLY", "COMMANDCODE_API_ENV"},
	}); result == launch.ProbeYes {
		values := snapshot.Values
		getenv = func(key string) string { return values[key] }
	}
	home := userHome(agent.StoredSessionQuery{HomeDir: opts.HomeDir})
	if resolveLocalOnly(home, getenv) {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
	}
	remaining := signInTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining = time.Until(deadline)
		if remaining <= 0 {
			return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, context.DeadlineExceeded
		}
	}
	res, err := providerkit.RunCLIResult(ctx, providerkit.CLIRun{
		Locator:    locator,
		Label:      "Command Code",
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Args:       []string{"status", "--json"},
		WorkingDir: opts.WorkingDir,
		Timeout:    remaining,
		MaxOutput:  64 << 10,
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, ctxErr
		}
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, errors.New("command code status failed")
	}
	var status struct {
		Authenticated *bool `json:"authenticated"`
	}
	if json.Unmarshal(res.Stdout, &status) != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, errors.New("could not decode Command Code status")
	}
	if status.Authenticated == nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
	}
	if *status.Authenticated {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, nil
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, nil
}
