package developertools

import (
	"os"
	"path/filepath"
)

type skillCreationProfile struct {
	home, accountID string
	checkDirectory  func(*os.File) error
}

func pathBelow(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)
	return err == nil && relative != "." && filepath.IsLocal(relative)
}
