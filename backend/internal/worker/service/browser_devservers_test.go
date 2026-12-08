package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"
	gopsnet "github.com/shirou/gopsutil/v4/net"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/procutil"
)

// devServerPIDBase keeps the made-up PIDs of these tests above every PID that
// an OS gives out, so the PID of a real shell never equals one of them.
const devServerPIDBase = 50_000_000

func fakePID(n int) int { return devServerPIDBase + n }

// fakeMachine is the machine that a dev-server lookup reads in these tests: a
// socket list and a process table that the test sets.
type fakeMachine struct {
	mu          sync.Mutex
	connections []gopsnet.ConnectionStat
	records     []procutil.ProcessRecord
	err         error
	lookups     int
	// hold, when not nil, makes a lookup wait until it closes or until the
	// lookup's context ends.
	hold chan struct{}
	// ignoreCancel makes a held lookup wait for hold alone, as a lookup that
	// does not watch its context does.
	ignoreCancel bool
}

func (m *fakeMachine) sources(workerPID int) devServerSources {
	return devServerSources{
		connections: func(ctx context.Context) ([]gopsnet.ConnectionStat, error) {
			m.mu.Lock()
			m.lookups++
			hold, ignoreCancel := m.hold, m.ignoreCancel
			m.mu.Unlock()
			if hold != nil && ignoreCancel {
				<-hold
			} else if hold != nil {
				select {
				case <-hold:
				case <-ctx.Done():
					return nil, context.Cause(ctx)
				}
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			return slices.Clone(m.connections), m.err
		},
		processes: func(context.Context) (*procutil.ProcessTable, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			return procutil.NewProcessTable(m.records), nil
		},
		workerPID: workerPID,
	}
}

func (m *fakeMachine) set(change func(m *fakeMachine)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

func (m *fakeMachine) lookupCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lookups
}

// listening is a socket of pid that listens on ip:port, as gopsutil reports it.
func listening(pid int, ip string, port uint32) gopsnet.ConnectionStat {
	family := uint32(syscall.AF_INET)
	if strings.Contains(ip, ":") {
		family = syscall.AF_INET6
	}
	return gopsnet.ConnectionStat{Family: family, Laddr: gopsnet.Addr{IP: ip, Port: port}, Status: "LISTEN", Pid: int32(pid)}
}

// rootPIDAgent is an agent whose process runs as pid.
type rootPIDAgent struct {
	agenttest.IdleAgent
	pid int
}

func (a *rootPIDAgent) RootPID() int { return a.pid }

// useFakeMachine makes the Service's dev-server lookups read machine, and
// measures the lister's cache and timeout on a mock clock of its own, so no
// other timer of the Service stands in the way of an advance.
func useFakeMachine(t *testing.T, svc *Service, machine *fakeMachine, workerPID int) *quartz.Mock {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	svc.devServers = svc.newDevServerLister(clock, machine.sources(workerPID))
	return clock
}

func decodeDevServers(t *testing.T, w *testResponseWriter) []*leapmuxv1.BrowserDevServer {
	t.Helper()
	got := browserAnswerError(w)
	require.Zero(t, got.code, got.message)
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	var resp leapmuxv1.ListBrowserDevServersResponse
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &resp))
	return resp.GetServers()
}

func listDevServers(t *testing.T, d *testServiceDispatcher, caller channel.Caller) []*leapmuxv1.BrowserDevServer {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, &leapmuxv1.ListBrowserDevServersRequest{})
	return decodeDevServers(t, w)
}

// listDevServersAsync dispatches a call on its own goroutine, for a call that
// waits for the test to move the clock.
func listDevServersAsync(d *testServiceDispatcher) <-chan *testResponseWriter {
	answered := make(chan *testResponseWriter, 1)
	go func() {
		w := newTestWriter()
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, &leapmuxv1.ListBrowserDevServersRequest{}, w)
		answered <- w
	}()
	return answered
}

