//go:build !darwin && !linux && !windows

package developertools

import (
	"errors"
	"os"
)

var errManualSetup = errors.New("this filesystem needs manual setup")

func createRegularEntry(*os.File, string, os.FileMode) (*os.File, error) { return nil, errManualSetup }
func createDirectoryEntry(*os.File, string) error                        { return errManualSetup }
func captureEntry(*os.File, string, *os.File, string, string) error      { return errManualSetup }
func publishExclusive(*os.File, string, *os.File, string) error          { return errManualSetup }
func createPrivateDirectory(*os.File, string) error                      { return errManualSetup }
func syncDirectoryHandle(*os.File) error                                 { return errManualSetup }
func removePrivateEntry(*os.File, string) error                          { return errManualSetup }

func stageCommandLink(*os.File, string, string) error  { return errManualSetup }
func checkDirectoryWrite(*os.File) (bool, bool, error) { return false, false, errManualSetup }
