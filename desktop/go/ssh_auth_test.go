package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshauth"
	tunnelpkg "github.com/leapmux/leapmux/tunnel"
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
			NotifyOsSessionLocked: &desktoppb.NotifyOsSessionLockedRequest{},
		},
	})
	require.Empty(t, notifyResp.GetError())
	assert.True(t, notifyResp.GetBoolValue().GetValue())
	_, pwds := broker.Counts()
	assert.Zero(t, pwds, "NotifyOsSessionLocked must wipe vault when LockOnSleepOrScreenLock is enabled")

	// 7. emitSshAuthPromptClosed forwards typed close reason on the event sink.
	closedCh := make(chan *desktoppb.SshAuthPromptClosedEvent, 1)
	app.SetEventSink(func(ev *desktoppb.Event) {
		if closed := ev.GetSshAuthPromptClosed(); closed != nil {
			closedCh <- closed
		}
	})
	defer app.SetEventSink(nil)
	app.emitSshAuthPromptClosed("prompt-closed-1", desktoppb.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED)
	closedEv := <-closedCh
	assert.Equal(t, "prompt-closed-1", closedEv.GetPromptId())
	assert.Equal(t, desktoppb.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED, closedEv.GetReason())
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
	// Wrapping slog.Default().Handler() directly under go test causes a
	// log.Default().mu self-deadlock after slog.SetDefault(prev) restores the
	// stdlib defaultHandler while log.Default() still points at handlerWriter.
	prev := slog.Default()
	prevLogOut := log.Default().Writer()
	slog.SetDefault(slog.New(newWebviewHandler(slog.NewTextHandler(io.Discard, nil), app.EmitEvent)))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		log.SetOutput(prevLogOut)
	})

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

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	primed := broker.Diagnostics(ctx, nil, false)
	require.True(t, primed.GetSshAvailable())
	require.Equal(t, "OpenSSH_9.8p1", primed.GetSshVersion())

	seedVaultKeyForTest(t, broker, "key-v1:sweep-app")
	select {
	case diag := <-stateEvents:
		assert.Equal(t, int32(1), diag.GetUnlockedKeyCount())
		assert.True(t, diag.GetSshAvailable())
		assert.Equal(t, "OpenSSH_9.8p1", diag.GetSshVersion())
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
		assert.True(t, diag.GetSshAvailable())
		assert.Equal(t, "OpenSSH_9.8p1", diag.GetSshVersion())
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

func TestResetLocalWorkerLocksSshCredentialsBeforeUnblockingWaiters(t *testing.T) {
	setTestHome(t)
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		defer func() { require.NoError(t, app.Shutdown()) }()
		broker := newIsolatedTestBroker(t, app, newMemDesktopKeyring())
		seedVaultKeyForTest(t, broker, "key-v1:sweep1")

		status, err := app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr-1"})
		require.NoError(t, err)
		oldEpoch := status.GetStatus().GetResetEpoch()

		lockEntered := make(chan struct{})
		lockRelease := make(chan struct{})
		var enterOnce, releaseOnce sync.Once
		releaseLock := func() { releaseOnce.Do(func() { close(lockRelease) }) }
		defer releaseLock()
		unregister := broker.RegisterParkedTestCanceller(nil, func() {
			enterOnce.Do(func() {
				close(lockEntered)
				<-lockRelease
			})
		})
		defer unregister()

		resetErr := make(chan error, 1)
		go func() {
			_, err := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{ResetEpoch: oldEpoch})
			resetErr <- err
		}()
		<-lockEntered

		replayObservedKeys := make(chan int, 1)
		go func() {
			_, err := app.ResetLocalWorker(&desktoppb.ResetLocalWorkerRequest{ResetEpoch: oldEpoch})
			assert.NoError(t, err)
			keys, _ := broker.Counts()
			replayObservedKeys <- keys
		}()

		successorObservedKeys := make(chan int, 1)
		go func() {
			_, _, release, err := app.localWorker.acquireEpochOp(
				context.Background(), context.Background(), context.Background(), oldEpoch+1,
			)
			if assert.NoError(t, err) {
				defer release()
			}
			keys, _ := broker.Counts()
			successorObservedKeys <- keys
		}()

		synctest.Wait()
		select {
		case keys := <-replayObservedKeys:
			t.Errorf("replayed ResetLocalWorker unblocked before SSH credentials were locked (observed %d unlocked keys)", keys)
		default:
		}
		select {
		case keys := <-successorObservedKeys:
			t.Errorf("successor acquireEpochOp unblocked before SSH credentials were locked (observed %d unlocked keys)", keys)
		default:
		}

		releaseLock()
		require.NoError(t, <-resetErr)
		if !t.Failed() {
			assert.Zero(t, <-replayObservedKeys)
			assert.Zero(t, <-successorObservedKeys)
		}
	})
}

