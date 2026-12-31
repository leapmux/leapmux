package pi

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// piResumeArgs builds the `--session` argument that reopens a prior Pi session,
// or nothing when there is no handle to reopen.
//
// Resume happens at LAUNCH and not through a switch_session RPC after startup,
// for two reasons. `--session` reaches Pi's own resolver, which takes either
// shape of handle -- a session file path, or a bare session ID that it matches
// against the sessions of this working directory -- while the RPC takes a path
// and nothing else. And the RPC does not fail on a path that identifies no file: Pi
// starts an EMPTY session at that path and answers success, so a handle that
// identified no session became a new file in the working directory and looked like a
// resume.
//
// The value this reads is NOT the one OpenAgent validated.
// agentOutputSink.UpdateSessionID writes whatever Pi reports into the
// `agent_session_id` column, and resolveResumeSessionID hands that column back
// here on every restart. So the rule runs again at the argv sink, which is the
// same split claudeResumeArgs documents. A handle that fails the rule fails the
// start; see providerkit.ResumeFailedError.
//
// It sends the handle that ResolveResumeHandle RETURNS, never the stored one.
// The path rule normalizes as it checks -- it drops control characters, trims
// edge whitespace, expands `~` and cleans the path -- and Pi opens a session
// file without requiring that it exists, so sending the stored string started
// an EMPTY session at a filename nobody typed whenever the two differed.
//
// One case reaches Pi and this cannot answer it: a bare session ID that matches
// no session of THIS working directory, but does match one somewhere else. Pi
// then asks on stdin whether to fork it, nothing answers in RPC mode, and the
// startup handshake fails on the get_state timeout. That failure is visible,
// unlike the empty session the RPC path created.
func piResumeArgs(resumeSessionID, homeDir string) ([]string, error) {
	if resumeSessionID == "" {
		return nil, nil
	}
	resolved, err := (piProvider{}).ResolveResumeHandle(resumeSessionID, homeDir)
	if err != nil {
		return nil, providerkit.ResumeFailedError(resumeSessionID,
			fmt.Errorf("the stored Pi session handle is not valid: %w", err))
	}
	return []string{"--session", resolved}, nil
}

var _ agent.StartFunc = Start

// Start starts a `pi --mode rpc` process and performs the startup handshake.
//
// A resume Pi cannot honour fails the WHOLE start, and that is deliberate.
// `--session` is on the launch line rather than in a post-startup RPC, so Pi
// settles the session before it enters RPC mode: it exits 1 when no session
// matches the handle, and exits 1 in RPC mode when the session file identifies a
// working directory that no longer exists — which happens here whenever a git
// worktree is removed. The switch_session step this replaced warned and
// continued on a fresh session instead; the launch flag cannot, because the
// process is already gone by the time the handshake times out.
//
// The failure is visible, which the RPC path's was not: switch_session answered
// SUCCESS for a path that named no file, so Pi wrote a new empty session there
// and the user saw a resumed tab with no history. Nothing clears
// `agent_session_id` after a failed start, so a stored handle that Pi refuses
// keeps failing until `/clear` replaces it -- which is what providerkit.ResumeFailedError
// tells the user to send.
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches `pi --mode rpc --no-session`, runs `get_state` and
// `get_available_models`, and exits without creating a session file or writing
// a steer extension.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, cleanup, err := launchPi(ctx, opts, services, piLaunchSpec{
		baseArgs: []string{"--mode", "rpc", "--no-session"},
	})
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer cleanup()
	timeout := opts.EffectiveStartupTimeout()
	modelsRaw, err := a.sendPiCommand(CommandGetAvailableModels, nil, timeout)
	if err != nil {
		return agent.CatalogProbe{}, a.FormatStartupError(CommandGetAvailableModels, err)
	}
	var signIn leapmuxv1.AgentSignInState
	if len(bytes.TrimSpace(modelsRaw)) > 0 {
		if decodeErr := a.applyAvailableModels(modelsRaw); decodeErr != nil {
			slog.Warn("pi get_available_models unmarshal failed", "error", decodeErr)
		} else {
			a.Mu.Lock()
			hasModels := len(a.availableModels) > 0
			a.Mu.Unlock()
			if hasModels {
				signIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN
			} else {
				signIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
			}
		}
	}
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       signIn,
	}, nil
}

