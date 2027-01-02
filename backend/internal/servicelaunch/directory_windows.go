//go:build windows

package servicelaunch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

var (
	errDrive         = errors.New("choose a local drive for Windows startup. A network share, mapped drive or substituted drive cannot hold the service files")
	errOpenData      = errors.New("could not open the data directory as the requesting user")
	errChangedData   = errors.New("could not verify the original data directory. Check for a junction or a moved directory")
	errStateLocation = errors.New("could not verify the location of the service specification")
)

// Query the local DOS device table only. Never resolve a network or
// device path on behalf of the caller.
func localServicePath(path string) bool {
	if len(path) < 3 || path[1] != ':' || path[2] != '\\' || !filepath.IsAbs(path) ||
		filepath.Clean(path) != path || strings.ContainsAny(path[2:], ":\x00\r\n\"") {
		return false
	}
	name, err := windows.UTF16PtrFromString(path[:2])
	if err != nil {
		return false
	}
	buf := make([]uint16, 32768)
	n, err := windows.QueryDosDevice(name, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return false
	}
	return strings.HasPrefix(windows.UTF16ToString(buf[:n]), "\\Device\\HarddiskVolume")
}

func (op nativeOperation) removal() bool {
	return op == nativeRemoveTask || op == nativeRemoveService
}

// Open before UAC, without delete sharing. The caller keeps the handle until
// the native operation ends. The requesting process checks the normalized path.
func holdDataDirectory(path string) (*os.File, error) {
	if !localServicePath(path) {
		return nil, errDrive
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errOpenData
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES|windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open data directory", Path: path, Err: err}
	}
	if err := verifyDirectoryName(h, path, 0); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// The pipe peer and process creation time identify the source. Take only a
// copy of the already open object, with no extra rights or inheritance.
func parentDirectory(pid uint32, started uint64, source windows.Handle) (windows.Handle, error) {
	process, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, errOpenData
	}
	defer func() { _ = windows.CloseHandle(process) }()
	created, err := windowsProcessCreation(process)
	if err != nil || created != started {
		return 0, errChangedData
	}
	var h windows.Handle
	if err := windows.DuplicateHandle(process, source, windows.CurrentProcess(), &h, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return 0, errOpenData
	}
	return h, nil
}

// FILE_NAME_OPENED avoids the per-component network lookups that the
// normalized name may require. The helper never opens the supplied path.
func verifyDataDirectory(h windows.Handle, path string) error {
	const fileNameOpened = 8
	return verifyDirectoryName(h, path, fileNameOpened)
}

func verifyDirectoryName(h windows.Handle, path string, flags uint32) error {
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return errChangedData
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), flags)
	if err != nil || n == 0 || int(n) >= len(buf) {
		return errChangedData
	}
	final := windows.UTF16ToString(buf[:n])
	final = strings.TrimPrefix(final, "\\\\?\\")
	if !localServicePath(final) {
		return errDrive
	}
	if final != path {
		return errChangedData
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return errChangedData
	}
	return nil
}
