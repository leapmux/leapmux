package claude

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/validate"
)

// claudeSessionArgs creates a session ID or validates the stored resume/fork ID before it enters argv.
// Claude's --resume takes an optional value. A leading hyphen can become another flag,
// even when shell quoting keeps the value in one argv element.
// Validate here because session IDs from other providers can contain file paths.
// A corrupt resume or fork ID fails startup. It never starts a new session instead.
// It returns both the CLI flags and the active session ID that the process will own.
func claudeSessionArgs(session agent.SessionInit) ([]string, string, error) {
	if err := session.Validate(); err != nil {
		return nil, "", err
	}
	switch session.Kind {
	case agent.SessionInitFork:
		forkFromSessionID := session.ForkID()
		if err := validate.ValidateSessionID(forkFromSessionID); err != nil {
			return nil, "", fmt.Errorf("cannot fork Claude session %q: the source session ID is not a valid token: %w", forkFromSessionID, err)
		}
		newSessionID, err := uuid.NewRandom()
		if err != nil {
			return nil, "", fmt.Errorf("create forked Claude session ID: %w", err)
		}
		id := newSessionID.String()
		return []string{"--resume", forkFromSessionID, "--fork-session", "--session-id", id}, id, nil
	case agent.SessionInitResume:
		resumeSessionID := session.ResumeID()
		if err := validate.ValidateSessionID(resumeSessionID); err != nil {
			return nil, "", providerkit.ResumeFailedError(resumeSessionID,
				fmt.Errorf("the stored session ID is not a valid token: %w", err))
		}
		return []string{"--resume", resumeSessionID}, resumeSessionID, nil
	default:
		sessionID, err := uuid.NewRandom()
		if err != nil {
			return nil, "", fmt.Errorf("create Claude session ID: %w", err)
		}
		id := sessionID.String()
		return []string{"--session-id", id}, id, nil
	}
}

// claudeSessionStateEnv makes Claude Code publish its own turn state on the
// output stream, as `system`/`session_state_changed` frames carrying
// running / requires_action / idle.
//
// The CLI keeps the frames behind this variable, and the variable alone: it
// emits nothing without it, whatever the output format. The variable exists for
// clients whose "is it working" answer is a scan of the last message, which the
// trailing idle frame pins at "running" -- the exact heuristic this Worker
// replaced with the flag every provider publishes, so the frame is what this
// Worker wants and the reason to withhold it does not apply here.
//
// A CLI too old to know the variable ignores it and emits nothing. The output
// heuristic in armTurnFromOutput still covers that build, which is why both
// exist.
const claudeSessionStateEnv = "CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1"

// claudeDisableAutoUpdaterEnv turns off the auto-updater of Claude Code, which
// installs a newer release over the running one (`npm install -g`, `brew upgrade`
// or the native installer). Any truthy value does; a truthy
// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC and DISABLE_UPDATES do too, but they
// switch off more than the updater. Claude Code renders the updater only in its
// interactive UI, which this stream-json launch never starts; the variable
// reaches a `claude` that the agent's own tool starts. The shell wrapper states
// it after the user's profile.
const claudeDisableAutoUpdaterEnv = "DISABLE_AUTOUPDATER=1"

// claudePinnedEnv returns the variables that the shell wrapper states after the
// profile of the user, so the profile cannot replace them.
func claudePinnedEnv(opts agent.Options) []string {
	pinned := []string{claudeDisableAutoUpdaterEnv}
	if opts.SharedMemory {
		pinned = append(pinned, ownMemoryOff)
	}
	return pinned
}

// claudeAgentEnv builds the environment for one Claude Code launch, from the
// environment the worker inherited.
//
// It is a function, not a run of appends at the call site, so a test can state
// what the launch carries without a process. It takes the RAW inherited
// environment for the same reason: the strip and the assignment for one variable
// are one decision, and a call site that holds half of it puts that half out of
// reach of a test.
//
// The pins REPLACE an inherited value; they do not layer over it. A worker that
// a Claude Code session launched inherits each of these markers with the
// PARENT's value. `exec.Cmd` resolves a duplicate last-wins, so a layered pin
// still reaches the CLI with the right value, and leaves an environment that
// states two values for one variable. See envutil.PinEnv.
//
// CLAUDECODE cannot go through PinEnv. Its strip is unconditional and its
// assignment is not.
func claudeAgentEnv(environ []string, loginShell bool) []string {
	env := envutil.PinEnv(envutil.FilterEnv(environ, "CLAUDECODE"),
		"CLAUDE_CODE_ENTRYPOINT=cli", claudeSessionStateEnv)
	if loginShell {
		// Set CLAUDECODE=1 so the user's shell rc files can detect they are
		// being sourced inside Claude Code and skip conflicting aliases.
		// The inner command unsets it before invoking claude.
		env = append(env, "CLAUDECODE=1")
	}
	return env
}

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog spawns Claude Code, sends only the control-protocol `initialize`
// request to read the live model catalog, output styles, and fast-mode state,
// and exits without sending permission-mode, flag-settings, or settings-refresh
// mutations.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, cleanup, removeStagedTranscript, err := spawnClaude(ctx, opts, services)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer func() {
		cleanup()
		removeStagedTranscript()
	}()
	if err := a.initializeControl(ctx, opts); err != nil {
		return agent.CatalogProbe{}, a.FormatStartupError("", err)
	}
	return agent.CatalogProbe{OptionGroups: a.OptionGroups()}, nil
}

