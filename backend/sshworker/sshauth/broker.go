package sshauth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC/OpenSSH known_hosts |1| host hashing mandates HMAC-SHA1.
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"golang.org/x/crypto/ssh"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/pathutil"
)

const defaultSignInGrantTTL = 30 * time.Second

// Ensure *Broker implements sshworker.InteractiveAuthBroker at compile time.
var _ sshworker.InteractiveAuthBroker = (*Broker)(nil)

// GrantRequest specifies the host and action scope for a single-use Desktop
// interactive SSH sign-in grant.
type GrantRequest struct {
	GatewayWorkerID   string
	HostID            string
	Target            string
	User              string
	Port              int32
	Action            sshworker.SignInAction
	LinkedTestGrantID string
}

type storedGrant struct {
	grant     sshworker.ClaimedGrant
	expiresAt time.Time
}

type parkedCanceller struct {
	cancelByGrant func(grantID string) bool
	closeAll      func()
}

type pendingPromptWaiter struct {
	replyCh chan PromptReply
	touch   *AskpassServer
}

// BrokerOptions configures a Desktop interactive SSH authentication Broker.
type BrokerOptions struct {
	Settings         *Settings
	VaultClock       VaultClock
	Clock            quartz.Clock
	KeyringIndexPath string
	KeyringBackend   KeyringBackend
	AgentResolver    *UpstreamAgentResolver
	HelperExecPath   string
	DetectSSH        func(ctx context.Context, runner *sshworker.Runner) (banner string, available bool)
	OnPrompt         func(*desktopv1.SshAuthPromptEvent)
	OnPromptClosed   func(promptID, reason string)
	OnStateChanged   func(unlockedKeys, unlockedPasswords int)
}

// Broker coordinates Desktop interactive SSH sign-in grants, per-attempt
// askpass servers, conditional HostAgentProxy interposition, the in-memory
// CredentialVault, and consent-pinned OS KeyringStore.
type Broker struct {
	vault          *CredentialVault
	keyring        *KeyringStore
	agentResolver  *UpstreamAgentResolver
	clock          quartz.Clock
	helperExecPath string
	detectSSH      func(ctx context.Context, runner *sshworker.Runner) (string, bool)
	onPrompt       func(*desktopv1.SshAuthPromptEvent)
	onPromptClosed func(promptID, reason string)
	onStateChanged func(unlockedKeys, unlockedPasswords int)

	mu               sync.Mutex
	grants           map[string]*storedGrant
	pendingPrompts   map[string]*pendingPromptWaiter
	parkedCancellers []parkedCanceller
	lastDiagnostics  *desktopv1.SshAuthDiagnostics
}

// NewBroker creates a Broker configured with opts.
func NewBroker(opts BrokerOptions) *Broker {
	clk := opts.Clock
	if clk == nil {
		clk = quartz.NewReal()
	}
	helperPath := opts.HelperExecPath
	if helperPath == "" {
		if exe, err := os.Executable(); err == nil {
			helperPath = exe
		}
	}
	agentResolver := opts.AgentResolver
	if agentResolver == nil {
		agentResolver = NewUpstreamAgentResolver()
	}
	detectFn := opts.DetectSSH
	if detectFn == nil {
		detectFn = func(ctx context.Context, _ *sshworker.Runner) (string, bool) {
			_, ver, available := sshworker.DetectSSH(ctx)
			return ver, available
		}
	}

	b := &Broker{
		agentResolver:  agentResolver,
		clock:          clk,
		helperExecPath: helperPath,
		detectSSH:      detectFn,
		onPrompt:       opts.OnPrompt,
		onPromptClosed: opts.OnPromptClosed,
		onStateChanged: opts.OnStateChanged,
		grants:         make(map[string]*storedGrant),
		pendingPrompts: make(map[string]*pendingPromptWaiter),
	}

	b.vault = NewCredentialVault(VaultOptions{
		Settings:   opts.Settings,
		Clock:      opts.VaultClock,
		SweepClock: clk,
		OnStateChange: func(keys, pwds int) {
			if b.onStateChanged != nil {
				b.onStateChanged(keys, pwds)
			}
		},
	})
	b.keyring = NewKeyringStore(KeyringStoreOptions{
		IndexPath: opts.KeyringIndexPath,
		Backend:   opts.KeyringBackend,
		Now:       func() time.Time { return clk.Now() },
	})
	return b
}

// Vault returns the underlying CredentialVault (primarily for tests and
// diagnostics).
func (b *Broker) Vault() *CredentialVault {
	return b.vault
}

// Keyring returns the underlying KeyringStore (primarily for tests).
func (b *Broker) Keyring() *KeyringStore {
	return b.keyring
}

// Settings returns the current normalized SSH auth settings.
func (b *Broker) Settings() Settings {
	return b.vault.Settings()
}

// UpdateSettings updates the active SSH auth policy immediately.
func (b *Broker) UpdateSettings(s Settings) {
	b.vault.UpdateSettings(s)
}

// Counts returns the current counts of unlocked keys and session passwords.
func (b *Broker) Counts() (unlockedKeys, unlockedPasswords int) {
	return b.vault.Counts()
}

