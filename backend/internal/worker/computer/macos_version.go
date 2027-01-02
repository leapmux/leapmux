package computer

import (
	"fmt"
	"strconv"
	"strings"
)

// macOSVersionProblem returns why the companion cannot run on a version of macOS, or
// "". An unknown version is no problem, because the start of the companion then tells.
func macOSVersionProblem(version string) string {
	major, _, _ := strings.Cut(strings.TrimSpace(version), ".")
	minimum, _, _ := strings.Cut(minimumMacOSVersion, ".")
	installed, err := strconv.Atoi(major)
	needed, neededErr := strconv.Atoi(minimum)
	if err != nil || neededErr != nil || installed >= needed {
		return ""
	}
	return fmt.Sprintf("Computer Use needs macOS %s or later. This Mac has macOS %s.", minimum, strings.TrimSpace(version))
}
