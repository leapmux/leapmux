package developertools

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

const accessInformation = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION

func readMetadata(file *os.File) (backupMetadata, error) {
	info, err := file.Stat()
	if err != nil {
		return backupMetadata{}, err
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, accessInformation)
	if err != nil {
		return backupMetadata{}, err
	}
	sddl := sd.String()
	if sddl == "" {
		return backupMetadata{}, errors.New("the file has no readable security descriptor")
	}
	return backupMetadata{Mode: uint32(info.Mode().Perm()), ModifiedNanos: info.ModTime().UnixNano(), Security: []byte(sddl)}, nil
}
func copyAccessMetadata(_, target *os.File, m backupMetadata) error {
	sd, err := windows.SecurityDescriptorFromString(string(m.Security))
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	group, _, err := sd.Group()
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	flags := windows.SECURITY_INFORMATION(accessInformation)
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	return windows.SetSecurityInfo(windows.Handle(target.Fd()), windows.SE_FILE_OBJECT, flags, owner, group, acl, nil)
}

func ownedProfileDirectory(file *os.File) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !owner.Equals(user.User.Sid) {
		return false
	}
	return trustedWriteACL(sd, user.User.Sid)
}
