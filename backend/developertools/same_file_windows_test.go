package developertools

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestWindowsWriterKeepsTheReviewedFileObject(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	before, err := testutil.StatByHandle(step.Path)
	require.NoError(t, err)
	stream := step.Path + ":leapmux-fixture"
	require.NoError(t, os.WriteFile(stream, []byte("original stream"), 0o600))
	// The added stream can change the reviewed metadata.
	observed, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.BeforeIdentity = observed.revision()
	writer := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) }}
	require.NoError(t, writer.write(t.Context(), step))
	after, err := testutil.StatByHandle(step.Path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	assertFileBytes(t, step.Path, "updated profile\n")
	assertFileBytes(t, stream, "original stream")
	assertFileBytes(t, step.BackupPath, "original profile\n")
	assert.Empty(t, step.CapturePath)
}

func TestWindowsNewFileInheritsTheReviewedParentAccess(t *testing.T) {
	t.Run("protected parent", func(t *testing.T) { checkWindowsNewFileInheritance(t, false) })
	t.Run("auto-inheriting parent", func(t *testing.T) { checkWindowsNewFileInheritance(t, true) })
}

func checkWindowsNewFileInheritance(t *testing.T, autoInherit bool) {
	t.Helper()
	store, journal, step := newFileWriterFixture(t)
	home, err := inspectParent(step.Path)
	require.NoError(t, err)
	defer home.close()
	user, err := useronly.CurrentUserSID()
	require.NoError(t, err)
	sd := windowsFixtureDescriptor(t, fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FR;;;SY)", user))
	parent, err := setupfs.NativeEntryWithSecurity(home.dir, "destination", windows.GENERIC_ALL|windows.SYNCHRONIZE,
		synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, sd)
	require.NoError(t, err)
	defer func() { assert.NoError(t, parent.Close()) }()
	if autoInherit {
		acl, _, err := sd.DACL()
		require.NoError(t, err)
		require.NotNil(t, acl)
		require.NoError(t, windows.SetSecurityInfo(windows.Handle(parent.Fd()), windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil))
	}
	step.Path = filepath.Join(parent.Name(), "profile.ps1")
	step.BeforeObjectId, step.BeforeDigest = "", ""
	absent, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.ParentIdentity, step.BeforeIdentity = absent.ancestor, absent.revision()
	reference := filepath.Join(parent.Name(), "ordinary.ps1")
	require.NoError(t, os.WriteFile(reference, []byte("ordinary file"), 0o600))
	expected := windowsFixtureAccessView(t, reference)
	control, inherited := windowsFixtureDACL(t, expected)
	require.Zero(t, control&windows.SE_DACL_PROTECTED)
	require.Positive(t, inherited)
	if autoInherit {
		require.NotZero(t, control&windows.SE_DACL_AUTO_INHERITED, "the reference file must exercise automatic inheritance")
	}
	unrecognized := filepath.Join(parent.Name(), ".leapmux-unrecognized.new")
	require.NoError(t, os.WriteFile(unrecognized, []byte("unrecognized scratch file"), 0o600))
	writer := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) },
		afterPrepared: func(path string) {
			require.Equal(t, step.Path, path)
			require.Equal(t, parent.Name(), filepath.Dir(step.StagedPath))
			require.NotEqual(t, unrecognized, step.StagedPath)
			assert.NoFileExists(t, step.Path)
			stage, err := os.Open(step.StagedPath)
			require.NoError(t, err)
			require.NoError(t, useronly.VerifyOpen(stage))
			require.NoError(t, stage.Close())
		},
	}
	require.NoError(t, writer.write(t.Context(), step))
	assertFileBytes(t, step.Path, "updated profile\n")
	assertFileBytes(t, unrecognized, "unrecognized scratch file")
	assert.Equal(t, expected, windowsFixtureAccessView(t, step.Path))
	actual, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	assert.Equal(t, step.WindowsStagedObjectId, actual.identity.object)
}

