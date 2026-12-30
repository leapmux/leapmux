package cmd

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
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

func TestDigestOverIPC_MergesOnlineWorkersAndReportsAnOfflineWorker(t *testing.T) {
	since := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	local.setAnswer(rpc.WorkerPrivateServiceGetWorkerDigestProcedure, func([]byte) (proto.Message, error) {
		return &v1.GetWorkerDigestResponse{TotalTurnsFinished: 9, TotalErrors: 1, TotalInputTokens: 170, TotalCostUsdMicros: 450}, nil
	})
	remote.setAnswer(rpc.WorkerPrivateServiceGetWorkerDigestProcedure, func([]byte) (proto.Message, error) {
		return &v1.GetWorkerDigestResponse{
			TotalTurnsFinished: 7, TotalErrors: 2, TotalInputTokens: 83, TotalCostUsdMicros: 211,
			TotalAutomationRuns: 2, FailedAutomationRuns: 1,
		}, nil
	})
	hub := &recordingHub{workers: []*v1.Worker{
		{Id: "worker-C"}, {Id: "worker-B", Online: true}, {Id: "worker-A", Online: true},
	}}
	siblings := startBrowserIPCWithSibling(t, hub, local, remote)

	args := []string{"digest", "--since", since.Format(time.RFC3339)}
	json := runControl(t, args...)
	require.Equal(t, cli.ExitOK, json.Code, "stderr: %s", json.Stderr)
	require.JSONEq(t, fmt.Sprintf(`{"data":{"since":%q,"total_turns_finished":16,"total_errors":3,"total_todos_completed":0,"total_todos":0,"total_automation_runs":2,"failed_automation_runs":1,"total_input_tokens":253,"total_output_tokens":0,"total_cost_usd_micros":661,"agents":[],"automation_runs":[],"offline_workers":["worker-C"]}}`, since.Format(time.RFC3339)), json.Stdout)

	text := runControlText(t, args...)
	require.Equal(t, cli.ExitOK, text.Code, "stderr: %s", text.Stderr)
	require.Equal(t, fmt.Sprintf(`since:                  %s
total_turns_finished:   16
total_errors:           3
total_todos_completed:  0
total_todos:            0
total_automation_runs:  2
failed_automation_runs: 1
total_input_tokens:     253
total_output_tokens:    0
total_cost_usd_micros:  661
agents:                 -
automation_runs:        -
offline_workers:        worker-C
`, since.Format(time.RFC3339)), text.Stdout)
	require.Empty(t, json.Stderr)
	require.Empty(t, text.Stderr)

	for _, worker := range []*fakeBrowserWorker{local, remote} {
		calls := worker.recorded(rpc.WorkerPrivateServiceGetWorkerDigestProcedure)
		require.Len(t, calls, 2)
		for _, call := range calls {
			var request v1.GetWorkerDigestRequest
			require.NoError(t, proto.Unmarshal(call.payload, &request))
			require.Equal(t, since, request.GetSince().AsTime())
		}
	}
	require.Equal(t, []string{"agent-1", "agent-1"}, siblings.relayedSources())
}
