package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/coder/websocket"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// The raw CDP endpoint (Design → Reach and fidelity → A scoped CDP endpoint)
// lets an agent's own test runner, such as Playwright's
// chromium.connectOverCDP, attach to the page that the user watches.
//
// The session serves a WebSocket on 127.0.0.1 with the path
// /devtools/browser/<token>. The token is the only credential, because any
// local process can reach a loopback port. The proxy speaks CDP to the client
// and to the browser's pipe, and exposes only the session's browser context
// and pages:
//
//   - At the browser level, it implements Browser.getVersion,
//     Browser.setDownloadBehavior, and the Target methods that a client needs
//     to find, open, attach to, activate, and close the session's pages, and
//     refuses every other method.
//   - On a session that it attached, it forwards each message to the browser,
//     except the methods that reach beyond the page (pageMethodRefusal).
//     Chromium gives a page session of the pipe's client browser-wide Target
//     and Browser access (its TargetHandler runs in kRegular mode for a
//     trusted client), so that filter is the boundary. A session id that the
//     proxy did not attach for the client is refused, so a client cannot use
//     one that it guessed.
//
// The endpoint closes, and disconnects its clients, when the user takes
// control, when the user forbids raw CDP for the tab, when the agent policy
// turns OFF, when the workspace's archive suspends the tab, and when the tab
// closes. A raw client therefore never acts while the user controls. A
// browser that stops by itself disconnects the clients and keeps the
// endpoint: a client that connects again finds the reopened pages.

const (
	// cdpEndpointTTL is how long a URL that OpenCDPEndpoint returns admits a
	// new client. A client that connected stays connected after it.
	cdpEndpointTTL = time.Hour
	// cdpTokenBytes is the size of a URL's random token.
	cdpTokenBytes = 32
	// cdpPathPrefix is the path of an endpoint URL before its token: the path
	// of Chromium's own browser endpoint, which CDP clients expect.
	cdpPathPrefix = "/devtools/browser/"
	// cdpOpenTimeout limits the open of the session when a client connects,
	// which can start the browser.
	cdpOpenTimeout = 60 * time.Second
	// cdpCallTimeout limits one call that the proxy makes for a client.
	cdpCallTimeout = 30 * time.Second
	// cdpWriteTimeout limits one write to a client: a client that reads
	// nothing for this long is disconnected.
	cdpWriteTimeout = 30 * time.Second
	// cdpDetachTimeout limits the detach of a client's sessions after the
	// client left.
	cdpDetachTimeout = 5 * time.Second
	// cdpReadHeaderTimeout limits the HTTP request of a connection.
	cdpReadHeaderTimeout = 10 * time.Second
)

// The codes of the CDP errors that the proxy answers, as Chromium uses them.
const (
	cdpCodeServerError     = -32000
	cdpCodeSessionNotFound = -32001
	cdpCodeInvalidRequest  = -32600
	cdpCodeInvalidParams   = -32602
)

// The reasons that close an endpoint or disconnect its clients. A client
// reads them in the WebSocket close frame, which holds at most 123 bytes.
const (
	cdpReasonUserTookControl = "the user took control of the browser tab"
	cdpReasonForbidden       = "the user turned off raw CDP for the browser tab"
	cdpReasonTabClosed       = "the browser tab closed"
	cdpReasonSuspended       = "the browser tab was suspended; ask for a new URL when it runs again"
	cdpReasonBrowserStopped  = "the browser stopped; connect again"
	cdpReasonEndpointClosed  = "the raw CDP endpoint closed; ask for a new URL"
	cdpReasonWriteFailed     = "the client did not read its messages"
)

// The verbs of the activity log's entries for a raw CDP client. A Target
// call's verb is cdpVerbCallPrefix and the method, such as "raw CDP
// Target.createTarget".
const (
	cdpVerbConnected    = "raw CDP client connected"
	cdpVerbDisconnected = "raw CDP client disconnected"
	cdpVerbCallPrefix   = "raw CDP "
)

// The refusals of OpenCDPEndpoint.
const (
	msgRawCDPNotAllowed   = "the user has not allowed raw CDP for this browser tab; ask the user to turn on Allow raw CDP in the tab's ⋯ menu"
	msgRawCDPUserControls = "the user controls this browser tab, and a raw CDP endpoint opens only while agents control it; wait with `leapmux browser wait --agent-control`"
)

// emptyCDPObject is the result of a call that returns nothing.
var emptyCDPObject = json.RawMessage(`{}`)

// cdpCallError is a CDP error that the proxy answers with its own code.
type cdpCallError struct {
	code    int64
	message string
}

func (e *cdpCallError) Error() string { return e.message }

// errCDPNoTarget answers a target ID that identifies no target of the session's
// browser context, whether or not the target exists elsewhere.
var errCDPNoTarget = &cdpCallError{code: cdpCodeInvalidParams, message: "No target with given id found"}

// cdpRefusal is the refusal of a method that reaches beyond the browser tab.
func cdpRefusal(method, where string) error {
	return &cdpCallError{code: cdpCodeServerError, message: fmt.Sprintf("LeapMux's CDP endpoint refuses %s%s: it reaches beyond this browser tab", method, where)}
}

// ---- The session's side ---------------------------------------------------

// SetRawCDP allows or forbids raw CDP for the tab, as SetBrowserRawCdp does.
// Forbidding it closes the tab's endpoint and disconnects its clients before
// it returns.
func (s *Session) SetRawCDP(allowed bool) {
	s.mu.Lock()
	changed := s.rawCDPAllowed != allowed
	s.rawCDPAllowed = allowed
	closeCDP := func() {}
	if !allowed {
		closeCDP = s.detachCDPLocked(cdpReasonForbidden)
	}
	s.mu.Unlock()
	closeCDP()
	if changed {
		s.changed()
	}
}

// CloseCDPEndpoint closes the tab's endpoint and disconnects its clients,
// which read reason. A later OpenCDPEndpoint starts a new endpoint.
func (s *Session) CloseCDPEndpoint(reason string) {
	s.mu.Lock()
	closeCDP := s.detachCDPLocked(reason)
	s.mu.Unlock()
	closeCDP()
}

// OpenCDPEndpoint returns a new URL of the tab's raw CDP endpoint, which
// admits a client for cdpEndpointTTL, and starts the endpoint when none runs.
// It refuses an agent that neither owns the tab nor is bound to it, a tab for
// which the user did not allow raw CDP, and a tab that the user controls.
func (s *Session) OpenCDPEndpoint(actor Actor) (*leapmuxv1.OpenBrowserCdpEndpointResponse, error) {
	token, err := newCDPToken()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cdpRefusalLocked(actor); err != nil {
		return nil, err
	}
	if s.cdp == nil {
		// The listen runs under the mutex, so the checks above and the start
		// are one step: a take of control that follows closes the endpoint,
		// and one that came first refused it.
		ep, err := startCDPEndpoint(s)
		if err != nil {
			return nil, err
		}
		s.cdp = ep
	}
	now := s.m.clock.Now()
	s.cdp.pruneLocked(now)
	expires := now.Add(cdpEndpointTTL)
	s.cdp.tokens[token] = cdpToken{expires: expires, opener: actor}
	return &leapmuxv1.OpenBrowserCdpEndpointResponse{WsUrl: s.cdp.url(token), ExpiresUnixMs: expires.UnixMilli()}, nil
}

