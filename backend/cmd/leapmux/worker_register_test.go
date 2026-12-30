package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/notifier"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// registerEnv is a REAL connector service over a real store, plus the
// store handle the assertions read and the failure controls tests apply
// around the real handlers.
type registerEnv struct {
	url                   string
	key                   string
	store                 store.Store
	connector             *service.WorkerConnectorService
	management            *service.WorkerManagementService
	server                *httptest.Server
	dropRegisterResponse  atomic.Bool
	registrationCommitted chan struct{}
	releaseResponse       chan struct{}
	releaseOnce           sync.Once
	holdDeregister        atomic.Bool
	deregisterReceived    chan struct{}

	// front, when set, answers each request in place of the Hub, as a reverse
	// proxy in front of it can. It calls hub to reach the real handlers.
	front atomic.Pointer[func(w http.ResponseWriter, r *http.Request, hub http.Handler)]

	// Middleware can refuse a request or hold its response after the real
	// registration transaction commits.
	registerCalls        atomic.Int32
	deregisterCalls      atomic.Int32
	refuseDeregisterWith connect.Code
	transportFailure     bool
}

// These routes select the protocol operations the fixture controls.
const (
	registerPath   = "/leapmux.v1.WorkerConnectorService/Register"
	deregisterPath = "/leapmux.v1.WorkerConnectorService/DeregisterSelf"
)

// startRegisterEnv wires the REAL WorkerConnectorService -- the
// register command's contract is with the real handlers: the durable
// attempt, the consumed key, and the recovery protocol -- and mints one
// registration key.
func startRegisterEnv(t *testing.T) *registerEnv {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	env := serveRegisterEnv(t, st, "")
	env.key = mintRegistrationFixtureKey(t, st)
	return env
}

// serveRegisterEnv creates fresh protocol state over the supplied store. An
// address preserves the Hub endpoint across an actual listener/store restart.
func serveRegisterEnv(t *testing.T, st store.Store, address string) *registerEnv {
	t.Helper()

	wMgr := workermgr.New(service.NewWorkerReachAuthorizer(st))
	cMgr := channelmgr.New(0)
	pendingReqs := workermgr.NewPendingRequests(func() time.Duration { return 30 * time.Second })
	notif := notifier.New(wMgr, pendingReqs, func() time.Duration { return 30 * time.Second })
	approvals := servicetest.RegistrationApprovals()
	connector := service.NewWorkerConnectorService(service.WorkerConnectorServiceDeps{Hasher: hubtestutil.TestSecretHasher(),
		Store:             st,
		WorkerManager:     wMgr,
		ChannelManager:    cMgr,
		PendingRequests:   pendingReqs,
		Notifier:          notif,
		QueuePool:         sendq.NewMaxBytesPoolForTest(),
		Clock:             quartz.NewReal(),
		DeregisterEffects: service.NewWorkerDeregisterEffects(nil, notif, nil),
		Notices:           servicetest.CredentialNotices(),
		Approvals:         approvals,
	})
	management := service.NewWorkerManagementService(st, hubtestutil.TestSecretHasher(), wMgr, nil, mail.NewStubSender(), mail.Renderer{}, servicetest.NewSettingsManager(t, st), approvals)

	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, connector)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	env := &registerEnv{store: st, connector: connector, management: management, registrationCommitted: make(chan struct{}, 1), releaseResponse: make(chan struct{}), deregisterReceived: make(chan struct{}, 1)}
	connectorHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if front := env.front.Load(); front != nil {
			(*front)(w, r, mux)
			return
		}
		if r.URL.Path == registerPath {
			env.registerCalls.Add(1)
			if env.dropRegisterResponse.Load() {
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, r)
				select {
				case env.registrationCommitted <- struct{}{}:
				default:
				}
				<-env.releaseResponse
				return
			}
		}
		if r.URL.Path == deregisterPath {
			env.deregisterCalls.Add(1)
			if env.holdDeregister.Load() {
				env.deregisterReceived <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-env.releaseResponse:
				}
				return
			}
			if env.transportFailure {
				// A connection that dies mid-request is the transport
				// failure the credentials must survive.
				hj, ok := w.(http.Hijacker)
				if ok {
					if conn, _, hijackErr := hj.Hijack(); hijackErr == nil {
						_ = conn.Close()
						return
					}
				}
				return
			}
			if env.refuseDeregisterWith != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(int(httpStatusOf(env.refuseDeregisterWith)))
				_, _ = w.Write([]byte(`{"code":"` + env.refuseDeregisterWith.String() + `","message":"injected refusal"}`))
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
	httpServer := httptest.NewUnstartedServer(connectorHandler)
	if address != "" {
		require.NoError(t, httpServer.Listener.Close())
		listener, err := net.Listen("tcp", address)
		require.NoError(t, err)
		httpServer.Listener = listener
	}
	httpServer.Config.Protocols = &http.Protocols{}
	httpServer.Config.Protocols.SetHTTP1(true)
	httpServer.Config.Protocols.SetUnencryptedHTTP2(true)
	httpServer.Start()
	env.url, env.server = httpServer.URL, httpServer
	t.Cleanup(env.stop)
	return env
}

