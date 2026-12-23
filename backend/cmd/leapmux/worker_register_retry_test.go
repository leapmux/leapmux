package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/hub"
)

// answerFrom makes front answer each request to the Hub until the test calls
// the returned function.
func (e *registerEnv) answerFrom(front func(w http.ResponseWriter, r *http.Request, hub http.Handler)) (restore func()) {
	e.front.Store(&front)
	return func() { e.front.Store(nil) }
}

// registerArgs are the arguments of a run that the Hub answers. A loaded machine must
// not reach the limit.
func registerArgs(env *registerEnv, dataDir string) []string {
	return []string{"--hub", env.url, "--data-dir", dataDir, "--timeout", "1m"}
}

// timeoutRegisterArgs are the arguments of a run that gets no usable answer, and so
// ends at its limit.
func timeoutRegisterArgs(env *registerEnv, dataDir string) []string {
	return []string{"--hub", env.url, "--data-dir", dataDir, "--timeout", "2s"}
}

func requirePending(t *testing.T, cfg *config.Config) *config.PendingRegistration {
	t.Helper()
	pending, err := cfg.LoadPendingRegistration()
	require.NoError(t, err)
	require.NotNil(t, pending)
	return pending
}

func requireRegistered(t *testing.T, cfg *config.Config) *config.State {
	t.Helper()
	state, err := cfg.LoadState()
	require.NoError(t, err)
	require.True(t, state.Registered())
	assert.NoFileExists(t, cfg.PendingPath())
	return state
}

// keyIsValid reports whether the Hub still accepts a registration key. A used
// key stays in the store with an expiry in the past.
func keyIsValid(t *testing.T, env *registerEnv, key string) bool {
	t.Helper()
	row, err := env.store.RegistrationKeys().GetByKeyHash(t.Context(), hubtestutil.TestSecretHasher().Hash(key))
	require.NoError(t, err)
	return row.ExpiresAt.After(time.Now())
}

// The hint of a refused key says to run the command with a new key. That
// command must succeed, whatever made the first key invalid.
func TestWorkerRegisterSucceedsWithANewKeyAfterARefusedOne(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(t *testing.T, env *registerEnv) string{
		"an unknown key": func(*testing.T, *registerEnv) string { return "not-a-key" },
		"a used key": func(t *testing.T, env *registerEnv) string {
			key := mintRegistrationFixtureKey(t, env.store)
			require.NoError(t, runWorkerRegister(key, registerArgs(env, t.TempDir())))
			return key
		},
		"a revoked key": func(t *testing.T, env *registerEnv) string {
			key := mintRegistrationFixtureKey(t, env.store)
			row, err := env.store.RegistrationKeys().GetByKeyHash(t.Context(), hubtestutil.TestSecretHasher().Hash(key))
			require.NoError(t, err)
			_, err = env.store.RegistrationKeys().Consume(t.Context(), row.ID)
			require.NoError(t, err)
			return key
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := startRegisterEnv(t)
			dataDir := t.TempDir()
			cfg := workerConfigOf(t, dataDir)

			err := runWorkerRegister(spoil(t, env), registerArgs(env, dataDir))
			require.ErrorIs(t, err, hub.ErrNothingToRecover)
			failure := cli.FromError(err)
			assert.Equal(t, cli.CodeNotLoggedIn, failure.Code)
			require.Len(t, failure.Hints, 1)
			assert.Contains(t, failure.Hints[0], "run the command with it")
			assert.NoFileExists(t, cfg.PendingPath(), "the refused attempt registered nothing, so its record is worthless")

			require.NoError(t, runWorkerRegister(env.key, registerArgs(env, dataDir)))
			state := requireRegistered(t, cfg)
			hubtestutil.RequireWorkerToken(t, env.store, state.WorkerID, state.AuthToken)
		})
	}
}

