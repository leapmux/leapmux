package antigravity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

const antigravityStopSignal = syscall.SIGTERM

// ProbeCatalog launches `agy acp`, discovers the language server and loads the
// live model catalog, then stops without starting a persistent cascade.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, capability, _, err := connectAntigravity(ctx, opts, services)
	if err != nil {
		var signIn leapmuxv1.AgentSignInState
		if errors.Is(err, errAntigravitySignIn) {
			signIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
		}
		return agent.CatalogProbe{SignIn: signIn}, err
	}
	defer func() {
		a.Stop()
		_ = a.Wait()
	}()
	a.Mu.Lock()
	a.autoSettingsPath = capability.path
	a.swarmPath = capability.swarmPath
	a.Mu.Unlock()
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
	}, nil
}

func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("Antigravity CLI side questions require an isolated launch without resume, fork, additional directories, or a login shell") //nolint:staticcheck // The name of a product.
		}
	}
	swarm := opts.Get(contracts.AntigravityOptionSwarmMode)
	if swarm != "" && swarm != "false" && swarm != "true" {
		return nil, errors.New("invalid Antigravity Swarm setting")
	}
	mode := opts.PermissionMode()
	if mode != "" && !validAntigravityMode(mode) {
		return nil, fmt.Errorf("permission mode %q is not valid for Antigravity", mode)
	}
	a, capability, fail, err := connectAntigravity(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	if mode == contracts.AntigravityModeAuto {
		if capability.err != nil {
			return nil, fail("permission mode", capability.err)
		}
		if _, err := readAutoPermissionSettings(capability.path); err != nil {
			return nil, fail("permission mode", fmt.Errorf("%w: %w", agent.ErrPermissionPresetUnavailable, err))
		}
	} else if capability.err != nil && !errors.Is(capability.err, agent.ErrPermissionPresetUnavailable) {
		slog.Warn("Antigravity could not confirm Auto availability", "agent_id", opts.AgentID, "error", capability.err)
	}
	a.Mu.Lock()
	a.autoSettingsPath = capability.path
	a.swarmPath = capability.swarmPath
	a.slashDiscoveryFailed = a.swarmPath == ""
	a.swarm = swarm == "true"
	if mode != "" {
		a.mode = mode
	}
	a.Mu.Unlock()
	resumeID := opts.Session.ResumeID()
	sessionID := resumeID
	if source := opts.Session.ForkID(); source != "" {
		sessionID, err = a.rpc.forkConversation(ctx, source)
		if err != nil {
			return nil, fail("fork session", err)
		}
	} else if sessionID == "" {
		sessionID, err = a.rpc.startCascade(ctx, a.workspaces)
		if err != nil {
			return nil, fail("session", err)
		}
	}
	hasHistory := opts.Session.IsResume() || opts.Session.IsFork()
	a.Mu.Lock()
	root := a.installRoot(sessionID, hasHistory)
	a.memoryStartText, a.memoryUnchecked = opts.MemoryStartText, opts.MemoryStartText != ""
	a.Mu.Unlock()
	if hasHistory {
		if err := a.seedStepCount(ctx, root); err != nil {
			if opts.Session.IsFork() {
				return nil, fail("fork step count", err)
			}
			return nil, fail("resume step count", providerkit.ResumeFailedError(resumeID, err))
		}
	}
	if !opts.SideQuestion {
		a.loadSlashCommands(ctx)
	}
	a.startCascadeStream(root)
	if err := a.waitForRoot(ctx, root, opts.EffectiveStartupTimeout()); err != nil {
		return nil, fail("event stream", err)
	}
	if resumeID != "" {
		a.adoptStoredSwarmWorkers(ctx, root)
	}
	a.sink.UpdateSessionID(sessionID)
	a.sink.BroadcastStatusActive(sessionID)
	a.PublishTurnActive()
	return a, nil
}

