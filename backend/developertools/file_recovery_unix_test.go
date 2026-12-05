//go:build darwin || linux

package developertools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestFileWriterRechecksSystemCommandSourceBeforePublishAndOnResume(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	require.NoError(t, os.Remove(step.Path))
	absent, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.BeforeIdentity, step.BeforeObjectId, step.BeforeDigest = absent.revision(), "", ""
	sourceDir := filepath.Join(store.account.Home, "bundle")
	require.NoError(t, os.Mkdir(sourceDir, 0o700))
	step.StableSource = filepath.Join(sourceDir, "leapmux")
	require.NoError(t, os.WriteFile(step.StableSource, []byte("reviewed CLI"), 0o600))
	source, err := observeRegular(t.Context(), step.StableSource, false)
	require.NoError(t, err)
	step.SourceRevision = source.commandSourceRevision()
	step.ManagedAfter = &pb.SetupManagedFile{}
	journal.Receipt.Items[0].Key = &pb.SetupKey{Option: &pb.SetupKey_CliDirectory{CliDirectory: pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM}}
	before, err := os.Stat(sourceDir)
	require.NoError(t, err)
	// The test account owns its fixtures. Model privileged ownership and
	// check the real source ancestor's access permissions on each read.
	trusted := func(path string) bool {
		if path == step.StableSource {
			path = sourceDir
		}
		info, err := os.Stat(path)
		return err == nil && info.Mode().Perm()&0o022 == 0
	}
	writer := fileWriter{
		store: store, journal: journal, persist: func() error { return store.save(journal, false) }, systemPathTrusted: trusted,
		beforePublication: func(string) { require.NoError(t, os.Chmod(sourceDir, 0o770)) },
	}
	require.ErrorIs(t, writer.write(t.Context(), step), ErrReviewChanged)
	assert.NoFileExists(t, step.Path)
	after, err := os.Stat(sourceDir)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	saved, err := store.load(journal.Receipt.OperationId)
	require.NoError(t, err)
	require.Equal(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED, saved.Steps[0].Progress)
	restarted := fileWriter{store: store, journal: saved, persist: func() error { return store.save(saved, false) }, systemPathTrusted: trusted}
	require.ErrorIs(t, restarted.write(t.Context(), saved.Steps[0]), ErrReviewChanged)
	assert.NoFileExists(t, step.Path)
}

func TestFileWriterCapturePreservesSubstitutedObjects(t *testing.T) {
	for _, kind := range []string{"directory", "symlink", "fifo", "regular", "competing occupant"} {
		t.Run(kind, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			var substituted os.FileInfo
			savedOriginal := filepath.Join(store.account.Home, "edited-away")
			linkTarget := filepath.Join(store.account.Home, "untouched")
			require.NoError(t, os.WriteFile(linkTarget, []byte("target bytes"), 0o600))
			writer := fileWriter{
				store: store, journal: journal, persist: func() error { return store.save(journal, false) },
				afterPrepared: func(path string) {
					require.NoError(t, os.Rename(path, savedOriginal))
					switch kind {
					case "directory":
						require.NoError(t, os.Mkdir(path, 0o700))
					case "symlink":
						require.NoError(t, os.Symlink(linkTarget, path))
					case "fifo":
						require.NoError(t, unix.Mkfifo(path, 0o600))
					default:
						require.NoError(t, os.WriteFile(path, []byte("unreviewed bytes"), 0o600))
					}
					var err error
					substituted, err = os.Lstat(path)
					require.NoError(t, err)
				},
				afterCapture: func(path string) {
					if kind == "competing occupant" {
						require.NoError(t, os.WriteFile(path, []byte("competing save"), 0o600))
					}
				},
			}
			require.Error(t, writer.write(t.Context(), step))
			assertFileBytes(t, savedOriginal, "original profile\n")
			assertFileBytes(t, step.BackupPath, "original profile\n")
			assertFileBytes(t, step.StagedPath, "updated profile\n")
			kept := step.Path
			if kind == "competing occupant" {
				assertFileBytes(t, step.Path, "competing save")
				kept = step.CapturePath
			}
			got, err := os.Lstat(kept)
			require.NoError(t, err)
			assert.True(t, os.SameFile(substituted, got))
			switch kind {
			case "directory":
				require.True(t, got.IsDir())
				placeholder, err := observeRegular(t.Context(), step.CapturePath, false)
				require.NoError(t, err)
				assert.Equal(t, step.CapturePlaceholderIdentity, placeholder.identity.object)
			case "symlink":
				actual, err := os.Readlink(step.Path)
				require.NoError(t, err)
				assert.Equal(t, linkTarget, actual)
				assertFileBytes(t, linkTarget, "target bytes")
			case "fifo":
				require.NotZero(t, got.Mode()&os.ModeNamedPipe)
			default:
				assertFileBytes(t, kept, "unreviewed bytes")
			}
		})
	}
}

