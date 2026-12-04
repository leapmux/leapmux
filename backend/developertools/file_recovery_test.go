package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newFileWriterFixture(t *testing.T) (journalStore, *pb.SetupJournal, *pb.SetupJournalStep) {
	t.Helper()
	h, account := newTestHost(t)
	store, err := h.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	journal := store.newJournal(uuid.NewString(), 1)
	step := addFileWriterStep(t, journal, account.Home, "profile", "profile-unit")
	require.NoError(t, store.save(journal, true))
	return store, journal, step
}

func addFileWriterStep(t *testing.T, journal *pb.SetupJournal, dir, leaf, unit string) *pb.SetupJournalStep {
	t.Helper()
	path := filepath.Join(dir, leaf)
	require.NoError(t, os.WriteFile(path, []byte("original profile\n"), 0o600))
	before, err := observeRegular(t.Context(), path, false)
	require.NoError(t, err)
	step := &pb.SetupJournalStep{
		Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE,
		ChangeId:  leaf, UnitId: unit, Path: path, ParentIdentity: before.ancestor,
		BeforeIdentity: before.revision(), BeforeObjectId: before.identity.object, BeforeDigest: before.digest,
		ReviewedPayload: []byte("updated profile\n"), ExpectedDigest: blockDigest("updated profile\n"),
	}
	journal.Steps = append(journal.Steps, step)
	journal.Receipt.Items = append(journal.Receipt.Items, &pb.SetupResultItem{
		ChangeId: step.ChangeId, UnitId: unit, Action: pb.SetupAction_SETUP_ACTION_EDIT_PROFILE,
		Outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED,
	})
	return step
}

func assertFileBytes(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, content, string(data), path)
}

func TestFileWriterRestartsWithVerifiedArtifactsBeforePrepared(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	interrupted := errors.New("simulated stop before saving PREPARED")
	writer := fileWriter{store: store, journal: journal, persist: func() error {
		if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
			return interrupted
		}
		return store.save(journal, false)
	}}
	require.ErrorIs(t, writer.write(t.Context(), step), interrupted)
	assertFileBytes(t, step.Path, "original profile\n")
	assertFileBytes(t, step.BackupPath, "original profile\n")
	saved, err := store.load(journal.Receipt.OperationId)
	require.NoError(t, err)
	resumed := fileWriter{store: store, journal: saved, persist: func() error { return store.save(saved, false) }}
	require.NoError(t, resumed.write(t.Context(), saved.Steps[0]))
	assertFileBytes(t, step.Path, "updated profile\n")
	assertFileBytes(t, saved.Steps[0].BackupPath, "original profile\n")
	if runtime.GOOS == "windows" {
		assert.Empty(t, saved.Steps[0].CapturePath)
	} else {
		assertFileBytes(t, saved.Steps[0].CapturePath, "original profile\n")
	}
}

func TestFileWriterRechecksPersistedCaptureBeforePublishing(t *testing.T) {
	for _, mutation := range []string{"missing", "modified", "replaced"} {
		t.Run(mutation, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			step.RemoveFile = runtime.GOOS == "windows"
			interrupted := errors.New("simulated stop after saving CAPTURED")
			writer := fileWriter{store: store, journal: journal, persist: func() error {
				err := store.save(journal, false)
				if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED {
					return errors.Join(err, interrupted)
				}
				return err
			}}
			require.ErrorIs(t, writer.write(t.Context(), step), interrupted)
			require.NoFileExists(t, step.Path)
			switch mutation {
			case "missing":
				require.NoError(t, os.Remove(step.CapturePath))
			case "modified":
				require.NoError(t, os.WriteFile(step.CapturePath, []byte("late original edit"), 0o600))
			case "replaced":
				require.NoError(t, os.Rename(step.CapturePath, step.CapturePath+".original"))
				require.NoError(t, os.WriteFile(step.CapturePath, []byte("original profile\n"), 0o600))
			}
			saved, err := store.load(journal.Receipt.OperationId)
			require.NoError(t, err)
			resumed := fileWriter{store: store, journal: saved, persist: func() error { return store.save(saved, false) }}
			require.ErrorIs(t, resumed.write(t.Context(), saved.Steps[0]), ErrReviewChanged)
			require.NoFileExists(t, step.Path)
			assertFileBytes(t, saved.Steps[0].BackupPath, "original profile\n")
			if step.RemoveFile {
				assert.NoFileExists(t, saved.Steps[0].StagedPath)
			} else {
				assertFileBytes(t, saved.Steps[0].StagedPath, "updated profile\n")
			}
		})
	}
}

func TestManualEntryRefusesReplacementDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows hardlink variant runs in manual_windows_test.go")
	}
	_, account := newTestHost(t)
	source := filepath.Join(account.Home, "bundle")
	require.NoError(t, os.WriteFile(source, []byte("program"), 0o600))
	before, err := observeRegular(t.Context(), source, false)
	require.NoError(t, err)
	dir := filepath.Join(account.Home, "commands")
	require.NoError(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "lmx")
	missing, err := observeRegular(t.Context(), path, false)
	require.NoError(t, err)
	step := &pb.SetupJournalStep{Path: path, StableSource: source, ParentIdentity: missing.ancestor, SourceRevision: before.commandSourceRevision()}
	item := &pb.SetupResultItem{ExpectedRevision: manualLinkRevision(path, step.ParentIdentity, source, step.SourceRevision)}
	require.NoError(t, os.Symlink(source, path))
	require.NoError(t, confirmManualEntry(t.Context(), step, item))
	require.NoError(t, os.Rename(dir, dir+".reviewed"))
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Symlink(source, path))
	require.ErrorIs(t, confirmManualEntry(t.Context(), step, item), ErrReviewChanged)
}

func TestFileEvidenceProvesPublicationBeforeFinalJournalSave(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	original, err := testutil.StatByHandle(step.Path)
	require.NoError(t, err)
	interrupted := errors.New("simulated stop before saving PUBLISHED")
	writer := fileWriter{store: store, journal: journal, persist: func() error {
		if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED {
			return interrupted
		}
		return store.save(journal, false)
	}}
	require.ErrorIs(t, writer.write(t.Context(), step), interrupted)
	saved, err := store.load(journal.Receipt.OperationId)
	require.NoError(t, err)
	progress := pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED
	if runtime.GOOS == "windows" {
		progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED
	}
	require.Equal(t, progress, saved.Steps[0].Progress)
	var evidence setupFileEvidence
	err = withAccountLock(t.Context(), store.account, func() error {
		evidence, err = store.fileEvidence(t.Context(), saved, saved.Steps[0])
		return err
	})
	require.NoError(t, err)
	require.True(t, evidence.published)
	assertFileBytes(t, evidence.backupPath, "original profile\n")
	assertFileBytes(t, step.Path, "updated profile\n")
	if runtime.GOOS == "windows" {
		assert.Empty(t, step.CapturePath)
		live, err := testutil.StatByHandle(step.Path)
		require.NoError(t, err)
		assert.True(t, os.SameFile(original, live))
	} else {
		assertFileBytes(t, step.CapturePath, "original profile\n")
		captured, err := os.Stat(step.CapturePath)
		require.NoError(t, err)
		assert.True(t, os.SameFile(original, captured))
	}
	published, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	assert.Equal(t, saved.Steps[0].AfterIdentity, published.identity.object)
}

func TestFileWriterKeepsOriginalWhenBackupCannotBeVerified(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	original, err := testutil.StatByHandle(step.Path)
	require.NoError(t, err)
	recovery, err := privateParent(store.recoveryPath(journal, step), true)
	require.NoError(t, err)
	defer recovery.parent.close()
	backup := filepath.Join(filepath.Dir(recovery.path), "backup")
	require.NoError(t, os.WriteFile(backup, []byte("incomplete backup"), 0o600))
	writer := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) }}
	require.ErrorIs(t, writer.write(t.Context(), step), ErrReviewChanged)
	assertFileBytes(t, step.Path, "original profile\n")
	assertFileBytes(t, backup, "incomplete backup")
	got, err := os.Stat(step.Path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(original, got))
	assert.NoFileExists(t, filepath.Join(filepath.Dir(recovery.path), "new"))
	assert.NoFileExists(t, recovery.path)
}

func TestPendingFilePreflightRunsWithoutStagingOrChangingReviewedFiles(t *testing.T) {
	store, journal, first := newFileWriterFixture(t)
	second := addFileWriterStep(t, journal, store.account.Home, "second-profile", first.UnitId)
	require.NoError(t, store.save(journal, false))
	require.NoError(t, os.WriteFile(second.Path, []byte("edit after review"), 0o600))
	require.NoError(t, withAccountLock(t.Context(), store.account, func() error {
		require.NoError(t, store.checkPendingFile(t.Context(), journal, first))
		require.ErrorIs(t, store.checkPendingFile(t.Context(), journal, second), ErrReviewChanged)
		return nil
	}))
	assertFileBytes(t, first.Path, "original profile\n")
	assertFileBytes(t, second.Path, "edit after review")
	assert.NoDirExists(t, filepath.Join(store.account.stateRoot(), "backups"))
}

