package droid

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog launches `droid exec`, runs `initialize_session` to read the
// live model and effort catalog, and exits without applying launch auto-effort
// mutations.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	a, err := startProcess(ctx, opts, agent.NewProbeProviderServices(), droidLaunch{spec: spec, shutdownGrace: registration.ShutdownGrace})
	if err != nil {
		return nil, err
	}
	defer func() {
		a.Stop()
		_ = a.Wait()
	}()
	return a.OptionGroups(), nil
}

// droidDisableAutoUpdateEnv turns off the update that Droid starts from its TUI,
// its daemon and `droid update`: a download that replaces its own executable.
// `droid exec` never reaches the updater, but a `droid` that the agent's own tool
// starts inherits the variable. Only `0` and `false` turn it off; any other value
// takes the default of the build, which is off in the npm build and may be on in
// another.
const droidDisableAutoUpdateEnv = "FACTORY_DROID_AUTO_UPDATE_ENABLED=0"

// Start launches `droid exec --input-format stream-jsonrpc` and opens the
// agent's session. A stored Auto is stated after the handshake
// (stateLaunchAutoEffort), because the model's default arrives in its reply.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	a, err := startProcess(ctx, opts, sink, droidLaunch{spec: spec, shutdownGrace: registration.ShutdownGrace})
	if err != nil {
		return nil, err
	}
	if opts.Effort() == agent.EffortAuto {
		a.stateLaunchAutoEffort()
	}
	return a, nil
}

// startProcess runs the CLI and completes the stream-jsonrpc handshake. A
// child session starts through it too, without Start's own setup.
func startProcess(ctx context.Context, opts agent.Options, sink agent.ProviderServices, launchConfig droidLaunch) (*Agent, error) {
	ctx, cancel := context.WithCancel(ctx)
	settingsPath, cleanupSettings, err := writeRuntimeSettings(opts)
	if err != nil {
		cancel()
		return nil, err
	}

	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Launch:     launchConfig.spec,
		BaseArgs:   droidLaunchArgs(opts, settingsPath),
		SetEnv:     []string{droidDisableAutoUpdateEnv},
		WorkingDir: opts.WorkingDir,
	})
	if err != nil {
		cancel()
		cleanupSettings()
		return nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Environ(), opts)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		cancel()
		cleanupSettings()
		return nil, err
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		Process:         providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "droid", ShutdownGrace: launchConfig.shutdownGrace}, pipes, ctx, cancel),
		sink:            agent.NewModelProgressResetSink(sink),
		workingDir:      opts.WorkingDir,
		homeDir:         opts.HomeDir,
		clock:           quartz.NewReal(),
		launchOpts:      opts,
		launch:          launchConfig,
		settings:        droidSettings{effortChoice: droidLaunchChoice(opts)},
		onTurnEnd:       launchConfig.onTurnEnd,
		cleanupSettings: cleanupSettings,
	}
	if err := a.StartCmd(); err != nil {
		cancel()
		cleanupSettings()
		return nil, err
	}
	a.DrainStderr(stderrPipe)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}

	go a.ReadLines(a.NewOutputScanner(stdout), a.handleFrame)

	if err := a.handshake(opts); err != nil {
		cleanup()
		phase := "initialize_session"
		if strings.TrimSpace(opts.Session.ForkID()) != "" {
			phase = "fork_session"
		}
		return nil, a.FormatStartupError(phase, err)
	}
	return a, nil
}

// droidLaunchArgs returns the arguments of the CLI. settingsPath is the runtime
// settings file, or "" when the launch writes none.
func droidLaunchArgs(opts agent.Options, settingsPath string) []string {
	args := append([]string{}, droidBaseArgs...)
	if settingsPath != "" {
		args = append(args, "--settings", settingsPath)
	}
	// The session API controls autonomy at startup and during live changes.
	// --auto is ignored by stream-jsonrpc, while --skip-permissions-unsafe
	// overrides later autonomy changes for the lifetime of the process.
	if opts.Model() != "" {
		args = append(args, "--model", opts.Model())
	}
	if effort := droidLaunchEffort(opts); effort != "" {
		args = append(args, "--reasoning-effort", effort)
	}
	if initialCwd := droidInitialCwd(opts); initialCwd != "" {
		args = append(args, "--cwd", initialCwd)
	}
	return args
}

// droidLaunchChoice is who decides the effort when the process starts: a stored
// level is a choice; no effort, and Auto until stateLaunchAutoEffort states it,
// leave the user's Droid settings deciding.
func droidLaunchChoice(opts agent.Options) droidEffortChoice {
	if droidLaunchEffort(opts) != "" {
		return droidEffortLevel
	}
	return droidEffortUnchosen
}