// Start spawns Claude Code and completes its control-protocol startup handshake.
// The output reader delivers native replies while the handshake waits for them.
// The sink receives parsed output through Agent.HandleOutput.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	a, cleanup, removeStagedTranscript, err := spawnClaude(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	// Run the control-protocol startup handshake (initialize -> extract settings ->
	// permission mode -> apply persisted flag settings -> refresh). On a hard failure
	// tear down the just-spawned process so no orphan process or goroutine survives.
	handshake := a.runStartupHandshake
	if opts.SideQuestion {
		handshake = a.initializeControl
	}
	if err := handshake(ctx, opts); err != nil {
		cleanup()
		removeStagedTranscript()
		return nil, a.FormatStartupError("", err)
	}
	// A forked Claude session launched with --resume <src> --fork-session --session-id <new>
	// does not write <new>.jsonl during initialize; Claude creates the forked transcript only
	// when turn 1 executes and emits system/init. Skip persisting the unmaterialized UUID here
	// so pre-turn-1 relaunches keep the fork session origin instead of failing --resume <new>.
	if opts.ResumeOutput != nil {
		opts.ResumeOutput.AwaitFirstInput()
	} else if !opts.Session.IsFork() {
		a.sink.UpdateSessionID(a.sessionID)
	}

	return a, nil
}

