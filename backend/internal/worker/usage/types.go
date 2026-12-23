package usage

import (
	"context"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	// DefaultRetentionDays is the default number of days Worker SQLite retains
	// usage events and hourly rollups (0 = unlimited).
	DefaultRetentionDays = 92
	// QuotaCacheTTL is the minimum per-Worker coalesced cache interval for
	// on-demand quota refreshes when force is false.
	QuotaCacheTTL = 5 * time.Minute
	// QuotaForceCooldown is the minimum per-Worker interval enforced between
	// active quota refreshes even when force is true.
	QuotaForceCooldown = 60 * time.Second
	// QuotaRetryAfterMax caps any explicit provider Retry-After delay so a
	// malformed or multi-day header cannot disable refreshes indefinitely.
	QuotaRetryAfterMax = time.Hour
	// QuotaBackoffInitial is the starting delay for exponential backoff when a
	// provider reports a rate-limit error without an explicit Retry-After delay.
	QuotaBackoffInitial = 5 * time.Minute
	// QuotaBackoffMax caps exponential rate-limit backoff (5m -> 10m -> 20m -> 40m -> 60m).
	QuotaBackoffMax = time.Hour
	// LiveBurnWindow is the rolling window used by LiveTracker to compute
	// tokens_per_min and decay idle burning tabs.
	LiveBurnWindow = 5 * time.Minute
)

// QuotaRefreshState persists per-provider quota cache and rate-limit backoff
// timestamps across Worker restarts.
type QuotaRefreshState struct {
	Provider            leapmuxv1.AgentProvider
	LastFetchedAt       time.Time
	RetryAfter          time.Time
	ConsecutiveFailures int
	LastError           string
}

// RecordEventInput wraps a provider-neutral UsageRecord with Worker attribution.
type RecordEventInput struct {
	Provider      leapmuxv1.AgentProvider
	SourceOrigin  leapmuxv1.UsageSourceOrigin
	AgentID       string
	WorkspaceHint string
	Record        agent.UsageRecord
}

// LiveAgentMeta carries lightweight metadata for an active agent tab tracked by
// LiveTracker.
type LiveAgentMeta struct {
	AgentID            string
	Title              string
	Provider           leapmuxv1.AgentProvider
	AccountIdentityKey string
	ModelID            string
	WorkingDir         string
	WorkspaceHint      string
}

// ContextUsageReading carries live prompt context fill measurements for an
// active agent tab. ContextPercent is the share of the tokens at which the
// provider compacts the context by itself, or of the context window when the
// provider states no such threshold. It is nil when neither is known, so
// consumers avoid rendering a false 0%.
type ContextUsageReading struct {
	ContextPercent *float64
	ContextTokens  int64
	ContextWindow  int64
}

// RetryLister returns all scheduled usage-limit retries across the Worker.
type RetryLister func(ctx context.Context) ([]*leapmuxv1.UsageScheduledRetry, error)

// LiveRefresherLookup resolves active running agents implementing
// agent.LiveQuotaRefresher for the given provider in deterministic order.
type LiveRefresherLookup func(provider leapmuxv1.AgentProvider) []agent.LiveQuotaRefresher

// WorkspaceHintResolver maps a working directory path to a human-readable
// workspace/repository hint (for example, git toplevel basename).
type WorkspaceHintResolver func(workingDir string) string

// PrivateStatePublisher publishes a Usage WorkerStateUpdate to connected
// WatchWorkerPrivateEvents streams.
type PrivateStatePublisher func(update *leapmuxv1.WorkerStateUpdate)

// AllProviders returns every assigned AgentProvider ordinal (excluding
// UNSPECIFIED) in ascending numerical order.
func AllProviders() []leapmuxv1.AgentProvider {
	providers := make([]leapmuxv1.AgentProvider, 0, len(leapmuxv1.AgentProvider_name))
	for num := range leapmuxv1.AgentProvider_name {
		if num == 0 {
			continue
		}
		providers = append(providers, leapmuxv1.AgentProvider(num))
	}
	slices.Sort(providers)
	return providers
}

// IsValidAgentProvider reports whether provider is a known non-zero AgentProvider.
func IsValidAgentProvider(provider leapmuxv1.AgentProvider) bool {
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return false
	}
	_, ok := leapmuxv1.AgentProvider_name[int32(provider)]
	return ok
}

// IsAuthoritativeCostSource reports whether source represents a persisted cost
// or credit-only marker that query-time pricing must not overwrite.
func IsAuthoritativeCostSource(source leapmuxv1.UsageCostSource) bool {
	switch source {
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY:
		return true
	default:
		return false
	}
}
