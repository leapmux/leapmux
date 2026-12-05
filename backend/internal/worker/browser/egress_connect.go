package browser

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// connectTimeout limits the CONNECT handshake with an HTTP proxy.
const connectTimeout = 10 * time.Second

// dialConnect opens a tunnel to host:port through the HTTP proxy at proxyURL
// with an HTTP CONNECT, as the Worker's other egress reaches the network
// through HTTPS_PROXY and HTTP_PROXY. No other backend code speaks CONNECT,
// because net/http handles it internally for its own requests only.
//
// An https:// proxy is reached over TLS. The user information of the proxy URL
// becomes a Proxy-Authorization: Basic header. A status other than 2xx fails
// with a message that gives the status and the common cause: many proxies
// (Squid's default among them) allow CONNECT to port 443 only.
func dialConnect(ctx context.Context, dialTCP func(context.Context, string) (net.Conn, error), proxyURL *url.URL, host string, port uint16) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if proxyURL.Port() == "" {
		switch proxyURL.Scheme {
		case "https":
			proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
		default:
			proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "80")
		}
	}
	switch proxyURL.Scheme {
	case "http", "https":
	default:
		return nil, fmt.Errorf("the proxy %s uses the scheme %q; the browser supports http and https proxies only", proxyURL.Redacted(), proxyURL.Scheme)
	}

	conn, err := dialTCP(ctx, proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("reach the proxy %s: %w", proxyURL.Redacted(), err)
	}
	if proxyURL.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname(), MinVersion: tls.VersionTLS12})
		handshakeCtx, cancel := context.WithTimeout(ctx, connectTimeout)
		err := tlsConn.HandshakeContext(handshakeCtx)
		cancel()
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS with the proxy %s: %w", proxyURL.Redacted(), err)
		}
		conn = tlsConn
	}

	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	deadline := time.Now().Add(connectTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	// Close the connection when ctx ends during the handshake, so a write or a
	// read that waits on the proxy returns.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: http.Header{},
	}
	if user := proxyURL.User; user != nil {
		password, _ := user.Password()
		credential := base64.StdEncoding.EncodeToString([]byte(user.Username() + ":" + password))
		req.Header.Set("Proxy-Authorization", "Basic "+credential)
	}
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, contextOr(ctx, fmt.Errorf("send CONNECT %s to the proxy %s: %w", target, proxyURL.Redacted(), err))
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		_ = conn.Close()
		return nil, contextOr(ctx, fmt.Errorf("read the proxy %s's answer to CONNECT %s: %w", proxyURL.Redacted(), target, err))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = conn.Close()
		return nil, fmt.Errorf("the proxy %s answered CONNECT %s with %q; many proxies allow CONNECT to port 443 only", proxyURL.Redacted(), target, resp.Status)
	}
	// A successful CONNECT hands ownership of every byte after the headers
	// to the tunnel. Closing the HTTP body can consume those bytes.
	if !stop() {
		// ctx ended after the answer arrived, and the callback closed conn.
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

func contextOr(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

// bufferedConn reads first what the CONNECT reader already buffered past the
// proxy's answer, then the connection itself.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// CloseWrite forwards the socket's write half-close when it supports one.
func (c *bufferedConn) CloseWrite() error {
	return closeEgressWrite(c.Conn)
}

func closeEgressWrite(conn net.Conn) error {
	if writer, ok := conn.(interface{ CloseWrite() error }); ok {
		return writer.CloseWrite()
	}
	return nil
}
