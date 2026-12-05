//go:build !windows

package developertools

import "os"

func windowsSkillChildNeedsPrivate(*os.File, bool) (bool, error) { return false, ErrReviewChanged }

func windowsSkillPublicationObjectAccess(*os.File, string) (string, error) {
	return "", ErrReviewChanged
}