func connectAntigravity(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, autoCapability, func(string, error) error, error) {
	ctx, cancel := context.WithCancel(ctx)
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, autoCapability{}, nil, err
	}
	secret, err := providerkit.NewServerSecret()
	if err != nil {
		cancel()
		return nil, autoCapability{}, nil, err
	}
	if opts.AgentDirs == nil {
		cancel()
		return nil, autoCapability{}, nil, fmt.Errorf("antigravity requires the Worker's private agent directories")
	}
	directory, err := opts.AgentDirs.New(ctx, agentdir.Spec{Prefix: "antigravity"})
	if err != nil {
		cancel()
		return nil, autoCapability{}, nil, err
	}
	logPath := filepath.Join(directory.Path(), "acp.log")
	baseArgs := make([]string, 0, 2+len(opts.AdditionalDirs)*2)
	baseArgs = append(baseArgs, "acp", "--log-file="+logPath)
	for _, dir := range opts.AdditionalDirs {
		baseArgs = append(baseArgs, "--add-dir", dir)
	}
	// agy 1.6 authenticates every local RPC, including discovery and streams.
	// Pin the private server token after the shell profile and on direct launch.
	pin := "ANTIGRAVITY_SERVER_CSRF_TOKEN=" + secret
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		SetEnv: []string{pin},
		Shell:  opts.Shell, LoginShell: opts.LoginShell, Launch: spec,
		BaseArgs: baseArgs, WorkingDir: opts.WorkingDir,
	})
	if err != nil {
		providerkit.RemoveAgentDir("antigravity", opts.AgentID, directory)
		cancel()
		return nil, autoCapability{}, nil, err
	}
	prepared.Cmd.Env = envutil.PinEnv(providerkit.FinalizeAgentEnv(prepared.Cmd.Environ(), opts), pin)

	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		providerkit.RemoveAgentDir("antigravity", opts.AgentID, directory)
		cancel()
		return nil, autoCapability{}, nil, err
	}
	a := newAgentState(sink, antigravityRPC{timeout: opts.EffectiveAPITimeout()}, opts.WorkingDir, quartz.NewReal())
	a.sideQuestion = opts.SideQuestion
	a.sideQuestionText = opts.SideQuestionText
	a.resumeOutput = opts.ResumeOutput
	a.JSONRPCProcess = providerkit.JSONRPCProcess{Process: providerkit.NewProcess(opts, providerkit.ProcessLaunch{
		ProviderName: "agy", ShutdownGrace: registration.ShutdownGrace,
		StopSignal: antigravityStopSignal,
	}, pipes, ctx, cancel)}
	a.agentDir = directory
	a.logPath = logPath
	a.homeDir = opts.HomeDir
	if a.homeDir == "" {
		a.homeDir, _ = os.UserHomeDir()
	}
	a.model = opts.Model()
	if a.model == "" {
		a.model = agent.DefaultModelSentinel
	}
	a.effort = opts.Effort()
	a.workspaces = resolveWorkspaces(opts.WorkingDir, opts.AdditionalDirs)
	a.streamCtx, a.streamCancel = context.WithCancel(ctx)
	if err := a.StartCmd(); err != nil {
		providerkit.RemoveAgentDir("antigravity", opts.AgentID, directory)
		cancel()
		return nil, autoCapability{}, nil, err
	}
	a.DrainStderr(pipes.Stderr())
	go a.ReadOutputLoop(a.NewOutputScanner(pipes.Stdout()), a.RefuseUnsupportedRequest)
	resumeID := opts.Session.ResumeID()
	fail := func(stage string, cause error) error {
		logTail := lastLogLines(logPath, 20)
		a.Stop()
		_ = a.Wait()
		cause = a.FinalizeStartupCause(cause)
		if resumeID != "" && !errors.Is(cause, errAntigravitySignIn) {
			return cause
		}
		if logTail != "" {
			cause = fmt.Errorf("%w\nLast Antigravity log lines:\n%s", cause, logTail)
		}
		return a.FormatStartupError(stage, cause)
	}
	if err := a.initializeACP(ctx); err != nil {
		return nil, autoCapability{}, nil, fail("initialize", err)
	}
	if err := a.bootstrapBackend(ctx); err != nil {
		return nil, autoCapability{}, nil, fail("session", err)
	}
	if err := a.discoverLSPort(ctx, opts.EffectiveStartupTimeout(), secret); err != nil {
		return nil, autoCapability{}, nil, fail("language server", err)
	}
	capability, catalogErr := a.probeAutoAndLoadCatalog(ctx)
	if catalogErr != nil {
		return nil, autoCapability{}, nil, fail("model catalog", catalogErr)
	}
	return a, capability, fail, nil
}

