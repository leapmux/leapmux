package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/netip"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/coder/quartz"
	gopsnet "github.com/shirou/gopsutil/v4/net"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/procutil"
)

const (
	// devServerCacheTTL is how long a dev-server list stays fresh: a call
	// inside it gets the same list and starts no lookup.
	devServerCacheTTL = 5 * time.Second
	// devServerLookupTimeout limits one lookup, and a call waits for a lookup
	// no longer than this. On macOS gopsutil reads the sockets through lsof,
	// which can take a second.
	devServerLookupTimeout = 3 * time.Second
	// minDevServerPort is the lowest port that the list holds. A port below it
	// needs a privilege that a dev server does not have.
	minDevServerPort = 1024
	// lsofWildcard is how lsof writes a wildcard address. gopsutil reads the
	// sockets through lsof on macOS and FreeBSD.
	lsofWildcard = "*"
)

// handleListBrowserDevServers lists the TCP ports that listen on this Worker,
// each with the agent or terminal tab whose process tree holds the listener.
// The owner only suggests a tab; nothing routes by it. The user and every
// agent get the same list: the call resolves no browser tab, so no rule of a
// tab's ownership applies. Any process of the user can read the same ports
// from the OS, and every owner is a tab of the same user.
func (svc *Service) handleListBrowserDevServers(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListBrowserDevServersRequest, sender channel.ResponseWriter) {
	if svc.refuseBrowsersDisabled(sender) {
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListBrowserDevServersResponse{Servers: svc.devServers.list(ctx)})
}

// devServerLister answers ListBrowserDevServers from a cache. A list stays
// fresh for devServerCacheTTL. A later call starts a lookup off the handler's
// goroutine, or joins the lookup that runs, and waits for it until the
// lookup's timeout passes. A lookup that fails or times out keeps the
// previous list, so the call gets that list, or an empty list when no lookup
// succeeded yet.
type devServerLister struct {
	clock  quartz.Clock
	lookup func(ctx context.Context) ([]*leapmuxv1.BrowserDevServer, error)
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu sync.Mutex
	// stopped is true once Service.Shutdown stops new lookups.
	stopped bool
	// servers is the list of the newest lookup that succeeded, and foundAt is
	// when that lookup ended. found is false until a lookup succeeds.
	servers []*leapmuxv1.BrowserDevServer
	foundAt time.Time
	found   bool
	// running is the lookup in flight, or nil.
	running *devServerLookup
}

// devServerLookup is one lookup in flight, which every waiting call shares.
type devServerLookup struct {
	// done closes after the lookup returned and stored its list.
	done chan struct{}
	// expired closes when the lookup's timeout passes.
	expired chan struct{}
}

// newDevServerLister builds the Service's lister, which measures its cache
// and its timeout on clock, and whose lookups read the machine through
// sources.
func (svc *Service) newDevServerLister(clock quartz.Clock, sources devServerSources) *devServerLister {
	ctx, cancel := context.WithCancel(context.Background())
	return &devServerLister{
		clock:  clock,
		ctx:    ctx,
		cancel: cancel,
		lookup: func(ctx context.Context) ([]*leapmuxv1.BrowserDevServer, error) {
			return svc.findDevServers(ctx, sources)
		},
	}
}

// shutdown cancels any in-flight lookup and waits for its goroutine to exit.
func (l *devServerLister) shutdown() {
	l.mu.Lock()
	l.stopped = true
	l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
	}
	l.wg.Wait()
}

