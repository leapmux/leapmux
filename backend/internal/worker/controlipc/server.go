package controlipc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// AuthHeader is the request header the per-agent socket expects to
// carry the LEAPMUX_CONTROL_TOKEN.
const AuthHeader = "X-LeapMux-Token"

// Server hosts the per-agent ControlIPCService over a per-agent local
// IPC listener. Each spawned agent gets its own listener+token; the
// server is a thin wrapper that owns the listener lifetime and
// dispatches authenticated requests to a Router.
type Server struct {
	tokens   *TokenStore
	url      string
	listener net.Listener
	httpSrv  *http.Server
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	stopOnce sync.Once
}

// Options configures a per-agent server.
type Options struct {
	// SocketURL is "unix:<path>" on POSIX, "npipe:<name>" on Windows.
	SocketURL string
	// Token is the raw LEAPMUX_CONTROL_TOKEN handed to the spawned process.
	Token string
	// TokenInfo is the scope/identity associated with Token.
	TokenInfo TokenInfo
	// Router is the dispatch layer.
	Router *Router
	// OwnerUsername answers Whoami's username; see Factory.OwnerUsername.
	// nil reports "".
	OwnerUsername func(userid.UserID) string
	// HubURL is the Hub URL this Worker connects to; reported by Whoami when set.
	HubURL string
	// TabTunnels is the store of the tunnel sessions. With nil,
	// OpenTunnelSession and DialTunnelConn answer Unimplemented.
	TabTunnels *service.TabTunnelStore
	// Lifetime ends when the Worker starts to stop. Each tunnel session of the
	// socket then ends with the reason `worker_stopping`. A session whose
	// channel to a sibling Worker closes after the end of Lifetime states the
	// same reason. nil never ends.
	Lifetime context.Context
}

// Listen starts a per-agent local-IPC server. Callers should call
// Close when the agent exits to tear down both the socket and the
// in-memory token registration.
func Listen(opts Options) (*Server, error) {
	if opts.Token == "" || opts.SocketURL == "" || opts.Router == nil {
		return nil, errors.New("controlipc: Token, SocketURL, Router required")
	}
	tokens := NewTokenStore()
	tokens.Register(opts.Token, opts.TokenInfo)

	ln, err := locallisten.Listen(opts.SocketURL)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", opts.SocketURL, err)
	}
	lifetime := opts.Lifetime
	if lifetime == nil {
		lifetime = context.Background()
	}
	mux := http.NewServeMux()
	svc := &handler{
		tokens:        tokens,
		router:        opts.Router,
		ownerUsername: opts.OwnerUsername,
		hubURL:        opts.HubURL,
		tabTunnels:    opts.TabTunnels,
		lifetime:      lifetime,
		// New for each Listen, so a relaunch of a spawn on the same socket URL
		// cannot reach a session of the listener that it replaced.
		socketID: id.Generate(),
	}
	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterControlIPCServiceHandler(connectServer, svc)
	connectMux := http.NewServeMux()
	// Unbounded, as this surface was before: the read limit is per message,
	// and an inner RPC's payload is whatever the outer one carried.
	connecthttp.Mount(connectMux, connectServer, connecthttp.WithReadMaxBytes(0))
	mux.Handle("/", withAuth(svc, connectMux))

	protocols := &http.Protocols{}
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	baseCtx, cancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:   mux,
		Protocols: protocols,
		// Limits an HTTP/1.1 client that never finishes its headers. It does not limit the
		// streams of HTTP/2: see TestH2CStreamSurvivesHeaderTimeout in backend/hub.
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		// See http2ConnReceiveBuffer. The configuration applies to every RPC
		// of the socket.
		HTTP2: &http.HTTP2Config{
			MaxConcurrentStreams:          http2MaxConcurrentStreams,
			MaxReceiveBufferPerStream:     http2StreamReceiveBuffer,
			MaxReceiveBufferPerConnection: http2ConnReceiveBuffer,
		},
	}
	s := &Server{
		tokens:   tokens,
		url:      opts.SocketURL,
		listener: ln,
		httpSrv:  srv,
		cancel:   cancel,
	}
	s.wg.Go(func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("controlipc serve error", "url", opts.SocketURL, "error", err)
		}
	})
	return s, nil
}

// URL returns the listener URL (unix:<path> / npipe:<name>).
func (s *Server) URL() string { return s.url }

// Close cancels active requests, closes their connections and the listener,
// and joins the accept loop. The Unix listener removes its socket once.
// Close is idempotent. It does not wait for application handlers, because a
// handler can close its own server while removing its tab.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		s.cancel()
		_ = s.httpSrv.Close()
		locallisten.CloseAccepted(s.listener)
		_ = s.listener.Close()
		s.wg.Wait()
	})
	return nil
}

