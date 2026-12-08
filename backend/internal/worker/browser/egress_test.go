package browser

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"

	"github.com/leapmux/leapmux/generated/contracts"
)

// egressTestWait limits one wait of an egress test; nothing asserts it.
const egressTestWait = 30 * time.Second

// fakeNet records every dial and answers each name from a table, so the
// egress tests reach no network and never call t.Setenv.
type fakeNet struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	lookups []string
	dials   []string
}

func (f *fakeNet) lookup(_ context.Context, _, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, host)
	addrs, ok := f.answers[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return addrs, nil
}

func (f *fakeNet) setAnswer(host string, addrs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.answers == nil {
		f.answers = map[string][]netip.Addr{}
	}
	f.answers[host] = nil
	for _, a := range addrs {
		f.answers[host] = append(f.answers[host], netip.MustParseAddr(a))
	}
}

func (f *fakeNet) dial(_ context.Context, _, address string) (net.Conn, error) {
	f.mu.Lock()
	f.dials = append(f.dials, address)
	f.mu.Unlock()
	client, server := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, server); _ = server.Close() }()
	return client, nil
}

func (f *fakeNet) dialed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dials...)
}

// ownInterface is the address that the tests treat as an address of this
// Worker's own interfaces.
const ownInterface = "10.9.8.7"

func testClassifier() func(netip.Addr) AddressClass {
	own := &interfaceAddrs{
		list: func() ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP(ownInterface), Mask: net.CIDRMask(24, 32)}}, nil
		},
		now:     time.Now,
		refresh: interfaceAddrsTTL,
	}
	return func(addr netip.Addr) AddressClass { return classifyWith(own, addr) }
}

func newTestDialer(n *fakeNet) *EgressDialer {
	return &EgressDialer{
		Classify:    testClassifier(),
		LookupNetIP: n.lookup,
		DialContext: n.dial,
	}
}

// dialUnpinned exercises the dialer without a prior session constraint.
func dialUnpinned(dialer *EgressDialer, ctx context.Context, host string, port uint16) (net.Conn, AddressClass, error) {
	conn, peer, err := dialer.Dial(ctx, host, port, EgressPin{})
	return conn, peer.Class, err
}

// requireRefused asserts that the egress dialer refused the dial.
func requireRefused(t *testing.T, err error) {
	t.Helper()
	var refused *EgressRefusedError
	require.ErrorAs(t, err, &refused)
}

// refusalOf returns the egress dialer's refusal of a dial, for a test that
// reads its host or its reason.
func refusalOf(t *testing.T, err error) *EgressRefusedError {
	t.Helper()
	var refused *EgressRefusedError
	require.ErrorAs(t, err, &refused)
	return refused
}

func TestEgressDialRefusesEachForbiddenRange(t *testing.T) {
	t.Parallel()
	for literal, reason := range map[string]string{
		"169.254.1.1":     "a link-local address",
		"fe80::1":         "a link-local address",
		"fe80::1%eth0":    "a link-local address",
		"169.254.169.254": "a link-local address",
		"fd00:ec2::254":   "a cloud metadata service",
		"0.0.0.0":         "an unspecified address",
		"0.1.2.3":         "an unspecified address",
		"::":              "an unspecified address",
		"224.0.0.1":       "a multicast address",
		"ff02::1":         "a multicast address",
		"ff01::1":         "a multicast address",
		"ff05::2":         "a multicast address",
	} {
		n := &fakeNet{}
		_, _, err := dialUnpinned(newTestDialer(n), t.Context(), literal, 80)
		refused := refusalOf(t, err)
		assert.Equal(t, reason, refused.Reason, literal)
		assert.Equal(t, literal, refused.Host, literal)
		assert.Empty(t, n.dialed(), literal)
	}
}

func TestEgressDialUnmapsBeforeItChecks(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"::ffff:169.254.169.254", "::ffff:0.0.0.0", "64:ff9b::a9fe:a9fe"} {
		n := &fakeNet{}
		n.setAnswer("sneaky.example", answer)
		_, _, err := dialUnpinned(newTestDialer(n), t.Context(), "sneaky.example", 80)
		requireRefused(t, err)
		assert.Empty(t, n.dialed(), answer)
		// A literal in the same spelling is refused too.
		_, _, err = dialUnpinned(newTestDialer(n), t.Context(), answer, 80)
		requireRefused(t, err)
	}
}

func TestEgressDialRefusesAMetadataNameBeforeResolving(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"metadata.google.internal", "Metadata.Google.Internal.", "metadata", "instance-data"} {
		n := &fakeNet{}
		_, _, err := dialUnpinned(newTestDialer(n), t.Context(), name, 80)
		requireRefused(t, err)
		assert.Empty(t, n.lookups, name)
		assert.Empty(t, n.dialed(), name)
	}
}

