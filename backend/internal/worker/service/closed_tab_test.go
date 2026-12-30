package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/terminput"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/eventjournal"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/util/drain"
)

// testChannelGrant is the grant a channel-open fixture announces.
//
// The Hub sends the opening credential's scopes on the wire, and a worker that
// receives NONE refuses the handshake -- the zero grant reaches nothing, so an
// omitted field denies rather than admits. Every fixture here is about what
// happens AFTER the channel opens, so each announces the ordinary
// non-administrative grant. A test that means to exercise a narrower one says
// so at its own call site.
var testChannelGrant = authscope.ScopesToWire(authscope.NonAdminGrant())

// testResponseWriter captures responses and stream messages sent by handlers.
//
// Some handlers (e.g. tunnel reads) emit stream messages from background
// goroutines, so writes are guarded by mu. Tests that read fields while a
// background goroutine may still be writing should call streamsSnapshot
// instead of accessing the slice directly.
type testResponseWriter struct {
	channelID  string
	mu         sync.Mutex
	responses  []*leapmuxv1.InnerRpcResponse
	errors     []testError
	streams    []*leapmuxv1.InnerStreamMessage
	streamCtrl channel.StreamController
	failStream bool
	// ended closes when the handler sends its End frame. A test waits on it
	// rather than polling, because the frame comes from the session goroutine
	// and a real-time budget only measures how loaded the runner is.
	ended     chan struct{}
	endClosed bool
}

// streamEndSignal returns the channel that closes on the End frame. Created on
// demand, so a testResponseWriter built as a struct literal works too.
func (w *testResponseWriter) streamEndSignal() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.endedLocked()
}

func (w *testResponseWriter) endedLocked() chan struct{} {
	if w.ended == nil {
		w.ended = make(chan struct{})
	}
	return w.ended
}

// killStreamSends makes every later SendStream fail, simulating a dead
// transport for the replay paths that classify send errors.
func (w *testResponseWriter) killStreamSends() {
	w.mu.Lock()
	w.failStream = true
	w.mu.Unlock()
}

type testError struct {
	code    int32
	message string
	domain  leapmuxv1.RpcErrorDomain
	reason  leapmuxv1.RpcErrorReason
}

func (w *testResponseWriter) SendResponse(r *leapmuxv1.InnerRpcResponse) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.responses = append(w.responses, r)
	return nil
}

func (w *testResponseWriter) SendError(code int32, msg string) error {
	return w.SendErrorWithDetails(code, msg, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (w *testResponseWriter) SendErrorWithDetails(code int32, msg string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.errors = append(w.errors, testError{code: code, message: msg, domain: domain, reason: reason})
	return nil
}

func (w *testResponseWriter) SendStream(ctx context.Context, m *leapmuxv1.InnerStreamMessage) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failStream {
		return errors.New("test: transport gone")
	}
	w.streams = append(w.streams, m)
	if m.GetEnd() && !w.endClosed {
		w.endClosed = true
		close(w.endedLocked())
	}
	return nil
}

func (w *testResponseWriter) ChannelID() string   { return w.channelID }
func (*testResponseWriter) MaxPayloadBudget() int { return 0 }
func (w *testResponseWriter) BindStream(ctrl channel.StreamController) (func(), bool) {
	w.mu.Lock()
	w.streamCtrl = ctrl
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		w.streamCtrl = nil
		w.mu.Unlock()
	}, true
}

// deliverStreamRequest invokes the bound StreamController as if an
// InnerStreamRequest arrived on the wire.
func (w *testResponseWriter) deliverStreamRequest(payload []byte, cancel bool) {
	w.mu.Lock()
	ctrl := w.streamCtrl
	w.mu.Unlock()
	if ctrl == nil {
		return
	}
	if cancel {
		ctrl.OnCancel()
		return
	}
	ctrl.OnClientFrame(payload)
}

// testChannelID is the channel id that every fresh testResponseWriter in this
// package shares, so the watchers and writers that a test registers use one
// key. setupTestService opens no channel session under it: every handshake
// ends with an SLH-DSA signature, and one per fixture made this package
// minutes slower. A test that needs a live session opens its own channel, as
// artifact_discovery_session_test.go does.
const testChannelID = "test-ch"

// newTestWriter returns a testResponseWriter bound to the package's
// canonical channel id. Use instead of the literal so a future channel
// id change is a single edit here.
func newTestWriter() *testResponseWriter {
	return &testResponseWriter{channelID: testChannelID}
}

// registerAgentWatch installs sender as a FULL watcher for agentID on channelID,
// bypassing session ownership. Handler tests use it so FULL content broadcasts
// reach a capture writer. Production uses the atomic ApplyAgentWatchesForSession operation.
func registerAgentWatch(svc *Service, channelID, agentID string, sender channel.ResponseWriter) {
	svc.Watchers.agents.setWatches(channelID, []watchEntry{{id: agentID, replay: agentReplayTuple{replayID: 1}}}, sender)
}

// registerTerminalWatch is the terminal twin of registerAgentWatch.
func registerTerminalWatch(svc *Service, channelID, terminalID string, sender channel.ResponseWriter) {
	svc.Watchers.terminals.setWatches(channelID, []watchEntry{{id: terminalID}}, sender)
}

// privateEventRecorder collects Option 1b WorkerPrivateEvents delivered on a
// live PrivateEventsBus subscription for tests.
type privateEventRecorder struct {
	mu     sync.Mutex
	events []*leapmuxv1.WorkerPrivateEvent
	ch     chan *leapmuxv1.WorkerPrivateEvent
	cancel context.CancelFunc
	done   chan error
}

func startPrivateEventRecorder(t *testing.T, svc *Service, domains ...leapmuxv1.WorkerStateDomain) *privateEventRecorder {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	rec := &privateEventRecorder{
		ch:     make(chan *leapmuxv1.WorkerPrivateEvent, 256),
		cancel: cancel,
		done:   make(chan error, 1),
	}
	var domMap map[leapmuxv1.WorkerStateDomain]bool
	if len(domains) > 0 {
		domMap = make(map[leapmuxv1.WorkerStateDomain]bool, len(domains))
		for _, d := range domains {
			domMap[d] = true
		}
	}
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	opts := PrivateSubscribeOptions{
		Domains: domMap,
		Visible: func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
	}
	bootstrapped := make(chan struct{})
	var once sync.Once
	go func() {
		rec.done <- svc.PrivateEvents.SnapshotAndSubscribe(
			ctx,
			svc.RegisteredBy(),
			opts,
			func(ctx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
				return svc.buildPrivateEventsSnapshot(ctx, caller, opts)
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				rec.mu.Lock()
				rec.events = append(rec.events, evt)
				rec.mu.Unlock()
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					once.Do(func() { close(bootstrapped) })
				}
				select {
				case rec.ch <- evt:
				default:
				}
				return nil
			},
		)
	}()
	t.Cleanup(func() {
		cancel()
		err := <-rec.done
		_ = err
	})
	<-bootstrapped
	return rec
}

func (r *privateEventRecorder) snapshot() []*leapmuxv1.WorkerPrivateEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*leapmuxv1.WorkerPrivateEvent(nil), r.events...)
}

// rejections returns every error the handler reported, in whichever
// shape it used: a unary InnerRpcResponse error for a unary method, or an
// InnerStreamMessage carrying an error for a streaming one.
//
// A gate rejection means the same thing either way, so a test asserting
// that a method denies access should not have to know which kind of
// method it is -- and must not stop checking simply because the shape
// changed. Both shapes are collected here so the caller keeps asserting
// the code and the message.
func (w *testResponseWriter) rejections() []testError {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := append([]testError(nil), w.errors...)
	for _, m := range w.streams {
		if m.GetError() != nil {
			out = append(out, testError{code: m.GetError().GetCode(), message: m.GetError().GetMessage()})
		}
	}
	return out
}

// responsesSnapshot copies unary replies while a handler may still write them.
func (w *testResponseWriter) responsesSnapshot() []*leapmuxv1.InnerRpcResponse {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.InnerRpcResponse(nil), w.responses...)
}

// streamsSnapshot returns a copy of streams under the lock so callers can
// iterate without racing concurrent SendStream writes from handler
// goroutines. The lock also establishes happens-before with the writer so
// proto payload bytes produced in another goroutine are safe to unmarshal.
func (w *testResponseWriter) streamsSnapshot() []*leapmuxv1.InnerStreamMessage {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.InnerStreamMessage(nil), w.streams...)
}

// setupOption configures setupTestService. Use the with* helpers below
// rather than constructing setupConfig directly.
type setupOption func(*setupConfig)

type setupConfig struct {
	databasePath                 string
	remoteIPC                    ControlIPCFactory
	rewriteQuery                 func(string) string
	clock                        quartz.Clock
	terminalClock                quartz.Clock
	maxMessageSize               int
	registry                     *agent.Registry
	beforeArtifactDiscoveryWrite func()
	browserEgress                *browser.EgressDialer
	wakeLock                     *wakelock.ActivityTracker
}

// withWakeLock gives the Service a sleep lock tracker through Config, so
// service.New installs its work check as it does in production.
func withWakeLock(tracker *wakelock.ActivityTracker) setupOption {
	return func(c *setupConfig) { c.wakeLock = tracker }
}

// withBrowserEgress sets the Service's browser egress dialer before
// RegisterAll, as bootstrap does, so a browser_egress tunnel open dials
// through d.
func withBrowserEgress(d *browser.EgressDialer) setupOption {
	return func(c *setupConfig) { c.browserEgress = d }
}

// withTerminalClock builds the Service's terminal Manager on clock, so a test
// drives the timers of each terminal it spawns: the fallback wait of an initial
// command, and the reader drain after an exit.
func withTerminalClock(clock quartz.Clock) setupOption {
	return func(c *setupConfig) { c.terminalClock = clock }
}

