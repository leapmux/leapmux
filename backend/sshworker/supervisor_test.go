package sshworker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/sshworker/sshtest"
)

// TestHelperSupervisorBridge is a real child-process helper invoked over
// sshtest.Server to simulate remote `leapmux _ssh-bridge` behavior across
// bridge, direct, stale-state, worker_deleted, and ephemeral teardown tests.
func TestHelperSupervisorBridge(t *testing.T) {
	scenario := os.Getenv("LEAPMUX_SUPERVISOR_HELPER_SCENARIO")
	if scenario == "" {
		return
	}

	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper read envelope: %v\n", err)
		os.Exit(1)
	}
	var env BootstrapEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		fmt.Fprintf(os.Stderr, "helper unmarshal envelope: %v\n", err)
		os.Exit(1)
	}

	stateDir := os.Getenv("LEAPMUX_SUPERVISOR_HELPER_STATE_DIR")
	countFile := filepath.Join(stateDir, "launch_count")
	var launchNum int
	if raw, err := os.ReadFile(countFile); err == nil {
		launchNum, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	launchNum++
	_ = os.WriteFile(countFile, []byte(strconv.Itoa(launchNum)), 0o600)

	// Record each launch's envelope for assertions.
	_ = os.WriteFile(filepath.Join(stateDir, fmt.Sprintf("env_%d.json", launchNum)), line, 0o600)

	if env.StopWorker {
		_ = os.WriteFile(filepath.Join(stateDir, "stopped"), []byte("1"), 0o600)
		out, _ := json.Marshal(BridgeSingleShotReply{OK: true, Stopped: true})
		_, _ = os.Stdout.Write(append(out, '\n'))
		os.Exit(0)
	}

	// Direct mode scenarios.
	if env.TransportMode == "direct" {
		if scenario == "direct_stale_retry" && !env.ResetStaleRegistration {
			out, _ := json.Marshal(BridgeSingleShotReply{
				OK:                    true,
				WorkerID:              "wrk-stale-direct",
				ReusedState:           true,
				UnusedRegistrationKey: true,
			})
			_, _ = os.Stdout.Write(append(out, '\n'))
			os.Exit(0)
		}
		out, _ := json.Marshal(BridgeSingleShotReply{
			OK:                    true,
			WorkerID:              "wrk-direct-fresh",
			ReusedState:           false,
			UnusedRegistrationKey: false,
		})
		_, _ = os.Stdout.Write(append(out, '\n'))
		os.Exit(0)
	}

	// Optional synchronization gate for single-flight testing.
	if gateFile := os.Getenv("LEAPMUX_SUPERVISOR_HELPER_GATE_FILE"); gateFile != "" {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(gateFile); err == nil {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// Bridge mode: emit banner + startup sentinel, then start mux.Session.
	metaBytes, _ := json.Marshal(BridgeStartupMeta{
		Protocol:     1,
		Version:      "0.4.0",
		HubKey:       env.HubKey,
		BridgeSocket: "/tmp/fake.sock",
	})
	_, _ = os.Stdout.WriteString("Welcome to test remote!\n" + MuxSentinel + string(metaBytes) + "\n")

	sess := mux.New(reader, os.Stdout, mux.Config{IsServer: true})

	emitControl := func(ev BridgeControlEvent) {
		b, _ := json.Marshal(ev)
		_ = sess.SendControl(b)
	}

	switch scenario {
	case "bridge_and_proxy_check":
		// Actually dial back through the local BridgeProxy over mux!
		h1Client := &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return sess.Open(ctx)
				},
			},
		}
		respAllowed, err := h1Client.Post("http://localhost"+leapmuxv1connect.WorkerConnectorServiceRegisterProcedure, "application/proto", nil)
		if err != nil || respAllowed.StatusCode != http.StatusOK {
			emitControl(BridgeControlEvent{Event: "error", ErrorCode: "registration_failed", Message: fmt.Sprintf("allowed route failed: %v", err)})
			_ = sess.Close()
			os.Exit(1)
		}
		_ = respAllowed.Body.Close()

		respBlocked, err := h1Client.Post("http://localhost/leapmux.v1.AuthService/SetInitialSoloPassword", "application/json", nil)
		if err != nil || respBlocked.StatusCode != http.StatusForbidden {
			emitControl(BridgeControlEvent{Event: "error", ErrorCode: "registration_failed", Message: "AuthService route was NOT blocked!"})
			_ = sess.Close()
			os.Exit(1)
		}
		_ = respBlocked.Body.Close()

		emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-bridge-1", ReusedState: false, UnusedRegistrationKey: false})
		emitControl(BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-bridge-1"})
		<-sess.Done()

	case "bridge_stale_retry":
		if !env.ResetStaleRegistration {
			// Emit stale reused worker ID and wait for Supervisor to close us.
			// Write exit marker right before exiting so #2 can assert #1 exited first!
			emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-stale-bridge", ReusedState: true, UnusedRegistrationKey: true})
			<-sess.Done()
			time.Sleep(80 * time.Millisecond)
			_ = os.WriteFile(filepath.Join(stateDir, "first_exited"), []byte("1"), 0o600)
			os.Exit(0)
		}
		// Record whether first_exited was already present when #2 started!
		_, firstDone := os.Stat(filepath.Join(stateDir, "first_exited"))
		if firstDone == nil {
			_ = os.WriteFile(filepath.Join(stateDir, "second_saw_first_exited"), []byte("1"), 0o600)
		}
		emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-bridge-fresh", ReusedState: false, UnusedRegistrationKey: false})
		emitControl(BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-bridge-fresh"})
		<-sess.Done()

	case "bridge_worker_deleted":
		emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-to-delete", ReusedState: true, UnusedRegistrationKey: true})
		emitControl(BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-to-delete"})
		deleteGate := filepath.Join(stateDir, "trigger_worker_deleted")
		for {
			if _, err := os.Stat(deleteGate); err == nil {
				break
			}
			select {
			case <-sess.Done():
				os.Exit(0)
			case <-time.After(10 * time.Millisecond):
			}
		}
		emitControl(BridgeControlEvent{Event: "worker_exited", Reason: "worker_deleted", Message: "deleted by hub"})
		<-sess.Done()

	case "bridge_drop_then_reconnect":
		emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-reconn", ReusedState: launchNum > 1, UnusedRegistrationKey: launchNum > 1})
		emitControl(BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-reconn"})
		if launchNum == 1 {
			// Wait for test trigger file to simulate an unexpected SSH drop.
			dropFile := filepath.Join(stateDir, "drop_1")
			for {
				if _, err := os.Stat(dropFile); err == nil {
					_ = sess.Close()
					os.Exit(0)
				}
				select {
				case <-sess.Done():
					os.Exit(0)
				case <-time.After(15 * time.Millisecond):
				}
			}
		}
		if launchNum == 2 {
			dropFile := filepath.Join(stateDir, "drop_2")
			for {
				if _, err := os.Stat(dropFile); err == nil {
					_ = sess.Close()
					os.Exit(0)
				}
				select {
				case <-sess.Done():
					os.Exit(0)
				case <-time.After(15 * time.Millisecond):
				}
			}
		}
		<-sess.Done()

	case "ephemeral_graceful":
		emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-ephem", ReusedState: false, UnusedRegistrationKey: false})
		emitControl(BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-ephem"})
		<-sess.Done()
		// Simulate remote lifecycle.Stop + ephemeral dir deletion after stdin EOF.
		time.Sleep(150 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(stateDir, "ephemeral_cleaned"), []byte(env.EphemeralRunID), 0o600)
		os.Exit(0)

	default:
		emitControl(BridgeControlEvent{Event: "registered", WorkerID: "wrk-ok", ReusedState: false, UnusedRegistrationKey: false})
		emitControl(BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-ok"})
		<-sess.Done()
	}
	os.Exit(0)
}

type fakeRegCallbacks struct {
	mu               sync.Mutex
	mintCount        int
	revokedKeys      []string
	existingWorkers  map[string]bool
	persistedWorkers map[string]string
	onlineWorkers    map[string]bool
	waitOnlineCalled atomic.Int32
}

func newFakeRegCallbacks() *fakeRegCallbacks {
	return &fakeRegCallbacks{
		existingWorkers:  make(map[string]bool),
		persistedWorkers: make(map[string]string),
		onlineWorkers:    make(map[string]bool),
	}
}

func (f *fakeRegCallbacks) MintRegistrationKey(_ context.Context, _, _ string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mintCount++
	id := fmt.Sprintf("key-%d", f.mintCount)
	return id, "lmx_reg_secret_" + id, nil
}

func (f *fakeRegCallbacks) RevokeRegistrationKey(_ context.Context, _, keyID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokedKeys = append(f.revokedKeys, keyID)
	return nil
}

func (f *fakeRegCallbacks) CheckWorkerExists(_ context.Context, _, _, workerID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.existingWorkers[workerID], nil
}

func (f *fakeRegCallbacks) SetWorkerID(_ context.Context, _, sshHostID, workerID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.persistedWorkers[sshHostID] = workerID
	return nil
}

func (f *fakeRegCallbacks) WaitWorkerOnline(_ context.Context, _, _ string) error {
	f.waitOnlineCalled.Add(1)
	return nil
}

func setupSupervisorHarness(t *testing.T, scenario string, extraEnv map[string]string) (
	srv *sshtest.Server,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	stateDir string,
	endpoint *hubtransport.Endpoint,
) {
	t.Helper()
	stateDir = t.TempDir()
	remoteHome := t.TempDir()

	// Create a fake leapmux binary on remote PATH so EnsureRemoteBinary
	// takes Step 2 immediately without downloading or uploading real binaries.
	fakeBinDir := filepath.Join(remoteHome, "bin")
	require.NoError(t, os.MkdirAll(fakeBinDir, 0o700))
	fakeBin := filepath.Join(fakeBinDir, "leapmux")
	exe, err := os.Executable()
	require.NoError(t, err)
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo '0.4.0'; exit 0; fi\nexec %s -test.run=^TestHelperSupervisorBridge$\n", shellquote.ForOS("linux").Arg(exe))
	testutil.WriteExecutable(t, fakeBin, script)

	envMap := map[string]string{
		"PATH":                                fakeBinDir + ":" + os.Getenv("PATH"),
		"LEAPMUX_SUPERVISOR_HELPER_SCENARIO":  scenario,
		"LEAPMUX_SUPERVISOR_HELPER_STATE_DIR": stateDir,
	}
	for k, v := range extraEnv {
		envMap[k] = v
	}

	srv, err = sshtest.New(sshtest.Options{
		RemoteHome: remoteHome,
		ExtraEnv:   envMap,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, knownHosts, err := srv.WriteSSHConfig(cfgDir, "testbox")
	require.NoError(t, err)
	ctrlDir, err := os.MkdirTemp("/tmp", "lmx-sup-")
	require.NoError(t, err)
	require.NoError(t, os.Chmod(ctrlDir, 0o700))
	t.Cleanup(func() { _ = os.RemoveAll(ctrlDir) })

	runner = &Runner{
		SSHConfigPath:  sshCfgPath,
		KnownHostsPath: knownHosts,
		ControlDir:     ctrlDir,
	}
	cfg = &leapmuxv1.SshHostConfig{
		Target:       "testbox",
		DisplayName:  "Test Box",
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING,
	}

	fakeHub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hub-ok"))
	}))
	endpoint, err = hubtransport.New(fakeHub.URL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	return srv, runner, cfg, stateDir, endpoint
}

func TestSupervisorHostKeyTestAndRotation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:   runner,
		Endpoint: endpoint,
		Version:  "0.4.0",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	// 1. Unknown host key returns HOST_KEY_UNKNOWN with fingerprint.
	res, err := sup.Test(context.Background(), cfg, false, "")
	require.NoError(t, err)
	assert.False(t, res.Reachable)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, res.ErrorCode)
	assert.Equal(t, srv.HostKeyFingerprint(), res.HostKeyFingerprint)
	assert.NotEmpty(t, res.HostKeyType)

	// 2. Mismatched expected fingerprint is rejected with HOST_KEY_CHANGED (TOCTOU protection).
	resBad, err := sup.Test(context.Background(), cfg, true, "SHA256:wrongfingerprint")
	require.NoError(t, err)
	assert.False(t, resBad.Reachable)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, resBad.ErrorCode)

	// 3. Matching expected fingerprint trusts and probes successfully.
	resOK, err := sup.Test(context.Background(), cfg, true, srv.HostKeyFingerprint())
	require.NoError(t, err)
	assert.True(t, resOK.Reachable, "err: %s", resOK.ErrorMessage)
	assert.Equal(t, runtime.GOOS, resOK.RemoteOs)
	assert.NotEmpty(t, resOK.RemoteHostname)
	assert.Equal(t, "0.4.0", resOK.ExistingWorkerVersion)

	// 4. Host key rotation refuses BOTH Test(trust=true) and Connect(trust=true) with HOST_KEY_CHANGED.
	newFP, err := srv.RotateHostKey()
	require.NoError(t, err)
	resRot, err := sup.Test(context.Background(), cfg, true, newFP)
	require.NoError(t, err)
	assert.False(t, resRot.Reachable)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, resRot.ErrorCode)
	assert.Equal(t, newFP, resRot.HostKeyFingerprint)

	_, connErr := sup.Connect(context.Background(), HostSpec{
		ID:          "host-rot",
		OwnerUserID: "usr-1",
		Config:      cfg,
	}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: newFP})
	require.Error(t, connErr)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(connErr))
}

