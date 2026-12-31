package sshauth

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/oskeyring"
)

type fakePromptHandler struct {
	mu           sync.Mutex
	prompts      []*desktopv1.SshAuthPromptEvent
	closedEvents []promptClosedRecord
	promptFn     func(ctx context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error)
	onEmit       func(ev *desktopv1.SshAuthPromptEvent)
	onClosed     func(promptID string, reason desktopv1.SshAuthPromptCloseReason)
}

type promptClosedRecord struct {
	promptID string
	reason   desktopv1.SshAuthPromptCloseReason
}

func (f *fakePromptHandler) PromptUser(ctx context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, ev)
	fn := f.promptFn
	f.mu.Unlock()
	if fn == nil {
		return PromptReply{Cancelled: true}, nil
	}
	return fn(ctx, ev)
}

func (f *fakePromptHandler) EmitPrompt(ev *desktopv1.SshAuthPromptEvent) {
	f.mu.Lock()
	f.prompts = append(f.prompts, ev)
	cb := f.onEmit
	f.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

func (f *fakePromptHandler) EmitPromptClosed(promptID string, reason desktopv1.SshAuthPromptCloseReason) {
	f.mu.Lock()
	f.closedEvents = append(f.closedEvents, promptClosedRecord{promptID: promptID, reason: reason})
	cb := f.onClosed
	f.mu.Unlock()
	if cb != nil {
		cb(promptID, reason)
	}
}

func (f *fakePromptHandler) promptCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

func runHelperAgainstServer(srv *AskpassServer, tokenOverride, prompt, askpassPromptEnv string) (exitCode int, stdout string) {
	tok := srv.Token()
	if tokenOverride != "" {
		tok = tokenOverride
	}
	env := map[string]string{
		contracts.EnvSshAskpassHelper: "1",
		EnvAskpassEndpoint:            srv.Endpoint(),
		EnvAskpassToken:               tok,
		"SSH_ASKPASS_PROMPT":          askpassPromptEnv,
	}
	var outBuf, errBuf bytes.Buffer
	code, handled := runAskpassHelperWithEnv([]string{prompt}, func(k string) string { return env[k] }, &outBuf, &errBuf)
	if !handled {
		return -1, ""
	}
	return code, outBuf.String()
}

func baseClassifyCtx() PromptClassificationContext {
	return PromptClassificationContext{
		HubScope:         "https://hub.example.test",
		OwnerUserID:      "usr-1",
		HostRowID:        "host-1",
		HostLabel:        "prod-api",
		KeyringAvailable: true,
		KeyringLabel:     "Test Keyring",
		Hops: []HopExpectation{
			{
				User:                "alice",
				Hostname:            "10.0.0.42",
				Port:                22,
				HopTupleHash:        HopTupleHash("alice", "10.0.0.42", 22),
				HopLabel:            "alice@10.0.0.42",
				TrustedFingerprints: []string{"SHA256:trustedfp1"},
			},
		},
	}
}

// buildSyntheticEncryptedSKKey constructs an authentic bcrypt+aes256-ctr
// encrypted OPENSSH PRIVATE KEY whose public section advertises
// `sk-ssh-ed25519@openssh.com` and whose decrypted private key type is an
// unhandled 11-byte algorithm so ssh.ParseRawPrivateKeyWithPassphrase returns
// x509.IncorrectPasswordError on a wrong passphrase and "ssh: unhandled key type"
// on the right passphrase.
func buildSyntheticEncryptedSKKey(t *testing.T, passphrase string) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "sk-test", []byte(passphrase))
	require.NoError(t, err)

	// Parse openssh-key-v1 binary layout:
	// magic | ciphername | kdfname | kdfoptions | numkeys(1) | pubkey | encrypted_priv
	data := blk.Bytes
	const magic = "openssh-key-v1\x00"
	require.True(t, bytes.HasPrefix(data, []byte(magic)))
	rest := data[len(magic):]
	cipher, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	kdf, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	kdfOpts, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	require.GreaterOrEqual(t, len(rest), 4)
	numKeys := binary.BigEndian.Uint32(rest[:4])
	require.Equal(t, uint32(1), numKeys)
	rest = rest[4:]
	_, rest, ok = readSSHBytes(rest)
	require.True(t, ok)
	encPriv, _, ok := readSSHBytes(rest)
	require.True(t, ok)

	// In aes256-ctr, private section starts with:
	// [0:4] check1 | [4:8] check2 | [8:12] len("ssh-ed25519")=11 | [12:23] "ssh-ed25519"
	// XORing bytes [12:23] with ("ssh-ed25519" ^ "sk-x-ed2551") flips the
	// decrypted key type without touching check1/check2.
	mutEnc := append([]byte(nil), encPriv...)
	origAlgo := []byte("ssh-ed25519")
	fakeAlgo := []byte("sk-x-ed2551")
	require.Len(t, origAlgo, len(fakeAlgo))
	for i := range origAlgo {
		mutEnc[12+i] ^= origAlgo[i] ^ fakeAlgo[i]
	}

	// Build a synthetic sk-ssh-ed25519@openssh.com public key section.
	var skPub bytes.Buffer
	writeSSHString := func(w *bytes.Buffer, b []byte) {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(b)))
		w.Write(l[:])
		w.Write(b)
	}
	writeSSHString(&skPub, []byte("sk-ssh-ed25519@openssh.com"))
	writeSSHString(&skPub, priv.Public().(ed25519.PublicKey))
	writeSSHString(&skPub, []byte("ssh:"))

	var rebuilt bytes.Buffer
	rebuilt.WriteString(magic)
	writeSSHString(&rebuilt, cipher)
	writeSSHString(&rebuilt, kdf)
	writeSSHString(&rebuilt, kdfOpts)
	var nBuf [4]byte
	binary.BigEndian.PutUint32(nBuf[:], 1)
	rebuilt.Write(nBuf[:])
	writeSSHString(&rebuilt, skPub.Bytes())
	writeSSHString(&rebuilt, mutEnc)

	return pem.EncodeToMemory(&pem.Block{
		Type:  "OPENSSH PRIVATE KEY",
		Bytes: rebuilt.Bytes(),
	})
}

func TestAskpassTokenPeerRejectionAndHelperContract(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ui := &fakePromptHandler{
		promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			return PromptReply{Secret: "top-secret"}, nil
		},
	}

	srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-1",
		ClassifyCtx:   baseClassifyCtx(),
		PromptHandler: ui,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	// 1. Wrong token rejected with exit 1, empty stdout, and zero UI prompt.
	code, out := runHelperAgainstServer(srv, strings.Repeat("0", 64), "alice@10.0.0.42's password: ", "")
	assert.Equal(t, 1, code)
	assert.Empty(t, out)
	assert.Zero(t, ui.promptCount())

	// 2. Missing token/endpoint returns exit 1, empty stdout.
	var outBuf, errBuf bytes.Buffer
	code, handled := runAskpassHelperWithEnv([]string{"alice@10.0.0.42's password: "}, func(k string) string {
		if k == contracts.EnvSshAskpassHelper {
			return "1"
		}
		return ""
	}, &outBuf, &errBuf)
	assert.True(t, handled)
	assert.Equal(t, 1, code)
	assert.Empty(t, outBuf.String())

	// 3. Valid token returns exact secret on stdout and exit 0.
	code, out = runHelperAgainstServer(srv, "", "alice@10.0.0.42's password: ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "top-secret", out)

	// 4. Different-UID peer check seam rejects connection before prompt dispatch.
	peerDeniedSrv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-peer",
		ClassifyCtx:   baseClassifyCtx(),
		PromptHandler: ui,
		verifyPeer: func(net.Conn) error {
			return errors.New("peer uid 9999 != current uid")
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = peerDeniedSrv.Close() })

	beforeCount := ui.promptCount()
	code, out = runHelperAgainstServer(peerDeniedSrv, "", "alice@10.0.0.42's password: ", "")
	assert.Equal(t, 1, code)
	assert.Empty(t, out)
	assert.Equal(t, beforeCount, ui.promptCount())
}

func TestAskpassRejectsConfirmAndHostKeyPrompts(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ui := &fakePromptHandler{
		promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			t.Error("UI must never be prompted for confirm or host-key verification")
			return PromptReply{Secret: "yes"}, nil
		},
	}
	srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-confirm",
		ClassifyCtx:   baseClassifyCtx(),
		PromptHandler: ui,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cases := []struct {
		prompt string
		env    string
	}{
		{"Allow use of key?", "confirm"},
		{"The authenticity of host '10.0.0.42' can't be established.\nAre you sure you want to continue connecting (yes/no/[fingerprint])?", ""},
		{"Please type 'yes' or 'no':", ""},
		{"Completely unknown prompt text:", ""},
	}
	for _, tc := range cases {
		code, out := runHelperAgainstServer(srv, "", tc.prompt, tc.env)
		assert.Equal(t, 1, code, "prompt %q (env=%q) must exit 1", tc.prompt, tc.env)
		assert.Empty(t, out, "prompt %q must emit empty stdout", tc.prompt)
	}
	assert.Zero(t, ui.promptCount())
}