// withRegistry builds the Service's agent manager over r instead of the full
// testRegistry, so a test can stand a wrapped plugin in for one provider without
// changing what any other test sees.
func withRegistry(r *agent.Registry) setupOption {
	return func(c *setupConfig) { c.registry = r }
}

// withClock installs the clock the Service's startup registries arm their
// timers on, through Config, so a test never writes svc.AgentStartup.clock
// after construction. Those registries read the field without their own mutex,
// so a write that lands after the first begin() is a data race.
func withClock(clock quartz.Clock) setupOption {
	return func(c *setupConfig) { c.clock = clock }
}

// withDatabasePath stores the Worker database in a file, so a second service can open it after
// the first one stopped.
func withDatabasePath(path string) setupOption {
	return func(c *setupConfig) { c.databasePath = path }
}

// withRemoteIPC wires the worker's RemoteIPC factory before handlers are
// registered so tests can assert mint/release semantics for the
// LEAPMUX_CONTROL_* token without poking svc.ControlIPC directly.
func withRemoteIPC(ipc ControlIPCFactory) setupOption {
	return func(c *setupConfig) { c.remoteIPC = ipc }
}

// withQueryRewrite runs every statement through rewrite before it reaches the
// database, so a test can fault ONE generated query and leave the rest alone.
//
// This is the only seam that reaches a read a handler makes AFTER its own id
// gate already proved the row exists. Schema surgery cannot separate the two:
// the gate and the read address the same table, and rewriting the read is the
// only way to produce the missing row or the store fault that the gate makes
// unreachable. Match on the `-- name: <Query> :one` header that sqlc puts at
// the top of each statement, not on the SQL body, so a reworded query still
// selects the same seam.
func withQueryRewrite(rewrite func(query string) string) setupOption {
	return func(c *setupConfig) { c.rewriteQuery = rewrite }
}

// withMaxMessageSize shrinks the worker's application payload budget, so a
// test can reach a size guard without building a response of the default
// budget's size. Zero keeps the default, exactly as production config does.
func withMaxMessageSize(n int) setupOption {
	return func(c *setupConfig) { c.maxMessageSize = n }
}

// rewritingDBTX hands each statement to rewrite and runs whatever comes back.
// A rewrite that returns its argument unchanged is a passthrough.
type rewritingDBTX struct {
	inner   db.DBTX
	rewrite func(string) string
}

func (r rewritingDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return r.inner.ExecContext(ctx, r.rewrite(query), args...)
}

func (r rewritingDBTX) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return r.inner.PrepareContext(ctx, r.rewrite(query))
}

func (r rewritingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return r.inner.QueryContext(ctx, r.rewrite(query), args...)
}

func (r rewritingDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return r.inner.QueryRowContext(ctx, r.rewrite(query), args...)
}

var serviceTestKeysOnce = sync.OnceValues(noiseutil.GenerateCompositeKeypair)

// serviceTestKeys shares the complete keypair that the channel manager of every
// service fixture reads but never mutates.
func serviceTestKeys(t *testing.T) *noiseutil.CompositeKeypair {
	t.Helper()
	key, err := serviceTestKeysOnce()
	require.NoError(t, err)
	return key
}

// setupTestService creates a minimal service.Service with an in-memory DB
// and a channel manager configured per the supplied options.
func setupTestService(t *testing.T, opts ...setupOption) (*Service, *testServiceDispatcher, *testResponseWriter) {
	t.Helper()

	cfg := setupConfig{databasePath: ":memory:"}
	for _, opt := range opts {
		opt(&cfg)
	}

	sqlDB, err := workerdb.Open(cfg.databasePath, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(context.Background(), sqlDB))

	// The manager opens no channel. See testChannelID for why.
	chmgr := channel.NewManager("worker-test", serviceTestKeys(t), leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(*leapmuxv1.ConnectRequest) error { return nil }, nil, 0, 0)
	t.Cleanup(chmgr.CloseAll)

	// Built through service.New, not by hand.
	//
	// A hand-rolled &Service{} is the same "declared but never wired"
	// hazard the Config embedding exists to remove, reintroduced in the
	// harness: it omitted PrivateEvents and TabPayloads -- both
	// documented "always non-nil after New" -- so WatchWorkerPrivateEvents
	// returned early on its own nil guard and any test dispatching it
	// passed without exercising anything. Going through the constructor
	// means these tests run the wiring production runs, and a field added
	// to New is covered the moment it exists.
	registry := cfg.registry
	if registry == nil {
		registry = testRegistry
	}
	var terminalOptions []terminal.ManagerOption
	if cfg.terminalClock != nil {
		terminalOptions = append(terminalOptions, terminal.WithClock(cfg.terminalClock))
	}
	svc := New(Config{
		ResolveTabPublication: fixtureResolveTabPublication, PublishTab: fixturePublishTab, CancelTabPublication: fixtureCancelTabPublication, WorkerID: "worker-1",
		CheckTabRetirement:    fixtureRetiredTabs,
		RetireNativeAgentTabs: fixtureRetireNativeTabs,
		DB:                    sqlDB,
		Channels:              chmgr,
		Send:                  func(*leapmuxv1.ConnectRequest) error { return nil },
		Agents:                agent.NewManager(registry, nil),
		Terminals:             terminal.NewManager(terminalOptions...),
		HomeDir:               t.TempDir(),
		DataDir:               t.TempDir(),
		// The test callers act as "user-1" (see dispatch), so make that the
		// worker's owner: the owner is the ordinary caller in production,
		// and the machine-scoped families (file/git/sysinfo/tunnel) admit
		// only them. In production this arrives from the Hub's
		// connect-time WorkerIdentity rather than at construction.
		SeedRegisteredBy: "user-1",
		Clock:            cfg.clock,
		MaxMessageSize:   cfg.maxMessageSize,
		WakeLock:         cfg.wakeLock,
	})
	// The queue arms a real maturity timer for every scheduled item, and a
	// timer that outlives the case would read a closed database in a later
	// one. Cleanups run last-in first-out, so this stop runs before the
	// database close registered above.
	t.Cleanup(svc.InputQueue.StopAndWait)
	t.Cleanup(svc.tabSnooze.stop)
	// Its goroutine does not run, so it is a machine that did not reach the Hub yet.
	svc.SetUpAccountStore(AccountStoreParams{Connected: func() bool { return false }})
	svc.ControlIPC = cfg.remoteIPC
	svc.beforeArtifactDiscoveryWriteFn = cfg.beforeArtifactDiscoveryWrite
	svc.BrowserEgress = cfg.browserEgress
	// Before RegisterAll, exactly like every other field of Service: the
	// struct's own contract makes that the last point at which a write is
	// ordered ahead of every handler goroutine.
	if cfg.rewriteQuery != nil {
		svc.Queries = db.New(rewritingDBTX{inner: sqlDB, rewrite: cfg.rewriteQuery})
	}
	svc.readTabCreationIdentityFn = fixtureTabCreationIdentity(svc)

	// The backstop for a case that spawns an agent and never defers
	// drainAllInFlight. Registered AFTER the sqlDB.Close cleanup above, so LIFO
	// runs it FIRST and the exit bookkeeping still has a database to write to.
	//
	// It is a backstop and not the mechanism: a t.TempDir the case takes after
	// this point registers its own cleanup later still, so LIFO would remove
	// the directory before this runs. Only the deferred drain is ordered ahead
	// of every t.Cleanup -- see testutil.StopAllAgents.
	t.Cleanup(func() { testutil.StopAllAgents(svc.Agents) })

	d := channel.NewDispatcher()
	// RegisterAll binds svc.Cleanup itself, so tracked handlers dispatched
	// here make Shutdown wait exactly the way they do in production.
	RegisterAll(d, svc)

	// No case may arm a real settle window. Such a window waits out settleDelay.
	// It would fire after the case ended, read a closed database and broadcast to
	// a torn-down watcher. A case that DRIVES the window calls holdSettles again
	// for the handle.
	holdSettles(t, svc.Output)
	owned := &testServiceDispatcher{Dispatcher: d}
	t.Cleanup(func() { owned.closeFixture(t, svc) })
	return svc, owned, newTestWriter()
}

// startTestTerminal spawns a live PTY via svc.Terminals, persists a
// matching DB row so the requireTerminal lookup succeeds, and registers
// the full cleanup chain. Returns the working directory assigned to the
// terminal so tests can use it for follow-up assertions.
func startTestTerminal(t *testing.T, svc *Service, ctx context.Context, id string) string {
	t.Helper()
	workingDir := t.TempDir()

	require.NoError(t, svc.Terminals.StartTerminal(ctx, terminal.Options{
		ID: id, Shell: testutil.TestShell(), WorkingDir: workingDir,
		Cols: 80, Rows: 24,
	}, func(terminal.Output) {}, nil))
	testutil.RegisterTerminalCleanup(t, svc.Terminals, id)

	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: id, WorkingDir: workingDir,
		Cols: 80, Rows: 24, Screen: []byte{},
	}))
	return workingDir
}

// openTerminalViaRPC drives the OpenTerminal RPC end-to-end: dispatch,
// unmarshal, and wait for the PTY to register in the manager. Returns
// the terminal id minted by the worker. Tests that need to assert
// against the dispatch response should call dispatch directly.
//
// Always registers terminal cleanup (same as startTestTerminal). Callers
// typically pass t.TempDir() as workingDir; that cleanup is registered
// before this helper runs, so LIFO cleanup stops the shell first. Without
// that order, Windows unlinkat on the temp dir fails with "used by
// another process" because the live cmd.exe still has the directory open
// as its CWD. Cleanup also releases the shell when a test fails before
// it reaches Shutdown.
func openTerminalViaRPC(t *testing.T, svc *Service, d testRPCDispatcher, w *testResponseWriter, workingDir string) string {
	t.Helper()
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		Shell:      testutil.TestShell(),
		WorkingDir: workingDir,
		// 200 cols rather than 80 so cmd.exe's long t.TempDir-derived
		// prompt (e.g. `C:\Users\RUNNER~1\AppData\Local\Temp\<long
		// test name>\<id>>` ~ 90 chars) plus the trailing input does
		// not wrap. ConPTY's cooked-mode line editor can read partial
		// `exit 42` as `exit` when the line wraps, losing the digits
		// and exiting with errorlevel 0 instead of 42.
		Cols: 200,
		Rows: 24,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	terminalID := openResp.GetTerminalId()
	require.NotEmpty(t, terminalID)
	waitForTerminalSpawn(t, svc, terminalID, "spawn")
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)
	return terminalID
}

