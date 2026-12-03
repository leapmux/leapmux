package codewhale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/quartz"
	gopsnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"

	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/procutil"
)

// The runtime process: its launch, its readiness, and its ownership record.
//
// The runtime refuses port 0, so the worker reserves a loopback port and states
// it. Another process can take that port before the runtime binds it; the
// runtime then exits with "Failed to bind", and the launch retries on a fresh
// port.
//
// The runtime does not read its stdin, so a worker that dies does not end it:
// the orphan keeps its port and, worse, the lock on its store, and every later
// resume of that thread fails on the lock. So the worker records who runs each
// store, and a start that finds the store held by a runtime whose worker is gone
// ends that runtime first. The record states the runtime's process id AND its
// start time, because a process id alone can name an unrelated process after a
// reboot.

// Launch limits.
const (
	// launchAttempts is how many ports one start tries.
	launchAttempts = 3
	// healthPollFirst and healthPollMax pace the readiness poll. The runtime
	// answers /health within a few hundred milliseconds of its listening line.
	healthPollFirst = 20 * time.Millisecond
	healthPollMax   = 500 * time.Millisecond
	// orphanExitWait is how long a start waits for an orphaned runtime to release
	// its store after the worker ended it, and orphanExitPoll paces that wait.
	orphanExitWait = 5 * time.Second
	orphanExitPoll = 20 * time.Millisecond
)

// healthTimerTag labels the readiness poll's timer for a test's clock trap.
const healthTimerTag = "codewhale-health"

// orphanTimerTag labels the orphan wait's timer for a test's clock trap.
const orphanTimerTag = "codewhale-orphan-exit"

// ownerFileName is the ownership record inside a store directory, beside the
// runtime's own `runtime/` directory.
const ownerFileName = "leapmux-owner.json"

// storeOwner records which process runs a store, and which worker started it.
type storeOwner struct {
	RuntimePID        int32 `json:"runtime_pid"`
	RuntimeCreateTime int64 `json:"runtime_create_time_ms"`
	Port              int   `json:"port"`
	WorkerPID         int32 `json:"worker_pid"`
	WorkerCreateTime  int64 `json:"worker_create_time_ms"`
}

// errStoreHeldByLiveWorker reports a store that another running worker owns.
var errStoreHeldByLiveWorker = errors.New("this Codewhale session is open in another LeapMux worker on this machine; close it there first")

// runtimeLaunch is what launchRuntime needs to start one process.
type runtimeLaunch struct {
	opts  agent.Options
	spec  shellwrap.Spec
	store codewhaleStore
	token string
	clock quartz.Clock
}

// launchedRuntime is one runtime that answers its health route.
type launchedRuntime struct {
	agent    *Agent
	endpoint *providerkit.HTTPEndpoint
}

// launchRuntime starts the runtime on a reserved port, and retries on a fresh
// port when another process took the first one.
func launchRuntime(ctx context.Context, sink agent.ProviderServices, l runtimeLaunch) (*launchedRuntime, error) {
	var lastErr error
	for attempt := 0; attempt < launchAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if attempt > 0 {
			slog.Warn("codewhale runtime lost its reserved port; retrying on another", "agent_id", l.opts.AgentID, "attempt", attempt+1)
		}
		launched, err := launchRuntimeOnce(ctx, sink, l)
		if err == nil {
			return launched, nil
		}
		lastErr = err
		if !errors.Is(err, errPortTaken) {
			return nil, err
		}
	}
	return nil, lastErr
}

// errPortTaken reports a runtime that could not bind its reserved port.
var errPortTaken = errors.New("another process took the reserved port")

