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
		ProbeCatalog: func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
			observedDir = opts.WorkingDir
			observedDirs = opts.AgentDirs
			observedPrompt = opts.ConfirmStartupPrompt
			info, err := os.Stat(opts.WorkingDir)
			require.NoError(t, err)
			assert.True(t, info.IsDir())
			return agent.CatalogProbe{OptionGroups: probeTestGroups("gpt-5.4")}, nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	require.NoError(t, m.PrepareAgentDirs(t.Context(), t.TempDir()))

	probe, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{
		ConfirmStartupPrompt: func(context.Context, agent.StartupPrompt) (bool, error) { return true, nil },
	}, false)
	require.NoError(t, err)
	assert.False(t, startCalled)
	assert.NotNil(t, observedDirs)
	assert.Nil(t, observedPrompt, "catalog probe must clear ConfirmStartupPrompt")
	_, statErr := os.Stat(observedDir)
	assert.True(t, os.IsNotExist(statErr), "temp probe directory must be removed after probe")
	require.NotNil(t, optionids.GroupByID(probe.OptionGroups, agent.OptionIDModel))
	assert.Equal(t, "gpt-5.4", optionids.GroupByID(probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())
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
		ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{OptionGroups: source}, nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(regMissing, regCloned), nil)

	_, err := m.ProbeProviderOptionCatalog(t.Context(), missingProvider, agent.Options{}, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not declare a catalog probe")
	assert.False(t, startCalled)

	probe, err := m.ProbeProviderOptionCatalog(t.Context(), clonedProvider, agent.Options{}, false)
	require.NoError(t, err)
	require.Len(t, probe.OptionGroups, 1)
	probe.OptionGroups[0].DefaultValue = "mutated"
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
		ProbeCatalog: func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
				return agent.CatalogProbe{OptionGroups: probeTestGroups("shared-model")}, nil
			case <-ctx.Done():
				return agent.CatalogProbe{}, ctx.Err()
			}
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	type probeResult struct {
		probe agent.CatalogProbe
		err   error
	}
	res1 := make(chan probeResult, 1)
	res2 := make(chan probeResult, 1)

	go func() {
		p, err := m.ProbeProviderOptionCatalog(ctx1, provider, agent.Options{StartupTimeout: 5 * time.Second}, false)
		res1 <- probeResult{p, err}
	}()
	<-started
	go func() {
		p, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: 5 * time.Second}, false)
		res2 <- probeResult{p, err}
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
	require.NotNil(t, optionids.GroupByID(r2.probe.OptionGroups, agent.OptionIDModel))
	assert.Equal(t, "shared-model", optionids.GroupByID(r2.probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())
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
		ProbeCatalog: func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
			started <- struct{}{}
			<-ctx.Done()
			probeCanceled <- struct{}{}
			return agent.CatalogProbe{}, ctx.Err()
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

	// 1. Sole waiter cancellation stops the probe.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := m.ProbeProviderOptionCatalog(ctx, provider, agent.Options{StartupTimeout: 5 * time.Second}, false)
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
		_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: 5 * time.Second}, false)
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

	_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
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
			ProbeCatalog: func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
				groups, err := probe(ctx, provider)
				return agent.CatalogProbe{OptionGroups: groups}, err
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
				probe, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: time.Minute}, false)
				if assert.NoError(t, err) {
					assert.Equal(t, provider.String(), optionids.GroupByID(probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())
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
				_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: timeout}, false)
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
					_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: time.Second}, false)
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
				_, err := m.ProbeProviderOptionCatalog(ctx, provider, agent.Options{StartupTimeout: time.Hour}, false)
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

func TestProbeProviderOptionCatalog_UnknownProviderReturnsError(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(agenttest.MustNewRegistry(), nil)
	_, err := m.ProbeProviderOptionCatalog(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{}, false)
	require.Error(t, err)
}

