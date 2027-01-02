package sshworker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/locallisten"
)

// workerAuthRoutes lists the exact Hub endpoints that authenticate via Worker
// credentials or single-use registration keys and therefore require no user
// bearer token on the SSH stdio bridge.
var workerAuthRoutes = map[string]struct{}{
	leapmuxv1connect.WorkerConnectorServiceClaimSealedAutomationEventsProcedure:    {},
	leapmuxv1connect.WorkerConnectorServiceAckSealedAutomationEventsProcedure:      {},
	leapmuxv1connect.WorkerConnectorServiceRenewMessagingListenerProcedure:         {},
	leapmuxv1connect.WorkerConnectorServiceReleaseMessagingListenerProcedure:       {},
	leapmuxv1connect.WorkerConnectorServiceGetMessagingListenerProcedure:           {},
	leapmuxv1connect.WorkerConnectorServiceRegisterProcedure:                       {},
	leapmuxv1connect.WorkerConnectorServiceGetRegistrationChallengeProcedure:       {},
	leapmuxv1connect.WorkerConnectorServiceRecoverRegistrationProcedure:            {},
	leapmuxv1connect.WorkerConnectorServiceDeregisterSelfProcedure:                 {},
	leapmuxv1connect.WorkerConnectorServiceListOwnedTabsForWorkerProcedure:         {},
	leapmuxv1connect.WorkerConnectorServicePublishTabProcedure:                     {},
	leapmuxv1connect.WorkerConnectorServiceReplacePublishedTabProcedure:            {},
	leapmuxv1connect.WorkerConnectorServiceCancelTabPublicationProcedure:           {},
	leapmuxv1connect.WorkerConnectorServiceResolveTabPublicationProcedure:          {},
	leapmuxv1connect.WorkerConnectorServiceReserveCheckoutPinProcedure:             {},
	leapmuxv1connect.WorkerConnectorServiceCheckPinRetirementProcedure:             {},
	leapmuxv1connect.WorkerConnectorServiceCheckTabRetirementProcedure:             {},
	leapmuxv1connect.WorkerConnectorServicePlaceNativeAgentTabProcedure:            {},
	leapmuxv1connect.WorkerConnectorServiceRetireNativeAgentTabsProcedure:          {},
	leapmuxv1connect.WorkerConnectorServiceCheckNotificationWorkspaceProcedure:     {},
	leapmuxv1connect.WorkerConnectorServiceCheckArtifactViewerRevocationsProcedure: {},
	leapmuxv1connect.WorkerConnectorServiceSyncAccountStoreProcedure:               {},
	leapmuxv1connect.WorkerConnectorServiceCommitAccountChangeProcedure:            {},
	leapmuxv1connect.WorkerConnectorServicePutAccountCopyPageProcedure:             {},
	leapmuxv1connect.WorkerConnectorServiceGetAccountCopyPageProcedure:             {},
	leapmuxv1connect.WorkerConnectorServiceRebuildAccountStoreProcedure:            {},
	leapmuxv1connect.WorkerConnectorServiceCreateAutomationWorkspaceProcedure:      {},
	leapmuxv1connect.WorkerConnectorServiceDeleteAutomationWorkspaceProcedure:      {},
	leapmuxv1connect.WorkerConnectorServiceListAutomationWorkspacesProcedure:       {},
	channelwire.WSRouteWorker:          {},
	channelwire.WSRouteWorkerMedia:     {},
	"/worker/delegation-tokens/mint":   {},
	"/worker/delegation-tokens/revoke": {},
	"/worker/delegation-tokens/renew":  {},
}

// extraBearerRoutes lists the exact non-hubrpc Hub endpoints permitted across
// the SSH stdio bridge when accompanied by a valid LeapMux bearer token
// (`Authorization: Bearer lmx_...`).
var extraBearerRoutes = map[string]struct{}{
	leapmuxv1connect.ChannelServiceGetWorkerHandshakeParamsProcedure: {},
	leapmuxv1connect.ChannelServiceOpenChannelProcedure:              {},
	leapmuxv1connect.ChannelServiceCloseChannelProcedure:             {},
	contracts.WSRouteUserEvents:                                      {},
	contracts.WSRouteChannel:                                         {},
	contracts.WSRouteChannelMedia:                                    {},
}

