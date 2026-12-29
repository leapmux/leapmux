package sshworker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestDiscoverSSHConfigHosts(t *testing.T) {
	t.Run("parses Host blocks, follows Include globs, skips wildcards, enriches via ssh -G", func(t *testing.T) {
		if _, err := exec.LookPath("ssh"); err != nil {
			t.Skip("system ssh binary not available")
		}
		dir := t.TempDir()
		confD := filepath.Join(dir, "conf.d")
		require.NoError(t, os.MkdirAll(confD, 0o700))

		mainCfg := filepath.Join(dir, "config")
		incCfg := filepath.Join(confD, "gpu.conf")

		require.NoError(t, os.WriteFile(incCfg, []byte(
			"Host gpu-box\n"+
				"  HostName 10.20.30.40\n"+
				"  User mlops\n"+
				"  Port 2222\n"+
				"  ProxyJump bastion\n",
		), 0o600))
		require.NoError(t, os.WriteFile(mainCfg, []byte(
			"Include "+filepath.Join(confD, "*.conf")+"\n"+
				"Host * !excluded\n"+
				"  User fallback\n"+
				"Host dev-?.internal\n"+
				"  User wild\n"+
				"Host web-prod\n"+
				"  HostName web.example.com\n"+
				"  User deploy\n",
		), 0o600))

		resp, err := DiscoverSSHConfigHosts(context.Background(), mainCfg)
		require.NoError(t, err)
		assert.True(t, resp.GetSshAvailable())
		assert.NotEmpty(t, resp.GetSshVersion())

		byAlias := make(map[string]int, len(resp.GetHosts()))
		for i, h := range resp.GetHosts() {
			byAlias[h.GetAlias()] = i
		}
		assert.Contains(t, byAlias, "gpu-box")
		assert.Contains(t, byAlias, "web-prod")
		assert.NotContains(t, byAlias, "*")
		assert.NotContains(t, byAlias, "!excluded")
		assert.NotContains(t, byAlias, "dev-?.internal")

		gpu := resp.GetHosts()[byAlias["gpu-box"]]
		assert.Equal(t, "10.20.30.40", gpu.GetHostname())
		assert.Equal(t, "mlops", gpu.GetUser())
		assert.Equal(t, int32(2222), gpu.GetPort())
		assert.Equal(t, "bastion", gpu.GetProxyJump())
	})

	t.Run("Include cycle terminates safely without hanging", func(t *testing.T) {
		if _, err := exec.LookPath("ssh"); err != nil {
			t.Skip("system ssh binary not available")
		}
		dir := t.TempDir()
		cfgA := filepath.Join(dir, "a.conf")
		cfgB := filepath.Join(dir, "b.conf")
		require.NoError(t, os.WriteFile(cfgA, []byte("Include "+cfgB+"\nHost alpha\n  HostName 10.0.0.1\n"), 0o600))
		require.NoError(t, os.WriteFile(cfgB, []byte("Include "+cfgA+"\nHost beta\n  HostName 10.0.0.2\n"), 0o600))

		resp, err := DiscoverSSHConfigHosts(context.Background(), cfgA)
		require.NoError(t, err)
		var aliases []string
		for _, h := range resp.GetHosts() {
			aliases = append(aliases, h.GetAlias())
		}
		assert.Equal(t, []string{"beta", "alpha"}, aliases)
	})

	t.Run("missing ssh binary reports ssh_available=false without error", func(t *testing.T) {
		emptyBin := t.TempDir()
		t.Setenv("PATH", emptyBin)
		t.Setenv("SystemRoot", emptyBin)
		t.Setenv("WINDIR", emptyBin)
		resp, err := DiscoverSSHConfigHosts(context.Background(), "")
		require.NoError(t, err)
		assert.False(t, resp.GetSshAvailable())
		assert.Empty(t, resp.GetHosts())
	})
}

