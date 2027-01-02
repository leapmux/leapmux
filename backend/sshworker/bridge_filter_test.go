package sshworker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/sshworker/mux"
)

func TestBridgeProxyAllowlistAndHeaders(t *testing.T) {
	t.Parallel()

	type capturedReq struct {
		path    string
		host    string
		headers http.Header
	}

	var (
		mu       sync.Mutex
		captured []capturedReq
	)
	upstreamHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured = append(captured, capturedReq{
			path:    r.URL.Path,
			host:    r.Host,
			headers: r.Header.Clone(),
		})
		mu.Unlock()

		w.Header().Set("Set-Cookie", "leapmux_session=secret; HttpOnly")
		if hubtransport.IsWebSocketUpgrade(r) {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer func() { _ = conn.CloseNow() }()
			msgType, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			_ = conn.Write(r.Context(), msgType, append([]byte("echo:"), data...))
			_ = conn.Close(websocket.StatusNormalClosure, "done")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok:" + r.URL.Path))
	})

	upstreamSrv := hubtransporttest.NewServer(t, upstreamHandler)
	endpoint, err := hubtransport.New(upstreamSrv.URL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)

	proxy, err := NewBridgeProxy(BridgeProxyConfig{Endpoint: endpoint})
	require.NoError(t, err)
	t.Cleanup(func() { _ = proxy.Close() })

	proxySrv := hubtransporttest.NewServer(t, proxy)

	doReq := func(rawTarget string, hdrs map[string]string) *http.Response {
		t.Helper()
		// Build a request preserving raw path characters for traversal tests.
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+"/placeholder", nil)
		require.NoError(t, err)
		u, err := url.Parse(proxySrv.URL)
		require.NoError(t, err)
		u.Path = rawTarget
		u.RawPath = rawTarget
		req.URL = u
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	t.Run("permits each WorkerConnectorService RPC and the 3 delegation-token routes without bearer", func(t *testing.T) {
		// A call that the list of the bridge lacks fails only for a Worker over SSH, so this
		// test reads the calls from the protocol. A Worker over SSH gets its registration
		// key from the user, so no person approves a code for it.
		notOverTheBridge := []string{
			leapmuxv1connect.WorkerConnectorServiceRequestRegistrationApprovalProcedure,
			leapmuxv1connect.WorkerConnectorServicePollRegistrationApprovalProcedure,
		}
		workerRoutes := []string{
			"/worker/delegation-tokens/mint",
			"/worker/delegation-tokens/revoke",
			"/worker/delegation-tokens/renew",
		}
		connector := leapmuxv1.File_leapmux_v1_worker_proto.Services().ByName("WorkerConnectorService")
		require.NotNil(t, connector)
		for i := range connector.Methods().Len() {
			procedure := fmt.Sprintf("/%s/%s", connector.FullName(), connector.Methods().Get(i).Name())
			if slices.Contains(notOverTheBridge, procedure) {
				assert.NotContains(t, workerAuthRoutes, procedure)
				continue
			}
			workerRoutes = append(workerRoutes, procedure)
		}
		require.Greater(t, len(workerRoutes), 20)
		for _, route := range workerRoutes {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+route, nil)
			require.NoError(t, err)
			req.Header.Set("Cookie", "leapmux_session=hijack")
			req.Header.Set("Origin", "https://evil.example")
			req.Header.Set("X-Forwarded-For", "1.2.3.4")
			req.Header.Set("X-Real-IP", "1.2.3.4")
			req.Header.Set("Forwarded", "for=1.2.3.4")

			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err, "route=%s", route)
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode, "route=%s body=%s", route, string(body))
			assert.Empty(t, resp.Header.Values("Set-Cookie"), "Set-Cookie must be stripped for %s", route)

			mu.Lock()
			last := captured[len(captured)-1]
			mu.Unlock()
			assert.Equal(t, route, last.path)
			assert.Empty(t, last.headers.Get("Cookie"))
			assert.Empty(t, last.headers.Get("Origin"))
			assert.Empty(t, last.headers.Get("X-Forwarded-For"))
			assert.Empty(t, last.headers.Get("X-Real-IP"))
			assert.Empty(t, last.headers.Get("Forwarded"))
		}
	})

	t.Run("requires valid LeapMux bearer on hubrpc.Registry and ChannelService routes", func(t *testing.T) {
		bearerRoutes := []string{
			leapmuxv1connect.ChannelServiceGetWorkerHandshakeParamsProcedure,
			leapmuxv1connect.ChannelServiceOpenChannelProcedure,
			leapmuxv1connect.ChannelServiceCloseChannelProcedure,
		}
		for proc := range hubrpc.Registry {
			bearerRoutes = append(bearerRoutes, proc)
		}
		for _, route := range bearerRoutes {
			// Missing Authorization -> 403.
			reqNoAuth, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+route, nil)
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(reqNoAuth)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, "missing bearer must fail on %s", route)

			// Non-LeapMux bearer -> 403.
			reqForeign, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+route, nil)
			require.NoError(t, err)
			reqForeign.Header.Set("Authorization", "Bearer eyJnotleapmux")
			resp, err = http.DefaultClient.Do(reqForeign)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, "non-lmx bearer must fail on %s", route)

			// Valid LeapMux API or delegation bearer -> 200.
			reqValid, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+route, nil)
			require.NoError(t, err)
			reqValid.Header.Set("Authorization", "Bearer lmx_a01test_secret")
			resp, err = http.DefaultClient.Do(reqValid)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode, "valid lmx bearer must pass on %s", route)
		}
	})

	t.Run("unconditionally blocks AuthService, SshHostService, Admin, frontend assets, and traversal even with valid bearer", func(t *testing.T) {
		blocked := []string{
			"/leapmux.v1.AuthService/SetInitialSoloPassword",
			"/leapmux.v1.AuthService/Login",
			"/leapmux.v1.AuthService/Register",
			"/leapmux.v1.SshHostService/ListSshHosts",
			"/leapmux.v1.SshHostService/CreateSshHost",
			"/leapmux.v1.SshHostService/UpdateSshHost",
			"/leapmux.v1.SshHostService/DeleteSshHost",
			"/leapmux.v1.SshHostService/ConnectSshHost",
			"/leapmux.v1.SshHostService/DisconnectSshHost",
			"/leapmux.v1.SshHostService/TestSshHost",
			"/leapmux.v1.SshHostService/DiscoverSshConfigHosts",
			"/leapmux.v1.SshHostService/EnsureSshHost",
			"/leapmux.v1.AdminUserService/ListUsers",
			"/",
			"/index.html",
			"/assets/main.js",
			"/leapmux.v1.WorkerConnectorService/Register/",
			"//leapmux.v1.WorkerConnectorService/Register",
			"/leapmux.v1.WorkerConnectorService/../leapmux.v1.AuthService/SetInitialSoloPassword",
			"/leapmux.v1.WorkerConnectorService/%2e%2e/leapmux.v1.AuthService/Login",
			"/leapmux.v1.WorkerConnectorService%2fRegister",
		}
		for _, target := range blocked {
			resp := doReq(target, map[string]string{
				"Authorization": "Bearer lmx_a01test_secret",
				"Cookie":        "leapmux_session=admin",
			})
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, "blocked target %q must return 403", target)
		}
	})

	t.Run("proxies WebSocket upgrades over HTTP/1.1 with bearer enforcement on user/channel sockets", func(t *testing.T) {
		wsBase := "ws" + proxySrv.URL[len("http"):]

		// /ws/worker and /ws/worker-media work WITHOUT bearer.
		for _, workerWS := range []string{channelwire.WSRouteWorker, channelwire.WSRouteWorkerMedia} {
			conn, resp, err := websocket.Dial(context.Background(), wsBase+workerWS, nil)
			require.NoError(t, err, "worker ws route %s must succeed without bearer", workerWS)
			assert.Empty(t, resp.Header.Values("Set-Cookie"))
			require.NoError(t, conn.Write(context.Background(), websocket.MessageText, []byte("hello-worker")))
			_, got, err := conn.Read(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "echo:hello-worker", string(got))
			_ = conn.CloseNow()
		}

		// /ws/channel, /ws/channel-media, and /ws/userevents fail with 403 WITHOUT bearer, succeed WITH lmx_ bearer.
		for _, wsRoute := range []string{contracts.WSRouteChannel, contracts.WSRouteChannelMedia, contracts.WSRouteUserEvents} {
			_, failResp, err := websocket.Dial(context.Background(), wsBase+wsRoute, nil)
			require.Error(t, err)
			require.NotNil(t, failResp)
			assert.Equal(t, http.StatusForbidden, failResp.StatusCode, "ws route %s without bearer must be 403", wsRoute)

			c, okResp, err := websocket.Dial(context.Background(), wsBase+wsRoute, &websocket.DialOptions{
				HTTPHeader: http.Header{"Authorization": []string{"Bearer lmx_d01del_secret"}},
			})
			require.NoError(t, err, "ws route %s with bearer must succeed", wsRoute)
			assert.Empty(t, okResp.Header.Values("Set-Cookie"))
			require.NoError(t, c.Write(context.Background(), websocket.MessageText, []byte("ping")))
			_, reply, err := c.Read(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "echo:ping", string(reply))
			_ = c.CloseNow()
		}
	})
}

