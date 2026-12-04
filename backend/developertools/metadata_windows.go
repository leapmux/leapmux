package developertools

import (
	"errors"
	"os"
	"runtime"
	"unsafe"

	"github.com/leapmux/leapmux/util/useronly"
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

var ntSetSecurityObject = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSetSecurityObject")

func copyAccessMetadata(_, target *os.File, m backupMetadata) error {
	sd, err := windows.SecurityDescriptorFromString(string(m.Security))
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PRESENT == 0 {
		return errors.New("the reviewed file has no access list")
	}
	handle := windows.Handle(target.Fd())
	defer runtime.KeepAlive(target)
	if control&windows.SE_DACL_PROTECTED == 0 {
		if err := protectStagedDACL(handle); err != nil {
			return err
		}
	}
	// Pass the complete descriptor so NTFS receives the inheritance control
	// bits and ACE flags. SetSecurityInfo accepts the DACL and SIDs separately.
	status, _, _ := ntSetSecurityObject.Call(uintptr(handle), uintptr(accessInformation), uintptr(unsafe.Pointer(sd)))
	runtime.KeepAlive(sd)
	if status != 0 {
		return windows.NTStatus(status).Errno()
	}
	return nil
}

func protectStagedDACL(handle windows.Handle) error {
	current, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := current.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED != 0 {
		return nil
	}
	acl, _, err := current.DACL()
	if err != nil {
		return err
	}
	if acl == nil {
		return errors.New("the staged file has no private access list")
	}
	// When both DACLs are unprotected, Windows preserves the inherited ACEs
	// from the recovery directory. A protected target lets the next update
	// copy the reviewed inherited ACEs from the source.
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func ownedProfileDirectory(file *os.File) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	return ownedProfileDescriptor(sd)
}

func ownedProfileDescriptor(sd *windows.SECURITY_DESCRIPTOR) bool {
	owned, err := useronly.DescriptorOwnedByCurrentUser(sd)
	if err != nil || !owned {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && trustedWriteACL(sd, user.User.Sid)
}
