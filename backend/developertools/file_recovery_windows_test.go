//go:build windows

package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestFileWriterRetriesWindowsSharingOnlyAfterRevalidation(t *testing.T) {
	for _, condition := range []string{"original", "edited profile", "edited completion script"} {
		t.Run(condition, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			original, err := testutil.StatByHandle(step.Path)
			require.NoError(t, err)
			script := filepath.Join(store.account.Home, "completion.ps1")
			require.NoError(t, os.WriteFile(script, []byte("reviewed completion script"), 0o600))
			observed, err := observeRegular(t.Context(), script, false)
			require.NoError(t, err)
			step.CompletionPrerequisites = []*pb.SetupCompletionPrerequisite{{
				Path:     script,
				Evidence: &pb.SetupCompletionPrerequisite_ReviewedRevision{ReviewedRevision: observed.revision()},
			}}
			var held windows.Handle
			defer func() {
				if held != 0 {
					assert.NoError(t, windows.CloseHandle(held))
				}
			}()
			retries := 0
			writer := fileWriter{
				store: store, journal: journal, persist: func() error { return store.save(journal, false) },
				checkPrerequisite: func() error { return validateCompletionPrerequisites(t.Context(), step, journal, nil) },
				afterPrepared: func(path string) {
					name, err := windows.UTF16PtrFromString(path)
					require.NoError(t, err)
					held, err = windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
						nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
					require.NoError(t, err)
				},
				beforeSharingRetry: func(path string) {
					retries++
					require.NoError(t, windows.CloseHandle(held))
					held = 0
					switch condition {
					case "edited profile":
						require.NoError(t, os.WriteFile(path, []byte("concurrent editor bytes"), 0o600))
					case "edited completion script":
						replaceWithSameBytes(t, script)
					}
				},
			}
			err = writer.write(t.Context(), step)
			require.Equal(t, 1, retries, "the writer returned %v", err)
			assertFileBytes(t, step.BackupPath, "original profile\n")
			if condition != "original" {
				if condition == "edited profile" {
					require.ErrorIs(t, err, ErrReviewChanged)
					assertFileBytes(t, step.Path, "concurrent editor bytes")
				} else {
					require.ErrorContains(t, err, "reviewed completion dependency")
					assertFileBytes(t, step.Path, "original profile\n")
				}
				assertFileBytes(t, step.StagedPath, "updated profile\n")
				assert.Empty(t, step.CapturePath)
				got, err := testutil.StatByHandle(step.Path)
				require.NoError(t, err)
				assert.True(t, os.SameFile(original, got))
				return
			}
			require.NoError(t, err)
			assert.Empty(t, step.CapturePath)
			assertFileBytes(t, step.Path, "updated profile\n")
			got, err := testutil.StatByHandle(step.Path)
			require.NoError(t, err)
			assert.True(t, os.SameFile(original, got))
		})
	}
}

func TestWindowsUpdatesExistingFilesAcrossRecoveryVolumes(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	root := windowsAlternateFixtureVolume(t, store.account.Home)
	step.Path = filepath.Join(root, "Profile.ps1")
	const original = "\xef\xbb\xbf# original profile\r\n"
	require.NoError(t, os.WriteFile(step.Path, []byte(original), 0o600))
	before, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.ParentIdentity, step.BeforeIdentity, step.BeforeObjectId, step.BeforeDigest = before.ancestor, before.revision(), before.identity.object, before.digest
	require.NoError(t, reviewPublication(store.account, step))
	writer := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) }}
	require.NoError(t, writer.write(t.Context(), step))
	assertFileBytes(t, step.Path, "updated profile\n")
	assertFileBytes(t, step.BackupPath, original)
	after, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	assert.Equal(t, before.identity, after.identity)
	assert.Empty(t, step.CapturePath)
}

func TestWindowsReadOnlyFileRequiresManualEdit(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	require.NoError(t, os.Chmod(step.Path, 0o400))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(step.Path, 0o600)) })
	before, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.BeforeIdentity = before.revision()
	require.ErrorContains(t, reviewPublication(store.account, step), "cannot write the existing destination file")
	writer := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) }}
	require.ErrorContains(t, writer.write(t.Context(), step), "cannot write the existing destination file")
	assert.Empty(t, step.StagedPath)
	assertFileBytes(t, step.Path, "original profile\n")
	require.NoError(t, os.Chmod(step.Path, 0o600))
	before, err = observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.BeforeIdentity = before.revision()
	require.NoError(t, reviewPublication(store.account, step))
	require.NoError(t, writer.write(t.Context(), step))
	assertFileBytes(t, step.Path, "updated profile\n")
}

func windowsAlternateFixtureVolume(t *testing.T, home string) string {
	t.Helper()
	parent, err := inspectParent(filepath.Join(home, "test-volume"))
	require.NoError(t, err)
	defer parent.close()
	current, err := publicationVolume(parent.dir)
	require.NoError(t, err)
	require.NotEmpty(t, current, "the test account needs NTFS")
	// Hosted runners can put the checkout and runner scratch on different
	// fixed drives. Use only directories already designated for test scratch.
	bases := []string{os.Getenv("LEAPMUX_TEST_SECOND_VOLUME_TEMP")}
	if os.Getenv("RUNNER_ENVIRONMENT") == "github-hosted" {
		bases = append(bases, os.Getenv("RUNNER_TEMP"), os.Getenv("GITHUB_WORKSPACE"))
		if localData := os.Getenv("LOCALAPPDATA"); localData != "" {
			bases = append(bases, filepath.Join(localData, "Temp"))
		}
	}
	for _, base := range bases {
		if base == "" {
			continue
		}
		actual, err := filepath.EvalSymlinks(base)
		require.NoError(t, err)
		parent, err := inspectParent(filepath.Join(actual, "test-volume"))
		require.NoError(t, err)
		volume, err := publicationVolume(parent.dir)
		parent.close()
		require.NoError(t, err)
		if volume != "" && volume != current {
			root, err := os.MkdirTemp(actual, ".leapmux-profile-volume-")
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, os.RemoveAll(root)) })
			return root
		}
	}
	t.Skip("a second writable NTFS volume is required; set LEAPMUX_TEST_SECOND_VOLUME_TEMP")
	return ""
}