// withAuth enforces the X-LeapMux-Token header and stashes the
// authenticated TokenInfo on the request context for handlers to read.
func withAuth(h *handler, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get(AuthHeader)
		if token == "" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		info, err := h.tokens.Lookup(token)
		if err != nil {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		if info.ResumeAuthority != nil && !info.ResumeAuthority.OutputAdmitted() {
			http.Error(w, "the agent has not verified its session", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(contextWithToken(r.Context(), info, token)))
	})
}

// SocketKind tags the spawned-entity flavour folded into a per-spawn
// socket path. Splitting the agent / terminal namespaces keeps the
// path collision-free even when two truncated IDs share their first 8
// chars (and lets the file name flag the spawn kind at a glance).
type SocketKind string

const (
	SocketKindAgent    SocketKind = "agent"
	SocketKindTerminal SocketKind = "terminal"
)

// logKey is the slog attribute name for the id of a spawn of this kind.
//
// Derived rather than passed alongside the kind, for the reason the spawn
// derives TokenInfo.TerminalID the same way: the two cannot then disagree, and
// an agent spawn cannot be logged under "terminal_id" by mistake. The default
// arm returns a non-empty name so slog never receives an empty attribute key.
func (k SocketKind) logKey() string {
	switch k {
	case SocketKindAgent:
		return "agent_id"
	case SocketKindTerminal:
		return "terminal_id"
	default:
		return "spawn_id"
	}
}

// shortPrefix returns the first n chars of s, or s if it's shorter.
// Used to keep Unix socket paths under the 104-byte sun_path limit
// on macOS / *BSD when the underlying IDs are 48-char nanoids.
// 8 chars of the 62-symbol alphanumeric alphabet give ~47 bits of
// entropy per ID — collisions across the spawns of a single
// worker's process lifetime are not a practical concern.
func shortPrefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// SocketDir returns the preferred private directory for control sockets,
// located in the Worker's runtime directory under XDG_RUNTIME_DIR.
// PrepareSocketDirectory selects a short private namespace when this path cannot fit.
func SocketDir(dataDir string) string {
	return filepath.Join(accountpaths.RuntimeDirForDataDir(dataDir), "control")
}

// SocketURL derives a socket URL from the directory and spawn identity.
// Relaunches keep the same URL, so remintControlIPC must retire the old listener
// before it starts the replacement. Windows uses the full IDs in a named pipe.
func SocketURL(socketDir, workerID string, kind SocketKind, entityID string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("npipe:leapmux-worker-%s-%s-%s", workerID, kind, entityID)
	}
	file := string(kind[0]) + "-" + shortPrefix(entityID, 8) + ".sock"
	return "unix:" + filepath.Join(socketDir, file)
}

// MintToken returns a fresh raw token suitable for the
// LEAPMUX_CONTROL_TOKEN env var. Re-uses the project's nanoid generator
// for ~286 bits of entropy.
func MintToken() string {
	return id.Generate()
}

// --- Context plumbing ---

type ctxKey struct{}

type ctxValue struct {
	Info  TokenInfo
	Token string
}

func contextWithToken(ctx context.Context, info TokenInfo, token string) context.Context {
	return context.WithValue(ctx, ctxKey{}, ctxValue{Info: info, Token: token})
}

func tokenFromContext(ctx context.Context) (TokenInfo, string, bool) {
	v, ok := ctx.Value(ctxKey{}).(ctxValue)
	if !ok {
		return TokenInfo{}, "", false
	}
	return v.Info, v.Token, true
}

// --- ConnectRPC handler ---

type handler struct {
	leapmuxv1connect.UnimplementedControlIPCServiceHandler
	tokens        *TokenStore
	router        *Router
	ownerUsername func(userid.UserID) string
	hubURL        string
	// tabTunnels is the store of the tunnel sessions, and socketID is the id
	// under which this socket's sessions are stored. See tunnel.go.
	tabTunnels *service.TabTunnelStore
	socketID   string
	// lifetime ends when the Worker starts to stop (see Options.Lifetime). It
	// is never nil.
	lifetime context.Context
}

func (h *handler) Whoami(ctx context.Context, req *leapmuxv1.WhoamiRequest) (*leapmuxv1.WhoamiResponse, error) {
	info, _, ok := tokenFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "no token")
	}
	resp := &leapmuxv1.WhoamiResponse{
		UserId:   info.UserID.String(),
		WorkerId: info.WorkerID,
		TabId:    info.TabID,
		TabType:  info.TabType,
		HubUrl:   h.hubURL,
	}
	if h.ownerUsername != nil {
		resp.Username = h.ownerUsername(info.UserID)
	}
	return resp, nil
}