func (e *registerEnv) stop() {
	e.releaseOnce.Do(func() { close(e.releaseResponse) })
	e.server.Close()
}

func mintRegistrationFixtureKey(t *testing.T, st store.Store) string {
	t.Helper()
	admin, adminErr := st.Users().GetFirstAdmin(context.Background())
	require.NoError(t, adminErr)
	key := id.Generate()
	require.NoError(t, st.RegistrationKeys().Create(context.Background(), store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(key),
		ID: id.Generate(), CreatedBy: userid.MustNew(admin.ID), ExpiresAt: time.Now().Add(time.Hour),
	}))
	return key
}

func TestWorkerRegisterRecoversAfterClientAndHubRestart(t *testing.T) {
	ctx := testutil.WallClockContext(t)
	path := filepath.Join(t.TempDir(), "hub.db")
	ks := hubtestutil.TestKeystore(t)
	st, err := sqlite.OpenTestableWithKeystore(path, ks)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	hubtestutil.CreateTestAdmin(t, st)
	env := serveRegisterEnv(t, st, "")
	key := mintRegistrationFixtureKey(t, st)
	env.dropRegisterResponse.Store(true)
	home := t.TempDir()
	t.Setenv("HOME", home)
	// HOME moves the state directory on Unix only. This variable moves it on
	// Windows also, and the child inherits it.
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcessLifecycleCLI$", "--",
		"daemon", "worker", "register", "--hub", env.url, "--registration-key-stdin", "--data-dir", dataDir)
	command.Stdin = strings.NewReader(key)
	command.Env = lifecycleCLIEnvironment(home)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	require.NoError(t, command.Start())
	done := make(chan struct{})
	var commandErr error
	go func() {
		commandErr = command.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		<-done
		if t.Failed() {
			t.Log(output.String())
		}
	})
	select {
	case <-env.registrationCommitted:
	case <-done:
		t.Fatalf("the registering client ended before its commit: %v\n%s", commandErr, output.String())
	case <-ctx.Done():
		t.Fatal("registration never reached the committed-response gate")
	}
	require.NoError(t, command.Process.Kill())
	select {
	case <-done:
		require.Error(t, commandErr)
	case <-ctx.Done():
		t.Fatal("the interrupted registering client did not exit")
	}
	pending, err := cfg.LoadPendingRegistration()
	require.NoError(t, err)
	require.NotNil(t, pending, "the child must publish recovery material before registering")
	assert.NoFileExists(t, cfg.StatePath(), "the withheld response must not reach local credentials")
	committed, err := st.Workers().GetByRegistrationAttemptID(ctx, pending.AttemptID)
	require.NoError(t, err)
	address, hubURL := env.server.Listener.Addr().String(), env.url
	env.stop()
	require.NoError(t, st.Close())
	reopened, err := sqlite.OpenTestableWithKeystore(path, ks)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := serveRegisterEnv(t, reopened, address)
	require.Equal(t, hubURL, restarted.url)
	result := invokeLifecycleWithInput(t, home, strings.NewReader(key), "worker", "register", "--hub", hubURL,
		"--registration-key-stdin", "--data-dir", dataDir)
	require.Equal(t, 0, result.exitCode, result.stdout+result.stderr)
	state, err := cfg.LoadState()
	require.NoError(t, err)
	require.True(t, state.Registered())
	assert.Equal(t, committed.ID, state.WorkerID)
	hubtestutil.RequireWorkerToken(t, reopened, committed.ID, state.AuthToken)
	assert.Equal(t, pending.KeyMaterial, state.KeyMaterial)
	assert.NoFileExists(t, cfg.PendingPath())
	paths, err := lifecycle.PathsFor(dataDir)
	require.NoError(t, err)
	assert.NoFileExists(t, paths.RuntimeRecord, "register must exit without starting the worker")
	page, err := reopened.Workers().ListByUserID(ctx, store.ListWorkersByUserIDParams{
		RegisteredBy: userid.MustNew(committed.RegisteredBy), Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Equal(t, int32(1), env.registerCalls.Load())
	assert.Equal(t, int32(1), restarted.registerCalls.Load(), "the new client must recover the one committed attempt")
}

func TestWorkerRegisterFinishesInterruptedCleanup(t *testing.T) {
	t.Parallel()
	for _, pendingPresent := range []bool{false, true} {
		t.Run(map[bool]string{false: "temporary copies only", true: "pending destination and copies"}[pendingPresent], func(t *testing.T) {
			env, cfg := registerThroughEnv(t)
			state, err := cfg.LoadState()
			require.NoError(t, err)
			if pendingPresent {
				require.NoError(t, cfg.SavePendingRegistration(&config.PendingRegistration{
					AttemptID: "a9a0425886d148f68a8f94716ed47a78", HubURL: env.url, RegKey: env.key, KeyMaterial: state.KeyMaterial,
				}))
			}
			copies := []string{cfg.PendingPath() + ".tmp-a", cfg.PendingPath() + ".tmp-b"}
			for _, path := range copies {
				require.NoError(t, os.WriteFile(path, []byte("private interrupted copy"), 0o600))
			}
			calls := env.registerCalls.Load()
			require.NoError(t, runWorkerRegister(env.key, []string{"--hub", env.url, "--data-dir", cfg.DataDir}))
			assert.Equal(t, calls, env.registerCalls.Load(), "cleanup must make no registration request")
			assert.NoFileExists(t, cfg.PendingPath())
			for _, path := range copies {
				assert.NoFileExists(t, path)
			}
			current, err := cfg.LoadState()
			require.NoError(t, err)
			assert.Equal(t, state, current)
		})
	}
}

func TestWorkerRegisterCleanupPreservesPersistedAppearance(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	require.NoError(t, runWorkerRegister(env.key, []string{
		"--hub", env.url,
		"--data-dir", dataDir,
		"--name", "GPU Box",
		"--icon", "lucide:rocket",
		"--icon-color", "teal",
	}))
	cfg := workerConfigOf(t, dataDir)
	state, err := cfg.LoadState()
	require.NoError(t, err)
	require.NoError(t, cfg.SavePendingRegistration(&config.PendingRegistration{
		AttemptID:   "b1b2425886d148f68a8f94716ed47a99",
		HubURL:      env.url,
		RegKey:      env.key,
		KeyMaterial: state.KeyMaterial,
	}))

	// Re-running register without appearance flags finishes pending cleanup and
	// must preserve the persisted name, icon, and color rather than overwriting
	// them with fresh OS/random defaults.
	require.NoError(t, runWorkerRegister(env.key, []string{"--hub", env.url, "--data-dir", dataDir}))
	assert.NoFileExists(t, cfg.PendingPath())

	sqlDB, err := workerdb.Open(cfg.DBPath(), sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()
	settings, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "GPU Box", settings.DisplayName)
	assert.Equal(t, "lucide:rocket", settings.Icon)
	require.NotNil(t, settings.Color)
	assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, *settings.Color)
}

