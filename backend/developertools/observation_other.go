//go:build !darwin && !linux && !windows

package developertools

import (
	"errors"
	"os"
)

func inspectIdentity(*os.File) (fileIdentity, error) {
	return fileIdentity{}, errors.New("the operating system does not provide setup file identities")
}
func localSkillVolume(*os.File) bool { return false }
func filesystemVolume(string) string { return "" }
