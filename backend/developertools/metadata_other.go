//go:build !darwin && !linux && !windows

package developertools

import "os"

func readMetadata(*os.File) (backupMetadata, error)               { return backupMetadata{}, errManualSetup }
func copyAccessMetadata(*os.File, *os.File, backupMetadata) error { return errManualSetup }
func ownedProfileDirectory(*os.File) bool                         { return false }