func (s *Session) cdpRefusalLocked(actor Actor) error {
	switch {
	case s.closed:
		return errSessionClosed
	case !actor.User && !s.agentMayUseLocked(actor.AgentTabID):
		return &RefusedError{Message: msgOtherAgent}
	case !s.rawCDPAllowed:
		return &RefusedError{Message: msgRawCDPNotAllowed}
	case s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER:
		return &RefusedError{Message: msgRawCDPUserControls}
	}
	return nil
}

// detachCDPLocked takes the tab's endpoint away from the session, so no
// client joins it any more, and returns its close: the close stops the
// server and disconnects every client, which read reason. The caller runs
// the close after it releases the mutex. The close cancels queued client
// writes and waits for forwarding calls to return.
func (s *Session) detachCDPLocked(reason string) func() {
	ep := s.cdp
	if ep == nil {
		return func() {}
	}
	s.cdp = nil
	ep.closed = true
	ep.tokens = nil
	clients := ep.takeClientsLocked()
	return func() {
		_ = ep.server.Close()
		for _, c := range clients {
			c.disconnect(reason)
		}
	}
}

// revokeRawCDPAgentLocked removes the raw CDP attachments that depended on
// the former agent binding. The tab owner and the user keep their access.
func (s *Session) revokeRawCDPAgentLocked(agentID string) func() {
	ep := s.cdp
	if ep == nil || agentID == "" || s.agentMayUseLocked(agentID) {
		return func() {}
	}
	belongsToAgent := func(opener Actor) bool { return !opener.User && opener.AgentTabID == agentID }
	for token, admission := range ep.tokens {
		if belongsToAgent(admission.opener) {
			delete(ep.tokens, token)
		}
	}
	var revoked []*cdpClient
	for c := range ep.clients {
		if belongsToAgent(c.opener) {
			delete(ep.clients, c)
			c.cancel()
			revoked = append(revoked, c)
		}
	}
	return func() {
		for _, c := range revoked {
			c.disconnect(msgOtherAgent)
		}
	}
}

// disconnectCDPClientsLocked returns the disconnect of the endpoint's
// clients, which the caller runs after it releases the mutex. The endpoint
// and its URLs stay.
func (s *Session) disconnectCDPClientsLocked(reason string) func() {
	if s.cdp == nil {
		return func() {}
	}
	clients := s.cdp.takeClientsLocked()
	return func() {
		for _, c := range clients {
			c.disconnect(reason)
		}
	}
}

// rawCDPAction runs a page operation of a raw CDP client, such as
// Target.createTarget, under the session's action lock, as an agent's action
// runs: it is refused while the user controls, and the user's taking control
// cancels it.
func (s *Session) rawCDPAction(ctx context.Context, fn func(context.Context) error) error {
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	s.mu.Lock()
	if s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		s.mu.Unlock()
		return &RefusedError{Message: msgUserControls}
	}
	actx, cancel := context.WithCancelCause(ctx)
	s.agentCancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.agentCancel = nil
		s.mu.Unlock()
		cancel(nil)
	}()
	err := fn(actx)
	if err != nil && errors.Is(context.Cause(actx), errUserTookControl) {
		return &RefusedError{Message: msgUserTookControl}
	}
	return err
}

// pageOfTarget returns the id and the URL of the session's page whose
// target is targetID; the id is empty when no page of the session has it.
func (s *Session) pageOfTarget(targetID target.ID) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.pages {
		if p.targetID == targetID {
			return id, p.url
		}
	}
	return "", ""
}

// CloseCDPEndpoints closes the raw CDP endpoint of every session and
// disconnects its clients, which read reason. The service calls it when the
// agent policy turns OFF.
func (m *Manager) CloseCDPEndpoints(reason string) {
	for _, s := range m.allSessions() {
		s.CloseCDPEndpoint(reason)
	}
}

// ---- The endpoint -------------------------------------------------------------

// cdpEndpoint is a session's raw CDP endpoint: one loopback WebSocket server,
// the tokens that admit a client, and the clients that connected. The
// session's mutex guards tokens, clients, and closed; the listener and the
// server never change.
type cdpEndpoint struct {
	s        *Session
	listener net.Listener
	server   *http.Server

	tokens  map[string]cdpToken
	clients map[*cdpClient]struct{}
	closed  bool
}

// cdpToken is one URL that OpenCDPEndpoint returned: when it stops
// admitting a client, and the caller that asked for it, whom the activity
// log identifies as the client.
type cdpToken struct {
	expires time.Time
	opener  Actor
}

// newCDPToken returns cdpTokenBytes random bytes in base64url.
func newCDPToken() (string, error) {
	raw := make([]byte, cdpTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("make the raw CDP token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// startCDPEndpoint listens on a free loopback port and serves the session's
// endpoint on it.
func startCDPEndpoint(s *Session) (*cdpEndpoint, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("open the raw CDP endpoint: %w", err)
	}
	ep := &cdpEndpoint{s: s, listener: listener, tokens: map[string]cdpToken{}, clients: map[*cdpClient]struct{}{}}
	ep.server = &http.Server{Handler: ep, ReadHeaderTimeout: cdpReadHeaderTimeout}
	go func() {
		if err := ep.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("browser: the raw CDP endpoint stopped", "tab_id", s.tabID, "error", err)
		}
	}()
	return ep, nil
}

// url is the endpoint's URL with token.
func (ep *cdpEndpoint) url(token string) string {
	return "ws://" + ep.listener.Addr().String() + cdpPathPrefix + token
}

// pruneLocked forgets the tokens that expired.
func (ep *cdpEndpoint) pruneLocked(now time.Time) {
	for token, t := range ep.tokens {
		if !now.Before(t.expires) {
			delete(ep.tokens, token)
		}
	}
}

// admitLocked finds token among the endpoint's unexpired tokens. It compares
// every token in constant time, so the answer's timing tells nothing of a
// token's bytes.
func (ep *cdpEndpoint) admitLocked(token string, now time.Time) (cdpToken, bool) {
	if ep.closed || ep.s.closed {
		return cdpToken{}, false
	}
	var found cdpToken
	match := ""
	for candidate, t := range ep.tokens {
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(token)) == 1 {
			match, found = candidate, t
		}
	}
	if match == "" {
		return cdpToken{}, false
	}
	if !now.Before(found.expires) {
		delete(ep.tokens, match)
		return cdpToken{}, false
	}
	return found, ep.s.cdpRefusalLocked(found.opener) == nil
}

// takeClientsLocked returns the endpoint's clients and forgets them.
func (ep *cdpEndpoint) takeClientsLocked() []*cdpClient {
	clients := make([]*cdpClient, 0, len(ep.clients))
	for c := range ep.clients {
		clients = append(clients, c)
	}
	ep.clients = map[*cdpClient]struct{}{}
	return clients
}

