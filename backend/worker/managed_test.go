package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"weak"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/worker/browser"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/worker/busywork"
)

func testHubEndpoint(t *testing.T, rawURL string) *hubtransport.Endpoint {
	t.Helper()
	ep, err := hubtransport.New(rawURL)
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)
	return ep
}

func assertLeaseAvailable(t *testing.T, dataDir string) {
	t.Helper()
	canonical, err := lifecycle.CanonicalDir(dataDir)
	require.NoError(t, err)
	lease, err := lifecycle.AcquireDirectory(
		lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, canonical),
		lifecycle.RoleWorker,
		canonical,
	)
	require.NoError(t, err, "DirectoryLease must be released after failure or stop")
	require.NoError(t, lease.Close())
}

func stubManagedRun(
	onStart func(ctx context.Context, cfg RunConfig) error,
) func(context.Context, RunConfig) error {
	return func(ctx context.Context, cfg RunConfig) error {
		defer func() {
			if cfg.Directory != nil {
				_ = cfg.Directory.Close()
			}
		}()
		if onStart != nil {
			return onStart(ctx, cfg)
		}
		if cfg.OnReady != nil {
			cfg.OnReady()
		}
		<-ctx.Done()
		return nil
	}
}

func TestStartManaged_FirstRegistrationAndWarmRestart(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	ep := testHubEndpoint(t, "https://hub.example.test")

	var mintCalls atomic.Int32
	var capturedRunCfg RunConfig
	deps := defaultManagedDeps()
	deps.register = func(_ context.Context, _ *hubtransport.Endpoint, opts hub.RegistrationOptions) (*hub.RegistrationResult, error) {
		assert.Equal(t, "reg-key-1", opts.RegistrationKey)
		assert.Equal(t, managedRegistrationTimeout, opts.Deadline)
		assert.NotEmpty(t, opts.AttemptID)
		assert.NotNil(t, opts.Keys)
		return &hub.RegistrationResult{WorkerID: "wrk-1", AuthToken: "tok-1"}, nil
	}
	deps.run = stubManagedRun(func(ctx context.Context, cfg RunConfig) error {
		capturedRunCfg = cfg
		if cfg.OnBusyWorkInspector != nil {
			cfg.OnBusyWorkInspector(func(context.Context) busywork.Snapshot {
				return busywork.Snapshot{
					Agents: []busywork.Agent{{TabID: "tab-1", Title: "Coding"}},
				}
			})
		}
		if cfg.OnReady != nil {
			cfg.OnReady()
		}
		<-ctx.Done()
		return nil
	})

	inst, err := startManaged(context.Background(), ManagedConfig{
		InstanceID:  "first",
		DataDir:     dataDir,
		HubEndpoint: ep,
		Name:        "my-laptop",
		ControlCLI:  "/usr/local/bin/leapmux",
		SshEnabled:  true,
		MintRegistrationKey: func(context.Context) (string, error) {
			mintCalls.Add(1)
			return "reg-key-1", nil
		},
	}, deps)
	require.NoError(t, err)
	assert.Equal(t, int32(1), mintCalls.Load())
	assert.Equal(t, "wrk-1", inst.WorkerID())
	require.Equal(t, "first", capturedRunCfg.WorkerControl.AttemptID)
	require.Equal(t, leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, capturedRunCfg.WorkerControl.LaunchKind)
	assert.Equal(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, capturedRunCfg.EncryptionMode)
	assert.True(t, capturedRunCfg.UseLoginShell, "managed Worker must wrap agent launches in the user's login shell")
	assert.True(t, capturedRunCfg.SshEnabled)
	wake := capturedRunCfg.ReconnectWake
	require.NotNil(t, wake)
	(*ManagedInstance)(nil).WakeReconnect()
	var senders sync.WaitGroup
	for range 32 {
		senders.Go(inst.WakeReconnect)
	}
	senders.Wait()
	require.Len(t, wake, 1)
	<-wake
	inst.WakeReconnect()
	require.Len(t, wake, 1)
	<-wake
	assert.Equal(t, modelcatalog.DefaultSettings(), capturedRunCfg.ModelCatalog)
	assert.True(t, capturedRunCfg.Browser.Enabled, "the Desktop's local Worker allows browser tabs")
	assert.True(t, capturedRunCfg.Browser.Window, "the Desktop's local Worker runs on the user's machine, so its browser has windows")
	wantBrowser := browser.DefaultSettings()
	wantBrowser.Window = true
	assert.Equal(t, wantBrowser, capturedRunCfg.Browser)
	assert.Equal(t, "/usr/local/bin/leapmux", capturedRunCfg.ControlCLI)

	busy := inst.InspectBusyWork(context.Background())
	require.Len(t, busy.Agents, 1)
	assert.Equal(t, "tab-1", busy.Agents[0].TabID)

	// Verify credentials.json was persisted with 0600 permissions and pending-registration.json removed.
	wcfg := &workerconfig.Config{DataDir: dataDir}
	info, err := os.Stat(wcfg.StatePath())
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	_, pendingStatErr := os.Stat(wcfg.PendingPath())
	assert.True(t, os.IsNotExist(pendingStatErr))

	// Contention while running fails with ErrDirectoryInUse.
	_, contentionErr := startManaged(context.Background(), ManagedConfig{
		DataDir:     dataDir,
		HubEndpoint: ep,
	}, deps)
	require.ErrorIs(t, contentionErr, lifecycle.ErrDirectoryInUse)

	// Concurrent WakeReconnect, Stop and Wait calls release the lease without blocking.
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(inst.WakeReconnect)
		wg.Go(func() {
			assert.NoError(t, inst.Stop())
		})
	}
	wg.Go(func() {
		assert.NoError(t, inst.Wait())
	})
	wg.Wait()
	assertLeaseAvailable(t, dataDir)

	// Leave a stale pending-registration.json with valid credentials.json and warm restart:
	// must NOT call MintRegistrationKey, must reuse credentials.json, and must delete leftover pending.
	leftover := &workerconfig.PendingRegistration{
		AttemptID: "0123456789abcdef0123456789abcdef",
		HubURL:    ep.URL(),
		RegKey:    "stale-key",
	}
	_, err = leftover.GenerateKeypair()
	require.NoError(t, err)
	require.NoError(t, wcfg.SavePendingRegistration(leftover))

	inst2, err := startManaged(context.Background(), ManagedConfig{
		InstanceID:  "second",
		DataDir:     dataDir,
		HubEndpoint: ep,
		MintRegistrationKey: func(context.Context) (string, error) {
			t.Fatal("warm restart must not mint a new registration key")
			return "", nil
		},
	}, deps)
	require.NoError(t, err)
	assert.Equal(t, "wrk-1", inst2.WorkerID())
	require.Equal(t, "second", capturedRunCfg.WorkerControl.AttemptID)
	require.NotNil(t, capturedRunCfg.ReconnectWake)
	assert.NotEqual(t, wake, capturedRunCfg.ReconnectWake)
	select {
	case <-wake:
	default:
	}
	inst.WakeReconnect()
	inst.WakeReconnect()
	assert.Empty(t, wake)
	assert.Empty(t, capturedRunCfg.ReconnectWake)
	inst2.WakeReconnect()
	assert.Len(t, capturedRunCfg.ReconnectWake, 1)
	_, pendingStatErr = os.Stat(wcfg.PendingPath())
	assert.True(t, os.IsNotExist(pendingStatErr), "leftover pending-registration.json must be removed when credentials.json is valid")
	require.NoError(t, inst2.Stop())
	assertLeaseAvailable(t, dataDir)
}

