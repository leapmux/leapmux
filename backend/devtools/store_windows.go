package devtools

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func supportedSkillLink(path string, info os.FileInfo) bool {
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

func restoreSkillLink(target, path string, info os.FileInfo) error {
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
	if info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		flags = syscall.SYMBOLIC_LINK_FLAG_DIRECTORY
	}
	const allowUnprivilegedCreate = 0x2
	if err := syscall.CreateSymbolicLink(name, dest, flags|allowUnprivilegedCreate); err != nil {
		return syscall.CreateSymbolicLink(name, dest, flags)
	}
	return nil
}