// StartSweep launches a periodic background sweep of the broker's vault driven
// by its quartz.Clock so expired credentials evict proactively and emit
// OnStateChanged while idle. Calling the returned stop function cancels the
// loop and waits for it to exit.
func (b *Broker) StartSweep(ctx context.Context, interval time.Duration) func() {
	return b.vault.StartSweep(ctx, interval)
}

// AcquireBridgeUse increments active bridge/parked-session reference counts for
// keyIDs in the CredentialVault.
func (b *Broker) AcquireBridgeUse(keyIDs ...string) {
	b.vault.AcquireBridgeUse(keyIDs...)
}

// ReleaseBridgeUse decrements active bridge/parked-session reference counts for
// keyIDs in the CredentialVault.
func (b *Broker) ReleaseBridgeUse(keyIDs ...string) {
	b.vault.ReleaseBridgeUse(keyIDs...)
}

// RegisterParkedTestCanceller links a Supervisor's ParkedTestStore so
// CancelSignIn and LockCredentials close active parked Test sessions cleanly.
func (b *Broker) RegisterParkedTestCanceller(cancelByGrant func(grantID string) bool, closeAll func()) {
	if cancelByGrant == nil && closeAll == nil {
		return
	}
	b.mu.Lock()
	b.parkedCancellers = append(b.parkedCancellers, parkedCanceller{
		cancelByGrant: cancelByGrant,
		closeAll:      closeAll,
	})
	b.mu.Unlock()
}

// BeginSignIn mints a single-use 256-bit sign-in grant (30s TTL) bound to
// (gatewayWorkerID, hostID, canonicalTarget, action, linkedTestGrantID).
func (b *Broker) BeginSignIn(req GrantRequest) (grantID string, expiresAtMs int64, err error) {
	switch req.Action {
	case sshworker.SignInActionConnect, sshworker.SignInActionTest, sshworker.SignInActionAdoptTest:
	default:
		return "", 0, fmt.Errorf("invalid SSH sign-in action %q", req.Action)
	}
	if strings.TrimSpace(req.Target) == "" {
		return "", 0, errors.New("SSH sign-in target is required")
	}
	canonTarget, err := sshworker.CanonicalTarget(&leapmuxv1.SshHostConfig{
		Target: req.Target,
		User:   req.User,
		Port:   req.Port,
	})
	if err != nil {
		return "", 0, fmt.Errorf("canonicalize SSH sign-in target: %w", err)
	}

	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		return "", 0, fmt.Errorf("generate SSH sign-in grant ID: %w", err)
	}
	grantID = hex.EncodeToString(tokBytes)
	clear(tokBytes)

	now := b.clock.Now()
	expiresAt := now.Add(defaultSignInGrantTTL)

	b.mu.Lock()
	b.sweepExpiredGrantsLocked(now)
	b.grants[grantID] = &storedGrant{
		grant: sshworker.ClaimedGrant{
			GrantID:           grantID,
			GatewayWorkerID:   strings.TrimSpace(req.GatewayWorkerID),
			HostID:            strings.TrimSpace(req.HostID),
			CanonicalTarget:   canonTarget,
			Action:            req.Action,
			LinkedTestGrantID: strings.TrimSpace(req.LinkedTestGrantID),
		},
		expiresAt: expiresAt,
	}
	b.mu.Unlock()

	return grantID, expiresAt.UnixMilli(), nil
}

// CancelSignIn removes an unconsumed grant. When closeParkedTest is true:
//   - If grantID was still present (unconsumed) as an ADOPT_TEST grant, it
//     closes the parked Test session for grant.LinkedTestGrantID.
//   - If grantID was already consumed as an ADOPT_TEST grant, it does NOT close
//     the adopted session (because parked sessions are indexed strictly by their
//     TEST grant ID).
//   - If grantID is a TEST grant ID (present or already consumed after parking),
//     it closes that parked Test session.
func (b *Broker) CancelSignIn(grantID string, closeParkedTest bool) bool {
	grantID = strings.TrimSpace(grantID)
	if grantID == "" {
		return false
	}

	b.mu.Lock()
	g, wasPresent := b.grants[grantID]
	if wasPresent {
		delete(b.grants, grantID)
	}
	cancellers := append([]parkedCanceller(nil), b.parkedCancellers...)
	b.mu.Unlock()

	closedParked := false
	if closeParkedTest {
		targetParkedGrant := ""
		switch {
		case wasPresent && g.grant.Action == sshworker.SignInActionAdoptTest:
			targetParkedGrant = g.grant.LinkedTestGrantID
		case wasPresent && g.grant.Action == sshworker.SignInActionTest:
			targetParkedGrant = grantID
		case !wasPresent:
			targetParkedGrant = grantID
		}
		if targetParkedGrant != "" {
			for _, c := range cancellers {
				if c.cancelByGrant != nil && c.cancelByGrant(targetParkedGrant) {
					closedParked = true
				}
			}
		}
	}
	return wasPresent || closedParked
}

