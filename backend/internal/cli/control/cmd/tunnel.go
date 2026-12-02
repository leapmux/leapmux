package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/coder/quartz"
	"github.com/spf13/cobra"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/tunnel"
)

func newTunnelCommand() *cobra.Command {
	return withSshPolicy(cli.SetAliases(cli.Group("tunnel", "Forward TCP ports or connect stdio to a host on a worker over E2EE",
		cli.NewLeaf(cli.Leaf{
			Use:              "forward <spec>",
			Aliases:          []string{"fwd"},
			Short:            "Listen on a local TCP port and forward connections to a target through a worker",
			QuietUnsupported: true,
			Long: `Listen on a local TCP address and forward every accepted connection to
<target-host>:<target-port> on a Worker's network. Outside a LeapMux tab,
each connection reaches that Worker through a Noise_NK end-to-end encrypted
channel.

The spec is [bind-addr:]<local-port>:<target-host>:<target-port>. When
bind-addr is omitted, the listener binds 127.0.0.1. Pass local port 0 to let
the OS pick a free port. Press Ctrl-C to stop forwarding.

Inside a LeapMux tab, the tab's Worker carries the tunnel, the listener
opens on that Worker's machine, and bind-addr must be a loopback IP address.
For a tunnel to another Worker, the tab's Worker opens a dedicated end-to-end
encrypted channel to that Worker. A tunnel to the tab's own Worker, the
default, opens no channel: that Worker dials the target directly. The Workers
section of the UI lists the tunnel.`,
			Args: map[string]string{
				"spec": `Port forward specification: "[bind:]<local-port>:<target-host>:<target-port>" (for example "5432:127.0.0.1:5432", or "0.0.0.0:8080:localhost:3000" outside a LeapMux tab).`,
			},
			Examples: []cli.Example{
				{Comment: "Forward local port 5432 to Postgres on a remote Worker.", Command: "leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box"},
				{Comment: "Outside a LeapMux tab, bind on all interfaces and forward to a dev server.", Command: "leapmux tunnel forward 0.0.0.0:8080:localhost:3000 --worker name:dev-box"},
			},
			Flags: addWorkerFlag,
			Run:   runTunnelForward,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "connect <target>",
			Aliases:          []string{"nc"},
			Short:            "Bridge stdin/stdout to <host>:<port> through a worker (for ssh ProxyCommand)",
			QuietUnsupported: true,
			Long: `Dial <host>:<port> from a Worker, and bridge stdin and stdout directly to
the TCP stream. Useful with "ssh -o ProxyCommand='leapmux tunnel connect %h:%p --worker <name>'".
Outside a LeapMux tab, the stream reaches that Worker through a Noise_NK
end-to-end encrypted channel.

Inside a LeapMux tab, the tab's Worker carries the tunnel, and the Workers
section of the UI lists it. For a tunnel to another Worker, the tab's Worker
opens a dedicated end-to-end encrypted channel to that Worker. A tunnel to the
tab's own Worker, the default, opens no channel: that Worker dials the target
directly.`,
			Args: map[string]string{
				"target": `Target address in "<host>:<port>" form (for example "127.0.0.1:22" or "[::1]:8080").`,
			},
			Examples: []cli.Example{
				{Comment: "Use as an SSH ProxyCommand to reach a remote Worker behind NAT.", Command: `ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" user@127.0.0.1`},
			},
			Flags: addWorkerFlag,
			Run:   runTunnelConnect,
		}),
	), "tun"), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

type tunnelForwardSpec struct {
	BindAddr   string
	LocalPort  uint16
	TargetHost string
	TargetPort uint16
}

// parseTunnelForwardSpec parses "[bind:]<local-port>:<target-host>:<target-port>".
// IPv6 literals are supported in bracket form, e.g. "[::1]:8080:[::1]:3000".
func parseTunnelForwardSpec(raw string) (tunnelForwardSpec, error) {
	parts, err := splitHostPortSpec(strings.TrimSpace(raw))
	if err != nil {
		return tunnelForwardSpec{}, err
	}
	var bindAddr, localPortRaw, targetHost, targetPortRaw string
	switch len(parts) {
	case 3:
		bindAddr = "127.0.0.1"
		localPortRaw, targetHost, targetPortRaw = parts[0], parts[1], parts[2]
	case 4:
		bindAddr, localPortRaw, targetHost, targetPortRaw = parts[0], parts[1], parts[2], parts[3]
		if bindAddr == "" {
			bindAddr = "127.0.0.1"
		}
	default:
		return tunnelForwardSpec{}, cli.Usagef("invalid tunnel spec %q: want [bind:]<local-port>:<target-host>:<target-port>", raw)
	}
	localPort, err := parsePort(localPortRaw, true)
	if err != nil {
		return tunnelForwardSpec{}, cli.Usagef("invalid local port %q: %v", localPortRaw, err)
	}
	if strings.TrimSpace(targetHost) == "" {
		return tunnelForwardSpec{}, cli.Usagef("target host is empty in %q", raw)
	}
	targetPort, err := parsePort(targetPortRaw, false)
	if err != nil {
		return tunnelForwardSpec{}, cli.Usagef("invalid target port %q: %v", targetPortRaw, err)
	}
	return tunnelForwardSpec{
		BindAddr:   bindAddr,
		LocalPort:  localPort,
		TargetHost: targetHost,
		TargetPort: targetPort,
	}, nil
}

// parseTunnelTarget parses "<host>:<port>".
func parseTunnelTarget(raw string) (string, uint16, error) {
	host, portRaw, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return "", 0, cli.Usagef("invalid target %q: want <host>:<port>", raw)
	}
	if strings.TrimSpace(host) == "" {
		return "", 0, cli.Usagef("target host is empty in %q", raw)
	}
	port, err := parsePort(portRaw, false)
	if err != nil {
		return "", 0, cli.Usagef("invalid target port %q: %v", portRaw, err)
	}
	return host, port, nil
}

// splitHostPortSpec splits colon-delimited tokens while respecting [...] IPv6
// brackets (stripping the surrounding brackets from bracketed segments and
// rejecting characters immediately before '[' or after ']').
func splitHostPortSpec(s string) ([]string, error) {
	if s == "" {
		return nil, cli.Usagef("tunnel spec is empty")
	}
	var out []string
	var cur strings.Builder
	inBracket := false
	justClosedBracket := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '[':
			if inBracket || cur.Len() > 0 || justClosedBracket {
				return nil, cli.Usagef("unexpected '[' in tunnel spec %q", s)
			}
			inBracket = true
		case ']':
			if !inBracket {
				return nil, cli.Usagef("unmatched ']' in tunnel spec %q", s)
			}
			inBracket = false
			justClosedBracket = true
		case ':':
			if !inBracket {
				out = append(out, cur.String())
				cur.Reset()
				justClosedBracket = false
				continue
			}
			cur.WriteByte(ch)
		default:
			if justClosedBracket {
				return nil, cli.Usagef("unexpected character %q after ']' in tunnel spec %q", ch, s)
			}
			cur.WriteByte(ch)
		}
	}
	if inBracket {
		return nil, cli.Usagef("unclosed '[' in tunnel spec %q", s)
	}
	out = append(out, cur.String())
	return out, nil
}