// loopbackHost reports whether a request's Host header specifies a loopback
// address or localhost. A page that a DNS rebinding points at 127.0.0.1
// sends its own host name, which this refuses.
func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ServeHTTP admits a client: a request whose path holds an unexpired token
// opens the session, upgrades to a WebSocket, and runs the client until it
// leaves. Every other request gets 404, so a wrong or expired token and a
// wrong path look the same.
func (ep *cdpEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.URL.Path, cdpPathPrefix)
	if !ok || token == "" || !loopbackHost(r.Host) {
		http.NotFound(w, r)
		return
	}
	s := ep.s
	s.mu.Lock()
	admitted, ok := ep.admitLocked(token, s.m.clock.Now())
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A connected client holds the session, so the idle stop never ends a
	// test run.
	release := s.m.Hold(s.tabID)
	proc, contextID, err := ep.openSession(r.Context())
	if err != nil {
		release()
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	// The default Origin check rejects a WebSocket request from a different
	// origin. Clients such as Playwright send no Origin header.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		release()
		return
	}
	ws.SetReadLimit(cdpconn.MaxMessageBytes)
	c := newCDPClient(ep, admitted.opener, ws, proc, contextID, release)
	if !ep.join(c, token) {
		c.cancel()
		c.events.Close()
		release()
		_ = ws.Close(websocket.StatusGoingAway, cdpReasonEndpointClosed)
		return
	}
	s.logRawCDP(admitted.opener, cdpVerbConnected, "", nil)
	c.run()
}

// openSession opens the session for a client, and returns the browser and
// the browser context that the client then reaches.
func (ep *cdpEndpoint) openSession(parent context.Context) (*browserProcess, cdp.BrowserContextID, error) {
	ctx, cancel := context.WithTimeout(parent, cdpOpenTimeout)
	defer cancel()
	s := ep.s
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil || s.contextID == "" {
		return nil, "", errSessionClosed
	}
	return s.proc, s.contextID, nil
}

// join lists a client among the endpoint's clients, unless the endpoint
// closed or the session's browser context changed since the client opened
// it.
func (ep *cdpEndpoint) join(c *cdpClient, token string) bool {
	s := ep.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if ep.closed || s.closed || s.cdp != ep || s.proc != c.proc || s.contextID != c.contextID {
		return false
	}
	if _, ok := ep.admitLocked(token, s.m.clock.Now()); !ok {
		return false
	}
	ep.clients[c] = struct{}{}
	return true
}

// leave forgets a client that ended.
func (ep *cdpEndpoint) leave(c *cdpClient) {
	ep.s.mu.Lock()
	delete(ep.clients, c)
	ep.s.mu.Unlock()
}

// ---- The client ---------------------------------------------------------------

// cdpClient is one connected raw CDP client. One goroutine reads the
// client's messages (readLoop), and another relays the browser's messages
// to it (pump). Both write to the WebSocket, whose writes are safe for
// concurrent use and never interleave.
type cdpClient struct {
	ep        *cdpEndpoint
	s         *Session
	opener    Actor
	ws        *websocket.Conn
	proc      *browserProcess
	contextID cdp.BrowserContextID
	release   func()
	// browserTargetID is the id of the browser target that the proxy shows the
	// client in place of Chromium's own.
	browserTargetID string

	// ctx ends when the client disconnects; it limits each call that the
	// proxy makes for the client.
	ctx    context.Context
	cancel context.CancelFunc
	// events is the browser's own session and every session that the client
	// owns, with the responses of the calls that the client forwarded, in the
	// order of the pipe.
	events *cdpconn.EventStream

	// gate lets disconnect wait for a forwarding call to observe cancellation
	// and protects the reason used when the client leaves.
	gate           sync.RWMutex
	disconnectOnce sync.Once
	reason         string

	// calls maps the pipe's id of a forwarded call to the client's id. A
	// forward holds callsMu across its write, so the pump never reads a
	// response before its call is listed.
	callsMu sync.Mutex
	calls   map[int64]cdpForwardedCall

	// mu guards the fields below.
	mu sync.Mutex
	// sessions are the sessions that the proxy attached for the client: at
	// the browser level, and the children that Chromium auto-attached to
	// them.
	sessions   map[string]cdpClientSession
	autoAttach bool
	// attaching holds, for each target that the browser-level auto-attach
	// took, a channel that closes when its attach ended, so the proxy
	// auto-attaches a target once.
	attaching map[target.ID]chan struct{}

	// Serialize discovery state with publication to the client. The initial
	// list and the live target events arrive on different goroutines.
	discoveryMu sync.Mutex
	discover    bool
	announced   map[target.ID]struct{}
	// destroyedWhileListing records target destruction during the initial
	// list. Nil means the list has finished.
	destroyedWhileListing map[target.ID]struct{}
}

// cdpClientSession is a session that the client owns. parent is the session
// that Chromium auto-attached it to; empty for a session at the browser
// level.
type cdpClientSession struct {
	targetID target.ID
	parent   string
}

// cdpForwardedCall is a call that the client sent on one of its sessions.
type cdpForwardedCall struct {
	id        int64
	sessionID string
	method    string
}

func newCDPClient(ep *cdpEndpoint, opener Actor, ws *websocket.Conn, proc *browserProcess, contextID cdp.BrowserContextID, release func()) *cdpClient {
	ctx, cancel := context.WithCancel(context.Background())
	var id [16]byte
	_, _ = rand.Read(id[:])
	return &cdpClient{
		ep:              ep,
		s:               ep.s,
		opener:          opener,
		ws:              ws,
		proc:            proc,
		contextID:       contextID,
		release:         release,
		browserTargetID: strings.ToUpper(hex.EncodeToString(id[:])),
		ctx:             ctx,
		cancel:          cancel,
		events:          proc.conn.Subscribe(""),
		calls:           map[int64]cdpForwardedCall{},
		sessions:        map[string]cdpClientSession{},
		announced:       map[target.ID]struct{}{},
		attaching:       map[target.ID]chan struct{}{},
	}
}

// run serves the client until it leaves, then detaches its sessions from the
// browser, logs the end, and releases the session's hold. The hold ends last,
// so the log states the end before an idle stop can follow it.
func (c *cdpClient) run() {
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		c.pump()
	}()
	c.readLoop()
	c.disconnect("")
	<-pumpDone
	c.events.Close()
	c.detachSessions()
	c.ep.leave(c)
	c.gate.RLock()
	reason := c.reason
	c.gate.RUnlock()
	var ended error
	if reason != "" {
		ended = errors.New(reason)
	} else {
		// The client closed, or its connection broke; no close of the
		// proxy's runs.
		_ = c.ws.CloseNow()
	}
	c.s.logRawCDP(c.opener, cdpVerbDisconnected, "", ended)
	c.release()
}

// disconnect stops the client from starting new pipe writes and closes the
// WebSocket with reason. A pipe write already started keeps its separator.
// An empty reason is the client's own close.
func (c *cdpClient) disconnect(reason string) {
	c.disconnectOnce.Do(func() {
		// Cancel queued writes before waiting for the forwarding call.
		c.cancel()
		c.gate.Lock()
		c.reason = reason
		c.gate.Unlock()
		if reason != "" {
			// The close handshake waits for the client's answer.
			go func() { _ = c.ws.Close(websocket.StatusGoingAway, reason) }()
		}
	})
}

