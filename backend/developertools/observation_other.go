//go:build !darwin && !linux && !windows

package developertools

import (
	"os"
)

func localSkillVolume(*os.File) bool { return false }
func filesystemVolume(string) string { return "" }

func startupEntryNameRule(_ *os.File) entryNameRule  { return entryNamesExact }
func canWriteProfileEntry(_ *os.File, _ string) bool { return false }
