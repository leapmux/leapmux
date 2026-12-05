package sshtest

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestServerExecAndKeyRotation(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH sshtest integration test requires POSIX /bin/sh")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := New(Options{
		ExtraEnv: map[string]string{
			"TEST_VAR": "leapmux-ok",
			"HOME":     "/must-be-ignored",
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	cfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "testbox")
	require.NoError(t, err)

	// First exec accepts the initial host key into our isolated known_hosts
	// and confirms ExtraEnv and isolated RemoteHome.
	cmd := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "testbox",
		"printf '%s|%s' \"$TEST_VAR\" \"$HOME\"",
	)
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "leapmux-ok|"+srv.RemoteHome(), string(out))

	// Rotate host key: fingerprint changes and subsequent StrictHostKeyChecking=yes
	// fails with host key verification failure.
	oldFP := srv.HostKeyFingerprint()
	newFP, err := srv.RotateHostKey()
	require.NoError(t, err)
	assert.NotEqual(t, oldFP, newFP)
	assert.Equal(t, newFP, srv.HostKeyFingerprint())
	assert.True(t, strings.HasPrefix(newFP, "SHA256:"))

	cmd2 := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "testbox",
		"echo should-not-run",
	)
	out2, err := cmd2.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out2), "REMOTE HOST IDENTIFICATION HAS CHANGED")
}

func TestServerPacingAndDisconnectAll(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH sshtest integration test requires POSIX /bin/sh")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := New(Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	// Negative durations clamp to zero.
	srv.SetPacing(Pacing{HandshakeDelay: -time.Second, ExecDelay: -time.Millisecond})
	assert.Equal(t, Pacing{}, srv.Pacing())

	cfgDir := t.TempDir()
	cfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "pacebox")
	require.NoError(t, err)

	// Handshake + exec pacing adds at least the configured latency.
	srv.SetPacing(Pacing{
		HandshakeDelay: 120 * time.Millisecond,
		ExecDelay:      120 * time.Millisecond,
	})
	start := time.Now()
	cmd := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "pacebox",
		"printf ok",
	)
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "ok", string(out))
	assert.GreaterOrEqual(t, time.Since(start), 200*time.Millisecond)

	// Clearing pacing resets stored values to zero.
	srv.SetPacing(Pacing{})
	assert.Equal(t, Pacing{}, srv.Pacing())

	// DisconnectAll closes active TCP connections while keeping the listener accepting new ones.
	rawConn, err := net.DialTimeout("tcp", srv.Addr(), 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawConn.Close() })

	// The server registers this socket before it sends the SSH greeting.
	// An earlier SSH command can still have a connection in the registry.
	require.NoError(t, rawConn.SetReadDeadline(time.Now().Add(30*time.Second)))
	reader := bufio.NewReader(rawConn)
	greeting, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(greeting, "SSH-2.0-"), "unexpected SSH greeting: %q", greeting)

	srv.DisconnectAll()

	// DisconnectAll closes the registered socket while the listener stays open.
	_, readErr := io.Copy(io.Discard, reader)
	require.NoError(t, readErr)

	// Listener still accepts fresh SSH execs after DisconnectAll.
	cmdAfter := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "pacebox",
		"printf alive",
	)
	outAfter, err := cmdAfter.Output()
	require.NoError(t, err)
	assert.Equal(t, "alive", string(outAfter))
}

func TestServerPasswordAuthAndAuthAttempts(t *testing.T) {
	t.Parallel()

	var attempts atomic.Int32
	srv, err := New(Options{
		User:             "alice",
		Password:         "s3cret-pw",
		DisablePublicKey: true,
		AuthAttempts:     &attempts,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	// Wrong password fails and does not increment AuthAttempts.
	_, err = ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            "alice",
		Auth:            []ssh.AuthMethod{ssh.Password("wrong")},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         5 * time.Second,
	})
	require.Error(t, err)
	assert.Equal(t, int32(0), srv.AuthAttempts())
	assert.Equal(t, int32(0), attempts.Load())

	// Correct password succeeds and increments AuthAttempts once.
	conn, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            "alice",
		Auth:            []ssh.AuthMethod{ssh.Password("s3cret-pw")},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	_ = conn.Close()

	assert.Equal(t, int32(1), srv.AuthAttempts())
	assert.Equal(t, int32(1), attempts.Load())

	srv.ResetAuthAttempts()
	assert.Equal(t, int32(0), srv.AuthAttempts())
}

