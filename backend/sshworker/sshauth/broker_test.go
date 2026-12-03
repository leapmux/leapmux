package sshauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC/OpenSSH known_hosts |1| host hashing mandates HMAC-SHA1.
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/leapmux/leapmux/generated/contracts"
	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshtest"
)

// TestMain intercepts self-re-exec SSH_ASKPASS helper invocations so real
// system `ssh` integration tests exercise RunAskpassHelper end-to-end.
func TestMain(m *testing.M) {
	if code, handled := RunAskpassHelper(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestBrokerGrantAdmissionAndCancelSignIn(t *testing.T) {
	t.Parallel()

	ctx := testutil.DeadlineContext(t)
	clk := testutil.NewQuartzMock(t)
	clk.Set(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)).MustWait(ctx)

	var (
		parkedMu       sync.Mutex
		closedGrants   []string
		parkedLiveSet  = map[string]bool{"test-g-1": true, "test-g-2": true, "test-g-3": true}
		closeAllCalled atomic.Int32
	)

	b := NewBroker(BrokerOptions{
		Clock: clk,
		DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
			return "OpenSSH_9.9p1", true
		},
	})
	b.RegisterParkedTestCanceller(
		func(grantID string) bool {
			parkedMu.Lock()
			defer parkedMu.Unlock()
			if parkedLiveSet[grantID] {
				delete(parkedLiveSet, grantID)
				closedGrants = append(closedGrants, grantID)
				return true
			}
			return false
		},
		func() {
			closeAllCalled.Add(1)
			parkedMu.Lock()
			for id := range parkedLiveSet {
				delete(parkedLiveSet, id)
				closedGrants = append(closedGrants, id)
			}
			parkedMu.Unlock()
		},
	)

	cfg := &leapmuxv1.SshHostConfig{Target: "Prod.Example.COM", User: "alice", Port: 2222}
	cfgLower := &leapmuxv1.SshHostConfig{Target: "prod.example.com", User: "alice", Port: 2222}
	cfgIPv6 := &leapmuxv1.SshHostConfig{Target: "2001:db8::1", User: "alice", Port: 22}

	// 1. Single-use consumption + replay rejection + allowed-action enforcement.
	gConn, expMs, err := b.BeginSignIn(GrantRequest{
		GatewayWorkerID: "gw-1",
		HostID:          "host-1",
		Target:          "prod.example.com",
		User:            "alice",
		Port:            2222,
		Action:          sshworker.SignInActionConnect,
	})
	require.NoError(t, err)
	assert.Greater(t, expMs, clk.Now().UnixMilli())

	// Wrong gatewayWorkerID, wrong hostID, wrong action, wrong target all rejected.
	assert.False(t, b.HasValidGrant(gConn, "gw-other", "host-1", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect}))
	assert.False(t, b.HasValidGrant(gConn, "gw-1", "host-other", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect}))
	assert.False(t, b.HasValidGrant(gConn, "gw-1", "host-1", cfg, []sshworker.SignInAction{sshworker.SignInActionTest}))
	assert.False(t, b.HasValidGrant(gConn, "gw-1", "host-1", &leapmuxv1.SshHostConfig{Target: "evil.example.com", User: "alice", Port: 2222}, []sshworker.SignInAction{sshworker.SignInActionConnect}))

	// Uppercase hostname canonicalizes identically to lowercase.
	assert.True(t, b.HasValidGrant(gConn, "gw-1", "host-1", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect, sshworker.SignInActionAdoptTest}))
	claimed, ok := b.ConsumeGrant(gConn, "gw-1", "host-1", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect, sshworker.SignInActionAdoptTest})
	require.True(t, ok)
	assert.Equal(t, gConn, claimed.GrantID)
	assert.Equal(t, sshworker.SignInActionConnect, claimed.Action)

	// Replay fails immediately.
	_, okReplay := b.ConsumeGrant(gConn, "gw-1", "host-1", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect})
	assert.False(t, okReplay)

	// 2. Empty grant.hostID works for TEST, ADOPT_TEST, and CreateSshHost(connect_now=true)
	// including bare IPv6 target canonicalization.
	gIPv6, _, err := b.BeginSignIn(GrantRequest{
		GatewayWorkerID: "gw-1",
		HostID:          "",
		Target:          "2001:DB8::1",
		User:            "alice",
		Port:            22,
		Action:          sshworker.SignInActionConnect,
	})
	require.NoError(t, err)
	claimedV6, ok := b.ConsumeGrant(gIPv6, "gw-1", "newly-created-host-id", cfgIPv6, []sshworker.SignInAction{sshworker.SignInActionConnect})
	require.True(t, ok)
	assert.Empty(t, claimedV6.HostID)

	// 3. 30s TTL expiration via quartz.Clock rejects stale grants.
	gExp, _, err := b.BeginSignIn(GrantRequest{
		GatewayWorkerID: "gw-1",
		Target:          "prod.example.com",
		User:            "alice",
		Port:            2222,
		Action:          sshworker.SignInActionTest,
	})
	require.NoError(t, err)
	clk.Advance(31 * time.Second).MustWait(ctx)
	_, okExp := b.ConsumeGrant(gExp, "gw-1", "", cfgLower, []sshworker.SignInAction{sshworker.SignInActionTest})
	assert.False(t, okExp, "grant older than 30s must expire")

	// 4. CancelSignIn with closeParkedTest=true:
	// (a) Unconsumed ADOPT_TEST grant -> deletes grant AND closes LinkedTestGrantID's parked session.
	gAdoptUnconsumed, _, err := b.BeginSignIn(GrantRequest{
		GatewayWorkerID:   "gw-1",
		Target:            "prod.example.com",
		User:              "alice",
		Port:              2222,
		Action:            sshworker.SignInActionAdoptTest,
		LinkedTestGrantID: "test-g-1",
	})
	require.NoError(t, err)
	assert.True(t, b.CancelSignIn(gAdoptUnconsumed, true))
	parkedMu.Lock()
	assert.False(t, parkedLiveSet["test-g-1"], "cancelling unconsumed ADOPT_TEST must close LinkedTestGrantID's parked session")
	parkedMu.Unlock()

	// (b) Already-consumed ADOPT_TEST grant -> CancelSignIn(grant, true) does NOT close test-g-2.
	gAdoptConsumed, _, err := b.BeginSignIn(GrantRequest{
		GatewayWorkerID:   "gw-1",
		Target:            "prod.example.com",
		User:              "alice",
		Port:              2222,
		Action:            sshworker.SignInActionAdoptTest,
		LinkedTestGrantID: "test-g-2",
	})
	require.NoError(t, err)
	_, okAdopt := b.ConsumeGrant(gAdoptConsumed, "gw-1", "host-2", cfgLower, []sshworker.SignInAction{sshworker.SignInActionConnect, sshworker.SignInActionAdoptTest})
	require.True(t, okAdopt)
	assert.False(t, b.CancelSignIn(gAdoptConsumed, true))
	parkedMu.Lock()
	assert.True(t, parkedLiveSet["test-g-2"], "late CancelSignIn on already-consumed ADOPT_TEST must not close adopted parked session")
	parkedMu.Unlock()

	// (c) Direct CancelSignIn on a TEST grant ID (even after Test consumed the grant) closes test-g-3.
	assert.True(t, b.CancelSignIn("test-g-3", true))
	parkedMu.Lock()
	assert.False(t, parkedLiveSet["test-g-3"])
	parkedMu.Unlock()

	// 5. Synchronous claim inside Supervisor.Connect(Async: true): grant is consumed
	// BEFORE Connect returns initialSnap so subsequent CancelSignIn is a safe no-op.
	if runtime.GOOS != "windows" {
		fakeSSH := filepath.Join(t.TempDir(), "slow-ssh")
		testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\nsleep 10\n")
		sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner:          &sshworker.Runner{SSHBinary: fakeSSH},
			GatewayWorkerID: "gw-async",
			AuthBroker:      b,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		gAsync, _, err := b.BeginSignIn(GrantRequest{
			GatewayWorkerID: "gw-async",
			HostID:          "host-async",
			Target:          "async.example.com",
			Action:          sshworker.SignInActionConnect,
		})
		require.NoError(t, err)

		_, err = sup.Connect(ctx, sshworker.HostSpec{
			ID:          "host-async",
			OwnerUserID: "usr-1",
			Config:      &leapmuxv1.SshHostConfig{Target: "async.example.com"},
		}, sshworker.ConnectOptions{
			DesktopAuthGrantID: gAsync,
			Async:              true,
		})
		require.NoError(t, err)
		// Immediately after Async Connect returns, the grant is already claimed.
		assert.False(t, b.HasValidGrant(gAsync, "gw-async", "host-async", &leapmuxv1.SshHostConfig{Target: "async.example.com"}, []sshworker.SignInAction{sshworker.SignInActionConnect}))
		assert.False(t, b.CancelSignIn(gAsync, true))
	}

	// LockCredentials invokes closeAll on parked cancellers.
	b.LockCredentials()
	assert.Equal(t, int32(1), closeAllCalled.Load())
}