// list returns the cached list while it is fresh. Otherwise it waits for a
// lookup until the lookup ends, its timeout passes, or ctx ends, and returns
// the newest list that a lookup produced.
func (l *devServerLister) list(ctx context.Context) []*leapmuxv1.BrowserDevServer {
	l.mu.Lock()
	if l.stopped || (l.found && l.clock.Since(l.foundAt) < devServerCacheTTL) {
		servers := l.servers
		l.mu.Unlock()
		return servers
	}
	lookup, started := l.running, false
	if lookup == nil {
		lookup = &devServerLookup{done: make(chan struct{}), expired: make(chan struct{})}
		l.running, started = lookup, true
		l.wg.Add(1)
	}
	l.mu.Unlock()
	if started {
		l.start(lookup)
	}
	select {
	case <-lookup.done:
	case <-lookup.expired:
	case <-ctx.Done():
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.servers
}

// start runs a lookup on its own goroutine, with a context that the lookup's
// timeout or Service shutdown cancels. The caller holds no lock: a test's trap
// can hold the clock's AfterFunc.
func (l *devServerLister) start(lookup *devServerLookup) {
	parent := l.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancelCause(parent)
	timer := l.clock.AfterFunc(devServerLookupTimeout, func() {
		cancel(context.DeadlineExceeded)
		close(lookup.expired)
	}, "browser", "devservers")
	go func() {
		defer l.wg.Done()
		var (
			servers []*leapmuxv1.BrowserDevServer
			err     error
		)
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("browser: the dev-server lookup panicked; keeping the previous list", "panic", recovered)
				err = fmt.Errorf("dev-server lookup panicked: %v", recovered)
			}
			timer.Stop("browser", "devservers")
			timedOut := errors.Is(context.Cause(ctx), context.DeadlineExceeded)
			cancel(nil)
			l.mu.Lock()
			if err == nil {
				l.servers, l.foundAt, l.found = servers, l.clock.Now(), true
			}
			if l.running == lookup {
				l.running = nil
			}
			l.mu.Unlock()
			close(lookup.done)
			switch {
			case err != nil && timedOut:
				slog.Warn("browser: the dev-server lookup timed out; keeping the previous list", "timeout", devServerLookupTimeout, "error", err)
			case err != nil:
				slog.Warn("browser: the dev-server lookup failed; keeping the previous list", "error", err)
			}
		}()
		servers, err = l.lookup(ctx)
	}()
}

// devServerSources are the machine reads of a dev-server lookup. New installs
// the machine's own; a test states each.
type devServerSources struct {
	// connections lists the TCP sockets of the machine.
	connections func(ctx context.Context) ([]gopsnet.ConnectionStat, error)
	// processes reads the process table.
	processes func(ctx context.Context) (*procutil.ProcessTable, error)
	// workerPID is this Worker's own process. Its listeners are no dev
	// servers: they are the Worker's own servers and the egress proxies of the
	// browser sessions, which listen inside the Worker.
	workerPID int
}

// machineDevServerSources reads this machine.
func machineDevServerSources() devServerSources {
	return devServerSources{
		connections: func(ctx context.Context) ([]gopsnet.ConnectionStat, error) {
			connections, err := gopsnet.ConnectionsWithContext(ctx, "tcp")
			if ctx.Err() != nil {
				return nil, context.Cause(ctx)
			}
			return connections, err
		},
		processes: procutil.SnapshotProcessTable,
		workerPID: os.Getpid(),
	}
}