// The Hub committed the registration, and its answer was lost. A new command
// with a new key must finish that registration: the Hub holds one Worker with
// the pinned keys, and the new key stays unused.
func TestWorkerRegisterRecoversALostAnswerWithANewKey(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)

	restore := env.answerFrom(func(w http.ResponseWriter, r *http.Request, hub http.Handler) {
		if r.URL.Path == registerPath {
			hub.ServeHTTP(httptest.NewRecorder(), r)
		}
		w.WriteHeader(http.StatusBadGateway)
	})
	err := runWorkerRegister(env.key, timeoutRegisterArgs(env, dataDir))
	require.Error(t, err)
	require.NotErrorIs(t, err, hub.ErrRegistrationRefused)
	assert.Contains(t, cli.FromError(err).Hints, "run the same command again; LeapMux first finishes a registration that the Hub already accepted")
	pending := requirePending(t, cfg)
	committed, err := env.store.Workers().GetByRegistrationAttemptID(t.Context(), pending.AttemptID)
	require.NoError(t, err)

	restore()
	newKey := mintRegistrationFixtureKey(t, env.store)
	output, err := captureStdout(t, func() error { return runWorkerRegister(newKey, registerArgs(env, dataDir)) })
	require.NoError(t, err)
	assert.Contains(t, output, "The Hub already held a registration from an earlier attempt")
	state := requireRegistered(t, cfg)
	assert.Equal(t, committed.ID, state.WorkerID)
	assert.Equal(t, pending.KeyMaterial, state.KeyMaterial, "the pinned keys must not change")
	hubtestutil.RequireWorkerToken(t, env.store, committed.ID, state.AuthToken)
	assert.True(t, keyIsValid(t, env, newKey), "the command did not use the new key")
}

// The first attempt never reached the Hub, so its key can still be valid. The
// new command must register with the key that it received, and not with the old
// one, which can belong to another account.
func TestWorkerRegisterUsesTheNewKeyWhenTheHubKnowsNoEarlierAttempt(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)

	restore := env.answerFrom(func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	require.Error(t, runWorkerRegister(env.key, timeoutRegisterArgs(env, dataDir)))
	abandoned := requirePending(t, cfg)

	restore()
	newKey := mintRegistrationFixtureKey(t, env.store)
	require.NoError(t, runWorkerRegister(newKey, registerArgs(env, dataDir)))
	state := requireRegistered(t, cfg)
	assert.NotEqual(t, abandoned.KeyMaterial, state.KeyMaterial, "a new attempt gets new keys")
	_, err := env.store.Workers().GetByRegistrationAttemptID(t.Context(), abandoned.AttemptID)
	require.ErrorIs(t, err, store.ErrNotFound)
	assert.True(t, keyIsValid(t, env, env.key), "the command must not use the old key")
	assert.False(t, keyIsValid(t, env, newKey))
}

