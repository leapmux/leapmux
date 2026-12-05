package developertools

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestWindowsSkillPublicationChecksTheDescriptorThatWillBeRestored(t *testing.T) {
	user, err := useronly.CurrentUserSID()
	require.NoError(t, err)
	for _, tc := range []struct {
		name, owner, entries, refusal string
	}{
		{
			name:    "allows inherited access for trusted Windows principals",
			entries: "(A;ID;FW;;;SY)(A;ID;FW;;;BA)(A;ID;FR;;;BU)",
		},
		{
			name:    "refuses inherited payload write access",
			entries: "(A;ID;0x00000002;;;BU)",
			refusal: "another account or group to write",
		},
		{
			name:    "refuses inherited child creation and deletion access",
			entries: "(A;ID;0x00000044;;;BU)",
			refusal: "another account or group to write",
		},
		{
			name:    "checks an inheritable right on the child where it takes effect",
			entries: "(A;OICIIO;FW;;;BU)",
		},
		{
			name:    "refuses a foreign owner even with restricted write access",
			owner:   "LS",
			refusal: "owner differs from the current account",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := tc.owner
			if owner == "" {
				owner = user
			}
			access := "O:" + owner + "D:P(A;;FA;;;" + user + ")" + tc.entries
			err := checkWindowsSkillPublicationAccess(access)
			if tc.refusal != "" {
				require.ErrorContains(t, err, tc.refusal)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestWindowsSkillPublicationRechecksTheSameEmptyStagedObject(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	private, err := useronly.MkdirTemp(workspace, "skill")
	require.NoError(t, err)
	parent, err := inspectParent(filepath.Join(private, "staged"))
	require.NoError(t, err)
	defer parent.close()

	file, err := setupfs.OpenExclusiveRegular(parent.dir, "staged", newWindowsFileAccess, windows.FILE_CREATE)
	require.NoError(t, err)
	identity, err := inspectIdentity(file)
	require.NoError(t, err)
	original, err := storedFileAccess(file)
	require.NoError(t, err)
	_, err = windowsSkillPublicationObjectAccess(file, identity.object)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	reopened, err := setupfs.OpenExclusiveRegular(parent.dir, "staged", newWindowsFileAccess, windows.FILE_OPEN)
	require.NoError(t, err)
	defer func() { _ = reopened.Close() }()
	_, err = windowsSkillPublicationObjectAccess(reopened, identity.object)
	require.NoError(t, err)
	info, err := reopened.Stat()
	require.NoError(t, err)
	assert.Zero(t, info.Size(), "the access check must leave the stage empty")
	current, err := storedFileAccess(reopened)
	require.NoError(t, err)
	assert.Equal(t, original, current, "the access check must not rewrite the descriptor")

	other, err := setupfs.OpenExclusiveRegular(parent.dir, "other", newWindowsFileAccess, windows.FILE_CREATE)
	require.NoError(t, err)
	defer func() { _ = other.Close() }()
	_, err = windowsSkillPublicationObjectAccess(other, identity.object)
	assert.ErrorIs(t, err, ErrReviewChanged)
	_, err = windowsSkillPublicationObjectAccess(reopened, "")
	assert.ErrorIs(t, err, ErrReviewChanged)
}

func TestWindowsPrivateSkillDescriptorsLeaveAuditInheritanceToWindows(t *testing.T) {
	file, err := privateWindowsFileDescriptor()
	require.NoError(t, err)
	directorySDDL, err := useronly.DirectorySDDL()
	require.NoError(t, err)
	directory, err := windows.SecurityDescriptorFromString(directorySDDL)
	require.NoError(t, err)
	for _, descriptor := range []*windows.SECURITY_DESCRIPTOR{file, directory} {
		control, _, err := descriptor.Control()
		require.NoError(t, err)
		assert.NotZero(t, control&windows.SE_DACL_PROTECTED)
		assert.Zero(t, control&(windows.SE_SACL_PRESENT|windows.SE_SACL_PROTECTED))
	}
}

func TestWindowsSkillChildUsesSafeInheritanceBelowAPrivilegedProfile(t *testing.T) {
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	user := token.User.Sid
	for _, owner := range []string{"SY", "BA"} {
		for _, tc := range []struct {
			name, extraAccess string
			wantPrivate       bool
		}{
			{name: "preserves trusted inherited writes"},
			{name: "protects against an unsafe inherited writer", extraAccess: "(A;OICIIO;FW;;;BU)", wantPrivate: true},
		} {
			t.Run(owner+" "+tc.name, func(t *testing.T) {
				access := "O:" + owner + "D:P(A;OICI;FA;;;" + user.String() + ")(A;OICI;FW;;;SY)(A;OICI;FW;;;BA)" + tc.extraAccess
				descriptor, err := windows.SecurityDescriptorFromString(access)
				require.NoError(t, err)
				require.NoError(t, checkSkillCreationProfileDescriptor(descriptor, user))
				for _, directory := range []bool{true, false} {
					private, err := windowsSkillInheritedAccessNeedsPrivate(access, directory)
					require.NoError(t, err)
					assert.Equal(t, tc.wantPrivate, private)
				}
			})
		}
	}
}

func newWindowsSkillACLFixture(t *testing.T, extraAccess string) (*os.File, string) {
	t.Helper()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	private, err := useronly.MkdirTemp(workspace, "skill-parent")
	require.NoError(t, err)
	root, err := inspectParent(filepath.Join(private, "parent"))
	require.NoError(t, err)
	defer root.close()
	user, err := useronly.CurrentUserSID()
	require.NoError(t, err)
	descriptor, err := windows.SecurityDescriptorFromString("O:" + user + "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FR;;;BA)" + extraAccess)
	require.NoError(t, err)
	parent, err := setupfs.NativeEntryWithSecurity(root.dir, "parent",
		windows.READ_CONTROL|windows.FILE_LIST_DIRECTORY|windows.SYNCHRONIZE,
		synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, descriptor)
	require.NoError(t, err)
	t.Cleanup(func() { _ = parent.Close() })
	return parent, user
}

func TestWindowsNewSkillDirectoryRetainsItsReviewedAccessOnResume(t *testing.T) {
	for _, tc := range []struct {
		name, access     string
		private, blocked bool
	}{
		{name: "preserves safe inheritance"},
		{name: "protects a child from an unsafe inherited writer", access: "(A;OICIIO;FW;;;BU)", private: true},
		{name: "refuses an existing unsafe parent", access: "(A;;0x00000040;;;BU)", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, _ := newWindowsSkillACLFixture(t, tc.access)
			path := filepath.Join(parent.Name(), "installed")
			observed, err := inspectParent(filepath.Join(path, ".proof"))
			require.NoError(t, err)
			step := &pb.SetupJournalStep{
				Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_CREATE_DIRECTORY,
				ChangeId:  "skill-root",
				Path:      filepath.Join(path, ".proof"), ParentIdentity: observed.ancestry,
				MissingParentComponents: []string{"installed"},
			}
			observed.close()
			journal := &pb.SetupJournal{Receipt: &pb.SetupReceipt{Items: []*pb.SetupResultItem{{
				ChangeId: step.ChangeId, Key: skillTargetKey("agents"),
			}}}}
			directory, err := parentForStep(step, journal, func() error { return nil }, nil)
			if tc.blocked {
				require.ErrorContains(t, err, "another account or group to write")
				assert.NoDirExists(t, path)
				assert.Empty(t, journal.CreatedDirectories)
				return
			}
			require.NoError(t, err)
			defer directory.parent.close()
			if tc.private {
				require.NoError(t, useronly.VerifyOpen(directory.parent.dir))
			} else {
				_, err := publishNewDirectory(parent, "control", false)
				require.NoError(t, err)
				control, err := setupfs.OpenEntry(parent, "control", true)
				require.NoError(t, err)
				defer func() { _ = control.Close() }()
				want, err := storedFileAccess(control)
				require.NoError(t, err)
				got, err := storedFileAccess(directory.parent.dir)
				require.NoError(t, err)
				assert.Equal(t, want, got)
			}
			require.Len(t, journal.CreatedDirectories, 1)
			recorded := journal.CreatedDirectories[0]
			require.NotEmpty(t, recorded.AccessFingerprint)
			resumed, err := parentForStep(step, journal, nil, nil)
			require.NoError(t, err)
			resumed.parent.close()
			recorded.AccessFingerprint = "different access"
			_, err = parentForStep(step, journal, nil, nil)
			assert.ErrorIs(t, err, ErrReviewChanged)
		})
	}
}

func TestWindowsNewSkillDirectoryKeepsAnUnexpectedStagedEntry(t *testing.T) {
	parent, _ := newWindowsSkillACLFixture(t, "")
	path := filepath.Join(parent.Name(), "skill")
	observed, err := inspectParent(path)
	require.NoError(t, err)
	directory := &reviewedDirectory{path: path, parent: observed, skillCreation: true}
	defer directory.parent.close()
	journal := &pb.SetupJournal{}
	persist := func() error { return nil }
	stage, err := directory.stageDirectory(journal, persist)
	require.NoError(t, err)

	const note = "fixture note"
	adjacent := filepath.Join(parent.Name(), stage.StagingName, "note.txt")
	require.NoError(t, os.WriteFile(adjacent, []byte(note), 0o600))
	require.ErrorContains(t, directory.finishDirectory(stage, nil, nil), "no longer empty")
	require.ErrorContains(t, directory.finishDirectory(stage, persist, nil), "no longer empty")
	assert.NoDirExists(t, path)
	contents, err := os.ReadFile(adjacent)
	require.NoError(t, err)
	assert.Equal(t, note, string(contents))

	require.NoError(t, os.Remove(adjacent))
	require.NoError(t, directory.finishDirectory(stage, persist, nil))
	publishedNote := filepath.Join(path, "note.txt")
	require.NoError(t, os.WriteFile(publishedNote, []byte(note), 0o600))
	assert.NoError(t, directory.finishDirectory(stage, nil, nil))
	assert.FileExists(t, publishedNote)
}

func TestWindowsNewSkillFileRecordsOnlySafeFinalAccess(t *testing.T) {
	for _, tc := range []struct {
		name, access string
		private      bool
	}{
		{name: "preserves the safe inherited ACL"},
		{name: "creates a protected file when inheritance is unsafe", access: "(A;OIIO;FW;;;BU)", private: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, user := newWindowsSkillACLFixture(t, tc.access)
			path := filepath.Join(parent.Name(), "skill.md")
			observed, err := observeRegular(t.Context(), path, false)
			require.NoError(t, err)
			resource := &fileResource{
				file: observed, observed: true,
				row: &pb.SetupResource{Id: "skill-file", Path: path, Key: skillKey("example")},
			}
			change := fileChange(resource, pb.SetupAction_SETUP_ACTION_INSTALL_SKILL, "Install the fixture skill.")
			change.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, resource, []byte("fixture skill"), nil, "", "")
			step := change.step
			journal := &pb.SetupJournal{Receipt: &pb.SetupReceipt{OperationId: uuid.NewString(), Items: []*pb.SetupResultItem{{
				ChangeId: step.ChangeId, Key: change.review.Key,
			}}}}
			writer := fileWriter{
				journal: journal,
				persist: func() error { return nil },
				store: journalStore{account: Account{
					ID: user, LocalData: t.TempDir(), InstallationID: "test-installation",
				}},
			}
			dst, err := parentForStep(step, journal, nil, nil)
			require.NoError(t, err)
			defer dst.parent.close()
			require.NoError(t, writer.prepareNewWindowsFile(t.Context(), step, dst))
			require.NoFileExists(t, path)
			recorded, err := readNewWindowsStageAccess(step, dst)
			require.NoError(t, err)

			if tc.private {
				descriptor, err := windows.SecurityDescriptorFromString(string(recorded.File.Security))
				require.NoError(t, err)
				control, _, err := descriptor.Control()
				require.NoError(t, err)
				assert.NotZero(t, control&windows.SE_DACL_PROTECTED)
				acl, _, err := descriptor.DACL()
				require.NoError(t, err)
				assert.EqualValues(t, 1, acl.AceCount)
			} else {
				control, err := setupfs.OpenExclusiveRegular(parent, "control", newWindowsFileAccess, windows.FILE_CREATE)
				require.NoError(t, err)
				defer func() { _ = control.Close() }()
				want, err := storedFileAccess(control)
				require.NoError(t, err)
				assert.Equal(t, want, string(recorded.File.Security))
			}

			writer.checkPrerequisite = func() error { return errors.New("the skill scope no longer authorizes publication") }
			assert.ErrorContains(t, writer.writeNewWindowsFile(t.Context(), step, dst), "no longer authorizes publication")
			assert.NoFileExists(t, path)
			writer.checkPrerequisite = nil
			originalAccess := step.WindowsStagedAccess
			recorded.File.Security = []byte("O:" + user + "D:P(A;;FA;;;" + user + ")(A;ID;FW;;;BU)")
			step.WindowsStagedAccess, err = json.Marshal(recorded)
			require.NoError(t, err)
			staged, err := setupfs.OpenExclusiveRegular(parent, filepath.Base(step.StagedPath), newWindowsFileAccess, windows.FILE_OPEN)
			require.NoError(t, err)
			_, _, err = inspectNewWindowsStage(t.Context(), staged, step, dst, false)
			assert.ErrorContains(t, err, "another account or group to write")
			require.NoError(t, staged.Close())
			assert.NoFileExists(t, path)

			step.WindowsStagedAccess = originalAccess
			require.NoError(t, writer.writeNewWindowsFile(t.Context(), step, dst))
			assert.Equal(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED, step.Progress)
			published, err := setupfs.OpenEntry(parent, filepath.Base(path), false)
			require.NoError(t, err)
			defer func() { _ = published.Close() }()
			_, err = windowsSkillPublicationObjectAccess(published, step.WindowsStagedObjectId)
			require.NoError(t, err)
			finalAccess, err := readNewWindowsStageAccess(step, dst)
			require.NoError(t, err)
			_, err = verifyNewWindowsFileAccess(published, finalAccess.File)
			require.NoError(t, err)
			contents, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, step.ReviewedPayload, contents)
		})
	}
}