// launchRuntimeOnce starts one runtime process and waits for it to answer.
func launchRuntimeOnce(ctx context.Context, sink agent.ProviderServices, l runtimeLaunch) (*launchedRuntime, error) {
	const startPhase = "runtime start"
	registration := Registration()
	port, err := providerkit.ReserveLoopbackPort()
	if err != nil {
		return nil, err
	}
	processCtx, cancel := context.WithCancel(ctx)
	prepared, err := launch.Wrap(processCtx, shellwrap.WrapSpec{
		Shell:      l.opts.Shell,
		LoginShell: l.opts.LoginShell,
		Launch:     l.spec,
		BaseArgs:   []string{"app-server", "--http", "--host", "127.0.0.1", "--port", strconv.Itoa(port)},
		WorkingDir: l.opts.WorkingDir,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = runtimeEnv(cmd.Environ(), l.opts, l.store, l.token)

	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, err
	}
	stdout, stderr := pipes.Stdout(), pipes.Stderr()
	a := newAgent(l.opts, sink, l.clock)
	a.Process = providerkit.NewProcess(l.opts, providerkit.ProcessLaunch{ProviderName: codewhaleProviderName, ShutdownGrace: registration.ShutdownGrace}, pipes, processCtx, cancel)
	a.stopProcess = cancel
	a.store = l.store
	a.children = newCodewhaleChildren(processCtx)
	if err := a.StartCmd(); err != nil {
		return nil, err
	}
	a.DrainStderr(stderr)

	waiter := providerkit.NewListenWaiter(listeningLinePattern)
	go a.ReadLines(a.NewOutputScanner(stdout), func(line []byte) {
		if !waiter.Observe(line) {
			slog.Debug("codewhale runtime stdout", "agent_id", a.AgentID(), "line", shortText(string(line), 200))
		}
	})

	fail := func(phase string, err error) (*launchedRuntime, error) {
		a.Stop()
		_ = a.Wait()
		cause := a.FinalizeStartupCause(err)
		if errors.Is(cause, shellwrap.ErrNoCandidate) {
			return nil, a.FormatStartupError(phase, cause)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, a.FormatStartupError(phase, ctxErr)
		}
		var exit *exec.ExitError
		bindAddress := fmt.Sprintf("%s 127.0.0.1:%d:", bindFailureText, port)
		if phase == startPhase && a.Ready() && errors.As(cause, &exit) && exit.ExitCode() > 0 &&
			strings.Contains(a.Stderr(), bindAddress) {
			cause = fmt.Errorf("%w (%w)", errPortTaken, cause)
		}
		return nil, a.FormatStartupError(phase, cause)
	}

	timeout := l.opts.EffectiveStartupTimeout()
	address, err := waiter.Wait(ctx, a.Clock(), a.ProcessDone(), timeout)
	if err != nil {
		return fail(startPhase, err)
	}
	endpoint, err := providerkit.NewHTTPEndpoint(address, providerkit.BearerAuth(l.token))
	if err != nil {
		return fail("runtime address", err)
	}
	a.endpoint = endpoint
	if err := a.waitHealthy(ctx, timeout); err != nil {
		return fail("runtime health", err)
	}
	if identity, ok := runtimeListenerIdentity(ctx, a, port); ok {
		recordStoreOwner(l.store, identity, port)
	} else {
		slog.Debug("the Codewhale runtime listener has no verified owner", "agent_id", l.opts.AgentID, "port", port)
	}
	return &launchedRuntime{agent: a, endpoint: endpoint}, nil
}

// A forwarding shell or Node launcher can have the same arguments as the
// runtime. Verify ownership of the listener among this launch's processes.
func runtimeListenerIdentity(ctx context.Context, a *Agent, port int) (procutil.ProcessIdentity, bool) {
	identities, err := a.ObserveProcessTree(ctx)
	if err != nil {
		slog.Debug("observe the Codewhale runtime tree", "agent_id", a.AgentID(), "error", err)
	}
	if runtime.GOOS == "windows" {
		return runtimeListenerFromSnapshot(ctx, identities, port, gopsnet.ConnectionsWithContext)
	}
	var listener procutil.ProcessIdentity
	for _, identity := range identities {
		if !identity.Runs() {
			continue
		}
		connections, err := gopsnet.ConnectionsPidWithContext(ctx, "tcp", int32(identity.PID))
		if err != nil {
			continue
		}
		ownsListener := slices.ContainsFunc(connections, func(connection gopsnet.ConnectionStat) bool {
			return isRuntimeListener(connection, port)
		})
		if !ownsListener || !identity.Runs() {
			continue
		}
		if !listener.IsZero() {
			return procutil.ProcessIdentity{}, false
		}
		listener = identity
	}
	return listener, !listener.IsZero()
}

func isRuntimeListener(connection gopsnet.ConnectionStat, port int) bool {
	return connection.Status == "LISTEN" && connection.Laddr.IP == "127.0.0.1" && int(connection.Laddr.Port) == port
}

func runtimeListenerFromSnapshot(ctx context.Context, identities []procutil.ProcessIdentity, port int, readConnections func(context.Context, string) ([]gopsnet.ConnectionStat, error)) (procutil.ProcessIdentity, bool) {
	live := make(map[int32]procutil.ProcessIdentity, len(identities))
	for _, identity := range identities {
		if identity.Runs() {
			live[int32(identity.PID)] = identity
		}
	}
	if len(live) == 0 || ctx.Err() != nil {
		return procutil.ProcessIdentity{}, false
	}
	// On Windows a PID-filtered query still reads the whole TCP table.
	connections, err := readConnections(ctx, "tcp4")
	if err != nil || ctx.Err() != nil {
		return procutil.ProcessIdentity{}, false
	}
	var listener procutil.ProcessIdentity
	for _, connection := range connections {
		if !isRuntimeListener(connection, port) {
			continue
		}
		identity := live[connection.Pid]
		if !identity.Runs() {
			continue
		}
		if !listener.IsZero() && listener != identity {
			return procutil.ProcessIdentity{}, false
		}
		listener = identity
	}
	if ctx.Err() != nil || !listener.Runs() {
		return procutil.ProcessIdentity{}, false
	}
	return listener, true
}

// runtimeEnv builds the runtime's environment.
//
// Pin the token and store paths after the final environment merge.
// An inherited runtime directory must not move the store that LeapMux reads.
// The store's own home keeps this runtime out of the coordination state of the
// configured home, which serves one daemon at a time.
// Adaptive routing supplies immutable native output files and their ownership sidecars.
func runtimeEnv(env []string, opts agent.Options, store codewhaleStore, token string) []string {
	env = providerkit.FinalizeAgentEnv(env, opts)
	// The runtime still reads the DeepSeek-era aliases of every CODEWHALE_
	// variable, and one of them decides its route: an inherited
	// DEEPSEEK_BASE_URL silently overrides the configured endpoint and voids
	// the provider catalog's endpoint fingerprint, so a model's capabilities
	// read as unknown and image turns refuse. The worker owns the whole route
	// through its configuration file and the pinned variables below, so an
	// ambient alias -- another tool's export, or another provider's value in a
	// shared environment -- must never reach the runtime.
	env = envutil.StripByPrefix(env, "DEEPSEEK_")
	// startWith validates this choice. Auto leaves native configuration intact.
	// The native thread and turn APIs expose no verbosity field, so a change restarts this process.
	if style := opts.Get(OptionOutputStyle); style != "" && style != codewhaleOutputStyleGroup.GetDefaultValue() {
		env = envutil.PinEnv(env, "CODEWHALE_VERBOSITY="+style)
	}
	return envutil.PinEnv(env,
		envRuntimeToken+"="+token,
		envTasksDir+"="+store.tasksDir(),
		envRuntimeDir+"="+store.runtimeDir(),
		envHome+"="+store.runtimeHome(),
		"CODEWHALE_ADAPTIVE_OUTPUT_ROUTING=1",
	)
}

// waitHealthy polls /health until the runtime answers, the process exits, or
// the timeout passes. The listening line comes before the server serves, so a
// request can arrive first.
func (a *Agent) waitHealthy(ctx context.Context, timeout time.Duration) error {
	deadline := a.clock.Now().Add(timeout)
	delay := healthPollFirst
	for {
		requestCtx, cancel := context.WithTimeout(ctx, a.APITimeout())
		err := a.endpoint.Do(requestCtx, http.MethodGet, routeHealth, nil, nil)
		cancel()
		if err == nil {
			return nil
		}
		if a.processExited() {
			return providerkit.ErrServerExited
		}
		if !a.clock.Now().Before(deadline) {
			return fmt.Errorf("the runtime did not answer %s within %s: %w", routeHealth, timeout, err)
		}
		timer := a.clock.NewTimer(delay, healthTimerTag)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-a.ProcessDone():
			timer.Stop()
			return providerkit.ErrServerExited
		}
		delay = min(delay*2, healthPollMax)
	}
}