func TestBrokerOptOutKnownHostsScannerLockAndForget(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Opt-out modes (InteractiveAuthEnabled=false, NonInteractiveOnly=true,
	// OpenSSH < 8.5, and ungranted external RPC) force strict BatchMode=yes (ExecConfig == nil).
	t.Run("opt-out and OpenSSH < 8.5 force strict BatchMode=yes despite valid grant", func(t *testing.T) {
		grant := &sshworker.ClaimedGrant{GrantID: "g", Action: sshworker.SignInActionConnect}
		cfg := &leapmuxv1.SshHostConfig{Target: "example.com"}

		// InteractiveAuthEnabled=false
		disabled := Settings{InteractiveAuthEnabled: false}
		bDisabled := NewBroker(BrokerOptions{
			Settings:  &disabled,
			DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) { return "OpenSSH_9.9p1", true },
		})
		h, err := bDisabled.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{Config: cfg, ClaimedGrant: grant})
		require.NoError(t, err)
		assert.Nil(t, h.ExecConfig)
		assert.False(t, h.InteractiveEligible)
		h.Close()

		// Per-host NonInteractiveOnly=true
		bEnabled := NewBroker(BrokerOptions{
			DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) { return "OpenSSH_9.9p1", true },
		})
		h, err = bEnabled.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Config:       &leapmuxv1.SshHostConfig{Target: "example.com", NonInteractiveOnly: true},
			ClaimedGrant: grant,
		})
		require.NoError(t, err)
		assert.Nil(t, h.ExecConfig)
		assert.False(t, h.InteractiveEligible)
		h.Close()

		// OpenSSH < 8.5
		bOldSSH := NewBroker(BrokerOptions{
			DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) { return "OpenSSH_8.4p1", true },
		})
		h, err = bOldSSH.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{Config: cfg, ClaimedGrant: grant})
		require.NoError(t, err)
		assert.Nil(t, h.ExecConfig)
		assert.False(t, h.InteractiveEligible)
		h.Close()

		// Ungranted external RPC (AllowSilentVaultReuse=false): ExecConfig == nil, InteractiveEligible == true
		h, err = bEnabled.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Config:                cfg,
			ClaimedGrant:          nil,
			AllowSilentVaultReuse: false,
		})
		require.NoError(t, err)
		assert.Nil(t, h.ExecConfig)
		assert.True(t, h.InteractiveEligible)
		h.Close()
	})

	// 2. Multi-file known_hosts scanner: missing file skipped, corrupt line ahead
	// of valid entry skipped via rest, @cert-authority ignored, @revoked filtered
	// across files, and salted |1| hashed entry matched directly.
	t.Run("ScanKnownHostsFingerprints handles missing files, corrupt lines, cert-authority, revoked, and hashed |1|", func(t *testing.T) {
		newPub := func() (ssh.PublicKey, string, string) {
			_, priv, gErr := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, gErr)
			signer, sErr := ssh.NewSignerFromKey(priv)
			require.NoError(t, sErr)
			pub := signer.PublicKey()
			return pub, ssh.FingerprintSHA256(pub), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
		}
		_, fpValidPlain, authPlain := newPub()
		_, fpValidHashed, authHashed := newPub()
		_, fpRevoked, authRevoked := newPub()
		_, fpCertAuth, authCert := newPub()
		_, fpNegated, authNegated := newPub()

		// Compute authentic OpenSSH |1|<salt>|<hmac-sha1> hash for "[10.0.0.42]:2222".
		salt := []byte("0123456789abcdef0123")
		mac := hmac.New(sha1.New, salt)
		_, _ = mac.Write([]byte("[10.0.0.42]:2222"))
		hashedHost := fmt.Sprintf("|1|%s|%s",
			base64.StdEncoding.EncodeToString(salt),
			base64.StdEncoding.EncodeToString(mac.Sum(nil)),
		)

		dir := t.TempDir()
		kh1 := filepath.Join(dir, "known_hosts")
		khMissing := filepath.Join(dir, "known_hosts2_missing")
		khGlobal := filepath.Join(dir, "ssh_known_hosts")

		kh1Content := strings.Join([]string{
			"this is an unparseable garbage line without a key",
			fmt.Sprintf("[10.0.0.42]:2222 %s", authPlain),
			fmt.Sprintf("%s %s", hashedHost, authHashed),
			fmt.Sprintf("[10.0.0.42]:2222 %s", authRevoked),
			fmt.Sprintf("@cert-authority * %s", authCert),
			fmt.Sprintf("[10.0.0.*]:2222,![10.0.0.42]:2222 %s", authNegated),
		}, "\n") + "\n"
		khGlobalContent := fmt.Sprintf("@revoked * %s\n", authRevoked)

		require.NoError(t, os.WriteFile(kh1, []byte(kh1Content), 0o600))
		require.NoError(t, os.WriteFile(khGlobal, []byte(khGlobalContent), 0o600))

		got := ScanKnownHostsFingerprints([]string{kh1, khMissing, khGlobal}, "10.0.0.42", 2222)
		assert.Contains(t, got, fpValidPlain, "valid entry after unparseable line must be scanned")
		assert.Contains(t, got, fpValidHashed, "salted |1| hashed entry must match")
		assert.NotContains(t, got, fpRevoked, "@revoked entry in second file must revoke matching key from first file")
		assert.NotContains(t, got, fpCertAuth, "@cert-authority must be ignored")
		assert.NotContains(t, got, fpNegated, "negated host pattern must exclude matching host")
		assert.Len(t, got, 2)
	})

	// 3. LockCredentials wipes vault without deleting OS keyring items;
	// ForgetHostCredentials deletes only that host's pwd-v1: entries.
	t.Run("LockCredentials preserves OS keyring; ForgetHostCredentials isolates host passwords", func(t *testing.T) {
		backend := newMemKeyringBackend()
		indexPath := filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json")
		b := NewBroker(BrokerOptions{
			KeyringIndexPath: indexPath,
			KeyringBackend:   backend,
		})

		_, edPriv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		_, err = b.Vault().StoreKey("key-1", "/k", edPriv)
		require.NoError(t, err)

		_, err = b.Keyring().SaveKeyPassphrase(ctx, "/k", "SHA256:k1", "Key", []byte("key-pass"))
		require.NoError(t, err)

		origA := PasswordOrigin{
			HubScope: "https://hub", OwnerUserID: "usr-1", HostRowID: "host-A",
			HopTupleHash: HopTupleHash("alice", "10.0.0.1", 22), HopKnownHostsFingerprint: "SHA256:fpA",
			Method: AuthMethodPassword, ExactRawServerPrompt: "alice@10.0.0.1's password: ",
		}
		origB := origA
		origB.HostRowID = "host-B"

		_, err = b.Vault().StorePassword(origA, []byte("sess-A"))
		require.NoError(t, err)
		_, err = b.Keyring().SaveHostPassword(ctx, origA, "alice@10.0.0.1", "Host A", []byte("kr-A"))
		require.NoError(t, err)
		_, err = b.Keyring().SaveHostPassword(ctx, origB, "alice@10.0.0.2", "Host B", []byte("kr-B"))
		require.NoError(t, err)

		// LockCredentials wipes memory vault but keeps all OS keyring items intact.
		kCnt, pCnt := b.LockCredentials()
		assert.Zero(t, kCnt)
		assert.Zero(t, pCnt)
		_, _, keyStillInKR, err := b.Keyring().LoadKeyPassphrase(ctx, "/k", "SHA256:k1")
		require.NoError(t, err)
		assert.True(t, keyStillInKR)

		// ForgetHostCredentials deletes only host-A's pwd-v1: entry, leaving host-B and key-v1: intact.
		require.NoError(t, b.ForgetHostCredentials(ctx, "host-A"))
		idx, err := b.Keyring().ReadIndex()
		require.NoError(t, err)
		assert.NotContains(t, idx.Hosts, "host-A")
		assert.Len(t, idx.Hosts["host-B"], 1)
		assert.Len(t, idx.Keys, 1)
	})
}

