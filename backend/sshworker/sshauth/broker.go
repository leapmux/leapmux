package sshauth

import (
	"cmp"
	"context"
	"crypto/rand"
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
	"github.com/leapmux/leapmux/util/oskeyring"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	defaultSignInGrantTTL = 30 * time.Second
	maxProxyJumpDepth     = 8
	maxResolvedHops       = 16
)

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
	id            uint64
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
	OnPromptClosed   func(promptID string, reason desktopv1.SshAuthPromptCloseReason)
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
	onPromptClosed func(promptID string, reason desktopv1.SshAuthPromptCloseReason)
	onStateChanged func(unlockedKeys, unlockedPasswords int)

	mu               sync.Mutex
	grants           map[string]*storedGrant
	pendingPrompts   map[string]*pendingPromptWaiter
	nextCancellerID  uint64
	parkedCancellers []parkedCanceller
	lastDiagnostics  *desktopv1.SshAuthDiagnostics
	keyringStatus    oskeyring.Status
	keyringStatusSet bool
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
		OnSleepSkewLock: b.lockSessionState,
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
// Call the returned unregister function from Supervisor.Shutdown so retired
// stores and supervisors are not retained by a process-wide Broker.
func (b *Broker) RegisterParkedTestCanceller(cancelByGrant func(grantID string) bool, closeAll func()) func() {
	if cancelByGrant == nil && closeAll == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextCancellerID++
	id := b.nextCancellerID
	b.parkedCancellers = append(b.parkedCancellers, parkedCanceller{
		id:            id,
		cancelByGrant: cancelByGrant,
		closeAll:      closeAll,
	})
	b.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			b.parkedCancellers = slices.DeleteFunc(b.parkedCancellers, func(c parkedCanceller) bool {
				return c.id == id
			})
			b.mu.Unlock()
		})
	}
}

// ResolveVerifiedHopFingerprints computes the verified known_hosts fingerprint
// digest for cfg without starting askpass or agent-proxy IPC listeners.
func (b *Broker) ResolveVerifiedHopFingerprints(ctx context.Context, runner *sshworker.Runner, cfg *leapmuxv1.SshHostConfig) string {
	if runner == nil {
		runner = &sshworker.Runner{}
	}
	_, _, _, verifiedFPs := b.resolveHopsAndIdentityFiles(ctx, runner, cfg, true)
	return verifiedFPs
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
	_, ok := b.lookupGrant(grantID, gatewayWorkerID, hostID, cfg, allowedActions, false)
	return ok
}

// ConsumeGrant atomically validates and consumes a single-use grant.
func (b *Broker) ConsumeGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []sshworker.SignInAction) (*sshworker.ClaimedGrant, bool) {
	return b.lookupGrant(grantID, gatewayWorkerID, hostID, cfg, allowedActions, true)
}

