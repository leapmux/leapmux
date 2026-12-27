package zcode

import (
	"context"
	"os"
	"path/filepath"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// CheckSignIn reports SIGNED_IN when ZCode's credential file exists, without
// opening or decrypting it. Otherwise it returns UNSPECIFIED.
func CheckSignIn(_ context.Context, opts agent.Options) (leapmuxv1.AgentSignInState, error) {
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
	}
	path := filepath.Join(append([]string{home}, zcodeCredentialsRelPath...)...)
	info, err := os.Stat(path)
	if err == nil && info.Mode().IsRegular() {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, nil
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, nil
}
