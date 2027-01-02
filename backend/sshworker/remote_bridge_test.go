//go:build darwin || linux

package sshworker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/testutil"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/lifecycle/lifecycletest"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// TestHelperRemoteBridgeWorker is a real subprocess helper spawned by
// TestRemoteBridgeLifecycle to exercise real detached lifecycle.StartRuntime,
// Observe, Reconnect, and Stop behavior under distinct OS PIDs.
func TestHelperRemoteBridgeWorker(t *testing.T) {
	dataDir := os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_DIR")
	if dataDir == "" {
		return
	}
	if gatePath := os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_GATE_FILE"); gatePath != "" {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if raw, readErr := os.ReadFile(gatePath); readErr == nil {
				if strings.TrimSpace(string(raw)) == "abort" {
					if exitedPath := os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_EXIT_FILE"); exitedPath != "" {
						_ = atomicfile.WriteFile(exitedPath, []byte("aborted"), 0o600)
					}
					os.Exit(0)
				}
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if path := os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_EPHEMERAL_FILE"); path != "" {
		if err := atomicfile.WriteFile(path, []byte(os.Getenv(EphemeralSetupEnv)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if path := os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_SSH_MANAGED_FILE"); path != "" {
		if err := atomicfile.WriteFile(path, []byte(os.Getenv(SshManagedEnv)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rt, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{
		Mode:      lifecycle.RoleWorker,
		DataDir:   dataDir,
		Execution: lifecycle.ExecutionForeground,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper StartRuntime failed: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = rt.Finish(nil) }()

	if os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_REVIEWED_STOP") == "1" {
		state, err := (&workerconfig.Config{DataDir: dataDir}).UsableRegistration()
		require.NoError(t, err)
		rt.SetRegistration(lifecycle.RegistrationStatus{State: lifecycle.RegistrationRegistered, WorkerID: &state.WorkerID, HubURL: &state.HubURL})
		rt.SetWorkerLifecycle(func(_ context.Context, request lifecycle.WorkerLifecycleRequest) (lifecycle.WorkerLifecycleResponse, error) {
			if request.Action != "stop" {
				return lifecycle.WorkerLifecycleResponse{}, lifecycle.ErrReviewRefused
			}
			exe, err := os.Executable()
			return lifecycle.WorkerLifecycleResponse{Accepted: true, AttemptID: request.AttemptID, OperationID: strings.Repeat("7", 32), Executable: exe}, err
		})
		rt.SetReadiness(lifecycle.ReadinessReady)
		<-rt.StopSignal()
		require.NoError(t, rt.Finish(nil))
		released := os.NewFile(4, "runtime released")
		_, err = released.Write([]byte{1})
		require.NoError(t, err)
		require.NoError(t, released.Close())
		exit := os.NewFile(3, "allow process exit")
		_, err = io.Copy(io.Discard, exit)
		require.NoError(t, err)
		require.NoError(t, exit.Close())
		os.Exit(0)
	}

	// Optional marker file written whenever ReconnectSignal fires.
	reconnectLog := os.Getenv("LEAPMUX_TEST_BRIDGE_HELPER_RECONNECT_FILE")
	go func() {
		for range rt.ReconnectSignal() {
			if reconnectLog != "" {
				f, openErr := os.OpenFile(reconnectLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
				if openErr == nil {
					_, _ = f.WriteString("reconnect\n")
					_ = f.Close()
				}
			}
		}
	}()

	<-rt.StopSignal()
	_ = rt.Finish(nil)
	os.Exit(0)
}

func helperWorkerCommand(t *testing.T, extraEnv ...string) func(dataDir, workerName, encryptionMode, configPath string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	assert.NoError(t, err)
	return func(dataDir, _, _, _ string) *exec.Cmd {
		cmd := exec.Command(exe, "-test.run=^TestHelperRemoteBridgeWorker$")
		env := append(os.Environ(), "LEAPMUX_TEST_BRIDGE_HELPER_DIR="+dataDir)
		env = append(env, extraEnv...)
		cmd.Env = env
		return cmd
	}
}

func TestDetachedWorkerGetsItsOwnRegistrationLifetime(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	for _, tc := range []struct {
		name            string
		ephemeral       bool
		inherited, want string
	}{
		{name: "persistent", inherited: "1", want: "0"},
		{name: "ephemeral", ephemeral: true, inherited: "0", want: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EphemeralSetupEnv, tc.inherited)
			t.Setenv(SshManagedEnv, "")
			dir := t.TempDir()
			record := filepath.Join(dir, "ephemeral")
			managedRecord := filepath.Join(dir, "ssh-managed")
			options := RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(
					t,
					"LEAPMUX_TEST_BRIDGE_HELPER_EPHEMERAL_FILE="+record,
					"LEAPMUX_TEST_BRIDGE_HELPER_SSH_MANAGED_FILE="+managedRecord,
				),
				StartupObserveTimeout: 10 * time.Second,
			}
			paths, err := lifecycle.PathsFor(dir)
			require.NoError(t, err)
			require.NoError(t, wakeOrSpawnDetachedWorker(t.Context(), BootstrapEnvelope{Ephemeral: tc.ephemeral}, dir, paths, options))
			t.Cleanup(func() {
				_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dir)
			})
			actual, err := os.ReadFile(record)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(actual))
			managedActual, err := os.ReadFile(managedRecord)
			require.NoError(t, err)
			assert.Equal(t, "1", string(managedActual))
		})
	}
}

func TestWorkerDataDirsFindsEachDirectoryThatRemoteDataDirPathSelects(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	persistent, ephemeral, err := WorkerDataDirs(base)
	require.NoError(t, err, "a machine without SSH Workers is no error")
	assert.Empty(t, persistent)
	assert.Empty(t, ephemeral)

	hubDir, err := RemoteDataDirPath(BootstrapEnvelope{RemoteDataDir: base, HubKey: "0123456789abcdef"})
	require.NoError(t, err)
	runDir, err := RemoteDataDirPath(BootstrapEnvelope{RemoteDataDir: base, Ephemeral: true, EphemeralRunID: "run1"})
	require.NoError(t, err)
	for _, dir := range []string{hubDir, runDir} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(hubDir), "notes"), nil, 0o600))
	persistent, ephemeral, err = WorkerDataDirs(base)
	require.NoError(t, err)
	assert.Equal(t, []string{hubDir}, persistent)
	assert.Equal(t, []string{runDir}, ephemeral)
}

func TestWorkerDataDirsReportsADirectoryThatItCannotRead(t *testing.T) {
	t.Parallel()
	for _, name := range []string{persistentWorkersDir, ephemeralWorkersDir} {
		base := t.TempDir()
		// A file is no directory, so reading its entries fails on each system.
		path := filepath.Join(base, name)
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		_, _, err := WorkerDataDirs(base)
		require.ErrorContains(t, err, path)
	}
}

