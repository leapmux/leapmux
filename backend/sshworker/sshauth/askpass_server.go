package sshauth

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/leapmux/leapmux/generated/contracts"
	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
)

const (
	maxAskpassLineBytes = 64 * 1024
	askpassReadTimeout  = 10 * time.Second
	askpassWriteTimeout = 5 * time.Second
)

type askpassRequest struct {
	Token            string `json:"token"`
	Prompt           string `json:"prompt"`
	AskpassPromptEnv string `json:"askpass_prompt_env"`
}

type askpassResponse struct {
	OK       bool   `json:"ok"`
	Secret   string `json:"secret,omitempty"`
	HoldOpen bool   `json:"hold_open,omitempty"`
	Error    string `json:"error,omitempty"`
}

// PromptReply carries the user's response to one SshAuthPromptEvent.
type PromptReply struct {
	Secret      string
	Persistence desktopv1.SshCredentialPersistence
	Cancelled   bool
}

// PromptHandler presents an interactive prompt to the Desktop UI and waits for
// the user's reply (or context cancellation). For SECURITY_KEY_TOUCH prompts,
// AskpassServer invokes EmitPrompt instead so the hold_open IPC response can
// be returned immediately while allowing the user to click Cancel.
type PromptHandler interface {
	PromptUser(ctx context.Context, event *desktopv1.SshAuthPromptEvent) (PromptReply, error)
	EmitPrompt(event *desktopv1.SshAuthPromptEvent)
	EmitPromptClosed(promptID string, reason desktopv1.SshAuthPromptCloseReason)
}

// AskpassServerOptions configures a per-attempt AskpassServer.
type AskpassServerOptions struct {
	GrantID       string
	ClassifyCtx   PromptClassificationContext
	Vault         *CredentialVault
	Keyring       *KeyringStore
	PendingSaves  *PendingSaveTracker
	StderrRelay   *PreAuthStderrRelay
	PromptHandler PromptHandler
	// SilentOnly disables all interactive UI prompts (used for unattended
	// reconnect / auto_connect silent vault/keyring reuse).
	SilentOnly    bool
	CancelAttempt func()
	OnKeyUnlocked func(unlocked *UnlockedKey)
	// verifyPeer is an optional test seam invoked on each accepted connection
	// before reading its request. When nil, the platform listener's native
	// same-user verification applies.
	verifyPeer func(net.Conn) error
}

// AskpassServer listens on a per-attempt private local IPC endpoint (Unix
// domain socket or Windows named pipe) and services OpenSSH 8.5+ SSH_ASKPASS
// helper invocations.
type AskpassServer struct {
	opts       AskpassServerOptions
	token      string
	endpoint   string
	listener   net.Listener
	cleanupDir func()

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	connMu      sync.Mutex
	closed      bool
	activeConns map[net.Conn]struct{}
	closeOnce   sync.Once
	closeErr    error

	promptSeq atomic.Uint64

	stateMu          sync.Mutex
	authenticated    bool
	triedAutoPrompts map[string]*triedAutoPrompt // promptKey -> auto-released credential state
	usedKeyIDs       map[string]struct{}

	touchMu     sync.Mutex
	activeTouch *activeTouchPrompt
}

type triedAutoPrompt struct {
	hopKey      string
	method      string
	account     string
	invalidated bool
}

type activeTouchPrompt struct {
	promptID string
	cancelCh chan struct{}
	closedCh chan struct{}
	reasonMu sync.Mutex
	reason   desktopv1.SshAuthPromptCloseReason
	once     sync.Once
}

func (a *activeTouchPrompt) cancel(reason desktopv1.SshAuthPromptCloseReason) {
	a.once.Do(func() {
		a.reasonMu.Lock()
		a.reason = reason
		a.reasonMu.Unlock()
		close(a.cancelCh)
	})
}

func (a *activeTouchPrompt) cancelReason() desktopv1.SshAuthPromptCloseReason {
	a.reasonMu.Lock()
	defer a.reasonMu.Unlock()
	if a.reason == desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_UNSPECIFIED {
		return desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED
	}
	return a.reason
}