// readLoop handles the client's messages in order until the WebSocket ends.
// Its read has no deadline: a context that ends would close the WebSocket
// at once, with no close frame that states the reason.
func (c *cdpClient) readLoop() {
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		c.handle(data)
	}
}

// pump relays the browser's messages to the client until the client
// disconnects. The end of the pipe, a browser that stopped, disconnects it.
func (c *cdpClient) pump() {
	for {
		event, ok := c.events.Next(c.ctx)
		if !ok {
			if c.ctx.Err() == nil {
				c.disconnect(cdpReasonBrowserStopped)
			}
			return
		}
		switch {
		case event.IsResponse():
			c.relayResponse(event)
		case event.SessionID == "":
			c.relayBrowserEvent(event)
		default:
			c.relaySessionEvent(event)
		}
	}
}

// ---- Writing to the client ------------------------------------------------------

type cdpOutResponse struct {
	ID        int64           `json:"id"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpOutError    `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

type cdpOutError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

type cdpOutEvent struct {
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

// attachedToTargetParams is the event that tells the client of a session
// that the proxy attached for it.
type attachedToTargetParams struct {
	SessionID          string          `json:"sessionId"`
	TargetInfo         json.RawMessage `json:"targetInfo"`
	WaitingForDebugger bool            `json:"waitingForDebugger"`
}

// write sends one message to the client. A write that fails, or that the
// client does not read within cdpWriteTimeout, disconnects it.
func (c *cdpClient) write(msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		slog.Warn("browser: encode a raw CDP message", "tab_id", c.s.tabID, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cdpWriteTimeout)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
		c.disconnect(cdpReasonWriteFailed)
	}
}

// respond answers a call with result, which encoding/json encodes; nil is
// an empty object.
func (c *cdpClient) respond(id int64, sessionID string, result any) {
	raw := emptyCDPObject
	switch r := result.(type) {
	case nil:
	case json.RawMessage:
		if len(r) > 0 {
			raw = r
		}
	default:
		encoded, err := json.Marshal(r)
		if err != nil {
			c.fail(id, sessionID, err)
			return
		}
		raw = encoded
	}
	c.write(cdpOutResponse{ID: id, Result: raw, SessionID: sessionID})
}

// fail answers a call with an error: a browser error keeps its code and
// data, a cdpCallError its code, and every other error is a server error.
func (c *cdpClient) fail(id int64, sessionID string, err error) {
	out := &cdpOutError{Code: cdpCodeServerError, Message: err.Error()}
	var callErr *cdpCallError
	var browserErr *cdpconn.Error
	switch {
	case errors.As(err, &callErr):
		out.Code = callErr.code
	case errors.As(err, &browserErr):
		out = &cdpOutError{Code: browserErr.Code, Message: browserErr.Message, Data: browserErr.Data}
	}
	c.write(cdpOutResponse{ID: id, Error: out, SessionID: sessionID})
}

// emit sends an event that the proxy makes, on the browser's session when
// sessionID is empty.
func (c *cdpClient) emit(sessionID, method string, params any) {
	raw, err := json.Marshal(params)
	if err != nil {
		slog.Warn("browser: encode a raw CDP event", "tab_id", c.s.tabID, "method", method, "error", err)
		return
	}
	c.write(cdpOutEvent{Method: method, Params: raw, SessionID: sessionID})
}

// logCall records a Target call of the client in the activity log, with its
// outcome.
func (c *cdpClient) logCall(method, origin string, err error) {
	if strings.HasPrefix(method, "Target.") {
		c.s.logRawCDP(c.opener, cdpVerbCallPrefix+method, origin, err)
	}
}

// ---- The client's messages --------------------------------------------------------

// cdpIncoming is one message of the client. ID is a pointer, so a message
// with no id differs from id 0.
type cdpIncoming struct {
	ID        *int64          `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	SessionID string          `json:"sessionId"`
}

// handle answers or forwards one message of the client.
func (c *cdpClient) handle(data []byte) {
	var msg cdpIncoming
	if err := json.Unmarshal(data, &msg); err != nil || msg.ID == nil {
		c.fail(0, "", &cdpCallError{code: cdpCodeInvalidRequest, message: "Message must be a JSON object with an integer 'id' property"})
		return
	}
	id := *msg.ID
	if msg.Method == "" {
		c.fail(id, msg.SessionID, &cdpCallError{code: cdpCodeInvalidRequest, message: "Message must have string 'method' property"})
		return
	}
	if c.ctx.Err() != nil {
		// The client is disconnecting: nothing of it runs any more.
		return
	}
	if msg.SessionID != "" {
		c.handleSessionMessage(id, msg)
		return
	}
	c.handleBrowserMessage(id, msg)
}

// handleSessionMessage forwards a message on one of the client's sessions,
// unless its method reaches beyond the page.
func (c *cdpClient) handleSessionMessage(id int64, msg cdpIncoming) {
	c.mu.Lock()
	_, owned := c.sessions[msg.SessionID]
	c.mu.Unlock()
	if !owned {
		c.logCall(msg.Method, "", errCDPSessionNotFound)
		c.fail(id, msg.SessionID, errCDPSessionNotFound)
		return
	}
	refusal := pageMethodRefusal(msg.Method, msg.Params)
	if msg.Method == target.CommandDetachFromTarget {
		// The filter cannot tell the client's children apart; the client's
		// sessions can.
		refusal = c.childDetachRefusal(msg.SessionID, msg.Params)
	}
	if refusal != nil {
		c.logCall(msg.Method, "", refusal)
		c.fail(id, msg.SessionID, refusal)
		return
	}
	targetID := c.targetOfClientSession(msg.SessionID)
	if c.s.popupPreparing(targetID) {
		c.fail(id, msg.SessionID, errPagePreparing)
		return
	}
	forward := func() error { return c.forward(id, msg) }
	if guardedInputMethods[msg.Method] {
		if p := c.s.pageByTarget(targetID); p != nil {
			// The input event passes the page's input guard as an agent's
			// does (window.go). The forward only writes the event, and the
			// guard is set again after it; the browser handles one session's
			// messages in order, and it hands the event to the page while it
			// handles the call, so the flag that follows does not drop it.
			inner := forward
			forward = func() error { return p.withAgentInput(c.ctx, inner) }
		}
	}
	if err := forward(); err != nil {
		c.logCall(msg.Method, "", err)
		c.fail(id, msg.SessionID, err)
	}
}

// targetOfClientSession finds the target of the client's top-level session.
func (c *cdpClient) targetOfClientSession(sessionID string) target.ID {
	c.mu.Lock()
	var targetID target.ID
	// A session's parents end at a top-level session. The walk takes at most
	// one step for each session, so a chain that a bug made circular ends.
	for range len(c.sessions) {
		session, owned := c.sessions[sessionID]
		if !owned {
			break
		}
		if session.parent == "" {
			targetID = session.targetID
			break
		}
		sessionID = session.parent
	}
	c.mu.Unlock()
	return targetID
}

// pageMethodRefusal refuses a method on a page session that reaches beyond
// the page, or returns nil when the proxy forwards it. Chromium gives a page
// session of the pipe's client browser-wide access to these, so this filter
// is the boundary:
//   - every Target method but Target.setAutoAttach, which attaches the
//     page's own children and which the proxy follows (relaySessionEvent);
//     Target.sendMessageToTarget is among them. Target.detachFromTarget is
//     refused here too, and handleSessionMessage asks childDetachRefusal
//     instead, which admits the detach of the session's own child
//   - every Browser and SystemInfo method
//   - every method of the domains that act across the browser from a page
//     session: PWA (PWA.getOsAppState crashed the browser), Extensions,
//     Tracing, Cast, Memory, and Tethering (Probe results → Raw CDP)
//   - Page.setDownloadBehavior
//   - every Storage method that specifies a browserContextId
//   - a Page.navigate to a URL that URLAllowed refuses, such as file:// or
//     chrome://, which a page's own script cannot load either
//   - Input.setIgnoreInputEvents: the Worker owns the page's input guard
//     (window.go), and a flag that a client left set would drop the user's
//     input after the client left
func pageMethodRefusal(method string, params json.RawMessage) error {
	const where = " on a page session"
	switch {
	case method == target.CommandSetAutoAttach:
		return nil
	case method == cdppage.CommandNavigate:
		return navigateRefusal(params)
	case strings.HasPrefix(method, "Target."),
		hasBrowserWideDomain(method),
		method == "Page.setDownloadBehavior",
		method == input.CommandSetIgnoreInputEvents:
		return cdpRefusal(method, where)
	case strings.HasPrefix(method, "Storage.") && hasBrowserContextParam(params):
		return cdpRefusal(method, where)
	}
	return nil
}

// browserWideDomains are the CDP domains whose methods a page session of the
// pipe's client reaches across the browser: their effect is not limited to
// the page.
var browserWideDomains = []string{"Browser", "SystemInfo", "PWA", "Extensions", "Tracing", "Cast", "Memory", "Tethering"}

// hasBrowserWideDomain reports whether method belongs to one of
// browserWideDomains.
func hasBrowserWideDomain(method string) bool {
	domain, _, found := strings.Cut(method, ".")
	return found && slices.Contains(browserWideDomains, domain)
}

// navigateRefusal refuses a Page.navigate whose URL URLAllowed refuses, or
// whose params do not state one: what the proxy cannot read, it does not
// forward.
func navigateRefusal(params json.RawMessage) error {
	var navigate struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(params, &navigate); err != nil {
		return &cdpCallError{code: cdpCodeInvalidParams, message: "Page.navigate needs params with a url"}
	}
	if err := URLAllowed(navigate.URL); err != nil {
		return &cdpCallError{code: cdpCodeServerError, message: "LeapMux's CDP endpoint refuses Page.navigate: " + err.Error()}
	}
	return nil
}

// hasBrowserContextParam reports whether a call specifies a browserContextId
// or presents malformed parameters that the proxy must refuse.
func hasBrowserContextParam(params json.RawMessage) bool {
	if len(params) == 0 {
		return false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return true
	}
	_, present := fields["browserContextId"]
	return present
}

// forward writes a message of the client to the browser on its session. The
// response reaches the client through the pump, in the order of the pipe.
func (c *cdpClient) forward(id int64, msg cdpIncoming) error {
	c.gate.RLock()
	defer c.gate.RUnlock()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	var params any
	if len(msg.Params) > 0 && string(msg.Params) != "null" {
		params = msg.Params
	}
	c.callsMu.Lock()
	defer c.callsMu.Unlock()
	pipeID, err := c.proc.conn.StartTo(c.ctx, c.events, msg.SessionID, msg.Method, params)
	if err != nil {
		return err
	}
	c.calls[pipeID] = cdpForwardedCall{id: id, sessionID: msg.SessionID, method: msg.Method}
	return nil
}

// handleBrowserMessage answers a message at the browser level. The proxy
// implements the methods that reach the session's own pages, and refuses
// every other one.
func (c *cdpClient) handleBrowserMessage(id int64, msg cdpIncoming) {
	ctx, cancel := context.WithTimeout(c.ctx, cdpCallTimeout)
	defer cancel()
	var (
		result any
		origin string
		err    error
	)
	switch msg.Method {
	case cdpbrowser.CommandGetVersion:
		result, err = c.browserVersion(ctx)
	case cdpbrowser.CommandSetDownloadBehavior:
		err = c.setDownloadBehavior(msg.Params)
	case target.CommandGetTargetInfo:
		result, err = c.getTargetInfo(ctx, msg.Params)
	case target.CommandGetTargets:
		result, err = c.getTargets(ctx, msg.Params)
	case target.CommandSetDiscoverTargets:
		err = c.setDiscoverTargets(ctx, msg.Params)
	case target.CommandSetAutoAttach:
		err = c.setAutoAttach(ctx, msg.Params)
	case target.CommandAttachToTarget:
		result, origin, err = c.attachToTarget(ctx, msg.Params)
	case target.CommandCreateTarget:
		result, origin, err = c.createTarget(ctx, msg.Params)
	case target.CommandCloseTarget:
		result, origin, err = c.closeTarget(ctx, msg.Params)
	case target.CommandActivateTarget:
		origin, err = c.activateTarget(ctx, msg.Params)
	case target.CommandDetachFromTarget:
		err = c.detachFromTarget(ctx, msg.Params)
	default:
		err = cdpRefusal(msg.Method, "")
	}
	c.logCall(msg.Method, origin, err)
	if err != nil {
		c.fail(id, "", err)
		return
	}
	c.respond(id, "", result)
}

// errCDPSessionNotFound is Chromium's answer to a call on, or about, a session
// that does not exist; the proxy gives it for a session that is not the
// client's, so a client learns nothing of other sessions.
var errCDPSessionNotFound = &cdpCallError{code: cdpCodeSessionNotFound, message: "Session with given id not found."}

// detachSessionID reads the sessionId of a Target.detachFromTarget. The
// deprecated targetId form is refused: a target can hold sessions that are not
// the client's.
func detachSessionID(params json.RawMessage) (string, error) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return "", err
	}
	if p.SessionID == "" {
		return "", &cdpCallError{code: cdpCodeInvalidParams, message: "LeapMux's CDP endpoint detaches by sessionId only; send the sessionId of a session that it attached for you"}
	}
	return p.SessionID, nil
}

// detachFromTarget detaches one of the client's top-level sessions. The
// browser then announces the detach, and relayBrowserEvent forgets the session
// and its children and tells the client.
func (c *cdpClient) detachFromTarget(ctx context.Context, params json.RawMessage) error {
	sessionID, err := detachSessionID(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	session, owned := c.sessions[sessionID]
	c.mu.Unlock()
	if !owned || session.parent != "" {
		// A child detaches on its parent's session, as Chromium attached it.
		return errCDPSessionNotFound
	}
	return c.proc.conn.Call(ctx, "", target.CommandDetachFromTarget, &target.DetachFromTargetParams{SessionID: target.SessionID(sessionID)}, nil)
}

// childDetachRefusal admits a Target.detachFromTarget on the client's session
// parent only for a child that Chromium attached to that session; the browser
// then announces the detach on parent, and relaySessionEvent forgets the
// child.
func (c *cdpClient) childDetachRefusal(parent string, params json.RawMessage) error {
	sessionID, err := detachSessionID(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	session, owned := c.sessions[sessionID]
	c.mu.Unlock()
	if !owned || session.parent != parent {
		return errCDPSessionNotFound
	}
	return nil
}

// decodeParams reads a call's params into out; absent params leave it as it
// is.
func decodeParams(params json.RawMessage, out any) error {
	if len(params) == 0 || string(params) == "null" {
		return nil
	}
	if err := json.Unmarshal(params, out); err != nil {
		return &cdpCallError{code: cdpCodeInvalidParams, message: "Invalid parameters: " + err.Error()}
	}
	return nil
}

// requireFlatten refuses a call that asks for a session without flatten:
// such a session takes its messages through Target.sendMessageToTarget,
// which the proxy refuses.
func requireFlatten(flatten *bool) error {
	if flatten == nil || !*flatten {
		return &cdpCallError{code: cdpCodeInvalidParams, message: "LeapMux's CDP endpoint supports only flat sessions; send flatten: true"}
	}
	return nil
}

func (c *cdpClient) browserVersion(ctx context.Context) (json.RawMessage, error) {
	var version json.RawMessage
	if err := c.proc.conn.Call(ctx, "", cdpbrowser.CommandGetVersion, nil, &version); err != nil {
		return nil, err
	}
	return version, nil
}

// setDownloadBehavior answers a call that specifies no browser context, or the
// session's own, with success and changes nothing: the session's downloads
// stay where LeapMux puts them (downloads.go). Playwright's connectOverCDP
// sends it while it connects.
func (c *cdpClient) setDownloadBehavior(params json.RawMessage) error {
	var p struct {
		BrowserContextID cdp.BrowserContextID `json:"browserContextId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return err
	}
	if p.BrowserContextID != "" && p.BrowserContextID != c.contextID {
		return cdpRefusal(cdpbrowser.CommandSetDownloadBehavior, " for another browser context")
	}
	return nil
}

