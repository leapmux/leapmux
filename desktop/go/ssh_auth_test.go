package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshauth"
	"github.com/leapmux/leapmux/util/oskeyring"
	"github.com/leapmux/leapmux/worker"
	"github.com/leapmux/leapmux/worker/busywork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memDesktopKeyring struct {
	mu      sync.Mutex
	entries map[string][]byte
}

func newMemDesktopKeyring() *memDesktopKeyring {
	return &memDesktopKeyring{entries: make(map[string][]byte)}
}

func (m *memDesktopKeyring) keyID(k oskeyring.Key) string { return k.Service + "\x00" + k.Account }

func (m *memDesktopKeyring) Get(_ context.Context, k oskeyring.Key) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.entries[m.keyID(k)]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), v...), true, nil
}

func (m *memDesktopKeyring) Set(_ context.Context, k oskeyring.Key, secret []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[m.keyID(k)] = append([]byte(nil), secret...)
	return nil
}

func (m *memDesktopKeyring) Delete(_ context.Context, k oskeyring.Key) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, m.keyID(k))
	return nil
}

func (m *memDesktopKeyring) ProbeAccess(k oskeyring.Key) oskeyring.AccessState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.entries[m.keyID(k)]; ok {
		return oskeyring.AccessSilent
	}
	return oskeyring.AccessNotFound
}

func (m *memDesktopKeyring) CheckAvailability(context.Context) oskeyring.Status {
	return oskeyring.Status{Available: true, Label: "Test Keyring"}
}

func (m *memDesktopKeyring) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

func newIsolatedTestBroker(t *testing.T, app *App, kr *memDesktopKeyring) *sshauth.Broker {
	t.Helper()
	initial := sshAuthSettingsFromConfig(app.GetConfig())
	broker := sshauth.NewBroker(sshauth.BrokerOptions{
		Settings:         &initial,
		KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
		KeyringBackend:   kr,
		DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
			return "OpenSSH_9.8p1", true
		},
		OnPrompt:       app.emitSshAuthPrompt,
		OnPromptClosed: app.emitSshAuthPromptClosed,
		OnStateChanged: app.emitSshAuthStateChanged,
	})
	app.setSshAuthBroker(broker)
	return broker
}

func seedVaultPasswordForTest(t *testing.T, broker *sshauth.Broker, hostRowID, secret string) {
	t.Helper()
	_, err := broker.Vault().StorePassword(sshauth.PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                hostRowID,
		HopTupleHash:             sshauth.HopTupleHash("alice", "box.internal", 22),
		HopKnownHostsFingerprint: "SHA256:fp-box",
		Method:                   sshauth.AuthMethodPassword,
		ExactRawServerPrompt:     "alice@box.internal's password: ",
	}, []byte(secret))
	require.NoError(t, err)
}

func seedVaultKeyForTest(t *testing.T, broker *sshauth.Broker, keyID string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	_, err = broker.Vault().StoreKey(keyID, "/tmp/id_ed25519", priv)
	require.NoError(t, err)
}

func sendRPCRequest(t *testing.T, session *RPCSession, output *bytes.Buffer, req *desktoppb.Request) *desktoppb.Response {
	t.Helper()
	output.Reset()
	session.handleRequest(context.Background(), req, nil)
	frame, err := ReadFrame(output)
	require.NoError(t, err)
	resp := frame.GetResponse()
	require.NotNil(t, resp)
	return resp
}

