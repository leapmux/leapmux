package developertools

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsNewFileRecoveryAfterProcessExit(t *testing.T) {
	const homeEnv = "LEAPMUX_TEST_WINDOWS_NEW_FILE_HOME"
	const operationEnv = "LEAPMUX_TEST_WINDOWS_NEW_FILE_OPERATION"
	const phaseEnv = "LEAPMUX_TEST_WINDOWS_NEW_FILE_PHASE"
	if home := os.Getenv(homeEnv); home != "" {
		runInterruptedWindowsNewFile(t, home, os.Getenv(operationEnv), os.Getenv(phaseEnv))
		return
	}
	for _, tc := range []struct {
		name, phase           string
		revoked, edit, stream bool
	}{
		{name: "verify and resume the pre-PREPARED stage", phase: "before prepared"},
		{name: "preserve a stage without a recorded identity", phase: "before identity"},
		{name: "preserve an edited adjacent stage", phase: "before prepared", edit: true},
		{name: "restore inherited access on the published object", phase: "after rename"},
		{name: "revoked authority does not grant access", phase: "after rename", revoked: true},
		{name: "preserve an edited final entry without granting access", phase: "after rename", edit: true},
		{name: "preserve a named stream before granting access", phase: "after rename", stream: true},
		{name: "preserve a named stream after revocation", phase: "after rename", revoked: true, stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			host, account := windowsSameFileHost(home)
			store, err := host.journalStore(t.Context(), account.destinationID())
			require.NoError(t, err)
			journal := store.newJournal(uuid.NewString(), 1)
			op := journal.Receipt.OperationId
			journal.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: op}}
			journal.BundleIdentity = bundleIdentity()
			step := addFileWriterStep(t, journal, home, "install", "install")
			require.NoError(t, os.Remove(step.Path))
			absent, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			step.ParentIdentity, step.BeforeIdentity = absent.ancestor, absent.revision()
			step.BeforeObjectId, step.BeforeDigest = "", ""
			journal.Units = []*pb.SetupJournalUnit{{UnitId: step.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD}}
			var later *pb.SetupJournalStep
			if tc.phase == "after rename" {
				later = addFileWriterStep(t, journal, home, "later", "later")
				journal.Units = append(journal.Units, &pb.SetupJournalUnit{UnitId: later.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD})
			}
			require.NoError(t, store.save(journal, true))

			exe, err := os.Executable()
			require.NoError(t, err)
			child := exec.CommandContext(t.Context(), exe, "-test.run=^TestWindowsNewFileRecoveryAfterProcessExit$")
			child.Env = append(os.Environ(), homeEnv+"="+home, operationEnv+"="+op, phaseEnv+"="+tc.phase)
			out, err := child.CombinedOutput()
			var stopped *exec.ExitError
			require.ErrorAs(t, err, &stopped, "%s", out)
			require.Equal(t, 73, stopped.ExitCode(), "%s", out)

			active, err := store.load(op)
			require.NoError(t, err)
			saved := active.Steps[0]
			if tc.phase != "after rename" {
				assert.Equal(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED, saved.Progress)
				require.NoError(t, host.RecoverInterruptedFiles(t.Context()))
				require.NoFileExists(t, step.Path, "startup cannot publish an adjacent stage")
				t.Log("startup left the final name absent before PREPARED")
				if tc.edit {
					require.NoError(t, os.WriteFile(saved.StagedPath, []byte("intervening stage edit"), 0o600))
				}
				response, err := host.Resume(t.Context(), &pb.ResumeSetupRequest{
					OperationId: op, DestinationId: account.destinationID(), RecoveryScopeId: store.recoveryScope(),
				})
				require.NoError(t, err)
				if tc.phase == "before identity" || tc.edit {
					item := response.Receipt.Items[0]
					assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, item.Outcome, item.Detail)
					assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.NextAction)
					require.NoFileExists(t, step.Path)
					if tc.edit {
						assertFileBytes(t, saved.StagedPath, "intervening stage edit")
					} else {
						assertFileBytes(t, saved.StagedPath, "")
					}
					return
				}
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, response.Receipt.Items[0].Outcome)
				live, err := observeRegular(t.Context(), step.Path, false)
				require.NoError(t, err)
				assert.Equal(t, saved.WindowsStagedObjectId, live.identity.object)
				assert.NoFileExists(t, saved.StagedPath)
				t.Log("explicit Resume published the same verified adjacent stage")
				return
			}

			before, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			require.Equal(t, saved.WindowsStagedObjectId, before.identity.object)
			assert.NoFileExists(t, saved.StagedPath)
			activeMarkers, err := pendingWindowsWrites(account)
			require.NoError(t, err)
			require.Equal(t, []windowsPendingWrite{store.pendingWindowsWrite(journal)}, activeMarkers)
			if tc.edit {
				require.NoError(t, os.WriteFile(step.Path, []byte("intervening final edit"), 0o600))
			}
			if tc.stream {
				require.NoError(t, os.WriteFile(step.Path+":editor", []byte("intervening stream"), 0o600))
			}
			if tc.revoked {
				host.config.WorkerID = "revoked"
			}
			require.NoError(t, host.RecoverInterruptedFiles(t.Context()))
			assert.NoFileExists(t, store.pendingWindowsWrite(journal).path(account))
			assertFileBytes(t, later.Path, "original profile\n")
			recovered, err := store.load(op)
			require.NoError(t, err)
			switch {
			case tc.stream:
				assertFileBytes(t, step.Path, string(step.ReviewedPayload))
				assertFileBytes(t, step.Path+":editor", "intervening stream")
				live, err := observeRegular(t.Context(), step.Path, false)
				require.NoError(t, err)
				assert.Equal(t, before.identity, live.identity)
				assert.Equal(t, before.protection, live.protection)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, recovered.Receipt.Items[0].Outcome)
			case tc.revoked:
				assertFileBytes(t, step.Path, string(step.ReviewedPayload))
				live, err := observeRegular(t.Context(), step.Path, false)
				require.NoError(t, err)
				assert.Equal(t, before.identity, live.identity)
				assert.Equal(t, before.protection, live.protection)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, recovered.Receipt.Items[0].Outcome)
			case tc.edit:
				assertFileBytes(t, step.Path, "intervening final edit")
				live, err := observeRegular(t.Context(), step.Path, false)
				require.NoError(t, err)
				assert.Equal(t, before.identity, live.identity)
				assert.Equal(t, before.protection, live.protection)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, recovered.Receipt.Items[0].Outcome)
			default:
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, recovered.Receipt.Items[0].Outcome)
				live, err := observeRegular(t.Context(), step.Path, false)
				require.NoError(t, err)
				assert.Equal(t, before.identity, live.identity)
				parent, err := parentForStep(saved, active, nil, nil)
				require.NoError(t, err)
				defer parent.parent.close()
				inherited, err := windowsNewFileAccessMatches(saved, parent, live)
				require.NoError(t, err)
				require.True(t, inherited)
				t.Log("startup restored inherited access on the same published object")
			}
		})
	}
}

func runInterruptedWindowsNewFile(t *testing.T, home, op, phase string) {
	t.Helper()
	host, account := windowsSameFileHost(home)
	store, err := host.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	err = withAccountLock(t.Context(), account, func() error {
		lock, held, err := store.operationLock(op)
		require.NoError(t, err)
		require.True(t, held)
		defer releaseOperation(lock)
		journal, err := store.load(op)
		require.NoError(t, err)
		step := journal.Steps[0]
		writer := fileWriter{store: store, journal: journal, persist: func() error {
			if phase == "before prepared" && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED ||
				phase == "before identity" && step.WindowsStagedObjectId != "" {
				os.Exit(73)
			}
			return store.save(journal, false)
		}}
		if phase == "after rename" {
			// The writer rechecks prerequisites on either side of publication.
			// Stop only after the fixture's final directory entry exists.
			writer.checkPrerequisite = func() error {
				_, err := os.Lstat(step.Path)
				if err == nil {
					os.Exit(73)
				}
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
		}
		return writer.write(t.Context(), step)
	})
	t.Fatalf("writer reached no crash boundary: %v", err)
}
