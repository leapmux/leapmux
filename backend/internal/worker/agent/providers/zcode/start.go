package zcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

var zcodeBuiltinEnvObservation = envprobe.Request{
	PathVariables: map[string]string{
		zcodeBuiltinProviderConfigEnv: zcodeJSWhitespaceChars,
	},
}

// ProbeCatalog starts an ephemeral ZCode app-server, pushes the provider
// registry, opens a session to observe live models and thought levels, and
// exits without installing tool-transcript watchers, mutating startup settings,
// or subscribing to live session events.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	p, err := prepareZCodeAgent(ctx, opts, services)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	cleanup, err := connectZCodeSession(ctx, p.agent, p.stdout, p.stderr, opts)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer cleanup()
	return agent.CatalogProbe{OptionGroups: p.agent.OptionGroups()}, nil
}

type preparedZCode struct {
	agent               *Agent
	launchRequest       zcodeSettingsRequest
	launchSpec          shellwrap.Spec
	reusableEnvironment []string
	stdout              io.ReadCloser
	stderr              io.ReadCloser
	abortBeforeStart    func() error
}

func prepareZCodeAgent(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*preparedZCode, error) {
	ctx, cancel := context.WithCancel(ctx)

	// Resolve the launch FIRST so a machine with no ZCode installation fails
	// immediately with "ZCode is not installed" before probing the shell or
	// preparing local storage.
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, err
	}

	// The app-server has no working-directory flag: it takes the workspace path in
	// every request. Wrap still sets cmd.Dir, which is what the
	// tools it runs inherit.
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Launch:     spec,
		BaseArgs:   []string{"app-server", "--stdio"},
		WorkingDir: opts.WorkingDir,
		ObserveEnvironment: &shellwrap.ObservationRequest{
			PathVariables: zcodeBuiltinEnvObservation.PathVariables,
		},
	})
	if err != nil {
		cancel()
		return nil, err
	}
	abortPreparation := func(err error) (*preparedZCode, error) {
		cancel()
		return nil, errors.Join(err, prepared.Close())
	}
	cmd := prepared.Cmd

	// Wrap already prepended spec.PrefixArgs and seeded
	// spec.Env onto cmd, so this is the same finalization every provider runs.
	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Environ(), opts)
	// Read credentials before the process starts, using its finalized environment
	// and shell profile. Current desktops can sign in without config.json.
	reusableEnvironment := prepared.ReusableEnvironment()
	accountEnvironment, err := resolveZCodeAccountEnvironment(ctx, opts, reusableEnvironment)
	if err != nil {
		return abortPreparation(err)
	}
	script := zcodeInstalledScript(spec, fileExists)
	appVersion := zcodeAppVersion(script)
	opts.HomeDir = accountEnvironment.home
	credentials := accountEnvironment.credentials
	if err := credentials.prepareOSKeyForStartup(ctx, opts.ConfirmStartupPrompt); err != nil {
		return abortPreparation(err)
	}
	catalog, err := loadZCodeCatalog(opts.HomeDir)
	if err != nil && !errors.Is(err, errZCodeConfigMissing) && !errors.Is(err, errZCodeConfigUnusable) {
		return abortPreparation(err)
	}

	var configDir *agentdir.Dir
	if bundle, ok := findZCodeBuiltinProviderConfig(script, fileExists); ok {
		path, automatic := resolveZCodeStartupBuiltinConfig(
			accountEnvironment.dataBaseDir, appVersion, bundle, accountEnvironment.builtinProviderConfigPath,
			os.Getenv(zcodeBuiltinProviderConfigEnv), opts.ExtraEnv,
		)
		if automatic {
			if path == bundle {
				configDir, path, err = privateBuiltinConfig(ctx, opts.AgentDirs, bundle)
				if err != nil {
					return abortPreparation(err)
				}
			}
			cmd.Env = envutil.PinEnv(cmd.Env, zcodeBuiltinProviderConfigEnv+"="+path)
			accountEnvironment.builtinProviderConfigPath = path
		}
	}
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, errors.Join(err, configDir.Close())
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		configDir:                 configDir,
		Process:                   providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "zcode", ShutdownGrace: registration.ShutdownGrace}, pipes, ctx, cancel),
		sink:                      sink,
		workingDir:                opts.WorkingDir,
		sideQuestion:              opts.SideQuestion,
		sideQuestionText:          opts.SideQuestionText,
		runTrust:                  opts.RunTrust,
		workspace:                 zcodeWorkspaceFor(opts.WorkingDir),
		additionalDirs:            opts.AdditionalDirs,
		homeDir:                   accountEnvironment.home,
		catalog:                   catalog,
		registryRevision:          "leapmux-" + opts.AgentID,
		builtinProviderConfigPath: accountEnvironment.builtinProviderConfigPath,
		credentials:               credentials,
		identity: zcodeClientIdentity{
			appVersion: appVersion,
			deviceMid:  loadZCodeDeviceMid(opts.HomeDir),
		},
		startPlanHTTP:   zcodeStartPlanHTTPClient,
		projectTokens:   zcodeProjectTokens,
		mode:            contracts.ZCodeDefaultMode,
		toolInvocations: map[string]*zcodeToolInvocation{},
		pendingControls: map[string]*pendingControl{},
	}
	a.sink = agent.DecorateProviderServices(agent.NewModelProgressResetSink(a.sink), func(direct agent.ProviderServices) agent.ProviderServices {
		return zcodeProgressSink{ProviderServices: direct}
	})
	a.model = catalog.launchModel(opts.Model())
	// No goroutine reads the agent yet. The lock is the contract of the three helpers.
	a.Mu.Lock()
	a.setThoughtLevelAxisLocked(opts.Effort())
	if mode := opts.PermissionMode(); mode != "" {
		a.pinPermissionModeLocked(mode)
	}
	// Capture the launch request BEFORE the session exists. Opening one folds the
	// app-server's own settings over these fields, so this is the last point at which
	// what the USER asked for is still readable. applyStartupSettings takes it back.
	launchRequest := zcodeSettingsRequest{Model: a.model, ThoughtLevel: a.thoughtLevelAxisLocked(), Mode: a.permissionModeLocked()}
	a.Mu.Unlock()

	return &preparedZCode{
		agent:               a,
		launchRequest:       launchRequest,
		launchSpec:          spec,
		reusableEnvironment: reusableEnvironment,
		stdout:              stdout,
		stderr:              stderrPipe,
		abortBeforeStart: func() error {
			cancel()
			return errors.Join(pipes.Close(), configDir.Close())
		},
	}, nil
}

