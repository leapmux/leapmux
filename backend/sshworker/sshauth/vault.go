package sshauth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/coder/quartz"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

const (
	// DefaultVaultSweepInterval is the default period between background
	// CredentialVault expiration sweeps.
	DefaultVaultSweepInterval = time.Minute

	// VaultSweepTimerTag tags the quartz timer used by
	// CredentialVault.StartSweep so tests can synchronize deterministically.
	VaultSweepTimerTag = "sshauth.vault_sweep"
)

// VaultClock supplies separate wall-clock and monotonic readings so
// CredentialVault enforces wall-clock maximum lifetimes across OS sleep and
// detects wall-vs-monotonic sleep skew deterministically in tests.
type VaultClock interface {
	// WallNow returns the current wall-clock time with any monotonic reading
	// stripped (equivalent to time.Now().Round(0)).
	WallNow() time.Time
	// MonoNow returns elapsed monotonic time since an arbitrary process epoch.
	// Unlike WallNow, monotonic time pauses while the OS is suspended.
	MonoNow() time.Duration
}

type quartzVaultClock struct {
	clk   quartz.Clock
	start time.Time
}

func newQuartzVaultClock(clk quartz.Clock) VaultClock {
	return &quartzVaultClock{
		clk:   clk,
		start: clk.Now(),
	}
}

func (c *quartzVaultClock) WallNow() time.Time {
	return c.clk.Now().Round(0)
}

func (c *quartzVaultClock) MonoNow() time.Duration {
	// For quartz.NewReal(), both start and Now() carry Go's monotonic reading so
	// Time.Sub measures elapsed monotonic duration (identical to time.Since).
	// For quartz.Mock, both use mock clock time so Advance moves both together.
	return c.clk.Now().Sub(c.start)
}

// VaultOptions configures a CredentialVault.
type VaultOptions struct {
	// Settings specifies the initial retention policy. When nil, DefaultSettings()
	// is used; when non-nil, its exact InteractiveAuthEnabled flag is preserved
	// while unspecified timeout presets resolve to their defaults.
	Settings        *Settings
	Clock           VaultClock
	SweepClock      quartz.Clock
	OnStateChange   func(unlockedKeys, unlockedPasswords int)
	OnSleepSkewLock func()
}

// UnlockedKey holds an in-memory decrypted SSH private key along with an
// ExtendedAgent keyring wrapping the raw key so RSA SHA-2 (rsa-sha2-256 and
// rsa-sha2-512) signatures work through SignWithFlags.
type UnlockedKey struct {
	KeyID       string
	KeyPath     string
	PublicKey   ssh.PublicKey
	Fingerprint string
	Signer      ssh.Signer
	Keyring     agent.ExtendedAgent
}

type vaultKeyEntry struct {
	key            UnlockedKey
	rawKey         any
	unlockedAtWall time.Time
	idleSinceWall  time.Time
	activeBridges  int
}

type vaultPasswordEntry struct {
	account        string
	origin         PasswordOrigin
	secret         []byte
	unlockedAtWall time.Time
	lastUsedWall   time.Time
}

// CredentialVault stores session-scoped unlocked SSH keys and opt-in session
// server passwords in memory, enforcing connection-aware idle eviction,
// wall-clock maximum lifetime, and optional lock-on-sleep/screen-lock wiping.
type CredentialVault struct {
	mu              sync.Mutex
	notifyMu        sync.Mutex
	clock           VaultClock
	sweepClock      quartz.Clock
	settings        Settings
	onStateChange   func(unlockedKeys, unlockedPasswords int)
	onSleepSkewLock func()

	lastWall time.Time
	lastMono time.Duration

	keys      map[string]*vaultKeyEntry
	passwords map[string]*vaultPasswordEntry // keyed by PasswordAccount(origin)
}