// browserTargetInfo is the browser target that the proxy shows the client.
func (c *cdpClient) browserTargetInfo() map[string]any {
	return map[string]any{
		"targetId":        c.browserTargetID,
		"type":            "browser",
		"title":           "",
		"url":             "",
		"attached":        true,
		"canAccessOpener": false,
	}
}

func (c *cdpClient) getTargetInfo(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TargetID target.ID `json:"targetId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if p.TargetID == "" || string(p.TargetID) == c.browserTargetID {
		return map[string]any{"targetInfo": c.browserTargetInfo()}, nil
	}
	_, raw, err := c.contextTarget(ctx, p.TargetID)
	if err != nil {
		return nil, err
	}
	return map[string]json.RawMessage{"targetInfo": raw}, nil
}

// cdpPageTarget reports whether a target belongs to web content. Chromium
// also puts its own WebUI and extension workers in a page's browser context.
func cdpPageTarget(info *target.Info) bool {
	if info == nil || info.TargetID == "" {
		return false
	}
	switch info.Type {
	case "page", "iframe", "worker", "shared_worker", "service_worker":
	default:
		return false
	}
	// A new target can have no URL. Pages can also create inline frames and
	// blob or data workers even though callers cannot navigate a tab to them.
	if info.URL == "" || info.URL == "about:srcdoc" ||
		strings.HasPrefix(info.URL, "data:") || strings.HasPrefix(info.URL, "blob:null/") {
		return true
	}
	targetURL, _ := strings.CutPrefix(info.URL, "blob:")
	return URLAllowed(targetURL) == nil
}

// contextTarget reads the info of a web target in the session's browser
// context. It answers as if any other target does not exist.
func (c *cdpClient) contextTarget(ctx context.Context, targetID target.ID) (*target.Info, json.RawMessage, error) {
	var result struct {
		TargetInfo json.RawMessage `json:"targetInfo"`
	}
	if err := c.proc.conn.Call(ctx, "", target.CommandGetTargetInfo, &target.GetTargetInfoParams{TargetID: targetID}, &result); err != nil {
		var browserErr *cdpconn.Error
		if errors.As(err, &browserErr) {
			return nil, nil, errCDPNoTarget
		}
		return nil, nil, err
	}
	var info target.Info
	if cdpconn.DecodeEvent(cdpconn.Event{Params: result.TargetInfo}, &info) != nil || !c.ownsTarget(&info) {
		return nil, nil, errCDPNoTarget
	}
	return &info, result.TargetInfo, nil
}

func (c *cdpClient) ownsTarget(info *target.Info) bool {
	return cdpPageTarget(info) && info.BrowserContextID == c.contextID
}

// contextTargetInfo is a target of the session's browser context, decoded
// and as the browser sent it.
type contextTargetInfo struct {
	info target.Info
	raw  json.RawMessage
}

// listContextTargets lists the web targets of the session's browser context.
// The optional filter is Target.getTargets' own filter.
func (c *cdpClient) listContextTargets(ctx context.Context, filter json.RawMessage) ([]contextTargetInfo, error) {
	var params any
	if len(filter) > 0 && string(filter) != "null" {
		params = map[string]json.RawMessage{"filter": filter}
	}
	var result struct {
		TargetInfos []json.RawMessage `json:"targetInfos"`
	}
	if err := c.proc.conn.Call(ctx, "", target.CommandGetTargets, params, &result); err != nil {
		return nil, err
	}
	var out []contextTargetInfo
	for _, raw := range result.TargetInfos {
		var info target.Info
		if cdpconn.DecodeEvent(cdpconn.Event{Params: raw}, &info) != nil || !c.ownsTarget(&info) {
			continue
		}
		out = append(out, contextTargetInfo{info: info, raw: raw})
	}
	return out, nil
}

func (c *cdpClient) getTargets(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Filter json.RawMessage `json:"filter"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	targets, err := c.listContextTargets(ctx, p.Filter)
	if err != nil {
		return nil, err
	}
	infos := make([]json.RawMessage, 0, len(targets))
	for _, t := range targets {
		infos = append(infos, t.raw)
	}
	return map[string]any{"targetInfos": infos}, nil
}