// HasValidGrant performs a read-only validity check on grantID without
// consuming it.
func (b *Broker) HasValidGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []sshworker.SignInAction) bool {
	grantID = strings.TrimSpace(grantID)
	if grantID == "" || cfg == nil {
		return false
	}
	canonTarget, err := sshworker.CanonicalTarget(cfg)
	if err != nil {
		return false
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock.Now()
	b.sweepExpiredGrantsLocked(now)
	sg, ok := b.grants[grantID]
	if !ok {
		return false
	}
	return grantMatches(sg.grant, gatewayWorkerID, hostID, canonTarget, allowedActions)
}

// ConsumeGrant atomically validates and consumes a single-use grant.
func (b *Broker) ConsumeGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []sshworker.SignInAction) (*sshworker.ClaimedGrant, bool) {
	grantID = strings.TrimSpace(grantID)
	if grantID == "" || cfg == nil {
		return nil, false
	}
	canonTarget, err := sshworker.CanonicalTarget(cfg)
	if err != nil {
		return nil, false
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock.Now()
	b.sweepExpiredGrantsLocked(now)
	sg, ok := b.grants[grantID]
	if !ok {
		return nil, false
	}
	if !grantMatches(sg.grant, gatewayWorkerID, hostID, canonTarget, allowedActions) {
		return nil, false
	}
	delete(b.grants, grantID)
	cp := sg.grant
	return &cp, true
}

func (b *Broker) sweepExpiredGrantsLocked(now time.Time) {
	for id, sg := range b.grants {
		if now.After(sg.expiresAt) {
			delete(b.grants, id)
		}
	}
}

func grantMatches(g sshworker.ClaimedGrant, gatewayWorkerID, hostID, canonTarget string, allowedActions []sshworker.SignInAction) bool {
	if !slices.Contains(allowedActions, g.Action) {
		return false
	}
	if g.GatewayWorkerID != strings.TrimSpace(gatewayWorkerID) {
		return false
	}
	if g.HostID != "" && g.HostID != strings.TrimSpace(hostID) {
		return false
	}
	if g.CanonicalTarget != canonTarget {
		return false
	}
	return true
}

// SubmitPrompt delivers a user's reply (or cancellation) to a pending
// SshAuthPromptEvent.
func (b *Broker) SubmitPrompt(promptID, secret string, persistence desktopv1.SshCredentialPersistence, cancelled bool) error {
	promptID = strings.TrimSpace(promptID)
	if promptID == "" {
		return errors.New("prompt_id is required")
	}

	b.mu.Lock()
	w, ok := b.pendingPrompts[promptID]
	if ok {
		delete(b.pendingPrompts, promptID)
	}
	b.mu.Unlock()

	if !ok {
		return fmt.Errorf("unknown or already-resolved SSH auth prompt %q", promptID)
	}
	if w.touch != nil {
		if cancelled {
			w.touch.CancelTouchPrompt(promptID)
		}
		return nil
	}
	if w.replyCh != nil {
		w.replyCh <- PromptReply{
			Secret:      secret,
			Persistence: persistence,
			Cancelled:   cancelled,
		}
	}
	return nil
}

// LockCredentials closes all active parked Test sessions and wipes all
// in-memory unlocked keys and session passwords without touching OS keyring
// entries.
func (b *Broker) LockCredentials() (unlockedKeys, unlockedPasswords int) {
	b.mu.Lock()
	cancellers := append([]parkedCanceller(nil), b.parkedCancellers...)
	b.mu.Unlock()

	for _, c := range cancellers {
		if c.closeAll != nil {
			c.closeAll()
		}
	}
	b.vault.LockAll()
	return b.vault.Counts()
}

// ForgetHostCredentials clears session passwords for hostRowID and deletes
// ONLY that host's `pwd-v1:` OS keyring entries (never touching `key-v1:` keys).
func (b *Broker) ForgetHostCredentials(ctx context.Context, hostRowID string) error {
	b.vault.EvictHostPasswords(hostRowID)
	return b.keyring.ForgetHost(ctx, hostRowID)
}

// NotifyOsSessionLocked notifies the vault of an OS sleep or screen-lock event.
func (b *Broker) NotifyOsSessionLocked(_ string) {
	b.vault.NotifySleepOrScreenLock()
}

// Diagnostics gathers live local OpenSSH, SSH agent, OS keyring, and vault
// counts for Preferences -> Desktop diagnostics.
func (b *Broker) Diagnostics(ctx context.Context, runner *sshworker.Runner, refresh bool) *desktopv1.SshAuthDiagnostics {
	if ctx == nil {
		ctx = context.Background()
	}
	banner, available := b.detectSSH(ctx, runner)
	supported := available && sshworker.SupportsInteractiveAuth(banner)
	agentRes := b.agentResolver.DiscoverDiagnostics(ctx, refresh)
	krStatus := b.keyring.CheckAvailability(ctx)
	keys, pwds := b.vault.Counts()
	diag := &desktopv1.SshAuthDiagnostics{
		SshAvailable:             available,
		SshVersion:               banner,
		InteractiveSupported:     supported,
		AgentSource:              agentRes.Source,
		AgentDetail:              agentRes.Detail,
		KeyringAvailable:         krStatus.Available,
		KeyringLabel:             krStatus.Label,
		KeyringUnavailableReason: krStatus.UnavailableReason,
		UnlockedKeyCount:         int32(keys),
		SessionPasswordCount:     int32(pwds),
	}
	b.mu.Lock()
	b.lastDiagnostics = &desktopv1.SshAuthDiagnostics{
		SshAvailable:             diag.SshAvailable,
		SshVersion:               diag.SshVersion,
		InteractiveSupported:     diag.InteractiveSupported,
		AgentSource:              diag.AgentSource,
		AgentDetail:              diag.AgentDetail,
		KeyringAvailable:         diag.KeyringAvailable,
		KeyringLabel:             diag.KeyringLabel,
		KeyringUnavailableReason: diag.KeyringUnavailableReason,
	}
	b.mu.Unlock()
	return diag
}

// SnapshotDiagnostics builds an SshAuthDiagnostics carrying the live vault
// counts overlaid onto the last cached probe result without spawning external
// subprocesses (safe to call from synchronous vault state-change callbacks).
func (b *Broker) SnapshotDiagnostics(unlockedKeys, unlockedPasswords int) *desktopv1.SshAuthDiagnostics {
	b.mu.Lock()
	cached := b.lastDiagnostics
	b.mu.Unlock()
	out := &desktopv1.SshAuthDiagnostics{
		UnlockedKeyCount:     int32(unlockedKeys),
		SessionPasswordCount: int32(unlockedPasswords),
	}
	if cached != nil {
		out.SshAvailable = cached.SshAvailable
		out.SshVersion = cached.SshVersion
		out.InteractiveSupported = cached.InteractiveSupported
		out.AgentSource = cached.AgentSource
		out.AgentDetail = cached.AgentDetail
		out.KeyringAvailable = cached.KeyringAvailable
		out.KeyringLabel = cached.KeyringLabel
		out.KeyringUnavailableReason = cached.KeyringUnavailableReason
	}
	return out
}

// PrepareAttempt builds the per-attempt authentication environment (strict
// BatchMode, silent vault/keyring reuse, silent agent-only, or granted
// interactive askpass + conditional HostAgentProxy).
func (b *Broker) PrepareAttempt(ctx context.Context, req sshworker.PrepareAttemptRequest) (*sshworker.AttemptHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runner := req.Runner
	if runner == nil {
		runner = &sshworker.Runner{}
	}

	settings := b.vault.Settings()
	nonInteractive := req.Config.GetNonInteractiveOnly()
	banner, sshAvail := b.detectSSH(ctx, runner)
	openSSHOK := sshAvail && sshworker.SupportsInteractiveAuth(banner)
	eligible := settings.InteractiveAuthEnabled && !nonInteractive && openSSHOK

	// SilentAgentOnly (StopRemoteWorker / locateRemoteBinaryForStop / runDirectBridge):
	// attach already-unlocked vault keys + resolved upstream SSH_AUTH_SOCK under
	// strict BatchMode=yes without spawning an askpass server.
	if req.SilentAgentOnly {
		if nonInteractive {
			return noopAttemptHandle(ctx, eligible), nil
		}
		return b.prepareSilentAgentOnly(ctx, runner, req.Config, eligible)
	}

	// Mode 3: Opted out, OpenSSH < 8.5, or ungranted external RPC without
	// AllowSilentVaultReuse -> strict BatchMode=yes with zero vault/keyring access.
	if !eligible || (req.ClaimedGrant == nil && !req.AllowSilentVaultReuse) {
		return noopAttemptHandle(ctx, eligible), nil
	}

	// Resolve target + any ProxyJump hops, scan known_hosts, and collect
	// candidate identity files.
	hops, targetResolved, candidateIDFiles, verifiedFPs := b.resolveHopsAndIdentityFiles(ctx, runner, req.Config)

	// Pre-load already-unlocked vault keys and consent-pinned keyring keys into
	// memory (never flowing key passphrases through askpass stdout).
	preloadedKeys, preloadedKeyIDs := b.preloadCandidateKeys(ctx, candidateIDFiles, true)

	// Resolve upstream SSH agent socket.
	identityAgentCfg := ""
	if targetResolved != nil {
		identityAgentCfg = targetResolved.Values["identityagent"]
	}
	upstream := b.agentResolver.Resolve(ctx, identityAgentCfg)

	var (
		proxy         *HostAgentProxy
		proxySockPath string
	)
	if len(preloadedKeys) > 0 {
		p, err := NewHostAgentProxy(HostAgentProxyOptions{
			InitialKeys:    preloadedKeys,
			UpstreamSocket: upstream.SocketPath,
		})
		if err != nil {
			return nil, fmt.Errorf("start local SSH agent proxy: %w", err)
		}
		proxy = p
		proxySockPath = p.SocketPath()
	}
	plan := PlanAgentOptions(len(preloadedKeys), proxySockPath, upstream, req.Config.GetForwardAgent())

	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	pendingSaves := NewPendingSaveTracker()
	var askpassSrvRef atomic.Pointer[AskpassServer]
	stderrRelay := NewPreAuthStderrRelay(func() {
		pendingSaves.OnStderrPermissionDenied()
		if srv := askpassSrvRef.Load(); srv != nil {
			srv.InvalidateTriedAutoCredentials()
		}
	})

	grantID := ""
	isTest := false
	if req.ClaimedGrant != nil {
		grantID = req.ClaimedGrant.GrantID
		isTest = req.ClaimedGrant.Action == sshworker.SignInActionTest
	}

	krStatus := b.keyring.CheckAvailability(ctx)
	classifyCtx := PromptClassificationContext{
		HubScope:          req.HubScope,
		OwnerUserID:       req.OwnerUserID,
		HostRowID:         req.HostRowID,
		HostLabel:         req.HostLabel,
		Hops:              hops,
		CandidateKeyPaths: candidateIDFiles,
		KeyringAvailable:  krStatus.Available,
		KeyringLabel:      krStatus.Label,
		IsTest:            isTest,
	}

	var (
		askpassSrv *AskpassServer
		bridgeUI   = &brokerPromptAdapter{broker: b}
	)
	askpassSrv, err := NewAskpassServer(attemptCtx, AskpassServerOptions{
		GrantID:       grantID,
		ClassifyCtx:   classifyCtx,
		Vault:         b.vault,
		Keyring:       b.keyring,
		PendingSaves:  pendingSaves,
		StderrRelay:   stderrRelay,
		PromptHandler: bridgeUI,
		SilentOnly:    req.ClaimedGrant == nil,
		CancelAttempt: cancelAttempt,
		OnKeyUnlocked: func(u *UnlockedKey) {
			if proxy != nil {
				proxy.AddKey(u)
			}
		},
	})
	if err != nil {
		cancelAttempt()
		if proxy != nil {
			_ = proxy.Close()
		}
		return nil, fmt.Errorf("start local SSH askpass server: %w", err)
	}
	askpassSrvRef.Store(askpassSrv)
	bridgeUI.setServer(askpassSrv)

	strictYes := true
	if targetResolved != nil {
		strictYes = sshworker.ResolveHostKeyCheckingPolicy(targetResolved.Values) == sshworker.HostKeyCheckingStrict
	}

	execCfg := &sshworker.AttemptExecConfig{
		Interactive:              true,
		StrictHostKeyCheckingYes: strictYes,
		AddKeysToAgentNo:         true,
		UpdateHostKeysNo:         true,
		IdentityAgentPath:        plan.IdentityAgentPath,
		SSHAuthSock:              plan.SSHAuthSockEnv,
		ForwardAgentValue:        plan.ForwardAgentValue,
		AskpassEnv:               askpassSrv.Env(b.helperExecPath),
		StderrSink:               stderrRelay,
	}

	var closeOnce sync.Once
	return &sshworker.AttemptHandle{
		AttemptCtx:              attemptCtx,
		ExecConfig:              execCfg,
		InteractiveEligible:     eligible,
		VerifiedHopFingerprints: verifiedFPs,
		UsedKeyIDs: func() []string {
			seen := make(map[string]struct{}, len(preloadedKeyIDs))
			var out []string
			for _, id := range preloadedKeyIDs {
				if _, dup := seen[id]; !dup {
					seen[id] = struct{}{}
					out = append(out, id)
				}
			}
			for _, id := range askpassSrv.UsedKeyIDs() {
				if _, dup := seen[id]; !dup {
					seen[id] = struct{}{}
					out = append(out, id)
				}
			}
			return out
		},
		CommitPendingSaves: func(commitCtx context.Context) error {
			stderrRelay.Stop()
			askpassSrv.MarkAuthenticated()
			return pendingSaves.CommitOnAuthSuccess(commitCtx, b.vault, b.keyring)
		},
		OnAuthFailed: func() {
			askpassSrv.InvalidateTriedAutoCredentials()
			b.agentResolver.InvalidateCache()
		},
		Close: func() {
			closeOnce.Do(func() {
				stderrRelay.Stop()
				pendingSaves.DiscardAll()
				cancelAttempt()
				_ = askpassSrv.Close()
				if proxy != nil {
					_ = proxy.Close()
				}
			})
		},
	}, nil
}

func (b *Broker) prepareSilentAgentOnly(
	ctx context.Context,
	runner *sshworker.Runner,
	cfg *leapmuxv1.SshHostConfig,
	eligible bool,
) (*sshworker.AttemptHandle, error) {
	_, targetResolved, candidateIDFiles, verifiedFPs := b.resolveHopsAndIdentityFiles(ctx, runner, cfg)
	// Reuse already-unlocked session vault signers (do not trigger keyring I/O
	// on stop/helper commands unless already unlocked).
	preloadedKeys, preloadedKeyIDs := b.preloadCandidateKeys(ctx, candidateIDFiles, false)

	identityAgentCfg := ""
	if targetResolved != nil {
		identityAgentCfg = targetResolved.Values["identityagent"]
	}
	upstream := b.agentResolver.Resolve(ctx, identityAgentCfg)

	var (
		proxy         *HostAgentProxy
		proxySockPath string
	)
	if len(preloadedKeys) > 0 {
		p, err := NewHostAgentProxy(HostAgentProxyOptions{
			InitialKeys:    preloadedKeys,
			UpstreamSocket: upstream.SocketPath,
		})
		if err != nil {
			return nil, fmt.Errorf("start local SSH agent proxy: %w", err)
		}
		proxy = p
		proxySockPath = p.SocketPath()
	}
	plan := PlanAgentOptions(len(preloadedKeys), proxySockPath, upstream, cfg.GetForwardAgent())

	var execCfg *sshworker.AttemptExecConfig
	if plan.IdentityAgentPath != "" || plan.SSHAuthSockEnv != "" || plan.ForwardAgentValue != "" {
		execCfg = &sshworker.AttemptExecConfig{
			Interactive:       false,
			AddKeysToAgentNo:  true,
			IdentityAgentPath: plan.IdentityAgentPath,
			SSHAuthSock:       plan.SSHAuthSockEnv,
			ForwardAgentValue: plan.ForwardAgentValue,
		}
	}

	var closeOnce sync.Once
	return &sshworker.AttemptHandle{
		AttemptCtx:              ctx,
		ExecConfig:              execCfg,
		InteractiveEligible:     eligible,
		VerifiedHopFingerprints: verifiedFPs,
		UsedKeyIDs: func() []string {
			return append([]string(nil), preloadedKeyIDs...)
		},
		CommitPendingSaves: func(context.Context) error { return nil },
		OnAuthFailed:       func() { b.agentResolver.InvalidateCache() },
		Close: func() {
			closeOnce.Do(func() {
				if proxy != nil {
					_ = proxy.Close()
				}
			})
		},
	}, nil
}

func noopAttemptHandle(ctx context.Context, eligible bool) *sshworker.AttemptHandle {
	return &sshworker.AttemptHandle{
		AttemptCtx:          ctx,
		ExecConfig:          nil,
		InteractiveEligible: eligible,
		UsedKeyIDs:          func() []string { return nil },
		CommitPendingSaves:  func(context.Context) error { return nil },
		OnAuthFailed:        func() {},
		Close:               func() {},
	}
}

func (b *Broker) resolveHopsAndIdentityFiles(
	ctx context.Context,
	runner *sshworker.Runner,
	cfg *leapmuxv1.SshHostConfig,
) (hops []HopExpectation, targetResolved *sshworker.ResolvedSSHConfig, idFiles []string, verifiedFPs string) {
	resolved, err := runner.ResolveSSHConfigFull(ctx, cfg)
	if err != nil || resolved == nil {
		// Fall back to config fields if ssh -G cannot execute (e.g. fake ssh test script).
		parsed, pErr := sshworker.ParseTarget(cfg.GetTarget())
		if pErr == nil {
			user := cmp.Or(cfg.GetUser(), parsed.User)
			port := int(cmp.Or(cfg.GetPort(), parsed.Port, 22))
			h := HopExpectation{
				User:         user,
				Hostname:     parsed.Host,
				Port:         port,
				HopTupleHash: HopTupleHash(user, parsed.Host, port),
				HopLabel:     formatHopLabel(user, parsed.Host),
			}
			hops = append(hops, h)
		}
		if cfg.GetIdentityFile() != "" {
			idFiles = append(idFiles, cfg.GetIdentityFile())
		}
		return hops, nil, idFiles, ""
	}
	targetResolved = resolved

	seenID := make(map[string]struct{})
	addIDFile := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || strings.EqualFold(p, "none") {
			return
		}
		if _, dup := seenID[p]; dup {
			return
		}
		seenID[p] = struct{}{}
		idFiles = append(idFiles, p)
	}
	if cfg.GetIdentityFile() != "" {
		addIDFile(cfg.GetIdentityFile())
	}

	// Resolve any ProxyJump chain first so jump hops precede the target hop.
	proxyJump := strings.TrimSpace(resolved.Values["proxyjump"])
	if proxyJump == "" {
		proxyJump = strings.TrimSpace(cfg.GetProxyJump())
	}
	var jumpSpecs []string
	if proxyJump != "" && !strings.EqualFold(proxyJump, "none") {
		for _, part := range strings.Split(proxyJump, ",") {
			if part = strings.TrimSpace(part); part != "" {
				jumpSpecs = append(jumpSpecs, part)
			}
		}
	}

	buildHop := func(hopCfg *leapmuxv1.SshHostConfig, hopRes *sshworker.ResolvedSSHConfig, hasProxyJump bool) HopExpectation {
		user := strings.TrimSpace(hopRes.Values["user"])
		hostname := strings.TrimSpace(hopRes.Values["hostname"])
		if hostname == "" {
			if parsed, pErr := sshworker.ParseTarget(hopCfg.GetTarget()); pErr == nil {
				hostname = parsed.Host
			}
		}
		hostKeyAlias := strings.TrimSpace(hopRes.Values["hostkeyalias"])
		if strings.EqualFold(hostKeyAlias, "none") {
			hostKeyAlias = ""
		}
		port := 22
		if p, pErr := strconv.Atoi(strings.TrimSpace(hopRes.Values["port"])); pErr == nil && p > 0 {
			port = p
		}
		proxyCmd := strings.TrimSpace(hopRes.Values["proxycommand"])
		opaqueProxyCmd := proxyCmd != "" && !strings.EqualFold(proxyCmd, "none") && !hasProxyJump

		var prefAuths []string
		if rawPref := strings.TrimSpace(hopRes.Values["preferredauthentications"]); rawPref != "" {
			for _, m := range strings.Split(rawPref, ",") {
				if m = strings.TrimSpace(m); m != "" {
					prefAuths = append(prefAuths, m)
				}
			}
		}

		hop := HopExpectation{
			User:                     user,
			Hostname:                 hostname,
			HostKeyAlias:             hostKeyAlias,
			Port:                     port,
			HopTupleHash:             HopTupleHash(user, cmp.Or(hostKeyAlias, hostname), port),
			HopLabel:                 formatHopLabel(user, cmp.Or(hostKeyAlias, hostname)),
			HostKeyCheckingDisabled:  sshworker.ResolveHostKeyCheckingPolicy(hopRes.Values) == sshworker.HostKeyCheckingDisabled,
			OpaqueProxyCommand:       opaqueProxyCmd,
			PreferredAuthentications: prefAuths,
		}
		khPaths := sshworker.ResolveKnownHostsPathsFromResolved(runner, hopCfg, hopRes.Values)
		if khTarget := sshworker.KnownHostsEntryFromResolved(hopRes.Values); khTarget != "" {
			hop.TrustedFingerprints = ScanKnownHostsFingerprintsForTarget(khPaths, khTarget)
		} else if hop.HostKeyAlias != "" {
			hop.TrustedFingerprints = ScanKnownHostsFingerprintsForTarget(khPaths, hop.HostKeyAlias)
		} else {
			hop.TrustedFingerprints = ScanKnownHostsFingerprints(khPaths, hop.HostToken(), hop.Port)
		}
		for _, idf := range hopRes.Multi["identityfile"] {
			addIDFile(idf)
		}
		return hop
	}

	for _, jumpTarget := range jumpSpecs {
		jumpCfg := &leapmuxv1.SshHostConfig{Target: jumpTarget}
		jumpRes, jErr := runner.ResolveSSHConfigFull(ctx, jumpCfg)
		if jErr == nil && jumpRes != nil {
			hops = append(hops, buildHop(jumpCfg, jumpRes, false))
		}
	}
	hops = append(hops, buildHop(cfg, resolved, len(jumpSpecs) > 0))

	// Build a deterministic fingerprint digest string across all hops.
	var fpParts []string
	for _, h := range hops {
		if len(h.TrustedFingerprints) > 0 {
			fpParts = append(fpParts, h.UserHostKey()+"="+strings.Join(h.TrustedFingerprints, ","))
		}
	}
	verifiedFPs = strings.Join(fpParts, ";")
	return hops, targetResolved, idFiles, verifiedFPs
}