// runningDevServerLookup is the lookup that the lister runs now.
func runningDevServerLookup(t *testing.T, svc *Service) *devServerLookup {
	t.Helper()
	svc.devServers.mu.Lock()
	defer svc.devServers.mu.Unlock()
	require.NotNil(t, svc.devServers.running, "a lookup runs")
	return svc.devServers.running
}

func awaitLookupEnd(t *testing.T, ctx context.Context, lookup *devServerLookup) {
	t.Helper()
	select {
	case <-lookup.done:
	case <-ctx.Done():
		t.Fatal("the lookup did not end")
	}
}

// devServerRow is the part of a BrowserDevServer that a test compares.
type devServerRow struct {
	Port       int32
	Address    string
	AgentID    string
	TerminalID string
}

func devServerRows(t *testing.T, servers []*leapmuxv1.BrowserDevServer) []devServerRow {
	t.Helper()
	rows := make([]devServerRow, 0, len(servers))
	for _, s := range servers {
		assert.Equal(t, fmt.Sprintf("http://localhost:%d", s.GetPort()), s.GetUrl())
		rows = append(rows, devServerRow{Port: s.GetPort(), Address: s.GetAddress(), AgentID: s.GetAgentId(), TerminalID: s.GetTerminalId()})
	}
	return rows
}

func devServerPorts(servers []*leapmuxv1.BrowserDevServer) []int32 {
	ports := []int32{}
	for _, s := range servers {
		ports = append(ports, s.GetPort())
	}
	return ports
}

func TestDevServerListMapsListenersToTabs(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	worker, agentRoot, npm, vite := fakePID(1), fakePID(100), fakePID(101), fakePID(102)
	termChild, quakeChild, postgres := fakePID(200), fakePID(250), fakePID(400)
	browserRoot, renderer := fakePID(300), fakePID(301)
	// The process scan can still see the browser during shutdown.
	stoppingRoot, stoppingRenderer := fakePID(350), fakePID(351)

	svc.Agents.PutAgentForTest("agent-a", &rootPIDAgent{pid: agentRoot})
	svc.Agents.PutAgentForTest("agent-idle", &rootPIDAgent{})
	startLiveTestTerminal(t, svc, "term-a", "")
	_, created := svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: "quake-a", WorkingDir: t.TempDir()})
	require.True(t, created)
	startLiveTestTerminal(t, svc, "quake-a", "")
	shells := svc.Terminals.RootPIDs()
	termShell, quakeShell := int(shells["term-a"]), int(shells["quake-a"])
	require.Positive(t, termShell)
	require.Positive(t, quakeShell)
	fake.setBrowserPIDs(browserRoot, stoppingRoot)

	machine := &fakeMachine{
		records: []procutil.ProcessRecord{
			{PID: worker, PPID: 1},
			{PID: agentRoot, PPID: worker}, {PID: npm, PPID: agentRoot}, {PID: vite, PPID: npm},
			{PID: termShell, PPID: worker}, {PID: termChild, PPID: termShell},
			{PID: quakeShell, PPID: worker}, {PID: quakeChild, PPID: quakeShell},
			{PID: browserRoot, PPID: worker}, {PID: renderer, PPID: browserRoot},
			{PID: stoppingRoot, PPID: worker}, {PID: stoppingRenderer, PPID: stoppingRoot},
			{PID: postgres, PPID: 1},
		},
		connections: []gopsnet.ConnectionStat{
			// One port, two listeners: the lower PID stays.
			listening(vite, "127.0.0.1", 5173),
			listening(npm, "::1", 5173),
			// The lowest port listed, and the two below it.
			listening(vite, "0.0.0.0", 1024),
			listening(vite, "127.0.0.1", 1023),
			listening(vite, "127.0.0.1", 80),
			// An IPv4 loopback address written as IPv6.
			listening(agentRoot, "::ffff:127.0.0.1", 3001),
			// Not a loopback or a wildcard address.
			listening(vite, "192.168.1.5", 3000),
			listening(vite, "fe80::1%lo0", 3002),
			// Not a listener.
			{Family: syscall.AF_INET, Laddr: gopsnet.Addr{IP: "127.0.0.1", Port: 5174}, Raddr: gopsnet.Addr{IP: "127.0.0.1", Port: 50000}, Status: "ESTABLISHED", Pid: int32(vite)},
			// lsof's wildcard, in each family.
			{Family: syscall.AF_INET6, Laddr: gopsnet.Addr{IP: "*", Port: 8080}, Status: "LISTEN", Pid: int32(termChild)},
			{Family: syscall.AF_INET, Laddr: gopsnet.Addr{IP: "*", Port: 8081}, Status: "LISTEN", Pid: int32(termChild)},
			// A quake terminal is no tab.
			listening(quakeChild, "127.0.0.1", 7000),
			// A process under no tab, and one that gopsutil could not identify.
			listening(postgres, "::1", 5432),
			listening(0, "127.0.0.1", 6379),
			// The Worker, each browser's root, and a process under each browser.
			listening(worker, "127.0.0.1", 4327),
			listening(browserRoot, "127.0.0.1", 9223),
			listening(renderer, "127.0.0.1", 9222),
			listening(stoppingRoot, "127.0.0.1", 9225),
			listening(stoppingRenderer, "127.0.0.1", 9224),
		},
	}
	useFakeMachine(t, svc, machine, worker)

	want := []devServerRow{
		{Port: 1024, Address: "0.0.0.0", AgentID: "agent-a"},
		{Port: 3001, Address: "::ffff:127.0.0.1", AgentID: "agent-a"},
		{Port: 5173, Address: "::1", AgentID: "agent-a"},
		{Port: 5432, Address: "::1"},
		{Port: 6379, Address: "127.0.0.1"},
		{Port: 7000, Address: "127.0.0.1"},
		{Port: 8080, Address: "::", TerminalID: "term-a"},
		{Port: 8081, Address: "0.0.0.0", TerminalID: "term-a"},
	}
	// The user, an agent, and a caller with no tab get the same list.
	for name, caller := range map[string]channel.Caller{
		"user":  browserUserCaller(),
		"agent": browserAgentCaller("agent-a"),
		"quake": browserQuakeCaller(),
	} {
		assert.Equal(t, want, devServerRows(t, listDevServers(t, d, caller)), "the %s caller", name)
	}
	assert.Equal(t, 1, machine.lookupCount(), "the later calls read the cache")
	assert.Empty(t, fake.registrations(), "the list registers no browser session")
}