func TestAskpassSecurityKeyTouchHoldOpenDismissalAndCancel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("subsequent prompt dismisses active touch prompt before emitting next prompt", func(t *testing.T) {
		var (
			orderMu sync.Mutex
			order   []string
			touchCh = make(chan string, 1)
		)
		ui := &fakePromptHandler{
			onEmit: func(ev *desktopv1.SshAuthPromptEvent) {
				orderMu.Lock()
				order = append(order, "emit:"+ev.GetKind().String())
				orderMu.Unlock()
				if ev.GetKind() == desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH {
					touchCh <- ev.GetPromptId()
				}
			},
			onClosed: func(_ string, reason desktopv1.SshAuthPromptCloseReason) {
				orderMu.Lock()
				order = append(order, "closed:"+reason.String())
				orderMu.Unlock()
			},
			promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				orderMu.Lock()
				order = append(order, "prompt:"+ev.GetKind().String())
				orderMu.Unlock()
				return PromptReply{Secret: "123456"}, nil
			},
		}

		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID:       "g-touch-1",
			ClassifyCtx:   baseClassifyCtx(),
			PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		// Launch hold_open helper concurrently.
		touchDone := make(chan struct {
			code int
			out  string
		}, 1)
		go func() {
			code, out := runHelperAgainstServer(srv, "", "Confirm user presence for key ED25519-SK", "none")
			touchDone <- struct {
				code int
				out  string
			}{code, out}
		}()

		select {
		case <-touchCh:
		case <-time.After(30 * time.Second):
			t.Fatal("timed out waiting for SECURITY_KEY_TOUCH emit")
		}

		// Now send a follow-up OTP prompt on the same attempt while touch is open.
		otpCode, otpOut := runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Verification code: ", "")
		assert.Equal(t, 0, otpCode)
		assert.Equal(t, "123456", otpOut)

		res := <-touchDone
		assert.Equal(t, 0, res.code)
		assert.Empty(t, res.out)

		orderMu.Lock()
		defer orderMu.Unlock()
		require.GreaterOrEqual(t, len(order), 3)
		assert.Equal(t, "emit:SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH", order[0])
		assert.Equal(t, "closed:SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED", order[1])
		assert.Equal(t, "prompt:SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE", order[2])
	})

	t.Run("CancelTouchPrompt cancels attempt context and closes helper with exit 1", func(t *testing.T) {
		// Repeat across multiple iterations with CancelAttempt cancelling the
		// actual parentCtx passed to NewAskpassServer (matching production
		// Broker.PrepareAttempt) so any race between active.cancelCh and
		// s.ctx.Done() surfaces deterministically.
		for iter := range 25 {
			attemptCtx, cancelAttempt := context.WithCancel(ctx)
			touchCh := make(chan string, 1)
			closedCh := make(chan desktopv1.SshAuthPromptCloseReason, 1)
			ui := &fakePromptHandler{
				onEmit: func(ev *desktopv1.SshAuthPromptEvent) {
					touchCh <- ev.GetPromptId()
				},
				onClosed: func(_ string, reason desktopv1.SshAuthPromptCloseReason) {
					closedCh <- reason
				},
			}
			srv, err := NewAskpassServer(attemptCtx, AskpassServerOptions{
				GrantID:       "g-touch-2",
				ClassifyCtx:   baseClassifyCtx(),
				PromptHandler: ui,
				CancelAttempt: cancelAttempt,
			})
			require.NoError(t, err)

			touchDone := make(chan struct {
				code int
				out  string
			}, 1)
			go func() {
				code, out := runHelperAgainstServer(srv, "", "Confirm user presence for key ED25519-SK", "none")
				touchDone <- struct {
					code int
					out  string
				}{code, out}
			}()

			promptID := <-touchCh
			assert.True(t, srv.CancelTouchPrompt(promptID), "iter %d", iter)
			assert.ErrorIs(t, attemptCtx.Err(), context.Canceled, "iter %d: cancelling SECURITY_KEY_TOUCH must cancel owning attempt context", iter)

			reason := <-closedCh
			assert.Equal(t, desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED, reason, "iter %d: CancelTouchPrompt must emit CANCELLED", iter)
			res := <-touchDone
			assert.Equal(t, 1, res.code, "iter %d: cancelled touch helper must exit 1", iter)
			assert.Empty(t, res.out, "iter %d", iter)
			_ = srv.Close()
		}
	})
}

func TestAskpassKeyPassphraseVerificationFormatsAndHardwarePIN(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	// 1. Software Ed25519 key encrypted with passphrase.
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	edPEMBlock, err := ssh.MarshalPrivateKeyWithPassphrase(edPriv, "test", []byte("good-pass"))
	require.NoError(t, err)
	edKeyPath := filepath.Join(dir, "id_ed25519")
	require.NoError(t, os.WriteFile(edKeyPath, pem.EncodeToMemory(edPEMBlock), 0o600))

	vault := NewCredentialVault(VaultOptions{})
	backend := newMemKeyringBackend()
	keyring := NewKeyringStore(KeyringStoreOptions{
		IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
		Backend:   backend,
	})

	var (
		proxyUnlocked []*UnlockedKey
		attemptNum    int
	)
	ui := &fakePromptHandler{
		promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			attemptNum++
			if attemptNum == 1 {
				assert.Empty(t, ev.GetInlineError())
				assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION, ev.GetDefaultPersistence())
				assert.True(t, ev.GetAllowSessionPersistence())
				assert.True(t, ev.GetAllowKeyringPersistence())
				return PromptReply{Secret: "wrong-pass", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
			}
			assert.Contains(t, ev.GetInlineError(), "Incorrect passphrase")
			return PromptReply{Secret: "good-pass", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING}, nil
		},
	}

	srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-key",
		ClassifyCtx:   baseClassifyCtx(),
		Vault:         vault,
		Keyring:       keyring,
		PromptHandler: ui,
		OnKeyUnlocked: func(u *UnlockedKey) { proxyUnlocked = append(proxyUnlocked, u) },
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	code, out := runHelperAgainstServer(srv, "", "Enter passphrase for key '"+edKeyPath+"': ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "good-pass", out)
	assert.Equal(t, 2, attemptNum, "wrong passphrase must re-prompt inline without returning to ssh")
	require.Len(t, proxyUnlocked, 1)
	assert.Len(t, srv.UsedKeyIDs(), 1)

	// Verify keyring saved the passphrase, AND that a subsequent askpass request
	// NEVER auto-writes a keyring key passphrase to askpass stdout (keys are
	// pre-loaded into HostAgentProxy instead).
	info := InspectLocalKeyFile(edKeyPath)
	savedPass, _, found, err := keyring.LoadKeyPassphrase(ctx, info.CanonicalPath, info.PublicKeyFingerprint, false)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []byte("good-pass"), savedPass)

	silentKeySrv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:     "g-key-silent",
		ClassifyCtx: baseClassifyCtx(),
		Vault:       NewCredentialVault(VaultOptions{}),
		Keyring:     keyring,
		SilentOnly:  true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = silentKeySrv.Close() })

	silentCode, silentOut := runHelperAgainstServer(silentKeySrv, "", "Enter passphrase for key '"+edKeyPath+"': ", "")
	assert.Equal(t, 1, silentCode, "AskpassServer must never auto-write a saved keyring key passphrase to askpass stdout")
	assert.Empty(t, silentOut, "silent key passphrase rejection must emit empty stdout")

	// Standalone Test classifies the same software key with DefaultPersistence=ONCE
	// while keeping session and keyring persistence options enabled.
	testClassifyCtx := baseClassifyCtx()
	testClassifyCtx.IsTest = true
	testKeyCls := ClassifyPrompt("Enter passphrase for key '"+edKeyPath+"': ", "", testClassifyCtx)
	assert.False(t, testKeyCls.Rejected)
	assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, testKeyCls.DefaultPersistence)
	assert.True(t, testKeyCls.AllowSessionPersistence)
	assert.True(t, testKeyCls.AllowKeyringPersistence)

	connectClassifyCtx := baseClassifyCtx()
	connectClassifyCtx.IsTest = false
	connectKeyCls := ClassifyPrompt("Enter passphrase for key '"+edKeyPath+"': ", "", connectClassifyCtx)
	assert.False(t, connectKeyCls.Rejected)
	assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION, connectKeyCls.DefaultPersistence)
	assert.True(t, connectKeyCls.AllowSessionPersistence)
	assert.True(t, connectKeyCls.AllowKeyringPersistence)

	// 2. OpenSSH-container sk-ssh-ed25519@openssh.com key: forces Once, rejects
	// wrong passphrase via local decryption, accepts right passphrase despite
	// "ssh: unhandled key type", and does NOT register in HostAgentProxy.
	skKeyPath := filepath.Join(dir, "id_ed25519_sk")
	require.NoError(t, os.WriteFile(skKeyPath, buildSyntheticEncryptedSKKey(t, "sk-right"), 0o600))

	skAttempts := 0
	skUI := &fakePromptHandler{
		promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			skAttempts++
			assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, ev.GetDefaultPersistence())
			assert.False(t, ev.GetAllowSessionPersistence())
			assert.False(t, ev.GetAllowKeyringPersistence())
			if skAttempts == 1 {
				return PromptReply{Secret: "sk-wrong", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING}, nil
			}
			assert.Contains(t, ev.GetInlineError(), "Incorrect passphrase")
			return PromptReply{Secret: "sk-right", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING}, nil
		},
	}
	var skProxyUnlocked int
	skSrv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-sk",
		ClassifyCtx:   baseClassifyCtx(),
		Vault:         vault,
		Keyring:       keyring,
		PromptHandler: skUI,
		OnKeyUnlocked: func(*UnlockedKey) { skProxyUnlocked++ },
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = skSrv.Close() })

	code, out = runHelperAgainstServer(skSrv, "", "Enter passphrase for key '"+skKeyPath+"': ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "sk-right", out)
	assert.Equal(t, 2, skAttempts)
	assert.Zero(t, skProxyUnlocked, "hardware sk key must not be registered in HostAgentProxy")

	// 3. Encrypted PKCS#8 PEM (BEGIN ENCRYPTED PRIVATE KEY): forces Once, skips
	// local decryption, and passes typed passphrase directly to OpenSSH.
	pkcs8Path := filepath.Join(dir, "id_pkcs8")
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("opaque-pkcs8")})
	require.NoError(t, os.WriteFile(pkcs8Path, pkcs8PEM, 0o600))

	pkcs8UI := &fakePromptHandler{
		promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, ev.GetDefaultPersistence())
			assert.False(t, ev.GetAllowSessionPersistence())
			assert.False(t, ev.GetAllowKeyringPersistence())
			return PromptReply{Secret: "pkcs8-pass"}, nil
		},
	}
	pkcs8Srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-pkcs8",
		ClassifyCtx:   baseClassifyCtx(),
		PromptHandler: pkcs8UI,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pkcs8Srv.Close() })

	code, out = runHelperAgainstServer(pkcs8Srv, "", "Enter passphrase for key '"+pkcs8Path+"': ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "pkcs8-pass", out)

	// 4. Hardware PIN prompt enforces Once and disables both persistence options.
	pinUI := &fakePromptHandler{
		promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			assert.Equal(t, desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_HARDWARE_PIN, ev.GetKind())
			assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, ev.GetDefaultPersistence())
			assert.False(t, ev.GetAllowSessionPersistence())
			assert.False(t, ev.GetAllowKeyringPersistence())
			return PromptReply{Secret: "654321"}, nil
		},
	}
	pinSrv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-pin",
		ClassifyCtx:   baseClassifyCtx(),
		PromptHandler: pinUI,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pinSrv.Close() })

	code, out = runHelperAgainstServer(pinSrv, "", "Enter PIN for ED25519-SK key /Users/alice/.ssh/id_ed25519_sk: ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "654321", out)
}

