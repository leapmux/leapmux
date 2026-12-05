package developertools

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	skillSecurityDLL     = windows.NewLazySystemDLL("advapi32.dll")
	createSkillSecurity  = skillSecurityDLL.NewProc("CreatePrivateObjectSecurityEx")
	destroySkillSecurity = skillSecurityDLL.NewProc("DestroyPrivateObjectSecurity")
)

// windowsSkillChildNeedsPrivate predicts the child's DACL below a reviewed
// parent. The creator still verifies the held child's actual access rules.
func windowsSkillChildNeedsPrivate(parent *os.File, directory bool) (bool, error) {
	access, err := storedFileAccess(parent)
	if err != nil {
		return false, err
	}
	return windowsSkillInheritedAccessNeedsPrivate(access, directory)
}

func windowsSkillInheritedAccessNeedsPrivate(access string, directory bool) (bool, error) {
	parent, err := windows.SecurityDescriptorFromString(access)
	if err != nil {
		return false, err
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer func() { _ = token.Close() }()

	const autoInheritDACL = 1
	const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	mapping := [4]uint32{windows.FILE_GENERIC_READ, windows.FILE_GENERIC_WRITE, windows.FILE_GENERIC_EXECUTE, fileAllAccess}
	var child *windows.SECURITY_DESCRIPTOR
	var container uintptr
	if directory {
		container = 1
	}
	ok, _, callErr := createSkillSecurity.Call(
		uintptr(unsafe.Pointer(parent)), 0, uintptr(unsafe.Pointer(&child)), 0, container,
		autoInheritDACL, uintptr(token), uintptr(unsafe.Pointer(&mapping)),
	)
	runtime.KeepAlive(parent)
	if ok == 0 || child == nil {
		return false, fmt.Errorf("cannot calculate inherited skill access: %w", callErr)
	}
	defer func() { _, _, _ = destroySkillSecurity.Call(uintptr(unsafe.Pointer(&child))) }()
	err = checkProfileDescriptor(child)
	if errors.Is(err, errWindowsACLForeignWriter) {
		return true, nil
	}
	return false, err
}

// windowsSkillPublicationObjectAccess checks the ACL and journaled identity
// on the same open object.
func windowsSkillPublicationObjectAccess(file *os.File, expectedObjectID string) (string, error) {
	identity, err := inspectIdentity(file)
	if err != nil || expectedObjectID == "" || identity.object != expectedObjectID {
		return "", errors.Join(ErrReviewChanged, err)
	}
	access, err := storedFileAccess(file)
	if err != nil {
		return "", err
	}
	return access, checkWindowsSkillPublicationAccess(access)
}

// checkWindowsSkillPublicationAccess also checks the saved descriptor before
// restoring it. A private stage says nothing about those destination rules.
func checkWindowsSkillPublicationAccess(access string) error {
	descriptor, err := windows.SecurityDescriptorFromString(access)
	if err != nil {
		return fmt.Errorf("cannot read the skill object's owner and access rules: %w", err)
	}
	return checkProfileDescriptor(descriptor)
}
