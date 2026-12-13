//go:build windows

package setupfs

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// SupportedSymlink reports whether path/info describes an ordinary Windows
// symbolic link (IO_REPARSE_TAG_SYMLINK) rather than a junction or other
// reparse point.
func SupportedSymlink(path string, info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	if _, ok := info.Sys().(*syscall.Win32FileAttributeData); !ok {
		return false
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return false
	}
	_ = windows.FindClose(handle)
	return data.Reserved0 == windows.IO_REPARSE_TAG_SYMLINK
}

// RestoreSymlink recreates a backed-up Windows symbolic link at path,
// preserving its directory attribute even when target no longer exists.
func RestoreSymlink(target, path string, info os.FileInfo) error {
	// os.Symlink guesses the kind from the target, which may no longer exist.
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	dest, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	var flags uint32
	if attr, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && attr.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		flags = syscall.SYMBOLIC_LINK_FLAG_DIRECTORY
	}
	const allowUnprivilegedCreate = 0x2
	if err := syscall.CreateSymbolicLink(name, dest, flags|allowUnprivilegedCreate); err != nil {
		return syscall.CreateSymbolicLink(name, dest, flags)
	}
	return nil
}
