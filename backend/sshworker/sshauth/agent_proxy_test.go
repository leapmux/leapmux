package sshauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	home := t.TempDir()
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
		userHomeDir: func() (string, error) { return home, nil },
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
	assert.Equal(t, filepath.Join(home, "Library", "Group Containers", "agent.sock"), res.SocketPath)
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

func TestHostAgentProxyCloseWhileClientOpenAndUpstreamStalled(t *testing.T) {
	t.Parallel()

	t.Run("active client connection held open", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		vault := NewCredentialVault(VaultOptions{})
		_, edPriv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		localEd, err := vault.StoreKey("key-open", "/home/alice/.ssh/id_ed25519", edPriv)
		require.NoError(t, err)

		proxy, err := NewHostAgentProxy(HostAgentProxyOptions{
			InitialKeys: []*UnlockedKey{localEd},
		})
		require.NoError(t, err)

		conn, err := dialUpstreamAgent(ctx, proxy.SocketPath())
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()

		// Complete one List RPC so we know the proxy accepted and is actively serving conn.
		keys, err := agent.NewClient(conn).List()
		require.NoError(t, err)
		require.Len(t, keys, 1)

		// Keep conn open and close the proxy: Close must close active conns and return promptly.
		closeDone := make(chan error, 1)
		go func() {
			closeDone <- proxy.Close()
		}()
		select {
		case closeErr := <-closeDone:
			require.NoError(t, closeErr)
		case <-ctx.Done():
			t.Fatal("HostAgentProxy.Close deadlocked while a client connection stayed open")
		}
	})

	t.Run("stalled upstream dial cancels immediately on Close", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		dialStarted := make(chan struct{}, 1)
		dialCanceled := make(chan struct{}, 1)
		releaseDial := make(chan struct{})
		defer close(releaseDial)

		proxy, err := NewHostAgentProxy(HostAgentProxyOptions{
			UpstreamSocket: "stalled-upstream",
			DialUpstream: func(dialCtx context.Context, _ string) (net.Conn, error) {
				select {
				case dialStarted <- struct{}{}:
				default:
				}
				select {
				case <-dialCtx.Done():
					select {
					case dialCanceled <- struct{}{}:
					default:
					}
					return nil, dialCtx.Err()
				case <-releaseDial:
					return nil, net.ErrClosed
				}
			},
		})
		require.NoError(t, err)

		conn, err := dialUpstreamAgent(ctx, proxy.SocketPath())
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()

		go func() {
			_, _ = agent.NewClient(conn).List()
		}()

		select {
		case <-dialStarted:
		case <-ctx.Done():
			t.Fatal("timed out waiting for upstream dial to start")
		}

		closeDone := make(chan error, 1)
		go func() {
			closeDone <- proxy.Close()
		}()

		select {
		case <-dialCanceled:
		case <-ctx.Done():
			t.Fatal("HostAgentProxy.Close did not cancel stalled upstream dial context")
		}
		select {
		case closeErr := <-closeDone:
			require.NoError(t, closeErr)
		case <-ctx.Done():
			t.Fatal("HostAgentProxy.Close deadlocked on stalled upstream dial")
		}
	})
}