// setDiscoverTargets turns the client's discovery on or off. Turning it on
// announces every target of the context with Target.targetCreated before the
// answer, as Chromium does; the pump then relays the context's target
// events.
func (c *cdpClient) setDiscoverTargets(ctx context.Context, params json.RawMessage) error {
	var p struct {
		Discover bool `json:"discover"`
	}
	if err := decodeParams(params, &p); err != nil {
		return err
	}
	c.discoveryMu.Lock()
	c.discover = p.Discover
	if !p.Discover {
		clear(c.announced)
		c.discoveryMu.Unlock()
		return nil
	}
	c.destroyedWhileListing = make(map[target.ID]struct{})
	c.discoveryMu.Unlock()
	defer func() {
		c.discoveryMu.Lock()
		c.destroyedWhileListing = nil
		c.discoveryMu.Unlock()
	}()
	// Live events reach the client while the list is in progress.
	targets, err := c.listContextTargets(ctx, nil)
	if err != nil {
		return err
	}
	for _, t := range targets {
		params, err := json.Marshal(map[string]json.RawMessage{"targetInfo": t.raw})
		if err != nil {
			return fmt.Errorf("encode the initial target information: %w", err)
		}
		c.discoveryMu.Lock()
		c.announceLocked(t.info.TargetID, params)
		c.discoveryMu.Unlock()
	}
	return nil
}

