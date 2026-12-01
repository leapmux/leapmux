package sshworker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