// strippedRequestHeaders lists headers that must never cross from the remote
// SSH bridge into the Hub.
var strippedRequestHeaders = []string{
	"Cookie",
	"Origin",
	"X-Forwarded-For",
	"X-Real-IP",
	"Forwarded",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
}

// BridgeProxyConfig configures a BridgeProxy in either in-process Hub mode
// (DialPipe) or remote Hub mode (Endpoint).
type BridgeProxyConfig struct {
	// DialPipe dials an in-process non-IPC Hub listener (e.g. pipeListener).
	DialPipe func(ctx context.Context) (net.Conn, error)
	// Endpoint forwards to a remote Hub URL over its HTTP/2 and HTTP/1.1 lanes.
	Endpoint *hubtransport.Endpoint

	// Test-only overrides inside package sshworker for HTTPS tests against
	// httptest TLS servers without adding a TLS-verification bypass to hubtransport.
	overrideBaseURL      string
	overrideRPCTransport http.RoundTripper
	overrideWSTransport  http.RoundTripper
}

// BridgeProxy serves accepted stdio mux streams over HTTP/1.1 + h2c and
// forwards only a closed allowlist of Worker and bearer-authenticated Hub
// routes to the upstream Hub.
type BridgeProxy struct {
	server         *http.Server
	rpcProxy       *httputil.ReverseProxy
	wsProxy        *httputil.ReverseProxy
	ownedTransport []*http.Transport
	closeOnce      sync.Once
}

// NewBridgeProxy creates a BridgeProxy enforcing the closed SSH bridge route
// allowlist, header stripping, and protocol separation (h2c/HTTP2 for RPC and
// HTTP/1.1 for WebSocket upgrades).
func NewBridgeProxy(cfg BridgeProxyConfig) (*BridgeProxy, error) {
	var (
		targetURL      *url.URL
		rpcTransport   http.RoundTripper
		wsTransport    http.RoundTripper
		ownedTransport []*http.Transport
	)

	switch {
	case cfg.overrideRPCTransport != nil && cfg.overrideWSTransport != nil && cfg.overrideBaseURL != "":
		u, err := url.Parse(cfg.overrideBaseURL)
		if err != nil {
			return nil, fmt.Errorf("bridge proxy: parse override URL: %w", err)
		}
		targetURL = u
		rpcTransport = cfg.overrideRPCTransport
		wsTransport = cfg.overrideWSTransport

	case cfg.DialPipe != nil && cfg.Endpoint != nil:
		return nil, errors.New("bridge proxy: set either DialPipe or Endpoint, not both")

	case cfg.DialPipe != nil:
		u, err := url.Parse(locallisten.LocalConnectURL)
		if err != nil {
			return nil, fmt.Errorf("bridge proxy: parse local connect URL: %w", err)
		}
		targetURL = u
		h2cProto := &http.Protocols{}
		h2cProto.SetUnencryptedHTTP2(true)
		h2cTransport := &http.Transport{
			Protocols:   h2cProto,
			DialContext: locallisten.HTTPDialContext(cfg.DialPipe),
			Proxy:       nil,
		}
		h1Proto := &http.Protocols{}
		h1Proto.SetHTTP1(true)
		h1Transport := &http.Transport{
			Protocols:   h1Proto,
			DialContext: locallisten.HTTPDialContext(cfg.DialPipe),
			Proxy:       nil,
		}
		rpcTransport = h2cTransport
		wsTransport = h1Transport
		ownedTransport = []*http.Transport{h2cTransport, h1Transport}

	case cfg.Endpoint != nil:
		if locallisten.IsLocal(cfg.Endpoint.URL()) {
			return nil, fmt.Errorf("bridge proxy: local IPC endpoint %q is not allowed; use DialPipe for in-process Hub bridges", cfg.Endpoint.URL())
		}
		u, err := url.Parse(cfg.Endpoint.BaseURL())
		if err != nil {
			return nil, fmt.Errorf("bridge proxy: parse endpoint base URL %q: %w", cfg.Endpoint.BaseURL(), err)
		}
		targetURL = u
		rpcTransport = cfg.Endpoint.StreamClient().Transport
		wsTransport = cfg.Endpoint.WebSocketClient().Transport

	default:
		return nil, errors.New("bridge proxy: either DialPipe or Endpoint is required")
	}

	makeProxy := func(tr http.RoundTripper) *httputil.ReverseProxy {
		return &httputil.ReverseProxy{
			Transport:     tr,
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme = targetURL.Scheme
				pr.Out.URL.Host = targetURL.Host
				pr.Out.Host = targetURL.Host
				if basePath := strings.TrimRight(targetURL.Path, "/"); basePath != "" {
					pr.Out.URL.Path = basePath + pr.Out.URL.Path
					pr.Out.URL.RawPath = ""
				}
				for _, h := range strippedRequestHeaders {
					pr.Out.Header.Del(h)
				}
			},
			ModifyResponse: func(resp *http.Response) error {
				resp.Header.Del("Set-Cookie")
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
				if r.Context().Err() != nil {
					return
				}
				http.Error(w, "upstream hub unavailable", http.StatusBadGateway)
			},
		}
	}

	p := &BridgeProxy{
		rpcProxy:       makeProxy(rpcTransport),
		wsProxy:        makeProxy(wsTransport),
		ownedTransport: ownedTransport,
	}

	protocols := &http.Protocols{}
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	p.server = &http.Server{
		Handler:           p,
		Protocols:         protocols,
		ReadHeaderTimeout: 15 * time.Second,
	}
	return p, nil
}

