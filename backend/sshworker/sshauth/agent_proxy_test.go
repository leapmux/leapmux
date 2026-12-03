package sshauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
)

func TestPlanAgentOptionsConditionalInterpositionAndForwardAgentIsolation(t *testing.T) {
	t.Parallel()

	upstreamShell := UpstreamAgentResult{
		SocketPath: "/tmp/user-agent/sock with space.sock",
		Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_LOGIN_SHELL,
		Detail:     "/tmp/user-agent/sock with space.sock",
	}
	upstreamProcess := UpstreamAgentResult{
		SocketPath: "/tmp/proc-agent.sock",
		Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_PROCESS_ENV,
		Detail:     "/tmp/proc-agent.sock",
	}
	upstreamWin := UpstreamAgentResult{
		SocketPath: `\\.\pipe\openssh-ssh-agent`,
		Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_OS_DEFAULT,
		Detail:     `\\.\pipe\openssh-ssh-agent`,
	}
	explicitNone := UpstreamAgentResult{
		Source:       desktopv1.SshAgentSource_SSH_AGENT_SOURCE_NONE,
		Detail:       "IdentityAgent none",
		ExplicitNone: true,
	}

	// Zero local signers + login-shell upstream: zero proxy interposition,
	// propagates SSH_AUTH_SOCK for login-shell discovery.
	plan := PlanAgentOptions(0, "/tmp/lmx-proxy.sock", upstreamShell, false)
	assert.Empty(t, plan.IdentityAgentPath, "zero local signers must not interpose HostAgentProxy")
	assert.Equal(t, upstreamShell.SocketPath, plan.SSHAuthSockEnv)
	assert.Equal(t, "no", plan.ForwardAgentValue)

	// Zero local signers + OS default (Windows pipe): propagates SSH_AUTH_SOCK.
	plan = PlanAgentOptions(0, "/tmp/lmx-proxy.sock", upstreamWin, false)
	assert.Empty(t, plan.IdentityAgentPath)
	assert.Equal(t, upstreamWin.SocketPath, plan.SSHAuthSockEnv)

	// Zero local signers + process env: no proxy interposition and no redundant env override.
	plan = PlanAgentOptions(0, "/tmp/lmx-proxy.sock", upstreamProcess, false)
	assert.Empty(t, plan.IdentityAgentPath)
	assert.Empty(t, plan.SSHAuthSockEnv)

	// Zero local signers + IdentityAgent none: no proxy, no SSH_AUTH_SOCK, ForwardAgent=no.
	plan = PlanAgentOptions(0, "/tmp/lmx-proxy.sock", explicitNone, true)
	assert.Empty(t, plan.IdentityAgentPath)
	assert.Empty(t, plan.SSHAuthSockEnv)
	assert.Equal(t, "no", plan.ForwardAgentValue)

	// >= 1 local signer + ForwardAgent=true: interposes HostAgentProxy on BOTH
	// IdentityAgentPath and SSH_AUTH_SOCK (for -J jump sub-ssh), while
	// ForwardAgentValue points strictly to the escaped upstream socket — NEVER
	// LeapMux's proxy socket!
	plan = PlanAgentOptions(1, "/tmp/lmx-proxy.sock", upstreamShell, true)
	assert.Equal(t, "/tmp/lmx-proxy.sock", plan.IdentityAgentPath)
	assert.Equal(t, "/tmp/lmx-proxy.sock", plan.SSHAuthSockEnv)
	assert.Equal(t, `"/tmp/user-agent/sock with space.sock"`, plan.ForwardAgentValue)
	assert.NotContains(t, plan.ForwardAgentValue, "lmx-proxy")

	// >= 1 local signer + ForwardAgent=true with no upstream agent: ForwardAgent=no.
	plan = PlanAgentOptions(1, "/tmp/lmx-proxy.sock", UpstreamAgentResult{Source: desktopv1.SshAgentSource_SSH_AGENT_SOURCE_NONE}, true)
	assert.Equal(t, "/tmp/lmx-proxy.sock", plan.IdentityAgentPath)
	assert.Equal(t, "/tmp/lmx-proxy.sock", plan.SSHAuthSockEnv)
	assert.Equal(t, "no", plan.ForwardAgentValue)
}

