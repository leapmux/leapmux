package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/version"
)

// The worker states these Codex CLI features at launch.
const (
	codexMemoriesFeature          = "memories"
	codexMultiAgentV2Feature      = "multi_agent_v2"
	codexCodeModeInterruptFeature = "code_mode_interrupt"
)

// Codex methods that no contract table lists because only Go reads them. The
// opt-out list in codexOptedOutNotificationMethods uses them.
const (
	codexMethodTurnDiffUpdated               = "turn/diff/updated"
	codexMethodAccountGatewayOAuthChanged    = "account/gatewayOAuth/changed"
	codexMethodThreadReverted                = "thread/reverted"
	codexMethodThreadQueueChanged            = "thread/queue/changed"
	codexMethodThreadEnvironmentConnected    = "thread/environment/connected"
	codexMethodThreadEnvironmentDisconnected = "thread/environment/disconnected"
	codexMethodRawResponseCompleted          = "rawResponse/completed"
	codexMethodItemFileChangePatchUpdated    = "item/fileChange/patchUpdated"
	codexMethodModelRerouted                 = "model/rerouted"
)

// codexOptedOutNotificationMethods lists the Codex notifications that LeapMux
// never wants. `initialize` sends the list, so Codex writes none of these
// frames. Methods that Codex sends only after a request LeapMux never makes are
// absent: they cannot arrive.
var codexOptedOutNotificationMethods = []string{
	// The correlated revert response confirms the operation. LeapMux retains its own transcript.
	codexMethodThreadReverted,
	// One streaming diff per tool call. The tool card already shows the change.
	codexMethodTurnDiffUpdated,
	// Opaque moderation metadata. The Codex TUI ignores it.
	contracts.CodexMethodTurnModerationMetadata,
	// Account state that LeapMux does not display.
	codexMethodAccountGatewayOAuthChanged,
	// LeapMux reads the thread/start response.
	contracts.CodexMethodThreadStarted,
	// Read cursors for multi-client apps.
	contracts.CodexMethodThreadReadStateChanged,
	// Another Codex client's queue.
	codexMethodThreadQueueChanged,
	// A remote environment. LeapMux runs local processes.
	codexMethodThreadEnvironmentConnected,
	// A remote environment. LeapMux runs local processes.
	codexMethodThreadEnvironmentDisconnected,
	// Skill discovery state has no transcript row and no session state.
	contracts.CodexMethodSkillsChanged,
	// Remote-control transport state does not describe the LeapMux session.
	contracts.CodexMethodRemoteControlStatusChanged,
	// A hook start has no outcome and no content.
	contracts.CodexMethodHookStarted,
	// An off-by-default streaming feature that would write one raw row per update.
	codexMethodItemFileChangePatchUpdated,
	// The paired warning explains the reroute, and the model display follows
	// thread/settings/updated.
	codexMethodModelRerouted,
}

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches `codex app-server`, runs `initialize` + `model/list` +
// permission discovery, and exits without calling `thread/start` so no empty
// Codex session rollout is created.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, cleanup, modelCatalog, _, err := connectCodex(ctx, opts, services)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer cleanup()
	models := <-modelCatalog
	if len(models) == 0 {
		if err := ctx.Err(); err != nil {
			return agent.CatalogProbe{}, err
		}
		signIn := a.probeAccountSignIn()
		return agent.CatalogProbe{SignIn: signIn}, errors.New("codex model discovery returned no models")
	}
	a.Mu.Lock()
	a.availableModels = models
	a.reconcileModelCatalog()
	a.Mu.Unlock()
	signIn := a.probeAccountSignIn()
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       signIn,
	}, nil
}

// codexInitializeParams builds the `initialize` request: the client identity
// and the capabilities the worker opts into or out of.
func codexInitializeParams() map[string]any {
	return map[string]any{
		"clientInfo": map[string]string{"name": "leapmux", "title": "LeapMux", "version": version.Value},
		"capabilities": map[string]any{
			"experimentalApi":           true,
			"optOutNotificationMethods": codexOptedOutNotificationMethods,
		},
	}
}