func formatHopLabel(user, host string) string {
	host = unbracketHost(strings.TrimSpace(host))
	if user != "" && host != "" {
		return user + "@" + host
	}
	return host
}

func (b *Broker) preloadCandidateKeys(ctx context.Context, candidateIDFiles []string, allowKeyringLoad bool) ([]*UnlockedKey, []string) {
	homeDir, _ := os.UserHomeDir()
	var (
		keys   []*UnlockedKey
		keyIDs []string
		seen   = make(map[string]struct{})
	)
	for _, rawPath := range candidateIDFiles {
		expanded := pathutil.ExpandHome(rawPath, homeDir)
		info := InspectLocalKeyFile(expanded)
		if info.Format != KeyFormatSoftware || info.PublicKeyFingerprint == "" {
			continue
		}
		keyID := KeyAccount(info.CanonicalPath, info.PublicKeyFingerprint)
		if _, dup := seen[keyID]; dup {
			continue
		}

		if uk, ok := b.vault.GetKey(keyID); ok {
			seen[keyID] = struct{}{}
			keys = append(keys, uk)
			keyIDs = append(keyIDs, keyID)
			continue
		}

		if !allowKeyringLoad || b.keyring == nil {
			continue
		}
		pass, acct, found, err := b.keyring.LoadKeyPassphrase(ctx, info.CanonicalPath, info.PublicKeyFingerprint)
		if err != nil || !found {
			continue
		}
		pemBytes, readErr := os.ReadFile(info.CanonicalPath)
		if readErr != nil {
			clear(pass)
			continue
		}
		rawKey, parseErr := ssh.ParseRawPrivateKeyWithPassphrase(pemBytes, pass)
		clear(pass)
		if parseErr != nil {
			// Saved passphrase is stale/wrong: mark stale so we escalate to UI
			// cleanly on askpass instead of retrying it again.
			b.keyring.MarkStale(acct)
			continue
		}
		uk, storeErr := b.vault.StoreKey(keyID, info.CanonicalPath, rawKey)
		if storeErr != nil {
			continue
		}
		seen[keyID] = struct{}{}
		keys = append(keys, uk)
		keyIDs = append(keyIDs, keyID)
	}
	return keys, keyIDs
}

