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
			var stagedFile observedFile
			writer := fileWriter{
				store: store, journal: journal, persist: func() error { return store.save(journal, false) },
				afterPrepared: func(string) {
					staged = windowsFixtureMetadata(t, step.StagedPath)
					stagedFile, err = observeRegular(t.Context(), step.StagedPath, false)
					require.NoError(t, err)
					placeholder, statErr := observeRegular(t.Context(), step.CapturePath, false)
					require.NoError(t, statErr)
					assert.Equal(t, step.CapturePlaceholderIdentity, placeholder.identity.object)
					assert.True(t, matchesCapturePlaceholder(placeholder, step), "private capture slot changed before capture")
					live, statErr := observeRegular(t.Context(), step.Path, false)
					require.NoError(t, statErr)
					assert.Equal(t, before.revision(), live.revision(), "original changed before capture")
				},
				afterCapture: func(string) {
					captured, statErr := observeRegular(t.Context(), step.CapturePath, false)
					require.NoError(t, statErr)
					assert.Equal(t, before.identity, captured.identity, "captured NTFS file identity and link count")
					assert.Equal(t, before.digest, captured.digest, "captured content")
					assert.Equal(t, expected, windowsFixtureMetadata(t, step.CapturePath), "captured Windows file metadata")
					recoveryDir, openErr := privateParent(step.CapturePath, false)
					require.NoError(t, openErr)
					defer recoveryDir.parent.close()
					backup, verifyErr := verifiedBackup(t.Context(), recoveryDir, step)
					assert.NoError(t, verifyErr, "backup verification after capture")
					assert.Equal(t, step.BackupPath, backup)
				},
				afterPublication: func(string) {
					published, statErr := observeRegular(t.Context(), step.Path, false)
					require.NoError(t, statErr)
					assert.Equal(t, stagedFile.identity, published.identity, "published NTFS object identity and link count")
					assert.Equal(t, stagedFile.digest, published.digest, "published payload digest")
					assert.Equal(t, visibleBefore, windowsFixtureAccessView(t, step.Path), "published ACL in the reviewed directory")
				},
			}
			err = writer.write(t.Context(), step)
			if err != nil && step.StagedPath != "" {
				if _, statErr := os.Stat(step.StagedPath); statErr == nil {
					staged = windowsFixtureMetadata(t, step.StagedPath)
				}
			}
			require.NoErrorf(t, err, "reviewed control=%#x inherited=%d mode=%#o SD=%s; staged mode=%#o SD=%s",
				control, inherited, expected.Mode, expected.Security, staged.Mode, staged.Security)
			assert.Equal(t, expected.Security, staged.Security, "staged security descriptor")
			assert.Equal(t, expected.Mode, staged.Mode, "staged file mode")
			live := windowsFixtureMetadata(t, step.Path)
			assert.Equal(t, expected.Security, live.Security, "published security descriptor")
			assert.Equal(t, expected.Mode, live.Mode, "published file mode")
			captured := windowsFixtureMetadata(t, step.CapturePath)
			assert.Equal(t, expected.Security, captured.Security, "captured security descriptor")
			assertFileBytes(t, step.Path, "updated profile\n")
			assertFileBytes(t, step.CapturePath, "original profile\n")
			assertFileBytes(t, step.BackupPath, "original profile\n")
			recovery, err := privateParent(step.CapturePath, false)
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
