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
	if (info.CreationTime.HighDateTime | info.CreationTime.LowDateTime) == 0 {
		return Identity{}, errors.New("the volume does not provide a durable object identity")
	}
	return Identity{Object: fmt.Sprintf("%d/%d/%d/%d/%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime), Links: uint64(info.NumberOfLinks)}, nil
}