type brokerPromptAdapter struct {
	broker *Broker
	mu     sync.Mutex
	srv    *AskpassServer
}

func (a *brokerPromptAdapter) setServer(srv *AskpassServer) {
	a.mu.Lock()
	a.srv = srv
	a.mu.Unlock()
}

func (a *brokerPromptAdapter) PromptUser(ctx context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
	if a.broker.onPrompt == nil {
		return PromptReply{Cancelled: true}, errors.New("no Desktop SSH prompt handler registered")
	}
	replyCh := make(chan PromptReply, 1)
	a.broker.mu.Lock()
	a.broker.pendingPrompts[ev.GetPromptId()] = &pendingPromptWaiter{replyCh: replyCh}
	a.broker.mu.Unlock()

	defer func() {
		a.broker.mu.Lock()
		delete(a.broker.pendingPrompts, ev.GetPromptId())
		a.broker.mu.Unlock()
	}()

	a.broker.onPrompt(ev)

	select {
	case reply := <-replyCh:
		return reply, nil
	case <-ctx.Done():
		a.EmitPromptClosed(ev.GetPromptId(), "cancelled")
		return PromptReply{Cancelled: true}, ctx.Err()
	}
}

func (a *brokerPromptAdapter) EmitPrompt(ev *desktopv1.SshAuthPromptEvent) {
	a.mu.Lock()
	srv := a.srv
	a.mu.Unlock()

	a.broker.mu.Lock()
	a.broker.pendingPrompts[ev.GetPromptId()] = &pendingPromptWaiter{touch: srv}
	a.broker.mu.Unlock()

	if a.broker.onPrompt != nil {
		a.broker.onPrompt(ev)
	}
}

