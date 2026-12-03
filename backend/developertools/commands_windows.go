package developertools

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"golang.org/x/sys/windows"
)

const synchronousEntry = windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT

func createRegularEntry(dir *os.File, leaf string, _ os.FileMode) (*os.File, error) {
	return setupfs.NativeEntry(dir, leaf, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.WRITE_DAC|windows.WRITE_OWNER|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH, windows.FILE_CREATE)
}
func createDirectoryEntry(dir *os.File, leaf string) error {
	file, err := setupfs.NativeEntry(dir, leaf, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE)
	if err != nil {
		return err
	}
	return file.Close()
}

func renameWindowsEntry(src *os.File, from string, dst *os.File, to string, replace bool, expected string) error {
	file, err := setupfs.NativeEntry(src, from, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if expected != "" {
		id, err := inspectIdentity(file)
		if err != nil {
			return err
		}
		if id.object != expected {
			return ErrReviewChanged
		}
	}
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(to) || filepath.Base(to) != to {
		return errors.New("invalid publication name")
	}
	// FILE_RENAME_INFORMATION stores a variable-length UTF-16 name after its
	// fixed header. RootDirectory is the reviewed destination handle.
	type renameInformation struct {
		replace uint32
		root    windows.Handle
		length  uint32
		first   uint16
	}
	offset := int(unsafe.Offsetof(renameInformation{}.first))
	size := offset + 2*len(name)
	buffer := make([]byte, size)
	info := (*renameInformation)(unsafe.Pointer(&buffer[0]))
	info.root = windows.Handle(dst.Fd())
	info.length = uint32(2 * (len(name) - 1))
	if replace {
		info.replace = 1
	}
	copy(unsafe.Slice(&info.first, len(name)), name)
	err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{}, &buffer[0], uint32(size), windows.FileRenameInformation)
	if nt, ok := err.(windows.NTStatus); ok {
		return nt.Errno()
	}
	return err
}
func captureEntry(src *os.File, leaf string, recovery *os.File, slot, expected string) error {
	return renameWindowsEntry(src, leaf, recovery, slot, true, expected)
}
func publishExclusive(src *os.File, from string, dst *os.File, to string) error {
	return renameWindowsEntry(src, from, dst, to, false, "")
}

func createPrivateDirectory(dir *os.File, leaf string) error {
	sddl, err := useronly.DirectorySDDL()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	file, err := setupfs.NativeEntryWithSecurity(dir, leaf, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, sd)
	if err != nil {
		return err
	}
	return file.Close()
}

func syncDirectoryHandle(*os.File) error {
	// Windows file creation requests write-through. A directory handle cannot
	// be flushed with FlushFileBuffers without volume-level privileges.
	return nil
}
func removePrivateEntry(dir *os.File, name string) error {
	file, err := setupfs.NativeEntry(dir, name, windows.DELETE|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &remove, 1)
}

func stageCommandLink(*os.File, string, string) error {
	return errors.New("Windows CLI installation requires a native executable")
}
func checkDirectoryWrite(dir *os.File) (bool, bool, error) {
	p, err := inspectParent(dir.Name())
	if err != nil {
		return false, false, err
	}
	defer p.close()
	if len(p.remaining) != 1 {
		return false, false, ErrReviewChanged
	}
	var flags uint32
	if err := windows.GetVolumeInformationByHandle(windows.Handle(dir.Fd()), nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return false, false, err
	}
	if flags&windows.FILE_READ_ONLY_VOLUME != 0 {
		return false, true, nil
	}
	child, err := setupfs.NativeEntry(p.dir, p.remaining[0], windows.FILE_WRITE_DATA|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, false, child.Close()
}