func TestRemoteBridgeLifecycle(t *testing.T) {
	t.Run("BridgeSocketPath reserves +9-byte suffix inside (Max-9, Max] and falls back to /tmp", func(t *testing.T) {
		hubKey := "0123456789abcdef"
		maxLen := locallisten.MaxUnixSocketPathBytes()
		uid := strconv.Itoa(os.Getuid())
		tail := filepath.Join("lmx-ssh-"+uid, "b-"+hubKey+".sock")

		// Build an XDG_RUNTIME_DIR whose finalSocketPath falls strictly inside
		// (maxLen-9, maxLen] so finalSocketPath itself fits sun_path but
		// finalSocketPath + ".<8hex>" exceeds maxLen.
		baseDir := testutil.ShortTempDir(t, "lmx-xdg-")

		targetPathLen := maxLen - 2 // strictly in (maxLen-9, maxLen]
		neededXdgLen := targetPathLen - 1 - len(tail)
		padLen := neededXdgLen - len(baseDir) - 1
		require.Positive(t, padLen, "baseDir unexpectedly long for boundary sizing")
		boundaryXDG := filepath.Join(baseDir, strings.Repeat("x", padLen))
		require.NoError(t, os.MkdirAll(boundaryXDG, 0o700))

		candidatePath := filepath.Join(boundaryXDG, tail)
		require.Greater(t, len(candidatePath), maxLen-bridgeTempSuffixBytes)
		require.LessOrEqual(t, len(candidatePath), maxLen)

		t.Setenv("XDG_RUNTIME_DIR", boundaryXDG)
		sockDir, sockPath, err := BridgeSocketPath(hubKey)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(sockPath)+bridgeTempSuffixBytes, maxLen)
		assert.True(t, strings.HasPrefix(sockDir, "/tmp/"), "must fall back to /tmp when XDG_RUNTIME_DIR leaves < 9 bytes headroom; got %s", sockDir)
		info, err := os.Stat(sockDir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	})

	t.Run("long 150-char HOME works; non-blocking overlapping bridge replacement preserves newer socket via os.SameFile", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		longHome := filepath.Join(t.TempDir(), strings.Repeat("h", 60), strings.Repeat("m", 60))
		require.NoError(t, os.MkdirAll(longHome, 0o700))
		t.Setenv("HOME", longHome)

		shortXDG := testutil.ShortTempDir(t, "lmx-s-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		hubKey := "aabbccddeeff0011"
		sockDir, sockPath, err := BridgeSocketPath(hubKey)
		require.NoError(t, err)

		// Bridge 1 binds socketPath.
		ln1, clean1, err := bindAndSwapBridgeSocket(context.Background(), sockDir, sockPath)
		require.NoError(t, err)
		info1, err := os.Lstat(sockPath)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info1.Mode().Perm())

		// Bridge 2 replaces socketPath while Bridge 1 is still alive (non-blocking!).
		ln2, clean2, err := bindAndSwapBridgeSocket(context.Background(), sockDir, sockPath)
		require.NoError(t, err)
		defer clean2()

		// Bridge 1 exits and runs cleanup: must NOT unlink Bridge 2's live socket!
		clean1()
		_, statErr := os.Lstat(sockPath)
		require.NoError(t, statErr, "old bridge cleanup must not unlink newer bridge socket")
		// Dialing socketPath reaches ln2!
		accepted := make(chan struct{}, 1)
		go func() {
			c, aErr := ln2.Accept()
			if aErr == nil {
				_ = c.Close()
				accepted <- struct{}{}
			}
		}()
		c, dialErr := net.Dial("unix", sockPath)
		require.NoError(t, dialErr)
		_ = c.Close()
		<-accepted
		_ = ln1.Close()
	})

	t.Run("bridge mode handshake, pending-registration K1 recovery + deleted-worker CodeFailedPrecondition replacement, detached Observe wait on stdin EOF, stop_worker, HubURL change, and ephemeral cleanup preserving hubs/", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-b-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		hubKey := "1122334455667788"
		dataDir, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKey})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dataDir, 0o700))
		wcfg := &workerconfig.Config{DataDir: dataDir}

		// 1. Seed a pending-registration.json from an interrupted attempt (key K1)
		// and verify recovery uses K1 first and reports unused_registration_key=true.
		attID, err := lifecycle.NewAttemptID()
		require.NoError(t, err)
		pending := &workerconfig.PendingRegistration{
			AttemptID: attID,
			HubURL:    "unix:/old",
			RegKey:    "reg-key-K1",
		}
		_, err = pending.GenerateKeypair()
		require.NoError(t, err)
		require.NoError(t, wcfg.SavePendingRegistration(pending))

		var seenKeys []string
		recRegFn := func(_ context.Context, _ *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
			seenKeys = append(seenKeys, opts.RegistrationKey)
			return &workerhub.RegistrationResult{WorkerID: "wrk-recovered", AuthToken: "tok-1"}, nil
		}

		// Run bridge mode over in-memory pipes.
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()

		env := BootstrapEnvelope{
			HubKey:          hubKey,
			WorkerName:      "devbox",
			RegistrationKey: "reg-key-K2",
			TransportMode:   BridgeTransportBridge,
		}
		bridgeDone := make(chan error, 1)
		go func() {
			bridgeDone <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand:         helperWorkerCommand(t),
				RegisterFunc:          recRegFn,
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				StartupObserveTimeout: 10 * time.Second,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)

		metaBytes, restR, err := mux.SkipPreamble(outR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		var meta BridgeStartupMeta
		require.NoError(t, json.Unmarshal(metaBytes, &meta))
		assert.Equal(t, 1, meta.Protocol)
		assert.Equal(t, hubKey, meta.HubKey)

		eventsCh := make(chan BridgeControlEvent, 8)
		clientMux := mux.New(restR, inW, mux.Config{
			IsServer:          false,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(payload []byte) {
				var ev BridgeControlEvent
				if json.Unmarshal(payload, &ev) == nil {
					eventsCh <- ev
				}
			},
		})

		ev1 := <-eventsCh
		assert.Equal(t, BridgeEventRegistered, ev1.Event)
		assert.Equal(t, "wrk-recovered", ev1.WorkerID)
		assert.False(t, ev1.ReusedState)
		assert.True(t, ev1.UnusedRegistrationKey, "recovering pending K1 must report unused_registration_key=true for K2")
		assert.Equal(t, []string{"reg-key-K1"}, seenKeys)

		ev2 := <-eventsCh
		assert.Equal(t, BridgeEventWorkerStarted, ev2.Event)
		assert.Equal(t, "wrk-recovered", ev2.WorkerID)

		// Close mux (simulating SSH disconnect): persistent Worker MUST stay alive!
		_ = clientMux.Close()
		_ = inW.Close()
		clientMux.Wait()
		require.NoError(t, <-bridgeDone)

		obs, err := lifecycle.Observe(context.Background(), dataDir)
		require.NoError(t, err)
		assert.Equal(t, lifecycle.ProcessRunning, obs.Process.State)

		// 2. Direct mode with changed HubURL stops running Worker, updates credentials.json HubURL,
		// spawns new Worker, and waits for lifecycle.Observe(ProcessRunning).
		directEnv := BootstrapEnvelope{
			HubKey:        hubKey,
			WorkerName:    "devbox",
			TransportMode: BridgeTransportDirect,
			DirectHubURL:  "https://hub.example.test",
		}
		directJSON, err := json.Marshal(directEnv)
		require.NoError(t, err)
		var directOut bytes.Buffer
		require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(directJSON, '\n')), &directOut, RemoteBridgeOptions{
			WorkerCommand:         helperWorkerCommand(t),
			StartupObserveTimeout: 10 * time.Second,
		}))
		var directReply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(directOut.Bytes()), &directReply))
		assert.True(t, directReply.OK)
		assert.Equal(t, "wrk-recovered", directReply.WorkerID)
		assert.True(t, directReply.ReusedState)
		updatedState, err := wcfg.LoadState()
		require.NoError(t, err)
		assert.Equal(t, "https://hub.example.test", updatedState.HubURL)

		// 3. stop_worker=true stops the Worker cleanly via lifecycle.Stop.
		stopEnv := BootstrapEnvelope{HubKey: hubKey, StopWorker: true}
		stopJSON, err := json.Marshal(stopEnv)
		require.NoError(t, err)
		var stopOut bytes.Buffer
		require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(stopJSON, '\n')), &stopOut, RemoteBridgeOptions{}))
		var stopReply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(stopOut.Bytes()), &stopReply))
		assert.True(t, stopReply.OK)
		assert.True(t, stopReply.Stopped)

		obsStopped, err := lifecycle.Observe(context.Background(), dataDir)
		require.NoError(t, err)
		assert.Equal(t, lifecycle.ProcessStopped, obsStopped.Process.State)

		// 4. Pending registration refused with CodeFailedPrecondition (deleted worker)
		// replaces pending-registration.json and registers cleanly with K2.
		require.NoError(t, wcfg.ClearState())
		require.NoError(t, wcfg.SavePendingRegistration(pending))
		var calls int
		replaceRegFn := func(_ context.Context, _ *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
			calls++
			if calls == 1 {
				assert.Equal(t, "reg-key-K1", opts.RegistrationKey)
				return nil, fmt.Errorf("%w: %w", workerhub.ErrRegistrationRefused, connect.NewError(connect.CodeFailedPrecondition, "worker deleted"))
			}
			assert.Equal(t, "reg-key-K2-fresh", opts.RegistrationKey)
			return &workerhub.RegistrationResult{WorkerID: "wrk-fresh", AuthToken: "tok-2"}, nil
		}
		directFresh := BootstrapEnvelope{
			HubKey:          hubKey,
			WorkerName:      "devbox",
			RegistrationKey: "reg-key-K2-fresh",
			TransportMode:   BridgeTransportDirect,
			DirectHubURL:    "https://hub.example.test",
		}
		freshJSON, err := json.Marshal(directFresh)
		require.NoError(t, err)
		var freshOut bytes.Buffer
		require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(freshJSON, '\n')), &freshOut, RemoteBridgeOptions{
			WorkerCommand:         helperWorkerCommand(t),
			RegisterFunc:          replaceRegFn,
			StartupObserveTimeout: 10 * time.Second,
		}))
		var freshReply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(freshOut.Bytes()), &freshReply))
		assert.True(t, freshReply.OK)
		assert.Equal(t, "wrk-fresh", freshReply.WorkerID)
		assert.False(t, freshReply.UnusedRegistrationKey)
		assert.Equal(t, 2, calls)
		// Stop that persistent worker before ephemeral check (keep hubs/ directory!).
		_, err = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
		require.NoError(t, err)

		// 5. Ephemeral bridge mode cleans up ONLY ephemeral/<run-id> and preserves hubs/.
		ephemEnv := BootstrapEnvelope{
			HubKey:          "fedcba9876543210",
			WorkerName:      "ephem",
			RegistrationKey: "reg-ephem",
			TransportMode:   BridgeTransportBridge,
			Ephemeral:       true,
			EphemeralRunID:  "run-001",
		}
		ephemDir, err := RemoteDataDirPath(ephemEnv)
		require.NoError(t, err)

		eInR, eInW := io.Pipe()
		eOutR, eOutW := io.Pipe()
		ephemDone := make(chan error, 1)
		go func() {
			ephemDone <- RunRemoteBridge(context.Background(), eInR, eOutW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{WorkerID: "wrk-ephem", AuthToken: "tok-e"}, nil
				},
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				StartupObserveTimeout: 10 * time.Second,
			})
			_ = eOutW.Close()
		}()
		eJSON, err := json.Marshal(ephemEnv)
		require.NoError(t, err)
		_, err = eInW.Write(append(eJSON, '\n'))
		require.NoError(t, err)

		_, eRestR, err := mux.SkipPreamble(eOutR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		eEvents := make(chan BridgeControlEvent, 4)
		eClient := mux.New(eRestR, eInW, mux.Config{
			IsServer:          false,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(p []byte) {
				var ev BridgeControlEvent
				if json.Unmarshal(p, &ev) == nil {
					eEvents <- ev
				}
			},
		})
		assert.Equal(t, BridgeEventRegistered, (<-eEvents).Event)
		assert.Equal(t, BridgeEventWorkerStarted, (<-eEvents).Event)
		_ = eClient.Close()
		_ = eInW.Close()
		eClient.Wait()
		require.NoError(t, <-ephemDone)

		_, statEphem := os.Stat(ephemDir)
		assert.ErrorIs(t, statEphem, os.ErrNotExist, "ephemeral/<run-id> must be removed on disconnect")
		_, statPersistent := os.Stat(wcfg.StatePath())
		assert.NoError(t, statPersistent, "persistent hubs/<hub_key>/credentials.json must stay untouched")
	})

	t.Run("handles detached startup wait, registration cancel, draining lock, and concurrent bridges", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-e-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		// A. Stdin EOF immediately after spawn: bridge waits under detached
		// startupCtx until child is released by gateFile and finishes StartRuntime.
		hubKeyA := "aaaa111122223333"
		dirA, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKeyA})
		require.NoError(t, err)
		gateFileA := filepath.Join(home, "start_gate_a")
		spawnStarted := make(chan struct{}, 1)
		baseCmdA := helperWorkerCommand(t, "LEAPMUX_TEST_BRIDGE_HELPER_GATE_FILE="+gateFileA)
		wrappedCmdA := func(dd, wn, em, cp string) *exec.Cmd {
			select {
			case spawnStarted <- struct{}{}:
			default:
			}
			return baseCmdA(dd, wn, em, cp)
		}

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		doneA := make(chan error, 1)
		go func() {
			doneA <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: wrappedCmdA,
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{WorkerID: "wrk-a", AuthToken: "tok-a"}, nil
				},
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				StartupObserveTimeout: 10 * time.Second,
			})
			_ = outW.Close()
		}()

		envA, err := json.Marshal(BootstrapEnvelope{HubKey: hubKeyA, RegistrationKey: "k-a", TransportMode: BridgeTransportBridge})
		require.NoError(t, err)
		_, err = inW.Write(append(envA, '\n'))
		require.NoError(t, err)
		_, restA, err := mux.SkipPreamble(outR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		// Drain stdout mux frames until EOF.
		go func() { _, _ = io.Copy(io.Discard, restA) }()

		// Close stdin immediately once spawn begins, BEFORE releasing StartRuntime.
		<-spawnStarted
		_ = inW.Close()
		require.NoError(t, os.WriteFile(gateFileA, []byte("go"), 0o600))
		require.NoError(t, <-doneA)

		// Because bridge waited under detached startupCtx, Observe MUST already
		// see ProcessRunning right when RunRemoteBridge returns!
		obsA, err := lifecycle.Observe(context.Background(), dirA)
		require.NoError(t, err)
		assert.Equal(t, lifecycle.ProcessRunning, obsA.Process.State)
		_, err = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dirA)
		require.NoError(t, err)

		// B. mux EOF cancels an in-flight Register call immediately.
		hubKeyB := "bbbb111122223333"
		regEntered := make(chan struct{}, 1)
		regCanceled := make(chan error, 1)
		bInR, bInW := io.Pipe()
		bOutR, bOutW := io.Pipe()
		doneB := make(chan error, 1)
		go func() {
			doneB <- RunRemoteBridge(context.Background(), bInR, bOutW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(rctx context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					regEntered <- struct{}{}
					<-rctx.Done()
					regCanceled <- rctx.Err()
					return nil, rctx.Err()
				},
				KeepaliveInterval: -1,
				KeepaliveTimeout:  -1,
			})
			_ = bOutW.Close()
		}()
		envB, err := json.Marshal(BootstrapEnvelope{HubKey: hubKeyB, RegistrationKey: "k-b", TransportMode: BridgeTransportBridge})
		require.NoError(t, err)
		_, err = bInW.Write(append(envB, '\n'))
		require.NoError(t, err)
		_, restB, err := mux.SkipPreamble(bOutR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		go func() { _, _ = io.Copy(io.Discard, restB) }()
		<-regEntered
		_ = bInW.Close()
		assert.ErrorIs(t, <-regCanceled, context.Canceled)
		assert.Error(t, <-doneB)

		// C. Draining Worker holding runtime.lock while credentials.json is absent is
		// stopped and awaited cleanly before registration & respawn.
		hubKeyC := "cccc111122223333"
		dirC, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKeyC})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dirC, 0o700))
		drainingCmd := helperWorkerCommand(t)(dirC, "", "", "")
		require.NoError(t, drainingCmd.Start())
		require.NoError(t, waitForSpawnedWorkerReady(drainingCmd, dirC, 10*time.Second, false))
		// Note: credentials.json is absent while drainingCmd holds runtime.lock + DirectoryLease!
		envC, err := json.Marshal(BootstrapEnvelope{
			HubKey:          hubKeyC,
			RegistrationKey: "k-c",
			TransportMode:   BridgeTransportDirect,
			DirectHubURL:    "https://hub.example.test",
		})
		require.NoError(t, err)
		var outC bytes.Buffer
		require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(envC, '\n')), &outC, RemoteBridgeOptions{
			WorkerCommand: helperWorkerCommand(t),
			RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
				return &workerhub.RegistrationResult{WorkerID: "wrk-c", AuthToken: "tok-c"}, nil
			},
			StartupObserveTimeout: 10 * time.Second,
		}))
		var replyC BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(outC.Bytes()), &replyC))
		assert.True(t, replyC.OK)
		assert.Equal(t, "wrk-c", replyC.WorkerID)
		_, err = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dirC)
		require.NoError(t, err)

		// D. Two overlapping bridges racing initial registration when credentials.json
		// is absent: exactly ONE registers, the second reuses credentials.json cleanly
		// without duplicating or timing out!
		hubKeyD := "dddd111122223333"
		dirD, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKeyD})
		require.NoError(t, err)
		var regCalls atomic.Int32
		regEnteredD := make(chan struct{}, 1)
		regReleaseD := make(chan struct{})
		regFuncD := func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
			regCalls.Add(1)
			select {
			case regEnteredD <- struct{}{}:
			default:
			}
			<-regReleaseD
			return &workerhub.RegistrationResult{WorkerID: "wrk-d", AuthToken: "tok-d"}, nil
		}
		envD, err := json.Marshal(BootstrapEnvelope{
			HubKey:          hubKeyD,
			RegistrationKey: "k-d",
			TransportMode:   BridgeTransportDirect,
			DirectHubURL:    "https://hub.example.test",
		})
		require.NoError(t, err)

		envDLine := append(slices.Clone(envD), '\n')
		var wg sync.WaitGroup
		replies := make([]BridgeSingleShotReply, 2)
		errs := make([]error, 2)
		for i := range 2 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				var buf bytes.Buffer
				errs[idx] = RunRemoteBridge(context.Background(), bytes.NewReader(envDLine), &buf, RemoteBridgeOptions{
					WorkerCommand:         helperWorkerCommand(t),
					RegisterFunc:          regFuncD,
					StartupObserveTimeout: 10 * time.Second,
				})
				if errs[idx] == nil {
					_ = json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &replies[idx])
				}
			}(i)
		}
		<-regEnteredD
		// Wait until the second goroutine is contending on the operation lock
		// (observable via OperationLock returning ErrOperationInUse), then release.
		require.Eventually(t, func() bool {
			rel, opErr := lifecycle.OperationLock(dirD)
			if opErr == nil {
				rel()
				return false
			}
			return errors.Is(opErr, lifecycle.ErrOperationInUse)
		}, 5*time.Second, 5*time.Millisecond)
		close(regReleaseD)
		wg.Wait()
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		assert.Equal(t, int32(1), regCalls.Load(), "overlapping bridges must register exactly once")
		assert.Equal(t, "wrk-d", replies[0].WorkerID)
		assert.Equal(t, "wrk-d", replies[1].WorkerID)

		// E. Context cancellation exits RunRemoteBridge promptly without deadlocking
		// in sess.Wait() even while stdin remains open on the peer side.
		hubKeyE := "eeee111122223333"
		eInR, eInW := io.Pipe()
		defer func() { _ = eInW.Close() }()
		eOutR, eOutW := io.Pipe()
		eCtx, eCancel := context.WithCancel(context.Background())
		doneE := make(chan error, 1)
		go func() {
			doneE <- RunRemoteBridge(eCtx, eInR, eOutW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{WorkerID: "wrk-e", AuthToken: "tok-e"}, nil
				},
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				StartupObserveTimeout: 10 * time.Second,
			})
			_ = eOutW.Close()
		}()
		envE, err := json.Marshal(BootstrapEnvelope{HubKey: hubKeyE, RegistrationKey: "k-e", TransportMode: BridgeTransportBridge})
		require.NoError(t, err)
		_, err = eInW.Write(append(envE, '\n'))
		require.NoError(t, err)
		_, restE, err := mux.SkipPreamble(eOutR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		startedE := make(chan struct{}, 1)
		clientSessE := mux.New(restE, io.Discard, mux.Config{
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(p []byte) {
				var ev BridgeControlEvent
				if json.Unmarshal(p, &ev) == nil && ev.Event == BridgeEventWorkerStarted {
					select {
					case startedE <- struct{}{}:
					default:
					}
				}
			},
		})
		<-startedE
		// Cancel context WITHOUT closing eInW: RunRemoteBridge must close stdin via mux Closer and return promptly.
		eCancel()
		select {
		case errE := <-doneE:
			require.NoError(t, errE)
		case <-time.After(5 * time.Second):
			t.Fatal("RunRemoteBridge deadlocked on context cancellation while stdin remained open")
		}
		_ = clientSessE.Close()
		clientSessE.Wait()
		dirE, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKeyE})
		require.NoError(t, err)
		_, err = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dirE)
		require.NoError(t, err)
		assert.True(t, replies[0].ReusedState != replies[1].ReusedState, "one bridge must register fresh and the peer must reuse credentials.json")
		_, err = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dirD)
		require.NoError(t, err)
	})
}

