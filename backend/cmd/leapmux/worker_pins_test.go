package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The --data-dir help states the variable that the configuration of the
// mode reads. No component reads LEAPMUX_DATA_DIR, so the help must not state
// it.
func TestDataDirHelpStatesTheVariableOfTheMode(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		variable string
	}{
		{[]string{"daemon", "worker", "cross-worker-pins", "list", "--help"}, "LEAPMUX_WORKER_DATA_DIR"},
		{[]string{"daemon", "worker", "stop", "--help"}, "LEAPMUX_WORKER_DATA_DIR"},
		{[]string{"daemon", "hub", "stop", "--help"}, "LEAPMUX_HUB_DATA_DIR"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			o := runTestCLI(t, tc.args...)
			require.Equal(t, cli.ExitOK, o.code, o.stderr)
			assert.Contains(t, o.stdout, tc.variable)
			assert.NotContains(t, o.stdout, "LEAPMUX_DATA_DIR")
		})
	}
}

// The pin store commands read and remove the pins of the data directory that
// they select, and refuse a Worker without a pin.
func TestCrossWorkerPins_GetAndRemove(t *testing.T) {
	dataDir := t.TempDir()
	store, err := crossworker.NewPinStore(dataDir)
	require.NoError(t, err)
	for _, workerID := range []string{"sibling-b", "sibling-a"} {
		commit, err := store.Resolve(t.Context(), workerID, workerkeystest.LabeledKeyParts("daemon pin", "daemon pin", "daemon pin"))
		require.NoError(t, err)
		require.NoError(t, commit(t.Context()))
	}
	config := filepath.Join(dataDir, "absent-worker.yaml")
	pins := func(args ...string) cliOutcome {
		return runTestCLI(t, append(append([]string{"daemon", "worker", "cross-worker-pins"}, args...), "--data-dir", dataDir, "--config", config)...)
	}

	o := pins("list", "--json")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	var listed struct {
		Data struct {
			Pins []crossWorkerPin `json:"pins"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(o.stdout), &listed), o.stdout)
	require.Len(t, listed.Data.Pins, 2)
	assert.Equal(t, "sibling-a", listed.Data.Pins[0].WorkerID, "the list is in the order of the Worker ids")
	assert.Equal(t, "sibling-b", listed.Data.Pins[1].WorkerID)

	o = pins("list")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Contains(t, o.stdout, "WORKER ID")
	assert.NotContains(t, o.stdout, "P521", "the table leaves out the keys")

	o = pins("list", "-q")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, "sibling-a\nsibling-b\n", o.stdout)

	o = pins("get", "sibling-a", "--json")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Contains(t, o.stdout, `"worker_id":"sibling-a"`)
	assert.Contains(t, o.stdout, `"p521_public_key"`)

	o = pins("get", "sibling-a", "-q")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, "sibling-a\n", o.stdout)

	o = pins("get", "sibling-c")
	assert.Equal(t, cli.ExitNotFound, o.code)
	assert.Contains(t, o.stderr, `no pin for the sibling Worker "sibling-c"`)

	o = pins("remove", "sibling-c")
	assert.Equal(t, cli.ExitNotFound, o.code, "a mistyped id never reads as a removed pin")

	o = pins("remove", "sibling-a", "--json")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.JSONEq(t, `{"data":{"removed":"sibling-a"}}`, o.stdout)

	o = pins("remove", "sibling-b", "-q")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, "sibling-b\n", o.stdout)

	reopened, err := crossworker.NewPinStore(dataDir)
	require.NoError(t, err)
	stored, err := reopened.Snapshot(t.Context())
	require.NoError(t, err)
	assert.Empty(t, stored)
}

func TestCrossWorkerPinsRemoveRepairsASelectedOffCurvePin(t *testing.T) {
	dataDir := t.TempDir()
	store, err := crossworker.NewPinStore(dataDir)
	require.NoError(t, err)
	for _, workerID := range []string{"sibling-broken", "sibling-good"} {
		keys := workerkeystest.LabeledKeys(workerID)
		commit, err := store.Resolve(t.Context(), workerID, keys)
		require.NoError(t, err)
		require.NoError(t, commit(t.Context()))
	}
	stateDir, err := accountpaths.StateDirForDataDir(dataDir)
	require.NoError(t, err)
	path := filepath.Join(stateDir, "cross-worker-pins.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var document struct {
		Pins map[string]map[string]any `json:"pins"`
	}
	require.NoError(t, json.Unmarshal(data, &document))
	offCurve := make([]byte, len(workerkeystest.LabeledKeys("point").P521))
	offCurve[0] = 4
	document.Pins["sibling-broken"]["p521_public_key"] = base64.StdEncoding.EncodeToString(offCurve)
	data, err = json.Marshal(document)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	config := filepath.Join(dataDir, "absent-worker.yaml")
	result := runTestCLI(t,
		"daemon", "worker", "cross-worker-pins", "remove", "sibling-broken",
		"--data-dir", dataDir, "--config", config, "--json")
	require.Equal(t, cli.ExitOK, result.code, result.stderr)
	assert.JSONEq(t, `{"data":{"removed":"sibling-broken"}}`, result.stdout)
	remaining, err := store.Snapshot(t.Context())
	require.NoError(t, err)
	assert.Contains(t, remaining, "sibling-good")
	assert.NotContains(t, remaining, "sibling-broken")
}

func TestCrossWorkerPinsExplicitDataDirIgnoresMalformedDefaultConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))

	// Write a malformed default worker.yaml in the default config directory.
	defaultCfgDir := filepath.Join(home, ".config", "leapmux", "worker")
	require.NoError(t, os.MkdirAll(defaultCfgDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(defaultCfgDir, "worker.yaml"), []byte(":::not valid yaml::: ["), 0o600))

	dataDir := filepath.Join(home, "explicit-worker-data")
	store, err := crossworker.NewPinStore(dataDir)
	require.NoError(t, err)
	commit, err := store.Resolve(t.Context(), "sibling-z", workerkeystest.LabeledKeyParts("daemon pin", "daemon pin", "daemon pin"))
	require.NoError(t, err)
	require.NoError(t, commit(t.Context()))

	o := runTestCLI(t, "daemon", "worker", "cross-worker-pins", "list", "-q", "--data-dir", "~/explicit-worker-data")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, "sibling-z\n", o.stdout)
}

func TestCrossWorkerPinsEmptyStoreTextGetAndExplicitConfig(t *testing.T) {
	t.Run("empty pin store emits empty JSON array and empty quiet output", func(t *testing.T) {
		dataDir := t.TempDir()

		o := runTestCLI(t, "daemon", "worker", "cross-worker-pins", "list", "--data-dir", dataDir, "--json")
		require.Equal(t, cli.ExitOK, o.code, o.stderr)
		assert.JSONEq(t, `{"data":{"pins":[]}}`, o.stdout)

		o = runTestCLI(t, "daemon", "worker", "cross-worker-pins", "list", "--data-dir", dataDir, "-q")
		require.Equal(t, cli.ExitOK, o.code, o.stderr)
		assert.Empty(t, o.stdout)
	})

	t.Run("text get prints the pinned keys", func(t *testing.T) {
		dataDir := t.TempDir()
		store, err := crossworker.NewPinStore(dataDir)
		require.NoError(t, err)
		commit, err := store.Resolve(t.Context(), "sibling-text", workerkeystest.LabeledKeyParts("daemon pin", "daemon pin", "daemon pin"))
		require.NoError(t, err)
		require.NoError(t, commit(t.Context()))

		o := runTestCLI(t, "daemon", "worker", "cross-worker-pins", "get", "sibling-text", "--data-dir", dataDir)
		require.Equal(t, cli.ExitOK, o.code, o.stderr)
		assert.Contains(t, o.stdout, "sibling-text")
		assert.Contains(t, o.stdout, "p521_public_key")
	})

	t.Run("explicit malformed config still fails even when data-dir is also given", func(t *testing.T) {
		dir := t.TempDir()
		badCfg := filepath.Join(dir, "bad-worker.yaml")
		require.NoError(t, os.WriteFile(badCfg, []byte(":::not valid yaml::: ["), 0o600))

		o := runTestCLI(t, "daemon", "worker", "cross-worker-pins", "list", "--data-dir", dir, "--config", badCfg)
		assert.NotEqual(t, cli.ExitOK, o.code)
		assert.NotEmpty(t, o.stderr)
	})
}
