package control_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
)

func TestContextConfig_LoadSaveClear(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", dir)

	cfg, err := control.LoadContext()
	require.NoError(t, err)
	assert.True(t, cfg.IsEmpty())

	want := control.ContextConfig{
		Hub:       "https://hub.example.com",
		Worker:    "build-box",
		SSH:       "gpu-box",
		Workspace: "Release 1.4",
		Provider:  "claude",
	}
	require.NoError(t, control.SaveContext(want))

	got, err := control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, want, got)

	// context.json must never be treated as a credential file.
	credFiles, err := control.ListCredentialFiles()
	require.NoError(t, err)
	assert.Empty(t, credFiles)

	require.NoError(t, control.ClearContext())
	got, err = control.LoadContext()
	require.NoError(t, err)
	assert.True(t, got.IsEmpty())
}

func TestDefaultHub_UsesContextBeforeCredentialsAndDiscovery(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "control")
	require.NoError(t, os.MkdirAll(cfgDir, 0o700))
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
	t.Setenv("LEAPMUX_HUB", "")

	require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://ctx.example.com"}))
	hub, err := control.DefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "https://ctx.example.com", hub)

	// $LEAPMUX_HUB overrides context.json.
	t.Setenv("LEAPMUX_HUB", "https://env.example.com")
	hub, err = control.DefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "https://env.example.com", hub)
}

func TestDefaultHub_ReturnsErrorOnCorruptContextFile(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
	t.Setenv("LEAPMUX_HUB", "")

	// A valid stored credential exists, but context.json is corrupt. DefaultHub
	// must report the corrupt context file instead of silently targeting the
	// other Hub.
	require.NoError(t, control.SaveCredentials("https://other.example.com", control.CredentialFile{
		HubURL: "https://other.example.com", AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour),
	}))
	ctxPath, err := control.ContextPath()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ctxPath, []byte("{corrupt json"), 0o600))

	_, err = control.DefaultHub()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse context")
}

func TestSetDefaultHub_UnifiesWithContext(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
	t.Setenv("LEAPMUX_HUB", "")

	require.NoError(t, control.SaveContext(control.ContextConfig{
		Hub:    "https://a.example.com",
		Worker: "build-box",
	}))

	require.NoError(t, control.SetDefaultHub("https://b.example.com"))

	hub, err := control.DefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "https://b.example.com", hub)

	cfg, err := control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, "https://b.example.com", cfg.Hub)
	assert.Equal(t, "build-box", cfg.Worker, "updating the default hub must keep other saved context fields")
}

func TestDiscoverLocalHub_FindsLiveSoloSocketAndIgnoresStale(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	root := isolateLocalDataRoot(t)
	soloHubDir := filepath.Join(root, "solo", "hub")
	devHubDir := filepath.Join(root, "dev", "hub")
	require.NoError(t, os.MkdirAll(soloHubDir, 0o700))
	require.NoError(t, os.MkdirAll(devHubDir, 0o700))

	// Stale solo socket file (no listener) -> ignored.
	staleSock := locallisten.DefaultHubSocketPath(soloHubDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(staleSock), 0o700))
	require.NoError(t, os.WriteFile(staleSock, nil, 0o600))
	assert.Equal(t, "", control.DiscoverLocalHub())

	// Live dev socket -> discovered when solo is stale.
	devSock := locallisten.DefaultHubSocketPath(devHubDir)
	controltest.ListenLocalHubSocket(t, devHubDir)
	assert.Equal(t, "unix:"+devSock, control.DiscoverLocalHub())

	// DefaultHub resolves to the discovered local IPC socket when no stored creds exist.
	hub, err := control.DefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "unix:"+devSock, hub)

	// When 2+ stored credentials exist with no saved default Hub in context.json,
	// DefaultHub must NOT silently fall through to a local discovered Hub.
	require.NoError(t, control.SaveCredentials("https://one.example.com", control.CredentialFile{
		HubURL: "https://one.example.com", AccessToken: "tok1", ExpiresAt: time.Now().Add(time.Hour),
	}))
	require.NoError(t, control.SaveCredentials("https://two.example.com", control.CredentialFile{
		HubURL: "https://two.example.com", AccessToken: "tok2", ExpiresAt: time.Now().Add(time.Hour),
	}))
	_, err = control.DefaultHub()
	require.Error(t, err)
	var noHub *control.NoHubError
	require.ErrorAs(t, err, &noHub)
	assert.Equal(t, 2, noHub.Stored)
}