func TestDevServerListStatesTheProcessName(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	machine := &fakeMachine{connections: []gopsnet.ConnectionStat{listening(os.Getpid(), "127.0.0.1", 5173)}}
	sources := machine.sources(fakePID(1))
	// The real table: a made-up one holds no names.
	sources.processes = procutil.SnapshotProcessTable
	svc.devServers = svc.newDevServerLister(testutil.NewQuartzMock(t), sources)

	servers := listDevServers(t, d, browserUserCaller())
	require.Len(t, servers, 1)
	executable, err := os.Executable()
	require.NoError(t, err)
	name := servers[0].GetProcessName()
	require.NotEmpty(t, name)
	assert.True(t, strings.HasPrefix(filepath.Base(executable), name), "%q names this test binary %q", name, executable)
}

func TestDevServerListIsCachedForFiveSeconds(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	machine := &fakeMachine{connections: []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 5173)}}
	clock := useFakeMachine(t, svc, machine, fakePID(1))
	ctx := testutil.DeadlineContext(t)
	user := browserUserCaller()

	assert.Equal(t, []int32{5173}, devServerPorts(listDevServers(t, d, user)))
	machine.set(func(m *fakeMachine) {
		m.connections = []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 3000)}
	})
	clock.Advance(devServerCacheTTL - time.Millisecond).MustWait(ctx)
	assert.Equal(t, []int32{5173}, devServerPorts(listDevServers(t, d, user)), "a fresh list answers again")
	assert.Equal(t, 1, machine.lookupCount())

	clock.Advance(time.Millisecond).MustWait(ctx)
	assert.Equal(t, []int32{3000}, devServerPorts(listDevServers(t, d, user)), "a stale list starts a lookup")
	assert.Equal(t, 2, machine.lookupCount())
}

