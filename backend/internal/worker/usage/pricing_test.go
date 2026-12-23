package usage

import (
	_ "embed"
	"math"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testPricingCatalogJSON holds fixed prices, so a change of an upstream price breaks no test.
//
//go:embed testdata/pricing_catalog.json
var testPricingCatalogJSON []byte

func TestDefaultPricingResolverLoadsGeneratedCatalog(t *testing.T) {
	t.Parallel()

	resolver, err := NewDefaultPricingResolver()
	require.NoError(t, err)
	assert.NotEmpty(t, resolver.Version())

	tokens := TokenBuckets{
		UncachedInput:      1_000_000,
		CacheRead:          500_000,
		NonReasoningOutput: 250_000,
	}
	for _, model := range []string{
		"claude-opus-4-6",
		"claude-sonnet-4-6",
		"gpt-5",
		// The name that Claude Code uses for its newest Opus, and the spelling of GitHub Copilot.
		"opus",
		"claude-opus-4.6",
		"gemini-2.5-pro",
		"deepseek-chat",
	} {
		cost, src, _ := resolver.Resolve(model, "", tokens, nil)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src, "model %s", model)
		assert.Greater(t, cost, int64(0), "model %s", model)
	}

	cost, src, savings := resolver.Resolve("completely-unknown-model-xyz", "", tokens, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, src)
	assert.Zero(t, cost)
	assert.Zero(t, savings)
}

func TestPricingResolverCatalogAndNormalization(t *testing.T) {
	t.Parallel()

	resolver, err := NewPricingResolverFromJSON(testPricingCatalogJSON)
	require.NoError(t, err)
	assert.NotEmpty(t, resolver.Version())

	tokens := TokenBuckets{
		UncachedInput:      1_000_000,
		CacheRead:          1_000_000,
		CacheWrite:         1_000_000,
		NonReasoningOutput: 500_000,
		Reasoning:          500_000,
	}

	// Exact match: claude-opus-4-6 ($15 + $1.50 + $18.75 + $37.50 + $37.50 = $110.25)
	cost, src, savings := resolver.Resolve("claude-opus-4-6", "", tokens, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src)
	assert.Equal(t, int64(110_250_000), cost)
	// Savings = 1M * ($15 - $1.50) = $13.50
	assert.Equal(t, int64(13_500_000), savings)

	// Provider prefix strip + alias.
	cost2, src2, savings2 := resolver.Resolve("anthropic/claude-opus-4-6", "", tokens, nil)
	assert.Equal(t, src, src2)
	assert.Equal(t, cost, cost2)
	assert.Equal(t, savings, savings2)

	// Dated suffix strip.
	cost3, src3, _ := resolver.Resolve("claude-sonnet-4-6-20260514", "", TokenBuckets{UncachedInput: 1_000_000}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src3)
	assert.Equal(t, int64(3_000_000), cost3)

	// servingModelID fallback when modelID is empty or unknown.
	cost4, src4, _ := resolver.Resolve("", "gpt-5.4-codex", TokenBuckets{UncachedInput: 1_000_000}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src4)
	assert.Equal(t, int64(2_500_000), cost4)

	cost5, src5, _ := resolver.Resolve("custom-unmapped-wrapper", "claude-haiku-4-5", TokenBuckets{UncachedInput: 1_000_000}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, src5)
	assert.Equal(t, int64(1_000_000), cost5)

	// Unpriced model returns UNPRICED and 0 (never fabricating a priced $0.00).
	cost6, src6, sav6 := resolver.Resolve("completely-unknown-model-xyz", "", tokens, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, src6)
	assert.Zero(t, cost6)
	assert.Zero(t, sav6)
}

func TestPricingResolverOverridesCyclesAndEdgeCases(t *testing.T) {
	t.Parallel()

	resolver, err := NewPricingResolverFromJSON(testPricingCatalogJSON)
	require.NoError(t, err)

	overrides := map[string]PriceOverride{
		"claude-sonnet-4-6": {
			ModelPattern: "claude-sonnet-4-6",
			Rates: ModelRates{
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
	cost, src, savings := resolver.Resolve("claude-sonnet-4-6", "", TokenBuckets{
		UncachedInput:      1_000_000,
		CacheRead:          1_000_000,
		NonReasoningOutput: 500_000,
	}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, src)
	assert.Equal(t, int64(19_000_000), cost)
	assert.Equal(t, int64(0), savings)
	assert.Equal(t, int64(0), resolver.EstimateCacheSavings("claude-sonnet-4-6", 1_000_000, overrides))

	// Alias override resolves through catalog and is tagged USER_OVERRIDE.
	aliasCost, aliasSrc, _ := resolver.Resolve("my-company-alias", "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, aliasSrc)
	assert.Equal(t, int64(15_000_000), aliasCost)

	// Cyclic alias terminates cleanly as UNPRICED.
	cycCost, cycSrc, cycSav := resolver.Resolve("cycle-a", "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, cycSrc)
	assert.Zero(t, cycCost)
	assert.Zero(t, cycSav)

	// Write-time cycle validation rejects self-alias and cycles.
	require.ErrorIs(t, ValidateAliasCycle("foo", "foo", nil), ErrPriceOverrideAliasCycle)
	require.ErrorIs(t, ValidateAliasCycle("cycle-c", "cycle-a", overrides), ErrPriceOverrideAliasCycle)
	require.NoError(t, ValidateAliasCycle("ok-alias", "claude-opus-4-6", overrides))

	// Zero tokens and very large (10^9) token counts compute without overflow.
	zCost, zSrc, zSav := resolver.Resolve("claude-opus-4-6", "", TokenBuckets{}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, zSrc)
	assert.Zero(t, zCost)
	assert.Zero(t, zSav)

	largeCost, largeSrc, largeSav := resolver.Resolve("claude-opus-4-6", "", TokenBuckets{
		UncachedInput: 1_000_000_000,
		CacheRead:     1_000_000_000,
	}, nil)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, largeSrc)
	assert.Equal(t, int64(16_500_000_000), largeCost)
	assert.Equal(t, int64(13_500_000_000), largeSav)
}

func TestPricingResolverRegressionOverflowAndUniformAliasHops(t *testing.T) {
	t.Parallel()

	resolver, err := NewPricingResolverFromJSON(testPricingCatalogJSON)
	require.NoError(t, err)

	// TRAPS-1: ValidateAliasCycle with empty/nil map must not panic and must detect self-cycles.
	require.ErrorIs(t, ValidateAliasCycle("self-a", "SELF-A", map[string]PriceOverride{}), ErrPriceOverrideAliasCycle)
	require.NoError(t, ValidateAliasCycle("alias-a", "claude-opus-4-6", map[string]PriceOverride{}))

	// TRAPS-6: 128-bit mulDivRoundHalfUp saturates cleanly without signed int64 wrap.
	hugeCost, hugeSrc, _ := resolver.Resolve("claude-opus-4-6", "", TokenBuckets{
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
	cost, src, _ := resolver.Resolve("hop-1", "", TokenBuckets{UncachedInput: 1_000_000}, overrides)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, src)
	assert.Equal(t, int64(3_000_000), cost)
}
