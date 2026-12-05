package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	socks5 "github.com/things-go/go-socks5"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// AddressClass is where an address of a host lies, as the browser's trust
// zones see it. The zero value, ClassUnknown, is never dialed: a class that a
// peer leaves out must not read as LOCAL.
type AddressClass int

const (
	// ClassUnknown is a class that nobody stated.
	ClassUnknown AddressClass = iota
	// ClassLocal is a loopback address, or an address of the dialing Worker's
	// own interfaces: the app that an agent builds.
	ClassLocal
	// ClassPrivate is a private address of another host, such as a LAN device.
	ClassPrivate
	// ClassPublic is every other address, and every host reached through an
	// HTTP proxy.
	ClassPublic
)

func (c AddressClass) String() string {
	switch c {
	case ClassLocal:
		return "local"
	case ClassPrivate:
		return "private"
	case ClassPublic:
		return "public"
	default:
		return "unknown"
	}
}

// TunnelAddressClass is the class's form on the tunnel wire, which a network
// Worker states in the `opened` event of a browser egress dial. ClassUnknown
// is TUNNEL_ADDRESS_CLASS_UNSPECIFIED.
func (c AddressClass) TunnelAddressClass() leapmuxv1.TunnelAddressClass {
	switch c {
	case ClassLocal:
		return leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL
	case ClassPrivate:
		return leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PRIVATE
	case ClassPublic:
		return leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PUBLIC
	default:
		return leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED
	}
}

// AddressClassOfTunnel reads a class that a network Worker stated. UNSPECIFIED,
// and a value that this Worker does not know, read as ClassUnknown, which no
// dial accepts: a peer that states no class never makes a remote origin an
// app origin.
func AddressClassOfTunnel(c leapmuxv1.TunnelAddressClass) AddressClass {
	switch c {
	case leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL:
		return ClassLocal
	case leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PRIVATE:
		return ClassPrivate
	case leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PUBLIC:
		return ClassPublic
	case leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED:
		return ClassUnknown
	default:
		return ClassUnknown
	}
}

// EgressRefusedError is a destination that the browser may not reach.
type EgressRefusedError struct {
	Host   string
	Reason string
}

func (e *EgressRefusedError) Error() string {
	return fmt.Sprintf("the browser may not reach %s (%s)", e.Host, e.Reason)
}

// EgressPolicy decides which destinations the browser may reach.
type EgressPolicy interface {
	// Check refuses a host name, or one of its addresses, with an
	// *EgressRefusedError. An invalid addr checks the name only.
	Check(host string, addr netip.Addr) error
}

// DefaultEgressPolicy refuses the addresses that no page of a dev workflow
// needs and that an attack aims at: link-local addresses (the cloud metadata
// service among them), unspecified addresses, and multicast; and the names of
// the cloud metadata services.
var DefaultEgressPolicy EgressPolicy = defaultEgressPolicy{}

type defaultEgressPolicy struct{}

var refusedHostNames = map[string]bool{
	"metadata.google.internal": true,
	"metadata":                 true,
	"instance-data":            true,
}

var (
	ec2MetadataV6 = netip.MustParseAddr("fd00:ec2::254")
	thisNetwork   = netip.MustParsePrefix("0.0.0.0/8")
	nat64Prefix   = netip.MustParsePrefix("64:ff9b::/96")
	sharedSpace   = netip.MustParsePrefix("100.64.0.0/10")
)

func (defaultEgressPolicy) Check(host string, addr netip.Addr) error {
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	if refusedHostNames[name] {
		return &EgressRefusedError{Host: host, Reason: "a cloud metadata service"}
	}
	if !addr.IsValid() {
		return nil
	}
	addr = canonicalAddr(addr)
	switch {
	case addr == ec2MetadataV6:
		return &EgressRefusedError{Host: host, Reason: "a cloud metadata service"}
	case addr.IsLinkLocalUnicast():
		return &EgressRefusedError{Host: host, Reason: "a link-local address"}
	case addr.IsUnspecified() || (addr.Is4() && thisNetwork.Contains(addr)):
		return &EgressRefusedError{Host: host, Reason: "an unspecified address"}
	case addr.IsMulticast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast():
		return &EgressRefusedError{Host: host, Reason: "a multicast address"}
	}
	return nil
}

