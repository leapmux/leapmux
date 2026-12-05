package developertools

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestWindowsSkillCreationProfileRequiresRestrictedAccess(t *testing.T) {
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	user := token.User.Sid
	for _, tc := range []struct {
		name, owner, foreign, reason string
	}{
		{name: "accepts a restricted system owner", owner: "SY", foreign: "FR"},
		{name: "accepts a restricted administrator owner", owner: "BA", foreign: "FR"},
		{name: "refuses another owner", owner: "LS", foreign: "FR", reason: "unexpected owner"},
		{name: "refuses broad directory creation", owner: "SY", foreign: "0x4", reason: "another account or group to write"},
		{name: "refuses broad child deletion", owner: "BA", foreign: "0x40", reason: "another account or group to write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			descriptor, err := windows.SecurityDescriptorFromString("O:" + tc.owner + "D:P(A;;FA;;;" + user.String() + ")(A;;" + tc.foreign + ";;;BU)")
			require.NoError(t, err)
			err = checkSkillCreationProfileDescriptor(descriptor, user)
			if tc.reason == "" {
				require.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.reason)
			}
		})
	}
}

func TestWindowsSkillCreationUsesTheReviewedProfileObject(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home, err := useronly.MkdirTemp(workspace, "profile")
	require.NoError(t, err)
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	root := filepath.Join(home, ".agents", "skills")
	profile, err := verifySkillCreationProfile(home, root, token.User.Sid)
	require.NoError(t, err)
	assert.NoDirExists(t, root)
	_, err = verifySkillCreationProfile(home, filepath.Join(workspace, "elsewhere", "skills"), token.User.Sid)
	assert.ErrorContains(t, err, "outside the Windows account profile")

	observed, err := inspectParent(filepath.Join(root, "marker"))
	require.NoError(t, err)
	require.NoError(t, profile.checkHome(observed.dir))
	observed.close()

	// A valid profile proof authorizes checks on that directory alone.
	descriptor, err := windows.SecurityDescriptorFromString("O:" + token.User.Sid.String() + "D:P(A;;FA;;;" + token.User.Sid.String() + ")(A;;FR;;;BU)")
	require.NoError(t, err)
	opened, err := inspectParent(filepath.Join(home, ".agents"))
	require.NoError(t, err)
	child, err := setupfs.NativeEntryWithSecurity(opened.dir, ".agents", windows.READ_CONTROL|windows.SYNCHRONIZE,
		synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, descriptor)
	opened.close()
	require.NoError(t, err)
	assert.ErrorIs(t, profile.checkHome(child), ErrReviewChanged)
	require.NoError(t, child.Close())

	require.NoError(t, os.Rename(home, home+"-moved"))
	require.NoError(t, os.Mkdir(home, 0o700))
	replaced, err := inspectParent(filepath.Join(home, "marker"))
	require.NoError(t, err)
	defer replaced.close()
	assert.ErrorIs(t, profile.checkHome(replaced.dir), ErrReviewChanged)
}

func TestWindowsSkillCreationRefusesAProfileWithoutCreateAccess(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	home := filepath.Join(workspace, "profile")
	parent, err := inspectParent(home)
	require.NoError(t, err)
	defer parent.close()
	sid := token.User.Sid
	const inspectAccess = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES | windows.FILE_TRAVERSE |
		windows.FILE_LIST_DIRECTORY | windows.SYNCHRONIZE
	descriptor, err := windows.SecurityDescriptorFromString(fmt.Sprintf("O:%sD:P(A;;%#x;;;%s)", sid, inspectAccess, sid))
	require.NoError(t, err)
	dir, err := setupfs.NativeEntryWithSecurity(parent.dir, filepath.Base(home), windows.READ_CONTROL|windows.SYNCHRONIZE,
		synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, descriptor)
	require.NoError(t, err)
	created, err := inspectIdentity(dir)
	require.NoError(t, err)
	require.NoError(t, dir.Close())

	observed, err := inspectParent(filepath.Join(home, ".leapmux-directory-identity"))
	require.NoError(t, err, "the fixture must allow no-follow directory inspection")
	defer observed.close()
	require.Equal(t, created.object, observed.objectID)
	require.NoError(t, checkSkillCreationProfileHandle(observed.dir, sid))
	canCreate, readOnly, err := checkDirectoryAccess(observed.dir, windows.FILE_APPEND_DATA)
	require.NoError(t, err)
	require.False(t, readOnly, "the fixture must test the DACL on a writable volume")
	require.False(t, canCreate)
	_, err = verifySkillCreationProfile(home, filepath.Join(home, ".agents", "skills"), sid)
	assert.ErrorContains(t, err, "does not allow this account to create directories")
	assert.NoDirExists(t, filepath.Join(home, ".agents"))
}
