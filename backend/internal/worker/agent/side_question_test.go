package agent

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestManagerOffersSideQuestionIsNonBlockingCachesAndCancelsOnStopAll(t *testing.T) {
	t.Parallel()

	probeStarted := make(chan struct{}, 2)
	probeRelease := make(chan struct{})
	var probeCalls atomic.Int32

	reg := &Registry{
		byProvider: map[leapmuxv1.AgentProvider]Registration{
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE: {
				Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				SideQuestionOptions: func(map[string]string) map[string]string { return nil },
				SideQuestionReady: func(ctx context.Context) bool {
					probeCalls.Add(1)
					select {
					case probeStarted <- struct{}{}:
					default:
					}
					select {
					case <-probeRelease:
						return true
					case <-ctx.Done():
						return false
					}
				},
			},
		},
	}

	mgr := NewManager(reg, nil)
	t.Cleanup(func() { mgr.StopAll(time.Second) })

	// Cold cache returns immediately (false) and starts one async probe.
	assert.False(t, mgr.OffersSideQuestion(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))
	select {
	case <-probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background side-question probe did not start")
	}
	// A second call while in flight must not spawn a duplicate probe.
	assert.False(t, mgr.OffersSideQuestion(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))
	assert.EqualValues(t, 1, probeCalls.Load())

	close(probeRelease)
	require.Eventually(t, func() bool {
		return mgr.OffersSideQuestion(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	}, 2*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 1, probeCalls.Load(), "fresh cached result must not re-probe")

	// A separate manager whose probe blocks must cancel and join cleanly on StopAll.
	canceled := make(chan struct{})
	regCancel := &Registry{
		byProvider: map[leapmuxv1.AgentProvider]Registration{
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE: {
				Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				SideQuestionOptions: func(map[string]string) map[string]string { return nil },
				SideQuestionReady: func(ctx context.Context) bool {
					<-ctx.Done()
					close(canceled)
					return false
				},
			},
		},
	}
	mgrCancel := NewManager(regCancel, nil)
	assert.False(t, mgrCancel.OffersSideQuestion(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))
	mgrCancel.StopAll(time.Second)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("StopAll did not cancel the in-flight side-question probe")
	}
}

func TestManagerOffersSideQuestionStaticallyWhenReadyHookIsNil(t *testing.T) {
	t.Parallel()
	reg := &Registry{
		byProvider: map[leapmuxv1.AgentProvider]Registration{
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX: {
				Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				SideQuestionOptions: func(base map[string]string) map[string]string {
					return CopySideQuestionOptions(base, nil, OptionIDModel)
				},
			},
		},
	}
	mgr := NewManager(reg, nil)
	t.Cleanup(func() { mgr.StopAll(time.Second) })
	assert.True(t, mgr.OffersSideQuestion(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX))
	assert.False(t, mgr.OffersSideQuestion(leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES))
}
