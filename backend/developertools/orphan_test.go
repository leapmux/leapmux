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
)

func TestLocalReconciliationRequiresPositiveEvidenceAndCurrentFiles(t *testing.T) {
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, "old-worker")
	require.NoError(t, os.Mkdir(dir, 0o700))
	store, err := PolicyStoreIdentity(dir)
	require.NoError(t, err)
	p := Principal{Kind: "worker", AuthorityID: "hub", WorkerID: "old", PolicyOwnerID: "owner", UserID: "owner", PolicyStoreID: store}
	s := journalStore{a, p}
	j := s.newJournal(uuid.NewString(), 1)
	j.PolicyDirectory = dir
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

func TestOrphanPolicyMatchesAnEmptySkillSelection(t *testing.T) {
	policy := skills.WorkerState{AutoSync: true, Targets: []skills.Target{skills.TargetAgents, skills.TargetClaude}}
	assert.True(t, orphanPolicyMatchesFiles(t.Context(), policy))

	policy.Enabled = []string{"leapmux-review"}
	assert.False(t, orphanPolicyMatchesFiles(t.Context(), policy))
}

func TestOrphanReconciliationKeepsStartupPolicyAfterScopedUninstall(t *testing.T) {
	worker, account := boundSkillHost(t)
	require.NoError(t, os.Mkdir(filepath.Join(account.Home, ".claude"), 0o700))
	const removed = "leapmux-review"
	const retained = "leapmux"
	install := selectOneSkill(account, removed, skills.TargetAgents)
	for _, choice := range install.Changes {
		if choice.Key.GetSkillName() == retained {
			choice.Selected = true
		}
	}
	install.Changes = append(install.Changes, &pb.SetupChoice{Key: skillTargetKey("claude"), Selected: true}, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, worker, install)
	uninstall := &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS, Tools: install.Tools,
		Changes: []*pb.SetupChoice{
			{Key: skillTargetKey("claude"), Selected: false},
			{Key: skillKey(retained), Selected: false},
		},
	}
	applySkillSelection(t, worker, uninstall)
	require.NoFileExists(t, filepath.Join(account.Home, ".agents", "skills", removed, "SKILL.md"))
	require.FileExists(t, filepath.Join(account.Home, ".claude", "skills", removed, "SKILL.md"))

	policy, err := skills.LoadWorkerState(worker.config.PolicyDirectory)
	require.NoError(t, err)
	hold := &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: install.Tools,
		Changes: []*pb.SetupChoice{{Key: skillKey("leapmux-handoff"), Selected: true}},
	}
	request, _ := reviewedRequest(t, worker, hold)
	stop := stopSkillCommandAfterAdmission(worker)
	interrupted, err := worker.Apply(t.Context(), request)
	stop()
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, interrupted.GetReceipt().GetState())
	require.NoError(t, worker.RecordRegistrationChange(t.Context(), policy.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))

	config := worker.config
	config.PolicyDirectory = ""
	config.WorkerID = ""
	local := New(config)
	units, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, units, 1)
	require.True(t, units[0].CanReconcile)
	assert.Equal(t, "Keep the current startup refresh policy.", units[0].PolicyEffect)
	_, err = local.ReconcileLocal(t.Context(), units[0].ID, units[0].Revision)
	require.NoError(t, err)
	state, err := readAccountState(account)
	require.NoError(t, err)
	assert.False(t, policyIsSuspended(state, policy.PolicyBinding))
	actual, err := skills.LoadWorkerState(worker.config.PolicyDirectory)
	require.NoError(t, err)
	assert.True(t, actual.AutoSync)
	assert.Equal(t, []string{retained}, actual.Enabled)
	assert.Equal(t, policy.ResolvedRoots, actual.ResolvedRoots)
}
