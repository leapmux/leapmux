package opencode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	openCodeDisableAutoUpdateEnv = "OPENCODE_DISABLE_AUTOUPDATE"
	openCodeMovePollTag          = "opencode-session-move-poll"
	openCodeMoveInitialBackoff   = 50 * time.Millisecond
	openCodeMoveMaxBackoff       = 500 * time.Millisecond
)

var openCodeListenPattern = regexp.MustCompile(`^\s*\{\s*"url"\s*:\s*"([^"\s]+)"\s*\}\s*$`)
var openCodeServeArgs = []string{"serve", "--stdio", "--hostname", "127.0.0.1", "--port", "0"}
var openCodeServerEnvKeys = []string{"OPENCODE_PASSWORD", "OPENCODE_SERVER_PASSWORD", "OPENCODE_CLIENT", "OPENCODE_PTY_HANDOFF"}
var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches `opencode serve --stdio`, loads the model and agent
// catalog, and stops without opening the SSE event stream or creating a session
// row in OpenCode's database.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (_ agent.CatalogProbe, retErr error) {
	a, stop, err := launchOpenCodeServer(ctx, opts, services)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer func() {
		waitErr := stop()
		if retErr != nil {
			retErr = errors.Join(a.FinalizeStartupCause(retErr), waitErr)
		}
	}()
	catalog, err := awaitOpenCodeCatalog(ctx, a.rpc, a.Clock(), opts.EffectiveStartupTimeout())
	if err != nil {
		return agent.CatalogProbe{}, a.FormatStartupError("model catalog", err)
	}
	return agent.CatalogProbe{
		OptionGroups: buildOpenCodeOptionGroups(catalog, catalog.defaultAgent, nil, "", permissionsGroup.GetDefaultValue()),
	}, nil
}

