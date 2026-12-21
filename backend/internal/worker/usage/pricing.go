package usage

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"regexp"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

//go:embed generated/pricing_catalog.json
var embeddedPricingCatalogJSON []byte

//go:embed pricing_catalog_baseline.json
var embeddedBaselinePricingCatalogJSON []byte

const (
	tokensPerMillion = 1_000_000
	maxAliasHopDepth = 4
)

var (
	// ErrInvalidPriceOverride indicates an invalid model pricing override payload.
	ErrInvalidPriceOverride = errors.New("invalid usage price override")
	// ErrPriceOverrideAliasCycle indicates an alias override that forms a cycle.
	ErrPriceOverrideAliasCycle = errors.New("usage price override alias forms a cycle")

	datedSuffixPattern = regexp.MustCompile(`(?i)(?:[-@](?:20\d{6}|20\d{2}-\d{2}-\d{2})|[-:]latest)$`)
	bracketTagPattern  = regexp.MustCompile(`\[[^\]]+\]$`)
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

// ModelRates holds per-1M-token prices in integer micro-USD (1 USD = 1_000_000 micros).
type ModelRates struct {
	InputUSDPerMtokMicros      int64 `json:"inputUsdPerMtokMicros"`
	CacheReadUSDPerMtokMicros  int64 `json:"cacheReadUsdPerMtokMicros"`
	CacheWriteUSDPerMtokMicros int64 `json:"cacheWriteUsdPerMtokMicros"`
	OutputUSDPerMtokMicros     int64 `json:"outputUsdPerMtokMicros"`
	ReasoningUSDPerMtokMicros  int64 `json:"reasoningUsdPerMtokMicros"`
}

// PriceOverride represents one user-configured model override or alias mapping.
type PriceOverride struct {
	ModelPattern string
	AliasTarget  string
	Rates        ModelRates
}

// PricingCatalog mirrors pricing_catalog_baseline.json and generated/pricing_catalog.json.
type PricingCatalog struct {
	Version   string                `json:"version"`
	Source    string                `json:"source"`
	UpdatedAt string                `json:"updatedAt"`
	Models    map[string]ModelRates `json:"models"`
	Aliases   map[string]string     `json:"aliases"`
}

// PricingResolver resolves offline model pricing and cache-savings estimates
// without network access.
type PricingResolver struct {
	version string
	models  map[string]ModelRates
	aliases map[string]string
}

// NewDefaultPricingResolver constructs a PricingResolver from the embedded catalog.
func NewDefaultPricingResolver() (*PricingResolver, error) {
	return NewPricingResolverFromJSON(embeddedPricingCatalogJSON)
}

// NewPricingResolverFromJSON parses raw catalog JSON into a PricingResolver.
func NewPricingResolverFromJSON(raw []byte) (*PricingResolver, error) {
	var cat PricingCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("parse pricing catalog: %w", err)
	}
	models := make(map[string]ModelRates, len(cat.Models))
	for k, v := range cat.Models {
		key := normalizeModelKey(k)
		if key != "" {
			models[key] = v
		}
	}
	aliases := make(map[string]string, len(cat.Aliases))
	for k, v := range cat.Aliases {
		key := normalizeModelKey(k)
		target := normalizeModelKey(v)
		if key != "" && target != "" {
			aliases[key] = target
		}
	}
	return &PricingResolver{
		version: cat.Version,
		models:  models,
		aliases: aliases,
	}, nil
}

// Version returns the embedded pricing catalog version string.
func (r *PricingResolver) Version() string {
	if r == nil {
		return ""
	}
	return r.version
}

// Resolve computes the estimated USD cost (in micro-USD), cost source, and
// estimated cache savings (in micro-USD) for tokens under modelID (falling back
// to servingModelID). Returns (0, USAGE_COST_SOURCE_UNPRICED, 0) when unpriced.
func (r *PricingResolver) Resolve(
	modelID, servingModelID string,
	tokens TokenBuckets,
	overrides map[string]PriceOverride,
) (int64, leapmuxv1.UsageCostSource, int64) {
	return r.resolveWithNormalized(modelID, servingModelID, tokens, normalizeOverridesMap(overrides))
}

func (r *PricingResolver) resolveWithNormalized(
	modelID, servingModelID string,
	tokens TokenBuckets,
	normalizedOverrides map[string]PriceOverride,
) (int64, leapmuxv1.UsageCostSource, int64) {
	if r == nil {
		return 0, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, 0
	}
	rates, source, ok := r.lookupModel(modelID, normalizedOverrides)
	if !ok && servingModelID != "" && normalizeModelKey(servingModelID) != normalizeModelKey(modelID) {
		rates, source, ok = r.lookupModel(servingModelID, normalizedOverrides)
	}
	if !ok {
		return 0, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, 0
	}
	cost := computeCostMicros(tokens, rates)
	savings := computeCacheSavingsMicros(tokens.CacheRead, rates)
	return cost, source, savings
}

// EstimateCacheSavings estimates micro-USD saved by prompt cache reads for
// modelID, clamped at >= 0. Returns 0 when modelID is unpriced.
func (r *PricingResolver) EstimateCacheSavings(
	modelID string,
	cacheReadTokens int64,
	overrides map[string]PriceOverride,
) int64 {
	return r.estimateCacheSavingsWithNormalized(modelID, cacheReadTokens, normalizeOverridesMap(overrides))
}

func (r *PricingResolver) estimateCacheSavingsWithNormalized(
	modelID string,
	cacheReadTokens int64,
	normalizedOverrides map[string]PriceOverride,
) int64 {
	if r == nil || cacheReadTokens <= 0 {
		return 0
	}
	rates, _, ok := r.lookupModel(modelID, normalizedOverrides)
	if !ok {
		return 0
	}
	return computeCacheSavingsMicros(cacheReadTokens, rates)
}

