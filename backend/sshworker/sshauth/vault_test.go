package sshauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

type fakeVaultClock struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

func newFakeVaultClock(start time.Time) *fakeVaultClock {
	return &fakeVaultClock{
		wall: start.Round(0),
		mono: 0,
	}
}

func (c *fakeVaultClock) WallNow() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall
}

func (c *fakeVaultClock) MonoNow() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mono
}

// Advance moves both wall clock and monotonic clock forward together (normal
// awake time).
func (c *fakeVaultClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(d).Round(0)
	c.mono += d
	c.mu.Unlock()
}

// Sleep moves only the wall clock forward while keeping the monotonic clock
// frozen (simulating OS suspend/resume).
func (c *fakeVaultClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(d).Round(0)
	c.mu.Unlock()
}

func generateTestEd25519Key(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return priv
}

func TestVaultPolicyPresetsAndDefaultResolution(t *testing.T) {
	t.Parallel()

	def := DefaultSettings()
	assert.True(t, def.InteractiveAuthEnabled)
	assert.Equal(t, desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H, def.IdleTimeout)
	assert.Equal(t, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, def.MaxLifetime)
	assert.False(t, def.LockOnSleepOrScreenLock)

	idleCases := []struct {
		preset desktopv1.SshKeyIdleTimeout
		dur    time.Duration
		active bool
	}{
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNSPECIFIED, 4 * time.Hour, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M, 15 * time.Minute, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H, time.Hour, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H, 4 * time.Hour, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT, 0, false},
	}
	for _, tc := range idleCases {
		d, ok := IdleTimeoutDuration(tc.preset)
		assert.Equal(t, tc.dur, d)
		assert.Equal(t, tc.active, ok)
	}

	maxCases := []struct {
		preset desktopv1.SshKeyMaxLifetime
		dur    time.Duration
		active bool
	}{
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNSPECIFIED, 12 * time.Hour, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H, 4 * time.Hour, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H, 8 * time.Hour, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, 12 * time.Hour, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNTIL_QUIT, 0, false},
	}
	for _, tc := range maxCases {
		d, ok := MaxLifetimeDuration(tc.preset)
		assert.Equal(t, tc.dur, d)
		assert.Equal(t, tc.active, ok)
	}

	// Explicit InteractiveAuthEnabled: false must not be overwritten by defaults.
	disabled := Settings{InteractiveAuthEnabled: false}
	v := NewCredentialVault(VaultOptions{Settings: &disabled})
	assert.False(t, v.Settings().InteractiveAuthEnabled)
	assert.Equal(t, desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H, v.Settings().IdleTimeout)
	assert.Equal(t, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, v.Settings().MaxLifetime)
}

