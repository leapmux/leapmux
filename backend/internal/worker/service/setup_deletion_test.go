package service

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func publishSetupFixture(t *testing.T, svc *Service, clock func() time.Time) *developertools.Host {
	t.Helper()
	host := developertools.New(developertools.Config{
		WorkerID: svc.WorkerID, Account: svc.SetupAccount, PolicyDirectory: svc.DataDir, Now: clock,
	})
	current, _, err := svc.SetupAssociation().Publish(t.Context(), host, svc.SetupAuthority, svc.RegisteredBy().String())
	require.NoError(t, err)
	bound, err := svc.SetupAssociation().Bind(current, "worker", current.OwnerID, "", true)
	require.NoError(t, err)
	return bound
}

func setupSkillRepairFixture(t *testing.T, svc *Service, host *developertools.Host, name string) (*pb.ApplySetupRequest, string) {
	t.Helper()
	path := filepath.Join(svc.HomeDir, ".agents", "skills", name, "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("local edit"), 0o600))
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	i := slices.IndexFunc(inventory.GetResources(), func(resource *pb.SetupResource) bool { return resource.GetPath() == path })
	require.NotEqual(t, -1, i)
	resource := inventory.Resources[i]
	intent := &pb.SetupIntent{
		DestinationId: inventory.GetDestinationId(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Repairs: []*pb.SetupRepair{{ResourceId: resource.GetId(), Revision: resource.GetRevision(), Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}},
	}
	preview, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	req := &pb.ApplySetupRequest{Intent: intent, OperationId: uuid.NewString(), ReviewDigest: preview.GetReviewDigest(), RecoveryScopeId: preview.GetRecoveryScopeId()}
	for _, change := range preview.GetChanges() {
		if change.GetActionable() {
			req.Approved = append(req.Approved, &pb.SetupApproval{ChangeId: change.GetId(), Precondition: change.GetPrecondition(), UnitId: change.GetUnitId()})
		}
	}
	require.NotEmpty(t, req.Approved)
	return req, path
}

func TestWorkerSetupDeletionCoversAnAdmittedReservationThatSavesLate(t *testing.T) {
	for _, deadlineExpires := range []bool{false, true} {
		name := "admission drains"
		if deadlineExpires {
			name = "deadline expires"
		}
		t.Run(name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			configureSkillFixture(t, svc)
			local := developertools.New(developertools.Config{Account: svc.SetupAccount})

			var olderPath string
			if deadlineExpires {
				svc.DisconnectSetup()
				older := publishSetupFixture(t, svc, func() time.Time {
					require.NoError(t, os.WriteFile(olderPath, []byte("earlier changed file"), 0o600))
					return time.Now()
				})
				olderReq, resolvedOlderPath := setupSkillRepairFixture(t, svc, older, "leapmux")
				olderPath = resolvedOlderPath
				earlier, err := older.Apply(t.Context(), olderReq)
				require.NoError(t, err)
				require.NotEmpty(t, earlier.GetReceipt().GetItems())
				before, err := local.ListLocalUnits(t.Context())
				require.NoError(t, err)
				require.True(t, slices.ContainsFunc(before, func(unit developertools.LocalUnitReview) bool {
					return !unit.CanReconcile && slices.Contains(unit.Paths, olderPath)
				}), "without a persisted proof only the live registration may recover this unit")
			}

			svc.DisconnectSetup()
			var admitted, finishSave chan struct{}
			bound := publishSetupFixture(t, svc, func() time.Time {
				// Apply reads the clock after admission and before saving the journal.
				close(admitted)
				<-finishSave
				return time.Now()
			})
			req, latePath := setupSkillRepairFixture(t, svc, bound, "leapmux-review")

			synctest.Test(t, func(t *testing.T) {
				admitted, finishSave = make(chan struct{}), make(chan struct{})
				clock := testutil.NewQuartzMock(t)
				budget := time.Second
				previousDeadline := svc.ShutdownDeadline
				svc.ShutdownDeadline = drain.NewDeadline(clock, budget)
				defer func() { svc.ShutdownDeadline = previousDeadline }()
				releaseSave := sync.OnceFunc(func() { close(finishSave) })
				defer releaseSave()
				applied, retired := make(chan error, 1), make(chan struct{})
				go func() { _, err := bound.Apply(t.Context(), req); applied <- err }()
				select {
				case <-admitted:
				case err := <-applied:
					t.Fatalf("Apply returned before the admitted save: %v", err)
				}
				go func() { svc.RetireSetupRegistration(t.Context()); close(retired) }()
				synctest.Wait()
				_, online := svc.SetupAssociation().Current()
				assert.False(t, online)
				select {
				case <-retired:
					t.Error("retirement returned while the admission still held its lease")
				default:
				}
				if deadlineExpires {
					clock.Advance(budget).MustWait(t.Context())
					synctest.Wait()
					select {
					case <-retired:
					default:
						t.Error("retirement exceeded the shared shutdown deadline")
					}
				}
				releaseSave()
				applyErr := <-applied
				<-retired
				require.NoError(t, applyErr)
			})

			recoverable, err := local.ListLocalUnits(t.Context())
			require.NoError(t, err)
			paths := []string{latePath}
			if olderPath != "" {
				paths = append(paths, olderPath)
			}
			for _, path := range paths {
				idx := slices.IndexFunc(recoverable, func(unit developertools.LocalUnitReview) bool {
					return unit.CanReconcile && slices.Contains(unit.Paths, path)
				})
				require.NotEqual(t, -1, idx, "missing verified deletion evidence for %s", path)
				unit := recoverable[idx]
				reconciled, err := local.ReconcileLocal(t.Context(), unit.ID, unit.Revision)
				require.NoError(t, err)
				require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, reconciled.GetState())
				assert.FileExists(t, path)
			}

			restarted, _, _ := setupTestService(t)
			restarted.HomeDir, restarted.DataDir = svc.HomeDir, svc.DataDir
			restarted.WorkerID, restarted.SetupAuthority, restarted.SetupAccount = svc.WorkerID, svc.SetupAuthority, svc.SetupAccount
			var laterPath string
			later := publishSetupFixture(t, restarted, func() time.Time {
				require.NoError(t, os.WriteFile(laterPath, []byte("later changed file"), 0o600))
				return time.Now()
			})
			laterReq, resolvedLaterPath := setupSkillRepairFixture(t, restarted, later, "leapmux-help")
			laterPath = resolvedLaterPath
			_, err = later.Apply(t.Context(), laterReq)
			require.NoError(t, err)
			remaining, err := local.ListLocalUnits(t.Context())
			require.NoError(t, err)
			assert.True(t, slices.ContainsFunc(remaining, func(unit developertools.LocalUnitReview) bool {
				return !unit.CanReconcile && slices.Contains(unit.Paths, laterPath)
			}), "a later reservation must remain live even if its binding matches the deletion")
		})
	}
}
