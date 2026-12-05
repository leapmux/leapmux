package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func savedOrphanUnit(t *testing.T) (*Host, *Host, Account, *pb.SetupJournal) {
	t.Helper()
	h, a := boundSkillHost(t)
	c := h.config
	c.WorkerID, c.PolicyDirectory = "", ""
	local := New(c)
	h.principal.registrationEpoch = uuid.NewString()
	store := journalStore{a, *h.principal}
	j := store.newJournal(uuid.NewString(), 1)
	j.PolicyDirectory = h.config.PolicyDirectory
	j.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: j.Receipt.OperationId}}
	j.Units = []*pb.SetupJournalUnit{{UnitId: "unit", PhysicalReservationKeys: []string{"test resource"}, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD}}
	path := filepath.Join(a.Home, "user-file.txt")
	require.NoError(t, os.WriteFile(path, []byte("keep my local text"), 0o600))
	j.Steps = []*pb.SetupJournalStep{{ChangeId: "reviewed-file", UnitId: "unit", Path: path}}
	require.NoError(t, withAccountLock(t.Context(), a, func() error { return store.save(j, true) }))
	return h, local, a, j
}

func TestOrphanReviewCanReconcileADeletedWorkerWithoutItsPolicyDirectory(t *testing.T) {
	h, local, _, journal := savedOrphanUnit(t)
	require.NoError(t, h.RecordRegistrationChange(t.Context(), journal.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))
	require.NoError(t, os.Remove(journal.PolicyDirectory))
	units, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	unit := units[0]
	require.True(t, unit.CanReconcile, unit.Reason)

	require.NoError(t, os.Mkdir(journal.PolicyDirectory, 0o700))
	path := filepath.Join(journal.PolicyDirectory, "replacement-record")
	require.NoError(t, os.WriteFile(path, []byte("replacement store"), 0o600))
	_, err = local.ReconcileLocal(t.Context(), unit.ID, unit.Revision)
	require.ErrorIs(t, err, ErrReviewChanged)
	kept, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "replacement store", string(kept))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Remove(journal.PolicyDirectory))
	_, err = local.ReconcileLocal(t.Context(), unit.ID, unit.Revision)
	require.NoError(t, err)
	units, err = local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	assert.Empty(t, units)
	data, err := os.ReadFile(journal.Steps[0].Path)
	require.NoError(t, err)
	assert.Equal(t, "keep my local text", string(data))
}

func TestReturningWorkerOwnerInvalidatesLocalOrphanEvidence(t *testing.T) {
	h, local, a, journal := savedOrphanUnit(t)
	replacement := proto.CloneOf(journal.PolicyBinding)
	replacement.OwnerId = "second-owner"
	require.NoError(t, h.ObserveWorkerRegistration(t.Context(), replacement, false))
	units, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	review := units[0]
	require.True(t, review.CanReconcile)
	store := journalStore{a, *h.principal}
	old, err := store.load(journal.Receipt.OperationId)
	require.NoError(t, err)
	require.NotNil(t, old.Units[0].OrphanEvidence)

	require.NoError(t, h.ObserveWorkerRegistration(t.Context(), journal.PolicyBinding, false))
	// An earlier copy of the journal must not restore the cleared evidence.
	require.NoError(t, withAccountLock(t.Context(), a, func() error { return store.save(old, false) }))
	units, err = local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	assert.False(t, units[0].CanReconcile)
	_, err = local.ReconcileLocal(t.Context(), review.ID, review.Revision)
	assert.ErrorIs(t, err, ErrReviewChanged)
}

func TestHistoricalWorkerDeletionDoesNotWaitForAnAccountLock(t *testing.T) {
	h, local, a, journal := savedOrphanUnit(t)
	binding := proto.CloneOf(journal.PolicyBinding)
	binding.OwnerId = ""
	require.NoError(t, withAccountLock(t.Context(), a, func() error {
		return h.PersistWorkerDeletion(t.Context(), binding, "")
	}))
	units, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	assert.True(t, units[0].CanReconcile)
}