func TestVaultConnectionAwareIdleTimeoutAndPresets(t *testing.T) {
	t.Parallel()

	clk := newFakeVaultClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
	var stateEvents [][2]int
	v := NewCredentialVault(VaultOptions{
		Clock: clk,
		OnStateChange: func(keys, pwds int) {
			stateEvents = append(stateEvents, [2]int{keys, pwds})
		},
	})

	keyID := KeyAccount("/home/alice/.ssh/id_ed25519", "SHA256:test1")
	_, err := v.StoreKey(keyID, "/home/alice/.ssh/id_ed25519", generateTestEd25519Key(t))
	require.NoError(t, err)

	// Bridge use pauses the 4h idle timer across 6 hours of awake time.
	v.AcquireBridgeUse(keyID)
	clk.Advance(6 * time.Hour)
	got, ok := v.GetKey(keyID)
	require.True(t, ok, "active bridge use must pause 4h idle eviction")
	require.NotNil(t, got)

	// Releasing bridge use starts the 4h idle clock from T=6h.
	v.ReleaseBridgeUse(keyID)
	clk.Advance(3*time.Hour + 59*time.Minute)
	kCount, pCount := v.Counts()
	assert.Equal(t, 1, kCount, "key must still be present before 4h idle elapses")
	assert.Equal(t, 0, pCount)

	clk.Advance(1 * time.Minute)
	_, ok = v.GetKey(keyID)
	assert.False(t, ok, "key must evict 4h after bridge use released")
	assert.Equal(t, [2]int{0, 0}, stateEvents[len(stateEvents)-1])

	// Verify 15m, 1h, and until-quit idle presets, plus 4h, 8h, and until-quit max presets.
	presets := []struct {
		name      string
		idle      desktopv1.SshKeyIdleTimeout
		max       desktopv1.SshKeyMaxLifetime
		advance   time.Duration
		wantAlive bool
	}{
		{"15m_expires", desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, 15 * time.Minute, false},
		{"1h_alive_at_59m", desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, 59 * time.Minute, true},
		{"1h_expires_at_1h", desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, time.Hour, false},
		{"4h_max_expires", desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H, 4 * time.Hour, false},
		{"8h_max_expires", desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H, 8 * time.Hour, false},
		{"until_quit_survives_48h", desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNTIL_QUIT, 48 * time.Hour, true},
	}
	for _, tc := range presets {
		t.Run(tc.name, func(t *testing.T) {
			pClk := newFakeVaultClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
			s := Settings{
				InteractiveAuthEnabled: true,
				IdleTimeout:            tc.idle,
				MaxLifetime:            tc.max,
			}
			pv := NewCredentialVault(VaultOptions{Settings: &s, Clock: pClk})
			id := KeyAccount("/k", tc.name)
			_, err := pv.StoreKey(id, "/k", generateTestEd25519Key(t))
			require.NoError(t, err)
			pClk.Advance(tc.advance)
			_, alive := pv.GetKey(id)
			assert.Equal(t, tc.wantAlive, alive)
		})
	}
}

func TestVaultWallClockMaxLifetimeAcrossSleep(t *testing.T) {
	t.Parallel()

	clk := newFakeVaultClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
	s := DefaultSettings()
	s.LockOnSleepOrScreenLock = false
	v := NewCredentialVault(VaultOptions{Settings: &s, Clock: clk})

	keyID := KeyAccount("/home/alice/.ssh/id_ed25519", "SHA256:sleep")
	_, err := v.StoreKey(keyID, "/home/alice/.ssh/id_ed25519", generateTestEd25519Key(t))
	require.NoError(t, err)
	v.AcquireBridgeUse(keyID)

	// Sleep for 12 hours: monotonic clock stays frozen at 0, wall clock jumps 12h.
	// Even with LockOnSleepOrScreenLock=false and an active bridge, 12h wall-clock
	// maximum lifetime must still evict the key synchronously on lookup.
	clk.Sleep(12 * time.Hour)
	_, ok := v.GetKey(keyID)
	assert.False(t, ok, "12h wall-clock max lifetime must evict even when monotonic clock froze during sleep")
}

