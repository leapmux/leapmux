package sshworker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestParseTarget(t *testing.T) {
	t.Parallel()

	valid := []struct {
		raw       string
		wantHost  string
		wantUser  string
		wantPort  int32
		wantCanon string
	}{
		{"devbox", "devbox", "", 0, "devbox"},
		{"u@h:2222", "h", "u", 2222, "u@h:2222"},
		{"alice@10.0.0.5", "10.0.0.5", "alice", 0, "alice@10.0.0.5"},
		{"[::1]:2222", "::1", "", 2222, "[::1]:2222"},
		{"alice@[::1]:2222", "::1", "alice", 2222, "alice@[::1]:2222"},
		{"ssh://u@h:2222", "h", "u", 2222, "u@h:2222"},
		{"ssh://[::1]:2222", "::1", "", 2222, "[::1]:2222"},
		{"ssh://devbox", "devbox", "", 0, "devbox"},
		{"alice@BOX.EXAMPLE:2222", "BOX.EXAMPLE", "alice", 2222, "alice@box.example:2222"},
	}
	for _, tc := range valid {
		t.Run("valid_"+tc.raw, func(t *testing.T) {
			got, err := ParseTarget(tc.raw)
			require.NoError(t, err)
			assert.Equal(t, tc.wantHost, got.Host)
			assert.Equal(t, tc.wantUser, got.User)
			assert.Equal(t, tc.wantPort, got.Port)
			assert.Equal(t, tc.wantCanon, got.Canonical)
		})
	}

	invalid := []string{
		"",
		"-oProxyCommand=id",
		"devbox:0",
		"devbox:65536",
		"devbox:-1",
		"devbox:abc",
		"devbox:",
		"@devbox",
		"alice@",
		"alice@dev box",
		"alice@devbox\n",
		"alice@devbox\x00",
		"ssh://u@h:2222/path",
		"http://example.com",
		"user%h@devbox",
		"-user@devbox",
		"[::1",
		"[not-an-ip]:22",
	}
	for _, raw := range invalid {
		t.Run("invalid_"+raw, func(t *testing.T) {
			_, err := ParseTarget(raw)
			assert.Error(t, err)
		})
	}
}

