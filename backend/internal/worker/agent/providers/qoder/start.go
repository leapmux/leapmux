package qoder

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/validate"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog starts an ephemeral Qoder SDK daemon, authenticates, reads
// custom models and the stream initialize catalog, and exits without
// registering MCP servers for forms or starting the background usage loop.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, workerArgs, err := spawnQoder(ctx, opts, services)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer func() {
		a.Process.Stop()
		_ = a.Wait()
	}()
	if err := a.openDaemonSession(workerArgs); err != nil {
		var signIn leapmuxv1.AgentSignInState
		if errors.Is(err, errQoderNoAuthenticatedIdentity) {
			signIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
		}
		return agent.CatalogProbe{SignIn: signIn}, a.FinalizeStartupCause(err)
	}
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
	}, nil
}

// qoderAgentEnv pins SDK startup settings and removes inherited session identity.
func qoderAgentEnv(environ []string) []string {
	env := envutil.FilterEnv(environ, qoderStrippedEnvKeys...)
	return envutil.PinEnv(env, qoderLaunchEnvPins...)
}

// qoderSessionArgs returns the argv pair that pins or resumes the session.
func qoderSessionArgs(resumeSessionID string) ([]string, error) {
	if resumeSessionID == "" {
		sessionID, err := uuid.NewRandom()
		if err != nil {
			return nil, fmt.Errorf("create Qoder session ID: %w", err)
		}
		return []string{"--session-id", sessionID.String()}, nil
	}
	if err := validate.ValidateSessionID(resumeSessionID); err != nil {
		return nil, providerkit.ResumeFailedError(resumeSessionID,
			fmt.Errorf("the stored session ID is not a valid token: %w", err))
	}
	return []string{"--resume", resumeSessionID}, nil
}

// Start spawns one Qoder process and begins reading its output.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("Qoder side questions require an isolated launch without resume, fork, additional directories, or a login shell") //nolint:staticcheck // The name of a product.
		}
	}
	a, workerArgs, err := spawnQoder(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	if err := a.startDaemon(workerArgs); err != nil {
		a.Process.Stop()
		_ = a.Wait()
		return nil, a.FinalizeStartupCause(err)
	}
	if !opts.SideQuestion {
		// A launch that states no effort runs the effort of the Qoder configuration. Show it, unstored.
		a.readConfiguredEffort()
		// The account quota arrives in the background, so it delays no startup.
		go a.refreshUsageLoop()
		a.requestUsageRefresh()
	}

	a.finishStartup()
	return a, nil
}

func (a *Agent) finishStartup() {
	a.outputMu.Lock()
	defer a.outputMu.Unlock()
	if id := a.nativeSessionID(); id != "" {
		a.sink.UpdateSessionID(id)
	}
	a.startupComplete = true
}

