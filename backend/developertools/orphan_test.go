package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalReconciliationRequiresPositiveEvidenceAndCurrentFiles(t *testing.T) {
	h, a := newTestHost(t)
	p := Principal{Kind: "worker", AuthorityID: "hub", WorkerID: "old", PolicyOwnerID: "owner", UserID: "owner", PolicyStoreID: "store"}
	s := journalStore{a, p}
	j := s.newJournal(uuid.NewString(), 1)
	file := filepath.Join(a.Home, "skill")
	require.NoError(t, os.WriteFile(file, []byte("local edit"), 0o600))
	j.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: j.Receipt.OperationId}}
	j.Units = []*pb.SetupJournalUnit{{UnitId: "unit", PhysicalReservationKeys: []string{"root/skill"}, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD}}
	j.Steps = []*pb.SetupJournalStep{{ChangeId: "file", UnitId: "unit", Path: file}}
	require.NoError(t, withAccountLock(t.Context(), a, func() error { return s.save(j, true) }))
	views, err := h.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.False(t, views[0].CanReconcile)
	assert.NotEqual(t, j.Receipt.OperationId, views[0].ID)
	_, err = h.ReconcileLocal(t.Context(), views[0].ID, views[0].Revision)
	assert.ErrorIs(t, err, ErrReviewChanged)
	require.Error(t, h.RecordRegistrationChange(t.Context(), j.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_UNSPECIFIED))
	require.NoError(t, h.RecordRegistrationChange(t.Context(), j.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))
	views, err = h.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.True(t, views[0].CanReconcile)
	require.NoError(t, os.WriteFile(file, []byte("new local edit"), 0o600))
	_, err = h.ReconcileLocal(t.Context(), views[0].ID, views[0].Revision)
	assert.ErrorIs(t, err, ErrReviewChanged)
	views, err = h.ListLocalUnits(t.Context())
	require.NoError(t, err)
	r, err := h.ReconcileLocal(t.Context(), views[0].ID, views[0].Revision)
	require.NoError(t, err)
	assert.NotEqual(t, j.Receipt.OperationId, r.OperationId)
	views, err = New(h.config).ListLocalUnits(t.Context())
	require.NoError(t, err)
	assert.Empty(t, views)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "new local edit", string(data))
	all, err := allAccountJournals(t.Context(), a)
	require.NoError(t, err)
	index, err := recoverReservations(all)
	require.NoError(t, err)
	assert.Empty(t, index.held)
	assert.Len(t, index.successors, 1)
}