// Start starts a Codex agent process and performs the JSON-RPC handshake.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion && (opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) != 0 || opts.LoginShell) {
		return nil, errors.New("a Codex side question requires isolated launch settings")
	}
	a, cleanup, modelCatalog, permissions, err := connectCodex(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	timeout := opts.EffectiveStartupTimeout()
	a.Mu.Lock()
	presetErr := opts.CheckRequiredPermissionPreset(a.selectablePermissionValueLocked(permissions))
	a.Mu.Unlock()
	if presetErr != nil {
		cleanup()
		<-modelCatalog
		return nil, presetErr
	}

	// 4. Send "thread/start", "thread/resume", or "thread/fork" request.
	threadParams := codexThreadParams(opts.Model(), opts.WorkingDir, permissions, a.serviceTier, a.developerInstructions(opts.WorkingDir, opts.MemoryStartText, timeout))

	// The method is the label that FormatStartupError prefixes the failure with.
	threadMethod := "thread/start"
	switch {
	case opts.Session.IsFork():
		threadMethod = "thread/fork"
	case opts.Session.IsResume():
		threadMethod = "thread/resume"
	}

	// Publish the resume target BEFORE the request goes out. thread/resume
	// pushes unsolicited notifications for the thread -- among them the session
	// goal snapshot -- and the read loop is already running and serialized ahead
	// of the response. Assigning threadID only after startOrResumeThread
	// returned meant every one of those arrived while a.threadID was still "",
	// so isMainThreadID rejected them and the resumed goal was dropped.
	//
	// Do NOT pre-assign threadID for thread/fork: Codex allocates a new thread ID
	// in its response, which we adopt below.
	if resumeID := opts.Session.ResumeID(); resumeID != "" {
		a.Mu.Lock()
		a.threadID = resumeID
		a.Mu.Unlock()
		// Mark the handshake, so the unsolicited reports it triggers are read as
		// restatements rather than as events the user just caused.
		a.resumingThread.Store(true)
	}

	var thread codexThreadResult
	if opts.Session.IsFork() {
		thread, err = a.forkThread(threadParams, opts.Session.ForkID(), timeout)
	} else {
		thread, err = a.startOrResumeThread(threadParams, opts.Session.ResumeID(), timeout)
	}
	if err != nil {
		// Clear on BOTH exits, and not with a defer. A defer here is
		// function-scoped, not block-scoped, so the flag would stay set through
		// the model query and the settings publication that follow. Every goal
		// report Codex made in that window would count as a restatement, and a
		// real transition would never reach the transcript.
		a.resumingThread.Store(false)
		cleanup()
		// Stop ends the pending model request before this join.
		<-modelCatalog
		return nil, a.FormatStartupError(threadMethod, err)
	}
	if err := opts.CheckRequiredPermissionPreset(func(id string) string {
		if value := thread.settings[id]; value != nil {
			return *value
		}
		return ""
	}); err != nil {
		a.resumingThread.Store(false)
		cleanup()
		<-modelCatalog
		return nil, &agent.PermissionPresetSessionError{ResumeHandle: thread.ID, Err: err}
	}
	if a.resumeOutput != nil {
		if err := a.resumeOutput.Confirm(agent.ResumeProof{ExpectedID: opts.Session.ResumeID(), ObservedID: thread.ID}); err != nil {
			a.resumingThread.Store(false)
			a.resumeFrames.Discard()
			cleanup()
			<-modelCatalog
			return nil, err
		}
	}
	// Under the lock: the read loop has been running since before the handshake
	// and reads threadID through isMainThreadID on every routed notification.
	a.Mu.Lock()
	a.applyThreadResult(thread)
	// The response states the settings that the thread holds, so Codex acknowledged
	// them.
	a.permissionsAcknowledged = true
	a.threadID = thread.ID
	a.Mu.Unlock()
	a.resumeFrames.Release()
	a.resumingThread.Store(false)
	sink.UpdateSessionID(thread.ID)
	sink.BroadcastStatusActive(thread.ID)

	// 5. Adopt the complete model catalog after the thread supplies its current model.
	models := <-modelCatalog
	a.Mu.Lock()
	a.availableModels = models
	a.reconcileModelCatalog()
	a.Mu.Unlock()

	// 6. Publish the active thread settings. The lifecycle response owns the
	// settings that thread/start accepts. Turn-only settings keep their requested
	// values. The effort is the selection, so an agent that holds none publishes
	// none; it reports the configured level that the response stated, or the model's
	// default when no configuration sets one, as the observed level only.
	a.publishSettings()
	if opts.Session.IsResume() || opts.Session.IsFork() {
		// A resumed or forked thread has a cost before its first turn.
		a.refreshThreadCost()
	}

	return a, nil
}