// announceLocked publishes one Target.targetCreated under discoveryMu.
func (c *cdpClient) announceLocked(targetID target.ID, params json.RawMessage) {
	if _, destroyed := c.destroyedWhileListing[targetID]; destroyed {
		return
	}
	if _, announced := c.announced[targetID]; announced {
		return
	}
	c.announced[targetID] = struct{}{}
	c.write(cdpOutEvent{Method: "Target.targetCreated", Params: params})
}

// setAutoAttach implements the browser-level auto-attach for the session's
// pages: turning it on attaches each page of the context before the answer,
// as Chromium does, and the pump attaches each page that appears later. The
// sessions never wait for the debugger: the proxy attaches a page after the
// page started.
func (c *cdpClient) setAutoAttach(ctx context.Context, params json.RawMessage) error {
	var p struct {
		AutoAttach bool  `json:"autoAttach"`
		Flatten    *bool `json:"flatten"`
	}
	if err := decodeParams(params, &p); err != nil {
		return err
	}
	if p.AutoAttach {
		if err := requireFlatten(p.Flatten); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.autoAttach = p.AutoAttach
	c.mu.Unlock()
	if !p.AutoAttach {
		return nil
	}
	// The flag is set before the list, as setDiscoverTargets sets its own.
	targets, err := c.listContextTargets(ctx, nil)
	if err != nil {
		return err
	}
	for _, t := range targets {
		if t.info.Type == "page" {
			c.autoAttachTarget(t.info.TargetID)
		}
	}
	return nil
}

// autoAttachTarget attaches the client to a page for the browser-level
// auto-attach and announces the session with Target.attachedToTarget, once per
// target. A caller that finds the target taken waits until that attach
// ended, so whatever it sends next follows the event.
func (c *cdpClient) autoAttachTarget(targetID target.ID) {
	c.mu.Lock()
	if done, taken := c.attaching[targetID]; taken {
		c.mu.Unlock()
		select {
		case <-done:
		case <-c.ctx.Done():
		}
		return
	}
	done := make(chan struct{})
	c.attaching[targetID] = done
	c.mu.Unlock()
	defer close(done)
	ctx, cancel := context.WithTimeout(c.ctx, cdpCallTimeout)
	defer cancel()
	sessionID, raw, _, err := c.attachTarget(ctx, targetID)
	if err != nil {
		c.mu.Lock()
		if c.attaching[targetID] == done {
			delete(c.attaching, targetID)
		}
		c.mu.Unlock()
		slog.Debug("browser: auto-attach a raw CDP client to a page", "tab_id", c.s.tabID, "target_id", targetID, "error", err)
		return
	}
	c.emit("", "Target.attachedToTarget", attachedToTargetParams{SessionID: sessionID, TargetInfo: raw})
}

// attachTarget attaches a flat session to a target of the session's browser
// context and lists it as the client's.
func (c *cdpClient) attachTarget(ctx context.Context, targetID target.ID) (string, json.RawMessage, *target.Info, error) {
	info, raw, err := c.contextTarget(ctx, targetID)
	if err != nil {
		return "", nil, nil, err
	}
	var attached target.AttachToTargetResult
	if err := c.proc.conn.Call(ctx, "", target.CommandAttachToTarget, &target.AttachToTargetParams{TargetID: targetID, Flatten: ptr(true)}, &attached); err != nil {
		return "", nil, nil, err
	}
	sessionID := string(attached.SessionID)
	// The stream follows the session before the client learns of it, and the
	// browser sends a new session nothing until the client enables a domain,
	// so the client misses no event.
	if !c.registerSession(sessionID, cdpClientSession{targetID: targetID}) {
		return "", nil, nil, errors.New("the browser returned no usable CDP session")
	}
	return sessionID, raw, info, nil
}

func (c *cdpClient) attachToTarget(ctx context.Context, params json.RawMessage) (any, string, error) {
	var p struct {
		TargetID target.ID `json:"targetId"`
		Flatten  *bool     `json:"flatten"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, "", err
	}
	if err := requireFlatten(p.Flatten); err != nil {
		return nil, "", err
	}
	sessionID, raw, info, err := c.attachTarget(ctx, p.TargetID)
	if err != nil {
		return nil, "", err
	}
	// Chromium announces a new session with this event before its answer;
	// clients such as Puppeteer rely on that order.
	c.emit("", "Target.attachedToTarget", attachedToTargetParams{SessionID: sessionID, TargetInfo: raw})
	return map[string]string{"sessionId": sessionID}, urlOrigin(info.URL), nil
}

// createTarget opens a page of the session, which counts toward its limit
// of MaxPages, and becomes its active page unless the client asks for a page
// in the background. With the browser-level auto-attach on, the client hears
// of the page's session before the answer, as Playwright's newPage expects.
func (c *cdpClient) createTarget(ctx context.Context, params json.RawMessage) (any, string, error) {
	var p struct {
		URL              string               `json:"url"`
		BrowserContextID cdp.BrowserContextID `json:"browserContextId"`
		Background       bool                 `json:"background"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, "", err
	}
	if p.BrowserContextID != "" && p.BrowserContextID != c.contextID {
		return nil, "", cdpRefusal(target.CommandCreateTarget, " in another browser context")
	}
	url := p.URL
	if url == "" {
		url = AboutBlank
	}
	origin := urlOrigin(url)
	var page *Page
	err := c.s.rawCDPAction(ctx, func(actx context.Context) error {
		var err error
		page, err = c.s.openPage(actx, url, !p.Background)
		return err
	})
	if err != nil {
		return nil, origin, err
	}
	c.mu.Lock()
	autoAttach := c.autoAttach
	c.mu.Unlock()
	if autoAttach {
		c.autoAttachTarget(page.targetID)
	}
	return map[string]string{"targetId": string(page.targetID)}, origin, nil
}

// closeTarget closes a page of the session. The session keeps its last page.
func (c *cdpClient) closeTarget(ctx context.Context, params json.RawMessage) (any, string, error) {
	var p struct {
		TargetID target.ID `json:"targetId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, "", err
	}
	pageID, url := c.s.pageOfTarget(p.TargetID)
	if pageID == "" {
		return nil, "", errCDPNoTarget
	}
	origin := urlOrigin(url)
	if err := c.s.rawCDPAction(ctx, func(actx context.Context) error { return c.s.closePage(actx, pageID) }); err != nil {
		return nil, origin, err
	}
	return map[string]bool{"success": true}, origin, nil
}

// activateTarget makes a page the session's active page, which the pane then
// shows.
func (c *cdpClient) activateTarget(ctx context.Context, params json.RawMessage) (string, error) {
	var p struct {
		TargetID target.ID `json:"targetId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return "", err
	}
	pageID, url := c.s.pageOfTarget(p.TargetID)
	if pageID == "" {
		return "", errCDPNoTarget
	}
	return urlOrigin(url), c.s.rawCDPAction(ctx, func(context.Context) error { return c.s.selectPage(pageID) })
}

// ---- The browser's messages ---------------------------------------------------------

// relayResponse answers a forwarded call with the browser's response.
func (c *cdpClient) relayResponse(event cdpconn.Event) {
	c.callsMu.Lock()
	call, ok := c.calls[event.ID]
	delete(c.calls, event.ID)
	c.callsMu.Unlock()
	if !ok {
		return
	}
	if event.Err != nil {
		c.logCall(call.method, "", event.Err)
		c.fail(call.id, call.sessionID, event.Err)
		return
	}
	c.logCall(call.method, "", nil)
	c.respond(call.id, call.sessionID, event.Result)
}

// relayBrowserEvent relays an event of the browser's own session that
// concerns the client: a target event of the session's browser context
// while the client discovers targets, and the detach of one of the client's
// sessions. A new page of the context also reaches the browser-level
// auto-attach. Every other event of the browser's session stays with the
// proxy: it can identify other tabs' targets.
func (c *cdpClient) relayBrowserEvent(event cdpconn.Event) {
	switch event.Method {
	case "Target.targetCreated", "Target.targetInfoChanged":
		var ev target.EventTargetCreated
		if cdpconn.DecodeEvent(event, &ev) != nil || !c.ownsTarget(ev.TargetInfo) {
			return
		}
		c.discoveryMu.Lock()
		if c.discover {
			if _, announced := c.announced[ev.TargetInfo.TargetID]; announced && event.Method == "Target.targetInfoChanged" {
				c.write(cdpOutEvent{Method: event.Method, Params: event.Params})
			} else {
				c.announceLocked(ev.TargetInfo.TargetID, event.Params)
			}
		}
		c.discoveryMu.Unlock()
		c.mu.Lock()
		autoAttach := c.autoAttach
		c.mu.Unlock()
		if event.Method == "Target.targetCreated" && autoAttach && ev.TargetInfo.Type == "page" {
			c.autoAttachTarget(ev.TargetInfo.TargetID)
		}
	case "Target.targetDestroyed", "Target.targetCrashed":
		var ev struct {
			TargetID target.ID `json:"targetId"`
		}
		if json.Unmarshal(event.Params, &ev) != nil {
			return
		}
		c.mu.Lock()
		delete(c.attaching, ev.TargetID)
		c.mu.Unlock()
		c.discoveryMu.Lock()
		_, announced := c.announced[ev.TargetID]
		delete(c.announced, ev.TargetID)
		if c.destroyedWhileListing != nil && event.Method == "Target.targetDestroyed" {
			c.destroyedWhileListing[ev.TargetID] = struct{}{}
		}
		if c.discover && announced {
			c.write(cdpOutEvent{Method: event.Method, Params: event.Params})
		}
		c.discoveryMu.Unlock()
	case "Target.detachedFromTarget":
		var ev struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(event.Params, &ev) != nil {
			return
		}
		if !c.forgetSession("", ev.SessionID) {
			return
		}
		c.write(cdpOutEvent{Method: event.Method, Params: event.Params})
	}
}

// relaySessionEvent relays an event of one of the client's sessions. A child
// that Chromium attached to the session (Target.setAutoAttach on the page)
// becomes the client's too, and a child that detached leaves it.
func (c *cdpClient) relaySessionEvent(event cdpconn.Event) {
	c.mu.Lock()
	_, owned := c.sessions[event.SessionID]
	c.mu.Unlock()
	if !owned {
		// The session detached after the stream queued the event.
		return
	}
	switch event.Method {
	case "Target.attachedToTarget":
		var ev target.EventAttachedToTarget
		if cdpconn.DecodeEvent(event, &ev) != nil || ev.SessionID == "" {
			return
		}
		childSessionID := string(ev.SessionID)
		if !cdpPageTarget(ev.TargetInfo) ||
			(ev.TargetInfo.BrowserContextID != "" && ev.TargetInfo.BrowserContextID != c.contextID) {
			go c.dropChild(event.SessionID, childSessionID)
			return
		}
		if !c.registerSession(childSessionID, cdpClientSession{targetID: ev.TargetInfo.TargetID, parent: event.SessionID}) {
			return
		}
	case "Target.detachedFromTarget":
		var ev struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(event.Params, &ev) != nil || !c.forgetSession(event.SessionID, ev.SessionID) {
			return
		}
	}
	c.write(cdpOutEvent{Method: event.Method, Params: event.Params, SessionID: event.SessionID})
}

// dropChild resumes and detaches a child session that the client must not
// reach.
func (c *cdpClient) dropChild(parent, child string) {
	ctx, cancel := context.WithTimeout(context.Background(), cdpDetachTimeout)
	defer cancel()
	_ = c.proc.conn.Call(ctx, child, runtime.CommandRunIfWaitingForDebugger, nil, nil)
	_ = c.proc.conn.Call(ctx, parent, target.CommandDetachFromTarget, &target.DetachFromTargetParams{SessionID: target.SessionID(child)}, nil)
}

// registerSession stores session ownership and subscribes to its events.
func (c *cdpClient) registerSession(sessionID string, session cdpClientSession) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.sessions[sessionID]; sessionID == "" || exists {
		return false
	}
	if _, parentExists := c.sessions[session.parent]; session.parent != "" && !parentExists {
		return false
	}
	c.sessions[sessionID] = session
	c.events.Follow(sessionID)
	return true
}