func TestValidateConfig(t *testing.T) {
	t.Parallel()

	t.Run("valid config with allowlisted extra_ssh_options", func(t *testing.T) {
		cfg := &leapmuxv1.SshHostConfig{
			Target:          "alice@gpu-box:2222",
			DisplayName:     "GPU Box",
			User:            "bob",
			Port:            2200,
			IdentityFile:    "~/.ssh/id_ed25519",
			ProxyJump:       "bastion1,admin@bastion2:2222",
			RemoteDataDir:   "~/.local/share/leapmux/ssh-worker",
			ExtraSshOptions: []string{"ConnectTimeout=15", "PreferredAuthentications=publickey"},
		}
		require.NoError(t, ValidateConfig(cfg))
	})

	badCases := []struct {
		name string
		cfg  *leapmuxv1.SshHostConfig
	}{
		{"nil config", nil},
		{"port negative", &leapmuxv1.SshHostConfig{Target: "devbox", Port: -1}},
		{"port above 65535", &leapmuxv1.SshHostConfig{Target: "devbox", Port: 65536}},
		{"user leading dash", &leapmuxv1.SshHostConfig{Target: "devbox", User: "-x"}},
		{"user newline", &leapmuxv1.SshHostConfig{Target: "devbox", User: "alice\nbob"}},
		{"user percent", &leapmuxv1.SshHostConfig{Target: "devbox", User: "a%h"}},
		{"proxy_jump leading dash", &leapmuxv1.SshHostConfig{Target: "devbox", ProxyJump: "-x"}},
		{"proxy_jump empty hop", &leapmuxv1.SshHostConfig{Target: "devbox", ProxyJump: "bastion,"}},
		{"proxy_jump percent", &leapmuxv1.SshHostConfig{Target: "devbox", ProxyJump: "bastion%h"}},
		{"identity_file leading dash", &leapmuxv1.SshHostConfig{Target: "devbox", IdentityFile: "-id"}},
		{"identity_file percent", &leapmuxv1.SshHostConfig{Target: "devbox", IdentityFile: "~/.ssh/%r"}},
		{"identity_file newline", &leapmuxv1.SshHostConfig{Target: "devbox", IdentityFile: "~/.ssh/id\n"}},
		{"remote_data_dir root slash", &leapmuxv1.SshHostConfig{Target: "devbox", RemoteDataDir: "/"}},
		{"remote_data_dir bare tilde", &leapmuxv1.SshHostConfig{Target: "devbox", RemoteDataDir: "~"}},
		{"remote_data_dir dotdot", &leapmuxv1.SshHostConfig{Target: "devbox", RemoteDataDir: "~/.local/../etc"}},
		{"remote_data_dir dot segment", &leapmuxv1.SshHostConfig{Target: "devbox", RemoteDataDir: "/var/./tmp"}},
		{"remote_data_dir newline", &leapmuxv1.SshHostConfig{Target: "devbox", RemoteDataDir: "/tmp/a\nb"}},
		{"extra_ssh_options missing equals", &leapmuxv1.SshHostConfig{Target: "devbox", ExtraSshOptions: []string{"ConnectTimeout"}}},
		{"extra_ssh_options whitespace", &leapmuxv1.SshHostConfig{Target: "devbox", ExtraSshOptions: []string{"ConnectTimeout=15 -o LocalCommand=id"}}},
	}

	forbiddenOptions := []string{
		"LocalCommand=id",
		"ProxyCommand=id",
		"RemoteCommand=id",
		"PermitLocalCommand=yes",
		"KnownHostsCommand=id",
		"ControlPath=/tmp/x",
		"ControlMaster=yes",
		"ControlPersist=yes",
		"StrictHostKeyChecking=no",
		"UserKnownHostsFile=/dev/null",
		"GlobalKnownHostsFile=/dev/null",
		"ForwardAgent=yes",
		"IdentityAgent=/tmp/agent",
		"PKCS11Provider=/tmp/evil.so",
		"SecurityKeyProvider=/tmp/evil.so",
		"Include=/etc/passwd",
		"Match=all",
		"LocalForward=8080:127.0.0.1:80",
		"RemoteForward=8080:127.0.0.1:80",
		"DynamicForward=1080",
		"VerifyHostKeyDNS=yes",
		"SendEnv=*",
		"SetEnv=FOO=bar",
	}
	for _, opt := range forbiddenOptions {
		badCases = append(badCases, struct {
			name string
			cfg  *leapmuxv1.SshHostConfig
		}{
			name: "forbidden_" + opt,
			cfg:  &leapmuxv1.SshHostConfig{Target: "devbox", ExtraSshOptions: []string{opt}},
		})
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, ValidateConfig(tc.cfg))
		})
	}

	assert.Error(t, ValidateConfig(&leapmuxv1.SshHostConfig{Target: "devbox", BinarySource: leapmuxv1.SshBinarySource(99)}))
	assert.Error(t, ValidateConfig(&leapmuxv1.SshHostConfig{Target: "devbox", BinarySource: leapmuxv1.SshBinarySource(-1)}))
	assert.Error(t, ValidateConfig(&leapmuxv1.SshHostConfig{Target: "devbox", TransportMode: leapmuxv1.SshTransportMode(99)}))
	assert.Error(t, ValidateConfig(&leapmuxv1.SshHostConfig{Target: "devbox", TransportMode: leapmuxv1.SshTransportMode(-1)}))
}

func TestValidateConfinedIdentityFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))

	keyInSSH := filepath.Join(sshDir, "id_ed25519")
	require.NoError(t, os.WriteFile(keyInSSH, []byte("dummy"), 0o600))
	outsideFile := filepath.Join(home, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("secret"), 0o600))
	escapeLink := filepath.Join(sshDir, "escape_link")
	require.NoError(t, os.Symlink(outsideFile, escapeLink))
	escapeDirLink := filepath.Join(sshDir, "escape_dir")
	require.NoError(t, os.Symlink(home, escapeDirLink))
	danglingEscapeLink := filepath.Join(sshDir, "dangling_escape")
	require.NoError(t, os.Symlink(filepath.Join(home, "does_not_exist.key"), danglingEscapeLink))

	assert.NoError(t, ValidateConfinedIdentityFile(""))
	assert.NoError(t, ValidateConfinedIdentityFile("~/.ssh/id_ed25519"))
	assert.NoError(t, ValidateConfinedIdentityFile(keyInSSH))
	assert.Error(t, ValidateConfinedIdentityFile(outsideFile))
	assert.Error(t, ValidateConfinedIdentityFile("/etc/passwd"))
	assert.Error(t, ValidateConfinedIdentityFile("~/.ssh/../secret.txt"))
	assert.Error(t, ValidateConfinedIdentityFile(escapeLink))
	assert.Error(t, ValidateConfinedIdentityFile(filepath.Join(escapeDirLink, "nonexistent", "sub", "id_rsa")))
	assert.Error(t, ValidateConfinedIdentityFile(danglingEscapeLink))
	assert.Error(t, ValidateConfinedIdentityFile("~/.ssh"))
	assert.Error(t, ValidateConfinedIdentityFile("relative_key"))
}

func TestNormalizeAndValidateConfig(t *testing.T) {
	t.Parallel()

	_, _, err := NormalizeAndValidateConfig(nil)
	require.ErrorContains(t, err, "ssh host config is required")

	cfg, canon, err := NormalizeAndValidateConfig(&leapmuxv1.SshHostConfig{
		Target:          "  alice@BOX.EXAMPLE:2222  ",
		DisplayName:     "  GPU Box  ",
		User:            "  bob  ",
		Port:            2200,
		IdentityFile:    "  ~/.ssh/id_ed25519  ",
		ProxyJump:       "  bastion  ",
		RemoteDataDir:   "  ~/.local/share/leapmux/ssh-worker  ",
		ExtraSshOptions: []string{"ConnectTimeout=15"},
	})
	require.NoError(t, err)
	assert.Equal(t, "alice@BOX.EXAMPLE:2222", cfg.GetTarget())
	assert.Equal(t, "GPU Box", cfg.GetDisplayName())
	assert.Equal(t, "bob", cfg.GetUser())
	assert.Equal(t, "~/.ssh/id_ed25519", cfg.GetIdentityFile())
	assert.Equal(t, "bastion", cfg.GetProxyJump())
	assert.Equal(t, "~/.local/share/leapmux/ssh-worker", cfg.GetRemoteDataDir())
	assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, cfg.GetBinarySource())
	assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO, cfg.GetTransportMode())
	assert.Equal(t, "bob@box.example:2200", canon)

	// Input slice mutation must not alias the normalized copy.
	in := &leapmuxv1.SshHostConfig{Target: "devbox", ExtraSshOptions: []string{"ConnectTimeout=10"}}
	norm, _, err := NormalizeAndValidateConfig(in)
	require.NoError(t, err)
	in.ExtraSshOptions[0] = "ConnectTimeout=99"
	assert.Equal(t, []string{"ConnectTimeout=10"}, norm.GetExtraSshOptions())
}

