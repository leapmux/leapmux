package commandcode

import (
	"context"
	"encoding/json"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// CheckSignIn runs `command-code status --json` and decodes only
// `authenticated`. Local-only setups return UNSPECIFIED.
func CheckSignIn(ctx context.Context, opts agent.Options) (leapmuxv1.AgentSignInState, error) {
	return checkSignInWith(ctx, opts, commandcodeLocator)
}

func checkSignInWith(ctx context.Context, opts agent.Options, locator launch.Locator) (leapmuxv1.AgentSignInState, error) {
	ctx, cancel := context.WithTimeout(ctx, providerkit.SignInTimeout)
	defer cancel()

	if isLocalOnlySetup(ctx, opts) {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
	}
	res, err := providerkit.RunSignInCLI(
		ctx,
		locator,
		"Command Code",
		opts,
		[]string{"status", "--json"},
		64<<10,
		"command code status failed",
	)
	if err != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, err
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