func TestWindowsNewFileRefusesAnUnrecognizedRecordedStage(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	require.NoError(t, os.Remove(step.Path))
	absent, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.BeforeIdentity, step.BeforeObjectId, step.BeforeDigest = absent.revision(), "", ""
	step.StagedPath = filepath.Join(filepath.Dir(step.Path), ".leapmux-unrecognized.new")
	require.NoError(t, os.WriteFile(step.StagedPath, []byte("existing file"), 0o600))

	writer := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) }}
	err = writer.write(t.Context(), step)
	require.ErrorIs(t, err, ErrReviewChanged)
	require.ErrorIs(t, err, errUnverifiedStage)
	assertFileBytes(t, step.StagedPath, "existing file")
	assert.NoFileExists(t, step.Path)
}

func TestWindowsPublicationRequiresSupportedVolumes(t *testing.T) {
	store, _, step := newFileWriterFixture(t)
	destination, err := inspectParent(step.Path)
	require.NoError(t, err)
	defer destination.close()
	recovery, err := privateParent(filepath.Join(store.account.stateRoot(), "test", "captured"), true)
	require.NoError(t, err)
	defer recovery.parent.close()
	for _, tc := range []struct {
		name   string
		volume func(*os.File) string
	}{
		{name: "unsupported destination", volume: func(file *os.File) string {
			if file == destination.dir {
				return ""
			}
			return "local-recovery"
		}},
		{name: "unsupported recovery", volume: func(file *os.File) string {
			if file == recovery.parent.dir {
				return ""
			}
			return "local-destination"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkPublicationVolumes(destination.dir, recovery.parent.dir, step, func(file *os.File) (string, error) {
				return tc.volume(file), nil
			})
			require.ErrorIs(t, err, errManualPublication)
			assertFileBytes(t, step.Path, "original profile\n")
			assert.Empty(t, step.BackupPath)
		})
	}
}

func TestWindowsWriterRechecksAccessAfterPublication(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "new file"
		if existing {
			name = "existing file"
		}
		t.Run(name, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			if !existing {
				require.NoError(t, os.Remove(step.Path))
				absent, err := observeRegular(t.Context(), step.Path, false)
				require.NoError(t, err)
				step.ParentIdentity, step.BeforeIdentity = absent.ancestor, absent.revision()
				step.BeforeObjectId, step.BeforeDigest = "", ""
			}
			user, err := useronly.CurrentUserSID()
			require.NoError(t, err)
			sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;SY)", user))
			require.NoError(t, err)
			acl, _, err := sd.DACL()
			require.NoError(t, err)
			w := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) }, afterPublication: func(path string) {
				require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil))
			}}
			err = w.write(t.Context(), step)
			require.ErrorIs(t, err, ErrReviewChanged)
			if !existing {
				assert.ErrorContains(t, err, "verify access after publication")
			}
			assert.NotEqual(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED, step.Progress)
			assertFileBytes(t, step.Path, "updated profile\n")
			if existing {
				assertFileBytes(t, step.BackupPath, "original profile\n")
			}
		})
	}
}

func TestWindowsAccessFieldIdentifiesTheDifference(t *testing.T) {
	expected := backupMetadata{Security: []byte("O:SYG:SYD:P(A;;FR;;;SY)")}
	for _, tc := range []struct {
		field, security string
	}{
		{"owner", "O:BAG:SYD:P(A;;FR;;;SY)"},
		{"primary group", "O:SYG:BAD:P(A;;FR;;;SY)"},
		{"access-control state", "O:SYG:SYD:(A;;FR;;;SY)"},
		{"encoded access list", "O:SYG:SYD:P(A;;FA;;;SY)"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			current := backupMetadata{Security: []byte(tc.security)}
			field := windowsAccessField(expected, current)
			if tc.field == "access-control state" {
				assert.Contains(t, field, "access-control state (reviewed ")
				assert.Contains(t, field, ", observed ")
			} else {
				assert.Equal(t, tc.field, field)
			}
		})
	}
}
