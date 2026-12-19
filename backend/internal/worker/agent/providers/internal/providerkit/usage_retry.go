package providerkit

import (
	"regexp"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// Some transports retain the service's reset duration only in the error
// message. Callers must first verify a final quota refusal on the root turn.
// A request throttle or a duration in ordinary model output is insufficient.
var resetDuration = regexp.MustCompile(`(?i)\b(?:quota|usage limit|rate limit)\b[^\n]*?\bresets? in ((?:[0-9]+(?:\.[0-9]+)?(?:h|m|s))+)(?:[.,]?(?:\s|$))`)

func ScheduleReportedQuotaReset(sink agent.AutoRetryWriter, message string, at time.Time, source []byte) {
	parts := resetDuration.FindStringSubmatch(message)
	if parts == nil {
		return
	}
	wait, err := time.ParseDuration(parts[1])
	if err != nil || wait <= 0 {
		return
	}
	sink.ScheduleUsageLimitRetry(at.Add(wait), source)
}