func TestProbeProviderOptionCatalog_CachesWithinTTLAndRespectsRefresh(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var calls atomic.Int32
		reg := agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				n := calls.Add(1)
				return agent.CatalogProbe{
					OptionGroups: probeTestGroups("model-v" + string(rune('0'+n))),
					SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

		p1, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.False(t, p1.Cached)
		assert.Equal(t, int32(1), calls.Load())
		assert.Equal(t, "model-v1", optionids.GroupByID(p1.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		// Second call within 60 s reuses the cached probe.
		time.Sleep(30 * time.Second)
		p2, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.True(t, p2.Cached)
		assert.Equal(t, int32(1), calls.Load())
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, p2.SignIn)
		assert.Equal(t, "model-v1", optionids.GroupByID(p2.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		// Mutating the cached answer must not alter subsequent cached answers.
		p2.OptionGroups[0].DefaultValue = "mutated"
		p2b, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.True(t, p2b.Cached)
		assert.Equal(t, "model-v1", optionids.GroupByID(p2b.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		// After 60 s, the cache expires and runs a second probe.
		time.Sleep(31 * time.Second)
		p3, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.False(t, p3.Cached)
		assert.Equal(t, int32(2), calls.Load())
		assert.Equal(t, "model-v2", optionids.GroupByID(p3.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		// refresh=true bypasses the fresh cache immediately.
		p4, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, true)
		require.NoError(t, err)
		assert.False(t, p4.Cached)
		assert.Equal(t, int32(3), calls.Load())
		assert.Equal(t, "model-v3", optionids.GroupByID(p4.OptionGroups, agent.OptionIDModel).GetDefaultValue())
	})
}

func TestProbeProviderOptionCatalog_NeverCachesFaultsAndClearsCacheOnFailedRefresh(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var calls atomic.Int32
		var mode atomic.Int32 // 0: error, 1: signed_out, 2: ok
		reg := agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				calls.Add(1)
				switch mode.Load() {
				case 0:
					return agent.CatalogProbe{}, errors.New("probe boom")
				case 1:
					return agent.CatalogProbe{
						OptionGroups: probeTestGroups("m"),
						SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
					}, nil
				default:
					return agent.CatalogProbe{
						OptionGroups: probeTestGroups("m"),
						SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
					}, nil
				}
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

		// 1. Failed probe is not cached.
		mode.Store(0)
		_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.Error(t, err)
		mode.Store(2)
		p, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.False(t, p.Cached)
		assert.Equal(t, int32(2), calls.Load())

		// 2. SIGNED_OUT with no error is not cached.
		mode.Store(1)
		p, err = m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, true)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, p.SignIn)
		p, err = m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.False(t, p.Cached)
		assert.Equal(t, int32(4), calls.Load())

		// 3. A success, then a failed refresh, clears the cache so the next call runs a probe.
		mode.Store(2)
		_, err = m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, true)
		require.NoError(t, err)
		mode.Store(0)
		_, err = m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, true)
		require.Error(t, err)
		mode.Store(2)
		p, err = m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.False(t, p.Cached)
		assert.Equal(t, int32(7), calls.Load())
	})
}

func TestProbeProviderOptionCatalog_JoinerRetriesOnceAfterSharedFault(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		hangFirst bool
	}{
		{name: "error fault", hangFirst: false},
		{name: "timeout fault", hangFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
				var calls atomic.Int32
				releaseFirst := make(chan struct{})
				reg := agent.Registration{
					Provider: provider,
					Plugin:   agent.ProviderDefaults{},
					Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
					Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
					ProbeCatalog: func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
						n := calls.Add(1)
						if n == 1 {
							if tc.hangFirst {
								<-ctx.Done()
								return agent.CatalogProbe{}, ctx.Err()
							}
							<-releaseFirst
							return agent.CatalogProbe{}, errors.New("stale failure")
						}
						return agent.CatalogProbe{
							OptionGroups: probeTestGroups("repaired"),
							SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
						}, nil
					},
				}
				m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

				type result struct {
					probe agent.CatalogProbe
					err   error
				}
				res1 := make(chan result, 1)
				res2 := make(chan result, 1)
				opts := agent.Options{StartupTimeout: 10 * time.Second}
				go func() {
					p, err := m.ProbeProviderOptionCatalog(t.Context(), provider, opts, false)
					res1 <- result{p, err}
				}()
				synctest.Wait()
				require.Equal(t, int32(1), calls.Load())

				go func() {
					p, err := m.ProbeProviderOptionCatalog(t.Context(), provider, opts, false)
					res2 <- result{p, err}
				}()
				synctest.Wait()
				require.Equal(t, 2, m.CatalogProbeWaitersForTest(provider))

				if !tc.hangFirst {
					close(releaseFirst)
				}
				r1 := <-res1
				r2 := <-res2
				require.Error(t, r1.err, "the caller that started the failing probe receives the failure")
				if tc.hangFirst {
					assert.ErrorIs(t, r1.err, context.DeadlineExceeded)
				}
				require.NoError(t, r2.err, "the caller that joined retries once and receives the repaired result")
				assert.Equal(t, "repaired", optionids.GroupByID(r2.probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())
				assert.Equal(t, int32(2), calls.Load())
			})
		})
	}
}

