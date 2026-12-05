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
func publishNewDirectory(dir *os.File, leaf string, private bool) (string, error) {
	var sd *windows.SECURITY_DESCRIPTOR
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	if private {
		sddl, err := useronly.DirectorySDDL()
		if err != nil {
			return "", err
		}
		sd, err = windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			return "", err
		}
		access |= windows.READ_CONTROL
	}
	file, err := setupfs.NativeEntryWithSecurity(dir, leaf, access, synchronousEntry|windows.FILE_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH, windows.FILE_CREATE, sd)
	if err != nil {
		return "", err
	}
	id, err := inspectIdentity(file)
	if err == nil && private {
		err = useronly.VerifyOpen(file)
	}
	return id.object, errors.Join(err, file.Close())
}

func renameWindowsEntry(src *os.File, from string, dst *os.File, to string, replace bool, expected string, entryType uint32, checkDirectory func(*os.File) error) error {
	access := uint32(windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	if checkDirectory != nil {
		access |= windows.READ_CONTROL | windows.FILE_LIST_DIRECTORY
	}
	file, err := setupfs.NativeEntry(src, from, access, synchronousEntry|entryType|windows.FILE_WRITE_THROUGH, windows.FILE_OPEN)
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
	if checkDirectory != nil {
		if err := checkDirectory(file); err != nil {
			return err
		}
	}
	return renameWindowsHandle(file, dst, to, replace)
}

func renameWindowsHandle(file, dst *os.File, to string, replace bool) error {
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
	return renameWindowsEntry(src, leaf, recovery, slot, true, expected, windows.FILE_NON_DIRECTORY_FILE, nil)
}
func publishExclusive(src *os.File, from string, dst *os.File, to string) error {
	return renameWindowsEntry(src, from, dst, to, false, "", windows.FILE_NON_DIRECTORY_FILE, nil)
}

func syncDirectoryHandle(*os.File) error {
	// Windows file creation requests write-through. A directory handle cannot
	// be flushed with FlushFileBuffers without volume-level privileges.
	return nil
}
func removePrivateEntry(dir *os.File, name string) error {
	file, err := setupfs.NativeEntry(dir, name, windows.DELETE|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &remove, 1)
}

func stageCommandLink(*os.File, string, string) error {
	return errors.New("installing the CLI on Windows requires a native executable")
}
func checkDirectoryWrite(dir *os.File) (bool, bool, error) {
	// FILE_WRITE_DATA grants FILE_ADD_FILE on a directory.
	return checkDirectoryAccess(dir, windows.FILE_WRITE_DATA)
}

func checkDirectoryAccess(dir *os.File, access uint32) (bool, bool, error) {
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
	child, err := setupfs.NativeEntry(p.dir, p.remaining[0], access|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	defer func() { _ = child.Close() }()
	current, err := inspectIdentity(child)
	if err != nil {
		return false, false, err
	}
	pinned, err := inspectIdentity(dir)
	if err != nil || current != pinned {
		return false, false, errors.Join(ErrReviewChanged, err)
	}
	return true, false, nil
}

func canPublishEntry(parent *inspectedParent) (bool, error) {
	if len(parent.remaining) > 1 {
		// FILE_APPEND_DATA grants FILE_ADD_SUBDIRECTORY on a directory.
		writable, _, err := checkDirectoryAccess(parent.dir, windows.FILE_APPEND_DATA)
		return writable, err
	}
	writable, _, err := checkDirectoryWrite(parent.dir)
	if err != nil || !writable {
		return false, err
	}
	writable, err = windowsLeafModeAllowsWrite(parent)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil || !writable {
		return false, err
	}
	// Capture opens the original with DELETE access. Check the same access
	// without changing the entry when a replacement already exists.
	entry, err := setupfs.NativeEntry(parent.dir, parent.remaining[0], windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE, windows.FILE_OPEN)
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return false, nil
	case errors.Is(err, os.ErrNotExist), isSetupSharingViolation(err):
		// An editor's sharing lock can clear before Apply. The writer
		// rechecks the entry and retries according to the sharing policy.
		return true, nil
	case err != nil:
		return false, err
	default:
		return true, entry.Close()
	}
}

func publicationVolume(dir *os.File) (string, error) {
	if !localSkillVolume(dir) {
		return "", nil
	}
	var filesystem [16]uint16
	var flags uint32
	if err := windows.GetVolumeInformationByHandle(windows.Handle(dir.Fd()), nil, 0, nil, nil, &flags, &filesystem[0], uint32(len(filesystem))); err != nil {
		return "", err
	}
	if windows.UTF16ToString(filesystem[:]) != "NTFS" || flags&windows.FILE_READ_ONLY_VOLUME != 0 {
		return "", nil
	}
	id, err := inspectIdentity(dir)
	return filesystemVolume(id.object), err
}

func recoverySlotIdentity(dir *os.File, leaf string) (fileIdentity, error) {
	file, err := setupfs.OpenEntry(dir, leaf, false)
	if err != nil {
		return fileIdentity{}, err
	}
	defer func() { _ = file.Close() }()
	return inspectIdentity(file)
}

func isSetupSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func publishDirectoryExclusive(dir *os.File, from, to, expected string, check func(*os.File) error) error {
	return renameWindowsEntry(dir, from, dir, to, false, expected, windows.FILE_DIRECTORY_FILE, check)
}