func TestConnectionFieldsChanged(t *testing.T) {
	t.Parallel()

	base := func() *leapmuxv1.SshHostConfig {
		return &leapmuxv1.SshHostConfig{
			Target:          "devbox",
			DisplayName:     "Dev Box",
			User:            "alice",
			Port:            2222,
			IdentityFile:    "~/.ssh/id_ed25519",
			ProxyJump:       "bastion",
			RemoteDataDir:   "~/.local/share/leapmux/ssh-worker",
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
			AutoConnect:     false,
			ForwardAgent:    false,
			ExtraSshOptions: []string{"ConnectTimeout=15"},
		}
	}

	// Display-only metadata edits do not trigger reconnect.
	metaOnly := base()
	metaOnly.DisplayName = "Renamed Box"
	metaOnly.AutoConnect = true
	assert.False(t, ConnectionFieldsChanged(base(), metaOnly))

	mutations := []struct {
		name   string
		mutate func(*leapmuxv1.SshHostConfig)
	}{
		{"target", func(c *leapmuxv1.SshHostConfig) { c.Target = "prodbox" }},
		{"user", func(c *leapmuxv1.SshHostConfig) { c.User = "bob" }},
		{"port", func(c *leapmuxv1.SshHostConfig) { c.Port = 2200 }},
		{"identity_file", func(c *leapmuxv1.SshHostConfig) { c.IdentityFile = "~/.ssh/other" }},
		{"proxy_jump", func(c *leapmuxv1.SshHostConfig) { c.ProxyJump = "jump2" }},
		{"remote_data_dir", func(c *leapmuxv1.SshHostConfig) { c.RemoteDataDir = "/var/tmp/lmx" }},
		{"forward_agent", func(c *leapmuxv1.SshHostConfig) { c.ForwardAgent = true }},
		{"extra_ssh_options", func(c *leapmuxv1.SshHostConfig) { c.ExtraSshOptions = []string{"ConnectTimeout=30"} }},
		{"binary_source", func(c *leapmuxv1.SshHostConfig) { c.BinarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD }},
		{"transport_mode", func(c *leapmuxv1.SshHostConfig) {
			c.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE
		}},
		{"non_interactive_only", func(c *leapmuxv1.SshHostConfig) {
			c.NonInteractiveOnly = true
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			next := base()
			tc.mutate(next)
			assert.True(t, ConnectionFieldsChanged(base(), next))
			assert.NotEqual(t, ParkedTestConfigHash(base()), ParkedTestConfigHash(next))
		})
	}

	assert.Equal(t, ParkedTestConfigHash(base()), ParkedTestConfigHash(metaOnly))
	assert.Equal(t, ParkedTestConfigHash(nil), ParkedTestConfigHash(&leapmuxv1.SshHostConfig{}))
	assert.False(t, ConnectionFieldsChanged(nil, &leapmuxv1.SshHostConfig{}))

	// Guard against adding a field to SshHostConfig without updating the
	// mutation matrix or supporting a non-scalar field in ParkedTestConfigHash.
	covered := make(map[string]bool, len(mutations)+2)
	covered["display_name"] = true
	covered["auto_connect"] = true
	for _, tc := range mutations {
		covered[tc.name] = true
	}
	fds := (&leapmuxv1.SshHostConfig{}).ProtoReflect().Descriptor().Fields()
	for i := range fds.Len() {
		fd := fds.Get(i)
		assert.False(t, fd.IsMap(), "ParkedTestConfigHash requires map handling for %s", fd.Name())
		assert.NotEqual(t, "message", fd.Kind().String(), "ParkedTestConfigHash requires message handling for %s", fd.Name())
		assert.True(t, covered[string(fd.Name())], "SshHostConfig field %q missing from TestConnectionFieldsChanged", fd.Name())
	}
}

func TestConnectionFieldsChangedNonInteractiveOnly(t *testing.T) {
	t.Parallel()

	prev := &leapmuxv1.SshHostConfig{Target: "devbox", NonInteractiveOnly: false}
	next := &leapmuxv1.SshHostConfig{Target: "devbox", NonInteractiveOnly: true}
	assert.True(t, ConnectionFieldsChanged(prev, next))

	norm, _, err := NormalizeAndValidateConfig(next)
	require.NoError(t, err)
	assert.True(t, norm.GetNonInteractiveOnly())
}
