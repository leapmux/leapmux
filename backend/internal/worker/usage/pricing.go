package usage

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
)

const (
	tokensPerMillion = 1_000_000
	maxAliasHopDepth = 4
)

var (
	// ErrInvalidPriceOverride indicates an invalid model pricing override payload.
	ErrInvalidPriceOverride = errors.New("invalid usage price override")
	// ErrPriceOverrideAliasCycle indicates an alias override that forms a cycle.
	ErrPriceOverrideAliasCycle = errors.New("usage price override alias forms a cycle")
)

// TokenBuckets holds the five mutually exclusive additive token counts.
type TokenBuckets struct {
	UncachedInput      int64
	CacheRead          int64
	CacheWrite         int64
	NonReasoningOutput int64
	Reasoning          int64
}

// Total returns the saturating sum of the five clamped non-negative token buckets.
func (b TokenBuckets) Total() int64 {
	return agent.SaturatingAddInt64(
		max(0, b.UncachedInput),
		max(0, b.CacheRead),
		max(0, b.CacheWrite),
		max(0, b.NonReasoningOutput),
		max(0, b.Reasoning),
	)
}

// PriceOverride represents one user-configured model override or alias mapping.
type PriceOverride struct {
	ModelPattern string
	AliasTarget  string
	Rates        modelcatalog.Rates
}

// PricedUsage is the usage whose price a PricingResolver estimates.
type PricedUsage struct {
	Provider       leapmuxv1.AgentProvider
	ModelID        string
	ServingModelID string
	// Day is the UTC day of the usage, because a price can change.
	Day    modelcatalog.Day
	Tokens TokenBuckets
}

// PricingResolver estimates the cost of usage from one version of the model catalog and one set of overrides. A query
// makes one for all of its rows, so a new catalog never changes the prices in the middle of an answer.
type PricingResolver struct {
	catalog   *modelcatalog.Catalog
	registry  *agent.Registry
	overrides map[string]PriceOverride
	// found holds each answer of lookupModel. A long period has many rows and few models.
	found map[modelOnDay]modelPrice
}

type modelOnDay struct {
	provider leapmuxv1.AgentProvider
	name     string
	day      modelcatalog.Day
}

type modelPrice struct {
	rates  modelcatalog.Rates
	source leapmuxv1.UsageCostSource
	ok     bool
}

// NewPricingResolver returns a PricingResolver for one goroutine.
func NewPricingResolver(catalog *modelcatalog.Catalog, registry *agent.Registry, overrides map[string]PriceOverride) *PricingResolver {
	return &PricingResolver{
		catalog:   catalog,
		registry:  registry,
		overrides: normalizeOverridesMap(overrides),
		found:     make(map[modelOnDay]modelPrice),
	}
}

// Resolve computes the estimated USD cost (in micro-USD), the cost source, and the estimated cache savings (in
// micro-USD) of a usage. It looks for the model, and then for the serving model. Without a price, it returns
// (0, USAGE_COST_SOURCE_UNPRICED, 0).
func (r *PricingResolver) Resolve(u PricedUsage) (int64, leapmuxv1.UsageCostSource, int64) {
	price := r.lookup(u)
	if !price.ok {
		return 0, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, 0
	}
	return computeCostMicros(u.Tokens, price.rates), price.source, computeCacheSavingsMicros(u.Tokens.CacheRead, price.rates)
}

// settle returns the cost to report for a stored usage: the stored cost when the agent or its provider stated it, and
// otherwise an estimate. It also returns how many of the tokens have a price.
func (r *PricingResolver) settle(u PricedUsage, storedSource leapmuxv1.UsageCostSource, storedCostMicros int64) (costMicros int64, source leapmuxv1.UsageCostSource, cacheSavings, pricedTokens int64) {
	costMicros, source, cacheSavings = r.Resolve(u)
	if IsAuthoritativeCostSource(storedSource) {
		costMicros, source = storedCostMicros, storedSource
	}
	if source != leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED && source != leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY {
		pricedTokens = u.Tokens.Total()
	}
	return costMicros, source, cacheSavings, pricedTokens
}

func (r *PricingResolver) lookup(u PricedUsage) modelPrice {
	for _, name := range []string{u.ModelID, u.ServingModelID} {
		key := modelOnDay{provider: u.Provider, name: name, day: u.Day}
		price, known := r.found[key]
		if !known {
			price.rates, price.source, price.ok = r.lookupModel(u.Provider, name, u.Day)
			r.found[key] = price
		}
		if price.ok {
			return price
		}
	}
	return modelPrice{}
}

// lookupModel finds the rates of a reported model name. An override with an alias starts the search again with the
// target of the alias.
func (r *PricingResolver) lookupModel(provider leapmuxv1.AgentProvider, name string, day modelcatalog.Day) (modelcatalog.Rates, leapmuxv1.UsageCostSource, bool) {
	source := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE
	for range maxAliasHopDepth + 1 {
		override, rates, ok := r.lookupHop(provider, name, day)
		switch {
		case override == nil:
			return rates, source, ok
		case override.AliasTarget == "":
			return override.Rates, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, true
		}
		name = override.AliasTarget
		source = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE
	}
	return modelcatalog.Rates{}, source, false
}

func (r *PricingResolver) modelFamily(provider leapmuxv1.AgentProvider, nativeID string) string {
	family, _ := r.registry.Plugin(provider).SplitUsageModel(nativeID)
	return family
}