func (a *brokerPromptAdapter) EmitPromptClosed(promptID, reason string) {
	a.broker.mu.Lock()
	delete(a.broker.pendingPrompts, promptID)
	a.broker.mu.Unlock()

	if a.broker.onPromptClosed != nil {
		a.broker.onPromptClosed(promptID, reason)
	}
}

// ScanKnownHostsFingerprints scans all resolved OpenSSH known_hosts files for
// trusted, non-revoked host-key SHA-256 fingerprints matching (hostToken, port).
// For resolved `ssh -G` hops that may set HostKeyAlias on a non-22 port, pass
// sshworker.KnownHostsEntryFromResolved to ScanKnownHostsFingerprintsForTarget
// instead.
func ScanKnownHostsFingerprints(paths []string, hostToken string, port int) []string {
	cleanHost := strings.ToLower(unbracketHost(strings.TrimSpace(hostToken)))
	if cleanHost == "" || len(paths) == 0 {
		return nil
	}
	target := cleanHost
	if port > 0 && port != 22 {
		target = fmt.Sprintf("[%s]:%d", cleanHost, port)
	}
	return ScanKnownHostsFingerprintsForTarget(paths, target)
}

// ScanKnownHostsFingerprintsForTarget scans all resolved OpenSSH known_hosts
// files for trusted, non-revoked host-key SHA-256 fingerprints matching an
// already-formatted OpenSSH known_hosts target token (such as "example.com",
// "[example.com]:2222", or a portless HostKeyAlias from
// sshworker.KnownHostsEntryFromResolved). It skips missing files, advances past
// unparseable lines via ssh.ParseKnownHosts's rest, ignores @cert-authority
// lines, excludes any key marked @revoked in any file, and matches plaintext,
// wildcard, negated, and salted |1| hashed patterns directly without invoking
// random-salt knownhosts.HashHostname.
func ScanKnownHostsFingerprintsForTarget(paths []string, knownHostsTarget string) []string {
	target := strings.ToLower(strings.TrimSpace(knownHostsTarget))
	if target == "" || len(paths) == 0 {
		return nil
	}

	revokedBlobs := make(map[string]struct{})
	var candidates []ssh.PublicKey

	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			// Skip missing or unreadable known_hosts files (e.g. ~/.ssh/known_hosts2).
			continue
		}
		rest := raw
		for len(rest) > 0 {
			marker, hosts, pubKey, _, nextRest, parseErr := ssh.ParseKnownHosts(rest)
			if parseErr != nil {
				// Advance strictly past the malformed line so subsequent valid
				// entries in the same file are still read.
				nl := bytes.IndexByte(rest, '\n')
				if nl < 0 {
					break
				}
				rest = rest[nl+1:]
				continue
			}
			rest = nextRest
			if pubKey == nil {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(marker)) {
			case "cert-authority":
				continue
			case "revoked":
				revokedBlobs[string(pubKey.Marshal())] = struct{}{}
			case "":
				if knownHostsLineMatches(hosts, target) {
					candidates = append(candidates, pubKey)
				}
			}
		}
	}

	seenFP := make(map[string]struct{}, len(candidates))
	var out []string
	for _, pub := range candidates {
		if _, revoked := revokedBlobs[string(pub.Marshal())]; revoked {
			continue
		}
		fp := ssh.FingerprintSHA256(pub)
		if _, dup := seenFP[fp]; dup {
			continue
		}
		seenFP[fp] = struct{}{}
		out = append(out, fp)
	}
	slices.Sort(out)
	return out
}

