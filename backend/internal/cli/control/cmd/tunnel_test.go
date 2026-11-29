package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/tunnel"
)

type scriptedListener struct {
	accept    func() (net.Conn, error)
	closed    atomic.Bool
	closeOnce sync.Once
	closedCh  chan struct{}
}

func (l *scriptedListener) Accept() (net.Conn, error) { return l.accept() }
func (l *scriptedListener) Close() error {
	l.closed.Store(true)
	if l.closedCh != nil {
		l.closeOnce.Do(func() { close(l.closedCh) })
	}
	return nil
}
func (l *scriptedListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345}
}

func TestServeTunnelForward_AcceptErrorCancelsActiveConnections(t *testing.T) {
	localClient, localServer := net.Pipe()
	remoteClient, remoteServer := net.Pipe()
	t.Cleanup(func() {
		_ = localClient.Close()
		_ = localServer.Close()
		_ = remoteClient.Close()
		_ = remoteServer.Close()
	})

	acceptErr := errors.New("listener accept failed")
	allowFailAccept := make(chan struct{})
	var acceptCalls atomic.Int32
	ln := &scriptedListener{
		accept: func() (net.Conn, error) {
			if acceptCalls.Add(1) == 1 {
				return localServer, nil
			}
			<-allowFailAccept
			return nil, acceptErr
		},
	}

	done := make(chan error, 1)
	go func() {
		done <- serveTunnelForward(t.Context(), ln, "127.0.0.1:9000", func(context.Context) (io.ReadWriteCloser, error) {
			return remoteClient, nil
		}, nil)
	}()

	// Prove the active connection is running inside pipeBidirectional before
	// forcing Accept to fail.
	_, err := localClient.Write([]byte("ping"))
	require.NoError(t, err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(remoteServer, buf)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(buf))

	close(allowFailAccept)

	select {
	case err := <-done:
		require.ErrorIs(t, err, acceptErr)
	case <-time.After(10 * time.Second):
		t.Fatal("serveTunnelForward deadlocked after Accept returned an error while a connection was active")
	}

	// Active connection ends must be closed by cancel().
	_, err = localClient.Read(make([]byte, 1))
	assert.Error(t, err)
	_, err = remoteServer.Read(make([]byte, 1))
	assert.Error(t, err)
}

func TestServeTunnelForward_ConcurrentDialFailuresSynchronizeNotice(t *testing.T) {
	const numConns = 16

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var acceptCalls atomic.Int32
	closedCh := make(chan struct{})
	ln := &scriptedListener{
		closedCh: closedCh,
		accept: func() (net.Conn, error) {
			if acceptCalls.Add(1) <= numConns {
				c1, c2 := net.Pipe()
				t.Cleanup(func() { _ = c1.Close() })
				return c2, nil
			}
			<-closedCh
			return nil, net.ErrClosed
		},
	}

	var dialing atomic.Int32
	allDialing := make(chan struct{})
	var closeAllDialing sync.Once
	dial := func(dialCtx context.Context) (io.ReadWriteCloser, error) {
		if dialing.Add(1) == numConns {
			closeAllDialing.Do(func() { close(allDialing) })
		}
		select {
		case <-allDialing:
		case <-dialCtx.Done():
			return nil, dialCtx.Err()
		}
		return nil, errors.New("connection refused")
	}

	// Keep both printer.Err and noticed unsynchronized on purpose so -race
	// fails immediately if serveTunnelForward calls notice concurrently.
	var errBuf bytes.Buffer
	printer := &cli.Printer{Out: io.Discard, Err: &errBuf, Format: cli.FormatText}
	noticed := 0
	allNoticed := make(chan struct{})
	notice := func(format string, args ...any) {
		_ = printer.Notice(format, args...)
		noticed++
		if noticed == numConns {
			close(allNoticed)
		}
	}

	done := make(chan error, 1)
	go func() {
		done <- serveTunnelForward(ctx, ln, "127.0.0.1:9000", dial, notice)
	}()

	select {
	case <-allNoticed:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for dial failure notices")
	}

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for serveTunnelForward to stop")
	}

	assert.Equal(t, numConns, noticed)
	assert.Equal(t, numConns, strings.Count(errBuf.String(), "tunnel dial 127.0.0.1:9000 failed: connection refused"))
}