func TestEgressDialRefusesReservedDocumentHosts(t *testing.T) {
	t.Parallel()
	var hosts []string
	for _, suffix := range contracts.BrowserOfflineDocumentReservedHostSuffixes {
		hosts = append(hosts,
			"doc-1"+suffix,
			"DOC-1"+suffix+".",
			strings.TrimPrefix(suffix, "."),
		)
	}
	for _, host := range hosts {
		n := &fakeNet{}
		_, _, err := dialUnpinned(newTestDialer(n), t.Context(), host, 80)
		refused := refusalOf(t, err)
		assert.Equal(t, "a reserved document host", refused.Reason, host)
		assert.Empty(t, n.lookups, host)
		assert.Empty(t, n.dialed(), host)
	}
}

func TestEgressDialSkipsARefusedAddressOfAName(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("mixed.example", "169.254.169.254", "93.184.216.34")
	conn, class, err := dialUnpinned(newTestDialer(n), t.Context(), "mixed.example", 443)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, ClassPublic, class)
	assert.Equal(t, []string{"93.184.216.34:443"}, n.dialed())
}

func TestEgressDialRefusesANameWithOnlyRefusedAddresses(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("bad.example", "169.254.169.254", "fe80::1")
	_, _, err := dialUnpinned(newTestDialer(n), t.Context(), "bad.example", 80)
	refused := refusalOf(t, err)
	assert.Equal(t, "the browser may not reach bad.example (a link-local address)", refused.Error(), "the refusal states each reason once")
	assert.Empty(t, n.dialed())

	n.setAnswer("worse.example", "169.254.169.254", "224.0.0.1", "fe80::1")
	_, _, err = dialUnpinned(newTestDialer(n), t.Context(), "worse.example", 80)
	assert.Equal(t, "a link-local address, a multicast address", refusalOf(t, err).Reason, "in the order of the answers")
}

func TestEgressDialClassifiesLocalPrivateAndPublic(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("example.com", "93.184.216.34")
	dialer := newTestDialer(n)
	for _, tc := range []struct {
		host string
		want AddressClass
	}{
		{"localhost", ClassLocal},
		{"app.localhost", ClassLocal},
		{"127.0.0.1", ClassLocal},
		{"::1", ClassLocal},
		{ownInterface, ClassLocal},
		{"10.0.0.5", ClassPrivate},
		{"192.168.1.2", ClassPrivate},
		{"100.64.1.1", ClassPrivate},
		{"example.com", ClassPublic},
	} {
		conn, class, err := dialUnpinned(dialer, t.Context(), tc.host, 8080)
		require.NoError(t, err, tc.host)
		_ = conn.Close()
		assert.Equal(t, tc.want, class, tc.host)
	}
	assert.NotContains(t, n.lookups, "localhost", "localhost resolves by name, never through DNS")
	assert.NotContains(t, n.lookups, "app.localhost")
}

func TestEgressProxyRefusesAnUnknownClass(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	p := NewEgressProxy(func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
		return client, EgressPin{Class: ClassUnknown}, nil
	})
	t.Cleanup(func() { _ = p.Close() })
	_, err := p.Dial(t.Context(), "peer.example", 443)
	requireRefused(t, err)
	_, writeErr := client.Write([]byte("x"))
	assert.Error(t, writeErr, "the connection must be closed")
}

func TestEgressProxyPinsEachHostsClass(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("rebind.example", "93.184.216.34")
	n.setAnswer("steady.example", "93.184.216.35")
	dialer := newTestDialer(n)
	p := NewEgressProxy(dialer.Dial)
	t.Cleanup(func() { _ = p.Close() })
	other := NewEgressProxy(dialer.Dial)
	t.Cleanup(func() { _ = other.Close() })

	conn, err := p.Dial(t.Context(), "rebind.example", 443)
	require.NoError(t, err)
	_ = conn.Close()
	class, ok := p.HostClass("rebind.example")
	require.True(t, ok)
	assert.Equal(t, ClassPublic, class)

	// The rebinding: the same name now answers loopback.
	n.setAnswer("rebind.example", "127.0.0.1")
	before := len(n.dialed())
	_, err = p.Dial(t.Context(), "rebind.example", 443)
	refused := refusalOf(t, err)
	assert.Contains(t, refused.Error(), "moved from a public to a local address")
	class, _ = p.HostClass("REBIND.example.")
	assert.Equal(t, ClassPublic, class, "a pin never changes")
	// The pinned class excludes the address before the socket opens.
	assert.Len(t, n.dialed(), before)

	conn, err = p.Dial(t.Context(), "steady.example", 443)
	require.NoError(t, err)
	_ = conn.Close()
	conn, err = p.Dial(t.Context(), "steady.example", 443)
	require.NoError(t, err)
	_ = conn.Close()

	// Another session pins on its own.
	conn, err = other.Dial(t.Context(), "rebind.example", 443)
	require.NoError(t, err)
	_ = conn.Close()
	class, _ = other.HostClass("rebind.example")
	assert.Equal(t, ClassLocal, class)

	_, ok = p.HostClass("never.example")
	assert.False(t, ok)
}