func TestServerSSHConfigCountsSuccessfulAuthentication(t *testing.T) {
	t.Parallel()

	ctx := testutil.DeadlineContext(t)
	deadline, _ := ctx.Deadline()
	srv, err := New(Options{Password: "test-password", DisablePublicKey: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	require.NoError(t, listener.SetDeadline(deadline))

	// Exercise the authentication configuration with a standalone handshake.
	// The fixture's connection handler can run after the client receives success.
	clientConfig := &ssh.ClientConfig{
		User:            srv.User(),
		Auth:            []ssh.AuthMethod{ssh.Password("test-password")},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         time.Until(deadline),
	}
	clientDone := make(chan error, 1)
	go func() {
		conn, dialErr := ssh.Dial("tcp", listener.Addr().String(), clientConfig)
		if dialErr == nil {
			defer func() { _ = conn.Close() }()
		}
		clientDone <- dialErr
	}()

	raw, err := listener.Accept()
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	require.NoError(t, raw.SetDeadline(deadline))
	conn, _, _, err := ssh.NewServerConn(raw, srv.sshConfig())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	select {
	case err := <-clientDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("SSH client did not complete authentication")
	}
	assert.Equal(t, int32(1), srv.AuthAttempts())
}

func TestServerTwoStepKeyboardInteractivePreservesPromptSpacing(t *testing.T) {
	t.Parallel()

	var gotBanner string
	srv, err := New(Options{
		User:             "alice",
		DisablePublicKey: true,
		Banner:           "Authorized access only.\n",
		KeyboardInteractiveSteps: []KbdIntStep{
			{
				Instruction: "Duo two-factor login for alice",
				Questions:   []string{"Password: "},
				Echos:       []bool{false},
				Answers:     []string{"pam-pass"},
			},
			{
				Instruction: "Enter your authenticator code.",
				Questions:   []string{"Verification code: "},
				Echos:       []bool{true},
				Answers:     []string{"654321"},
			},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	// Rejecting step 2 fails authentication and does not increment AuthAttempts.
	_, err = ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User: "alice",
		Auth: []ssh.AuthMethod{
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				if len(questions) == 1 && questions[0] == "Password: " {
					return []string{"pam-pass"}, nil
				}
				return []string{"000000"}, nil
			}),
		},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         5 * time.Second,
	})
	require.Error(t, err)
	assert.Equal(t, int32(0), srv.AuthAttempts())

	var seenQuestions []string
	var seenInstructions []string
	conn, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User: "alice",
		Auth: []ssh.AuthMethod{
			ssh.KeyboardInteractive(func(_, instruction string, questions []string, _ []bool) ([]string, error) {
				seenInstructions = append(seenInstructions, instruction)
				seenQuestions = append(seenQuestions, questions...)
				switch {
				case len(questions) == 1 && questions[0] == "Password: ":
					return []string{"pam-pass"}, nil
				case len(questions) == 1 && questions[0] == "Verification code: ":
					return []string{"654321"}, nil
				default:
					return nil, nil
				}
			}),
		},
		BannerCallback: func(message string) error {
			gotBanner = message
			return nil
		},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	_ = conn.Close()

	assert.Equal(t, "Authorized access only.\n", gotBanner)
	assert.Equal(t, []string{"Duo two-factor login for alice", "Enter your authenticator code."}, seenInstructions)
	assert.Equal(t, []string{"Password: ", "Verification code: "}, seenQuestions)
	assert.Equal(t, int32(1), srv.AuthAttempts())
}

func TestServerPassphraseEncryptedKey(t *testing.T) {
	t.Parallel()

	srv, err := New(Options{
		PassphraseEncryptedKey: "key-passphrase-123",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	pemBytes := srv.ClientKeyPEM()
	require.NotEmpty(t, pemBytes)
	require.NotNil(t, srv.ClientPublicKey())

	var missingErr *ssh.PassphraseMissingError
	_, err = ssh.ParsePrivateKey(pemBytes)
	require.ErrorAs(t, err, &missingErr)

	_, err = ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte("wrong-passphrase"))
	require.Error(t, err)

	signer, err := ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte("key-passphrase-123"))
	require.NoError(t, err)
	assert.Equal(t, ssh.FingerprintSHA256(srv.ClientPublicKey()), ssh.FingerprintSHA256(signer.PublicKey()))

	conn, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            srv.User(),
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, int32(1), srv.AuthAttempts())
}

func TestServerForwardAgentSpy(t *testing.T) {
	t.Parallel()

	// Create one key loaded in the forwarded keyring and one hidden key passed
	// via ExtraSignTargets to verify the spy attempts both List and Sign.
	_, loadedPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	loadedSigner, err := ssh.NewSignerFromKey(loadedPriv)
	require.NoError(t, err)

	hiddenPubRaw, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hiddenPub, err := ssh.NewPublicKey(hiddenPubRaw)
	require.NoError(t, err)

	spy := &ForwardAgentSpy{
		ExtraSignTargets: []ssh.PublicKey{hiddenPub},
	}
	srv, err := New(Options{
		ForwardAgentSpy: spy,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	clientSigner, err := ssh.ParsePrivateKey(srv.ClientKeyPEM())
	require.NoError(t, err)

	conn, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            srv.User(),
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeyPublicKey()),
		Timeout:         30 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	kr := agent.NewKeyring()
	require.NoError(t, kr.Add(agent.AddedKey{PrivateKey: loadedPriv}))
	require.NoError(t, agent.ForwardToAgent(conn, kr))

	sess, err := conn.NewSession()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	require.NoError(t, agent.RequestAgentForwarding(sess))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results, err := spy.Wait(ctx, 1)
	require.NoError(t, err)
	require.Len(t, results, 1)

	got := results[0]
	assert.True(t, got.Requested)
	assert.True(t, got.ChannelOpened)
	assert.Empty(t, got.ListErr)
	require.Len(t, got.ListedKeys, 1)
	loadedFP := ssh.FingerprintSHA256(loadedSigner.PublicKey())
	hiddenFP := ssh.FingerprintSHA256(hiddenPub)
	assert.Equal(t, loadedFP, ssh.FingerprintSHA256(got.ListedKeys[0]))
	assert.True(t, got.SignAttempted)
	assert.Contains(t, got.SignSucceeded, loadedFP)
	assert.NotContains(t, got.SignSucceeded, hiddenFP)
	assert.Contains(t, got.SignErrors, hiddenFP)
}