// ValidateAliasCycle validates that setting modelPattern -> aliasTarget does not
// introduce a self-alias, cycle, or hop chain exceeding maxAliasHopDepth.
func ValidateAliasCycle(modelPattern, aliasTarget string, existing map[string]PriceOverride) error {
	src := normalizeModelKey(modelPattern)
	dst := normalizeModelKey(aliasTarget)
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

func (r *PricingResolver) lookupModel(
	rawModel string,
	overrides map[string]PriceOverride,
) (ModelRates, leapmuxv1.UsageCostSource, bool) {
	norm := normalizeModelKey(rawModel)
	if norm == "" {
		return ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, false
	}
	return r.resolveCandidate(norm, overrides)
}

func (r *PricingResolver) resolveCandidate(
	startKey string,
	overrides map[string]PriceOverride,
) (ModelRates, leapmuxv1.UsageCostSource, bool) {
	curr := startKey
	usedOverride := false
	visited := make(map[string]struct{}, maxAliasHopDepth+1)

	for hop := 0; hop <= maxAliasHopDepth; hop++ {
		if curr == "" {
			return ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, false
		}
		if _, seen := visited[curr]; seen {
			return ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, false
		}
		visited[curr] = struct{}{}

		candidates := candidateModelKeys(curr)
		if next, rates, src, matched, follow := r.matchHopCandidates(candidates, overrides, usedOverride); matched {
			return rates, src, true
		} else if follow {
			if src == leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE {
				usedOverride = true
			}
			curr = next
			continue
		}
		return ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, false
	}

	return ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, false
}

func (r *PricingResolver) matchHopCandidates(
	candidates []string,
	overrides map[string]PriceOverride,
	usedOverride bool,
) (nextTarget string, rates ModelRates, source leapmuxv1.UsageCostSource, matched bool, follow bool) {
	for _, key := range candidates {
		if ov, ok := overrides[key]; ok {
			if ov.AliasTarget != "" {
				return ov.AliasTarget, ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, false, true
			}
			return "", ov.Rates, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, true, false
		}
	}
	for _, key := range candidates {
		if m, ok := r.models[key]; ok {
			src := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE
			if usedOverride {
				src = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE
			}
			return "", m, src, true, false
		}
	}
	for _, key := range candidates {
		if target, ok := r.aliases[key]; ok {
			return target, ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNSPECIFIED, false, true
		}
	}
	return "", ModelRates{}, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, false, false
}

func normalizeOverridesMap(overrides map[string]PriceOverride) map[string]PriceOverride {
	if len(overrides) == 0 {
		return nil
	}
	out := make(map[string]PriceOverride, len(overrides))
	for k, v := range overrides {
		key := normalizeModelKey(v.ModelPattern)
		if key == "" {
			key = normalizeModelKey(k)
		}
		if key == "" {
			continue
		}
		out[key] = PriceOverride{
			ModelPattern: key,
			AliasTarget:  normalizeModelKey(v.AliasTarget),
			Rates:        v.Rates,
		}
	}
	return out
}

func normalizeModelKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func candidateModelKeys(raw string) []string {
	norm := normalizeModelKey(raw)
	if norm == "" {
		return nil
	}
	var out []string
	add := func(s string) {
		s = normalizeModelKey(s)
		if s == "" {
			return
		}
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		out = append(out, s)
	}
	addWithSuffixStrips := func(s string) {
		add(s)
		for range 3 {
			next := s
			if strings.HasSuffix(next, "]") {
				next = bracketTagPattern.ReplaceAllString(next, "")
			}
			if next == s && strings.ContainsAny(next, "-@:") {
				next = datedSuffixPattern.ReplaceAllString(next, "")
			}
			if next == s {
				break
			}
			add(next)
			s = next
		}
	}

	addWithSuffixStrips(norm)

	// Strip provider prefix (everything before the last '/'), composing with ':' prefix strip.
	if idx := strings.LastIndex(norm, "/"); idx >= 0 && idx+1 < len(norm) {
		noSlash := norm[idx+1:]
		addWithSuffixStrips(noSlash)
		if cidx := strings.LastIndex(noSlash, ":"); cidx >= 0 && cidx+1 < len(noSlash) {
			addWithSuffixStrips(noSlash[cidx+1:])
		}
	}
	// Strip colon-delimited provider/tier prefix if present (e.g. "anthropic:claude-sonnet-4-6").
	if idx := strings.Index(norm, ":"); idx >= 0 && idx+1 < len(norm) {
		noColon := norm[idx+1:]
		addWithSuffixStrips(noColon)
		if sidx := strings.LastIndex(noColon, "/"); sidx >= 0 && sidx+1 < len(noColon) {
			addWithSuffixStrips(noColon[sidx+1:])
		}
	}
	return out
}

func computeCostMicros(tokens TokenBuckets, rates ModelRates) int64 {
	return agent.SaturatingAddInt64(
		mulDivRoundHalfUp(max(0, tokens.UncachedInput), max(0, rates.InputUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.CacheRead), max(0, rates.CacheReadUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.CacheWrite), max(0, rates.CacheWriteUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.NonReasoningOutput), max(0, rates.OutputUSDPerMtokMicros), tokensPerMillion),
		mulDivRoundHalfUp(max(0, tokens.Reasoning), max(0, rates.ReasoningUSDPerMtokMicros), tokensPerMillion),
	)
}

func computeCacheSavingsMicros(cacheReadTokens int64, rates ModelRates) int64 {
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
