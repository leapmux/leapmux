package commandcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog verifies that the Command Code CLI can start and reads
// Command Code's declarative local provider catalog without creating a session.
func ProbeCatalog(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
	if _, err := providerkit.CLIVersion(ctx, commandcodeLocator, "Command Code", opts, opts.EffectiveStartupTimeout()); err != nil && !errors.Is(err, providerkit.ErrNoVersion) {
		return agent.CatalogProbe{}, err
	}
	getenv := commandcodeShellEnv(ctx, opts)
	return agent.CatalogProbe{OptionGroups: probeCatalogLocal(opts, getenv)}, nil
}

func commandcodeShellEnv(ctx context.Context, opts agent.Options) func(string) string {
	if snapshot, result := launch.ShellEnv(ctx, shellenv.Options{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Variables:  []string{"CMD_LOCAL_ONLY", "COMMANDCODE_API_ENV"},
	}); result == launch.ProbeYes {
		values := snapshot.Values
		return func(key string) string { return values[key] }
	}
	return os.Getenv
}

func isLocalOnlySetup(ctx context.Context, opts agent.Options) bool {
	home := userHome(agent.StoredSessionQuery{HomeDir: opts.HomeDir})
	return resolveLocalOnly(home, commandcodeShellEnv(ctx, opts))
}

func probeCatalogLocal(opts agent.Options, getenv func(string) string) []*leapmuxv1.AvailableOptionGroup {
	home := userHome(agent.StoredSessionQuery{HomeDir: opts.HomeDir})
	localOnly := resolveLocalOnly(home, getenv)
	models := loadModels(home, "", localOnly)
	var groups []*leapmuxv1.AvailableOptionGroup
	if len(models) > 0 {
		groups = providerkit.ModelAndEffortGroups(models, "", "", "Effort", nil)
	}
	return append(groups, providerkit.LiveGroup(permissionModeGroup, contracts.CommandCodePermissionModeDefault))
}

func resolveLocalOnly(home string, getenv func(string) string) bool {
	if val := getenv("CMD_LOCAL_ONLY"); val == "1" || val == "true" {
		return true
	}
	if home == "" {
		return false
	}
	configFile := "config.json"
	switch getenv("COMMANDCODE_API_ENV") {
	case "local":
		configFile = "config.local.json"
	case "staging":
		configFile = "config.staging.json"
	}
	raw, err := regularfile.Read(filepath.Join(home, ".commandcode", configFile), regularfile.ConfigLimit)
	if err != nil {
		return false
	}
	var cfg struct {
		LocalOnly bool `json:"localOnly"`
	}
	return json.Unmarshal(raw, &cfg) == nil && cfg.LocalOnly
}