func spawnQoder(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (_ *Agent, _ []string, retErr error) {
	ctx, cancel := context.WithCancel(ctx)

	registration := Registration()
	launchSpec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, nil, err
	}

	resumeID := opts.Session.SessionID
	sessionArgs, err := qoderSessionArgs(resumeID)
	if err != nil {
		cancel()
		return nil, nil, err
	}

	effort := opts.Effort()
	thinking := qoderThinkingValue(opts.Get(OptionThinking))
	outputStyle := opts.Get(OptionOutputStyle)
	directory, settingsPath, err := prepareSDKSettings(ctx, opts.AgentDirs)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	transferred := false
	defer func() {
		if !transferred {
			retErr = errors.Join(retErr, directory.Close())
		}
	}()
	workerArgs := []string{
		"--settings", settingsPath,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		// The SDK host exposes can_use_tool only for a session with this flag.
		"--permission-prompt-tool", "stdio",
		"--include-partial-messages",
		"--replay-user-messages",
		"--permission-mode", qoderPermissionFlag(opts.PermissionMode()),
	}
	if opts.SideQuestion {
		workerArgs = append(workerArgs, "--no-session-persistence", "--strict-mcp-config", "--tools", "Read", "--disallowed-tools", "mcp__*")
	}
	if model := opts.Model(); model != "" {
		workerArgs = append(workerArgs, "-m", model)
	}
	workerArgs = append(workerArgs, qoderReasoningArgs(effort, thinking, resumeID != "")...)
	workerArgs = append(workerArgs, qoderOutputStyleArgs(outputStyle)...)
	for _, dir := range opts.AdditionalDirs {
		workerArgs = append(workerArgs, "--add-dir", dir)
	}
	if opts.MemoryStartText != "" {
		workerArgs = append(workerArgs, "--append-system-prompt", opts.MemoryStartText)
	}
	workerArgs = append(workerArgs, sessionArgs...)
	if opts.Session.IsFork() {
		workerArgs = append(workerArgs, "--fork-session")
	}

	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        opts.Shell,
		LoginShell:   opts.LoginShell,
		Launch:       launchSpec,
		StripEnvKeys: qoderStrippedEnvKeys,
		BaseArgs:     []string{"--sdk", "--config-dir", qoderConfigRoot(opts), "-w", opts.WorkingDir},
		WorkingDir:   opts.WorkingDir,
		SetEnv:       qoderLaunchEnvPins,
	})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = qoderAgentEnv(cmd.Environ())
	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Env, opts)
	credentials, err := qoderCredentialsFromEnv(cmd.Env)
	if err != nil {
		cancel()
		return nil, nil, errors.Join(err, prepared.Close())
	}

	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		Process:        providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "qoder", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel),
		sink:           agent.NewModelProgressResetSink(sink),
		opts:           opts,
		model:          opts.Model(),
		permissionMode: permissionModeWire(opts.PermissionMode()),
		effort:         effort,
		thinking:       thinking,
		outputStyle:    outputStyle,
		usageRefresh:   make(chan struct{}, 1),
		credentials:    credentials,
		directory:      directory,
	}
	// A resume of an unset effort runs Qoder's Auto, which get_settings reports as null.
	a.launchAutoEffort = qoderLaunchStatesAuto(effort, thinking, resumeID != "")

	if err := a.StartCmd(); err != nil {
		cancel()
		return nil, nil, err
	}
	transferred = true
	a.DrainStderr(stderrPipe)
	scanner := a.NewOutputScanner(stdout)
	a.outputDone = make(chan struct{})
	go a.readOutputLoop(scanner)
	return a, workerArgs, nil
}

// startStream prepares the stream-json channel before Start returns, so a
// returned agent accepts input and a failed one fails startup with the reason
// instead of cancelling the first turn.
func (a *Agent) startStream() error {
	if err := a.initializeStream(); err != nil {
		return fmt.Errorf("initialize Qoder stream: %w", err)
	}
	if a.opts.SideQuestion {
		return nil
	}
	return a.registerMcpFormsBestEffort()
}

// registerMcpFormsBestEffort registers MCP servers for input forms so they work
// from the first turn. Failure ends startup only when the process exited.
func (a *Agent) registerMcpFormsBestEffort() error {
	if err := a.registerMcpServersForForms(); err != nil {
		if a.processEnded() {
			return fmt.Errorf("register Qoder MCP servers for input forms: %w", err)
		}
		slog.Warn("qoder could not register its MCP servers for input forms", "agent_id", a.AgentID(), "error", err)
	}
	return nil
}

// processEnded reports whether the process exited or its context ended.
func (a *Agent) processEnded() bool {
	select {
	case <-a.ProcessDone():
		return true
	case <-a.Context().Done():
		return true
	default:
		return false
	}
}

// qoderConfigRoot selects the native profile under the launch's home directory.
// Qoder stores settings.json, .auth/, projects/ and logs/ under --config-dir.
func qoderConfigRoot(opts agent.Options) string {
	if opts.HomeDir != "" {
		return opts.HomeDir + "/.qoder"
	}
	return ".qoder"
}

