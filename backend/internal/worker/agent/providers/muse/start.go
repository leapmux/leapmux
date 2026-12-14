package muse

import (
	"context"
	"errors"
	"fmt"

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

// ProbeCatalog connects to `muse serve`, opens an ephemeral session, reads the
// live model catalog, and closes without applying launch effort or publishing
// session state.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	a, closeConn, err := openMuseCatalog(ctx, opts, agent.NewProbeProviderServices())
	if err != nil {
		return nil, err
	}
	defer func() { _ = closeConn() }()
	return a.OptionGroups(), nil
}

func launchArgs(opts agent.Options) ([]string, error) {
	args := []string{"serve"}
	switch opts.Get(contracts.MuseOptionIDWorkspaceTrust) {
	case "", contracts.MuseWorkspaceTrustNative:
	case contracts.MuseWorkspaceTrustAgent:
		args = append(args, "--trust-workspace")
	default:
		return nil, fmt.Errorf("the Muse workspace trust choice is invalid")
	}
	return args, nil
}

func openMuseCatalog(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, func() error, error) {
	a := &Agent{dispatcher: &outputDispatcher{}, sink: agent.NewModelProgressResetSink(sink), opts: opts, settings: make(optionmap.Map), sessions: make(map[string]*sessionState)}
	c, err := prepareConnection(ctx, opts, Registration(), nil)
	if err != nil {
		return nil, nil, err
	}
	a.connection = c
	if err = c.initialize(opts, a.handleOutput, func() { a.retireHost(c.ProcessExitCompletion()) }); err != nil {
		return nil, nil, err
	}
	resumeID := opts.Session.ResumeID()
	if err = a.openSession(resumeID, sessionStart{model: opts.Model(), approvalMode: opts.PermissionMode()}, opts.EffectiveStartupTimeout()); err == nil {
		err = a.refreshCatalog(opts.EffectiveStartupTimeout())
	}
	if err != nil {
		err = errors.Join(err, c.close())
		if resumeID != "" {
			err = providerkit.ResumeFailedError(resumeID, err)
		}
		return nil, nil, c.FormatStartupError("start the Muse session", err)
	}
	return a, c.close, nil
}

// Start returns only after the native host acknowledges the selected session.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	a, closeConn, err := openMuseCatalog(ctx, opts, sink)
	if err != nil {
		return nil, err
	}
	if err = a.applyEffortToNewSession(opts.Effort(), opts.EffectiveStartupTimeout()); err != nil {
		err = errors.Join(err, closeConn())
		if resumeID := opts.Session.ResumeID(); resumeID != "" {
			err = providerkit.ResumeFailedError(resumeID, err)
		}
		return nil, a.FormatStartupError("start the Muse session", err)
	}
	a.sink.UpdateSessionID(a.sessionID)
	a.sink.BroadcastStatusActive(a.sessionID)
	a.sink.PersistSettingsRefresh(a.SettingsSnapshot().SurfacedOptions)
	return a, nil
}