func TestWorkerRegisterReportsMalformedPendingData(t *testing.T) {
	t.Parallel()
	env, cfg := registerThroughEnv(t)
	data := []byte("{invalid pending JSON")
	require.NoError(t, atomicfile.WriteFileDurable(cfg.PendingPath(), data, 0o600))
	calls := env.registerCalls.Load()
	err := runWorkerRegister(env.key, []string{"--hub", env.url, "--data-dir", cfg.DataDir})
	require.ErrorContains(t, err, "parse the pending registration")
	assert.Equal(t, calls, env.registerCalls.Load())
	preserved, err := os.ReadFile(cfg.PendingPath())
	require.NoError(t, err)
	assert.Equal(t, data, preserved)
}

// --version belongs to the root alone: a credential command refuses it as a
// usage error, before it writes anything.
func TestWorkerRegistrationVersionQueriesHaveNoSideEffects(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"register", "--version"},
		{"register", "--hub", "http://127.0.0.1:1", "--version"},
		{"deregister", "--version"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "must-not-exist")
			command := append([]string{"worker"}, args...)
			command = append(command, "--data-dir", dataDir)
			result := invokeLifecycleCLI(t, t.TempDir(), command...)
			require.Equal(t, cli.ExitUsage, result.exitCode, result.stderr)
			assert.Contains(t, result.stderr, "unknown flag: --version")
			assert.NotContains(t, result.stderr, "panic:")
			assert.NoDirExists(t, dataDir)
		})
	}
}