func TestHostAgentProxyLocalSignSkipsUpstreamAndNegativeCachesFailedDial(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	vault := NewCredentialVault(VaultOptions{})
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	localEd, err := vault.StoreKey("key-local-only", "/home/alice/.ssh/id_ed25519", edPriv)
	require.NoError(t, err)

	var upstreamDials atomic.Int32
	proxy, err := NewHostAgentProxy(HostAgentProxyOptions{
		InitialKeys:    []*UnlockedKey{localEd},
		UpstreamSocket: "dead-upstream",
		DialUpstream: func(_ context.Context, _ string) (net.Conn, error) {
			upstreamDials.Add(1)
			return nil, net.ErrClosed
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = proxy.Close() })

	conn, err := dialUpstreamAgent(ctx, proxy.SocketPath())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	client := agent.NewClient(conn)

	// Local signing must succeed without dialing upstream.
	sig, err := client.SignWithFlags(localEd.PublicKey, []byte("challenge"), 0)
	require.NoError(t, err)
	require.NoError(t, localEd.PublicKey.Verify([]byte("challenge"), sig))
	assert.Zero(t, upstreamDials.Load(), "signing a local key must not dial upstream")

	// Calling List twice on the same connection after an upstream dial failure
	// must negative-cache the failure and dial upstream only once.
	keys1, err := client.List()
	require.NoError(t, err)
	require.Len(t, keys1, 1)
	keys2, err := client.List()
	require.NoError(t, err)
	require.Len(t, keys2, 1)
	assert.Equal(t, int32(1), upstreamDials.Load(), "failed upstream dial must be negative-cached per connection")
}

func TestUpstreamAgentResolverSingleflightAndInvalidateDuringProbe(t *testing.T) {
	t.Parallel()

	t.Run("concurrent Resolve calls coalesce into a single login-shell probe", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		var probeCalls atomic.Int32
		probeStarted := make(chan struct{}, 1)
		releaseProbe := make(chan struct{})
		var releaseOnce sync.Once
		doRelease := func() { releaseOnce.Do(func() { close(releaseProbe) }) }
		defer doRelease()

		resolver := &UpstreamAgentResolver{
			probeLoginShell: func(probeCtx context.Context) (string, bool) {
				probeCalls.Add(1)
				select {
				case probeStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseProbe:
					return "/tmp/coalesced.sock", true
				case <-probeCtx.Done():
					return "", false
				}
			},
			getenv:      func(string) string { return "" },
			userHomeDir: func() (string, error) { return "/Users/alice", nil },
		}

		const workers = 5
		results := make([]UpstreamAgentResult, workers)
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := range workers {
			go func(idx int) {
				defer wg.Done()
				results[idx] = resolver.Resolve(ctx, "")
			}(i)
		}

		select {
		case <-probeStarted:
		case <-ctx.Done():
			t.Fatal("timed out waiting for login-shell probe to start")
		}
		extraDone := make(chan UpstreamAgentResult, 1)
		go func() {
			extraDone <- resolver.Resolve(ctx, "")
		}()

		doRelease()

		wg.Wait()
		extraRes := <-extraDone

		assert.Equal(t, int32(1), probeCalls.Load(), "concurrent Resolve calls must share a single login-shell probe")
		for i, res := range results {
			assert.Equal(t, "/tmp/coalesced.sock", res.SocketPath, "caller %d", i)
		}
		assert.Equal(t, "/tmp/coalesced.sock", extraRes.SocketPath)
	})

	t.Run("InvalidateCache during an in-flight probe discards stale result", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		var probeCalls atomic.Int32
		firstStarted := make(chan struct{}, 1)
		releaseFirst := make(chan struct{})
		var releaseOnce sync.Once
		doRelease := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
		defer doRelease()

		resolver := &UpstreamAgentResolver{
			probeLoginShell: func(probeCtx context.Context) (string, bool) {
				n := probeCalls.Add(1)
				if n == 1 {
					select {
					case firstStarted <- struct{}{}:
					default:
					}
					select {
					case <-releaseFirst:
						return "/tmp/stale-agent.sock", true
					case <-probeCtx.Done():
						return "", false
					}
				}
				return "/tmp/fresh-agent.sock", true
			},
			getenv:      func(string) string { return "" },
			userHomeDir: func() (string, error) { return "/Users/alice", nil },
		}

		firstDone := make(chan UpstreamAgentResult, 1)
		go func() {
			firstDone <- resolver.Resolve(ctx, "")
		}()

		select {
		case <-firstStarted:
		case <-ctx.Done():
			t.Fatal("timed out waiting for first probe to start")
		}

		// Invalidate while the first probe is still blocked in flight.
		resolver.InvalidateCache()

		// Release the first probe; its stale result must NOT populate the cache.
		doRelease()
		<-firstDone

		// Next Resolve must run a fresh probe and return the fresh socket.
		fresh := resolver.Resolve(ctx, "")
		assert.Equal(t, "/tmp/fresh-agent.sock", fresh.SocketPath, "stale in-flight probe must not repopulate cache after InvalidateCache")
		assert.Equal(t, int32(2), probeCalls.Load())
	})
}
