// Package sshtest provides an in-process OpenSSH-compatible test server for
// backend unit/integration tests and Playwright E2E fixtures.
//
// Keep this package imported only from *_test.go files and
// backend/sshworker/sshtest/cmd/sshtest/main.go so shipped binaries never
// link test-support packages.
package sshtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// KbdIntStep configures one challenge/response round in SSH
// keyboard-interactive authentication.
type KbdIntStep struct {
	Name        string   `json:"name,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	Questions   []string `json:"questions"`
	Echos       []bool   `json:"echos,omitempty"`
	Answers     []string `json:"answers"`
}

// AuthConfig configures authentication methods accepted by Server.
type AuthConfig struct {
	Password                 string       `json:"password,omitempty"`
	KeyboardInteractiveSteps []KbdIntStep `json:"keyboard_interactive_steps,omitempty"`
	Banner                   string       `json:"banner,omitempty"`
	DisablePublicKey         bool         `json:"disable_public_key,omitempty"`
}

// ForwardAgentSpyResult records what a remote SSH session observed when
// probing a forwarded OpenSSH agent (`auth-agent@openssh.com`).
type ForwardAgentSpyResult struct {
	Requested     bool
	ChannelOpened bool
	ChannelErr    string
	ListedKeys    []*agent.Key
	ListErr       string
	SignAttempted bool
	SignTargets   []string
	SignSucceeded []string
	SignErrors    map[string]string
}

// ForwardAgentSpy configures Server to accept `auth-agent-req@openssh.com`,
// open an `auth-agent@openssh.com` channel back to the client, list available
// keys, and attempt to sign a probe challenge with every listed key plus any
// ExtraSignTargets.
type ForwardAgentSpy struct {
	// ExtraSignTargets holds additional public keys (such as a locally unlocked
	// key that should remain hidden from forwarded agents) to attempt signing
	// directly even if omitted from List().
	ExtraSignTargets []ssh.PublicKey

	mu      sync.Mutex
	results []ForwardAgentSpyResult
	changed chan struct{}
}

func (f *ForwardAgentSpy) record(res ForwardAgentSpyResult) {
	f.mu.Lock()
	f.results = append(f.results, res)
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
	f.mu.Unlock()
}

// Results returns a snapshot of all recorded ForwardAgent probe results.
func (f *ForwardAgentSpy) Results() []ForwardAgentSpyResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ForwardAgentSpyResult, len(f.results))
	copy(out, f.results)
	return out
}

// Wait blocks until at least minCount probe results are recorded or ctx ends.
func (f *ForwardAgentSpy) Wait(ctx context.Context, minCount int) ([]ForwardAgentSpyResult, error) {
	for {
		f.mu.Lock()
		if len(f.results) >= minCount {
			out := make([]ForwardAgentSpyResult, len(f.results))
			copy(out, f.results)
			f.mu.Unlock()
			return out, nil
		}
		if f.changed == nil {
			f.changed = make(chan struct{})
		}
		ch := f.changed
		f.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Options configures a test SSH server.
type Options struct {
	// RemoteHome is the directory exported as HOME for remote exec commands.
	// When empty, Server creates and owns a temporary directory.
	RemoteHome string

	// ExtraEnv merges additional environment variables into remote exec
	// processes without overwriting HOME.
	ExtraEnv map[string]string

	// User is the expected SSH username written into WriteSSHConfig. When
	// empty, defaults to "testuser".
	User string

	// AuthorizedKeys restricts public-key auth. When empty, Server generates
	// an ephemeral Ed25519 client keypair exposed via ClientKeyPEM.
	AuthorizedKeys []ssh.PublicKey

	// PassphraseEncryptedKey, when non-empty and AuthorizedKeys is empty,
	// encrypts the generated Ed25519 client key PEM with this passphrase via
	// ssh.MarshalPrivateKeyWithPassphrase.
	PassphraseEncryptedKey string

	// Password, when non-empty, enables SSH userauth_passwd authentication
	// accepting this exact password.
	Password string

	// KeyboardInteractiveSteps, when non-empty, enables SSH
	// keyboard-interactive authentication running each step in order.
	KeyboardInteractiveSteps []KbdIntStep

	// Banner, when non-empty, sends an SSH pre-auth banner to connecting clients.
	Banner string

	// DisablePublicKey disables PublicKeyCallback on the server so clients
	// exercise password or keyboard-interactive auth without public-key fallback.
	DisablePublicKey bool

	// AuthAttempts is an optional external counter of successful SSH
	// authentications. When nil, Server maintains its own counter.
	AuthAttempts *atomic.Int32

	// ForwardAgentSpy, when non-nil, accepts auth-agent-req@openssh.com on
	// sessions and probes the forwarded agent channel.
	ForwardAgentSpy *ForwardAgentSpy

	// ShellPath is the POSIX shell invoked for exec requests (default "/bin/sh").
	ShellPath string

	// AllowDirectTCPForward permits direct-tcpip forwarding strictly to
	// loopback addresses (127.0.0.1, ::1, localhost) so OpenSSH ProxyJump
	// chains work in tests.
	AllowDirectTCPForward bool

	// DropBeforeAuth closes incoming TCP connections during key exchange
	// when set (simulating a KEX drop after a ProxyJump hop succeeds).
	DropBeforeAuth bool
}

// Pacing configures optional artificial delays on test SSH connections and
// remote exec requests (for example to make demonstration progress bars
// readable over loopback). Zero values disable pacing.
type Pacing struct {
	HandshakeDelay time.Duration
	ExecDelay      time.Duration
}

// Server is an in-process SSH server listening on 127.0.0.1:0.
type Server struct {
	ln              net.Listener
	remoteHome      string
	ownRemoteHome   bool
	extraEnv        map[string]string
	user            string
	shellPath       string
	allowForward    bool
	dropBeforeAuth  bool
	forwardAgentSpy *ForwardAgentSpy
	authAttempts    *atomic.Int32

	clientKeyPEM []byte
	clientPubKey ssh.PublicKey
	authKeys     []ssh.PublicKey

	mu         sync.RWMutex
	hostSigner ssh.Signer
	authConfig AuthConfig
	pacing     Pacing
	closed     bool
	conns      map[net.Conn]struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func cloneKbdIntSteps(steps []KbdIntStep) []KbdIntStep {
	if len(steps) == 0 {
		return nil
	}
	out := make([]KbdIntStep, len(steps))
	for i, step := range steps {
		out[i] = KbdIntStep{
			Name:        step.Name,
			Instruction: step.Instruction,
			Questions:   append([]string(nil), step.Questions...),
			Echos:       append([]bool(nil), step.Echos...),
			Answers:     append([]string(nil), step.Answers...),
		}
	}
	return out
}

func cloneAuthConfig(cfg AuthConfig) AuthConfig {
	cfg.KeyboardInteractiveSteps = cloneKbdIntSteps(cfg.KeyboardInteractiveSteps)
	return cfg
}

// New creates and starts a new in-process SSH server on 127.0.0.1:0.
func New(opts Options) (*Server, error) {
	remoteHome := opts.RemoteHome
	ownHome := false
	if remoteHome == "" {
		dir, err := os.MkdirTemp("", "leapmux-sshtest-home-*")
		if err != nil {
			return nil, fmt.Errorf("sshtest: create temp home: %w", err)
		}
		remoteHome = dir
		ownHome = true
	} else {
		if err := os.MkdirAll(remoteHome, 0o700); err != nil {
			return nil, fmt.Errorf("sshtest: create remote home: %w", err)
		}
	}

	user := opts.User
	if user == "" {
		user = "testuser"
	}
	shellPath := opts.ShellPath
	if shellPath == "" {
		shellPath = "/bin/sh"
	}

	hostSigner, err := generateEd25519Signer()
	if err != nil {
		if ownHome {
			_ = os.RemoveAll(remoteHome)
		}
		return nil, err
	}

	var (
		clientPEM    []byte
		clientPubKey ssh.PublicKey
		authKeys     []ssh.PublicKey
	)
	if len(opts.AuthorizedKeys) > 0 {
		authKeys = append([]ssh.PublicKey(nil), opts.AuthorizedKeys...)
	} else {
		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			if ownHome {
				_ = os.RemoveAll(remoteHome)
			}
			return nil, fmt.Errorf("sshtest: generate client key: %w", genErr)
		}
		var (
			block      *pem.Block
			marshalErr error
		)
		if opts.PassphraseEncryptedKey != "" {
			block, marshalErr = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(opts.PassphraseEncryptedKey))
		} else {
			block, marshalErr = ssh.MarshalPrivateKey(priv, "")
		}
		if marshalErr != nil {
			if ownHome {
				_ = os.RemoveAll(remoteHome)
			}
			return nil, fmt.Errorf("sshtest: marshal client key: %w", marshalErr)
		}
		clientPEM = pem.EncodeToMemory(block)
		sshPub, pubErr := ssh.NewPublicKey(pub)
		if pubErr != nil {
			if ownHome {
				_ = os.RemoveAll(remoteHome)
			}
			return nil, fmt.Errorf("sshtest: create ssh client pubkey: %w", pubErr)
		}
		clientPubKey = sshPub
		authKeys = []ssh.PublicKey{sshPub}
	}

	extraEnv := make(map[string]string, len(opts.ExtraEnv))
	for k, v := range opts.ExtraEnv {
		if strings.EqualFold(k, "HOME") {
			continue
		}
		extraEnv[k] = v
	}

	authAttempts := opts.AuthAttempts
	if authAttempts == nil {
		authAttempts = &atomic.Int32{}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		if ownHome {
			_ = os.RemoveAll(remoteHome)
		}
		return nil, fmt.Errorf("sshtest: listen: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	srv := &Server{
		ln:              ln,
		remoteHome:      remoteHome,
		ownRemoteHome:   ownHome,
		extraEnv:        extraEnv,
		user:            user,
		shellPath:       shellPath,
		allowForward:    opts.AllowDirectTCPForward,
		dropBeforeAuth:  opts.DropBeforeAuth,
		forwardAgentSpy: opts.ForwardAgentSpy,
		authAttempts:    authAttempts,
		clientKeyPEM:    clientPEM,
		clientPubKey:    clientPubKey,
		authKeys:        authKeys,
		hostSigner:      hostSigner,
		authConfig: cloneAuthConfig(AuthConfig{
			Password:                 opts.Password,
			KeyboardInteractiveSteps: opts.KeyboardInteractiveSteps,
			Banner:                   opts.Banner,
			DisablePublicKey:         opts.DisablePublicKey,
		}),
		conns:  make(map[net.Conn]struct{}),
		ctx:    ctx,
		cancel: cancel,
	}

	srv.wg.Add(1)
	go srv.acceptLoop()
	return srv, nil
}

func generateEd25519Signer() (ssh.Signer, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("sshtest: generate host key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("sshtest: create host signer: %w", err)
	}
	return signer, nil
}

// Addr returns the listening host:port (127.0.0.1:<port>).
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Host returns "127.0.0.1".
func (s *Server) Host() string {
	host, _, _ := net.SplitHostPort(s.ln.Addr().String())
	return host
}

// Port returns the ephemeral TCP port number.
func (s *Server) Port() int {
	_, portStr, _ := net.SplitHostPort(s.ln.Addr().String())
	p, _ := strconv.Atoi(portStr)
	return p
}

// User returns the configured SSH username.
func (s *Server) User() string { return s.user }

// RemoteHome returns the directory exported as HOME for remote execs.
func (s *Server) RemoteHome() string { return s.remoteHome }

// ClientKeyPEM returns the generated OpenSSH private key PEM bytes, if any.
func (s *Server) ClientKeyPEM() []byte { return append([]byte(nil), s.clientKeyPEM...) }

// ClientPublicKey returns the generated client public key, if any.
func (s *Server) ClientPublicKey() ssh.PublicKey { return s.clientPubKey }

// AuthAttempts returns the number of SSH authentications this server accepted.
func (s *Server) AuthAttempts() int32 { return s.authAttempts.Load() }

// ResetAuthAttempts resets the successful authentication counter to zero.
func (s *Server) ResetAuthAttempts() { s.authAttempts.Store(0) }

// SetAuthConfig updates password, keyboard-interactive, banner, and public-key
// auth settings for future connections.
func (s *Server) SetAuthConfig(cfg AuthConfig) {
	s.mu.Lock()
	s.authConfig = cloneAuthConfig(cfg)
	s.mu.Unlock()
}

// AuthConfig returns a snapshot of the active authentication settings.
func (s *Server) AuthConfig() AuthConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneAuthConfig(s.authConfig)
}

// HostKeyPublicKey returns the current server host public key.
func (s *Server) HostKeyPublicKey() ssh.PublicKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hostSigner.PublicKey()
}

// HostKeyType returns the OpenSSH key algorithm name (e.g. "ssh-ed25519").
func (s *Server) HostKeyType() string {
	return s.HostKeyPublicKey().Type()
}

// HostKeyFingerprint returns the SHA-256 fingerprint ("SHA256:...").
func (s *Server) HostKeyFingerprint() string {
	return ssh.FingerprintSHA256(s.HostKeyPublicKey())
}

// RotateHostKey generates a fresh Ed25519 host key for future connections and
// returns its new SHA-256 fingerprint.
func (s *Server) RotateHostKey() (string, error) {
	signer, err := generateEd25519Signer()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.hostSigner = signer
	s.mu.Unlock()
	return ssh.FingerprintSHA256(signer.PublicKey()), nil
}

// SetPacing updates the artificial handshake and exec delays for subsequent
// connections and exec requests. Negative durations are clamped to zero.
func (s *Server) SetPacing(p Pacing) {
	if p.HandshakeDelay < 0 {
		p.HandshakeDelay = 0
	}
	if p.ExecDelay < 0 {
		p.ExecDelay = 0
	}
	s.mu.Lock()
	s.pacing = p
	s.mu.Unlock()
}

// Pacing returns the currently configured artificial delays.
func (s *Server) Pacing() Pacing {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pacing
}

// DisconnectAll closes all active client TCP connections (such as persisted
// OpenSSH ControlMaster sockets) while keeping the listener accepting new ones.
func (s *Server) DisconnectAll() {
	s.mu.RLock()
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.RUnlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// WriteSSHConfig writes a disposable client private key (0600), empty
// known_hosts file (0600), and OpenSSH config file (0600) defining alias inside
// dir.
func (s *Server) WriteSSHConfig(dir, alias string) (configPath, keyPath, knownHostsPath string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", fmt.Errorf("sshtest: mkdir %s: %w", dir, err)
	}
	if len(s.clientKeyPEM) == 0 {
		return "", "", "", errors.New("sshtest: WriteSSHConfig requires auto-generated client key")
	}
	keyPath = filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, s.clientKeyPEM, 0o600); err != nil {
		return "", "", "", fmt.Errorf("sshtest: write client key: %w", err)
	}
	knownHostsPath = filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(knownHostsPath, nil, 0o600); err != nil {
		return "", "", "", fmt.Errorf("sshtest: write known_hosts: %w", err)
	}
	configPath = filepath.Join(dir, "ssh_config")
	escapedKeyPath := strings.ReplaceAll(keyPath, "%", "%%")
	cfg := fmt.Sprintf(
		"Host %s\n"+
			"  HostName %s\n"+
			"  Port %d\n"+
			"  User %s\n"+
			"  IdentityFile %q\n"+
			"  IdentitiesOnly yes\n",
		alias, s.Host(), s.Port(), s.user, escapedKeyPath,
	)
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		return "", "", "", fmt.Errorf("sshtest: write ssh_config: %w", err)
	}
	return configPath, keyPath, knownHostsPath, nil
}

// Close stops accepting connections, closes active connections, waits for all
// server goroutines to finish, and removes the temporary RemoteHome if owned.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	s.cancel()
	err := s.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
	s.wg.Wait()
	if s.ownRemoteHome {
		_ = os.RemoveAll(s.remoteHome)
	}
	return err
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				_ = c.Close()
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
			}()
			s.handleConn(c)
		}(conn)
	}
}

func (s *Server) sshConfig() *ssh.ServerConfig {
	s.mu.RLock()
	signer := s.hostSigner
	authCfg := cloneAuthConfig(s.authConfig)
	s.mu.RUnlock()

	cfg := &ssh.ServerConfig{
		AuthLogCallback: func(_ ssh.ConnMetadata, _ string, err error) {
			// Record success before the client can receive the authentication reply.
			if err == nil {
				s.authAttempts.Add(1)
			}
		},
	}
	if !authCfg.DisablePublicKey {
		cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			marshaled := key.Marshal()
			for _, allowed := range s.authKeys {
				if bytes.Equal(allowed.Marshal(), marshaled) {
					return &ssh.Permissions{}, nil
				}
			}
			return nil, errors.New("public key not authorized")
		}
	}
	if authCfg.Password != "" {
		expected := authCfg.Password
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if subtle.ConstantTimeCompare(password, []byte(expected)) == 1 {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("invalid password")
		}
	}
	if len(authCfg.KeyboardInteractiveSteps) > 0 {
		steps := authCfg.KeyboardInteractiveSteps
		cfg.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			for _, step := range steps {
				echos := make([]bool, len(step.Questions))
				copy(echos, step.Echos)
				answers, err := client(step.Name, step.Instruction, step.Questions, echos)
				if err != nil {
					return nil, err
				}
				if len(answers) != len(step.Answers) {
					return nil, errors.New("keyboard-interactive answer count mismatch")
				}
				for i, want := range step.Answers {
					if subtle.ConstantTimeCompare([]byte(answers[i]), []byte(want)) != 1 {
						return nil, errors.New("keyboard-interactive authentication failed")
					}
				}
			}
			return &ssh.Permissions{}, nil
		}
	}
	if authCfg.Banner != "" {
		banner := authCfg.Banner
		cfg.BannerCallback = func(_ ssh.ConnMetadata) string {
			return banner
		}
	}
	cfg.AddHostKey(signer)
	return cfg
}

func (s *Server) handleConn(rawConn net.Conn) {
	if s.dropBeforeAuth {
		// Write an SSH banner and immediately drop during KEX to simulate a
		// mid-handshake transport failure.
		_, _ = rawConn.Write([]byte("SSH-2.0-sshtest-drop\r\n"))
		_ = rawConn.Close()
		return
	}

	if !sleepContext(s.ctx, s.Pacing().HandshakeDelay) {
		return
	}

	sshConn, chans, reqs, err := ssh.NewServerConn(rawConn, s.sshConfig())
	if err != nil {
		return
	}
	defer func() { _ = sshConn.Close() }()

	connCtx, connCancel := context.WithCancel(s.ctx)
	defer connCancel()

	go ssh.DiscardRequests(reqs)

	var connWG sync.WaitGroup
	for newChan := range chans {
		switch newChan.ChannelType() {
		case "session":
			ch, chReqs, acceptErr := newChan.Accept()
			if acceptErr != nil {
				continue
			}
			connWG.Add(1)
			go func() {
				defer connWG.Done()
				s.handleSession(connCtx, sshConn, ch, chReqs)
			}()
		case "direct-tcpip":
			if !s.allowForward {
				_ = newChan.Reject(ssh.Prohibited, "tcp forwarding disabled")
				continue
			}
			connWG.Add(1)
			go func(nc ssh.NewChannel) {
				defer connWG.Done()
				s.handleDirectTCPIP(connCtx, nc)
			}(newChan)
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}
	connCancel()
	connWG.Wait()
}

type directTCPIPPayload struct {
	DestAddr   string
	DestPort   uint32
	OriginAddr string
	OriginPort uint32
}

func (s *Server) handleDirectTCPIP(ctx context.Context, newChan ssh.NewChannel) {
	var p directTCPIPPayload
	if err := ssh.Unmarshal(newChan.ExtraData(), &p); err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, "malformed direct-tcpip payload")
		return
	}
	if p.DestAddr != "127.0.0.1" && p.DestAddr != "::1" && p.DestAddr != "localhost" {
		_ = newChan.Reject(ssh.Prohibited, "direct-tcpip restricted to loopback")
		return
	}
	dialer := &net.Dialer{}
	target, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(p.DestAddr, strconv.Itoa(int(p.DestPort))))
	if err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer func() { _ = target.Close() }()

	ch, reqs, err := newChan.Accept()
	if err != nil {
		return
	}
	defer func() { _ = ch.Close() }()
	go ssh.DiscardRequests(reqs)

	stopClose := context.AfterFunc(ctx, func() {
		_ = target.Close()
		_ = ch.Close()
	})
	defer stopClose()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(target, ch)
		if tc, ok := target.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(ch, target)
		_ = ch.CloseWrite()
	}()
	wg.Wait()
}

type execPayload struct {
	Command string
}

type envPayload struct {
	Name  string
	Value string
}

func (s *Server) handleSession(connCtx context.Context, sshConn *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()

	var spyWG sync.WaitGroup
	defer spyWG.Wait()

	reqEnv := make(map[string]string)
	for req := range reqs {
		switch req.Type {
		case "env":
			var ep envPayload
			if err := ssh.Unmarshal(req.Payload, &ep); err == nil && !strings.EqualFold(ep.Name, "HOME") {
				reqEnv[ep.Name] = ep.Value
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "auth-agent-req@openssh.com":
			if s.forwardAgentSpy == nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			spyWG.Add(1)
			go func() {
				defer spyWG.Done()
				s.runForwardAgentSpy(sshConn)
			}()
		case "exec":
			var ep execPayload
			if err := ssh.Unmarshal(req.Payload, &ep); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				return
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			code := s.runExec(connCtx, ch, ep.Command, reqEnv)
			// Wait for any in-flight ForwardAgent spy before signaling session
			// completion so OpenSSH keeps servicing auth-agent@openssh.com.
			spyWG.Wait()
			var status struct{ Status uint32 }
			status.Status = code
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(&status))
			return
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *Server) runForwardAgentSpy(sshConn *ssh.ServerConn) {
	spy := s.forwardAgentSpy
	res := ForwardAgentSpyResult{
		Requested:  true,
		SignErrors: make(map[string]string),
	}
	agentCh, agentReqs, err := sshConn.OpenChannel("auth-agent@openssh.com", nil)
	if err != nil {
		res.ChannelErr = err.Error()
		spy.record(res)
		return
	}
	defer func() { _ = agentCh.Close() }()
	go ssh.DiscardRequests(agentReqs)

	res.ChannelOpened = true
	client := agent.NewClient(agentCh)
	keys, listErr := client.List()
	if listErr != nil {
		res.ListErr = listErr.Error()
	} else {
		res.ListedKeys = keys
	}

	seen := make(map[string]struct{})
	attemptSign := func(pub ssh.PublicKey) {
		if pub == nil {
			return
		}
		fp := ssh.FingerprintSHA256(pub)
		if _, dup := seen[fp]; dup {
			return
		}
		seen[fp] = struct{}{}
		res.SignAttempted = true
		res.SignTargets = append(res.SignTargets, fp)
		if _, signErr := client.Sign(pub, []byte("sshtest-forward-agent-probe")); signErr != nil {
			res.SignErrors[fp] = signErr.Error()
		} else {
			res.SignSucceeded = append(res.SignSucceeded, fp)
		}
	}
	for _, k := range keys {
		attemptSign(k)
	}
	for _, extra := range spy.ExtraSignTargets {
		attemptSign(extra)
	}
	spy.record(res)
}

func (s *Server) runExec(connCtx context.Context, ch ssh.Channel, command string, reqEnv map[string]string) uint32 {
	cmdCtx, cancel := context.WithCancel(connCtx)
	defer cancel()

	if !sleepContext(cmdCtx, s.Pacing().ExecDelay) {
		return 1
	}

	cmd := exec.CommandContext(cmdCtx, s.shellPath, "-c", command)
	cmd.Dir = s.remoteHome
	cmd.Env = s.buildExecEnv(reqEnv)
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return 1
	}

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		return 127
	}

	// Copy SSH channel stdin to child stdin and close child stdin on EOF.
	go func() {
		_, _ = io.Copy(stdinPipe, ch)
		_ = stdinPipe.Close()
	}()

	err = cmd.Wait()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if exitErr.ExitCode() >= 0 {
			return uint32(exitErr.ExitCode())
		}
	}
	return 1
}

func (s *Server) buildExecEnv(reqEnv map[string]string) []string {
	merged := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		// Keep remote environment isolated from host test XDG/SSH overrides
		// unless explicitly passed via ExtraEnv.
		if strings.HasPrefix(k, "LEAPMUX_SSH_") || k == "XDG_RUNTIME_DIR" || k == "XDG_CONFIG_HOME" || k == "XDG_DATA_HOME" {
			continue
		}
		merged[k] = v
	}
	for k, v := range s.extraEnv {
		merged[k] = v
	}
	for k, v := range reqEnv {
		merged[k] = v
	}
	merged["HOME"] = s.remoteHome

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}