func TestEgressProxyTriesReachableAddressesInThePinnedClass(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("mixed.example", "192.0.2.12")
	p := NewEgressProxy(newTestDialer(n).Dial)
	t.Cleanup(func() { _ = p.Close() })
	first, err := p.Dial(t.Context(), "mixed.example", 443)
	require.NoError(t, err)
	_ = first.Close()

	n.setAnswer("mixed.example", "10.2.3.4", "192.0.2.13")
	reopened, err := p.Dial(t.Context(), "mixed.example", 443)
	require.NoError(t, err)
	_ = reopened.Close()
	assert.Equal(t, []string{"192.0.2.12:443", "192.0.2.13:443"}, n.dialed())
}

func TestEgressProxyKeepsTheLoopbackPeerForAnAuthority(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	dialer := newTestDialer(n)
	var ipv4Ready bool
	dialer.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if strings.HasPrefix(address, "127.0.0.1:") && !ipv4Ready {
			return nil, errors.New("the IPv4 web server is still starting")
		}
		return n.dial(ctx, network, address)
	}
	p := NewEgressProxy(dialer.Dial)
	t.Cleanup(func() { _ = p.Close() })
	for _, port := range []uint16{8080, 8080, 8081} {
		conn, err := p.Dial(t.Context(), "app.localhost", port)
		require.NoError(t, err)
		_ = conn.Close()
		ipv4Ready = true
	}
	assert.Equal(t, []string{"[::1]:8080", "[::1]:8080", "127.0.0.1:8081"}, n.dialed())
	assert.Equal(t, "::1", p.LoopbackAddress("http://app.localhost.:8080/path"))
	assert.Equal(t, "127.0.0.1", p.LoopbackAddress("http://app.localhost:8081"))
	assert.Empty(t, p.LoopbackAddress("http://app.localhost:9000"))
}

func socksClient(t *testing.T, proxyURL string) proxy.ContextDialer {
	t.Helper()
	u, err := url.Parse(proxyURL)
	require.NoError(t, err)
	assert.Equal(t, "socks5", u.Scheme)
	assert.True(t, strings.HasPrefix(u.Host, "127.0.0.1:"))
	d, err := proxy.SOCKS5("tcp", u.Host, nil, proxy.Direct)
	require.NoError(t, err)
	return d.(proxy.ContextDialer)
}

func TestEgressProxyServesSOCKS5(t *testing.T) {
	t.Parallel()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("through the proxy"))
	}))
	t.Cleanup(page.Close)

	var observed []string
	var observedMu sync.Mutex
	p := NewEgressProxy((&EgressDialer{}).Dial)
	p.Observe(func(host string, _ uint16) {
		observedMu.Lock()
		observed = append(observed, host)
		observedMu.Unlock()
	})
	proxyURL, err := p.Listen()
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	socks := socksClient(t, proxyURL)

	client := &http.Client{Transport: &http.Transport{DialContext: socks.DialContext}}
	resp, err := client.Get(page.URL)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, "through the proxy", string(body))
	observedMu.Lock()
	assert.Equal(t, []string{"127.0.0.1"}, observed)
	observedMu.Unlock()

	_, err = socks.DialContext(t.Context(), "tcp", "169.254.169.254:80")
	require.Error(t, err, "the proxy refuses the metadata address")
	class, ok := p.HostClass("169.254.169.254")
	assert.False(t, ok, "a refused destination pins nothing")
	assert.Equal(t, ClassUnknown, class)

	require.NoError(t, p.Close())
	addr := strings.TrimPrefix(proxyURL, "socks5://")
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err == nil {
		// A listener that is closed refuses; a race with the OS can accept
		// and drop at once, which reads as EOF.
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, readErr := conn.Read(make([]byte, 1))
		_ = conn.Close()
		assert.Error(t, readErr)
	}
}

func TestEgressProxyCloseEndsOpenConnections(t *testing.T) {
	t.Parallel()
	upstream, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = upstream.Close() })
	p := NewEgressProxy((&EgressDialer{}).Dial)
	t.Cleanup(func() { _ = p.Close() })
	proxyURL, err := p.Listen()
	require.NoError(t, err)
	conn, err := socksClient(t, proxyURL).DialContext(t.Context(), "tcp", upstream.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, upstream.SetDeadline(time.Now().Add(egressTestWait)))
	peer, err := upstream.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })
	require.NoError(t, p.Close())
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(egressTestWait)))
	_, err = conn.Read(make([]byte, 1))
	require.Error(t, err)
	assert.False(t, errors.Is(err, os.ErrDeadlineExceeded), "Close must end the connection before the read deadline")
	_, err = p.Listen()
	assert.Error(t, err, "a closed proxy cannot listen again")
}