func TestStartManaged_PendingRegistrationRecoveryAndRefusals(t *testing.T) {
	t.Parallel()

	t.Run("recovers existing pending-registration.json without re-minting", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")
		wcfg := &workerconfig.Config{DataDir: dataDir}
		pending := &workerconfig.PendingRegistration{
			AttemptID: "abcdef0123456789abcdef0123456789",
			HubURL:    ep.URL(),
			RegKey:    "pending-key-1",
		}
		_, err := pending.GenerateKeypair()
		require.NoError(t, err)
		require.NoError(t, wcfg.SavePendingRegistration(pending))

		deps := defaultManagedDeps()
		deps.register = func(_ context.Context, _ *hubtransport.Endpoint, opts hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			assert.Equal(t, pending.AttemptID, opts.AttemptID)
			assert.Equal(t, pending.RegKey, opts.RegistrationKey)
			return &hub.RegistrationResult{WorkerID: "wrk-recovered", AuthToken: "tok-rec"}, nil
		}
		deps.run = stubManagedRun(nil)

		inst, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				t.Fatal("pending recovery must not mint a key")
				return "", nil
			},
		}, deps)
		require.NoError(t, err)
		assert.Equal(t, "wrk-recovered", inst.WorkerID())
		require.NoError(t, inst.Stop())
	})

	for _, code := range []connect.Code{connect.CodeUnauthenticated, connect.CodeFailedPrecondition} {
		t.Run("pending refused with "+code.String()+" removes pending, revokes key, and mints fresh", func(t *testing.T) {
			t.Parallel()
			dataDir := t.TempDir()
			ep := testHubEndpoint(t, "https://hub.example.test")
			wcfg := &workerconfig.Config{DataDir: dataDir}
			pending := &workerconfig.PendingRegistration{
				AttemptID: "abcdef0123456789abcdef0123456789",
				HubURL:    ep.URL(),
				RegKey:    "expired-pending-key",
			}
			_, err := pending.GenerateKeypair()
			require.NoError(t, err)
			require.NoError(t, wcfg.SavePendingRegistration(pending))

			var revoked []string
			var mintCalls int
			deps := defaultManagedDeps()
			deps.register = func(_ context.Context, _ *hubtransport.Endpoint, opts hub.RegistrationOptions) (*hub.RegistrationResult, error) {
				if opts.RegistrationKey == "expired-pending-key" {
					return nil, fmt.Errorf("%w: %w", hub.ErrRegistrationRefused, connect.NewError(code, "refused"))
				}
				assert.Equal(t, "fresh-key-2", opts.RegistrationKey)
				return &hub.RegistrationResult{WorkerID: "wrk-fresh", AuthToken: "tok-fresh"}, nil
			}
			deps.run = stubManagedRun(nil)

			inst, err := startManaged(context.Background(), ManagedConfig{
				DataDir:     dataDir,
				HubEndpoint: ep,
				MintRegistrationKey: func(context.Context) (string, error) {
					mintCalls++
					return "fresh-key-2", nil
				},
				RevokeRegistrationKey: func(_ context.Context, key string) error {
					revoked = append(revoked, key)
					return nil
				},
			}, deps)
			require.NoError(t, err)
			assert.Equal(t, "wrk-fresh", inst.WorkerID())
			assert.Equal(t, 1, mintCalls)
			assert.Equal(t, []string{"expired-pending-key"}, revoked)
			require.NoError(t, inst.Stop())
		})
	}

	t.Run("pending refused with CodeResourceExhausted revokes key and returns immediately without second mint", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")
		wcfg := &workerconfig.Config{DataDir: dataDir}
		pending := &workerconfig.PendingRegistration{
			AttemptID: "abcdef0123456789abcdef0123456789",
			HubURL:    ep.URL(),
			RegKey:    "cap-key",
		}
		_, err := pending.GenerateKeypair()
		require.NoError(t, err)
		require.NoError(t, wcfg.SavePendingRegistration(pending))

		var revoked []string
		deps := defaultManagedDeps()
		deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			return nil, fmt.Errorf("%w: %w", hub.ErrRegistrationRefused, connect.NewError(connect.CodeResourceExhausted, "worker limit reached"))
		}
		deps.run = stubManagedRun(nil)

		_, err = startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				t.Fatal("CodeResourceExhausted must not trigger a second mint")
				return "", nil
			},
			RevokeRegistrationKey: func(_ context.Context, key string) error {
				revoked = append(revoked, key)
				return nil
			},
		}, deps)
		require.ErrorIs(t, err, hub.ErrRegistrationRefused)
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
		assert.Equal(t, []string{"cap-key"}, revoked)
		_, statErr := os.Stat(wcfg.PendingPath())
		assert.True(t, os.IsNotExist(statErr), "pending-registration.json must be removed on permanent refusal")
		assertLeaseAvailable(t, dataDir)
	})

	t.Run("transient error retains pending-registration.json and does not revoke key", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")
		wcfg := &workerconfig.Config{DataDir: dataDir}

		deps := defaultManagedDeps()
		deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			return nil, errors.New("connection reset by peer")
		}
		deps.run = stubManagedRun(nil)

		_, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				return "transient-key", nil
			},
			RevokeRegistrationKey: func(_ context.Context, key string) error {
				t.Fatalf("transient error must not revoke key %q", key)
				return nil
			},
		}, deps)
		require.Error(t, err)
		loaded, loadErr := wcfg.LoadPendingRegistration()
		require.NoError(t, loadErr)
		require.NotNil(t, loaded, "pending-registration.json must survive transient error")
		assert.Equal(t, "transient-key", loaded.RegKey)
		assertLeaseAvailable(t, dataDir)
	})

	t.Run("SavePendingRegistration local error revokes freshly minted key and closes lease", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")

		var revoked []string
		deps := defaultManagedDeps()
		deps.savePending = func(*workerconfig.Config, *workerconfig.PendingRegistration) error {
			return errors.New("disk full")
		}
		deps.run = stubManagedRun(nil)

		_, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				return "unsaved-key", nil
			},
			RevokeRegistrationKey: func(_ context.Context, key string) error {
				revoked = append(revoked, key)
				return nil
			},
		}, deps)
		require.ErrorContains(t, err, "disk full")
		assert.Equal(t, []string{"unsaved-key"}, revoked)
		assertLeaseAvailable(t, dataDir)
	})
}