// sendShellLine writes a complete shell command to the PTY. On Windows
// it writes one byte at a time so each char becomes its own ConPTY
// KEY_EVENT_RECORD — bulk writes can land out of order in the console
// input queue (e.g. `\r` processed ahead of trailing digits), so cmd
// sees `exit` instead of `exit 7`. On Unix the line goes through as a
// single write.
func sendShellLine(t *testing.T, d testRPCDispatcher, terminalID string, line []byte) {
	t.Helper()
	if runtime.GOOS == "windows" {
		for i := range line {
			dispatch(d, leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, &leapmuxv1.SendInputRequest{
				TerminalId: terminalID,
				Data:       []byte{line[i]},
			}, newTestWriter())
		}
		return
	}
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, &leapmuxv1.SendInputRequest{
		TerminalId: terminalID,
		Data:       line,
	}, newTestWriter())
}

// exitTerminalAndWait sends `exit <code>` followed by Enter and waits
// for the PTY to register as exited. Use exitArg="" for a clean exit
// (code 0) or " 42" for a non-zero exit. The returned writer is
// retained for API compatibility; no current caller inspects it.
//
// The exit command is always sent with an explicit code (empty exitArg
// becomes " 0") so the shell's exit status does not depend on its
// inherited `$?`. macOS GitHub runners occasionally leave `$?` non-zero
// after `/bin/sh -i -l` init scripts, which would make a bare `exit`
// pick up that code instead of 0. The input is allowed to sit in the
// PTY's stdin buffer until the shell finishes its init scripts and
// reads it — no prompt-ready handshake is required because the parsed
// exit code does not depend on the shell having drained `$?`.
func exitTerminalAndWait(t *testing.T, svc *Service, d testRPCDispatcher, terminalID, exitArg string) *testResponseWriter {
	t.Helper()
	if exitArg == "" {
		exitArg = " 0"
	}
	sendShellLine(t, d, terminalID, []byte("exit"+exitArg+testutil.TestShellEnter()))
	waitForTerminalExit(t, svc.Terminals, terminalID)
	return newTestWriter()
}

// drainAllInFlight joins any runAgentStartup / runTerminalStartup
// goroutines spawned during the test and waits for any in-flight close
// handlers tracked on svc.Cleanup. Call via `defer` immediately after
// setupTestService so it fires ahead of t.Cleanup-registered TempDir
// removal (test-body t.TempDir cleanups run first in LIFO order, and a
// `defer` runs even earlier — before any t.Cleanup). Without this, the
// background goroutines' trailing DB writes, git rollback, or broadcast
// work can race the cleanup, surfacing as "sql: database is closed"
// warnings or "directory not empty" TempDir removal failures.
func drainAllInFlight(svc *Service) {
	svc.AgentStartup.WaitForInFlight()
	svc.TerminalStartup.WaitForInFlight()
	<-svc.Cleanup.DoneChan()
	// AFTER the startup waits, so a spawn still in flight is registered in the
	// manager by the time this looks -- stopping "every agent" before the last
	// one exists would miss exactly the process a case just asked for.
	//
	// A spawned agent's cwd is its tab's working dir, which is a t.TempDir, and
	// nothing else reaps it. See testutil.StopAllAgents for why that is a leak
	// on every platform and a hard failure only on Windows, and for why this
	// belongs in the deferred drain rather than in a t.Cleanup.
	testutil.StopAllAgents(svc.Agents)
}

// dispatch is a helper that marshals a request proto and dispatches it as the
// worker's own owner ("user-1", the identity setupTestService seeds).
func dispatch(d testRPCDispatcher, method string, req proto.Message, w *testResponseWriter) {
	dispatchAsWithContext(d, context.Background(), userid.MustNew("user-1"), method, req, w)
}

// dispatchWithContext is dispatch with an explicit request context.
func dispatchWithContext(d testRPCDispatcher, ctx context.Context, method string, req proto.Message, w *testResponseWriter) {
	dispatchAsWithContext(d, ctx, userid.MustNew("user-1"), method, req, w)
}

// dispatchAs is dispatch with an explicit caller, for the access-control probes
// that need someone OTHER than the worker's owner.
func dispatchAs(d testRPCDispatcher, caller userid.UserID, method string, req proto.Message, w *testResponseWriter) {
	dispatchAsWithContext(d, context.Background(), caller, method, req, w)
}

// dispatchAsWithContext marshals req and dispatches it with an explicit context
// and caller.
//
// It panics, and so fails the calling test, when the dispatcher holds no
// handler for the method: the dispatcher would answer Unimplemented, and a test
// asserting a refusal would then pass for the wrong reason.
func dispatchAsWithContext(d testRPCDispatcher, ctx context.Context, caller userid.UserID, method string, req proto.Message, w *testResponseWriter) {
	if !slices.Contains(d.Methods(), method) {
		panic("dispatch: no handler is registered for " + method)
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		panic(err)
	}
	dispatchTestRequest(d, ctx, channel.LocalAgentCaller(caller), &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
}

func TestListAgentMessages_ClosedAgent_ReturnsEmpty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	// Create an agent and add a message.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	}))
	_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:        "msg-1",
		AgentID:   "agent-1",
		Source:    leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:   []byte("hello"),
		CreatedAt: sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)

	// Verify messages are returned when agent is open.
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId: "agent-1",
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Len(t, resp.GetMessages(), 1, "open agent should return messages")

	// Close the agent.
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-1")))

	// Verify empty response for closed agent.
	w2 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId: "agent-1",
	}, w2)
	require.Len(t, w2.responses, 1)
	var resp2 leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w2.responses[0].GetPayload(), &resp2))
	assert.Empty(t, resp2.GetMessages(), "closed agent should return empty messages")
	assert.False(t, resp2.GetHasMore(), "closed agent should return has_more=false")
}

func TestListAgents_ClosedAgent_NotReturned(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	// Create two agents.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-open",
		WorkingDir: "/tmp",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-closed",
		WorkingDir: "/tmp",
	}))

	// Close one agent.
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-closed")))

	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{
		TabIds: []string{"agent-open", "agent-closed"},
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListAgentsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetAgents(), 1, "only open agent should be returned")
	assert.Equal(t, "agent-open", resp.GetAgents()[0].GetId())
}

func TestListTerminals_ClosedTerminal_NotReturned(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	// Create two terminals via DB.
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-open",
		WorkingDir: "/tmp",
		Cols:       80,
		Rows:       24,
		Screen:     []byte("open screen"),
	}))
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-closed",
		WorkingDir: "/tmp",
		Cols:       80,
		Rows:       24,
		Screen:     []byte("closed screen"),
		ClosedAt:   sqltime.SQLiteNullTimeOf(time.Now()),
	}))

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{
		TabIds: []string{"term-open", "term-closed"},
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListTerminalsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetTerminals(), 1, "only open terminal should be returned")
	assert.Equal(t, "term-open", resp.GetTerminals()[0].GetTerminalId())
	assert.Equal(t, []byte("open screen"), resp.GetTerminals()[0].GetScreen())
}

func TestWatchEvents_ClosedAgent_NotWatched(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	// Create an agent, add a message, then close it.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-closed",
		WorkingDir: "/tmp",
	}))
	_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:        "msg-1",
		AgentID:   "agent-closed",
		Source:    leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:   []byte("hello"),
		CreatedAt: sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-closed")))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{
			{AgentId: "agent-closed", Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST},
		},
	}, w)

	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	require.Len(t, ack.GetRejectedAgents(), 1)
	assert.Equal(t, "agent-closed", ack.GetRejectedAgents()[0].GetEntityId())
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
		ack.GetRejectedAgents()[0].GetReason())
	assert.False(t, streamEndedWithError(w), "partial rejection must not end the stream")

	// Verify no watcher was registered.
	agentWatchers := svc.Watchers.agents.count("agent-closed")
	assert.Equal(t, 0, agentWatchers, "no watcher should be registered for closed agent")
}

func TestWatchEvents_ClosedTerminal_NotWatched(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	// Create a terminal and close it.
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-closed",
		WorkingDir: "/tmp",
		Cols:       80,
		Rows:       24,
		Screen:     []byte("some screen"),
		ClosedAt:   sqltime.SQLiteNullTimeOf(time.Now()),
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-closed"}},
	}, w)

	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	require.Len(t, ack.GetRejectedTerminals(), 1)
	assert.Equal(t, "term-closed", ack.GetRejectedTerminals()[0].GetEntityId())
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
		ack.GetRejectedTerminals()[0].GetReason())
	assert.False(t, streamEndedWithError(w), "partial rejection must not end the stream")

	// Verify no watcher was registered.
	termWatchers := svc.Watchers.terminals.count("term-closed")
	assert.Equal(t, 0, termWatchers, "no watcher should be registered for closed terminal")
}