func TestEgressProxyCloseEndsAnUpstreamRead(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		local, remote := net.Pipe()
		defer func() { _ = remote.Close() }()
		p := NewEgressProxy(func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
			return local, EgressPin{Class: ClassLocal}, nil
		})
		conn, err := p.dialForSOCKS(t.Context(), "tcp", "localhost:5173")
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		upstreamRead := make(chan error, 1)
		go func() {
			_, err := conn.Read(make([]byte, 1))
			upstreamRead <- err
		}()
		synctest.Wait()

		require.NoError(t, p.Close())
		synctest.Wait()
		select {
		case err := <-upstreamRead:
			assert.Error(t, err)
		default:
			t.Fatal("the proxy closed while the upstream connection was still open")
		}
	})
}

func TestAddressClassString(t *testing.T) {
	t.Parallel()
	for class, want := range map[AddressClass]string{
		ClassUnknown:     "unknown",
		ClassLocal:       "local",
		ClassPrivate:     "private",
		ClassPublic:      "public",
		AddressClass(99): "unknown",
		AddressClass(-1): "unknown",
	} {
		assert.Equal(t, want, class.String(), "%d", int(class))
	}
}

// The interface addresses are listed once for each TTL: a dial costs no system
// call, and an address that an interface gains counts after the next refresh.
func TestInterfaceAddrsCachesItsListForItsTTL(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	lists := 0
	listed := []net.Addr{&net.IPNet{IP: net.ParseIP("10.9.8.7"), Mask: net.CIDRMask(24, 32)}}
	var listErr error
	own := &interfaceAddrs{
		list: func() ([]net.Addr, error) {
			mu.Lock()
			defer mu.Unlock()
			lists++
			return listed, listErr
		},
		now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		refresh: interfaceAddrsTTL,
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	listCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return lists
	}

	assert.True(t, own.contains(netip.MustParseAddr("10.9.8.7")))
	assert.False(t, own.contains(netip.MustParseAddr("10.9.8.8")))
	assert.Equal(t, 1, listCount(), "the second check reads the cached list")

	// An interface gains an address, as *net.IPAddr and as an IPv4-mapped
	// address; the cache keeps the old list until the TTL passes.
	mu.Lock()
	listed = append(listed, &net.IPAddr{IP: net.ParseIP("192.168.5.5")}, &net.IPNet{IP: net.ParseIP("::ffff:172.16.0.9"), Mask: net.CIDRMask(128, 128)})
	mu.Unlock()
	advance(interfaceAddrsTTL - time.Nanosecond)
	assert.False(t, own.contains(netip.MustParseAddr("192.168.5.5")), "the list is still fresh")
	assert.Equal(t, 1, listCount())
	advance(time.Nanosecond)
	assert.True(t, own.contains(netip.MustParseAddr("192.168.5.5")), "a list as old as the TTL is read again")
	assert.True(t, own.contains(netip.MustParseAddr("172.16.0.9")), "a mapped address counts as its IPv4 address")
	assert.Equal(t, 2, listCount())

	// A list that fails preserves the previously cached addresses and does not
	// stamp a TTL on the failure, so the next check retries and recovers.
	mu.Lock()
	listed, listErr = nil, errors.New("netlink: permission denied")
	mu.Unlock()
	advance(interfaceAddrsTTL)
	assert.True(t, own.contains(netip.MustParseAddr("10.9.8.7")), "previously cached address stays intact on list failure")
	assert.Equal(t, 3, listCount())

	mu.Lock()
	listed = []net.Addr{&net.IPNet{IP: net.ParseIP("10.9.8.9"), Mask: net.CIDRMask(24, 32)}}
	listErr = nil
	mu.Unlock()
	assert.True(t, own.contains(netip.MustParseAddr("10.9.8.9")), "next check retries immediately without waiting a full TTL")
	assert.Equal(t, 4, listCount())

	// An initial list failure does not cache an empty map for the TTL either.
	coldCalls := 0
	coldErr := errors.New("temporary failure")
	cold := &interfaceAddrs{
		list: func() ([]net.Addr, error) {
			coldCalls++
			if coldErr != nil {
				return nil, coldErr
			}
			return []net.Addr{&net.IPNet{IP: net.ParseIP("10.9.8.7"), Mask: net.CIDRMask(24, 32)}}, nil
		},
		now:     func() time.Time { return now },
		refresh: interfaceAddrsTTL,
	}
	assert.False(t, cold.contains(netip.MustParseAddr("10.9.8.7")))
	coldErr = nil
	assert.True(t, cold.contains(netip.MustParseAddr("10.9.8.7")))
	assert.Equal(t, 2, coldCalls)
}

func TestClassifyAnInvalidAddressIsUnknown(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ClassUnknown, testClassifier()(netip.Addr{}))
	assert.Equal(t, ClassUnknown, ClassifyAddress(netip.Addr{}))
	assert.Equal(t, ClassLocal, ClassifyAddress(netip.MustParseAddr("::ffff:127.0.0.1")), "a mapped loopback address is loopback")
	assert.Equal(t, ClassPrivate, testClassifier()(netip.MustParseAddr("64:ff9b::a00:5")), "a NAT64 address classifies as the IPv4 address that it carries")
	assert.Equal(t, ClassLocal, testClassifier()(netip.MustParseAddr("64:ff9b::a09:807")), "a NAT64 spelling of an own interface address is LOCAL")
}