// Start launches the native RPC host and confirms its session before input can arrive.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("Command Code side questions require an isolated launch without resume, fork, additional directories, or a login shell") //nolint:staticcheck // The name of a product.
		}
	}
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	if opts.AgentDirs == nil {
		return nil, errors.New("Command Code requires the Worker's private agent directories") //nolint:staticcheck // The name of a product.
	}
	private, err := opts.AgentDirs.New(ctx, agentDirSpec())
	if err != nil {
		return nil, fmt.Errorf("create the Command Code runtime directory: %w", err)
	}
	directory := private.Path()
	secret, err := createRuntimeDirectory(directory, opts.MemoryStartText)
	if err != nil {
		return nil, errors.Join(err, private.Close())
	}
	ctx, cancel := context.WithCancel(ctx)
	args, err := launchArgs(opts, directory)
	if err != nil {
		cancel()
		return nil, errors.Join(err, private.Close())
	}
	pinnedEnv := []string{
		"TMPDIR=" + directory, "TMP=" + directory, "TEMP=" + directory,
		"COMMANDCODE_SCRATCHPAD_BASE=" + directory, "COMMANDCODE_DISABLE_CRON=1", "COMMANDCODE_DISABLE_DURABLE_CRON=1", bridgeSecretEnv + "=" + secret,
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{Shell: opts.Shell, LoginShell: opts.LoginShell, Launch: spec, BaseArgs: args, WorkingDir: opts.WorkingDir, SetEnv: pinnedEnv})
	if err != nil {
		cancel()
		return nil, errors.Join(err, private.Close())
	}
	cmd := prepared.Cmd
	cmd.Env = envutil.PinEnv(providerkit.FinalizeAgentEnv(cmd.Environ(), opts), pinnedEnv...)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, errors.Join(err, private.Close())
	}
	stdout, stderr := pipes.Stdout(), pipes.Stderr()
	a := &Agent{
		resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		Process:      providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "Command Code", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel),
		directory:    private, bridgeSecret: secret, outputDone: make(chan struct{}),
		workingDir: opts.WorkingDir, homeDir: opts.HomeDir, clock: quartz.NewReal(),
		sideQuestion: opts.SideQuestion, sideQuestionText: opts.SideQuestionText,
		permissionMode: opts.PermissionMode(), effortChosen: launchEffort(opts) != "", children: make(map[string]*childState),
		replyProcessID: id.Generate(),
	}
	a.replies = providerkit.NativeReplyLedger{
		RequireStart:  true,
		DurableTurnID: a.commandCodeDurableTurnID,
		Provider:      "Command Code",
		AgentID:       opts.AgentID,
	}
	a.sink = agent.NewModelProgressResetSink(sink)
	if err := a.StartCmd(); err != nil {
		a.cleanupRuntime()
		return nil, err
	}
	a.DrainStderr(stderr)
	go a.readOutputLoop(stdout)
	err = a.initializeSession(opts)
	if err != nil {
		a.Stop()
		_ = a.Wait()
		return nil, a.FormatStartupError(methodInitialize, err)
	}
	home := opts.HomeDir
	if home == "" {
		home = a.PreambleMetaValue("HOME")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	a.Mu.Lock()
	model := a.model
	localOnly := a.localOnly
	a.Mu.Unlock()
	models := loadModels(home, model, localOnly)
	a.Mu.Lock()
	a.homeDir, a.models = home, models
	id := a.sessionID
	bridge := a.bridge
	a.Mu.Unlock()
	if bridge == nil {
		a.Stop()
		_ = a.Wait()
		return nil, fmt.Errorf("the native Command Code compaction bridge did not start")
	}
	a.sink.UpdateSessionID(id)
	a.sink.BroadcastStatusActive(id)
	// ConfirmedOptions leaves out an empty value. PersistSettingsRefresh deletes a
	// key that carries one, so an unchosen effort would delete an effort that the
	// Worker stored while the agent started.
	a.sink.PersistSettingsRefresh(a.SettingsSnapshot().ConfirmedOptions())
	if opts.Session.IsResume() || opts.Session.IsFork() {
		// A resumed or forked session has a cost before its first turn.
		a.readSessionCostLater()
	}
	return a, nil
}

func (a *Agent) readOutputLoop(stdout io.Reader) {
	defer close(a.outputDone)
	a.ReadOutputLoopWithEOF(a.NewOutputScanner(stdout), a.handleOutput, a.resumeFrames.ReaderExited)
	a.resumeFrames.WaitForDrain()
	a.finishStream()
}

func launchArgs(opts agent.Options, directory string) ([]string, error) {
	args := []string{"--experimental", "--rpc", "--no-auto-update", "--skip-onboarding", "--mod", filepath.Join(directory, "bridge.mjs")}
	if opts.SideQuestion {
		args = append(args, "--no-session")
	}
	for _, dir := range opts.AdditionalDirs {
		args = append(args, "--add-dir", dir)
	}
	if resumeID := opts.Session.SessionID; resumeID != "" {
		id, err := (commandcodeProvider{}).ResolveResumeHandle(resumeID, opts.HomeDir)
		if err != nil {
			return nil, providerkit.ResumeFailedError(resumeID, err)
		}
		args = append(args, "--resume", id)
		if opts.Session.IsFork() {
			args = append(args, "--fork-session")
		}
	}
	if model := opts.Model(); model != "" && model != agent.DefaultModelSentinel {
		args = append(args, "--model", model)
	}
	if effort := launchEffort(opts); effort != "" {
		args = append(args, "--effort", effort)
	}
	switch opts.PermissionMode() {
	case "", contracts.CommandCodePermissionModeDefault:
		args = append(args, "--permission-mode", "standard")
	case contracts.CommandCodePermissionModePlan:
		args = append(args, "--plan")
	case contracts.CommandCodePermissionModeBypass:
		args = append(args, "--yolo")
	default:
		return nil, fmt.Errorf("the Command Code permission mode %q is invalid", opts.PermissionMode())
	}
	return args, nil
}

// launchEffort is the level that the launch states: a stored level, or "" for
// an agent that stores none or `auto`, which is no native tier. With no level,
// the host's configuration decides.
func launchEffort(opts agent.Options) string {
	if effort := opts.Effort(); effort != agent.EffortAuto {
		return effort
	}
	return ""
}

