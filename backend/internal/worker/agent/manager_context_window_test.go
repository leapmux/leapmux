package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestManagerAddsTheContextWindowsThatAnAgentDoesNotState(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	group := func(options ...*leapmuxv1.AvailableOption) []*leapmuxv1.AvailableOptionGroup {
		return []*leapmuxv1.AvailableOptionGroup{
			{Id: OptionIDEffort, Options: []*leapmuxv1.AvailableOption{{Id: "known"}}},
			{Id: OptionIDModel, Options: options},
		}
	}
	m := &Manager{}
	groups := group(
		&leapmuxv1.AvailableOption{Id: "stated", ContextWindow: 300_000},
		&leapmuxv1.AvailableOption{Id: "known"},
		&leapmuxv1.AvailableOption{Id: "unknown"},
		&leapmuxv1.AvailableOption{Id: "stale", ContextWindow: 1, ContextWindowEstimated: true},
		&leapmuxv1.AvailableOption{Id: "forgotten", ContextWindow: 1, ContextWindowEstimated: true},
	)
	assert.Equal(t, groups, m.withContextWindows(groups, provider), "without a source, nothing changes")

	windows := map[string]int64{"stated": 1_000_000, "known": 1_000_000, "stale": 128_000}
	m.SetContextWindowLookup(func(p leapmuxv1.AgentProvider, model string) int64 {
		assert.Equal(t, provider, p)
		return windows[model]
	})
	original := proto.Clone(groups[1])
	got := m.withContextWindows(groups, provider)
	want := group(
		&leapmuxv1.AvailableOption{Id: "stated", ContextWindow: 300_000},
		&leapmuxv1.AvailableOption{Id: "known", ContextWindow: 1_000_000, ContextWindowEstimated: true},
		&leapmuxv1.AvailableOption{Id: "unknown"},
		&leapmuxv1.AvailableOption{Id: "stale", ContextWindow: 128_000, ContextWindowEstimated: true},
		&leapmuxv1.AvailableOption{Id: "forgotten"},
	)
	require.Len(t, got, len(want))
	for i := range want {
		assert.True(t, proto.Equal(want[i], got[i]), "%v", got[i])
	}
	assert.True(t, proto.Equal(original, groups[1]), "the provider still owns its group")

	// A second pass finds nothing to change, so it copies nothing.
	assert.Same(t, got[1], m.withContextWindows(got, provider)[1])
	assert.Empty(t, m.withContextWindows(nil, provider))
	assert.Len(t, m.withContextWindows(groups[:1], provider), 1)
}