func parsePort(raw string, allowZero bool) (uint16, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 16)
	if err != nil {
		return 0, errors.New("must be a TCP port number (1-65535)")
	}
	if n == 0 && !allowZero {
		return 0, errors.New("must be between 1 and 65535")
	}
	return uint16(n), nil
}

// tunnelStream is one TCP stream of a tunnel session. CloseWrite closes the
// write side only, so the target reads the end of the client's bytes and can
// still answer. The type requires the method, so a stream that cannot
// half-close does not compile as a tunnelStream. Without the half-close, a
// target that waits for the end of the client's bytes never answers.
type tunnelStream interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// tunnelDialer opens one TCP stream to the target of a tunnel session.
// Overridable in tests to exercise forward and connect without a live Hub.
type tunnelDialer func(ctx context.Context) (tunnelStream, error)

// tunnelSessionEnd states why a tunnel session ended under its command.
type tunnelSessionEnd int

const (
	// tunnelEndTargetLost: the path to the target Worker closed.
	tunnelEndTargetLost tunnelSessionEnd = iota + 1
	// tunnelEndStopped: the user stopped the session in the LeapMux UI.
	tunnelEndStopped
	// tunnelEndSocketClosed: the tab's control socket closed, as it does when
	// the tab closes.
	tunnelEndSocketClosed
	// tunnelEndWorkerStopping: the Worker of the tab is stopping. The target
	// Worker can still be online.
	tunnelEndWorkerStopping
)