func connectZCodeSession(ctx context.Context, a *Agent, stdout, stderrPipe io.ReadCloser, opts agent.Options) (func(), error) {
	if err := a.StartCmd(); err != nil {
		return nil, errors.Join(err, a.configDir.Close())
	}
	a.DrainStderr(stderrPipe)

	scanner := a.NewOutputScanner(stdout)
	go a.ReadOutputWithEOF(scanner, a.interceptResponse, a.handleOutput, a.resumeFrames.ReaderExited)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}
	timeout := opts.EffectiveStartupTimeout()

	// Wait for the launch preamble before reading builtinProviderConfigPath so
	// Go observes the exact post-profile ZCODE_BUILTIN_PROVIDER_CONFIG_FILE that
	// the app-server process received (e.g. if the shell profile explicitly
	// exported the bundle path or unset the variable over cmd.Env's runtime pin).
	waitCtx, waitCancel := context.WithTimeout(ctx, timeout)
	waitErr := a.WaitReady(waitCtx)
	waitCancel()
	if waitErr != nil {
		cleanup()
		return nil, a.FormatStartupError("launch preamble", waitErr)
	}
	if snapshot, ok := zcodeBuiltinEnvObservation.DecodeObservation(a.PreambleMetaValue(envprobe.ObservationKey)); ok {
		a.builtinProviderConfigPath = snapshot.Paths[zcodeBuiltinProviderConfigEnv]
	}

	if err := a.pushProviderRegistry(timeout); err != nil {
		cleanup()
		return nil, a.FormatStartupError("provider configuration", err)
	}

	resume := opts.Session.ResumeID()
	if source := opts.Session.ForkID(); source != "" {
		id, err := a.forkSource(ctx, opts, source)
		if err != nil {
			cleanup()
			return nil, a.FormatStartupError("session fork", err)
		}
		resume = id
	}
	if err := a.openSession(resume, timeout); err != nil {
		cleanup()
		return nil, a.FormatStartupError("session open", err)
	}
	return cleanup, nil
}