// droidLaunchEffort returns the level that the launch states: the stored level,
// or "" for an agent that stores none or Auto. Droid has no `auto` level, and
// with no level Droid takes the level of the user's Droid settings. Start states
// Auto after the handshake (stateLaunchAutoEffort).
func droidLaunchEffort(opts agent.Options) string {
	if effort := opts.Effort(); effort != agent.EffortAuto {
		return effort
	}
	return ""
}

// stateLaunchAutoEffort makes a session that started with Auto stored run the
// model's default. The handshake states no level for Auto, so Droid runs the
// level of the user's Droid settings, and its reply carries the catalog that
// holds the model's default. This states that default when Droid runs another
// level, then records the Auto choice. A model that states no default, or a
// refused request, leaves the effort unchosen: the agent observes the level
// that Droid runs and reports no effort, so the stored Auto stays for the next
// launch. Neither fails a startup that Droid completed.
func (a *Agent) stateLaunchAutoEffort() {
	a.settingsApplyMu.Lock()
	defer a.settingsApplyMu.Unlock()
	a.Mu.Lock()
	current := a.settings
	level := droidModelDefaultEffort(a.catalog.models, current.model)
	a.Mu.Unlock()
	if level == "" {
		slog.Warn("droid model states no default effort for the stored Auto", "agent_id", a.AgentID(), "model", current.model)
		return
	}
	// The choice precedes the request, so the readback of the request keeps Auto.
	a.recordEffortChoice(droidEffortAuto)
	if level == current.reasoningEffort {
		return
	}
	if err := a.applyNativeSettings(updateSettingsParams{ReasoningEffort: level}); err != nil {
		a.recordEffortChoice(droidEffortUnchosen)
		slog.Warn("droid refused the default effort of the stored Auto", "agent_id", a.AgentID(), "model", current.model, "error", err)
	}
}

// droidInitialCwd returns the --cwd passed when starting Droid. A cross-directory
// fork starts in ForkSourceWorkingDir so load_session finds the cwd-keyed source
// session before switching to WorkingDir via droid.change_working_directory.
func droidInitialCwd(opts agent.Options) string {
	if strings.TrimSpace(opts.Session.ForkID()) != "" && strings.TrimSpace(opts.Session.ForkSourceWorkingDir()) != "" {
		return opts.Session.ForkSourceWorkingDir()
	}
	return opts.WorkingDir
}

// handshake initializes a new session, loads a saved session, or forks an
// existing session, then waits for the native reply before a caller can send
// input.
func (a *Agent) handshake(opts agent.Options) error {
	if err := opts.ValidateSessionSource(); err != nil {
		return err
	}
	resumeID := strings.TrimSpace(opts.Session.ResumeID())
	forkID := strings.TrimSpace(opts.Session.ForkID())
	var (
		method string
		params any
	)
	switch {
	case forkID != "":
		// Suppress replayed notifications across all three fork-handshake steps
		// (source load, fork, and forked-session load); dispatchFrame clears the
		// flag on the final leapmux-init reply before live notifications arrive.
		a.Mu.Lock()
		a.suppressForkReplay = true
		a.Mu.Unlock()
		defer func() {
			a.Mu.Lock()
			a.suppressForkReplay = false
			a.Mu.Unlock()
		}()
		forkedID, err := a.forkSessionDuringHandshake(opts, forkID)
		if err != nil {
			return err
		}
		resumeID = forkedID
		method = droidMethodLoadSession
		params = loadSessionParams{SessionID: forkedID}
	case resumeID != "":
		method = droidMethodLoadSession
		params = loadSessionParams{SessionID: resumeID}
	default:
		machineID, err := droidMachineID()
		if err != nil {
			return err
		}
		method = droidMethodInitializeSession
		params = initializeParams{
			Cwd:             opts.WorkingDir,
			MachineID:       machineID,
			Model:           opts.Model(),
			ReasoningEffort: droidLaunchEffort(opts),
			AutonomyMode:    droidAutonomyForMode(opts.PermissionMode()),
		}
	}
	a.Mu.Lock()
	a.startupReply = make(chan error, 1)
	if resumeID != "" {
		a.sessionID = resumeID
	}
	reply := a.startupReply
	a.Mu.Unlock()
	defer func() {
		a.Mu.Lock()
		a.startupReply = nil
		a.Mu.Unlock()
	}()
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	env := newDroidEnvelope(droidTypeRequest)
	env.ID = droidInitRequestID
	env.Method = method
	env.Params = raw
	line, err := env.Marshal()
	if err != nil {
		return err
	}
	if err := a.WriteStdin(append(line, '\n')); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.Context(), opts.EffectiveStartupTimeout())
	defer cancel()
	var initErr error
	select {
	case initErr = <-reply:
	case <-a.ProcessDone():
		select {
		case initErr = <-reply:
		default:
			initErr = errAgentStopped
		}
	case <-ctx.Done():
		initErr = ctx.Err()
	}
	if initErr != nil {
		return initErr
	}
	forkSourceDir := opts.Session.ForkSourceWorkingDir()
	if forkID != "" &&
		strings.TrimSpace(forkSourceDir) != "" &&
		opts.WorkingDir != "" &&
		forkSourceDir != opts.WorkingDir {
		if _, err := a.callStartupRPC(
			droidMethodChangeWorkingDirectory,
			changeWorkingDirectoryParams{WorkingDirectory: opts.WorkingDir},
			opts.EffectiveStartupTimeout(),
		); err != nil {
			return fmt.Errorf("change working directory to %q after fork: %w", opts.WorkingDir, err)
		}
	}
	return nil
}

