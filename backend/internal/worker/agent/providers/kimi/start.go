package kimi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches `kimi web`, reads the model catalog via REST, and stops
// without opening the WebSocket stream or creating a session.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	a, cleanup, err := connectKimiServer(ctx, opts, agent.NewProbeProviderServices(), spec, registration.ShutdownGrace, false)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	a.Mu.Lock()
	hasModel := a.catalog.launchModel("") != ""
	a.Mu.Unlock()
	if !hasModel {
		return nil, errKimiNoModel
	}
	return a.OptionGroups(), nil
}

// Start launches `kimi web`, connects to it, and opens the agent's session.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	return startServer(ctx, opts, sink, spec, registration.ShutdownGrace)
}

// startServer launches the native server and completes its authenticated handshake.
func startServer(ctx context.Context, opts agent.Options, sink agent.ProviderServices, spec shellwrap.Spec, shutdownGrace time.Duration) (agent.Agent, error) {
	a, cleanup, err := connectKimiServer(ctx, opts, sink, spec, shutdownGrace, true)
	if err != nil {
		return nil, err
	}
	timeout := opts.EffectiveStartupTimeout()
	if err := a.openStartupSession(opts, timeout); err != nil {
		cleanup()
		if resumeID := opts.Session.ResumeID(); resumeID != "" {
			return nil, providerkit.ResumeFailedError(resumeID, err)
		}
		return nil, a.FormatStartupError("session open", err)
	}

	a.Mu.Lock()
	sessionID := a.sessionID
	a.Mu.Unlock()
	a.flushStartupConfigWarnings()
	a.persistStartupConfigDiagnostics(ctx, opts, spec)
	a.persistSessionWarnings(ctx, sessionID)
	a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	a.sink.BroadcastStatusActive(sessionID)
	go a.checkWorkspaceTrust()
	a.requestUsageRefresh()
	return a, nil
}

func connectKimiServer(ctx context.Context, opts agent.Options, sink agent.ProviderServices, spec shellwrap.Spec, shutdownGrace time.Duration, openStream bool) (*Agent, func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Launch:     spec,
		BaseArgs:   kimiServerArgs,
		SetEnv:     []string{kimiNoAutoUpdateEnv},
		WorkingDir: opts.WorkingDir,
	})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Environ(), opts)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, nil, err
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		Process:    providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "kimi", ShutdownGrace: shutdownGrace}, pipes, ctx, cancel),
		sink:       agent.NewModelProgressResetSink(sink),
		workingDir: opts.WorkingDir,
	}
	a.clock = a.Clock()
	a.serverLaunchedAt = a.clock.Now()
	if err := a.StartCmd(); err != nil {
		return nil, nil, err
	}
	a.DrainStderr(stderrPipe)

	ready := newKimiReadyReader(a.AgentID())
	go a.ReadLines(a.NewOutputScanner(stdout), ready.observe)

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}
	timeout := opts.EffectiveStartupTimeout()
	address, err := ready.waiter.Wait(ctx, a.Clock(), a.ProcessDone(), timeout)
	if err != nil {
		cleanup()
		return nil, nil, a.FormatStartupError("server start", err)
	}
	if err := a.connectWithStream(ctx, address, ready.token(), opts, timeout, openStream); err != nil {
		cleanup()
		return nil, nil, a.FormatStartupError("server connection", err)
	}
	return a, cleanup, nil
}

// connect builds the REST client and the event stream, and reads what the
// server offers.
func (a *Agent) connect(ctx context.Context, address, token string, opts agent.Options, timeout time.Duration) error {
	return a.connectWithStream(ctx, address, token, opts, timeout, true)
}

