//go:build !windows

package devtools

import (
	"errors"
	"os"

	"github.com/leapmux/leapmux/internal/setupfs"
)

func inspectCLISource(source string) (token string, available bool, unavailableReason string) {
	if !regularCommand(source) {
		return "", false, temporaryCLILocationReason
	}
	if !commandIsExecutable(source) {
		return "", false, "Restore execute permission on " + source + " or reinstall LeapMux."
	}
	return "", true, ""
}

func isUnexecutableManagedConflict(dest, source string, sourceAvailable bool) bool {
	return !sourceAvailable && sameTargetFile(dest, source)
}

func inspectManagedDestination(st *cliSpellingStatus, info os.FileInfo, entry ManagedCLIEntry, recorded bool, source, _ string) (handled bool, problem string) {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(st.dest)
		if err != nil {
			return true, cliUnreadableProblem
		}
		if recorded && entry.LinkTarget == target {
			st.owned = entry
			st.command.State = cliCurrent
			if !commandIsExecutable(st.dest) || source != "" && !samePath(source, target) {
				st.command.State = cliOutdated
			}
			return true, ""
		}
		return false, ""
	}
	f, err := setupfs.OpenRegularFile(st.dest)
	if err != nil {
		return true, cliUnreadableProblem
	}
	_ = f.Close()
	return false, ""
}

func ownsCommand(entry ManagedCLIEntry) (bool, error) {
	info, err := os.Lstat(entry.Path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 || entry.LinkTarget == "" {
		return false, err
	}
	target, err := os.Readlink(entry.Path)
	return target == entry.LinkTarget, err
}

func removeCLIBinary(entry ManagedCLIEntry) (*ManagedCLIEntry, error) {
	err := os.Remove(entry.Path)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return nil, err
}

func restoreLockedCLI([]ManagedCLIEntry, []ManagedCLIEntry) ([]string, error) { return nil, nil }

func cleanupRetiredCLI(string, []ManagedCLIEntry, *AccountState) bool { return false }
