package developertools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func inspectIdentity(f *os.File) (fileIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return fileIdentity{}, err
	}
	if (info.CreationTime.HighDateTime | info.CreationTime.LowDateTime) == 0 {
		return fileIdentity{}, errors.New("the volume does not provide a durable object identity")
	}
	return fileIdentity{object: fmt.Sprintf("%d/%d/%d/%d/%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime), links: uint64(info.NumberOfLinks)}, nil
}
func localSkillVolume(dir *os.File) bool {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(dir.Name()) + "\\")
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_FIXED
}
func filesystemVolume(id string) string { v, _, _ := strings.Cut(id, "/"); return v }
