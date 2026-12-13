package setupfs

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrWindowsLinkCountMismatch indicates that an inspected file lacks exactly one link.
var ErrWindowsLinkCountMismatch = errors.New("the command must have exactly one link")

// InspectIdentity reads a durable identity from the open file handle.
func InspectIdentity(f *os.File) (Identity, error) {
	info, fs, err := fileSystemInfo(f)
	if err != nil {
		return Identity{}, err
	}
	return windowsIdentity(info, fs)
}

func fileSystemInfo(f *os.File) (windows.ByHandleFileInformation, string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		runtime.KeepAlive(f)
		return info, "", err
	}
	var filesystem [32]uint16
	err := windows.GetVolumeInformationByHandle(windows.Handle(f.Fd()), nil, 0, nil, nil, nil, &filesystem[0], uint32(len(filesystem)))
	runtime.KeepAlive(f)
	if err != nil {
		return info, "", err
	}
	return info, windows.UTF16ToString(filesystem[:]), nil
}

func windowsIdentity(info windows.ByHandleFileInformation, filesystem string) (Identity, error) {
	if info.FileIndexHigh == 0 && info.FileIndexLow == 0 {
		return Identity{}, errors.New("the volume did not identify the open file")
	}
	if filesystem == "NTFS" {
		// The NTFS file reference includes the record's reuse sequence.
		// A rename can inherit the creation time of the previous destination.
		return Identity{Object: fmt.Sprintf("%d/%d/%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), Links: uint64(info.NumberOfLinks)}, nil
	}
	if (info.CreationTime.HighDateTime | info.CreationTime.LowDateTime) == 0 {
		return Identity{}, errors.New("the volume does not provide a durable object identity")
	}
	return Identity{Object: fmt.Sprintf("%d/%d/%d/%d/%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime), Links: uint64(info.NumberOfLinks)}, nil
}

// VerifiedWindowsIdentity requires an unambiguous identity for a single command file.
func VerifiedWindowsIdentity(f *os.File) (Identity, error) {
	info, fs, err := fileSystemInfo(f)
	if err != nil {
		return Identity{}, err
	}
	if info.NumberOfLinks != 1 {
		return Identity{}, ErrWindowsLinkCountMismatch
	}
	switch fs {
	case "NTFS":
		return windowsIdentity(info, fs)
	case "ReFS":
		// FILE_ID_INFO holds a 64-bit volume number followed by FILE_ID_128.
		var id struct {
			Volume uint64
			File   [16]byte
		}
		err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id)))
		runtime.KeepAlive(f)
		if err != nil {
			return Identity{}, err
		}
		return refsIdentity(id.Volume, id.File)
	default:
		return Identity{}, ErrWindowsIdentityUnsupported
	}
}

func refsIdentity(volume uint64, id [16]byte) (Identity, error) {
	if id == [16]byte{} {
		return Identity{}, errors.New("the volume did not identify the open file")
	}
	return Identity{Object: fmt.Sprintf("%d/%x", volume, id), Links: 1}, nil
}