func TestDevServerListAfterALookupThatTimesOut(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	machine := &fakeMachine{
		connections: []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 5173)},
		hold:        make(chan struct{}),
	}
	clock := useFakeMachine(t, svc, machine, fakePID(1))
	ctx := testutil.DeadlineContext(t)
	deadline := clock.Trap().AfterFunc("browser", "devservers")
	defer deadline.Close()

	// No lookup succeeded yet: the list is empty.
	answered := listDevServersAsync(d)
	call := deadline.MustWait(ctx)
	assert.Equal(t, devServerLookupTimeout, call.Duration)
	call.MustRelease(ctx)
	first := runningDevServerLookup(t, svc)
	clock.Advance(devServerLookupTimeout).MustWait(ctx)
	assert.Empty(t, decodeDevServers(t, <-answered), "no lookup succeeded yet")
	awaitLookupEnd(t, ctx, first)

	// A lookup that ends in time fills the list.
	machine.set(func(m *fakeMachine) { m.hold = nil })
	answered = listDevServersAsync(d)
	deadline.MustWait(ctx).MustRelease(ctx)
	assert.Equal(t, []int32{5173}, devServerPorts(decodeDevServers(t, <-answered)))

	// Once the list is stale, a lookup that times out keeps the previous list.
	machine.set(func(m *fakeMachine) {
		m.hold = make(chan struct{})
		m.connections = []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 3000)}
	})
	clock.Advance(devServerCacheTTL).MustWait(ctx)
	answered = listDevServersAsync(d)
	deadline.MustWait(ctx).MustRelease(ctx)
	third := runningDevServerLookup(t, svc)
	clock.Advance(devServerLookupTimeout).MustWait(ctx)
	assert.Equal(t, []int32{5173}, devServerPorts(decodeDevServers(t, <-answered)), "the previous list")
	awaitLookupEnd(t, ctx, third)

	// A lookup that does not watch its context still stores the list that it
	// finds after its timeout passed; the call returned at the timeout.
	release := make(chan struct{})
	machine.set(func(m *fakeMachine) { m.hold, m.ignoreCancel = release, true })
	answered = listDevServersAsync(d)
	deadline.MustWait(ctx).MustRelease(ctx)
	late := runningDevServerLookup(t, svc)
	clock.Advance(devServerLookupTimeout).MustWait(ctx)
	assert.Equal(t, []int32{5173}, devServerPorts(decodeDevServers(t, <-answered)), "the call does not wait past the timeout")
	close(release)
	awaitLookupEnd(t, ctx, late)
	assert.Equal(t, []int32{3000}, devServerPorts(listDevServers(t, d, browserUserCaller())), "the late list is fresh")
	assert.Equal(t, 4, machine.lookupCount())
}

func TestDevServerListKeepsThePreviousListAfterAFailure(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	machine := &fakeMachine{err: errors.New("lsof failed")}
	clock := useFakeMachine(t, svc, machine, fakePID(1))
	ctx := testutil.DeadlineContext(t)
	user := browserUserCaller()

	assert.Empty(t, listDevServers(t, d, user), "no lookup succeeded yet")
	machine.set(func(m *fakeMachine) {
		m.err = nil
		m.connections = []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 5173)}
	})
	assert.Equal(t, []int32{5173}, devServerPorts(listDevServers(t, d, user)), "a failure is not cached")

	machine.set(func(m *fakeMachine) { m.err = errors.New("lsof failed") })
	clock.Advance(devServerCacheTTL).MustWait(ctx)
	assert.Equal(t, []int32{5173}, devServerPorts(listDevServers(t, d, user)), "the previous list")
	assert.Equal(t, 3, machine.lookupCount())
}

func TestDevServerListWithNoListenerReadsNoProcessTable(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	machine := &fakeMachine{connections: []gopsnet.ConnectionStat{listening(fakePID(10), "192.168.1.5", 5173)}}
	sources := machine.sources(fakePID(1))
	sources.processes = func(context.Context) (*procutil.ProcessTable, error) {
		return nil, errors.New("the process table is read for no listener")
	}
	svc.devServers = svc.newDevServerLister(testutil.NewQuartzMock(t), sources)
	assert.Empty(t, listDevServers(t, d, browserUserCaller()))
}

