package ohmypi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// terminalIdentityEnvKeys identify the shell terminal for omp's continue record.
// Native tui/src/ttyid.ts stores that record under terminal-sessions/<terminal id>.
// Inherited values would make the user's next omp --continue reopen a LeapMux session.
// The Worker uses explicit resume handles, so its agent needs none of these values.
var terminalIdentityEnvKeys = []string{
	"ZELLIJ_PANE_ID", "TMUX_PANE", "CMUX_SURFACE_ID", "KITTY_WINDOW_ID",
	"WEZTERM_PANE", "TERM_SESSION_ID", "WT_SESSION",
}

// approvalModes lists omp's three tool approval modes, which approvalModeGroup
// offers.
var approvalModes = []string{
	contracts.OhMyPiApprovalModeAlwaysAsk,
	contracts.OhMyPiApprovalModeWrite,
	contracts.OhMyPiApprovalModeYolo,
}

// launchApprovalMode selects the configured supported mode or LeapMux's fallback.
// omp uses its own configured mode for unknown values, which defaults to Yolo.
// Replace unknown options with LeapMux's fallback before the native flag receives a value.
func launchApprovalMode(opts agent.Options) string {
	if mode := opts.PermissionMode(); slices.Contains(approvalModes, mode) {
		return mode
	}
	return Registration().PermissionDefaults.Fallback
}

// launchMode validates the requested Mode axis value before starting a process.
func launchMode(opts agent.Options) (string, error) {
	mode := opts.Options[contracts.OhMyPiOptionMode]
	switch mode {
	case "", contracts.OhMyPiModeDefault, contracts.OhMyPiModePlan:
		return mode, nil
	default:
		return "", fmt.Errorf("unsupported Oh My Pi mode %q", mode)
	}
}

// launchOutputStyle validates the native personality choice before starting a process.
func launchOutputStyle(opts agent.Options) (string, error) {
	style := opts.Options[OptionOutputStyle]
	if style == "" {
		style = outputStyleGroup.DefaultValue
	}
	for _, option := range outputStyleGroup.Options {
		if option.Id == style {
			return style, nil
		}
	}
	return "", fmt.Errorf("unsupported Oh My Pi output style %q", style)
}

// launchArgs builds omp's native arguments.
//
//   - --mode rpc-ui supplies the UI context that enables the ask tool.
//   - --cwd prevents omp from moving to a temporary directory when it starts in HOME.
//   - --model and --thinking select explicit options. Omit them for native defaults.
//     --thinking states every stored effort, agent.EffortAuto included, which is omp's
//     own `auto` level. An agent that nobody chose an effort for states none, so omp
//     decides: the session it resumes, its configuration, and the model's own default.
//   - --approval-mode always selects the session's mode because omp applies it at launch only.
//   - --resume reopens a stored session. resumeArgs supplies its validated handle.
func launchArgs(opts agent.Options, resume []string) []string {
	args := []string{"--mode", "rpc-ui", "--cwd", opts.WorkingDir}
	if model := opts.Model(); model != "" && model != agent.DefaultModelSentinel {
		args = append(args, "--model", model)
	}
	if effort := opts.Effort(); effort != "" {
		args = append(args, "--thinking", effort)
	}
	args = append(args, "--approval-mode", launchApprovalMode(opts))
	return append(args, resume...)
}

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches `omp --mode rpc-ui --no-session`, runs the startup
// handshake to query `get_available_models`, and exits without creating a
// session file or writing runtime extensions.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, cleanup, err := launchOhMyPi(ctx, opts, services, nil, ohMyPiLaunchSpec{
		baseArgs:    []string{"--mode", "rpc-ui", "--no-session"},
		outputStyle: outputStyleGroup.DefaultValue,
	})
	if err != nil {
		return agent.CatalogProbe{SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED}, err
	}
	defer cleanup()
	a.sessionMu.Lock()
	err = a.handshakeWithMode(opts.EffectiveStartupTimeout(), true)
	a.sessionMu.Unlock()
	if err != nil {
		formatted := a.FormatStartupError("", err)
		return agent.CatalogProbe{SignIn: probeOhMyPiSignInOnError(ctx, opts)}, formatted
	}
	a.Mu.Lock()
	hasModels := len(a.availableModels) > 0
	a.Mu.Unlock()
	if !hasModels {
		return agent.CatalogProbe{
			SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
		}, errors.New("omp model discovery returned no models")
	}
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
	}, nil
}

