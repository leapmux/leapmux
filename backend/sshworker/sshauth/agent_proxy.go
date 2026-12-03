package sshauth

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/sshworker"
)

const (
	sessionBindExtensionType = "session-bind@openssh.com"
	upstreamAgentDialTimeout = 2 * time.Second
)

var (
	errAgentReadOnly        = errors.New("agent refused operation: proxy does not permit mutations")
	errAgentForwardingBlock = errors.New("agent refused operation: LeapMux-managed keys are isolated from forwarded agent connections")
)

// AgentPlan captures the conditional agent interposition and forwarding choices
// for one ssh attempt.
type AgentPlan struct {
	// IdentityAgentPath is non-empty ONLY when LeapMux holds >= 1 local signer
	// for this attempt and interposes HostAgentProxy. Leaving it empty when
	// zero local signers exist preserves native 1Password / Secretive caller
	// attribution.
	IdentityAgentPath string
	// SSHAuthSockEnv sets SSH_AUTH_SOCK in ssh's environment. When
	// HostAgentProxy is interposed, it points to HostAgentProxy so -J jump
	// sub-ssh processes reach the proxy; otherwise it propagates a discovered
	// login-shell or OS-default upstream socket.
	SSHAuthSockEnv string
	// ForwardAgentValue is the OpenSSH `-o ForwardAgent=...` value: `"no"` when
	// forwarding is disabled or no upstream agent exists, or the escaped
	// upstream socket path (never pointing to HostAgentProxy).
	ForwardAgentValue string
}

// PlanAgentOptions computes conditional agent interposition, SSH_AUTH_SOCK
// propagation, and ForwardAgent isolation for one SSH attempt.
func PlanAgentOptions(localKeyCount int, proxySocketPath string, upstream UpstreamAgentResult, forwardAgent bool) AgentPlan {
	plan := AgentPlan{
		ForwardAgentValue: "no",
	}

	if localKeyCount > 0 && proxySocketPath != "" {
		plan.IdentityAgentPath = proxySocketPath
		plan.SSHAuthSockEnv = proxySocketPath
	} else if !upstream.ExplicitNone && upstream.SocketPath != "" &&
		(upstream.Source == desktopv1.SshAgentSource_SSH_AGENT_SOURCE_LOGIN_SHELL ||
			upstream.Source == desktopv1.SshAgentSource_SSH_AGENT_SOURCE_OS_DEFAULT) {
		plan.SSHAuthSockEnv = upstream.SocketPath
	}

	if forwardAgent && !upstream.ExplicitNone && upstream.SocketPath != "" {
		if escaped, err := sshworker.EscapeOpenSSHOptionPath(upstream.SocketPath); err == nil {
			plan.ForwardAgentValue = escaped
		}
	}

	return plan
}

// HostAgentProxyOptions configures a per-attempt HostAgentProxy.
type HostAgentProxyOptions struct {
	InitialKeys    []*UnlockedKey
	UpstreamSocket string
	// DialUpstream overrides the platform upstream socket/pipe dialer in tests.
	DialUpstream func(ctx context.Context, addr string) (net.Conn, error)
}

// HostAgentProxy serves an in-memory host-scoped SSH agent merging LeapMux's
// locally unlocked signers with an optional upstream system SSH agent. Each
// accepted client connection receives its own isolated session-bind state and
// its own upstream connection so a forwarded connection can never list or sign
// with LeapMux-managed keys and never taints another connection's upstream
// socket.
type HostAgentProxy struct {
	mu             sync.RWMutex
	localOrder     []string
	localByBlob    map[string]*UnlockedKey
	upstreamSocket string
	dialUpstream   func(ctx context.Context, addr string) (net.Conn, error)

	ctx    context.Context
	cancel context.CancelFunc

	connMu      sync.Mutex
	closed      bool
	activeConns map[net.Conn]*connAgent

	listener   net.Listener
	socketPath string
	cleanup    func()

	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup
}

// NewHostAgentProxy opens a private local agent listener (0600 Unix domain
// socket with same-UID check or SDDL-protected Windows named pipe) and starts
// serving agent connections.
func NewHostAgentProxy(opts HostAgentProxyOptions) (*HostAgentProxy, error) {
	ln, socketPath, cleanup, err := listenAgentProxyEndpoint()
	if err != nil {
		return nil, err
	}
	dialFn := opts.DialUpstream
	if dialFn == nil {
		dialFn = dialUpstreamAgent
	}

	ctx, cancel := context.WithCancel(context.Background())
	p := &HostAgentProxy{
		localByBlob:    make(map[string]*UnlockedKey),
		upstreamSocket: opts.UpstreamSocket,
		dialUpstream:   dialFn,
		ctx:            ctx,
		cancel:         cancel,
		activeConns:    make(map[net.Conn]*connAgent),
		listener:       ln,
		socketPath:     socketPath,
		cleanup:        cleanup,
	}
	for _, k := range opts.InitialKeys {
		p.AddKey(k)
	}

	p.wg.Add(1)
	go p.acceptLoop()
	return p, nil
}

