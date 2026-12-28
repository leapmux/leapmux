package agent

import (
	"context"
	"math"
	"os"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// UsageRecord is one deduplicated provider-neutral turn or request usage record
// with five mutually exclusive additive token buckets.
type UsageRecord struct {
	DedupKey                 string
	AgentSessionID           string
	ParentSessionID          string
	SubagentRole             string
	AccountIdentityKey       string
	ModelID                  string
	ServingModelID           string
	WorkingDir               string
	OccurredAt               time.Time
	UncachedInputTokens      int64
	CacheReadTokens          int64
	CacheWriteTokens         int64
	NonReasoningOutputTokens int64
	ReasoningTokens          int64
	CostUSDMicros            int64
	CostSource               leapmuxv1.UsageCostSource
	CreditsAmountMicros      int64
	CreditsUnit              string
	LatencyMS                int64
	TTFTMS                   int64
	// ResolveServingToken allows a history scan to replace a raw serving
	// token stored as the model ID for the same response.
	ResolveServingToken bool
	// IsOverage marks a live turn that ran while the provider reported active
	// overage / extra-usage consumption.
	IsOverage bool
	// UpdateIfHigher allows monotonic replacement of an existing dedup_key row
	// when a multi-block streaming frame or cumulative checkpoint arrives with
	// higher token/cost/credit counts.
	UpdateIfHigher bool
}

// TotalTokens returns the saturating sum of the five mutually exclusive token buckets.
func (r UsageRecord) TotalTokens() int64 {
	return SaturatingAddInt64(
		max(0, r.UncachedInputTokens),
		max(0, r.CacheReadTokens),
		max(0, r.CacheWriteTokens),
		max(0, r.NonReasoningOutputTokens),
		max(0, r.ReasoningTokens),
	)
}

// SaturatingAddInt64 sums non-negative int64 values without overflowing past math.MaxInt64.
func SaturatingAddInt64(vals ...int64) int64 {
	var sum int64
	for _, v := range vals {
		if v <= 0 {
			continue
		}
		if sum > math.MaxInt64-v {
			return math.MaxInt64
		}
		sum += v
	}
	return sum
}

// UsageAccountInfo describes a canonical non-secret account or plan identity
// observed by a provider.
type UsageAccountInfo struct {
	IdentityKey   string
	DisplayLabel  string
	EmailRedacted string
	PlanTier      string
	AuthMode      string
	OrgName       string
}

// UsageQuotaObservation describes one quota window, credit balance, or PAYG
// spend reading observed by a provider.
type UsageQuotaObservation struct {
	BucketKey             string
	PrimitiveKind         leapmuxv1.UsageQuotaPrimitive
	Label                 string
	RateLimitType         string
	Utilization           *float64
	AmountUsedMicros      int64
	AmountLimitMicros     int64
	AmountRemainingMicros *int64
	AmountCurrency        string
	Status                leapmuxv1.UsageQuotaStatus
	ResetsAt              *time.Time
	ResetsOn              string
	IsUsingOverage        bool
	IsUnlimited           bool
	SourceProvenance      leapmuxv1.UsageQuotaProvenance
	WindowDurationSecs    int64
	BankedResets          int32
	ObservedAt            time.Time
	// CompleteSnapshot marks a passive observation batch as carrying the
	// provider's full quota state so QuotaCollector can refresh the provider's
	// 5-minute TTL cache without suppressing missing sibling windows on partial
	// stream events.
	CompleteSnapshot bool
}

// UsageScanCursor tracks incremental resumable scanning state for one source path.
type UsageScanCursor struct {
	SourcePath  string
	ByteOffset  int64
	FileMtimeNS int64
	GuardHash   string
	LastRowID   int64
}

// UsageScanQuery provides neutral filesystem, environment, cursor, and clock
// inputs for Provider.ScanUsageHistory.
type UsageScanQuery struct {
	HomeDir string
	Env     map[string]string
	Cursors map[string]UsageScanCursor
	Clock   quartz.Clock
}

// Getenv resolves key from Env when populated, falling back to os.Getenv.
func (q UsageScanQuery) Getenv(key string) string {
	if q.Env != nil {
		if val, ok := q.Env[key]; ok {
			return val
		}
		return ""
	}
	return os.Getenv(key)
}

// Now returns the current UTC time from Clock or time.Now().
func (q UsageScanQuery) Now() time.Time {
	if q.Clock != nil {
		return q.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// StoredSessionQuery converts q to a StoredSessionQuery so providers can reuse
// their existing store-path helpers.
func (q UsageScanQuery) StoredSessionQuery() StoredSessionQuery {
	sq := StoredSessionQuery{
		HomeDir: q.HomeDir,
	}
	if q.Env != nil {
		sq.Getenv = func(key string) string {
			return q.Env[key]
		}
	}
	return sq
}

// UsageScanResult reports updated incremental scan cursors to persist.
type UsageScanResult struct {
	UpdatedCursors []UsageScanCursor
}

// UsageQuotaPollResult carries the output of an active quota/account poll.
type UsageQuotaPollResult struct {
	Account    *UsageAccountInfo
	Snapshots  []UsageQuotaObservation
	RetryAfter time.Time
	// DisableStatelessFallback prevents QuotaCollector from falling back to
	// Provider.PollUsageQuota after this live refresh returns an error (for
	// example, when the live path already applies its own fallback policy or
	// calls the same HTTP endpoint with agent-scoped overrides).
	DisableStatelessFallback bool
}

// UsageServices records durable token usage, canonical account metadata, and
// passive quota observations from live provider streams.
type UsageServices interface {
	RecordUsage(UsageRecord)
	RecordUsageAccount(UsageAccountInfo)
	RecordUsageQuota(accountIdentityKey string, observations []UsageQuotaObservation)
}

// LiveQuotaRefresher is an optional interface implemented by a running Agent
// that can query live quota and account status over its active RPC connection.
type LiveQuotaRefresher interface {
	RefreshUsageQuota(ctx context.Context) (UsageQuotaPollResult, error)
}
