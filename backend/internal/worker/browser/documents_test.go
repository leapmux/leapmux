package browser

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"

	"github.com/leapmux/leapmux/generated/contracts"
)

func TestDocumentStoreAndOfflineEgressProxyViaSOCKS5(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	tabDir, err := TabDir(dataDir, TabDirDocuments, "tab-off-1")
	require.NoError(t, err)
	docDir, err := ChildDir(tabDir, "doc-abc123")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(docDir, 0o700))
	require.NoError(t, StageDocument(docDir, "text/html; charset=utf-8", []byte("<!doctype html><h1>Offline</h1>")))

	// Also stage a document under a DIFFERENT tab to confirm cross-tab isolation.
	otherTabDir, err := TabDir(dataDir, TabDirDocuments, "tab-off-2")
	require.NoError(t, err)
	otherDocDir, err := ChildDir(otherTabDir, "doc-other")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(otherDocDir, 0o700))
	require.NoError(t, StageDocument(otherDocDir, "text/html; charset=utf-8", []byte("<h1>Other</h1>")))

	store, err := NewDocumentStore(dataDir, "tab-off-1")
	require.NoError(t, err)
	assert.True(t, store.Has("doc-abc123"))
	assert.False(t, store.Has("doc-other"), "cross-tab doc must not be visible")
	assert.False(t, store.Has("../tab-off-2/doc-other"), "path traversal must be rejected")

	// Offline proxy: dial function must NEVER be called for any host.
	dialCalled := false
	neverDial := func(context.Context, string, uint16, EgressPin) (net.Conn, EgressPin, error) {
		dialCalled = true
		return nil, EgressPin{}, fmt.Errorf("unexpected external dial")
	}
	offlineProxy := NewEgressProxy(neverDial, WithOffline(store))
	t.Cleanup(func() { _ = offlineProxy.Close() })
	proxyURLText, err := offlineProxy.Listen()
	require.NoError(t, err)
	parsedProxy, err := url.Parse(proxyURLText)
	require.NoError(t, err)
	socksDialer, err := proxy.SOCKS5("tcp", parsedProxy.Host, nil, proxy.Direct)
	require.NoError(t, err)

	// 1. Staged document served through real go-socks5 listener on port 80.
	conn, err := socksDialer.Dial("tcp", "doc-abc123"+OfflineDocumentHostSuffix+":80")
	require.NoError(t, err)
	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: doc-abc123"+OfflineDocumentHostSuffix+"\r\nConnection: close\r\n\r\n")
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	_ = conn.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/html; charset=utf-8", resp.Header.Get("Content-Type"))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	assert.Equal(t, OfflineDocumentCSP, resp.Header.Get("Content-Security-Policy"))
	assert.Equal(t, "<!doctype html><h1>Offline</h1>", string(body))

	// 2. Subpath / traversal over HTTP returns 404 without leaking files.
	conn2, err := socksDialer.Dial("tcp", "doc-abc123"+OfflineDocumentHostSuffix+":80")
	require.NoError(t, err)
	_, err = io.WriteString(conn2, "GET /../meta.json HTTP/1.1\r\nHost: doc-abc123"+OfflineDocumentHostSuffix+"\r\nConnection: close\r\n\r\n")
	require.NoError(t, err)
	resp2, err := http.ReadResponse(bufio.NewReader(conn2), &http.Request{Method: http.MethodGet})
	require.NoError(t, err)
	_ = resp2.Body.Close()
	_ = conn2.Close()
	assert.Equal(t, http.StatusNotFound, resp2.StatusCode)

	// 3. Offline proxy refuses cross-tab doc, unknown doc, non-80 port, loopback, LAN, public hosts.
	refusedTargets := []struct {
		host string
		port uint16
	}{
		{"doc-other" + OfflineDocumentHostSuffix, 80},
		{"doc-unknown" + OfflineDocumentHostSuffix, 80},
		{"doc-abc123" + OfflineDocumentHostSuffix, 443},
		{"doc-abc123" + OfflineDocumentHostSuffix, 8080},
		{"127.0.0.1", 80},
		{"::1", 80},
		{"localhost", 5173},
		{"192.168.1.10", 80},
		{"example.com", 443},
	}
	for _, tc := range refusedTargets {
		_, err := offlineProxy.Dial(t.Context(), tc.host, tc.port)
		var refused *EgressRefusedError
		require.ErrorAs(t, err, &refused, "expected refusal for %s:%d", tc.host, tc.port)
	}
	assert.False(t, dialCalled, "offline proxy must never invoke underlying dialer")

	// 4. Offline proxy with a nil store refuses staged documents and external hosts alike.
	offlineNoStore := NewEgressProxy(neverDial, WithOffline(nil))
	t.Cleanup(func() { _ = offlineNoStore.Close() })
	for _, target := range []struct {
		host string
		port uint16
	}{
		{"doc-abc123" + OfflineDocumentHostSuffix, 80},
		{"example.com", 443},
	} {
		_, err := offlineNoStore.Dial(t.Context(), target.host, target.port)
		var refused *EgressRefusedError
		require.ErrorAs(t, err, &refused, "offline proxy with nil store must refuse %s:%d", target.host, target.port)
	}

	// 5. Non-offline proxy MUST unconditionally refuse every reserved offline document host suffix.
	onlineProxy := NewEgressProxy(neverDial)
	t.Cleanup(func() { _ = onlineProxy.Close() })
	var reservedHosts []string
	for _, suffix := range contracts.BrowserOfflineDocumentReservedHostSuffixes {
		reservedHosts = append(reservedHosts, "doc-abc123"+suffix)
	}
	reservedHosts = append(reservedHosts, "a.b"+OfflineDocumentHostSuffix)
	for _, host := range reservedHosts {
		_, err := onlineProxy.Dial(t.Context(), host, 80)
		var refused *EgressRefusedError
		require.ErrorAs(t, err, &refused, "online proxy must refuse %s", host)
	}
	assert.False(t, dialCalled, "online proxy must refuse synthetic doc hosts before dialing")

	// 6. removeDeadTabDirs sweeps TabDirDocuments for tabs not in live set.
	removeDeadTabDirs(dataDir, map[string]struct{}{"tab-off-1": {}})
	assert.DirExists(t, filepath.Join(dataDir, "browser", "documents", "tab-off-1"))
	assert.NoDirExists(t, filepath.Join(dataDir, "browser", "documents", "tab-off-2"))
}