func TestPreAuthStderrRelaySanitizesCapsDetectsPermissionDeniedAndNeverLogs(t *testing.T) {
	// Not parallel: temporarily intercepts slog.Default() to verify zero slog output.
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	var permDenied atomic.Int32
	relay := NewPreAuthStderrRelay(func() {
		permDenied.Add(1)
	})

	_, err := relay.Write([]byte("\x1b[31mDuo two-factor\x1b[0m login\x07 for alice\n"))
	require.NoError(t, err)
	_, err = relay.Write([]byte("\x1b]0;window-title\x07Select option 1\x00 for push\n"))
	require.NoError(t, err)
	_, err = relay.Write([]byte("Permission denied, please try again.\n"))
	require.NoError(t, err)
	// Overflow past 4 KiB cap.
	_, err = relay.Write([]byte(strings.Repeat("A", 6000) + "\n"))
	require.NoError(t, err)

	notice := relay.Notice()
	assert.Contains(t, notice, "Duo two-factor login for alice")
	assert.Contains(t, notice, "Select option 1 for push")
	assert.NotContains(t, notice, "\x1b")
	assert.NotContains(t, notice, "\x07")
	assert.NotContains(t, notice, "\x00")
	assert.LessOrEqual(t, len(notice), maxRemoteNoticeBytes)
	assert.Equal(t, int32(1), permDenied.Load())
	assert.Empty(t, logBuf.String(), "PreAuthStderrRelay must never log pre-auth notices to slog")
}

func TestPromptClassifierServerPasswordAndPAMFilters(t *testing.T) {
	t.Parallel()

	t.Run("userauth_passwd matching: HostKeyAlias, unbracketed IPv6, rejects paren-user, persistence guards", func(t *testing.T) {
		ctx := baseClassifyCtx()
		ctx.Hops = []HopExpectation{
			{
				User:                "alice",
				Hostname:            "[2001:db8::1]",
				Port:                22,
				HopTupleHash:        HopTupleHash("alice", "2001:db8::1", 22),
				TrustedFingerprints: []string{"SHA256:v6fp"},
			},
			{
				User:                "bob",
				Hostname:            "10.1.2.3",
				HostKeyAlias:        "prod-alias",
				Port:                22,
				HopTupleHash:        HopTupleHash("bob", "prod-alias", 22),
				TrustedFingerprints: []string{"SHA256:aliasfp"},
			},
		}

		// Unbracketed IPv6 match.
		cls := ClassifyPrompt("alice@2001:db8::1's password: ", "", ctx)
		assert.False(t, cls.Rejected)
		assert.Equal(t, desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD, cls.Kind)
		assert.True(t, cls.AutoReleaseEligible)
		assert.True(t, cls.AllowSessionPersistence)
		assert.True(t, cls.AllowKeyringPersistence)

		// HostKeyAlias match.
		cls = ClassifyPrompt("bob@prod-alias's password: ", "", ctx)
		assert.False(t, cls.Rejected)
		assert.Equal(t, desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD, cls.Kind)
		assert.True(t, cls.AutoReleaseEligible)

		// Reject username starting with '(' in userauth_passwd.
		cls = ClassifyPrompt("(alice@2001:db8::1)'s password: ", "", ctx)
		assert.True(t, cls.Rejected)

		// Guard 1: hostRowID == "" disables persistence and auto-release.
		noHostCtx := ctx
		noHostCtx.HostRowID = ""
		cls = ClassifyPrompt("bob@prod-alias's password: ", "", noHostCtx)
		assert.False(t, cls.Rejected)
		assert.False(t, cls.AutoReleaseEligible)
		assert.False(t, cls.AllowSessionPersistence)
		assert.False(t, cls.AllowKeyringPersistence)

		// Guard 2: StrictHostKeyChecking=no/off disables persistence and auto-release.
		noCheckCtx := ctx
		noCheckCtx.Hops = []HopExpectation{{
			User: "bob", Hostname: "10.1.2.3", HostKeyAlias: "prod-alias",
			TrustedFingerprints: []string{"SHA256:aliasfp"}, HostKeyCheckingDisabled: true,
		}}
		cls = ClassifyPrompt("bob@prod-alias's password: ", "", noCheckCtx)
		assert.False(t, cls.AutoReleaseEligible)
		assert.False(t, cls.AllowSessionPersistence)

		// Guard 3: opaque ProxyCommand without ProxyJump disables persistence and auto-release.
		proxyCmdCtx := ctx
		proxyCmdCtx.Hops = []HopExpectation{{
			User: "bob", Hostname: "10.1.2.3", HostKeyAlias: "prod-alias",
			TrustedFingerprints: []string{"SHA256:aliasfp"}, OpaqueProxyCommand: true,
		}}
		cls = ClassifyPrompt("bob@prod-alias's password: ", "", proxyCmdCtx)
		assert.False(t, cls.AutoReleaseEligible)
		assert.False(t, cls.AllowKeyringPersistence)

		// Guard 4: duplicate user@hostToken across -J hops disables persistence and auto-release.
		dupCtx := ctx
		dupCtx.Hops = []HopExpectation{
			{User: "bob", Hostname: "10.0.0.1", HostKeyAlias: "same-hop", TrustedFingerprints: []string{"SHA256:fp1"}},
			{User: "bob", Hostname: "10.0.0.2", HostKeyAlias: "same-hop", TrustedFingerprints: []string{"SHA256:fp2"}},
		}
		cls = ClassifyPrompt("bob@same-hop's password: ", "", dupCtx)
		assert.False(t, cls.Rejected)
		assert.False(t, cls.AutoReleaseEligible)
		assert.False(t, cls.AllowSessionPersistence)
		assert.False(t, cls.AllowKeyringPersistence)
	})

	t.Run("PAM keyboard-interactive narrow Save-hint filter", func(t *testing.T) {
		ctx := baseClassifyCtx()

		allowed := []string{
			"(alice@10.0.0.42) Password: ",
			"(alice@10.0.0.42) Directory password:",
		}
		for _, p := range allowed {
			cls := ClassifyPrompt(p, "", ctx)
			assert.False(t, cls.Rejected, p)
			assert.Equal(t, desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE, cls.Kind)
			assert.True(t, cls.AllowSessionPersistence, "expected Save allowed for %q", p)
			assert.True(t, cls.AllowKeyringPersistence, "expected Keyring Save allowed for %q", p)
			assert.True(t, cls.AutoReleaseEligible, "expected AutoRelease allowed for %q", p)
		}

		disallowed := []string{
			"(alice@10.0.0.42) One-time password (OATH):",
			"(alice@10.0.0.42) New password:",
			"(alice@10.0.0.42) Confirm password:",
			"(alice@10.0.0.42) Enter passphrase for ~/.ssh/id_ed25519 (password):",
			"(alice@10.0.0.42) Verification code: ",
			"(alice@10.0.0.42) Line 1\nPassword:",
			"(alice@10.0.0.42) " + strings.Repeat("x", 121) + "password:",
		}
		for _, p := range disallowed {
			cls := ClassifyPrompt(p, "", ctx)
			assert.False(t, cls.Rejected, p)
			assert.False(t, cls.AllowSessionPersistence, "expected Save disallowed for %q", p)
			assert.False(t, cls.AllowKeyringPersistence, "expected Keyring Save disallowed for %q", p)
			assert.False(t, cls.AutoReleaseEligible, "expected AutoRelease disallowed for %q", p)
		}
	})
}