// probeOhMyPiSignInOnError runs `omp models --json` after RPC startup fails so
// sign-in classification does not depend on omp's human-readable stderr wording.
func probeOhMyPiSignInOnError(ctx context.Context, opts agent.Options) leapmuxv1.AgentSignInState {
	res, err := providerkit.RunSignInCLI(ctx, ompLocator, "Oh My Pi", opts, []string{"models", "--json"}, 1<<20, "omp models failed")
	if err != nil || res.ExitCode != 0 {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
	}
	var payload struct {
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(res.Stdout, &payload); err != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
	}
	if payload.Models != nil && len(payload.Models) == 0 {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
}

// Start starts an `omp --mode rpc-ui` process and runs the startup handshake.
//
// A native resume failure ends startup because omp resolves --resume before it enters RPC mode.
// omp exits when the handle matches no session or the recorded directory is absent.
// providerkit.ResumeFailedError tells the user to send /clear in that case.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	return start(ctx, opts, sink, nil)
}

func start(ctx context.Context, opts agent.Options, sink agent.ProviderServices, clock quartz.Clock) (agent.Agent, error) {
	outputStyle, err := launchOutputStyle(opts)
	if err != nil {
		return nil, err
	}
	requestedMode, err := launchMode(opts)
	if err != nil {
		return nil, err
	}
	if err := opts.ValidateSessionSource(); err != nil {
		return nil, err
	}
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("the Oh My Pi side question requires an isolated launch without resume, fork, additional directories, or a login shell")
		}
	}
	if opts.AgentDirs == nil {
		return nil, fmt.Errorf("the Oh My Pi provider requires the Worker's private agent directories")
	}
	var (
		resume     []string
		forkedPath string
	)
	removeForkedSession := func() {
		if forkedPath != "" {
			_ = os.Remove(forkedPath)
		}
	}
	if opts.Session.IsFork() {
		launchEnv := providerkit.FinalizeAgentEnv(os.Environ(), opts)
		var forkErr error
		forkedPath, forkErr = forkOhMyPiSessionFile(
			providerkit.StoredSessionQueryForLaunch(opts.HomeDir, launchEnv),
			opts.Session.ForkID(),
			opts.Session.ForkSourceWorkingDir(),
			opts.WorkingDir,
		)
		if forkErr != nil {
			return nil, forkErr
		}
		resume = []string{"--resume", forkedPath}
	} else {
		resume, err = resumeArgs(opts.Session.ResumeID(), opts.HomeDir)
		if err != nil {
			return nil, err
		}
	}
	if opts.ResumeOutput != nil {
		if len(resume) != 2 {
			return nil, agent.ErrResumeUnverified
		}
		if err := opts.ResumeOutput.CheckFileArgument(resume[1], restartFileIdentity, providerkit.SessionFileHandleIsPath(resume[1])); err != nil {
			return nil, err
		}
	}
	registration := Registration()
	directory, err := opts.AgentDirs.New(ctx, *registration.AgentDir)
	if err != nil {
		removeForkedSession()
		return nil, err
	}
	failPrepare := func(err error) (agent.Agent, error) {
		removeForkedSession()
		return nil, errors.Join(err, directory.Close())
	}
	// Native goals otherwise continue only in interactive mode. This overlay changes
	// this process alone and leaves the user's persistent configuration untouched.
	configPath := filepath.Join(directory.Path(), "config.yml")
	configuration := map[string]any{"goal": map[string]any{"enabled": !opts.SideQuestion, "continuationModes": []string{"rpc"}}}
	if outputStyle != outputStyleGroup.DefaultValue {
		configuration["personality"] = outputStyle
	}
	configBytes, err := json.Marshal(configuration)
	if err != nil {
		return failPrepare(fmt.Errorf("encode the Oh My Pi runtime configuration: %w", err))
	}
	if err := os.WriteFile(configPath, configBytes, 0o600); err != nil {
		return failPrepare(fmt.Errorf("write the Oh My Pi runtime configuration: %w", err))
	}
	var (
		steerBridge ompSteerBridge
		baseArgs    []string
	)
	if opts.SideQuestion {
		baseArgs = append(launchArgs(opts, nil), "--no-session", "--no-tools", "--tools", "read", "--no-extensions", "--config", configPath)
	} else {
		var steerExtension string
		steerExtension, steerBridge, err = writeOMPSteerBridge(directory.Path(), opts.AdditionalDirs...)
		if err != nil {
			return failPrepare(err)
		}
		baseArgs = append(launchArgs(opts, resume), "--config", configPath, "--extension", steerExtension)
	}

	a, cleanup, err := launchOhMyPi(ctx, opts, sink, clock, ohMyPiLaunchSpec{
		baseArgs:            baseArgs,
		outputStyle:         outputStyle,
		directory:           directory,
		steerBridge:         steerBridge,
		removeForkedSession: removeForkedSession,
	})
	if err != nil {
		return nil, err
	}

	a.sessionMu.Lock()
	err = a.handshake(opts.EffectiveStartupTimeout())
	// The host reports ready before session_start and treats extension
	// failures as notices. get_state runs after the startup hooks finish.
	if err == nil && (len(opts.AdditionalDirs) > 0 || len(resume) > 0) {
		if _, receiptErr := os.Stat(filepath.Join(directory.Path(), "grants.ready")); receiptErr != nil {
			err = fmt.Errorf("the Oh My Pi host did not confirm directory grants: %w", receiptErr)
		}
	}
	if err == nil {
		err = a.verifyResumeFile()
	}
	if err == nil {
		if value := opts.Options[OptionFastMode]; value != "" {
			a.Mu.Lock()
			current := strconv.FormatBool(a.fastMode)
			a.Mu.Unlock()
			if value != current {
				err = a.applyFastMode(value, opts.EffectiveStartupTimeout())
			}
		}
	}
	if err == nil && requestedMode != "" {
		a.Mu.Lock()
		current := a.modeValueLocked()
		a.Mu.Unlock()
		if requestedMode != current {
			err = a.applyPlanMode(requestedMode, opts.EffectiveStartupTimeout())
		}
	}
	a.sessionMu.Unlock()
	if err != nil {
		a.resumeFrames.Discard()
		cleanup()
		return nil, a.FormatStartupError("", err)
	}

	a.Mu.Lock()
	sessionID, sessionFile := a.sessionIdentityLocked(), a.sessionFile
	a.Mu.Unlock()
	a.sink.UpdateSessionID(sessionID)
	if sessionFile != "" {
		a.sink.UpdateSessionHandle(sessionFile)
	}
	a.sink.BroadcastStatusActive(sessionID)
	a.resumeFrames.Release()
	a.clearSuppressedPlanCommandOutput()
	a.startupSnapshot.Store(false)
	if !opts.SideQuestion {
		a.refreshSessionStatsAsync()
	}
	return a, nil
}