func requireOpenSSH85Plus(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX OpenSSH integration test runs on Unix")
	}
	_, banner, avail := sshworker.DetectSSH(context.Background())
	if !avail || !sshworker.SupportsInteractiveAuth(banner) {
		t.Skipf("system OpenSSH >= 8.5 required (available=%v banner=%q)", avail, banner)
	}
}

func TestBrokerRealSSHInteractiveEndToEnd(t *testing.T) {
	requireOpenSSH85Plus(t)

	// 1. Passphrase-protected Ed25519 key -> interactive unlock -> vault ->
	// silent reconnect + StopRemoteWorker with zero second prompt.
	t.Run("passphrase-protected key unlock, silent reuse, and StopRemoteWorker", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		srv, err := sshtest.New(sshtest.Options{
			PassphraseEncryptedKey: "key-unlock-42",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		cfgDir := t.TempDir()
		sshCfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "encbox")
		require.NoError(t, err)
		// Strip BatchMode yes written by WriteSSHConfig and prevent host agent interference.
		rawCfg, err := os.ReadFile(sshCfgPath)
		require.NoError(t, err)
		cleanCfg := strings.ReplaceAll(string(rawCfg), "BatchMode yes", "IdentityAgent none")
		require.NoError(t, os.WriteFile(sshCfgPath, []byte(cleanCfg), 0o600))

		runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "encbox"}
		require.NoError(t, sshworker.TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

		var promptCount atomic.Int32
		var broker *Broker
		broker = NewBroker(BrokerOptions{
			KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			KeyringBackend:   newMemKeyringBackend(),
			AgentResolver: &UpstreamAgentResolver{
				probeLoginShell: func(context.Context) (string, bool) { return "", false },
				getenv:          func(string) string { return "" },
			},
			OnPrompt: func(ev *desktopv1.SshAuthPromptEvent) {
				promptCount.Add(1)
				go func() {
					_ = broker.SubmitPrompt(
						ev.GetPromptId(),
						"key-unlock-42",
						desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION,
						false,
					)
				}()
			},
		})

		sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner:          runner,
			GatewayWorkerID: "gw-1",
			HubScope:        "https://hub.example.test",
			AuthBroker:      broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// First attempt with grant unlocks the key interactively into the vault.
		grantID, _, err := broker.BeginSignIn(GrantRequest{
			GatewayWorkerID: "gw-1",
			Target:          "encbox",
			Action:          sshworker.SignInActionTest,
		})
		require.NoError(t, err)
		res, err := sup.Test(ctx, cfg, sshworker.TestOptions{
			DesktopAuthGrantID: grantID,
			OwnerUserID:        "usr-1",
			HubScope:           "https://hub.example.test",
		})
		require.NoError(t, err)
		require.True(t, res.GetReachable(), res.GetErrorMessage())
		assert.Equal(t, int32(1), promptCount.Load())

		// Close parked test session, then run StopRemoteWorker: must authenticate
		// silently via HostAgentProxy with ZERO prompt!
		vKeys, _ := broker.Vault().Counts()
		require.Equal(t, 1, vKeys, "unlocked passphrase key must be stored in vault")
		broker.CancelSignIn(grantID, true)
		silentProbe, pErr := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:          runner,
			Config:          cfg,
			SilentAgentOnly: true,
		})
		require.NoError(t, pErr)
		require.NotNil(t, silentProbe.ExecConfig, "SilentAgentOnly must produce ExecConfig")
		assert.NotEmpty(t, silentProbe.ExecConfig.IdentityAgentPath, "SilentAgentOnly must interpose HostAgentProxy for unlocked key")
		silentProbe.Close()

		require.NoError(t, sup.StopRemoteWorker(ctx, sshworker.HostSpec{
			ID:          "host-enc",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}))
		assert.Equal(t, int32(1), promptCount.Load(), "StopRemoteWorker must authenticate silently via unlocked vault key")
	})

	// 2. Password authentication (userauth_passwd) + session save + silent reuse.
	t.Run("userauth_passwd interactive sign-in and session save", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		srv, err := sshtest.New(sshtest.Options{
			DisablePublicKey: true,
			Password:         "server-pass-99",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		cfgDir := t.TempDir()
		khPath := filepath.Join(cfgDir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))
		sshCfgPath := filepath.Join(cfgDir, "ssh_config")
		sshCfg := fmt.Sprintf("Host pwbox\n  HostName %s\n  Port %d\n  User %s\n  IdentityAgent none\n  IdentitiesOnly yes\n  PreferredAuthentications password\n",
			srv.Host(), srv.Port(), srv.User())
		require.NoError(t, os.WriteFile(sshCfgPath, []byte(sshCfg), 0o600))

		runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "pwbox"}
		require.NoError(t, sshworker.TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

		var prompts atomic.Int32
		var broker *Broker
		broker = NewBroker(BrokerOptions{
			KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			KeyringBackend:   newMemKeyringBackend(),
			AgentResolver: &UpstreamAgentResolver{
				probeLoginShell: func(context.Context) (string, bool) { return "", false },
				getenv:          func(string) string { return "" },
			},
			OnPrompt: func(ev *desktopv1.SshAuthPromptEvent) {
				prompts.Add(1)
				go func() {
					_ = broker.SubmitPrompt(
						ev.GetPromptId(),
						"server-pass-99",
						desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION,
						false,
					)
				}()
			},
		})

		grantID, _, err := broker.BeginSignIn(GrantRequest{
			GatewayWorkerID: "gw-1",
			HostID:          "host-pw",
			Target:          "pwbox",
			Action:          sshworker.SignInActionConnect,
		})
		require.NoError(t, err)
		claimed, ok := broker.ConsumeGrant(grantID, "gw-1", "host-pw", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect})
		require.True(t, ok)

		handle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:       runner,
			Config:       cfg,
			HostRowID:    "host-pw",
			HostLabel:    "pwbox",
			OwnerUserID:  "usr-1",
			HubScope:     "https://hub.example.test",
			ClaimedGrant: claimed,
		})
		require.NoError(t, err)
		defer handle.Close()

		sess, err := sshworker.OpenSingleSession(handle.AttemptCtx, runner, cfg, handle.ExecConfig)
		require.NoError(t, err)
		defer func() { _ = sess.Close() }()
		probe, err := sess.Probe(handle.AttemptCtx, "1.0.0", "1.0.0")
		require.NoError(t, err)
		assert.Equal(t, runtime.GOOS, probe.OS)
		require.NoError(t, handle.CommitPendingSaves(handle.AttemptCtx))
		assert.Equal(t, int32(1), prompts.Load())

		// Second attempt in silent-reuse mode succeeds with ZERO UI prompt!
		silentHandle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:                runner,
			Config:                cfg,
			HostRowID:             "host-pw",
			HostLabel:             "pwbox",
			OwnerUserID:           "usr-1",
			HubScope:              "https://hub.example.test",
			AllowSilentVaultReuse: true,
		})
		require.NoError(t, err)
		defer silentHandle.Close()

		sess2, err := sshworker.OpenSingleSession(silentHandle.AttemptCtx, runner, cfg, silentHandle.ExecConfig)
		require.NoError(t, err)
		defer func() { _ = sess2.Close() }()
		_, err = sess2.Probe(silentHandle.AttemptCtx, "1.0.0", "1.0.0")
		require.NoError(t, err)
		assert.Equal(t, int32(1), prompts.Load(), "silent vault reuse must authenticate with zero UI prompts")
	})

	// 3. 1-step PAM (Password: ) + 4. 2-step PAM (Password: + Verification code: )
	t.Run("1-step and 2-step PAM keyboard-interactive commit only Password", func(t *testing.T) {
		for _, twoStep := range []bool{false, true} {
			name := "1-step"
			steps := []sshtest.KbdIntStep{{Questions: []string{"Password: "}, Answers: []string{"pam-secret"}}}
			if twoStep {
				name = "2-step"
				steps = append(steps, sshtest.KbdIntStep{Questions: []string{"Verification code: "}, Answers: []string{"654321"}})
			}
			t.Run(name, func(t *testing.T) {
				ctx := testutil.DeadlineContext(t)
				srv, err := sshtest.New(sshtest.Options{
					DisablePublicKey:         true,
					KeyboardInteractiveSteps: steps,
					Banner:                   "Duo login notice",
				})
				require.NoError(t, err)
				t.Cleanup(func() { _ = srv.Close() })

				cfgDir := t.TempDir()
				khPath := filepath.Join(cfgDir, "known_hosts")
				require.NoError(t, os.WriteFile(khPath, nil, 0o600))
				sshCfgPath := filepath.Join(cfgDir, "ssh_config")
				sshCfg := fmt.Sprintf("Host pambox\n  HostName %s\n  Port %d\n  User %s\n  IdentityAgent none\n  IdentitiesOnly yes\n  PreferredAuthentications keyboard-interactive\n",
					srv.Host(), srv.Port(), srv.User())
				require.NoError(t, os.WriteFile(sshCfgPath, []byte(sshCfg), 0o600))

				runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
				cfg := &leapmuxv1.SshHostConfig{Target: "pambox"}
				require.NoError(t, sshworker.TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

				var (
					seenMu     sync.Mutex
					seenEvents []*desktopv1.SshAuthPromptEvent
					broker     *Broker
				)
				broker = NewBroker(BrokerOptions{
					KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
					KeyringBackend:   newMemKeyringBackend(),
					AgentResolver: &UpstreamAgentResolver{
						probeLoginShell: func(context.Context) (string, bool) { return "", false },
						getenv:          func(string) string { return "" },
					},
					OnPrompt: func(ev *desktopv1.SshAuthPromptEvent) {
						seenMu.Lock()
						seenEvents = append(seenEvents, ev)
						seenMu.Unlock()
						ans := "654321"
						if strings.Contains(ev.GetPromptText(), "Password") {
							ans = "pam-secret"
						}
						go func() {
							_ = broker.SubmitPrompt(
								ev.GetPromptId(),
								ans,
								desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION,
								false,
							)
						}()
					},
				})

				grantID, _, err := broker.BeginSignIn(GrantRequest{
					GatewayWorkerID: "gw-1",
					HostID:          "host-pam",
					Target:          "pambox",
					Action:          sshworker.SignInActionConnect,
				})
				require.NoError(t, err)
				claimed, ok := broker.ConsumeGrant(grantID, "gw-1", "host-pam", cfg, []sshworker.SignInAction{sshworker.SignInActionConnect})
				require.True(t, ok)

				handle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
					Runner:       runner,
					Config:       cfg,
					HostRowID:    "host-pam",
					HostLabel:    "pambox",
					OwnerUserID:  "usr-1",
					HubScope:     "https://hub.example.test",
					ClaimedGrant: claimed,
				})
				require.NoError(t, err)
				defer handle.Close()

				sess, err := sshworker.OpenSingleSession(handle.AttemptCtx, runner, cfg, handle.ExecConfig)
				require.NoError(t, err)
				defer func() { _ = sess.Close() }()
				_, err = sess.Probe(handle.AttemptCtx, "1.0.0", "1.0.0")
				require.NoError(t, err)
				require.NoError(t, handle.CommitPendingSaves(handle.AttemptCtx))

				seenMu.Lock()
				defer seenMu.Unlock()
				if twoStep {
					require.Len(t, seenEvents, 2)
					assert.True(t, seenEvents[0].GetAllowSessionPersistence())
					assert.False(t, seenEvents[1].GetAllowSessionPersistence(), "OTP step must never allow persistence")
				} else {
					require.Len(t, seenEvents, 1)
					assert.True(t, seenEvents[0].GetAllowSessionPersistence())
				}
				_, pwdCount := broker.Vault().Counts()
				assert.Equal(t, 1, pwdCount, "only Password: step may commit to vault")
			})
		}
	})

	// 5. Login-shell SSH_AUTH_SOCK without proxy interposition (IdentityAgentPath == "").
	t.Run("login-shell SSH_AUTH_SOCK authenticates without HostAgentProxy interposition", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		srv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		rawKey, err := ssh.ParseRawPrivateKey(srv.ClientKeyPEM())
		require.NoError(t, err)
		kr := agent.NewKeyring()
		require.NoError(t, kr.Add(agent.AddedKey{PrivateKey: rawKey}))

		sockDir, err := os.MkdirTemp("/tmp", "lmx-ls-ag-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		agentSock := filepath.Join(sockDir, "agent.sock")
		ln, err := net.Listen("unix", agentSock)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, aErr := ln.Accept()
				if aErr != nil {
					return
				}
				go func(conn net.Conn) {
					defer func() { _ = conn.Close() }()
					_ = agent.ServeAgent(kr, conn)
				}(c)
			}
		}()

		cfgDir := t.TempDir()
		khPath := filepath.Join(cfgDir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))
		sshCfgPath := filepath.Join(cfgDir, "ssh_config")
		sshCfg := fmt.Sprintf("Host shellag\n  HostName %s\n  Port %d\n  User %s\n",
			srv.Host(), srv.Port(), srv.User())
		require.NoError(t, os.WriteFile(sshCfgPath, []byte(sshCfg), 0o600))

		runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "shellag"}
		require.NoError(t, sshworker.TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

		broker := NewBroker(BrokerOptions{
			AgentResolver: &UpstreamAgentResolver{
				probeLoginShell: func(context.Context) (string, bool) { return agentSock, true },
				getenv:          func(string) string { return "" },
			},
		})
		grantID, _, err := broker.BeginSignIn(GrantRequest{
			GatewayWorkerID: "gw-1", Target: "shellag", Action: sshworker.SignInActionTest,
		})
		require.NoError(t, err)
		claimed, ok := broker.ConsumeGrant(grantID, "gw-1", "", cfg, []sshworker.SignInAction{sshworker.SignInActionTest})
		require.True(t, ok)

		handle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:       runner,
			Config:       cfg,
			ClaimedGrant: claimed,
		})
		require.NoError(t, err)
		defer handle.Close()
		assert.Empty(t, handle.ExecConfig.IdentityAgentPath, "zero local signers must not interpose HostAgentProxy")
		assert.Equal(t, agentSock, handle.ExecConfig.SSHAuthSock)

		sess, err := sshworker.OpenSingleSession(handle.AttemptCtx, runner, cfg, handle.ExecConfig)
		require.NoError(t, err)
		defer func() { _ = sess.Close() }()
		probe, err := sess.Probe(handle.AttemptCtx, "1.0.0", "1.0.0")
		require.NoError(t, err)
		assert.Equal(t, runtime.GOOS, probe.OS)
	})

	// 6. ProxyJump jump-hop auth using a vault-unlocked key (reaches HostAgentProxy
	// via SSH_AUTH_SOCK even though OpenSSH drops -o IdentityAgent on -J children).
	t.Run("ProxyJump jump-hop authenticates via vault-unlocked key over SSH_AUTH_SOCK", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		bastion, err := sshtest.New(sshtest.Options{
			PassphraseEncryptedKey: "jump-key-pass",
			AllowDirectTCPForward:  true,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = bastion.Close() })

		target, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = target.Close() })

		cfgDir := t.TempDir()
		bastionKeyPath := filepath.Join(cfgDir, "bastion_id_ed25519")
		targetKeyPath := filepath.Join(cfgDir, "target_id_ed25519")
		require.NoError(t, os.WriteFile(bastionKeyPath, bastion.ClientKeyPEM(), 0o600))
		require.NoError(t, os.WriteFile(targetKeyPath, target.ClientKeyPEM(), 0o600))
		khPath := filepath.Join(cfgDir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))
		sshCfgPath := filepath.Join(cfgDir, "ssh_config")
		sshCfg := fmt.Sprintf(
			"Host bastion\n  HostName %s\n  Port %d\n  User %s\n  IdentityFile %q\n  IdentitiesOnly yes\n  UserKnownHostsFile %q\n\n"+
				"Host inner\n  HostName %s\n  Port %d\n  User %s\n  IdentityFile %q\n  IdentitiesOnly yes\n  UserKnownHostsFile %q\n  ProxyJump bastion\n",
			bastion.Host(), bastion.Port(), bastion.User(), bastionKeyPath, khPath,
			target.Host(), target.Port(), target.User(), targetKeyPath, khPath,
		)
		require.NoError(t, os.WriteFile(sshCfgPath, []byte(sshCfg), 0o600))

		runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
		require.NoError(t, sshworker.TrustHostKey(ctx, runner, &leapmuxv1.SshHostConfig{Target: "bastion"}, bastion.HostKeyFingerprint()))
		// Pin inner's host key directly into known_hosts as well.
		innerKhLine := fmt.Sprintf("[%s]:%d %s\n", target.Host(), target.Port(), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(target.HostKeyPublicKey()))))
		f, err := os.OpenFile(khPath, os.O_APPEND|os.O_WRONLY, 0o600)
		require.NoError(t, err)
		_, err = f.WriteString(innerKhLine)
		require.NoError(t, err)
		require.NoError(t, f.Close())

		// Pre-unlock bastion's encrypted key in the vault!
		bastionRawKey, err := ssh.ParseRawPrivateKeyWithPassphrase(bastion.ClientKeyPEM(), []byte("jump-key-pass"))
		require.NoError(t, err)
		bastionInfo := InspectLocalKeyFile(bastionKeyPath)

		broker := NewBroker(BrokerOptions{
			AgentResolver: &UpstreamAgentResolver{
				probeLoginShell: func(context.Context) (string, bool) { return "", false },
				getenv:          func(string) string { return "" },
			},
			OnPrompt: func(*desktopv1.SshAuthPromptEvent) {
				t.Error("ProxyJump with vault-unlocked bastion key must authenticate without prompting")
			},
		})
		_, err = broker.Vault().StoreKey(
			KeyAccount(bastionInfo.CanonicalPath, bastionInfo.PublicKeyFingerprint),
			bastionInfo.CanonicalPath,
			bastionRawKey,
		)
		require.NoError(t, err)

		cfg := &leapmuxv1.SshHostConfig{Target: "inner"}
		handle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:                runner,
			Config:                cfg,
			AllowSilentVaultReuse: true,
		})
		require.NoError(t, err)
		defer handle.Close()
		assert.NotEmpty(t, handle.ExecConfig.IdentityAgentPath)
		assert.Equal(t, handle.ExecConfig.IdentityAgentPath, handle.ExecConfig.SSHAuthSock,
			"SSH_AUTH_SOCK must mirror HostAgentProxy so -J jump children reach the vault key")

		sess, err := sshworker.OpenSingleSession(handle.AttemptCtx, runner, cfg, handle.ExecConfig)
		require.NoError(t, err)
		defer func() { _ = sess.Close() }()
		probe, err := sess.Probe(handle.AttemptCtx, "1.0.0", "1.0.0")
		require.NoError(t, err)
		assert.Equal(t, runtime.GOOS, probe.OS)
	})
}