func TestPendingSaveFourRuleAcceptanceAndSingleTryStaleRecovery(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// (a) 1-step macOS PAM Password: commits on auth success.
	t.Run("1-step PAM commits on auth success", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		keyring := NewKeyringStore(KeyringStoreOptions{
			IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			Backend:   newMemKeyringBackend(),
		})
		tracker := NewPendingSaveTracker()
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				return PromptReply{Secret: "pam-pw", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-a", ClassifyCtx: baseClassifyCtx(), Vault: vault, Keyring: keyring,
			PendingSaves: tracker, PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		code, out := runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 0, code)
		assert.Equal(t, "pam-pw", out)
		assert.Equal(t, 1, tracker.PendingCount())

		require.NoError(t, tracker.CommitOnAuthSuccess(ctx, vault, keyring))
		got, _, ok, err := keyring.LoadHostPassword(ctx, PasswordLookup{
			HubScope: "https://hub.example.test", OwnerUserID: "usr-1", HostRowID: "host-1",
			HopTupleHash: HopTupleHash("alice", "10.0.0.42", 22), Method: AuthMethodKeyboardInteractive,
			ExactRawServerPrompt: "Password: ",
		}, []string{"SHA256:trustedfp1"}, false)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, []byte("pam-pw"), got)
	})

	// (b) 2-step Password: + Verification code: commits ONLY Password:.
	t.Run("2-step PAM commits only Password and never OTP", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		keyring := NewKeyringStore(KeyringStoreOptions{
			IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			Backend:   newMemKeyringBackend(),
		})
		tracker := NewPendingSaveTracker()
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				if strings.Contains(ev.GetPromptText(), "Password") {
					return PromptReply{Secret: "step1-pw", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
				}
				return PromptReply{Secret: "999888", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-b", ClassifyCtx: baseClassifyCtx(), Vault: vault, Keyring: keyring,
			PendingSaves: tracker, PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		code, _ := runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 0, code)
		code, _ = runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Verification code: ", "")
		assert.Equal(t, 0, code)

		require.NoError(t, tracker.CommitOnAuthSuccess(ctx, vault, keyring))
		_, pCount := vault.Counts()
		assert.Equal(t, 1, pCount)
		sec, _, ok := vault.LookupPassword(PasswordLookup{
			HubScope: "https://hub.example.test", OwnerUserID: "usr-1", HostRowID: "host-1",
			HopTupleHash: HopTupleHash("alice", "10.0.0.42", 22), Method: AuthMethodKeyboardInteractive,
			ExactRawServerPrompt: "Password: ",
		}, []string{"SHA256:trustedfp1"})
		require.True(t, ok)
		assert.Equal(t, []byte("step1-pw"), sec)
	})

	// (c) Same-prompt retry discards earlier wrong password.
	t.Run("same-prompt retry discards earlier wrong password", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		tracker := NewPendingSaveTracker()
		calls := 0
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				calls++
				if calls == 1 {
					return PromptReply{Secret: "wrong-pw", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
				}
				return PromptReply{Secret: "right-pw", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-c", ClassifyCtx: baseClassifyCtx(), Vault: vault,
			PendingSaves: tracker, PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		_, _ = runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 1, tracker.PendingCount())
		_, _ = runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 0, tracker.PendingCount(), "same-prompt retry must discard earlier failed pending save")

		require.NoError(t, tracker.CommitOnAuthSuccess(ctx, vault, nil))
		_, pCount := vault.Counts()
		assert.Zero(t, pCount)
	})

	// (d) Method switch (keyboard-interactive -> userauth_passwd) discards earlier pending save.
	t.Run("method switch discards earlier wrong password", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		tracker := NewPendingSaveTracker()
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				if ev.GetKind() == desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE {
					return PromptReply{Secret: "wrong-kbd", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
				}
				return PromptReply{Secret: "right-pwd", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-d", ClassifyCtx: baseClassifyCtx(), Vault: vault,
			PendingSaves: tracker, PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		_, _ = runHelperAgainstServer(srv, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 1, tracker.PendingCount())
		_, _ = runHelperAgainstServer(srv, "", "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, tracker.PendingCount(), "switching from keyboard-interactive to password must discard earlier save")
	})

	// (e) Post-submit Permission denied on stderr discards pendingSave.
	t.Run("stderr Permission denied discards pendingSave", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		tracker := NewPendingSaveTracker()
		relay := NewPreAuthStderrRelay(tracker.OnStderrPermissionDenied)
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				return PromptReply{Secret: "wrong-pw", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-e", ClassifyCtx: baseClassifyCtx(), Vault: vault,
			PendingSaves: tracker, StderrRelay: relay, PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		_, _ = runHelperAgainstServer(srv, "", "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 1, tracker.PendingCount())

		_, _ = relay.Write([]byte("Permission denied, please try again.\n"))
		assert.Equal(t, 0, tracker.PendingCount())
		require.NoError(t, tracker.CommitOnAuthSuccess(ctx, vault, nil))
		_, pCount := vault.Counts()
		assert.Zero(t, pCount)
	})

	// (f) Inverted PreferredAuthentications (any silent method after password or
	// keyboard-interactive) refuses commit.
	t.Run("inverted PreferredAuthentications refuses commit", func(t *testing.T) {
		invertedCases := []struct {
			name  string
			prefs []string
		}{
			{"password,publickey", []string{"password", "publickey"}},
			{"password,gssapi-with-mic", []string{"password", "gssapi-with-mic"}},
			{"keyboard-interactive,hostbased", []string{"keyboard-interactive", "hostbased"}},
			{"publickey,password,gssapi-with-mic", []string{"publickey", "password", "gssapi-with-mic"}},
			{"gssapi-with-mic,password,publickey", []string{"gssapi-with-mic", "password", "publickey"}},
		}
		for _, tc := range invertedCases {
			t.Run(tc.name, func(t *testing.T) {
				vault := NewCredentialVault(VaultOptions{})
				tracker := NewPendingSaveTracker()
				invCtx := baseClassifyCtx()
				invCtx.Hops[0].PreferredAuthentications = tc.prefs
				assert.True(t, invCtx.Hops[0].HasPasswordBeforePublicKey(), "expected inverted for %v", tc.prefs)
				ui := &fakePromptHandler{
					promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
						return PromptReply{Secret: "maybe-wrong", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
					},
				}
				srv, err := NewAskpassServer(ctx, AskpassServerOptions{
					GrantID: "g-f-" + tc.name, ClassifyCtx: invCtx, Vault: vault,
					PendingSaves: tracker, PromptHandler: ui,
				})
				require.NoError(t, err)
				t.Cleanup(func() { _ = srv.Close() })

				_, _ = runHelperAgainstServer(srv, "", "alice@10.0.0.42's password: ", "")
				require.NoError(t, tracker.CommitOnAuthSuccess(ctx, vault, nil))
				_, pCount := vault.Counts()
				assert.Zero(t, pCount, "inverted PreferredAuthentications (%v) must refuse committing pending password", tc.prefs)
			})
		}

		// Standard orderings placing all silent methods ahead of interactive methods remain eligible.
		assert.False(t, HopExpectation{PreferredAuthentications: []string{"gssapi-with-mic", "hostbased", "publickey", "keyboard-interactive", "password"}}.HasPasswordBeforePublicKey())
		assert.False(t, HopExpectation{PreferredAuthentications: []string{"publickey", "password"}}.HasPasswordBeforePublicKey())
	})

	// Single-try stale recovery: saved password auto-released once, rejected,
	// marked stale + evicted, second prompt escalates to UI with inline error.
	t.Run("single-try stale recovery escalates to UI without looping", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		keyring := NewKeyringStore(KeyringStoreOptions{
			IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			Backend:   newMemKeyringBackend(),
		})
		origin := PasswordOrigin{
			HubScope:                 "https://hub.example.test",
			OwnerUserID:              "usr-1",
			HostRowID:                "host-1",
			HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
			HopKnownHostsFingerprint: "SHA256:trustedfp1",
			Method:                   AuthMethodPassword,
			ExactRawServerPrompt:     "alice@10.0.0.42's password: ",
		}
		acct, err := keyring.SaveHostPassword(ctx, origin, "alice@10.0.0.42", "prod-api", []byte("stale-pass"))
		require.NoError(t, err)

		var gotInlineErr string
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, ev *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				gotInlineErr = ev.GetInlineError()
				return PromptReply{Secret: "fresh-pass"}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-stale", ClassifyCtx: baseClassifyCtx(), Vault: vault, Keyring: keyring,
			PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		// First prompt auto-releases saved password with zero UI prompt.
		code1, out1 := runHelperAgainstServer(srv, "", "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, code1)
		assert.Equal(t, "stale-pass", out1)
		assert.Zero(t, ui.promptCount())

		// Second identical prompt marks account stale and prompts user with inline error.
		code2, out2 := runHelperAgainstServer(srv, "", "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, code2)
		assert.Equal(t, "fresh-pass", out2)
		assert.Equal(t, 1, ui.promptCount())
		assert.True(t, keyring.IsStale(acct))
		assert.Contains(t, gotInlineErr, "Saved password was rejected")
	})

	// Single-try stale recovery on method switch: keyboard-interactive auto-releases
	// a stale password, server falls back to userauth_passwd -> earlier kbd-int
	// credential is immediately evicted and marked stale so the next attempt prompts.
	t.Run("single-try stale recovery evicts and marks stale on keyboard-interactive to password switch", func(t *testing.T) {
		vault := NewCredentialVault(VaultOptions{})
		keyring := NewKeyringStore(KeyringStoreOptions{
			IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
			Backend:   newMemKeyringBackend(),
		})
		kbdOrigin := PasswordOrigin{
			HubScope:                 "https://hub.example.test",
			OwnerUserID:              "usr-1",
			HostRowID:                "host-1",
			HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
			HopKnownHostsFingerprint: "SHA256:trustedfp1",
			Method:                   AuthMethodKeyboardInteractive,
			ExactRawServerPrompt:     "Password: ",
		}
		_, err := vault.StorePassword(kbdOrigin, []byte("stale-kbd"))
		require.NoError(t, err)
		kbdAcct, err := keyring.SaveHostPassword(ctx, kbdOrigin, "alice@10.0.0.42", "prod-api", []byte("stale-kbd"))
		require.NoError(t, err)

		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				return PromptReply{Secret: "manual-pw"}, nil
			},
		}
		srv1, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-switch-1", ClassifyCtx: baseClassifyCtx(), Vault: vault, Keyring: keyring,
			PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv1.Close() })

		// Step 1: keyboard-interactive auto-releases stale password.
		code, out := runHelperAgainstServer(srv1, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 0, code)
		assert.Equal(t, "stale-kbd", out)
		assert.Zero(t, ui.promptCount())

		// Step 2: server switches to userauth_passwd on the same hop -> evicts & marks kbd-int stale.
		code, out = runHelperAgainstServer(srv1, "", "alice@10.0.0.42's password: ", "")
		assert.Equal(t, 0, code)
		assert.Equal(t, "manual-pw", out)
		assert.Equal(t, 1, ui.promptCount())
		assert.True(t, keyring.IsStale(kbdAcct), "method switch must mark prior auto-released keyring password stale")
		_, pCount := vault.Counts()
		assert.Zero(t, pCount, "method switch must evict prior auto-released session password from vault")

		// Step 3: a fresh AskpassServer (next Connect attempt) must prompt UI instead of auto-releasing stale-kbd again.
		srv2, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID: "g-switch-2", ClassifyCtx: baseClassifyCtx(), Vault: vault, Keyring: keyring,
			PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv2.Close() })

		code, out = runHelperAgainstServer(srv2, "", "(alice@10.0.0.42) Password: ", "")
		assert.Equal(t, 0, code)
		assert.Equal(t, "manual-pw", out)
		assert.Equal(t, 2, ui.promptCount(), "fresh attempt after method switch must prompt user instead of looping")
	})
}