func TestLocalConfirmationRecoversTheSuspensionAndTransferTogether(t *testing.T) {
	worker, local, account, journal := savedOrphanUnit(t)
	intent := selectOneSkill(account, recoverySkill, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, worker, intent)
	edited := filepath.Join(account.Home, ".agents", "skills", recoverySkill, "SKILL.md")
	require.NoError(t, os.WriteFile(edited, []byte("keep this edit"), 0o600))
	require.NoError(t, worker.RecordRegistrationChange(t.Context(), journal.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))
	units, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	review := units[0]
	require.True(t, review.CanReconcile)
	require.Contains(t, review.PolicyEffect, "Suspend startup refresh")
	const stop = "interrupt after saving the suspension"
	local.afterLocalPolicySuspended = func() { panic(stop) }
	require.PanicsWithValue(t, stop, func() { _, _ = local.ReconcileLocal(t.Context(), review.ID, review.Revision) })

	restarted := New(local.config)
	receipt, err := restarted.ReconcileLocal(t.Context(), review.ID, review.Revision)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, receipt.GetState())
	again, err := restarted.ReconcileLocal(t.Context(), review.ID, review.Revision)
	require.NoError(t, err)
	assert.Equal(t, receipt.GetOperationId(), again.GetOperationId())
	units, err = restarted.ListLocalUnits(t.Context())
	require.NoError(t, err)
	assert.Empty(t, units)
	state, err := readAccountState(account)
	require.NoError(t, err)
	assert.True(t, policyIsSuspended(state, journal.PolicyBinding))
	kept, err := os.ReadFile(edited)
	require.NoError(t, err)
	assert.Equal(t, "keep this edit", string(kept))
}

func TestResumeOfAForcedWorkerSkillCommandStillRequiresFileRead(t *testing.T) {
	h, account := boundSkillHost(t)
	h.principal.CanReadFiles = true
	applySkillSelection(t, h, selectOneSkill(account, recoverySkill, skills.TargetAgents))
	path := filepath.Join(account.Home, ".agents", "skills", recoverySkill, "SKILL.md")
	edited := []byte("local edit before review")
	require.NoError(t, os.WriteFile(path, edited, 0o600))
	stop := stopSkillCommandAfterAdmission(h)
	_, _, err := h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{recoverySkill}, SyncNow: true, Force: true}, false)
	stop()
	require.Error(t, err)
	interrupted := findInterruptedSkillCommand(t, h, account)
	request := &pb.ResumeSetupRequest{DestinationId: account.destinationID(), OperationId: interrupted.OperationId, RecoveryScopeId: interrupted.RecoveryScopeId}
	p := *h.principal
	p.CanReadFiles = false
	_, err = h.ForPrincipal(p).Resume(t.Context(), request)
	require.ErrorIs(t, err, ErrFileReadRequired)
	kept, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, edited, kept)
	_, err = h.Resume(t.Context(), request)
	require.NoError(t, err)
	bundled, ok := skills.Lookup(recoverySkill)
	require.True(t, ok)
	installed, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, bundled.Content(), string(installed))
}

func TestLocalReconciliationRefusesAnExistingUnrelatedOperation(t *testing.T) {
	h, local, account, journal := savedOrphanUnit(t)
	require.NoError(t, h.RecordRegistrationChange(t.Context(), journal.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))
	units, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	unit := units[0]
	operation := uuid.NewSHA1(uuid.NameSpaceOID, []byte(digestParts("local-reconciliation", unit.ID))).String()
	_, principal, err := local.destination(t.Context())
	require.NoError(t, err)
	store := journalStore{account, principal}
	other := store.newJournal(operation, 1)
	other.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: operation}}
	require.NoError(t, withAccountLock(t.Context(), account, func() error { return store.save(other, true) }))

	require.NotPanics(t, func() {
		_, err = local.ReconcileLocal(t.Context(), unit.ID, unit.Revision)
		assert.ErrorIs(t, err, ErrOperationConflict)
	})
	kept, err := store.load(operation)
	require.NoError(t, err)
	assert.True(t, proto.Equal(other, kept))
	held, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, unit.Revision, held[0].Revision)
}