// forkSessionDuringHandshake loads the source session into Droid (required
// because droid.fork_session operates on the active session) and invokes
// droid.fork_session, returning the newly created session ID without emitting
// the source session ID to the Worker.
func (a *Agent) forkSessionDuringHandshake(opts agent.Options, sourceSessionID string) (string, error) {
	timeout := opts.EffectiveStartupTimeout()
	if _, err := a.callStartupRPC(droidMethodLoadSession, loadSessionParams{SessionID: sourceSessionID}, timeout); err != nil {
		return "", fmt.Errorf("load source session %q before fork: %w", sourceSessionID, err)
	}
	forkResp, err := a.callStartupRPC(droidMethodForkSession, struct{}{}, timeout)
	if err != nil {
		return "", err
	}
	var result struct {
		NewSessionID string `json:"newSessionId"`
		SessionID    string `json:"sessionId"`
		Session      struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(forkResp.Result, &result); err != nil {
		return "", fmt.Errorf("read droid fork_session result: %w", err)
	}
	newID := cmp.Or(
		strings.TrimSpace(result.NewSessionID),
		strings.TrimSpace(result.SessionID),
		strings.TrimSpace(result.Session.ID),
	)
	if newID == "" {
		return "", errors.New("droid fork_session returned no new session id")
	}
	if newID == sourceSessionID {
		return "", fmt.Errorf("droid fork_session returned the source session ID %q", sourceSessionID)
	}
	return newID, nil
}

// callStartupRPC sends one JSON-RPC request during startup and awaits its reply.
func (a *Agent) callStartupRPC(method string, params any, timeout time.Duration) (droidEnvelope, error) {
	id := a.nextRequestID()
	reply := a.registerReply(id)
	defer a.unregisterReply(id)
	if err := a.writeRequest(id, method, params); err != nil {
		return droidEnvelope{}, err
	}
	resp, err := providerkit.AwaitReply(&a.Process, a.Context(), reply, method, timeout)
	if err != nil {
		return droidEnvelope{}, err
	}
	if resp.Error != nil {
		return droidEnvelope{}, resp.Error
	}
	return resp, nil
}

// droidMachineID returns a stable machine identifier. The CLI requires it on
// initialize_session.
func droidMachineID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// writeRuntimeSettings writes the BYOK settings file the CLI merges for this
// process only. It returns the path and a cleanup function.
func writeRuntimeSettings(opts agent.Options) (string, func(), error) {
	model := strings.TrimSpace(opts.Model())
	if model == "" {
		return "", func() {}, nil
	}
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	dir := filepath.Join(home, ".factory")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", func() {}, err
	}
	file, err := os.CreateTemp(dir, "leapmux-runtime-settings-*.json")
	if err != nil {
		return "", func() {}, err
	}
	defaults := map[string]any{
		"model":        model,
		"autonomyMode": droidAutonomyForMode(opts.PermissionMode()),
	}
	// With no level the key stays out, so the user's Droid settings decide.
	// Droid 1.23.0 also ignores an empty level here, but an absent key states
	// that intent without relying on how Droid merges the files.
	if effort := droidLaunchEffort(opts); effort != "" {
		defaults["reasoningEffort"] = effort
	}
	settings := map[string]any{"sessionDefaultSettings": defaults}
	raw, err := json.Marshal(settings)
	if err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", func() {}, err
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", func() {}, err
	}
	_ = file.Close()
	path := file.Name()
	return path, func() { _ = os.Remove(path) }, nil
}

// FormatStartupError wraps a startup failure with the phase name.
func (a *Agent) FormatStartupError(phase string, err error) error {
	return a.Process.FormatStartupError(phase, err)
}