func TestOpenTunnelChannel_PreflightAndErrorClassification(t *testing.T) {
	t.Run("unknown worker fails preflight with not_found before opening channel", func(t *testing.T) {
		disp := &systemInfoDispatcher{info: sampleWorkerSystemInfo()}
		harness := startHubChannelHarness(t, &recordingHub{workers: workerRows(fullTestID("worker-A"))}, disp)

		ghost := fullTestID("worker-ghost")
		f := runControl(t, "tunnel", "connect", "127.0.0.1:22", "--worker", ghost, "--hub", harness.url).
			requireFailure(t, cli.CodeNotFound)
		assert.Equal(t, "no such worker: "+ghost, f.Message)
		assert.Equal(t, 0, harness.channelOpens(), "preflight refusal must not open a channel")
	})

	t.Run("offline worker classifies channel open failure as worker_offline", func(t *testing.T) {
		workerID := fullTestID("worker-off")
		disp := &systemInfoDispatcher{info: sampleWorkerSystemInfo()}
		harness := startHubChannelHarness(t, &recordingHub{
			workers:           workerRows(workerID),
			refuseChannelOpen: connect.NewError(connect.CodeUnavailable, "worker is offline"),
		}, disp)

		f := runControl(t, "tunnel", "forward", "0:127.0.0.1:22", "--worker", workerID, "--hub", harness.url).
			requireFailure(t, cli.CodeWorkerOffline)
		assert.Contains(t, f.Message, "worker is offline")
	})

	t.Run("unimplemented channel service returns version_mismatch with CLI and Hub build hints", func(t *testing.T) {
		workerID := fullTestID("worker-old")
		disp := &systemInfoDispatcher{info: sampleWorkerSystemInfo()}
		harness := startHubChannelHarness(t, &recordingHub{
			workers:           workerRows(workerID),
			refuseChannelOpen: connect.NewError(connect.CodeUnimplemented, "channel service missing"),
		}, disp)

		f := runControl(t, "tunnel", "connect", "127.0.0.1:22", "--worker", workerID, "--hub", harness.url).
			requireFailure(t, cli.CodeVersionMismatch)
		joinedHints := strings.Join(f.Hints, "\n")
		assert.Contains(t, joinedHints, "CLI build ")
		assert.Contains(t, joinedHints, "Hub build ")
	})

	// The docs tell a user inside a tab to pass --hub. Each command reaches the
	// Hub's channel service, which refuses the open, so the failure proves that
	// the command left the tab's socket.
	for _, args := range [][]string{
		{"tunnel", "connect", "127.0.0.1:22"},
		{"tunnel", "forward", "0:127.0.0.1:22"},
	} {
		t.Run("explicit --hub inside a tab reaches the Hub for "+args[1], func(t *testing.T) {
			workerID := fullTestID("worker-off")
			disp := &systemInfoDispatcher{info: sampleWorkerSystemInfo()}
			harness := startHubChannelHarness(t, &recordingHub{
				workers:           workerRows(workerID),
				refuseChannelOpen: connect.NewError(connect.CodeUnavailable, "worker is offline"),
			}, disp)
			// The harness clears the variables of a tab. Set them again, so
			// that the command runs as it does inside a tab.
			t.Setenv(controlenv.SocketVariable, workerIPCSock)
			t.Setenv(controlenv.TokenVariable, "tab-secret")

			f := runControl(t, append(args, "--worker", workerID, "--hub", harness.url)...).
				requireFailure(t, cli.CodeWorkerOffline)
			assert.Contains(t, f.Message, "worker is offline")
		})
	}
}