func TestWorkerRegisterTimeoutValidation(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"0", "-1s", "999999999999999999999h"} {
		t.Run(value, func(t *testing.T) {
			env := startRegisterEnv(t)
			dataDir := filepath.Join(t.TempDir(), "must-not-exist")
			err := runWorkerRegister(env.key, []string{"--hub", env.url, "--data-dir", dataDir, "--timeout", value})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "timeout")
			assert.NotContains(t, err.Error(), "flag provided but not defined")
			assert.NoDirExists(t, dataDir)
			assert.Zero(t, env.registerCalls.Load())
		})
	}
	t.Run("tiny positive timeout keeps pending recovery material", func(t *testing.T) {
		env := startRegisterEnv(t)
		// A fast local reply can win before Windows delivers a short timer.
		// If a request reaches the Hub, withhold its response.
		env.dropRegisterResponse.Store(true)
		dataDir := t.TempDir()
		ctx := testutil.DeadlineContext(t)
		err := runWorkerRegisterWithFiles(ctx, env.key, []string{"--hub", env.url, "--data-dir", dataDir, "--timeout=1ns"}, configuredWorkerRegistrationFiles)
		require.NoError(t, ctx.Err(), "the registration timeout must expire before the test guard")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		cfg := workerConfigOf(t, dataDir)
		pending, err := cfg.LoadPendingRegistration()
		require.NoError(t, err)
		require.NotNil(t, pending)
		assert.NoFileExists(t, cfg.StatePath())
	})
	t.Run("a large representable timeout accepts a successful registration", func(t *testing.T) {
		env := startRegisterEnv(t)
		dataDir := t.TempDir()
		require.NoError(t, runWorkerRegister(env.key, []string{"--hub", env.url, "--data-dir", dataDir, "--timeout=2500000h"}))
		state, err := workerConfigOf(t, dataDir).LoadState()
		require.NoError(t, err)
		require.True(t, state.Registered())
	})
}

// httpStatusOf maps the refusal codes this test injects onto their
// connect HTTP spellings.
func httpStatusOf(code connect.Code) int {
	switch code {
	case connect.CodeUnauthenticated:
		return http.StatusUnauthorized
	default:
		return http.StatusForbidden
	}
}

// workerConfigOf loads the worker configuration of a data directory the
// way the command does.
func workerConfigOf(t *testing.T, dataDir string) *config.Config {
	t.Helper()
	cfg, err := config.Load([]string{"--data-dir", dataDir})
	require.NoError(t, err)
	return cfg
}

// The register command saves complete credentials against the endpoint
// it registered with, cleans the pending record, and refuses a second
// registration of an already-registered machine.
func TestWorkerRegisterSavesCredentials(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()

	args := []string{"--hub", env.url, "--data-dir", dataDir}
	require.NoError(t, runWorkerRegister(env.key, args))

	cfg := workerConfigOf(t, dataDir)
	state, err := cfg.LoadState()
	require.NoError(t, err)
	require.True(t, state.Registered(), "register leaves complete credentials")
	assert.Equal(t, env.url, state.HubURL, "the saved endpoint is the one registered against")
	assert.NoFileExists(t, cfg.PendingPath(), "the pending record is cleaned up")
	assert.True(t, state.HasKeypair(), "the pinned keypair travels into the credentials")

	// The machine is registered; a second register is refused.
	require.Error(t, runWorkerRegister(env.key, args))
}