func touchCancelError(reason desktopv1.SshAuthPromptCloseReason) (string, bool) {
	switch reason {
	case desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED:
		return "cancelled", true
	case desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED:
		return "expired", true
	default:
		return "", false
	}
}

// NewAskpassServer binds a private local IPC listener and starts accepting
// per-attempt askpass helper connections.
func NewAskpassServer(parentCtx context.Context, opts AskpassServerOptions) (*AskpassServer, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("generate askpass token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	clear(tokenBytes)

	ln, endpoint, cleanupDir, err := listenAskpassEndpoint()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(parentCtx)
	s := &AskpassServer{
		opts:             opts,
		token:            token,
		endpoint:         endpoint,
		listener:         ln,
		cleanupDir:       cleanupDir,
		ctx:              ctx,
		cancel:           cancel,
		activeConns:      make(map[net.Conn]struct{}),
		triedAutoPrompts: make(map[string]*triedAutoPrompt),
		usedKeyIDs:       make(map[string]struct{}),
	}

	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Endpoint returns the local IPC URL (`unix:<path>` or `npipe:<name>`) for
// LEAPMUX_SSH_ASKPASS_ENDPOINT.
func (s *AskpassServer) Endpoint() string {
	return s.endpoint
}

// Token returns the per-attempt 256-bit hex secret for LEAPMUX_SSH_ASKPASS_TOKEN.
func (s *AskpassServer) Token() string {
	return s.token
}

// Env returns the environment variables that wire OpenSSH 8.5+ to invoke
// helperExecPath as SSH_ASKPASS talking back to this server.
func (s *AskpassServer) Env(helperExecPath string) map[string]string {
	return map[string]string{
		"SSH_ASKPASS":                 helperExecPath,
		"SSH_ASKPASS_REQUIRE":         "force",
		contracts.EnvSshAskpassHelper: "1",
		EnvAskpassEndpoint:            s.endpoint,
		EnvAskpassToken:               s.token,
	}
}

// UsedKeyIDs returns all vault key IDs unlocked during this askpass session.
func (s *AskpassServer) UsedKeyIDs() []string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	out := make([]string, 0, len(s.usedKeyIDs))
	for id := range s.usedKeyIDs {
		out = append(out, id)
	}
	return out
}

// CancelTouchPrompt cancels an active SECURITY_KEY_TOUCH prompt matching
// promptID, notifying the helper, emitting SshAuthPromptClosedEvent, and
// invoking CancelAttempt so ssh terminates immediately. Returns true if a
// matching touch prompt was active.
func (s *AskpassServer) CancelTouchPrompt(promptID string) bool {
	s.touchMu.Lock()
	active := s.activeTouch
	if active == nil || (promptID != "" && active.promptID != promptID) {
		s.touchMu.Unlock()
		return false
	}
	s.activeTouch = nil
	s.touchMu.Unlock()

	// Wait for handleTouchPrompt to send the cancellation reply frame and emit
	// SshAuthPromptClosedEvent(CANCELLED) BEFORE CancelAttempt cancels
	// parentCtx so s.ctx.Done() cannot race active.cancelCh.
	active.cancel(desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED)
	<-active.closedCh
	if s.opts.CancelAttempt != nil {
		s.opts.CancelAttempt()
	}
	return true
}

// MarkAuthenticated records that SSH authentication succeeded for this attempt
// so a later post-auth disconnect or error does not invalidate credentials that
// already authenticated the session.
func (s *AskpassServer) MarkAuthenticated() {
	s.stateMu.Lock()
	s.authenticated = true
	s.stateMu.Unlock()
}

// InvalidateTriedAutoCredentials evicts from Vault and marks stale in Keyring
// every server credential auto-released during this attempt. It is a no-op once
// MarkAuthenticated has been called.
func (s *AskpassServer) InvalidateTriedAutoCredentials() {
	s.stateMu.Lock()
	if s.authenticated {
		s.stateMu.Unlock()
		return
	}
	var toInvalidate []string
	for _, entry := range s.triedAutoPrompts {
		if !entry.invalidated && entry.account != "" {
			entry.invalidated = true
			toInvalidate = append(toInvalidate, entry.account)
		}
	}
	s.stateMu.Unlock()

	s.evictAndMarkStaleAccounts(toInvalidate)
}

// Close shuts down the askpass listener, closes any held touch prompt and
// active peer connections, waits for connection handlers, and removes the
// temporary socket file.
func (s *AskpassServer) Close() error {
	s.closeOnce.Do(func() {
		closeReason := desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED
		if errors.Is(s.ctx.Err(), context.DeadlineExceeded) {
			closeReason = desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED
		}
		s.dismissActiveTouch(closeReason)
		s.cancel()
		s.closeErr = s.listener.Close()

		s.connMu.Lock()
		s.closed = true
		conns := s.activeConns
		s.activeConns = nil
		s.connMu.Unlock()
		for c := range conns {
			_ = c.Close()
		}

		s.wg.Wait()
		if s.cleanupDir != nil {
			s.cleanupDir()
		}
	})
	return s.closeErr
}

func (s *AskpassServer) nextPromptID() string {
	seq := s.promptSeq.Add(1)
	if s.opts.GrantID != "" {
		return fmt.Sprintf("ssh-prompt-%s-%d", s.opts.GrantID, seq)
	}
	return fmt.Sprintf("ssh-prompt-%d", seq)
}

func (s *AskpassServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		// Dispatch each accepted IPC connection in its own goroutine so an
		// active hold_open (SECURITY_KEY_TOUCH) connection never blocks
		// accepting a subsequent prompt.
		s.connMu.Lock()
		if s.closed {
			s.connMu.Unlock()
			_ = conn.Close()
			return
		}
		s.activeConns[conn] = struct{}{}
		s.wg.Add(1)
		s.connMu.Unlock()

		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.connMu.Lock()
				delete(s.activeConns, c)
				s.connMu.Unlock()
			}()
			s.handleConn(c)
		}(conn)
	}
}