// NewCredentialVault creates a CredentialVault initialized with opts.
func NewCredentialVault(opts VaultOptions) *CredentialVault {
	sweepClk := opts.SweepClock
	if sweepClk == nil {
		sweepClk = quartz.NewReal()
	}
	clk := opts.Clock
	if clk == nil {
		clk = newQuartzVaultClock(sweepClk)
	}
	settings := DefaultSettings()
	if opts.Settings != nil {
		settings = NormalizeSettings(*opts.Settings)
	}
	return &CredentialVault{
		clock:           clk,
		sweepClock:      sweepClk,
		settings:        settings,
		onStateChange:   opts.OnStateChange,
		onSleepSkewLock: opts.OnSleepSkewLock,
		lastWall:        clk.WallNow().Round(0),
		lastMono:        clk.MonoNow(),
		keys:            make(map[string]*vaultKeyEntry),
		passwords:       make(map[string]*vaultPasswordEntry),
	}
}

// notifyStateChange serializes onStateChange callbacks under notifyMu (outside
// v.mu) and reads fresh counts right before invoking the callback so concurrent
// mutations never overwrite newer UI counts with stale values.
func (v *CredentialVault) notifyStateChange() {
	cb := v.onStateChange
	if cb == nil {
		return
	}
	v.notifyMu.Lock()
	defer v.notifyMu.Unlock()

	v.mu.Lock()
	keys, pwds := len(v.keys), len(v.passwords)
	v.mu.Unlock()

	cb(keys, pwds)
}

func (v *CredentialVault) finishMutation(changed, sleepLock bool) {
	if sleepLock && v.onSleepSkewLock != nil {
		v.onSleepSkewLock()
	}
	if changed {
		v.notifyStateChange()
	}
}

// Settings returns the current normalized vault settings.
func (v *CredentialVault) Settings() Settings {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.settings
}

// UpdateSettings replaces the vault settings, runs expiration checks under the
// new policy immediately, and emits a state-change notification if any
// credentials were evicted.
func (v *CredentialVault) UpdateSettings(s Settings) {
	v.mu.Lock()
	v.settings = NormalizeSettings(s)
	changed, sleepSkewed, _, _ := v.evictExpiredLocked()
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
}

// StoreKey parses rawKey (as returned by ssh.ParseRawPrivateKeyWithPassphrase)
// into a Signer and an in-memory ExtendedAgent keyring and stores it under
// keyID. Calling StoreKey for an already-present keyID preserves any active
// bridge use count while refreshing unlock and idle timestamps.
func (v *CredentialVault) StoreKey(keyID, keyPath string, rawKey any) (*UnlockedKey, error) {
	if keyID == "" {
		return nil, errors.New("vault key ID must not be empty")
	}
	if rawKey == nil {
		return nil, errors.New("vault private key must not be nil")
	}
	if ptr, ok := rawKey.(*ed25519.PrivateKey); ok {
		if ptr == nil {
			return nil, errors.New("vault ed25519 private key pointer must not be nil")
		}
		rawKey = *ptr
	}
	signer, err := ssh.NewSignerFromKey(rawKey)
	if err != nil {
		return nil, fmt.Errorf("create ssh signer from private key: %w", err)
	}
	kr, ok := agent.NewKeyring().(agent.ExtendedAgent)
	if !ok {
		return nil, errors.New("ssh agent keyring does not implement ExtendedAgent")
	}
	if err := kr.Add(agent.AddedKey{
		PrivateKey: rawKey,
		Comment:    keyPath,
	}); err != nil {
		return nil, fmt.Errorf("add private key to in-memory agent keyring: %w", err)
	}

	pub := signer.PublicKey()
	fp := ssh.FingerprintSHA256(pub)
	unlocked := UnlockedKey{
		KeyID:       keyID,
		KeyPath:     keyPath,
		PublicKey:   pub,
		Fingerprint: fp,
		Signer:      signer,
		Keyring:     kr,
	}

	v.mu.Lock()
	// Check sleep skew and evict expired entries before storing the fresh key
	// so a just-unlocked key is never immediately evicted by prior sleep skew.
	_, sleepSkewed, _, _ := v.evictExpiredLocked()
	nowWall := v.clock.WallNow().Round(0)
	var prevActive int
	if existing, ok := v.keys[keyID]; ok {
		prevActive = existing.activeBridges
		wipeKeyEntry(existing)
	}
	entry := &vaultKeyEntry{
		key:            unlocked,
		rawKey:         rawKey,
		unlockedAtWall: nowWall,
		activeBridges:  prevActive,
	}
	if prevActive == 0 {
		entry.idleSinceWall = nowWall
	}
	v.keys[keyID] = entry
	v.mu.Unlock()

	v.finishMutation(true, sleepSkewed)
	copyVal := unlocked
	return &copyVal, nil
}