type ohMyPiLaunchSpec struct {
	baseArgs            []string
	outputStyle         string
	directory           *agentdir.Dir
	steerBridge         ompSteerBridge
	removeForkedSession func()
}

func launchOhMyPi(ctx context.Context, opts agent.Options, sink agent.ProviderServices, clock quartz.Clock, spec ohMyPiLaunchSpec) (*Agent, func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	removeForked := func() {
		if spec.removeForkedSession != nil {
			spec.removeForkedSession()
		}
	}
	failLaunch := func(err error) (*Agent, func(), error) {
		cancel()
		removeForked()
		if spec.directory != nil {
			return nil, nil, errors.Join(err, spec.directory.Close())
		}
		return nil, nil, err
	}
	registration := Registration()
	launchSpec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return failLaunch(err)
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        opts.Shell,
		LoginShell:   opts.LoginShell,
		Launch:       launchSpec,
		StripEnvKeys: terminalIdentityEnvKeys,
		BaseArgs:     spec.baseArgs,
		WorkingDir:   opts.WorkingDir,
	})
	if err != nil {
		return failLaunch(err)
	}
	cmd := prepared.Cmd
	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Environ(), opts)

	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return failLaunch(err)
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		directory:        spec.directory,
		Process:          providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "omp", ShutdownGrace: registration.ShutdownGrace, Clock: clock}, pipes, ctx, cancel),
		sink:             agent.NewModelProgressResetSink(sink),
		workingDir:       opts.WorkingDir,
		sideQuestion:     opts.SideQuestion,
		sideQuestionText: opts.SideQuestionText,
		ready:            make(chan readyFrame, 1),
		model:            opts.Model(),
		thinkingLevel:    opts.Effort(),
		approvalMode:     launchApprovalMode(opts),
		outputStyle:      spec.outputStyle,
		steerBridge:      spec.steerBridge,
	}
	a.startupSnapshot.Store(true)

	if err := a.StartCmd(); err != nil {
		return failLaunch(err)
	}
	a.DrainStderr(stderrPipe)
	go a.ReadOutputWithEOF(a.NewOutputScanner(stdout), a.interceptFrame, a.handleFrame, a.resumeFrames.ReaderExited)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
		removeForked()
	}
	return a, cleanup, nil
}