// --- ownership ---

// processIdentity reads a process's start time, which pairs with its id to
// identify it across a reboot.
func processIdentity(ctx context.Context, pid int32) (createTime int64, ok bool) {
	proc, err := process.NewProcessWithContext(ctx, pid)
	if err != nil {
		return 0, false
	}
	created, err := proc.CreateTimeWithContext(ctx)
	if err != nil {
		return 0, false
	}
	return created, true
}

// recordStoreOwner writes the store's ownership record. A failure is logged and
// otherwise ignored: the record only helps a later start reclaim an orphan.
func recordStoreOwner(store codewhaleStore, runtimeIdentity procutil.ProcessIdentity, port int) {
	ctx := context.Background()
	owner := storeOwner{RuntimePID: int32(runtimeIdentity.PID), RuntimeCreateTime: runtimeIdentity.StartTime, Port: port, WorkerPID: int32(os.Getpid())}
	owner.WorkerCreateTime, _ = processIdentity(ctx, owner.WorkerPID)
	encoded, err := json.Marshal(owner)
	if err != nil {
		return
	}
	path := filepath.Join(store.dir, ownerFileName)
	temp := path + ".tmp"
	if err := os.WriteFile(temp, encoded, 0o600); err != nil {
		slog.Debug("codewhale write the store owner", "store", store.dir, "error", err)
		return
	}
	if err := os.Rename(temp, path); err != nil {
		slog.Debug("codewhale write the store owner", "store", store.dir, "error", err)
	}
}

