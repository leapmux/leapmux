package devtools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

func skillNoteID(a Account, ref skillTargetRef, path string) string {
	return digestParts("agents", ref.kind.String(), a.destinationID(), canonicalProfileKey(path), string(ref.target), ref.skillName)
}

type skillTargetRef struct {
	target               skills.Target
	targetDir, skillName string
	kind                 pb.SetupNoteKind
}

type agentsInspection struct {
	status          *pb.SetupCapabilityStatus
	resolvableNotes map[string]skillTargetRef
	anyInstalled    bool
}

func (h *Host) configuredOrDiscoveredTargets(a Account, state AccountState) []skills.Target {
	if state.SkillTargets != nil {
		return normalizedSkillTargets(*state.SkillTargets)
	}
	return skills.DiscoverUserTargets(a.Home, h.cfg.Getenv)
}

type skillLocation struct {
	target     skills.Target
	dir        string
	configured bool
	err        error
}

func (h *Host) allInspectableTargets(a Account, state AccountState, discover bool) []skillLocation {
	configured := state.toWorkerState().Targets
	targets := slices.Clone(configured)
	if discover {
		for _, t := range skills.StandardTargets() {
			if !slices.Contains(targets, t) {
				targets = append(targets, t)
			}
		}
	}
	var locations []skillLocation
	for _, target := range targets {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		loc := skillLocation{target: target, dir: dir, err: err, configured: slices.Contains(configured, target)}
		if err == nil && !loc.configured && target != skills.TargetAgents {
			probe := dir
			if target == skills.TargetClaude {
				probe = filepath.Dir(dir)
			}
			if _, err := os.Lstat(probe); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				loc.err = err
			}
		}
		if loc.err == nil {
			resolved, err := skills.ResolveSkillRoot(dir)
			if err != nil {
				loc.err = err
			} else {
				loc.dir = resolved
				if slices.ContainsFunc(locations, func(prev skillLocation) bool { return sameDirectory(prev.dir, resolved) }) {
					continue
				}
			}
		}
		locations = append(locations, loc)
	}
	return locations
}

func (out *agentsInspection) addNote(a Account, ref skillTargetRef, n *pb.SetupNote) {
	n.Capability = pb.SetupCapability_SETUP_CAPABILITY_AGENTS
	n.SkillName, n.SkillTarget = ref.skillName, string(ref.target)
	ref.kind = n.Kind
	n.Id = skillNoteID(a, ref, n.Path)
	if n.CanResolve {
		out.resolvableNotes[n.Id] = ref
	}
	out.status.Notes = append(out.status.Notes, n)
}

func (h *Host) inspectAgents(ctx context.Context, a Account, state AccountState) agentsInspection {
	ws := state.toWorkerState()
	health := &pb.SetupSkillHealth{}
	status := &pb.SetupCapabilityStatus{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, State: pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, TotalSkills: int32(len(skills.Names())), SkillHealth: health}
	if ws.AutoSync {
		status.State = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON
	}
	out := agentsInspection{status: status, resolvableNotes: make(map[string]skillTargetRef)}
	installed := make(map[string]bool)
	for _, loc := range h.allInspectableTargets(a, state, true) {
		if ws.AutoSync && !loc.configured && !state.AllBundledSkills {
			continue
		}
		ref := skillTargetRef{target: loc.target, targetDir: loc.dir}
		var rows []skills.SkillStatus
		err := loc.err
		if err == nil {
			rows, err = InspectSkillRoot(ctx, loc.dir)
		}
		if err != nil {
			out.addNote(a, ref, &pb.SetupNote{Kind: pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_INSPECT_ERROR, Severity: errorNote, Path: loc.dir, Title: "Couldn’t inspect " + string(loc.target) + " skills", Message: skillProblem(err)})
			continue
		}
		if ws.AutoSync && !loc.configured {
			health.UnconfiguredTargets = append(health.UnconfiguredTargets, loc.dir)
			writable, _ := nearestExistingDirWritable(loc.dir)
			out.addNote(a, ref, &pb.SetupNote{Kind: pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_TARGET_UNCONFIGURED, Severity: warningNote, Title: "Set up " + string(loc.target) + " skills", Path: loc.dir, CanResolve: writable})
			continue
		}
		status.SkillTargets = append(status.SkillTargets, loc.dir)
		for _, row := range rows {
			if row.State != skills.StateNotInstalled {
				out.anyInstalled = true
			}
			if row.State == skills.StateUpToDate || row.State == skills.StateOutdated || row.State == skills.StateModified {
				installed[row.Name] = true
			}
			if ws.AutoSync && !slices.Contains(ws.Enabled, row.Name) || !ws.AutoSync && row.State == skills.StateNotInstalled {
				continue
			}
			ref.skillName = row.Name
			if n := inspectSkillCopy(ctx, ref, row, health, ws.AutoSync); n != nil {
				out.addNote(a, ref, n)
			}
		}
	}
	status.InstalledSkills = int32(len(installed))
	return out
}