// handshake performs the native startup steps in order:
//   - Wait for the ready frame and negotiate the protocol.
//   - Subscribe to subagent events.
//   - Request delta-only root message updates.
//   - Read the session and model catalog.
func (a *Agent) handshake(timeout time.Duration) error {
	return a.handshakeWithMode(timeout, false)
}

func (a *Agent) handshakeWithMode(timeout time.Duration, requireModels bool) error {
	ready, err := a.awaitReady(timeout)
	if err != nil {
		return fmt.Errorf("ready: %w", err)
	}

	// The current protocol splits large payloads into chunks instead of truncating them.
	if !ready.supports(rpcProtocolVersion) {
		return fmt.Errorf("protocol negotiation: the Oh My Pi runtime does not offer RPC protocol %d", rpcProtocolVersion)
	}
	if _, err := a.sendCommand(CommandNegotiateProtocol, map[string]any{"protocolVersion": rpcProtocolVersion}, timeout); err != nil {
		return fmt.Errorf("protocol negotiation: %w", err)
	}

	if !requireModels {
		// Without the subscription omp sends no subagent frame at all: a subagent
		// then has no registry row and no transcript, and its result reaches the
		// parent as text alone.
		if _, err := a.sendCommand(CommandSetSubagentSubscription, map[string]any{"level": subagentSubscriptionEvents}, timeout); err != nil {
			return fmt.Errorf("%s: %w", CommandSetSubagentSubscription, err)
		}

		if _, err := a.sendCommand(CommandSetEventFilter, map[string]any{"events": nil, "messageUpdates": "delta"}, timeout); err != nil {
			return fmt.Errorf("%s: %w", CommandSetEventFilter, err)
		}
	}

	state, err := a.sendCommand(CommandGetState, nil, timeout)
	if err != nil {
		return fmt.Errorf("%s: %w", CommandGetState, err)
	}
	a.applyState(state)

	// A catalog failure leaves the current model readable during normal startup,
	// whereas a catalog probe must surface the failure instead of overwriting the
	// persisted catalog with an empty or stub model list.
	if models, err := a.sendCommand(CommandGetAvailableModels, nil, timeout); err != nil {
		if requireModels {
			return fmt.Errorf("%s: %w", CommandGetAvailableModels, err)
		}
		slog.Warn("omp get_available_models failed", "agent_id", a.AgentID(), "error", err)
	} else if err := a.applyAvailableModels(models); err != nil {
		if requireModels {
			return fmt.Errorf("%s: %w", CommandGetAvailableModels, err)
		}
		slog.Warn("omp get_available_models decode failed", "agent_id", a.AgentID(), "error", err)
	}
	return nil
}

// awaitReady waits for the first RPC frame or the process exit that reports a startup failure.
// An unknown model or an absent resumed session can cause that exit.
func (a *Agent) awaitReady(timeout time.Duration) (readyFrame, error) {
	timer := a.Clock().NewTimer(timeout, ompReadyTimerTag)
	defer timer.Stop(ompReadyTimerTag)
	select {
	case ready := <-a.ready:
		return ready, nil
	case <-a.ProcessDone():
		return readyFrame{}, a.ProcessExitError()
	case <-a.Context().Done():
		return readyFrame{}, a.Context().Err()
	case <-timer.C:
		return readyFrame{}, fmt.Errorf("omp sent no ready frame within %s", timeout)
	}
}

func (a *Agent) verifyResumeFile() error {
	if a.resumeOutput == nil {
		return nil
	}
	a.Mu.Lock()
	id, path := a.sessionID, a.sessionFile
	a.Mu.Unlock()
	id, err := a.resumeOutput.ConfirmOpenedFile(id, path, restartFileIdentity)
	if err != nil {
		return err
	}
	a.Mu.Lock()
	a.sessionID = id
	a.Mu.Unlock()
	return nil
}