// Start opens the native stream before creating or restoring its root session.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (_ agent.Agent, retErr error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("OpenCode side questions require an isolated launch without resume, fork, additional directories, or a login shell")
		}
	}
	permissionMode, err := permissionModeFromOptions(opts.Options)
	if err != nil {
		return nil, err
	}
	a, stop, err := launchOpenCodeServer(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			waitErr := stop()
			retErr = errors.Join(a.FinalizeStartupCause(retErr), waitErr)
		}
	}()
	a.controls, err = newOpenCodeControls(ctx, a.rpc, a.requestRecovery)
	if err != nil {
		return nil, err
	}
	a.setPermissionMode(permissionMode)
	a.controls.setAutoApprove(permissionMode == contracts.OpenCodeNativePermissionModeAutoApprove)
	stream, err := startOpenCodeStream(ctx, openCodeStreamConfig{
		rpc: a.rpc, clock: a.Clock(), agentID: a.AgentID(), processDone: a.ProcessDone(),
		dispatch: a.acceptNativeEvent, restoreSessions: a.restoreStream,
	})
	if err != nil {
		return nil, err
	}
	a.Mu.Lock()
	a.stream = stream
	a.Mu.Unlock()
	a.streamWatchDone = make(chan struct{})
	go a.watchStream()
	if err := a.stream.awaitConnected(ctx, opts.EffectiveStartupTimeout()); err != nil {
		return nil, a.FormatStartupError("event stream", err)
	}
	requestedModel := ""
	if !opts.NewSessionDefaultOptionIDs[agent.OptionIDModel] {
		requestedModel = opts.Model()
	}
	catalog, err := awaitOpenCodeCatalogWithModel(ctx, a.rpc, a.Clock(), opts.EffectiveStartupTimeout(), requestedModel)
	if err != nil {
		return nil, a.FormatStartupError("model catalog", err)
	}
	a.Mu.Lock()
	a.catalog = catalog
	a.Mu.Unlock()
	info, effortSelection, err := a.openRootSession(ctx, opts)
	if err != nil {
		return nil, err
	}
	var (
		startupCommands        []agent.CommandEntry
		startupCommandsChanged bool
	)
	a.dispatch.Lock()
	run, err := a.newRun(info, a.sink)
	if err == nil {
		run.setEffortSelection(effortSelection)
		a.sink.AdoptNativeSession(info.ID)
		a.Mu.Lock()
		a.root = run
		a.runs[info.ID] = run
		a.Mu.Unlock()
		if opts.Session.IsResume() || opts.Session.IsFork() {
			current := run.SettingsSnapshot().SurfacedOptions
			changes := make(optionmap.Map)
			for _, key := range []string{agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPrimaryAgent} {
				if requested := opts.Get(key); requested != "" && requested != current[key] {
					changes[key] = requested
				}
			}
			if len(changes) > 0 && !run.UpdateSettings(changes).AppliedLive {
				err = errors.New("OpenCode could not apply the requested settings to the session")
			}
		}
		// On fork startup, seed pre-fork baseline message IDs and sync session
		// metadata/usage/controls without re-persisting pre-fork transcript rows
		// that the Worker already cloned into SQLite.
		if err == nil {
			if opts.Session.IsFork() {
				err = a.restoreForkBaselineLocked(ctx, run)
			} else {
				err = a.restoreRunLocked(ctx, run)
			}
		}
		if err == nil && !opts.SideQuestion {
			// The read runs under the dispatch lock, so no changed event of the
			// goal plugin can land between the read and its publication.
			a.restoreGoalOrLog(ctx)
			commands, loaded := loadOpenCodeLiveCommands(ctx, a.rpc)
			startupCommands, startupCommandsChanged = a.applyLiveCommands(commands, loaded)
			run.mu.Lock()
			if loaded {
				run.setLiveCommandsLocked(commands)
			} else {
				run.commandsLoaded = true
			}
			run.mu.Unlock()
		}
	}
	a.dispatch.Unlock()
	if err != nil {
		return nil, a.FormatStartupError("session restore", err)
	}
	if startupCommandsChanged && a.sink != nil {
		a.sink.NotifyCommandsChanged(startupCommands)
	}
	if !opts.SideQuestion {
		a.startUsageRefresh()
		a.requestUsageRefresh()
	}
	a.sink.PersistSettingsRefresh(a.SettingsSnapshot().SurfacedOptions)
	a.sink.BroadcastStatusActive(info.ID)
	return a, nil
}

// launchOpenCodeServer starts `opencode serve --stdio` and waits for its HTTP
// endpoint without opening the SSE stream or creating a session.
func launchOpenCodeServer(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, func() error, error) {
	ctx, cancel := context.WithCancel(ctx)
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	secret, err := providerkit.NewServerSecret()
	if err != nil {
		cancel()
		return nil, nil, err
	}
	pins := []string{"OPENCODE_PASSWORD=" + secret, "OPENCODE_CLIENT=leapmux", openCodeDisableAutoUpdateEnv + "=1"}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell: opts.Shell, LoginShell: opts.LoginShell, Launch: spec, WorkingDir: opts.WorkingDir,
		BaseArgs: openCodeServeArgs, StripEnvKeys: openCodeServerEnvKeys, SetEnv: pins,
	})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	cmd := prepared.Cmd
	cmd.Env = envutil.PinEnv(providerkit.FinalizeAgentEnv(cmd.Environ(), opts), pins...)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stdout, stderr := pipes.Stdout(), pipes.Stderr()
	a := &Agent{
		sink: agent.NewModelProgressResetSink(sink), rpc: openCodeRPC{timeout: opts.EffectiveAPITimeout()},
		runs: make(map[string]*openCodeRun), nativeCancel: cancel, usageRefresh: make(chan struct{}, 1),
		sideQuestion: opts.SideQuestion, sideQuestionText: opts.SideQuestionText,
	}
	a.Process = providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "opencode", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel)
	if err := a.StartCmd(); err != nil {
		cancel()
		return nil, nil, err
	}
	stop := func() error {
		a.Stop()
		return a.Wait()
	}
	a.DrainStderr(stderr)
	listener := providerkit.NewListenWaiter(openCodeListenPattern)
	go a.ReadLines(a.NewOutputScanner(stdout), func(line []byte) {
		if !listener.Observe(line) {
			slog.Debug("OpenCode emitted a non-readiness stdout line", "agent_id", a.AgentID(), "bytes", len(line))
		}
	})
	address, err := listener.Wait(ctx, a.Clock(), a.ProcessDone(), opts.EffectiveStartupTimeout())
	if err != nil {
		waitErr := stop()
		return nil, nil, errors.Join(a.FinalizeStartupCause(a.FormatStartupError("listen", err)), waitErr)
	}
	a.rpc.endpoint, err = providerkit.NewHTTPEndpoint(address, providerkit.BasicAuth("opencode", secret))
	if err != nil {
		waitErr := stop()
		return nil, nil, errors.Join(a.FinalizeStartupCause(a.FormatStartupError("listen", err)), waitErr)
	}
	return a, stop, nil
}