func TestVaultLockOnSleepSkewAndScreenLockNotification(t *testing.T) {
	t.Parallel()

	origin := PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                "host-1",
		HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
		HopKnownHostsFingerprint: "SHA256:hostfp1",
		Method:                   "password",
		ExactRawServerPrompt:     "alice@10.0.0.42's password: ",
	}
	lookup := PasswordLookup{
		HubScope:             origin.HubScope,
		OwnerUserID:          origin.OwnerUserID,
		HostRowID:            origin.HostRowID,
		HopTupleHash:         origin.HopTupleHash,
		Method:               origin.Method,
		ExactRawServerPrompt: origin.ExactRawServerPrompt,
	}

	t.Run("LockOnSleepOrScreenLock=true evicts on 5s skew jump and on notification", func(t *testing.T) {
		clk := newFakeVaultClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
		s := DefaultSettings()
		s.LockOnSleepOrScreenLock = true
		v := NewCredentialVault(VaultOptions{Settings: &s, Clock: clk})

		keyID := KeyAccount("/k", "SHA256:skew")
		_, err := v.StoreKey(keyID, "/k", generateTestEd25519Key(t))
		require.NoError(t, err)
		_, err = v.StorePassword(origin, []byte("s3cret"))
		require.NoError(t, err)

		// 4s skew is below threshold: credentials survive.
		clk.Sleep(4 * time.Second)
		_, ok := v.GetKey(keyID)
		assert.True(t, ok)

		// 5s skew triggers synchronous eviction BEFORE returning any credential.
		clk.Sleep(5 * time.Second)
		_, ok = v.GetKey(keyID)
		assert.False(t, ok, "5s wall-minus-mono sleep skew must evict keys synchronously before return")
		_, _, pwdOK := v.LookupPassword(lookup, []string{origin.HopKnownHostsFingerprint})
		assert.False(t, pwdOK, "5s sleep skew must also evict session passwords")

		// Re-populate and test explicit OS sleep/screen-lock notification.
		_, err = v.StoreKey(keyID, "/k", generateTestEd25519Key(t))
		require.NoError(t, err)
		_, err = v.StorePassword(origin, []byte("s3cret"))
		require.NoError(t, err)
		assert.True(t, v.NotifySleepOrScreenLock())
		kCount, pCount := v.Counts()
		assert.Zero(t, kCount)
		assert.Zero(t, pCount)
	})

	t.Run("LockOnSleepOrScreenLock=false keeps credentials across short sleep and notification", func(t *testing.T) {
		clk := newFakeVaultClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
		s := DefaultSettings()
		s.LockOnSleepOrScreenLock = false
		v := NewCredentialVault(VaultOptions{Settings: &s, Clock: clk})

		keyID := KeyAccount("/k", "SHA256:nosleep")
		_, err := v.StoreKey(keyID, "/k", generateTestEd25519Key(t))
		require.NoError(t, err)
		_, err = v.StorePassword(origin, []byte("keepme"))
		require.NoError(t, err)

		clk.Sleep(10 * time.Minute)
		assert.False(t, v.NotifySleepOrScreenLock())

		_, ok := v.GetKey(keyID)
		assert.True(t, ok)
		sec, _, pwdOK := v.LookupPassword(lookup, []string{origin.HopKnownHostsFingerprint})
		require.True(t, pwdOK)
		assert.Equal(t, []byte("keepme"), sec)
		clear(sec)
	})
}

func TestVaultLockAllZeroizesSecretsAndRSASignWithFlags(t *testing.T) {
	t.Parallel()

	v := NewCredentialVault(VaultOptions{})

	// Verify RSA private key stored in vault supports rsa-sha2-256 and rsa-sha2-512
	// via its embedded agent.ExtendedAgent keyring.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	rsaID := KeyAccount("/home/alice/.ssh/id_rsa", "SHA256:rsa1")
	unlocked, err := v.StoreKey(rsaID, "/home/alice/.ssh/id_rsa", rsaKey)
	require.NoError(t, err)

	sig256, err := unlocked.Keyring.SignWithFlags(unlocked.PublicKey, []byte("challenge"), agent.SignatureFlagRsaSha256)
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoRSASHA256, sig256.Format)
	require.NoError(t, unlocked.PublicKey.Verify([]byte("challenge"), sig256))

	sig512, err := unlocked.Keyring.SignWithFlags(unlocked.PublicKey, []byte("challenge"), agent.SignatureFlagRsaSha512)
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoRSASHA512, sig512.Format)
	require.NoError(t, unlocked.PublicKey.Verify([]byte("challenge"), sig512))

	// Store an Ed25519 key and two host passwords, verify EvictHostPasswords and LockAll zeroization.
	edKey := generateTestEd25519Key(t)
	edID := KeyAccount("/home/alice/.ssh/id_ed25519", "SHA256:ed1")
	_, err = v.StoreKey(edID, "/home/alice/.ssh/id_ed25519", edKey)
	require.NoError(t, err)

	originA := PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                "host-A",
		HopTupleHash:             HopTupleHash("alice", "10.0.0.1", 22),
		HopKnownHostsFingerprint: "SHA256:fpA",
		Method:                   "password",
		ExactRawServerPrompt:     "alice@10.0.0.1's password: ",
	}
	originB := originA
	originB.HostRowID = "host-B"

	acctA, err := v.StorePassword(originA, []byte("secret-A"))
	require.NoError(t, err)
	acctB, err := v.StorePassword(originB, []byte("secret-B"))
	require.NoError(t, err)

	// Capture internal slice backing buffers before eviction to prove zeroization.
	v.mu.Lock()
	bufA := v.passwords[acctA].secret
	bufB := v.passwords[acctB].secret
	v.mu.Unlock()

	assert.Equal(t, 1, v.EvictHostPasswords("host-A"))
	assert.Equal(t, make([]byte, len("secret-A")), bufA, "EvictHostPasswords must zeroize evicted password bytes")
	assert.Equal(t, []byte("secret-B"), bufB, "EvictHostPasswords must leave other hosts intact")

	v.LockAll()
	assert.Equal(t, make([]byte, len("secret-B")), bufB, "LockAll must zeroize remaining password bytes")
	assert.Equal(t, make([]byte, len(edKey)), []byte(edKey), "LockAll must zeroize Ed25519 private key bytes")
	kCount, pCount := v.Counts()
	assert.Zero(t, kCount)
	assert.Zero(t, pCount)
}