func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion && (opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) != 0 || opts.LoginShell) {
		return nil, errors.New("a Pi side question requires isolated launch settings")
	}
	if err := opts.ValidateSessionSource(); err != nil {
		return nil, err
	}
	if opts.AgentDirs == nil {
		return nil, fmt.Errorf("the Pi provider requires the Worker's private agent directories")
	}
	var (
		resumeArgs []string
		forkedPath string
		err        error
	)
	removeForkedSession := func() {
		if forkedPath != "" {
			_ = os.Remove(forkedPath)
		}
	}
	if opts.Session.IsFork() {
		launchEnv := providerkit.FinalizeAgentEnv(os.Environ(), opts)
		forkedPath, err = forkPiSessionFile(
			providerkit.StoredSessionQueryForLaunch(opts.HomeDir, launchEnv),
			opts.Session.ForkID(),
			opts.Session.ForkSourceWorkingDir(),
			opts.WorkingDir,
		)
		if err != nil {
			return nil, err
		}
		resumeArgs = []string{"--session", forkedPath}
	} else {
		resumeArgs, err = piResumeArgs(opts.Session.ResumeID(), opts.HomeDir)
		if err != nil {
			return nil, err
		}
	}
	if opts.ResumeOutput != nil {
		if len(resumeArgs) != 2 {
			return nil, agent.ErrResumeUnverified
		}
		if err := opts.ResumeOutput.CheckFileArgument(resumeArgs[1], restartFileIdentity, providerkit.SessionFileHandleIsPath(resumeArgs[1])); err != nil {
			return nil, err
		}
	}
	registration := Registration()
	directory, err := opts.AgentDirs.New(ctx, *registration.AgentDir)
	if err != nil {
		removeForkedSession()
		return nil, err
	}
	var (
		baseArgs    []string
		steerBridge *piSteerBridge
	)
	if opts.SideQuestion {
		baseArgs = []string{"--mode", "rpc", "--no-session", "--no-tools", "--tools", "read,grep,find,ls", "--no-extensions", "--no-mcp"}
	} else {
		var extensionPath string
		extensionPath, steerBridge, err = writePiSteerBridge(directory.Path())
		if err != nil {
			removeForkedSession()
			return nil, errors.Join(err, directory.Close())
		}
		baseArgs = append([]string{"--mode", "rpc", "--extension", extensionPath}, resumeArgs...)
	}

	a, cleanup, err := launchPi(ctx, opts, sink, piLaunchSpec{
		baseArgs:            baseArgs,
		directory:           directory,
		steerBridge:         steerBridge,
		removeForkedSession: removeForkedSession,
	})
	if err != nil {
		return nil, err
	}

	timeout := opts.EffectiveStartupTimeout()
	if err := a.verifyResumeFile(); err != nil {
		cleanup()
		return nil, err
	}
	a.resumeFrames.Release()
	commandsKnown := false
	if !opts.SideQuestion {
		commandsKnown = a.refreshPiCommands(timeout)
		a.schedulePiGoalRefresh(true)
	}

	// 2. get_available_models — best-effort; failure logs and continues.
	modelsRaw, err := a.sendPiCommand(CommandGetAvailableModels, nil, timeout)
	if err != nil {
		slog.Warn("pi get_available_models failed", "agent_id", a.AgentID(), "error", err)
	} else if err := a.applyAvailableModels(modelsRaw); err != nil {
		slog.Warn("pi get_available_models unmarshal failed", "agent_id", a.AgentID(), "error", err)
	}

	// 3. The stored model and effort.
	a.applyLaunchSettings(opts.Model(), opts.Effort(), timeout)

	a.Mu.Lock()
	sessionID, sessionFile := a.sessionIdentityLocked(), a.sessionFile
	a.Mu.Unlock()
	sink.UpdateSessionID(sessionID)
	if sessionFile != "" {
		sink.UpdateSessionHandle(sessionFile)
	}
	sink.BroadcastStatusActive(sessionID)
	if !opts.SideQuestion {
		// Best-effort: hydrate cost/context for resumed Pi sessions immediately
		// on a goroutine so startup readiness is not gated on a usage RPC.
		// Failures are non-fatal; message_end / agent_end keep updating usage.
		go func() {
			// One failed catalog read at startup would otherwise switch goal control and
			// the extension-command dispatch off for the life of the process, because
			// nothing else asks again until the session changes.
			if !commandsKnown {
				a.refreshPiGoalControl()
			}
			_, _ = a.refreshPiSessionStats(piSessionStatsTimeout(timeout))
		}()
	}

	return a, nil
}