func TestWorkerRegisterRejectsUnsupportedEncryptionModeBeforeWriting(t *testing.T) {
	for _, mode := range []string{"classic", "post-quantm"} {
		t.Run(mode, func(t *testing.T) {
			env := startRegisterEnv(t)
			t.Setenv("LEAPMUX_WORKER_ENCRYPTION_MODE", mode)
			dataDir := filepath.Join(t.TempDir(), "must-not-exist")
			err := runWorkerRegister(env.key, []string{
				"--hub", env.url,
				"--data-dir", dataDir,
			})
			assert.ErrorContains(t, err, "encryption mode")
			assert.NoDirExists(t, dataDir)
		})
	}
}

// A Hub URL that the transport cannot use is refused before anything is
// written. A pending record for the bad URL would block the corrected
// command as a conflicting attempt.
func TestWorkerRegisterRefusesAnUnusableHubURLBeforeWriting(t *testing.T) {
	t.Parallel()
	for _, hubURL := range []string{"hub.example.com", "ftp://hub.example.com", "http://", "unix:"} {
		t.Run(hubURL, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "must-not-exist")
			err := runWorkerRegister("key", []string{"--hub", hubURL, "--data-dir", dataDir})
			require.Error(t, err)
			assert.Contains(t, err.Error(), hubURL)
			assert.NoDirExists(t, dataDir, "a refused URL must leave no data directory and no pending record")
		})
	}
	t.Run("the corrected command then registers", func(t *testing.T) {
		env := startRegisterEnv(t)
		dataDir := t.TempDir()
		require.Error(t, runWorkerRegister(env.key, []string{"--hub", "hub.example.com", "--data-dir", dataDir}))
		cfg := workerConfigOf(t, dataDir)
		assert.NoFileExists(t, cfg.PendingPath())
		require.NoError(t, runWorkerRegister(env.key, []string{"--hub", env.url, "--data-dir", dataDir}))
		state, err := cfg.LoadState()
		require.NoError(t, err)
		require.True(t, state.Registered())
		assert.Equal(t, env.url, state.HubURL)
	})
}

// A missing or empty endpoint, or an empty key, is a refusal before anything is
// written.
func TestWorkerRegisterRequiresItsInputs(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	for _, tc := range []struct {
		name string
		key  string
		args []string
		want string
	}{
		{"no hub", env.key, nil, "missing required flag --hub"},
		{"an empty hub", env.key, []string{"--hub="}, "--hub is empty"},
		{"an empty key", "", []string{"--hub", env.url}, "supply one registration key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "must-not-exist")
			err := runWorkerRegister(tc.key, append(tc.args, "--data-dir", dataDir))
			require.Error(t, err)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
			assert.Contains(t, err.Error(), tc.want)
			assert.NoDirExists(t, dataDir, "a refusal writes nothing")
		})
	}
	assert.Zero(t, env.registerCalls.Load(), "a refused command must send no request")
}

// A durable pending record left by a crashed run is REUSED, never
// silently replaced: rerunning the same command recovers the committed
// attempt, and the same Worker receives a replacement token with exactly one
// row.
func TestWorkerRegisterRecoversAfterAnInterruptedRun(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	hubURL, key := env.url, env.key
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)

	// An interrupted run left a pending record but no credentials.
	pending := &config.PendingRegistration{
		AttemptID: "a9a0425886d148f68a8f94716ed47a78",
		HubURL:    hubURL,
		RegKey:    key,
	}
	_, err := pending.GenerateKeypair()
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
	require.NoError(t, cfg.SavePendingRegistration(pending))

	require.NoError(t, runWorkerRegister(key, []string{"--hub", hubURL, "--data-dir", dataDir}))

	state, err := cfg.LoadState()
	require.NoError(t, err)
	require.True(t, state.Registered())
	assert.NoFileExists(t, cfg.PendingPath())

	// The hub holds exactly one worker, pinned to the REUSED attempt.
	ctx := context.Background()
	row, err := env.store.Workers().GetByRegistrationAttemptID(ctx, pending.AttemptID)
	require.NoError(t, err)
	assert.Equal(t, state.WorkerID, row.ID)
	hubtestutil.RequireWorkerToken(t, env.store, row.ID, state.AuthToken)
}