// canonicalAddr unmaps an IPv4-mapped IPv6 address and a NAT64 address
// (64:ff9b::/96) to the IPv4 address that it carries, so that a check of the
// IPv4 ranges cannot be skipped by spelling the address in IPv6.
func canonicalAddr(addr netip.Addr) netip.Addr {
	addr = addr.Unmap()
	if addr.Is6() && nat64Prefix.Contains(addr) {
		raw := addr.As16()
		return netip.AddrFrom4([4]byte{raw[12], raw[13], raw[14], raw[15]})
	}
	return addr.WithZone("")
}

// interfaceAddrs caches the addresses of this Worker's network interfaces for
// at most interfaceAddrsTTL, so a classification costs no system call on the
// dial path.
type interfaceAddrs struct {
	mu      sync.Mutex
	read    time.Time
	addrs   map[netip.Addr]bool
	list    func() ([]net.Addr, error)
	now     func() time.Time
	refresh time.Duration
}

const interfaceAddrsTTL = 30 * time.Second

var ownInterfaces = &interfaceAddrs{list: net.InterfaceAddrs, now: time.Now, refresh: interfaceAddrsTTL}

func (c *interfaceAddrs) contains(addr netip.Addr) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.addrs == nil || c.now().Sub(c.read) >= c.refresh {
		addrs := map[netip.Addr]bool{}
		listed, err := c.list()
		if err != nil {
			slog.Warn("browser egress: list the interface addresses failed", "error", err)
		}
		for _, a := range listed {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if parsed, ok := netip.AddrFromSlice(ip); ok {
				addrs[canonicalAddr(parsed)] = true
			}
		}
		c.addrs = addrs
		c.read = c.now()
	}
	return c.addrs[addr]
}

// ClassifyAddress returns the class of one address: LOCAL for loopback and the
// addresses of this Worker's own interfaces, PRIVATE for a private address of
// another host, and PUBLIC for every other address.
func ClassifyAddress(addr netip.Addr) AddressClass {
	return classifyWith(ownInterfaces, addr)
}

func classifyWith(own *interfaceAddrs, addr netip.Addr) AddressClass {
	addr = canonicalAddr(addr)
	switch {
	case !addr.IsValid():
		return ClassUnknown
	case addr.IsLoopback() || own.contains(addr):
		return ClassLocal
	case addr.IsPrivate() || (addr.Is4() && sharedSpace.Contains(addr)):
		return ClassPrivate
	default:
		return ClassPublic
	}
}

// isLocalhostName reports whether host is localhost or a name under
// .localhost, which RFC 6761 reserves for loopback: the dialer resolves them
// itself and classifies them LOCAL by name.
func isLocalhostName(host string) bool {
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	return name == "localhost" || strings.HasSuffix(name, ".localhost")
}

// EgressPin describes the address a browser dial reached. A later dial can
// require the same class and, for a loopback authority, the same address.
type EgressPin struct {
	Class           AddressClass
	LoopbackAddress netip.Addr
}

func (pin EgressPin) refusal(host string, peer EgressPin) *EgressRefusedError {
	if pin.Class != ClassUnknown && pin.Class != peer.Class {
		return &EgressRefusedError{Host: host, Reason: fmt.Sprintf("%s moved from a %s to a %s address", host, pin.Class, peer.Class)}
	}
	if pin.LoopbackAddress.IsValid() && pin.LoopbackAddress != peer.LoopbackAddress {
		return &EgressRefusedError{Host: host, Reason: fmt.Sprintf("the browser uses the loopback address %s for %s", pin.LoopbackAddress, host)}
	}
	return nil
}

// DialFunc dials a browser destination within its session's pin and reports
// the address class and any loopback address it reached.
type DialFunc func(ctx context.Context, host string, port uint16, pin EgressPin) (net.Conn, EgressPin, error)

// EgressDialer dials for each session's SOCKS5 proxy and for a routed session's
// network Worker. Direct dials use an address the dialer checked. For a
// destination resolved by an HTTP proxy, the proxy owns address checks.
type EgressDialer struct {
	// Policy refuses destinations. Nil selects DefaultEgressPolicy.
	Policy EgressPolicy
	// ProxyFunc picks the HTTP proxy of a destination. Browser egress carries
	// TCP and has no request scheme. It tries the HTTPS proxy first, then
	// the HTTP proxy. Nil dials every destination directly.
	ProxyFunc func(*url.URL) (*url.URL, error)
	// Classify returns the class of an address. Nil selects ClassifyAddress.
	Classify func(netip.Addr) AddressClass
	// LookupNetIP resolves a name. Nil selects net.DefaultResolver.
	LookupNetIP func(ctx context.Context, network, host string) ([]netip.Addr, error)
	// DialContext opens a TCP connection. Nil selects a net.Dialer.
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
}

