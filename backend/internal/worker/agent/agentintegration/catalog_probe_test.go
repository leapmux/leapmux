package agentintegration_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/config"
)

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
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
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

func TestProbeProviderOptionCatalog_RejectsMissingProbeStrategyAndClonesResults(t *testing.T) {
	t.Parallel()
	const missingProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	startCalled := false

	regMissing := agent.Registration{
		Provider: missingProvider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			startCalled = true
			return nil, errors.New("Start must never run as a fallback")
		},
	}
	const clonedProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	source := probeTestGroups("opus-next")
	regCloned := agent.Registration{
		Provider: clonedProvider,
		Plugin:   agent.ProviderDefaults{},
		Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
		Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		ProbeCatalog: func(context.Context, agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
			return source, nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(regMissing, regCloned), nil)

	_, err := m.ProbeProviderOptionCatalog(t.Context(), missingProvider, agent.Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not declare a catalog probe")
	assert.False(t, startCalled)

	groups, err := m.ProbeProviderOptionCatalog(t.Context(), clonedProvider, agent.Options{})
	require.NoError(t, err)
	require.Len(t, groups, 1)
	groups[0].DefaultValue = "mutated"
	assert.Equal(t, "opus-next", source[0].GetDefaultValue(), "returned groups must be cloned")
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
	assert.ErrorIs(t, <-done2, agent.ErrManagerClosed)
	select {
	case <-probeCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("probe context was not canceled on StopAll")
	}

	_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{})
	assert.ErrorIs(t, err, agent.ErrManagerClosed)
}

// probeTestProviders lists enough providers to exceed the probe limit, which is
// at most config.DefaultMaxStartupConcurrency.
var probeTestProviders = []leapmuxv1.AgentProvider{
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
	leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
	leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
	leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE,
}

// probeTestManager builds a manager whose providers all run probe. It returns
// the probe limit of that manager.
func probeTestManager(
	t *testing.T,
	probe func(context.Context, leapmuxv1.AgentProvider) ([]*leapmuxv1.AvailableOptionGroup, error),
) (*agent.Manager, int) {
	t.Helper()
	limit := config.ResolveStartupConcurrency(0)
	require.Greater(t, len(probeTestProviders), limit, "the test needs a probe that waits")
	regs := make([]agent.Registration, 0, len(probeTestProviders))
	for _, provider := range probeTestProviders {
		regs = append(regs, agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(ctx context.Context, _ agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
				return probe(ctx, provider)
			},
		})
	}
	return agent.NewManager(agenttest.MustNewRegistry(regs...), nil), limit
}

func TestProbeProviderOptionCatalog_LimitsConcurrentProbesOfDifferentProviders(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var running, peak atomic.Int32
		m, limit := probeTestManager(t, func(_ context.Context, provider leapmuxv1.AgentProvider) ([]*leapmuxv1.AvailableOptionGroup, error) {
			now := running.Add(1)
			defer running.Add(-1)
			for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
			}
			time.Sleep(time.Second)
			return probeTestGroups(provider.String()), nil
		})

		start := time.Now()
		var wg sync.WaitGroup
		for _, provider := range probeTestProviders {
			wg.Go(func() {
				groups, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: time.Minute})
				if assert.NoError(t, err) {
					assert.Equal(t, provider.String(), optionids.GroupByID(groups, agent.OptionIDModel).GetDefaultValue())
				}
			})
		}
		wg.Wait()

		assert.Equal(t, int32(limit), peak.Load(), "the probes must use every permit and no more")
		rounds := (len(probeTestProviders) + limit - 1) / limit
		assert.Equal(t, time.Duration(rounds)*time.Second, time.Since(start), "a finished probe must release its permit at once")
	})
}

func TestProbeProviderOptionCatalog_StartupTimeoutExcludesTheWaitForAPermit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const timeout = 10 * time.Second
		// Each probe takes most of the timeout, so a timeout that also counted
		// the wait would end the probes of the second round.
		m, _ := probeTestManager(t, func(ctx context.Context, provider leapmuxv1.AgentProvider) ([]*leapmuxv1.AvailableOptionGroup, error) {
			select {
			case <-time.After(timeout - time.Second):
				return probeTestGroups(provider.String()), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		var wg sync.WaitGroup
		for _, provider := range probeTestProviders {
			wg.Go(func() {
				_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: timeout})
				assert.NoError(t, err, "%v", provider)
			})
		}
		wg.Wait()
	})
}

