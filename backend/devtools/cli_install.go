package devtools

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

var cliSpellings = []string{"leapmux", "lmx"}

func userCommandDir(a Account) string {
	if runtime.GOOS == "windows" {
		return joinUnder(a.DataRoot, "bin")
	}
	return joinUnder(a.Home, ".local", "bin")
}

func cliNoteID(a Account, kind pb.SetupNoteKind, spelling, path string) string {
	return digestParts("terminal", kind.String(), a.destinationID(), canonicalProfileKey(path), spelling)
}

// externalLeapMux reports whether path resolves to a LeapMux CLI executable
// (such as one installed by Homebrew or a system package) by inspecting its
// embedded Go build info without executing it.
func externalLeapMux(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !commandIsExecutable(resolved) {
		return false
	}
	root, err := os.OpenRoot(filepath.Dir(resolved))
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	file, err := setupfs.OpenRegular(root, filepath.Base(resolved))
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	build, err := buildinfo.Read(file)
	return err == nil && build.Path == "github.com/leapmux/leapmux/cmd/leapmux"
}

func commandIsExecutable(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	executable, err := exec.LookPath(path)
	if err != nil || !samePath(executable, path) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(executable)
	return err == nil && regularCommand(resolved) && hasCommandExecuteAccess(resolved)
}

func usableLeapMuxCommand(path, source string) bool {
	if sameTargetFile(path, source) {
		return commandIsExecutable(path)
	}
	return externalLeapMux(path)
}

func openImage(path string) (*os.File, error) {
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	f, err := setupfs.OpenEntry(parent, filepath.Base(path), false)
	if err != nil {
		return nil, err
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return f, nil
}

func fileSHA256(path string) (string, error) {
	f, err := openImage(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return imageDigest(f)
}

func imageDigest(f *os.File) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func findManagedCLIEntry(entries []ManagedCLIEntry, path string) (ManagedCLIEntry, bool) {
	for _, entry := range entries {
		if !entry.Retired && samePath(entry.Path, path) {
			return entry, true
		}
	}
	return ManagedCLIEntry{}, false
}

func upsertManagedCLIEntry(entries []ManagedCLIEntry, updated ManagedCLIEntry) []ManagedCLIEntry {
	for i, existing := range entries {
		if !existing.Retired && samePath(existing.Path, updated.Path) {
			entries[i] = updated
			return entries
		}
	}
	return append(entries, updated)
}

func sameTargetFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if samePath(a, b) {
		return true
	}
	fiA, errA := os.Stat(a)
	fiB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fiA, fiB)
}

const (
	cliMissing  = pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_MISSING
	cliOutdated = pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_OUTDATED
	cliCurrent  = pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_CURRENT
	cliExternal = pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_EXTERNAL
	cliConflict = pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_CONFLICT
	infoNote    = pb.SetupNoteSeverity_SETUP_NOTE_SEVERITY_INFO
	warningNote = pb.SetupNoteSeverity_SETUP_NOTE_SEVERITY_WARNING
	errorNote   = pb.SetupNoteSeverity_SETUP_NOTE_SEVERITY_ERROR
)

type cliSpellingStatus struct {
	command *pb.SetupCliCommandStatus
	dest    string
	owned   ManagedCLIEntry
	issue   *pb.SetupNote
}
type cliInspection struct {
	binDir            string
	sourceAvailable   bool
	unavailableReason string
	installedCount    int
	entries           []cliSpellingStatus
	notes             []*pb.SetupNote
	resolvableNotes   map[string]string
}