func TestCredentialVaultNormalizesEd25519PointerAndWipesOnLock(t *testing.T) {
	t.Parallel()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("vault-pass"))
	require.NoError(t, err)
	rawParsed, err := ssh.ParseRawPrivateKeyWithPassphrase(pem.EncodeToMemory(blk), []byte("vault-pass"))
	require.NoError(t, err)

	// ssh.ParseRawPrivateKeyWithPassphrase returns *ed25519.PrivateKey for
	// OpenSSH Ed25519 keys. StoreKey must normalize and wipe the key bytes on LockAll.
	ptrKey, ok := rawParsed.(*ed25519.PrivateKey)
	require.True(t, ok, "expected *ed25519.PrivateKey from ParseRawPrivateKeyWithPassphrase")
	keyBytes := *ptrKey

	v := NewCredentialVault(VaultOptions{})
	uk, err := v.StoreKey("key-v1:ptr-ed25519", "/tmp/id_ed25519", rawParsed)
	require.NoError(t, err)
	require.NotNil(t, uk)

	v.LockAll()
	for i, b := range keyBytes {
		assert.Equal(t, byte(0), b, "byte %d of unlocked Ed25519 key must be zeroed on LockAll", i)
	}
}

func TestVaultPeriodicSweepEvictsExpiredCredentialsWithoutLookup(t *testing.T) {
	t.Parallel()

	t.Run("quartz.Clock sweep evicts idle key and password and emits OnStateChange", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clk := testutil.NewQuartzMock(t)
		clk.Set(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)).MustWait(ctx)

		events := make(chan [2]int, 8)
		s := DefaultSettings()
		s.IdleTimeout = desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M
		v := NewCredentialVault(VaultOptions{
			Settings:   &s,
			SweepClock: clk,
			OnStateChange: func(keys, pwds int) {
				events <- [2]int{keys, pwds}
			},
		})

		keyID := KeyAccount("/home/alice/.ssh/id_ed25519", "SHA256:sweep-idle")
		_, err := v.StoreKey(keyID, "/home/alice/.ssh/id_ed25519", generateTestEd25519Key(t))
		require.NoError(t, err)
		assert.Equal(t, [2]int{1, 0}, <-events)

		origin := PasswordOrigin{
			HubScope:                 "https://hub.example.test",
			OwnerUserID:              "usr-1",
			HostRowID:                "host-sweep",
			HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
			HopKnownHostsFingerprint: "SHA256:fp-sweep",
			Method:                   AuthMethodPassword,
			ExactRawServerPrompt:     "alice@10.0.0.42's password: ",
		}
		_, err = v.StorePassword(origin, []byte("sweep-pw"))
		require.NoError(t, err)
		assert.Equal(t, [2]int{1, 1}, <-events)

		newTimerTrap, stopTimerTrap := testutil.NewTimerTraps(t, clk, VaultSweepTimerTag)

		stop := v.StartSweep(ctx, DefaultVaultSweepInterval)
		assert.Equal(t, DefaultVaultSweepInterval, testutil.WaitForTimer(t, ctx, newTimerTrap))

		// Advance 14 minutes (14 sweep intervals): credentials remain valid and
		// no eviction event fires. Waiting for the next NewTimer proves each
		// Sweep() completed before checking events.
		for range 14 {
			waiter := clk.Advance(DefaultVaultSweepInterval)
			assert.Equal(t, DefaultVaultSweepInterval, testutil.WaitForTimer(t, ctx, newTimerTrap))
			waiter.MustWait(ctx)
		}
		select {
		case ev := <-events:
			t.Fatalf("unexpected early eviction event before 15m idle elapsed: %v", ev)
		default:
		}

		// Advance 1 more minute (15m total): periodic sweep evicts both entries
		// and emits OnStateChange(0, 0) without any manual GetKey/Counts lookup.
		waiter := clk.Advance(DefaultVaultSweepInterval)
		assert.Equal(t, DefaultVaultSweepInterval, testutil.WaitForTimer(t, ctx, newTimerTrap))
		waiter.MustWait(ctx)
		select {
		case ev := <-events:
			assert.Equal(t, [2]int{0, 0}, ev)
		case <-ctx.Done():
			t.Fatal("timed out waiting for periodic sweep OnStateChange(0, 0)")
		}
		assert.Empty(t, v.ActiveKeyIDs())

		// Stopping the sweep cancels the active timer and joins the goroutine cleanly.
		stopDone := make(chan struct{})
		go func() {
			defer close(stopDone)
			stop()
		}()
		stopTimerTrap.MustWait(ctx).MustRelease(ctx)
		select {
		case <-stopDone:
		case <-ctx.Done():
			t.Fatal("timed out waiting for StartSweep stop function to return")
		}
	})

	t.Run("periodic sweep evicts 12h wall-clock max lifetime after OS sleep", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		sweepClk := testutil.NewQuartzMock(t)
		sweepClk.Set(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)).MustWait(ctx)
		wallClk := newFakeVaultClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))

		events := make(chan [2]int, 8)
		v := NewCredentialVault(VaultOptions{
			Clock:      wallClk,
			SweepClock: sweepClk,
			OnStateChange: func(keys, pwds int) {
				events <- [2]int{keys, pwds}
			},
		})

		keyID := KeyAccount("/home/alice/.ssh/id_ed25519", "SHA256:sweep-sleep")
		_, err := v.StoreKey(keyID, "/home/alice/.ssh/id_ed25519", generateTestEd25519Key(t))
		require.NoError(t, err)
		assert.Equal(t, [2]int{1, 0}, <-events)
		v.AcquireBridgeUse(keyID)

		newTimerTrap, stopTimerTrap := testutil.NewTimerTraps(t, sweepClk, VaultSweepTimerTag)

		sweepCtx, cancelSweep := context.WithCancel(ctx)
		stop := v.StartSweep(sweepCtx, DefaultVaultSweepInterval)
		assert.Equal(t, DefaultVaultSweepInterval, testutil.WaitForTimer(t, ctx, newTimerTrap))

		// Simulate 12h OS sleep (monotonic frozen, wall clock jumps 12h), then
		// one sweep interval fires after resume: key evicts proactively even while
		// AcquireBridgeUse is held.
		wallClk.Sleep(12 * time.Hour)
		waiter := sweepClk.Advance(DefaultVaultSweepInterval)
		assert.Equal(t, DefaultVaultSweepInterval, testutil.WaitForTimer(t, ctx, newTimerTrap))
		waiter.MustWait(ctx)
		select {
		case ev := <-events:
			assert.Equal(t, [2]int{0, 0}, ev)
		case <-ctx.Done():
			t.Fatal("timed out waiting for post-sleep periodic sweep eviction")
		}
		assert.Empty(t, v.ActiveKeyIDs())

		stopDone := make(chan struct{})
		go func() {
			defer close(stopDone)
			cancelSweep()
			stop()
		}()
		stopTimerTrap.MustWait(ctx).MustRelease(ctx)
		<-stopDone
	})
}