// Serve accepts connections from ln (typically a *mux.Session) until ln closes
// or Close is called.
func (p *BridgeProxy) Serve(ln net.Listener) error {
	err := p.server.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close closes the proxy HTTP server and any privately owned pipe transports.
func (p *BridgeProxy) Close() error {
	var err error
	p.closeOnce.Do(func() {
		err = p.server.Close()
		for _, tr := range p.ownedTransport {
			tr.CloseIdleConnections()
		}
	})
	return err
}

// ServeHTTP enforces the closed route allowlist before dispatching to the
// WebSocket or RPC reverse proxy lane.
func (p *BridgeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isAllowedBridgeRequest(r) {
		http.Error(w, "forbidden on SSH worker bridge", http.StatusForbidden)
		return
	}
	if hubtransport.IsWebSocketUpgrade(r) {
		p.wsProxy.ServeHTTP(w, r)
		return
	}
	p.rpcProxy.ServeHTTP(w, r)
}

// isAllowedBridgeRequest validates path canonicalization and checks the closed
// Worker-auth and bearer-required allowlists.
func isAllowedBridgeRequest(r *http.Request) bool {
	reqPath := r.URL.Path
	if reqPath == "" || !strings.HasPrefix(reqPath, "/") {
		return false
	}
	// Reject percent-encoded path sequences, backslashes, NUL bytes, double
	// slashes, trailing slashes, and dot segments before matching.
	if r.URL.RawPath != "" {
		return false
	}
	if strings.ContainsAny(reqPath, "\\\x00%") {
		return false
	}
	if path.Clean(reqPath) != reqPath {
		return false
	}
	if r.RequestURI != "" {
		rawPath := r.RequestURI
		if q := strings.IndexByte(rawPath, '?'); q >= 0 {
			rawPath = rawPath[:q]
		}
		if rawPath != reqPath {
			return false
		}
	}

	if _, ok := workerAuthRoutes[reqPath]; ok {
		return true
	}

	_, inHubRPC := hubrpc.Registry[reqPath]
	_, inExtraBearer := extraBearerRoutes[reqPath]
	if inHubRPC || inExtraBearer {
		// Reject hop-by-hop smuggling that asks ReverseProxy to strip
		// Authorization before forwarding to an upstream Hub.
		if httpguts.HeaderValuesContainsToken(r.Header["Connection"], "Authorization") {
			return false
		}
		tok, ok := auth.BearerToken(r.Header.Get("Authorization"))
		return ok && auth.IsLeapMuxBearer(tok)
	}

	return false
}