// A pending record from a DIFFERENT hub or key is never silently
// replaced.
func TestWorkerRegisterRefusesAConflictingPendingRecord(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	hubURL, key := env.url, env.key
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)

	pending := &config.PendingRegistration{
		AttemptID: "b9a0425886d148f68a8f94716ed47a78",
		HubURL:    "http://127.0.0.1:1",
		RegKey:    "an-earlier-key",
	}
	_, err := pending.GenerateKeypair()
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
	require.NoError(t, cfg.SavePendingRegistration(pending))

	err = runWorkerRegister(key, []string{"--hub", hubURL, "--data-dir", dataDir})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pending registration")
	assert.FileExists(t, cfg.PendingPath(), "the conflicting record stays")
}

// A successful registration tells the operator how to start the Worker and
// check it, with commands that select its configuration file and its data
// directory.
func TestWorkerRegisterPrintsTheNextCommands(t *testing.T) {
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	configuration := filepath.Join(t.TempDir(), "worker.yaml")
	require.NoError(t, os.WriteFile(configuration, []byte("{}\n"), 0o600))
	output, err := captureStdout(t, func() error {
		return runWorkerRegister(env.key, []string{"--config", configuration, "--hub", env.url, "--data-dir", dataDir})
	})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(output, "Worker registered.\n"), output)
	assertNextCommands(t, output, currentSelection(t, "worker", configuration, mustCanonicalDir(t, dataDir)), "start", "status")
}

// A key that the Hub refuses fails with the next step that fixes it: a new
// key. The `auth login` hint of `leapmux control` does not apply, because
// the key is the credential of this call.
func TestWorkerRegisterRefusedKeyHintsANewKey(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	err := runWorkerRegister("not-a-key", []string{"--hub", env.url, "--data-dir", t.TempDir()})
	require.Error(t, err)
	failure := cli.FromError(err)
	assert.Equal(t, cli.CodeNotLoggedIn, failure.Code, failure.Message)
	assert.Contains(t, failure.Message, "permanently refused")
	assert.Equal(t, []string{"create a new key with `leapmux worker key create`, and run the command with it"}, failure.Hints)
}

func TestWorkerRegisterPersistsExplicitName(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)

	var buf bytes.Buffer
	printer := &cli.Printer{Format: cli.FormatJSON, Out: &buf, Err: &bytes.Buffer{}}
	cmdCfg, options, err := loadWorkerRegisterCommand([]string{
		"--hub", env.url,
		"--name", "  GPU   Box  ",
		"--data-dir", dataDir,
	})
	require.NoError(t, err)
	options.registrationKey = env.key
	assert.Equal(t, "GPU Box", options.name)

	res, err := registerWorker(t.Context(), printer, cmdCfg, options, configuredWorkerRegistrationFiles(cmdCfg), func(string) {})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "GPU Box", res.Name)

	sqlDB, err := workerdb.Open(cfg.DBPath(), sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	persisted, err := workerdbqueries.New(sqlDB).GetWorkerDisplayName(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "GPU Box", persisted)
}

func TestWorkerRegisterRejectsEmptyNameFlag(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "   ", "\x00\u200B"} {
		_, _, err := loadWorkerRegisterCommand([]string{
			"--hub", "https://hub.example",
			"--name", value,
			"--data-dir", t.TempDir(),
		})
		require.ErrorContains(t, err, "--name is empty")
	}
}

func TestWorkerRegisterWithoutNameClearsStalePersistedName(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)

	// Simulate an earlier installation that saved a custom display name before deregistering.
	require.NoError(t, workerdb.SaveDisplayName(t.Context(), cfg.DBPath(), "Stale Box"))

	var buf bytes.Buffer
	printer := &cli.Printer{Format: cli.FormatJSON, Out: &buf, Err: &bytes.Buffer{}}
	cmdCfg, options, err := loadWorkerRegisterCommand([]string{
		"--hub", env.url,
		"--data-dir", dataDir,
	})
	require.NoError(t, err)
	options.registrationKey = env.key
	assert.Empty(t, options.name)

	res, err := registerWorker(t.Context(), printer, cmdCfg, options, configuredWorkerRegistrationFiles(cmdCfg), func(string) {})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Empty(t, res.Name)

	sqlDB, err := workerdb.Open(cfg.DBPath(), sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	row, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
	require.NoError(t, err)
	assert.Empty(t, row.DisplayName)
	assert.Equal(t, workerdb.DefaultIconForOS(runtime.GOOS), row.Icon)
	require.NotNil(t, row.Color)
	assert.NotEqual(t, leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, *row.Color)
}