func TestAskpassServerSilentOnlyRejectsInteractivePrompt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dialerChecked := false
	srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:     "g-silent",
		ClassifyCtx: baseClassifyCtx(),
		SilentOnly:  true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	// Dial directly using locallisten.Dialer to confirm wire protocol returns ok:false.
	dial, err := locallisten.Dialer(srv.Endpoint())
	require.NoError(t, err)
	conn, err := dial(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	dialerChecked = true

	reqLine, err := json.Marshal(askpassRequest{
		Token:  srv.Token(),
		Prompt: "alice@10.0.0.42's password: ",
	})
	require.NoError(t, err)
	_, err = conn.Write(append(reqLine, '\n'))
	require.NoError(t, err)

	line, err := readLimitedLine(bufio.NewReader(conn), maxAskpassLineBytes)
	require.NoError(t, err)
	var resp askpassResponse
	require.NoError(t, json.Unmarshal(line, &resp))
	assert.False(t, resp.OK)
	assert.Empty(t, resp.Secret)
	assert.True(t, dialerChecked)
}

// The cut of OpenSSH can fall directly before or after a separator. The rest is
// then the path of a directory, which exists but is not the key.
func TestClassifyPromptResolvesKeyPathCutAtADirectory(t *testing.T) {
	t.Parallel()
	for name, dirLen := range map[string]int{
		"before the separator": openSSHPassphrasePromptPathLimit,
		"after the separator":  openSSHPassphrasePromptPathLimit - 1,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The path of t.TempDir holds the name of the test, so it can exceed the limit.
			base := testutil.ShortTempDir(t, "k")
			require.Less(t, len(base)+1, dirLen, "the temporary directory leaves no room for the test")
			dir := filepath.Join(base, strings.Repeat("d", dirLen-len(base)-1))
			require.NoError(t, os.Mkdir(dir, 0o700))
			_, priv, err := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, err)
			block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("pass"))
			require.NoError(t, err)
			keyPath := filepath.Join(dir, "id_ed25519")
			require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600))

			ctx := baseClassifyCtx()
			ctx.CandidateKeyPaths = []string{keyPath}
			cls := ClassifyPrompt("Enter passphrase for key '"+keyPath[:openSSHPassphrasePromptPathLimit]+"': ", "", ctx)
			assert.Equal(t, keyPath, cls.KeyPath)
			assert.NotEmpty(t, cls.KeyFingerprint)
			assert.True(t, cls.VerifyLocally)
		})
	}
}