func TestPolicySettingsNormalizationAndPresetDurations(t *testing.T) {
	t.Parallel()

	assert.Equal(t, DefaultSettings(), SettingsFromProto(nil))

	norm := NormalizeSettings(Settings{InteractiveAuthEnabled: false})
	assert.False(t, norm.InteractiveAuthEnabled)
	assert.Equal(t, desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H, norm.IdleTimeout)
	assert.Equal(t, desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, norm.MaxLifetime)
	assert.False(t, norm.LockOnSleepOrScreenLock)

	protoMsg := (Settings{InteractiveAuthEnabled: true, LockOnSleepOrScreenLock: true}).ToProto()
	assert.Equal(t, Settings{
		InteractiveAuthEnabled:  true,
		IdleTimeout:             desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H,
		MaxLifetime:             desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H,
		LockOnSleepOrScreenLock: true,
	}, SettingsFromProto(protoMsg))

	for _, tc := range []struct {
		preset  desktopv1.SshKeyIdleTimeout
		wantDur time.Duration
		wantOn  bool
	}{
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M, 15 * time.Minute, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H, time.Hour, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H, DefaultIdleTimeout, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNSPECIFIED, DefaultIdleTimeout, true},
		{desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT, 0, false},
		{desktopv1.SshKeyIdleTimeout(999), DefaultIdleTimeout, true},
	} {
		dur, ok := IdleTimeoutDuration(tc.preset)
		assert.Equal(t, tc.wantDur, dur)
		assert.Equal(t, tc.wantOn, ok)
	}

	for _, tc := range []struct {
		preset  desktopv1.SshKeyMaxLifetime
		wantDur time.Duration
		wantOn  bool
	}{
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H, 4 * time.Hour, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H, 8 * time.Hour, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, DefaultMaxLifetime, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNSPECIFIED, DefaultMaxLifetime, true},
		{desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNTIL_QUIT, 0, false},
		{desktopv1.SshKeyMaxLifetime(999), DefaultMaxLifetime, true},
	} {
		dur, ok := MaxLifetimeDuration(tc.preset)
		assert.Equal(t, tc.wantDur, dur)
		assert.Equal(t, tc.wantOn, ok)
	}
}