func TestSshAuthRpcRoundTrip(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	kr := newMemDesktopKeyring()
	broker := newIsolatedTestBroker(t, app, kr)

	var output bytes.Buffer
	session := NewRPCSession(app, bytes.NewReader(nil), &output, nil)

	// 1. BeginSshSignIn + CancelSshSignIn
	beginResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_BeginSshSignIn{
			BeginSshSignIn: &desktoppb.BeginSshSignInRequest{
				GatewayWorkerId: "gw-1",
				HostId:          "host-a",
				Target:          "ProdBox.Internal",
				User:            "alice",
				Port:            2222,
				Action:          desktoppb.SshSignInAction_SSH_SIGN_IN_ACTION_CONNECT,
			},
		},
	})
	require.Empty(t, beginResp.GetError())
	grantID := beginResp.GetBeginSshSignIn().GetGrantId()
	require.NotEmpty(t, grantID)
	assert.Greater(t, beginResp.GetBeginSshSignIn().GetExpiresAtMs(), int64(0))
	assert.True(t, broker.HasValidGrant(grantID, "gw-1", "host-a",
		&leapmuxv1.SshHostConfig{Target: "prodbox.internal", User: "alice", Port: 2222},
		[]sshworker.SignInAction{sshworker.SignInActionConnect}))

	cancelResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 2,
		Method: &desktoppb.Request_CancelSshSignIn{
			CancelSshSignIn: &desktoppb.CancelSshSignInRequest{
				GrantId:         grantID,
				CloseParkedTest: true,
			},
		},
	})
	require.Empty(t, cancelResp.GetError())
	assert.True(t, cancelResp.GetBoolValue().GetValue())
	assert.False(t, broker.HasValidGrant(grantID, "gw-1", "host-a",
		&leapmuxv1.SshHostConfig{Target: "prodbox.internal", User: "alice", Port: 2222},
		[]sshworker.SignInAction{sshworker.SignInActionConnect}))

	// 2. RespondSshAuthPrompt (unknown prompt returns error cleanly)
	badPromptResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 3,
		Method: &desktoppb.Request_RespondSshAuthPrompt{
			RespondSshAuthPrompt: &desktoppb.RespondSshAuthPromptRequest{
				PromptId:  "missing-prompt",
				Cancelled: true,
			},
		},
	})
	assert.NotEmpty(t, badPromptResp.GetError())

	// 3. GetSshAuthSettings + UpdateSshAuthSettings persist into desktop.json
	getResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 4,
		Method: &desktoppb.Request_GetSshAuthSettings{
			GetSshAuthSettings: &desktoppb.GetSshAuthSettingsRequest{RefreshDiagnostics: true},
		},
	})
	require.Empty(t, getResp.GetError())
	assert.True(t, getResp.GetGetSshAuthSettings().GetSettings().GetInteractiveAuthEnabled())
	assert.Equal(t, desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H, getResp.GetGetSshAuthSettings().GetSettings().GetIdleTimeout())
	assert.Equal(t, desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H, getResp.GetGetSshAuthSettings().GetSettings().GetMaxLifetime())
	assert.True(t, getResp.GetGetSshAuthSettings().GetDiagnostics().GetInteractiveSupported())
	assert.True(t, getResp.GetGetSshAuthSettings().GetDiagnostics().GetKeyringAvailable())

	updResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 5,
		Method: &desktoppb.Request_UpdateSshAuthSettings{
			UpdateSshAuthSettings: &desktoppb.UpdateSshAuthSettingsRequest{
				Settings: &desktoppb.SshAuthSettings{
					InteractiveAuthEnabled:  true,
					IdleTimeout:             desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M,
					MaxLifetime:             desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H,
					LockOnSleepOrScreenLock: true,
				},
			},
		},
	})
	require.Empty(t, updResp.GetError())
	assert.Equal(t, desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M, updResp.GetUpdateSshAuthSettings().GetSettings().GetIdleTimeout())
	assert.True(t, updResp.GetUpdateSshAuthSettings().GetSettings().GetLockOnSleepOrScreenLock())

	diskCfg, err := LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, SshInteractiveAuthModeEnabled, diskCfg.SshInteractiveAuthMode)
	assert.Equal(t, SshKeyIdleTimeout15m, diskCfg.SshKeyIdleTimeout)
	assert.Equal(t, SshKeyMaxLifetime4h, diskCfg.SshKeyMaxLifetime)
	assert.True(t, diskCfg.SshLockOnSleepOrScreenLock)

	// 4. Seed keyring (1 shared key-v1: + 2 host pwd-v1:) and vault, then verify
	// LockSshCredentials preserves OS keyring while ForgetSshHostCredentials deletes
	// ONLY that host's pwd-v1: entry.
	ctx := context.Background()
	_, err = broker.Keyring().SaveKeyPassphrase(ctx, "/home/alice/.ssh/id_ed25519", "SHA256:keyfp", "SSH key", []byte("key-pass"))
	require.NoError(t, err)
	_, err = broker.Keyring().SaveHostPassword(ctx, sshauth.PasswordOrigin{
		HubScope: "https://hub.example.test", OwnerUserID: "usr-1", HostRowID: "host-a",
		HopTupleHash: "h1", HopKnownHostsFingerprint: "SHA256:fp-a", Method: sshauth.AuthMethodPassword, ExactRawServerPrompt: "p1",
	}, "alice@a", "Host A", []byte("pw-a"))
	require.NoError(t, err)
	_, err = broker.Keyring().SaveHostPassword(ctx, sshauth.PasswordOrigin{
		HubScope: "https://hub.example.test", OwnerUserID: "usr-1", HostRowID: "host-b",
		HopTupleHash: "h2", HopKnownHostsFingerprint: "SHA256:fp-b", Method: sshauth.AuthMethodPassword, ExactRawServerPrompt: "p2",
	}, "alice@b", "Host B", []byte("pw-b"))
	require.NoError(t, err)
	require.Equal(t, 3, kr.count())

	seedVaultKeyForTest(t, broker, "key-v1:k1")
	seedVaultPasswordForTest(t, broker, "host-a", "sess-a")

	lockResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id:     6,
		Method: &desktoppb.Request_LockSshCredentials{LockSshCredentials: &desktoppb.LockSshCredentialsRequest{}},
	})
	require.Empty(t, lockResp.GetError())
	assert.Zero(t, lockResp.GetLockSshCredentials().GetDiagnostics().GetUnlockedKeyCount())
	assert.Zero(t, lockResp.GetLockSshCredentials().GetDiagnostics().GetSessionPasswordCount())
	assert.Equal(t, 3, kr.count(), "LockSshCredentials must NOT delete OS keyring entries")

	// 5. ForgetSshHostCredentials deletes ONLY host-a's pwd-v1: entry (keeping key-v1: and host-b).
	seedVaultPasswordForTest(t, broker, "host-a", "sess-a-2")
	seedVaultPasswordForTest(t, broker, "host-b", "sess-b-2")
	forgetResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 7,
		Method: &desktoppb.Request_ForgetSshHostCredentials{
			ForgetSshHostCredentials: &desktoppb.ForgetSshHostCredentialsRequest{HostId: "host-a"},
		},
	})
	require.Empty(t, forgetResp.GetError())
	assert.Equal(t, 2, kr.count(), "ForgetSshHostCredentials must delete only host-a's pwd-v1: entry")
	assert.Equal(t, int32(1), forgetResp.GetForgetSshHostCredentials().GetDiagnostics().GetSessionPasswordCount(),
		"host-b session password must remain after forgetting host-a")

	// 6. NotifyOsSessionLocked wipes vault when LockOnSleepOrScreenLock is true.
	notifyResp := sendRPCRequest(t, session, &output, &desktoppb.Request{
		Id: 8,
		Method: &desktoppb.Request_NotifyOsSessionLocked{
			NotifyOsSessionLocked: &desktoppb.NotifyOsSessionLockedRequest{Reason: "screen_lock"},
		},
	})
	require.Empty(t, notifyResp.GetError())
	assert.True(t, notifyResp.GetBoolValue().GetValue())
	_, pwds := broker.Counts()
	assert.Zero(t, pwds, "NotifyOsSessionLocked must wipe vault when LockOnSleepOrScreenLock is enabled")
}

