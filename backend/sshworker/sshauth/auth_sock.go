package sshauth

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	loginShellProbeTimeout = 2 * time.Second
	windowsOpenSSHAgent    = `\\.\pipe\openssh-ssh-agent`
)

// UpstreamAgentResult describes the resolved upstream SSH agent socket and its
// discovery source for both ssh invocation and Desktop diagnostics.
type UpstreamAgentResult struct {
	SocketPath   string
	Source       desktopv1.SshAgentSource
	Detail       string
	ExplicitNone bool
}

type loginShellProbeCall struct {
	done              chan struct{}
	sock              string
	ok                bool
	gen               uint64
	waiters           int
	canceledByWaiters bool
	cancelProbe       context.CancelFunc
}

// UpstreamAgentResolver discovers the user's upstream SSH agent socket across
// ssh_config IdentityAgent, the user's interactive login shell, process
// SSH_AUTH_SOCK, and the Windows OpenSSH agent pipe default.
type UpstreamAgentResolver struct {
	mu          sync.Mutex
	shellProbed bool
	shellSock   string
	cacheGen    uint64
	inFlight    *loginShellProbeCall

	// Injectable test seams (defaulting to real OS probes).
	probeLoginShell func(ctx context.Context) (string, bool)
	getenv          func(string) string
	userHomeDir     func() (string, error)
	goos            string
	pipeExists      func(path string) bool
}

// NewUpstreamAgentResolver constructs an UpstreamAgentResolver using real host
// discovery mechanisms.
func NewUpstreamAgentResolver() *UpstreamAgentResolver {
	return &UpstreamAgentResolver{
		probeLoginShell: defaultProbeLoginShellAuthSock,
		getenv:          os.Getenv,
		userHomeDir:     os.UserHomeDir,
		goos:            runtime.GOOS,
		pipeExists:      defaultAgentPipeExists,
	}
}

// InvalidateCache clears the cached lazy login-shell SSH_AUTH_SOCK probe so the
// next Resolve or DiscoverDiagnostics re-probes the user's shell. Any probe
// already in flight discards its stale result instead of repopulating the cache.
func (r *UpstreamAgentResolver) InvalidateCache() {
	r.mu.Lock()
	r.cacheGen++
	r.shellProbed = false
	r.shellSock = ""
	r.inFlight = nil
	r.mu.Unlock()
}

// DiscoverDiagnostics returns the current default upstream agent resolution
// (without a per-host ssh_config IdentityAgent override), optionally forcing a
// fresh login-shell probe when refresh is true.
func (r *UpstreamAgentResolver) DiscoverDiagnostics(ctx context.Context, refresh bool) UpstreamAgentResult {
	if refresh {
		r.InvalidateCache()
	}
	return r.Resolve(ctx, "")
}

// Resolve finds the upstream SSH agent socket following the 4-tier priority
// order:
//  1. ssh -G `identityagent`:
//     - treats `none` as an explicit disable
//     - falls through to tiers 2-4 when set to literal `SSH_AUTH_SOCK`
//     - expands `~/` and environment variables
//  2. Lazy cached 2s-capped login-shell `SSH_AUTH_SOCK` probe
//  3. Process `SSH_AUTH_SOCK`
//  4. Windows default `\\.\pipe\openssh-ssh-agent`
func (r *UpstreamAgentResolver) Resolve(ctx context.Context, identityAgentFromSSHConfig string) UpstreamAgentResult {
	if ctx == nil {
		ctx = context.Background()
	}
	getenv := r.getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	homeFn := r.userHomeDir
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	goos := r.goos
	if goos == "" {
		goos = runtime.GOOS
	}

	// Tier 1: ssh -G identityagent.
	raw := strings.TrimSpace(identityAgentFromSSHConfig)
	if raw != "" {
		if strings.EqualFold(raw, "none") {
			return UpstreamAgentResult{
				Source:       desktopv1.SshAgentSource_SSH_AGENT_SOURCE_NONE,
				Detail:       "IdentityAgent none",
				ExplicitNone: true,
			}
		}
		if raw != "SSH_AUTH_SOCK" && raw != "$SSH_AUTH_SOCK" && raw != "${SSH_AUTH_SOCK}" {
			homeDir, _ := homeFn()
			expanded := ExpandAgentPath(raw, getenv, homeDir)
			if expanded != "" {
				return UpstreamAgentResult{
					SocketPath: expanded,
					Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_SSH_CONFIG,
					Detail:     expanded,
				}
			}
		}
	}

	// Tier 2: Lazy-on-first-SSH cached login-shell SSH_AUTH_SOCK probe.
	if sock := r.resolveLoginShellAuthSock(ctx); sock != "" {
		return UpstreamAgentResult{
			SocketPath: sock,
			Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_LOGIN_SHELL,
			Detail:     sock,
		}
	}

	// Tier 3: Process SSH_AUTH_SOCK.
	if sock := strings.TrimSpace(getenv("SSH_AUTH_SOCK")); sock != "" {
		return UpstreamAgentResult{
			SocketPath: sock,
			Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_PROCESS_ENV,
			Detail:     sock,
		}
	}

	// Tier 4: OS default (Windows OpenSSH agent named pipe).
	if goos == "windows" {
		existsFn := r.pipeExists
		if existsFn == nil {
			existsFn = defaultAgentPipeExists
		}
		if existsFn(windowsOpenSSHAgent) {
			return UpstreamAgentResult{
				SocketPath: windowsOpenSSHAgent,
				Source:     desktopv1.SshAgentSource_SSH_AGENT_SOURCE_OS_DEFAULT,
				Detail:     windowsOpenSSHAgent,
			}
		}
	}

	return UpstreamAgentResult{
		Source: desktopv1.SshAgentSource_SSH_AGENT_SOURCE_NONE,
		Detail: "No SSH agent found",
	}
}