func TestResetTunnelsLocksSshCredentialsBeforeUnblockingWaiters(t *testing.T) {
	setTestHome(t)
	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		defer func() { require.NoError(t, app.Shutdown()) }()
		broker := newIsolatedTestBroker(t, app, newMemDesktopKeyring())
		seedVaultKeyForTest(t, broker, "key-v1:sweep2")

		installTestConnection(app, mustNewProxy(t, "http://127.0.0.1:1"), nil, "http://127.0.0.1:1")
		oldEpoch, _, err := app.ListTunnels(testTunnelOwner)
		require.NoError(t, err)

		openSentinel := errors.New("sentinel open failure")
		openObservedKeys := make(chan int, 1)
		app.tunnels.pool.openCh = func(context.Context, string, string, *tunnelpkg.OpenChannelOptions) (*managedChannel, error) {
			keys, _ := broker.Counts()
			openObservedKeys <- keys
			return nil, openSentinel
		}

		lockEntered := make(chan struct{})
		lockRelease := make(chan struct{})
		var enterOnce, releaseOnce sync.Once
		releaseLock := func() { releaseOnce.Do(func() { close(lockRelease) }) }
		defer releaseLock()
		unregister := broker.RegisterParkedTestCanceller(nil, func() {
			enterOnce.Do(func() {
				close(lockEntered)
				<-lockRelease
			})
		})
		defer unregister()

		resetErr := make(chan error, 1)
		go func() {
			resetErr <- app.ResetTunnels(oldEpoch)
		}()
		<-lockEntered

		nextEpoch, _, err := app.ListTunnels(testTunnelOwner)
		require.NoError(t, err)
		require.NotEqual(t, oldEpoch, nextEpoch)

		replayObservedKeys := make(chan int, 1)
		go func() {
			assert.NoError(t, app.ResetTunnels(oldEpoch))
			keys, _ := broker.Counts()
			replayObservedKeys <- keys
		}()

		createErr := make(chan error, 1)
		go func() {
			cfg := withTestExpectation(TunnelConfig{
				WorkerID:   "wrk-1",
				Type:       tunnelTypePortForward,
				TargetAddr: "127.0.0.1",
				TargetPort: 8080,
				BindAddr:   "127.0.0.1",
				BindPort:   18080,
			})
			cfg.ChannelEpoch = nextEpoch
			_, err := app.CreateTunnel(context.Background(), cfg)
			createErr <- err
		}()

		synctest.Wait()
		select {
		case keys := <-replayObservedKeys:
			t.Errorf("replayed ResetTunnels unblocked before SSH credentials were locked (observed %d unlocked keys)", keys)
		default:
		}
		select {
		case keys := <-openObservedKeys:
			t.Errorf("waiting CreateTunnel proceeded before SSH credentials were locked (observed %d unlocked keys)", keys)
		default:
		}

		releaseLock()
		require.NoError(t, <-resetErr)
		if !t.Failed() {
			assert.Zero(t, <-replayObservedKeys)
			assert.Zero(t, <-openObservedKeys)
		}
		assert.ErrorIs(t, <-createErr, openSentinel)
	})
}