// lookupHop returns the override of a name, or else the rates of the catalog.
//
// An override of any name of the model applies: with an override of claude-opus-5-6, an agent that reports opus has it
// also.
func (r *PricingResolver) lookupHop(provider leapmuxv1.AgentProvider, name string, day modelcatalog.Day) (*PriceOverride, modelcatalog.Rates, bool) {
	seller := r.registry.ModelCatalogProvider(provider)
	// An exact variant override wins over the family override, even when
	// the catalog gives that variant its own price.
	family := r.modelFamily(provider, name)
	if family != name {
		if override := r.firstOverride(modelcatalog.NormalizeKey(name), modelcatalog.NormalizeKey(family)); override != nil {
			return override, modelcatalog.Rates{}, false
		}
	}
	if override := r.firstOverride(r.catalog.Forms(seller, name)...); override != nil {
		return override, modelcatalog.Rates{}, false
	}
	for _, key := range r.catalog.Match(seller, name) {
		_, id, _ := strings.Cut(key, "/")
		if override := r.firstOverride(key, id); override != nil {
			return override, modelcatalog.Rates{}, false
		}
		if rates, ok := r.catalog.Rates(key, day); ok {
			return nil, rates, true
		}
	}
	return nil, modelcatalog.Rates{}, false
}

func (r *PricingResolver) firstOverride(names ...string) *PriceOverride {
	for _, name := range names {
		if override, ok := r.overrides[name]; ok {
			return &override
		}
	}
	return nil
}

// ValidateAliasCycle validates that setting modelPattern -> aliasTarget does not
// introduce a self-alias, cycle, or hop chain exceeding maxAliasHopDepth.
func ValidateAliasCycle(modelPattern, aliasTarget string, existing map[string]PriceOverride) error {
	src := modelcatalog.NormalizeKey(modelPattern)
	dst := modelcatalog.NormalizeKey(aliasTarget)
	if src == "" {
		return fmt.Errorf("%w: model_pattern must not be empty", ErrInvalidPriceOverride)
	}
	if dst == "" {
		return nil
	}
	if src == dst {
		return fmt.Errorf("%w: %q cannot alias itself", ErrPriceOverrideAliasCycle, modelPattern)
	}
	norm := normalizeOverridesMap(existing)
	if norm == nil {
		norm = make(map[string]PriceOverride, 1)
	}
	norm[src] = PriceOverride{ModelPattern: src, AliasTarget: dst}

	visited := map[string]struct{}{src: {}}
	curr := dst
	for depth := 1; depth <= maxAliasHopDepth; depth++ {
		if _, seen := visited[curr]; seen {
			return fmt.Errorf("%w: alias chain from %q loops back to %q", ErrPriceOverrideAliasCycle, modelPattern, curr)
		}
		visited[curr] = struct{}{}
		ov, ok := norm[curr]
		if !ok || ov.AliasTarget == "" {
			return nil
		}
		curr = ov.AliasTarget
	}
	if _, seen := visited[curr]; seen {
		return fmt.Errorf("%w: alias chain from %q loops back to %q", ErrPriceOverrideAliasCycle, modelPattern, curr)
	}
	return fmt.Errorf("%w: alias chain from %q exceeds maximum hop depth %d", ErrPriceOverrideAliasCycle, modelPattern, maxAliasHopDepth)
}

func normalizeOverridesMap(overrides map[string]PriceOverride) map[string]PriceOverride {
	if len(overrides) == 0 {
		return nil
	}
	out := make(map[string]PriceOverride, len(overrides))
	for k, v := range overrides {
		key := modelcatalog.NormalizeKey(v.ModelPattern)
		if key == "" {
			key = modelcatalog.NormalizeKey(k)
		}
		if key == "" {
			continue
		}
		out[key] = PriceOverride{
			ModelPattern: key,
			AliasTarget:  modelcatalog.NormalizeKey(v.AliasTarget),
			Rates:        v.Rates,
		}
	}
	return out
}

func computeCostMicros(tokens TokenBuckets, rates modelcatalog.Rates) int64 {
	return agent.SaturatingAddInt64(
		mulDivRoundHalfUp(max(0, tokens.UncachedInput), max(0, rates.InputUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.CacheRead), max(0, rates.CacheReadUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.CacheWrite), max(0, rates.CacheWriteUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.NonReasoningOutput), max(0, rates.OutputUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.Reasoning), max(0, rates.ReasoningUSDPerMtokMicros), tokensPerMillion),
	)
}

func computeCacheSavingsMicros(cacheReadTokens int64, rates modelcatalog.Rates) int64 {
	if cacheReadTokens <= 0 {
		return 0
	}
	delta := rates.InputUSDPerMtokMicros - rates.CacheReadUSDPerMtokMicros
	if delta <= 0 {
		return 0
	}
	return mulDivRoundHalfUp(cacheReadTokens, delta, tokensPerMillion)
}

// mulDivRoundHalfUp computes round((a * b) / denom) without intermediate overflow,
// saturating at math.MaxInt64 if the quotient exceeds int64 range.
func mulDivRoundHalfUp(a, b, denom int64) int64 {
	if a <= 0 || b <= 0 || denom <= 0 {
		return 0
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	lo, carry := bits.Add64(lo, uint64(denom/2), 0)
	hi += carry
	d := uint64(denom)
	if hi < d {
		q, _ := bits.Div64(hi, lo, d)
		if q >= math.MaxInt64 {
			return math.MaxInt64
		}
		return int64(q)
	}
	// Fallback to big.Int when hi >= denom (quotient >= 2^64, saturates at MaxInt64).
	var prod big.Int
	prod.Mul(big.NewInt(a), big.NewInt(b))
	prod.Add(&prod, big.NewInt(denom/2))
	prod.Div(&prod, big.NewInt(denom))
	if !prod.IsInt64() {
		return math.MaxInt64
	}
	return prod.Int64()
}