func TestAnnotateDiscoveredHosts(t *testing.T) {
	t.Parallel()

	discovered := []*leapmuxv1.SshConfigHost{
		{Alias: "DevBox"},
		{Alias: "gpu.example"},
		{Alias: "unsaved"},
	}
	saved := []SavedHostRef{
		{ID: "h-raw", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
		{ID: "h-canon", Config: &leapmuxv1.SshHostConfig{Target: "ssh://GPU.EXAMPLE"}},
		{ID: "h-nil", Config: nil},
	}

	AnnotateDiscoveredHosts(discovered, saved)

	assert.True(t, discovered[0].GetAlreadySaved())
	assert.Equal(t, "h-raw", discovered[0].GetSavedHostId())
	assert.True(t, discovered[1].GetAlreadySaved())
	assert.Equal(t, "h-canon", discovered[1].GetSavedHostId())
	assert.False(t, discovered[2].GetAlreadySaved())
	assert.Empty(t, discovered[2].GetSavedHostId())
}

func TestExtractQuotedUserKnownHostsTokens_IncludeScopeRestore(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	subCfg := filepath.Join(dir, "sub.conf")
	require.NoError(t, os.WriteFile(subCfg, []byte(
		"Host unrelated\n"+
			"  User bob\n",
	), 0o600))

	t.Run("Include inside matching Host block ending in non-matching Host restores active", func(t *testing.T) {
		mainCfg := filepath.Join(dir, "host_include.conf")
		khPath := filepath.Join(dir, "dir with space", "known_hosts")
		require.NoError(t, os.WriteFile(mainCfg, []byte(
			"Host targetbox\n"+
				"  Include "+subCfg+"\n"+
				"  UserKnownHostsFile \""+khPath+"\"\n",
		), 0o600))

		tokens, ok := extractQuotedUserKnownHostsTokens(mainCfg, "targetbox", dir)
		require.True(t, ok, "directives after Include inside matching Host block must stay active")
		assert.Equal(t, []string{khPath}, tokens)
	})

	t.Run("top-level Include ending in Match block restores active for parent top-level directives", func(t *testing.T) {
		matchSub := filepath.Join(dir, "match_sub.conf")
		require.NoError(t, os.WriteFile(matchSub, []byte(
			"Match host other\n"+
				"  User alice\n",
		), 0o600))
		mainCfg := filepath.Join(dir, "top_include.conf")
		khPath := filepath.Join(dir, "top space", "known_hosts")
		require.NoError(t, os.WriteFile(mainCfg, []byte(
			"Include "+matchSub+"\n"+
				"UserKnownHostsFile \""+khPath+"\"\n",
		), 0o600))

		tokens, ok := extractQuotedUserKnownHostsTokens(mainCfg, "targetbox", dir)
		require.True(t, ok, "top-level directives after Include ending in Match must stay active")
		assert.Equal(t, []string{khPath}, tokens)
	})
}

func TestDiscoverSSHConfigHosts_CapsAliasesAndCachesUnchangedConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o700))
	callsLog := filepath.Join(dir, "ssh_calls.log")
	fakeSSH := filepath.Join(binDir, "ssh")
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> '"+callsLog+"'\n"+
		"if [ \"$1\" = \"-V\" ]; then\n"+
		"  printf 'OpenSSH_9.9p1\\n' >&2\n"+
		"  exit 0\n"+
		"fi\n"+
		"printf 'hostname 10.0.0.1\\nuser ops\\nport 22\\n'\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var cfgBuf strings.Builder
	for i := range maxDiscoveredSSHConfigAliases + 15 {
		fmt.Fprintf(&cfgBuf, "Host node-%03d\n  HostName 10.0.0.%d\n", i, (i%250)+1)
	}
	cfgPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfgBuf.String()), 0o600))

	resp1, err := DiscoverSSHConfigHosts(context.Background(), cfgPath)
	require.NoError(t, err)
	assert.True(t, resp1.GetSshAvailable())
	assert.Len(t, resp1.GetHosts(), maxDiscoveredSSHConfigAliases, "DiscoverSSHConfigHosts must cap resolved aliases")
	assert.Equal(t, "node-000", resp1.GetHosts()[0].GetAlias())
	assert.Equal(t, fmt.Sprintf("node-%03d", maxDiscoveredSSHConfigAliases-1), resp1.GetHosts()[maxDiscoveredSSHConfigAliases-1].GetAlias())

	// Mutating the returned response must not pollute the cache.
	resp1.GetHosts()[0].AlreadySaved = true

	// Reset log and call again with unchanged config: must hit cache with 0 ssh forks!
	require.NoError(t, os.WriteFile(callsLog, nil, 0o600))
	resp2, err := DiscoverSSHConfigHosts(context.Background(), cfgPath)
	require.NoError(t, err)
	assert.Len(t, resp2.GetHosts(), maxDiscoveredSSHConfigAliases)
	assert.False(t, resp2.GetHosts()[0].GetAlreadySaved(), "cached response must be cloned before returning")
	rawCalls, err := os.ReadFile(callsLog)
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(string(rawCalls)), "unchanged config must hit cache without spawning ssh -V or ssh -G")

	// Updating the config file invalidates the cache immediately.
	require.NoError(t, os.WriteFile(cfgPath, []byte("Host refreshed\n  HostName 10.1.2.3\n"), 0o600))
	resp3, err := DiscoverSSHConfigHosts(context.Background(), cfgPath)
	require.NoError(t, err)
	require.Len(t, resp3.GetHosts(), 1)
	assert.Equal(t, "refreshed", resp3.GetHosts()[0].GetAlias())
}

func TestDiscoverSSHConfigHostsReturnsCancelError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o700))
	startedFile := filepath.Join(dir, "started")
	fakeSSH := filepath.Join(binDir, "ssh")
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\n"+
		"if [ \"$1\" = \"-V\" ]; then\n"+
		"  printf 'OpenSSH_9.9p1\\n' >&2\n"+
		"  exit 0\n"+
		"fi\n"+
		"printf '1\\n' > '"+startedFile+"'\n"+
		"exec sleep 30\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfgPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfgPath, []byte("Host alpha\n  HostName 10.0.0.1\nHost beta\n  HostName 10.0.0.2\n"), 0o600))

	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		resp *leapmuxv1.DiscoverSshConfigHostsResponse
		err  error
	}
	resCh := make(chan result, 1)
	go func() {
		resp, err := DiscoverSSHConfigHosts(ctx, cfgPath)
		resCh <- result{resp: resp, err: err}
	}()

	require.Eventually(t, func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	}, 10*time.Second, 5*time.Millisecond)
	cancel()

	got := <-resCh
	assert.ErrorIs(t, got.err, context.Canceled)
	assert.Nil(t, got.resp)
}

func TestDiscoverSSHConfigHostsIgnoresOutOfRangePort(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o700))
	fakeSSH := filepath.Join(binDir, "ssh")
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\n"+
		"if [ \"$1\" = \"-V\" ]; then\n"+
		"  printf 'OpenSSH_9.9p1\\n' >&2\n"+
		"  exit 0\n"+
		"fi\n"+
		"printf 'hostname 10.0.0.1\\nuser ops\\nport 70000\\n'\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfgPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfgPath, []byte("Host badport\n  HostName 10.0.0.1\n"), 0o600))

	resp, err := DiscoverSSHConfigHosts(context.Background(), cfgPath)
	require.NoError(t, err)
	require.Len(t, resp.GetHosts(), 1)
	assert.Equal(t, int32(0), resp.GetHosts()[0].GetPort())
}
