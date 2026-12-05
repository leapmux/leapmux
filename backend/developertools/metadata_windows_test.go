package developertools

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestWindowsFileWriterPreservesNativeACL(t *testing.T) {
	user, err := useronly.CurrentUserSID()
	require.NoError(t, err)
	for _, name := range []string{"inherited", "protected"} {
		t.Run(name, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			home, err := inspectParent(step.Path)
			require.NoError(t, err)
			defer home.close()
			const leaf = "profile.ps1"
			// The live parent grants a second trusted principal read access.
			// Setup's private recovery parent inherits account-only access.
			parentSD := windowsFixtureDescriptor(t, fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FR;;;SY)", user))
			dir, err := setupfs.NativeEntryWithSecurity(home.dir, "live", windows.GENERIC_ALL|windows.SYNCHRONIZE,
				synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, parentSD)
			require.NoError(t, err)
			defer func() { assert.NoError(t, dir.Close()) }()
			var fileSD *windows.SECURITY_DESCRIPTOR
			if name == "protected" {
				fileSD = windowsFixtureDescriptor(t, fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;SY)", user))
			}
			profile, err := setupfs.NativeEntryWithSecurity(dir, leaf, windows.GENERIC_WRITE|windows.SYNCHRONIZE,
				synchronousEntry|windows.FILE_NON_DIRECTORY_FILE, windows.FILE_CREATE, fileSD)
			require.NoError(t, err)
			_, err = profile.WriteString("original profile\n")
			require.NoError(t, err)
			require.NoError(t, profile.Close())
			step.Path = filepath.Join(dir.Name(), leaf)
			before, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			step.ParentIdentity, step.BeforeIdentity, step.BeforeObjectId, step.BeforeDigest = before.ancestor, before.revision(), before.identity.object, before.digest
			expected := windowsFixtureMetadata(t, step.Path)
			visibleBefore := windowsFixtureAccessView(t, step.Path)
			control, inherited := windowsFixtureDACL(t, visibleBefore)
			const protectedDACL = windows.SE_DACL_PROTECTED
			if name == "protected" {
				require.NotZero(t, control&protectedDACL)
				require.Zero(t, inherited)
			} else {
				require.Zero(t, control&protectedDACL)
				require.Positive(t, inherited)
			}
			var staged backupMetadata
			writer := fileWriter{
				store: store, journal: journal, persist: func() error { return store.save(journal, false) },
				afterPrepared: func(string) {
					staged = windowsFixtureMetadata(t, step.StagedPath)
					live, statErr := observeRegular(t.Context(), step.Path, false)
					require.NoError(t, statErr)
					assert.Equal(t, before.revision(), live.revision(), "original changed before the write")
					artifact, err := os.Open(step.StagedPath)
					require.NoError(t, err)
					require.NoError(t, useronly.VerifyOpen(artifact))
					require.NoError(t, artifact.Close())
				},
			}
			err = writer.write(t.Context(), step)
			require.NoErrorf(t, err, "reviewed control=%#x inherited=%d mode=%#o SD=%s\nprivate stage mode=%#o SD=%s",
				control, inherited, expected.Mode, expected.Security, staged.Mode, staged.Security)
			live := windowsFixtureMetadata(t, step.Path)
			assert.Equal(t, expected.Security, live.Security, "published security descriptor")
			assert.Equal(t, expected.Mode, live.Mode, "published file mode")
			assert.Equal(t, visibleBefore, windowsFixtureAccessView(t, step.Path), "published inherited access")
			actual, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			assert.Equal(t, before.identity, actual.identity, "reviewed NTFS reference and link count")
			assert.Empty(t, step.CapturePath)
			assertFileBytes(t, step.Path, "updated profile\n")
			assertFileBytes(t, step.BackupPath, "original profile\n")
			recovery, err := privateParent(step.BackupPath, false)
			require.NoError(t, err)
			defer recovery.parent.close()
			backup, err := readBackupMetadata(recovery)
			require.NoError(t, err)
			assert.Equal(t, expected, backup, "verified backup metadata")
			assert.Equal(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED, step.Progress)
		})
	}
}

func windowsFixtureDescriptor(t *testing.T, sddl string) *windows.SECURITY_DESCRIPTOR {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	require.NoError(t, err)
	return sd
}

func windowsFixtureMetadata(t *testing.T, path string) backupMetadata {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer func() { assert.NoError(t, file.Close()) }()
	meta, err := readMetadata(file)
	require.NoError(t, err)
	return meta
}

func windowsFixtureAccessView(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer func() { assert.NoError(t, file.Close()) }()
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, accessInformation)
	require.NoError(t, err)
	return sd.String()
}

func windowsFixtureDACL(t *testing.T, sddl string) (windows.SECURITY_DESCRIPTOR_CONTROL, int) {
	t.Helper()
	sd := windowsFixtureDescriptor(t, sddl)
	control, _, err := sd.Control()
	require.NoError(t, err)
	acl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NotNil(t, acl)
	inherited := 0
	for index := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		require.NoError(t, windows.GetAce(acl, index, &ace))
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			inherited++
		}
	}
	return control, inherited
}
