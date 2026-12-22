package cmd

import (
	"fmt"
	"math"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func usageProviderLabel(p leapmuxv1.AgentProvider) string {
	if name := agentProviderName(p); name != "" {
		return name
	}
	return "Unknown"
}

func usageAccountDisplay(acct *leapmuxv1.UsageAccount, fallbackIdentity string) string {
	if acct != nil {
		if label := strings.TrimSpace(acct.GetDisplayLabel()); label != "" {
			return label
		}
		if email := strings.TrimSpace(acct.GetEmailRedacted()); email != "" {
			return email
		}
		if org := strings.TrimSpace(acct.GetOrgName()); org != "" {
			return org
		}
	}
	return fallbackIdentity
}

func usageQuotaStatusLabel(s leapmuxv1.UsageQuotaStatus) string {
	switch s {
	case leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED:
		return "allowed"
	case leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING:
		return "warning"
	case leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED:
		return "exceeded"
	default:
		return "unknown"
	}
}

func usageQuotaPrimitiveLabel(p leapmuxv1.UsageQuotaPrimitive) string {
	switch p {
	case leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW:
		return "rolling_window"
	case leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE:
		return "credit_balance"
	case leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND:
		return "payg_spend"
	default:
		return "unknown"
	}
}

func usageQuotaProvenanceLabel(p leapmuxv1.UsageQuotaProvenance) string {
	switch p {
	case leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM:
		return "passive_stream"
	case leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC:
		return "active_rpc"
	case leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP:
		return "active_http"
	case leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE:
		return "disk_cache"
	case leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_REACTIVE_ERROR:
		return "reactive_error"
	default:
		return ""
	}
}

func usageCostSourceLabel(s leapmuxv1.UsageCostSource) string {
	switch s {
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED:
		return "reported"
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE:
		return "server_est"
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE:
		return "catalog_est"
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE:
		return "override"
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY:
		return "credits"
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED:
		return "unpriced"
	default:
		return "-"
	}
}

func usageSourceOriginLabel(s leapmuxv1.UsageSourceOrigin) string {
	switch s {
	case leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE:
		return "leapmux"
	case leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN:
		return "external"
	default:
		return "-"
	}
}

func isEstimatedUsageCostSource(source leapmuxv1.UsageCostSource) bool {
	switch source {
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE:
		return true
	default:
		return false
	}
}

func formatZeroUsageCost(hasCredits, hasPlanQuota bool) string {
	if hasCredits {
		return "Credits"
	}
	if hasPlanQuota {
		return "Plan quota"
	}
	return "-"
}

func formatAggregateCost(a usageCostAgg) string {
	if a.pricedTokens == 0 && a.costMicros == 0 {
		return formatZeroUsageCost(a.hasCredits, a.totalTokens > 0 || a.hasUnpriced)
	}
	s := formatUSDMicros(a.costMicros)
	if a.hasEstimate {
		s = "~" + s
	}
	if (a.totalTokens > 0 && a.pricedTokens > 0 && a.pricedTokens < a.totalTokens) || a.hasUnpriced {
		s += "+"
	}
	return s
}

func formatSessionCost(costMicros int64, source leapmuxv1.UsageCostSource, totalTokens, creditsMicros int64) string {
	if isEstimatedUsageCostSource(source) {
		return "~" + formatUSDMicros(costMicros)
	}
	switch source {
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY:
		if costMicros == 0 {
			return formatZeroUsageCost(true, false)
		}
		return formatUSDMicros(costMicros)
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNSPECIFIED:
		if costMicros == 0 {
			return formatZeroUsageCost(creditsMicros > 0, totalTokens > 0)
		}
		return formatUSDMicros(costMicros)
	default:
		return formatUSDMicros(costMicros)
	}
}

func formatUSDMicros(micros int64) string {
	if micros == 0 {
		return "$0.00"
	}
	sign := ""
	if micros < 0 {
		sign = "-"
	}
	abs := math.Abs(float64(micros)) / 1e6
	if abs < 0.01 {
		return fmt.Sprintf("%s$%.4f", sign, abs)
	}
	return fmt.Sprintf("%s$%s", sign, formatGroupedDecimal(fmt.Sprintf("%.2f", abs)))
}

// formatGroupedDecimal inserts 3-digit comma separators into the integer part
// of a non-negative decimal string (e.g. "91388.27" -> "91,388.27").
func formatGroupedDecimal(raw string) string {
	intPart, fracPart, hasDot := strings.Cut(raw, ".")
	n := len(intPart)
	if n <= 3 {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw) + (n-1)/3)
	lead := n % 3
	if lead > 0 {
		b.WriteString(intPart[:lead])
	}
	for i := lead; i < n; i += 3 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(intPart[i : i+3])
	}
	if hasDot {
		b.WriteByte('.')
		b.WriteString(fracPart)
	}
	return b.String()
}

func formatCreditsMicros(micros int64, unit string) string {
	if micros == 0 {
		return ""
	}
	v := float64(micros) / 1e6
	if u := strings.TrimSpace(unit); u != "" {
		return fmt.Sprintf("%.2f %s", v, u)
	}
	return fmt.Sprintf("%.2f", v)
}

func parseRFC3339Loose(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func roundTo1(v float64) float64 {
	return math.Round(v*10) / 10
}

func roundTo4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