func TestProbeProviderOptionCatalog_TimeoutStaysVisibleAndReleasesThePermit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		errPipe := errors.New("the process closed its output")
		var hang atomic.Bool
		hang.Store(true)
		m, _ := probeTestManager(t, func(ctx context.Context, provider leapmuxv1.AgentProvider) ([]*leapmuxv1.AvailableOptionGroup, error) {
			if hang.Load() {
				<-ctx.Done()
				return nil, errPipe
			}
			return probeTestGroups(provider.String()), nil
		})
		probeAll := func(check func(error)) {
			var wg sync.WaitGroup
			for _, provider := range probeTestProviders {
				wg.Go(func() {
					_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: time.Second})
					check(err)
				})
			}
			wg.Wait()
		}

		probeAll(func(err error) {
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.ErrorIs(t, err, errPipe)
		})
		hang.Store(false)
		probeAll(func(err error) { assert.NoError(t, err) })
	})
}

func TestProbeProviderOptionCatalog_CancelAndStopAllEndAProbeThatWaitsForAPermit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var started atomic.Int32
		m, limit := probeTestManager(t, func(ctx context.Context, _ leapmuxv1.AgentProvider) ([]*leapmuxv1.AvailableOptionGroup, error) {
			started.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		probe := func(ctx context.Context, provider leapmuxv1.AgentProvider) <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := m.ProbeProviderOptionCatalog(ctx, provider, agent.Options{StartupTimeout: time.Hour})
				done <- err
			}()
			return done
		}
		var holders []<-chan error
		for _, provider := range probeTestProviders[:limit] {
			holders = append(holders, probe(t.Context(), provider))
		}
		synctest.Wait()
		require.Equal(t, int32(limit), started.Load())

		waiting := probeTestProviders[limit]
		ctx, cancel := context.WithCancel(t.Context())
		canceled := probe(ctx, waiting)
		synctest.Wait()
		require.Equal(t, 1, m.CatalogProbeWaitersForTest(waiting))
		cancel()
		assert.ErrorIs(t, <-canceled, context.Canceled)
		assert.Zero(t, m.CatalogProbeWaitersForTest(waiting))

		stopped := probe(t.Context(), waiting)
		synctest.Wait()
		assert.Empty(t, m.StopAll(time.Second))
		assert.ErrorIs(t, <-stopped, agent.ErrManagerClosed)
		for _, holder := range holders {
			assert.ErrorIs(t, <-holder, agent.ErrManagerClosed)
		}
		assert.Equal(t, int32(limit), started.Load(), "a probe that never got a permit must not start its CLI")
	})
}

func TestNewProbeProviderServices_SupportsOrderedTranscriptAndChildLeases(t *testing.T) {
	t.Parallel()

	sink := agent.NewProbeProviderServices()
	ordered := agent.NewOrderedProviderServices(sink.OutputQueue(), sink)
	require.NotNil(t, sink.OutputQueue())

	// WRAPPERS-1: Ordered transcript persistence must not panic on empty tickets.
	err := ordered.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"system"}`)},
		agent.SpanInfo{},
	)
	require.NoError(t, err)

	// WRAPPERS-2: TranscriptScopeFor must yield a bound capture whose PersistMessage succeeds.
	anchor := agent.CaptureTranscript(sink, agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{})
	scope, err := sink.TranscriptScopeFor(anchor)
	require.NoError(t, err)
	captured, err := scope.CaptureTranscript(agent.MessageContent{Original: []byte(`{"ok":true}`)}, agent.SpanInfo{})
	require.NoError(t, err)
	require.NoError(t, captured.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))

	// WRAPPERS-3: ChildSinkLease retains/cleans up as active, shares stable child queue, and clones content.
	lease1 := sink.AcquireChildSink("child-1")
	lease2 := sink.AcquireChildSink("child-1")
	assert.True(t, lease1.RetainTranscriptSpans())
	assert.True(t, lease1.Cleanup())
	assert.Same(t, lease1.Sink.OutputQueue(), lease2.Sink.OutputQueue())
	assert.Same(t, lease1.Sink.OutputQueue(), sink.ChildSink("child-1").OutputQueue())

	raw := []byte("original")
	cloned := sink.CaptureMessage(agent.MessageContent{Original: raw}, agent.SpanInfo{})
	raw[0] = 'X'
	assert.Equal(t, "original", string(cloned.Original))
	assert.ErrorIs(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "trust-1"}), agent.ErrCatalogProbeControlRefused)
}

func TestNewRegistry_RejectsStaticCatalogOnlyWithProbeCatalog(t *testing.T) {
	t.Parallel()

	_, err := agent.NewRegistry(agent.Registration{
		Provider:          leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		Plugin:            agent.ProviderDefaults{},
		Locator:           agenttest.RetryableLocator("pi", func(context.Context) bool { return true }),
		Start:             func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		StaticCatalogOnly: true,
		ProbeCatalog: func(context.Context, agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
			return nil, nil
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "StaticCatalogOnly")
}

func TestProbeProviderOptionCatalog_UnknownProviderReturnsError(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(agenttest.MustNewRegistry(), nil)
	_, err := m.ProbeProviderOptionCatalog(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{})
	require.Error(t, err)
}