func (h *Host) inspectCLI(a Account, state AccountState, sp accountSearchPath) cliInspection {
	source := h.cfg.CommandSource
	out := cliInspection{binDir: userCommandDir(a), sourceAvailable: regularCommand(source), resolvableNotes: make(map[string]string)}
	var sourceHash string
	if out.sourceAvailable && runtime.GOOS == "windows" {
		sourceHash, _ = fileSHA256(source)
		out.sourceAvailable = sourceHash != ""
	}
	if !out.sourceAvailable {
		out.unavailableReason = "LeapMux is running from a temporary location. Install LeapMux in a permanent location to enable CLI commands."
	} else if runtime.GOOS != "windows" && !commandIsExecutable(source) {
		out.sourceAvailable = false
		out.unavailableReason = "Restore execute permission on " + source + " or reinstall LeapMux."
	}
	onPath := sp.containsDir(out.binDir)
	writable, err := nearestExistingDirWritable(out.binDir)
	for _, name := range cliSpellings {
		dest := filepath.Join(out.binDir, commandFilename(name))
		cmd := &pb.SetupCliCommandStatus{Command: name, Path: dest}
		st := cliSpellingStatus{dest: dest, command: cmd}
		winner := sp.winningCommand(name, sp.directories, nil)
		if winner != "" {
			cmd.Path = winner
		}
		issuePath := dest
		var problem string
		switch {
		case winner != "" && !sameCommandEntry(winner, dest) && usableLeapMuxCommand(winner, source):
			issuePath, cmd.State = winner, cliExternal
		case sp.commandShadowsDestination(winner, dest, name, onPath):
			issuePath, cmd.State = winner, cliConflict
		default:
			problem = st.inspectDestination(state, source, sourceHash)
		}
		if cmd.State == cliCurrent || cmd.State == cliExternal {
			out.installedCount++
		}
		if cmd.State == cliMissing && winner == "" {
			found := sp.winningCommand(name, sp.discovery, nil)
			if found != "" && !sameCommandEntry(found, dest) && usableLeapMuxCommand(found, source) {
				out.notes = append(out.notes, &pb.SetupNote{Id: cliNoteID(a, pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI, name, found), Kind: pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI, Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Severity: infoNote, Title: name + " is outside PATH", Path: found})
			}
		}
		if cmd.State != cliCurrent && (state.TerminalEnabled || cmd.State == cliExternal || cmd.State == cliConflict) {
			n := &pb.SetupNote{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Path: issuePath, Severity: warningNote}
			switch cmd.State {
			case cliCurrent, pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_UNSPECIFIED:
				continue
			case cliExternal:
				n.Kind, n.Severity = pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI, infoNote
				n.Title = "Using existing " + name
				n.Message = problem
				if n.Message == "" {
					n.Message = "To let LeapMux manage this command, move the standalone copy aside and turn Terminal on again."
				}
			case cliMissing:
				n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_CLI_MISSING, name+" is missing"
			case cliOutdated:
				n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_CLI_OUTDATED, name+" needs an update"
			case cliConflict:
				n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI, "Another program uses "+name
				if issuePath != dest {
					n.Message = "Move the LeapMux folder earlier in PATH or rename the other program. The LeapMux command belongs at " + dest
				} else if runtime.GOOS != "windows" && !out.sourceAvailable && sameTargetFile(dest, source) {
					n.Title = name + " can’t run"
				} else {
					n.Message = "LeapMux will save a backup before replacing this file."
				}
			}
			if cmd.State != cliExternal && issuePath == dest {
				switch {
				case problem != "":
					n.Severity, n.Message = errorNote, problem
				case err != nil || !writable:
					n.Severity, n.Message = errorNote, "Check the permissions on the command folder and try again."
				case !out.sourceAvailable:
					n.Message = out.unavailableReason
				default:
					n.CanResolve = state.TerminalEnabled
				}
			}
			n.Id = cliNoteID(a, n.Kind, name, issuePath)
			if n.CanResolve {
				out.resolvableNotes[n.Id] = name
			}
			out.notes = append(out.notes, n)
			st.issue = n
		}
		out.entries = append(out.entries, st)
	}
	return out
}

func (st *cliSpellingStatus) inspectDestination(state AccountState, source, sourceHash string) string {
	cmd := st.command
	cmd.State = cliConflict
	const unreadable = "LeapMux couldn’t inspect this command. Check its permissions and try again."
	info, err := os.Lstat(st.dest)
	switch {
	case errors.Is(err, os.ErrNotExist):
		cmd.State = cliMissing
		return ""
	case err != nil:
		return unreadable
	case info.IsDir():
		return "A folder is using this command’s path. Move it and try again."
	case !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0:
		return "Move the special file at this path and try again."
	}
	entry, recorded := findManagedCLIEntry(state.ManagedCLIPaths, st.dest)
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(st.dest)
		if err != nil {
			return unreadable
		}
		if runtime.GOOS != "windows" && recorded && entry.LinkTarget == target {
			st.owned = entry
			cmd.State = cliCurrent
			if !commandIsExecutable(st.dest) || source != "" && !samePath(source, target) {
				cmd.State = cliOutdated
			}
			return ""
		}
	} else if runtime.GOOS == "windows" {
		image, err := verifiedImage(st.dest)
		if err != nil {
			if externalLeapMux(st.dest) {
				cmd.State = cliExternal
				if errors.Is(err, setupfs.ErrWindowsIdentityUnsupported) {
					return manualCLIUninstall(st.dest)
				}
				return ""
			}
			return "LeapMux couldn’t verify this file. Check its permissions or move it aside."
		}
		if recorded && image == entry {
			st.owned = entry
			cmd.State = cliCurrent
			if sourceHash != "" && image.SHA256 != sourceHash {
				cmd.State = cliOutdated
			}
			return ""
		}
		if sourceHash != "" && image.SHA256 == sourceHash {
			cmd.State = cliExternal
			return ""
		}
	} else if f, err := openImage(st.dest); err != nil {
		return unreadable
	} else {
		_ = f.Close()
	}
	if usableLeapMuxCommand(st.dest, source) {
		cmd.State = cliExternal
	}
	return ""
}