func TestEgressDialRefusesAnEmptyDestination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		host string
		port uint16
	}{
		{"", 80},
		{"[]", 80},
		{".", 80},
		{"example.com", 0},
	} {
		n := &fakeNet{}
		n.setAnswer("example.com", "93.184.216.34")
		_, class, err := dialUnpinned(newTestDialer(n), t.Context(), tc.host, tc.port)
		assert.Equal(t, "an empty destination", refusalOf(t, err).Reason, "%q:%d", tc.host, tc.port)
		assert.Equal(t, ClassUnknown, class)
		assert.Empty(t, n.lookups, "%q:%d", tc.host, tc.port)
		assert.Empty(t, n.dialed(), "%q:%d", tc.host, tc.port)
	}
}

// The dialer reads a host as a SOCKS5 client and Chromium spell it: an IPv6
// literal in brackets, a name with the root's trailing dot, and an address
// with a zone. It dials the address without its zone.
func TestEgressDialNormalizesTheHost(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("example.com.", "93.184.216.34")
	dialer := newTestDialer(n)
	for _, tc := range []struct {
		host   string
		dialed string
		class  AddressClass
	}{
		{"[::1]", "[::1]:8080", ClassLocal},
		{"::1%lo0", "[::1]:8080", ClassLocal},
		{"example.com.", "93.184.216.34:8080", ClassPublic},
		{"LOCALHOST.", "127.0.0.1:8080", ClassLocal},
	} {
		before := len(n.dialed())
		conn, class, err := dialUnpinned(dialer, t.Context(), tc.host, 8080)
		require.NoError(t, err, tc.host)
		_ = conn.Close()
		assert.Equal(t, tc.class, class, tc.host)
		assert.Equal(t, []string{tc.dialed}, n.dialed()[before:], tc.host)
	}
	assert.Equal(t, []string{"example.com."}, n.lookups, "DNS keeps the trailing dot and localhost never reaches DNS")
}

func TestEgressDialRefusesANameWithNoAddress(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("empty.example")
	_, class, err := dialUnpinned(newTestDialer(n), t.Context(), "empty.example", 443)
	assert.Equal(t, "no address of the host may be reached", refusalOf(t, err).Reason)
	assert.Equal(t, ClassUnknown, class)
	assert.Empty(t, n.dialed())
}

func TestEgressDialReportsAFailedLookup(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	_, class, err := dialUnpinned(newTestDialer(n), t.Context(), "missing.example", 443)
	require.Error(t, err)
	var dnsErr *net.DNSError
	require.ErrorAs(t, err, &dnsErr, "the resolver's error stays reachable")
	assert.Contains(t, err.Error(), "resolve missing.example")
	var refused *EgressRefusedError
	assert.False(t, errors.As(err, &refused), "a name that does not resolve is not a refusal")
	assert.Equal(t, ClassUnknown, class)
}

// An address whose class the classifier cannot state is never dialed: the
// dialer moves to the next address, and refuses a host that has no other.
func TestEgressDialSkipsAnAddressOfNoClass(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("mixed.example", "203.0.113.7", "93.184.216.34")
	n.setAnswer("unknown.example", "203.0.113.7")
	dialer := newTestDialer(n)
	classify := dialer.Classify
	dialer.Classify = func(addr netip.Addr) AddressClass {
		if addr == netip.MustParseAddr("203.0.113.7") {
			return ClassUnknown
		}
		return classify(addr)
	}
	conn, class, err := dialUnpinned(dialer, t.Context(), "mixed.example", 443)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, ClassPublic, class)
	assert.Equal(t, []string{"93.184.216.34:443"}, n.dialed())

	_, _, err = dialUnpinned(dialer, t.Context(), "unknown.example", 443)
	assert.Equal(t, "no address of the host may be reached", refusalOf(t, err).Reason)
	assert.Equal(t, []string{"93.184.216.34:443"}, n.dialed(), "nothing more was dialed")
}

// A connection that fails moves the dial to the next address; when every
// address fails, the dial returns the last failure, which is no refusal.
func TestEgressDialTriesTheNextAddressAfterAFailedConnection(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("flaky.example", "93.184.216.34", "93.184.216.35")
	n.setAnswer("down.example", "93.184.216.36", "93.184.216.37")
	dialer := newTestDialer(n)
	refusedAt := map[string]error{
		"93.184.216.34:443": errors.New("connection refused by .34"),
		"93.184.216.36:443": errors.New("connection refused by .36"),
		"93.184.216.37:443": errors.New("connection refused by .37"),
	}
	var attempts []string
	dialer.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		attempts = append(attempts, address)
		if err := refusedAt[address]; err != nil {
			return nil, err
		}
		return n.dial(ctx, network, address)
	}
	conn, class, err := dialUnpinned(dialer, t.Context(), "flaky.example", 443)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, ClassPublic, class)
	assert.Equal(t, []string{"93.184.216.34:443", "93.184.216.35:443"}, attempts)

	attempts = nil
	_, class, err = dialUnpinned(dialer, t.Context(), "down.example", 443)
	require.EqualError(t, err, "connection refused by .37")
	assert.Equal(t, ClassUnknown, class)
	assert.Equal(t, []string{"93.184.216.36:443", "93.184.216.37:443"}, attempts)
}