var _ = exec.LookPath
var _ = contracts.EnvSshAskpassHelper

func runHelperAgainstEnv(askpassEnv map[string]string, prompt, askpassPromptEnv string) (exitCode int, stdout string) {
	var outBuf, errBuf bytes.Buffer
	code, handled := runAskpassHelperWithEnv([]string{prompt}, func(k string) string {
		if k == "SSH_ASKPASS_PROMPT" {
			return askpassPromptEnv
		}
		return askpassEnv[k]
	}, &outBuf, &errBuf)
	if !handled {
		return -1, ""
	}
	return code, outBuf.String()
}

func TestBrokerKeyPassphraseDefaultPersistenceTestVsConnect(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test-key", []byte("key-pass"))
	require.NoError(t, err)
	keyPath := filepath.Join(dir, "id_ed25519")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(blk), 0o600))

	cases := []struct {
		name        string
		action      sshworker.SignInAction
		wantDefault desktopv1.SshCredentialPersistence
	}{
		{"standalone Test defaults to ONCE", sshworker.SignInActionTest, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE},
		{"Connect defaults to SESSION", sshworker.SignInActionConnect, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION},
		{"AdoptTest defaults to SESSION", sshworker.SignInActionAdoptTest, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				gotEv  *desktopv1.SshAuthPromptEvent
				broker *Broker
			)
			broker = NewBroker(BrokerOptions{
				KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
				KeyringBackend:   newMemKeyringBackend(),
				AgentResolver: &UpstreamAgentResolver{
					probeLoginShell: func(context.Context) (string, bool) { return "", false },
					getenv:          func(string) string { return "" },
				},
				DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
					return "OpenSSH_9.9p1", true
				},
				OnPrompt: func(ev *desktopv1.SshAuthPromptEvent) {
					gotEv = ev
					go func() {
						_ = broker.SubmitPrompt(ev.GetPromptId(), "key-pass", ev.GetDefaultPersistence(), false)
					}()
				},
			})

			// Non-existent SSHBinary forces resolveHopsAndIdentityFiles fallback cleanly across OSes.
			runner := &sshworker.Runner{SSHBinary: filepath.Join(dir, "missing-ssh")}
			cfg := &leapmuxv1.SshHostConfig{Target: "box.example.com", IdentityFile: keyPath}
			handle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
				Runner:       runner,
				Config:       cfg,
				HostLabel:    "box",
				ClaimedGrant: &sshworker.ClaimedGrant{GrantID: "g-" + string(tc.action), Action: tc.action},
			})
			require.NoError(t, err)
			defer handle.Close()
			require.NotNil(t, handle.ExecConfig)

			code, out := runHelperAgainstEnv(handle.ExecConfig.AskpassEnv, "Enter passphrase for key '"+keyPath+"': ", "")
			assert.Equal(t, 0, code)
			assert.Equal(t, "key-pass", out)
			require.NotNil(t, gotEv)
			assert.Equal(t, tc.wantDefault, gotEv.GetDefaultPersistence())
			assert.True(t, gotEv.GetAllowSessionPersistence(), "session persistence option must stay enabled")
			assert.True(t, gotEv.GetAllowKeyringPersistence(), "keyring persistence option must stay enabled")
		})
	}
}

