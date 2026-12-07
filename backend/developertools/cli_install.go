package developertools

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

var cliSpellings = []string{"leapmux", "lmx"}

func userCommandDir(a Account) string {
	if runtime.GOOS == "windows" {
		return joinUnder(a.LocalData, "LeapMux", "bin")
	}
	return joinUnder(a.Home, ".local", "bin")
}

func cliNoteID(kind pb.SetupNoteKind, spelling string) string {
	switch kind {
	case pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI:
		return "cli:conflict:" + spelling
	case pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI:
		return "cli:external:" + spelling
	default:
		return "cli:note:" + spelling
	}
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

func fileSHA256(path string) (string, error) {
	raw, err := readRegularNoFollow(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func findManagedCLIEntry(entries []ManagedCLIEntry, path string) (ManagedCLIEntry, bool) {
	for _, entry := range entries {
		if samePath(entry.Path, path) {
			return entry, true
		}
	}
	return ManagedCLIEntry{}, false
}

func upsertManagedCLIEntry(entries []ManagedCLIEntry, updated ManagedCLIEntry) []ManagedCLIEntry {
	for i, existing := range entries {
		if samePath(existing.Path, updated.Path) {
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

type cliEntryState int

const (
	cliEntryAbsent cliEntryState = iota
	cliEntryManagedCurrent
	cliEntryManagedOutdated
	cliEntryExternal
	cliEntryConflict
)

type cliSpellingStatus struct {
	spelling   string
	dest       string
	state      cliEntryState
	winner     string
	canResolve bool
}

type cliInspection struct {
	binDir            string
	onPath            bool
	sourceAvailable   bool
	unavailableReason string
	installedCount    int
	entries           map[string]cliSpellingStatus
	notes             []*pb.SetupNote
	resolvableNotes   map[string]string // noteID -> spelling
}

func (h *Host) inspectCLI(a Account, state AccountState, sp accountSearchPath) cliInspection {
	binDir := userCommandDir(a)
	onPath := sp.containsDir(binDir)
	source := h.cfg.CommandSource
	sourceAvailable := source != "" && regularCommand(source)
	var sourceHash string
	if sourceAvailable && runtime.GOOS == "windows" {
		sourceHash, _ = fileSHA256(source)
	}

	out := cliInspection{
		binDir:          binDir,
		onPath:          onPath,
		sourceAvailable: sourceAvailable,
		entries:         make(map[string]cliSpellingStatus, len(cliSpellings)),
		resolvableNotes: make(map[string]string),
	}
	if !sourceAvailable {
		out.unavailableReason = "This LeapMux launch has no persistent CLI binary to install."
	}

	for _, spelling := range cliSpellings {
		dest := filepath.Join(binDir, commandFilename(spelling))
		st := cliSpellingStatus{spelling: spelling, dest: dest, state: cliEntryAbsent}

		// Check if another executable on PATH already provides or shadows this spelling.
		winner := sp.winningCommand(spelling, sp.directories, nil)
		if winner != "" && !sameCommandEntry(winner, dest) {
			if externalLeapMux(winner) || sameTargetFile(winner, source) || sp.commandShadowsDestination(winner, dest, spelling, onPath) {
				st.state = cliEntryExternal
				st.winner = winner
				out.installedCount++
				out.notes = append(out.notes, &pb.SetupNote{
					Id:         cliNoteID(pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI, spelling),
					Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
					Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_EXTERNAL_CLI,
					Title:      fmt.Sprintf("Using existing %s", spelling),
					Message:    fmt.Sprintf("Found %s at %s, so LeapMux left it in place.", spelling, winner),
					Path:       winner,
					CanResolve: false,
				})
				out.entries[spelling] = st
				continue
			}
		}

		managed, hasManaged := findManagedCLIEntry(state.ManagedCLIPaths, dest)
		info, err := os.Lstat(dest)
		switch {
		case errors.Is(err, os.ErrNotExist):
			st.state = cliEntryAbsent
		case err != nil:
			st.state = cliEntryConflict
			st.canResolve = false
		case info.Mode()&os.ModeSymlink != 0:
			target, rErr := os.Readlink(dest)
			if rErr != nil {
				st.state = cliEntryConflict
				st.canResolve = false
			} else if (hasManaged && managed.LinkTarget != "" && target == managed.LinkTarget) || (sourceAvailable && samePath(target, source)) {
				if _, statErr := os.Stat(dest); statErr != nil {
					st.state = cliEntryManagedOutdated
				} else if sourceAvailable && !samePath(target, source) {
					st.state = cliEntryManagedOutdated
					out.installedCount++
				} else {
					st.state = cliEntryManagedCurrent
					out.installedCount++
				}
			} else {
				st.state = cliEntryConflict
				st.canResolve = true
			}
		case info.Mode().IsRegular():
			hash, hErr := fileSHA256(dest)
			if hasManaged && managed.SHA256 != "" && hErr == nil && hash == managed.SHA256 {
				if sourceHash != "" && hash != sourceHash {
					st.state = cliEntryManagedOutdated
				} else {
					st.state = cliEntryManagedCurrent
				}
				out.installedCount++
			} else if sourceHash != "" && hErr == nil && hash == sourceHash {
				st.state = cliEntryManagedCurrent
				out.installedCount++
			} else if externalLeapMux(dest) {
				st.state = cliEntryManagedCurrent
				out.installedCount++
			} else {
				st.state = cliEntryConflict
				st.canResolve = true
			}
		default:
			st.state = cliEntryConflict
			st.canResolve = false
		}

		if st.state == cliEntryConflict {
			noteID := cliNoteID(pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI, spelling)
			canResolve := st.canResolve && sourceAvailable
			if canResolve {
				out.resolvableNotes[noteID] = spelling
			}
			out.notes = append(out.notes, &pb.SetupNote{
				Id:         noteID,
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI,
				Title:      fmt.Sprintf("Existing file at %s", spelling),
				Message:    fmt.Sprintf("%s already exists and was not installed by LeapMux.", dest),
				Path:       dest,
				CanResolve: canResolve,
			})
		}
		out.entries[spelling] = st
	}
	return out
}

func (h *Host) installCLI(a Account, state *AccountState, sp accountSearchPath, resolveIDs map[string]bool, force, dryRun, refreshOnly bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	insp := h.inspectCLI(a, *state, sp)
	if !insp.sourceAvailable {
		return nil, []string{insp.unavailableReason}, nil
	}
	if !dryRun {
		sweepOldWindowsBinaries(insp.binDir)
	}
	var changes []*pb.SetupPlannedChange
	for _, spelling := range cliSpellings {
		st := insp.entries[spelling]
		switch st.state {
		case cliEntryExternal:
			continue
		case cliEntryManagedCurrent:
			// Ensure managed entry is tracked in state.
			if !dryRun {
				if _, ok := findManagedCLIEntry(state.ManagedCLIPaths, st.dest); !ok {
					if info, err := os.Lstat(st.dest); err == nil {
						if info.Mode()&os.ModeSymlink != 0 {
							if target, err := os.Readlink(st.dest); err == nil {
								state.ManagedCLIPaths = upsertManagedCLIEntry(state.ManagedCLIPaths, ManagedCLIEntry{Path: st.dest, LinkTarget: target})
							}
						} else if info.Mode().IsRegular() {
							if hash, err := fileSHA256(st.dest); err == nil {
								state.ManagedCLIPaths = upsertManagedCLIEntry(state.ManagedCLIPaths, ManagedCLIEntry{Path: st.dest, SHA256: hash})
							}
						}
					}
				}
			}
			continue
		case cliEntryConflict:
			noteID := cliNoteID(pb.SetupNoteKind_SETUP_NOTE_KIND_CONFLICT_CLI, spelling)
			if refreshOnly || !st.canResolve || (!force && !resolveIDs[noteID]) {
				continue
			}
			var backupPath string
			if !dryRun {
				var err error
				backupPath, err = backupFile(a, now, st.dest)
				if err != nil {
					return changes, nil, fmt.Errorf("back up %s: %w", st.dest, err)
				}
				if err := removeCLIBinary(st.dest); err != nil {
					return changes, nil, fmt.Errorf("remove conflicting %s: %w", st.dest, err)
				}
				entry, err := installCLIBinary(insp.binDir, spelling, h.cfg.CommandSource)
				if err != nil {
					return changes, nil, err
				}
				state.ManagedCLIPaths = upsertManagedCLIEntry(state.ManagedCLIPaths, entry)
			}
			changes = append(changes, &pb.SetupPlannedChange{
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Summary:    fmt.Sprintf("Replace %s (backup saved)", st.dest),
				Paths:      []string{st.dest},
				BackupPath: backupPath,
			})
		case cliEntryAbsent, cliEntryManagedOutdated:
			if refreshOnly && st.state == cliEntryAbsent {
				continue
			}
			if !dryRun {
				entry, err := installCLIBinary(insp.binDir, spelling, h.cfg.CommandSource)
				if err != nil {
					return changes, nil, err
				}
				state.ManagedCLIPaths = upsertManagedCLIEntry(state.ManagedCLIPaths, entry)
			}
			verb := "Install"
			if st.state == cliEntryManagedOutdated {
				verb = "Update"
			}
			changes = append(changes, &pb.SetupPlannedChange{
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Summary:    fmt.Sprintf("%s %s in %s", verb, spelling, insp.binDir),
				Paths:      []string{st.dest},
			})
		}
	}
	return changes, nil, nil
}

func (h *Host) uninstallCLI(a Account, state *AccountState, dryRun bool) ([]*pb.SetupPlannedChange, error) {
	binDir := userCommandDir(a)
	if !dryRun {
		sweepOldWindowsBinaries(binDir)
	}
	var changes []*pb.SetupPlannedChange
	for _, entry := range state.ManagedCLIPaths {
		info, err := os.Lstat(entry.Path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return changes, err
		}
		owned := false
		if info.Mode()&os.ModeSymlink != 0 {
			target, rErr := os.Readlink(entry.Path)
			owned = rErr == nil && entry.LinkTarget != "" && target == entry.LinkTarget
		} else if info.Mode().IsRegular() {
			hash, hErr := fileSHA256(entry.Path)
			owned = (entry.SHA256 != "" && hErr == nil && hash == entry.SHA256) || externalLeapMux(entry.Path)
		}
		if !owned {
			// A foreign file or symlink replaced this path; leave it untouched.
			continue
		}
		if !dryRun {
			if err := removeCLIBinary(entry.Path); err != nil {
				return changes, fmt.Errorf("remove %s: %w", entry.Path, err)
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{
			Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			Summary:    fmt.Sprintf("Remove %s", entry.Path),
			Paths:      []string{entry.Path},
		})
	}
	if !dryRun {
		state.ManagedCLIPaths = nil
	}
	return changes, nil
}