// tunnelSession is the path of one tunnel command to its one target: an E2EE
// channel that the CLI opens through the Hub, or a session that the tab's
// Worker holds for a command inside a LeapMux tab.
type tunnelSession interface {
	// Dial opens one TCP stream to the target of the session. ctx limits the
	// dial only: the stream lives until its own Close.
	Dial(ctx context.Context) (tunnelStream, error)
	// Done ends when the session ended under the command.
	Done() <-chan struct{}
	// EndError gives the error that the command reports for the end of the
	// session. It is valid after Done ended.
	EndError() error
	// Close ends the session and every stream of it.
	Close()
}

// tunnelSessionEndError maps the end of a session to the error that the
// command reports. Each tunnelSession uses it for EndError. A stream of the tab
// path returns it from Dial and Read when its session ended under it, so that
// error states the reason and its reader needs nothing from the session.
func tunnelSessionEndError(end tunnelSessionEnd, workerID string) error {
	switch end {
	case tunnelEndStopped:
		return cli.Newf(cli.CodeUnavailable, "the tunnel session was stopped from the LeapMux UI")
	case tunnelEndSocketClosed:
		return cli.Newf(cli.CodeUnavailable, "the control socket of this tab closed")
	case tunnelEndWorkerStopping:
		return cli.Newf(cli.CodeUnavailable, "the LeapMux worker of this tab is stopping")
	default:
		return cli.Newf(cli.CodeWorkerOffline, "the tunnel session to worker %s closed", cli.ShortID(workerID))
	}
}

// openTunnelSession resolves the Worker of the command and opens a tunnel
// session to host:port on it. The caller must Close the session.
//
// A client of the Hub opens an E2EE channel. A client of a tab's control socket
// asks the tab's Worker for a session, and the Worker carries the tunnel.
func openTunnelSession(s *session, host string, port uint16) (tunnelSession, string, error) {
	timed := s.timed()
	defer timed.Close()
	workerID, err := timed.workerScope()
	if err != nil {
		return nil, "", err
	}
	switch c := s.c.(type) {
	case *control.HubClient:
		if err := maybePreflightWorker(timed.ctx, timed.c, workerID); err != nil {
			return nil, "", err
		}
		// The limit of the open starts after the preflight, which has its own
		// limit, so a slow preflight takes no time from the open.
		openCtx, cancelOpen := rpcDeadline(s.ctx)
		defer cancelOpen()
		ch, err := openHubE2EEChannel(openCtx, s.ctx, c, workerID)
		if err != nil {
			return nil, "", err
		}
		// The Hub closes a channel at the expiry of the credential that opened
		// it, and a refresh moves that expiry. Nothing else refreshes the token
		// while the channel is open.
		keepFresh := func(ctx context.Context) error { return c.KeepBearerFresh(ctx, quartz.NewReal()) }
		return newHubTunnelSession(c, ch, workerID, host, port, keepFresh), workerID, nil
	case *control.WorkerIPCClient:
		// The preflight asks the Hub, and a tunnel to the tab's own Worker must
		// not need the Hub: that Worker is the one that answers on the socket.
		if workerID != strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)) {
			if err := maybePreflightWorker(timed.ctx, timed.c, workerID); err != nil {
				return nil, "", err
			}
		}
		openCtx, cancelOpen := rpcDeadline(s.ctx)
		defer cancelOpen()
		tun, err := openIPCTunnelSession(openCtx, s.ctx, c, workerID, host, port)
		if err != nil {
			return nil, "", err
		}
		return tun, workerID, nil
	default:
		return nil, "", fmt.Errorf("unsupported control peer %T", s.c)
	}
}

// hubTunnelSession is the tunnelSession of a command that reaches the Worker
// through the Hub: one E2EE channel, and a loop that keeps the credential of
// that channel fresh.
type hubTunnelSession struct {
	ch       *tunnel.Channel
	workerID string
	host     string
	port     uint16
	// stopKeepFresh ends the context of the keep-fresh function.
	stopKeepFresh context.CancelFunc

	mu sync.Mutex
	// credentialErr is the error that the keep-fresh function returned, with
	// the code and the hint that a unary call reports for it. The session ended
	// with it.
	credentialErr error
}