func (s *AskpassServer) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	if s.opts.verifyPeer != nil {
		if err := s.opts.verifyPeer(conn); err != nil {
			writeAskpassResponse(conn, askpassResponse{OK: false, Error: "peer authentication failed"})
			return
		}
	}

	_ = conn.SetReadDeadline(time.Now().Add(askpassReadTimeout))
	br := bufio.NewReaderSize(conn, 8192)
	line, err := readLimitedLine(br, maxAskpassLineBytes)
	if err != nil {
		writeAskpassResponse(conn, askpassResponse{OK: false, Error: "invalid askpass request"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var req askpassRequest
	if err := json.Unmarshal(line, &req); err != nil {
		writeAskpassResponse(conn, askpassResponse{OK: false, Error: "malformed askpass request"})
		return
	}
	if len(req.Token) != len(s.token) || subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
		writeAskpassResponse(conn, askpassResponse{OK: false, Error: "invalid askpass token"})
		return
	}

	cls := ClassifyPrompt(req.Prompt, req.AskpassPromptEnv, s.opts.ClassifyCtx)
	if cls.Rejected {
		writeAskpassResponse(conn, askpassResponse{OK: false, Error: cls.RejectReason})
		return
	}

	// Any subsequent askpass prompt immediately supersedes and dismisses any
	// active SECURITY_KEY_TOUCH prompt so the UI never FIFO-deadlocks.
	s.dismissActiveTouch(desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED)

	if cls.HoldOpen {
		s.handleTouchPrompt(conn, br, cls)
		return
	}

	switch cls.Kind {
	case desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE:
		s.handleKeyPassphrase(conn, cls)
	case desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
		desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE:
		s.handleServerPrompt(conn, cls)
	case desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_HARDWARE_PIN:
		s.handleHardwarePIN(conn, cls)
	default:
		writeAskpassResponse(conn, askpassResponse{OK: false, Error: "unsupported prompt kind"})
	}
}

func (s *AskpassServer) rejectIfSilent(conn net.Conn) bool {
	if !s.opts.SilentOnly && s.opts.PromptHandler != nil {
		return false
	}
	writeAskpassResponse(conn, askpassResponse{OK: false, Error: "interactive prompt disabled in silent mode"})
	return true
}

func (s *AskpassServer) buildPromptEvent(cls ClassifiedPrompt, remoteNotice, inlineError string) *desktopv1.SshAuthPromptEvent {
	return &desktopv1.SshAuthPromptEvent{
		PromptId:                s.nextPromptID(),
		GrantId:                 s.opts.GrantID,
		HostLabel:               s.opts.ClassifyCtx.HostLabel,
		HopLabel:                cls.HopLabel,
		Kind:                    cls.Kind,
		PromptText:              cls.PromptText,
		RemoteNotice:            remoteNotice,
		KeyPath:                 cls.KeyPath,
		KeyFingerprint:          cls.KeyFingerprint,
		DefaultPersistence:      cls.DefaultPersistence,
		AllowSessionPersistence: cls.AllowSessionPersistence,
		AllowKeyringPersistence: cls.AllowKeyringPersistence,
		KeyringLabel:            s.opts.ClassifyCtx.KeyringLabel,
		InlineError:             inlineError,
	}
}

func (s *AskpassServer) promptUserOrCancel(conn net.Conn, ev *desktopv1.SshAuthPromptEvent) (PromptReply, bool) {
	reply, err := s.opts.PromptHandler.PromptUser(s.ctx, ev)
	if err != nil || reply.Cancelled {
		writeAskpassResponse(conn, askpassResponse{OK: false, Error: "cancelled"})
		return PromptReply{}, false
	}
	return reply, true
}

func (s *AskpassServer) handleTouchPrompt(conn net.Conn, br *bufio.Reader, cls ClassifiedPrompt) {
	if s.rejectIfSilent(conn) {
		return
	}

	ev := s.buildPromptEvent(cls, "", "")
	promptID := ev.GetPromptId()
	active := &activeTouchPrompt{
		promptID: promptID,
		cancelCh: make(chan struct{}),
		closedCh: make(chan struct{}),
	}
	defer close(active.closedCh)

	s.touchMu.Lock()
	s.activeTouch = active
	s.touchMu.Unlock()

	s.opts.PromptHandler.EmitPrompt(ev)

	writeAskpassResponse(conn, askpassResponse{OK: true, HoldOpen: true})

	// Wait until the helper closes the connection (after OpenSSH sends SIGTERM
	// when the user finishes touching the key), the user clicks Cancel, a new
	// prompt supersedes this one, or the server closes.
	eofCh := make(chan struct{})
	go func() {
		defer close(eofCh)
		_, _ = io.Copy(io.Discard, br)
	}()

	reason := desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED
	select {
	case <-active.cancelCh:
		reason = active.cancelReason()
		if errText, sendErr := touchCancelError(reason); sendErr {
			writeAskpassResponse(conn, askpassResponse{OK: false, Error: errText})
		}
		_ = conn.Close()
		<-eofCh
	case <-eofCh:
		select {
		case <-active.cancelCh:
			reason = active.cancelReason()
		default:
			reason = desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED
		}
	case <-s.ctx.Done():
		select {
		case <-active.cancelCh:
			reason = active.cancelReason()
			if errText, sendErr := touchCancelError(reason); sendErr {
				writeAskpassResponse(conn, askpassResponse{OK: false, Error: errText})
			}
		default:
			if errors.Is(s.ctx.Err(), context.DeadlineExceeded) {
				reason = desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED
			} else {
				reason = desktopv1.SshAuthPromptCloseReason_SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED
			}
			if errText, sendErr := touchCancelError(reason); sendErr {
				writeAskpassResponse(conn, askpassResponse{OK: false, Error: errText})
			}
		}
		_ = conn.Close()
		<-eofCh
	}

	s.touchMu.Lock()
	if s.activeTouch == active {
		s.activeTouch = nil
	}
	s.touchMu.Unlock()

	s.opts.PromptHandler.EmitPromptClosed(promptID, reason)
}

func (s *AskpassServer) dismissActiveTouch(reason desktopv1.SshAuthPromptCloseReason) {
	s.touchMu.Lock()
	active := s.activeTouch
	s.activeTouch = nil
	s.touchMu.Unlock()
	if active == nil {
		return
	}
	active.cancel(reason)
	<-active.closedCh
}

func (s *AskpassServer) handleKeyPassphrase(conn net.Conn, cls ClassifiedPrompt) {
	if s.rejectIfSilent(conn) {
		return
	}

	// Never write a saved OS keyring passphrase to askpass stdout; saved keys
	// are pre-loaded into HostAgentProxy before launching ssh.
	inlineError := ""
	for {
		ev := s.buildPromptEvent(cls, "", inlineError)
		reply, ok := s.promptUserOrCancel(conn, ev)
		if !ok {
			return
		}

		secretBytes := []byte(reply.Secret)
		if !cls.VerifyLocally {
			// Encrypted PKCS#8 PEM: skip local decryption, enforce Once, pass
			// directly to OpenSSH.
			writeAskpassResponse(conn, askpassResponse{OK: true, Secret: reply.Secret})
			clear(secretBytes)
			return
		}

		pemBytes, readErr := os.ReadFile(cls.CanonicalKeyPath)
		if readErr != nil {
			// Key unreadable locally; fall back to Once pass-through so OpenSSH
			// reports the real error cleanly.
			writeAskpassResponse(conn, askpassResponse{OK: true, Secret: reply.Secret})
			clear(secretBytes)
			return
		}

		rawKey, parseErr := ssh.ParseRawPrivateKeyWithPassphrase(pemBytes, secretBytes)
		if parseErr != nil {
			var missingErr *ssh.PassphraseMissingError
			if errors.Is(parseErr, x509.IncorrectPasswordError) || errors.As(parseErr, &missingErr) {
				clear(secretBytes)
				inlineError = "Incorrect passphrase. Please try again."
				continue
			}
			// Unsupported cipher/KDF/rounds/PEM type, or an OpenSSH-container
			// hardware/PQ key whose decryption succeeded before hitting an
			// unhandled inner key algorithm: fall back to Once passthrough so
			// OpenSSH handles decryption instead of looping.
			if isUnsupportedLocalKeyError(parseErr) || (cls.KeyFormat == KeyFormatOpenSSHUnsupported && isUnhandledSSHKeyTypeError(parseErr)) {
				writeAskpassResponse(conn, askpassResponse{OK: true, Secret: reply.Secret})
				clear(secretBytes)
				return
			}
			clear(secretBytes)
			inlineError = "Could not unlock SSH key with that passphrase."
			continue
		}

		// Decryption succeeded for a software key. Clamp persistence to what
		// classification allowed.
		persistence := clampPersistence(reply.Persistence, cls)
		if cls.RegisterInProxy && (persistence == desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION ||
			persistence == desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING) {
			fp := cls.KeyFingerprint
			if signer, sigErr := ssh.NewSignerFromKey(rawKey); sigErr == nil && fp == "" {
				fp = ssh.FingerprintSHA256(signer.PublicKey())
			}
			if fp != "" {
				keyID := KeyAccount(cls.CanonicalKeyPath, fp)
				if s.opts.Vault != nil {
					if unlocked, storeErr := s.opts.Vault.StoreKey(keyID, cls.CanonicalKeyPath, rawKey); storeErr != nil {
						slog.Warn("failed to store unlocked SSH key in session vault", "key_path", cls.CanonicalKeyPath, "err", storeErr)
					} else {
						s.recordUsedKeyID(keyID)
						if s.opts.OnKeyUnlocked != nil {
							s.opts.OnKeyUnlocked(unlocked)
						}
					}
				}
				if persistence == desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING && s.opts.Keyring != nil {
					label := fmt.Sprintf("SSH key %s", cls.KeyPath)
					if _, saveErr := s.opts.Keyring.SaveKeyPassphrase(s.ctx, cls.CanonicalKeyPath, fp, label, secretBytes); saveErr != nil {
						slog.Warn("failed to save SSH key passphrase to OS keyring", "key_path", cls.CanonicalKeyPath, "err", saveErr)
					}
				}
			}
		}

		writeAskpassResponse(conn, askpassResponse{OK: true, Secret: reply.Secret})
		clear(secretBytes)
		return
	}
}

func (s *AskpassServer) handleServerPrompt(conn net.Conn, cls ClassifiedPrompt) {
	hopKey := ""
	if cls.Hop != nil {
		hopKey = cls.Hop.UserHostKey()
	}
	if s.opts.PendingSaves != nil {
		s.opts.PendingSaves.OnMethodSwitch(hopKey, cls.Method)
		s.opts.PendingSaves.OnSamePromptRetry(hopKey, cls.Method, cls.ExactRawServerPrompt)
	}
	// If an earlier auth method on this hop auto-released a saved credential
	// and OpenSSH fell back to a different method, evict and mark that earlier
	// credential stale immediately so the next attempt never loops.
	switchedAfterAuto := s.invalidateTriedAutoForMethodSwitch(hopKey, cls.Method)

	promptKey := hopKey + "\x00" + cls.Method + "\x00" + cls.ExactRawServerPrompt
	inlineError := ""
	if switchedAfterAuto {
		inlineError = "Saved password was rejected. Please enter it again."
	}

	// Single-try auto-release for eligible server password / PAM prompts.
	if cls.AutoReleaseEligible && cls.Hop != nil {
		s.stateMu.Lock()
		prevAuto, alreadyTried := s.triedAutoPrompts[promptKey]
		var acctToInvalidate string
		if alreadyTried && prevAuto != nil && !prevAuto.invalidated && prevAuto.account != "" {
			prevAuto.invalidated = true
			acctToInvalidate = prevAuto.account
		}
		s.stateMu.Unlock()

		if alreadyTried {
			// The previously auto-released credential was rejected by the
			// server: evict/mark stale (if not already invalidated) and
			// escalate to UI without looping.
			if acctToInvalidate != "" {
				s.evictAndMarkStaleAccounts([]string{acctToInvalidate})
			}
			inlineError = "Saved password was rejected. Please enter it again."
		} else {
			lookup := PasswordLookup{
				HubScope:             s.opts.ClassifyCtx.HubScope,
				OwnerUserID:          s.opts.ClassifyCtx.OwnerUserID,
				HostRowID:            s.opts.ClassifyCtx.HostRowID,
				HopTupleHash:         cls.Hop.HopTupleHash,
				Method:               cls.Method,
				ExactRawServerPrompt: cls.ExactRawServerPrompt,
			}
			if sec, acct, ok := s.lookupSavedPassword(lookup, cls.Hop.TrustedFingerprints); ok {
				s.stateMu.Lock()
				s.triedAutoPrompts[promptKey] = &triedAutoPrompt{
					hopKey:  hopKey,
					method:  cls.Method,
					account: acct,
				}
				s.stateMu.Unlock()
				writeAskpassResponse(conn, askpassResponse{OK: true, Secret: string(sec)})
				clear(sec)
				return
			}
		}
	}

	if s.rejectIfSilent(conn) {
		return
	}

	remoteNotice := ""
	if s.opts.StderrRelay != nil {
		remoteNotice = s.opts.StderrRelay.Notice()
	}

	ev := s.buildPromptEvent(cls, remoteNotice, inlineError)
	reply, ok := s.promptUserOrCancel(conn, ev)
	if !ok {
		return
	}

	persistence := clampPersistence(reply.Persistence, cls)
	if s.opts.PendingSaves != nil &&
		cls.Hop != nil &&
		len(cls.Hop.TrustedFingerprints) > 0 &&
		(persistence == desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION ||
			persistence == desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING) {
		origin := PasswordOrigin{
			HubScope:                 s.opts.ClassifyCtx.HubScope,
			OwnerUserID:              s.opts.ClassifyCtx.OwnerUserID,
			HostRowID:                s.opts.ClassifyCtx.HostRowID,
			HopTupleHash:             cls.Hop.HopTupleHash,
			HopKnownHostsFingerprint: cls.Hop.TrustedFingerprints[0],
			Method:                   cls.Method,
			ExactRawServerPrompt:     cls.ExactRawServerPrompt,
		}
		label := s.opts.ClassifyCtx.HostLabel
		if label == "" {
			label = cls.HopLabel
		}
		s.opts.PendingSaves.Record(PendingSaveEntry{
			HopKey:                 hopKey,
			Method:                 cls.Method,
			Origin:                 origin,
			HopLabel:               cls.HopLabel,
			Label:                  label,
			Persistence:            persistence,
			Secret:                 []byte(reply.Secret),
			InvertedPreferredAuths: cls.InvertedPreferredAuths,
		})
	}

	writeAskpassResponse(conn, askpassResponse{OK: true, Secret: reply.Secret})
}

func (s *AskpassServer) handleHardwarePIN(conn net.Conn, cls ClassifiedPrompt) {
	if s.rejectIfSilent(conn) {
		return
	}

	ev := s.buildPromptEvent(cls, "", "")
	reply, ok := s.promptUserOrCancel(conn, ev)
	if !ok {
		return
	}
	writeAskpassResponse(conn, askpassResponse{OK: true, Secret: reply.Secret})
}

func (s *AskpassServer) lookupSavedPassword(lookup PasswordLookup, trustedFingerprints []string) ([]byte, string, bool) {
	if s.opts.Vault != nil {
		if sec, acct, ok := s.opts.Vault.LookupPassword(lookup, trustedFingerprints); ok {
			return sec, acct, true
		}
	}
	if s.opts.Keyring != nil {
		sec, acct, ok, err := s.opts.Keyring.LoadHostPassword(s.ctx, lookup, trustedFingerprints, s.opts.SilentOnly)
		if err == nil && ok {
			return sec, acct, true
		}
	}
	return nil, "", false
}

func (s *AskpassServer) invalidateTriedAutoForMethodSwitch(hopKey, newMethod string) bool {
	if hopKey == "" {
		return false
	}
	s.stateMu.Lock()
	var toInvalidate []string
	for _, entry := range s.triedAutoPrompts {
		if entry.hopKey == hopKey && entry.method != newMethod && !entry.invalidated && entry.account != "" {
			entry.invalidated = true
			toInvalidate = append(toInvalidate, entry.account)
		}
	}
	s.stateMu.Unlock()

	s.evictAndMarkStaleAccounts(toInvalidate)
	return len(toInvalidate) > 0
}

func (s *AskpassServer) evictAndMarkStaleAccounts(accounts []string) {
	for _, acct := range accounts {
		if acct == "" {
			continue
		}
		if s.opts.Vault != nil {
			s.opts.Vault.EvictPassword(acct)
		}
		if s.opts.Keyring != nil {
			s.opts.Keyring.MarkStale(acct)
		}
	}
}

func (s *AskpassServer) recordUsedKeyID(id string) {
	if id == "" {
		return
	}
	s.stateMu.Lock()
	s.usedKeyIDs[id] = struct{}{}
	s.stateMu.Unlock()
}

func clampPersistence(req desktopv1.SshCredentialPersistence, cls ClassifiedPrompt) desktopv1.SshCredentialPersistence {
	switch req {
	case desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING:
		if cls.AllowKeyringPersistence {
			return req
		}
		if cls.AllowSessionPersistence {
			return desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION
		}
		return desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
	case desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION:
		if cls.AllowSessionPersistence {
			return req
		}
		return desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
	default:
		return desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
	}
}

func isUnhandledSSHKeyTypeError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unhandled key type")
}

func isUnsupportedLocalKeyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"unknown cipher",
		"unknown kdf",
		"bcrypt kdf rounds",
		"unsupported key type",
		"unsupported curve",
		"not supported",
		"cannot decode encrypted private keys",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}

func writeAskpassResponse(conn net.Conn, resp askpassResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(askpassWriteTimeout))
	_, _ = conn.Write(data)
	_ = conn.SetWriteDeadline(time.Time{})
	clear(data)
}

func readLimitedLine(br *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(out)+len(frag) > limit {
			return nil, errors.New("askpass IPC line exceeds maximum length")
		}
		out = append(out, frag...)
		if !isPrefix {
			return out, nil
		}
	}
}