func TestBrokerSingleTryStaleRecoveryOnPermissionDeniedAndOnAuthFailed(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	_, pubPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(pubPriv)
	require.NoError(t, err)
	pubKey := signer.PublicKey()
	fp := ssh.FingerprintSHA256(pubKey)

	khPath := filepath.Join(dir, "known_hosts")
	require.NoError(t, os.WriteFile(khPath, []byte(fmt.Sprintf("10.0.0.42 %s\n", strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubKey))))), 0o600))

	sshCfgPath := filepath.Join(dir, "ssh_config")
	require.NoError(t, os.WriteFile(sshCfgPath, []byte(fmt.Sprintf(
		"Host stalebox\n  HostName 10.0.0.42\n  Port 22\n  User alice\n  UserKnownHostsFile %q\n  GlobalKnownHostsFile none\n",
		khPath,
	)), 0o600))

	runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
	cfg := &leapmuxv1.SshHostConfig{Target: "stalebox"}
	origin := PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                "host-stale",
		HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
		HopKnownHostsFingerprint: fp,
		Method:                   AuthMethodPassword,
		ExactRawServerPrompt:     "alice@10.0.0.42's password: ",
	}

	runCase := func(t *testing.T, triggerFailure func(h *sshworker.AttemptHandle)) {
		var (
			prompts atomic.Int32
			broker  *Broker
		)
		broker = NewBroker(BrokerOptions{
			KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			KeyringBackend:   newMemKeyringBackend(),
			AgentResolver: &UpstreamAgentResolver{
				probeLoginShell: func(context.Context) (string, bool) { return "", false },
				getenv:          func(string) string { return "" },
			},
			DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
				return "OpenSSH_9.9p1", true
			},
			OnPrompt: func(ev *desktopv1.SshAuthPromptEvent) {
				prompts.Add(1)
				go func() {
					_ = broker.SubmitPrompt(ev.GetPromptId(), "fresh-pass", desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, false)
				}()
			},
		})

		_, err := broker.Vault().StorePassword(origin, []byte("stale-pass"))
		require.NoError(t, err)
		acct, err := broker.Keyring().SaveHostPassword(ctx, origin, "alice@10.0.0.42", "stalebox", []byte("stale-pass"))
		require.NoError(t, err)

		// Attempt 1 (MaxAuthTries 1): auto-releases stale password once, then fails.
		h1, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:       runner,
			Config:       cfg,
			HostRowID:    "host-stale",
			HostLabel:    "stalebox",
			OwnerUserID:  "usr-1",
			HubScope:     "https://hub.example.test",
			ClaimedGrant: &sshworker.ClaimedGrant{GrantID: "g-1", Action: sshworker.SignInActionConnect},
		})
		require.NoError(t, err)
		code1, out1 := runHelperAgainstEnv(h1.ExecConfig.AskpassEnv, "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, code1)
		assert.Equal(t, "stale-pass", out1)
		assert.Zero(t, prompts.Load())

		triggerFailure(h1)
		h1.Close()

		assert.True(t, broker.Keyring().IsStale(acct), "rejected auto-released keyring password must be marked stale")
		_, pwdCount := broker.Vault().Counts()
		assert.Zero(t, pwdCount, "rejected auto-released session password must be evicted from vault")

		// Attempt 2 (fresh AskpassServer): must prompt the user instead of auto-releasing stale-pass again.
		h2, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:       runner,
			Config:       cfg,
			HostRowID:    "host-stale",
			HostLabel:    "stalebox",
			OwnerUserID:  "usr-1",
			HubScope:     "https://hub.example.test",
			ClaimedGrant: &sshworker.ClaimedGrant{GrantID: "g-2", Action: sshworker.SignInActionConnect},
		})
		require.NoError(t, err)
		defer h2.Close()

		code2, out2 := runHelperAgainstEnv(h2.ExecConfig.AskpassEnv, "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, code2)
		assert.Equal(t, "fresh-pass", out2)
		assert.Equal(t, int32(1), prompts.Load(), "next attempt must prompt user instead of looping on stale password")
	}

	t.Run("pre-auth stderr Permission denied evicts and marks stale", func(t *testing.T) {
		runCase(t, func(h *sshworker.AttemptHandle) {
			_, _ = h.ExecConfig.StderrSink.Write([]byte("Permission denied (password).\n"))
		})
	})

	t.Run("AttemptHandle.OnAuthFailed evicts and marks stale without stderr line", func(t *testing.T) {
		runCase(t, func(h *sshworker.AttemptHandle) {
			h.OnAuthFailed()
		})
	})

	t.Run("post-CommitPendingSaves OnAuthFailed does not invalidate authenticated credentials", func(t *testing.T) {
		broker := NewBroker(BrokerOptions{
			KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			KeyringBackend:   newMemKeyringBackend(),
			AgentResolver: &UpstreamAgentResolver{
				probeLoginShell: func(context.Context) (string, bool) { return "", false },
				getenv:          func(string) string { return "" },
			},
			DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
				return "OpenSSH_9.9p1", true
			},
		})
		_, err := broker.Vault().StorePassword(origin, []byte("good-pass"))
		require.NoError(t, err)
		acct, err := broker.Keyring().SaveHostPassword(ctx, origin, "alice@10.0.0.42", "stalebox", []byte("good-pass"))
		require.NoError(t, err)

		h, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
			Runner:       runner,
			Config:       cfg,
			HostRowID:    "host-stale",
			HostLabel:    "stalebox",
			OwnerUserID:  "usr-1",
			HubScope:     "https://hub.example.test",
			ClaimedGrant: &sshworker.ClaimedGrant{GrantID: "g-ok", Action: sshworker.SignInActionConnect},
		})
		require.NoError(t, err)
		defer h.Close()

		code, out := runHelperAgainstEnv(h.ExecConfig.AskpassEnv, "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, code)
		assert.Equal(t, "good-pass", out)

		require.NoError(t, h.CommitPendingSaves(ctx))
		// A later post-auth error/disconnect must not wipe valid authenticated credentials.
		h.OnAuthFailed()

		assert.False(t, broker.Keyring().IsStale(acct), "valid credential must not be marked stale after CommitPendingSaves")
		_, pwdCount := broker.Vault().Counts()
		assert.Equal(t, 1, pwdCount, "valid session password must remain in vault after CommitPendingSaves")
	})
}