func TestSshAuthWipeLifecycleHooks(t *testing.T) {
	t.Run("SwitchMode and Shutdown wipe SSH credentials", func(t *testing.T) {
		setTestHome(t)
		app := NewApp("")
		broker := newIsolatedTestBroker(t, app, newMemDesktopKeyring())

		seedVaultKeyForTest(t, broker, "key-v1:switch")
		_, err := app.SwitchMode()
		require.NoError(t, err)
		keys, _ := broker.Counts()
		assert.Zero(t, keys, "SwitchMode must lock SSH credentials")

		seedVaultKeyForTest(t, broker, "key-v1:shutdown")
		require.NoError(t, app.Shutdown())
		keys, _ = broker.Counts()
		assert.Zero(t, keys, "Shutdown must lock SSH credentials")
	})

	t.Run("ResetLocalWorker, SetLocalWorkerEnabled(false), and watchEntry exit wipe SSH credentials", func(t *testing.T) {
		setTestHome(t)
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
		broker := newIsolatedTestBroker(t, app, newMemDesktopKeyring())

		proxy, _ := newInMemoryDistributedProxy(t, app, "https://hub.example.test", "usr-1", "tok-1")
		installTestConnection(app, proxy, nil, "https://hub.example.test")
		app.localWorker.workersDir = func() (string, error) { return t.TempDir(), nil }
		app.localWorker.SetDistributedProxy(proxy)

		// 1. ResetLocalWorker wipes vault.
		status, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		seedVaultKeyForTest(t, broker, "key-v1:reset-lw")
		_, err = app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{ResetEpoch: status.GetStatus().GetResetEpoch()})
		require.NoError(t, err)
		keys, _ := broker.Counts()
		assert.Zero(t, keys, "ResetLocalWorker must lock SSH credentials")

		// 2. Start local worker -> SetLocalWorkerEnabled(false) wipes vault.
		var (
			mu         sync.Mutex
			lastWorker *fakeManagedWorker
			lastCfg    worker.ManagedConfig
		)
		app.localWorker.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
			w := newFakeManagedWorker("wrk-local-1", busywork.Snapshot{})
			mu.Lock()
			lastWorker = w
			lastCfg = cfg
			mu.Unlock()
			return w, nil
		}
		status, err = app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		_, err = app.SetLocalWorkerEnabled(t.Context(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     status.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)
		mu.Lock()
		assert.NotNil(t, lastCfg.SshAuthBroker, "ManagedConfig must receive SshAuthBroker")
		mu.Unlock()

		seedVaultKeyForTest(t, broker, "key-v1:disable-lw")
		_, err = app.SetLocalWorkerEnabled(t.Context(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     status.GetStatus().GetResetEpoch(),
			Enabled:        false,
		})
		require.NoError(t, err)
		keys, _ = broker.Counts()
		assert.Zero(t, keys, "SetLocalWorkerEnabled(false) must lock SSH credentials")

		// 3. Re-enable local worker -> unexpected crash / OnDeregister exit in watchEntry wipes vault.
		_, err = app.SetLocalWorkerEnabled(t.Context(), &desktoppb.SetLocalWorkerEnabledRequest{
			ExpectedUserId: "usr-1",
			ResetEpoch:     status.GetStatus().GetResetEpoch(),
			Enabled:        true,
		})
		require.NoError(t, err)
		seedVaultKeyForTest(t, broker, "key-v1:crash-lw")

		mu.Lock()
		crashed := lastWorker
		onDereg := lastCfg.OnDeregister
		mu.Unlock()
		require.NoError(t, onDereg())
		crashed.exitWith(errors.New("worker crashed"))

		require.Eventually(t, func() bool {
			k, _ := broker.Counts()
			return k == 0
		}, 5*time.Second, 15*time.Millisecond, "watchEntry exit/deregister must lock SSH credentials")
	})

	t.Run("Committed browser SIGN_IN wipes SSH credentials while STEP_UP and cancelled SIGN_IN preserve them", func(t *testing.T) {
		issued := testSessionTokenFor('c', 'd')
		var mode atomic.Int32 // 0 = sign-in, 1 = step-up
		hub := browserAuthHub(t, func(w http.ResponseWriter, _ *http.Request) {
			if mode.Load() == 0 {
				http.SetCookie(w, &http.Cookie{Name: testSessionCookieName, Value: issued, Path: "/"})
				_, _ = w.Write([]byte(`{"signed_in": true}`))
				return
			}
			_, _ = w.Write([]byte(`{"elevated": true}`))
		})
		proxy := mustNewProxy(t, hub.URL)
		app, events := newBrowserAuthApp(t, proxy, hub.URL)
		broker := newIsolatedTestBroker(t, app, newMemDesktopKeyring())

		// 1. Cancelled SIGN_IN must NOT wipe credentials.
		seedVaultKeyForTest(t, broker, "key-v1:keep-cancel")
		cancelID, _, err := app.StartBrowserAuth(desktoppb.BrowserAuthKind_BROWSER_AUTH_KIND_SIGN_IN)
		require.NoError(t, err)
		app.CancelBrowserAuth(cancelID)
		ev := requireBrowserAuthEvent(t, events)
		assert.False(t, ev.Ok)
		keys, _ := broker.Counts()
		assert.Equal(t, 1, keys, "cancelled browser SIGN_IN must not lock SSH credentials")

		// 2. Committed STEP_UP must NOT wipe credentials.
		mode.Store(1)
		seedSessionCookie(proxy, testSessionCookieName)
		_, stepUpURL, err := app.StartBrowserAuth(desktoppb.BrowserAuthKind_BROWSER_AUTH_KIND_STEP_UP)
		require.NoError(t, err)
		completeBrowserCallback(t, stepUpURL, "step-code")
		ev = requireBrowserAuthEvent(t, events)
		assert.True(t, ev.Ok, ev.Failure)
		keys, _ = broker.Counts()
		assert.Equal(t, 1, keys, "browser STEP_UP must not lock SSH credentials")

		// 3. Committed SIGN_IN MUST wipe credentials.
		mode.Store(0)
		_, signInURL, err := app.StartBrowserAuth(desktoppb.BrowserAuthKind_BROWSER_AUTH_KIND_SIGN_IN)
		require.NoError(t, err)
		completeBrowserCallback(t, signInURL, "signin-code")
		ev = requireBrowserAuthEvent(t, events)
		assert.True(t, ev.Ok, ev.Failure)
		keys, _ = broker.Counts()
		assert.Zero(t, keys, "committed browser SIGN_IN must lock SSH credentials")
	})
}

