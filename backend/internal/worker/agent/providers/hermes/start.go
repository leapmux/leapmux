package hermes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// Start attaches to the user's gateway, or starts it, and opens the session.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	startup, cancel := context.WithTimeout(ctx, opts.EffectiveStartupTimeout())
	defer cancel()
	a, env, err := connect(startup, opts, sink, opts.Session.Kind == agent.SessionInitFresh || opts.Session.SessionID == "")
	if err != nil {
		return nil, err
	}
	if err := a.begin(startup, opts, env); err != nil {
		a.Stop()
		return nil, err
	}
	return a, nil
}

// connect opens the gateway connection of a new agent. It reads the environment
// of the user's shell at the same time, for a session that Start creates.
func connect(startup context.Context, opts agent.Options, sink agent.ProviderServices, readEnv bool) (*Agent, map[string]string, error) {
	registration := Registration()
	if _, err := providerkit.ResolveLaunch(startup, opts, registration); err != nil {
		return nil, nil, err
	}
	controlCLI, err := newControlCLI(startup, opts)
	if err != nil {
		// The session works without it. Only `leapmux` is missing in its commands.
		slog.Warn("hermes could not prepare the leapmux command for its session", "agent_id", opts.AgentID, "error", err)
	}
	clock := quartz.NewReal()
	cli := newHermesCLI(opts, registration.Locator)
	a := newAgent(opts, sink, cli, clock)
	a.controlCLI = controlCLI
	a.gateway = newGatewayClient(opts.AgentID, dialGateway(cli, opts.EffectiveStartupTimeout()), gatewayHooks{
		event: a.handleEvent, request: a.handleRequest, resumed: a.resumeConnection, failed: a.failConnection,
	}, clock, opts.EffectiveAPITimeout())

	var env map[string]string
	var reading sync.WaitGroup
	if readEnv {
		reading.Go(func() { env = clientEnv(startup, opts, controlCLI.binDir()) })
	}
	err = a.gateway.start(a.ctx, startup)
	reading.Wait()
	if err != nil {
		a.Stop()
		return nil, nil, fmt.Errorf("start Hermes: %w", err)
	}
	return a, env, nil
}

// begin opens the session, applies the stored options, and publishes the state.
func (a *Agent) begin(ctx context.Context, opts agent.Options, env map[string]string) error {
	// The events of the session wait until the agent knows its state.
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	fresh := !opts.Session.IsResume() && !opts.Session.IsFork()
	snapshot, err := a.openSession(ctx, opts, env)
	if err != nil {
		if opts.Session.IsResume() {
			return providerkit.ResumeFailedError(opts.Session.SessionID, err)
		}
		return err
	}
	if !fresh {
		a.out.compaction.row = -1
		for _, message := range snapshot.Messages {
			a.out.lastRowID = max(a.out.lastRowID, message.RowID)
		}
		a.seedCommittedUsage(ctx, snapshot.SessionID)
	}
	if a.adoptSnapshot(snapshot) {
		store := a.readSwitches(ctx)
		a.mu.Lock()
		store(&a.settings)
		a.mu.Unlock()
	}
	if err := a.controlCLI.bind(snapshot.SessionID); err != nil {
		slog.Warn("hermes could not link the leapmux command to its session", "agent_id", a.agentID, "error", err)
	}
	if err := a.loadCatalog(ctx, snapshot.SessionID); err != nil {
		return err
	}
	if err := a.applyStartupOptions(ctx, opts); err != nil {
		return err
	}
	a.sink.UpdateSessionID(snapshot.SessionID)
	if !fresh {
		// Before the first input, which brings again what the compaction removed.
		if last, ok := a.lastCompaction(); ok {
			a.applyCompactionRow(last)
		}
	}
	a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	a.sink.BroadcastStatusActive(snapshot.SessionID)
	a.adoptActivity(snapshot)
	a.startWorkspaceTrust()
	a.work.Run("commands", a.refreshCommandsCatalog)
	if !fresh {
		a.work.Run("goal", a.readGoal)
		a.work.Run("children", a.recoverChildren)
		a.readProcesses()
	}
	return nil
}

// loadCatalog reads the models that the profile can use.
func (a *Agent) loadCatalog(ctx context.Context, sessionID string) error {
	var options modelOptions
	if err := a.gateway.call(ctx, methodModelOptions, map[string]any{"session_id": sessionID}, &options); err != nil {
		return fmt.Errorf("read the Hermes models: %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.settings.model.id() == "" {
		a.settings.model = modelRef{provider: options.Provider, model: options.Model}
	}
	a.catalog = convertModelOptions(options, a.settings.model)
	return nil
}

// applyStartupOptions applies the options that the Worker stored. An option that
// the profile no longer offers must not keep the session from opening, so the
// agent reports it and goes on.
func (a *Agent) applyStartupOptions(ctx context.Context, opts agent.Options) error {
	for _, optionID := range []string{agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPermissionMode, contracts.HermesOptionFastMode} {
		value := opts.Get(optionID)
		if value == "" {
			continue
		}
		err := a.applyOptions(ctx, optionmap.Map{optionID: value})
		if err == nil {
			continue
		}
		if _, refused := refusalReason(err); !refused && (errors.Is(err, errGatewayLost) || errors.Is(err, errGatewayClosed) || ctx.Err() != nil) {
			return fmt.Errorf("apply the Hermes settings: %w", err)
		}
		slog.Warn("hermes did not take a stored option", "agent_id", a.agentID, "option", optionID, "error", err)
		a.reportError("Hermes did not apply the stored setting: " + err.Error())
	}
	return nil
}

// ProbeCatalog reads the models without a session.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	startup, cancel := context.WithTimeout(ctx, opts.EffectiveStartupTimeout())
	defer cancel()
	opts.ExtraEnv = nil
	a, _, err := connect(startup, opts, services, false)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer a.Stop()
	var options modelOptions
	if err := a.gateway.call(startup, methodModelOptions, map[string]any{}, &options); err != nil {
		return agent.CatalogProbe{}, fmt.Errorf("read the Hermes models: %w", err)
	}
	current := modelRef{provider: options.Provider, model: options.Model}
	return agent.CatalogProbe{
		OptionGroups: optionGroups(sessionSettings{model: current}, convertModelOptions(options, current)),
		SignIn:       hermesSignInState(options),
	}, nil
}

func hermesSignInState(options modelOptions) leapmuxv1.AgentSignInState {
	if len(options.Providers) == 0 {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
	}
	allFalse := true
	for _, provider := range options.Providers {
		if provider.Authenticated == nil {
			allFalse = false
			continue
		}
		if *provider.Authenticated {
			return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN
		}
	}
	if allFalse {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
}