type piLaunchSpec struct {
	baseArgs            []string
	directory           *agentdir.Dir
	steerBridge         *piSteerBridge
	removeForkedSession func()
}

func launchPi(ctx context.Context, opts agent.Options, sink agent.ProviderServices, spec piLaunchSpec) (*Agent, func(), error) {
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
	// Pi has no --working-dir flag (it uses the process cwd). Wrap
	// already sets cmd.Dir to opts.WorkingDir, so the agent picks up the right
	// directory implicitly.
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Launch:     launchSpec,
		BaseArgs:   spec.baseArgs,
		WorkingDir: opts.WorkingDir,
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

	// The thinking level starts empty. The first get_state records the level that the
	// session runs (effectiveThinkingLevel), and applyLaunchSettings then states the
	// stored effort.
	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		Process:          providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "pi", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel),
		model:            opts.Model(),
		provider:         cmp.Or(opts.Options[OptionProvider], DefaultProvider),
		workingDir:       opts.WorkingDir,
		sink:             sink,
		directory:        spec.directory,
		sideQuestionText: opts.SideQuestionText,
		steerBridge:      spec.steerBridge,
	}
	a.sink = agent.NewModelProgressResetSink(a.sink)

	if err := a.StartCmd(); err != nil {
		return failLaunch(err)
	}
	a.DrainStderr(stderrPipe)

	scanner := a.NewOutputScanner(stdout)
	go a.ReadOutputWithEOF(scanner, a.handlePiResponse, a.handleOutput, a.resumeFrames.ReaderExited)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
		removeForked()
	}

	timeout := opts.EffectiveStartupTimeout()

	// 1. get_state — confirms the process is alive and yields the session
	//    handle plus the in-process model/thinking values that act as the
	//    starting point for any opts overrides. A resume already happened:
	//    `--session` selected the session before Pi entered RPC mode, so this
	//    reports the resumed session's file and needs no follow-up.
	stateRaw, err := a.sendPiCommand(CommandGetState, nil, timeout)
	if err != nil {
		cleanup()
		return nil, nil, a.FormatStartupError(CommandGetState, err)
	}
	a.applyStateResponse(stateRaw)
	return a, cleanup, nil
}

// applyLaunchSettings makes the new session run the stored model and effort.
//
// The launch passes no thinking level, so a resumed session restores its last level,
// and a new one takes the level of the Pi settings. An empty effort states no level:
// nobody chose one, so the selection stays empty and the agent observes the level that
// Pi runs, which LeapMux never stores. A stored level that Pi already runs becomes the
// selection without a command. A stored Auto is always stated, because no level that
// Pi reports tells Auto apart. The model goes first, because set_model takes the level
// of the Pi settings.
func (a *Agent) applyLaunchSettings(model, effort string, timeout time.Duration) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	end := a.beginSettingsChange()
	defer end()
	a.Mu.Lock()
	running := a.model
	a.Mu.Unlock()
	if model != "" && model != running {
		if err := a.applyModel(model, a.providerForModel(model), timeout); err != nil {
			slog.Warn("pi set_model on startup failed", "agent_id", a.AgentID(), "model", model, "error", err)
		}
	}

	if effort == "" {
		return
	}
	a.Mu.Lock()
	runs := effort != agent.EffortAuto && effort == a.effectiveThinkingLevel
	if runs {
		a.thinkingLevel = effort
	}
	a.Mu.Unlock()
	if runs {
		return
	}
	// A refused level leaves the selection empty, as startup began, and the agent then
	// observes the level that Pi runs.
	if err := a.applyThinkingLevel(effort, timeout); err != nil {
		slog.Warn("pi set_thinking_level on startup failed", "agent_id", a.AgentID(), "level", effort, "error", err)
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