func TestRemoteBridgeWorkerHostedInvariants(t *testing.T) {
	t.Run("defaultRemoteWorkerArgs includes --ssh-enabled=false", func(t *testing.T) {
		args := defaultRemoteWorkerArgs("/data/dir", "post-quantum", "/data/dir/worker.yaml", "gpu-box")
		assert.Equal(t, []string{
			"daemon", "worker", "run",
			"--data-dir", "/data/dir",
			"--encryption-mode", "post-quantum",
			"--config", "/data/dir/worker.yaml",
			"--ssh-enabled=false",
			"--name", "gpu-box",
		}, args)

		argsNoName := defaultRemoteWorkerArgs("/data/dir", "post-quantum", "/data/dir/worker.yaml", "   ")
		assert.Contains(t, argsNoName, "--ssh-enabled=false")
		assert.NotContains(t, argsNoName, "--name")
	})

	t.Run("registration rejects ResetStaleRegistration with empty RegistrationKey without stopping Worker or clearing credentials.json", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)

		hubKey := "5566778899aabbcc"
		dataDir, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKey})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dataDir, 0o700))

		// Seed valid credentials.json and start a live helper Worker holding runtime.lock.
		wcfg := &workerconfig.Config{DataDir: dataDir}
		origState := &workerconfig.State{
			HubURL:    "https://hub.example.test",
			WorkerID:  "wrk-healthy",
			AuthToken: "tok-healthy",
		}
		require.NoError(t, wcfg.SaveState(origState))
		cmd := helperWorkerCommand(t)(dataDir, "", "", "")
		require.NoError(t, cmd.Start())
		require.NoError(t, waitForSpawnedWorkerReady(cmd, dataDir, 10*time.Second, false))
		t.Cleanup(func() {
			_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
		})

		env := BootstrapEnvelope{
			HubKey:                 hubKey,
			TransportMode:          BridgeTransportDirect,
			DirectHubURL:           "https://hub.example.test",
			ResetStaleRegistration: true,
			RegistrationKey:        "",
		}
		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		var out bytes.Buffer
		runErr := RunRemoteBridge(context.Background(), bytes.NewReader(append(envJSON, '\n')), &out, RemoteBridgeOptions{
			WorkerCommand:         helperWorkerCommand(t),
			StartupObserveTimeout: 10 * time.Second,
		})
		require.Error(t, runErr)
		assert.Contains(t, runErr.Error(), "reset_stale_registration")

		// Remote Worker MUST still be running and credentials.json MUST remain intact.
		obs, obsErr := lifecycle.Observe(context.Background(), dataDir)
		require.NoError(t, obsErr)
		assert.Equal(t, lifecycle.ProcessRunning, obs.Process.State)
		gotState, loadErr := wcfg.LoadState()
		require.NoError(t, loadErr)
		require.NotNil(t, gotState)
		assert.Equal(t, "wrk-healthy", gotState.WorkerID)
	})

	t.Run("bridge and direct modes emit registration_required when credentials.json and RegistrationKey are absent", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-rr-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		// Direct mode: single-shot JSON carries error_code="registration_required".
		directEnv := BootstrapEnvelope{
			HubKey:        "1234567890abcdef",
			TransportMode: BridgeTransportDirect,
			DirectHubURL:  "https://hub.example.test",
		}
		directJSON, err := json.Marshal(directEnv)
		require.NoError(t, err)
		var directOut bytes.Buffer
		directErr := RunRemoteBridge(context.Background(), bytes.NewReader(append(directJSON, '\n')), &directOut, RemoteBridgeOptions{
			WorkerCommand: helperWorkerCommand(t),
		})
		require.ErrorIs(t, directErr, ErrRegistrationRequired)
		var directReply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(directOut.Bytes()), &directReply))
		assert.False(t, directReply.OK)
		assert.Equal(t, BridgeErrorRegistrationRequired, directReply.ErrorCode)

		// Bridge mode: control event carries event="error", error_code="registration_required".
		bridgeEnv := BootstrapEnvelope{
			HubKey:        "abcdef1234567890",
			TransportMode: BridgeTransportBridge,
		}
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		bridgeDone := make(chan error, 1)
		go func() {
			bridgeDone <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand:     helperWorkerCommand(t),
				KeepaliveInterval: -1,
				KeepaliveTimeout:  -1,
			})
			_ = outW.Close()
		}()
		bridgeJSON, err := json.Marshal(bridgeEnv)
		require.NoError(t, err)
		_, err = inW.Write(append(bridgeJSON, '\n'))
		require.NoError(t, err)

		_, restR, err := mux.SkipPreamble(outR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		eventsCh := make(chan BridgeControlEvent, 4)
		clientMux := mux.New(restR, inW, mux.Config{
			IsServer:          false,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(p []byte) {
				var ev BridgeControlEvent
				if json.Unmarshal(p, &ev) == nil {
					eventsCh <- ev
				}
			},
		})
		ev := <-eventsCh
		assert.Equal(t, BridgeEventError, ev.Event)
		assert.Equal(t, BridgeErrorRegistrationRequired, ev.ErrorCode)
		_ = clientMux.Close()
		_ = inW.Close()
		clientMux.Wait()
		require.ErrorIs(t, <-bridgeDone, ErrRegistrationRequired)
	})
}