func TestDocumentStoreHeadContentLengthAndLazyBodyRead(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	tabDir, err := TabDir(dataDir, TabDirDocuments, "tab-head")
	require.NoError(t, err)
	docDir, err := ChildDir(tabDir, "doc-head1")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(docDir, 0o700))
	payload := []byte("<!doctype html><h1>Exact Length Body</h1>")
	require.NoError(t, StageDocument(docDir, "text/html; charset=utf-8", payload))

	store, err := NewDocumentStore(dataDir, "tab-head")
	require.NoError(t, err)

	// HEAD / returns exact Content-Length matching the staged document body with empty response body.
	conn, err := store.ServeConn("doc-head1")
	require.NoError(t, err)
	_, err = io.WriteString(conn, "HEAD / HTTP/1.1\r\nHost: doc-head1"+OfflineDocumentHostSuffix+"\r\nConnection: close\r\n\r\n")
	require.NoError(t, err)
	headResp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodHead})
	require.NoError(t, err)
	headBody, err := io.ReadAll(headResp.Body)
	require.NoError(t, err)
	_ = headResp.Body.Close()
	_ = conn.Close()
	assert.Equal(t, http.StatusOK, headResp.StatusCode)
	assert.Equal(t, int64(len(payload)), headResp.ContentLength)
	assert.Equal(t, fmt.Sprintf("%d", len(payload)), headResp.Header.Get("Content-Length"))
	assert.Empty(t, headBody)

	// 404 (/favicon.ico) and 405 (POST /) never read bodyPath: passing a directory
	// as bodyPath would fail os.ReadFile if touched, yet both respond cleanly.
	dirAsBody := t.TempDir()
	for _, tc := range []struct {
		name     string
		req      string
		method   string
		wantCode int
	}{
		{"favicon 404", "GET /favicon.ico HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", http.MethodGet, http.StatusNotFound},
		{"post 405", "POST / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", http.MethodPost, http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			go serveDocumentHTTP(server, "text/html; charset=utf-8", dirAsBody)
			_, writeErr := io.WriteString(client, tc.req)
			require.NoError(t, writeErr)
			resp, readErr := http.ReadResponse(bufio.NewReader(client), &http.Request{Method: tc.method})
			require.NoError(t, readErr)
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			_ = client.Close()
			assert.Equal(t, tc.wantCode, resp.StatusCode)
		})
	}
}

// Half-closing an offline document connection before completing HTTP headers
// must unblock serveDocumentHTTP promptly instead of waiting 30s, while
// half-closing after a complete HTTP request must still deliver the response.
func TestDocumentPipeConnCloseWriteUnblocksHalfClosedRequests(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	tabDir, err := TabDir(dataDir, TabDirDocuments, "tab-halfclose")
	require.NoError(t, err)
	docDir, err := ChildDir(tabDir, "doc-hc1")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(docDir, 0o700))
	require.NoError(t, StageDocument(docDir, "text/html; charset=utf-8", []byte("<h1>OK</h1>")))

	store, err := NewDocumentStore(dataDir, "tab-halfclose")
	require.NoError(t, err)

	// 1. Incomplete headers followed by CloseWrite must yield EOF promptly.
	conn, err := store.ServeConn("doc-hc1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	cw, ok := conn.(interface{ CloseWrite() error })
	require.True(t, ok, "documentPipeConn must implement CloseWrite")
	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\n")
	require.NoError(t, err)
	require.NoError(t, cw.CloseWrite())

	readDone := make(chan error, 1)
	go func() {
		_, rerr := conn.Read(make([]byte, 16))
		readDone <- rerr
	}()
	select {
	case rerr := <-readDone:
		assert.Error(t, rerr)
	case <-t.Context().Done():
		t.Fatal("context ended")
	case <-time.After(2 * time.Second):
		t.Fatal("documentPipeConn hung after CloseWrite on incomplete headers")
	}

	// 2. Complete request followed by CloseWrite must still return the full response.
	conn2, err := store.ServeConn("doc-hc1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn2.Close() })
	_, err = io.WriteString(conn2, "GET / HTTP/1.1\r\nHost: doc-hc1"+OfflineDocumentHostSuffix+"\r\nConnection: close\r\n\r\n")
	require.NoError(t, err)
	require.NoError(t, conn2.(interface{ CloseWrite() error }).CloseWrite())
	resp, err := http.ReadResponse(bufio.NewReader(conn2), &http.Request{Method: http.MethodGet})
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "<h1>OK</h1>", string(body))
}