// TestWatchEvents_UnknownAgent_NotWatched pins the rejection branch that
// survives: an id this worker holds no OPEN row for is refused, and nothing is
// registered for it. (A CLOSED agent takes the same path -- ListAgentsByIDs
// filters closed_at IS NULL, so the row simply never loads.)
func TestWatchEvents_UnknownAgent_NotWatched(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{
			{AgentId: "agent-unknown", Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST},
		},
	}, w)

	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	require.Len(t, ack.GetRejectedAgents(), 1)
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
		ack.GetRejectedAgents()[0].GetReason())
	assert.False(t, streamEndedWithError(w))

	assert.Equal(t, 0, svc.Watchers.agents.count("agent-unknown"),
		"no watcher should be registered for an agent this worker does not hold")
}

// TestWatchEvents_UnknownTerminal_NotWatched is the terminal mirror.
func TestWatchEvents_UnknownTerminal_NotWatched(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-unknown"}},
	}, w)

	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	require.Len(t, ack.GetRejectedTerminals(), 1)
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
		ack.GetRejectedTerminals()[0].GetReason())
	assert.False(t, streamEndedWithError(w))

	assert.Equal(t, 0, svc.Watchers.terminals.count("term-unknown"),
		"no watcher should be registered for a terminal this worker does not hold")
}

// TestShutdown_BroadcastsDisconnectNoticeToLiveWatchers pins the half of the
// shutdown notice that reaches the USER rather than the database.
//
// A worker that is going down cannot replay anything afterwards -- the process
// is gone -- so this broadcast is the only chance a browser has to learn its
// terminal died. TestShutdown_PersistsTerminalScreenSnapshots covers the DB
// row, but it starts the terminal with a throwaway output handler, so nothing
// was asserting that a subscriber gets the notice at all.
func TestShutdown_BroadcastsDisconnectNoticeToLiveWatchers(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	// Via the RPC so the terminal carries the real broadcasting output
	// handler (makeTerminalOutputFn) rather than a test stub.
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())

	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: terminalID,
		}},
	}, wWatch)
	ack := waitWatchUpdateAck(t, wWatch)
	require.Empty(t, ack.GetRejectedTerminals(), "WatchEvents must attach cleanly before shutdown")
	waitTerminalWatchCount(t, svc, terminalID, 1)

	svc.Shutdown()

	require.Eventually(t, func() bool {
		var got []string
		for _, s := range wWatch.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
				continue
			}
			if data := resp.GetTerminalEvent().GetData(); data != nil {
				got = append(got, string(data.GetData()))
			}
		}
		return strings.Contains(strings.Join(got, ""), "[Worker disconnected - Press Enter to restart or Ctrl+D to close]")
	}, 2*time.Second, 10*time.Millisecond,
		"Shutdown must broadcast the disconnect notice to live watchers, not only persist it")
}

func TestShutdown_StopsRunningAgents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: workingDir,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	require.True(t, svc.Agents.HasAgent("agent-1"))

	svc.Shutdown()

	// StopAll joins every exit goroutine before it returns, so the slot is
	// gone at the return and no poll is needed.
	assert.False(t, svc.Agents.HasAgent("agent-1"),
		"Shutdown must StopAll agents; Setsid children do not die with the worker process group")
}

// TestShutdown_BroadcastsDisconnectNoticeBeforeDraining pins the ORDER, which
// is the half that actually decides whether the user sees the notice.
//
// Shutdown's drains wait for in-flight agent/terminal startups, and a startup
// parked in its CLI handshake can hold that for tens of seconds. Broadcasting
// after them meant that under load the Hub's idle timeout could declare the
// worker gone and tear down its channels first, so the notice was written to a
// stream nobody was relaying -- the browser's terminal just stopped, with
// nothing logged. The broadcast now happens before anything that can block.
func TestShutdown_BroadcastsDisconnectNoticeBeforeDraining(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())

	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: terminalID,
		}},
	}, wWatch)
	ack := waitWatchUpdateAck(t, wWatch)
	require.Empty(t, ack.GetRejectedTerminals(), "WatchEvents must attach cleanly before shutdown")
	waitTerminalWatchCount(t, svc, terminalID, 1)

	// An agent startup that never finishes on its own: this is what Shutdown's
	// AgentStartup.WaitForInFlight parks on.
	release := make(chan struct{})
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		<-release
		return nil, nil
	}
	wAgent := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, wAgent)
	require.Empty(t, wAgent.errors)

	shutdownDone := make(chan struct{})
	go func() {
		svc.Shutdown()
		close(shutdownDone)
	}()
	// Unblock the startup no matter how this test exits, so Shutdown can return
	// and the deferred cleanups are not left waiting on it.
	defer func() {
		close(release)
		<-shutdownDone
	}()

	noticeSeen := func() bool {
		for _, s := range wWatch.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
				continue
			}
			if data := resp.GetTerminalEvent().GetData(); data != nil &&
				bytes.Contains(data.GetData(), []byte("[Worker disconnected - Press Enter to restart or Ctrl+D to close]")) {
				return true
			}
		}
		return false
	}

	require.Eventually(t, noticeSeen, 5*time.Second, 10*time.Millisecond,
		"the notice must reach watchers while the drain is still parked")

	// And the drain really is still parked -- otherwise the assertion above
	// would pass even with the broadcast left at the end of Shutdown.
	select {
	case <-shutdownDone:
		t.Fatal("Shutdown returned before the parked startup was released; the ordering was not exercised")
	default:
	}
}

func TestShutdown_NotifiesAndStopsInputBeforeSetupDrain(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	svc.refreshSetupSkills = func(context.Context, *devtools.Host) error {
		close(entered)
		<-release
		return nil
	}
	svc.StartSetupRefresh(t.Context())
	<-entered
	defer close(release)
	const budget = time.Minute
	clock := testutil.NewQuartzMock(t)
	svc.ShutdownDeadline = drain.NewDeadline(clock, budget)
	svc.ShutdownDeadline.Start()
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	watch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: terminalID}},
	}, watch)
	require.Empty(t, waitWatchUpdateAck(t, watch).GetRejectedTerminals())
	waitTerminalWatchCount(t, svc, terminalID, 1)
	done := make(chan struct{})
	go func() { defer close(done); svc.Shutdown() }()
	defer func() {
		clock.Advance(budget).MustWait(testutil.DeadlineContext(t))
		<-done
	}()
	require.Eventually(t, func() bool {
		for _, frame := range watch.streamsSnapshot() {
			var response leapmuxv1.WatchEventsResponse
			if proto.Unmarshal(frame.GetPayload(), &response) == nil &&
				bytes.Contains(response.GetTerminalEvent().GetData().GetData(), []byte("[Worker disconnected - Press Enter to restart or Ctrl+D to close]")) {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	assert.ErrorIs(t, svc.InputQueue.RetireAgent(t.Context(), "test-agent"), inputqueue.ErrManagerStopped)
}

func TestShutdown_PersistsTerminalScreenSnapshots(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()

	// Start a real terminal.
	require.NoError(t, svc.Terminals.StartTerminal(ctx, terminal.Options{
		ID:            "term-1",
		Shell:         testutil.TestShell(),
		WorkingDir:    workingDir,
		ShellStartDir: "",
		Cols:          80,
		Rows:          24,
	}, func(terminal.Output) {}, nil))

	require.True(t, svc.Terminals.UpdateTitle("term-1", "user@host: ~/dir"))

	// Persist the initial record (like OpenTerminal does).
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-1",
		WorkingDir: workingDir,
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
	}))

	// Send a command so the terminal has screen content.
	require.NoError(t, svc.Terminals.SendInput("term-1", terminput.Input{Data: []byte("echo shutdown_test" + testutil.TestShellEnter())}))

	// Wait until the echo output appears in the screen buffer; otherwise
	// Shutdown can race ahead of the shell processing the input.
	testutil.AssertEventually(t, func() bool {
		screen, _, _, _ := svc.Terminals.ScreenSnapshotSince("term-1", 0)
		return bytes.Contains(screen, []byte("shutdown_test"))
	}, "expected terminal screen to contain 'shutdown_test'")

	// Kill the PTY after Shutdown via RegisterTerminalCleanup (not
	// StopAll): Shutdown deliberately leaves shells running, and on
	// Windows cmd.exe holding workingDir as CWD makes t.TempDir's
	// RemoveAll fail unless the process is stopped and reaped first.
	testutil.RegisterTerminalCleanup(t, svc.Terminals, "term-1")

	// Call Shutdown — should persist screen to DB.
	svc.Shutdown()

	// Verify screen data was saved to DB.
	dbTerm, err := svc.Queries.GetTerminal(ctx, "term-1")
	require.NoError(t, err)
	assert.Positive(t, len(dbTerm.Screen), "screen should be persisted after Shutdown")
	assert.Contains(t, string(dbTerm.Screen), "shutdown_test")
	assert.Contains(t, string(dbTerm.Screen), "[Worker disconnected - Press Enter to restart or Ctrl+D to close]")
	assert.Equal(t, "user@host: ~/dir", dbTerm.Title, "title should be persisted after Shutdown")
	assert.False(t, dbTerm.ClosedAt.Valid, "Shutdown should not set closed_at")
}