func TestDiscoverLocalHub_PrefersHighestPriorityUnderConcurrentProbes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	root := isolateLocalDataRoot(t)
	soloDir := filepath.Join(root, "solo", "hub")
	devDir := filepath.Join(root, "dev", "hub")
	hubDir := filepath.Join(root, "hub")
	for _, d := range []string{soloDir, devDir, hubDir} {
		require.NoError(t, os.MkdirAll(d, 0o700))
	}

	devSock := locallisten.DefaultHubSocketPath(devDir)
	controltest.ListenLocalHubSocket(t, devDir)
	controltest.ListenLocalHubSocket(t, hubDir)

	// Stale solo socket + live dev + live standalone -> dev wins.
	soloSock := locallisten.DefaultHubSocketPath(soloDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(soloSock), 0o700))
	require.NoError(t, os.WriteFile(soloSock, nil, 0o600))
	assert.Equal(t, "unix:"+devSock, control.DiscoverLocalHub())

	// Replace stale solo with live solo -> solo wins over dev and standalone.
	require.NoError(t, os.Remove(soloSock))
	controltest.ListenLocalHubSocket(t, soloDir)
	assert.Equal(t, "unix:"+soloSock, control.DiscoverLocalHub())
}

func TestContextConfig_TrimsWhitespaceDeletesWhenEmptyAndSweepsTempFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", dir)

	// SaveContext trims surrounding whitespace on every field.
	require.NoError(t, control.SaveContext(control.ContextConfig{
		Hub:       "  https://hub.example.com  ",
		Worker:    "  w-1\n",
		SSH:       "  alice@gpu-box  ",
		Workspace: "\tws-1 ",
		Provider:  " claude ",
	}))
	got, err := control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, control.ContextConfig{
		Hub:       "https://hub.example.com",
		Worker:    "w-1",
		SSH:       "alice@gpu-box",
		Workspace: "ws-1",
		Provider:  "claude",
	}, got)

	// LoadContext also trims whitespace from hand-edited JSON.
	ctxPath, err := control.ContextPath()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ctxPath, []byte(`{"hub":"  https://edited.example  ","worker":" box ","ssh":"  devbox\n"}`), 0o600))
	got, err = control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, control.ContextConfig{Hub: "https://edited.example", Worker: "box", SSH: "devbox"}, got)

	// A context holding only SSH is non-empty.
	assert.False(t, (control.ContextConfig{SSH: "devbox"}).IsEmpty())

	// Saving all-whitespace fields removes context.json and sweeps interrupted temp files.
	tmpCopy := ctxPath + ".tmp1234"
	require.NoError(t, os.WriteFile(tmpCopy, []byte(`{"hub":"partial"}`), 0o600))
	require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "   ", Worker: "\t", SSH: " \n "}))
	_, statErr := os.Stat(ctxPath)
	assert.True(t, os.IsNotExist(statErr), "saving an empty context must remove context.json")
	_, tmpErr := os.Stat(tmpCopy)
	assert.True(t, os.IsNotExist(tmpErr), "clearing context must sweep leftover temp files")

	// ClearContext is idempotent when already absent.
	assert.NoError(t, control.ClearContext())
}

func TestConfiguredDefaultHub_SkipsLocalDiscoveryAndHonorsPrecedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	root := isolateLocalDataRoot(t)
	soloDir := filepath.Join(root, "solo", "hub")

	soloSock := locallisten.DefaultHubSocketPath(soloDir)
	controltest.ListenLocalHubSocket(t, soloDir)

	// DefaultHub discovers the live solo socket, while ConfiguredDefaultHub must skip it.
	discovered, err := control.DefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "unix:"+soloSock, discovered)

	_, err = control.ConfiguredDefaultHub()
	var noHub *control.NoHubError
	require.ErrorAs(t, err, &noHub)
	assert.Zero(t, noHub.Stored)

	// Sole stored credential satisfies ConfiguredDefaultHub.
	require.NoError(t, control.SaveCredentials("https://sole.example", control.CredentialFile{
		HubURL: "https://sole.example", AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour),
	}))
	hub, err := control.ConfiguredDefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "https://sole.example", hub)

	// context.json beats the sole stored credential.
	require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://ctx.example"}))
	hub, err = control.ConfiguredDefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "https://ctx.example", hub)

	// LEAPMUX_HUB beats context.json.
	t.Setenv("LEAPMUX_HUB", "  https://env.example  ")
	hub, err = control.ConfiguredDefaultHub()
	require.NoError(t, err)
	assert.Equal(t, "https://env.example", hub)
}