// forgetSession removes a session owned by parent and stops its subtree's events.
func (c *cdpClient) forgetSession(parent, sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	session, ok := c.sessions[sessionID]
	if !ok || session.parent != parent {
		return false
	}

	children := make(map[string][]string)
	for id, session := range c.sessions {
		children[session.parent] = append(children[session.parent], id)
	}
	gone := []string{sessionID}
	for i := 0; i < len(gone); i++ {
		id := gone[i]
		gone = append(gone, children[id]...)
		delete(c.sessions, id)
		c.events.Unfollow(id)
	}
	return true
}

// detachSessions resumes every session of the client, in case one waits for
// its debugger, and detaches the client's sessions from the browser, so
// nothing that the client enabled on them outlives it. It runs after both of
// the client's goroutines ended, so no attach follows it.
func (c *cdpClient) detachSessions() {
	c.mu.Lock()
	var all, roots []string
	for id, session := range c.sessions {
		all = append(all, id)
		if session.parent == "" {
			roots = append(roots, id)
		}
	}
	c.sessions = map[string]cdpClientSession{}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), cdpDetachTimeout)
	defer cancel()
	var pending []*cdpconn.Pending
	for _, id := range all {
		if call, err := c.proc.conn.Start(id, runtime.CommandRunIfWaitingForDebugger, nil); err == nil {
			pending = append(pending, call)
		}
	}
	for _, id := range roots {
		if call, err := c.proc.conn.Start("", target.CommandDetachFromTarget, &target.DetachFromTargetParams{SessionID: target.SessionID(id)}); err == nil {
			pending = append(pending, call)
		}
	}
	for _, call := range pending {
		_ = call.Wait(ctx, nil)
	}
}