// TestShutdown_PreservesNaturalExitCode pins the contract that
// `Shutdown` does not clobber a previously-persisted exit notice for a
// terminal that already exited naturally. Without the IsExited skip in
// Shutdown, a disconnect notice would be written over the natural exit.
func TestShutdown_PreservesNaturalExitCode(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		// cmd.exe under ConPTY on the GitHub Windows runner exits with
		// errorlevel 0 regardless of the `exit N` argument typed at the
		// prompt, even when the input is echoed back to the screen
		// correctly. Reproduced with widened cols, byte-by-byte input,
		// /D to skip AutoRun, and explicit exit codes — none restore
		// the expected exit-code propagation. The contract under test
		// (Shutdown must not clobber a previously-persisted exit code)
		// is exercised cross-platform by
		// TestPersistTerminalOnExit_ShutdownDoesNotClobberRealExitCode
		// via a direct persistTerminalOnExit call.
		t.Skip("cmd.exe + ConPTY does not propagate `exit N` to OS exit code on this runner")
	}
	ctx := context.Background()
	svc, d, w := setupTestService(t)

	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	// Exit with a non-zero, non-sentinel code so a regression that
	// writes the shutdown sentinel (-1) or the zero-value default (0)
	// is unambiguous.
	exitTerminalAndWait(t, svc, d, terminalID, " 42")
	testutil.AssertEventually(t, func() bool {
		row, err := svc.Queries.GetTerminal(ctx, terminalID)
		return err == nil && strings.Contains(string(row.Screen), "[Terminal process exited (42) - Press Enter to restart or Ctrl+D to close]")
	}, "exit handler must persist exit notice with exit code 42")
	code, ok := svc.Terminals.ExitCode(terminalID)
	require.True(t, ok)
	assert.Equal(t, 42, code)

	svc.Shutdown()

	dbTerm, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.Contains(t, string(dbTerm.Screen), "[Terminal process exited (42) - Press Enter to restart or Ctrl+D to close]",
		"Shutdown must not clobber the natural exit notice of an already-exited terminal")
	assert.NotContains(t, string(dbTerm.Screen), "Worker disconnected",
		"Shutdown must not append a disconnect notice to an already-exited terminal")
}

func TestOpenTerminal_ExitPersistsExitedNotice(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())

	enter := testutil.TestShellEnter()
	w2 := newTestWriter()
	// Send the echo marker as a separate input so exitTerminalAndWait
	// can drive the canonical `exit + enter` flow and wait for IsExited.
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, &leapmuxv1.SendInputRequest{
		TerminalId: terminalID,
		Data:       []byte("echo exit_notice_test" + enter),
	}, w2)
	require.Empty(t, w2.errors)
	exitTerminalAndWait(t, svc, d, terminalID, "")

	// Assertions are split so a failure on any individual condition
	// surfaces a specific error message rather than an option "condition
	// never satisfied". The disconnect notice is the behavior under test;
	// the echoed-command check is an indirect sanity probe that the PTY
	// actually processed input.
	code, ok := svc.Terminals.ExitCode(terminalID)
	require.True(t, ok, "expected clean exit (exit code 0) to be recorded in memory")
	assert.Equal(t, 0, code)

	testutil.AssertEventually(t, func() bool {
		dbTerm, err := svc.Queries.GetTerminal(ctx, terminalID)
		return err == nil && strings.Contains(string(dbTerm.Screen), "[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]")
	}, "expected exit notice with exit code to be persisted in screen snapshot")

	// Skip the echoed-command substring check on Windows: cmd.exe under
	// ConPTY renders its banner and prompt through VT sequences that can
	// push the typed command off the visible 80×24 buffer by the time
	// the screen is snapshotted, so this check is unreliable there. The
	// disconnect-notice assertion above already covers the behavior the
	// test is meant to pin.
	if runtime.GOOS != "windows" {
		testutil.AssertEventually(t, func() bool {
			dbTerm, err := svc.Queries.GetTerminal(ctx, terminalID)
			return err == nil && strings.Contains(string(dbTerm.Screen), "exit_notice_test")
		}, "expected echoed command output to survive in screen snapshot")
	}
}

// TestWatchEvents_NarrowedRequest_UnsubscribesTheOmittedAgent pins the
// handler half of replace-semantics: a WatchEvents request states the
// channel's whole current interest, so an agent the client stops naming
// is unsubscribed.
//
// Nothing else can retire it. Closing a stream is client-local -- there
// is no cancel frame on the E2EE wire -- so the previous request's
// sender never errors and the send-failure sweep never fires. Before
// this, every closed tab left a registration that kept costing a
// marshal, an AEAD seal and a hub send on every event for the life of
// the channel.
func TestWatchEvents_NarrowedRequest_UnsubscribesTheOmittedAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	for _, id := range []string{"agent-1", "agent-2"} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			ID:         id,
			WorkingDir: "/tmp",
		}))
	}

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}, {AgentId: "agent-2", ReplayId: 1}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)
	waitAgentWatchCount(t, svc, "agent-2", 1)

	// The agent-2 tab closed; the client revises with only agent-1.
	payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(payload, false)

	require.Eventually(t, func() bool {
		return svc.Watchers.agents.count("agent-2") == 0 && svc.Watchers.agents.count("agent-1") == 1
	}, time.Second, 10*time.Millisecond)
}

// TestWatchEvents_TerminalLookupFailure_KeepsSubscriptions pins the guard
// on replace-semantics' sharp edge for a LOOKUP_FAILED terminal half.
//
// The terminal lookup DEGRADES on error (it warns and carries on) rather
// than returning like the agent one, so a failed query leaves every
// requested terminal "rejected". Read as a statement of interest that
// would mean "this channel watches no terminals" and unsubscribe them
// all -- turning a transient DB blip into a silently dead UI that only a
// reconnect could fix.
//
// Keeping the set is necessary but not sufficient: the surviving
// registrations must stay bound to the same long-lived stream writer.
func TestWatchEvents_TerminalLookupFailure_KeepsAndRebindsSubscriptions(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	}))
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-1",
		WorkingDir: "/tmp",
		Cols:       80,
		Rows:       24,
		Screen:     []byte("s"),
	}))

	req := &leapmuxv1.WatchEventsRequest{
		Agents:    []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-1"}},
	}
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, req, w)
	waitTerminalWatchCount(t, svc, "term-1", 1)
	assert.Equal(t, []string{"term-1"}, waitWatchUpdateAck(t, w).GetTerminalIds())
	registered := svc.Watchers.terminals.senderFor("term-1", testChannelID)
	require.NotNil(t, registered)

	// Break ONLY the terminal lookup, so the agent half still verifies and
	// the request does not fall into the everything-was-rejected branch --
	// this has to exercise the degrade path itself.
	//
	// Done by dropping the table rather than swapping svc.Queries: Queries
	// is injected wiring, which the Service contract says is never written
	// once handlers dispatch, and a test that writes it anyway normalises
	// exactly the race that contract exists to forbid.
	_, err := svc.DB.Exec("DROP TABLE terminals")
	require.NoError(t, err)

	// Re-issue on the SAME writer via a stream revision.
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	w.deliverStreamRequest(payload, false)

	assert.Equal(t, 1, svc.Watchers.terminals.count("term-1"),
		"a failed lookup must not be read as 'watches no terminals'")
	assertSameSender(t, registered, svc.Watchers.terminals.senderFor("term-1", testChannelID),
		"the kept subscription must stay on the same stream")
	ack := waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return len(a.GetRejectedTerminals()) == 1
	})
	assert.Equal(t, []string{"term-1"}, ack.GetTerminalIds())
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED,
		ack.GetRejectedTerminals()[0].GetReason())
}

// TestWatchEvents_TerminalLookupFailure_TellsAFreshChannelToRetry covers
// LOOKUP_FAILED when the channel holds no prior terminal registration.
//
// A long-lived stream preserves whatever this channel already holds --
// but a page refresh mints a NEW channel, which holds nothing. There is
// then no registration to keep and none to create; the ack must list
// LOOKUP_FAILED so the client retries rather than treating the stream as
// successfully watching the terminal.
func TestWatchEvents_TerminalLookupFailure_TellsAFreshChannelToRetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	}))

	// No prior WatchEvents on this channel: nothing is registered, exactly
	// as after a page refresh.
	_, err := svc.DB.Exec("DROP TABLE terminals")
	require.NoError(t, err)

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents:    []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-1"}},
	}, w)

	waitAgentWatchCount(t, svc, "agent-1", 1)
	assert.Equal(t, 0, svc.Watchers.terminals.count("term-1"),
		"precondition: a fresh channel registers nothing for failed terminals")

	ack := waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return len(a.GetRejectedTerminals()) == 1
	})
	require.NotNil(t, ack)
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED,
		ack.GetRejectedTerminals()[0].GetReason())
	assert.False(t, streamEndedWithError(w),
		"a failed terminal lookup must not kill the stream")
}

// TestWatchEvents_EmptyRequestUnsubscribesWithoutAnError pins the only
// way a client can retire its subscriptions while keeping the stream.
//
// A cancel frame ends the stream; an empty WatchEvents revision keeps the
// stream open and clears interest. That has to be treated as a legitimate
// statement -- unsubscribe everything, ack with no rejections -- and NOT
// as the "you named entities and all of them were rejected" case.
func TestWatchEvents_EmptyRequestUnsubscribesWithoutAnError(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	}))
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-1",
		WorkingDir: "/tmp",
		Cols:       80,
		Rows:       24,
		Screen:     []byte("s"),
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents:    []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-1"}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)
	waitTerminalWatchCount(t, svc, "term-1", 1)

	unsubscribe := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{})
	require.NoError(t, err)
	w.deliverStreamRequest(payload, false)

	require.Eventually(t, func() bool {
		return !svc.Watchers.agents.hasEntity("agent-1") && !svc.Watchers.terminals.hasEntity("term-1")
	}, time.Second, 10*time.Millisecond)

	ack := waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return len(a.GetRejectedAgents()) == 0 && len(a.GetRejectedTerminals()) == 0 &&
			!svc.Watchers.agents.hasEntity("agent-1")
	})
	require.NotNil(t, ack)
	assert.Empty(t, ack.GetRejectedAgents())
	assert.Empty(t, ack.GetRejectedTerminals())
	assert.False(t, streamEndedWithError(w),
		"unsubscribing is a legitimate request, not an error the client should retry")
	_ = unsubscribe
}