func TestRemoteBridgeTeardownClosesStalledLocalUnixPeers(t *testing.T) {
	t.Run("normal teardown closes stalled local Unix peer and completes ephemeral cleanup", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-s2a-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		env := BootstrapEnvelope{
			HubKey:          "a1b2c3d4e5f60708",
			WorkerName:      "stalled-peer",
			RegistrationKey: "reg-s2a",
			TransportMode:   BridgeTransportBridge,
			Ephemeral:       true,
			EphemeralRunID:  "run-stalled-peer",
		}
		ephemDir, err := RemoteDataDirPath(env)
		require.NoError(t, err)

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{WorkerID: "wrk-s2a", AuthToken: "tok-s2a"}, nil
				},
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				StartupObserveTimeout: 10 * time.Second,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)

		metaBytes, restR, err := mux.SkipPreamble(outR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		var meta BridgeStartupMeta
		require.NoError(t, json.Unmarshal(metaBytes, &meta))

		eventsCh := make(chan BridgeControlEvent, 4)
		clientMux := mux.New(restR, inW, mux.Config{
			IsServer:          false,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(p []byte) {
				var ev BridgeControlEvent
				if json.Unmarshal(p, &ev) == nil {
					eventsCh <- ev
				}
			},
		})
		assert.Equal(t, BridgeEventRegistered, (<-eventsCh).Event)
		assert.Equal(t, BridgeEventWorkerStarted, (<-eventsCh).Event)

		// Dial the local bridge Unix socket and intentionally keep it open
		// without closing or reading to simulate a stalled local peer.
		stalledConn, err := net.Dial("unix", meta.BridgeSocket)
		require.NoError(t, err)
		t.Cleanup(func() { _ = stalledConn.Close() })

		acceptedStream, err := clientMux.Accept()
		require.NoError(t, err)
		t.Cleanup(func() { _ = acceptedStream.Close() })

		// Fill the local Unix socket buffer while stalledConn never reads so
		// serveBridgeAcceptLoop's io.Copy(c, stream) blocks inside c.Write.
		fillPayload := bytes.Repeat([]byte("A"), 128*1024)
		_, err = acceptedStream.Write(fillPayload)
		require.NoError(t, err)

		// Close SSH bridge while stalledConn remains open and unread.
		_ = clientMux.Close()
		_ = inW.Close()

		testCtx := testutil.WallClockContext(t)
		select {
		case runErr := <-done:
			require.NoError(t, runErr)
		case <-testCtx.Done():
			_ = stalledConn.Close()
			t.Fatal("RunRemoteBridge deadlocked in acceptWG.Wait while local Unix peer stayed unread")
		}
		clientMux.Wait()

		_, statErr := os.Stat(ephemDir)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "ephemeral dir must be removed after closing stalled Unix peer")
	})

	t.Run("setup error cancels muxCtx and closes active Unix peers before acceptWG.Wait", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-s2b-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		regEntered := make(chan struct{})
		releaseReg := make(chan struct{})
		env := BootstrapEnvelope{
			HubKey:          "b1b2c3d4e5f60708",
			WorkerName:      "err-peer",
			RegistrationKey: "reg-s2b",
			TransportMode:   BridgeTransportBridge,
		}

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					close(regEntered)
					<-releaseReg
					return nil, errors.New("simulated registration error")
				},
				KeepaliveInterval: -1,
				KeepaliveTimeout:  -1,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)

		metaBytes, restR, err := mux.SkipPreamble(outR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		var meta BridgeStartupMeta
		require.NoError(t, json.Unmarshal(metaBytes, &meta))

		clientMux := mux.New(restR, inW, mux.Config{
			IsServer:          false,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
		})
		t.Cleanup(func() {
			_ = clientMux.Close()
			_ = inW.Close()
			clientMux.Wait()
		})

		<-regEntered
		stalledConn, err := net.Dial("unix", meta.BridgeSocket)
		require.NoError(t, err)
		t.Cleanup(func() { _ = stalledConn.Close() })

		acceptedStream, err := clientMux.Accept()
		require.NoError(t, err)
		t.Cleanup(func() { _ = acceptedStream.Close() })

		// Let registration fail while stalledConn is open and clientMux has not closed stdin.
		close(releaseReg)

		testCtx := testutil.DeadlineContext(t)
		select {
		case runErr := <-done:
			require.ErrorContains(t, runErr, "simulated registration error")
		case <-testCtx.Done():
			_ = stalledConn.Close()
			_ = clientMux.Close()
			_ = inW.Close()
			t.Fatal("RunRemoteBridge setup error path deadlocked in acceptWG.Wait before closing sess/muxCtx")
		}
	})
}

