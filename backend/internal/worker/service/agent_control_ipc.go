package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// tabKind is the kind of tab a control-IPC token belongs to. It carries both
// halves of what a mint needs -- the wire token the factory stamps into the
// socket path, and the cleanup registry the tab's teardown reads -- so a caller
// cannot hand one kind's name to the other kind's registry.
type tabKind string

const (
	tabKindAgent    tabKind = "agent"
	tabKindTerminal tabKind = "terminal"
)

// cleanupsFor answers which registry holds this kind's per-tab cleanups.
func (svc *Service) cleanupsFor(kind tabKind) *cleanupRegistry {
	if kind == tabKindTerminal {
		return &svc.terminalCleanups
	}
	return &svc.agentCleanups
}

// remintControlIPC retires the previous spawn's LEAPMUX_CONTROL_* token and
// mints a fresh one, for a relaunch of a tab whose row already exists. It
// returns the env vars the new process must carry and whether a cleanup is now
// registered under tabID.
//
// **The old token is retired FIRST.** controlipc.SocketURL keeps the URL stable
// for the same tab in a Worker's socket directory, so the relaunch's path is the
// one the previous spawn is still listening on -- and locallisten refuses a
// path whose socket answers a dial ("... is already in use"). Minting first
// therefore fails EVERY relaunch inside one worker process, degradably: the
// factory error is not ErrMissingIdentity, so the tab starts with no
// LEAPMUX_CONTROL_* at all and `leapmux control` inside it reports "socket not
// configured". A stale socket file left by a DEAD worker process is not this
// case -- locallisten unlinks one whose dial is refused.
//
// That order had a price, which HoldDelegation now pays off. The retire runs the
// previous spawn's cleanup, which releases the per-user delegation; for a user
// whose only live spawn is this one the reference count reached zero, so the
// release revoked the hub token through a blocking call and the next hub-bound
// call from the tab minted a fresh one. Holding one reference across the swap
// keeps the count off zero, so a relaunch costs no hub round trip -- and a mint
// that FAILS still lands at zero and revokes, which is correct, because no spawn
// is left to use the token.
//
// Retiring first opens the window a concurrent close can land in, which is why
// cleanupRegistry.replace does both halves at once: it claims tabID as it
// retires, so a close that arrives during the mint leaves a mark and register
// then retires the fresh resource immediately instead of storing a cleanup
// nobody would ever run. abandonClaim clears the claim when the factory hands
// back no cleanup, so a degraded mint cannot strand one and make the NEXT close
// a silent no-op.
func (svc *Service) remintControlIPC(
	kind tabKind, tabID, phase string, owner userid.UserID,
	launchID string,
	call func() ([]string, func(), error),
) (envs []string, owned bool, err error) {
	if svc.ControlIPC == nil {
		return nil, false, nil
	}
	reg := svc.cleanupsFor(kind)
	// Hold the owner's delegation across the whole swap. The retire below
	// releases the previous spawn's reference, and for a user whose only live
	// spawn is this one that reaches zero, which revokes the hub token through a
	// blocking call and makes the next call from the tab mint a fresh one. One
	// reference held here keeps the count off zero, so the retire costs nothing
	// and a failed mint still lands at zero and revokes, as it should.
	if release := svc.ControlIPC.HoldDelegation(owner); release != nil {
		defer release()
	}
	reg.replace(tabID)

	// The registry sees this mint through the same seam the open paths use, so
	// `owned` means the same thing on both: the registry STORED the cleanup.
	// register declines to store -- and retires the resource on the spot --
	// when it finds the mark a real close left.
	//
	// registered tracks whether register ran at all, which `owned` cannot say on
	// its own. A factory that hands back no cleanup never reaches it, and the
	// claim replace took must then be abandoned: leaving it makes the NEXT close
	// a silent no-op that marks the tab instead of retiring anything.
	registered := false
	envs, owned, err = svc.spawnControlIPC(string(kind), tabID, phase, func(id string, fn func()) bool {
		registered = true
		return reg.registerResource(id, controlIPCResource{cleanup: fn, launchID: launchID})
	}, call)
	if !registered {
		reg.abandonClaim(tabID)
	}
	if err != nil {
		return nil, owned, err
	}
	return envs, owned, nil
}