// A reverse proxy can refuse a request with the status that the Hub uses for a
// refused key. Such an answer says nothing about the attempt, so its record
// stays, and the next run still recovers the registration.
func TestWorkerRegisterKeepsTheAttemptWhenTheHubDidNotRefuse(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"an HTML page":                                    "<html>sign in first</html>",
		"JSON without a Connect code":                     `{"error":"sign in first"}`,
		"a Connect refusal without the marker of the Hub": `{"code":"unauthenticated","message":"sign in first"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := startRegisterEnv(t)
			dataDir := t.TempDir()
			cfg := workerConfigOf(t, dataDir)

			restore := env.answerFrom(func(w http.ResponseWriter, r *http.Request, hub http.Handler) {
				if r.URL.Path == registerPath {
					hub.ServeHTTP(httptest.NewRecorder(), r)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(body))
			})
			for _, key := range []string{env.key, "a-new-key"} {
				err := runWorkerRegister(key, registerArgs(env, dataDir))
				require.ErrorIs(t, err, hub.ErrRegistrationRefused)
				require.NotErrorIs(t, err, hub.ErrNothingToRecover)
				hints := cli.FromError(err).Hints
				require.Len(t, hints, 2)
				assert.Contains(t, hints[0], "check that "+env.url+" leads to the Hub")
				assert.Contains(t, hints[1], cfg.PendingPath())
			}
			pending := requirePending(t, cfg)

			restore()
			require.NoError(t, runWorkerRegister(env.key, registerArgs(env, dataDir)))
			state := requireRegistered(t, cfg)
			assert.Equal(t, pending.KeyMaterial, state.KeyMaterial)
		})
	}
}

// The user removed the Worker of an attempt whose answer was lost. The Hub
// never restores a removed Worker, so the attempt is over, and a new key
// registers the machine again.
func TestWorkerRegisterSucceedsAfterTheWorkerOfTheAttemptWasRemoved(t *testing.T) {
	t.Parallel()
	for name, retryWithTheOldKey := range map[string]bool{"after a retry with the old key": true, "at once with a new key": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := startRegisterEnv(t)
			dataDir := t.TempDir()
			cfg := workerConfigOf(t, dataDir)
			restore := env.answerFrom(func(w http.ResponseWriter, r *http.Request, hub http.Handler) {
				if r.URL.Path == registerPath {
					hub.ServeHTTP(httptest.NewRecorder(), r)
				}
				w.WriteHeader(http.StatusBadGateway)
			})
			require.Error(t, runWorkerRegister(env.key, timeoutRegisterArgs(env, dataDir)))
			restore()
			attempt := requirePending(t, cfg).AttemptID
			worker, err := env.store.Workers().GetByRegistrationAttemptID(t.Context(), attempt)
			require.NoError(t, err)
			require.NoError(t, env.store.Workers().MarkDeleted(t.Context(), worker.ID))

			if retryWithTheOldKey {
				err := runWorkerRegister(env.key, registerArgs(env, dataDir))
				require.ErrorIs(t, err, hub.ErrNothingToRecover)
				require.Len(t, cli.FromError(err).Hints, 1)
				assert.Contains(t, cli.FromError(err).Hints[0], "create a new key")
				assert.NoFileExists(t, cfg.PendingPath())
			}
			require.NoError(t, runWorkerRegister(mintRegistrationFixtureKey(t, env.store), registerArgs(env, dataDir)))
			assert.NotEqual(t, worker.ID, requireRegistered(t, cfg).WorkerID)
		})
	}
}

// An attempt at another Hub can have succeeded there, and this Hub knows
// nothing about it. The command refuses, and its hints state both ways out.
func TestWorkerRegisterStatesTheStepsForAnAttemptAtAnotherHub(t *testing.T) {
	t.Parallel()
	other, env := startRegisterEnv(t), startRegisterEnv(t)
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)
	restore := other.answerFrom(func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
		w.WriteHeader(http.StatusBadGateway)
	})
	require.Error(t, runWorkerRegister(other.key, timeoutRegisterArgs(other, dataDir)))
	restore()

	err := runWorkerRegister(env.key, registerArgs(env, dataDir))
	failure := cli.FromError(err)
	assert.Equal(t, cli.CodeConflict, failure.Code, failure.Message)
	assert.Contains(t, failure.Message, "a pending registration for Hub "+other.url)
	require.Len(t, failure.Hints, 2)
	assert.Contains(t, failure.Hints[0], "--hub "+other.url)
	assert.Contains(t, failure.Hints[1], cfg.PendingPath())
	assert.FileExists(t, cfg.PendingPath())
	assert.Zero(t, env.registerCalls.Load())

	// The second hint works.
	require.NoError(t, os.Remove(cfg.PendingPath()))
	require.NoError(t, runWorkerRegister(env.key, registerArgs(env, dataDir)))
	assert.Equal(t, env.url, requireRegistered(t, cfg).HubURL)
}

// A full account registers nothing either, and it does not use up the key. The
// same command works after the user removed another Worker.
func TestWorkerRegisterSucceedsAfterAFullAccount(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	cfg := workerConfigOf(t, dataDir)
	env.connector.SetMaxWorkersPerUser(1)
	require.NoError(t, runWorkerRegister(mintRegistrationFixtureKey(t, env.store), registerArgs(env, t.TempDir())))

	err := runWorkerRegister(env.key, registerArgs(env, dataDir))
	require.ErrorIs(t, err, hub.ErrNothingToRecover)
	assert.Contains(t, err.Error(), "deregister one first")
	assert.NoFileExists(t, cfg.PendingPath())

	env.connector.SetMaxWorkersPerUser(2)
	require.NoError(t, runWorkerRegister(env.key, registerArgs(env, dataDir)))
	requireRegistered(t, cfg)
}
