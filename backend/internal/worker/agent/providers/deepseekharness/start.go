package deepseekharness

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches `dsh --profile web`, authenticates, fetches
// `session/modelCatalog` and auto-review availability, and stops without
// opening the Remote stream or creating a session.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, _, startupCancel, _, err := connectDeepSeekHarness(ctx, opts, services)
	if err != nil {
		var signIn leapmuxv1.AgentSignInState
		if errors.Is(err, errDeepSeekNoConfiguredProviders) {
			signIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
		}
		return agent.CatalogProbe{SignIn: signIn}, err
	}
	defer startupCancel()
	defer func() {
		a.Stop()
		_ = a.Wait()
	}()
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
	}, nil
}

// Start chooses the full native Web profile and opens its Remote stream before input.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("DeepSeek Harness side questions require an isolated launch without resume, fork, additional directories, or a login shell")
		}
	}
	a, startup, startupCancel, fail, err := connectDeepSeekHarness(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	defer startupCancel()
	a.Mu.Lock()
	autoReview := a.autoReview
	a.Mu.Unlock()
	if err := opts.CheckRequiredPermissionPreset(func(id string) string {
		if value := opts.Get(id); id == contracts.DeepseekHarnessOptionPermissions && permissionOffered(value, autoReview) {
			return value
		}
		return ""
	}); err != nil {
		return nil, fail("settings", err)
	}
	if err := a.openConnection(startup); err != nil {
		return nil, fail("Remote stream", err)
	}
	select {
	case <-a.ready:
	case <-a.ProcessDone():
		return nil, fail("Remote stream", providerkit.ErrServerExited)
	case <-startup.Done():
		return nil, fail("Remote stream", startup.Err())
	}
	var sessionID string
	if source := opts.Session.ForkID(); source != "" {
		sessionID, err = a.forkSession(startup, source)
	} else {
		sessionID, err = a.createSession(startup, opts.Session.ResumeID())
	}
	if err != nil {
		return nil, fail("Session", err)
	}
	a.Mu.Lock()
	a.sessionID = sessionID
	a.Mu.Unlock()
	if err := a.followSession(sessionAddress{Kind: "session", SessionID: sessionID}, ""); err != nil {
		return nil, fail("Session stream", err)
	}
	a.Mu.Lock()
	var opening <-chan struct{}
	for _, stream := range a.streams {
		if stream.sessionID == sessionID {
			opening = stream.ready
			break
		}
	}
	a.Mu.Unlock()
	if opening == nil {
		return nil, fail("Session stream", fmt.Errorf("DeepSeek Harness has no Session stream"))
	}
	select {
	case <-opening:
	case <-a.ProcessDone():
		return nil, fail("Session stream", providerkit.ErrServerExited)
	case <-startup.Done():
		return nil, fail("Session stream", startup.Err())
	}
	if err := a.applyStartupSettings(sessionID, opts, autoReview); err != nil {
		return nil, fail("settings", err)
	}
	a.sink.UpdateSessionID(sessionID)
	a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	a.sink.BroadcastStatusActive(sessionID)
	return a, nil
}