func TestBrokerResolveHopsHostKeyAliasNon22PortKnownHosts(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}
	t.Parallel()

	ctx := context.Background()
	newPub := func() (string, string) {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		signer, err := ssh.NewSignerFromKey(priv)
		require.NoError(t, err)
		pub := signer.PublicKey()
		return ssh.FingerprintSHA256(pub), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	}
	fpPlainAlias, authPlainAlias := newPub()
	fpHashedAlias, authHashedAlias := newPub()
	fpBracketedWrong, authBracketedWrong := newPub()

	// OpenSSH stores HostKeyAlias WITHOUT brackets or port even when Port != 22.
	salt := []byte("0123456789abcdef0123")
	mac := hmac.New(sha1.New, salt)
	_, _ = mac.Write([]byte("prod-alias"))
	hashedAlias := fmt.Sprintf("|1|%s|%s",
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(mac.Sum(nil)),
	)

	dir := t.TempDir()
	khPath := filepath.Join(dir, "known_hosts")
	khContent := strings.Join([]string{
		fmt.Sprintf("prod-alias %s", authPlainAlias),
		fmt.Sprintf("%s %s", hashedAlias, authHashedAlias),
		fmt.Sprintf("[prod-alias]:2222 %s", authBracketedWrong),
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(khPath, []byte(khContent), 0o600))

	sshCfgPath := filepath.Join(dir, "ssh_config")
	sshCfg := fmt.Sprintf(
		"Host aliasbox\n  HostName 10.0.0.42\n  Port 2222\n  User alice\n  HostKeyAlias prod-alias\n  UserKnownHostsFile %q\n  GlobalKnownHostsFile none\n",
		khPath,
	)
	require.NoError(t, os.WriteFile(sshCfgPath, []byte(sshCfg), 0o600))

	broker := NewBroker(BrokerOptions{
		DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) { return "OpenSSH_9.9p1", true },
	})
	runner := &sshworker.Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
	hops, _, _, verifiedFPs := broker.resolveHopsAndIdentityFiles(ctx, runner, &leapmuxv1.SshHostConfig{Target: "aliasbox"})
	require.Len(t, hops, 1)
	assert.Contains(t, hops[0].TrustedFingerprints, fpPlainAlias, "portless plaintext HostKeyAlias entry must match even on port 2222")
	assert.Contains(t, hops[0].TrustedFingerprints, fpHashedAlias, "portless |1| hashed HostKeyAlias entry must match even on port 2222")
	assert.NotContains(t, hops[0].TrustedFingerprints, fpBracketedWrong, "[alias]:port entry must not match when HostKeyAlias is set")
	assert.Len(t, hops[0].TrustedFingerprints, 2)
	assert.Contains(t, verifiedFPs, fpPlainAlias)
	assert.Contains(t, verifiedFPs, fpHashedAlias)
}