// Start starts a ZCode app-server and performs the startup handshake.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("ZCode side questions require an isolated launch without resume, fork, additional directories, or a login shell")
		}
	}
	p, err := prepareZCodeAgent(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	a := p.agent
	storeLocation, err := zcodeToolStorePaths(ctx, agent.StoredSessionQuery{
		HomeDir: a.homeDir, WorkingDir: opts.WorkingDir, EnvEntries: p.reusableEnvironment,
		Shell: opts.Shell, LoginShell: opts.LoginShell,
	}, newZCodeStorageQuery(&p.launchSpec))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("resolve the ZCode native store: %w", err), p.abortBeforeStart())
	}
	a.usageDBPath = storeLocation.databasePath
	a.toolTranscript = newZCodeToolTranscript(ctx, a.sink, func() zcodeToolStoreLocation {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		location := storeLocation
		location.sessionID = a.sessionID
		return location
	}, &zcodeToolTranscriptPolicy{canFinalizeRoot: a.canFinalizeZCodeTools, canFinalizeChild: a.canFinalizeZCodeChildTools})
	a.sink = a.toolTranscript

	cleanup, err := connectZCodeSession(ctx, a, p.stdout, p.stderr, opts)
	if err != nil {
		return nil, err
	}
	timeout := opts.EffectiveStartupTimeout()

	// Model, thought level and mode are applied AFTER the session exists, and each
	// setter reports the value the app-server settled on rather than the requested
	// one. A failure here is not fatal: the session runs on the app-server's own
	// choice, which the snapshot already recorded, and the user can change it.
	if a.resumeOutput == nil {
		a.applyStartupSettings(p.launchRequest, timeout)
	}

	if !opts.SideQuestion {
		// Seed the model_usage watermark before subscribe() can deliver live events
		// so resumed or forked sessions never replay historical rows as LEAPMUX_LIVE.
		a.Mu.Lock()
		openedSessionID := a.sessionID
		a.Mu.Unlock()
		a.seedZCodeUsageWatermark(ctx, openedSessionID)
		a.reportZCodeUsageAccount(ctx)
	}

	if err := a.subscribe(timeout); err != nil {
		cleanup()
		return nil, a.FormatStartupError(MethodSessionSubscribe, err)
	}

	if a.resumeOutput != nil {
		a.applyStartupSettings(p.launchRequest, timeout)
	}
	a.Mu.Lock()
	sessionID := a.sessionID
	a.Mu.Unlock()
	// a.sink, never the raw constructor parameter: a.sink is the thinking-reset wrapper
	// installed above, and a call that holds the pre-wrap reference bypasses whatever the
	// wrapper overrides.
	a.sink.BroadcastStatusActive(sessionID)

	return a, nil
}

// pushProviderRegistry hands the app-server the model providers it may use.
func (a *Agent) pushProviderRegistry(timeout time.Duration) error {
	account := a.prepareAccountSnapshot(timeout)
	defer account.stop()
	return a.pushAccountProviderConfig(account, timeout)
}

// resolveZCodeStartupBuiltinConfig selects the desktop runtime copy or the
// bundle to copy into the private directory. Explicit paths stay unchanged.
func resolveZCodeStartupBuiltinConfig(dataBaseDir, appVersion, bundlePath, resolvedPath, workerBuiltin string, extraEnv []string) (string, bool) {
	if bundlePath == "" {
		return "", false
	}
	if zcodeTrimJSString(workerBuiltin) != "" {
		return "", false
	}
	if value, found := zcodeLastEnvValue(extraEnv, zcodeBuiltinProviderConfigEnv); found && zcodeTrimJSString(value) != "" {
		return "", false
	}
	if resolvedPath == "" || !zcodeSameConfigPath(resolvedPath, bundlePath) {
		return "", false
	}
	if path, ok := findZCodeRuntimeBuiltinConfig(dataBaseDir, appVersion, bundlePath); ok {
		return path, true
	}
	return bundlePath, true
}

func zcodeLastEnvValue(environ []string, key string) (string, bool) {
	var (
		last  string
		found bool
	)
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if (runtime.GOOS == "windows" && strings.EqualFold(name, key)) || name == key {
			last = value
			found = true
		}
	}
	return last, found
}

func zcodeSameConfigPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ZCode locks the provider file by creating a sibling directory. A bundled file
// can be read-only, so give each process a private copy when the desktop has
// not prepared a writable runtime file.
func privateBuiltinConfig(ctx context.Context, dirs *agentdir.Dirs, bundle string) (*agentdir.Dir, string, error) {
	if dirs == nil {
		return nil, "", errors.New("ZCode needs a private directory for the bundled provider configuration")
	}
	data, err := regularfile.Read(bundle, regularfile.ConfigLimit)
	if err != nil {
		return nil, "", err
	}
	dir, err := dirs.New(ctx, *Registration().AgentDir)
	if err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir.Path(), zcodeBuiltinProviderConfigFilename)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, "", errors.Join(err, dir.Close())
	}
	return dir, path, nil
}