// SocketPath returns the platform socket or named-pipe path suitable for
// OpenSSH `-o IdentityAgent=<path>` and `SSH_AUTH_SOCK=<path>`.
func (p *HostAgentProxy) SocketPath() string {
	return p.socketPath
}

// AddKey adds or replaces a locally unlocked signer inside this proxy.
func (p *HostAgentProxy) AddKey(key *UnlockedKey) {
	if key == nil || key.PublicKey == nil || key.Keyring == nil {
		return
	}
	blobKey := string(key.PublicKey.Marshal())
	cp := *key

	p.mu.Lock()
	if p.localByBlob == nil {
		p.mu.Unlock()
		return
	}
	if _, exists := p.localByBlob[blobKey]; !exists {
		p.localOrder = append(p.localOrder, blobKey)
	}
	p.localByBlob[blobKey] = &cp
	p.mu.Unlock()
}

// Close stops accepting new client connections, closes all active client and
// upstream connections, waits for handlers to exit, clears local key state, and
// removes the temporary Unix socket file.
func (p *HostAgentProxy) Close() error {
	p.closeOnce.Do(func() {
		p.cancel()
		p.closeErr = p.listener.Close()

		p.connMu.Lock()
		p.closed = true
		conns := p.activeConns
		p.activeConns = nil
		p.connMu.Unlock()

		for c, ca := range conns {
			ca.close()
			_ = c.Close()
		}

		p.wg.Wait()

		p.mu.Lock()
		p.localByBlob = nil
		p.localOrder = nil
		p.mu.Unlock()

		if p.cleanup != nil {
			p.cleanup()
		}
	})
	return p.closeErr
}

func (p *HostAgentProxy) acceptLoop() {
	defer p.wg.Done()
	for {
		conn, err := p.listener.Accept()
		if err != nil {
			return
		}
		ca := &connAgent{proxy: p}
		p.connMu.Lock()
		if p.closed {
			p.connMu.Unlock()
			_ = conn.Close()
			return
		}
		p.activeConns[conn] = ca
		p.wg.Add(1)
		p.connMu.Unlock()

		go func(c net.Conn, a *connAgent) {
			defer p.wg.Done()
			defer func() {
				p.connMu.Lock()
				delete(p.activeConns, c)
				p.connMu.Unlock()
				a.close()
				_ = c.Close()
			}()
			_ = agent.ServeAgent(a, c)
		}(conn, ca)
	}
}

func (p *HostAgentProxy) lookupLocalKey(pub ssh.PublicKey) (*UnlockedKey, bool) {
	if pub == nil {
		return nil, false
	}
	blob := pub.Marshal()
	p.mu.RLock()
	uk, ok := p.localByBlob[string(blob)]
	p.mu.RUnlock()
	return uk, ok
}

func (p *HostAgentProxy) snapshotLocalKeys() ([]*UnlockedKey, map[string]struct{}) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	keys := make([]*UnlockedKey, 0, len(p.localOrder))
	blobs := make(map[string]struct{}, len(p.localByBlob))
	for _, blobKey := range p.localOrder {
		if uk, ok := p.localByBlob[blobKey]; ok {
			keys = append(keys, uk)
			blobs[blobKey] = struct{}{}
		}
	}
	return keys, blobs
}

// sessionBindPayload matches OpenSSH PROTOCOL.agent section 4.7 for
// `session-bind@openssh.com`.
type sessionBindPayload struct {
	HostKey      []byte
	SessionID    []byte
	Signature    []byte
	IsForwarding bool
}

// connAgent is a per-connection ExtendedAgent wrapper owning its own
// isForwarding bit and its own freshly dialed upstream agent socket.
type connAgent struct {
	proxy *HostAgentProxy

	mu             sync.Mutex
	closed         bool
	isForwarding   bool
	upstreamConn   net.Conn
	upstream       agent.ExtendedAgent
	upstreamFailed bool
	dialing        chan struct{}
}

func (c *connAgent) close() {
	c.mu.Lock()
	c.closed = true
	uc := c.upstreamConn
	c.upstreamConn = nil
	c.upstream = nil
	c.mu.Unlock()
	if uc != nil {
		_ = uc.Close()
	}
}