// TestShutdown_LiveOutputBetweenPassesDoesNotDoubleTheNotice pins the
// idempotency of Shutdown's two-pass broadcast against the case the screen-byte
// check cannot see.
//
// The second pass exists for terminals that were still starting during the
// drains. Its guard used to be `bytes.HasSuffix(screen,
// terminalExitedNoticeSuffix)`, which only holds while the screen STOPS at the
// notice. Shutdown hangs up the PTYs after its drains, so a running build
// can append more output between the passes. The suffix check then
// failed and the user got the notice twice, with live output sandwiched
// between, both in the browser and in the restored scrollback.
func TestShutdown_LiveOutputBetweenPassesDoesNotDoubleTheNotice(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())

	notified := make(map[string]struct{})
	svc.broadcastTerminalsDisconnected(notified)

	// The shell keeps writing after the first pass, exactly as a build or a
	// pager would across the drains between the two sweeps.
	require.True(t, svc.Terminals.AppendOutput(terminalID, []byte("build still running...\r\n")))

	svc.broadcastTerminalsDisconnected(notified)

	row, err := svc.Queries.GetTerminal(context.Background(), terminalID)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(row.Screen), "[Worker disconnected - Press Enter to restart or Ctrl+D to close]"),
		"the notice must be appended exactly once per terminal per shutdown")
}

// TestPersistTerminalOnExit_PreservesClosedAt checks that saving an exit
// snapshot preserves a close recorded while the manager still holds the PTY.
func TestPersistTerminalOnExit_PreservesClosedAt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	// The manager installs the PTY before startup checks closed_at. Finish
	// startup before simulating a later close, or startup correctly removes it.
	svc.TerminalStartup.WaitForInFlight()

	// The close lands while the terminal is still in the manager, which is
	// precisely the interleave: RemoveTerminal and the DB stamp are two steps.
	_, closeErr := svc.Queries.CloseTerminal(ctx, terminalID)
	require.NoError(t, closeErr)

	require.True(t, svc.persistTerminalOnExit(terminalID, 0))

	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.True(t, row.ClosedAt.Valid, "saving the exit snapshot must preserve the closed state")
}

// TestShutdown_RefusesNewTabs pins the precondition Shutdown's own comment
// asserts but nothing used to enforce.
//
// worker.Run deliberately keeps the Hub stream live ACROSS
// Shutdown, so its broadcasts can actually leave, and the dispatcher has no
// gate of its own. An OpenTerminal arriving during the drains therefore spawned
// a PTY that installed after BOTH disconnect-notice sweeps -- an orphaned shell
// the user was never told about -- and called wg.Add(1) on the startup
// WaitGroup that WaitForInFlight was already blocked inside, which the
// sync.WaitGroup docs call out as misuse rather than merely a lost message.
func TestShutdown_RefusesNewTabs(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	svc.Shutdown()

	for _, tc := range []struct {
		method string
		req    proto.Message
	}{
		{leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{WorkingDir: t.TempDir(), Shell: "/bin/zsh"}},
		{leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			},
		}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			w := newTestWriter()
			dispatch(d, tc.method, tc.req, w)

			require.Len(t, w.errors, 1, "%s must be refused once shutdown has begun", tc.method)
			assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
			assert.Contains(t, w.errors[0].message, "shutting down")
			assert.Empty(t, w.responses, "and must not hand back a tab it is about to kill")
		})
	}

	// Nothing was registered, so the drains have nothing new to wait on.
	assert.False(t, svc.Terminals.HasTerminal("any"))
}

// StopAll must JOIN the exit handler of every agent before it returns, so the
// handler's pending-control-request delete lands while the database is open.
// This is the regression for the shutdown log lines of the shape
// "clear pending control requests: delete rows ... sql: database is closed".
func TestShutdown_ClearsPendingControlRequestsBeforeItReturns(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"EnterPlanMode","tool_use_id":"toolu-enter"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)

	// The production wiring (bootstrap.Wire) installs HandleAgentProcessExit
	// on the manager; the test service starts bare, so wire it the same way.
	svc.Agents.SetOnExit(svc.HandleAgentProcessExit)
	// The installed handler parks until Shutdown returned, with a short
	// fallback that releases it: a fix whose StopAll does not join lets
	// Shutdown return while the handler is parked, and the row survives the
	// read below; the fallback then lets the parked handler finish without
	// wedging the test.
	inner := svc.Agents.ExitHandlerForTest()
	require.NotNil(t, inner, "the service-aware exit handler must be installed")
	shutdownReturned := make(chan struct{})
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		select {
		case <-shutdownReturned:
		case <-time.After(2 * time.Second):
		}
		inner(exit)
	})
	t.Cleanup(func() { close(shutdownReturned) })

	svc.Shutdown()

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "req-1")
}

// A crash exit that lands after the input queue stopped must not log its
// refused pause as a warning: the sibling call in abandonUnownedTurn filters
// the same error, and a shutdown's own exit flood made the log read like a
// failure.
func TestHandleAgentProcessExit_StoppedQueueLogsNoWarning(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	handler := svc.HandleAgentProcessExit

	logs := testutil.CaptureDefaultLogger(t)

	svc.InputQueue.Stop()
	handler(agent.ProcessExit{AgentID: "agent-1", Stopped: false})
	svc.Output.WaitActivityRefreshes()

	assert.NotContains(t, logs.String(), "pause agent input queue after process exit failed", "a pause the stopped queue refused is not a warning")
}

func TestLogShutdownStragglers(t *testing.T) {
	previousLogger := slog.Default()
	var errors []string
	slog.SetDefault(slog.New(controlFailureLogObserver{Handler: slog.NewTextHandler(io.Discard, nil), observe: func(record slog.Record) {
		if record.Level == slog.LevelError {
			errors = append(errors, record.Message)
		}
	}}))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	logShutdownStragglers("agent", []string{"agent-9", "agent-7"})
	require.Len(t, errors, 1, "the ids must surface as one Error line")

	logShutdownStragglers("terminal", nil)
	logShutdownStragglers("agent", []string{})
	assert.Len(t, errors, 1, "an empty list must log nothing")
}

// closeClaims must close the admission latch BEFORE the drain waits, so a
// claim that a slow handler races cannot add to the WaitGroup the drain is
// already inside.
func TestShutdown_ClosesStartupClaimsBeforeItsDrain(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	// An agent startup that never finishes on its own: Shutdown's drain parks
	// on it.
	release := make(chan struct{})
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		<-release
		return nil, nil
	}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)

	shutdownDone := make(chan struct{})
	go func() {
		svc.Shutdown()
		close(shutdownDone)
	}()
	// Unblock the startup no matter how this test exits, so Shutdown can
	// return and the deferred cleanups are not left waiting on it. The Once
	// lets the body and the failure paths share one close.
	var releaseOnce sync.Once
	releaseStartup := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseStartup()

	// The claim latch must close while the drain is still parked on the
	// startup above. Every claim the poll wins before the latch is abandoned,
	// so the drain keeps a limited count.
	testutil.RequireEventually(t, func() bool {
		claim := svc.AgentStartup.begin("late", nil)
		if claim != nil {
			svc.AgentStartup.abandon(claim)
			return false
		}
		return true
	}, "the agent claim latch must close during the drain")

	releaseStartup()
	<-shutdownDone

	assert.Nil(t, svc.TerminalStartup.begin("late", nil),
		"the terminal claim latch must be closed after Shutdown returned")
}

func TestSendStartupRefused(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)

	// The latch unset: the caller's own message states the race that holds the
	// id.
	w := newTestWriter()
	svc.sendStartupRefused(w, "a startup for this agent is already in progress")
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Equal(t, "a startup for this agent is already in progress", w.errors[0].message)

	// The latch set: the shutdown is the answer, whatever raced the claim.
	svc.shuttingDown.Store(true)
	w = newTestWriter()
	svc.sendStartupRefused(w, "a startup for this agent is already in progress")
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Contains(t, w.errors[0].message, "worker is shutting down")
}

// Shutdown must hang up the PTYs: a terminal that survived it left a live
// shell running under a worker that is exiting, and its late exit persisted a
// row into a closed database.
func TestShutdown_HangsUpTerminals(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	require.False(t, svc.Terminals.IsExited(terminalID))

	svc.Shutdown()

	assert.True(t, svc.Terminals.IsExited(terminalID),
		"the shell must be ended by the time Shutdown returns")
}

func TestShutdownStopsAgentsAndTerminalsConcurrently(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	agentExited := make(chan struct{})
	agentRelease := make(chan struct{})
	release := sync.OnceFunc(func() { close(agentRelease) })
	shutdownDone := make(chan struct{})
	shutdownStarted := false
	defer func() {
		release()
		if shutdownStarted {
			<-shutdownDone
		}
	}()
	svc.Agents.SetOnExit(func(agent.ProcessExit) {
		close(agentExited)
		<-agentRelease
	})
	provider := agenttest.NewRunningAgent("shutdown-agent")
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{
		AgentID: provider.AgentID(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
	}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		return provider, nil
	})
	require.NoError(t, err)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	terminalExited := make(chan struct{})
	go func() {
		svc.Terminals.WaitForExit(terminalID)
		close(terminalExited)
	}()
	shutdownStarted = true
	go func() {
		defer close(shutdownDone)
		svc.Shutdown()
	}()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-agentExited:
	case <-ctx.Done():
		t.Fatal("the agent never entered its exit handler")
	}
	select {
	case <-terminalExited:
	case <-ctx.Done():
		t.Fatal("the agent exit handler delayed terminal teardown")
	}
	select {
	case <-shutdownDone:
		t.Error("shutdown returned before the agent exit handler finished")
	default:
	}
	release()
	select {
	case <-shutdownDone:
	case <-ctx.Done():
		t.Fatal("shutdown did not join the released agent exit handler")
	}
}