// tabTunnelWorkerID is the Worker of the tab socket that startSpawnIPC starts,
// and tabTunnelUser is its user.
const tabTunnelWorkerID = "worker-A"

var tabTunnelUser = userid.MustNew("u-spawn")

// tabTunnels is a tab socket whose Router dials through test doubles: a tunnel
// to the tab's own Worker goes to local, and a tunnel to another Worker goes
// to sibling.
type tabTunnels struct {
	ipc     spawnedIPC
	local   *controlipctest.LocalTunnels
	sibling *controlipctest.SiblingTunnels
	// lists receives the session list of each TabTunnelsChanged event.
	lists <-chan []*leapmuxv1.TabTunnelInfo
}

// startTabTunnels starts the tab socket. hub answers the preflight that the
// CLI runs for a sibling Worker, so it lists each Worker that the test targets.
func startTabTunnels(t *testing.T, hub *recordingHub, configure ...func(*controlipc.Router)) *tabTunnels {
	t.Helper()
	h := &tabTunnels{local: &controlipctest.LocalTunnels{}, sibling: controlipctest.NewSiblingTunnels()}
	h.ipc = startSpawnIPC(t, hub, nil, append([]func(*controlipc.Router){func(r *controlipc.Router) {
		r.LocalTunnels = h.local
		r.SiblingTunnels = h.sibling
	}}, configure...)...)
	h.lists = subscribeTabTunnelLists(t, h.ipc.Events)
	return h
}

// useOwnWorker makes the command run on the tab's own Worker with no --worker
// flag, as it does inside a tab. startSpawnIPC clears the variable.
func useOwnWorker(t *testing.T) {
	t.Helper()
	t.Setenv(controlenv.WorkerIDVariable, tabTunnelWorkerID)
}

// subscribeTabTunnelLists returns a channel that receives the session list of
// each TabTunnelsChanged event of tabTunnelUser. It returns after the bus
// holds the subscriber.
func subscribeTabTunnelLists(t *testing.T, bus *service.PrivateEventsBus) <-chan []*leapmuxv1.TabTunnelInfo {
	t.Helper()
	lists := make(chan []*leapmuxv1.TabTunnelInfo, 256)
	registered := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = bus.SnapshotAndSubscribe(ctx, tabTunnelUser,
			func(userid.UserID) []*leapmuxv1.WorkerPrivateEvent {
				close(registered)
				return nil
			},
			func(evt *leapmuxv1.WorkerPrivateEvent) error {
				if changed := evt.GetTabTunnelsChanged(); changed != nil {
					lists <- changed.GetSessions()
				}
				return nil
			})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	awaitTunnelTest(t, registered, "the bus subscriber")
	return lists
}

// awaitTunnelTest waits for ch, and fails the test with what at the deadline.
func awaitTunnelTest[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-testutil.DeadlineContext(t).Done():
		require.FailNow(t, "timed out waiting for "+what)
		panic("unreachable")
	}
}

// awaitSession waits for the event that states one open session, and returns
// its id.
func (h *tabTunnels) awaitSession(t *testing.T) string {
	t.Helper()
	for {
		if list := awaitTunnelTest(t, h.lists, "the list with the session"); len(list) == 1 {
			return list[0].GetSessionId()
		}
	}
}

// awaitNoSession waits for the event that states no open session.
func (h *tabTunnels) awaitNoSession(t *testing.T) {
	t.Helper()
	for len(awaitTunnelTest(t, h.lists, "the empty session list")) > 0 {
	}
}

// watchedBuffer is a buffer for the output of a command that still runs. A
// test waits on it for a text that the command printed.
type watchedBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	changed chan struct{}
}

func newWatchedBuffer() *watchedBuffer {
	return &watchedBuffer{changed: make(chan struct{})}
}

func (b *watchedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, err := b.buf.Write(p)
	close(b.changed)
	b.changed = make(chan struct{})
	return n, err
}