func (c *connAgent) ensureUpstream() agent.ExtendedAgent {
	if c.proxy.upstreamSocket == "" {
		return nil
	}
	for {
		c.mu.Lock()
		if c.closed || c.upstreamFailed {
			c.mu.Unlock()
			return nil
		}
		if c.upstream != nil {
			up := c.upstream
			c.mu.Unlock()
			return up
		}
		if c.dialing != nil {
			waitCh := c.dialing
			c.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-c.proxy.ctx.Done():
				return nil
			}
		}
		waitCh := make(chan struct{})
		c.dialing = waitCh
		c.mu.Unlock()

		dialCtx, cancel := context.WithTimeout(c.proxy.ctx, upstreamAgentDialTimeout)
		conn, err := c.proxy.dialUpstream(dialCtx, c.proxy.upstreamSocket)
		cancel()

		c.mu.Lock()
		c.dialing = nil
		close(waitCh)
		if err != nil {
			c.upstreamFailed = true
			c.mu.Unlock()
			return nil
		}
		if c.closed {
			c.mu.Unlock()
			_ = conn.Close()
			return nil
		}
		c.upstreamConn = conn
		c.upstream = agent.NewClient(conn)
		up := c.upstream
		c.mu.Unlock()
		return up
	}
}

func (c *connAgent) List() ([]*agent.Key, error) {
	c.mu.Lock()
	forwarding := c.isForwarding
	c.mu.Unlock()
	up := c.ensureUpstream()

	localKeys, localBlobs := c.proxy.snapshotLocalKeys()
	var out []*agent.Key
	seen := make(map[string]struct{}, len(localKeys))

	if !forwarding {
		for _, uk := range localKeys {
			blob := uk.PublicKey.Marshal()
			blobKey := string(blob)
			if _, dup := seen[blobKey]; dup {
				continue
			}
			seen[blobKey] = struct{}{}
			out = append(out, &agent.Key{
				Format:  uk.PublicKey.Type(),
				Blob:    blob,
				Comment: uk.KeyPath,
			})
		}
	}

	if up != nil {
		upKeys, err := up.List()
		if err == nil {
			for _, k := range upKeys {
				blobKey := string(k.Blob)
				if forwarding {
					if _, managed := localBlobs[blobKey]; managed {
						continue
					}
				}
				if _, dup := seen[blobKey]; dup {
					continue
				}
				seen[blobKey] = struct{}{}
				out = append(out, k)
			}
		} else if !errors.Is(err, io.EOF) && len(out) == 0 && forwarding {
			return nil, err
		}
	}

	return out, nil
}

func (c *connAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return c.SignWithFlags(key, data, 0)
}

func (c *connAgent) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	if uk, isLocal := c.proxy.lookupLocalKey(key); isLocal {
		c.mu.Lock()
		forwarding := c.isForwarding
		c.mu.Unlock()
		if forwarding {
			return nil, errAgentForwardingBlock
		}
		return uk.Keyring.SignWithFlags(key, data, flags)
	}

	up := c.ensureUpstream()
	if up == nil {
		return nil, errors.New("agent refused operation: key not found")
	}
	return up.SignWithFlags(key, data, flags)
}

func (c *connAgent) Extension(extensionType string, contents []byte) ([]byte, error) {
	if extensionType == sessionBindExtensionType {
		var msg sessionBindPayload
		if err := ssh.Unmarshal(contents, &msg); err != nil {
			// Fail closed: treat malformed session-bind as forwarded.
			c.mu.Lock()
			c.isForwarding = true
			c.mu.Unlock()
			return nil, err
		}
		if msg.IsForwarding {
			c.mu.Lock()
			c.isForwarding = true
			c.mu.Unlock()
		}
		up := c.ensureUpstream()
		if up != nil {
			reply, err := up.Extension(extensionType, contents)
			if err != nil && !errors.Is(err, agent.ErrExtensionUnsupported) {
				return nil, err
			}
			return reply, nil
		}
		return nil, nil
	}

	up := c.ensureUpstream()
	if up == nil {
		return nil, agent.ErrExtensionUnsupported
	}
	return up.Extension(extensionType, contents)
}

func (c *connAgent) Add(agent.AddedKey) error {
	return errAgentReadOnly
}

func (c *connAgent) Remove(ssh.PublicKey) error {
	return errAgentReadOnly
}

func (c *connAgent) RemoveAll() error {
	return errAgentReadOnly
}

func (c *connAgent) Lock([]byte) error {
	return errAgentReadOnly
}

func (c *connAgent) Unlock([]byte) error {
	return errAgentReadOnly
}

func (c *connAgent) Signers() ([]ssh.Signer, error) {
	return nil, errors.New("Signers is not supported on HostAgentProxy")
}
