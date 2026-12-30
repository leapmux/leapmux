package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// The shared memory stands on every machine of the user, so a command needs only one of them. The Hub
// has none of it.

const (
	storeReady         = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY
	storeWaitsForFirst = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_FIRST_COPY
	storeWaitsForCopy  = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_COPY
)

// otherMachinesLimit is how long a command waits for the numbers of the other machines. They only
// complete its result. It is a variable so tests can raise it under heavy CPU load.
var otherMachinesLimit = 2 * time.Second

// memoryMachineLimit is how long a command searches online machines for one with the present memory.
// It is a variable so tests can raise it under heavy CPU load.
var memoryMachineLimit = titleMachineLimit

// memoryNextMachineDelay is how long findMemoryMachine waits for one machine before also asking the
// next one. It is a variable so tests can raise it under heavy CPU load.
var memoryNextMachineDelay = nextTitleMachineDelay

// memoryDeadline limits the calls of a command on the shared memory. It is a variable only because a test
// shortens it.
var memoryDeadline = rpcDeadline

// memoryMachine is the machine that answers the memory calls of a command.
type memoryMachine struct {
	channel *persistentWorkerChannel
	// store says where the copy of this machine stands, and which other machines have one.
	store *leapmuxv1.GetAccountStoreResponse
}

func (m *memoryMachine) status() leapmuxv1.AccountStoreStatus { return m.store.GetLevel().GetStatus() }

func (m *memoryMachine) close() { m.channel.Close() }

// askMemoryMachine reads the state of one machine. With refresh, the machine first gets the changes of
// the other ones, so each later call of the command sees them.
func askMemoryMachine(ctx context.Context, c control.Peer, workerID string, refresh bool) (*memoryMachine, error) {
	m := &memoryMachine{channel: newPersistentWorkerChannel(c, workerID), store: &leapmuxv1.GetAccountStoreResponse{}}
	if err := m.channel.Call(ctx, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: refresh}, m.store); err != nil {
		m.close()
		return nil, err
	}
	return m, nil
}

// findMemoryMachine returns the machine for a command. A process in a tab asks its own Worker, and
// --worker states another one. Any other command asks the online machines, and the first one with the
// present memory answers. When each online one waits for a copy, one of them still answers: it can
// show what it has, and it can save a new entry.
func (s *session) findMemoryMachine(clock quartz.Clock) (*memoryMachine, error) {
	_, inTab := s.c.(*control.WorkerIPCClient)
	stated, err := s.statedMemoryWorker(inTab)
	if err != nil {
		return nil, err
	}
	if inTab || stated != "" {
		if err := maybePreflightWorker(s.ctx, s.c, stated); err != nil {
			return nil, err
		}
		return askMemoryMachine(s.ctx, s.c, stated, !inTab)
	}
	workers, err := s.listAllWorkersCached(s.ctx)
	if err != nil {
		return nil, err
	}
	var online []string
	for _, worker := range workers {
		if worker.GetOnline() {
			online = append(online, worker.GetId())
		}
	}
	if len(online) == 0 {
		return nil, cli.Newf(cli.CodeWorkerOffline, "None of your machines is online. They keep the shared memory, so start one of them.").
			WithHint(`list your machines with "leapmux worker list"`)
	}
	ctx, cancel := withClockTimeout(s.ctx, clock, memoryMachineLimit, titleMachineLimitTimerTag)
	defer cancel()
	ready, waiting, failures := firstReadyMachineWithDelay(ctx, clock, memoryNextMachineDelay, online, func(ctx context.Context, workerID string) (*memoryMachine, error) {
		return askMemoryMachine(ctx, s.c, workerID, true)
	})
	switch {
	case ready != nil:
		return ready, nil
	case waiting != nil:
		return waiting, nil
	default:
		return nil, noMemoryMachineError(failures)
	}
}

// statedMemoryWorker returns the Worker that the user stated, or "" when the command selects one. In a
// tab, "" is the Worker of the tab.
func (s *session) statedMemoryWorker(inTab bool) (string, error) {
	if s.inv.Changed("worker") {
		return s.workerScope()
	}
	if inTab {
		return "", nil
	}
	return strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)), nil
}