func (b *watchedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// awaitMatch waits until the buffer holds a match of pattern, and returns its
// first group.
func (b *watchedBuffer) awaitMatch(t *testing.T, pattern *regexp.Regexp) string {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	for {
		b.mu.Lock()
		text, changed := b.buf.String(), b.changed
		b.mu.Unlock()
		if match := pattern.FindStringSubmatch(text); match != nil {
			return match[1]
		}
		select {
		case <-changed:
		case <-ctx.Done():
			require.FailNow(t, "the command never printed "+pattern.String(), "stderr so far: %s", text)
		}
	}
}

// runningControl is a `leapmux` command that runs on its own goroutine, for a
// test that acts while the command runs.
type runningControl struct {
	// cancel ends the command as Ctrl-C does.
	cancel context.CancelFunc
	stderr *watchedBuffer
	done   chan cliOutcome
}

// startControl runs `leapmux <args...> --json` with stdin as its input. The
// run ends before the test does.
func startControl(t *testing.T, stdin io.Reader, args ...string) *runningControl {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &runningControl{cancel: cancel, stderr: newWatchedBuffer(), done: make(chan cliOutcome, 1)}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		var out bytes.Buffer
		code := cli.Execute(ctx, leapmuxRoot(NewCommand()), append(args, "--json"), stdin, &out, r.stderr)
		r.done <- cliOutcome{Stdout: out.String(), Stderr: r.stderr.String(), Code: code}
	}()
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	return r
}

// wait returns the outcome of the command when it ended.
func (r *runningControl) wait(t *testing.T) cliOutcome {
	t.Helper()
	return awaitTunnelTest(t, r.done, "the command to end")
}

// forwardingAddress matches the notice of `tunnel forward` and captures the
// address that it listens on.
var forwardingAddress = regexp.MustCompile(`Forwarding (\S+) -> `)

// openStdin returns a standard input that stays open until the test ends.
func openStdin(t *testing.T) io.Reader {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	return reader
}

// endlessStdin gives 32 KiB on every read and never ends.
type endlessStdin struct{}

func (endlessStdin) Read(p []byte) (int, error) {
	n := min(len(p), 32<<10)
	clear(p[:n])
	return n, nil
}

func echoHostPort(t *testing.T) (addr, host string, port uint32) {
	t.Helper()
	addr = testutil.StartEchoServer(t)
	host, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	parsed, err := strconv.ParseUint(portText, 10, 16)
	require.NoError(t, err)
	return addr, host, uint32(parsed)
}

// echoOnTarget makes a pipe target answer each byte, and close its write side
// when the client closed its own.
func echoOnTarget(target *controlipctest.PipeTarget) {
	go func() {
		_, _ = io.Copy(target, target)
		_ = target.CloseWrite()
	}()
}

func TestTunnelConnect_InsideATab(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)
	addr, host, port := echoHostPort(t)

	out := runControlIn(t, "hello\n", "tunnel", "connect", addr, "--json")

	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, "hello\n", out.Stdout, "stdout holds the bytes of the target and nothing else")
	dials := h.local.Dials()
	require.Len(t, dials, 1)
	assert.Equal(t, host, dials[0].Addr)
	assert.Equal(t, port, dials[0].Port)
	assert.Empty(t, h.sibling.Opens(), "a tunnel to the tab's own Worker opens no channel")
	h.awaitNoSession(t)
}

func TestTunnelConnect_InsideATabCarriesALargeStream(t *testing.T) {
	startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)
	addr, _, _ := echoHostPort(t)
	payload := make([]byte, 1<<20)
	_, err := rand.Read(payload)
	require.NoError(t, err)

	out := runControlIn(t, string(payload), "tunnel", "connect", addr, "--json")

	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, sha256.Sum256(payload), sha256.Sum256([]byte(out.Stdout)),
		"the echo of 1 MiB must return every byte in order")
}

