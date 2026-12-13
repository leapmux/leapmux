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
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	_, groups, err := startWithMode(ctx, opts, agent.NewProbeProviderServices(), nil, true)
	return groups, err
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
	a, _, err := startWithMode(ctx, opts, sink, clock, false)
	return a, err
}

func startWithMode(ctx context.Context, opts agent.Options, sink agent.ProviderServices, clock quartz.Clock, probeOnly bool) (agent.Agent, []*leapmuxv1.AvailableOptionGroup, error) {
	ctx, cancel := context.WithCancel(ctx)
	outputStyle, err := launchOutputStyle(opts)
	if err != nil {
		cancel()
		return nil, nil, err
	}

	registration := Registration()
	launchSpec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	var (
		baseArgs    []string
		forkedPath  string
		directory   *agentdir.Dir
		steerBridge ompSteerBridge
	)
	removeForkedSession := func() {
		if forkedPath != "" {
			_ = os.Remove(forkedPath)
		}
	}
	failLaunch := func(err error) (agent.Agent, []*leapmuxv1.AvailableOptionGroup, error) {
		cancel()
		removeForkedSession()
		if directory != nil {
			return nil, nil, errors.Join(err, directory.Close())
		}
		return nil, nil, err
	}
	if probeOnly {
		baseArgs = []string{"--mode", "rpc-ui", "--no-session"}
	} else {
		if err := opts.ValidateSessionSource(); err != nil {
			cancel()
			return nil, nil, err
		}
		if opts.AgentDirs == nil {
			cancel()
			return nil, nil, fmt.Errorf("the Oh My Pi provider requires the Worker's private agent directories")
		}
		var resume []string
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
				cancel()
				return nil, nil, forkErr
			}
			resume = []string{"--resume", forkedPath}
		} else {
			resume, err = resumeArgs(opts.Session.ResumeID(), opts.HomeDir)
			if err != nil {
				cancel()
				return nil, nil, err
			}
		}
		directory, err = opts.AgentDirs.New(ctx, *registration.AgentDir)
		if err != nil {
			cancel()
			removeForkedSession()
			return nil, nil, err
		}
		// Native goals otherwise continue only in interactive mode. This overlay changes
		// this process alone and leaves the user's persistent configuration untouched.
		configPath := filepath.Join(directory.Path(), "config.yml")
		configuration := map[string]any{"goal": map[string]any{"enabled": true, "continuationModes": []string{"rpc"}}}
		if outputStyle != outputStyleGroup.DefaultValue {
			configuration["personality"] = outputStyle
		}
		configBytes, err := json.Marshal(configuration)
		if err != nil {
			return failLaunch(fmt.Errorf("encode the Oh My Pi runtime configuration: %w", err))
		}
		if err := os.WriteFile(configPath, configBytes, 0o600); err != nil {
			return failLaunch(fmt.Errorf("write the Oh My Pi runtime configuration: %w", err))
		}
		var steerExtension string
		steerExtension, steerBridge, err = writeOMPSteerBridge(directory.Path())
		if err != nil {
			return failLaunch(err)
		}
		baseArgs = append(launchArgs(opts, resume), "--config", configPath, "--extension", steerExtension)
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        opts.Shell,
		LoginShell:   opts.LoginShell,
		Launch:       launchSpec,
		StripEnvKeys: terminalIdentityEnvKeys,
		BaseArgs:     baseArgs,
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
		directory:     directory,
		Process:       providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "omp", ShutdownGrace: registration.ShutdownGrace, Clock: clock}, pipes, ctx, cancel),
		sink:          agent.NewModelProgressResetSink(sink),
		workingDir:    opts.WorkingDir,
		ready:         make(chan readyFrame, 1),
		model:         opts.Model(),
		thinkingLevel: opts.Effort(),
		approvalMode:  launchApprovalMode(opts),
		outputStyle:   outputStyle,
		steerBridge:   steerBridge,
	}
	a.startupSnapshot.Store(true)

	if err := a.StartCmd(); err != nil {
		return failLaunch(err)
	}
	a.DrainStderr(stderrPipe)
	go a.ReadOutput(a.NewOutputScanner(stdout), a.interceptFrame, a.handleFrame)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
		removeForkedSession()
	}
	a.sessionMu.Lock()
	err = a.handshake(opts.EffectiveStartupTimeout())
	if err == nil && !probeOnly {
		if value := opts.Options[OptionFastMode]; value != "" {
			a.Mu.Lock()
			current := strconv.FormatBool(a.fastMode)
			a.Mu.Unlock()
			if value != current {
				err = a.applyFastMode(value, opts.EffectiveStartupTimeout())
			}
		}
	}
	a.sessionMu.Unlock()
	if err != nil {
		cleanup()
		return nil, nil, a.FormatStartupError("", err)
	}
	if probeOnly {
		groups := a.OptionGroups()
		cleanup()
		return nil, groups, nil
	}

	a.Mu.Lock()
	sessionID, sessionFile := a.sessionIdentityLocked(), a.sessionFile
	a.Mu.Unlock()
	a.sink.UpdateSessionID(sessionID)
	if sessionFile != "" {
		a.sink.UpdateSessionHandle(sessionFile)
	}
	a.sink.BroadcastStatusActive(sessionID)
	a.startupSnapshot.Store(false)
	a.refreshSessionStatsAsync()
	return a, nil, nil
}

// handshake performs the native startup steps in order:
//   - Wait for the ready frame and negotiate the protocol.
//   - Subscribe to subagent events.
//   - Request delta-only root message updates.
//   - Read the session and model catalog.
func (a *Agent) handshake(timeout time.Duration) error {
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

	// Without the subscription omp sends no subagent frame at all: a subagent
	// then has no registry row and no transcript, and its result reaches the
	// parent as text alone.
	if _, err := a.sendCommand(CommandSetSubagentSubscription, map[string]any{"level": subagentSubscriptionEvents}, timeout); err != nil {
		return fmt.Errorf("%s: %w", CommandSetSubagentSubscription, err)
	}

	if _, err := a.sendCommand(CommandSetEventFilter, map[string]any{"events": nil, "messageUpdates": "delta"}, timeout); err != nil {
		return fmt.Errorf("%s: %w", CommandSetEventFilter, err)
	}

	state, err := a.sendCommand(CommandGetState, nil, timeout)
	if err != nil {
		return fmt.Errorf("%s: %w", CommandGetState, err)
	}
	a.applyState(state)

	// A catalog failure leaves the current model readable but the picker unpopulated.
	// omp waits for native model discovery before it returns the catalog.
	if models, err := a.sendCommand(CommandGetAvailableModels, nil, timeout); err != nil {
		slog.Warn("omp get_available_models failed", "agent_id", a.AgentID(), "error", err)
	} else {
		a.applyAvailableModels(models)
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