func TestUpstreamAgentResolverPriorityExpansionAndCacheRefresh(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var shellProbeCalls atomic.Int32
	shellVal := "/tmp/login-shell-1.sock"
	var shellMu sync.Mutex

	envMap := map[string]string{
		"SSH_AUTH_SOCK": "/tmp/proc-env.sock",
		"CUSTOM_DIR":    "/var/run/custom",
	}

	resolver := &UpstreamAgentResolver{
		probeLoginShell: func(context.Context) (string, bool) {
			shellProbeCalls.Add(1)
			shellMu.Lock()
			defer shellMu.Unlock()
			return shellVal, shellVal != ""
		},
		getenv:      func(k string) string { return envMap[k] },
		userHomeDir: func() (string, error) { return "/Users/alice", nil },
		goos:        "windows",
		pipeExists:  func(path string) bool { return path == windowsOpenSSHAgent },
	}

	// Tier 1a: IdentityAgent none disables agent discovery without probing login shell.
	res := resolver.Resolve(ctx, "none")
	assert.True(t, res.ExplicitNone)
	assert.Empty(t, res.SocketPath)
	assert.Equal(t, desktopv1.SshAgentSource_SSH_AGENT_SOURCE_NONE, res.Source)
	assert.Zero(t, shellProbeCalls.Load())

	// Tier 1b: ssh_config IdentityAgent expands ~/ and $ENV.
	res = resolver.Resolve(ctx, "~/Library/Group Containers/agent.sock")
	assert.Equal(t, "/Users/alice/Library/Group Containers/agent.sock", res.SocketPath)
	assert.Equal(t, desktopv1.SshAgentSource_SSH_AGENT_SOURCE_SSH_CONFIG, res.Source)

	res = resolver.Resolve(ctx, "$CUSTOM_DIR/agent.sock")
	assert.Equal(t, "/var/run/custom/agent.sock", res.SocketPath)
	assert.Equal(t, desktopv1.SshAgentSource_SSH_AGENT_SOURCE_SSH_CONFIG, res.Source)

	// Tier 1c: literal "SSH_AUTH_SOCK" falls through to Tier 2 (login shell).
	res = resolver.Resolve(ctx, "SSH_AUTH_SOCK")
	assert.Equal(t, "/tmp/login-shell-1.sock", res.SocketPath)
	assert.Equal(t, desktopv1.SshAgentSource_SSH_AGENT_SOURCE_LOGIN_SHELL, res.Source)
	assert.Equal(t, int32(1), shellProbeCalls.Load())

	// Second resolve reuses cached login-shell probe (still 1 call).
	res = resolver.Resolve(ctx, "")
	assert.Equal(t, "/tmp/login-shell-1.sock", res.SocketPath)
	assert.Equal(t, int32(1), shellProbeCalls.Load())

	// Refresh invalidates cache and picks up rotated login-shell socket.
	shellMu.Lock()
	shellVal = "/tmp/login-shell-2.sock"
	shellMu.Unlock()
	res = resolver.DiscoverDiagnostics(ctx, true)
	assert.Equal(t, "/tmp/login-shell-2.sock", res.SocketPath)
	assert.Equal(t, int32(2), shellProbeCalls.Load())

	// Tier 3: when login shell returns empty, falls back to process SSH_AUTH_SOCK.
	shellMu.Lock()
	shellVal = ""
	shellMu.Unlock()
	resolver.InvalidateCache()
	res = resolver.Resolve(ctx, "")
	assert.Equal(t, "/tmp/proc-env.sock", res.SocketPath)
	assert.Equal(t, desktopv1.SshAgentSource_SSH_AGENT_SOURCE_PROCESS_ENV, res.Source)

	// Tier 4: when process SSH_AUTH_SOCK is also empty on Windows, falls back to OS default pipe.
	envMap["SSH_AUTH_SOCK"] = ""
	res = resolver.Resolve(ctx, "")
	assert.Equal(t, windowsOpenSSHAgent, res.SocketPath)
	assert.Equal(t, desktopv1.SshAgentSource_SSH_AGENT_SOURCE_OS_DEFAULT, res.Source)
}

type spyUpstreamAgent struct {
	agent.ExtendedAgent
	mu             sync.Mutex
	sessionBindCnt int
}

func (s *spyUpstreamAgent) Extension(extensionType string, contents []byte) ([]byte, error) {
	if extensionType == sessionBindExtensionType {
		s.mu.Lock()
		s.sessionBindCnt++
		s.mu.Unlock()
		return nil, nil
	}
	return nil, agent.ErrExtensionUnsupported
}