func TestClearDefaultHubIf_MatchAndMismatch(t *testing.T) {
	t.Run("empty and whitespace are no-ops", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://keep.example", Worker: "w-1"}))

		require.NoError(t, control.ClearDefaultHubIf(""))
		require.NoError(t, control.ClearDefaultHubIf("   \t\n"))

		cfg, err := control.LoadContext()
		require.NoError(t, err)
		assert.Equal(t, "https://keep.example", cfg.Hub)
		assert.Equal(t, "w-1", cfg.Worker)
	})

	t.Run("mismatch preserves context", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://a.example", Worker: "w-1"}))

		require.NoError(t, control.ClearDefaultHubIf("https://b.example"))

		cfg, err := control.LoadContext()
		require.NoError(t, err)
		assert.Equal(t, "https://a.example", cfg.Hub)
		assert.Equal(t, "w-1", cfg.Worker)
	})

	t.Run("match clears hub while preserving other context fields", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{
			Hub:       "https://a.example",
			Worker:    "w-1",
			Workspace: "ws-1",
			Provider:  "claude",
		}))

		require.NoError(t, control.ClearDefaultHubIf("  https://a.example  "))

		cfg, err := control.LoadContext()
		require.NoError(t, err)
		assert.Empty(t, cfg.Hub)
		assert.Equal(t, "w-1", cfg.Worker)
		assert.Equal(t, "ws-1", cfg.Workspace)
		assert.Equal(t, "claude", cfg.Provider)
	})

	t.Run("match deletes context.json when hub was the only field", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://only.example"}))

		require.NoError(t, control.ClearDefaultHubIf("https://only.example"))

		ctxPath, err := control.ContextPath()
		require.NoError(t, err)
		_, statErr := os.Stat(ctxPath)
		assert.True(t, os.IsNotExist(statErr), "clearing the sole context field must delete context.json")
	})

	t.Run("corrupt context.json returns parse error", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		ctxPath, err := control.ContextPath()
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(ctxPath, []byte("{bad json"), 0o600))

		err = control.ClearDefaultHubIf("https://a.example")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parse context")
	})
}

func TestSetDefaultHub_EmptyClearsHub(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
	require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://a.example", Worker: "w-1"}))

	require.NoError(t, control.SetDefaultHub("  "))

	cfg, err := control.LoadContext()
	require.NoError(t, err)
	assert.Empty(t, cfg.Hub)
	assert.Equal(t, "w-1", cfg.Worker)

	// When no other context fields remain, SetDefaultHub("") removes context.json.
	require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://only.example"}))
	require.NoError(t, control.SetDefaultHub(""))
	ctxPath, err := control.ContextPath()
	require.NoError(t, err)
	_, statErr := os.Stat(ctxPath)
	assert.True(t, os.IsNotExist(statErr))
}

func TestDiscoverLocalHub_AllDeadOrMissingAndStandaloneFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	root := isolateLocalDataRoot(t)
	soloDir := filepath.Join(root, "solo", "hub")
	devDir := filepath.Join(root, "dev", "hub")
	hubDir := filepath.Join(root, "hub")
	for _, d := range []string{soloDir, devDir, hubDir} {
		require.NoError(t, os.MkdirAll(d, 0o700))
	}

	// No socket files at all -> empty string.
	assert.Empty(t, control.DiscoverLocalHub())

	// All three candidates exist on disk as stale files -> concurrent probes all fail -> empty string.
	soloSock := locallisten.DefaultHubSocketPath(soloDir)
	devSock := locallisten.DefaultHubSocketPath(devDir)
	hubSock := locallisten.DefaultHubSocketPath(hubDir)
	for _, sock := range []string{soloSock, devSock, hubSock} {
		require.NoError(t, os.MkdirAll(filepath.Dir(sock), 0o700))
		require.NoError(t, os.WriteFile(sock, nil, 0o600))
	}
	assert.Empty(t, control.DiscoverLocalHub())

	// Live standalone hub wins when solo and dev are stale.
	require.NoError(t, os.Remove(hubSock))
	controltest.ListenLocalHubSocket(t, hubDir)
	assert.Equal(t, "unix:"+hubSock, control.DiscoverLocalHub())

	// Single live candidate exercises the len(candidates) == 1 fast path.
	require.NoError(t, os.Remove(soloSock))
	require.NoError(t, os.Remove(devSock))
	assert.Equal(t, "unix:"+hubSock, control.DiscoverLocalHub())
}

