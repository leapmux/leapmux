package browser

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http/httpproxy"
)

// fakeConnectProxy answers CONNECT requests with a fixed status and records
// each request line and its Proxy-Authorization header.
type fakeConnectProxy struct {
	listener net.Listener
	status   int
	mu       sync.Mutex
	requests []string
	auths    []string
}

func newFakeConnectProxy(t *testing.T, status int) *fakeConnectProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	f := &fakeConnectProxy{listener: listener, status: status}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeConnectProxy) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, req.Method+" "+req.Host)
	f.auths = append(f.auths, req.Header.Get("Proxy-Authorization"))
	f.mu.Unlock()
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\n\r\n", f.status, http.StatusText(f.status))
	if f.status/100 == 2 {
		_, _ = io.WriteString(conn, "tunneled")
	}
}

func (f *fakeConnectProxy) seen() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...), append([]string(nil), f.auths...)
}

func proxyFuncFor(t *testing.T, proxyAddr string) func(*url.URL) (*url.URL, error) {
	t.Helper()
	cfg := &httpproxy.Config{
		HTTPProxy:  "http://user:secret@" + proxyAddr,
		HTTPSProxy: "http://user:secret@" + proxyAddr,
		NoProxy:    "localhost",
	}
	return cfg.ProxyFunc()
}

func TestEgressDialTunnelsAPublicNameThroughTheProxy(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusOK)
	n := &fakeNet{}
	dialer := newTestDialer(n)
	dialer.DialContext = (&net.Dialer{}).DialContext
	dialer.ProxyFunc = proxyFuncFor(t, fake.listener.Addr().String())

	conn, class, err := dialUnpinned(dialer, t.Context(), "example.com", 443)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	assert.Equal(t, ClassPublic, class)
	got, err := io.ReadAll(conn)
	require.NoError(t, err)
	assert.Equal(t, "tunneled", string(got), "bytes after the answer reach the caller")
	requests, auths := fake.seen()
	assert.Equal(t, []string{"CONNECT example.com:443"}, requests)
	assert.Equal(t, []string{"Basic " + base64.StdEncoding.EncodeToString([]byte("user:secret"))}, auths)
	assert.Empty(t, n.lookups, "the proxy resolves the name")
}

func TestEgressDialSkipsTheProxyForNoProxyHosts(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusOK)
	n := &fakeNet{}
	dialer := newTestDialer(n)
	dialer.ProxyFunc = proxyFuncFor(t, fake.listener.Addr().String())

	conn, class, err := dialUnpinned(dialer, t.Context(), "localhost", 5173)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, ClassLocal, class)
	requests, _ := fake.seen()
	assert.Empty(t, requests)
	assert.NotEmpty(t, n.dialed())
}

func TestEgressDialUsesAnHTTPOnlyProxy(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusOK)
	n := &fakeNet{}
	dialer := newTestDialer(n)
	dialer.DialContext = (&net.Dialer{}).DialContext
	dialer.ProxyFunc = (&httpproxy.Config{HTTPProxy: "http://" + fake.listener.Addr().String()}).ProxyFunc()

	conn, class, err := dialUnpinned(dialer, t.Context(), "example.test", 80)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	assert.Equal(t, ClassPublic, class)
	requests, _ := fake.seen()
	assert.Equal(t, []string{"CONNECT example.test:80"}, requests)
	assert.Empty(t, n.lookups)
}

func TestEgressDialRefusesBeforeTheProxySeesAnything(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusOK)
	dialer := newTestDialer(&fakeNet{})
	dialer.ProxyFunc = proxyFuncFor(t, fake.listener.Addr().String())
	for _, host := range []string{"169.254.169.254", "metadata.google.internal"} {
		_, _, err := dialUnpinned(dialer, t.Context(), host, 80)
		requireRefused(t, err)
	}
	requests, _ := fake.seen()
	assert.Empty(t, requests)
}

func TestEgressDialReportsAProxyThatRefusesCONNECT(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusForbidden)
	dialer := newTestDialer(&fakeNet{})
	dialer.DialContext = (&net.Dialer{}).DialContext
	dialer.ProxyFunc = proxyFuncFor(t, fake.listener.Addr().String())

	_, _, err := dialUnpinned(dialer, t.Context(), "example.com", 80)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")
	assert.Contains(t, err.Error(), "CONNECT example.com:80")
	assert.Contains(t, err.Error(), "port 443 only")
	assert.NotContains(t, err.Error(), "secret", "the proxy's password never reaches a message")
}

