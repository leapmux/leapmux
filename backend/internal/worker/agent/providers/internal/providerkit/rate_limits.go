package providerkit

import (
	"math"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// The used shares of a quota window at which its status changes. A provider
// whose service states a status of its own keeps that status instead.
const (
	// RateLimitWarningUtilization is the share at which a window reads as a
	// warning: 80 percent.
	RateLimitWarningUtilization = 0.8
	// RateLimitExceededUtilization is the share at which a window reads as
	// exceeded: all of it. A share above it is overage, which stays exceeded.
	RateLimitExceededUtilization = 1.0
)

// RateLimitStatusForUtilization is the status of a quota window whose used
// share is utilization: 1 is the whole window. A value that is not a number
// reads as allowed, because it states no use.
func RateLimitStatusForUtilization(utilization float64) string {
	switch {
	case math.IsNaN(utilization):
		return contracts.RateLimitStatusAllowed
	case utilization >= RateLimitExceededUtilization:
		return contracts.RateLimitStatusExceeded
	case utilization >= RateLimitWarningUtilization:
		return contracts.RateLimitStatusAllowedWarning
	default:
		return contracts.RateLimitStatusAllowed
	}
}

// UsageQuotaStatusForUtilization maps a utilization share (1.0 = 100%) to its
// protobuf UsageQuotaStatus using the shared RateLimitWarningUtilization and
// RateLimitExceededUtilization thresholds.
func UsageQuotaStatusForUtilization(utilization float64) leapmuxv1.UsageQuotaStatus {
	switch RateLimitStatusForUtilization(utilization) {
	case contracts.RateLimitStatusExceeded:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	case contracts.RateLimitStatusAllowedWarning:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	default:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	}
}

// ReplaceRateLimits publishes a complete snapshot. An empty map clears all
// windows. Each provider decides whether a reading warrants publication.
func ReplaceRateLimits(sink agent.SessionServices, windows map[string]any) {
	sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyRateLimits: map[string]any{
		contracts.RateLimitUpdateFieldMode:   contracts.RateLimitUpdateModeReplace,
		contracts.RateLimitUpdateFieldValues: windows,
	}})
}