func TestDevServerListFailsWhenTheProcessTableFails(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	machine := &fakeMachine{connections: []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 5173)}}
	sources := machine.sources(fakePID(1))
	sources.processes = func(context.Context) (*procutil.ProcessTable, error) {
		return nil, errors.New("sysctl failed")
	}
	svc.devServers = svc.newDevServerLister(testutil.NewQuartzMock(t), sources)
	assert.Empty(t, listDevServers(t, d, browserUserCaller()), "a listener whose owner cannot be read is no list yet")
}

func TestTabProcessOwnersPicksTheNearestRoot(t *testing.T) {
	t.Parallel()
	terminalRoot, agentRoot, inAgent, inTerminal := fakePID(1), fakePID(2), fakePID(3), fakePID(4)
	table := procutil.NewProcessTable([]procutil.ProcessRecord{
		{PID: terminalRoot, PPID: 1},
		// An agent's root inside a terminal's tree.
		{PID: agentRoot, PPID: terminalRoot},
		{PID: inAgent, PPID: agentRoot},
		{PID: inTerminal, PPID: terminalRoot},
	})
	owners := tabProcessOwners(table, map[string]int32{"agent-a": int32(agentRoot)}, map[string]int32{"term-a": int32(terminalRoot)})
	assert.Equal(t, map[int]devServerOwner{
		terminalRoot: {terminalID: "term-a"},
		inTerminal:   {terminalID: "term-a"},
		agentRoot:    {agentID: "agent-a"},
		inAgent:      {agentID: "agent-a"},
	}, owners)

	assert.Empty(t, tabProcessOwners(table, map[string]int32{"agent-idle": 0}, nil), "a root of 0 owns nothing")
}

// heldDevServerLookup is a lookup that waits until release closes, whatever
// its context says, and counts its runs.
type heldDevServerLookup struct {
	release chan struct{}
	runs    atomic.Int32
}

func (h *heldDevServerLookup) lookup(context.Context) ([]*leapmuxv1.BrowserDevServer, error) {
	h.runs.Add(1)
	<-h.release
	return []*leapmuxv1.BrowserDevServer{{Port: 5173}}, nil
}

// Calls that come while a lookup runs join it: one lookup answers them all.
func TestDevServerListerCallsShareTheRunningLookup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		held := &heldDevServerLookup{release: make(chan struct{})}
		l := &devServerLister{clock: quartz.NewReal(), lookup: held.lookup}
		answers := make(chan []*leapmuxv1.BrowserDevServer, 3)
		for range 3 {
			go func() { answers <- l.list(context.Background()) }()
		}
		synctest.Wait()
		assert.EqualValues(t, 1, held.runs.Load(), "the later calls join the running lookup")

		close(held.release)
		for range 3 {
			assert.Equal(t, []int32{5173}, devServerPorts(<-answers))
		}
		assert.EqualValues(t, 1, held.runs.Load())
	})
}

// A call whose context ends stops waiting at once and gets the list that it
// would get at the timeout; the lookup runs on and fills the cache.
func TestDevServerListerCallReturnsWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		held := &heldDevServerLookup{release: make(chan struct{})}
		l := &devServerLister{clock: quartz.NewReal(), lookup: held.lookup}
		ctx, cancel := context.WithCancel(context.Background())
		answered := make(chan []*leapmuxv1.BrowserDevServer, 1)
		start := time.Now()
		go func() { answered <- l.list(ctx) }()
		synctest.Wait()

		cancel()
		assert.Empty(t, <-answered, "no lookup succeeded yet")
		assert.Zero(t, time.Since(start), "the call did not wait for the lookup's timeout")

		close(held.release)
		synctest.Wait()
		assert.Equal(t, []int32{5173}, devServerPorts(l.list(context.Background())), "the lookup filled the cache after the call left")
		assert.EqualValues(t, 1, held.runs.Load())
	})
}

