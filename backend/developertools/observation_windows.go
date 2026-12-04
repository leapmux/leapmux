package developertools

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/leapmux/leapmux/internal/setupfs"

	"golang.org/x/sys/windows"
)

func localSkillVolume(dir *os.File) bool {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(dir.Name()) + "\\")
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_FIXED
}
func filesystemVolume(id string) string { v, _, _ := strings.Cut(id, "/"); return v }

func canWriteProfileEntry(parent *os.File, leaf string) bool {
	f, err := setupfs.NativeEntry(parent, leaf, windows.FILE_WRITE_DATA|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE, windows.FILE_OPEN)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil &&
		info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY == 0
}

func startupEntryNameRule(dir *os.File) entryNameRule {
	var flags uint32
	err := windows.GetFileInformationByHandleEx(windows.Handle(dir.Fd()), windows.FileCaseSensitiveInfo, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	if err == nil && flags&1 != 0 {
		return entryNamesExact
	}
	return entryNamesFolded
}