func TestBridgeProxyInProcessPipeOverMuxAndHTTPSRemoteHostRewrite(t *testing.T) {
	t.Parallel()

	t.Run("in-process DialPipe serves h2c RPC and HTTP/1.1 WebSocket over mux.Session", func(t *testing.T) {
		pipeCh := make(chan net.Conn, 8)
		pipeLn := &testChanListener{ch: pipeCh, closed: make(chan struct{})}
		t.Cleanup(func() { _ = pipeLn.Close() })

		pipeHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hubtransport.IsWebSocketUpgrade(r) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				_, msg, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				_ = conn.Write(r.Context(), websocket.MessageText, append([]byte("pipe-ws:"), msg...))
				_ = conn.Close(websocket.StatusNormalClosure, "ok")
				return
			}
			w.Header().Set("X-Upstream-Proto", r.Proto)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("pipe-rpc:" + r.URL.Path))
		})
		protocols := &http.Protocols{}
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		pipeSrv := &http.Server{Handler: pipeHandler, Protocols: protocols}
		go func() { _ = pipeSrv.Serve(pipeLn) }()
		t.Cleanup(func() { _ = pipeSrv.Close() })

		proxy, err := NewBridgeProxy(BridgeProxyConfig{
			DialPipe: func(_ context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				pipeCh <- c2
				return c1, nil
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = proxy.Close() })

		// Connect BridgeProxy to a mux.Session pair (local=proxy server IsServer=false, remote=bridge IsServer=true).
		a2bR, a2bW := io.Pipe()
		b2aR, b2aW := io.Pipe()
		localSess := mux.New(b2aR, a2bW, mux.Config{IsServer: false, Closer: a2bW})
		remoteSess := mux.New(a2bR, b2aW, mux.Config{IsServer: true, Closer: b2aW})
		t.Cleanup(func() {
			_ = localSess.Close()
			_ = remoteSess.Close()
			_ = a2bW.Close()
			_ = b2aW.Close()
			localSess.Wait()
			remoteSess.Wait()
		})
		go func() { _ = proxy.Serve(localSess) }()

		// Client dialing over remoteSess using h2c transport!
		h2cProto := &http.Protocols{}
		h2cProto.SetUnencryptedHTTP2(true)
		h2cClient := &http.Client{
			Transport: &http.Transport{
				Protocols: h2cProto,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return remoteSess.Open(ctx)
				},
			},
		}
		resp, err := h2cClient.Post("http://localhost"+leapmuxv1connect.WorkerConnectorServiceRegisterProcedure, "application/proto", nil)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "pipe-rpc:/leapmux.v1.WorkerConnectorService/Register", string(body))
		assert.Equal(t, "HTTP/2.0", resp.Header.Get("X-Upstream-Proto"))

		// Client dialing WebSocket over remoteSess using HTTP/1.1 transport!
		h1Proto := &http.Protocols{}
		h1Proto.SetHTTP1(true)
		wsClient := &http.Client{
			Transport: &http.Transport{
				Protocols: h1Proto,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return remoteSess.Open(ctx)
				},
			},
		}
		wsConn, _, err := websocket.Dial(context.Background(), "ws://localhost"+channelwire.WSRouteWorker, &websocket.DialOptions{
			HTTPClient: wsClient,
		})
		require.NoError(t, err)
		require.NoError(t, wsConn.Write(context.Background(), websocket.MessageText, []byte("mux-hello")))
		_, wsMsg, err := wsConn.Read(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "pipe-ws:mux-hello", string(wsMsg))
		_ = wsConn.CloseNow()
	})

	t.Run("remote HTTPS upstream rewrites Host/Scheme and uses HTTP/2 for RPC and HTTP/1.1 for WebSocket", func(t *testing.T) {
		var (
			mu          sync.Mutex
			seenRPCHost string
			seenRPCProt string
			seenWSHost  string
			seenWSProt  string
		)
		tlsSrv := hubtransporttest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if hubtransport.IsWebSocketUpgrade(r) {
				seenWSHost = r.Host
				seenWSProt = r.Proto
			} else {
				seenRPCHost = r.Host
				seenRPCProt = r.Proto
			}
			mu.Unlock()

			if hubtransport.IsWebSocketUpgrade(r) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				_, msg, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				_ = conn.Write(r.Context(), websocket.MessageText, append([]byte("tls-ws:"), msg...))
				_ = conn.Close(websocket.StatusNormalClosure, "ok")
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("tls-rpc-ok"))
		}))

		pool := x509.NewCertPool()
		pool.AddCert(tlsSrv.Certificate())
		h2Proto := &http.Protocols{}
		h2Proto.SetHTTP1(true)
		h2Proto.SetHTTP2(true)
		rpcTr := &http.Transport{
			Protocols:       h2Proto,
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		}
		h1Proto := &http.Protocols{}
		h1Proto.SetHTTP1(true)
		wsTr := &http.Transport{
			Protocols:       h1Proto,
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		}

		proxy, err := NewBridgeProxy(BridgeProxyConfig{
			overrideBaseURL:      tlsSrv.URL,
			overrideRPCTransport: rpcTr,
			overrideWSTransport:  wsTr,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = proxy.Close() })

		proxySrv := httptest.NewServer(proxy)
		t.Cleanup(proxySrv.Close)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+leapmuxv1connect.WorkerConnectorServiceRegisterProcedure, nil)
		require.NoError(t, err)
		req.Host = "localhost"
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "tls-rpc-ok", string(body))

		wsURL := "ws" + proxySrv.URL[len("http"):] + channelwire.WSRouteWorker
		conn, _, err := websocket.Dial(context.Background(), wsURL, nil)
		require.NoError(t, err)
		require.NoError(t, conn.Write(context.Background(), websocket.MessageText, []byte("hi")))
		_, wsReply, err := conn.Read(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "tls-ws:hi", string(wsReply))
		_ = conn.CloseNow()

		expectedHost := tlsSrv.Listener.Addr().String()
		mu.Lock()
		assert.Equal(t, expectedHost, seenRPCHost, "RPC Host must be rewritten to remote HTTPS Hub host")
		assert.Equal(t, "HTTP/2.0", seenRPCProt, "RPC lane must negotiate HTTP/2 over ALPN")
		assert.Equal(t, expectedHost, seenWSHost, "WebSocket Host must be rewritten to remote HTTPS Hub host")
		assert.Equal(t, "HTTP/1.1", seenWSProt, "WebSocket lane must stay on HTTP/1.1")
		mu.Unlock()
	})

	t.Run("blocks Connection: Authorization hop-by-hop header smuggling and preserves Endpoint base path prefix", func(t *testing.T) {
		var seenAuth, seenPath string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenAuth = r.Header.Get("Authorization")
			seenPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(upstream.Close)

		proxy, err := NewBridgeProxy(BridgeProxyConfig{
			overrideBaseURL:      upstream.URL + "/leapmux",
			overrideRPCTransport: upstream.Client().Transport,
			overrideWSTransport:  upstream.Client().Transport,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = proxy.Close() })

		proxySrv := httptest.NewServer(proxy)
		t.Cleanup(proxySrv.Close)

		// Attempt to strip Authorization via Connection hop-by-hop header must be rejected with 403.
		reqSmuggle, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, nil)
		require.NoError(t, err)
		reqSmuggle.Header.Set("Authorization", "Bearer lmx_a01test_secret")
		reqSmuggle.Header.Set("Connection", "Authorization")
		resp, err := http.DefaultClient.Do(reqSmuggle)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "Connection: Authorization must be rejected")
		assert.Empty(t, seenPath, "smuggled request must not reach upstream")

		// Normal bearer request against a subpath-mounted Hub must preserve /leapmux prefix and Authorization header.
		reqSubpath, err := http.NewRequestWithContext(context.Background(), http.MethodPost, proxySrv.URL+leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, nil)
		require.NoError(t, err)
		reqSubpath.Header.Set("Authorization", "Bearer lmx_a01test_secret")
		resp, err = http.DefaultClient.Do(reqSubpath)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "Bearer lmx_a01test_secret", seenAuth)
		assert.Equal(t, "/leapmux"+leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, seenPath)
	})
}

func TestBridgeProxyRejectsLocalIPCEndpoint(t *testing.T) {
	t.Parallel()

	localURL := "unix:" + filepath.Join(t.TempDir(), "solo-hub.sock")
	if runtime.GOOS == "windows" {
		localURL = `npipe:\\.\pipe\leapmux-test-bridge-reject`
	}
	ep, err := hubtransport.New(localURL)
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)

	proxy, err := NewBridgeProxy(BridgeProxyConfig{Endpoint: ep})
	if proxy != nil {
		_ = proxy.Close()
	}
	require.Error(t, err, "BridgeProxy must reject local IPC Endpoint so remote SSH traffic cannot reach localIPC Solo Hub listeners")
	assert.Contains(t, err.Error(), "local IPC")
}

type testChanListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *testChanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *testChanListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *testChanListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}
