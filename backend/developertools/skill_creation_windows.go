package developertools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/util/useronly"
	"golang.org/x/sys/windows"
)

func nativeSkillCreationProfile(root string) (skillCreationProfile, error) {
	home, err := windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DONT_VERIFY)
	if err != nil {
		return skillCreationProfile{}, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return skillCreationProfile{}, err
	}
	return verifySkillCreationProfile(home, root, user.User.Sid)
}

func verifySkillCreationProfile(home, root string, owner *windows.SID) (skillCreationProfile, error) {
	if !pathBelow(home, root) {
		return skillCreationProfile{}, errors.New("the missing skill directory is outside the Windows account profile")
	}
	parent, err := inspectParent(filepath.Join(home, ".leapmux-directory-identity"))
	if err != nil {
		return skillCreationProfile{}, err
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return skillCreationProfile{}, errors.New("the Windows account profile directory is missing")
	}
	if err := checkSkillCreationProfileHandle(parent.dir, owner); err != nil {
		return skillCreationProfile{}, err
	}
	// On a directory FILE_APPEND_DATA grants creation of child directories.
	writable, _, err := checkDirectoryAccess(parent.dir, windows.FILE_APPEND_DATA)
	if err != nil {
		return skillCreationProfile{}, fmt.Errorf("cannot check directory creation in the Windows account profile: %w", err)
	}
	if !writable {
		return skillCreationProfile{}, errors.New("the Windows account profile does not allow this account to create directories")
	}
	homeIdentity := parent.objectID
	return skillCreationProfile{home: home, accountID: owner.String(), checkDirectory: func(dir *os.File) error {
		switch {
		case samePath(dir.Name(), home):
			live, err := inspectIdentity(dir)
			if err != nil || live.object != homeIdentity {
				return errors.Join(ErrReviewChanged, err)
			}
			return checkSkillCreationProfileHandle(dir, owner)
		case pathBelow(home, dir.Name()):
			return useronly.VerifyOpen(dir)
		default:
			return nil
		}
	}}, nil
}

func checkSkillCreationProfileHandle(dir *os.File, account *windows.SID) error {
	if !localSkillVolume(dir) {
		return errors.New("the Windows account profile is outside a fixed local drive")
	}
	descriptor, err := windows.GetSecurityInfo(windows.Handle(dir.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return checkSkillCreationProfileDescriptor(descriptor, account)
}

func checkSkillCreationProfileDescriptor(descriptor *windows.SECURITY_DESCRIPTOR, account *windows.SID) error {
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !(owner.Equals(account) || owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
		return errors.New("the Windows account profile has an unexpected owner")
	}
	return checkWriteACL(descriptor, account)
}
