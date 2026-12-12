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

func openFileNoFollow(path string) (*os.File, error) {
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	return OpenEntry(parent, filepath.Base(path), false)
}

func NativeEntry(parent *os.File, name string, access, options, disposition uint32) (*os.File, error) {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || strings.ContainsRune(name, ':') {
		return nil, errors.New("invalid setup entry")
	}
	return nativeEntry(parent, name, access, options, disposition, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
}

func nativeEntry(parent *os.File, name string, access, options, disposition, sharing uint32) (*os.File, error) {
	if !validName(name) || strings.ContainsRune(name, ':') {
		return nil, errors.New("invalid file name below the reviewed directory")
	}
	unicode, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: unicode, Attributes: windows.OBJ_DONT_REPARSE}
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