// egressTestPolicy refuses one name and one address.
type egressTestPolicy struct{}

func (egressTestPolicy) Check(host string, addr netip.Addr) error {
	if host == "blocked.example" {
		return &EgressRefusedError{Host: host, Reason: "blocked by the test"}
	}
	if addr == netip.MustParseAddr("93.184.216.99") {
		return &EgressRefusedError{Host: host, Reason: "a blocked address"}
	}
	return nil
}

// A dialer's own policy replaces the default policy, for the name and for
// each address.
func TestEgressDialUsesItsOwnPolicy(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("blocked.example", "93.184.216.34")
	n.setAnswer("bad-address.example", "93.184.216.99")
	dialer := newTestDialer(n)
	dialer.Policy = egressTestPolicy{}

	_, _, err := dialUnpinned(dialer, t.Context(), "blocked.example", 443)
	assert.Equal(t, "blocked by the test", refusalOf(t, err).Reason)
	assert.Empty(t, n.lookups, "the policy refuses the name before it resolves")
	_, _, err = dialUnpinned(dialer, t.Context(), "bad-address.example", 443)
	assert.Equal(t, "a blocked address", refusalOf(t, err).Reason)
	_, _, err = dialUnpinned(dialer, t.Context(), "93.184.216.99", 443)
	assert.Equal(t, "a blocked address", refusalOf(t, err).Reason)
	assert.Empty(t, n.dialed())

	// The default policy no longer applies: the metadata address is dialed.
	conn, _, err := dialUnpinned(dialer, t.Context(), "169.254.169.254", 80)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, []string{"169.254.169.254:80"}, n.dialed())
}

func TestEgressProxyListensOnce(t *testing.T) {
	t.Parallel()
	p := NewEgressProxy((&EgressDialer{}).Dial)
	t.Cleanup(func() { _ = p.Close() })
	url, err := p.Listen()
	require.NoError(t, err)
	_, err = p.Listen()
	require.EqualError(t, err, "the egress proxy is already listening")
	require.NoError(t, p.Close())
	require.NoError(t, p.Close(), "a second Close does nothing")
	requirePortRefuses(t, url)

	never := NewEgressProxy((&EgressDialer{}).Dial)
	require.NoError(t, never.Close(), "a proxy that never listened closes")
	_, err = never.Listen()
	require.EqualError(t, err, "the egress proxy is closed")
}

func TestEgressProxyPublishesOnlyOneConcurrentListener(t *testing.T) {
	t.Parallel()
	p := NewEgressProxy((&EgressDialer{}).Dial)
	t.Cleanup(func() { _ = p.Close() })
	slowListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = slowListener.Close() })
	started := make(chan struct{})
	release := make(chan struct{})
	finishBind := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finishBind)
	slowResult := make(chan error, 1)
	go func() {
		_, err := p.listenWith(func(string, string) (net.Listener, error) {
			close(started)
			<-release
			return slowListener, nil
		})
		slowResult <- err
	}()

	<-started
	url, err := p.Listen()
	require.NoError(t, err)
	finishBind()
	require.EqualError(t, <-slowResult, "the egress proxy is already listening")
	requirePortRefuses(t, "socks5://"+slowListener.Addr().String())
	require.NoError(t, p.Close())
	requirePortRefuses(t, url)
}

type temporaryAcceptListener struct {
	net.Listener
	retried chan struct{}
	calls   int
}

func (l *temporaryAcceptListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls == 1 {
		return nil, syscall.EMFILE
	}
	close(l.retried)
	return nil, net.ErrClosed
}