func TestClassifyPromptResolvesOpenSSH100CharTruncatedKeyPath(t *testing.T) {
	t.Parallel()

	// Create a real encrypted Ed25519 key under a directory path > 100 bytes so
	// OpenSSH's `%.100s` passphrase prompt truncates the filename.
	deepDir := filepath.Join(t.TempDir(), strings.Repeat("nested-segment-", 8))
	require.NoError(t, os.MkdirAll(deepDir, 0o700))

	_, priv1, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk1, err := ssh.MarshalPrivateKeyWithPassphrase(priv1, "", []byte("pass-1"))
	require.NoError(t, err)
	key1Path := filepath.Join(deepDir, "id_ed25519_alpha")
	require.NoError(t, os.WriteFile(key1Path, pem.EncodeToMemory(blk1), 0o600))

	require.Greater(t, len(key1Path), openSSHPassphrasePromptPathLimit)
	truncated := key1Path[:openSSHPassphrasePromptPathLimit]
	rawPrompt := "Enter passphrase for key '" + truncated + "': "

	ctx := baseClassifyCtx()
	ctx.CandidateKeyPaths = []string{key1Path}
	cls := ClassifyPrompt(rawPrompt, "", ctx)
	assert.False(t, cls.Rejected)
	assert.Equal(t, desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE, cls.Kind)
	assert.Equal(t, key1Path, cls.KeyPath)
	assert.NotEmpty(t, cls.KeyFingerprint)
	assert.True(t, cls.VerifyLocally)
	assert.True(t, cls.RegisterInProxy)
	assert.True(t, cls.AllowSessionPersistence)
	assert.True(t, cls.AllowKeyringPersistence)

	// When two distinct candidate keys share the exact same 100-byte prefix,
	// fail closed to Once instead of guessing which key OpenSSH asked for.
	_, priv2, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk2, err := ssh.MarshalPrivateKeyWithPassphrase(priv2, "", []byte("pass-2"))
	require.NoError(t, err)
	key2Path := filepath.Join(deepDir, "id_ed25519_beta")
	require.NoError(t, os.WriteFile(key2Path, pem.EncodeToMemory(blk2), 0o600))

	ctxAmbiguous := baseClassifyCtx()
	ctxAmbiguous.CandidateKeyPaths = []string{key1Path, key2Path}
	clsAmb := ClassifyPrompt(rawPrompt, "", ctxAmbiguous)
	assert.False(t, clsAmb.Rejected)
	assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, clsAmb.DefaultPersistence)
	assert.False(t, clsAmb.VerifyLocally)
	assert.False(t, clsAmb.RegisterInProxy)
	assert.False(t, clsAmb.AllowSessionPersistence)
	assert.False(t, clsAmb.AllowKeyringPersistence)
}

func TestPreAuthStderrRelayTruncatesMultiByteUTF8CleanlyForProto3(t *testing.T) {
	t.Parallel()

	// 1500 U+2500 ('─', 3 bytes each) = 4500 bytes, crossing maxRemoteNoticeBytes (4096) mid-rune.
	banner := strings.Repeat("─", 1500)

	cases := []struct {
		name  string
		write func(r *PreAuthStderrRelay)
	}{
		{
			name: "newline-terminated multi-byte line",
			write: func(r *PreAuthStderrRelay) {
				_, _ = r.Write([]byte(banner + "\n"))
			},
		},
		{
			name: "partial trailing multi-byte line",
			write: func(r *PreAuthStderrRelay) {
				_, _ = r.Write([]byte(banner))
			},
		},
		{
			name: "existing notice plus overflowing partial multi-byte line",
			write: func(r *PreAuthStderrRelay) {
				_, _ = r.Write([]byte("Header!\n"))
				_, _ = r.Write([]byte(banner))
			},
		},
		{
			name: "multi-line notice overflowing mid-rune on second line",
			write: func(r *PreAuthStderrRelay) {
				_, _ = r.Write([]byte(strings.Repeat("a", 4090) + "\n"))
				_, _ = r.Write([]byte("日本語テスト\n"))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			relay := NewPreAuthStderrRelay(nil)
			tc.write(relay)

			notice := relay.Notice()
			assert.NotEmpty(t, notice)
			assert.LessOrEqual(t, len(notice), maxRemoteNoticeBytes)
			assert.True(t, utf8.ValidString(notice), "notice must remain valid UTF-8 after 4 KiB truncation")

			frame := &desktopv1.Frame{
				Message: &desktopv1.Frame_Event{
					Event: &desktopv1.Event{
						Payload: &desktopv1.Event_SshAuthPrompt{
							SshAuthPrompt: &desktopv1.SshAuthPromptEvent{
								PromptId:     "prompt-utf8",
								RemoteNotice: notice,
							},
						},
					},
				},
			}
			_, err := proto.Marshal(frame)
			require.NoError(t, err, "proto3 marshaling must succeed on truncated RemoteNotice")
		})
	}

	t.Run("latches truncation and never splices subsequent or partial lines", func(t *testing.T) {
		t.Parallel()

		// "aa" (2 bytes) + 1500*'─' (4500 bytes) truncates at 2 + 1364*3 = 4094 bytes (< 4096).
		// Neither a subsequent newline-terminated line nor a partial tail may splice bytes after it.
		r1 := NewPreAuthStderrRelay(nil)
		_, _ = r1.Write([]byte("aa" + banner + "\n"))
		_, _ = r1.Write([]byte("Second line\n"))
		_, _ = r1.Write([]byte("Trailing"))
		want1 := "aa" + strings.Repeat("─", 1364)
		assert.Equal(t, want1, r1.Notice())

		// 4094*'a' + "\n" leaves remaining=1 for line 2 ("日本語\n", 3-byte first rune -> skipped).
		// Line 3 ("Third\n") must NOT leapfrog the skipped multi-byte line.
		r2 := NewPreAuthStderrRelay(nil)
		line1 := strings.Repeat("a", 4094)
		_, _ = r2.Write([]byte(line1 + "\n"))
		_, _ = r2.Write([]byte("日本語\n"))
		_, _ = r2.Write([]byte("Third\n"))
		assert.Equal(t, line1, r2.Notice())

		// Permission denied detection must still fire after notice truncation latches.
		var permDenied int
		r3 := NewPreAuthStderrRelay(func() { permDenied++ })
		_, _ = r3.Write([]byte("aa" + banner + "\n"))
		_, _ = r3.Write([]byte("Permission denied (password).\n"))
		assert.Equal(t, 1, permDenied)
		assert.Equal(t, want1, r3.Notice())
	})

	t.Run("truncateUTF8 boundaries, 4-byte emoji, empty write, and Stop suppression", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, truncateUTF8("hello", 0))
		assert.Empty(t, truncateUTF8("hello", -5))
		assert.Equal(t, "hello", truncateUTF8("hello", 5))
		assert.Equal(t, "hello", truncateUTF8("hello", 10))
		// 4-byte emoji (🔐 = 4 bytes): budget 5 keeps only one complete rune (4 bytes).
		assert.Equal(t, "🔐", truncateUTF8("🔐🔐", 5))

		var permDenied int
		relay := NewPreAuthStderrRelay(func() { permDenied++ })
		n, err := relay.Write(nil)
		require.NoError(t, err)
		assert.Equal(t, 0, n)

		// 4-byte emoji crossing 4096 bytes.
		_, _ = relay.Write([]byte("x" + strings.Repeat("🔐", 1100) + "\n"))
		notice := relay.Notice()
		assert.True(t, utf8.ValidString(notice))
		assert.LessOrEqual(t, len(notice), maxRemoteNoticeBytes)

		// Stop suppresses subsequent stderr bytes and clears retained state and callbacks.
		relay.Stop()
		n, err = relay.Write([]byte("Permission denied (publickey).\nPost-auth banner\n"))
		require.NoError(t, err)
		assert.Positive(t, n)
		assert.Equal(t, 0, permDenied)
		assert.Empty(t, relay.Notice(), "Stop must reset retained pre-auth notice buffer")
		relay.mu.Lock()
		assert.Nil(t, relay.onPermissionDenied, "Stop must release onPermissionDenied closure reference")
		relay.mu.Unlock()
	})
}

func TestAskpassServerCloseUnblocksStalledPeer(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	accepted := make(chan struct{}, 1)
	srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:     "g-stalled",
		ClassifyCtx: baseClassifyCtx(),
		verifyPeer: func(net.Conn) error {
			select {
			case accepted <- struct{}{}:
			default:
			}
			return nil
		},
	})
	require.NoError(t, err)

	dial, err := locallisten.Dialer(srv.Endpoint())
	require.NoError(t, err)
	conn, err := dial(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	// Write a partial frame without a terminating newline so handleConn blocks
	// inside readLimitedLine waiting for the rest of the request.
	_, err = conn.Write([]byte(`{"token":"partial"`))
	require.NoError(t, err)

	select {
	case <-accepted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for AskpassServer to accept stalled peer")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- srv.Close()
	}()

	select {
	case closeErr := <-closeDone:
		require.NoError(t, closeErr)
	case <-ctx.Done():
		t.Fatal("AskpassServer.Close deadlocked on stalled peer connection")
	}
}

func TestAskpassKeyPassphraseLogsKeyringSaveFailureWithoutLeakingSecret(t *testing.T) {
	// Not parallel: temporarily intercepts slog.Default() to verify warning output.
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	ctx := context.Background()
	dir := t.TempDir()
	const secretPass = "ultra-secret-key-passphrase-42"

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "warn-test", []byte(secretPass))
	require.NoError(t, err)
	keyPath := filepath.Join(dir, "id_ed25519")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(blk), 0o600))

	backend := newMemKeyringBackend()
	backend.setErr = errors.New("keychain write denied")
	keyring := NewKeyringStore(KeyringStoreOptions{
		IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
		Backend:   backend,
	})
	vault := NewCredentialVault(VaultOptions{})
	ui := &fakePromptHandler{
		promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
			return PromptReply{
				Secret:      secretPass,
				Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
			}, nil
		},
	}

	srv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-kr-warn",
		ClassifyCtx:   baseClassifyCtx(),
		Vault:         vault,
		Keyring:       keyring,
		PromptHandler: ui,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	code, out := runHelperAgainstServer(srv, "", "Enter passphrase for key '"+keyPath+"': ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, secretPass, out)

	logged := logBuf.String()
	assert.Contains(t, logged, "keychain write denied", "SaveKeyPassphrase failure must be logged at warn level")
	assert.NotContains(t, logged, secretPass, "logged warning must never include passphrase bytes")
}

