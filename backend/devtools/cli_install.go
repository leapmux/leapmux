package devtools

import (
	"debug/buildinfo"
	"errors"
	"fmt"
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

type cliWriteResult struct {
	entry   ManagedCLIEntry
	owned   bool
	retired *ManagedCLIEntry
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
	resolvableNotes   map[string]bool
}

const (
	temporaryCLILocationReason = "LeapMux is running from a temporary location. Install LeapMux in a permanent location to enable CLI commands."
	cliUnreadableProblem       = "LeapMux couldn’t inspect this command. Check its permissions and try again."
)

// The SSH bridge can generate completions from its cached executable, but
// permanent command links would break when the bridge replaces that cache.
func (h *Host) usesCachedSSHExecutable() bool {
	return h.cfg.SSHManaged && h.cfg.Generator != "" && h.cfg.CommandSource == ""
}

func (h *Host) inspectCLI(a Account, state AccountState, sp accountSearchPath) cliInspection {
	source := h.cfg.CommandSource
	sourceToken, sourceAvailable, unavailableReason := inspectCLISource(source)
	out := cliInspection{
		binDir:            userCommandDir(a),
		sourceAvailable:   sourceAvailable,
		unavailableReason: unavailableReason,
		resolvableNotes:   make(map[string]bool),
	}
	onPath := sp.containsDir(out.binDir)
	_, writable, err := setupfs.NearestExistingDirWritable(out.binDir)
	for _, name := range cliSpellings {
		dest := filepath.Join(out.binDir, commandFilename(name))
		cmd := &pb.SetupCliCommandStatus{Command: name, Path: dest}
		st := cliSpellingStatus{dest: dest, command: cmd}
		winner := sp.winningCommand(name, sp.directories, nil)
		issuePath := dest
		var problem string
		switch {
		case winner != "" && !sameCommandEntry(winner, dest) && usableLeapMuxCommand(winner, source):
			cmd.Path, issuePath, cmd.State = winner, winner, cliExternal
		case sp.commandShadowsDestination(winner, dest, name, onPath):
			cmd.Path, issuePath, cmd.State = winner, winner, cliConflict
		default:
			problem = st.inspectDestination(state, source, sourceToken)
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
		needsInstall := cmd.State == cliMissing && !h.usesCachedSSHExecutable()
		if cmd.State == cliExternal || cmd.State == cliConflict || state.TerminalEnabled && (needsInstall || cmd.State == cliOutdated) {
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
				} else if isUnexecutableManagedConflict(dest, source, out.sourceAvailable) {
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
				out.resolvableNotes[n.Id] = true
			}
			out.notes = append(out.notes, n)
			st.issue = n
		}
		out.entries = append(out.entries, st)
	}
	return out
}

func (st *cliSpellingStatus) inspectDestination(state AccountState, source, sourceToken string) string {
	cmd := st.command
	cmd.State = cliConflict
	info, err := os.Lstat(st.dest)
	switch {
	case errors.Is(err, os.ErrNotExist):
		cmd.State = cliMissing
		return ""
	case err != nil:
		return cliUnreadableProblem
	case info.IsDir():
		return "A folder is using this command’s path. Move it and try again."
	case !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0:
		return "Move the special file at this path and try again."
	}
	entry, recorded := findManagedCLIEntry(state.ManagedCLIPaths, st.dest)
	if handled, problem := inspectManagedDestination(st, info, entry, recorded, source, sourceToken); handled {
		return problem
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

type cliInstallOptions struct {
	insp        *cliInspection
	resolveIDs  map[string]bool
	force       bool
	dryRun      bool
	refreshOnly bool
	now         time.Time
}

func (h *Host) installCLI(a Account, state *AccountState, sp accountSearchPath, opts cliInstallOptions) (cliInstallResult, error) {
	var insp cliInspection
	if opts.insp != nil {
		insp = *opts.insp
	} else {
		insp = h.inspectCLI(a, *state, sp)
	}
	if !insp.sourceAvailable {
		return cliInstallResult{unavailableReason: insp.unavailableReason}, nil
	}
	var result cliInstallResult
	var failures []error
	for _, st := range insp.entries {
		selected := opts.resolveIDs[st.issue.GetId()]
		if len(opts.resolveIDs) > 0 && !selected || opts.refreshOnly && st.command.State != cliOutdated {
			continue
		}
		var verb string
		switch st.command.State {
		case cliMissing:
			verb = "Install "
		case cliCurrent, cliExternal, pb.SetupCliCommandState_SETUP_CLI_COMMAND_STATE_UNSPECIFIED:
			continue
		case cliConflict:
			if !opts.force && !selected || st.issue.GetPath() != st.dest {
				continue
			}
			if st.issue.GetSeverity() == errorNote {
				msg := st.issue.GetMessage()
				if msg == "" {
					msg = st.issue.GetTitle()
				}
				failures = append(failures, fmt.Errorf("replace %s: %s", st.command.Command, msg))
				continue
			}
			verb = "Replace "
		case cliOutdated:
			verb = "Update "
		}
		change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: verb + st.command.Command, Paths: []string{st.dest}}
		if !opts.dryRun {
			if err := validateDestinationPath(a, st.dest); err != nil {
				return result, err
			}
			if st.command.State == cliConflict {
				path, err := requiredBackup(a, opts.now, st.dest)
				if err != nil {
					failures = append(failures, err)
					continue
				}
				change.BackupPath = path
			}
			requireVacant := st.command.State == cliMissing
			written, err := h.writeCLI(insp.binDir, st.command.Command, h.cfg.CommandSource, st.owned, requireVacant)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if !written.owned {
				state.ManagedCLIPaths = slices.DeleteFunc(state.ManagedCLIPaths, func(record ManagedCLIEntry) bool {
					return !record.Retired && samePath(record.Path, st.dest)
				})
				result.ownershipGuidance = append(result.ownershipGuidance, manualCLIUninstall(st.dest))
			} else {
				state.ManagedCLIPaths = upsertManagedCLIEntry(state.ManagedCLIPaths, written.entry)
			}
			if written.retired != nil {
				state.ManagedCLIPaths = append(state.ManagedCLIPaths, *written.retired)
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
	for i, entry := range state.ManagedCLIPaths {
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
				state.ManagedCLIPaths = append(kept, state.ManagedCLIPaths[i:]...)
				return changes, errors.Join(append(failures, err)...)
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
