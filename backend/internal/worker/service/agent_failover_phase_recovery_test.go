package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

func TestFailoverRecoversFromDurablePhases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		label         string
		stopBefore    string
		phase         int64
		savedTransfer bool
	}{
		{label: "claimed", stopBefore: "NEW.state = 2", phase: failoverPending},
		{label: "started", stopBefore: "NEW.state = 3", phase: failoverStarted},
		{label: "Hub committed", stopBefore: "NEW.state = 4 AND NEW.response_payload IS NOT NULL", phase: failoverReplaced},
		{label: "queue transferred", stopBefore: "NEW.state = 5", phase: failoverReplaced, savedTransfer: true},
	}
	for _, scenario := range cases {
		t.Run(scenario.label, func(t *testing.T) {
			t.Parallel()
			hub := newRecoveryPublicationHub(t)
			directory := t.TempDir()
			path := filepath.Join(directory, "worker.db")
			database := openRecoveryDatabase(t, path)
			cfg := useFailoverHub(hub.config(database, directory), hub)
			_, err := database.ExecContext(t.Context(), "CREATE TRIGGER stop_failover_phase BEFORE UPDATE ON agent_failovers WHEN "+
				scenario.stopBefore+" BEGIN SELECT RAISE(ABORT, 'fixture interrupted failover'); END")
			require.NoError(t, err)

			first, dispatcher := newRecoveryService(t, cfg)
			seedFailoverSource(t, hub, first, directory, nil)
			seedFailoverComputer(t, first, "phase-tab", failoverFixtureSource, failoverFixtureSource)
			first.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				first.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
				return nil, nil
			}
			_, err = first.InputQueue.SetPaused(t.Context(), failoverFixtureSource, true)
			require.NoError(t, err)
			_, err = first.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{
				ID: "retained", AgentID: failoverFixtureSource,
				Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Review the patch.",
			})
			require.NoError(t, err)

			request := &v1.FailoverAgentRequest{
				AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
				RequestId: "restart-at-phase",
			}
			writer := newTestWriter()
			dispatchRecoveryRequest(t.Context(), first, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, writer)
			require.Len(t, writer.rejections(), 1)
			require.EqualValues(t, codes.Unavailable, writer.rejections()[0].code, "rejection: %s", writer.rejections()[0].message)
			key := db.GetAgentFailoverByRequestIDParams{
				OwnerUserID: hub.owner.String(), WorkerID: hub.workerID, HubAuthorityID: cfg.HubAuthorityID,
				RequestID: request.GetRequestId(),
			}
			before, err := first.Queries.GetAgentFailoverByRequestID(t.Context(), key)
			require.NoError(t, err)
			require.Equal(t, scenario.phase, before.State)
			assert.Equal(t, scenario.savedTransfer, len(before.ResponsePayload) != 0)
			expectedBinding := failoverFixtureSource
			if scenario.savedTransfer {
				expectedBinding = before.NewAgentID
			}
			assertFailoverComputer(t, first, "phase-tab", expectedBinding, expectedBinding)
			assert.Len(t, hub.tabs(t), 1)
			if scenario.phase == failoverReplaced {
				assert.Contains(t, hub.tabs(t), before.NewAgentID)
			} else {
				assert.Contains(t, hub.tabs(t), failoverFixtureSource)
			}
			first.Shutdown()
			_, err = database.ExecContext(t.Context(), "DROP TRIGGER stop_failover_phase")
			require.NoError(t, err)
			require.NoError(t, database.Close())

			reopened := openRecoveryDatabase(t, path)
			resumed, _ := newRecoveryService(t, useFailoverHub(hub.config(reopened, directory), hub))
			starts := failCreationProcessStarts(resumed)
			resumed.RestoreState()
			require.NoError(t, resumed.ResolvePendingTabCreations(creationOutcomeContext(t)))
			final, err := resumed.Queries.GetAgentFailoverByRequestID(t.Context(), key)
			require.NoError(t, err)
			wantAgent, wantClosed, wantPhase := before.NewAgentID, failoverFixtureSource, failoverCompleted
			if scenario.phase == failoverPending {
				wantAgent, wantClosed, wantPhase = failoverFixtureSource, before.NewAgentID, failoverRolledBack
			}
			assert.Equal(t, wantPhase, final.State)
			assertFailoverComputer(t, resumed, "phase-tab", wantAgent, wantAgent)
			assert.Len(t, hub.tabs(t), 1)
			assert.Contains(t, hub.tabs(t), wantAgent)
			closed, err := resumed.Queries.GetAgentByID(t.Context(), wantClosed)
			require.NoError(t, err)
			assert.True(t, closed.ClosedAt.Valid)
			queue, err := resumed.InputQueue.Snapshot(t.Context(), wantAgent)
			require.NoError(t, err)
			assert.True(t, queue.Paused)
			require.Len(t, queue.Items, 1)
			assert.Equal(t, "retained", queue.Items[0].ID)
			assert.Zero(t, starts.Load())
		})
	}
}