// newHubTunnelSession returns the session of ch for the target host:port, and
// runs keepFresh on one goroutine until the session closes. hub is the client
// that opened ch. When keepFresh returns an error, the credential of the
// channel cannot be renewed any more: the session stores the error and only
// then closes its channel, so EndError gives that error as soon as Done ends.
func newHubTunnelSession(hub *control.HubClient, ch *tunnel.Channel, workerID, host string, port uint16, keepFresh func(context.Context) error) *hubTunnelSession {
	// The context ends with the channel also, so the goroutine never outlives
	// a channel that the Hub or the Worker closed.
	ctx, cancel := context.WithCancel(ch.Context())
	s := &hubTunnelSession{ch: ch, workerID: workerID, host: host, port: port, stopKeepFresh: cancel}
	go func() {
		if err := keepFresh(ctx); err != nil {
			// A unary call reports the same failure through the interceptors of
			// hub: the code comes from control.BearerRenewalError, and the login
			// hint from the error decorator of hub.
			credentialErr := withHubHintForPeer(hub, control.BearerRenewalError(err))
			s.mu.Lock()
			s.credentialErr = credentialErr
			s.mu.Unlock()
			ch.Close()
		}
	}()
	return s
}

func (s *hubTunnelSession) Dial(ctx context.Context) (tunnelStream, error) {
	conn, err := tunnel.DialTunnelContext(ctx, s.ch, s.host, uint32(s.port))
	if err != nil {
		// A nil interface, never the typed nil *tunnel.Conn.
		return nil, err
	}
	return conn, nil
}

func (s *hubTunnelSession) Done() <-chan struct{} { return s.ch.Context().Done() }

func (s *hubTunnelSession) EndError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.credentialErr != nil {
		return s.credentialErr
	}
	return tunnelSessionEndError(tunnelEndTargetLost, s.workerID)
}

// Close closes the channel and ends the context of the keep-fresh function. It
// does not wait for a refresh in flight. A refresh rotates the token, so it
// must still save the rotated credential: the process waits for that at its
// exit (see procutil.HoldExit).
func (s *hubTunnelSession) Close() {
	s.stopKeepFresh()
	s.ch.Close()
}

func runTunnelForward(inv *cli.Invocation) (any, error) {
	spec, err := parseTunnelForwardSpec(inv.Arg("spec"))
	if err != nil {
		return nil, err
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if err := requireTabBindAddr(s.c, spec.BindAddr); err != nil {
		return nil, err
	}
	tun, workerID, err := openTunnelSession(s, spec.TargetHost, spec.TargetPort)
	if err != nil {
		return nil, err
	}
	defer tun.Close()

	listenAddr := net.JoinHostPort(spec.BindAddr, strconv.Itoa(int(spec.LocalPort)))
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, cli.Wrap(cli.CodeUnavailable, err, "listen on "+listenAddr)
	}
	defer func() { _ = ln.Close() }()

	targetAddr := net.JoinHostPort(spec.TargetHost, strconv.Itoa(int(spec.TargetPort)))
	_ = inv.Printer.Notice("Forwarding %s -> %s via worker %s (Ctrl-C to stop)",
		ln.Addr().String(), targetAddr, cli.ShortID(workerID))

	// Tie forwarding lifetime to both the CLI signal context AND the tunnel
	// session, so the end of the session stops accepting local connections
	// cleanly.
	fwdCtx, cancelFwd := context.WithCancel(s.ctx)
	defer cancelFwd()
	go func() {
		select {
		case <-tun.Done():
			cancelFwd()
		case <-fwdCtx.Done():
		}
	}()

	err = serveTunnelForward(fwdCtx, ln, targetAddr, tun.Dial, func(format string, args ...any) {
		_ = inv.Printer.Notice(format, args...)
	})
	// serveTunnelForward returns nil only after fwdCtx ended. While s.ctx is
	// live, only the end of the session cancels fwdCtx, so the session ended,
	// and EndError is valid.
	if err == nil && s.ctx.Err() == nil {
		return nil, tun.EndError()
	}
	return nil, err
}

// requireTabBindAddr refuses a bind address of `tunnel forward` that is not a
// loopback IP address, for a command inside a LeapMux tab. Every other client
// keeps every bind address.
//
// Inside a tab the listener opens on the tab's Worker machine, and it accepts
// every client that reaches it. An agent that binds "0.0.0.0" there exposes
// the target to the network of that machine without the user seeing it. The
// rule protects against that accident. It is not a security boundary: a
// process in the tab can open its own listener and pipe it into
// `tunnel connect`.
func requireTabBindAddr(peer control.Peer, bindAddr string) error {
	if _, insideTab := peer.(*control.WorkerIPCClient); !insideTab {
		return nil
	}
	if err := tunnel.RequireLoopbackBindAddr(bindAddr); err != nil {
		return cli.Usagef("inside a LeapMux tab, tunnel forward listens on a loopback address only: %v", err).
			WithHint("bind 127.0.0.1 or [::1]; the listener accepts every client that reaches it")
	}
	return nil
}

