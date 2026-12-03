package developertools

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOnlyAcceptedTransfersFenceAnInterruptedUnit(t *testing.T) {
	t.Parallel()
	const old = "04c4edc0-6c7e-4aaa-8420-d338c09db142"
	const next = "17eff570-00e9-4659-879c-471311fb1c16"
	held := leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_HELD
	makeJournal := func(operation string, units ...*leapmuxv1.SetupJournalUnit) *leapmuxv1.SetupJournal {
		return &leapmuxv1.SetupJournal{AuthorityId: "hub/worker", PrincipalId: "user", Receipt: &leapmuxv1.SetupReceipt{OperationId: operation}, Units: units}
	}
	pred := func(unit string) *leapmuxv1.SetupPredecessor {
		return &leapmuxv1.SetupPredecessor{OperationId: old, UnitId: unit, JournalRevision: "reviewed"}
	}
	original := makeJournal(old,
		&leapmuxv1.SetupJournalUnit{UnitId: "docs", PhysicalReservationKeys: []string{"root/docs"}, ReservationState: held},
		&leapmuxv1.SetupJournalUnit{UnitId: "review", PhysicalReservationKeys: []string{"root/review"}, ReservationState: held})
	successor := makeJournal(next,
		&leapmuxv1.SetupJournalUnit{UnitId: "docs", PhysicalReservationKeys: []string{"root/docs"}, ReservationState: held, AcceptedPredecessor: pred("docs")},
		&leapmuxv1.SetupJournalUnit{UnitId: "review", ReservationState: leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED})
	successor.Input = &leapmuxv1.SetupJournal_Request{Request: &leapmuxv1.ApplySetupRequest{Intent: &leapmuxv1.SetupIntent{Predecessors: []*leapmuxv1.SetupPredecessor{pred("docs"), pred("review")}}}}
	recover := func() *reservations {
		t.Helper()
		idx, err := recoverReservations([]*leapmuxv1.SetupJournal{successor, original})
		require.NoError(t, err)
		return idx
	}
	idx := recover()
	assert.Equal(t, next, idx.held["root/docs"].operation)
	assert.Equal(t, old, idx.held["root/review"].operation)
	successor.Units[0].ReservationState = leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED
	idx = recover()
	assert.NotContains(t, idx.held, "root/docs")
	assert.Equal(t, old, idx.held["root/review"].operation)
	assert.Len(t, idx.successors, 1)
	successor.Units[1].AcceptedPredecessor = pred("review")
	_, err := recoverReservations([]*leapmuxv1.SetupJournal{successor, original})
	require.Error(t, err)
}