func TestVaultOnStateChangeSerializedAndNeverOverwritesWithStaleCounts(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	var (
		callSeq       atomic.Int32
		activeInCb    atomic.Int32
		maxConcurrent atomic.Int32
		lastMu        sync.Mutex
		lastReported  [2]int
		enteredFirst  = make(chan struct{})
		releaseFirst  = make(chan struct{})
		lockFinished  = make(chan struct{})
	)

	v := NewCredentialVault(VaultOptions{
		OnStateChange: func(keys, pwds int) {
			cur := activeInCb.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer activeInCb.Add(-1)

			if callSeq.Add(1) == 1 {
				close(enteredFirst)
				<-releaseFirst
			}
			lastMu.Lock()
			lastReported = [2]int{keys, pwds}
			lastMu.Unlock()
		},
	})

	storeDone := make(chan error, 1)
	serialKey := generateTestEd25519Key(t)
	go func() {
		_, err := v.StoreKey("key-serial", "/k/serial", serialKey)
		storeDone <- err
	}()

	select {
	case <-enteredFirst:
	case <-ctx.Done():
		t.Fatal("timed out waiting for first OnStateChange callback")
	}

	// Trigger LockAll while the first callback is still in flight.
	go func() {
		defer close(lockFinished)
		v.LockAll()
	}()

	// Wait until LockAll has wiped the vault (so without notifyMu it would already
	// have entered OnStateChange(0, 0) concurrently and finished ahead of StoreKey).
	require.Eventually(t, func() bool {
		return len(v.ActiveKeyIDs()) == 0
	}, 30*time.Second, time.Millisecond)

	// Wait briefly only if LockAll already ran its callback unserialized; with notifyMu
	// LockAll is blocked waiting on notifyMu until releaseFirst is closed.
	close(releaseFirst)

	select {
	case err := <-storeDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for StoreKey to finish")
	}
	select {
	case <-lockFinished:
	case <-ctx.Done():
		t.Fatal("timed out waiting for LockAll to finish")
	}

	assert.Equal(t, int32(1), maxConcurrent.Load(), "OnStateChange callbacks must never run concurrently")
	lastMu.Lock()
	defer lastMu.Unlock()
	assert.Equal(t, [2]int{0, 0}, lastReported, "final reported state must reflect latest (0, 0) counts, never stale (1, 0)")
}