// qoderReasoningArgs returns the effort and thinking flags of one launch.
//
// LeapMux's Auto sends Qoder's own word `auto`. Qoder then drops the effort of
// the launch model, also the user's preference for it in the Qoder settings, so
// the model runs its own default. A level sends that level.
//
// An agent that holds no effort sends none on a new session, so the Qoder
// configuration decides. A resumed session is different. On `--resume`, Qoder
// CLI 1.1.101 restores the reasoning settings that the session stored unless the
// launch states an effort: the new process keeps the effort and the thinking
// state of the previous process, and Qoder ignores `--thinking`. No control
// request sets adaptive thinking on a running session (`set_max_thinking_tokens`
// sets only a token budget or disabled thinking), so only a stated effort makes a
// thinking change apply after a resume. A resumed agent that holds no effort
// therefore sends `auto`: Qoder drops the effort of the launch model, also the
// user's preference for it, and runs the model's own default with the chosen
// thinking. Nobody chose that level, and LeapMux stores nothing for it (D7), but
// after a resume it is the model's default, not the configured preference.
//
// Qoder CLI 1.1.78 turned thinking back on for any explicit effort other than
// `none`. Qoder CLI 1.1.111 keeps thinking off at a launch that states
// `--thinking disabled` with another effort, and the effort `none` states Off in
// both, so thinking Off sends `--thinking disabled` with the effort `none`. The
// selected effort stays in the options and applies again when thinking returns
// to Auto or On. On sends `--thinking adaptive`, because `--thinking enabled`
// also needs a fixed token budget. Auto sends no `--thinking` flag, so Qoder
// decides.
func qoderReasoningArgs(effort, thinking string, resume bool) []string {
	level := effort
	if level == agent.EffortAuto || qoderLaunchStatesAuto(effort, thinking, resume) {
		level = contracts.QoderEffortLevelAuto
	}
	var args []string
	switch qoderThinkingValue(thinking) {
	case qoderThinkingOff:
		return []string{"--thinking", "disabled", "--reasoning-effort", contracts.QoderEffortLevelNone}
	case qoderThinkingOn:
		args = []string{"--thinking", "adaptive"}
	}
	if level != "" {
		args = append(args, "--reasoning-effort", level)
	}
	return args
}

// qoderLaunchStatesAuto reports whether a launch states `auto` for an effort that nobody chose: a
// resume, unless thinking is Off, which states `none` (see qoderReasoningArgs). The launch model
// then runs Qoder's Auto, its own default effort.
func qoderLaunchStatesAuto(effort, thinking string, resume bool) bool {
	return effort == "" && resume && qoderThinkingValue(thinking) != qoderThinkingOff
}

// qoderOutputStyleArgs returns the `--output-style` pair of one launch.
//
// Qoder stores no style in the session, so a launch without the flag, also on
// `--resume`, runs the style of Qoder's own settings. That is LeapMux's Auto.
// Qoder runs `default` for a name that it does not know, and its initialize
// reply then reports `default`.
func qoderOutputStyleArgs(style string) []string {
	if strings.TrimSpace(style) == "" || style == qoderOutputStyleAuto {
		return nil
	}
	return []string{"--output-style", style}
}

// qoderPermissionFlag maps the wire mode onto the snake_case flag vocabulary.
func qoderPermissionFlag(mode string) string {
	switch mode {
	case contracts.QoderModeAcceptEdits:
		return "accept_edits"
	case contracts.QoderModeDontAsk:
		return "dont_ask"
	case contracts.QoderModePlan:
		return "plan"
	case contracts.QoderModeAuto:
		return "auto"
	case contracts.QoderModeBypassPermissions:
		// Qoder runs this mode as its internal `yolo`. A disableYoloMode
		// setting, or an untrusted folder while Qoder's folder trust is on,
		// starts the session in Default, and the init frame then reports that
		// mode. Qoder refuses a live change to this mode in the same cases.
		return "bypass_permissions"
	default:
		return "default"
	}
}

// permissionModeWire normalizes a stored mode onto the wire vocabulary.
func permissionModeWire(mode string) string {
	if mode == "" {
		return contracts.QoderModeDefault
	}
	return mode
}