func spawnClaude(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, func(), func(), error) {
	agent.TraceStartupPhase(opts.AgentID, "claude_begin")
	ctx, cancel := context.WithCancel(ctx)

	// Check Claude Code settings files for third-party LLM provider env vars.
	// If detected, we omit --model/--effort entirely (simple command).
	// If not detected, we use a conditional shell command that checks env
	// vars at runtime (the user may have them in their shell profile).
	thirdPartyFromSettings := !opts.SideQuestion && detectThirdPartyProvider(opts.HomeDir, opts.WorkingDir)

	baseArgs := []string{
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--replay-user-messages",
		"--include-partial-messages",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		// Emit summarized thinking text in thinking blocks; without this,
		// thinking blocks arrive with an empty `thinking` field.
		"--thinking-display", "summarized",
		// Forward subagent (Task tool) assistant text + thinking + the child's
		// own tool_use/tool_result envelopes onto the stream, each carrying the
		// spawning tool's parent_tool_use_id. Lets the worker route a subagent's
		// output into its OWN transcript (a virtual child agent) rather than
		// rendering it inline in the parent. Verified live against 2.1.220.
		"--forward-subagent-text",
	}
	if opts.SideQuestion {
		if err := validateSideQuestionLaunch(opts); err != nil {
			cancel()
			return nil, nil, nil, err
		}
		baseArgs = append(baseArgs, sideQuestionArgs()...)
	} else {
		baseArgs = append(baseArgs, "--dangerously-skip-permissions", "--setting-sources", "user,project,local")
	}

	if err := opts.ValidateSessionSource(); err != nil {
		cancel()
		return nil, nil, nil, err
	}
	sessionArgs, activeSessionID, err := claudeSessionArgs(opts.Session)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	for _, dir := range opts.AdditionalDirs {
		baseArgs = append(baseArgs, "--add-dir", dir)
	}
	baseArgs = append(baseArgs, sessionArgs...)

	// A file, because the argument list of a process has a limit, and every user of
	// this machine can read it.
	directory, memoryFile, err := prepareClaudeLaunchDirectory(ctx, opts)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	transferred := false
	defer func() {
		if !transferred {
			providerkit.RemoveAgentDir("claude", opts.AgentID, directory)
		}
	}()
	if memoryFile != "" {
		baseArgs = append(baseArgs, "--append-system-prompt-file", memoryFile)
	}

	// opts.Model() is the raw stored/operator-default value, which may be a legacy
	// or fully-qualified id (a persisted "opus", a "claude-opus-4-8" from
	// LEAPMUX_CLAUDE_DEFAULT_MODEL). Canonicalize it up front so both the --model
	// arg we forward and the initial a.model live in the same alias space the
	// catalog and post-init refresh use -- otherwise launch would forward a bare
	// "opus"/fully-qualified id and a.model would read it raw until the first
	// get_settings refresh corrected it.
	launchModel := normalizeClaudeCodeModel(opts.Model())

	var modelEffortArgs []string
	if !thirdPartyFromSettings {
		// The dynamic catalog isn't known until the initialize response
		// arrives (below), so launch-time effort resolution uses the static
		// catalog. Fable and the other shipped models live there; a model
		// known only to a newer CLI downgrades ultracode→xhigh here and is
		// re-enabled post-init by buildStartupFlagSettings.
		modelEffortArgs = newEffortResolver(claudeCodeAvailableModels).buildModelEffortArgs(launchModel, opts.Effort())
	}

	// Always probe for a shell-profile third-party provider unless settings
	// already flagged one: a default-model launch sends no --model/--effort
	// (empty modelEffortArgs) but must still detect a provider configured in the
	// user's rc files so OptionGroups() can hide the model/effort UI.
	registration := Registration()
	launchSpec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	var modelEffortGate *shellwrap.EnvGatedArgs
	if !thirdPartyFromSettings {
		modelEffortGate = claudeModelEffortGate(modelEffortArgs)
	}
	pinnedEnv := claudePinnedEnv(opts)
	// Preserve the user's CLAUDE_CONFIG_DIR on side questions so Claude OAuth
	// credentials remain usable; --no-session-persistence keeps the turn off disk.
	if opts.SideQuestion && directory != nil {
		pinnedEnv = append(pinnedEnv, "TMPDIR="+directory.Path())
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        opts.Shell,
		LoginShell:   opts.LoginShell,
		Launch:       launchSpec,
		StripEnvKeys: []string{"CLAUDECODE"},
		SetEnv:       pinnedEnv,
		BaseArgs:     baseArgs,
		EnvGated:     modelEffortGate,
		WorkingDir:   opts.WorkingDir,
	})
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = claudeAgentEnv(cmd.Environ(), opts.LoginShell)
	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Env, opts)

	var stagedTranscriptPath string
	if opts.Session.IsFork() && opts.Session.ForkSourceWorkingDir() != "" {
		var stageErr error
		stagedTranscriptPath, stageErr = stageClaudeForkTranscript(
			providerkit.StoredSessionQueryForLaunch(opts.HomeDir, cmd.Env),
			opts.Session.ForkSourceWorkingDir(),
			opts.WorkingDir,
			opts.Session.ForkID(),
		)
		if stageErr != nil {
			slog.Warn("staging Claude fork transcript across working directories failed; continuing best-effort",
				"agent_id", opts.AgentID,
				"fork_from_session_id", opts.Session.ForkID(),
				"error", stageErr,
			)
		}
	}
	removeStagedTranscript := func() {
		if stagedTranscriptPath != "" {
			_ = os.Remove(stagedTranscriptPath)
		}
	}

	// providerkit.SetupProcessPipes configures SIGTERM cancel, WaitDelay, and opens
	// stdin/stdout/stderr pipes.
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		removeStagedTranscript()
		return nil, nil, nil, err
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput), resumeBudget: opts.EffectiveStartupTimeout(),
		Process:                providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "claude", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel),
		model:                  launchModel,
		sessionID:              activeSessionID,
		chosenEffort:           opts.Effort(),
		workingDir:             opts.WorkingDir,
		homeDir:                opts.HomeDir,
		sink:                   agent.NewModelProgressResetSink(sink),
		thirdPartyFromSettings: thirdPartyFromSettings,
		alwaysThinking:         AlwaysThinkingOn,
		directory:              directory,
		sideQuestionText:       opts.SideQuestionText,
	}

	agent.TraceStartupPhase(opts.AgentID, "before_exec_start")
	if err := a.StartCmd(); err != nil {
		removeStagedTranscript()
		return nil, nil, nil, err
	}
	transferred = true
	agent.TraceStartupPhase(opts.AgentID, "after_exec_start")

	// Drain stderr in a background goroutine.
	a.DrainStderr(stderrPipe)

	// Read stdout in a background goroutine. Output will only arrive after
	// the first message is sent to stdin (Claude Code behavior with
	// --input-format stream-json).
	scanner := a.NewOutputScanner(stdout)
	a.startOutputReader(scanner)

	// cleanup terminates the agent process and waits for it to exit.
	// This ensures no orphaned process or goroutine is left behind.
	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}

	return a, cleanup, removeStagedTranscript, nil
}