// buildMutatedOpenSSHKey creates a valid encrypted OPENSSH PRIVATE KEY and
// rewrites ciphername and/or bcrypt rounds to test formats unsupported by
// golang.org/x/crypto/ssh.ParseRawPrivateKeyWithPassphrase.
func buildMutatedOpenSSHKey(t *testing.T, passphrase, cipherOverride string, roundsOverride uint32) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "mut-test", []byte(passphrase))
	require.NoError(t, err)

	const magic = "openssh-key-v1\x00"
	data := blk.Bytes
	require.True(t, bytes.HasPrefix(data, []byte(magic)))
	rest := data[len(magic):]
	cipherBytes, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	kdfBytes, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	kdfOpts, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	require.GreaterOrEqual(t, len(rest), 4)
	numKeys := binary.BigEndian.Uint32(rest[:4])
	rest = rest[4:]
	pubBlob, rest, ok := readSSHBytes(rest)
	require.True(t, ok)
	encPriv, _, ok := readSSHBytes(rest)
	require.True(t, ok)

	if cipherOverride != "" {
		cipherBytes = []byte(cipherOverride)
	}
	if roundsOverride != 0 {
		salt, _, okSalt := readSSHBytes(kdfOpts)
		require.True(t, okSalt)
		var optsBuf bytes.Buffer
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(salt)))
		optsBuf.Write(l[:])
		optsBuf.Write(salt)
		binary.BigEndian.PutUint32(l[:], roundsOverride)
		optsBuf.Write(l[:])
		kdfOpts = optsBuf.Bytes()
	}

	writeSSHString := func(w *bytes.Buffer, b []byte) {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(b)))
		w.Write(l[:])
		w.Write(b)
	}
	var rebuilt bytes.Buffer
	rebuilt.WriteString(magic)
	writeSSHString(&rebuilt, cipherBytes)
	writeSSHString(&rebuilt, kdfBytes)
	writeSSHString(&rebuilt, kdfOpts)
	var nBuf [4]byte
	binary.BigEndian.PutUint32(nBuf[:], numKeys)
	rebuilt.Write(nBuf[:])
	writeSSHString(&rebuilt, pubBlob)
	writeSSHString(&rebuilt, encPriv)

	return pem.EncodeToMemory(&pem.Block{
		Type:  "OPENSSH PRIVATE KEY",
		Bytes: rebuilt.Bytes(),
	})
}

func TestAskpassUnsupportedOpenSSHCipherAndHighBcryptRoundsFallBackToOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	cases := []struct {
		name string
		pem  []byte
	}{
		{
			name: "aes256-gcm@openssh.com cipher",
			pem:  buildMutatedOpenSSHKey(t, "gcm-pass", "aes256-gcm@openssh.com", 0),
		},
		{
			name: "aes128-ctr cipher",
			pem:  buildMutatedOpenSSHKey(t, "ctr128-pass", "aes128-ctr", 0),
		},
		{
			name: "bcrypt rounds exceeding 2048",
			pem:  buildMutatedOpenSSHKey(t, "rounds-pass", "", 4096),
		},
		{
			name: "unsupported legacy PEM block type",
			pem: pem.EncodeToMemory(&pem.Block{
				Type: "DSA PRIVATE KEY",
				Headers: map[string]string{
					"Proc-Type": "4,ENCRYPTED",
					"DEK-Info":  "AES-128-CBC,00112233445566778899AABBCCDDEEFF",
				},
				Bytes: []byte("0123456789abcdef"),
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keyPath := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_"))
			require.NoError(t, os.WriteFile(keyPath, tc.pem, 0o600))

			cls := ClassifyPrompt("Enter passphrase for key '"+keyPath+"': ", "", baseClassifyCtx())
			assert.False(t, cls.Rejected)
			assert.False(t, cls.VerifyLocally, "unsupported format must not attempt local verification")
			assert.Equal(t, desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE, cls.DefaultPersistence)
			assert.False(t, cls.AllowSessionPersistence)
			assert.False(t, cls.AllowKeyringPersistence)

			attempts := 0
			ui := &fakePromptHandler{
				promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
					attempts++
					if attempts > 1 {
						return PromptReply{Cancelled: true}, errors.New("unexpected retry loop")
					}
					return PromptReply{Secret: "user-typed-pass", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE}, nil
				},
			}
			srv, err := NewAskpassServer(ctx, AskpassServerOptions{
				GrantID:       "g-unsup",
				ClassifyCtx:   baseClassifyCtx(),
				PromptHandler: ui,
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = srv.Close() })

			code, out := runHelperAgainstServer(srv, "", "Enter passphrase for key '"+keyPath+"': ", "")
			assert.Equal(t, 0, code)
			assert.Equal(t, "user-typed-pass", out)
			assert.Equal(t, 1, attempts, "unsupported key format must pass through once without looping")
		})
	}

	t.Run("defense in depth falls back to Once when file format becomes unsupported before local parse", func(t *testing.T) {
		t.Parallel()
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		supportedBlk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "swap-test", []byte("swap-pass"))
		require.NoError(t, err)
		gcmPEM := buildMutatedOpenSSHKey(t, "swap-pass", "aes256-gcm@openssh.com", 0)

		keyPath := filepath.Join(dir, "swapped_key")
		require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(supportedBlk), 0o600))

		attempts := 0
		ui := &fakePromptHandler{
			promptFn: func(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (PromptReply, error) {
				attempts++
				if attempts > 1 {
					return PromptReply{Cancelled: true}, errors.New("unexpected retry loop on unsupported cipher")
				}
				// Swap key file to unsupported cipher after ClassifyPrompt set VerifyLocally=true.
				require.NoError(t, os.WriteFile(keyPath, gcmPEM, 0o600))
				return PromptReply{Secret: "swap-pass", Persistence: desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION}, nil
			},
		}
		srv, err := NewAskpassServer(ctx, AskpassServerOptions{
			GrantID:       "g-swap",
			ClassifyCtx:   baseClassifyCtx(),
			PromptHandler: ui,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		code, out := runHelperAgainstServer(srv, "", "Enter passphrase for key '"+keyPath+"': ", "")
		assert.Equal(t, 0, code)
		assert.Equal(t, "swap-pass", out)
		assert.Equal(t, 1, attempts, "ParseRawPrivateKeyWithPassphrase unsupported cipher must fall back to Once without retrying")
	})
}