func TestShutdownRetainsOutputWrittenAfterDisconnectNotice(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	const marker = "OUTPUT_AFTER_DISCONNECT_NOTICE"
	svc.stopBackgroundLoops = func(*drain.Deadline) {
		require.True(t, svc.Terminals.AppendOutput(terminalID, []byte(marker)))
	}

	svc.Shutdown()

	row, err := svc.Queries.GetTerminal(t.Context(), terminalID)
	require.NoError(t, err)
	assert.Contains(t, string(row.Screen), marker, "shutdown must persist the screen after its reader drains")
	assert.Contains(t, string(row.Screen), "Worker disconnected - Press Enter to restart or Ctrl+D to close")
	assert.Equal(t, 1, bytes.Count(row.Screen, []byte("Press Enter to restart or Ctrl+D to close")))
}

func TestShutdownPreservesExitObservedBeforeHangUp(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const terminalID = "natural-during-shutdown"
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: terminalID, WorkingDir: workingDir, Cols: 200, Rows: 24, Screen: []byte{},
	}))
	exitEntered := make(chan struct{})
	exitRelease := make(chan struct{})
	resumeShutdown := make(chan struct{})
	shutdownPaused := make(chan struct{})
	shutdownDone := make(chan struct{})
	releaseExit := sync.OnceFunc(func() { close(exitRelease) })
	releaseShutdown := sync.OnceFunc(func() { close(resumeShutdown) })
	exitFn := svc.makeTerminalExitFn()
	require.NoError(t, svc.Terminals.StartTerminal(t.Context(), terminal.Options{
		ID: terminalID, Shell: testutil.TestShell(), WorkingDir: workingDir, Cols: 200, Rows: 24,
	}, func(terminal.Output) {}, func(id string, exitCode int) {
		close(exitEntered)
		<-exitRelease
		exitFn(id, exitCode)
	}))
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)
	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: terminalID,
		}},
	}, wWatch)
	ack := waitWatchUpdateAck(t, wWatch)
	require.Empty(t, ack.GetRejectedTerminals())
	shutdownStarted := false
	t.Cleanup(func() {
		releaseExit()
		releaseShutdown()
		if shutdownStarted {
			<-shutdownDone
		}
	})
	svc.stopBackgroundLoops = func(*drain.Deadline) {
		close(shutdownPaused)
		<-resumeShutdown
	}
	shutdownStarted = true
	go func() {
		defer close(shutdownDone)
		svc.Shutdown()
	}()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-shutdownPaused:
	case <-ctx.Done():
		t.Fatal("shutdown never reached the first disconnect snapshot")
	}
	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	require.Contains(t, string(row.Screen), "Worker disconnected - Press Enter to restart or Ctrl+D to close")
	wantCode, command := 42, "exit 42"
	if runtime.GOOS == "windows" {
		wantCode, command = 0, "exit"
	}
	sendShellLine(t, d, terminalID, []byte(command+testutil.TestShellEnter()))
	select {
	case <-exitEntered:
	case <-ctx.Done():
		t.Fatal("the shell never completed its natural exit")
	}
	require.True(t, svc.Terminals.IsExited(terminalID))
	releaseShutdown()
	require.Eventually(t, func() bool { return svc.shutdownNotifiedTerminals.Load() != nil }, 30*time.Second, 10*time.Millisecond)
	releaseExit()
	select {
	case <-shutdownDone:
	case <-ctx.Done():
		t.Fatal("shutdown did not join the released natural exit")
	}
	code, ok := svc.Terminals.ExitCode(terminalID)
	require.True(t, ok)
	assert.Equal(t, wantCode, code, "the manager must retain the natural exit code observed before hang-up")

	var sawClosed bool
	var closedCode int32
	for _, s := range wWatch.streamsSnapshot() {
		var resp leapmuxv1.WatchEventsResponse
		if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
			continue
		}
		if closed := resp.GetTerminalEvent().GetClosed(); closed != nil {
			sawClosed = true
			closedCode = closed.GetExitCode()
		}
	}
	assert.True(t, sawClosed, "natural exit observed before hang-up must publish TerminalClosed")
	assert.Equal(t, int32(wantCode), closedCode)

	row, err = svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.Contains(t, string(row.Screen), "Terminal process exited",
		"natural exit observed before hang-up must persist the exit notice to row.Screen")
}

// A hung-up terminal whose shell answers the hang-up signal with its own exit
// must keep the disconnect row the sweep stamped: the shell's trap exit code
// is the shell's answer to the shutdown, not a terminal the user watched end,
// so the screen keeps the disconnect notice and exactly one notice, and no
// TerminalClosed reaches a watcher that is watching a worker go away.
func TestShutdown_KeepsTheDisconnectRowOfAHungUpTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not deliver SIGHUP to a shell trap")
	}
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	svc.EnableSemanticEvents()
	require.NotNil(t, svc.semanticEvents.journal.Load())
	t.Cleanup(func() {
		svc.Shutdown()
		svc.FinalizeSemanticEvents(true)
	})
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	// The trap turns the hang-up into exit 7: without the stamped-set guard,
	// the exit handler would append an exited notice and publish TerminalClosed.
	const marker = "LMX_EXIT_TRAP_READY"
	emit, err := testutil.TestShellOutputCommand(marker)
	require.NoError(t, err)
	sendShellLine(t, d, terminalID, []byte("trap 'exit 7' HUP; "+emit+testutil.TestShellEnter()))
	require.Eventually(t, func() bool {
		screen, ok := svc.Terminals.SnapshotTerminal(terminalID)
		return ok && bytes.Contains(screen.Screen, []byte(marker))
	}, 30*time.Second, 10*time.Millisecond, "the shell did not install its exit trap")

	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: terminalID,
		}},
	}, wWatch)
	ack := waitWatchUpdateAck(t, wWatch)
	require.Empty(t, ack.GetRejectedTerminals(), "WatchEvents must attach cleanly before shutdown")
	tab := eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_TERMINAL, ID: terminalID}
	_, checkpoint, err := svc.semanticEvents.journal.Load().Open(t.Context(), tab, nil)
	require.NoError(t, err)

	svc.Shutdown()
	// The notified shell is still held until the channel goes away.
	revision, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{UpdateId: 2, Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: terminalID, ScreenGeometry: true}}})
	require.NoError(t, err)
	wWatch.deliverStreamRequest(revision, false)
	waitWatchUpdateAckWhere(t, wWatch, func(a *leapmuxv1.WatchUpdateAck) bool { return a.UpdateId == 2 })
	// The next ack follows the enqueue of the previous replay.
	revision, err = proto.Marshal(&leapmuxv1.WatchEventsRequest{UpdateId: 3})
	require.NoError(t, err)
	wWatch.deliverStreamRequest(revision, false)
	waitWatchUpdateAckWhere(t, wWatch, func(a *leapmuxv1.WatchUpdateAck) bool { return a.UpdateId == 3 })
	testutil.AssertEventually(t, func() bool { return terminalStatusQueues(svc) == 0 }, "drain the replay")
	assert.Empty(t, wireTerminalStatuses(wWatch))
	svc.FinalizeSemanticEvents(true)

	journal, err := eventjournal.Start(t.Context(), svc.DB, svc.WorkerID, svc.RegisteredBy(), svc.Clock)
	require.NoError(t, err)
	defer func() { assert.NoError(t, journal.Stop(t.Context(), true)) }()
	reader, _, err := journal.Open(t.Context(), tab, checkpoint.GetCursor())
	require.NoError(t, err)
	frames, _, err := reader.Read(t.Context(), checkpoint.GetAfterSequence())
	require.NoError(t, err)
	require.Len(t, frames, 1, "clean shutdown must retain the shell exit")
	closed := frames[0].GetRecord().GetFact().GetTerminalExit()
	require.NotNil(t, closed)
	assert.Nil(t, closed.ExitCode, "a shutdown hang-up does not supply a shell exit code")

	assert.Eventually(t, func() bool {
		row, err := svc.Queries.GetTerminal(ctx, terminalID)
		return err == nil &&
			bytes.Contains(row.Screen, []byte("Worker disconnected - Press Enter to restart or Ctrl+D to close")) &&
			!bytes.Contains(row.Screen, []byte("Terminal process exited"))
	}, 5*time.Second, 10*time.Millisecond,
		"the sweep's disconnect notice must stay without a natural exit notice")
	screen, _ := svc.Terminals.SnapshotTerminal(terminalID)
	assert.Equal(t, 1, bytes.Count(screen.Screen, []byte("Press Enter to restart or Ctrl+D to close")),
		"the sweep's notice must stay the only one on the screen")
	for _, s := range wWatch.streamsSnapshot() {
		var resp leapmuxv1.WatchEventsResponse
		if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
			continue
		}
		assert.Nil(t, resp.GetTerminalEvent().GetClosed(),
			"no TerminalClosed may reach a watcher during a shutdown")
	}
}

// The stamped set decides, not the fact of an exit: a terminal the sweep
// skipped keeps its ordinary exit path, with the real code and the notice.
func TestTerminalExitPersistsARowThatTheSweepSkipped(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	// An empty set: this terminal is not in it, so the exit handler takes the
	// ordinary path. A stand-down for every exit would leave this row
	// unchanged.
	svc.shutdownNotifiedTerminals.Store(&map[string]struct{}{})

	svc.makeTerminalExitFn()(terminalID, 7)

	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.Contains(t, string(row.Screen), "[Terminal process exited (7) - Press Enter to restart or Ctrl+D to close]",
		"an exit the sweep skipped must persist its real exit notice")
	screen, _ := svc.Terminals.SnapshotTerminal(terminalID)
	assert.Equal(t, 1, bytes.Count(screen.Screen, []byte("Press Enter to restart or Ctrl+D to close")),
		"an exit the sweep skipped must persist its own notice")
}