// remintAgentControlIPC is remintControlIPC for an agent relaunch. It returns
// the env vars the new process must carry, or nil when remote control is
// disabled or the factory failed degradably.
//
// It takes the LAUNCH OPTIONS rather than the agent id, the working directory
// and the provider as three parameters, so the socket it mints is scoped to
// exactly the process that is about to carry it. Three loose primitives let a
// caller pair one agent's id with another row's working directory, and every
// caller builds these options through baseAgentOptions anyway.
//
// Every relaunch needs this, because the open path's env vars are a LOCAL in
// the OpenAgent handler and nothing keeps a copy. Without it the relaunch paths
// -- resume, /clear, a settings change the CLI only honors on a fresh launch, a
// plan execution, and the startup-window relaunch -- all produced a process
// with no LEAPMUX_CONTROL_* at all, so `leapmux control` inside that agent
// reported "socket not configured" and every cross-agent call from it failed.
// That is the whole capability the boot-time resume sweep exists to restore.
//
// The user is the worker's registrant. Every agent handler is registered
// ownerOnly, so the caller id the open path passes IS this value; the relaunch
// paths have no caller at all, and this is the only authority available to
// them. A zero owner therefore fails the relaunch rather than starting the
// agent as nobody -- see spawnControlIPC, whose ErrMissingIdentity rule this
// inherits.
//
// No deferred retire, unlike the terminal restart: an agent whose relaunch
// fails keeps its tab open and retries on the next message, and that retry
// re-mints through here, which retires this token. The registered cleanup is
// the tab's CURRENT socket either way.
//
// One consequence of retiring first is worth stating, because the order that
// forces it is not negotiable. applySettingsViaRestart is the one caller that
// still has a LIVE process when it calls this -- restartAgentLocked stops it
// afterwards -- so an ErrMissingIdentity here leaves that process running with
// a socket that no longer answers. The caller reports the failure and keeps the
// agent on its current settings; the next relaunch mints again.
func (svc *Service) remintAgentControlIPC(opts agent.Options, phase string) ([]string, error) {
	envs, _, err := svc.mintAgentControlResource(opts, phase, restartRegistration{svc.RegisteredBy(), svc.WorkerID})
	return envs, err
}

const failoverControlAncestryKey = "failover:control-ancestry"

func (svc *Service) mintAgentControlResource(opts agent.Options, phase string, registration restartRegistration) ([]string, bool, error) {
	launchID := id.Generate()
	var resumeAuthority ResumeAuthority
	if opts.ResumeOutput != nil {
		resumeAuthority = opts.ResumeOutput
	}
	return svc.remintControlIPC(tabKindAgent, opts.AgentID, phase, registration.owner, launchID, func() ([]string, func(), error) {
		return svc.spawnAgentControlSocket(AgentSpawnInfo{
			UserID: registration.owner, WorkerID: registration.workerID, TabID: opts.AgentID,
			WorkingDir: opts.WorkingDir, ControlLaunchID: launchID, ResumeAuthority: resumeAuthority,
		})
	})
}

// The failover transfer holds the same lock through its durable ancestry
// rewrite and live token update. A mint reads that ancestry under the lock.
func (svc *Service) spawnAgentControlSocket(info AgentSpawnInfo) ([]string, func(), error) {
	unlock := svc.creations.lock(creationKey{info.UserID.String(), failoverControlAncestryKey})
	defer unlock()
	row, err := svc.Queries.GetAgentByID(bgCtx(), info.TabID)
	if err != nil {
		return nil, nil, fmt.Errorf("read the agent of a control token: %w", err)
	}
	saved := agentSpawnInfo(row)
	info.AgentProvider, info.Agents = saved.AgentProvider, saved.Agents
	return svc.ControlIPC.AgentSpawning(info)
}

func (svc *Service) spawnTerminalControlSocket(info TerminalSpawnInfo) ([]string, func(), error) {
	unlock := svc.creations.lock(creationKey{info.UserID.String(), failoverControlAncestryKey})
	defer unlock()

	openers := info.Agents
	if !info.IsQuake {
		row, err := svc.Queries.GetTerminal(bgCtx(), info.TabID)
		if err != nil {
			return nil, nil, fmt.Errorf("read the terminal of a control token: %w", err)
		}
		openers = row.OpenedByAgents
	}
	commandAgents := info.commandAgents
	if info.IsQuake {
		commandAgents, openers = openers, nil
	}
	agents, err := svc.resolveControlCallerAgents(info.UserID, commandAgents)
	if err != nil {
		return nil, nil, err
	}
	info.Agents = terminalControlAgents(agents, openers)
	return svc.ControlIPC.TerminalSpawning(info)
}

// The request that chose a command can arrive just before its caller's
// ancestry changes. Keep remote callers and resolve locally retired callers.
func (svc *Service) resolveControlCallerAgents(owner userid.UserID, callers []channel.CallingAgent) ([]channel.CallingAgent, error) {
	if len(callers) == 0 {
		return nil, nil
	}
	agents := make([]channel.CallingAgent, 0, len(callers))
	for _, caller := range callers {
		row, err := svc.getAgentByID(bgCtx(), caller.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && row.ReplacedByAgentID != "" {
			row, err = svc.liveAgentAttempt(bgCtx(), owner, row)
			if err != nil {
				return nil, err
			}
			caller = channel.CallingAgent{ID: row.ID, Provider: row.AgentProvider}
		}
		agents = append(agents, caller)
	}
	return agents, nil
}

// agentLauncher is the shape of the ways a relaunch reaches a process:
// The service can wrap a manager launcher to verify a saved destination or stop
// a previous process before dispatch.
type agentLauncher func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error)