func TestPromptClassifierInvertedPreferredAuthsAndAtSignUsernames(t *testing.T) {
	t.Parallel()

	t.Run("inverted PreferredAuthentications disables persistence and auto-release at classification time", func(t *testing.T) {
		ctx := baseClassifyCtx()
		ctx.Hops[0].PreferredAuthentications = []string{"password", "publickey"}

		clsPwd := ClassifyPrompt("alice@10.0.0.42's password: ", "", ctx)
		assert.False(t, clsPwd.Rejected)
		assert.True(t, clsPwd.InvertedPreferredAuths)
		assert.False(t, clsPwd.AllowSessionPersistence)
		assert.False(t, clsPwd.AllowKeyringPersistence)
		assert.False(t, clsPwd.AutoReleaseEligible)

		ctx.Hops[0].PreferredAuthentications = []string{"keyboard-interactive", "gssapi-with-mic"}
		clsKbd := ClassifyPrompt("(alice@10.0.0.42) Password: ", "", ctx)
		assert.False(t, clsKbd.Rejected)
		assert.True(t, clsKbd.InvertedPreferredAuths)
		assert.False(t, clsKbd.AllowSessionPersistence)
		assert.False(t, clsKbd.AllowKeyringPersistence)
		assert.False(t, clsKbd.AutoReleaseEligible)
	})

	t.Run("usernames containing @ match resolved hop for password and keyboard-interactive prompts", func(t *testing.T) {
		gotUser, gotHost, ok := parseServerPasswordPrompt("Alice@CORP.example@ssh.example.com's password: ")
		require.True(t, ok)
		assert.Equal(t, "Alice@CORP.example", gotUser)
		assert.Equal(t, "ssh.example.com", gotHost)

		gotUser, gotHost, gotPrompt, ok := parseKeyboardInteractivePrompt("(Alice@CORP.example@ssh.example.com) Password: ")
		require.True(t, ok)
		assert.Equal(t, "Alice@CORP.example", gotUser)
		assert.Equal(t, "ssh.example.com", gotHost)
		assert.Equal(t, "Password: ", gotPrompt)

		ctx := baseClassifyCtx()
		ctx.Hops = []HopExpectation{
			{
				User:                "Alice@CORP.example",
				Hostname:            "ssh.example.com",
				Port:                22,
				HopTupleHash:        HopTupleHash("Alice@CORP.example", "ssh.example.com", 22),
				HopLabel:            "Alice@CORP.example@ssh.example.com",
				TrustedFingerprints: []string{"SHA256:corp-fp"},
			},
			{
				User:                "alice@corp.example",
				Hostname:            "[2001:db8::1]",
				Port:                22,
				HopTupleHash:        HopTupleHash("alice@corp.example", "2001:db8::1", 22),
				HopLabel:            "alice@corp.example@2001:db8::1",
				TrustedFingerprints: []string{"SHA256:corp-v6-fp"},
			},
		}

		clsPwd := ClassifyPrompt("Alice@CORP.example@ssh.example.com's password: ", "", ctx)
		assert.False(t, clsPwd.Rejected)
		require.NotNil(t, clsPwd.Hop)
		assert.Equal(t, "Alice@CORP.example", clsPwd.Hop.User)
		assert.Equal(t, "ssh.example.com", clsPwd.Hop.Hostname)
		assert.True(t, clsPwd.AllowSessionPersistence)
		assert.True(t, clsPwd.AllowKeyringPersistence)

		clsKbd := ClassifyPrompt("(Alice@CORP.example@ssh.example.com) Password: ", "", ctx)
		assert.False(t, clsKbd.Rejected)
		require.NotNil(t, clsKbd.Hop)
		assert.Equal(t, "Alice@CORP.example", clsKbd.Hop.User)
		assert.Equal(t, "ssh.example.com", clsKbd.Hop.Hostname)
		assert.True(t, clsKbd.AllowSessionPersistence)
		assert.True(t, clsKbd.AllowKeyringPersistence)

		clsV6 := ClassifyPrompt("alice@corp.example@[2001:db8::1]'s password: ", "", ctx)
		assert.False(t, clsV6.Rejected)
		require.NotNil(t, clsV6.Hop)
		assert.Equal(t, "alice@corp.example", clsV6.Hop.User)
	})
}

func TestAskpassSilentOnlySkipsKeyringGetWhenProbeMayPrompt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	backend := newMemKeyringBackend()
	keyring := NewKeyringStore(KeyringStoreOptions{
		IndexPath: filepath.Join(t.TempDir(), "desktop", "ssh-keyring-index.json"),
		Backend:   backend,
	})
	origin := PasswordOrigin{
		HubScope:                 "https://hub.example.test",
		OwnerUserID:              "usr-1",
		HostRowID:                "host-1",
		HopTupleHash:             HopTupleHash("alice", "10.0.0.42", 22),
		HopKnownHostsFingerprint: "SHA256:trustedfp1",
		Method:                   AuthMethodPassword,
		ExactRawServerPrompt:     "alice@10.0.0.42's password: ",
	}
	acct, err := keyring.SaveHostPassword(ctx, origin, "alice@10.0.0.42", "prod-api", []byte("saved-pw"))
	require.NoError(t, err)

	// 1. SilentOnly + AccessMayPrompt must NOT call backend.Get.
	backend.setProbeAccess(acct, oskeyring.AccessMayPrompt)
	silentSrv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:     "g-silent-prompt",
		ClassifyCtx: baseClassifyCtx(),
		Keyring:     keyring,
		SilentOnly:  true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = silentSrv.Close() })

	code, out := runHelperAgainstServer(silentSrv, "", "alice@10.0.0.42's password: ", "")
	assert.Equal(t, 1, code)
	assert.Empty(t, out)
	assert.Zero(t, backend.getCalls.Load(), "SilentOnly must skip backend.Get when ProbeAccess returns AccessMayPrompt")

	// 2. SilentOnly + AccessSilent calls backend.Get and auto-releases the password.
	backend.setProbeAccess(acct, oskeyring.AccessSilent)
	silentSrv2, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:     "g-silent-ok",
		ClassifyCtx: baseClassifyCtx(),
		Keyring:     keyring,
		SilentOnly:  true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = silentSrv2.Close() })

	code, out = runHelperAgainstServer(silentSrv2, "", "alice@10.0.0.42's password: ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "saved-pw", out)
	assert.Equal(t, int32(1), backend.getCalls.Load())

	// 3. Interactive sign-in (SilentOnly=false) still calls backend.Get even when AccessMayPrompt.
	backend.setProbeAccess(acct, oskeyring.AccessMayPrompt)
	interactiveSrv, err := NewAskpassServer(ctx, AskpassServerOptions{
		GrantID:       "g-interactive-ok",
		ClassifyCtx:   baseClassifyCtx(),
		Keyring:       keyring,
		PromptHandler: &fakePromptHandler{},
		SilentOnly:    false,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = interactiveSrv.Close() })

	code, out = runHelperAgainstServer(interactiveSrv, "", "alice@10.0.0.42's password: ", "")
	assert.Equal(t, 0, code)
	assert.Equal(t, "saved-pw", out)
	assert.Equal(t, int32(2), backend.getCalls.Load())
}

func TestSanitizeUntrustedRemoteNoticesAndPAMPrompts(t *testing.T) {
	t.Parallel()

	t.Run("PreAuthStderrRelay strips BiDi, C1, DCS/APC/PM/SOS, and 3-byte ECMA-48 while preserving UTF-8", func(t *testing.T) {
		t.Parallel()

		relay := NewPreAuthStderrRelay(nil)
		lines := []string{
			"Spoof \u202eoverride\u2066isolate\u2069 check\n",
			"Color \u009b31mred\u009b0m and C1 \u0085control\n",
			"Payloads \x1bPsecret\x1b\\|\x1b_apc\x1b\\|\x1b^pm\x1b\\|\x1bXsos\x1b\\ done\n",
			"Charset \x1b(Bplain and bare ESC caf\x1bé\n",
			"Split\rwords\tand\r\n",
		}
		for _, line := range lines {
			_, err := relay.Write([]byte(line))
			require.NoError(t, err)
		}

		want := strings.Join([]string{
			"Spoof overrideisolate check",
			"Color red and C1 control",
			"Payloads ||| done",
			"Charset plain and bare ESC café",
			"Split words and",
		}, "\n")
		assert.Equal(t, want, relay.Notice())
		assert.True(t, utf8.ValidString(relay.Notice()))
	})

	t.Run("ClassifyPrompt sanitizes untrusted PAM prompts with termsanitize", func(t *testing.T) {
		t.Parallel()

		ctx := baseClassifyCtx()
		cases := []struct {
			name       string
			rawPrompt  string
			wantPrompt string
		}{
			{
				name:       "BiDi override and isolate spoofing",
				rawPrompt:  "(alice@10.0.0.42) Enter \u202ecode\u2066 now\u2069: ",
				wantPrompt: "Enter code now:",
			},
			{
				name:       "8-bit C1 CSI and controls",
				rawPrompt:  "(alice@10.0.0.42) \u009b31mDuo\u009b0m\u0085 OTP: ",
				wantPrompt: "Duo OTP:",
			},
			{
				name:       "DCS, APC, PM, and SOS payloads",
				rawPrompt:  "(alice@10.0.0.42) \x1bPsecret\x1b\\\x1b_apc\x1b\\\x1b^pm\x1b\\\x1bXsos\x1b\\Token: ",
				wantPrompt: "Token:",
			},
			{
				name:       "3-byte ECMA-48 intermediate sequence",
				rawPrompt:  "(alice@10.0.0.42) \x1b(BVerification code: ",
				wantPrompt: "Verification code:",
			},
			{
				name:       "multi-byte UTF-8 following bare ESC",
				rawPrompt:  "(alice@10.0.0.42) Cl\x1bé OTP: ",
				wantPrompt: "Clé OTP:",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cls := ClassifyPrompt(tc.rawPrompt, "", ctx)
				require.False(t, cls.Rejected)
				assert.Equal(t, desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE, cls.Kind)
				assert.Equal(t, tc.wantPrompt, cls.PromptText)
				assert.True(t, utf8.ValidString(cls.PromptText))
			})
		}

		// Multi-byte UTF-8 truncation at maxSanitizedPromptBytes must never split a rune.
		longPrompt := "(alice@10.0.0.42) \x1b[31m" + strings.Repeat("한", 300) + ": "
		cls := ClassifyPrompt(longPrompt, "", ctx)
		require.False(t, cls.Rejected)
		assert.LessOrEqual(t, len(cls.PromptText), maxSanitizedPromptBytes)
		assert.True(t, utf8.ValidString(cls.PromptText))
	})
}