func TestRemoteBridgeEphemeralCleansUpOnEarlySetupErrors(t *testing.T) {
	t.Run("removes ephemeral dir when registration fails", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-s3a-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		env := BootstrapEnvelope{
			HubKey:          "c1c2c3d4e5f60708",
			WorkerName:      "ephem-reg-fail",
			RegistrationKey: "reg-s3a",
			TransportMode:   BridgeTransportBridge,
			Ephemeral:       true,
			EphemeralRunID:  "run-reg-fail",
		}
		ephemDir, err := RemoteDataDirPath(env)
		require.NoError(t, err)

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return nil, errors.New("registration boom")
				},
				KeepaliveInterval: -1,
				KeepaliveTimeout:  -1,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)
		go func() { _, _ = io.Copy(io.Discard, outR) }()

		runErr := <-done
		_ = inW.Close()
		require.ErrorContains(t, runErr, "registration boom")

		_, statErr := os.Stat(ephemDir)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "ephemeral dir must be removed when registration fails")
	})

	t.Run("stops timed-out detached worker and removes ephemeral dir when startup observe times out", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-s3b-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		neverGate := filepath.Join(home, "never_release_gate")
		env := BootstrapEnvelope{
			HubKey:          "d1d2c3d4e5f60708",
			WorkerName:      "ephem-timeout",
			RegistrationKey: "reg-s3b",
			TransportMode:   BridgeTransportBridge,
			Ephemeral:       true,
			EphemeralRunID:  "run-spawn-timeout",
		}
		ephemDir, err := RemoteDataDirPath(env)
		require.NoError(t, err)

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t, "LEAPMUX_TEST_BRIDGE_HELPER_GATE_FILE="+neverGate),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{WorkerID: "wrk-s3b", AuthToken: "tok-s3b"}, nil
				},
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				StartupObserveTimeout: 150 * time.Millisecond,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)
		go func() { _, _ = io.Copy(io.Discard, outR) }()

		runErr := <-done
		_ = inW.Close()
		require.Error(t, runErr)
		assert.Contains(t, runErr.Error(), "timed out waiting")

		_, statErr := os.Stat(ephemDir)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "ephemeral dir must be removed when detached worker startup times out")
	})
}

func TestRemoteBridgeDirectModeDeadlineExceededMapsToTimeout(t *testing.T) {
	t.Run("registration DeadlineExceeded emits timeout error_code", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)

		env := BootstrapEnvelope{
			HubKey:          "e1e2e3e4e5e60708",
			WorkerName:      "direct-reg-timeout",
			RegistrationKey: "reg-timeout",
			TransportMode:   BridgeTransportDirect,
			DirectHubURL:    "https://hub.example.test",
		}
		envJSON, err := json.Marshal(env)
		require.NoError(t, err)

		var out bytes.Buffer
		runErr := RunRemoteBridge(context.Background(), bytes.NewReader(append(envJSON, '\n')), &out, RemoteBridgeOptions{
			WorkerCommand: helperWorkerCommand(t),
			RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
				return nil, fmt.Errorf("hub dial timed out: %w", context.DeadlineExceeded)
			},
		})
		require.ErrorIs(t, runErr, context.DeadlineExceeded)

		var reply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &reply))
		assert.False(t, reply.OK)
		assert.Equal(t, BridgeErrorTimeout, reply.ErrorCode)
	})

	t.Run("worker startup observe timeout emits timeout error_code", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		gateDir := t.TempDir()
		home := t.TempDir()
		t.Setenv("HOME", home)

		neverGate := filepath.Join(gateDir, "never_release_direct_timeout")
		exitedMarker := filepath.Join(gateDir, "helper_exited")
		env := BootstrapEnvelope{
			HubKey:          "f1f2f3f4f5f60708",
			WorkerName:      "direct-start-timeout",
			RegistrationKey: "reg-start-timeout",
			TransportMode:   BridgeTransportDirect,
			DirectHubURL:    "https://hub.example.test",
		}
		envJSON, err := json.Marshal(env)
		require.NoError(t, err)

		var out bytes.Buffer
		runErr := RunRemoteBridge(context.Background(), bytes.NewReader(append(envJSON, '\n')), &out, RemoteBridgeOptions{
			WorkerCommand: helperWorkerCommand(
				t,
				"LEAPMUX_TEST_BRIDGE_HELPER_GATE_FILE="+neverGate,
				"LEAPMUX_TEST_BRIDGE_HELPER_EXIT_FILE="+exitedMarker,
			),
			RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
				return &workerhub.RegistrationResult{WorkerID: "wrk-direct-timeout", AuthToken: "tok-dt"}, nil
			},
			StartupObserveTimeout: 150 * time.Millisecond,
		})
		require.ErrorIs(t, runErr, context.DeadlineExceeded)
		// Abort the gated helper before it calls StartRuntime so it exits
		// cleanly without racing t.TempDir() cleanup or leaking a subprocess.
		t.Cleanup(func() {
			_ = atomicfile.WriteFile(neverGate, []byte("abort"), 0o600)
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, statErr := os.Stat(exitedMarker); statErr == nil {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			if dataDir, dirErr := RemoteDataDirPath(env); dirErr == nil {
				_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
			}
		})

		var reply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &reply))
		assert.False(t, reply.OK)
		assert.Equal(t, BridgeErrorTimeout, reply.ErrorCode)
	})
}

func TestRemoteBridgePendingRefusalRetentionAndCanonicalHubURL(t *testing.T) {
	t.Run("non-replaceable refusal retains pending-registration.json without calling fresh registration", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)

		hubKey := "9988776655443322"
		dataDir, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKey})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dataDir, 0o700))
		wcfg := &workerconfig.Config{DataDir: dataDir}

		attID, err := lifecycle.NewAttemptID()
		require.NoError(t, err)
		pending := &workerconfig.PendingRegistration{
			AttemptID: attID,
			HubURL:    "unix:/old-bridge.sock",
			RegKey:    "reg-key-pending",
		}
		_, err = pending.GenerateKeypair()
		require.NoError(t, err)
		require.NoError(t, wcfg.SavePendingRegistration(pending))

		var calls int
		env := BootstrapEnvelope{
			HubKey:          hubKey,
			WorkerName:      "cap-hit",
			RegistrationKey: "reg-key-fresh",
			TransportMode:   BridgeTransportDirect,
			DirectHubURL:    "https://hub.example.test",
		}
		envJSON, err := json.Marshal(env)
		require.NoError(t, err)

		var out bytes.Buffer
		runErr := RunRemoteBridge(context.Background(), bytes.NewReader(append(envJSON, '\n')), &out, RemoteBridgeOptions{
			WorkerCommand: helperWorkerCommand(t),
			RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
				calls++
				assert.Equal(t, "reg-key-pending", opts.RegistrationKey)
				return nil, fmt.Errorf("%w: %w", workerhub.ErrRegistrationRefused, connect.NewError(connect.CodeResourceExhausted, "worker quota reached"))
			},
		})
		require.ErrorIs(t, runErr, workerhub.ErrRegistrationRefused)
		assert.Equal(t, 1, calls, "non-replaceable refusal must not fall through to fresh registration")

		retained, loadErr := wcfg.LoadPendingRegistration()
		require.NoError(t, loadErr)
		require.NotNil(t, retained, "pending-registration.json must stay on disk for non-replaceable refusals")
		assert.Equal(t, "reg-key-pending", retained.RegKey)
	})

	t.Run("canonically equivalent direct Hub URL reuses saved state without restarting running worker", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)

		hubKey := "8877665544332211"
		dataDir, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: hubKey})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dataDir, 0o700))
		wcfg := &workerconfig.Config{DataDir: dataDir}
		require.NoError(t, wcfg.SaveState(&workerconfig.State{
			HubURL:    "https://HUB.EXAMPLE.TEST:443/",
			WorkerID:  "wrk-canon",
			AuthToken: "tok-canon",
		}))

		cmd := helperWorkerCommand(t)(dataDir, "", "", "")
		require.NoError(t, cmd.Start())
		require.NoError(t, waitForSpawnedWorkerReady(cmd, dataDir, 10*time.Second, false))
		t.Cleanup(func() {
			_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
		})
		origPID := cmd.Process.Pid

		env := BootstrapEnvelope{
			HubKey:        hubKey,
			WorkerName:    "canon-box",
			TransportMode: BridgeTransportDirect,
			DirectHubURL:  "https://hub.example.test",
		}
		envJSON, err := json.Marshal(env)
		require.NoError(t, err)

		var out bytes.Buffer
		require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(envJSON, '\n')), &out, RemoteBridgeOptions{
			WorkerCommand: helperWorkerCommand(t),
			RegisterFunc: func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
				t.Fatal("register must not run when canonically equivalent state exists")
				return nil, nil
			},
			StartupObserveTimeout: 10 * time.Second,
		}))

		var reply BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &reply))
		assert.True(t, reply.OK)
		assert.Equal(t, "wrk-canon", reply.WorkerID)
		assert.True(t, reply.ReusedState)

		obs, err := lifecycle.Observe(context.Background(), dataDir)
		require.NoError(t, err)
		require.NotNil(t, obs.Process.PID)
		assert.Equal(t, origPID, *obs.Process.PID, "running worker must not be restarted for a canonically equivalent Hub URL")
	})
}

func TestConfirmedResetPreservesReplacement(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	t.Setenv("HOME", t.TempDir())
	for _, mode := range []BridgeTransportMode{BridgeTransportDirect, BridgeTransportBridge} {
		t.Run(string(mode), func(t *testing.T) {
			env := BootstrapEnvelope{
				HubKey:                 "aabbccddee991122",
				TransportMode:          mode,
				DirectHubURL:           "https://hub.example.test",
				RegistrationKey:        "fresh",
				ResetStaleRegistration: true,
				ExpectedResetWorkerID:  "original",
			}
			dir, err := RemoteDataDirPath(env)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(dir, 0o700))
			cfg := &workerconfig.Config{DataDir: dir}
			state := &workerconfig.State{WorkerID: "replacement", AuthToken: "token", HubURL: env.DirectHubURL}
			require.NoError(t, cfg.SaveState(state))
			socketDir, socket, err := BridgeSocketPath(env.HubKey)
			require.NoError(t, err)
			_, cleanup, err := bindAndSwapBridgeSocket(t.Context(), socketDir, socket)
			require.NoError(t, err)
			defer cleanup()
			before, err := os.Stat(socket)
			require.NoError(t, err)
			cmd := helperWorkerCommand(t)(dir, "", "", "")
			require.NoError(t, cmd.Start())
			defer func() {
				// waitForSpawnedWorkerReady already owns cmd.Wait.
				_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dir)
			}()
			require.NoError(t, waitForSpawnedWorkerReady(cmd, dir, 10*time.Second, false))
			raw, err := json.Marshal(env)
			require.NoError(t, err)
			request := append(slices.Clone(raw), '\n')
			err = RunRemoteBridge(t.Context(), bytes.NewReader(request), io.Discard, RemoteBridgeOptions{
				RegisterFunc: func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return nil, errors.New("unexpected registration")
				},
			})
			assert.ErrorIs(t, err, ErrResetTargetChanged)
			observed, err := lifecycle.Observe(t.Context(), dir)
			require.NoError(t, err)
			assert.Equal(t, lifecycle.ProcessRunning, observed.Process.State)
			after, err := os.Stat(socket)
			require.NoError(t, err)
			assert.True(t, os.SameFile(before, after))
			current, err := cfg.LoadState()
			require.NoError(t, err)
			assert.Equal(t, state, current)
		})
	}
}