// NewEgressDialer returns a dialer with the default policy, classifier,
// resolver, and dial, and the given proxy function.
func NewEgressDialer(proxyFunc func(*url.URL) (*url.URL, error)) *EgressDialer {
	return &EgressDialer{ProxyFunc: proxyFunc}
}

// dialTimeout limits one TCP connection attempt.
const dialTimeout = 10 * time.Second

func (d *EgressDialer) policy() EgressPolicy {
	if d.Policy != nil {
		return d.Policy
	}
	return DefaultEgressPolicy
}

func (d *EgressDialer) classify(addr netip.Addr) AddressClass {
	if d.Classify != nil {
		return d.Classify(addr)
	}
	return ClassifyAddress(addr)
}

func (d *EgressDialer) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if d.LookupNetIP != nil {
		return d.LookupNetIP(ctx, "ip", host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (d *EgressDialer) dialTCP(ctx context.Context, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	if d.DialContext != nil {
		return d.DialContext(ctx, "tcp", address)
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", address)
}

// Dial reaches host:port within the session's pin and reports the class and
// loopback address that it reached.
//
//   - It refuses a host name or a literal address that the policy refuses,
//     before it resolves or connects anything.
//   - When the proxy function specifies an HTTP proxy for the destination, it
//     tunnels through that proxy with CONNECT. The proxy resolves the name, so
//     the class is PUBLIC.
//   - Otherwise it resolves the name, checks the addresses, and dials the
//     first address that meets both the policy and the pin.
func (d *EgressDialer) Dial(ctx context.Context, host string, port uint16, pin EgressPin) (net.Conn, EgressPin, error) {
	dnsHost := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	host = strings.TrimSuffix(dnsHost, ".")
	if host == "" || port == 0 {
		return nil, EgressPin{}, &EgressRefusedError{Host: host, Reason: "an empty destination"}
	}
	literal, literalErr := netip.ParseAddr(host)
	isLiteral := literalErr == nil
	if isLiteral {
		if err := d.policy().Check(host, literal); err != nil {
			return nil, EgressPin{}, err
		}
	} else if err := d.policy().Check(host, netip.Addr{}); err != nil {
		return nil, EgressPin{}, err
	}

	if !isLocalhostName(host) && d.ProxyFunc != nil {
		target := &url.URL{Scheme: "https", Host: net.JoinHostPort(host, strconv.Itoa(int(port)))}
		proxyURL, err := d.ProxyFunc(target)
		if err == nil && proxyURL == nil {
			proxyURL, err = d.ProxyFunc(&url.URL{Scheme: "http", Host: target.Host})
		}
		if err != nil {
			return nil, EgressPin{}, fmt.Errorf("pick the proxy of %s: %w", target.Host, err)
		}
		if proxyURL != nil {
			peer := EgressPin{Class: ClassPublic}
			if refusal := pin.refusal(host, peer); refusal != nil {
				return nil, EgressPin{}, refusal
			}
			connectHost := dnsHost
			if isLiteral {
				connectHost = host
			}
			conn, err := dialConnect(ctx, d.dialTCP, proxyURL, connectHost, port)
			if err != nil {
				return nil, EgressPin{}, err
			}
			return conn, peer, nil
		}
	}

	var addrs []netip.Addr
	switch {
	case isLiteral:
		addrs = []netip.Addr{literal}
	case isLocalhostName(host):
		addrs = []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}
	default:
		resolved, err := d.lookup(ctx, dnsHost)
		if err != nil {
			return nil, EgressPin{}, fmt.Errorf("resolve %s: %w", host, err)
		}
		addrs = resolved
	}

	var reasons []string
	var lastErr error
	for _, addr := range addrs {
		if err := d.policy().Check(host, addr); err != nil {
			var refused *EgressRefusedError
			if errors.As(err, &refused) {
				reasons = append(reasons, refused.Reason)
			}
			continue
		}
		class := d.classify(addr)
		if class == ClassUnknown {
			continue
		}
		dialAddress := addr.WithZone("")
		peer := EgressPin{Class: class}
		if address := dialAddress.Unmap(); address.IsLoopback() {
			peer.LoopbackAddress = address
		}
		if refusal := pin.refusal(host, peer); refusal != nil {
			reasons = append(reasons, refusal.Reason)
			continue
		}
		conn, err := d.dialTCP(ctx, net.JoinHostPort(dialAddress.String(), strconv.Itoa(int(port))))
		if err != nil {
			lastErr = err
			continue
		}
		return conn, peer, nil
	}
	if lastErr != nil {
		return nil, EgressPin{}, lastErr
	}
	reason := "no address of the host may be reached"
	if len(reasons) > 0 {
		reason = strings.Join(dedupe(reasons), ", ")
	}
	return nil, EgressPin{}, &EgressRefusedError{Host: host, Reason: reason}
}

func dedupe(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// EgressProxy is the SOCKS5 proxy of one browser session. Every connection of
// the session's pages, loopback included, passes through it, so LeapMux code
// decides each one. It also pins the address class of each host for the
// session's life, so that a DNS rebinding fails.
type EgressProxy struct {
	dial DialFunc

	mu       sync.Mutex
	pins     map[string]AddressClass
	loopback map[egressAuthority]netip.Addr
	listener net.Listener
	conns    map[net.Conn]struct{}
	closed   bool
	observe  func(host string, port uint16)

	ctx    context.Context
	cancel context.CancelFunc
	server *socks5.Server
}

type egressAuthority struct {
	host string
	port uint16
}

// NewEgressProxy returns a proxy that reaches every destination through dial.
func NewEgressProxy(dial DialFunc) *EgressProxy {
	ctx, cancel := context.WithCancel(context.Background())
	p := &EgressProxy{
		dial:     dial,
		pins:     map[string]AddressClass{},
		loopback: map[egressAuthority]netip.Addr{},
		conns:    map[net.Conn]struct{}{},
		ctx:      ctx,
		cancel:   cancel,
	}
	p.server = socks5.NewServer(
		socks5.WithDial(p.dialForSOCKS),
		socks5.WithResolver(passThroughResolver{}),
		socks5.WithRule(&socks5.PermitCommand{EnableConnect: true}),
	)
	return p
}

// passThroughResolver leaves names unresolved, so the dial resolves them on
// the Worker after the policy check, and dials the address that it checked.
type passThroughResolver struct{}

func (passThroughResolver) Resolve(ctx context.Context, _ string) (context.Context, net.IP, error) {
	return ctx, nil, nil
}

// Observe installs a function that receives each destination that a page
// asks the proxy to reach, before the policy decides it. The stray-traffic
// check uses it.
func (p *EgressProxy) Observe(fn func(host string, port uint16)) {
	p.mu.Lock()
	p.observe = fn
	p.mu.Unlock()
}

// Listen binds the proxy to an ephemeral loopback port and serves it. It
// returns the URL that Chromium takes as a proxy server.
func (p *EgressProxy) Listen() (string, error) {
	return p.listenWith(net.Listen)
}

func (p *EgressProxy) listenWith(listen func(string, string) (net.Listener, error)) (string, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", errors.New("the egress proxy is closed")
	}
	if p.listener != nil {
		p.mu.Unlock()
		return "", errors.New("the egress proxy is already listening")
	}
	p.mu.Unlock()
	listener, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen for the browser's egress: %w", err)
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = listener.Close()
		return "", errors.New("the egress proxy is closed")
	}
	if p.listener != nil {
		p.mu.Unlock()
		_ = listener.Close()
		return "", errors.New("the egress proxy is already listening")
	}
	p.listener = listener
	p.mu.Unlock()
	go p.serve(listener)
	return "socks5://" + listener.Addr().String(), nil
}

func (p *EgressProxy) serve(listener net.Listener) {
	const (
		initialAcceptDelay = 5 * time.Millisecond
		maxAcceptDelay     = time.Second
	)
	retryDelay := initialAcceptDelay
	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || p.ctx.Err() != nil {
				return
			}
			if retryDelay == initialAcceptDelay {
				slog.Warn("browser egress: accept failed, retrying", "error", err)
			}
			timer := time.NewTimer(retryDelay)
			select {
			case <-p.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			retryDelay = min(retryDelay*2, maxAcceptDelay)
			continue
		}
		retryDelay = initialAcceptDelay
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			_ = conn.Close()
			return
		}
		p.conns[conn] = struct{}{}
		p.mu.Unlock()
		go func() {
			defer func() {
				p.mu.Lock()
				delete(p.conns, conn)
				p.mu.Unlock()
			}()
			_ = p.server.ServeConn(conn)
		}()
	}
}