// The context's end during the CONNECT handshake closes the connection to
// the proxy, so the read that waits for the proxy's answer returns at once
// with the context's error.
func TestEgressDialConnectEndsWithTheContext(t *testing.T) {
	t.Parallel()
	// A proxy that reads the CONNECT, reports it, and never answers.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	requested := make(chan struct{}, 1)
	proxyClosed := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
					return
				}
				requested <- struct{}{}
				_, _ = io.Copy(io.Discard, conn)
				proxyClosed <- struct{}{}
			}()
		}
	}()
	dialer := newTestDialer(&fakeNet{})
	dialer.DialContext = (&net.Dialer{}).DialContext
	dialer.ProxyFunc = proxyFuncFor(t, listener.Addr().String())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		conn, _, err := dialUnpinned(dialer, ctx, "example.com", 443)
		if conn != nil {
			_ = conn.Close()
		}
		done <- err
	}()
	select {
	case <-requested:
	case <-time.After(egressTestWait):
		t.Fatal("the CONNECT never reached the proxy")
	}
	cancel()
	select {
	case err := <-done:
		assert.Equal(t, context.Canceled, err, "the context's error, not the read's")
	case <-time.After(egressTestWait):
		t.Fatal("the dial did not end with its context")
	}
	select {
	case <-proxyClosed:
	case <-time.After(egressTestWait):
		t.Fatal("the dial left its connection to the proxy open")
	}
}

// A dial whose context ended before it began reaches no proxy.
func TestEgressDialConnectWithAnEndedContextReachesNoProxy(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusOK)
	dialer := newTestDialer(&fakeNet{})
	dialer.DialContext = (&net.Dialer{}).DialContext
	dialer.ProxyFunc = proxyFuncFor(t, fake.listener.Addr().String())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := dialUnpinned(dialer, ctx, "example.com", 443)
	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), "reach the proxy http://user:xxxxx@")
	requests, _ := fake.seen()
	assert.Empty(t, requests)
}

// connectTestDialer records each address that dialConnect dials, and fails
// it.
type connectTestDialer struct {
	mu        sync.Mutex
	addresses []string
}

func (r *connectTestDialer) dial(_ context.Context, address string) (net.Conn, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addresses = append(r.addresses, address)
	return nil, errors.New("no route to the proxy")
}

func (r *connectTestDialer) dialed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.addresses...)
}

// connectTestDialTCP is dialConnect's TCP dial, as the egress dialer gives
// it.
func connectTestDialTCP(ctx context.Context, address string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", address)
}

func TestDialConnectDefaultsThePortOfTheProxysScheme(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"http://proxy.example":         "proxy.example:80",
		"https://proxy.example":        "proxy.example:443",
		"http://proxy.example:3128":    "proxy.example:3128",
		"https://u:p@proxy.example":    "proxy.example:443",
		"http://[2001:db8::1]":         "[2001:db8::1]:80",
		"https://[2001:db8::1]:8443/x": "[2001:db8::1]:8443",
	} {
		proxyURL, err := url.Parse(raw)
		require.NoError(t, err)
		var dialer connectTestDialer
		_, err = dialConnect(t.Context(), dialer.dial, proxyURL, "example.com", 443)
		require.Error(t, err, raw)
		assert.Contains(t, err.Error(), "no route to the proxy", raw)
		assert.Equal(t, []string{want}, dialer.dialed(), raw)
	}
}

func TestDialConnectRefusesAProxyThatIsNotHTTP(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"socks5://user:secret@proxy.example:1080", "ftp://proxy.example"} {
		proxyURL, err := url.Parse(raw)
		require.NoError(t, err)
		var dialer connectTestDialer
		_, err = dialConnect(t.Context(), dialer.dial, proxyURL, "example.com", 443)
		require.Error(t, err, raw)
		assert.Contains(t, err.Error(), "supports http and https proxies only", raw)
		assert.Contains(t, err.Error(), fmt.Sprintf("%q", proxyURL.Scheme), raw)
		assert.NotContains(t, err.Error(), "secret", "the message redacts the password")
		assert.Empty(t, dialer.dialed(), "%s: nothing is dialed", raw)
	}
}

// An https proxy is reached over TLS, which verifies the proxy's certificate:
// a proxy whose certificate the system does not trust is refused, and the
// CONNECT never reaches it.
func TestDialConnectRefusesAnHTTPSProxyThatTheSystemDoesNotTrust(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	// The server logs the handshake that the dial refuses; the test reads the
	// dial's error instead.
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	proxyURL, err := url.Parse("https://user:secret@" + server.Listener.Addr().String())
	require.NoError(t, err)
	_, err = dialConnect(t.Context(), connectTestDialTCP, proxyURL, "example.com", 443)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TLS with the proxy https://user:xxxxx@"+server.Listener.Addr().String())
	assert.NotContains(t, err.Error(), "secret")
	assert.Zero(t, requests.Load())
}

func TestDialConnectSendsTheCredentialsOfTheProxyURL(t *testing.T) {
	t.Parallel()
	fake := newFakeConnectProxy(t, http.StatusOK)
	addr := fake.listener.Addr().String()
	for _, raw := range []string{"http://" + addr, "http://ada@" + addr, "http://ada:p%40ss@" + addr} {
		proxyURL, err := url.Parse(raw)
		require.NoError(t, err)
		conn, err := dialConnect(t.Context(), connectTestDialTCP, proxyURL, "example.com", 443)
		require.NoError(t, err, raw)
		_ = conn.Close()
	}
	_, auths := fake.seen()
	assert.Equal(t, []string{
		"",
		"Basic " + base64.StdEncoding.EncodeToString([]byte("ada:")),
		"Basic " + base64.StdEncoding.EncodeToString([]byte("ada:p@ss")),
	}, auths, "no user information sends no header, and the password is decoded")
}