func noMemoryMachineError(failures []error) error {
	return noAccountStoreMachineError("no machine answers for the shared memory", "none of your online machines answers for the shared memory now", failures)
}

// storeMachine is a machine that answered with the place of its copy of the account store.
type storeMachine interface {
	comparable
	status() leapmuxv1.AccountStoreStatus
	close()
}

// errMachineWaits gives the turn to the next machine, which can have the present copy.
var errMachineWaits = errors.New("the machine waits for a copy")

// firstReadyMachine asks the machines as firstMachine does, until one with the present copy answers.
// Without a ready machine, waiting is the best one that waits for a copy, or nil. The caller closes
// the machine that it gets, and firstReadyMachine closes each other one.
func firstReadyMachine[M storeMachine](ctx context.Context, clock quartz.Clock, workerIDs []string, ask func(ctx context.Context, workerID string) (M, error)) (ready, waiting M, failures []error) {
	return firstReadyMachineWithDelay(ctx, clock, nextTitleMachineDelay, workerIDs, ask)
}

func firstReadyMachineWithDelay[M storeMachine](ctx context.Context, clock quartz.Clock, nextDelay time.Duration, workerIDs []string, ask func(ctx context.Context, workerID string) (M, error)) (ready, waiting M, failures []error) {
	var waits waitingMachines[M]
	ready, failures = firstMachineWithDelay(ctx, clock, nextDelay, workerIDs, func(ctx context.Context, workerID string) (M, error) {
		m, err := ask(ctx, workerID)
		if err != nil || m.status() == storeReady {
			return m, err
		}
		waits.add(m)
		var none M
		return none, errMachineWaits
	}, M.close)
	return ready, waits.finish(len(failures) > 0), failures
}

// waitingMachines collects the machines that wait for a copy, while a command still looks for a better
// one.
type waitingMachines[M storeMachine] struct {
	mu       sync.Mutex
	machines []M
	finished bool
}

func (w *waitingMachines[M]) add(m M) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		m.close()
		return
	}
	w.machines = append(w.machines, m)
}

// finish closes the machines. With needed, it keeps the best one: an old copy is better than none.
func (w *waitingMachines[M]) finish(needed bool) M {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.finished = true
	var best M
	if needed && len(w.machines) > 0 {
		best = w.machines[max(0, slices.IndexFunc(w.machines, func(m M) bool { return m.status() != storeWaitsForFirst }))]
	}
	for _, m := range w.machines {
		if m != best {
			m.close()
		}
	}
	return best
}

// memoryCall is one command on the shared memory.
type memoryCall struct {
	inv     *cli.Invocation
	s       *session
	machine *memoryMachine
	names   memoryNames
	// openWorkspaces has the workspaces that checkTarget accepted.
	openWorkspaces map[string]bool
}

// withMemory finds the machine for a command, and runs body with it.
func withMemory(inv *cli.Invocation, body func(m *memoryCall) error) error {
	s, err := openSessionWith(inv, memoryDeadline)
	if err != nil {
		return err
	}
	defer s.Close()
	machine, err := s.findMemoryMachine(quartz.NewReal())
	if err != nil {
		return err
	}
	return runMemoryCall(s, machine, body)
}

// withMemoryOfAgent is withMemory for a question that only the machine of an agent can answer. The
// memory of the other machines says nothing about what this agent read.
func withMemoryOfAgent(inv *cli.Invocation, agent string, body func(m *memoryCall, agentID string) error) error {
	s, err := openSessionWith(inv, memoryDeadline)
	if err != nil {
		return err
	}
	defer s.Close()
	target, err := s.resolveTab(resolve.KindAgent, agent, resolve.Need{WorkerID: true})
	if err != nil {
		return err
	}
	if err := maybePreflightWorker(s.ctx, s.c, target.WorkerID); err != nil {
		return err
	}
	_, inTab := s.c.(*control.WorkerIPCClient)
	machine, err := askMemoryMachine(s.ctx, s.c, target.WorkerID, !inTab)
	if err != nil {
		return err
	}
	return runMemoryCall(s, machine, func(m *memoryCall) error { return body(m, target.ID) })
}

func runMemoryCall(s *session, machine *memoryMachine, body func(m *memoryCall) error) error {
	defer machine.close()
	return body(&memoryCall{inv: s.inv, s: s, machine: machine})
}