func (b *Broker) lookupGrant(
	grantID, gatewayWorkerID, hostID string,
	cfg *leapmuxv1.SshHostConfig,
	allowedActions []sshworker.SignInAction,
	consume bool,
) (*sshworker.ClaimedGrant, bool) {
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
	if !ok || !grantMatches(sg.grant, gatewayWorkerID, hostID, canonTarget, allowedActions) {
		return nil, false
	}
	if consume {
		delete(b.grants, grantID)
	}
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
		if w.touch != nil && !cancelled {
			b.mu.Unlock()
			return nil
		}
		delete(b.pendingPrompts, promptID)
	}
	b.mu.Unlock()

	if !ok {
		return fmt.Errorf("unknown or already-resolved SSH auth prompt %q", promptID)
	}
	if w.touch != nil {
		w.touch.CancelTouchPrompt(promptID)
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

// lockSessionState deletes all unconsumed sign-in grants, cancels all active
// pending prompts, and closes all parked Test sessions. Callers must not hold
// b.mu or b.vault.mu.
func (b *Broker) lockSessionState() {
	b.mu.Lock()
	clear(b.grants)
	prompts := b.pendingPrompts
	b.pendingPrompts = make(map[string]*pendingPromptWaiter)
	cancellers := append([]parkedCanceller(nil), b.parkedCancellers...)
	b.mu.Unlock()

	for promptID, w := range prompts {
		if w.touch != nil {
			w.touch.CancelTouchPrompt(promptID)
			continue
		}
		if w.replyCh != nil {
			select {
			case w.replyCh <- PromptReply{Cancelled: true}:
			default:
			}
		}
		if b.onPromptClosed != nil {
			b.onPromptClosed(promptID, desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED)
		}
	}
	for _, c := range cancellers {
		if c.closeAll != nil {
			c.closeAll()
		}
	}
}

// LockCredentials clears all unconsumed grants, cancels active pending prompts,
// closes all parked Test sessions, and wipes all in-memory unlocked keys and
// session passwords without touching OS keyring entries.
func (b *Broker) LockCredentials() (unlockedKeys, unlockedPasswords int) {
	b.lockSessionState()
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
// When LockOnSleepOrScreenLock is enabled, the vault wipes in-memory entries
// and invokes lockSessionState to clear grants, prompts, and parked sessions.
func (b *Broker) NotifyOsSessionLocked() {
	b.vault.NotifySleepOrScreenLock()
}

func cloneDiagnosticsWithCounts(base *desktopv1.SshAuthDiagnostics, unlockedKeys, unlockedPasswords int) *desktopv1.SshAuthDiagnostics {
	return &desktopv1.SshAuthDiagnostics{
		SshAvailable:             base.GetSshAvailable(),
		SshVersion:               base.GetSshVersion(),
		InteractiveSupported:     base.GetInteractiveSupported(),
		AgentSource:              base.GetAgentSource(),
		AgentDetail:              base.GetAgentDetail(),
		KeyringAvailable:         base.GetKeyringAvailable(),
		KeyringLabel:             base.GetKeyringLabel(),
		KeyringUnavailableReason: base.GetKeyringUnavailableReason(),
		UnlockedKeyCount:         int32(unlockedKeys),
		SessionPasswordCount:     int32(unlockedPasswords),
	}
}

// Diagnostics gathers local OpenSSH, SSH agent, OS keyring, and vault counts
// for Preferences -> Desktop diagnostics. When refresh is false and runner is
// nil, it serves cached probe metadata with fresh vault counts if available.
func (b *Broker) Diagnostics(ctx context.Context, runner *sshworker.Runner, refresh bool) *desktopv1.SshAuthDiagnostics {
	if ctx == nil {
		ctx = context.Background()
	}
	if !refresh && runner == nil {
		b.mu.Lock()
		cached := b.lastDiagnostics
		b.mu.Unlock()
		if cached != nil {
			keys, pwds := b.vault.Counts()
			return cloneDiagnosticsWithCounts(cached, keys, pwds)
		}
	}

	var (
		banner    string
		available bool
		agentRes  UpstreamAgentResult
		krStatus  oskeyring.Status
		wg        sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		banner, available = b.detectSSH(ctx, runner)
	}()
	go func() {
		defer wg.Done()
		agentRes = b.agentResolver.DiscoverDiagnostics(ctx, refresh)
	}()
	go func() {
		defer wg.Done()
		krStatus = b.keyring.CheckAvailability(ctx)
	}()
	wg.Wait()

	probed := &desktopv1.SshAuthDiagnostics{
		SshAvailable:             available,
		SshVersion:               banner,
		InteractiveSupported:     available && sshworker.SupportsInteractiveAuth(banner),
		AgentSource:              agentRes.Source,
		AgentDetail:              agentRes.Detail,
		KeyringAvailable:         krStatus.Available,
		KeyringLabel:             krStatus.Label,
		KeyringUnavailableReason: krStatus.UnavailableReason,
	}

	// Store lastDiagnostics BEFORE reading final vault counts so concurrent
	// vault updates observed via SnapshotDiagnostics linearize cleanly.
	b.mu.Lock()
	b.lastDiagnostics = probed
	b.keyringStatus = krStatus
	b.keyringStatusSet = true
	b.mu.Unlock()

	keys, pwds := b.vault.Counts()
	return cloneDiagnosticsWithCounts(probed, keys, pwds)
}

// SnapshotDiagnostics builds an SshAuthDiagnostics carrying the live vault
// counts overlaid onto the last cached probe result without spawning external
// subprocesses (safe to call from synchronous vault state-change callbacks).
// Returns nil when Diagnostics has not probed yet so callers never emit
// fabricated zeroed probe metadata.
func (b *Broker) SnapshotDiagnostics(unlockedKeys, unlockedPasswords int) *desktopv1.SshAuthDiagnostics {
	b.mu.Lock()
	cached := b.lastDiagnostics
	b.mu.Unlock()
	if cached == nil {
		return nil
	}
	return cloneDiagnosticsWithCounts(cached, unlockedKeys, unlockedPasswords)
}

func (b *Broker) cachedKeyringStatus(ctx context.Context) oskeyring.Status {
	b.mu.Lock()
	if b.keyringStatusSet {
		st := b.keyringStatus
		b.mu.Unlock()
		return st
	}
	b.mu.Unlock()

	st := b.keyring.CheckAvailability(ctx)
	b.mu.Lock()
	b.keyringStatus = st
	b.keyringStatusSet = true
	b.mu.Unlock()
	return st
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

	// SilentAgentOnly (StopRemoteWorker): attach already-unlocked vault keys
	// plus resolved upstream SSH_AUTH_SOCK under strict BatchMode=yes without
	// spawning an askpass server.
	if req.SilentAgentOnly {
		if !eligible {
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
	hops, targetResolved, candidateIDFiles, verifiedFPs := b.resolveHopsAndIdentityFiles(ctx, runner, req.Config, true)

	// Pre-load already-unlocked vault keys and consent-pinned keyring keys into
	// memory (never flowing key passphrases through askpass stdout).
	silentOnly := req.ClaimedGrant == nil
	sess, err := b.prepareAgentSession(ctx, candidateIDFiles, targetResolved, req.Config, true, silentOnly)
	if err != nil {
		return nil, err
	}
	proxy := sess.proxy
	plan := sess.plan
	preloadedKeyIDs := sess.preloadedKeyIDs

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

	var krStatus oskeyring.Status
	if !silentOnly {
		krStatus = b.cachedKeyringStatus(ctx)
	}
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
	askpassSrv, err = NewAskpassServer(attemptCtx, AskpassServerOptions{
		GrantID:       grantID,
		ClassifyCtx:   classifyCtx,
		Vault:         b.vault,
		Keyring:       b.keyring,
		PendingSaves:  pendingSaves,
		StderrRelay:   stderrRelay,
		PromptHandler: bridgeUI,
		SilentOnly:    silentOnly,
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

type agentSession struct {
	proxy           *HostAgentProxy
	plan            AgentPlan
	preloadedKeyIDs []string
}

func (b *Broker) prepareAgentSession(
	ctx context.Context,
	candidateIDFiles []string,
	targetResolved *sshworker.ResolvedSSHConfig,
	cfg *leapmuxv1.SshHostConfig,
	allowKeyringLoad bool,
	silentOnly bool,
) (agentSession, error) {
	var (
		preloadedKeys   []*UnlockedKey
		preloadedKeyIDs []string
	)
	if len(candidateIDFiles) > 0 {
		preloadedKeys, preloadedKeyIDs = b.preloadCandidateKeys(ctx, candidateIDFiles, allowKeyringLoad, silentOnly)
	}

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
			return agentSession{}, fmt.Errorf("start local SSH agent proxy: %w", err)
		}
		proxy = p
		proxySockPath = p.SocketPath()
	}
	plan := PlanAgentOptions(len(preloadedKeys), proxySockPath, upstream, cfg.GetForwardAgent())
	return agentSession{
		proxy:           proxy,
		plan:            plan,
		preloadedKeyIDs: preloadedKeyIDs,
	}, nil
}

func (b *Broker) prepareSilentAgentOnly(
	ctx context.Context,
	runner *sshworker.Runner,
	cfg *leapmuxv1.SshHostConfig,
	eligible bool,
) (*sshworker.AttemptHandle, error) {
	var (
		targetResolved   *sshworker.ResolvedSSHConfig
		candidateIDFiles []string
		verifiedFPs      string
	)
	unlockedKeys, _ := b.vault.Counts()
	if unlockedKeys == 0 {
		// Empty-vault fast path: skip ProxyJump hop resolution, known_hosts
		// scanning, and identity-file inspection; only resolve target config
		// for IdentityAgent.
		if res, err := runner.ResolveSSHConfigFull(ctx, cfg); err == nil {
			targetResolved = res
		}
	} else {
		_, targetResolved, candidateIDFiles, verifiedFPs = b.resolveHopsAndIdentityFiles(ctx, runner, cfg, false)
	}

	// Reuse already-unlocked session vault signers (do not trigger keyring I/O
	// on stop/helper commands unless already unlocked).
	sess, err := b.prepareAgentSession(ctx, candidateIDFiles, targetResolved, cfg, false, true)
	if err != nil {
		return nil, err
	}
	proxy := sess.proxy
	plan := sess.plan
	preloadedKeyIDs := sess.preloadedKeyIDs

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

type resolvedHopRecord struct {
	cfg          *leapmuxv1.SshHostConfig
	resolved     *sshworker.ResolvedSSHConfig
	hasProxyJump bool
}

func parseProxyJumpSpecs(resolved *sshworker.ResolvedSSHConfig, fallback string) []string {
	proxyJump := ""
	if resolved != nil {
		proxyJump = strings.TrimSpace(resolved.Values["proxyjump"])
	}
	if proxyJump == "" {
		proxyJump = strings.TrimSpace(fallback)
	}
	if proxyJump == "" || strings.EqualFold(proxyJump, "none") {
		return nil
	}
	var specs []string
	for _, part := range strings.Split(proxyJump, ",") {
		if part = strings.TrimSpace(part); part != "" {
			specs = append(specs, part)
		}
	}
	return specs
}

func resolveJumpChain(
	ctx context.Context,
	runner *sshworker.Runner,
	jumpSpecs []string,
	depth int,
	ancestors map[string]struct{},
) []resolvedHopRecord {
	if len(jumpSpecs) == 0 || depth >= maxProxyJumpDepth {
		return nil
	}

	var filtered []string
	for _, spec := range jumpSpecs {
		key := strings.ToLower(strings.TrimSpace(spec))
		if key == "" {
			continue
		}
		if _, visited := ancestors[key]; visited {
			continue
		}
		filtered = append(filtered, spec)
	}
	if len(filtered) == 0 {
		return nil
	}

	resolveOne := func(spec string) []resolvedHopRecord {
		nextAncestors := make(map[string]struct{}, len(ancestors)+1)
		for k := range ancestors {
			nextAncestors[k] = struct{}{}
		}
		nextAncestors[strings.ToLower(strings.TrimSpace(spec))] = struct{}{}

		jumpCfg := &leapmuxv1.SshHostConfig{Target: spec}
		jumpRes, jErr := runner.ResolveSSHConfigFull(ctx, jumpCfg)
		if jErr != nil || jumpRes == nil {
			return nil
		}
		nestedSpecs := parseProxyJumpSpecs(jumpRes, "")
		nested := resolveJumpChain(ctx, runner, nestedSpecs, depth+1, nextAncestors)
		return append(nested, resolvedHopRecord{
			cfg:          jumpCfg,
			resolved:     jumpRes,
			hasProxyJump: len(nestedSpecs) > 0,
		})
	}

	if len(filtered) == 1 {
		return resolveOne(filtered[0])
	}

	// Resolve independent jump hops in a comma-separated ProxyJump list concurrently
	// while preserving their configured order.
	perSpec := make([][]resolvedHopRecord, len(filtered))
	var wg sync.WaitGroup
	wg.Add(len(filtered))
	for i, spec := range filtered {
		go func(idx int, s string) {
			defer wg.Done()
			perSpec[idx] = resolveOne(s)
		}(i, spec)
	}
	wg.Wait()

	var out []resolvedHopRecord
	for _, list := range perSpec {
		out = append(out, list...)
	}
	return out
}

func hopKnownHostsTarget(hop HopExpectation, values map[string]string) string {
	if khTarget := sshworker.KnownHostsEntryFromResolved(values); khTarget != "" {
		return khTarget
	}
	if hop.HostKeyAlias != "" {
		return strings.ToLower(strings.TrimSpace(hop.HostKeyAlias))
	}
	cleanHost := strings.ToLower(strings.TrimSpace(hop.HostToken()))
	if cleanHost == "" {
		return ""
	}
	if hop.Port > 0 && hop.Port != 22 {
		return fmt.Sprintf("[%s]:%d", cleanHost, hop.Port)
	}
	return cleanHost
}

func buildHopExpectation(rec resolvedHopRecord) HopExpectation {
	hopCfg := rec.cfg
	hopRes := rec.resolved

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
	opaqueProxyCmd := proxyCmd != "" && !strings.EqualFold(proxyCmd, "none") && !rec.hasProxyJump

	var prefAuths []string
	if rawPref := strings.TrimSpace(hopRes.Values["preferredauthentications"]); rawPref != "" {
		for _, m := range strings.Split(rawPref, ",") {
			if m = strings.TrimSpace(m); m != "" {
				prefAuths = append(prefAuths, m)
			}
		}
	}

	return HopExpectation{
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
}

func (b *Broker) resolveHopsAndIdentityFiles(
	ctx context.Context,
	runner *sshworker.Runner,
	cfg *leapmuxv1.SshHostConfig,
	scanKnownHosts bool,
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

	// Recursively resolve any ProxyJump chain with a visited-ancestor cycle
	// guard and hop-depth cap so jump hops precede the target hop.
	jumpSpecs := parseProxyJumpSpecs(resolved, cfg.GetProxyJump())
	ancestors := make(map[string]struct{}, 1)
	if targetKey := strings.ToLower(strings.TrimSpace(cfg.GetTarget())); targetKey != "" {
		ancestors[targetKey] = struct{}{}
	}
	jumpRecords := resolveJumpChain(ctx, runner, jumpSpecs, 0, ancestors)
	if len(jumpRecords) >= maxResolvedHops {
		jumpRecords = jumpRecords[:maxResolvedHops-1]
	}

	allRecords := make([]resolvedHopRecord, 0, len(jumpRecords)+1)
	allRecords = append(allRecords, jumpRecords...)
	allRecords = append(allRecords, resolvedHopRecord{
		cfg:          cfg,
		resolved:     resolved,
		hasProxyJump: len(jumpSpecs) > 0,
	})

	hops = make([]HopExpectation, len(allRecords))
	for i, rec := range allRecords {
		hops[i] = buildHopExpectation(rec)
		for _, idf := range rec.resolved.Multi["identityfile"] {
			addIDFile(idf)
		}
	}

	if scanKnownHosts {
		type khScanGroup struct {
			paths   []string
			targets []string
			indices []int
			hopTgt  map[int]string
		}
		groups := make(map[string]*khScanGroup)
		var groupOrder []string

		for i, rec := range allRecords {
			khTarget := hopKnownHostsTarget(hops[i], rec.resolved.Values)
			if khTarget == "" {
				continue
			}
			khPaths := sshworker.ResolveKnownHostsPathsFromResolved(runner, rec.cfg, rec.resolved.Values)
			if len(khPaths) == 0 {
				continue
			}
			pathKey := strings.Join(khPaths, "\x00")
			grp := groups[pathKey]
			if grp == nil {
				grp = &khScanGroup{
					paths:  khPaths,
					hopTgt: make(map[int]string),
				}
				groups[pathKey] = grp
				groupOrder = append(groupOrder, pathKey)
			}
			grp.indices = append(grp.indices, i)
			grp.targets = append(grp.targets, khTarget)
			grp.hopTgt[i] = strings.ToLower(strings.TrimSpace(khTarget))
		}

		// Scan each distinct known_hosts file set once across all hops sharing it.
		for _, key := range groupOrder {
			grp := groups[key]
			scanned := sshworker.ScanKnownHostsFingerprintsForTargets(grp.paths, grp.targets)
			for _, hopIdx := range grp.indices {
				hops[hopIdx].TrustedFingerprints = scanned[grp.hopTgt[hopIdx]]
			}
		}
	}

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

func (b *Broker) preloadCandidateKeys(ctx context.Context, candidateIDFiles []string, allowKeyringLoad, silentOnly bool) ([]*UnlockedKey, []string) {
	homeDir, _ := os.UserHomeDir()
	var (
		keys   []*UnlockedKey
		keyIDs []string
		seen   = make(map[string]struct{})
	)
	for _, rawPath := range candidateIDFiles {
		expanded := pathutil.ExpandHome(rawPath, homeDir)
		info := InspectLocalKeyFile(expanded)
		if info.Format != KeyFormatSoftware || !info.PrivateKeyReadable || !info.Encrypted || !info.CanVerifyLocally {
			continue
		}

		if info.PublicKeyFingerprint == "" {
			// .pub-less encrypted legacy PEM key: look up by canonical path in
			// the session vault without querying the OS keyring.
			if uk, ok := b.vault.GetKeyByPath(info.CanonicalPath); ok {
				if _, dup := seen[uk.KeyID]; !dup {
					seen[uk.KeyID] = struct{}{}
					keys = append(keys, uk)
					keyIDs = append(keyIDs, uk.KeyID)
				}
			}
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
		pass, acct, found, err := b.keyring.LoadKeyPassphrase(ctx, info.CanonicalPath, info.PublicKeyFingerprint, silentOnly)
		if err != nil || !found {
			continue
		}
		rawKey, parseErr := ssh.ParseRawPrivateKeyWithPassphrase(info.PEMBytes, pass)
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
		reason := desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED
		}
		a.EmitPromptClosed(ev.GetPromptId(), reason)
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

func (a *brokerPromptAdapter) EmitPromptClosed(promptID string, reason desktopv1.SshAuthPromptCloseReason) {
	a.broker.mu.Lock()
	delete(a.broker.pendingPrompts, promptID)
	a.broker.mu.Unlock()

	if a.broker.onPromptClosed != nil {
		a.broker.onPromptClosed(promptID, reason)
	}
}