// GetKey returns the unlocked key for keyID if present and not expired.
// Sleep skew and expiration are evaluated synchronously before returning.
func (v *CredentialVault) GetKey(keyID string) (*UnlockedKey, bool) {
	v.mu.Lock()
	changed, sleepSkewed, _, _ := v.evictExpiredLocked()
	entry, ok := v.keys[keyID]
	var out *UnlockedKey
	if ok {
		if entry.activeBridges == 0 {
			entry.idleSinceWall = v.clock.WallNow().Round(0)
		}
		copyVal := entry.key
		out = &copyVal
	}
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
	return out, ok
}

// GetKeyByPath returns the most recently unlocked valid key matching
// canonicalPath, enabling vault reuse for .pub-less encrypted legacy PEM keys
// whose public key fingerprint is unknown prior to decryption.
func (v *CredentialVault) GetKeyByPath(canonicalPath string) (*UnlockedKey, bool) {
	if canonicalPath == "" {
		return nil, false
	}
	v.mu.Lock()
	changed, sleepSkewed, _, _ := v.evictExpiredLocked()
	var matched *vaultKeyEntry
	for _, entry := range v.keys {
		if entry.key.KeyPath != canonicalPath {
			continue
		}
		if matched == nil || entry.unlockedAtWall.After(matched.unlockedAtWall) {
			matched = entry
		}
	}
	var out *UnlockedKey
	if matched != nil {
		if matched.activeBridges == 0 {
			matched.idleSinceWall = v.clock.WallNow().Round(0)
		}
		copyVal := matched.key
		out = &copyVal
	}
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
	return out, out != nil
}

// AcquireBridgeUse increments the active bridge/parked-session reference count
// for each keyID, pausing idle timeout eviction while activeBridges > 0.
func (v *CredentialVault) AcquireBridgeUse(keyIDs ...string) {
	if len(keyIDs) == 0 {
		return
	}
	v.mu.Lock()
	changed, sleepSkewed, _, _ := v.evictExpiredLocked()
	for _, id := range keyIDs {
		if entry, ok := v.keys[id]; ok {
			entry.activeBridges++
			entry.idleSinceWall = time.Time{}
		}
	}
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
}

// ReleaseBridgeUse decrements the active bridge/parked-session reference count
// for each keyID. When a key's active count reaches zero, its idle timeout
// starts counting from the current wall clock.
func (v *CredentialVault) ReleaseBridgeUse(keyIDs ...string) {
	if len(keyIDs) == 0 {
		return
	}
	v.mu.Lock()
	changed, sleepSkewed, _, _ := v.evictExpiredLocked()
	nowWall := v.clock.WallNow().Round(0)
	for _, id := range keyIDs {
		entry, ok := v.keys[id]
		if !ok {
			continue
		}
		if entry.activeBridges > 0 {
			entry.activeBridges--
		}
		if entry.activeBridges == 0 && entry.idleSinceWall.IsZero() {
			entry.idleSinceWall = nowWall
		}
	}
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
}

// StorePassword stores an opt-in session server password or PAM response in
// memory keyed by its full origin tuple. The caller's secret slice is copied.
func (v *CredentialVault) StorePassword(origin PasswordOrigin, secret []byte) (string, error) {
	if err := origin.validate(); err != nil {
		return "", err
	}
	account := PasswordAccount(origin)
	secretCopy := make([]byte, len(secret))
	copy(secretCopy, secret)

	v.mu.Lock()
	_, sleepSkewed, _, _ := v.evictExpiredLocked()
	nowWall := v.clock.WallNow().Round(0)
	if prev, ok := v.passwords[account]; ok {
		clear(prev.secret)
	}
	v.passwords[account] = &vaultPasswordEntry{
		account:        account,
		origin:         origin,
		secret:         secretCopy,
		unlockedAtWall: nowWall,
		lastUsedWall:   nowWall,
	}
	v.mu.Unlock()

	v.finishMutation(true, sleepSkewed)
	return account, nil
}