// applyState adopts the host's session state, at startup and after every
// update. The host's level is the effort only while someone chose one
// (effortChosen); otherwise it is only observed.
func (a *Agent) applyState(raw json.RawMessage) error {
	state, err := decodeState(raw)
	if err != nil {
		return err
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.adoptStateLocked(state)
}

// decodeState decodes and validates one `initialize` or `session/state` reply.
func decodeState(raw json.RawMessage) (stateResponse, error) {
	var state stateResponse
	if err := json.Unmarshal(raw, &state); err != nil {
		return stateResponse{}, fmt.Errorf("decode the Command Code session: %w", err)
	}
	if state.ProtocolVersion != protocolVersion || state.Session.ID == "" || state.Session.Model == "" {
		return stateResponse{}, fmt.Errorf("the Command Code host returned an invalid session or protocol version")
	}
	if mode := state.Session.PermissionMode; mode != contracts.CommandCodePermissionModeDefault && mode != contracts.CommandCodePermissionModePlan && mode != contracts.CommandCodePermissionModeBypass {
		return stateResponse{}, fmt.Errorf("the Command Code host reported unsupported permission mode %q", mode)
	}
	return state, nil
}

// adoptStateLocked stores a decoded host state. The caller holds a.Mu.
func (a *Agent) adoptStateLocked(state stateResponse) error {
	if a.sessionID != "" && state.Session.ID != a.sessionID {
		return fmt.Errorf("the Command Code settings reply replaced session %q with %q", a.sessionID, state.Session.ID)
	}
	a.sessionID, a.model, a.permissionMode = state.Session.ID, state.Session.Model, state.Session.PermissionMode
	a.effort = ""
	if state.Session.Effort != nil {
		a.effort = *state.Session.Effort
	}
	return nil
}

func (a *Agent) Stop() {
	a.Process.Stop()
	if a.outputDone != nil {
		<-a.outputDone
	}
	a.cleanupRuntime()
}

func (a *Agent) Wait() error {
	err := a.Process.Wait()
	if a.outputDone != nil {
		<-a.outputDone
	}
	a.cleanupRuntime()
	return err
}

// confirmLaunchEffort makes the host hold the effort that the launch requested.
//
// Command Code 1.93.5 applies `--effort` as an in-memory override for the model of the flag. A
// relaunch with `--resume` then restores the last effort change of the session, so the first
// state that the host reports can hold that level instead of the requested one. The state of the
// host is the answer that LeapMux surfaces, so the user would see a tier that they did not
// choose, and the next turn would run on it. When the state differs, this asks for the effort
// through `session/set_effort` and reads the state again.
//
// An empty level requests no tier, so nothing is sent, and the host's own level decides. A
// refusal keeps the state that the host reported: the model can offer no such tier, and a refusal
// must not fail a startup that the host completed.
func (a *Agent) confirmLaunchEffort(want string, timeout time.Duration) error {
	if want == "" {
		return nil
	}
	a.Mu.Lock()
	held := a.effort
	a.Mu.Unlock()
	if held == want {
		return nil
	}
	if _, err := a.request(methodSetEffort, map[string]string{"effort": want}, timeout); err != nil {
		slog.Warn("confirm the launch effort of Command Code", "effort", want, "held", held, "error", err)
		return nil
	}
	raw, err := a.request(methodSessionState, nil, timeout)
	if err != nil {
		return fmt.Errorf("read the Command Code state after the launch effort: %w", err)
	}
	return a.applyState(raw)
}

func (a *Agent) initializeSession(opts agent.Options) error {
	timeout := opts.EffectiveStartupTimeout()
	reply, err := a.request(methodInitialize, nil, timeout)
	if err != nil {
		return err
	}
	state, err := decodeState(reply)
	if err != nil {
		return err
	}
	if opts.Session.IsFork() && !agent.ValidForkID(opts.Session.ForkID(), state.Session.ID) {
		return fmt.Errorf("the Command Code fork returned its source session")
	}
	if opts.ResumeOutput != nil {
		if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: opts.Session.ResumeID(), ObservedID: state.Session.ID}); err != nil {
			return err
		}
	}
	a.Mu.Lock()
	err = a.adoptStateLocked(state)
	a.Mu.Unlock()
	if err != nil {
		a.resumeFrames.Discard()
		return err
	}
	a.resumeFrames.Release()
	return a.confirmLaunchEffort(launchEffort(opts), timeout)
}