func TestProbeProviderOptionCatalog_CapsTimeoutAt60SecondsAndHonorsShorterTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var seenTimeout atomic.Int64
		reg := agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
				seenTimeout.Store(int64(opts.StartupTimeout))
				<-ctx.Done()
				return agent.CatalogProbe{}, ctx.Err()
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

		start := time.Now()
		_, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: 5 * time.Minute}, false)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 60*time.Second, time.Since(start))
		assert.Equal(t, 60*time.Second, time.Duration(seenTimeout.Load()))

		start = time.Now()
		_, err = m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{StartupTimeout: 10 * time.Second}, false)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 10*time.Second, time.Since(start))
		assert.Equal(t, 10*time.Second, time.Duration(seenTimeout.Load()))
	})
}

func TestProbeProviderOptionCatalog_DetachedProbeDoesNotPopulateCache(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var calls atomic.Int32
		releaseFirst := make(chan struct{})
		firstFinished := make(chan struct{})
		reg := agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(_ context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
				n := calls.Add(1)
				if n == 1 {
					// Ignore context cancellation and return groups anyway.
					<-releaseFirst
					defer close(firstFinished)
					return agent.CatalogProbe{OptionGroups: probeTestGroups("stale")}, nil
				}
				return agent.CatalogProbe{OptionGroups: probeTestGroups("fresh")}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := m.ProbeProviderOptionCatalog(ctx, provider, agent.Options{}, false)
			done <- err
		}()
		synctest.Wait()
		require.Equal(t, int32(1), calls.Load())

		cancel()
		require.ErrorIs(t, <-done, context.Canceled)

		close(releaseFirst)
		<-firstFinished
		synctest.Wait()

		probe, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.False(t, probe.Cached)
		assert.Equal(t, int32(2), calls.Load())
		assert.Equal(t, "fresh", optionids.GroupByID(probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())
	})
}

func TestProbeProviderOptionCatalog_RefreshDoesNotJoinStaleInFlightProbe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var calls atomic.Int32
		releaseFirst := make(chan struct{})
		releaseSecond := make(chan struct{})
		reg := agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(_ context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
				n := calls.Add(1)
				if n == 1 {
					<-releaseFirst
					return agent.CatalogProbe{
						OptionGroups: probeTestGroups("stale-model"),
						SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
					}, nil
				}
				<-releaseSecond
				return agent.CatalogProbe{
					OptionGroups: probeTestGroups("fresh-model"),
					SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

		type result struct {
			probe agent.CatalogProbe
			err   error
		}
		res1 := make(chan result, 1)
		res2 := make(chan result, 1)
		go func() {
			p, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
			res1 <- result{p, err}
		}()
		synctest.Wait()
		require.Equal(t, int32(1), calls.Load())

		go func() {
			p, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, true)
			res2 <- result{p, err}
		}()
		synctest.Wait()
		require.Equal(t, int32(2), calls.Load(), "refresh=true must start a fresh probe instead of joining an older in-flight probe")

		// Release the fresh probe first, then let the superseded older probe finish afterward.
		close(releaseSecond)
		r2 := <-res2
		require.NoError(t, r2.err)
		assert.Equal(t, "fresh-model", optionids.GroupByID(r2.probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		close(releaseFirst)
		r1 := <-res1
		require.NoError(t, r1.err)
		assert.Equal(t, "stale-model", optionids.GroupByID(r1.probe.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		// A subsequent non-refresh call must see the fresh result, not the superseded probe.
		r3, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{}, false)
		require.NoError(t, err)
		assert.True(t, r3.Cached)
		assert.Equal(t, "fresh-model", optionids.GroupByID(r3.OptionGroups, agent.OptionIDModel).GetDefaultValue())
	})
}

func TestProbeProviderOptionCatalog_KeysCacheByOptions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var calls atomic.Int32
		reg := agent.Registration{
			Provider: provider,
			Plugin:   agent.ProviderDefaults{},
			Locator:  agenttest.RetryableLocator("test", func(context.Context) bool { return true }),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
				calls.Add(1)
				return agent.CatalogProbe{
					OptionGroups: probeTestGroups("model-" + opts.Shell),
					SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)

		p1, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{Shell: "/bin/sh"}, false)
		require.NoError(t, err)
		assert.Equal(t, "model-/bin/sh", optionids.GroupByID(p1.OptionGroups, agent.OptionIDModel).GetDefaultValue())

		p2, err := m.ProbeProviderOptionCatalog(t.Context(), provider, agent.Options{Shell: "/bin/zsh"}, false)
		require.NoError(t, err)
		assert.False(t, p2.Cached, "distinct options must not hit another option set's cache entry")
		assert.Equal(t, "model-/bin/zsh", optionids.GroupByID(p2.OptionGroups, agent.OptionIDModel).GetDefaultValue())
		assert.Equal(t, int32(2), calls.Load())
	})
}