// prepareClaudeLaunchDirectory stores the shared memory text for a normal
// launch or provides an isolated configuration directory for a side question.
func prepareClaudeLaunchDirectory(ctx context.Context, opts agent.Options) (*agentdir.Dir, string, error) {
	if opts.SideQuestion {
		directory, err := opts.AgentDirs.New(ctx, *Registration().AgentDir)
		return directory, "", err
	}
	if opts.MemoryStartText == "" {
		return nil, "", nil
	}
	if opts.AgentDirs == nil {
		return nil, "", errors.New("the shared memory of a Claude Code session requires the Worker's private directories")
	}
	directory, err := opts.AgentDirs.New(ctx, *Registration().AgentDir)
	if err != nil {
		return nil, "", fmt.Errorf("create a directory for the shared memory: %w", err)
	}
	path := filepath.Join(directory.Path(), "shared-memory.md")
	if err := os.WriteFile(path, []byte(opts.MemoryStartText), 0o600); err != nil {
		return nil, "", errors.Join(fmt.Errorf("write the shared memory for Claude Code: %w", err), directory.Close())
	}
	return directory, path, nil
}

// initializeControl runs the control-protocol `initialize` exchange and records
// the model catalog, available output styles, and fast-mode state it reports.
func (a *Agent) initializeControl(ctx context.Context, opts agent.Options) error {
	timeout := opts.EffectiveStartupTimeout()

	// Send "initialize" first to establish the Agent SDK control protocol.
	// Claude sends no init message in reply. It sends init after running at each turn start.
	agent.TraceStartupPhase(opts.AgentID, "before_initialize")
	initResp, err := a.sendControlAndWait(ctx, `{"subtype":"initialize"}`, timeout)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if opts.SideQuestion {
		if err := a.confirmSideQuestionLaunch(initResp.RawResponse); err != nil {
			return err
		}
	}
	agent.TraceStartupPhase(opts.AgentID, "after_initialize")

	// Extract settings from the initialize response.
	if initResp.OutputStyle != "" {
		a.outputStyle = initResp.OutputStyle
	}
	a.availableOutputStyles = initResp.AvailableOutputStyles
	// Discover the model catalog from the initialize response. An empty result
	// (old CLI or parse failure) leaves a.availableModels nil and OptionGroups()'s
	// model projection falls back to the static catalog. For a third-party provider it
	// surfaces no model group regardless (the UI hides model/effort), but effortResolver() still
	// resolves over whatever the response carried (with the static fallback) so
	// effort/window resolution has a usable catalog.
	a.availableModels = convertClaudeModels(initResp.Models, initResp.UnavailableModels)
	a.thinkingOffSupport = thinkingOffCapabilities(initResp.Models)
	if agent.UsesAccountDefaultModel(opts.Model()) {
		a.accountDefaultModel = agent.DefaultModelSentinel
	}
	if initResp.FastModeState == FastModeOn || initResp.FastModeState == "cooldown" {
		a.fastMode = FastModeOn
	} else {
		a.fastMode = FastModeOff
	}
	a.recordInitializeAccount(initResp.Account)
	a.observeInitializeCommands(initResp.Commands, initResp.TerminalSlashCommands)
	return nil
}