func TestDialConnectAcceptsOnlyASuccessfulAnswer(t *testing.T) {
	t.Parallel()
	for status, ok := range map[int]bool{
		199:                          false,
		http.StatusOK:                true,
		299:                          true,
		http.StatusMultipleChoices:   false,
		http.StatusProxyAuthRequired: false,
		http.StatusBadGateway:        false,
	} {
		fake := newFakeConnectProxy(t, status)
		proxyURL, err := url.Parse("http://" + fake.listener.Addr().String())
		require.NoError(t, err)
		conn, err := dialConnect(t.Context(), connectTestDialTCP, proxyURL, "example.com", 8080)
		if ok {
			require.NoError(t, err, status)
			_ = conn.Close()
			continue
		}
		require.Error(t, err, status)
		assert.Contains(t, err.Error(), strconv.Itoa(status), status)
		assert.Contains(t, err.Error(), "CONNECT example.com:8080", status)
	}
}

func TestDialConnectReportsAProxyThatClosesWithoutAnswering(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_, _ = http.ReadRequest(bufio.NewReader(conn))
		_ = conn.Close()
	}()
	proxyURL, err := url.Parse("http://user:secret@" + listener.Addr().String())
	require.NoError(t, err)
	_, err = dialConnect(t.Context(), connectTestDialTCP, proxyURL, "example.com", 443)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read the proxy http://user:xxxxx@"+listener.Addr().String()+"'s answer to CONNECT example.com:443")
	assert.NotErrorIs(t, err, context.Canceled)
}

// The tunnel's first bytes can arrive with the proxy's answer, in the
// reader's buffer: the connection that the dial returns reads them first,
// then the rest of the stream.
func TestDialConnectKeepsTheBytesThatArriveWithTheAnswer(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	proxyDone := make(chan error, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(server))
		if err != nil {
			proxyDone <- err
			return
		}
		if req.Method != http.MethodConnect || req.Host != "example.com:443" {
			proxyDone <- fmt.Errorf("the proxy got %s %s", req.Method, req.Host)
			return
		}
		// One write, so the dial's reader buffers the tunnel's first bytes.
		if _, err := io.WriteString(server, "HTTP/1.1 200 Connection established\r\n\r\nfirst-bytes"); err != nil {
			proxyDone <- err
			return
		}
		_, err = io.WriteString(server, "|later")
		proxyDone <- err
	}()
	proxyURL, err := url.Parse("http://proxy.example")
	require.NoError(t, err)
	conn, err := dialConnect(t.Context(), func(context.Context, string) (net.Conn, error) { return client, nil }, proxyURL, "example.com", 443)
	require.NoError(t, err)
	assert.IsType(t, &bufferedConn{}, conn)
	got := make([]byte, len("first-bytes|later"))
	_, err = io.ReadFull(conn, got)
	require.NoError(t, err)
	assert.Equal(t, "first-bytes|later", string(got))
	require.NoError(t, <-proxyDone)
}

type connectHalfCloseProbe struct {
	net.Conn
	closeWrites int
}

func (p *connectHalfCloseProbe) CloseWrite() error {
	p.closeWrites++
	return nil
}

func TestDialConnectPreservesBufferedStreamAndHalfClose(t *testing.T) {
	t.Parallel()
	for _, headers := range []string{"", "Content-Length: 1\r\n"} {
		t.Run(fmt.Sprintf("framing header present %t", headers != ""), func(t *testing.T) {
			const greeting = "hello"
			client, server := net.Pipe()
			t.Cleanup(func() { _ = client.Close() })
			t.Cleanup(func() { _ = server.Close() })
			proxy := &connectHalfCloseProbe{Conn: client}
			proxyDone := make(chan error, 1)
			go func() {
				defer func() { _ = server.Close() }()
				if _, err := http.ReadRequest(bufio.NewReader(server)); err != nil {
					proxyDone <- err
					return
				}
				_, err := io.WriteString(server, "HTTP/1.1 200 Connection established\r\n"+headers+"\r\n"+greeting)
				proxyDone <- err
			}()
			proxyURL, err := url.Parse("http://proxy.example")
			require.NoError(t, err)
			conn, err := dialConnect(t.Context(), func(context.Context, string) (net.Conn, error) { return proxy, nil }, proxyURL, "example.test", 443)
			require.NoError(t, err)
			got, err := io.ReadAll(conn)
			require.NoError(t, err)
			assert.Equal(t, greeting, string(got))
			require.NoError(t, <-proxyDone)

			closer, ok := conn.(interface{ CloseWrite() error })
			require.True(t, ok, "the buffered connection preserves the socket's write half-close")
			require.NoError(t, closer.CloseWrite())
			assert.Equal(t, 1, proxy.closeWrites)
		})
	}
}