func TestUpdateSshAuthSettingsSerializesConfigAndBroker(t *testing.T) {
	setTestHome(t)
	// Warm the login-shell agent probe outside synctest so Diagnostics inside
	// the bubble never spawns an external subprocess.
	resolver := sshauth.NewUpstreamAgentResolver()
	_ = resolver.DiscoverDiagnostics(context.Background(), false)

	synctest.Test(t, func(t *testing.T) {
		app := NewApp("")
		defer func() { require.NoError(t, app.Shutdown()) }()
		initial := sshAuthSettingsFromConfig(app.GetConfig())
		broker := sshauth.NewBroker(sshauth.BrokerOptions{
			Settings:         &initial,
			KeyringIndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			KeyringBackend:   newMemDesktopKeyring(),
			AgentResolver:    resolver,
			DetectSSH: func(context.Context, *sshworker.Runner) (string, bool) {
				return "OpenSSH_9.8p1", true
			},
			OnPrompt:       app.emitSshAuthPrompt,
			OnPromptClosed: app.emitSshAuthPromptClosed,
			OnStateChanged: app.emitSshAuthStateChanged,
		})
		app.setSshAuthBroker(broker)

		firstSaved := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHookFired atomic.Bool
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
		defer release()
		app.afterSshAuthConfigSave = func() {
			if firstHookFired.CompareAndSwap(false, true) {
				close(firstSaved)
				<-releaseFirst
			}
		}

		firstDone := make(chan error, 1)
		go func() {
			_, err := app.UpdateSshAuthSettings(context.Background(), &desktoppb.UpdateSshAuthSettingsRequest{
				Settings: &desktoppb.SshAuthSettings{
					InteractiveAuthEnabled:  true,
					IdleTimeout:             desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M,
					MaxLifetime:             desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H,
					LockOnSleepOrScreenLock: true,
				},
			})
			firstDone <- err
		}()
		<-firstSaved

		secondDone := make(chan error, 1)
		go func() {
			_, err := app.UpdateSshAuthSettings(context.Background(), &desktoppb.UpdateSshAuthSettingsRequest{
				Settings: &desktoppb.SshAuthSettings{
					InteractiveAuthEnabled:  false,
					IdleTimeout:             desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H,
					MaxLifetime:             desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H,
					LockOnSleepOrScreenLock: false,
				},
			})
			secondDone <- err
		}()

		synctest.Wait()
		select {
		case err := <-secondDone:
			t.Fatalf("second UpdateSshAuthSettings completed while first held the update lock (err=%v)", err)
		default:
		}
		release()
		require.NoError(t, <-firstDone)
		require.NoError(t, <-secondDone)

		diskCfg, err := LoadConfig()
		require.NoError(t, err)
		assert.Equal(t, sshAuthSettingsFromConfig(diskCfg), broker.Settings(),
			"persisted desktop.json SSH auth settings must match in-memory vault settings")
	})
}

func TestEmitSshAuthStateChangedSkipsWithoutBroker(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	app.setSshAuthBroker(nil)

	emitted := false
	app.SetEventSink(func(ev *desktoppb.Event) {
		if ev.GetSshAuthStateChanged() != nil {
			emitted = true
		}
	})
	app.emitSshAuthStateChanged(1, 0)
	assert.False(t, emitted, "emitSshAuthStateChanged must emit nothing when broker is nil")
}

func TestEmbeddedWorkersGetNoBrokerWithoutOne(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	app.setSshAuthBroker(nil)

	// A nil *sshauth.Broker inside the interface would pass the Worker's
	// `authBroker != nil` check, and its first method call would panic.
	assert.True(t, app.localWorker.getSshAuthBroker() == nil, "the local Worker must receive a nil interface")
}

func TestEmbeddedWorkersGetTheCurrentBroker(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	broker := newIsolatedTestBroker(t, app, newMemDesktopKeyring())

	assert.Same(t, broker, app.localWorker.getSshAuthBroker())
}
