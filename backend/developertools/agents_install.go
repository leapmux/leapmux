package developertools

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

func skillNoteID(target skills.Target, skillName string) string {
	return fmt.Sprintf("skill:%s:%s", target, skillName)
}

type skillTargetRef struct {
	target    skills.Target
	targetDir string
	skillName string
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

func (h *Host) allInspectableTargets(a Account, state AccountState) []skills.Target {
	targets := h.configuredOrDiscoveredTargets(a, state)
	if state.SkillTargets == nil {
		// configuredOrDiscoveredTargets already called DiscoverUserTargets.
		return targets
	}
	for _, t := range skills.DiscoverUserTargets(a.Home, h.cfg.Getenv) {
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}
	return targets
}

func (h *Host) inspectAgents(ctx context.Context, a Account, state AccountState) agentsInspection {
	catalog := skills.Catalog()
	totalSkills := int32(len(catalog))

	targets := h.configuredOrDiscoveredTargets(a, state)
	if !state.AgentsEnabled {
		// When OFF, also scan discovered targets so preserved locally edited
		// skills still surface with SKILL_EDITED (can_resolve: false).
		targets = h.allInspectableTargets(a, state)
	}

	out := agentsInspection{
		resolvableNotes: make(map[string]skillTargetRef),
	}

	targetDirs := make([]string, 0, len(targets))
	installedSet := make(map[string]bool)
	var notes []*pb.SetupNote

	for _, target := range targets {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		if err != nil || dir == "" {
			continue
		}
		targetDirs = append(targetDirs, dir)
		rows, err := InspectSkillRoot(ctx, dir)
		if err != nil {
			if ctx.Err() == nil {
				notes = append(notes, &pb.SetupNote{
					Id:          fmt.Sprintf("skill:%s:inspect-error", target),
					Capability:  pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
					Kind:        pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED,
					Title:       fmt.Sprintf("Could not inspect skills in %s", target),
					Message:     fmt.Sprintf("LeapMux could not inspect %s (%v).", dir, err),
					Path:        dir,
					SkillTarget: string(target),
					CanResolve:  false,
				})
			}
			continue
		}
		for _, row := range rows {
			switch row.State {
			case skills.StateUpToDate, skills.StateOutdated:
				installedSet[row.Name] = true
			case skills.StateModified:
				installedSet[row.Name] = true
				noteID := skillNoteID(target, row.Name)
				canResolve := state.AgentsEnabled
				if canResolve {
					out.resolvableNotes[noteID] = skillTargetRef{
						target:    target,
						targetDir: dir,
						skillName: row.Name,
					}
				}
				notes = append(notes, &pb.SetupNote{
					Id:          noteID,
					Capability:  pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
					Kind:        pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_EDITED,
					Title:       fmt.Sprintf("%s was edited locally", row.Name),
					Message:     fmt.Sprintf("%s has local edits, so LeapMux leaves it untouched.", row.Path),
					Path:        row.Path,
					SkillName:   row.Name,
					SkillTarget: string(target),
					CanResolve:  canResolve,
				})
			case skills.StateUnmanaged:
				noteID := skillNoteID(target, row.Name)
				canResolve := state.AgentsEnabled
				if canResolve {
					out.resolvableNotes[noteID] = skillTargetRef{
						target:    target,
						targetDir: dir,
						skillName: row.Name,
					}
				}
				notes = append(notes, &pb.SetupNote{
					Id:          noteID,
					Capability:  pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
					Kind:        pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_UNMANAGED,
					Title:       fmt.Sprintf("%s is not managed by LeapMux", row.Name),
					Message:     fmt.Sprintf("%s already exists outside LeapMux, so LeapMux leaves it untouched.", row.Path),
					Path:        row.Path,
					SkillName:   row.Name,
					SkillTarget: string(target),
					CanResolve:  canResolve,
				})
			case skills.StateNotInstalled, skills.StateNeedsReview:
				// Absent or needs-review skills are not installed and require no action note here.
			}
		}
	}

	installedCount := int32(len(installedSet))
	out.anyInstalled = installedCount > 0

	capState := pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF
	if state.AgentsEnabled {
		capState = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON
	}

	out.status = &pb.SetupCapabilityStatus{
		Capability:      pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
		State:           capState,
		SkillTargets:    targetDirs,
		InstalledSkills: installedCount,
		TotalSkills:     totalSkills,
		Notes:           notes,
	}
	return out
}

func (h *Host) syncAgents(
	a Account,
	state *AccountState,
	resolveIDs map[string]bool,
	force bool,
	dryRun bool,
	now time.Time,
) ([]*pb.SetupPlannedChange, error) {
	targets := skills.DiscoverUserTargets(a.Home, h.cfg.Getenv)
	names := skills.Names()
	var changes []*pb.SetupPlannedChange

	for _, target := range targets {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		if err != nil {
			return changes, err
		}
		if !dryRun {
			if err := validateDestinationPath(a, dir); err != nil {
				return changes, err
			}
		}
		// Back up any skill explicitly resolved or force-overwritten.
		handled := make(map[string]bool)
		for _, name := range names {
			noteID := skillNoteID(target, name)
			if !force && !resolveIDs[noteID] {
				continue
			}
			s, ok := skills.Lookup(name)
			if !ok {
				continue
			}
			st := skills.InspectOne(dir, s)
			if st.State == skills.StateModified || st.State == skills.StateUnmanaged {
				ch, err := h.resolveSkillNote(a, skillTargetRef{
					target:    target,
					targetDir: dir,
					skillName: name,
				}, dryRun, now)
				if err != nil {
					return changes, err
				}
				handled[name] = true
				if ch != nil {
					changes = append(changes, ch)
				}
			}
		}

		// Sync remaining skills without touching protected (edited/unmanaged) copies.
		remaining := make([]string, 0, len(names))
		for _, name := range names {
			if !handled[name] {
				remaining = append(remaining, name)
			}
		}
		if len(remaining) > 0 {
			outcomes, err := skills.Install(dir, remaining, skills.Options{
				Force:         force,
				SkipProtected: !force,
				DryRun:        dryRun,
			})
			if err != nil {
				return changes, err
			}
			for _, o := range outcomes {
				if o.Action == skills.ActionInstalled || o.Action == skills.ActionUpdated {
					changes = append(changes, &pb.SetupPlannedChange{
						Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
						Summary:    fmt.Sprintf("%s skill %s in %s", o.Action, o.Name, target),
						Paths:      []string{o.Path},
					})
				}
			}
		}
	}

	if !dryRun {
		targetStrings := make([]string, len(targets))
		for i, t := range targets {
			targetStrings[i] = string(t)
		}
		state.AgentsEnabled = true
		state.EnabledSkills = names
		state.SkillTargets = &targetStrings
	}
	return changes, nil
}

func (h *Host) removeAgents(a Account, state *AccountState, force, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, error) {
	targets := h.allInspectableTargets(a, *state)
	names := skills.Names()
	var changes []*pb.SetupPlannedChange

	for _, target := range targets {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		if err != nil {
			return changes, err
		}
		if !dryRun {
			if err := validateDestinationPath(a, dir); err != nil {
				return changes, err
			}
		}
		backupPaths := make(map[string]string)
		if force && !dryRun {
			for _, name := range names {
				s, ok := skills.Lookup(name)
				if !ok {
					continue
				}
				st := skills.InspectOne(dir, s)
				if st.State == skills.StateModified || st.State == skills.StateUnmanaged {
					bPath, bErr := backupFile(a, now, filepath.Join(dir, name))
					if bErr != nil {
						return changes, fmt.Errorf("back up skill %s: %w", name, bErr)
					}
					backupPaths[name] = bPath
				}
			}
		}
		outcomes, err := skills.Uninstall(dir, names, skills.Options{
			Force:         force,
			SkipProtected: !force,
			DryRun:        dryRun,
		})
		if err != nil {
			return changes, err
		}
		for _, o := range outcomes {
			if o.Action == skills.ActionRemoved {
				changes = append(changes, &pb.SetupPlannedChange{
					Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
					Summary:    fmt.Sprintf("Remove skill %s from %s", o.Name, target),
					Paths:      []string{o.Path},
					BackupPath: backupPaths[o.Name],
				})
			}
		}
	}

	if !dryRun {
		state.AgentsEnabled = false
		state.EnabledSkills = nil
		state.SkillTargets = nil
	}
	return changes, nil
}

func (h *Host) resolveSkillNote(a Account, ref skillTargetRef, dryRun bool, now time.Time) (*pb.SetupPlannedChange, error) {
	skillDir := filepath.Join(ref.targetDir, ref.skillName)
	var backupPath string
	if !dryRun {
		if err := validateDestinationPath(a, ref.targetDir); err != nil {
			return nil, err
		}
		var err error
		backupPath, err = backupFile(a, now, skillDir)
		if err != nil {
			return nil, fmt.Errorf("back up skill %s: %w", ref.skillName, err)
		}
	}
	outcomes, err := skills.Install(ref.targetDir, []string{ref.skillName}, skills.Options{
		Force:  true,
		DryRun: dryRun,
	})
	if err != nil {
		return nil, err
	}
	path := filepath.Join(skillDir, "SKILL.md")
	if len(outcomes) > 0 && outcomes[0].Path != "" {
		path = outcomes[0].Path
	}
	return &pb.SetupPlannedChange{
		Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
		Summary:    fmt.Sprintf("Restore %s in %s", ref.skillName, ref.target),
		Paths:      []string{path},
		BackupPath: backupPath,
	}, nil
}
