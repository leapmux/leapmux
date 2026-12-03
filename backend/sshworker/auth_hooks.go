package sshworker

import (
	"context"
	"io"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// SignInAction identifies which Supervisor operation a single-use Desktop
// interactive SSH sign-in grant authorizes.
type SignInAction string

const (
	SignInActionConnect   SignInAction = contracts.SshSignInActionConnect
	SignInActionTest      SignInAction = contracts.SshSignInActionTest
	SignInActionAdoptTest SignInAction = contracts.SshSignInActionAdoptTest
)

// ClaimedGrant represents an atomically consumed single-use Desktop sign-in
// grant returned by InteractiveAuthBroker.ConsumeGrant.
type ClaimedGrant struct {
	GrantID           string
	GatewayWorkerID   string
	HostID            string
	CanonicalTarget   string
	Action            SignInAction
	LinkedTestGrantID string
}

// AttemptExecConfig overrides OpenSSH invocation flags and environment for one
// SSH process (granted interactive attempt, silent unattended vault/keyring
// reuse, or silent agent-only StopRemoteWorker helper).
type AttemptExecConfig struct {
	// Interactive omits `-o BatchMode=yes` and allows SSH_ASKPASS_REQUIRE=force.
	Interactive bool
	// StrictHostKeyCheckingYes emits `-o StrictHostKeyChecking=yes` when ssh -G
	// resolved `ask` or unset, preventing OpenSSH from routing host-key TOFU
	// prompts through SSH_ASKPASS while preserving explicit `accept-new`/`no`/`off`.
	StrictHostKeyCheckingYes bool
	// AddKeysToAgentNo emits `-o AddKeysToAgent=no`.
	AddKeysToAgentNo bool
	// UpdateHostKeysNo emits `-o UpdateHostKeys=no`.
	UpdateHostKeysNo bool
	// IdentityAgentPath, when non-empty, emits `-o IdentityAgent=<escaped>`.
	IdentityAgentPath string
	// SSHAuthSock, when non-empty, sets `SSH_AUTH_SOCK` in the ssh process env.
	SSHAuthSock string
	// ForwardAgentValue, when non-empty, sets `-o ForwardAgent=<val>` (already
	// escaped if it is a socket path, or `"no"`).
	ForwardAgentValue string
	// AskpassEnv holds per-attempt SSH_ASKPASS / LEAPMUX_SSH_ASKPASS_* env vars.
	AskpassEnv map[string]string
	// StderrSink, when non-nil, receives a real-time copy of ssh stderr bytes
	// alongside BridgeProcess's captured stderr buffer.
	StderrSink io.Writer
}

// PrepareAttemptRequest carries the host, grant, and policy context needed by
// InteractiveAuthBroker.PrepareAttempt.
type PrepareAttemptRequest struct {
	Runner                *Runner
	Config                *leapmuxv1.SshHostConfig
	HostRowID             string
	HostLabel             string
	OwnerUserID           string
	HubScope              string
	ClaimedGrant          *ClaimedGrant
	AllowSilentVaultReuse bool
	// SilentAgentOnly attaches already-unlocked vault signers and resolved
	// upstream SSH_AUTH_SOCK under BatchMode=yes with zero askpass server (used
	// for StopRemoteWorker).
	SilentAgentOnly bool
}

// AttemptHandle owns per-attempt auth resources (askpass server, conditional
// HostAgentProxy, pre-auth stderr relay, and a derived cancelable AttemptCtx)
// for one SSH connection or test attempt.
type AttemptHandle struct {
	// AttemptCtx is derived from the caller's context and canceled immediately
	// if the user clicks Cancel on an active SECURITY_KEY_TOUCH prompt.
	AttemptCtx context.Context
	// ExecConfig configures the ssh subprocess; nil selects strict BatchMode=yes.
	ExecConfig *AttemptExecConfig
	// InteractiveEligible is true when interactive SSH auth is globally enabled,
	// cfg.NonInteractiveOnly is false, and local OpenSSH >= 8.5.
	InteractiveEligible bool
	// VerifiedHopFingerprints binds a parked Test session to the hop set's
	// trusted known_hosts fingerprints verified before launching ssh.
	VerifiedHopFingerprints string
	// UsedKeyIDs returns all vault key IDs pre-loaded or unlocked during this
	// attempt so Supervisor can track connection-aware idle refcounts.
	UsedKeyIDs func() []string
	// CommitPendingSaves commits user-approved password/PAM saves once SSH
	// authentication succeeds (for example when SingleSession.Probe receives
	// __LEAPMUX_PROBE_END__) and stops pre-auth stderr relaying.
	CommitPendingSaves func(ctx context.Context) error
	// OnAuthFailed notifies the broker that authentication failed (invalidating
	// lazy login-shell SSH_AUTH_SOCK cache for the next attempt).
	OnAuthFailed func()
	// Close tears down all per-attempt IPC servers and discards uncommitted
	// pending saves. Safe to call multiple times.
	Close func()
}

// InteractiveAuthBroker decouples sshworker.Supervisor from package
// sshworker/sshauth so Desktop Solo and Distributed local Workers can inject
// interactive SSH authentication without creating an import cycle. Headless
// and remote Workers pass nil to keep strict BatchMode=yes.
type InteractiveAuthBroker interface {
	HasValidGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []SignInAction) bool
	ConsumeGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []SignInAction) (*ClaimedGrant, bool)
	PrepareAttempt(ctx context.Context, req PrepareAttemptRequest) (*AttemptHandle, error)
	// ResolveVerifiedHopFingerprints computes the verified known_hosts
	// fingerprint digest for cfg without starting askpass or agent-proxy IPC
	// listeners (used before ParkedTestStore.Adopt on ADOPT_TEST).
	ResolveVerifiedHopFingerprints(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig) string
	AcquireBridgeUse(keyIDs ...string)
	ReleaseBridgeUse(keyIDs ...string)
	RegisterParkedTestCanceller(cancelByGrant func(grantID string) bool, closeAll func()) func()
	ForgetHostCredentials(ctx context.Context, hostRowID string) error
}