func (r *UpstreamAgentResolver) resolveLoginShellAuthSock(ctx context.Context) string {
	if ctx.Err() != nil {
		return ""
	}

	r.mu.Lock()
	if r.shellProbed {
		sock := r.shellSock
		r.mu.Unlock()
		return sock
	}

	call := r.inFlight
	if call != nil {
		call.waiters++
		r.mu.Unlock()
	} else {
		probeFn := r.probeLoginShell
		if probeFn == nil {
			probeFn = defaultProbeLoginShellAuthSock
		}
		probeCtx, cancelProbe := context.WithTimeout(context.WithoutCancel(ctx), loginShellProbeTimeout)
		call = &loginShellProbeCall{
			done:        make(chan struct{}),
			gen:         r.cacheGen,
			waiters:     1,
			cancelProbe: cancelProbe,
		}
		r.inFlight = call
		r.mu.Unlock()

		go func() {
			defer cancelProbe()
			sock, ok := probeFn(probeCtx)
			sock = strings.TrimSpace(sock)

			r.mu.Lock()
			if r.inFlight == call {
				r.inFlight = nil
			}
			// Populate the cache only if no caller invalidated the cache while
			// the probe ran and at least one waiter remained active.
			if !call.canceledByWaiters && r.cacheGen == call.gen {
				r.shellProbed = true
				if ok {
					r.shellSock = sock
				} else {
					r.shellSock = ""
				}
			}
			call.sock = sock
			call.ok = ok
			close(call.done)
			r.mu.Unlock()
		}()
	}

	select {
	case <-call.done:
		if !call.ok {
			return ""
		}
		return call.sock
	case <-ctx.Done():
		r.mu.Lock()
		call.waiters--
		var cancelFn context.CancelFunc
		select {
		case <-call.done:
		default:
			if call.waiters == 0 {
				call.canceledByWaiters = true
				if r.inFlight == call {
					r.inFlight = nil
				}
				cancelFn = call.cancelProbe
			}
		}
		r.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		return ""
	}
}

// ExpandAgentPath expands $VAR / ${VAR} references and a leading ~/ in an
// OpenSSH IdentityAgent path before dialing.
func ExpandAgentPath(raw string, getenv func(string) string, homeDir string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	expanded := os.Expand(trimmed, getenv)
	return pathutil.ExpandHome(expanded, homeDir)
}

func defaultProbeLoginShellAuthSock(ctx context.Context) (string, bool) {
	snap, ok := shellenv.Probe(ctx, shellenv.Options{
		LoginShell: true,
		Variables:  []string{"SSH_AUTH_SOCK"},
	})
	if !ok {
		return "", false
	}
	val := strings.TrimSpace(snap.Values["SSH_AUTH_SOCK"])
	if val == "" {
		return "", false
	}
	return val, true
}