func TestRunRemoteBridgeRejectsUnsupportedEncryptionModeBeforeReset(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	dir := filepath.Join(t.TempDir(), "not-created")
	env := BootstrapEnvelope{
		HubKey: "1122334455667788", WorkerName: "worker", RegistrationKey: "reg-1",
		TransportMode: BridgeTransportDirect, DirectHubURL: "https://hub.example.test",
		RemoteDataDir: dir, EncryptionMode: "classic", ResetStaleRegistration: true,
	}
	encoded, err := json.Marshal(env)
	require.NoError(t, err)
	var out bytes.Buffer
	registered := false
	err = RunRemoteBridge(t.Context(), bytes.NewReader(append(encoded, '\n')), &out, RemoteBridgeOptions{
		RegisterFunc: func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
			registered = true
			return nil, errors.New("registration must not run")
		},
	})
	assert.ErrorContains(t, err, "encryption mode")
	assert.False(t, registered)
	assert.NoDirExists(t, dir)
}

func TestRunRemoteBridgeRejectsEphemeralDirect(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	home := t.TempDir()
	t.Setenv("HOME", home)

	var spawned atomic.Bool
	env := BootstrapEnvelope{
		HubKey:          "1122334455667788",
		WorkerName:      "ephem-direct",
		RegistrationKey: "reg-1",
		TransportMode:   BridgeTransportDirect,
		DirectHubURL:    "https://hub.example.test",
		Ephemeral:       true,
		EphemeralRunID:  "run-ephem-direct",
	}
	envJSON, err := json.Marshal(env)
	require.NoError(t, err)

	var out bytes.Buffer
	runErr := RunRemoteBridge(context.Background(), bytes.NewReader(append(envJSON, '\n')), &out, RemoteBridgeOptions{
		WorkerCommand: func(dataDir, workerName, encryptionMode, configPath string) *exec.Cmd {
			spawned.Store(true)
			return helperWorkerCommand(t)(dataDir, workerName, encryptionMode, configPath)
		},
		RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
			return &workerhub.RegistrationResult{WorkerID: "wrk-ephem-direct", AuthToken: "tok"}, nil
		},
		StartupObserveTimeout: 10 * time.Second,
	})
	require.Error(t, runErr)
	assert.False(t, spawned.Load(), "ephemeral direct mode must be rejected before spawning any Worker")

	var reply BridgeSingleShotReply
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &reply))
	assert.False(t, reply.OK)
	assert.Equal(t, BridgeErrorInvalidRequest, reply.ErrorCode)
}

func TestRunRemoteBridgeInBandRetryRegisterBridgeAndDirect(t *testing.T) {
	checkBridgeReset := func(t *testing.T, confirmed bool) {
		t.Helper()
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		shortXDG := testutil.ShortTempDir(t, "lmx-ibr-")
		t.Setenv("XDG_RUNTIME_DIR", shortXDG)

		hubKey := "abcdef0123456789"
		env := BootstrapEnvelope{
			HubKey:                 hubKey,
			WorkerName:             "inband-bridge",
			TransportMode:          BridgeTransportBridge,
			AwaitRegistrationRetry: true,
		}
		dataDir, err := RemoteDataDirPath(env)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
		})

		if confirmed {
			cfg := &workerconfig.Config{DataDir: dataDir}
			require.NoError(t, os.MkdirAll(dataDir, 0o700))
			require.NoError(t, cfg.SaveState(&workerconfig.State{
				WorkerID: "old", HubURL: "https://hub.example.test", AuthToken: "old-token",
			}))
			env.ExpectedResetWorkerID = "old"
			env.ResetStaleRegistration = true
			env.RegistrationKey = "key1"
		}

		var regCount atomic.Int32
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		bridgeDone := make(chan error, 1)
		go func() {
			bridgeDone <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					n := regCount.Add(1)
					return &workerhub.RegistrationResult{
						WorkerID:  fmt.Sprintf("wrk-ib-%d-%s", n, opts.RegistrationKey),
						AuthToken: fmt.Sprintf("tok-ib-%d", n),
					}, nil
				},
				KeepaliveInterval:     -1,
				KeepaliveTimeout:      -1,
				LivenessPollInterval:  25 * time.Millisecond,
				StartupObserveTimeout: 10 * time.Second,
				InBandControlTimeout:  10 * time.Second,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)

		metaBytes, restR, err := mux.SkipPreamble(outR, MuxSentinel, mux.DefaultMaxPreambleBytes)
		require.NoError(t, err)
		var meta BridgeStartupMeta
		require.NoError(t, json.Unmarshal(metaBytes, &meta))
		assert.Equal(t, int(mux.ProtocolVersion), meta.Protocol)

		eventsCh := make(chan BridgeControlEvent, 16)
		clientMux := mux.New(restR, inW, mux.Config{
			IsServer:          false,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(p []byte) {
				var ev BridgeControlEvent
				if json.Unmarshal(p, &ev) == nil {
					eventsCh <- ev
				}
			},
		})
		t.Cleanup(func() {
			_ = clientMux.Close()
			_ = inW.Close()
			clientMux.Wait()
		})

		var firstSeq uint64
		if !confirmed {
			firstSeq = 1
			// 1. Keyless initial attempt emits registration_required with AwaitingRetry=true, Seq=0.
			ev1 := <-eventsCh
			assert.Equal(t, BridgeEventError, ev1.Event)
			assert.Equal(t, BridgeErrorRegistrationRequired, ev1.ErrorCode)
			assert.True(t, ev1.AwaitingRetry)
			assert.Equal(t, uint64(0), ev1.Seq)

			// 2. Send in-band retry_register with Seq=1; bridge registers and starts Worker on same process.
			cmd1, _ := json.Marshal(BridgeControlCommand{
				Command:         BridgeCmdRetryRegister,
				RegistrationKey: "key1",
				Seq:             1,
			})
			require.NoError(t, clientMux.SendControl(cmd1))
		}
		evReg1 := <-eventsCh
		assert.Equal(t, BridgeEventRegistered, evReg1.Event)
		assert.Equal(t, "wrk-ib-1-key1", evReg1.WorkerID)
		assert.Equal(t, firstSeq, evReg1.Seq)

		evStart1 := <-eventsCh
		assert.Equal(t, BridgeEventWorkerStarted, evStart1.Event)
		assert.Equal(t, "wrk-ib-1-key1", evStart1.WorkerID)
		assert.Equal(t, firstSeq, evStart1.Seq)

		// Send a new post-start reset request. The liveness monitor
		// must be canceled and joined before stopping the stale Worker (zero spurious worker_deleted).
		cmd2, _ := json.Marshal(BridgeControlCommand{
			Command:                BridgeCmdRetryRegister,
			RegistrationKey:        "key2",
			ResetStaleRegistration: true,
			Seq:                    firstSeq + 1,
		})
		require.NoError(t, clientMux.SendControl(cmd2))

		evReg2 := <-eventsCh
		require.Equal(t, BridgeEventRegistered, evReg2.Event, evReg2.Message)
		assert.Equal(t, "wrk-ib-2-key2", evReg2.WorkerID)
		assert.Equal(t, firstSeq+1, evReg2.Seq)

		evStart2 := <-eventsCh
		assert.Equal(t, BridgeEventWorkerStarted, evStart2.Event)
		assert.Equal(t, "wrk-ib-2-key2", evStart2.WorkerID)
		assert.Equal(t, firstSeq+1, evStart2.Seq)

		_ = clientMux.Close()
		_ = inW.Close()
		clientMux.Wait()
		require.NoError(t, <-bridgeDone)
	}
	t.Run("bridge mode handles ErrRegistrationRequired retry_register and post-start stale reset retry_register with Seq echo on one process", func(t *testing.T) {
		checkBridgeReset(t, false)
	})
	t.Run("post-start reset uses the Worker registered by the confirmed reset", func(t *testing.T) {
		checkBridgeReset(t, true)
	})

	t.Run("direct mode handles AwaitingRetry and AwaitingAck proceed/retry_register in-band on one process", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)

		hubKey := "0123456789abcdef"
		env := BootstrapEnvelope{
			HubKey:                 hubKey,
			WorkerName:             "inband-direct",
			TransportMode:          BridgeTransportDirect,
			DirectHubURL:           "https://hub.example.test",
			AwaitRegistrationRetry: true,
			AwaitRegistrationAck:   true,
		}
		dataDir, err := RemoteDataDirPath(env)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
		})

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{
						WorkerID:  "wrk-dir-" + opts.RegistrationKey,
						AuthToken: "tok-dir",
					}, nil
				},
				StartupObserveTimeout: 10 * time.Second,
				InBandControlTimeout:  10 * time.Second,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)

		br := bufio.NewReader(outR)
		readReply := func() BridgeSingleShotReply {
			line, readErr := br.ReadBytes('\n')
			require.NoError(t, readErr)
			var r BridgeSingleShotReply
			require.NoError(t, json.Unmarshal(bytes.TrimSpace(line), &r))
			return r
		}

		// 1. Keyless start returns registration_required with AwaitingRetry=true.
		r1 := readReply()
		assert.False(t, r1.OK)
		assert.Equal(t, BridgeErrorRegistrationRequired, r1.ErrorCode)
		assert.True(t, r1.AwaitingRetry)

		// 2. Send retry_register -> returns OK with AwaitingAck=true.
		cmdRetry, _ := json.Marshal(BridgeControlCommand{Command: BridgeCmdRetryRegister, RegistrationKey: "dkey1"})
		_, err = inW.Write(append(cmdRetry, '\n'))
		require.NoError(t, err)

		r2 := readReply()
		assert.True(t, r2.OK)
		assert.Equal(t, "wrk-dir-dkey1", r2.WorkerID)
		assert.True(t, r2.AwaitingAck)

		// 3. Send proceed -> spawns detached Worker and returns final OK reply.
		cmdProceed, _ := json.Marshal(BridgeControlCommand{Command: BridgeCmdProceed})
		_, err = inW.Write(append(cmdProceed, '\n'))
		require.NoError(t, err)
		_ = inW.Close()

		r3 := readReply()
		assert.True(t, r3.OK)
		assert.Equal(t, "wrk-dir-dkey1", r3.WorkerID)
		assert.False(t, r3.AwaitingAck)
		require.NoError(t, <-done)
	})

	t.Run("direct mode handles AwaitingAck retry_register stale reset in-band on one process", func(t *testing.T) {
		lifecycletest.IsolateRuntimeDir(t)
		home := t.TempDir()
		t.Setenv("HOME", home)

		hubKey := "fedcba9876543210"
		env := BootstrapEnvelope{
			HubKey:                 hubKey,
			WorkerName:             "inband-direct-reset",
			TransportMode:          BridgeTransportDirect,
			DirectHubURL:           "https://hub.example.test",
			AwaitRegistrationRetry: true,
			AwaitRegistrationAck:   true,
		}
		dataDir, err := RemoteDataDirPath(env)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
		})

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- RunRemoteBridge(context.Background(), inR, outW, RemoteBridgeOptions{
				WorkerCommand: helperWorkerCommand(t),
				RegisterFunc: func(_ context.Context, _ *hubtransport.Endpoint, opts workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
					return &workerhub.RegistrationResult{
						WorkerID:  "wrk-dir-" + opts.RegistrationKey,
						AuthToken: "tok-dir",
					}, nil
				},
				StartupObserveTimeout: 10 * time.Second,
				InBandControlTimeout:  10 * time.Second,
			})
			_ = outW.Close()
		}()

		envJSON, err := json.Marshal(env)
		require.NoError(t, err)
		_, err = inW.Write(append(envJSON, '\n'))
		require.NoError(t, err)

		br := bufio.NewReader(outR)
		readReply := func() BridgeSingleShotReply {
			line, readErr := br.ReadBytes('\n')
			require.NoError(t, readErr)
			var r BridgeSingleShotReply
			require.NoError(t, json.Unmarshal(bytes.TrimSpace(line), &r))
			return r
		}

		// 1. Keyless start returns registration_required with AwaitingRetry=true.
		r1 := readReply()
		assert.False(t, r1.OK)
		assert.Equal(t, BridgeErrorRegistrationRequired, r1.ErrorCode)
		assert.True(t, r1.AwaitingRetry)

		// 2. Send retry_register -> returns OK with AwaitingAck=true.
		cmdRetry, _ := json.Marshal(BridgeControlCommand{Command: BridgeCmdRetryRegister, RegistrationKey: "dkey1"})
		_, err = inW.Write(append(cmdRetry, '\n'))
		require.NoError(t, err)

		r2 := readReply()
		assert.True(t, r2.OK)
		assert.Equal(t, "wrk-dir-dkey1", r2.WorkerID)
		assert.True(t, r2.AwaitingAck)

		// 3. While AwaitingAck, send retry_register with ResetStaleRegistration ->
		// re-registers in-band, spawns the detached Worker, and returns the final OK reply.
		cmdStaleReset, _ := json.Marshal(BridgeControlCommand{
			Command:                BridgeCmdRetryRegister,
			RegistrationKey:        "dkey2",
			ResetStaleRegistration: true,
		})
		_, err = inW.Write(append(cmdStaleReset, '\n'))
		require.NoError(t, err)
		_ = inW.Close()

		r3 := readReply()
		assert.True(t, r3.OK)
		assert.Equal(t, "wrk-dir-dkey2", r3.WorkerID)
		assert.False(t, r3.ReusedState)
		assert.False(t, r3.AwaitingAck)
		require.NoError(t, <-done)
	})
}