// LookupPassword searches session passwords matching query against any
// fingerprint in trustedFingerprints. Returns a fresh copy of the secret
// (caller must clear() it after use), the matched account key, and true on hit.
func (v *CredentialVault) LookupPassword(query PasswordLookup, trustedFingerprints []string) ([]byte, string, bool) {
	if len(trustedFingerprints) == 0 {
		return nil, "", false
	}
	v.mu.Lock()
	changed, sleepSkewed, _, _ := v.evictExpiredLocked()
	var (
		matchedSecret  []byte
		matchedAccount string
		found          bool
	)
	nowWall := v.clock.WallNow().Round(0)
	for _, fp := range trustedFingerprints {
		if fp == "" {
			continue
		}
		origin := query.withFingerprint(fp)
		account := PasswordAccount(origin)
		entry, ok := v.passwords[account]
		if !ok {
			continue
		}
		entry.lastUsedWall = nowWall
		matchedSecret = make([]byte, len(entry.secret))
		copy(matchedSecret, entry.secret)
		matchedAccount = account
		found = true
		break
	}
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
	return matchedSecret, matchedAccount, found
}

// EvictPassword removes and zeroizes one specific session password by account.
func (v *CredentialVault) EvictPassword(account string) bool {
	if account == "" {
		return false
	}
	v.mu.Lock()
	entry, ok := v.passwords[account]
	if ok {
		clear(entry.secret)
		delete(v.passwords, account)
	}
	v.mu.Unlock()

	v.finishMutation(ok, false)
	return ok
}

// EvictHostPasswords wipes and removes all session passwords belonging to
// hostRowID without touching unlocked SSH keys or other hosts' passwords.
func (v *CredentialVault) EvictHostPasswords(hostRowID string) int {
	if hostRowID == "" {
		return 0
	}
	v.mu.Lock()
	removed := 0
	for account, entry := range v.passwords {
		if entry.origin.HostRowID == hostRowID {
			clear(entry.secret)
			delete(v.passwords, account)
			removed++
		}
	}
	v.mu.Unlock()

	v.finishMutation(removed > 0, false)
	return removed
}

// NotifySleepOrScreenLock wipes all in-memory session credentials synchronously
// when LockOnSleepOrScreenLock is enabled. When disabled, it updates clock
// baselines and only evicts credentials that exceeded wall-clock limits.
func (v *CredentialVault) NotifySleepOrScreenLock() bool {
	v.mu.Lock()
	var changed, lockedByPolicy, sleepSkewed bool
	if v.settings.LockOnSleepOrScreenLock {
		changed = v.wipeAllLocked()
		v.lastWall = v.clock.WallNow().Round(0)
		v.lastMono = v.clock.MonoNow()
		lockedByPolicy = true
	} else {
		changed, sleepSkewed, _, _ = v.evictExpiredLocked()
	}
	v.mu.Unlock()

	v.finishMutation(changed, lockedByPolicy || sleepSkewed)
	return changed
}

// LockAll unconditionally wipes all unlocked SSH keys and session passwords
// from memory, zeroizing secret byte slices, and emits a state-change callback.
func (v *CredentialVault) LockAll() {
	v.mu.Lock()
	changed := v.wipeAllLocked()
	v.lastWall = v.clock.WallNow().Round(0)
	v.lastMono = v.clock.MonoNow()
	v.mu.Unlock()

	v.finishMutation(changed, false)
}

// Sweep runs sleep-skew and expiration eviction and notifies listeners if any
// entries were removed.
func (v *CredentialVault) Sweep() (unlockedKeys, unlockedPasswords int) {
	v.mu.Lock()
	changed, sleepSkewed, keys, pwds := v.evictExpiredLocked()
	v.mu.Unlock()

	v.finishMutation(changed, sleepSkewed)
	return keys, pwds
}

