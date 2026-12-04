package developertools

import (
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdmissionRejectsBothConflictingUnitsAndKeepsIndependentWork(t *testing.T) {
	h, account := newTestHost(t)
	store, err := h.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	j := store.newJournal(uuid.NewString(), 1)
	for _, row := range []struct{ unit, leaf string }{
		{"completion", "shared.nu"}, {"profile", "shared.nu"}, {"independent", "other"},
	} {
		path := filepath.Join(account.Home, row.leaf)
		file, err := observeRegular(t.Context(), path, false)
		require.NoError(t, err)
		j.Units = append(j.Units, &pb.SetupJournalUnit{
			UnitId: row.unit, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD,
		})
		j.Steps = append(j.Steps, &pb.SetupJournalStep{
			UnitId: row.unit, ChangeId: row.unit, Path: path, ParentIdentity: file.ancestor,
		})
		j.Receipt.Items = append(j.Receipt.Items, &pb.SetupResultItem{UnitId: row.unit, ChangeId: row.unit})
	}
	require.NoError(t, withAccountLock(t.Context(), account, func() error {
		if err := reserveUnits(t.Context(), store, j); err != nil {
			return err
		}
		return store.save(j, true)
	}))
	for i := range 2 {
		assert.Equal(t, pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED, j.Units[i].ReservationState)
		assert.Empty(t, j.Units[i].PhysicalReservationKeys)
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, j.Receipt.Items[i].Outcome)
	}
	require.Equal(t, pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD, j.Units[2].ReservationState)
	// A subsequent request rebuilds this index from disk.
	saved, err := allAccountJournals(t.Context(), account)
	require.NoError(t, err)
	require.Len(t, saved, 1)
	idx, err := recoverReservations(saved)
	require.NoError(t, err)
	for _, key := range j.Units[2].PhysicalReservationKeys {
		assert.Equal(t, "independent", idx.held[key].unit)
	}
}