func TestBridgeSocketPathHonorsAbsoluteRuntimeVarsAndIgnoresRelative(t *testing.T) {
	xdgRun := testutil.ShortTempDir(t, "br-xdg-")
	t.Setenv(accountpaths.RuntimeDirEnv, "relative/runtime")
	t.Setenv("XDG_RUNTIME_DIR", xdgRun)

	dir, sock, err := BridgeSocketPath("0123456789abcdef")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(xdgRun, "leapmux", "ssh"), dir)
	assert.Equal(t, filepath.Join(xdgRun, "leapmux", "ssh", "b-0123456789abcdef.sock"), sock)

	explicitRun := testutil.ShortTempDir(t, "br-exp-")
	t.Setenv(accountpaths.RuntimeDirEnv, explicitRun)
	dir, sock, err = BridgeSocketPath("0123456789abcdef")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(explicitRun, "ssh"), dir)
	assert.Equal(t, filepath.Join(explicitRun, "ssh", "b-0123456789abcdef.sock"), sock)
}

func TestWakeOrSpawnDetachedWorker_RestartWorker(t *testing.T) {
	home := testutil.ShortTempDir(t, "rb-restart-")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))

	hubKey := "abcdef0123456789"
	env := BootstrapEnvelope{
		HubKey:          hubKey,
		WorkerName:      "devbox",
		RegistrationKey: "reg-key-1",
		TransportMode:   BridgeTransportDirect,
		DirectHubURL:    "https://hub.example.test",
	}
	dataDir, err := RemoteDataDirPath(env)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dataDir)
	})

	regFn := func(_ context.Context, _ *hubtransport.Endpoint, _ workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
		return &workerhub.RegistrationResult{WorkerID: "wrk-restart", AuthToken: "tok-1"}, nil
	}

	// 1. Start initial detached worker.
	initJSON, err := json.Marshal(env)
	require.NoError(t, err)
	var initOut bytes.Buffer
	require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(initJSON, '\n')), &initOut, RemoteBridgeOptions{
		WorkerCommand:         helperWorkerCommand(t),
		RegisterFunc:          regFn,
		StartupObserveTimeout: 10 * time.Second,
	}))
	obsBefore, err := lifecycle.Observe(context.Background(), dataDir)
	require.NoError(t, err)
	require.Equal(t, lifecycle.ProcessRunning, obsBefore.Process.State)
	require.NotNil(t, obsBefore.Process.PID)
	require.Positive(t, *obsBefore.Process.PID)

	// 2. RestartWorker=true stops the old daemon and spawns a new PID while
	// preserving registration credentials.
	restartEnv := env
	restartEnv.RegistrationKey = ""
	restartEnv.RestartWorker = true
	restartJSON, err := json.Marshal(restartEnv)
	require.NoError(t, err)
	var restartOut bytes.Buffer
	require.NoError(t, RunRemoteBridge(context.Background(), bytes.NewReader(append(restartJSON, '\n')), &restartOut, RemoteBridgeOptions{
		WorkerCommand:         helperWorkerCommand(t),
		StartupObserveTimeout: 10 * time.Second,
	}))
	var reply BridgeSingleShotReply
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(restartOut.Bytes()), &reply))
	assert.True(t, reply.OK)
	assert.Equal(t, "wrk-restart", reply.WorkerID)
	assert.True(t, reply.ReusedState)

	obsAfter, err := lifecycle.Observe(context.Background(), dataDir)
	require.NoError(t, err)
	assert.Equal(t, lifecycle.ProcessRunning, obsAfter.Process.State)
	require.NotNil(t, obsAfter.Process.PID)
	assert.Positive(t, *obsAfter.Process.PID)
	assert.NotEqual(t, *obsBefore.Process.PID, *obsAfter.Process.PID, "RestartWorker must replace the running worker PID")
}

func TestRemoteLifecycleRefusesInterveningWorker(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	dir := testutil.ShortTempDir(t, "reviewed-")
	opts := RemoteBridgeOptions{WorkerCommand: helperWorkerCommand(t), StartupObserveTimeout: 10 * time.Second, StopTimeout: 10 * time.Second}
	paths, err := lifecycle.PathsFor(dir)
	require.NoError(t, err)
	env := BootstrapEnvelope{HubKey: "abcdef0123456789", TransportMode: BridgeTransportDirect}
	ctx := testutil.WallClockContext(t)
	t.Cleanup(func() { _, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, dir) })
	require.NoError(t, wakeOrSpawnDetachedWorker(ctx, env, paths.DataDir, paths, opts))
	old, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	require.NoError(t, err)
	env.RestartWorker = true
	require.NoError(t, wakeOrSpawnDetachedWorker(ctx, env, paths.DataDir, paths, opts))
	current, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	require.NoError(t, err)
	require.NotEqual(t, old.AttemptID, current.AttemptID)
	reply := ReviewedLifecycleRequest{Action: "restart", AttemptID: old.AttemptID, WorkerID: "worker", ReviewID: strings.Repeat("1", 32)}.apply(ctx, paths.DataDir)
	assert.Equal(t, "stale", reply.Outcome)
	after, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	require.NoError(t, err)
	assert.Equal(t, current.AttemptID, after.AttemptID, "a stale review must preserve the intervening Worker")
}