// startPriority states who owns a cold start. It decides whether the spawn uses
// the startup permit pool and whether the caller joins an existing startup.
//
// It is a type rather than a bare bool so each ensureAgentRunning call states
// whether a request, a queue drain, or the resume sweep owns the start.
type startPriority int

const (
	// interactiveStart serves a synchronous control request. It takes no permit.
	// Its join wait stays inside the API budget of the waiting client.
	interactiveStart startPriority = iota
	// queuedStart serves a durable input from the queue's drain goroutine. It
	// takes no permit. Its caller already returned, so it can use the process
	// startup budget without extending an API request.
	queuedStart
	// backgroundStart is a spawn nobody is waiting on. It draws on the permit
	// pool, so the boot sweep cannot run more handshakes at once than the
	// machine was configured for.
	backgroundStart
)

// launcher selects whether the cold start uses the manager's permit pool.
func (p startPriority) launcher(svc *Service, destination *directoryGuards) agentLauncher {
	start := svc.agentLauncher()
	if p == backgroundStart {
		start = svc.backgroundAgentLauncher()
	}
	return svc.guardedAgentLauncher(destination, start)
}

// joinsInFlightStartup answers whether this priority WAITS for a startup that
// already holds the agent, instead of refusing at once.
//
// A request and a queue drain wait. The resume sweep has nothing to lose: the
// startup it finds produces the process that the sweep wants. A sweep worker
// that waited would also delay shutdown.
func (p startPriority) joinsInFlightStartup() bool {
	return p != backgroundStart
}

// inFlightStartupLimit returns how long this caller can join an existing
// startup. A queue drain has no waiting API request, so it uses the process
// budget. A synchronous control request uses the API budget.
func (p startPriority) inFlightStartupLimit(svc *Service) time.Duration {
	if p == queuedStart {
		return svc.agentStartupTimeout()
	}
	return svc.agentAPITimeout()
}

// mintAndLaunch mints the relaunch's control socket, hands the env vars to the
// launch options, and starts the process. It returns the provider's confirmed
// settings, or the first error of the two steps.
//
// Every relaunch path goes through it, so the three-step shape -- mint, thread
// ExtraEnv, launch only when the mint succeeded -- is written once. Four call
// sites each re-deriving it is how one of them comes to skip a step: the
// startup-window relaunch did exactly that and inherited the previous spawn's
// socket.
//
// A failed mint returns before the launch, so the caller's failure branch
// handles both errors identically. That matters most for the paths that stopped
// the old process first: a relaunch that started a process with no remote
// control would report success and leave the user with an agent whose
// `leapmux control` fails for a reason nothing names.
func (svc *Service) mintAndLaunch(
	ctx context.Context,
	phase string,
	opts agent.Options,
	sink agent.ProviderServices,
	launch agentLauncher,
) (map[string]string, error) {
	confirmed, _, err := svc.mintAndLaunchReportingStep(ctx, phase, opts, sink, launch, nil)
	return confirmed, err
}

// mintAndLaunchReportingStep is mintAndLaunch for a caller that must tell the
// two failures apart, and it reports whether the LAUNCH ran.
//
// Automatic callers can mint before stopping a live process. Manual
// restart stops first and requires ownership of the replacement socket.
func (svc *Service) mintAndLaunchReportingStep(
	ctx context.Context,
	phase string,
	opts agent.Options,
	sink agent.ProviderServices,
	launch agentLauncher,
	required *restartRegistration,
) (confirmed map[string]string, launched bool, err error) {
	var remoteEnvs []string
	if required != nil {
		// Pin the token to the admitted account. A mint can wait on IPC,
		// so check the registration on both sides without locking over I/O.
		if err = required.verify(svc); err != nil {
			return nil, false, err
		}
		var owned bool
		remoteEnvs, owned, err = svc.mintAgentControlResource(opts, phase, *required)
		if err == nil {
			err = required.verify(svc)
		}
		if err == nil && svc.ControlIPC != nil && !owned {
			return nil, false, errors.New("the Worker could not create a control socket for the replacement")
		}
	} else {
		remoteEnvs, err = svc.remintAgentControlIPC(opts, phase)
	}
	if err != nil {
		return nil, false, err
	}
	opts.ExtraEnv = remoteEnvs
	confirmed, err = launch(ctx, opts, sink)
	return confirmed, true, err
}