func TestRegisterWorkerPersistsDefaultAndExplicitAppearance(t *testing.T) {
	t.Parallel()

	t.Run("default assigns OS icon and chromatic color", func(t *testing.T) {
		t.Parallel()
		env := startRegisterEnv(t)
		dataDir := t.TempDir()
		var buf bytes.Buffer
		printer := &cli.Printer{Format: cli.FormatJSON, Out: &buf, Err: &bytes.Buffer{}}
		cmdCfg, options, err := loadWorkerRegisterCommand([]string{
			"--hub", env.url,
			"--data-dir", dataDir,
		})
		require.NoError(t, err)
		options.registrationKey = env.key

		res, err := registerWorker(t.Context(), printer, cmdCfg, options, configuredWorkerRegistrationFiles(cmdCfg), func(string) {})
		require.NoError(t, err)
		assert.Equal(t, workerdb.DefaultIconForOS(runtime.GOOS), res.Icon)
		assert.NotEmpty(t, res.Color)
		assert.NotEqual(t, "neutral", res.Color)

		sqlDB, err := workerdb.Open(cmdCfg.DBPath(), sqlitedb.Config{})
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()
		row, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
		require.NoError(t, err)
		assert.Equal(t, res.Icon, row.Icon)
		require.NotNil(t, row.Color)
		assert.Equal(t, res.Color, contracts.WorkerColorSlug[*row.Color])
	})

	t.Run("explicit --icon and --icon-color persist verbatim", func(t *testing.T) {
		t.Parallel()
		env := startRegisterEnv(t)
		dataDir := t.TempDir()
		var buf bytes.Buffer
		printer := &cli.Printer{Format: cli.FormatJSON, Out: &buf, Err: &bytes.Buffer{}}
		cmdCfg, options, err := loadWorkerRegisterCommand([]string{
			"--hub", env.url,
			"--data-dir", dataDir,
			"--icon", "lucide:rocket",
			"--icon-color", "blue",
		})
		require.NoError(t, err)
		options.registrationKey = env.key

		res, err := registerWorker(t.Context(), printer, cmdCfg, options, configuredWorkerRegistrationFiles(cmdCfg), func(string) {})
		require.NoError(t, err)
		assert.Equal(t, "lucide:rocket", res.Icon)
		assert.Equal(t, "blue", res.Color)

		sqlDB, err := workerdb.Open(cmdCfg.DBPath(), sqlitedb.Config{})
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()
		row, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "lucide:rocket", row.Icon)
		require.NotNil(t, row.Color)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, *row.Color)
	})

	t.Run("root CLI accepts --icon and --icon-color alongside global --color", func(t *testing.T) {
		env := startRegisterEnv(t)
		dataDir := t.TempDir()
		var stdout, stderr bytes.Buffer
		root := newRootCommand(defaultCLIRunners())
		code := cli.Execute(t.Context(), root, []string{
			"daemon", "worker", "register",
			"--hub", env.url,
			"--data-dir", dataDir,
			"--registration-key-stdin",
			"--icon", "os:linux",
			"--icon-color", "orange",
			"--color", "never",
			"--json",
		}, strings.NewReader(env.key+"\n"), &stdout, &stderr)
		require.Equal(t, cli.ExitOK, code, stdout.String()+stderr.String())
		assert.Contains(t, stdout.String(), `"icon":"os:linux"`)
		assert.Contains(t, stdout.String(), `"color":"orange"`)
	})

	t.Run("accepts distribution and platform icons", func(t *testing.T) {
		t.Parallel()
		for _, icon := range []string{"os:ubuntu", "platform:docker"} {
			_, options, err := loadWorkerRegisterCommand([]string{
				"--hub", "https://hub.example",
				"--data-dir", t.TempDir(),
				"--icon", icon,
			})
			require.NoError(t, err)
			assert.Equal(t, icon, options.icon)
		}
	})

	t.Run("explicit --icon-color neutral is accepted", func(t *testing.T) {
		t.Parallel()
		_, options, err := loadWorkerRegisterCommand([]string{
			"--hub", "https://hub.example",
			"--data-dir", t.TempDir(),
			"--icon-color", "neutral",
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_NEUTRAL, options.color)
	})

	t.Run("invalid --icon and --icon-color fail before contacting Hub", func(t *testing.T) {
		t.Parallel()
		for _, badIcon := range []string{"", "rocket"} {
			_, _, err := loadWorkerRegisterCommand([]string{
				"--hub", "https://hub.example",
				"--data-dir", t.TempDir(),
				"--icon", badIcon,
			})
			require.ErrorContains(t, err, "--icon", "icon=%q", badIcon)
		}

		for _, badColor := range []string{"", "purple"} {
			_, _, err := loadWorkerRegisterCommand([]string{
				"--hub", "https://hub.example",
				"--data-dir", t.TempDir(),
				"--icon-color", badColor,
			})
			require.ErrorContains(t, err, "--icon-color", "color=%q", badColor)
		}
	})
}