func TestStartManaged_CancelBeforeAndDuringOnReadyReleasesLease(t *testing.T) {
	t.Parallel()

	t.Run("caller ctx cancel before OnReady stops worker.Run and releases DirectoryLease", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")

		entered := make(chan struct{})
		exited := make(chan struct{})
		deps := defaultManagedDeps()
		deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			return &hub.RegistrationResult{WorkerID: "wrk-cancel-1", AuthToken: "tok-1"}, nil
		}
		deps.run = stubManagedRun(func(ctx context.Context, _ RunConfig) error {
			close(entered)
			<-ctx.Done()
			close(exited)
			return nil
		})

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-entered
			cancel()
		}()

		_, err := startManaged(ctx, ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				return "k1", nil
			},
		}, deps)
		require.ErrorIs(t, err, context.Canceled)
		<-exited
		assertLeaseAvailable(t, dataDir)
	})

	t.Run("caller ctx canceled concurrently with OnReady still stops worker.Run and releases DirectoryLease", func(t *testing.T) {
		t.Parallel()
		ep := testHubEndpoint(t, "https://hub.example.test")

		// Run enough iterations with both readyCh and ctx.Done closed before
		// select enters so Go's pseudo-random select hits case <-readyCh with
		// ctx.Err() != nil as well as case <-ctx.Done.
		for i := range 32 {
			dataDir := t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			bothReady := make(chan struct{})
			runStopped := atomic.Bool{}
			deps := defaultManagedDeps()
			deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
				return &hub.RegistrationResult{WorkerID: fmt.Sprintf("wrk-cancel-2-%d", i), AuthToken: "tok-2"}, nil
			}
			deps.beforeSelect = func() {
				<-bothReady
			}
			deps.run = stubManagedRun(func(runCtx context.Context, cfg RunConfig) error {
				cancel()
				if cfg.OnReady != nil {
					cfg.OnReady()
				}
				close(bothReady)
				<-runCtx.Done()
				runStopped.Store(true)
				return nil
			})

			_, err := startManaged(ctx, ManagedConfig{
				DataDir:     dataDir,
				HubEndpoint: ep,
				MintRegistrationKey: func(context.Context) (string, error) {
					return "k2", nil
				},
			}, deps)
			require.ErrorIs(t, err, context.Canceled)
			assert.True(t, runStopped.Load(), "worker.Run must be stopped and joined before StartManaged returns")
			assertLeaseAvailable(t, dataDir)
		}
	})
}