// LEAPMUX_CONTROL_CONFIG_DIR isolates the CLI from the files of its account,
// so discovery must not reach a live Hub of that account, and the CLI has no
// data root for the doctor to probe.
func TestDiscoverLocalHub_IsolatedCLIIgnoresTheAccountsLiveHub(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	root := isolateLocalDataRoot(t)
	soloDir := filepath.Join(root, "solo", "hub")
	soloSock := locallisten.DefaultHubSocketPath(soloDir)
	controltest.ListenLocalHubSocket(t, soloDir)
	require.Equal(t, "unix:"+soloSock, control.DiscoverLocalHub(), "the account's own Hub is live")

	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	_, err := control.LocalInstances(control.ModeSolo)
	assert.ErrorIs(t, err, control.ErrIsolated)
	assert.Empty(t, control.DiscoverLocalHub())
}

// Discovery selects the data directory of each mode as `leapmux daemon <mode>
// status` does, so it finds a Hub whose default config file moves its data.
func TestDiscoverLocalHub_FollowsTheDataDirOfTheConfigFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	_ = isolateLocalDataRoot(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	hubDir := filepath.Join(home, "moved-hub")
	writeModeConfig(t, home, "hub", "data_dir: "+hubDir+"\n")
	controltest.ListenLocalHubSocket(t, hubDir)
	assert.Equal(t, "unix:"+locallisten.DefaultHubSocketPath(hubDir), control.DiscoverLocalHub())
}

func TestDiscoverLocalHubFallsBackToShortRuntimeRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket discovery applies only to non-Windows hosts")
	}
	root := isolateLocalDataRoot(t)
	// Start the Hub socket without XDG_RUNTIME_DIR (as a Linux systemd boot
	// service does, binding beneath ShortRuntimeRoot).
	t.Setenv("LEAPMUX_RUNTIME_DIR", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	hubDir := filepath.Join(root, "solo", "hub")
	controltest.ListenLocalHubSocket(t, hubDir)
	bootSock := locallisten.DefaultHubSocketPath(hubDir)

	// Switch the caller to an unrelated XDG_RUNTIME_DIR (as a PAM login shell
	// has) and confirm DiscoverLocalHub still finds the boot service's socket.
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	assert.Equal(t, "unix:"+bootSock, control.DiscoverLocalHub())

	// An explicit LEAPMUX_RUNTIME_DIR override isolates discovery and disables
	// the ShortRuntimeRoot fallback.
	t.Setenv("LEAPMUX_RUNTIME_DIR", t.TempDir())
	assert.Empty(t, control.DiscoverLocalHub())
}