func TestExecuteJournalStopsMovedDirectoryUnitAndContinuesIndependentUnit(t *testing.T) {
	store, journal, _ := newFileWriterFixture(t)
	journal.Steps, journal.Receipt.Items = nil, nil
	dir := filepath.Join(store.account.Home, "reviewed")
	moved := filepath.Join(store.account.Home, "moved")
	require.NoError(t, os.Mkdir(dir, 0o700))
	first := addFileWriterStep(t, journal, dir, "first", "same-unit")
	second := addFileWriterStep(t, journal, dir, "second", "same-unit")
	independent := addFileWriterStep(t, journal, store.account.Home, "independent", "independent-unit")
	journal.Units = []*pb.SetupJournalUnit{
		{UnitId: first.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD},
		{UnitId: independent.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD},
	}
	require.NoError(t, store.save(journal, false))
	host := New(Config{})
	host.beforePublication = func(path string) {
		if path != first.Path {
			return
		}
		require.NoError(t, os.Rename(dir, moved))
		require.NoError(t, os.Mkdir(dir, 0o700))
		require.NoError(t, os.WriteFile(second.Path, []byte("competing directory\n"), 0o600))
	}
	require.NoError(t, host.executeJournal(t.Context(), store, journal))
	assertFileBytes(t, filepath.Join(moved, "first"), "updated profile\n")
	assertFileBytes(t, filepath.Join(moved, "second"), "original profile\n")
	assertFileBytes(t, second.Path, "competing directory\n")
	assertFileBytes(t, first.BackupPath, "original profile\n")
	assertFileBytes(t, first.CapturePath, "original profile\n")
	assertFileBytes(t, independent.Path, "updated profile\n")
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, journal.Receipt.Items[0].Outcome)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, journal.Receipt.Items[1].Outcome)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, journal.Receipt.Items[2].Outcome)
}

func TestProfilePreviewProvidesManualEditWhenRecoveryIsUnavailable(t *testing.T) {
	host, account := fileTestHost(t)
	profile := filepath.Join(account.Home, ".zshrc")
	const original = "compinit\n"
	require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
	recovery := filepath.Join(account.stateRoot(), "backups")
	private, err := privateParent(recovery, true)
	require.NoError(t, err)
	private.parent.close()
	elsewhere := filepath.Join(account.Home, "unreviewed-backup-location")
	require.NoError(t, os.Mkdir(elsewhere, 0o700))
	require.NoError(t, os.Symlink(elsewhere, recovery))
	req, preview := reviewedRequest(t, host, &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools:          []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION},
		SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_MUTED,
	})
	found := false
	for _, change := range preview.Changes {
		if len(change.Paths) == 1 && change.Paths[0] == profile {
			found = true
			assert.False(t, change.Actionable)
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.Outcome)
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, change.NextAction)
			assert.Contains(t, change.Summary, "Apply the shown change manually")
			assert.Contains(t, change.Diff, "fpath=("+quoteSh(filepath.Join(account.Home, ".zsh", "completions"))+" $fpath)")
		}
	}
	require.True(t, found)
	result, err := host.Apply(t.Context(), req)
	require.NoError(t, err)
	assertFileBytes(t, profile, original)
	for _, item := range result.Receipt.Items {
		if item.Action == pb.SetupAction_SETUP_ACTION_SUGGESTIONS {
			require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome)
			return
		}
	}
	t.Fatal("the independent suggestions action did not complete")
}

