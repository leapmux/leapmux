//go:build windows

package developertools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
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
					require.ErrorContains(t, err, "reviewed completion script")
					assertFileBytes(t, step.Path, "original profile\n")
				}
				assertFileBytes(t, step.StagedPath, "updated profile\n")
				assertFileBytes(t, step.CapturePath, "")
				got, err := os.Stat(step.Path)
				require.NoError(t, err)
				assert.True(t, os.SameFile(original, got))
				return
			}
			require.NoError(t, err)
			assertFileBytes(t, step.CapturePath, "original profile\n")
			assertFileBytes(t, step.Path, "updated profile\n")
			got, err := os.Stat(step.CapturePath)
			require.NoError(t, err)
			assert.True(t, os.SameFile(original, got))
		})
	}
}

func TestWindowsRedirectedProfileOffersManualEditAcrossVolumes(t *testing.T) {
	h, account := newTestHost(t)
	root := windowsAlternateFixtureVolume(t, account.Home)
	profile := filepath.Join(root, "private-profile", "Profile.ps1")
	dst, err := privateParent(profile, true)
	require.NoError(t, err)
	dst.parent.close()
	original := "\xef\xbb\xbf# original profile\r\n"
	require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
	pwsh := filepath.Join(account.Home, "pwsh.exe")
	testutil.WriteExecutable(t, pwsh, "profile discovery fixture")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Default: pwsh, Paths: []string{pwsh}}
	}
	family := pb.SetupShell_SETUP_SHELL_POWERSHELL
	review, err := h.ReviewProfile(t.Context(), family, "", profile)
	require.NoError(t, err)
	require.NoError(t, h.ConfirmProfile(t.Context(), family, review))
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	index := slices.IndexFunc(status.Resources, func(r *pb.SetupResource) bool {
		return r.GetKey().GetStartupProfileId() == review.ProfileID && r.GetPath() == profile
	})
	require.NotEqual(t, -1, index)
	profileRow := status.Resources[index]
	require.Equal(t, profile, profileRow.Path)
	request, preview := reviewedRequest(t, h, &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Changes:        []*pb.SetupChoice{{Key: profileKey(review.ProfileID), Selected: true}},
		Repairs:        []*pb.SetupRepair{{ResourceId: profileRow.Id, Revision: profileRow.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}},
		SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_MUTED,
	})
	index = slices.IndexFunc(preview.Changes, func(c *pb.SetupChange) bool { return c.ResourceId == profileRow.Id })
	require.NotEqual(t, -1, index)
	change := preview.Changes[index]
	require.False(t, change.Actionable)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.Outcome)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, change.NextAction)
	loader := ". " + quotePowerShell(filepath.Join(account.Documents, "PowerShell", "Completions", "leapmux-completion.ps1"))
	assert.Equal(t, narrowDiff("", profileBegin+"\n"+loader+"\n"+profileEnd+"\n"), change.Diff)
	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	assertFileBytes(t, profile, original)
	require.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.ResourceId == profileRow.Id && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN && item.BackupPath == ""
	}))
	require.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.Action == pb.SetupAction_SETUP_ACTION_SUGGESTIONS && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED
	}))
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
