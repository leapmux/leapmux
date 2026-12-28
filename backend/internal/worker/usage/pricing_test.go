package usage

import (
	"math"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/antigravity"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog/modelcatalogtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testCatalogSource holds fixed prices, so a change of an upstream price breaks no test.
func testCatalogSource(t testing.TB) CatalogSource {
	t.Helper()
	price := func(input, cacheRead, cacheWrite, output string) string {
		return `{"prices":[{"usdPerMtok":{"input":` + input + `,"cacheRead":` + cacheRead + `,"cacheWrite":` + cacheWrite + `,"output":` + output + `}}]}`
	}
	return modelcatalogtest.New(t, `{
		"anthropic/claude-opus-4-6":`+price("15", "1.5", "18.75", "75")+`,
		"anthropic/claude-opus-4-6-max":`+price("30", "3", "37.5", "150")+`,
		"anthropic/claude-sonnet-4-6":`+price("3", "0.3", "3.75", "15")+`,
		"anthropic/claude-haiku-4-5":`+price("1", "0.1", "1.25", "5")+`,
		"openai/gpt-5.4-codex":`+price("2.5", "0.25", "2.5", "15")+`,
		"github-copilot/claude-opus-4.6":`+price("10", "1", "12.5", "50")+`,
		"google/gemini-3.8-flash":{"prices":[
			{"usdPerMtok":{"input":0.75,"output":3.75}},
			{"from":"2027-01-01","usdPerMtok":{"input":1.5,"output":7.5}}
		]}
	}`, `{
		"claude-opus-4-6":"anthropic/claude-opus-4-6",
		"claude-opus-4-6-max":"anthropic/claude-opus-4-6-max",
		"opus":"anthropic/claude-opus-4-6",
		"claude-sonnet-4-6":"anthropic/claude-sonnet-4-6",
		"claude-haiku-4-5":"anthropic/claude-haiku-4-5",
		"gpt-5.4-codex":"openai/gpt-5.4-codex",
		"gemini-3.8-flash":"google/gemini-3.8-flash"
	}`)
}

func testRegistry(t testing.TB) *agent.Registry {
	t.Helper()
	copilot := testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, &stubUsageProvider{})
	copilot.ModelCatalogProvider = "github-copilot"
	registry, err := agent.NewRegistry(copilot, antigravity.Registration())
	require.NoError(t, err)
	return registry
}

// resolve estimates the cost of a usage of 2026-12-23.
func resolve(t testing.TB, model, servingModel string, tokens TokenBuckets, overrides map[string]PriceOverride) (int64, leapmuxv1.UsageCostSource, int64) {
	t.Helper()
	return NewPricingResolver(testCatalogSource(t).Catalog(), testRegistry(t), overrides).Resolve(PricedUsage{
		Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ModelID: model, ServingModelID: servingModel, Day: "2026-12-23", Tokens: tokens,
	})
}

func TestPricingResolverUsesThePriceOfTheDay(t *testing.T) {
	t.Parallel()

	resolver := NewPricingResolver(testCatalogSource(t).Catalog(), testRegistry(t), nil)
	for day, want := range map[modelcatalog.Day]int64{"2026-12-01": 750_000, "2026-12-31": 750_000, "2027-01-01": 1_500_000} {
		cost, source, _ := resolver.Resolve(PricedUsage{ModelID: "gemini-3.8-flash", Day: day, Tokens: TokenBuckets{UncachedInput: 1_000_000}})
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, source, day)
		assert.Equal(t, want, cost, day)
	}
}

func TestPricingResolverPrefersTheProviderOfTheAgent(t *testing.T) {
	t.Parallel()

	resolver := NewPricingResolver(testCatalogSource(t).Catalog(), testRegistry(t), nil)
	for provider, want := range map[leapmuxv1.AgentProvider]int64{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT: 10_000_000,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE:    15_000_000,
	} {
		cost, _, _ := resolver.Resolve(PricedUsage{Provider: provider, ModelID: "claude-opus-4.6", Day: "2026-12-23", Tokens: TokenBuckets{UncachedInput: 1_000_000}})
		assert.Equal(t, want, cost, provider)
	}
}