func knownHostsLineMatches(patterns []string, target string) bool {
	matched := false
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "!") {
			if matchKnownHostsHostPattern(pat[1:], target) {
				return false
			}
			continue
		}
		if matchKnownHostsHostPattern(pat, target) {
			matched = true
		}
	}
	return matched
}

func matchKnownHostsHostPattern(pattern, target string) bool {
	if strings.HasPrefix(pattern, "|1|") {
		rest := pattern[3:]
		saltB64, hashB64, ok := strings.Cut(rest, "|")
		if !ok || saltB64 == "" || hashB64 == "" {
			return false
		}
		salt, err1 := base64.StdEncoding.DecodeString(saltB64)
		expected, err2 := base64.StdEncoding.DecodeString(hashB64)
		if err1 != nil || err2 != nil || len(salt) == 0 || len(expected) == 0 {
			return false
		}
		mac := hmac.New(sha1.New, salt)
		_, _ = mac.Write([]byte(target))
		actual := mac.Sum(nil)
		return len(actual) == len(expected) && subtle.ConstantTimeCompare(actual, expected) == 1
	}
	return matchSSHGlob(strings.ToLower(pattern), target)
}

// matchSSHGlob matches OpenSSH known_hosts wildcard patterns supporting '*'
// (zero or more arbitrary characters) and '?' (any single character).
func matchSSHGlob(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}
