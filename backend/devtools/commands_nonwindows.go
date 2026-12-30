//go:build !windows

package devtools

import (
	"errors"
	"os"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/version"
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

// Desktop and a standalone Worker can ship the same CLI at different paths.
// Go omits linker flags under -trimpath. Compare the module version and the
// embedded revision, since development builds share a version across commits.
func sameCLIBuild(source, target string) bool {
	if sameTargetFile(source, target) {
		return true
	}
	installed := cliIdentity(target)
	return installed.Version != "" && installed.SameSource(cliIdentity(source))
}

func cliIdentity(path string) version.Identity {
	info := cliBuildInfo(path)
	if info == nil {
		return version.Identity{}
	}
	id := version.Identity{Version: info.Main.Version}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			id.CommitHash = setting.Value
		case "vcs.modified":
			id.IsDirty = setting.Value == "true"
		}
	}
	if id.CommitHash == "" && (id.Version == "(devel)" || version.IsDevVersion(id.Version)) {
		return version.Identity{}
	}
	return id
}

func inspectManagedDestination(st *cliSpellingStatus, info os.FileInfo, entry ManagedCLIEntry, recorded bool, source, _ string) (handled bool, problem string) {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(st.dest)
		if err != nil {
			return true, cliUnreadableProblem
		}
		if !recorded || entry.LinkTarget != target {
			return false, ""
		}
		st.owned = entry
		st.command.State = cliOutdated
		if st.command.Command == "lmx" {
			if st.followsSibling() && usableLeapMuxCommand(st.dest, source) {
				st.command.State = cliCurrent
			}
		} else if commandIsExecutable(st.dest) && (source == "" || sameCLIBuild(source, target)) {
			st.command.State = cliCurrent
		}
		return true, ""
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