// runStartupHandshake drives the control-protocol exchange that must complete before
// Start hands back a usable agent: it sends initialize, captures the model
// catalog and the other settings the response carries, applies the permission mode and
// any persisted flag settings, then refreshes the stored settings from the CLI. It
// returns the phase and cause on a hard failure. Start stops the process before
// adding diagnostics. Every field write here runs on the Start
// goroutine before the agent is registered with the manager -- the same lock-free
// pre-registration window buildStartupFlagSettings documents -- so a bare field write
// needs no a.Mu. The permission-mode writes still go through their own locked helpers
// (sendSetPermissionMode, setAutoModeAvailable), because the READER goroutine already
// runs: HandleOutput delivers the control responses this handshake waits for, and a
// deferred one reaches claudeCodeHandleControlResponse, which writes the same fields.
func (a *Agent) runStartupHandshake(ctx context.Context, opts agent.Options) error {
	if err := a.initializeControl(ctx, opts); err != nil {
		return err
	}
	timeout := opts.EffectiveStartupTimeout()

	agent.TraceStartupPhase(opts.AgentID, "before_permission_mode")
	// applyStartupPermissionMode records the acknowledged mode as the confirmed one, so
	// this discards the response rather than writing the field a second time.
	if _, err := a.applyStartupPermissionMode(ctx, cmp.Or(opts.PermissionMode(), contracts.ClaudeModeDefault), timeout); err != nil {
		return fmt.Errorf("set_permission_mode: %w", err)
	}
	agent.TraceStartupPhase(opts.AgentID, "after_permission_mode")

	// Apply persisted options that differ from initialized defaults.
	flagSettings := a.buildStartupFlagSettings(opts.Options)
	flagsApplied := false
	if len(flagSettings) > 0 {
		if err := a.sendApplyFlagSettings(ctx, flagSettings, timeout); err != nil {
			slog.Warn("apply_flag_settings at startup failed", "agent_id", a.AgentID(), "error", err)
		} else {
			flagsApplied = true
		}
	}
	// The CLI fixed the session's thinking at launch, from settings that did not
	// hold the stored value yet, so the stored value needs its own request (see
	// applySessionThinking). Only after the flag landed: a session that disables
	// thinking while its settings still read "on" would contradict the readback.
	thinkingUnapplied := false
	if _, thinking := flagSettings[OptionAlwaysThinking]; thinking && flagsApplied {
		if err := a.applySessionThinking(ctx, opts.Options[OptionAlwaysThinking], timeout); err != nil {
			slog.Warn("set_max_thinking_tokens at startup failed", "agent_id", a.AgentID(), "error", err)
			thinkingUnapplied = true
		}
	}
	// Refresh from the CLI once startup completes so the reported settings
	// reflect the values the CLI actually picked. When nobody chose an effort,
	// the launch omitted --effort and the CLI runs the effortLevel of its
	// settings files: the readback reports that level as the observed value
	// and stores nothing, so the next launch omits --effort again. Run even if
	// apply_flag_settings failed so the DB mirrors the CLI's actual state
	// rather than what we tried to set: a refused EffortAuto leaves the session
	// at the settings level, and the readback stores that level as the choice.
	observedSettings := a.refreshSettingsFromAgent(timeout)
	for _, id := range claudeFlagOptionIDs {
		if _, observed := observedSettings[id]; !observed {
			a.markSettingsUnresolved(id)
		}
	}
	// The readback reports the flag, which landed. The running session did not
	// take the value, so the readback alone would confirm a value nobody runs.
	if thinkingUnapplied {
		a.markSettingsUnresolved(OptionAlwaysThinking)
	}
	a.ensureSettledModelListed()
	a.refreshAutoCompact()
	return nil
}

// buildStartupFlagSettings builds an apply_flag_settings payload for the option
// settings that differ from the initialized defaults.
//
// Reads a.chosenEffort/a.model without holding a.Mu: this runs only from
// Start, before the agent is registered with the manager and thus
// before any concurrent UpdateSettings/refreshSettingsFromAgent can touch those
// fields, so the lock-free read is safe. Do not call it post-registration.
func (a *Agent) buildStartupFlagSettings(options map[string]string) map[string]any {
	fs := map[string]any{}
	maps.Copy(fs, a.reconcileStartupEffortFlags())
	if v := options[OptionOutputStyle]; v != "" && v != a.outputStyle {
		fs[OptionOutputStyle] = v
	}
	if v := options[OptionFastMode]; v != "" && v != a.fastMode {
		fs[OptionFastMode] = flagSettingOnOff(v)
	}
	if v := options[OptionAlwaysThinking]; v != "" && v != a.alwaysThinking {
		fs[OptionAlwaysThinking] = flagSettingThinking(v)
	}
	return fs
}

// reconcileStartupEffortFlags returns the apply_flag_settings needed to bring a
// freshly launched session's effort into agreement with the dynamic catalog, or nil
// for a third-party session (which has no model/effort UI -- see hidesModelEffortUI).
// The capability reconciliation itself lives on effortResolver (reconcileStartupFlags);
// this method applies the agent-level gate and hands the launch-time a.model/a.chosenEffort
// to the resolver it reconciles against.
func (a *Agent) reconcileStartupEffortFlags() map[string]any {
	// A third-party session presents no model/effort UI and (when detected from
	// settings) launches with no --model/--effort; pushing effort/ultracode flags
	// would apply settings its user can neither see nor control, so leave it at the
	// CLI's own resolution. It reads the same predicate AvailableModels uses, so the
	// "hidden UI" and "no effort push" decisions can't drift.
	if a.hidesModelEffortUI() {
		return nil
	}
	return a.effortResolver().reconcileStartupFlags(a.model, a.chosenEffort)
}