func TestLocalInstances(t *testing.T) {
	allModes := []string{control.ModeSolo, control.ModeDev, control.ModeHub, control.ModeWorker}
	dataDirs := func(t *testing.T) map[string]string {
		t.Helper()
		instances, err := control.LocalInstances(allModes...)
		require.NoError(t, err)
		out := map[string]string{}
		for _, instance := range instances {
			require.NoError(t, instance.Err, instance.Mode)
			out[instance.Mode] = instance.DataDir
		}
		return out
	}

	t.Run("follows the home directory", func(t *testing.T) {
		root := controltest.IsolateLocalDataRoot(t)
		assert.Equal(t, map[string]string{
			control.ModeSolo:   filepath.Join(root, "solo"),
			control.ModeDev:    filepath.Join(root, "dev"),
			control.ModeHub:    filepath.Join(root, "hub"),
			control.ModeWorker: filepath.Join(root, "worker"),
		}, dataDirs(t))
	})
	t.Run("follows XDG_DATA_HOME", func(t *testing.T) {
		controltest.IsolateLocalDataRoot(t)
		xdg := t.TempDir()
		t.Setenv("XDG_DATA_HOME", xdg)
		assert.Equal(t, filepath.Join(xdg, "leapmux", "solo"), dataDirs(t)[control.ModeSolo])
	})
	t.Run("follows data_dir in the default config file of the mode", func(t *testing.T) {
		root := controltest.IsolateLocalDataRoot(t)
		home, err := os.UserHomeDir()
		require.NoError(t, err)
		moved := filepath.Join(home, "moved")
		writeModeConfig(t, home, "worker", "data_dir: "+moved+"\n")
		dirs := dataDirs(t)
		assert.Equal(t, moved, dirs[control.ModeWorker])
		assert.Equal(t, filepath.Join(root, "hub"), dirs[control.ModeHub], "another mode keeps its default")
	})
	t.Run("follows a config file in XDG_CONFIG_HOME", func(t *testing.T) {
		controltest.IsolateLocalDataRoot(t)
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		moved := filepath.Join(xdg, "moved")
		require.NoError(t, os.MkdirAll(filepath.Join(xdg, "leapmux", "hub"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(xdg, "leapmux", "hub", "hub.yaml"), []byte("data_dir: "+moved+"\n"), 0o600))
		assert.Equal(t, moved, dataDirs(t)[control.ModeHub])
	})
	t.Run("follows the environment variable of the mode", func(t *testing.T) {
		controltest.IsolateLocalDataRoot(t)
		moved := t.TempDir()
		t.Setenv("LEAPMUX_WORKER_DATA_DIR", moved)
		assert.Equal(t, moved, dataDirs(t)[control.ModeWorker])
	})
	t.Run("reports a config file that does not parse", func(t *testing.T) {
		_ = controltest.IsolateLocalDataRoot(t)
		home, err := os.UserHomeDir()
		require.NoError(t, err)
		writeModeConfig(t, home, "hub", "data_dir: [\n")
		instances, err := control.LocalInstances(control.ModeHub, control.ModeWorker)
		require.NoError(t, err)
		require.Len(t, instances, 2)
		assert.Error(t, instances[0].Err)
		assert.NoError(t, instances[1].Err, "another mode still selects its data directory")
	})
	t.Run("reports an isolated CLI", func(t *testing.T) {
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
		instances, err := control.LocalInstances(allModes...)
		assert.ErrorIs(t, err, control.ErrIsolated)
		assert.Empty(t, instances)
	})
}

// writeModeConfig writes the default config file of mode in home.
func writeModeConfig(t *testing.T, home, mode, content string) {
	t.Helper()
	dir := filepath.Join(accountpaths.ConfigRootIn(os.Getenv, home), mode)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, mode+".yaml"), []byte(content), 0o600))
}

// isolateLocalDataRoot isolates the test's home directory, and checks that
// discovery selects the data directories in it.
func isolateLocalDataRoot(t *testing.T) string {
	t.Helper()
	root := controltest.IsolateLocalDataRoot(t)
	instances, err := control.LocalInstances(control.ModeSolo)
	require.NoError(t, err)
	require.NoError(t, instances[0].Err)
	require.Equal(t, filepath.Join(root, "solo"), instances[0].DataDir)
	return root
}

func TestCanonicalHubURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "  \t\n ", want: ""},
		{name: "lowercase scheme and host and strip root slash", in: "  HTTPS://HUB.EXAMPLE.COM/  ", want: "https://hub.example.com"},
		{name: "strip default http port 80", in: "http://HUB.EXAMPLE.COM:80/", want: "http://hub.example.com"},
		{name: "strip default https port 443", in: "https://HUB.EXAMPLE.COM:443/App/", want: "https://hub.example.com/App"},
		{name: "preserve non-default port 443 on http", in: "http://hub.example.com:443/", want: "http://hub.example.com:443"},
		{name: "strip trailing dns root dot", in: "https://HUB.EXAMPLE.COM./", want: "https://hub.example.com"},
		{name: "strip multiple trailing slashes on base path", in: "https://HUB.EXAMPLE.COM:8443/App///", want: "https://hub.example.com:8443/App"},
		{name: "percent-encoded path with trailing slashes preserves raw path", in: "https://HUB.EXAMPLE.COM/team%2Fdev///", want: "https://hub.example.com/team%2Fdev"},
		{name: "ipv6 literal host lowercased and normalized", in: "HTTP://[2001:0DB8::1]:8080/", want: "http://[2001:db8::1]:8080"},
		{name: "ipv6 literal strips default https port 443", in: "https://[2001:0DB8::1]:443/", want: "https://[2001:db8::1]"},
		{name: "unix socket preserves case and path", in: "  unix:/tmp/MyHub/Hub.sock  ", want: "unix:/tmp/MyHub/Hub.sock"},
		{name: "npipe preserves case and slashes", in: "  npipe://./pipe/LeapMux-Hub  ", want: "npipe://./pipe/LeapMux-Hub"},
		{name: "hostless string falls back to trimming trailing slashes", in: "hub.example///", want: "hub.example"},
		{name: "unparseable url falls back to trimming trailing slashes", in: "://bad///", want: "://bad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, control.CanonicalHubURL(tc.in))
		})
	}
}