func (a *Agent) connectWithStream(ctx context.Context, address, token string, opts agent.Options, timeout time.Duration, openStream bool) error {
	if token == "" {
		return errors.New("the Kimi Code server stated no access token")
	}
	endpoint, err := providerkit.NewHTTPEndpoint(address, providerkit.BearerAuth(token))
	if err != nil {
		return err
	}
	a.endpoint = endpoint
	a.api = &kimiClient{endpoint: endpoint, timeout: opts.EffectiveAPITimeout()}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var meta struct {
		Features []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"features"`
	}
	if err := a.api.get(reqCtx, kimiRouteMeta, &meta); err != nil {
		return fmt.Errorf("read the server description: %w", err)
	}
	a.features = make(map[string]bool, len(meta.Features))
	for _, feature := range meta.Features {
		if strings.EqualFold(feature.State, "active") {
			a.features[feature.Name] = true
		}
	}

	if openStream {
		a.stream = newKimiStream(endpoint, a.AgentID(), a.clock, a.handleFrame, a.resyncSession)
		a.stream.recovering = a.beginInvocationRecovery
		a.stream.confirmControls = a.confirmControlReplay
		if err := a.stream.start(a.Context(), timeout); err != nil {
			return err
		}
	}
	catalog, err := a.loadKimiCatalog(reqCtx)
	if err != nil {
		return fmt.Errorf("read the model catalog: %w", err)
	}
	a.Mu.Lock()
	a.catalog = catalog
	a.Mu.Unlock()
	return nil
}

// errKimiNoModel refuses a start with no model to bind: the server binds none to
// a new session by itself, and the first prompt would fail.
var errKimiNoModel = errors.New("the Kimi Code server reports no model; run `kimi login`, or add a model to the `config.toml` in your Kimi Code data directory")

// openStartupSession opens the session the launch asks for: the stored one it
// resumes, or a new one with the launch's settings.
func (a *Agent) openStartupSession(opts agent.Options, timeout time.Duration) error {
	a.Mu.Lock()
	catalog := a.catalog
	a.Mu.Unlock()
	// An effort that nobody chose stays empty: the session then states no level, and
	// the server takes the one that the user's Kimi configuration gives.
	wanted := kimiSettingsFromOptions(kimiSettings{permission: contracts.KimiDefaultMode}, opts.Options)
	ctx, cancel := context.WithTimeout(a.Context(), timeout)
	defer cancel()
	a.Mu.Lock()
	a.attachedAt = a.clock.Now()
	a.Mu.Unlock()

	if resumeID := opts.Session.ResumeID(); resumeID != "" {
		// A resumed session keeps the model it ran on unless the launch asks for
		// another one the catalog lists.
		if !catalog.has(wanted.model) {
			wanted.model = ""
		}
		a.Mu.Lock()
		a.sessionID = resumeID
		a.settings.effort = wanted.effort
		a.Mu.Unlock()
		a.sink.UpdateSessionID(resumeID)
		status, err := a.resumeSession(ctx, resumeID, wanted)
		if err != nil {
			a.Mu.Lock()
			a.sessionID = ""
			a.Mu.Unlock()
			return err
		}
		a.applyStatus(status)
		a.holdStartupConversationSnapshot(resumeID)
		return nil
	}

	wanted.model = catalog.launchModel(opts.Model())
	if wanted.model == "" {
		return errKimiNoModel
	}
	a.Mu.Lock()
	a.settings = wanted
	a.Mu.Unlock()
	sessionID, err := a.createSession(ctx, wanted)
	if err != nil {
		return err
	}
	a.dispatchMu.Lock()
	frames, err := a.takeSessionAdmissionLocked(sessionID)
	if err != nil {
		a.finishDispatch()
		a.stream.unsubscribe(sessionID)
		return err
	}
	a.adoptSessionLocked(sessionID, frames)
	a.finishDispatch()
	status, err := a.readStatus(ctx, sessionID)
	if err != nil {
		return err
	}
	a.applyStatus(status)
	a.holdStartupConversationSnapshot(sessionID)
	return nil
}

// kimiReadyReader reads the server's stdout: the ready line, which states the
// address and the token, and the log lines, which go to the worker's log.
type kimiReadyReader struct {
	agentID string
	waiter  *providerkit.ListenWaiter

	mu          sync.Mutex
	accessToken string
}

func newKimiReadyReader(agentID string) *kimiReadyReader {
	return &kimiReadyReader{agentID: agentID, waiter: providerkit.NewListenWaiter(kimiAddressLine)}
}

// observe reads one stdout line. The token is recorded BEFORE the waiter sees
// the line, so a caller that Wait released always reads it.
func (r *kimiReadyReader) observe(line []byte) {
	if match := kimiReadyLine.FindSubmatch(line); match != nil {
		r.mu.Lock()
		if r.accessToken == "" {
			r.accessToken = string(match[2])
		}
		r.mu.Unlock()
		r.waiter.Observe(line)
		return
	}
	slog.Debug("kimi server output", "agent_id", r.agentID, "line", string(line))
}

func (r *kimiReadyReader) token() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.accessToken
}