func connectDeepSeekHarness(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, context.Context, context.CancelFunc, func(string, error) error, error) {
	ctx, cancel := context.WithCancel(ctx)
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, err
	}
	if opts.AgentDirs == nil {
		cancel()
		return nil, nil, nil, nil, fmt.Errorf("DeepSeek Harness requires the Worker's private Agent directories")
	}
	directory, err := opts.AgentDirs.New(ctx, agentDirSpec())
	if err != nil {
		cancel()
		return nil, nil, nil, nil, err
	}
	imageReceipts, err := prepareImageHook(directory.Path())
	if err != nil {
		cancel()
		return nil, nil, nil, nil, errors.Join(err, directory.Close())
	}
	policyOverlay, err := preparePolicyOverlay(directory.Path(), opts.AdditionalDirs)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, errors.Join(err, directory.Close())
	}
	sessionOverlay, err := prepareSessionPlugins(directory.Path(), opts.MemoryStartText)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, errors.Join(err, directory.Close())
	}
	pinnedEnv := []string{"TMPDIR=" + imageReceipts.Temporary, "TMP=" + imageReceipts.Temporary, "TEMP=" + imageReceipts.Temporary}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{Shell: opts.Shell, LoginShell: opts.LoginShell, Launch: spec, BaseArgs: []string{"--profile", "web", "--patch", imageReceipts.Overlay, "--patch", policyOverlay, "--patch", sessionOverlay, "--host", "127.0.0.1", "--port", "0", "--no-open"}, WorkingDir: opts.WorkingDir, SetEnv: pinnedEnv})
	if err != nil {
		cancel()
		return nil, nil, nil, nil, errors.Join(err, directory.Close())
	}
	cmd := prepared.Cmd
	cmd.Env = envutil.PinEnv(providerkit.FinalizeAgentEnv(cmd.Environ(), opts), pinnedEnv...)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, nil, nil, nil, errors.Join(err, directory.Close())
	}
	stdout, stderr := pipes.Stdout(), pipes.Stderr()
	a := newAgent(agent.NewModelProgressResetSink(sink), opts.WorkingDir)
	a.sideQuestion = opts.SideQuestion
	a.sideQuestionText = opts.SideQuestionText
	a.resumeOutput = opts.ResumeOutput
	a.Process = providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "dsh", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel)
	a.directory = directory
	a.imageReceipts = imageReceipts
	a.sink = agent.NewModelProgressResetSink(newToolTranscript(ctx, sink, a))
	a.rpc.timeout = opts.EffectiveAPITimeout()
	if err := a.StartCmd(); err != nil {
		return nil, nil, nil, nil, errors.Join(err, directory.Close())
	}
	a.DrainStderr(stderr)
	listen := providerkit.NewListenWaiter(nativeListenPattern)
	go a.ReadLines(a.NewOutputScanner(stdout), func(line []byte) {
		listen.Observe(line)
		if !nativeListenPattern.Match(line) {
			slog.Debug("DeepSeek Harness stdout", "agent_id", a.AgentID(), "line", string(line))
		}
	})
	fail := func(phase string, err error) error {
		a.Stop()
		_ = a.Wait()
		return a.FormatStartupError(phase, err)
	}
	address, err := listen.Wait(ctx, a.Clock(), a.ProcessDone(), opts.EffectiveStartupTimeout())
	if err != nil {
		return nil, nil, nil, nil, fail("listen", err)
	}
	startup, startupCancel := context.WithTimeout(ctx, opts.EffectiveStartupTimeout())
	a.rpc.endpoint, err = authenticateNative(startup, address)
	if err != nil {
		startupCancel()
		return nil, nil, nil, nil, fail("authenticate", err)
	}
	var nativeCatalog nativeModelCatalog
	if err := a.rpc.call(startup, "models/catalog", nil, &nativeCatalog); err != nil {
		startupCancel()
		return nil, nil, nil, nil, fail("model catalog", err)
	}
	a.catalog, err = convertModelCatalog(nativeCatalog)
	if err != nil {
		startupCancel()
		return nil, nil, nil, nil, fail("model catalog", err)
	}
	a.selection = a.catalog.defaultSelection
	autoReview := a.loadAutoReview(startup)
	a.Mu.Lock()
	a.autoReview = autoReview
	a.Mu.Unlock()
	return a, startup, startupCancel, fail, nil
}

// applyStartupSettings selects the stored model, effort, mode and permissions in the opened
// session. It starts from the native default selection, so a new agent keeps the profile's
// `agent-default-model`. A stored effort is a choice. With none, the profile's level or the route
// default runs, and its effort is only observed (effortChosen), so no startup persist stores it.
func (a *Agent) applyStartupSettings(sessionID string, opts agent.Options, autoReview bool) error {
	a.Mu.Lock()
	current := a.selection
	mode, permissions := a.mode, a.permissions
	a.Mu.Unlock()
	selection, err := a.catalog.resolve(current, opts.Model(), opts.Effort())
	if err != nil {
		return err
	}
	if value := opts.PermissionMode(); value != "" {
		mode = value
	}
	if value := opts.Get(contracts.DeepseekHarnessOptionPermissions); value != "" {
		permissions = value
	}
	permissions = startupPermissions(a.AgentID(), permissions, autoReview)
	if err := a.applySessionSettings(sessionID, selection, mode, permissions); err != nil {
		return err
	}
	a.Mu.Lock()
	a.selection, a.effortChosen, a.mode, a.permissions = selection, opts.Effort() != "", mode, permissions
	a.Mu.Unlock()
	return nil
}