func TestSameHubURL(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "both empty", a: "", b: "", want: false},
		{name: "one whitespace", a: "   ", b: "https://hub.example", want: false},
		{name: "host case and trailing slash", a: "https://HUB.EXAMPLE/", b: "https://hub.example", want: true},
		{name: "scheme case and surrounding whitespace", a: "  HTTPS://HUB.EXAMPLE///  ", b: "https://hub.example", want: true},
		{name: "base path trailing slash", a: "https://hub.example/base/", b: "https://hub.example/base", want: true},
		{name: "different schemes stay distinct", a: "http://hub.example", b: "https://hub.example", want: false},
		{name: "explicit default http port 80 matches implicit", a: "http://hub.example:80", b: "http://hub.example", want: true},
		{name: "explicit default https port 443 matches implicit", a: "https://hub.example:443", b: "https://hub.example", want: true},
		{name: "non-default port 80 on https stays distinct", a: "https://hub.example:80", b: "https://hub.example", want: false},
		{name: "non-default port 443 on http stays distinct", a: "http://hub.example:443", b: "http://hub.example", want: false},
		{name: "trailing dns root dot matches", a: "https://hub.example./", b: "https://hub.example", want: true},
		{name: "ipv6 canonical forms match", a: "https://[2001:0DB8::1]:443/", b: "https://[2001:db8::1]", want: true},
		{name: "different ports stay distinct", a: "https://hub.example:8443", b: "https://hub.example:9443", want: false},
		{name: "different paths stay distinct", a: "https://hub.example/a", b: "https://hub.example/b", want: false},
		{name: "path case stays distinct", a: "https://hub.example/App", b: "https://hub.example/app", want: false},
		{name: "identical unix socket", a: "  unix:/tmp/hub.sock ", b: "unix:/tmp/hub.sock", want: true},
		{name: "unix socket case stays distinct", a: "unix:/tmp/Hub.sock", b: "unix:/tmp/hub.sock", want: false},
		{name: "unix socket slash vs underscore stays distinct", a: "unix:/tmp/a/b.sock", b: "unix:/tmp/a_b.sock", want: false},
		{name: "unix socket vs remote stays distinct", a: "unix:/tmp/hub.sock", b: "https://hub.example", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, control.SameHubURL(tc.a, tc.b))
			assert.Equal(t, tc.want, control.SameHubURL(tc.b, tc.a), "SameHubURL must be symmetric")
		})
	}
}

func TestSetDefaultHub_CanonicalizesStoredURL(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)

	require.NoError(t, control.SetDefaultHub("  HTTPS://HUB.EXAMPLE.COM/  "))
	cfg, err := control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, "https://hub.example.com", cfg.Hub)

	require.NoError(t, control.SetDefaultHub("  unix:/tmp/MyHub/hub.sock  "))
	cfg, err = control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, "unix:/tmp/MyHub/hub.sock", cfg.Hub)
}

func TestClearDefaultHubIf_MatchesCanonicalDifferencesInContext(t *testing.T) {
	t.Run("non-canonical input clears canonical context", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{
			Hub:    "https://hub.example",
			Worker: "w-1",
		}))

		require.NoError(t, control.ClearDefaultHubIf("HTTPS://HUB.EXAMPLE/"))

		cfg, err := control.LoadContext()
		require.NoError(t, err)
		assert.Empty(t, cfg.Hub)
		assert.Equal(t, "w-1", cfg.Worker)
	})

	t.Run("canonical input clears non-canonical context", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{
			Hub:    "https://HUB.EXAMPLE/",
			Worker: "w-1",
		}))

		require.NoError(t, control.ClearDefaultHubIf("https://hub.example"))

		cfg, err := control.LoadContext()
		require.NoError(t, err)
		assert.Empty(t, cfg.Hub)
		assert.Equal(t, "w-1", cfg.Worker)
	})

	t.Run("different scheme preserves context", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cfgDir)
		require.NoError(t, control.SaveContext(control.ContextConfig{Hub: "https://hub.example"}))

		require.NoError(t, control.ClearDefaultHubIf("http://hub.example"))

		cfg, err := control.LoadContext()
		require.NoError(t, err)
		assert.Equal(t, "https://hub.example", cfg.Hub)
	})
}