func TestTunnelConnect_InsideATabToASibling(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})

	run := startControl(t, strings.NewReader("hello\n"), "tunnel", "connect", "10.0.0.5:5432", "--worker", siblingID)
	echoOnTarget(h.sibling.NextSession(t).NextTarget(t))
	out := run.wait(t)

	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, "hello\n", out.Stdout)
	assert.Equal(t, []controlipctest.SiblingOpen{
		{WorkerID: siblingID, UserID: tabTunnelUser.String(), Addr: "10.0.0.5", Port: 5432},
	}, h.sibling.Opens(), "the target of the command reaches the Worker")
	assert.Empty(t, h.local.Dials())
}

// refusingHub fails every call and records its procedure.
type refusingHub struct {
	mu    sync.Mutex
	calls []string
}

func (h *refusingHub) CallInner(_ context.Context, _ userid.UserID, procedure string, _ []byte) ([]byte, error) {
	h.mu.Lock()
	h.calls = append(h.calls, procedure)
	h.mu.Unlock()
	return nil, connect.NewError(connect.CodeUnavailable, "the hub is unreachable")
}

func (h *refusingHub) called() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

// A tunnel to the tab's own Worker must work while the Hub is unreachable: the
// Worker that answers on the socket is the Worker that dials.
func TestTunnelConnect_InsideATabNeedsNoHubForItsOwnWorker(t *testing.T) {
	hub := &refusingHub{}
	startTabTunnels(t, &recordingHub{}, func(r *controlipc.Router) { r.Hub = hub })
	useOwnWorker(t)
	addr, _, _ := echoHostPort(t)

	out := runControlIn(t, "hello\n", "tunnel", "connect", addr, "--json")

	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, "hello\n", out.Stdout)
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure,
		"the preflight asks the Hub, so the command must skip it for the tab's own Worker")
}

func TestTunnelForward_InsideATab(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)
	addr, host, port := echoHostPort(t)

	run := startControl(t, strings.NewReader(""), "tunnel", "forward", "0:"+addr)
	listenAddr := run.stderr.awaitMatch(t, forwardingAddress)

	conn, err := net.Dial("tcp", listenAddr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)
	got := make([]byte, 4)
	_, err = io.ReadFull(conn, got)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(got))
	dials := h.local.Dials()
	require.Len(t, dials, 1)
	assert.Equal(t, host, dials[0].Addr)
	assert.Equal(t, port, dials[0].Port)

	run.cancel()
	out := run.wait(t)
	assert.Equal(t, cli.ExitOK, out.Code, "a cancelled forward ends with no error; stderr: %s", out.Stderr)
	h.awaitNoSession(t)
}

// The command must refuse the bind address before it opens a session. The
// target is a sibling Worker, because only that double records an open: a
// session to the tab's own Worker calls no double until its first dial, so a
// refusal that came after the open would leave no trace there.
func TestTunnelForward_InsideATabRefusesANonLoopbackBind(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})

	for _, bind := range []string{"0.0.0.0", "192.168.1.5", "localhost"} {
		f := runControl(t, "tunnel", "forward", bind+":0:127.0.0.1:22", "--worker", siblingID).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "loopback address only", "bind %s", bind)
		assert.Contains(t, strings.Join(f.Hints, "\n"), "127.0.0.1", "bind %s", bind)
	}

	assert.Empty(t, h.sibling.Opens(), "a refused bind address must open no session")
	assert.Empty(t, h.local.Dials())
	assert.Empty(t, h.ipc.TabTunnels.Sessions(tabTunnelUser))
}

// The rule holds for the tab's own Worker too, which is the target of a
// command with no --worker flag. No double records the open of a session to
// that Worker, so this test checks the refusal alone.
func TestTunnelForward_InsideATabRefusesANonLoopbackBindToItsOwnWorker(t *testing.T) {
	startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)

	f := runControl(t, "tunnel", "forward", "0.0.0.0:0:127.0.0.1:22").requireFailure(t, cli.CodeUsage)

	assert.Contains(t, f.Message, "loopback address only")
	assert.Contains(t, strings.Join(f.Hints, "\n"), "127.0.0.1")
}