func TestStartManaged_DeregisterClearsStateAndErrKeysRefusedRetainsState(t *testing.T) {
	t.Parallel()

	t.Run("Hub OnDeregister clears credentials.json and invokes caller callback", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")
		wcfg := &workerconfig.Config{DataDir: dataDir}

		var callerDeregistered atomic.Bool
		triggerDeregister := make(chan struct{})
		deps := defaultManagedDeps()
		deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			return &hub.RegistrationResult{WorkerID: "wrk-dereg", AuthToken: "tok-dereg"}, nil
		}
		deps.run = stubManagedRun(func(ctx context.Context, cfg RunConfig) error {
			if cfg.OnReady != nil {
				cfg.OnReady()
			}
			select {
			case <-triggerDeregister:
				return cfg.OnDeregister()
			case <-ctx.Done():
				return nil
			}
		})

		inst, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				return "k-dereg", nil
			},
			OnDeregister: func() error {
				callerDeregistered.Store(true)
				return nil
			},
		}, deps)
		require.NoError(t, err)
		close(triggerDeregister)
		require.NoError(t, inst.Wait())
		assert.True(t, callerDeregistered.Load())

		st, err := wcfg.LoadState()
		require.NoError(t, err)
		assert.Nil(t, st, "OnDeregister must remove credentials.json")
		assertLeaseAvailable(t, dataDir)
	})

	t.Run("ErrKeysRefused retains credentials.json and returns error from Wait", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		ep := testHubEndpoint(t, "https://hub.example.test")
		wcfg := &workerconfig.Config{DataDir: dataDir}

		triggerRefusal := make(chan struct{})
		deps := defaultManagedDeps()
		deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
			return &hub.RegistrationResult{WorkerID: "wrk-refused", AuthToken: "tok-refused"}, nil
		}
		deps.run = stubManagedRun(func(ctx context.Context, cfg RunConfig) error {
			if cfg.OnReady != nil {
				cfg.OnReady()
			}
			select {
			case <-triggerRefusal:
				return fmt.Errorf("%w: hub key mismatch", hub.ErrKeysRefused)
			case <-ctx.Done():
				return nil
			}
		})

		inst, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				return "k-refuse", nil
			},
		}, deps)
		require.NoError(t, err)
		close(triggerRefusal)
		waitErr := inst.Wait()
		require.ErrorIs(t, waitErr, hub.ErrKeysRefused)

		st, err := wcfg.LoadState()
		require.NoError(t, err)
		require.NotNil(t, st, "ErrKeysRefused must never wipe credentials.json")
		assert.Equal(t, "wrk-refused", st.WorkerID)
		assertLeaseAvailable(t, dataDir)
	})
}

