//go:build !darwin && !linux && !windows

package developertools

import (
	"errors"
	"os"
)

var errManualSetup = errors.New("this filesystem needs manual setup")

func createRegularEntry(*os.File, string, os.FileMode) (*os.File, error) { return nil, errManualSetup }
func publishNewDirectory(*os.File, string, bool) (string, error)         { return "", errManualSetup }
func captureEntry(*os.File, string, *os.File, string, string) error      { return errManualSetup }
func publishExclusive(*os.File, string, *os.File, string) error          { return errManualSetup }
func syncDirectoryHandle(*os.File) error                                 { return errManualSetup }
func removePrivateEntry(*os.File, string) error                          { return errManualSetup }

func stageCommandLink(*os.File, string, string) error  { return errManualSetup }
func checkDirectoryWrite(*os.File) (bool, bool, error) { return false, false, errManualSetup }
func canPublishEntry(*inspectedParent) (bool, error)   { return false, errManualSetup }

func publicationVolume(*os.File) (string, error) { return "", errManualSetup }
func recoverySlotIdentity(*os.File, string) (fileIdentity, error) {
	return fileIdentity{}, errManualSetup
}
func isSetupSharingViolation(error) bool { return false }

func publishDirectoryExclusive(dir *os.File, from, to, _ string, _ func(*os.File) error) error {
	return publishExclusive(dir, from, dir, to)
}