func TestRequireTabBindAddr(t *testing.T) {
	insideTab := &control.WorkerIPCClient{}
	for _, loopback := range []string{"127.0.0.1", "127.0.0.2", "::1"} {
		assert.NoError(t, requireTabBindAddr(insideTab, loopback), loopback)
	}

	err := requireTabBindAddr(insideTab, "0.0.0.0")
	require.Error(t, err)
	failure := cli.FromError(err)
	assert.Equal(t, cli.CodeUsage, failure.Code)
	assert.Contains(t, failure.Message, "loopback address only")

	assert.NoError(t, requireTabBindAddr(&control.HubClient{}, "0.0.0.0"),
		"outside a tab the command keeps every bind address")
}

func TestTunnelForward_InsideATabDefaultBindPasses(t *testing.T) {
	insideTab := &control.WorkerIPCClient{}
	for _, raw := range []string{"0:127.0.0.1:5432", "[::1]:0:127.0.0.1:5432"} {
		spec, err := parseTunnelForwardSpec(raw)
		require.NoError(t, err, raw)
		assert.NoError(t, requireTabBindAddr(insideTab, spec.BindAddr), "the bind address %q of %q", spec.BindAddr, raw)
	}
}

// The Hub refuses the channel open, so worker_offline proves that the command
// passed the bind rule and reached the Hub.
func TestTunnelForward_HubPathKeepsEveryBindAddress(t *testing.T) {
	workerID := fullTestID("worker-off")
	harness := startHubChannelHarness(t, &recordingHub{
		workers:           workerRows(workerID),
		refuseChannelOpen: connect.NewError(connect.CodeUnavailable, "worker is offline"),
	}, &systemInfoDispatcher{info: sampleWorkerSystemInfo()})

	runControl(t, "tunnel", "forward", "0.0.0.0:0:127.0.0.1:22", "--worker", workerID, "--hub", harness.url).
		requireFailure(t, cli.CodeWorkerOffline)
}

func TestTunnel_InsideATabReportsAnOfflineSibling(t *testing.T) {
	siblingID := fullTestID("worker-B")
	for _, args := range [][]string{
		{"tunnel", "connect", "10.0.0.5:5432"},
		{"tunnel", "forward", "0:10.0.0.5:5432"},
	} {
		t.Run(args[1], func(t *testing.T) {
			h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})
			h.sibling.OpenErr = connect.NewError(connect.CodeUnavailable, "worker is offline")

			f := runControl(t, append(args, "--worker", siblingID)...).requireFailure(t, cli.CodeWorkerOffline)
			assert.Contains(t, f.Message, "worker is offline")
		})
	}
}

func TestTunnelForward_InsideATabStopsWhenTheTargetIsLost(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})
	run := startControl(t, strings.NewReader(""), "tunnel", "forward", "0:10.0.0.5:5432", "--worker", siblingID)
	run.stderr.awaitMatch(t, forwardingAddress)

	h.sibling.NextSession(t).Lose()

	f := run.wait(t).requireFailure(t, cli.CodeWorkerOffline)
	assert.Contains(t, f.Message, "the tunnel session to worker")
}

func TestTunnelForward_InsideATabStopsWhenTheUserStopsIt(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)
	run := startControl(t, strings.NewReader(""), "tunnel", "forward", "0:127.0.0.1:22")
	run.stderr.awaitMatch(t, forwardingAddress)

	require.True(t, h.ipc.TabTunnels.Stop(tabTunnelUser, h.awaitSession(t)))

	f := run.wait(t).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "stopped from the LeapMux UI")
}

func TestTunnelConnect_InsideATabStopsWhenTheUserStopsIt(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})
	run := startControl(t, openStdin(t), "tunnel", "connect", "10.0.0.5:5432", "--worker", siblingID)
	// The connection is open when its target exists, so the command waits on
	// its standard input and on the target.
	h.sibling.NextSession(t).NextTarget(t)

	require.True(t, h.ipc.TabTunnels.Stop(tabTunnelUser, h.awaitSession(t)))

	f := run.wait(t).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "stopped from the LeapMux UI")
}