func TestEgressProxyRecoversFromATemporaryAcceptFailure(t *testing.T) {
	t.Parallel()
	p := NewEgressProxy((&EgressDialer{}).Dial)
	t.Cleanup(func() { _ = p.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	retried := make(chan struct{})
	p.serve(&temporaryAcceptListener{Listener: listener, retried: retried})
	select {
	case <-retried:
	default:
		t.Fatal("the server stopped before trying accept again")
	}
}

// The SOCKS5 server's destination reaches the dial only when it has a host and
// a port from 1 to 65535.
func TestEgressProxyRefusesADestinationThatDoesNotParse(t *testing.T) {
	t.Parallel()
	var dials atomic.Int32
	p := NewEgressProxy(func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
		dials.Add(1)
		return nil, EgressPin{Class: ClassUnknown}, errors.New("unreachable")
	})
	t.Cleanup(func() { _ = p.Close() })
	for address, message := range map[string]string{
		"example.com":       "parse the destination",
		"example.com:0":     "parse the port",
		"example.com:65536": "parse the port",
		"example.com:-1":    "parse the port",
		"example.com:http":  "parse the port",
	} {
		_, err := p.dialForSOCKS(t.Context(), "tcp", address)
		require.Error(t, err, address)
		assert.Contains(t, err.Error(), message, address)
	}
	assert.Zero(t, dials.Load(), "no destination that failed to parse was dialed")

	_, err := p.dialForSOCKS(t.Context(), "tcp", "[::1]:65535")
	require.EqualError(t, err, "unreachable", "the highest port reaches the dial")
	assert.Equal(t, int32(1), dials.Load())
}

// Concurrent first dials of one host that reach addresses of two classes pin
// one class: every dial that succeeds reached that class, and every other dial
// is refused and its connection closed.
func TestEgressProxyPinsOneClassUnderConcurrentFirstDials(t *testing.T) {
	t.Parallel()
	const dials = 16
	var next atomic.Int32
	start := make(chan struct{})
	var mu sync.Mutex
	var served []net.Conn
	p := NewEgressProxy(func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
		<-start
		client, server := net.Pipe()
		mu.Lock()
		served = append(served, server)
		mu.Unlock()
		if next.Add(1)%2 == 0 {
			return client, EgressPin{Class: ClassLocal}, nil
		}
		return client, EgressPin{Class: ClassPublic}, nil
	})
	t.Cleanup(func() { _ = p.Close() })
	type outcome struct {
		conn net.Conn
		err  error
	}
	results := make(chan outcome, dials)
	for range dials {
		go func() {
			conn, err := p.Dial(t.Context(), "[2001:db8::5]", 443)
			results <- outcome{conn, err}
		}()
	}
	close(start)
	pinned, ok := AddressClass(0), false
	succeeded := 0
	for range dials {
		got := <-results
		if got.err != nil {
			assert.Contains(t, refusalOf(t, got.err).Reason, "moved from")
			continue
		}
		succeeded++
		_ = got.conn.Close()
		if !ok {
			pinned, ok = p.HostClass("2001:db8::5")
			require.True(t, ok, "a dial that succeeded pinned the host, without its brackets")
		}
	}
	assert.Equal(t, dials/2, succeeded, "half of the dials reached the pinned class")
	class, _ := p.HostClass("[2001:DB8::5]")
	assert.Equal(t, pinned, class, "the pin never changes")
	// Each refused dial closed its connection before a byte passed.
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, served, dials)
	closed := 0
	for _, server := range served {
		_ = server.SetReadDeadline(time.Now().Add(egressTestWait))
		if _, err := server.Read(make([]byte, 1)); errors.Is(err, io.EOF) {
			closed++
		}
	}
	assert.Equal(t, dials, closed, "the test closed each success, and the proxy each refusal")
}

// A proxy function that fails fails the dial before anything is dialed; the
// function sees the destination as an https URL, whatever the port.
func TestEgressDialReportsAProxyFunctionThatFails(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	n.setAnswer("example.com", "93.184.216.34")
	dialer := newTestDialer(n)
	var asked []string
	broken := errors.New("invalid proxy URL in HTTPS_PROXY")
	dialer.ProxyFunc = func(target *url.URL) (*url.URL, error) {
		asked = append(asked, target.String())
		return nil, broken
	}
	_, class, err := dialUnpinned(dialer, t.Context(), "example.com", 80)
	require.ErrorIs(t, err, broken)
	assert.Contains(t, err.Error(), "pick the proxy of example.com:80")
	assert.Equal(t, ClassUnknown, class)
	assert.Equal(t, []string{"https://example.com:80"}, asked)
	assert.Empty(t, n.lookups)
	assert.Empty(t, n.dialed())

	// A literal address and a function that picks no proxy dial directly.
	dialer.ProxyFunc = func(*url.URL) (*url.URL, error) { return nil, nil }
	conn, class, err := dialUnpinned(dialer, t.Context(), "[2001:db8::7]", 443)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, ClassPublic, class)
	assert.Equal(t, []string{"[2001:db8::7]:443"}, n.dialed())
}

// Zoned NAT64 and zoned IPv4-mapped IPv6 addresses must be canonicalized before
// checking policy and classifying, so a zone cannot bypass link-local/metadata rules.
func TestEgressDialRefusesZonedNAT64AndMappedAddresses(t *testing.T) {
	t.Parallel()
	for _, literal := range []string{
		"64:ff9b::169.254.169.254%eth0",
		"64:ff9b::a9fe:a9fe%lo0",
		"::ffff:169.254.169.254%eth0",
		"64:ff9b::0.0.0.0%eth0",
	} {
		n := &fakeNet{}
		_, _, err := dialUnpinned(newTestDialer(n), t.Context(), literal, 80)
		requireRefused(t, err)
		assert.Empty(t, n.dialed(), literal)
		assert.Equal(t, ClassPublic, ClassifyAddress(netip.MustParseAddr("93.184.216.34")))
	}
	assert.Equal(t, ClassLocal, testClassifier()(netip.MustParseAddr("64:ff9b::127.0.0.1%lo0")))
}

