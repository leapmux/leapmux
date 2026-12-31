package muse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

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
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, closeConn, err := openMuseCatalog(ctx, opts, services)
	if err != nil {
		return agent.CatalogProbe{}, err
	}
	defer func() { _ = closeConn() }()
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       a.probeAccountSignIn(opts.EffectiveAPITimeout()),
	}, nil
}

func (a *Agent) probeAccountSignIn(timeout time.Duration) leapmuxv1.AgentSignInState {
	raw, err := a.request(methodAccountRead, map[string]any{}, timeout, nil)
	if err != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
	}
	if parseMuseAccountInfo(raw) != nil {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN
	}
	var payload struct {
		State              string `json:"state"`
		CredentialRequired bool   `json:"credentialRequired"`
	}
	if json.Unmarshal(raw, &payload) == nil && payload.State == "loggedOut" && payload.CredentialRequired {
		return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
	}
	return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
}

func launchArgs(opts agent.Options) ([]string, error) {
	args := []string{"serve"}
	switch opts.Get(contracts.MuseOptionIDWorkspaceTrust) {
	case "", contracts.MuseWorkspaceTrustNative:
	case contracts.MuseWorkspaceTrustAgent:
		args = append(args, "--trust-workspace")
	default:
		return nil, fmt.Errorf("the folder trust choice for Muse is invalid")
	}
	return args, nil
}

func openMuseCatalog(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (*Agent, func() error, error) {
	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput), dispatcher: &outputDispatcher{}, sink: agent.NewModelProgressResetSink(sink), opts: opts, settings: make(optionmap.Map), sessions: make(map[string]*sessionState)}
	c, err := prepareConnection(ctx, opts, Registration(), nil)
	if err != nil {
		return nil, nil, err
	}
	a.connection = c
	if err = c.initialize(opts, a.handleOutput, a.resumeFrames.ReaderExited, func() {
		a.resumeFrames.WaitForDrain()
		a.retireHost(c.ProcessExitCompletion())
	}); err != nil {
		return nil, nil, err
	}
	resumeID := opts.Session.ResumeID()
	catalog := a.readProfileCatalog(opts.EffectiveStartupTimeout())
	a.stateMu.Lock()
	a.profiles = catalog
	mode := settledPermissionMode(opts.PermissionMode(), catalog)
	start := a.sessionStartFor(opts.Model(), mode)
	a.stateMu.Unlock()

	if err = a.openSession(opts.Session, start, opts.EffectiveStartupTimeout()); err == nil {
		// A resumed session can run another profile than its mode selects. A refusal keeps
		// the session on its own profile, which the permission mode then reports, so it
		// fails no start.
		if reconcileErr := a.reconcilePermissionProfile(mode, opts.EffectiveStartupTimeout()); reconcileErr != nil {
			slog.Warn("select the Muse permission profile of the session", "error", reconcileErr)
		}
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
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("Muse Code side questions require an isolated launch without resume, fork, additional directories, or a login shell") //nolint:staticcheck // The name of a product.
		}
	}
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
	if !opts.SideQuestion {
		a.reportMCPStartupNotices(a.sessionID)
		a.refreshSkillsInBackground()
	}
	return a, nil
}