// A stop during an upload ends the write side first, with an error that
// matches io.EOF. The command must report the reason that its read side gets,
// and never treat the end of the write side as a clean end.
func TestTunnelConnect_InsideATabStopsWhenTheUserStopsItDuringAnUpload(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})
	run := startControl(t, endlessStdin{}, "tunnel", "connect", "10.0.0.5:5432", "--worker", siblingID)
	target := h.sibling.NextSession(t).NextTarget(t)
	_, err := io.ReadFull(target, make([]byte, 1<<10))
	require.NoError(t, err, "the upload must reach the target")
	go func() { _, _ = io.Copy(io.Discard, target) }()

	require.True(t, h.ipc.TabTunnels.Stop(tabTunnelUser, h.awaitSession(t)))

	f := run.wait(t).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "stopped from the LeapMux UI")
}

func TestTunnelConnect_InsideATabStopsWhenTheTargetIsLost(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})
	run := startControl(t, openStdin(t), "tunnel", "connect", "10.0.0.5:5432", "--worker", siblingID)
	session := h.sibling.NextSession(t)
	session.NextTarget(t)

	session.Lose()

	f := run.wait(t).requireFailure(t, cli.CodeWorkerOffline)
	assert.Contains(t, f.Message, "the tunnel session to worker")
}

func TestTunnelForward_InsideATabReportsAClosedSocket(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)
	run := startControl(t, strings.NewReader(""), "tunnel", "forward", "0:127.0.0.1:22")
	run.stderr.awaitMatch(t, forwardingAddress)

	require.NoError(t, h.ipc.Server.Close())

	f := run.wait(t).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "the control socket of this tab closed")
}

func TestTunnelConnect_InsideATabReportsAClosedSocket(t *testing.T) {
	siblingID := fullTestID("worker-B")
	h := startTabTunnels(t, &recordingHub{workers: workerRows(siblingID)})
	run := startControl(t, openStdin(t), "tunnel", "connect", "10.0.0.5:5432", "--worker", siblingID)
	h.sibling.NextSession(t).NextTarget(t)

	require.NoError(t, h.ipc.Server.Close())

	f := run.wait(t).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "the control socket of this tab closed")
}

func TestTunnelConnect_InsideATabKeepsTheWorkersRefusal(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	useOwnWorker(t)
	h.local.Err = &channelwire.RPCError{Code: int32(codes.Internal), Message: "dial 127.0.0.1:9: connection refused"}

	f := runControl(t, "tunnel", "connect", "127.0.0.1:9").Failure(t)

	assert.Contains(t, f.Message, "dial 127.0.0.1:9: connection refused",
		"the refusal of the Worker that dialed reaches the user with its message")
	assert.NotEqual(t, cli.CodeWorkerOffline, f.Code, "a refused target is not an offline Worker")
	assert.NotContains(t, f.Message, "the control socket of this tab closed")
}

func TestTunnelForward_HubPathStopsWhenTheChannelCloses(t *testing.T) {
	workerID := fullTestID("worker-A")
	harness := startHubChannelHarness(t, &recordingHub{workers: workerRows(workerID)},
		&systemInfoDispatcher{info: sampleWorkerSystemInfo()})
	run := startControl(t, strings.NewReader(""), "tunnel", "forward", "0:127.0.0.1:22", "--worker", workerID, "--hub", harness.url)
	run.stderr.awaitMatch(t, forwardingAddress)

	harness.closeChannelSockets()

	f := run.wait(t).requireFailure(t, cli.CodeWorkerOffline)
	assert.Contains(t, f.Message, "the tunnel session to worker")
}

// openHarnessChannel opens an E2EE channel through a hubChannelHarness.
func openHarnessChannel(t *testing.T, harness *hubChannelHarness, workerID string) *tunnel.Channel {
	t.Helper()
	client, err := control.NewClientForHub(harness.url)
	require.NoError(t, err)
	ctx := testutil.DeadlineContext(t)
	ch, err := client.OpenE2EEChannel(ctx, context.Background(), workerID)
	require.NoError(t, err)
	t.Cleanup(ch.Close)
	return ch
}