// findDevServers lists the TCP ports that can serve http://localhost:<port>
// on this machine, one entry for each port in the order of the ports, and
// states the tab whose process tree holds each listener. It drops the
// Worker's own process and the browser's process tree.
func (svc *Service) findDevServers(ctx context.Context, sources devServerSources) ([]*leapmuxv1.BrowserDevServer, error) {
	var (
		table   *procutil.ProcessTable
		procErr error
	)
	procDone := make(chan struct{})
	go func() {
		defer close(procDone)
		table, procErr = sources.processes(ctx)
	}()
	defer func() { <-procDone }()
	connections, err := sources.connections(ctx)
	<-procDone
	if err != nil {
		return nil, fmt.Errorf("list the TCP sockets: %w", err)
	}
	listeners := localListeners(connections, sources.workerPID)
	if len(listeners) == 0 {
		return nil, nil
	}
	// A table that failed to read some processes still holds the rest, as
	// the terminal's close guard also accepts.
	if table == nil && procErr != nil {
		return nil, fmt.Errorf("read the process table: %w", procErr)
	}
	ppidByPID := parentPIDMap(table)
	browserRoots := map[int]bool{}
	for _, root := range svc.browserPIDs() {
		if root > 0 {
			browserRoots[root] = true
		}
	}
	listeners = slices.DeleteFunc(listeners, func(c gopsnet.ConnectionStat) bool {
		return hasAncestorIn(ppidByPID, int(c.Pid), browserRoots)
	})
	tabRoots := buildTabRootOwners(svc.Agents.RootPIDs(), svc.terminalTabRootPIDs())
	servers := make([]*leapmuxv1.BrowserDevServer, 0, len(listeners))
	for _, c := range onePerPort(listeners) {
		pid := int(c.Pid)
		owner := findNearestTabOwner(ppidByPID, pid, tabRoots)
		server := &leapmuxv1.BrowserDevServer{
			Port:       int32(c.Laddr.Port),
			Address:    listenAddress(c),
			Url:        fmt.Sprintf("http://localhost:%d", c.Laddr.Port),
			AgentId:    owner.agentID,
			TerminalId: owner.terminalID,
		}
		if pid > 0 {
			server.ProcessName = table.Name(ctx, pid)
		}
		servers = append(servers, server)
	}
	return servers, nil
}

// browserPIDs are the root PIDs of the running or stopping browser.
func (svc *Service) browserPIDs() []int {
	if svc.Browsers == nil {
		return nil
	}
	return svc.Browsers.BrowserPIDs()
}

// terminalTabRootPIDs is the terminal manager's root PIDs without the quake
// terminals, which are no tabs.
func (svc *Service) terminalTabRootPIDs() map[string]int32 {
	pids := svc.Terminals.RootPIDs()
	maps.DeleteFunc(pids, func(id string, _ int32) bool { return svc.QuakeTerminals.IsKnownQuake(id) })
	return pids
}