func TestHostAgentProxyIsolationRSASHA2ReadOnlyAndPerConnUpstream(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Create one LeapMux-managed RSA 2048 key and one LeapMux-managed Ed25519 key in vault.
	vault := NewCredentialVault(VaultOptions{})
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	localRSA, err := vault.StoreKey("key-rsa", "/home/alice/.ssh/id_rsa", rsaPriv)
	require.NoError(t, err)

	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	localEd, err := vault.StoreKey("key-ed", "/home/alice/.ssh/id_ed25519", edPriv)
	require.NoError(t, err)

	// Create a distinct upstream Ed25519 key served by an in-memory upstream agent.
	_, upPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	upSigner, err := ssh.NewSignerFromKey(upPriv)
	require.NoError(t, err)
	upKeyring := agent.NewKeyring().(agent.ExtendedAgent)
	require.NoError(t, upKeyring.Add(agent.AddedKey{PrivateKey: upPriv, Comment: "upstream-key"}))

	var (
		upstreamDials   atomic.Int32
		upstreamSpiesMu sync.Mutex
		upstreamSpies   []*spyUpstreamAgent
	)
	dialUpstream := func(_ context.Context, _ string) (net.Conn, error) {
		upstreamDials.Add(1)
		c1, c2 := net.Pipe()
		spy := &spyUpstreamAgent{ExtendedAgent: upKeyring}
		upstreamSpiesMu.Lock()
		upstreamSpies = append(upstreamSpies, spy)
		upstreamSpiesMu.Unlock()
		go func() {
			defer func() { _ = c2.Close() }()
			_ = agent.ServeAgent(spy, c2)
		}()
		return c1, nil
	}

	proxy, err := NewHostAgentProxy(HostAgentProxyOptions{
		InitialKeys:    []*UnlockedKey{localRSA, localEd},
		UpstreamSocket: "mock-upstream",
		DialUpstream:   dialUpstream,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = proxy.Close() })

	dialProxy := func() (agent.ExtendedAgent, func()) {
		conn, dErr := dialUpstreamAgent(ctx, proxy.SocketPath())
		require.NoError(t, dErr)
		return agent.NewClient(conn), func() { _ = conn.Close() }
	}

	// Client 1: local authentication (session-bind is_forwarding == false).
	client1, close1 := dialProxy()
	defer close1()

	bindLocal := ssh.Marshal(sessionBindPayload{
		HostKey:      []byte("hostkey"),
		SessionID:    []byte("sess-local"),
		Signature:    []byte("sig"),
		IsForwarding: false,
	})
	_, err = client1.Extension(sessionBindExtensionType, bindLocal)
	require.NoError(t, err)

	keys1, err := client1.List()
	require.NoError(t, err)
	require.Len(t, keys1, 3, "non-forwarded connection must see both local keys + upstream key")

	// Verify RSA SHA-256 and SHA-512 signing via SignWithFlags on local RSA key.
	sig256, err := client1.SignWithFlags(localRSA.PublicKey, []byte("payload"), agent.SignatureFlagRsaSha256)
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoRSASHA256, sig256.Format)
	require.NoError(t, localRSA.PublicKey.Verify([]byte("payload"), sig256))

	sig512, err := client1.SignWithFlags(localRSA.PublicKey, []byte("payload"), agent.SignatureFlagRsaSha512)
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoRSASHA512, sig512.Format)
	require.NoError(t, localRSA.PublicKey.Verify([]byte("payload"), sig512))

	// Verify local Ed25519 and upstream Ed25519 both sign cleanly on non-forwarded connection.
	sigEd, err := client1.Sign(localEd.PublicKey, []byte("payload"))
	require.NoError(t, err)
	require.NoError(t, localEd.PublicKey.Verify([]byte("payload"), sigEd))

	sigUp, err := client1.Sign(upSigner.PublicKey(), []byte("payload"))
	require.NoError(t, err)
	require.NoError(t, upSigner.PublicKey().Verify([]byte("payload"), sigUp))

	// Verify mutating operations are unconditionally refused.
	assert.Error(t, client1.Add(agent.AddedKey{PrivateKey: edPriv}))
	assert.Error(t, client1.Remove(localEd.PublicKey))
	assert.Error(t, client1.RemoveAll())
	assert.Error(t, client1.Lock([]byte("pw")))
	assert.Error(t, client1.Unlock([]byte("pw")))

	// Client 2: forwarded connection (session-bind is_forwarding == true).
	client2, close2 := dialProxy()
	defer close2()

	bindForward := ssh.Marshal(sessionBindPayload{
		HostKey:      []byte("hostkey"),
		SessionID:    []byte("sess-fwd"),
		Signature:    []byte("sig"),
		IsForwarding: true,
	})
	_, err = client2.Extension(sessionBindExtensionType, bindForward)
	require.NoError(t, err)

	// Forwarded List() must omit ALL LeapMux-managed keys and return ONLY upstream keys.
	keys2, err := client2.List()
	require.NoError(t, err)
	require.Len(t, keys2, 1)
	assert.Equal(t, upSigner.PublicKey().Marshal(), keys2[0].Blob)

	// Forwarded SignWithFlags() must REFUSE LeapMux-managed keys even if caller knows their blob.
	_, err = client2.SignWithFlags(localRSA.PublicKey, []byte("payload"), agent.SignatureFlagRsaSha256)
	assert.Error(t, err, "forwarded connection must refuse signing with LeapMux RSA key")
	_, err = client2.Sign(localEd.PublicKey, []byte("payload"))
	assert.Error(t, err, "forwarded connection must refuse signing with LeapMux Ed25519 key")

	// Forwarded SignWithFlags() still forwards upstream keys cleanly.
	sigUpFwd, err := client2.Sign(upSigner.PublicKey(), []byte("payload"))
	require.NoError(t, err)
	require.NoError(t, upSigner.PublicKey().Verify([]byte("payload"), sigUpFwd))

	// Verify per-connection upstream isolation: 2 distinct upstream dials occurred,
	// and Client 1 is completely unaffected by Client 2's is_forwarding=true state.
	assert.Equal(t, int32(2), upstreamDials.Load(), "each client connection must dial its own isolated upstream agent connection")
	sigLocalStillOK, err := client1.Sign(localEd.PublicKey, []byte("still-local"))
	require.NoError(t, err)
	require.NoError(t, localEd.PublicKey.Verify([]byte("still-local"), sigLocalStillOK))
}