// Close stops the listener and closes every connection that it serves.
func (p *EgressProxy) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	listener := p.listener
	conns := p.conns
	p.conns = map[net.Conn]struct{}{}
	p.mu.Unlock()
	p.cancel()
	if listener != nil {
		_ = listener.Close()
	}
	for conn := range conns {
		_ = conn.Close()
	}
	return nil
}

// HostClass returns the class that the session pinned for host at its first
// dial, and false when the session never dialed it.
func (p *EgressProxy) HostClass(host string) (AddressClass, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	class, ok := p.pins[pinKey(host)]
	return class, ok
}

func pinKey(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")), ".")
}

func (p *EgressProxy) pinLocked(authority egressAuthority) EgressPin {
	return EgressPin{Class: p.pins[authority.host], LoopbackAddress: p.loopback[authority]}
}

func loopbackAuthorityHost(host string) bool {
	if isLocalhostName(host) {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

// LoopbackAddress reports the address used for the URL's loopback authority
// during this session. A URL without a verified loopback peer has no address.
func (p *EgressProxy) LoopbackAddress(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := pinKey(u.Hostname())
	if !loopbackAuthorityHost(host) {
		return ""
	}
	var defaultPort uint16
	switch u.Scheme {
	case "http":
		defaultPort = 80
	case "https":
		defaultPort = 443
	default:
		return ""
	}
	port := defaultPort
	if text := u.Port(); text != "" {
		value, err := strconv.ParseUint(text, 10, 16)
		if err != nil || value == 0 {
			return ""
		}
		port = uint16(value)
	}
	p.mu.Lock()
	address := p.loopback[egressAuthority{host: host, port: port}]
	p.mu.Unlock()
	if !address.IsValid() {
		return ""
	}
	return address.String()
}

// dialForSOCKS is the SOCKS5 server's dial. It ignores the server's context,
// which never ends, and dials on the proxy's own, which Close ends.
func (p *EgressProxy) dialForSOCKS(_ context.Context, _, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("parse the destination %q: %w", address, err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("parse the port of %q", address)
	}
	conn, err := p.Dial(p.ctx, host, uint16(port))
	if err != nil {
		return nil, err
	}
	// The SOCKS relay may still be reading the target after the browser
	// half-closes its side. Proxy shutdown must close that target too.
	closeSocket := sync.OnceValue(conn.Close)
	stopWatch := context.AfterFunc(p.ctx, func() { _ = closeSocket() })
	return &egressTargetConn{Conn: conn, closeSocket: closeSocket, stopWatch: stopWatch}, nil
}

type egressTargetConn struct {
	net.Conn
	closeSocket func() error
	stopWatch   func() bool
}

func (c *egressTargetConn) Close() error {
	c.stopWatch()
	return c.closeSocket()
}

func (c *egressTargetConn) CloseWrite() error { return closeEgressWrite(c.Conn) }

// Dial passes the current pin to the dialer and checks it again before
// recording the peer, so concurrent first connections cannot diverge.
func (p *EgressProxy) Dial(ctx context.Context, host string, port uint16) (net.Conn, error) {
	authority := egressAuthority{host: pinKey(host), port: port}
	p.mu.Lock()
	observe := p.observe
	pin := p.pinLocked(authority)
	p.mu.Unlock()
	if observe != nil {
		observe(host, port)
	}
	conn, peer, err := p.dial(ctx, host, port, pin)
	if err != nil {
		return nil, err
	}
	if peer.Class == ClassUnknown {
		_ = conn.Close()
		return nil, &EgressRefusedError{Host: host, Reason: "the dial stated no address class"}
	}
	p.mu.Lock()
	refusal := p.pinLocked(authority).refusal(host, peer)
	if refusal == nil {
		p.pins[authority.host] = peer.Class
		if peer.LoopbackAddress.IsValid() && loopbackAuthorityHost(authority.host) {
			p.loopback[authority] = peer.LoopbackAddress
		}
	}
	p.mu.Unlock()
	if refusal != nil {
		_ = conn.Close()
		return nil, refusal
	}
	return conn, nil
}
