package developertools

import (
	"os"
	"path/filepath"
)

type skillCreationProfile struct {
	home, accountID string
	checkHome       func(*os.File) error
}

func pathBelow(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)
	return err == nil && relative != "." && filepath.IsLocal(relative)
}

func skillDirectoryAccessFingerprint(access string) string {
	return digestParts("windows-skill-directory-access-v1", access)
}