func TestInterruptedReceiptShowsChangedCaptureBeforeResume(t *testing.T) {
	t.Run("capture edited", func(t *testing.T) {
		store, journal, step := interruptAfterCapture(t)
		require.NoError(t, os.WriteFile(step.CapturePath, []byte("late original edit"), 0o600))
		item := readInterruptedFileItem(t, store, journal)
		assert.Contains(t, item.Detail, step.CapturePath)
		assert.NotEmpty(t, item.BackupResourceId)
		assertFileBytes(t, item.BackupPath, "original profile\n")
		assertFileBytes(t, step.CapturePath, "late original edit")
	})

	t.Run("backup removed", func(t *testing.T) {
		store, journal, step := interruptAfterCapture(t)
		require.NoError(t, os.Remove(step.BackupPath))
		item := readInterruptedFileItem(t, store, journal)
		assert.Contains(t, item.Detail, step.CapturePath)
		assert.Empty(t, item.BackupResourceId)
		assert.Empty(t, item.BackupPath)
		assertFileBytes(t, step.CapturePath, "original profile\n")
	})

	t.Run("backup and capture removed", func(t *testing.T) {
		store, journal, step := interruptAfterCapture(t)
		require.NoError(t, os.Remove(step.BackupPath))
		require.NoError(t, os.Remove(step.CapturePath))
		item := readInterruptedFileItem(t, store, journal)
		assert.NotContains(t, item.Detail, step.CapturePath)
		assert.Empty(t, item.BackupResourceId)
		assert.Empty(t, item.BackupPath)
		assert.NoFileExists(t, step.CapturePath)
		assert.NoFileExists(t, step.BackupPath)
	})

	t.Run("replacement capture has the original bytes", func(t *testing.T) {
		store, journal, step := interruptAfterCapture(t)
		moved := step.CapturePath + ".original"
		require.NoError(t, os.Rename(step.CapturePath, moved))
		require.NoError(t, os.WriteFile(step.CapturePath, []byte("original profile\n"), 0o600))

		item := readInterruptedFileItem(t, store, journal)
		assert.NotContains(t, item.Detail, step.CapturePath)
		assert.NotEmpty(t, item.BackupResourceId)
		assert.Equal(t, step.BackupPath, item.BackupPath)
		assertFileBytes(t, item.BackupPath, "original profile\n")
		assertFileBytes(t, moved, "original profile\n")
	})
}

func interruptAfterCapture(t *testing.T) (journalStore, *pb.SetupJournal, *pb.SetupJournalStep) {
	t.Helper()
	store, journal, step := newFileWriterFixture(t)
	step.RemoveFile = runtime.GOOS == "windows"
	journal.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: journal.Receipt.OperationId}}
	journal.BundleIdentity = bundleIdentity()
	journal.Units = []*pb.SetupJournalUnit{{UnitId: step.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD}}
	stop := errors.New("simulated stop after saving CAPTURED")
	err := withAccountLock(t.Context(), store.account, func() error {
		lock, held, err := store.operationLock(journal.Receipt.OperationId)
		require.NoError(t, err)
		require.True(t, held)
		defer releaseOperation(lock)
		require.NoError(t, store.save(journal, false))
		writer := fileWriter{store: store, journal: journal, persist: func() error {
			err := store.save(journal, false)
			if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED {
				return errors.Join(err, stop)
			}
			return err
		}}
		return writer.write(t.Context(), step)
	})
	require.ErrorIs(t, err, stop)
	return store, journal, step
}

func readInterruptedFileItem(t *testing.T, store journalStore, journal *pb.SetupJournal) *pb.SetupResultItem {
	t.Helper()
	restarted := New(Config{Account: func(context.Context) (Account, error) { return store.account, nil }})
	result, err := restarted.Result(t.Context(), &pb.GetSetupResultRequest{
		DestinationId: store.account.destinationID(), OperationId: journal.Receipt.OperationId,
	})
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, result.Receipt.State)
	require.Len(t, result.Receipt.Items, 1)
	item := result.Receipt.Items[0]
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, item.Outcome)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.NextAction)
	assert.NoFileExists(t, journal.Steps[0].Path)
	return item
}