// The kept listener of a port does not depend on the order of the input: the
// lowest known PID wins, then the lowest address, and an unknown PID loses.
func TestOnePerPortIgnoresTheInputOrder(t *testing.T) {
	t.Parallel()
	listeners := []gopsnet.ConnectionStat{
		listening(0, "127.0.0.1", 3000),
		listening(fakePID(7), "::1", 3000),
		listening(fakePID(7), "127.0.0.1", 3000),
		listening(fakePID(9), "127.0.0.1", 3000),
		listening(fakePID(2), "127.0.0.1", 8080),
		listening(0, "127.0.0.1", 9000),
	}
	want := []gopsnet.ConnectionStat{
		listening(fakePID(7), "127.0.0.1", 3000),
		listening(fakePID(2), "127.0.0.1", 8080),
		listening(0, "127.0.0.1", 9000),
	}
	assert.Equal(t, want, onePerPort(listeners))
	reversed := slices.Clone(listeners)
	slices.Reverse(reversed)
	assert.Equal(t, want, onePerPort(reversed))
	assert.Equal(t, listening(0, "127.0.0.1", 3000), listeners[0], "the input stays as it was")
	assert.Empty(t, onePerPort(nil))
}

// The browser resolves localhost to 127.0.0.1 and ::1. A wildcard listener
// accepts the loopback address of its family.
func TestServesLocalhost(t *testing.T) {
	t.Parallel()
	for ip, want := range map[string]bool{
		"127.0.0.1":        true,
		"127.0.0.2":        false,
		"::1":              true,
		"::1%lo0":          true,
		"0.0.0.0":          true,
		"::":               true,
		"::%lo0":           true,
		"::ffff:127.0.0.1": true,
		"::ffff:0.0.0.0":   true,
		lsofWildcard:       true,
		"192.168.1.5":      false,
		"fe80::1":          false,
		"":                 false,
		"localhost":        false,
	} {
		assert.Equal(t, want, servesLocalhost(ip), "ip %q", ip)
	}
}

func TestDevServerLister_PanicDoesNotCrashOrStrandRunning(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	var calls atomic.Int32
	svc.devServers = svc.newDevServerLister(testutil.NewQuartzMock(t), devServerSources{
		connections: func(context.Context) ([]gopsnet.ConnectionStat, error) {
			if calls.Add(1) == 1 {
				panic("injected lookup panic")
			}
			return []gopsnet.ConnectionStat{listening(fakePID(10), "127.0.0.1", 5173)}, nil
		},
		processes: func(context.Context) (*procutil.ProcessTable, error) {
			return procutil.NewProcessTable(nil), nil
		},
		workerPID: fakePID(1),
	})

	// First lookup panics inside the background goroutine; it must recover and clear l.running.
	assert.Empty(t, svc.devServers.list(t.Context()))
	// Second lookup must succeed instead of hanging on a stranded l.running.
	got := svc.devServers.list(t.Context())
	require.Len(t, got, 1)
	assert.Equal(t, int32(5173), got[0].GetPort())
}

func TestDevServerLister_ShutdownCancelsAndWaitsForInFlightLookup(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	entered, exited := make(chan struct{}), make(chan struct{})
	svc.devServers = svc.newDevServerLister(testutil.NewQuartzMock(t), devServerSources{
		connections: func(ctx context.Context) ([]gopsnet.ConnectionStat, error) {
			close(entered)
			defer close(exited)
			<-ctx.Done()
			return nil, ctx.Err()
		},
		processes: func(context.Context) (*procutil.ProcessTable, error) {
			return procutil.NewProcessTable(nil), nil
		},
		workerPID: fakePID(1),
	})
	reqCtx, cancelReq := context.WithCancel(t.Context())
	defer cancelReq()
	go func() { _ = svc.devServers.list(reqCtx) }()
	testutil.Receive(t, entered, "dev-server lookup started")
	cancelReq()

	svc.Shutdown()
	select {
	case <-exited:
	default:
		t.Fatal("Service.Shutdown returned while devServerLister lookup goroutine was still running")
	}
}
