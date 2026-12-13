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
	"github.com/leapmux/leapmux/internal/setupfs"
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
	installedSkills int
	anyInstalled    bool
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
		if err == nil && !loc.configured {
			present, probeErr := skills.ProbeUserTargetDir(target, dir)
			if probeErr != nil {
				loc.err = probeErr
			} else if !present {
				continue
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

func openSkillTargetRoot(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

func (h *Host) inspectAgents(ctx context.Context, a Account, state AccountState) agentsInspection {
	return h.inspectAgentsWithOptions(ctx, a, state, true)
}

func (h *Host) inspectAgentsWithOptions(ctx context.Context, a Account, state AccountState, detailed bool) agentsInspection {
	ws := state.toWorkerState()
	health := &pb.SetupSkillHealth{}
	status := &pb.SetupCapabilityStatus{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, State: pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, TotalSkills: int32(len(skills.Names())), SkillHealth: health}
	if ws.AutoSync {
		status.State = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON
	}
	out := agentsInspection{status: status, resolvableNotes: make(map[string]skillTargetRef)}
	installed := make(map[string]bool)
	for _, loc := range h.allInspectableTargets(a, state, true) {
		if ctx.Err() != nil {
			return out
		}
		if ws.AutoSync && !loc.configured && !state.AllBundledSkills {
			continue
		}
		ref := skillTargetRef{target: loc.target, targetDir: loc.dir}
		var targetRoot *os.Root
		var rows []skills.SkillStatus
		err := loc.err
		if err == nil {
			targetRoot, err = openSkillTargetRoot(loc.dir)
			if err == nil {
				rows = skills.InspectAtRoot(targetRoot, loc.dir)
			}
		}
		if err != nil {
			if targetRoot != nil {
				_ = targetRoot.Close()
			}
			if ctx.Err() != nil {
				return out
			}
			out.addNote(a, ref, &pb.SetupNote{Kind: pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_INSPECT_ERROR, Severity: errorNote, Path: loc.dir, Title: "Couldn’t inspect " + string(loc.target) + " skills", Message: skillProblem(err)})
			continue
		}
		if ws.AutoSync && !loc.configured {
			if targetRoot != nil {
				_ = targetRoot.Close()
			}
			_, writable, _ := setupfs.NearestExistingDirWritable(loc.dir)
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
			if n := inspectSkillCopy(ctx, targetRoot, ref, row, health, ws.AutoSync, detailed); n != nil {
				out.addNote(a, ref, n)
			}
		}
		if targetRoot != nil {
			_ = targetRoot.Close()
		}
	}
	out.installedSkills = len(installed)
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

func inspectSkillCopy(ctx context.Context, targetRoot *os.Root, ref skillTargetRef, row skills.SkillStatus, health *pb.SetupSkillHealth, enabled, detailed bool) *pb.SetupNote {
	n := &pb.SetupNote{Severity: warningNote, Path: row.Path, CanResolve: enabled}
	if row.State == skills.StateUpToDate && row.InspectErr == nil {
		health.Current++
		return nil
	}
	leaf := filepath.Dir(row.Path)
	obstruction, _, err := skills.CheckObstructionAtRoot(targetRoot, ref.targetDir, row.Name, detailed)
	if obstruction {
		n.Path = leaf
	} else if err == nil {
		err = row.InspectErr
		if err == nil && detailed && row.State != skills.StateNeedsReview {
			err = skills.PreflightWriteAtRoot(targetRoot, ref.targetDir, row.Name, checkSkillWriteParent)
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
	if detailed && !obstruction && ctx.Err() == nil && (row.State == skills.StateModified || row.State == skills.StateUnmanaged) {
		diffs, err := skills.DiffAtRoot(targetRoot, ref.targetDir, []string{row.Name}, skills.DiffOptions{MetadataOnly: true})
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
	nearest, writable, err := setupfs.NearestExistingDirWritable(dir)
	if err != nil || writable {
		return err
	}
	return &skillWriteParentError{path: nearest}
}

type skillWorkOptions struct {
	remove       bool
	force        bool
	dryRun       bool
	onlyModified bool
	now          time.Time
}

type skillWork struct {
	changes       []*pb.SetupPlannedChange
	warnings      []string
	failures      []error
	writtenSkills []string
}

func (w *skillWork) apply(a Account, loc skillLocation, names []string, opts skillWorkOptions) bool {
	if loc.err != nil {
		w.failures = append(w.failures, loc.err)
		return false
	}
	var preInspected map[string]skills.SkillStatus
	if targetRoot, err := openSkillTargetRoot(loc.dir); err == nil {
		rows := skills.InspectAtRoot(targetRoot, loc.dir)
		if targetRoot != nil {
			_ = targetRoot.Close()
		}
		preInspected = make(map[string]skills.SkillStatus, len(rows))
		for _, row := range rows {
			preInspected[row.Name] = row
		}
	}
	wroteTarget := false
	for _, name := range names {
		var preRow *skills.SkillStatus
		if row, ok := preInspected[name]; ok {
			preRow = &row
		}
		ref := skillTargetRef{target: loc.target, targetDir: loc.dir, skillName: name}
		change, err := ref.applyWithRow(a, preRow, opts, skills.Install, skills.ReplaceObstruction)
		if change != nil {
			w.changes = append(w.changes, change)
			if !opts.remove && !opts.dryRun {
				wroteTarget = true
				if !slices.Contains(w.writtenSkills, name) {
					w.writtenSkills = append(w.writtenSkills, name)
				}
			}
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
	return wroteTarget
}

func appendSkillPruneWarnings(warnings []string, prune *skills.PruneError) []string {
	for _, path := range prune.Paths() {
		warnings = append(warnings, "Check the folder at "+path+" and remove it only if it is empty.")
	}
	return warnings
}

func appendUniqueTarget(state *AccountState, target skills.Target) {
	targets := skillTargetStrings(state.toWorkerState().Targets)
	if !slices.Contains(targets, string(target)) {
		targets = append(targets, string(target))
	}
	state.SkillTargets = &targets
}

func (h *Host) syncAgents(a Account, state *AccountState, force, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var work skillWork
	var targets []string
	var writtenTargets []skills.Target
	opts := skillWorkOptions{force: force, dryRun: dryRun, now: now}
	for _, loc := range h.allInspectableTargets(a, *state, true) {
		if work.apply(a, loc, skills.Names(), opts) {
			writtenTargets = append(writtenTargets, loc.target)
		}
		targets = append(targets, string(loc.target))
	}
	if !dryRun {
		if len(work.failures) == 0 {
			state.AgentsEnabled = true
			state.AllBundledSkills = true
			state.EnabledSkills = nil
			state.SkillTargets = &targets
		} else if len(work.writtenSkills) > 0 {
			if !state.AllBundledSkills {
				enabled := slices.Clone(state.toWorkerState().Enabled)
				for _, name := range work.writtenSkills {
					if !slices.Contains(enabled, name) {
						enabled = append(enabled, name)
					}
				}
				state.EnabledSkills = enabled
			}
			for _, target := range writtenTargets {
				appendUniqueTarget(state, target)
			}
		}
	}
	return work.changes, work.warnings, errors.Join(work.failures...)
}

func (h *Host) removeAgents(a Account, state *AccountState, force, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var work skillWork
	ws := state.toWorkerState()
	opts := skillWorkOptions{remove: true, force: force, dryRun: dryRun, now: now}
	discover := false
	names := ws.Enabled
	if force && len(names) == 0 {
		// A non-forced turn-off already cleared state while leaving locally
		// edited copies on disk. Allow a follow-up forced turn-off to back up
		// and remove tracked files from those modified copies across
		// discovered targets without deleting unmanaged directories.
		discover = true
		names = skills.Names()
		opts.onlyModified = true
	}
	for _, loc := range h.allInspectableTargets(a, *state, discover) {
		work.apply(a, loc, names, opts)
	}
	if !dryRun && len(work.failures) == 0 {
		state.AgentsEnabled = false
		state.AllBundledSkills = false
		state.EnabledSkills = nil
		state.SkillTargets = nil
	}
	return work.changes, work.warnings, errors.Join(work.failures...)
}

type (
	skillInstaller          func(string, []string, skills.Options) ([]skills.InstallOutcome, error)
	skillObstructionReplace func(string, string, skills.Options) (bool, error)
)

func (ref skillTargetRef) apply(a Account, remove, force, dryRun bool, now time.Time, install skillInstaller, replace skillObstructionReplace) (*pb.SetupPlannedChange, error) {
	return ref.applyWithRow(a, nil, skillWorkOptions{remove: remove, force: force, dryRun: dryRun, now: now}, install, replace)
}

func (ref skillTargetRef) applyWithRow(a Account, preRow *skills.SkillStatus, opts skillWorkOptions, install skillInstaller, replace skillObstructionReplace) (*pb.SetupPlannedChange, error) {
	name, dir := ref.skillName, ref.targetDir
	s, ok := skills.Lookup(name)
	if !ok {
		return nil, skills.ErrUnknownSkill
	}
	if err := validateDestinationPath(a, dir); err != nil {
		return nil, err
	}
	var row skills.SkillStatus
	if preRow != nil {
		row = *preRow
	} else {
		row = skills.InspectOne(dir, s)
	}
	if row.InspectErr != nil && !errors.Is(row.InspectErr, skills.ErrSkillUnmanaged) && !errors.Is(row.InspectErr, skills.ErrUnsafeSymlink) {
		return nil, row.InspectErr
	}
	if opts.onlyModified && row.State != skills.StateModified {
		return nil, nil
	}
	if row.State == skills.StateNotInstalled && opts.remove || row.State == skills.StateUpToDate && !opts.remove {
		return nil, nil
	}
	targetRoot, openErr := openSkillTargetRoot(dir)
	if openErr != nil {
		return nil, openErr
	}
	var obstructed bool
	var info os.FileInfo
	var statErr error
	if targetRoot != nil {
		obstructed, info, statErr = skills.CheckObstructionAtRoot(targetRoot, dir, name, false)
		_ = targetRoot.Close()
		if statErr != nil {
			return nil, statErr
		}
	}
	leaf := filepath.Join(dir, name)
	if row.State == skills.StateUnmanaged && (opts.remove || !opts.force) || row.State == skills.StateModified && !opts.force {
		if row.InspectErr != nil && !obstructed {
			return nil, row.InspectErr
		}
		return nil, nil
	}
	if opts.remove {
		return ref.applyRemove(a, row, opts)
	}
	if obstructed {
		return ref.applyObstruction(a, row, leaf, info, opts, replace)
	}
	return ref.applyInstall(a, row, leaf, opts, install)
}

func (ref skillTargetRef) applyRemove(a Account, row skills.SkillStatus, opts skillWorkOptions) (*pb.SetupPlannedChange, error) {
	if row.InspectErr != nil {
		return nil, row.InspectErr
	}
	name, dir := ref.skillName, ref.targetDir
	leaf := filepath.Join(dir, name)
	var files []skills.ChangedFile
	skillOpts := skills.Options{
		DryRun:                true,
		Strict:                true,
		SkipProtected:         true,
		RemoveModifiedTracked: opts.force && row.State == skills.StateModified,
		ChangedFiles:          &files,
	}
	if _, err := skills.Uninstall(dir, []string{name}, skillOpts); err != nil {
		return nil, err
	}
	change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, Summary: "Remove " + name + " in " + string(ref.target), Paths: []string{row.Path}}
	if opts.dryRun {
		return change, nil
	}
	var err error
	change.BackupPath, err = requiredBackup(a, opts.now, leaf)
	if err != nil {
		return nil, err
	}
	skillOpts.DryRun = false
	_, err = skills.Uninstall(dir, []string{name}, skillOpts)
	return ref.finishMutation(change, leaf, nil, false, files, err)
}

func (ref skillTargetRef) applyObstruction(a Account, row skills.SkillStatus, leaf string, info os.FileInfo, opts skillWorkOptions, replace skillObstructionReplace) (*pb.SetupPlannedChange, error) {
	summary, force, err := installPlanForState(row.State, opts.force)
	if err != nil || summary == "" || !force {
		return nil, err
	}
	name, dir := ref.skillName, ref.targetDir
	targetRoot, err := openSkillTargetRoot(dir)
	if err != nil {
		return nil, err
	}
	if targetRoot != nil {
		_, _, err = skills.CheckObstructionAtRoot(targetRoot, dir, name, true)
		_ = targetRoot.Close()
		if err != nil {
			return nil, err
		}
	}
	change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, Summary: summary + name + " in " + string(ref.target), Paths: []string{leaf}}
	if opts.dryRun {
		return change, nil
	}
	change.BackupPath, err = requiredBackup(a, opts.now, leaf)
	if err != nil {
		return nil, err
	}
	var files []skills.ChangedFile
	skillOpts := skills.Options{
		Strict:           true,
		SkipProtected:    true,
		CheckWriteParent: checkSkillWriteParent,
		ChangedFiles:     &files,
	}
	removed, err := replace(dir, name, skillOpts)
	if !removed && err != nil {
		return nil, err
	}
	return ref.finishMutation(change, leaf, info, true, files, err)
}

func (ref skillTargetRef) applyInstall(a Account, row skills.SkillStatus, leaf string, opts skillWorkOptions, install skillInstaller) (*pb.SetupPlannedChange, error) {
	summary, force, err := installPlanForState(row.State, opts.force)
	if err != nil || summary == "" {
		return nil, err
	}
	if row.InspectErr != nil {
		return nil, row.InspectErr
	}
	name, dir := ref.skillName, ref.targetDir
	var files []skills.ChangedFile
	skillOpts := skills.Options{
		DryRun:           true,
		Strict:           true,
		Force:            force,
		SkipProtected:    true,
		CheckWriteParent: checkSkillWriteParent,
		ChangedFiles:     &files,
	}
	if _, err := install(dir, []string{name}, skillOpts); err != nil {
		return nil, err
	}
	change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, Summary: summary + name + " in " + string(ref.target), Paths: []string{row.Path}}
	if opts.dryRun {
		return change, nil
	}
	if row.State != skills.StateNotInstalled {
		change.BackupPath, err = requiredBackup(a, opts.now, leaf)
		if err != nil {
			return nil, err
		}
	}
	skillOpts.DryRun = false
	_, err = install(dir, []string{name}, skillOpts)
	return ref.finishMutation(change, leaf, nil, false, files, err)
}

func installPlanForState(state skills.State, force bool) (summary string, useForce bool, err error) {
	switch state {
	case skills.StateNotInstalled:
		return "Install ", false, nil
	case skills.StateUpToDate:
		return "", false, nil
	case skills.StateNeedsReview:
		return "", false, skills.ErrUnsafeSymlink
	case skills.StateModified:
		return "Reset ", force, nil
	case skills.StateUnmanaged:
		return "Replace ", force, nil
	case skills.StateOutdated:
		return "Update ", false, nil
	}
	return "", false, nil
}

func (ref skillTargetRef) finishMutation(change *pb.SetupPlannedChange, leaf string, info os.FileInfo, obstructed bool, files []skills.ChangedFile, err error) (*pb.SetupPlannedChange, error) {
	if err == nil {
		return change, nil
	}
	if _, ok := errors.AsType[*skills.PruneError](err); ok {
		return change, err
	}
	backup := change.BackupPath
	instruction := "Restore the files for " + ref.skillName + " from the backup to the skill folder."
	if backup == "" {
		instruction = "Check the incomplete " + ref.skillName + " folder and remove the new files before trying again."
	}
	if obstructed {
		instruction = "Copy the backup to the original path."
		if info.Mode()&os.ModeSymlink != 0 {
			instruction = "Recreate the symbolic link at the original path. The backup text file contains its target."
		}
	}
	var restoreErr error
	if obstructed {
		restoreErr = skills.RestoreObstruction(ref.targetDir, ref.skillName, backup, info, files)
	} else {
		restoreErr = skills.RestoreBackup(ref.targetDir, ref.skillName, backup, files)
	}
	if restoreErr != nil {
		return nil, errors.Join(err, &restoreError{source: backup, destination: leaf, instruction: instruction})
	}
	return nil, fmt.Errorf("could not change %s: %w", ref.skillName, err)
}

func (h *Host) resolveSkillNotes(a Account, state *AccountState, refs []skillTargetRef, dryRun bool, now time.Time, res *pb.SetDevtoolsResponse) {
	for _, ref := range refs {
		if ref.kind == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_TARGET_UNCONFIGURED {
			var work skillWork
			wroteTarget := work.apply(a, skillLocation{target: ref.target, dir: ref.targetDir}, skills.Names(), skillWorkOptions{dryRun: dryRun, now: now})
			res.Changes = append(res.Changes, work.changes...)
			res.Warnings = append(res.Warnings, work.warnings...)
			if len(work.failures) == 0 {
				if !dryRun {
					appendUniqueTarget(state, ref.target)
				}
				res.Changes = append(res.Changes, &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, Summary: "Enable " + string(ref.target) + " skills", Paths: []string{ref.targetDir}})
			} else {
				if !dryRun && wroteTarget {
					appendUniqueTarget(state, ref.target)
				}
				recordSetupFailure(res, errors.Join(work.failures...), "Couldn’t set up "+string(ref.target)+" skills.")
			}
			continue
		}
		change, err := h.resolveSkillNote(a, ref, dryRun, now)
		if change != nil {
			res.Changes = append(res.Changes, change)
		}
		if prune, ok := errors.AsType[*skills.PruneError](err); ok {
			res.Warnings = appendSkillPruneWarnings(res.Warnings, prune)
		} else {
			recordSetupFailure(res, err, "Couldn’t repair "+ref.skillName+".")
		}
	}
}

func (h *Host) resolveSkillNote(a Account, ref skillTargetRef, dryRun bool, now time.Time) (*pb.SetupPlannedChange, error) {
	replace := ref.kind == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED || ref.kind == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED
	return ref.apply(a, false, replace, dryRun, now, skills.Install, skills.ReplaceObstruction)
}