// autoCapability is the result of the Auto permission probe: the path of the
// Antigravity settings, or why Auto is unavailable.
type autoCapability struct {
	swarmPath string
	path      string
	err       error
}

// probeAutoAndLoadCatalog runs the Auto permission probe, then reads the model
// catalog. The order matters: agy sets its default model override, the variant
// that the Antigravity settings select, while it opens the probe's ACP session,
// and a new agent settles its level from that override (loadCatalog). A catalog
// read that overlaps the probe can report the language server's initial override
// instead. A probe that finds no sandbox opens no session, and the catalog then
// reports the initial override.
func (a *Agent) probeAutoAndLoadCatalog(ctx context.Context) (autoCapability, error) {
	caps := a.discoverCapabilities(ctx)
	return caps, a.loadCatalog()
}

func (a *Agent) seedStepCount(ctx context.Context, root *cascadeState) error {
	err := a.retryLanguageServerRead(ctx, func(ctx context.Context) error {
		count, err := a.rpc.readStepProjection(ctx, root.id, a.resumeOutput != nil && !a.resumeOutput.OutputAdmitted())
		if err != nil {
			return err
		}
		a.Mu.Lock()
		root.seededCount = count
		a.Mu.Unlock()
		return nil
	})
	if err == nil && a.resumeOutput != nil && !a.resumeOutput.OutputAdmitted() {
		return a.resumeOutput.Confirm(agent.ResumeProof{ExpectedID: root.id, ObservedID: root.id})
	}
	return err
}

func (a *Agent) waitForRoot(ctx context.Context, root *cascadeState, timeout time.Duration) error {
	timer := a.clock.NewTimer(timeout, antigravityStreamConnectTimerTag)
	defer timer.Stop(antigravityStreamConnectTimerTag)
	a.Mu.Lock()
	generationCtx := a.streamCtx
	a.Mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := generationCtx.Err(); err != nil {
			return err
		}
		a.Mu.Lock()
		pending, err := a.pendingStartupCascadeLocked(root)
		var connected <-chan struct{}
		if pending != nil {
			connected = pending.connected
		}
		a.Mu.Unlock()
		if err != nil {
			return err
		}
		if pending == nil {
			return nil
		}
		select {
		case <-connected:
		case <-a.ProcessDone():
			return providerkit.ErrServerExited
		case <-ctx.Done():
			return ctx.Err()
		case <-generationCtx.Done():
			return generationCtx.Err()
		case <-timer.C:
			return fmt.Errorf("the Antigravity runtime did not initialize the conversation and its subagents within %s", timeout)
		}
	}
}

func (a *Agent) pendingStartupCascadeLocked(root *cascadeState) (*cascadeState, error) {
	if !a.cascadeCurrentLocked(root) {
		return nil, agent.ErrInputSessionChanged
	}
	states := []*cascadeState{root}
	ids := make([]string, 0, len(a.cascades))
	for id, state := range a.cascades {
		if state != root {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		states = append(states, a.cascades[id])
	}
	for _, state := range states {
		if state.connectErr != nil {
			if state == root {
				return nil, state.connectErr
			}
			return nil, fmt.Errorf("the Antigravity subagent %s did not initialize: %w", state.id, state.connectErr)
		}
		select {
		case <-state.connected:
		default:
			return state, nil
		}
		for id, record := range state.childKeys {
			if record.awaitsOpenLocked() {
				return nil, fmt.Errorf("the Antigravity subagent %s did not initialize its session", id)
			}
		}
	}
	return nil, nil
}

func resolveWorkspaces(workingDir string, additionalDirs []string) []string {
	roots := make([]string, 0, 1+len(additionalDirs))
	seen := make(map[string]struct{}, 1+len(additionalDirs))
	add := func(dir string) {
		if dir == "" {
			return
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		if _, dup := seen[dir]; dup {
			return
		}
		seen[dir] = struct{}{}
		roots = append(roots, dir)
	}
	add(workingDir)
	for _, dir := range additionalDirs {
		add(dir)
	}
	return roots
}