func TestSupervisorBridgeAndProxyFilter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_and_proxy_check", nil)
	cb := newFakeRegCallbacks()

	var (
		stagesMu sync.Mutex
		stages   []leapmuxv1.SshHostStage
	)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:    runner,
		Endpoint:  endpoint,
		Version:   "0.4.0",
		Callbacks: cb,
		OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
			stagesMu.Lock()
			stages = append(stages, st.Stage)
			stagesMu.Unlock()
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	spec := HostSpec{ID: "host-1", OwnerUserID: "usr-1", Config: cfg}
	res, err := sup.Connect(context.Background(), spec, ConnectOptions{
		TrustHostKey:               true,
		ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
		WaitOnline:                 true,
	})
	require.NoError(t, err)
	assert.Equal(t, "wrk-bridge-1", res.WorkerID)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.State)
	assert.Equal(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY, res.Status.Stage)
	assert.Equal(t, "wrk-bridge-1", cb.persistedWorkers["host-1"])
	assert.Empty(t, cb.revokedKeys, "consumed registration key must not be revoked")
	assert.Equal(t, int32(1), cb.waitOnlineCalled.Load())

	stagesMu.Lock()
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CHECKING_BINARY)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY)
	stagesMu.Unlock()

	// Disconnect with stopRemoteWorker=true invokes _ssh-bridge with stop_worker=true.
	require.NoError(t, sup.Disconnect(context.Background(), "host-1", true))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, sup.Status("host-1").State)
	_, err = os.Stat(filepath.Join(stateDir, "stopped"))
	assert.NoError(t, err, "stop_worker=true must reach remote _ssh-bridge")
}

