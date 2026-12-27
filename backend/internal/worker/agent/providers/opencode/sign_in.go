package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const signInTimeout = 15 * time.Second

// CheckSignIn runs `opencode auth list --format json --standalone`. A non-empty
// list reports SIGNED_IN; an empty list reports UNSPECIFIED because API keys in
// the environment also work.
func CheckSignIn(ctx context.Context, opts agent.Options) (leapmuxv1.AgentSignInState, error) {
	return checkSignInWith(ctx, opts, opencodeLocator)
}

func checkSignInWith(ctx context.Context, opts agent.Options, locator launch.Locator) (leapmuxv1.AgentSignInState, error) {
	res, err := providerkit.RunCLIResult(ctx, providerkit.CLIRun{
		Locator:    locator,
		Label:      "OpenCode",
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Args:       []string{"auth", "list", "--format", "json", "--standalone"},
		WorkingDir: opts.WorkingDir,
		Timeout:    signInTimeout,
		MaxOutput:  256 << 10,
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, ctxErr
		}
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, errors.New("OpenCode auth list failed")
	}
	if res.ExitCode != 0 {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, fmt.Errorf("OpenCode auth list exited with status %d", res.ExitCode)
	}
	var entries []json.RawMessage
	if json.Unmarshal(res.Stdout, &entries) != nil || entries == nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, errors.New("could not decode OpenCode auth list")
	}
	if len(entries) > 0 {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, nil
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
}
