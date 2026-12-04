package setupfs

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// InspectIdentity reads a durable identity from the open file handle.
func InspectIdentity(f *os.File) (Identity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return Identity{}, err
	}
	var filesystem [32]uint16
	err := windows.GetVolumeInformationByHandle(windows.Handle(f.Fd()), nil, 0, nil, nil, nil, &filesystem[0], uint32(len(filesystem)))
	if err != nil {
		return Identity{}, err
	}
	return windowsIdentity(info, windows.UTF16ToString(filesystem[:]))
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