func TestSupervisorStaleStateRetryBridgeAndDirect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("bridge mode verifies reused_state even when spec.WorkerID is empty, waits for bridge #1 exit, and retries with same key", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_stale_retry", nil)
		cb := newFakeRegCallbacks()
		// wrk-stale-bridge is NOT in cb.existingWorkers -> CheckWorkerExists returns false!

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-stale-bridge",
			OwnerUserID: "usr-1",
			Config:      cfg,
			WorkerID:    "", // empty on purpose!
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		assert.Equal(t, "wrk-bridge-fresh", res.WorkerID)
		assert.Equal(t, "wrk-bridge-fresh", cb.persistedWorkers["host-stale-bridge"])
		assert.Equal(t, 1, cb.mintCount, "must reuse the same still-valid registration key on retry")
		assert.Empty(t, cb.revokedKeys, "key was consumed by retry #2 and must not have been revoked on #1")

		// Verify bridge #1 exited completely BEFORE bridge #2 started!
		_, err = os.Stat(filepath.Join(stateDir, "second_saw_first_exited"))
		assert.NoError(t, err, "_ssh-bridge #1 must exit cleanly before _ssh-bridge #2 starts")

		// Verify launch #2 had reset_stale_registration=true and the same RegistrationKey as #1.
		raw1, err := os.ReadFile(filepath.Join(stateDir, "env_1.json"))
		require.NoError(t, err)
		raw2, err := os.ReadFile(filepath.Join(stateDir, "env_2.json"))
		require.NoError(t, err)
		var env1, env2 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw1, &env1))
		require.NoError(t, json.Unmarshal(raw2, &env2))
		assert.False(t, env1.ResetStaleRegistration)
		assert.True(t, env2.ResetStaleRegistration)
		assert.Equal(t, env1.RegistrationKey, env2.RegistrationKey)
	})

	t.Run("direct mode applies the identical stale-state check and single retry", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "direct_stale_retry", nil)
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Connect(context.Background(), HostSpec{
			ID:           "host-stale-direct",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		assert.Equal(t, "wrk-direct-fresh", res.WorkerID)
		assert.Equal(t, 1, cb.mintCount)
		assert.Empty(t, cb.revokedKeys)

		raw2, err := os.ReadFile(filepath.Join(stateDir, "env_2.json"))
		require.NoError(t, err)
		var env2 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw2, &env2))
		assert.True(t, env2.ResetStaleRegistration)
		assert.Equal(t, "direct", env2.TransportMode)
	})

	t.Run("passes reset_stale_registration up front when recorded spec.WorkerID no longer exists", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_stale_retry", nil)
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-upfront-reset",
			OwnerUserID: "usr-1",
			Config:      cfg,
			WorkerID:    "wrk-already-gone",
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		assert.Equal(t, "wrk-bridge-fresh", res.WorkerID)

		raw1, err := os.ReadFile(filepath.Join(stateDir, "env_1.json"))
		require.NoError(t, err)
		var env1 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw1, &env1))
		assert.True(t, env1.ResetStaleRegistration, "launch #1 must pass reset_stale_registration up front")
	})
}