// serveTunnelForward accepts connections on ln and forwards each one to the
// target through dial. target is the address of the target, and only the
// notice of a failed dial states it.
func serveTunnelForward(
	ctx context.Context,
	ln net.Listener,
	target string,
	dial tunnelDialer,
	notice func(string, ...any),
) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var noticeMu sync.Mutex
	defer func() {
		cancel()
		wg.Wait()
	}()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		localConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Go(func() {
			defer func() { _ = localConn.Close() }()
			dialCtx, dialCancel := rpcDeadline(ctx)
			remoteConn, err := dial(dialCtx)
			dialCancel()
			if err != nil {
				if notice != nil && ctx.Err() == nil {
					noticeMu.Lock()
					notice("tunnel dial %s failed: %v", target, err)
					noticeMu.Unlock()
				}
				return
			}
			defer func() { _ = remoteConn.Close() }()
			pipeBidirectional(ctx, localConn, remoteConn)
		})
	}
}

func runTunnelConnect(inv *cli.Invocation) (any, error) {
	host, port, err := parseTunnelTarget(inv.Arg("target"))
	if err != nil {
		return nil, err
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tun, _, err := openTunnelSession(s, host, port)
	if err != nil {
		return nil, err
	}
	defer tun.Close()

	dialCtx, dialCancel := rpcDeadline(s.ctx)
	conn, err := tun.Dial(dialCtx)
	dialCancel()
	if err != nil {
		return nil, tunnelConnectFailure(tun, err)
	}
	defer func() { _ = conn.Close() }()

	in := inv.Stdin
	if in == nil {
		in = os.Stdin
	}
	out := inv.Command.OutOrStdout()
	if err := bridgeStdioToConn(s.ctx, in, out, conn); err != nil {
		return nil, tunnelConnectFailure(tun, err)
	}
	return nil, nil
}

// tunnelConnectFailure returns the error that `tunnel connect` reports for a
// failed dial or a failed bridge. When the session has already ended, its
// EndError states why. Otherwise the failure itself is the result.
//
// It never waits for Done. On the tab path the failure of a stream is already
// the error of the session's end, so the command reports the reason in both
// cases. On the Hub path a tunnel connection does not state why its channel
// closed, so the command reports the session's end only when Done has ended.
func tunnelConnectFailure(tun tunnelSession, failure error) error {
	select {
	case <-tun.Done():
		return tun.EndError()
	default:
		return failure
	}
}

type closeWriter interface {
	CloseWrite() error
}

// pipeBidirectional copies between the local connection a and the remote
// stream b until both directions ended, or until ctx ends.
func pipeBidirectional(ctx context.Context, a net.Conn, b tunnelStream) {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = a.Close()
			_ = b.Close()
		case <-done:
		}
	}()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(b, a)
		_ = b.CloseWrite()
	})
	wg.Go(func() {
		_, _ = io.Copy(a, b)
		if cw, ok := a.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
	})
	wg.Wait()
	close(done)
}

func bridgeStdioToConn(ctx context.Context, in io.Reader, out io.Writer, conn tunnelStream) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	defer close(done)

	outErrCh := make(chan error, 1)
	inErrCh := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, conn)
		outErrCh <- err
	}()
	go func() {
		_, err := io.Copy(conn, in)
		_ = conn.CloseWrite()
		inErrCh <- err
	}()

	isBenign := func(err error) bool {
		return err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || ctx.Err() != nil
	}

	var outErr, inErr error
	outDone, inDone := false, false
	for !outDone {
		select {
		case <-ctx.Done():
			_ = conn.Close()
			outErr = <-outErrCh
			outDone = true
		case outErr = <-outErrCh:
			outDone = true
		case inErr = <-inErrCh:
			inDone = true
			if !isBenign(inErr) {
				_ = conn.Close()
				outErr = <-outErrCh
				outDone = true
			}
		}
	}
	if !isBenign(outErr) {
		return outErr
	}
	if inDone && !isBenign(inErr) {
		return inErr
	}
	// Non-blocking check if stdin already finished with an error.
	if !inDone {
		select {
		case err := <-inErrCh:
			if !isBenign(err) {
				return err
			}
		default:
		}
	}
	return nil
}
