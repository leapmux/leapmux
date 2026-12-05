package developertools

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errWindowsACLForeignWriter = errors.New("the access rules allow another account or group to write")

func privilegedSID(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	return sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" // TrustedInstaller
}

func systemObjectTrusted(file *os.File, _ os.FileInfo) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || !privilegedSID(owner) {
		return false
	}
	return checkWriteACL(sd, nil) == nil
}

func checkWriteACL(sd *windows.SECURITY_DESCRIPTOR, account *windows.SID) error {
	acl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("cannot read access rules: %w", err)
	}
	if acl == nil {
		return errors.New("the access rules allow unrestricted writes")
	}
	// FILE_DELETE_CHILD lets a directory principal replace an otherwise protected child.
	const fileDeleteChild = 0x0040
	const writeAccess = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.DELETE |
		windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | fileDeleteChild
	for index := uint32(0); index < uint32(acl.AceCount); index++ {
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, index, &entry); err != nil {
			return fmt.Errorf("cannot read an access rule: %w", err)
		}
		if entry.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || entry.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("setup cannot verify an access rule on this object")
		}
		sid := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if entry.Mask&writeAccess != 0 && !privilegedSID(sid) && (account == nil || !sid.Equals(account)) {
			return errWindowsACLForeignWriter
		}
	}
	return nil
}