func TestSupervisorSingleFlightAndWorkerDeleted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("concurrent Connect calls share one single-flight attempt", func(t *testing.T) {
		gateFile := filepath.Join(t.TempDir(), "release-gate")
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "default", map[string]string{"LEAPMUX_SUPERVISOR_HELPER_GATE_FILE": gateFile})
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-sf", OwnerUserID: "usr-1", Config: cfg}
		const callers = 3
		results := make([]ConnectResult, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				results[idx], errs[idx] = sup.Connect(context.Background(), spec, ConnectOptions{
					TrustHostKey:               true,
					ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
				})
			}(i)
		}

		// Wait briefly until launch_count == 1 (first attempt reached the gate),
		// then release the gate.
		require.Eventually(t, func() bool {
			raw, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
			return err == nil && strings.TrimSpace(string(raw)) == "1"
		}, 10*time.Second, 20*time.Millisecond)
		require.NoError(t, os.WriteFile(gateFile, []byte("go"), 0o600))

		wg.Wait()
		for i := range callers {
			require.NoError(t, errs[i])
			assert.Equal(t, "wrk-ok", results[i].WorkerID)
		}
		assert.Equal(t, 1, cb.mintCount, "single-flight must mint exactly one registration key")
		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "1", strings.TrimSpace(string(rawCount)), "single-flight must launch exactly one _ssh-bridge")
	})

	t.Run("worker_exited with worker_deleted surfaces cleanly and revokes unused key without reconnecting", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_worker_deleted", nil)
		cb := newFakeRegCallbacks()
		cb.existingWorkers["wrk-to-delete"] = true

		deletedCh := make(chan *leapmuxv1.SshHostStatus, 1)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				if st.Stage == leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED {
					select {
					case deletedCh <- st:
					default:
					}
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		_, err = sup.Connect(context.Background(), HostSpec{
			ID:          "host-del",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "trigger_worker_deleted"), []byte("1"), 0o600))

		select {
		case st := <-deletedCh:
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, st.State)
			assert.Contains(t, st.ErrorMessage, "deleted")
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for worker_deleted status")
		}
		assert.Equal(t, []string{"key-1"}, cb.revokedKeys, "unused registration key must be revoked on reused_state")
	})
}