func skillProblem(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "Check permissions on the skills folder and its files."
	case errors.Is(err, skills.ErrUnsafeSymlink):
		return "Move the symbolic link out of the managed path and try again."
	case errors.Is(err, skills.ErrManagedFileTooLarge):
		return "A skill file is too large to inspect. Move it aside and try again."
	default:
		return "Check the skill folder and its ownership file before trying again."
	}
}

func inspectSkillCopy(ctx context.Context, ref skillTargetRef, row skills.SkillStatus, health *pb.SetupSkillHealth, enabled bool) *pb.SetupNote {
	n := &pb.SetupNote{Severity: warningNote, Path: row.Path, CanResolve: enabled}
	if row.State == skills.StateUpToDate && row.InspectErr == nil {
		health.Current++
		return nil
	}
	leaf := filepath.Dir(row.Path)
	info, err := os.Lstat(leaf)
	obstruction := err == nil && !info.IsDir()
	if obstruction {
		err = checkObstruction(ref.targetDir, leaf, info)
		n.Path = leaf
	} else if err == nil || errors.Is(err, os.ErrNotExist) {
		err = row.InspectErr
		if err == nil && row.State != skills.StateNeedsReview {
			_, err = skills.Install(ref.targetDir, []string{row.Name}, skills.Options{DryRun: true, Force: true, CheckWriteParent: checkSkillWriteParent})
		}
	}
	if blocked, ok := errors.AsType[*skillWriteParentError](err); ok {
		n.CanResolve = false
		n.Message = blocked.Error()
	} else if err != nil || row.State == skills.StateNeedsReview {
		health.NeedsReview++
		n.Kind, n.Severity, n.CanResolve = pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_NEEDS_REVIEW, errorNote, false
		n.Title, n.Message = row.Name+" needs review", skillProblem(err)
		return n
	}
	switch row.State {
	case skills.StateNeedsReview, skills.StateUpToDate:
		return nil
	case skills.StateModified:
		health.Modified++
		n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED, row.Name+" was edited locally"
	case skills.StateUnmanaged:
		health.Unmanaged++
		n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED, row.Name+" is unmanaged"
	case skills.StateNotInstalled:
		health.Missing++
		n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_MISSING, row.Name+" is missing"
	case skills.StateOutdated:
		health.Outdated++
		n.Kind, n.Title = pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_OUTDATED, row.Name+" needs an update"
	}
	if !obstruction && (row.State == skills.StateModified || row.State == skills.StateUnmanaged) {
		diffs, err := DiffSkillRoot(ctx, ref.targetDir, []string{row.Name}, skills.DiffOptions{})
		n.CanDiff = err == nil && len(diffs) == 1
	}
	return n
}

type skillWriteParentError struct{ path string }

func (e *skillWriteParentError) Error() string {
	return "Allow writes to " + e.path + " and try again."
}
func (e *skillWriteParentError) Unwrap() error { return os.ErrPermission }