func (h *handler) CallInner(ctx context.Context, req *leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error) {
	info, _, ok := tokenFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "no token")
	}
	resp, err := h.router.CallInner(ctx, info,
		req.GetMethod(), req.GetPayload(),
		req.GetTargetWorkerId())
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (h *handler) StreamInner(ctx context.Context, req *leapmuxv1.StreamInnerRequest, stream leapmuxv1connect.ControlIPCServiceStreamInnerServerStream) error {
	info, _, ok := tokenFromContext(ctx)
	if !ok {
		return connect.NewError(connect.CodeUnauthenticated, "no token")
	}
	return h.router.StreamInner(ctx, info,
		req.GetMethod(), req.GetPayload(),
		req.GetTargetWorkerId(),
		req.GetClientRequestId(),
		func(msg *leapmuxv1.InnerStreamMessage) error {
			return stream.Send(msg)
		})
}

func (h *handler) UpdateStream(ctx context.Context, req *leapmuxv1.UpdateStreamRequest) (*leapmuxv1.UpdateStreamResponse, error) {
	if err := h.router.UpdateStream(req); err != nil {
		return nil, err
	}
	return &leapmuxv1.UpdateStreamResponse{}, nil
}

// tabTypeWireName projects a TabType enum to the canonical lowercase wire
// string. Returns "" for the unspecified zero value, so callers can guard the
// env-var emit with the same `if != "" then add` shape.
//
// It reads the GENERATED table rather than restating the CLI's switch. That
// duplicate existed only to avoid a worker->cli import; `generated/contracts` is
// a leaf both sides already depend on, so the copy is no longer the cheaper
// option -- and the copy is what let this projection stop at "file" while the
// enum had grown an IMAGE value.
func tabTypeWireName(t leapmuxv1.TabType) string {
	return contracts.TabTypeWireToken[t]
}

// EnvVars assembles the LEAPMUX_CONTROL_* env vars to inject into the
// spawned process. The spawn path applies them through controlenv.Apply.
// controlenv declares each variable's name, which the CLI reads through the
// same constants.
//
// Only the small set of values the CLI can't cheaply derive from the
// tab id is injected. Every entity-ID variable carries an explicit
// _ID suffix so scripts can grep for `LEAPMUX_CONTROL_*_ID` to list
// every identifier in the spawn's context:
//
//   - SOCK / TOKEN — bound to this socket, immutable.
//   - USER_ID / WORKER_ID — the spawn's principal and host worker.
//   - TAB_ID + TAB_TYPE — the spawned tab's id plus "agent"/"terminal"
//     discriminator. This is the canonical anchor everything else
//     hangs off via the hub LocateTab RPC.
//   - WORKING_DIR / AGENT_PROVIDER — set at spawn, immutable for the
//     lifetime of the agent; saved here so the CLI doesn't have to
//     round-trip the worker on every invocation.
//   - CLI — cliExecutable, the absolute path of the Worker's link to the
//     CLI that serves it (see CLIDirectory). controlenv.Apply puts its
//     directory first on PATH. Absent when cliExecutable is "", because the
//     Worker has no such link.
//
// Workspace id and tile id are deliberately NOT injected — they're
// derivable from TAB_ID via a single hub LocateTab call, and deriving
// avoids both the staleness window (tab moves) and any way for a
// misbehaving client to inject a lying value.
func EnvVars(socketURL, token string, info TokenInfo, cliExecutable string) []string {
	envs := []string{
		controlenv.SocketVariable + "=" + socketURL,
		controlenv.TokenVariable + "=" + token,
		controlenv.UserIDVariable + "=" + info.UserID.String(),
		controlenv.WorkerIDVariable + "=" + info.WorkerID,
	}
	if info.TabID != "" {
		envs = append(envs, controlenv.TabIDVariable+"="+info.TabID)
	}
	// A quake terminal has no advertised TabID. TerminalID still identifies
	// the terminal that hosts the process. See TokenInfo.TerminalID.
	if info.TerminalID != "" {
		envs = append(envs, controlenv.TerminalIDVariable+"="+info.TerminalID)
	}
	if tt := tabTypeWireName(info.TabType); tt != "" {
		envs = append(envs, controlenv.TabTypeVariable+"="+tt)
	}
	if info.WorkingDir != "" {
		envs = append(envs, controlenv.WorkingDirVariable+"="+info.WorkingDir)
	}
	if info.AgentProvider != "" {
		envs = append(envs, controlenv.AgentProviderVariable+"="+info.AgentProvider)
	}
	if cliExecutable != "" {
		envs = append(envs, controlenv.CLIVariable+"="+cliExecutable)
	}
	return envs
}
