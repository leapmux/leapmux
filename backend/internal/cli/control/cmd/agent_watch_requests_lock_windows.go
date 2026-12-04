package cmd

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

func requestWatcherLockDir(_ string) (string, error) {
	path, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", err
	}
	return filepath.Join(path, "LeapMux", "Control"), nil
}
