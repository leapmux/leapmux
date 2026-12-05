package developertools

import (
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
	require.NoError(t, profile.checkDirectory(observed.dir))
	observed.close()

	// A read grant outside the account cannot turn a pre-existing child into
	// a directory created by the private writer.
	descriptor, err := windows.SecurityDescriptorFromString("O:" + token.User.Sid.String() + "D:P(A;;FA;;;" + token.User.Sid.String() + ")(A;;FR;;;BU)")
	require.NoError(t, err)
	opened, err := inspectParent(filepath.Join(home, ".agents"))
	require.NoError(t, err)
	child, err := setupfs.NativeEntryWithSecurity(opened.dir, ".agents", windows.READ_CONTROL|windows.SYNCHRONIZE,
		synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, descriptor)
	opened.close()
	require.NoError(t, err)
	assert.ErrorContains(t, profile.checkDirectory(child), "grants access outside this account")
	require.NoError(t, child.Close())

	require.NoError(t, os.Rename(home, home+"-moved"))
	require.NoError(t, os.Mkdir(home, 0o700))
	replaced, err := inspectParent(filepath.Join(home, "marker"))
	require.NoError(t, err)
	defer replaced.close()
	assert.ErrorIs(t, profile.checkDirectory(replaced.dir), ErrReviewChanged)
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
	descriptor, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;;FR;;;" + sid.String() + ")")
	require.NoError(t, err)
	dir, err := setupfs.NativeEntryWithSecurity(parent.dir, filepath.Base(home), windows.READ_CONTROL|windows.SYNCHRONIZE,
		synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, descriptor)
	require.NoError(t, err)
	require.NoError(t, dir.Close())

	_, err = verifySkillCreationProfile(home, filepath.Join(home, ".agents", "skills"), sid)
	assert.ErrorContains(t, err, "does not allow this account to create directories")
	assert.NoDirExists(t, filepath.Join(home, ".agents"))
}