func TestPricingResolverAppliesAnOverrideToEachNameOfItsModel(t *testing.T) {
	t.Parallel()

	overrides := map[string]PriceOverride{"claude-opus-4-6": {ModelPattern: "claude-opus-4-6", Rates: modelcatalog.Rates{InputUSDPerMtokMicros: 7_000_000}}}
	for _, name := range []string{"claude-opus-4-6", "opus", "opus[1m]", "claude-opus-4-6-high", "claude-4.6-opus", "anthropic/claude-opus-4-6"} {
		cost, source, _ := resolve(t, name, "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, source, name)
		assert.Equal(t, int64(7_000_000), cost, name)
	}
	// The second name is another model, and not claude-opus-4-6 with an effort.
	for _, name := range []string{"claude-sonnet-4-6", "claude-opus-4-6-max"} {
		_, source, _ := resolve(t, name, "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, source, name)
	}
}

func TestPricingResolverKeepsACostThatTheProviderStated(t *testing.T) {
	t.Parallel()

	resolver := NewPricingResolver(testCatalogSource(t).Catalog(), testRegistry(t), nil)
	usage := PricedUsage{ModelID: "claude-opus-4-6", Day: "2026-12-23", Tokens: TokenBuckets{UncachedInput: 1_000_000, CacheRead: 1_000_000}}
	for name, tc := range map[string]struct {
		model                       string
		stored                      leapmuxv1.UsageCostSource
		cost, savings, pricedTokens int64
		source                      leapmuxv1.UsageCostSource
	}{
		"a stated cost":                   {"claude-opus-4-6", leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, 42, 13_500_000, 2_000_000, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED},
		"a stated cost of an unknown one": {"unknown", leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, 42, 0, 2_000_000, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED},
		"no stated cost":                  {"claude-opus-4-6", leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, 16_500_000, 13_500_000, 2_000_000, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE},
		"no price at all":                 {"unknown", leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, 0, 0, 0, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED},
	} {
		usage.ModelID = tc.model
		cost, source, savings, pricedTokens := resolver.settle(usage, tc.stored, 42)
		assert.Equal(t, tc.cost, cost, name)
		assert.Equal(t, tc.source, source, name)
		assert.Equal(t, tc.savings, savings, name)
		assert.Equal(t, tc.pricedTokens, pricedTokens, name)
	}
}

func TestPricingResolverCatalogAndNormalization(t *testing.T) {
	t.Parallel()

	tokens := TokenBuckets{
		UncachedInput:      1_000_000,
		CacheRead:          1_000_000,
		CacheWrite:         1_000_000,
		NonReasoningOutput: 500_000,
		Reasoning:          500_000,
	}

	// Exact match: claude-opus-4-6 ($15 + $1.50 + $18.75 + $37.50 + $37.50 = $110.25)
	cost, src, savings := resolve(t, "claude-opus-4-6", "", tokens, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src)
	assert.Equal(t, int64(110_250_000), cost)
	// Savings = 1M * ($15 - $1.50) = $13.50
	assert.Equal(t, int64(13_500_000), savings)

	// Provider prefix strip + alias.
	cost2, src2, savings2 := resolve(t, "anthropic/claude-opus-4-6", "", tokens, nil)
	assert.Equal(t, src, src2)
	assert.Equal(t, cost, cost2)
	assert.Equal(t, savings, savings2)

	// Dated suffix strip.
	cost3, src3, _ := resolve(t, "claude-sonnet-4-6-20260514", "", TokenBuckets{UncachedInput: 1_000_000}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src3)
	assert.Equal(t, int64(3_000_000), cost3)

	// servingModelID fallback when modelID is empty or unknown.
	cost4, src4, _ := resolve(t, "", "gpt-5.4-codex", TokenBuckets{UncachedInput: 1_000_000}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src4)
	assert.Equal(t, int64(2_500_000), cost4)

	cost5, src5, _ := resolve(t, "custom-unmapped-wrapper", "claude-haiku-4-5", TokenBuckets{UncachedInput: 1_000_000}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src5)
	assert.Equal(t, int64(1_000_000), cost5)

	// Unpriced model returns UNPRICED and 0 (never fabricating a priced $0.00).
	cost6, src6, sav6 := resolve(t, "completely-unknown-model-xyz", "", tokens, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, src6)
	assert.Zero(t, cost6)
	assert.Zero(t, sav6)
}

func TestPricingResolverOverridesCyclesAndEdgeCases(t *testing.T) {
	t.Parallel()

	overrides := map[string]PriceOverride{
		"claude-sonnet-4-6": {
			ModelPattern: "claude-sonnet-4-6",
			Rates: modelcatalog.Rates{
				InputUSDPerMtokMicros:     4_000_000,
				CacheReadUSDPerMtokMicros: 5_000_000, // deliberately > input to test clamping
				OutputUSDPerMtokMicros:    20_000_000,
			},
		},
		"my-company-alias": {
			ModelPattern: "my-company-alias",
			AliasTarget:  "claude-opus-4-6",
		},
		"cycle-a": {
			ModelPattern: "cycle-a",
			AliasTarget:  "cycle-b",
		},
		"cycle-b": {
			ModelPattern: "cycle-b",
			AliasTarget:  "cycle-a",
		},
	}

	// Override takes precedence over catalog and clamps negative cache savings to 0.
	cost, src, savings := resolve(t, "claude-sonnet-4-6", "", TokenBuckets{
		UncachedInput:      1_000_000,
		CacheRead:          1_000_000,
		NonReasoningOutput: 500_000,
	}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, src)
	assert.Equal(t, int64(19_000_000), cost)
	assert.Equal(t, int64(0), savings)

	// Alias override resolves through catalog and is tagged USER_OVERRIDE.
	aliasCost, aliasSrc, _ := resolve(t, "my-company-alias", "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, aliasSrc)
	assert.Equal(t, int64(15_000_000), aliasCost)

	// Cyclic alias terminates cleanly as UNPRICED.
	cycCost, cycSrc, cycSav := resolve(t, "cycle-a", "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, cycSrc)
	assert.Zero(t, cycCost)
	assert.Zero(t, cycSav)

	// Write-time cycle validation rejects self-alias and cycles.
	require.ErrorIs(t, ValidateAliasCycle("foo", "foo", nil), ErrPriceOverrideAliasCycle)
	require.ErrorIs(t, ValidateAliasCycle("cycle-c", "cycle-a", overrides), ErrPriceOverrideAliasCycle)
	require.NoError(t, ValidateAliasCycle("ok-alias", "claude-opus-4-6", overrides))

	// Zero tokens and very large (10^9) token counts compute without overflow.
	zCost, zSrc, zSav := resolve(t, "claude-opus-4-6", "", TokenBuckets{}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, zSrc)
	assert.Zero(t, zCost)
	assert.Zero(t, zSav)

	largeCost, largeSrc, largeSav := resolve(t, "claude-opus-4-6", "", TokenBuckets{
		UncachedInput: 1_000_000_000,
		CacheRead:     1_000_000_000,
	}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, largeSrc)
	assert.Equal(t, int64(16_500_000_000), largeCost)
	assert.Equal(t, int64(13_500_000_000), largeSav)
}

func TestPricingResolverRegressionOverflowAndUniformAliasHops(t *testing.T) {
	t.Parallel()

	// TRAPS-1: ValidateAliasCycle with empty/nil map must not panic and must detect self-cycles.
	require.ErrorIs(t, ValidateAliasCycle("self-a", "SELF-A", map[string]PriceOverride{}), ErrPriceOverrideAliasCycle)
	require.NoError(t, ValidateAliasCycle("alias-a", "claude-opus-4-6", map[string]PriceOverride{}))

	// TRAPS-6: 128-bit mulDivRoundHalfUp saturates cleanly without signed int64 wrap.
	hugeCost, hugeSrc, _ := resolve(t, "claude-opus-4-6", "", TokenBuckets{
		UncachedInput:      math.MaxInt64 / 2,
		NonReasoningOutput: math.MaxInt64 / 2,
	}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, hugeSrc)
	assert.Equal(t, int64(math.MaxInt64), hugeCost)

	// ALTITUDE-4: Uniform override -> catalog -> alias resolution across multi-hop alias chains
	// and composable provider-prefix / tag / dated-suffix stripping.
	overrides := map[string]PriceOverride{
		"hop-1": {
			ModelPattern: "hop-1",
			AliasTarget:  "hop-2",
		},
		"hop-2": {
			ModelPattern: "hop-2",
			AliasTarget:  "anthropic/claude-sonnet-4-6[1m]-20260514",
		},
	}
	cost, src, _ := resolve(t, "hop-1", "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, src)
	assert.Equal(t, int64(3_000_000), cost)
}

func TestAntigravityUsageOverrideWithPricedVariant(t *testing.T) {
	t.Parallel()
	// Both the family and the variant are separate entries in the test catalog.
	const family = "claude-opus-4-6"
	const variant = family + "-max"
	catalog := testCatalogSource(t).Catalog()
	registry := testRegistry(t)
	usage := PricedUsage{
		Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
		ModelID:  variant, Day: "2026-12-21", Tokens: TokenBuckets{UncachedInput: 1_000_000},
	}
	cost, _, _ := NewPricingResolver(catalog, registry, nil).Resolve(usage)
	assert.Equal(t, int64(30_000_000), cost)
	overrides := map[string]PriceOverride{family: {AliasTarget: "claude-sonnet-4-6"}}
	cost, source, _ := NewPricingResolver(catalog, registry, overrides).Resolve(usage)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, source)
	assert.Equal(t, int64(3_000_000), cost)
	overrides[variant] = PriceOverride{Rates: modelcatalog.Rates{InputUSDPerMtokMicros: 9_000_000}}
	resolver := NewPricingResolver(catalog, registry, overrides)
	cost, _, _ = resolver.Resolve(usage)
	assert.Equal(t, int64(9_000_000), cost)
	cost, _, _, _ = resolver.settle(usage, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, 123)
	assert.Equal(t, int64(123), cost)
}
