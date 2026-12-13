package agentintegration_test

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
)

type stubProbedAgent struct {
	agenttest.IdleAgent
	groups  []*leapmuxv1.AvailableOptionGroup
	stopped atomic.Bool
	waited  atomic.Bool
}

func (s *stubProbedAgent) OptionGroups() []*leapmuxv1.AvailableOptionGroup { return s.groups }
func (s *stubProbedAgent) Stop()                                           { s.stopped.Store(true) }
func (s *stubProbedAgent) Wait() error                                     { s.waited.Store(true); return nil }

func probeTestGroups(modelID string) []*leapmuxv1.AvailableOptionGroup {
	return []*leapmuxv1.AvailableOptionGroup{
		{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			CurrentValue: modelID,
			DefaultValue: modelID,
			Mutable:      true,
			Options: []*leapmuxv1.AvailableOption{
				{Id: modelID, Name: modelID},
			},
		},
	}
}

func TestProbeProviderOptionCatalog_UsesCustomProbeCatalog(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	startCalled := false
	var observedDir string
	var observedDirs *agentdir.Dirs
	var observedPrompt func(context.Context, agent.StartupPrompt) (bool, error)

	reg := agent.Registration{
		Provider: provider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			startCalled = true
			return nil, errors.New("Start must not run when ProbeCatalog is set")
		},
		ProbeCatalog: func(_ context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
			observedDir = opts.WorkingDir
			observedDirs = opts.AgentDirs
			observedPrompt = opts.ConfirmStartupPrompt
			info, err := os.Stat(opts.WorkingDir)
			require.NoError(t, err)
			assert.True(t, info.IsDir())
			return probeTestGroups("gpt-5.4"), nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	require.NoError(t, m.PrepareAgentDirs(t.Context(), t.TempDir()))

	groups, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{
		ConfirmStartupPrompt: func(context.Context, agent.StartupPrompt) (bool, error) { return true, nil },
	})
	require.NoError(t, err)
	assert.False(t, startCalled)
	assert.NotNil(t, observedDirs)
	assert.Nil(t, observedPrompt, "catalog probe must clear ConfirmStartupPrompt")
	_, statErr := os.Stat(observedDir)
	assert.True(t, os.IsNotExist(statErr), "temp probe directory must be removed after probe")
	require.NotNil(t, optionids.GroupByID(groups, agent.OptionIDModel))
	assert.Equal(t, "gpt-5.4", optionids.GroupByID(groups, agent.OptionIDModel).GetDefaultValue())
}

func TestProbeProviderOptionCatalog_StaticCatalogProbeSkipsStart(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_AMP
	startCalled := false
	reg := agent.Registration{
		Provider: provider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			startCalled = true
			return nil, errors.New("Start must not run for static provider")
		},
		StaticCatalogOnly: true,
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

	groups, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{})
	require.NoError(t, err)
	assert.Nil(t, groups)
	assert.False(t, startCalled)
}

func TestProbeProviderOptionCatalog_FallbackStartsReadsStopsAndClones(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	stub := &stubProbedAgent{groups: probeTestGroups("opus-next")}
	var controlErr error
	var observedDir string

	reg := agent.Registration{
		Provider: provider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start: func(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			observedDir = opts.WorkingDir
			controlErr = sink.PublishControlRequest(agent.ControlRequest{RequestID: "trust-1"})
			return stub, nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

	groups, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{})
	require.NoError(t, err)
	assert.ErrorIs(t, controlErr, agent.ErrCatalogProbeControlRefused)
	assert.True(t, stub.stopped.Load())
	assert.True(t, stub.waited.Load())
	_, statErr := os.Stat(observedDir)
	assert.True(t, os.IsNotExist(statErr))
	require.Len(t, groups, 1)
	groups[0].DefaultValue = "mutated"
	assert.Equal(t, "opus-next", stub.groups[0].GetDefaultValue(), "returned groups must be cloned")
}

func TestProbeProviderOptionCatalog_DeduplicatesAndTracksWaiters(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	reg := agent.Registration{
		Provider: provider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		ProbeCatalog: func(ctx context.Context, _ agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
				return probeTestGroups("shared-model"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	type probeResult struct {
		groups []*leapmuxv1.AvailableOptionGroup
		err    error
	}
	res1 := make(chan probeResult, 1)
	res2 := make(chan probeResult, 1)

	go func() {
		g, err := m.ProbeProviderOptionCatalog(ctx1, provider, agent.Options{StartupTimeout: 5 * time.Second})
		res1 <- probeResult{g, err}
	}()
	<-started
	go func() {
		g, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: 5 * time.Second})
		res2 <- probeResult{g, err}
	}()
	require.Eventually(t, func() bool {
		return m.CatalogProbeWaitersForTest(provider) == 2
	}, 2*time.Second, 5*time.Millisecond)
	cancel1()
	r1 := <-res1
	assert.ErrorIs(t, r1.err, context.Canceled)

	close(release)
	r2 := <-res2
	require.NoError(t, r2.err)
	assert.Equal(t, int32(1), calls.Load())
	require.NotNil(t, optionids.GroupByID(r2.groups, agent.OptionIDModel))
	assert.Equal(t, "shared-model", optionids.GroupByID(r2.groups, agent.OptionIDModel).GetDefaultValue())
}

func TestProbeProviderOptionCatalog_CancelsWhenSoleWaiterCancelsAndOnStopAll(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	probeCanceled := make(chan struct{}, 2)
	started := make(chan struct{}, 2)

	reg := agent.Registration{
		Provider: provider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		ProbeCatalog: func(ctx context.Context, _ agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
			started <- struct{}{}
			<-ctx.Done()
			probeCanceled <- struct{}{}
			return nil, ctx.Err()
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

	// 1. Sole waiter cancellation stops the probe.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := m.ProbeProviderOptionCatalog(ctx, provider, agent.Options{StartupTimeout: 5 * time.Second})
		done <- err
	}()
	<-started
	cancel()
	assert.ErrorIs(t, <-done, context.Canceled)
	select {
	case <-probeCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("probe context was not canceled when sole waiter canceled")
	}

	// 2. StopAll cancels an active probe and rejects subsequent probes.
	done2 := make(chan error, 1)
	go func() {
		_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: 5 * time.Second})
		done2 <- err
	}()
	<-started
	assert.Empty(t, m.StopAll(2*time.Second))
	assert.ErrorIs(t, <-done2, context.Canceled)
	select {
	case <-probeCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("probe context was not canceled on StopAll")
	}

	_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{})
	assert.ErrorIs(t, err, agent.ErrManagerClosed)
}

func TestProbeProviderOptionCatalog_UnknownProviderReturnsError(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(agenttest.MustNewRegistry(), nil)
	_, err := m.ProbeProviderOptionCatalog(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{})
	require.Error(t, err)
}