func checkSkillWriteParent(dir string) error {
	writable, err := nearestExistingDirWritable(dir)
	if err != nil || writable {
		return err
	}
	for {
		_, err := os.Stat(dir)
		parent := filepath.Dir(dir)
		if !errors.Is(err, os.ErrNotExist) || parent == dir {
			return &skillWriteParentError{path: dir}
		}
		dir = parent
	}
}

func checkObstruction(parent, path string, info os.FileInfo) error {
	if writable, err := nearestExistingDirWritable(parent); err != nil || !writable {
		return os.ErrPermission
	}
	if info.Mode().IsRegular() {
		file, err := openImage(path)
		if err != nil {
			return err
		}
		return file.Close()
	}
	if !supportedSkillLink(path, info) {
		return skills.ErrUnsafeSymlink
	}
	_, err := os.Readlink(path)
	return err
}

type skillWork struct {
	changes  []*pb.SetupPlannedChange
	warnings []string
	failures []error
}

func (w *skillWork) apply(a Account, loc skillLocation, names []string, remove, force, dryRun bool, now time.Time) {
	if loc.err != nil {
		w.failures = append(w.failures, loc.err)
		return
	}
	for _, name := range names {
		ref := skillTargetRef{target: loc.target, targetDir: loc.dir, skillName: name}
		change, err := ref.apply(a, remove, force, dryRun, now, skills.Install, os.Mkdir)
		if change != nil {
			w.changes = append(w.changes, change)
		}
		if prune, ok := errors.AsType[*skills.PruneError](err); ok {
			w.warnings = appendSkillPruneWarnings(w.warnings, prune)
		} else if err != nil {
			if blocked, ok := errors.AsType[*skillWriteParentError](err); ok {
				w.warnings = append(w.warnings, blocked.Error())
			}
			w.failures = append(w.failures, err)
		}
	}
}

func appendSkillPruneWarnings(warnings []string, prune *skills.PruneError) []string {
	for _, path := range prune.Paths() {
		warnings = append(warnings, "Check the folder at "+path+" and remove it only if it is empty.")
	}
	return warnings
}

func (h *Host) syncAgents(a Account, state *AccountState, force, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var work skillWork
	var targets []string
	for _, loc := range h.allInspectableTargets(a, *state, true) {
		work.apply(a, loc, skills.Names(), false, force, dryRun, now)
		targets = append(targets, string(loc.target))
	}
	if !dryRun && len(work.failures) == 0 {
		state.AgentsEnabled = true
		state.AllBundledSkills = true
		state.EnabledSkills = nil
		state.SkillTargets = &targets
	}
	return work.changes, work.warnings, errors.Join(work.failures...)
}

func (h *Host) removeAgents(a Account, state *AccountState, force, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var work skillWork
	ws := state.toWorkerState()
	for _, loc := range h.allInspectableTargets(a, *state, false) {
		work.apply(a, loc, ws.Enabled, true, force, dryRun, now)
	}
	if !dryRun && len(work.failures) == 0 {
		state.AgentsEnabled = false
		state.AllBundledSkills = false
		state.EnabledSkills = nil
		state.SkillTargets = nil
	}
	return work.changes, work.warnings, errors.Join(work.failures...)
}

type skillInstaller func(string, []string, skills.Options) ([]skills.InstallOutcome, error)

