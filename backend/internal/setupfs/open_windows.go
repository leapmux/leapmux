package setupfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func OpenEntry(parent *os.File, name string, directory bool) (*os.File, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsRune(name, ':') {
		return nil, errors.New("invalid setup entry")
	}
	access := uint32(windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if directory {
		access |= windows.FILE_TRAVERSE | windows.FILE_LIST_DIRECTORY
		options |= windows.FILE_DIRECTORY_FILE
	} else {
		access |= windows.FILE_READ_DATA
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	return NativeEntry(parent, name, access, options, windows.FILE_OPEN)
}

func NativeEntry(parent *os.File, name string, access, options, disposition uint32) (*os.File, error) {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || strings.ContainsRune(name, ':') {
		return nil, errors.New("invalid setup entry")
	}
	return NativeEntryWithSecurity(parent, name, access, options, disposition, nil)
}

func NativeEntryWithSecurity(parent *os.File, name string, access, options, disposition uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	return nativeEntry(parent, name, access, options, disposition, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, sd)
}

// OpenExclusiveRegular opens or creates a handle that excludes data readers,
// other writers and deletion while the caller verifies and writes the file.
func OpenExclusiveRegular(parent *os.File, name string, access, disposition uint32) (*os.File, error) {
	return OpenExclusiveRegularWithSecurity(parent, name, access, disposition, nil)
}

// OpenExclusiveRegularWithSecurity applies the supplied descriptor on creation
// while keeping the same exclusive sharing and no-follow semantics.
func OpenExclusiveRegularWithSecurity(parent *os.File, name string, access, disposition uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	const options = windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_NON_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH
	return nativeEntry(parent, name, access|windows.SYNCHRONIZE, options, disposition, 0, sd)
}

func nativeEntry(parent *os.File, name string, access, options, disposition, sharing uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	if !validName(name) || strings.ContainsRune(name, ':') {
		return nil, errors.New("invalid file name below the reviewed directory")
	}
	unicode, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: unicode, Attributes: windows.OBJ_DONT_REPARSE, SecurityDescriptor: sd}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	path := filepath.Join(parent.Name(), name)
	// Every returned handle is inspected for reparse points below. A caller
	// checking only write or delete access still needs to read the attributes.
	access |= windows.FILE_READ_ATTRIBUTES
	err = windows.NtCreateFile(&handle, access, &oa, &status, nil, 0, sharing, disposition, options, 0, 0)
	if err != nil {
		if nt, ok := err.(windows.NTStatus); ok {
			err = nt.Errno()
		}
		return nil, &os.PathError{Op: "inspect entry", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(handle)
		return nil, errors.New("the setup path contains a reparse point")
	}
	return os.NewFile(uintptr(handle), path), nil
}
