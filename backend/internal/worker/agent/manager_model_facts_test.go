package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestManagerAddsModelFactsAndPreservesStatedContextWindows(t *testing.T) {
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
		&leapmuxv1.AvailableOption{Id: "stated", ContextWindow: 300_000, ModelVendor: "old-vendor"},
		&leapmuxv1.AvailableOption{Id: "known"},
		&leapmuxv1.AvailableOption{Id: "unknown", ModelVendor: "stale-vendor"},
		&leapmuxv1.AvailableOption{Id: "stale", ContextWindow: 1, ContextWindowEstimated: true},
		&leapmuxv1.AvailableOption{Id: "forgotten", ContextWindow: 1, ContextWindowEstimated: true},
	)
	assert.Equal(t, groups, m.withModelFacts(groups, provider), "without a source, nothing changes")

	facts := map[string]ModelFacts{
		"stated": {ContextWindow: 1_000_000, Vendor: "anthropic"},
		"known":  {ContextWindow: 1_000_000, Vendor: "openai"},
		"stale":  {ContextWindow: 128_000, Vendor: "google"},
	}
	m.SetModelFactsLookup(func(p leapmuxv1.AgentProvider, model string) ModelFacts {
		assert.Equal(t, provider, p)
		return facts[model]
	})
	original := proto.Clone(groups[1])
	got := m.withModelFacts(groups, provider)
	want := group(
		&leapmuxv1.AvailableOption{Id: "stated", ContextWindow: 300_000, ModelVendor: "anthropic"},
		&leapmuxv1.AvailableOption{Id: "known", ContextWindow: 1_000_000, ContextWindowEstimated: true, ModelVendor: "openai"},
		&leapmuxv1.AvailableOption{Id: "unknown"},
		&leapmuxv1.AvailableOption{Id: "stale", ContextWindow: 128_000, ContextWindowEstimated: true, ModelVendor: "google"},
		&leapmuxv1.AvailableOption{Id: "forgotten"},
	)
	require.Len(t, got, len(want))
	for i := range want {
		assert.True(t, proto.Equal(want[i], got[i]), "%v", got[i])
	}
	assert.True(t, proto.Equal(original, groups[1]), "the provider still owns its group")

	// A second pass finds nothing to change, so it copies nothing.
	assert.Same(t, got[1], m.withModelFacts(got, provider)[1])
	assert.Empty(t, m.withModelFacts(nil, provider))
	assert.Len(t, m.withModelFacts(groups[:1], provider), 1)
}

func TestManagerDerivesDefaultSentinelVendorOnlyWhenAllKnownVendorsMatch(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	m := &Manager{}
	m.SetModelFactsLookup(func(_ leapmuxv1.AgentProvider, model string) ModelFacts {
		switch model {
		case "claude-opus-4-6", "claude-sonnet-4-6":
			return ModelFacts{ContextWindow: 1_000_000, Vendor: "anthropic"}
		case "gpt-5.4":
			return ModelFacts{ContextWindow: 400_000, Vendor: "openai"}
		default:
			return ModelFacts{}
		}
	})

	singleVendor := []*leapmuxv1.AvailableOptionGroup{{
		Id: OptionIDModel,
		Options: []*leapmuxv1.AvailableOption{
			{Id: DefaultModelSentinel, Name: "Default"},
			{Id: "claude-opus-4-6", Name: "Opus"},
			{Id: "claude-sonnet-4-6", Name: "Sonnet"},
			{Id: "custom-local", Name: "Custom"},
		},
	}}
	singleOriginal := proto.Clone(singleVendor[0])
	gotSingle := m.withModelFacts(singleVendor, provider)
	assert.Equal(t, "anthropic", gotSingle[0].GetOptions()[0].GetModelVendor())
	assert.Equal(t, "anthropic", gotSingle[0].GetOptions()[1].GetModelVendor())
	assert.Equal(t, "", gotSingle[0].GetOptions()[3].GetModelVendor())
	assert.True(t, proto.Equal(singleOriginal, singleVendor[0]), "cached group must remain unchanged")

	mixedVendor := []*leapmuxv1.AvailableOptionGroup{{
		Id: OptionIDModel,
		Options: []*leapmuxv1.AvailableOption{
			{Id: DefaultModelSentinel, Name: "Default", ModelVendor: "stale-vendor"},
			{Id: "claude-opus-4-6", Name: "Opus"},
			{Id: "gpt-5.4", Name: "GPT 5.4"},
		},
	}}
	mixedOriginal := proto.Clone(mixedVendor[0])
	gotMixed := m.withModelFacts(mixedVendor, provider)
	assert.Equal(t, "", gotMixed[0].GetOptions()[0].GetModelVendor())
	assert.Equal(t, "anthropic", gotMixed[0].GetOptions()[1].GetModelVendor())
	assert.Equal(t, "openai", gotMixed[0].GetOptions()[2].GetModelVendor())
	assert.True(t, proto.Equal(mixedOriginal, mixedVendor[0]), "cached group must remain unchanged")
}