// NAT64-wrapped loopback must populate peer.LoopbackAddress and pin it.
func TestEgressDialPinsNAT64LoopbackAddress(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	dialer := newTestDialer(n)
	conn, peer, err := dialer.Dial(t.Context(), "64:ff9b::127.0.0.1", 8080, EgressPin{})
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, ClassLocal, peer.Class)
	assert.Equal(t, netip.MustParseAddr("127.0.0.1"), peer.LoopbackAddress, "NAT64 loopback must record its canonical IPv4 loopback address")

	p := NewEgressProxy(dialer.Dial)
	t.Cleanup(func() { _ = p.Close() })
	conn2, err := p.Dial(t.Context(), "64:ff9b::127.0.0.1", 8080)
	require.NoError(t, err)
	_ = conn2.Close()
	assert.Equal(t, "127.0.0.1", p.LoopbackAddress("http://[64:ff9b::127.0.0.1]:8080/"))
}

// Direct EgressProxy.Dial must reject closed proxies, cancel in-flight dials on
// Close, and close returned connections when Close runs.
func TestEgressProxyDirectDialRespectsCloseAndTracksConns(t *testing.T) {
	t.Parallel()
	// 1. Dial after Close fails immediately without invoking underlying dialer.
	var dialed atomic.Int32
	closedProxy := NewEgressProxy(func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
		dialed.Add(1)
		return nil, EgressPin{}, errors.New("should not dial")
	})
	require.NoError(t, closedProxy.Close())
	_, err := closedProxy.Dial(t.Context(), "example.com", 443)
	require.Error(t, err)
	assert.Zero(t, dialed.Load(), "closed proxy must not invoke dialer")

	// 2. Direct Dial tracks returned conn so Close closes it.
	synctest.Test(t, func(t *testing.T) {
		local, remote := net.Pipe()
		defer func() { _ = remote.Close() }()
		p := NewEgressProxy(func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
			return local, EgressPin{Class: ClassLocal}, nil
		})
		conn, err := p.Dial(t.Context(), "localhost", 5173)
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		readErr := make(chan error, 1)
		go func() {
			_, rerr := conn.Read(make([]byte, 1))
			readErr <- rerr
		}()
		synctest.Wait()
		require.NoError(t, p.Close())
		synctest.Wait()
		select {
		case rerr := <-readErr:
			assert.Error(t, rerr)
		default:
			t.Fatal("EgressProxy.Close left a direct Dial connection open")
		}
	})

	// 3. In-flight direct Dial context is canceled when Close runs.
	dialStarted := make(chan struct{})
	dialErrCh := make(chan error, 1)
	p := NewEgressProxy(func(ctx context.Context, _ string, _ uint16, _ EgressPin) (net.Conn, EgressPin, error) {
		close(dialStarted)
		<-ctx.Done()
		return nil, EgressPin{}, ctx.Err()
	})
	go func() {
		_, derr := p.Dial(t.Context(), "example.com", 443)
		dialErrCh <- derr
	}()
	<-dialStarted
	require.NoError(t, p.Close())
	select {
	case derr := <-dialErrCh:
		require.ErrorIs(t, derr, context.Canceled)
	case <-time.After(egressTestWait):
		t.Fatal("EgressProxy.Close did not cancel in-flight direct Dial")
	}
}

// ClassLocal IP literals must skip ProxyFunc, and equivalent IPv6 literal
// spellings must share one pinKey.
func TestEgressDialSkipsProxyForClassLocalLiteralsAndCanonicalizesPinKey(t *testing.T) {
	t.Parallel()
	n := &fakeNet{}
	dialer := newTestDialer(n)
	var proxyCalled bool
	dialer.ProxyFunc = func(*url.URL) (*url.URL, error) {
		proxyCalled = true
		return url.Parse("http://proxy.example:8080")
	}
	for _, literal := range []string{"127.0.0.2", "::ffff:127.0.0.1", ownInterface} {
		conn, class, err := dialUnpinned(dialer, t.Context(), literal, 8080)
		require.NoError(t, err, literal)
		_ = conn.Close()
		assert.Equal(t, ClassLocal, class, literal)
	}
	assert.False(t, proxyCalled, "ClassLocal IP literals must bypass HTTP ProxyFunc")

	assert.Equal(t, "::1", pinKey("0:0:0:0:0:0:0:1"))
	assert.Equal(t, "::1", pinKey("[0:0:0:0:0:0:0:1]"))
	assert.Equal(t, "127.0.0.1", pinKey("::ffff:127.0.0.1"))
}