// localListeners keeps the sockets that can serve http://localhost:<port>
// from a process other than this Worker: a listening socket on a loopback or
// a wildcard address, at minDevServerPort or above.
func localListeners(connections []gopsnet.ConnectionStat, workerPID int) []gopsnet.ConnectionStat {
	var out []gopsnet.ConnectionStat
	for _, c := range connections {
		// PID 0 is a process that gopsutil could not identify, never the
		// Worker.
		if c.Status != "LISTEN" || c.Laddr.Port < minDevServerPort || (c.Pid != 0 && int(c.Pid) == workerPID) || !servesLocalhost(c.Laddr.IP) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// servesLocalhost reports whether a listener accepts connections to the
// addresses that browser egress uses for localhost.
func servesLocalhost(ip string) bool {
	if ip == lsofWildcard {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap().WithZone("")
	return addr.IsUnspecified() || addr == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || addr == netip.IPv6Loopback()
}

// listenAddress is the address that a listener states, with lsof's wildcard
// written as the wildcard of the socket's family.
func listenAddress(c gopsnet.ConnectionStat) string {
	if c.Laddr.IP != lsofWildcard {
		return c.Laddr.IP
	}
	if c.Family == syscall.AF_INET6 {
		return "::"
	}
	return "0.0.0.0"
}

// onePerPort keeps one listener for each port, in the order of the ports. A
// port can have several listeners: a server that listens on 127.0.0.1 and on
// ::1, and on macOS each process that shares one listening socket, such as
// the workers of a prefork server. The kept listener is the one of the lowest
// known PID, then of the lowest address, so the choice does not depend on the
// order of the input.
func onePerPort(listeners []gopsnet.ConnectionStat) []gopsnet.ConnectionStat {
	sorted := slices.Clone(listeners)
	slices.SortFunc(sorted, func(a, b gopsnet.ConnectionStat) int {
		return cmp.Or(
			cmp.Compare(a.Laddr.Port, b.Laddr.Port),
			cmp.Compare(pidOrder(a.Pid), pidOrder(b.Pid)),
			cmp.Compare(a.Laddr.IP, b.Laddr.IP),
		)
	})
	return slices.CompactFunc(sorted, func(a, b gopsnet.ConnectionStat) bool { return a.Laddr.Port == b.Laddr.Port })
}

// pidOrder sorts a known PID before PID 0, a process that gopsutil could not
// identify.
func pidOrder(pid int32) int64 {
	if pid == 0 {
		return math.MaxInt64
	}
	return int64(pid)
}

// devServerOwner is the tab whose process tree holds a listener: an agent, a
// terminal, or neither.
type devServerOwner struct {
	agentID    string
	terminalID string
}

// parentPIDMap indexes each process record's parent PID so ancestor lookups
// walk upward from listener PIDs instead of expanding every tab's subtree.
func parentPIDMap(table *procutil.ProcessTable) map[int]int {
	if table == nil {
		return nil
	}
	records := table.Records()
	ppids := make(map[int]int, len(records))
	for _, rec := range records {
		ppids[rec.PID] = rec.PPID
	}
	return ppids
}

func hasAncestorIn(ppids map[int]int, pid int, roots map[int]bool) bool {
	if pid <= 0 || len(roots) == 0 {
		return false
	}
	seen := make(map[int]struct{}, 8)
	for cur := pid; cur > 0; {
		if roots[cur] {
			return true
		}
		if _, visited := seen[cur]; visited {
			return false
		}
		seen[cur] = struct{}{}
		parent, ok := ppids[cur]
		if !ok || parent == cur {
			return false
		}
		cur = parent
	}
	return false
}

func buildTabRootOwners(agentRoots, terminalRoots map[string]int32) map[int]devServerOwner {
	roots := make(map[int]devServerOwner, len(agentRoots)+len(terminalRoots))
	assign := func(pid int, candidate devServerOwner) {
		if pid <= 0 {
			return
		}
		if prev, exists := roots[pid]; exists {
			// Match deterministic tie-breaking by tab ID.
			if cmp.Or(cmp.Compare(candidate.agentID, prev.agentID), cmp.Compare(candidate.terminalID, prev.terminalID)) < 0 {
				return
			}
		}
		roots[pid] = candidate
	}
	for id, root := range agentRoots {
		assign(int(root), devServerOwner{agentID: id})
	}
	for id, root := range terminalRoots {
		assign(int(root), devServerOwner{terminalID: id})
	}
	return roots
}

func findNearestTabOwner(ppids map[int]int, pid int, roots map[int]devServerOwner) devServerOwner {
	if pid <= 0 || len(roots) == 0 {
		return devServerOwner{}
	}
	seen := make(map[int]struct{}, 8)
	for cur := pid; cur > 0; {
		if owner, ok := roots[cur]; ok {
			return owner
		}
		if _, visited := seen[cur]; visited {
			return devServerOwner{}
		}
		seen[cur] = struct{}{}
		parent, ok := ppids[cur]
		if !ok || parent == cur {
			return devServerOwner{}
		}
		cur = parent
	}
	return devServerOwner{}
}

// tabProcessOwners maps each process in the tree of an agent's or a
// terminal's root PID to that tab by walking upward to the nearest root.
func tabProcessOwners(table *procutil.ProcessTable, agentRoots, terminalRoots map[string]int32) map[int]devServerOwner {
	owners := map[int]devServerOwner{}
	roots := buildTabRootOwners(agentRoots, terminalRoots)
	if len(roots) == 0 || table == nil {
		return owners
	}
	ppids := parentPIDMap(table)
	for _, rec := range table.Records() {
		if owner := findNearestTabOwner(ppids, rec.PID, roots); owner != (devServerOwner{}) {
			owners[rec.PID] = owner
		}
	}
	for pid, owner := range roots {
		owners[pid] = owner
	}
	return owners
}
