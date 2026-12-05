package developertools

import (
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/require"
)

func TestDisappearingChangeRejectsItsReviewedUnit(t *testing.T) {
	change := func(id, unit string) *pb.SetupChange {
		return &pb.SetupChange{Id: id, UnitId: unit, Actionable: true, Precondition: "unchanged"}
	}
	payload, policy, independent := change("payload", "skills"), change("policy", "skills"), change("command", "commands")
	approvals, err := approvedChanges([]*pb.SetupChange{payload, policy, independent})
	require.NoError(t, err)
	plan := &destinationPlan{}
	for _, c := range []*pb.SetupChange{policy, independent} {
		plan.changes = append(plan.changes, &plannedChange{review: c, step: &pb.SetupJournalStep{ChangeId: c.Id, UnitId: c.UnitId}})
	}
	j := &pb.SetupJournal{Receipt: &pb.SetupReceipt{}}
	admitReviewed(j, &pb.ApplySetupRequest{Approved: approvals}, plan, nil, nil)
	states := map[string]pb.SetupReservationState{}
	for _, unit := range j.Units {
		states[unit.UnitId] = unit.ReservationState
	}
	require.Equal(t, pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED, states["skills"])
	require.Equal(t, pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD, states["commands"])
	for _, item := range j.Receipt.Items {
		if item.ChangeId == "payload" || item.ChangeId == "policy" {
			require.Equal(t, "skills", item.UnitId)
			require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, item.Outcome)
		}
	}
}