func TestHubTunnelSession_RunsItsKeepFreshFunction(t *testing.T) {
	workerID := fullTestID("worker-A")
	harness := startHubChannelHarness(t, &recordingHub{workers: workerRows(workerID)},
		&systemInfoDispatcher{info: sampleWorkerSystemInfo()})
	ch := openHarnessChannel(t, harness, workerID)

	var calls atomic.Int32
	started, ended := make(chan struct{}), make(chan struct{})
	session := newHubTunnelSession(ch, workerID, "127.0.0.1", 22, func(ctx context.Context) error {
		calls.Add(1)
		close(started)
		<-ctx.Done()
		close(ended)
		return nil
	})
	awaitTunnelTest(t, started, "the keep-fresh function")
	select {
	case <-session.Done():
		require.FailNow(t, "the session ended while its channel is open")
	default:
	}

	session.Close()

	awaitTunnelTest(t, ended, "the end of the keep-fresh context")
	awaitTunnelTest(t, session.Done(), "the session to end")
	assert.Equal(t, int32(1), calls.Load())
	assert.True(t, ch.Closed(), "Close closes the channel")
}

// After a rotation that could not be saved, the credential file holds a
// refresh secret that the Hub rotated away. The session must end with that
// error, and never keep a tunnel open on a credential that the next refresh
// revokes.
func TestHubTunnelSession_EndsWithTheCredentialError(t *testing.T) {
	workerID := fullTestID("worker-A")
	harness := startHubChannelHarness(t, &recordingHub{workers: workerRows(workerID)},
		&systemInfoDispatcher{info: sampleWorkerSystemInfo()})
	ch := openHarnessChannel(t, harness, workerID)

	session := newHubTunnelSession(ch, workerID, "127.0.0.1", 22, func(context.Context) error {
		return control.ErrCredentialsNotSaved
	})
	t.Cleanup(session.Close)

	awaitTunnelTest(t, session.Done(), "the session to end")
	assert.True(t, ch.Closed())
	assert.ErrorIs(t, session.EndError(), control.ErrCredentialsNotSaved)
}

func TestHubTunnelSession_EndsWithTheLostTarget(t *testing.T) {
	workerID := fullTestID("worker-A")
	harness := startHubChannelHarness(t, &recordingHub{workers: workerRows(workerID)},
		&systemInfoDispatcher{info: sampleWorkerSystemInfo()})
	ch := openHarnessChannel(t, harness, workerID)

	session := newHubTunnelSession(ch, workerID, "127.0.0.1", 22, func(ctx context.Context) error {
		<-ctx.Done()
		return nil
	})
	t.Cleanup(session.Close)

	harness.closeChannelSockets()

	awaitTunnelTest(t, session.Done(), "the session to end")
	failure := cli.FromError(session.EndError())
	assert.Equal(t, cli.CodeWorkerOffline, failure.Code)
	assert.Contains(t, failure.Message, "the tunnel session to worker "+cli.ShortID(workerID)+" closed")
}

func TestTunnelSessionEndError(t *testing.T) {
	for _, tc := range []struct {
		end     tunnelSessionEnd
		code    cli.Code
		message string
	}{
		{tunnelEndTargetLost, cli.CodeWorkerOffline, "the tunnel session to worker " + cli.ShortID("worker-0123456789") + " closed"},
		{tunnelEndStopped, cli.CodeUnavailable, "the tunnel session was stopped from the LeapMux UI"},
		{tunnelEndSocketClosed, cli.CodeUnavailable, "the control socket of this tab closed"},
	} {
		failure := cli.FromError(tunnelSessionEndError(tc.end, "worker-0123456789"))
		assert.Equal(t, tc.code, failure.Code, tc.message)
		assert.Equal(t, tc.message, failure.Message)
	}
}