// Shutdown must retire the control IPC servers of every tab: after a
// SwitchMode the old server still answers its socket, the next spawn of that
// tab comes up with no LEAPMUX_CONTROL_*, and the delegation is never
// released.
func TestShutdown_RetiresControlIPCCleanups(t *testing.T) {
	t.Parallel()

	var agentRuns, terminalRuns atomic.Int32
	svc, _, _ := setupTestService(t)
	require.True(t, svc.agentCleanups.register("agent-1", func() { agentRuns.Add(1) }))
	require.True(t, svc.terminalCleanups.register("term-1", func() { terminalRuns.Add(1) }))

	svc.Shutdown()

	assert.Equal(t, int32(1), agentRuns.Load(), "the agent cleanup must run exactly once")
	assert.Equal(t, int32(1), terminalRuns.Load(), "the terminal cleanup must run exactly once")
}

func TestCleanupRegistry_RetireAllWithNoEntries(t *testing.T) {
	t.Parallel()

	var r cleanupRegistry
	var wait drain.Counter

	done := make(chan struct{})
	go func() {
		r.retireAll(&wait)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("retireAll with no entries must return at once")
	}
}

// A cleanup that parks must not hold the shutdown: the retire deadline
// abandons it, and the socket frees when the process exits.
func TestShutdown_DoesNotWaitPastTheRetireDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(releaseFn)
		svc, _, _ := setupTestService(t)
		svc.agentCleanups.register("agent-1", func() { <-release })

		shutdownDone := make(chan struct{})
		go func() {
			svc.Shutdown()
			close(shutdownDone)
		}()

		// The drain budget is fake time here, so Shutdown reaches its deadline
		// without spending it in real seconds.
		select {
		case <-shutdownDone:
		case <-time.After(30 * time.Second):
			t.Fatal("Shutdown did not return past the retire deadline")
		}

		releaseFn()
		synctest.Wait()
	})
}

func TestTerminalRPCsRejectDimensionOverflow(t *testing.T) {
	for _, operation := range []string{"open", "restart"} {
		for _, dims := range []struct{ cols, rows uint32 }{{65536, 24}, {80, 65536}, {math.MaxUint32, math.MaxUint32}} {
			t.Run(fmt.Sprintf("%s/%d/%d", operation, dims.cols, dims.rows), func(t *testing.T) {
				t.Parallel()
				svc, d, w := setupTestService(t)
				probe := &noIdentityRemoteIPC{failFrom: 1}
				svc.ControlIPC = probe
				workingDir := t.TempDir()
				t.Cleanup(func() {
					svc.TerminalStartup.WaitForInFlight()
					for _, terminalID := range svc.Terminals.ListTerminalIDs() {
						svc.Terminals.StopTerminal(terminalID)
						svc.Terminals.WaitForExit(terminalID)
					}
				})
				const id = "oversized-terminal"
				if operation == "restart" {
					require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
						ID: id, WorkingDir: workingDir, Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte("retained"),
					}))
				}
				before, err := svc.Queries.ListAllTerminalIDs(t.Context())
				require.NoError(t, err)
				if operation == "open" {
					dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
						WorkingDir: workingDir, Shell: testutil.TestShell(), Cols: dims.cols, Rows: dims.rows,
					}, w)
				} else {
					dispatch(d, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
						TerminalId: id, Cols: dims.cols, Rows: dims.rows,
					}, w)
				}
				svc.TerminalStartup.WaitForInFlight()
				require.Len(t, w.errors, 1, "oversized dimensions must fail on the RPC path")
				assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
				assert.Empty(t, w.responses)
				assert.Zero(t, probe.calls, "invalid dimensions must not reach control-IPC setup or native startup")
				after, err := svc.Queries.ListAllTerminalIDs(t.Context())
				require.NoError(t, err)
				assert.Equal(t, before, after, "an invalid open must not create a terminal row")
				if operation == "restart" {
					row, err := svc.Queries.GetTerminal(t.Context(), id)
					require.NoError(t, err)
					assert.Empty(t, row.StartupError, "an invalid restart must not change persisted startup state")
					assert.Equal(t, []byte("retained"), row.Screen)
				}
			})
		}
	}
}

func TestResizeTerminalRejectsInvalidDimensionsWithoutReplacingPendingResize(t *testing.T) {
	for _, dims := range []struct{ cols, rows uint32 }{{0, 24}, {80, 0}, {65536, 24}, {80, 65536}, {math.MaxUint32, math.MaxUint32}} {
		t.Run(fmt.Sprintf("%d/%d", dims.cols, dims.rows), func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			const id = "pending-dimensions"
			require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
				ID: id, WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
			}))
			h := svc.TerminalStartup.begin(id, func() {})
			require.NotNil(t, h)
			defer svc.TerminalStartup.abandon(h)
			require.True(t, svc.TerminalStartup.setPendingResize(h, 100, 30))
			dispatch(d, leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, &leapmuxv1.ResizeTerminalRequest{
				TerminalId: id, Cols: dims.cols, Rows: dims.rows,
			}, w)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
			assert.Empty(t, w.responses)
			assert.Len(t, h.resizeSignal, 1, "rejected dimensions must retain the pending wake-up")
			cols, rows, pending := svc.TerminalStartup.takePendingResize(h)
			require.True(t, pending)
			assert.Equal(t, uint16(100), cols)
			assert.Equal(t, uint16(30), rows)
		})
	}
}

func TestResizeTerminalAcceptsMaximumRepresentableDimensions(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	const id = "maximum-dimensions"
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: id, WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
	}))
	h := svc.TerminalStartup.begin(id, func() {})
	require.NotNil(t, h)
	defer svc.TerminalStartup.abandon(h)
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, &leapmuxv1.ResizeTerminalRequest{
		TerminalId: id, Cols: math.MaxUint16, Rows: math.MaxUint16,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	cols, rows, pending := svc.TerminalStartup.takePendingResize(h)
	require.True(t, pending)
	assert.Equal(t, uint16(math.MaxUint16), cols)
	assert.Equal(t, uint16(math.MaxUint16), rows)
}

func TestRestartTerminalRefusesUntilPriorExitHandlerFinishes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, d, _ := setupTestService(t)
		const id = "restart-exit-owner"
		workingDir := t.TempDir()
		require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
			ID: id, WorkingDir: workingDir, Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
		}))
		entered, released := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(released) })
		exitFn := svc.makeTerminalExitFn()
		require.NoError(t, svc.Terminals.StartTerminal(t.Context(), terminal.Options{
			ID: id, WorkingDir: workingDir, Shell: testutil.TestShell(), Cols: 80, Rows: 24,
		}, func(terminal.Output) {}, func(terminalID string, code int) {
			close(entered)
			<-released
			exitFn(terminalID, code)
		}))
		defer func() {
			release()
			svc.Terminals.StopTerminal(id)
			svc.Terminals.WaitForExit(id)
			svc.TerminalStartup.WaitForInFlight()
			svc.Shutdown()
		}()
		require.NoError(t, svc.Terminals.SendInput(id, terminput.Input{Data: []byte("exit" + testutil.TestShellEnter())}))
		<-entered
		require.True(t, svc.Terminals.WaitForReadDrained(id))
		probe := &noIdentityRemoteIPC{failFrom: 1}
		svc.ControlIPC = probe
		before, err := svc.Queries.GetTerminal(t.Context(), id)
		require.NoError(t, err)
		rejected := newTestWriter()
		dispatchRestart(d, id, rejected)
		synctest.Wait()
		require.Len(t, rejected.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), rejected.errors[0].code)
		assert.Contains(t, rejected.errors[0].message, "exit cleanup")
		assert.Empty(t, rejected.responses)
		assert.Zero(t, probe.calls, "refusal must precede IPC setup")
		_, _, _, registered := svc.TerminalStartup.status(id)
		assert.False(t, registered, "the unlaunched claim must be abandoned")
		after, err := svc.Queries.GetTerminal(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, before.StartupError, after.StartupError)
		assert.Equal(t, before.Screen, after.Screen)
		svc.TerminalStartup.WaitForInFlight()
		release()
		svc.Terminals.WaitForExit(id)
		accepted := newTestWriter()
		dispatchRestart(d, id, accepted)
		svc.TerminalStartup.WaitForInFlight()
		require.Empty(t, accepted.errors)
		require.Len(t, accepted.responses, 1)
		assert.Equal(t, 1, probe.calls, "restart must proceed once the prior callback has finished")
	})
}

func TestSuccessfulTerminalExitHelperJoinsItsCallback(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, dispatcher, _ := setupTestService(t)
		const id = "helper-exit-callback"
		dir := t.TempDir()
		require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{ID: id, WorkingDir: dir, Cols: 80, Rows: 24, Screen: []byte{}}))
		entered, release := make(chan struct{}), make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		require.NoError(t, svc.Terminals.StartTerminal(context.Background(), terminal.Options{ID: id, Shell: testutil.TestShell(), WorkingDir: dir, Cols: 80, Rows: 24}, func(terminal.Output) {}, func(string, int) { close(entered); <-release }))
		testutil.RegisterTerminalCleanup(t, svc.Terminals, id)
		sendShellLine(t, dispatcher, id, []byte("exit 0"+testutil.TestShellEnter()))
		<-entered
		require.True(t, svc.Terminals.WaitForReadDrained(id))
		done := make(chan struct{})
		go func() { defer close(done); waitForTerminalExit(t, svc.Terminals, id) }()
		defer func() { finish(); <-done; svc.Terminals.WaitForExit(id) }()
		synctest.Wait()
		select {
		case <-done:
			t.Error("the successful-exit helper returned before exit cleanup completed")
		default:
		}
		finish()
		<-done
	})
}

func waitForTerminalExit(t *testing.T, manager *terminal.Manager, id string) {
	t.Helper()
	if assert.Eventually(t, func() bool { return manager.IsExited(id) }, 30*time.Second, 10*time.Millisecond, "terminal process must exit before joining its handler") {
		manager.WaitForExit(id)
	}
}
