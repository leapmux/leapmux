//go:build unix

package gitutil

import (
	"os"
	"syscall"
)

func crossesGitDiscoveryFilesystem(start os.FileInfo, parent string) (bool, error) {
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return false, err
	}
	startDevice, startOK := start.Sys().(*syscall.Stat_t)
	parentDevice, parentOK := parentInfo.Sys().(*syscall.Stat_t)
	return startOK && parentOK && startDevice.Dev != parentDevice.Dev, nil
}