func TestSupervisorReconnectBackoffBeginDrainAndEphemeralShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("unexpected drop auto-reconnects via quartz.Clock and BeginDrain halts reconnects while keeping active bridges alive", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_drop_then_reconnect", nil)
		cb := newFakeRegCallbacks()
		cb.existingWorkers["wrk-reconn"] = true

		clk := testutil.NewQuartzMock(t)
		reconnTrap := clk.Trap().NewTimer(ReconnectBackoffTimerTag)
		defer reconnTrap.Close()

		ctx := testutil.DeadlineContext(t)

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:      runner,
			Endpoint:    endpoint,
			Version:     "0.4.0",
			Callbacks:   cb,
			Clock:       clk,
			RandFloat64: func() float64 { return 0.5 }, // zero jitter: exact 1s, 2s, ...
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// Connect host A (will drop & reconnect) and host B (stays up across BeginDrain).
		_, err = sup.Connect(ctx, HostSpec{ID: "host-a", OwnerUserID: "usr-1", Config: cfg}, ConnectOptions{
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
		})
		require.NoError(t, err)

		// Trigger unexpected drop #1 on host A.
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_1"), []byte("1"), 0o600))

		// Wait deterministically for the reconnect backoff timer!
		timerDur := testutil.WaitForTimer(t, ctx, reconnTrap)
		assert.Equal(t, DefaultReconnectInitialDelay, timerDur)

		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING, sup.Status("host-a").State)
		assert.Equal(t, int32(1), sup.Status("host-a").ReconnectAttempt)

		// Advance clock to fire reconnect #1 and wait for CONNECTED again!
		clk.Advance(DefaultReconnectInitialDelay).MustWait(ctx)
		require.Eventually(t, func() bool {
			return sup.Status("host-a").State == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED &&
				sup.Status("host-a").ReconnectAttempt == 0
		}, 10*time.Second, 20*time.Millisecond)

		// Trigger drop #2 -> wait for backoff timer -> call BeginDrain().
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_2"), []byte("1"), 0o600))
		_ = testutil.WaitForTimer(t, ctx, reconnTrap)

		sup.BeginDrain()

		// New Connect after BeginDrain must fail with ErrSupervisorDraining.
		_, drainErr := sup.Connect(ctx, HostSpec{ID: "host-new", OwnerUserID: "usr-1", Config: cfg}, ConnectOptions{})
		assert.ErrorIs(t, drainErr, ErrSupervisorDraining)

		// DisconnectByOwner tears down remaining hosts cleanly.
		sup.DisconnectByOwner("usr-1")
		require.NoError(t, sup.Shutdown(context.Background()))
	})

	t.Run("ephemeral Shutdown closes stdin gracefully and waits under a detached timeout even when caller ctx is canceled", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "ephemeral_graceful", nil)
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:               runner,
			Endpoint:             endpoint,
			Version:              "0.4.0",
			Callbacks:            cb,
			EphemeralStopTimeout: 5 * time.Second,
		})
		require.NoError(t, err)

		_, err = sup.Connect(context.Background(), HostSpec{
			ID:             "host-ephem",
			OwnerUserID:    "usr-1",
			Config:         cfg,
			EphemeralRunID: "ephem-run-42",
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)

		// Pass an ALREADY-CANCELED context to Shutdown: Supervisor must still
		// give the ephemeral `_ssh-bridge` time to stop and clean up!
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		require.NoError(t, sup.Shutdown(canceledCtx))

		raw, err := os.ReadFile(filepath.Join(stateDir, "ephemeral_cleaned"))
		require.NoError(t, err, "ephemeral _ssh-bridge must finish cleanup before Shutdown escalates to SIGKILL")
		assert.Equal(t, "ephem-run-42", string(raw))
	})

	t.Run("joining single-flight Connect with WaitOnline waits even when leader skipped WaitOnline", func(t *testing.T) {
		gateFile := filepath.Join(t.TempDir(), "release_gate")
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "ok", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_GATE_FILE": gateFile,
		})
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-join-wait", OwnerUserID: "usr-1", Config: cfg}
		// Leader starts async connect without WaitOnline.
		_, err = sup.Connect(context.Background(), spec, ConnectOptions{
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
			Async:                      true,
			WaitOnline:                 false,
		})
		require.NoError(t, err)

		// Joiner requests WaitOnline=true while leader is still connecting.
		joinDone := make(chan error, 1)
		go func() {
			_, joinErr := sup.Connect(context.Background(), spec, ConnectOptions{
				WaitOnline: true,
			})
			joinDone <- joinErr
		}()

		require.NoError(t, os.WriteFile(gateFile, []byte("go"), 0o600))
		require.NoError(t, <-joinDone)
		assert.GreaterOrEqual(t, cb.waitOnlineCalled.Load(), int32(1), "joining caller with WaitOnline=true must wait for Worker readiness")
	})

	t.Run("rotated host key on ssh config alias populates resolved known_hosts entry in Test and Connect status", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "ok", nil)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: newFakeRegCallbacks(),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// Trust the initial host key under the "devbox" SSH config alias.
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		// Rotate the server key so OpenSSH reports HOST_KEY_CHANGED.
		_, err = srv.RotateHostKey()
		require.NoError(t, err)

		wantEntry := fmt.Sprintf("[%s]:%d", srv.Host(), srv.Port())
		testRes, err := sup.Test(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.False(t, testRes.GetReachable())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, testRes.GetErrorCode())
		assert.Equal(t, wantEntry, testRes.GetHostKeyKnownHostsEntry())

		connRes, connErr := sup.Connect(context.Background(), HostSpec{
			ID:          "host-rotated-alias",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{})
		require.Error(t, connErr)
		assert.Equal(t, wantEntry, connRes.Status.GetHostKeyKnownHostsEntry())
	})

	t.Run("CheckOrTrustHostKey verifies and pins keys without running remote shell commands", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "remote-shell-ran")
		trapShell := filepath.Join(t.TempDir(), "trap-shell.sh")
		testutil.WriteExecutable(t, trapShell, fmt.Sprintf("#!/bin/sh\necho ran > %s\nexit 1\n", shellquote.POSIX.Arg(marker)))

		srv, err := sshtest.New(sshtest.Options{ShellPath: trapShell})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		cfgDir := t.TempDir()
		sshCfgPath, _, knownHosts, err := srv.WriteSSHConfig(cfgDir, "trustbox")
		require.NoError(t, err)
		runner := &Runner{
			SSHConfigPath:  sshCfgPath,
			KnownHostsPath: knownHosts,
		}
		cfg := &leapmuxv1.SshHostConfig{Target: "trustbox"}
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Version:   "0.4.0",
			Callbacks: newFakeRegCallbacks(),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		wantEntry := fmt.Sprintf("[%s]:%d", srv.Host(), srv.Port())
		wantFP := srv.HostKeyFingerprint()

		// 1. Unknown key inspection returns UNKNOWN with key metadata and zero remote exec calls.
		inspected, err := sup.CheckOrTrustHostKey(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN, inspected.GetState())
		assert.Equal(t, wantFP, inspected.GetHostKeyFingerprint())
		assert.NotEmpty(t, inspected.GetHostKeyType())
		assert.Equal(t, wantEntry, inspected.GetHostKeyKnownHostsEntry())

		// 2. Trust with mismatched fingerprint refuses with CHANGED.
		mismatch, err := sup.CheckOrTrustHostKey(context.Background(), cfg, true, "SHA256:wrong")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, mismatch.GetState())
		assert.Equal(t, wantFP, mismatch.GetHostKeyFingerprint())
		assert.Equal(t, wantEntry, mismatch.GetHostKeyKnownHostsEntry())

		// 3. Trust with exact fingerprint pins the key and reports newly_trusted=true.
		pinned, err := sup.CheckOrTrustHostKey(context.Background(), cfg, true, wantFP)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, pinned.GetState())
		assert.True(t, pinned.GetNewlyTrusted())
		assert.Equal(t, wantFP, pinned.GetHostKeyFingerprint())
		assert.NotEmpty(t, pinned.GetHostKeyType())
		assert.Equal(t, wantEntry, pinned.GetHostKeyKnownHostsEntry())

		// 4. Subsequent inspection returns TRUSTED with full key metadata and newly_trusted=false.
		already, err := sup.CheckOrTrustHostKey(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, already.GetState())
		assert.False(t, already.GetNewlyTrusted())
		assert.Equal(t, wantFP, already.GetHostKeyFingerprint())
		assert.NotEmpty(t, already.GetHostKeyType())
		assert.Equal(t, wantEntry, already.GetHostKeyKnownHostsEntry())

		// 5. After server key rotation, both inspect and trust refuse with CHANGED.
		newFP, err := srv.RotateHostKey()
		require.NoError(t, err)
		rotated, err := sup.CheckOrTrustHostKey(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, rotated.GetState())
		assert.Equal(t, newFP, rotated.GetHostKeyFingerprint())
		assert.Equal(t, wantEntry, rotated.GetHostKeyKnownHostsEntry())

		rotatedTrust, err := sup.CheckOrTrustHostKey(context.Background(), cfg, true, newFP)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, rotatedTrust.GetState())
		assert.Equal(t, wantEntry, rotatedTrust.GetHostKeyKnownHostsEntry())

		_, statErr := os.Stat(marker)
		assert.True(t, os.IsNotExist(statErr), "CheckOrTrustHostKey must never execute remote shell commands")
	})
}