func TestReviewedRemoteStopWaitsForProcessExitAfterRuntimeRelease(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	ctx := testutil.WallClockContext(t)
	paths, err := lifecycle.PathsFor(filepath.Join(testutil.ShortTempDir(t, "review-wait-"), "worker"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(paths.DataDir, 0o700))
	cfg := &workerconfig.Config{DataDir: paths.DataDir}
	state := &workerconfig.State{}
	_, _, err = state.EnsureCompositeKeypair()
	require.NoError(t, err)
	state.WorkerID, state.AuthToken, state.HubURL = "worker", "fixture-token", "https://hub.example.test"
	require.NoError(t, cfg.SaveState(state))
	exitRead, exitWrite, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = exitWrite.Close() }()
	defer func() { _ = exitRead.Close() }()
	releasedRead, releasedWrite, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = releasedRead.Close() }()
	defer func() { _ = releasedWrite.Close() }()
	cmd := helperWorkerCommand(t, "LEAPMUX_TEST_BRIDGE_HELPER_REVIEWED_STOP=1")(paths.DataDir, "", "", "")
	cmd.ExtraFiles = []*os.File{exitRead, releasedWrite}
	require.NoError(t, cmd.Start())
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	require.NoError(t, exitRead.Close())
	require.NoError(t, releasedWrite.Close())
	require.Eventually(t, func() bool {
		status, err := lifecycle.Observe(ctx, paths.DataDir)
		return err == nil && matchesWorker(status, state, cmd.Process.Pid)
	}, 5*time.Second, 10*time.Millisecond)
	record, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	require.NoError(t, err)
	outcome := make(chan ReviewedLifecycleReply, 1)
	go func() {
		outcome <- (ReviewedLifecycleRequest{WorkerID: state.WorkerID, AttemptID: record.AttemptID, ReviewID: strings.Repeat("1", 32), Action: "stop"}).apply(ctx, paths.DataDir)
	}()
	require.NoError(t, releasedRead.SetReadDeadline(time.Now().Add(5*time.Second)))
	var marker [1]byte
	_, err = io.ReadFull(releasedRead, marker[:])
	require.NoError(t, err)
	require.Equal(t, byte(1), marker[0])
	require.NoError(t, lifecycle.WaitForRuntimeRelease(ctx, paths))
	select {
	case result := <-outcome:
		t.Fatalf("reported %s while the original process still held its exit pipe", result.Outcome)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, exitWrite.Close())
	// Reap promptly so platforms that observe the exited PID through kqueue
	// or pidfd both see the same completed process.
	require.NoError(t, cmd.Wait())
	select {
	case result := <-outcome:
		require.Equal(t, "stopped", result.Outcome)
	case <-ctx.Done():
		t.Fatal("the stop did not return after the observed exit")
	}
}

func TestReviewedPromotionSelectionRefusesChangedRouteAndRestart(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	ctx := testutil.WallClockContext(t)
	for _, mode := range []BridgeTransportMode{BridgeTransportDirect, BridgeTransportBridge} {
		t.Run(string(mode), func(t *testing.T) {
			for _, reason := range []string{"appears", "replaced"} {
				t.Run(reason, func(t *testing.T) {
					env := BootstrapEnvelope{HubKey: "aabb001122334455", RemoteDataDir: testutil.ShortTempDir(t, "promotion-race-"), DirectHubURL: "https://hub.example.test", TransportMode: mode}
					dir, err := RemoteDataDirPath(env)
					require.NoError(t, err)
					require.NoError(t, os.MkdirAll(dir, 0o700))
					paths, err := lifecycle.PathsFor(dir)
					require.NoError(t, err)
					launch := helperWorkerCommand(t)
					opts := RemoteBridgeOptions{WorkerCommand: launch, StartupObserveTimeout: 5 * time.Second, StopTimeout: 3 * time.Second}
					require.NoError(t, wakeOrSpawnDetachedWorker(ctx, env, paths.DataDir, paths, opts))
					t.Cleanup(func() { _, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, paths.DataDir) })
					record, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
					require.NoError(t, err)
					cfg := &workerconfig.Config{DataDir: paths.DataDir}
					state := &workerconfig.State{WorkerID: "original", AuthToken: "fixture", HubURL: env.DirectHubURL}
					require.NoError(t, cfg.SaveState(state))
					socketDir, socket, err := BridgeSocketPath(env.HubKey)
					require.NoError(t, err)
					_, cleanup, err := bindAndSwapBridgeSocket(ctx, socketDir, socket)
					require.NoError(t, err)
					defer cleanup()
					initialSocket, err := os.Stat(socket)
					require.NoError(t, err)
					path := promotionPath(paths.DataDir, env.HubKey)
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
					env.PromotionIdentity = "absent"
					if reason == "replaced" {
						require.NoError(t, atomicfile.WriteFile(path, []byte("original promotion"), 0o700))
						before, err := os.Stat(path)
						require.NoError(t, err)
						env.PromotionIdentity, err = promotionIdentity(before)
						require.NoError(t, err)
					}
					require.NoError(t, atomicfile.WriteFile(path, []byte("different promotion"), 0o700))
					env.TransportMode = "refresh_" + mode
					env.RestartWorker = true
					var launches, registrations int
					opts.WorkerCommand = func(dir, name, encryption, config string) *exec.Cmd {
						launches++
						return launch(dir, name, encryption, config)
					}
					opts.RegisterFunc = func(context.Context, *hubtransport.Endpoint, workerhub.RegistrationOptions) (*workerhub.RegistrationResult, error) {
						registrations++
						return nil, errors.New("must preserve the old registration")
					}
					for _, reset := range []bool{false, true} {
						env.ResetStaleRegistration = reset
						env.RegistrationKey = "fixture-registration"
						env.ExpectedResetWorkerID = ""
						if reset {
							env.ExpectedResetWorkerID = state.WorkerID
						} else {
							env.DirectHubURL = "https://other-hub.example.test"
						}
						raw, err := json.Marshal(env)
						require.NoError(t, err)
						func() {
							input, keepOpen := io.Pipe()
							defer func() { _ = input.Close(); _ = keepOpen.Close() }()
							stdin := struct {
								io.Reader
								io.Closer
							}{io.MultiReader(bytes.NewReader(append(raw, '\n')), input), input}
							err = RunRemoteBridge(ctx, stdin, io.Discard, opts)
						}()
						require.ErrorIs(t, err, ErrHostChanged)
					}
					require.NoError(t, env.decodeTransport())
					require.ErrorIs(t, wakeOrSpawnDetachedWorker(ctx, env, paths.DataDir, paths, opts), ErrHostChanged)
					status, err := lifecycle.Observe(ctx, paths.DataDir)
					require.NoError(t, err)
					require.Equal(t, record.AttemptID, *status.Attempt.ID)
					require.Equal(t, record.PID, *status.Process.PID)
					latest, err := cfg.LoadState()
					require.NoError(t, err)
					require.Equal(t, state, latest)
					keptSocket, err := os.Stat(socket)
					require.NoError(t, err)
					require.True(t, os.SameFile(initialSocket, keptSocket))
					require.Zero(t, launches)
					require.Zero(t, registrations)
				})
			}
		})
	}
}

func TestReviewedPromotionPublicationFailurePreservesRunningReplacement(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	ctx := testutil.WallClockContext(t)
	env := BootstrapEnvelope{HubKey: "0102030405060708", RemoteDataDir: testutil.ShortTempDir(t, "promotion-write-"), TransportMode: BridgeTransportDirect}
	dir, err := RemoteDataDirPath(env)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	paths, err := lifecycle.PathsFor(dir)
	require.NoError(t, err)
	promoted := promotionPath(paths.DataDir, env.HubKey)
	parent := filepath.Dir(promoted)
	require.NoError(t, os.MkdirAll(parent, 0o700))
	const original = "original executable"
	require.NoError(t, atomicfile.WriteFile(promoted, []byte(original), 0o700))
	a, err := os.Stat(promoted)
	require.NoError(t, err)
	identity, err := promotionIdentity(a)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(parent, 0o500))
	t.Cleanup(func() { require.NoError(t, os.Chmod(parent, 0o700)) })
	probe, err := os.CreateTemp(parent, ".publication-probe-")
	if err == nil {
		require.NoError(t, probe.Close())
		require.NoError(t, os.Remove(probe.Name()))
		t.Skip("the test account can write to a read-only directory")
	}
	require.ErrorIs(t, err, os.ErrPermission)

	launch := helperWorkerCommand(t)
	opts := RemoteBridgeOptions{WorkerCommand: launch, StartupObserveTimeout: 5 * time.Second, StopTimeout: 5 * time.Second}
	require.NoError(t, wakeOrSpawnDetachedWorker(ctx, env, paths.DataDir, paths, opts))
	t.Cleanup(func() { _, _ = lifecycle.Stop(context.Background(), lifecycle.RoleWorker, paths.DataDir) })
	old, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	require.NoError(t, err)

	var launches int
	opts.WorkerCommand = func(dir, name, encryption, config string) *exec.Cmd {
		launches++
		return launch(dir, name, encryption, config)
	}
	env.TransportMode = "refresh_direct"
	env.RestartWorker = true
	env.PromotionIdentity = identity
	require.NoError(t, env.decodeTransport())
	err = wakeOrSpawnDetachedWorker(ctx, env, paths.DataDir, paths, opts)
	require.ErrorContains(t, err, "the Worker started on the new build but reconnect still selects the old build")
	require.Equal(t, 1, launches)
	current, err := lifecycle.Observe(ctx, paths.DataDir)
	require.NoError(t, err)
	require.Equal(t, lifecycle.ProcessRunning, current.Process.State)
	require.NotEqual(t, old.PID, *current.Process.PID)
	require.NotEqual(t, old.AttemptID, *current.Attempt.ID)
	stillA, err := os.Stat(promoted)
	require.NoError(t, err)
	require.True(t, os.SameFile(a, stillA))
	data, err := os.ReadFile(promoted)
	require.NoError(t, err)
	require.Equal(t, original, string(data))
}
