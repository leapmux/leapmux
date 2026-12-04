package developertools

import (
	"errors"
	"fmt"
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
	return windowsMetadataFromStat(file, info)
}

func windowsMetadataFromStat(file *os.File, info os.FileInfo) (backupMetadata, error) {
	sddl, err := storedFileAccess(file)
	if err != nil {
		return backupMetadata{}, err
	}
	return backupMetadata{Mode: uint32(info.Mode().Perm()), ModifiedNanos: info.ModTime().UnixNano(), Security: []byte(sddl)}, nil
}

var (
	ntdll                 = windows.NewLazySystemDLL("ntdll.dll")
	ntQuerySecurityObject = ntdll.NewProc("NtQuerySecurityObject")
	ntSetSecurityObject   = ntdll.NewProc("NtSetSecurityObject")
)

// GetSecurityInfo with SE_FILE_OBJECT can attribute inherited entries to the
// current parent. The journal compares the descriptor on the same open object
// as it moves between the reviewed directory and private recovery.
func storedFileAccess(file *os.File) (string, error) {
	const maxDescriptorBytes = 1 << 20
	handle := windows.Handle(file.Fd())
	defer runtime.KeepAlive(file)
	size := uint32(256)
	for {
		// A native self-relative descriptor requires an aligned buffer.
		words := make([]uint64, (size+7)/8)
		var needed uint32
		ptr := unsafe.Pointer(&words[0])
		result, _, _ := ntQuerySecurityObject.Call(uintptr(handle), uintptr(accessInformation), uintptr(ptr), uintptr(size), uintptr(unsafe.Pointer(&needed)))
		status := windows.NTStatus(result)
		if status == windows.STATUS_BUFFER_TOO_SMALL || status == windows.STATUS_BUFFER_OVERFLOW {
			if needed <= size || needed > maxDescriptorBytes {
				return "", errors.New("invalid file security descriptor size")
			}
			size = needed
			continue
		}
		if status != 0 {
			return "", status.Errno()
		}
		descriptor := (*windows.SECURITY_DESCRIPTOR)(ptr)
		if !descriptor.IsValid() || descriptor.Length() > size {
			return "", errors.New("invalid stored file security descriptor")
		}
		sddl := descriptor.String()
		runtime.KeepAlive(words)
		if sddl == "" {
			return "", errors.New("the file has no readable security descriptor")
		}
		return sddl, nil
	}
}

func copyAccessMetadata(_, target *os.File, m backupMetadata) error {
	return setWindowsAccessMetadata(target, m, accessInformation)
}

func setWindowsAccessMetadata(target *os.File, m backupMetadata, information windows.SECURITY_INFORMATION) error {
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
	if information == windows.DACL_SECURITY_INFORMATION &&
		control&(windows.SE_DACL_PROTECTED|windows.SE_DACL_AUTO_INHERITED) == windows.SE_DACL_AUTO_INHERITED {
		// The stored auto-inherited flag describes the result. Ask Windows
		// to restore that inheritance on this same file using the reviewed
		// access list. The caller checks the complete descriptor afterward.
		acl, _, err := sd.DACL()
		if err != nil {
			return err
		}
		if acl == nil {
			return errors.New("the reviewed file has no inheritable access list")
		}
		return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT,
			information|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		if err := protectStagedDACL(handle); err != nil {
			return err
		}
	}
	// Pass the complete descriptor so NTFS receives the inheritance control
	// bits and ACE flags. SetSecurityInfo accepts the DACL and SIDs separately.
	status, _, _ := ntSetSecurityObject.Call(uintptr(handle), uintptr(information), uintptr(unsafe.Pointer(sd)))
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

func checkProfileOwnership(file *os.File) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("cannot read the owner and access rules: %w", err)
	}
	return checkProfileDescriptor(sd)
}

func checkProfileDescriptor(sd *windows.SECURITY_DESCRIPTOR) error {
	owned, err := useronly.DescriptorOwnedByCurrentUser(sd)
	if err != nil {
		return err
	}
	if !owned {
		owner, _, err := sd.Owner()
		if err != nil {
			return fmt.Errorf("cannot identify the owner: %w", err)
		}
		if privilegedSID(owner) {
			return errors.New("Windows reports a system or administrator owner outside this account's accepted owners")
		}
		return errors.New("the owner differs from the current account and its default owner")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("cannot identify the current account: %w", err)
	}
	return checkWriteACL(sd, user.User.Sid)
}
