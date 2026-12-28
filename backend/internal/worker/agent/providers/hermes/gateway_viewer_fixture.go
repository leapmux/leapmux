//go:build setup_e2e

package hermes

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

type fixtureHermesProvider struct{ hermesProvider }

func (fixtureHermesProvider) ListStoredSessions(context.Context, agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return nil, nil
}

func viewerRegistration(reg agent.Registration) agent.Registration {
	g, isolated := gatewayFixture()
	if !isolated {
		return reg
	}
	reg.Plugin = fixtureHermesProvider{}
	reg.Start = g.startViewer
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		if g.endpoint == "" {
			return agent.CatalogProbe{}, agent.ErrGatewayUnsupported
		}
		return agent.CatalogProbe{
			OptionGroups: fixtureCatalog(),
			SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
		}, nil
	}
	reg.Locator = launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		if g.endpoint == "" {
			return shellwrap.Spec{}, launch.Missing
		}
		return shellwrap.Spec{Program: "isolated-viewer"}, launch.Found
	})
	return reg
}

func fixtureCatalog() []*leapmuxv1.AvailableOptionGroup {
	return []*leapmuxv1.AvailableOptionGroup{
		agent.SelectGroup(agent.OptionIDModel, "Model", agent.OptionOrderModel, "fixture", []agent.OptionDef{{Id: "fixture", Name: "Fixture", Default: true}}),
		permissionModeGroup(""),
	}
}

type fixtureViewer struct {
	id       string
	sink     agent.ProviderServices
	binding  agent.GatewayBinding
	done     chan struct{}
	stop     sync.Once
	sequence atomic.Uint64
}

func (g fixtureGateway) startViewer(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	if g.endpoint == "" {
		return nil, agent.ErrGatewayUnsupported
	}
	v := &fixtureViewer{id: opts.AgentID, sink: sink, done: make(chan struct{}), binding: agent.GatewayBinding{InstanceID: g.instance, ProfileID: "default"}}
	// The last component of the test workspace picks a synthetic binding.
	switch dir := filepath.Base(opts.WorkingDir); dir {
	case "ops", "work":
		v.binding.ProfileID = dir
	case "unmatched":
		v.binding.ProfileID = "unserved"
	case "failed":
		return nil, errors.New("the fixture viewer could not start")
	}
	session := "fixture-" + opts.AgentID
	sink.UpdateSessionID(session)
	sink.BroadcastStatusActive(session)
	v.PublishTurnActive()
	return v, nil
}

func (v *fixtureViewer) GatewayBinding() (agent.GatewayBinding, bool) {
	return v.binding, !v.IsStopped()
}
func (v *fixtureViewer) AgentID() string { return v.id }
func (v *fixtureViewer) PublishTurnActive() agent.TurnState {
	v.sink.SetTurnState(agent.TurnState{}, v.sequence.Add(1))
	return agent.TurnState{}
}
func (v *fixtureViewer) SendInput(string, []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return agent.NativeInputReceipt{}, agent.ErrGatewayUnsupported
}
func (v *fixtureViewer) SendInputForSession(string, string, []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return agent.NativeInputReceipt{}, agent.ErrGatewayUnsupported
}
func (v *fixtureViewer) SendRawInput(agent.RawInput) error { return agent.ErrGatewayUnsupported }
func (v *fixtureViewer) Stop()                             { v.stop.Do(func() { close(v.done) }) }
func (v *fixtureViewer) IsStopped() bool {
	select {
	case <-v.done:
		return true
	default:
		return false
	}
}
func (v *fixtureViewer) Wait() error                                     { <-v.done; return nil }
func (v *fixtureViewer) DiscardOutput()                                  {}
func (v *fixtureViewer) Stderr() string                                  { return "" }
func (v *fixtureViewer) RootPID() int                                    { return 0 }
func (v *fixtureViewer) HandleOutput([]byte)                             {}
func (v *fixtureViewer) OptionGroups() []*leapmuxv1.AvailableOptionGroup { return fixtureCatalog() }
func (v *fixtureViewer) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(fixtureCatalog()))
}
func (v *fixtureViewer) UpdateSettings(optionmap.Map) agent.SettingsApplyResult {
	return v.SettingsSnapshot()
}
func (v *fixtureViewer) ClearContext() (string, error)     { return "", agent.ErrContextClearUnsupported }
func (v *fixtureViewer) Interrupt(agent.StopContext) error { return nil }
