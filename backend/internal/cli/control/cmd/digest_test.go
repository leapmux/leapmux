package cmd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestDigestSince_AcceptsDurationAndTimestamp(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)
	for _, fixture := range []struct {
		input string
		want  time.Time
	}{
		{"24h", now.Add(-24 * time.Hour)},
		{"1000h", now.Add(-30 * 24 * time.Hour)},
		{"2026-12-29T05:00:00Z", now.Add(-24 * time.Hour)},
	} {
		since, err := digestSince(fixture.input, now)
		require.NoError(t, err)
		require.Equal(t, fixture.want, since)
	}
	for _, invalid := range []string{"-1h", "0s", "today", "2027-01-01T00:00:00Z"} {
		_, err := digestSince(invalid, now)
		require.Error(t, err)
	}
}

func TestDigestMerge_AccumulatesWorkerTotals(t *testing.T) {
	t.Parallel()
	result := digestResult{}
	result.merge(&v1.GetWorkerDigestResponse{
		TotalTurnsFinished: 9, TotalErrors: 1, TotalInputTokens: 170, TotalCostUsdMicros: 450,
		Agents: []*v1.DigestAgentEntry{{AgentId: "first"}},
	})
	result.merge(&v1.GetWorkerDigestResponse{
		TotalTurnsFinished: 7, TotalErrors: 2, TotalInputTokens: 83, TotalCostUsdMicros: 211,
		TotalAutomationRuns: 2, FailedAutomationRuns: 1,
		Agents: []*v1.DigestAgentEntry{{AgentId: "second"}},
	})
	require.Len(t, result.Agents, 2)
	require.EqualValues(t, 16, result.TotalTurnsFinished)
	require.EqualValues(t, 3, result.TotalErrors)
	require.EqualValues(t, 253, result.TotalInputTokens)
	require.EqualValues(t, 661, result.TotalCostUSDMicros)
	require.EqualValues(t, 2, result.TotalAutomationRuns)
	require.EqualValues(t, 1, result.FailedAutomationRuns)
}
