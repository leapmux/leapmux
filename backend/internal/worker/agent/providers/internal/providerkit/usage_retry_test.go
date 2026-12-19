package providerkit

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestReportedQuotaResetRequiresAnExplicitPositiveDuration(t *testing.T) {
	t.Parallel()
	for _, message := range []string{"Request rate limit resets in 15s.", "Quota resets in 1h 30m.", "Quota resets in 1h, 30m.", "Retry in 5s", "quota exceeded", "quota resets in 0s", "quota resets in -2h", "quota resets in 1h30", "quota resets in 9999999999999999999999h"} {
		sink := &agenttest.Sink{}
		ScheduleReportedQuotaReset(sink, message, time.Unix(200, 0), nil)
		require.Zero(t, sink.AutoScheduleCount(), message)
	}
	sink := &agenttest.Sink{}
	at := time.Unix(200, 0)
	ScheduleReportedQuotaReset(sink, "Usage limit reached. Resets in 2h3m4.5s.", at, []byte(`{"status":429}`))
	require.Equal(t, 1, sink.AutoScheduleCount())
	require.Equal(t, at.Add(2*time.Hour+3*time.Minute+4500*time.Millisecond), sink.LastAutoSchedule().ResetAt)
}