func TestScanKnownHostsFingerprintsForTargetHostKeyAlias(t *testing.T) {
	t.Parallel()

	newPub := func() (string, string) {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		signer, err := ssh.NewSignerFromKey(priv)
		require.NoError(t, err)
		pub := signer.PublicKey()
		return ssh.FingerprintSHA256(pub), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	}
	fpPlain, authPlain := newPub()
	fpHashed, authHashed := newPub()
	fpBracketed, authBracketed := newPub()

	salt := []byte("0123456789abcdef0123")
	mac := hmac.New(sha1.New, salt)
	_, _ = mac.Write([]byte("prod-alias"))
	hashedAlias := fmt.Sprintf("|1|%s|%s",
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(mac.Sum(nil)),
	)

	khPath := filepath.Join(t.TempDir(), "known_hosts")
	khContent := strings.Join([]string{
		fmt.Sprintf("prod-alias %s", authPlain),
		fmt.Sprintf("%s %s", hashedAlias, authHashed),
		fmt.Sprintf("[prod-alias]:2222 %s", authBracketed),
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(khPath, []byte(khContent), 0o600))

	target := sshworker.KnownHostsEntryFromResolved(map[string]string{
		"hostname":     "10.0.0.42",
		"port":         "2222",
		"hostkeyalias": "Prod-Alias",
	})
	assert.Equal(t, "prod-alias", target)

	got := ScanKnownHostsFingerprintsForTarget([]string{khPath}, target)
	assert.Contains(t, got, fpPlain)
	assert.Contains(t, got, fpHashed)
	assert.NotContains(t, got, fpBracketed)
	assert.Len(t, got, 2)
}

func TestBrokerPreloadsKeyringPassphraseIntoHostAgentProxyWithoutAskpassStdout(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	expectedSigner, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)
	expectedPub := expectedSigner.PublicKey()

	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "kr-preload", []byte("kr-preload-pass"))
	require.NoError(t, err)
	keyPath := filepath.Join(dir, "id_ed25519")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(blk), 0o600))

	broker := NewBroker(BrokerOptions{
		KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
		KeyringBackend:   newMemKeyringBackend(),
		AgentResolver: &UpstreamAgentResolver{
			probeLoginShell: func(context.Context) (string, bool) { return "", false },
			getenv:          func(string) string { return "" },
		},
		DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
			return "OpenSSH_9.9p1", true
		},
	})

	info := InspectLocalKeyFile(keyPath)
	require.NotEmpty(t, info.PublicKeyFingerprint)
	_, err = broker.Keyring().SaveKeyPassphrase(ctx, info.CanonicalPath, info.PublicKeyFingerprint, "Preload Key", []byte("kr-preload-pass"))
	require.NoError(t, err)

	// Confirm the session vault starts completely empty.
	vKeys, vPwds := broker.Vault().Counts()
	require.Zero(t, vKeys)
	require.Zero(t, vPwds)

	// PrepareAttempt with AllowSilentVaultReuse (empty vault, populated keyring)
	// must decrypt the key in-process, register it in HostAgentProxy, and never
	// emit the passphrase via askpass stdout.
	runner := &sshworker.Runner{SSHBinary: filepath.Join(dir, "missing-ssh")}
	cfg := &leapmuxv1.SshHostConfig{Target: "box.example.com", IdentityFile: keyPath}
	handle, err := broker.PrepareAttempt(ctx, sshworker.PrepareAttemptRequest{
		Runner:                runner,
		Config:                cfg,
		HostLabel:             "box",
		AllowSilentVaultReuse: true,
	})
	require.NoError(t, err)
	defer handle.Close()
	require.NotNil(t, handle.ExecConfig)
	require.NotEmpty(t, handle.ExecConfig.IdentityAgentPath, "keyring-preloaded key must interpose HostAgentProxy")
	assert.Equal(t, handle.ExecConfig.IdentityAgentPath, handle.ExecConfig.SSHAuthSock)

	// Dial HostAgentProxy and confirm the pre-loaded key is listed and signs valid signatures.
	conn, err := dialUpstreamAgent(ctx, handle.ExecConfig.IdentityAgentPath)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	agClient := agent.NewClient(conn)
	listed, err := agClient.List()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, expectedPub.Marshal(), listed[0].Blob)

	sig, err := agClient.Sign(expectedPub, []byte("host-agent-preload-challenge"))
	require.NoError(t, err)
	require.NoError(t, expectedPub.Verify([]byte("host-agent-preload-challenge"), sig))

	// Asking the attempt's AskpassServer for the key's passphrase MUST fail
	// closed with empty stdout (never writing keyring passphrases to askpass stdout).
	code, out := runHelperAgainstEnv(handle.ExecConfig.AskpassEnv, "Enter passphrase for key '"+keyPath+"': ", "")
	assert.Equal(t, 1, code)
	assert.Empty(t, out)
}