// call makes one call. The channel sends it again after a lost connection. A change has an ID, so it
// then changes nothing a second time.
func (m *memoryCall) call(procedure string, req, resp proto.Message) error {
	return m.machine.channel.Call(m.s.ctx, procedure, req, resp)
}

// inTab reports whether the command runs inside a LeapMux tab via Worker IPC.
func (m *memoryCall) inTab() bool {
	_, ok := m.s.c.(*control.WorkerIPCClient)
	return ok
}

// editText opens the editor of the user. The time in the editor belongs to no call, so the calls after it
// get a deadline of their own. Only the user ends the editor.
func (m *memoryCall) editText(editor *cli.Editor, fileName, text string) (string, error) {
	edited, err := editor.EditText(m.inv, fileName, text)
	if err != nil {
		return "", err
	}
	m.s.cancel()
	m.s.ctx, m.s.cancel = memoryDeadline(m.inv.Context)
	return edited, nil
}

var errMemoryByAgent = errors.New("an agent cannot decide about the shared memory")

// decide makes a call that belongs to the user alone. The Worker refuses an agent. This only replaces
// its refusal by the reason and the way out.
func (m *memoryCall) decide(procedure string, req, resp proto.Message) error {
	err := m.call(procedure, req, resp)
	if _, inTab := m.s.c.(*control.WorkerIPCClient); inTab && connect.CodeOf(err) == connect.CodePermissionDenied {
		return cli.Newf(cli.CodePermissionDenied, "An agent cannot do this, because only the user decides about the shared memory.").
			WithHint("tell the user what you suggest").WithCause(errMemoryByAgent)
	}
	return err
}

func newChangeID() string { return id.Generate() }

// machineName returns the name of a machine. Only the machine itself knows it, so an offline one has
// the start of its ID.
func (m *memoryCall) machineName(workerID string) string {
	return m.machineNames(workerID)[0]
}

func (m *memoryCall) machineNames(workerIDs ...string) []string {
	known := fetchWorkerNames(m.s.ctx, m.s.c, workerIDs)
	names := make([]string, len(workerIDs))
	for i, workerID := range workerIDs {
		if names[i] = known[workerID]; names[i] == "" {
			names[i] = cli.ShortID(workerID)
		}
	}
	return names
}

// ownWorkerID returns the ID of the machine that answers.
func (m *memoryCall) ownWorkerID() string {
	if m.machine.channel.workerID != "" {
		return m.machine.channel.workerID
	}
	return strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
}

func (m *memoryCall) ownName() string {
	if workerID := m.ownWorkerID(); workerID != "" {
		return m.machineName(workerID)
	}
	return "This machine"
}

// noteOldCopy says that a command shows less than the user has, when the machine waits for a copy.
func (m *memoryCall) noteOldCopy() {
	switch m.machine.status() {
	case storeWaitsForCopy:
		_ = m.inv.Printer.Notice("%s gets the last changes, so this can be out of date.", m.ownName())
	case storeWaitsForFirst:
		text := m.ownName() + " waits for its first copy of the shared memory, so this list is not complete."
		if sources := m.machinesWithCopy(); len(sources) > 0 {
			text += " Start one of these machines: " + strings.Join(m.machineNames(sources...), ", ") + "."
		}
		_ = m.inv.Printer.Notice("%s", text)
	default:
	}
}

func (m *memoryCall) machinesWithCopy() []string {
	var workerIDs []string
	for _, machine := range m.machine.store.GetMachines() {
		if machine.GetHasCopy() && !machine.GetKeyChanged() && machine.GetWorkerId() != m.ownWorkerID() {
			workerIDs = append(workerIDs, machine.GetWorkerId())
		}
	}
	return workerIDs
}