func TestSshAuthNeverLogsSecretsToWebview(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	_ = newIsolatedTestBroker(t, app, newMemDesktopKeyring())

	var (
		mu       sync.Mutex
		logLines []string
	)
	app.SetEventSink(func(ev *desktoppb.Event) {
		if sl := ev.GetSidecarLog(); sl != nil {
			mu.Lock()
			logLines = append(logLines, sl.GetMessage())
			mu.Unlock()
		}
	})
	prev := slog.Default()
	slog.SetDefault(slog.New(newWebviewHandler(prev.Handler(), app.EmitEvent)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	secretSentinel := "SUPER-SECRET-PASSPHRASE-998877"
	promptSentinel := "SENSITIVE-PROMPT-TEXT-443322"
	noticeSentinel := "SENSITIVE-REMOTE-NOTICE-112233"

	app.emitSshAuthPrompt(&desktoppb.SshAuthPromptEvent{
		PromptId:     "p-secret-test",
		PromptText:   promptSentinel,
		RemoteNotice: noticeSentinel,
	})
	_ = app.RespondSshAuthPrompt(&desktoppb.RespondSshAuthPromptRequest{
		PromptId: "p-secret-test",
		Secret:   secretSentinel,
	})

	mu.Lock()
	allLogs := strings.Join(logLines, "\n")
	mu.Unlock()
	assert.NotContains(t, allLogs, secretSentinel)
	assert.NotContains(t, allLogs, promptSentinel)
	assert.NotContains(t, allLogs, noticeSentinel)
}

func TestAppPeriodicSshVaultSweepEmitsStateChangedAndStopsOnShutdown(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	clk := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	clk.Set(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)).MustWait(ctx)

	stateEvents := make(chan *desktoppb.SshAuthDiagnostics, 8)
	app.SetEventSink(func(ev *desktoppb.Event) {
		if st := ev.GetSshAuthStateChanged(); st != nil {
			stateEvents <- st.GetDiagnostics()
		}
	})

	newTimerTrap := clk.Trap().NewTimer(sshauth.VaultSweepTimerTag)
	stopTimerTrap := clk.Trap().TimerStop(sshauth.VaultSweepTimerTag)
	defer newTimerTrap.Close()
	defer stopTimerTrap.Close()

	initial := sshauth.DefaultSettings()
	initial.IdleTimeout = desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M
	broker := sshauth.NewBroker(sshauth.BrokerOptions{
		Settings:         &initial,
		Clock:            clk,
		KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
		KeyringBackend:   newMemDesktopKeyring(),
		DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
			return "OpenSSH_9.8p1", true
		},
		OnPrompt:       app.emitSshAuthPrompt,
		OnPromptClosed: app.emitSshAuthPromptClosed,
		OnStateChanged: app.emitSshAuthStateChanged,
	})
	app.setSshAuthBroker(broker)
	newTimerTrap.MustWait(ctx).MustRelease(ctx)

	seedVaultKeyForTest(t, broker, "key-v1:sweep-app")
	select {
	case diag := <-stateEvents:
		assert.Equal(t, int32(1), diag.GetUnlockedKeyCount())
	case <-ctx.Done():
		t.Fatal("timed out waiting for initial SshAuthStateChanged event")
	}

	// Advancing mock clock 15m triggers App's background sweep, evicting the key
	// and emitting SshAuthStateChanged(0) without any manual RPC or lookup.
	for range 15 {
		waiter := clk.Advance(sshauth.DefaultVaultSweepInterval)
		newTimerTrap.MustWait(ctx).MustRelease(ctx)
		waiter.MustWait(ctx)
	}
	select {
	case diag := <-stateEvents:
		assert.Zero(t, diag.GetUnlockedKeyCount())
		assert.Zero(t, diag.GetSessionPasswordCount())
	case <-ctx.Done():
		t.Fatal("timed out waiting for periodic sweep SshAuthStateChanged(0) event")
	}

	// Shutdown must cancel and join the sweep timer goroutine cleanly.
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- app.Shutdown() }()
	stopTimerTrap.MustWait(ctx).MustRelease(ctx)
	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for App.Shutdown to stop SSH vault sweep")
	}
}