func openCodeSameDirectory(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return pathutil.SamePath(pathutil.Canonicalize(a), pathutil.Canonicalize(b))
}

func (a *Agent) moveForkedSession(ctx context.Context, sessionID, targetDir string, timeout time.Duration) (openCodeSessionInfo, error) {
	if err := a.rpc.moveSession(ctx, sessionID, targetDir); err != nil {
		return openCodeSessionInfo{}, err
	}
	clock := a.Clock()
	deadline := clock.Now().Add(timeout)
	delay := openCodeMoveInitialBackoff
	for {
		info, err := a.rpc.session(ctx, sessionID)
		if err != nil {
			return openCodeSessionInfo{}, err
		}
		if openCodeSameDirectory(info.Location.Directory, targetDir) {
			active, err := a.rpc.activeSessions(ctx)
			if err != nil {
				return openCodeSessionInfo{}, err
			}
			if !active[sessionID] {
				return info, nil
			}
		}
		remaining := deadline.Sub(clock.Now())
		if remaining <= 0 {
			return openCodeSessionInfo{}, fmt.Errorf("timed out waiting for OpenCode session %q to move to %q (current directory: %q)", sessionID, targetDir, info.Location.Directory)
		}
		timer := clock.NewTimer(min(delay, remaining), openCodeMovePollTag)
		select {
		case <-ctx.Done():
			timer.Stop()
			return openCodeSessionInfo{}, ctx.Err()
		case <-a.ProcessDone():
			timer.Stop()
			return openCodeSessionInfo{}, errors.New("OpenCode exited while moving the forked session")
		case <-timer.C:
		}
		delay = min(delay*2, openCodeMoveMaxBackoff)
	}
}