// processMatches reports whether pid still runs the process that the record
// states: the same start time, and for a runtime the same command line.
func processMatches(ctx context.Context, pid int32, createTime int64, port int) bool {
	if pid <= 0 || createTime == 0 {
		return false
	}
	proc, err := process.NewProcessWithContext(ctx, pid)
	if err != nil {
		return false
	}
	created, err := proc.CreateTimeWithContext(ctx)
	if err != nil || created != createTime {
		return false
	}
	if port == 0 {
		return true
	}
	args, err := proc.CmdlineSliceWithContext(ctx)
	if err != nil {
		return false
	}
	return slices.Contains(args, "app-server") && slices.Contains(args, strconv.Itoa(port))
}

// reclaimStore ends a runtime that an earlier worker left running on this
// store. It refuses when the worker that started that runtime still runs.
func reclaimStore(ctx context.Context, store codewhaleStore, clock quartz.Clock) error {
	if err := reclaimStoreWithStop(ctx, store, clock, stopOrphanRuntime); err != nil {
		return err
	}
	return retireDeadNativeReceipt(ctx, store)
}

// stopOrphanRuntime retains the verified creation identity while it captures descendants.
func stopOrphanRuntime(identity procutil.ProcessIdentity) error {
	if !identity.Runs() {
		return nil
	}
	owner, err := procutil.OwnStartedProcess(identity)
	if err != nil {
		if !identity.Runs() {
			return nil
		}
		return err
	}
	return owner.Terminate()
}

// reclaimStoreWithStop accepts one stop operation for deterministic refusal tests.
func reclaimStoreWithStop(ctx context.Context, store codewhaleStore, clock quartz.Clock, stop func(procutil.ProcessIdentity) error) error {
	path := filepath.Join(store.dir, ownerFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var owner storeOwner
	if json.Unmarshal(data, &owner) != nil {
		return nil
	}
	if !processMatches(ctx, owner.RuntimePID, owner.RuntimeCreateTime, owner.Port) {
		return nil
	}
	if owner.WorkerPID != int32(os.Getpid()) && processMatches(ctx, owner.WorkerPID, owner.WorkerCreateTime, 0) {
		return errStoreHeldByLiveWorker
	}
	if owner.WorkerPID == int32(os.Getpid()) {
		// This worker runs it: another agent of this worker has the session open.
		// The native receipt check refuses the live owner before startup.
		return nil
	}
	slog.Warn("codewhale ending a runtime that an earlier worker left on its store", "store", store.dir, "pid", owner.RuntimePID)
	identity := procutil.ProcessIdentity{PID: int(owner.RuntimePID), StartTime: owner.RuntimeCreateTime}
	if err := stop(identity); err != nil {
		return fmt.Errorf("end the orphaned Codewhale runtime %d: %w", owner.RuntimePID, err)
	}
	deadline := clock.Now().Add(orphanExitWait)
	for {
		if !processMatches(ctx, owner.RuntimePID, owner.RuntimeCreateTime, owner.Port) {
			return nil
		}
		if !clock.Now().Before(deadline) {
			return fmt.Errorf("the orphaned Codewhale runtime %d did not exit", owner.RuntimePID)
		}
		timer := clock.NewTimer(orphanExitPoll, orphanTimerTag)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}