func TestProfilePreviewProvidesManualEditWhenParentIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can replace entries in a read-only directory")
	}
	host, account := fileTestHost(t)
	dir := filepath.Join(account.Home, "zsh")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".zsh", "completions"), 0o700))
	profile := filepath.Join(dir, ".zshrc")
	const original = "# private fixture line\ncompinit\n"
	require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
	host.config.Getenv = func(name string) string {
		if name == "ZDOTDIR" {
			return dir
		}
		return ""
	}
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(dir, 0o700)) })
	intent := completionIntent(account)
	intent.SetSuggestions = pb.SetupSuggestion_SETUP_SUGGESTION_MUTED
	request, preview := reviewedRequest(t, host, intent)
	i := slices.IndexFunc(preview.Changes, func(c *pb.SetupChange) bool {
		return c.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE && slices.Contains(c.Paths, profile)
	})
	require.NotEqual(t, -1, i)
	change := preview.Changes[i]
	require.False(t, change.Actionable)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.Outcome)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, change.NextAction)
	assert.Contains(t, change.Diff, "fpath=("+quoteSh(filepath.Join(dir, ".zsh", "completions"))+" $fpath)")
	assert.NotContains(t, change.Diff, "private fixture line")
	result, err := host.Apply(t.Context(), request)
	require.NoError(t, err)
	assertFileBytes(t, profile, original)
	require.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.ResourceId == change.ResourceId && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN && item.BackupPath == ""
	}))
	require.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.Action == pb.SetupAction_SETUP_ACTION_SUGGESTIONS && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED
	}))
}

func TestProfilePreviewOffersOnlyInformationalEditsWithoutDurableIdentity(t *testing.T) {
	for _, kind := range []string{"regular", "redirected file", "redirected parent"} {
		t.Run(kind, func(t *testing.T) {
			host, account := fileTestHost(t)
			dir := filepath.Join(account.Home, "zsh")
			realDir := filepath.Join(account.Home, "ordinary")
			require.NoError(t, os.Mkdir(realDir, 0o700))
			profile := filepath.Join(dir, ".zshrc")
			if kind == "redirected parent" {
				require.NoError(t, os.Symlink(realDir, dir))
			} else {
				require.NoError(t, os.Mkdir(dir, 0o700))
			}
			const original = "# private fixture line\ncompinit\n"
			if kind == "redirected file" {
				other := filepath.Join(realDir, ".zshrc")
				require.NoError(t, os.WriteFile(other, []byte(original), 0o600))
				require.NoError(t, os.Symlink(other, profile))
			} else {
				require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
			}
			p := resolveShellProfile(account, host.config.Getenv, "/bin/zsh", "/bin/zsh")
			p.useConfirmedProfile(&pb.SetupInteractiveProfile{AbsolutePath: profile})
			r := &fileResource{
				row:      &pb.SetupResource{Path: profile, Revision: "unavailable startup fixture", State: pb.SetupState_SETUP_STATE_NEEDS_REVIEW, Reason: "the volume does not provide a durable object identity"},
				profiles: []*shellProfile{&p},
			}
			id, err := keyID(profileKey(p.installation.ProfileId))
			require.NoError(t, err)
			store, err := host.journalStore(t.Context(), account.destinationID())
			require.NoError(t, err)
			change, err := store.planProfile(t.Context(), r, map[string]bool{id: true}, false, nil)
			require.NoError(t, err)
			require.Nil(t, change.step)
			assert.False(t, change.review.Actionable)
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.outcome)
			assert.Contains(t, change.review.Summary, "manually")
			if kind == "regular" {
				assert.Contains(t, change.review.Diff, p.loader)
				assert.NotContains(t, change.review.Diff, "private fixture line")
			} else {
				assert.Empty(t, change.review.Diff)
			}
		})
	}
}