// openRootSession forks, resumes or creates the root session. A new session
// states the requested agent, model and effort in its create request, except a
// model that the agent's configuration gives the session anyway, and
// openRootSession returns the effort selection that the request applied
// (openCodeSessionRuntime.effortSelection): a chosen level, Auto, or "" when
// nobody chose an effort or the model lacks a default level. Start applies the
// stored settings to a forked or resumed session through UpdateSettings, which
// keeps the selection itself, so those sessions return "". A new session also
// gets its permission rules in the create request, and the restore of a forked or
// resumed session replaces them (restoreRunWithModeLocked).
func (a *Agent) openRootSession(ctx context.Context, opts agent.Options) (openCodeSessionInfo, string, error) {
	if err := opts.ValidateSessionSource(); err != nil {
		return openCodeSessionInfo{}, "", err
	}
	grants, err := openCodeDirectoryGrants(opts.AdditionalDirs)
	if err != nil {
		return openCodeSessionInfo{}, "", err
	}
	a.Mu.Lock()
	a.directoryGrants = grants
	a.Mu.Unlock()
	if forkID := opts.Session.ForkID(); forkID != "" {
		info, err := a.rpc.forkSession(ctx, forkID)
		if err != nil {
			return info, "", fmt.Errorf("fork OpenCode session %q: %w", forkID, err)
		}
		if opts.WorkingDir != "" && !openCodeSameDirectory(info.Location.Directory, opts.WorkingDir) {
			targetDir := filepath.Clean(opts.WorkingDir)
			info, err = a.moveForkedSession(ctx, info.ID, targetDir, opts.EffectiveStartupTimeout())
			if err != nil {
				return info, "", fmt.Errorf("move forked OpenCode session %q to %q: %w", info.ID, targetDir, err)
			}
		}
		return info, "", nil
	}
	if resumeID := opts.Session.ResumeID(); resumeID != "" {
		info, err := a.rpc.session(ctx, resumeID)
		if err != nil {
			return info, "", providerkit.ResumeFailedError(resumeID, err)
		}
		if info.ParentID != "" {
			return info, "", providerkit.ResumeFailedError(resumeID, errors.New("a native subagent must be opened through its owning conversation"))
		}
		if opts.ResumeOutput != nil {
			if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: resumeID, ObservedID: info.ID}); err != nil {
				return info, "", err
			}
		}
		return info, "", nil
	}
	request := openCodeSessionCreate{Location: &openCodeLocation{Directory: opts.WorkingDir}}
	primary := opts.Get(agent.OptionIDPrimaryAgent)
	if opts.NewSessionDefaultOptionIDs[agent.OptionIDPrimaryAgent] {
		primary = ""
	}
	if primary != "" {
		if !a.catalog.offersAgent(primary) {
			return openCodeSessionInfo{}, "", fmt.Errorf("OpenCode does not offer agent %q", primary)
		}
		request.Agent = primary
	}
	request.Permissions = replaceOwnRules(nil, a.ownPermissionRules(primary))
	if model := opts.Model(); model != "" {
		ref, found := a.catalog.modelRef(model)
		if !found && !opts.NewSessionDefaultOptionIDs[agent.OptionIDModel] {
			return openCodeSessionInfo{}, "", fmt.Errorf("OpenCode does not offer model %q", model)
		}
		// A session model overrides the agent's configured model and variant, so
		// a model that the agent's configuration gives the session anyway stays
		// out of the request. The session then inherits it and runs the
		// configured variant. A chosen effort below pins the model again.
		if found && !a.catalog.inheritsModel(primary, ref) {
			request.Model = &ref
		}
	}
	selection := ""
	if effort := opts.Effort(); effort != "" {
		ref, err := a.catalog.effectiveModel(request.Model, primary)
		if err != nil {
			return openCodeSessionInfo{}, "", err
		}
		switch {
		case effort == agent.EffortAuto:
			// Auto must not run the variant of the agent's configured model, which
			// a session without a model inherits. A session pinned to that model
			// without the variant runs the model's own default. Without such a
			// variant, the session keeps the inheritance.
			if a.catalog.offersEffortOption(openCodeModelKey(ref), agent.EffortAuto) {
				selection = agent.EffortAuto
				if pinned, ranVariant := openCodeAutoEffortModel(ref); ranVariant {
					request.Model = &pinned
				}
			}
		case !a.catalog.offersEffortOption(openCodeModelKey(ref), effort):
			if !opts.NewSessionDefaultOptionIDs[agent.OptionIDEffort] {
				return openCodeSessionInfo{}, "", fmt.Errorf("OpenCode does not offer effort %q for model %q", effort, openCodeModelKey(ref))
			}
		default:
			variant, valid := openCodeVariantFromOption(effort)
			if !valid {
				return openCodeSessionInfo{}, "", fmt.Errorf("the OpenCode effort %q has no native variant", effort)
			}
			ref.Variant = variant
			request.Model = &ref
			selection = effort
		}
	}
	info, err := a.rpc.createSession(ctx, request)
	return info, selection, err
}
