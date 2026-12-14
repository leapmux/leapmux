package inputqueue

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/require"
)

func TestApprovedPlanClearCanReplaceTheTurnThatAwaitsItsApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		// The zero value is UNSPECIFIED, which no answer row may hold, so it
		// doubles as "this case writes no approval row at all".
		approval      leapmuxv1.ControlDeliveryState
		clear, paused bool
		wantDispatch  bool
	}{
		{"recorded approval", leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED, true, false, true},
		{"unrecorded approval", leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_DELIVERED, true, false, false},
		{"pending approval", leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_PENDING, true, false, false},
		{"no approval", leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_UNSPECIFIED, true, false, false},
		{"manual pause", leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED, true, true, false},
		{"ordinary plan execution", leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, store := newStoreFixture(t)
			_, err := store.Enqueue(t.Context(), NewItem{
				ID: "plan", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
				Text: "Execute the approved plan.", PrepareContext: tc.clear,
			})
			require.NoError(t, err)
			_, _, err = store.setTurnState(t.Context(), "agent-1", agent.TurnState{Active: true}, false)
			require.NoError(t, err)
			if tc.approval != leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_UNSPECIFIED {
				err = dbtest.StoreControlResponse(t.Context(), database, db.ControlResponseAnswer{
					AgentID: "agent-1", RequestID: "approval", ClaimToken: "claim", State: tc.approval,
					InputID: "plan", PlanApprovalSettings: []byte(`{"clearContext":true}`),
				})
				require.NoError(t, err)
			}
			if tc.paused {
				_, err = store.SetPaused(t.Context(), "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
				require.NoError(t, err)
			}
			prepared, _, err := store.PrepareDispatch(t.Context(), "agent-1", false)
			require.NoError(t, err)
			if tc.wantDispatch {
				require.NotNil(t, prepared, "the old turn cannot finish until this approval clears its context")
			} else {
				require.Nil(t, prepared)
			}
		})
	}
}