func TestStartManaged_OnDeregisterDoesNotRetainRegistrationClosures(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	ep := testHubEndpoint(t, "https://hub.example.test")

	var capturedOnDeregister func() error
	deps := defaultManagedDeps()
	deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
		return &hub.RegistrationResult{WorkerID: "wrk-gc", AuthToken: "tok-gc"}, nil
	}
	deps.run = stubManagedRun(func(ctx context.Context, cfg RunConfig) error {
		capturedOnDeregister = cfg.OnDeregister
		if cfg.OnReady != nil {
			cfg.OnReady()
		}
		<-ctx.Done()
		return nil
	})

	// Build ManagedConfig inside a helper frame so neither this test's stack
	// frame nor startManaged's retained OnDeregister closure holds the
	// registration-only sentinel after StartManaged returns.
	startAndTrack := func() (*ManagedInstance, weak.Pointer[[64]byte]) {
		sentinel := new([64]byte)
		sentinel[0] = 42
		wp := weak.Make(sentinel)
		inst, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				if sentinel[0] != 42 {
					return "", errors.New("unexpected sentinel")
				}
				return "reg-key-gc", nil
			},
			RevokeRegistrationKey: func(context.Context, string) error {
				_ = sentinel[0]
				return nil
			},
		}, deps)
		require.NoError(t, err)
		return inst, wp
	}

	inst, wp := startAndTrack()
	t.Cleanup(func() { _ = inst.Stop() })
	require.NotNil(t, capturedOnDeregister)

	collected := false
	for range 10 {
		runtime.GC()
		if wp.Value() == nil {
			collected = true
			break
		}
	}
	runtime.KeepAlive(capturedOnDeregister)
	assert.True(t, collected, "runCfg.OnDeregister must not retain ManagedConfig's registration callbacks")
}

func TestStartManaged_CanonicalHubURLComparison(t *testing.T) {
	t.Parallel()

	t.Run("reuses saved state across canonically equivalent Hub URLs", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		wcfg := &workerconfig.Config{DataDir: dataDir}
		saved := &workerconfig.State{
			HubURL:    "https://hub.example.test/api",
			WorkerID:  "wrk-canon",
			AuthToken: "tok-canon",
		}
		_, err := saved.GenerateKeypair()
		require.NoError(t, err)
		require.NoError(t, wcfg.SaveState(saved))

		ep := testHubEndpoint(t, "HTTPS://HUB.EXAMPLE.TEST:443/api/")
		deps := defaultManagedDeps()
		deps.run = stubManagedRun(nil)

		inst, err := startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
			MintRegistrationKey: func(context.Context) (string, error) {
				t.Fatal("canonically equivalent Hub URL must reuse saved state without minting")
				return "", nil
			},
		}, deps)
		require.NoError(t, err)
		assert.Equal(t, "wrk-canon", inst.WorkerID())
		require.NoError(t, inst.Stop())
		assertLeaseAvailable(t, dataDir)
	})

	t.Run("rejects saved state whose Hub URL subpath differs", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		wcfg := &workerconfig.Config{DataDir: dataDir}
		saved := &workerconfig.State{
			HubURL:    "https://hub.example.test/api-a",
			WorkerID:  "wrk-a",
			AuthToken: "tok-a",
		}
		_, err := saved.GenerateKeypair()
		require.NoError(t, err)
		require.NoError(t, wcfg.SaveState(saved))

		ep := testHubEndpoint(t, "https://hub.example.test/api-b")
		deps := defaultManagedDeps()
		deps.run = stubManagedRun(nil)

		_, err = startManaged(context.Background(), ManagedConfig{
			DataDir:     dataDir,
			HubEndpoint: ep,
		}, deps)
		require.ErrorContains(t, err, "belongs to Hub")
		assertLeaseAvailable(t, dataDir)
	})
}