// connectCodex launches `codex app-server`, runs `initialize`/`initialized`,
// starts `model/list`, and discovers allowed permissions without opening a thread.
func connectCodex(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, func(), <-chan []*agent.ModelInfo, codexPermissionSettings, error) {
	ctx, cancel := context.WithCancel(ctx)
	if err := opts.ValidateSessionSource(); err != nil {
		cancel()
		return nil, nil, nil, codexPermissionSettings{}, err
	}

	// Codex doesn't have third-party provider detection or model/effort
	// conditional args, so we pass empty modelEffortArgs for a simple command.
	registration := Registration()
	launchSpec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, nil, nil, codexPermissionSettings{}, err
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        opts.Shell,
		LoginShell:   opts.LoginShell,
		Launch:       launchSpec,
		StripEnvKeys: []string{"CODEX_CI"},
		// Enable the features that LeapMux requires for each app-server process.
		// Code mode interruption must cancel nested tools as well as the model turn.
		BaseArgs:   codexBaseArgs(opts),
		WorkingDir: opts.WorkingDir,
	})
	if err != nil {
		cancel()
		return nil, nil, nil, codexPermissionSettings{}, err
	}
	cmd := prepared.Cmd

	cmd.Env = envutil.FilterEnv(cmd.Environ(), "CODEX_CI", "CODEX_THREAD_ID")
	if opts.LoginShell {
		cmd.Env = append(cmd.Env, "CODEX_CI=1")
	}
	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Env, opts)

	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, nil, nil, codexPermissionSettings{}, err
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	// Every setting that the reader reads is set here, before the reader starts. The
	// reader reads the permission settings to decide a standing approval, so a write
	// after the reader starts would race it.
	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		Process:           providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "codex", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel),
		model:             opts.Model(),
		effort:            opts.Effort(),
		workingDir:        opts.WorkingDir,
		additionalDirs:    slices.Clone(opts.AdditionalDirs),
		sink:              sink,
		sideQuestion:      opts.SideQuestion,
		sideQuestionText:  opts.SideQuestionText,
		permissionMode:    cmp.Or(opts.PermissionMode(), DefaultPermissionMode),
		permissionProfile: cmp.Or(opts.Options[contracts.CodexOptionPermissionProfile], contracts.CodexOptionDefaultPermissionProfile),
		collaborationMode: cmp.Or(opts.Options[contracts.CodexOptionCollaborationMode], contracts.CodexOptionDefaultCollaborationMode),
		serviceTier:       cmp.Or(opts.Options[contracts.CodexOptionServiceTier], contracts.CodexOptionDefaultServiceTier),
	}
	a.sink = agent.NewModelProgressResetSink(a.sink)

	if err := a.StartCmd(); err != nil {
		return nil, nil, nil, codexPermissionSettings{}, err
	}

	// Drain stderr in background.
	a.DrainStderr(stderrPipe)

	// Read stdout JSONL in background.
	scanner := a.NewOutputScanner(stdout)
	go a.ReadOutputLoopWithEOF(scanner, a.handleOutput, a.resumeFrames.ReaderExited)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}

	timeout := opts.EffectiveStartupTimeout()

	// 1. Send "initialize" request.
	initParams, err := json.Marshal(codexInitializeParams())
	if err != nil {
		cleanup()
		return nil, nil, nil, codexPermissionSettings{}, fmt.Errorf("marshal initialize params: %w", err)
	}
	if _, err := a.SendRequest("initialize", json.RawMessage(initParams), timeout); err != nil {
		cleanup()
		return nil, nil, nil, codexPermissionSettings{}, a.FormatStartupError("initialize", err)
	}

	// 2. Send "initialized" notification.
	if err := a.SendNotification("initialized", nil); err != nil {
		cleanup()
		return nil, nil, nil, codexPermissionSettings{}, a.FormatStartupError("initialized notification", err)
	}
	// Model discovery needs no thread. Its result can arrive during permission discovery or the thread handshake.
	modelCatalog := make(chan []*agent.ModelInfo, 1)
	go func() { modelCatalog <- a.queryAvailableModels(timeout) }()

	// 3. Learn which permission profiles and modes Codex allows, and settle the stored
	// values against them before thread/start sends them.
	permissions := a.discoverPermissions(opts.WorkingDir, timeout)
	return a, cleanup, modelCatalog, permissions, nil
}

// codexBaseArgs launches one independently owned app-server process per
// top-level Codex tab. The explicit `--listen stdio://` states the stdio
// transport that the launch pipes require, rather than relying on Codex's
// default: the default is the same today, but a Codex release that changed it
// would hand LeapMux a socket or a daemon instead of the piped process its
// reader and lifecycle own. No daemon or proxy lifecycle command belongs here
// -- those serve Codex's own shared-daemon mode, which keeps a process that no
// tab owns.
//
// The own memory of Codex is on, unless the shared memory of LeapMux takes its place.
func codexBaseArgs(opts agent.Options) []string {
	ownMemory := "--enable"
	if opts.SharedMemory || opts.SideQuestion {
		ownMemory = "--disable"
	}
	return []string{
		"--enable", codexMultiAgentV2Feature,
		ownMemory, codexMemoriesFeature,
		"--enable", codexCodeModeInterruptFeature,
		"app-server",
		"--listen", "stdio://",
	}
}