func manualCLIUninstall(path string) string {
	return "LeapMux can’t verify ownership on this drive. To remove this command, delete " + path + " manually."
}

type cliInstallResult struct {
	changes           []*pb.SetupPlannedChange
	ownershipGuidance []string
	unavailableReason string
}

func (h *Host) installCLI(a Account, state *AccountState, sp accountSearchPath, resolveIDs map[string]bool, force, dryRun, refreshOnly bool, now time.Time) (cliInstallResult, error) {
	insp := h.inspectCLI(a, *state, sp)
	if !insp.sourceAvailable {
		return cliInstallResult{unavailableReason: insp.unavailableReason}, nil
	}
	var result cliInstallResult
	var failures []error
	for _, st := range insp.entries {
		selected := resolveIDs[st.issue.GetId()]
		if len(resolveIDs) > 0 && !selected || refreshOnly && st.command.State != cliOutdated {
			continue
		}
		var verb string
		switch st.command.State {
		case cliMissing:
			verb = "Install "
		case cliCurrent, cliExternal, pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_UNSPECIFIED:
			continue
		case cliConflict:
			if !force && !selected || st.issue.GetPath() != st.dest || st.issue.GetSeverity() == errorNote {
				continue
			}
			verb = "Replace "
		case cliOutdated:
			verb = "Update "
		}
		change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: verb + st.command.Command, Paths: []string{st.dest}}
		if !dryRun {
			if err := validateDestinationPath(a, st.dest); err != nil {
				return result, err
			}
			if st.command.State == cliConflict {
				path, err := requiredBackup(a, now, st.dest)
				if err != nil {
					failures = append(failures, err)
					continue
				}
				change.BackupPath = path
			}
			requireVacant := st.command.State == cliMissing
			entry, retired, err := h.writeCLI(insp.binDir, st.command.Command, h.cfg.CommandSource, st.owned, requireVacant)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if entry.Path == "" {
				state.ManagedCLIPaths = slices.DeleteFunc(state.ManagedCLIPaths, func(record ManagedCLIEntry) bool {
					return !record.Retired && samePath(record.Path, st.dest)
				})
				result.ownershipGuidance = append(result.ownershipGuidance, manualCLIUninstall(st.dest))
			} else {
				state.ManagedCLIPaths = upsertManagedCLIEntry(state.ManagedCLIPaths, entry)
			}
			if retired != nil {
				state.ManagedCLIPaths = append(state.ManagedCLIPaths, *retired)
			}
		}
		result.changes = append(result.changes, change)
	}
	return result, errors.Join(failures...)
}

func (h *Host) uninstallCLI(a Account, state *AccountState, dryRun bool) ([]*pb.SetupPlannedChange, error) {
	bin := userCommandDir(a)
	var changes []*pb.SetupPlannedChange
	var failures []error
	var kept []ManagedCLIEntry
	for _, entry := range state.ManagedCLIPaths {
		if entry.Retired || !slices.ContainsFunc(cliSpellings, func(name string) bool {
			return samePath(entry.Path, filepath.Join(bin, commandFilename(name))) && entry.Path == filepath.Clean(entry.Path)
		}) {
			kept = append(kept, entry)
			continue
		}
		owned, err := ownsCommand(entry)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
			kept = append(kept, entry)
			continue
		}
		if !owned {
			continue
		}
		if !dryRun {
			if err := validateDestinationPath(a, entry.Path); err != nil {
				return changes, err
			}
			retired, err := removeCLIBinary(entry)
			if err != nil {
				failures = append(failures, err)
				kept = append(kept, entry)
				continue
			}
			if retired != nil {
				kept = append(kept, *retired)
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: "Remove " + filepath.Base(entry.Path), Paths: []string{entry.Path}})
	}
	if !dryRun {
		state.ManagedCLIPaths = kept
	}
	return changes, errors.Join(failures...)
}