func TestWorkerRegisterStdin(t *testing.T) {
	env := startRegisterEnv(t)
	for _, tt := range []struct {
		name, input, failure string
	}{
		{"empty", "", "one registration key"},
		{"multiple", "private-value\nextra", "one registration key"},
		{"oversize", strings.Repeat("x", 4097), "one registration key"},
		{"register", env.key + "\r\n", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := []string{"daemon", "worker", "register", "--hub", env.url, "--data-dir", t.TempDir(), "--registration-key-stdin", "--json"}
			var stdout, stderr bytes.Buffer
			root := newRootCommand(defaultCLIRunners())
			code := cli.Execute(t.Context(), root, args, strings.NewReader(tt.input), &stdout, &stderr)
			output := stdout.String() + stderr.String()
			require.False(t, strings.Contains(output, env.key) || strings.Contains(output, "private-value"), "the command disclosed its input")
			if tt.failure != "" {
				require.Equal(t, cli.ExitUsage, code)
				require.Contains(t, output, tt.failure)
				return
			}
			require.Equal(t, cli.ExitOK, code, output)
			require.Contains(t, stdout.String(), "registered")
		})
	}
}

func TestNativeFixtureAdminPassword(t *testing.T) {
	const password = "Container-test-Password-42!"
	var out bytes.Buffer
	root := newRootCommand(defaultCLIRunners())
	code := cli.Execute(t.Context(), root, []string{"recover", "create-admin", "container-admin", "--password-stdin", "--data-dir", t.TempDir(), "--json"},
		strings.NewReader(password), &out, &out)
	cmd, _, err := root.Find([]string{"recover", "create-admin"})
	require.NoError(t, err)
	require.False(t, cmd.Flags().Lookup("password").Value.String() == password, "stdin persisted in flag state")
	require.NotContains(t, out.String(), password)
	require.Equal(t, cli.ExitOK, code, out.String())
}

func TestProtectedInputBoundaries(t *testing.T) {
	t.Parallel()
	const flag = "registration-key"
	key := strings.Repeat("x", 4096)
	for _, tc := range []struct {
		name  string
		input io.Reader
		want  string
	}{
		{"exact limit", strings.NewReader(key), key},
		{"exact limit with CRLF", strings.NewReader(key + "\r\n"), key},
		{"preserve spaces", strings.NewReader(" value \n"), " value "},
		{"blank", strings.NewReader(" \t\n"), ""},
		{"embedded NUL", strings.NewReader("private\x00value"), ""},
		{"too long with CRLF", strings.NewReader(key + "x\r\n"), ""},
		{"partial read", io.MultiReader(strings.NewReader("private"), iotest.ErrReader(errors.New("private read failure"))), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd, _, err := newRootCommand(defaultCLIRunners()).Find([]string{"daemon", "worker", "register"})
			require.NoError(t, err)
			got, err := readProtectedLine(&cli.Invocation{Command: cmd, Stdin: tc.input}, flag, "registration key")
			if tc.want == "" {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "private")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, got)
			require.False(t, cmd.Flags().Changed(flag))
		})
	}
}