func (ref skillTargetRef) apply(a Account, remove, force, dryRun bool, now time.Time, install skillInstaller, mkdir func(string, os.FileMode) error) (*pb.SetupPlannedChange, error) {
	name, dir := ref.skillName, ref.targetDir
	s, ok := skills.Lookup(name)
	if !ok {
		return nil, skills.ErrUnknownSkill
	}
	if err := validateDestinationPath(a, dir); err != nil {
		return nil, err
	}
	row := skills.InspectOne(dir, s)
	if row.InspectErr != nil && !errors.Is(row.InspectErr, skills.ErrSkillUnmanaged) && !errors.Is(row.InspectErr, skills.ErrUnsafeSymlink) {
		return nil, row.InspectErr
	}
	if row.State == skills.StateNotInstalled && remove || row.State == skills.StateUpToDate && !remove {
		return nil, nil
	}
	if row.State == skills.StateUnmanaged && (remove || !force) || row.State == skills.StateModified && !force {
		if row.InspectErr != nil {
			if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
				return nil, nil
			}
			return nil, row.InspectErr
		}
		return nil, nil
	}
	leaf := filepath.Join(dir, name)
	info, statErr := os.Lstat(leaf)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}
	obstructed := info != nil && !info.IsDir()
	var err error
	var files []skills.ChangedFile
	names := []string{name}
	opts := skills.Options{DryRun: true, SkipProtected: true, ChangedFiles: &files}
	var summary string
	if remove {
		install = skills.Uninstall
		opts.RemoveModifiedTracked = force && row.State == skills.StateModified
		summary = "Remove "
	} else {
		opts.CheckWriteParent = checkSkillWriteParent
		switch row.State {
		case skills.StateNotInstalled:
			summary = "Install "
		case skills.StateUpToDate:
			return nil, nil
		case skills.StateNeedsReview:
			return nil, skills.ErrUnsafeSymlink
		case skills.StateModified:
			opts.Force = force
			summary = "Reset "
		case skills.StateUnmanaged:
			opts.Force = force
			summary = "Replace "
		case skills.StateOutdated:
			summary = "Update "
		}
	}
	originalPath := row.Path
	if obstructed {
		originalPath = leaf
		if !opts.Force {
			return nil, nil
		}
		if err := checkObstruction(dir, leaf, info); err != nil {
			return nil, err
		}
	} else {
		if row.InspectErr != nil {
			return nil, row.InspectErr
		}
		if _, err := install(dir, names, opts); err != nil {
			return nil, err
		}
	}
	change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, Summary: summary + name + " in " + string(ref.target), Paths: []string{originalPath}}
	if dryRun {
		return change, nil
	}
	if row.State != skills.StateNotInstalled {
		change.BackupPath, err = requiredBackup(a, now, leaf)
		if err != nil {
			return nil, err
		}
	}
	opts.DryRun = false
	if obstructed {
		if err := os.Remove(leaf); err != nil {
			return nil, err
		}
		err = claimSkillDirectory(leaf, &files, mkdir)
		opts.Force = false
	}
	if err == nil {
		_, err = install(dir, names, opts)
	}
	if err == nil {
		return change, nil
	}
	if _, ok := errors.AsType[*skills.PruneError](err); ok {
		return change, err
	}
	backup := change.BackupPath
	instruction := "Restore the files for " + name + " from the backup to the skill folder."
	if backup == "" {
		instruction = "Check the incomplete " + name + " folder and remove the new files before trying again."
	}
	if obstructed {
		instruction = "Copy the backup to the original path."
		if info.Mode()&os.ModeSymlink != 0 {
			instruction = "Recreate the symbolic link at the original path. The backup text file contains its target."
		}
	}
	undoDir := backup
	if obstructed {
		undoDir = ""
	}
	restoreErr := skills.RestoreBackup(dir, name, undoDir, files)
	if restoreErr == nil && obstructed {
		restoreErr = restoreLeaf(backup, leaf, info)
	}
	if restoreErr != nil {
		return nil, errors.Join(err, &restoreError{source: backup, destination: leaf, instruction: instruction})
	}
	return nil, fmt.Errorf("could not change %s: %w", name, err)
}

func claimSkillDirectory(path string, changes *[]skills.ChangedFile, mkdir func(string, os.FileMode) error) error {
	if err := mkdir(path, 0o755); err != nil {
		return err
	}
	*changes = append(*changes, skills.CreatedSkillDirectory())
	return nil
}

func (h *Host) resolveSkillNote(a Account, ref skillTargetRef, dryRun bool, now time.Time) (*pb.SetupPlannedChange, error) {
	replace := ref.kind == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED || ref.kind == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED
	return ref.apply(a, false, replace, dryRun, now, skills.Install, os.Mkdir)
}