// sumOfOtherMachines asks each other online machine for a number, and returns the sum. A machine that
// does not answer in time counts as 0.
func (m *memoryCall) sumOfOtherMachines(count func(ctx context.Context, channel *persistentWorkerChannel) (uint32, error)) uint32 {
	ctx, cancel := context.WithTimeout(m.s.ctx, otherMachinesLimit)
	defer cancel()
	workers, err := m.s.listAllWorkersCached(ctx)
	if err != nil {
		slog.Debug("cannot count the agents of the other machines", "error", err)
		return 0
	}
	var wg sync.WaitGroup
	counts := make([]uint32, len(workers))
	for i, worker := range workers {
		if !worker.GetOnline() || worker.GetId() == m.ownWorkerID() {
			continue
		}
		wg.Go(func() {
			channel := newPersistentWorkerChannel(m.s.c, worker.GetId())
			defer channel.Close()
			var err error
			if counts[i], err = count(ctx, channel); err != nil {
				slog.Debug("cannot count the agents of another machine", "worker_id", worker.GetId(), "error", err)
			}
		})
	}
	wg.Wait()
	var sum uint32
	for _, n := range counts {
		sum += n
	}
	return sum
}

// runningReaders counts the distinct running agents across all online machines that have read at
// least one of the entries.
func (m *memoryCall) runningReaders(entries []*leapmuxv1.MemoryEntryView) uint32 {
	if len(entries) == 0 {
		return 0
	}
	var ids []string
	seen := map[string]bool{}
	for _, entry := range entries {
		if id := entry.GetEntryId(); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	var here uint32
	if len(ids) == 1 {
		here = entries[0].GetRunningReaders()
	} else {
		resp := &leapmuxv1.ListMemoryResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{
			IncludeDeleted: true, EntryIds: ids,
		}, resp); err == nil {
			here = resp.GetRunningReaders()
		} else {
			for _, entry := range entries {
				here += entry.GetRunningReaders()
			}
		}
	}
	return here + m.sumOfOtherMachines(func(ctx context.Context, channel *persistentWorkerChannel) (uint32, error) {
		resp := &leapmuxv1.ListMemoryResponse{}
		err := channel.Call(ctx, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{
			IncludeDeleted: true, EntryIds: ids,
		}, resp)
		if err != nil {
			return 0, err
		}
		if resp.GetRunningReaders() > 0 || len(resp.GetEntries()) == 0 {
			return resp.GetRunningReaders(), nil
		}
		var readers uint32
		for _, entry := range resp.GetEntries() {
			if seen[entry.GetEntryId()] {
				readers += entry.GetRunningReaders()
			}
		}
		return readers, nil
	})
}

// agentsAtNextStart counts the running agents whose own memory changes at their next start.
func (m *memoryCall) agentsAtNextStart(state *leapmuxv1.MemoryState) uint32 {
	return state.GetAgentsAtNextStart() + m.sumOfOtherMachines(func(ctx context.Context, channel *persistentWorkerChannel) (uint32, error) {
		// The other machine must know the new setting first.
		if err := channel.Call(ctx, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: true}, &leapmuxv1.GetAccountStoreResponse{}); err != nil {
			return 0, err
		}
		resp := &leapmuxv1.GetMemoryStateResponse{}
		err := channel.Call(ctx, leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, resp)
		return resp.GetState().GetAgentsAtNextStart(), err
	})
}

// memoryEntriesOfWorkspace counts the entries of a workspace. It returns nil when nobody knows the
// number, because a count must not stop the deletion of the workspace.
func (s *session) memoryEntriesOfWorkspace(workspaceID string) *int {
	count, err := s.countMemoryEntries(&leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_WorkspaceId{WorkspaceId: workspaceID}})
	if err != nil {
		slog.Debug("cannot count the entries of the shared memory in a workspace", "error", err)
		return nil
	}
	return &count
}

func (s *session) countMemoryEntries(level *leapmuxv1.MemoryLevel) (int, error) {
	machine, err := s.findMemoryMachine(quartz.NewReal())
	if err != nil {
		return 0, err
	}
	defer machine.close()
	if machine.status() == storeWaitsForFirst {
		return 0, errMachineWaits // It has no entry of another machine yet.
	}
	resp := &leapmuxv1.ListMemoryResponse{}
	err = machine.channel.Call(s.ctx, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{level}}, resp)
	return len(resp.GetEntries()), err
}

// countedAgents returns "" for 0, "1 running agent", or "2 running agents".
func countedAgents(n uint32, one, several string) string {
	switch n {
	case 0:
		return ""
	case 1:
		return one
	default:
		return fmt.Sprintf(several, n)
	}
}