// StartSweep runs Sweep periodically on the vault's quartz.Clock until ctx is
// cancelled or the returned stop function is called. Calling stop cancels the
// sweep loop and waits for its goroutine to exit.
func (v *CredentialVault) StartSweep(ctx context.Context, interval time.Duration) func() {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = DefaultVaultSweepInterval
	}
	sweepCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if sweepCtx.Err() != nil {
				return
			}
			timer := v.sweepClock.NewTimer(interval, VaultSweepTimerTag)
			select {
			case <-sweepCtx.Done():
				timer.Stop(VaultSweepTimerTag)
				return
			case <-timer.C:
				v.Sweep()
			}
		}
	}()
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
}

// Counts returns the current counts of valid unlocked keys and session
// passwords after running synchronous expiration and sleep-skew checks.
func (v *CredentialVault) Counts() (unlockedKeys, unlockedPasswords int) {
	return v.Sweep()
}

// evictExpiredLocked checks sleep skew, wall-clock maximum lifetime, and
// connection-aware idle timeout. Caller must hold v.mu.
func (v *CredentialVault) evictExpiredLocked() (changed, sleepSkewed bool, keys, pwds int) {
	wallNow := v.clock.WallNow().Round(0)
	monoNow := v.clock.MonoNow()

	wallDelta := wallNow.Sub(v.lastWall)
	monoDelta := monoNow - v.lastMono
	if wallNow.After(v.lastWall) {
		v.lastWall = wallNow
	}
	if monoNow > v.lastMono {
		v.lastMono = monoNow
	}

	if v.settings.LockOnSleepOrScreenLock && wallDelta-monoDelta >= SleepSkewThreshold {
		changed = v.wipeAllLocked()
		return changed, true, len(v.keys), len(v.passwords)
	}

	maxDur, hasMax := MaxLifetimeDuration(v.settings.MaxLifetime)
	idleDur, hasIdle := IdleTimeoutDuration(v.settings.IdleTimeout)

	for id, entry := range v.keys {
		maxExpired := hasMax && wallNow.Sub(entry.unlockedAtWall) >= maxDur
		idleExpired := hasIdle && entry.activeBridges == 0 && !entry.idleSinceWall.IsZero() && wallNow.Sub(entry.idleSinceWall) >= idleDur
		if maxExpired || idleExpired {
			wipeKeyEntry(entry)
			delete(v.keys, id)
			changed = true
		}
	}

	for account, entry := range v.passwords {
		maxExpired := hasMax && wallNow.Sub(entry.unlockedAtWall) >= maxDur
		idleExpired := hasIdle && wallNow.Sub(entry.lastUsedWall) >= idleDur
		if maxExpired || idleExpired {
			clear(entry.secret)
			delete(v.passwords, account)
			changed = true
		}
	}

	return changed, false, len(v.keys), len(v.passwords)
}

func (v *CredentialVault) wipeAllLocked() bool {
	if len(v.keys) == 0 && len(v.passwords) == 0 {
		return false
	}
	for id, entry := range v.keys {
		wipeKeyEntry(entry)
		delete(v.keys, id)
	}
	for account, entry := range v.passwords {
		clear(entry.secret)
		delete(v.passwords, account)
	}
	return true
}

func wipeKeyEntry(entry *vaultKeyEntry) {
	if entry == nil {
		return
	}
	if entry.key.Keyring != nil {
		_ = entry.key.Keyring.RemoveAll()
		entry.key.Keyring = nil
	}
	switch rawEd := entry.rawKey.(type) {
	case ed25519.PrivateKey:
		clear(rawEd)
	case *ed25519.PrivateKey:
		if rawEd != nil {
			clear(*rawEd)
		}
	}
	entry.rawKey = nil
	entry.key.Signer = nil
}

// ActiveKeyIDs returns a sorted snapshot of key IDs currently stored in the
// vault (used in tests and diagnostics).
func (v *CredentialVault) ActiveKeyIDs() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	ids := make([]string, 0, len(v.keys))
	for id := range v.keys {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
