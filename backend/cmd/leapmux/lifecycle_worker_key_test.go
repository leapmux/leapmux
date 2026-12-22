package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// writeWorkerKeyInto saves a registered Worker in directory and returns the
// digest of its public key, computed from the keypair and not from the command
// under test.
func writeWorkerKeyInto(t *testing.T, directory string) string {
	t.Helper()
	saved := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
	credentials, err := os.ReadFile(saved.StatePath())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(directory, 0o700))
	require.NoError(t, atomicfile.WriteFileDurable(filepath.Join(directory, "credentials.json"), credentials, 0o600))

	state, err := saved.LoadState()
	require.NoError(t, err)
	keypair, err := state.CompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(keypair)
	require.NoError(t, err)
	return workerkeys.Fingerprint(keys)
}

// TestStatusReportsTheKeyDigestOfTheWorker covers the three modes that run a
// Worker. Solo and dev keep it in a component directory, so a status that read
// the root of the instance alone would report no key for them.
func TestStatusReportsTheKeyDigestOfTheWorker(t *testing.T) {
	t.Parallel()
	for mode, component := range map[lifecycle.Role]string{
		lifecycle.RoleWorker: "",
		lifecycle.RoleSolo:   "worker",
		lifecycle.RoleDev:    "worker",
	} {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			digest := writeWorkerKeyInto(t, filepath.Join(root, component))
			require.Regexp(t, `^[0-9a-f]{64}$`, digest, "the app shows 64 lowercase hexadecimal digits")

			asJSON := invokeLifecycleCLI(t, t.TempDir(), mode.String(), "status", "--json", "--data-dir", root)
			require.Equal(t, cli.ExitStopped, asJSON.exitCode, asJSON.stderr)
			assert.Equal(t, digest, statusFromJSON[map[string]any](t, asJSON.stdout)["worker_key_sha256"],
				"a stopped Worker keeps its identity, so its digest is known too")

			asText := invokeLifecycleCLI(t, t.TempDir(), mode.String(), "status", "--data-dir", root)
			require.Equal(t, cli.ExitStopped, asText.exitCode, asText.stderr)
			assert.Regexp(t, `(?m)^Key SHA-256:\s+`+digest+`$`, asText.stdout)

			// The credentials hold the private halves and the token of the
			// Worker, and none of them is for a status report.
			state, err := (&config.Config{DataDir: filepath.Join(root, component)}).LoadState()
			require.NoError(t, err)
			for _, output := range []string{asJSON.stdout, asText.stdout, asJSON.stderr, asText.stderr} {
				for _, private := range []string{state.P521PrivateKey, state.MlkemPrivateKey, state.SlhdsaPrivateKey} {
					assert.NotContains(t, output, private)
				}
			}
		})
	}
}

func TestStatusWithoutAWorkerKey(t *testing.T) {
	t.Parallel()

	for _, mode := range []lifecycle.Role{lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleHub} {
		t.Run(mode.String()+" without saved credentials", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			result := invokeLifecycleCLI(t, t.TempDir(), mode.String(), "status", "--json", "--data-dir", root)
			require.Equal(t, cli.ExitStopped, result.exitCode, result.stderr)
			status := statusFromJSON[map[string]any](t, result.stdout)
			require.Contains(t, status, "worker_key_sha256", "a value that is not available is null, not absent")
			assert.Nil(t, status["worker_key_sha256"])
			assert.Equal(t, []any{}, status["diagnostics"])

			text := invokeLifecycleCLI(t, t.TempDir(), mode.String(), "status", "--data-dir", root)
			assert.NotContains(t, text.stdout, "Key SHA-256")
		})
	}

	// A Hub runs no Worker, so a stray component directory is not its key.
	t.Run("hub beside a worker directory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeWorkerKeyInto(t, filepath.Join(root, "worker"))
		result := invokeLifecycleCLI(t, t.TempDir(), "hub", "status", "--json", "--data-dir", root)
		assert.Nil(t, statusFromJSON[map[string]any](t, result.stdout)["worker_key_sha256"])
	})

	// The status must still answer, and it must report the damage ONCE: the
	// registration of a Worker states it already.
	for mode, tc := range map[lifecycle.Role]struct{ component, title string }{
		lifecycle.RoleWorker: {"", "Saved registration"},
		lifecycle.RoleSolo:   {"worker", "Worker key"},
	} {
		t.Run(mode.String()+" with unreadable credentials", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			directory := filepath.Join(root, tc.component)
			require.NoError(t, os.MkdirAll(directory, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(directory, "credentials.json"), []byte("not JSON"), 0o600))
			result := invokeLifecycleCLI(t, t.TempDir(), mode.String(), "status", "--json", "--data-dir", root)
			require.Equal(t, cli.ExitStopped, result.exitCode, result.stderr)
			status := statusFromJSON[lifecycle.Status](t, result.stdout)
			assert.Nil(t, status.WorkerKeySHA256)
			require.Len(t, status.Diagnostics, 1)
			assert.Equal(t, tc.title, status.Diagnostics[0].Title)
		})
	}
}
