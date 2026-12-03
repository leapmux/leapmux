package developertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"google.golang.org/protobuf/proto"
)

func skillKey(name string) *pb.SetupKey {
	return &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: name}}
}
func skillTargetKey(id string) *pb.SetupKey {
	return &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: id}}
}
func updatesKey() *pb.SetupKey {
	return &pb.SetupKey{Option: &pb.SetupKey_StartupUpdates{StartupUpdates: &pb.SetupUnit{}}}
}

type skillRoot struct {
	target   skills.Target
	path     string
	pin      skills.PinnedRoot
	eligible bool
	reason   string
	err      error
}
type installedSkill struct {
	root       *skillRoot
	skill      skills.Skill
	marker     *skills.Marker
	markerFile *fileResource
	files      []*fileResource
	occupied   bool
	problem    string
}
type skillInventory struct {
	suspended    bool
	problem      error
	policy       skills.WorkerState
	policyFile   *fileResource
	hadSelection bool
	rootOptions  []*skillRoot
	copies       []*installedSkill
}

func PolicyStoreIdentity(path string) (string, error) {
	p, e := inspectParent(filepath.Join(path, skills.WorkerStateFileName))
	if e != nil {
		return "", e
	}
	defer p.close()
	if len(p.remaining) != 1 {
		return "", errors.New("the Worker policy store is missing")
	}
	id, e := inspectIdentity(p.dir)
	return id.object, e
}
func inspectSkillRootPin(path string) (skills.PinnedRoot, bool, error) {
	pin := skills.PinnedRoot{Path: path}
	p, e := inspectParent(filepath.Join(path, skills.MarkerFileName))
	if e != nil {
		return pin, false, e
	}
	defer p.close()
	id, e := inspectIdentity(p.dir)
	if e != nil {
		return pin, false, e
	}
	if !localSkillVolume(p.dir) || !ownedProfileDirectory(p.dir) {
		return pin, false, errors.New("this skill directory needs a private local coordinator")
	}
	pin.ParentID = p.ancestry
	pin.Volume = filesystemVolume(id.object)
	if len(p.remaining) == 1 {
		pin.DirectoryID = id.object
		parent, e := inspectParent(path)
		if e != nil {
			return pin, false, e
		}
		pin.ParentID = parent.ancestry
		parent.close()
	}
	return pin, true, nil
}
func (h *Host) inspectSkills(ctx context.Context, scan *inventory, state *pb.SetupAccountState) error {
	si := &skillInventory{}
	scan.skills = si
	si.policy.Targets = []skills.Target{skills.TargetAgents}
	if h.config.PolicyDirectory != "" && h.principal != nil && h.principal.PolicyStoreID != "" {
		storeID, err := PolicyStoreIdentity(h.config.PolicyDirectory)
		if err != nil || storeID != h.principal.PolicyStoreID {
			return errors.New("the bound Worker policy store changed")
		}
		path := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
		o, err := observeRegular(ctx, path, true)
		if err != nil {
			return err
		}
		si.policyFile = &fileResource{observed: true, file: o, row: &pb.SetupResource{Id: digestParts("skill-policy", storeID), Path: path}}
		if o.missing == "" {
			si.policy, err = skills.DecodeWorkerState(o.content)
			if err != nil {
				return err
			}
			si.hadSelection = true
		}
		if policyIsSuspended(state, si.policy.PolicyBinding) {
			si.suspended = true
			si.policy.AutoSync = false
		}
	} else if saved := state.GetStandaloneSkills(); saved != nil {
		si.hadSelection = true
		si.policy.Enabled = slices.Clone(saved.SelectedSkills)
		si.policy.Targets = []skills.Target{}
		for _, s := range saved.SelectedTargets {
			si.policy.Targets = append(si.policy.Targets, skills.Target(s))
		}
	}
	group := &pb.SetupOption{Key: toolKey(pb.SetupTool_SETUP_TOOL_SKILLS), Applicable: true}
	if si.hadSelection {
		group.SavedChoice = proto.Bool(len(si.policy.Enabled) > 0 && len(si.policy.Targets) > 0)
	}
	scan.reply.Options = append(scan.reply.Options, group)
	targets := skills.DiscoverUserTargets(scan.account.Home, h.config.Getenv)
	for _, t := range si.policy.Targets {
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}
	for _, t := range h.extraTargets {
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}
	if h.command != nil && len(h.localSkillRoots) > 0 {
		targets = slices.Clone(h.extraTargets)
	}
	for _, t := range targets {
		path, err := skills.UserTargetDir(scan.account.Home, t, h.config.Getenv)
		if override, ok := h.localSkillRoots[t]; ok {
			path, err = override, nil
		}
		if err != nil {
			return err
		}
		root := &skillRoot{target: t, path: path}
		root.pin, root.eligible, err = inspectSkillRootPin(path)
		if err != nil {
			root.reason = err.Error()
			root.err = err
		}
		if saved, ok := si.policy.ResolvedRoots[t]; ok && saved != root.pin {
			root.reason = "Review the changed skill directory before saving its new identity."
		}
		si.rootOptions = append(si.rootOptions, root)
		opt := &pb.SetupOption{Key: skillTargetKey(string(t)), Applicable: root.eligible, SelectedByDefault: t == skills.TargetAgents, ResolvedPaths: []string{path}, Reason: root.reason}
		if si.hadSelection {
			opt.SavedChoice = proto.Bool(slices.Contains(si.policy.Targets, t))
		}
		scan.reply.Options = append(scan.reply.Options, opt)
	}
	if si.policyFile != nil {
		scan.reply.Options = append(scan.reply.Options, &pb.SetupOption{Key: updatesKey(), Applicable: true, SavedChoice: proto.Bool(si.policy.AutoSync)})
	}
	for _, s := range skills.Catalog() {
		opt := &pb.SetupOption{Key: skillKey(s.Name), Applicable: true, SelectedByDefault: true}
		if si.hadSelection {
			opt.SavedChoice = proto.Bool(slices.Contains(si.policy.Enabled, s.Name))
		}
		scan.reply.Options = append(scan.reply.Options, opt)
		for _, root := range si.rootOptions {
			instance := &installedSkill{root: root, skill: s}
			si.copies = append(si.copies, instance)
			dir := filepath.Join(root.path, s.Name)
			markerPath := filepath.Join(dir, skills.MarkerFileName)
			m, err := observeRegular(ctx, markerPath, true)
			id := digestParts("skill-marker", string(root.target), s.Name)
			instance.markerFile = &fileResource{observed: err == nil, file: m, row: &pb.SetupResource{Id: id, Path: markerPath, Key: skillKey(s.Name)}}
			if err != nil {
				instance.problem = err.Error()
			} else if m.missing == "" {
				instance.occupied = true
				instance.marker, err = skills.DecodeMarker(m.content, s.Name)
				if err != nil {
					instance.problem = "The existing skill marker needs review."
				}
			}
			hashes := map[string]string{}
			if instance.marker != nil {
				maps.Copy(hashes, instance.marker.Files)
			}
			for _, f := range s.Files {
				hashes[f.RelPath] = ""
			}
			for _, rel := range slices.Sorted(maps.Keys(hashes)) {
				path := filepath.Join(dir, filepath.FromSlash(rel))
				id := digestParts("skill-file", string(root.target), s.Name, rel)
				row := &pb.SetupResource{Id: id, Name: rel, Path: path, Key: skillKey(s.Name), Qualifiers: []*pb.SetupKey{skillTargetKey(string(root.target)), toolKey(pb.SetupTool_SETUP_TOOL_SKILLS)}}
				o, err := observeRegular(ctx, path, false)
				r := &fileResource{row: row, file: o, observed: err == nil, skill: instance}
				if err == nil && o.missing == "" {
					instance.occupied = true
				}
				baseline := ""
				if instance.marker != nil {
					baseline = instance.marker.Files[rel]
				}
				bundled := slices.IndexFunc(s.Files, func(f skills.SkillFile) bool { return f.RelPath == rel })
				wanted := ""
				if bundled >= 0 {
					wanted = s.Files[bundled].ContentHash
				}
				switch {
				case err != nil:
					row.State = pb.SetupState_SETUP_STATE_NEEDS_REVIEW
					row.Reason = err.Error()
				case !root.eligible || instance.problem != "":
					row.State = pb.SetupState_SETUP_STATE_NEEDS_REVIEW
					row.Reason = root.reason + instance.problem
				case o.missing != "":
					row.State = pb.SetupState_SETUP_STATE_ABSENT
				case o.identity.links != 1:
					row.State = pb.SetupState_SETUP_STATE_NEEDS_REVIEW
					row.Reason = "The skill file has multiple directory entries."
				case baseline == "":
					row.State = pb.SetupState_SETUP_STATE_UNMANAGED
				case baseline != o.digest:
					row.State = pb.SetupState_SETUP_STATE_MODIFIED
				case wanted != o.digest:
					row.State = pb.SetupState_SETUP_STATE_OUTDATED
				default:
					row.State = pb.SetupState_SETUP_STATE_CURRENT
				}
				row.Revision = digestParts("skill-revision", path, o.revision(), baseline, wanted, s.ContentHash)
				for _, owned := range state.GetManagedFiles() {
					if owned.ResourceId == id {
						r.managed = owned
						break
					}
				}
				instance.files = append(instance.files, r)
				scan.files[id] = r
				scan.reply.Resources = append(scan.reply.Resources, row)
			}
		}
	}
	return nil
}

func (h *Host) planSkills(ctx context.Context, s journalStore, scan *inventory, intent *pb.SetupIntent, fields map[string]bool, repairs map[string]*pb.SetupRepair, out *destinationPlan) error {
	si := scan.skills
	requested := slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_SKILLS)
	if si.problem != nil {
		if h.command != nil {
			return si.problem
		}
		if requested || slices.ContainsFunc(intent.Changes, func(c *pb.SetupChoice) bool { return c.Key.GetStartupUpdates() != nil }) {
			out.add(&plannedChange{review: &pb.SetupChange{Id: "unavailable-skills", ResourceId: "unavailable-skills", Key: toolKey(pb.SetupTool_SETUP_TOOL_SKILLS), Action: pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, Summary: "The Worker’s saved skill settings need review."}, outcome: pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, recovery: pb.SetupRecovery_SETUP_RECOVERY_REINSPECT})
		}
		return nil
	}

	if choice := startupPolicyChoice(intent); choice != nil {
		if err := h.planStartupPolicy(scan, s.principal, choice.Selected, out); err != nil {
			return err
		}
	}
	if !requested && !slices.ContainsFunc(intent.Repairs, func(r *pb.SetupRepair) bool {
		return scan.files[r.ResourceId] != nil && scan.files[r.ResourceId].skill != nil
	}) {
		return nil
	}
	var targets []skills.Target
	var names []string
	var unresolved bool
	unit := digestParts("skill-selection", s.principal.WorkerID, s.principal.PolicyStoreID)
	for _, root := range si.rootOptions {
		if included(fields, skillTargetKey(string(root.target))) {
			targets = append(targets, root.target)
			if !root.eligible {
				out.response.Notes = append(out.response.Notes, root.reason)
				unresolved = true
			}
		}
	}
	for _, n := range skills.Names() {
		if included(fields, skillKey(n)) {
			names = append(names, n)
		}
	}
	var next skills.WorkerState
	var err error
	if h.command != nil {
		next = si.policy
		if h.command.policy != nil {
			next = *h.command.policy
		}
		names = next.Enabled
		targets = next.Targets
	} else {
		next, err = skills.ConfigureSelection(si.policy, names, targets, included(fields, updatesKey()))
		if err != nil {
			return err
		}
	}
	next.ResolvedRoots = map[skills.Target]skills.PinnedRoot{}
	if si.policyFile != nil {
		next.PolicyBinding = &pb.SetupPolicyBinding{AuthorityId: s.principal.AuthorityID, WorkerId: s.principal.WorkerID, OwnerId: s.principal.UserID, StoreId: s.principal.PolicyStoreID}
	}
	remove := intent.Mode == pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	var joining, leaving, retained []string
	start := len(out.changes)
	for _, root := range si.rootOptions {
		if slices.Contains(targets, root.target) && si.policyFile != nil {
			next.ResolvedRoots[root.target] = root.pin
			if root.pin.DirectoryID == "" && root.eligible && requested && (h.command == nil || h.command.policy != nil) {
				proof := filepath.Join(root.path, ".leapmux-directory-identity")
				o, err := observeRegular(ctx, proof, false)
				if err != nil {
					return err
				}
				r := &fileResource{file: o, row: &pb.SetupResource{Id: digestParts("skill-root", root.path), Key: skillTargetKey(string(root.target)), Path: proof}}
				c := fileChange(r, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, "Create the skill directory and record its identity.")
				c.review.UnitId = unit
				c.review.Paths = []string{root.path}
				c.prepare(r, nil, nil, "", "")
				c.step.CreateSkillRoot = root.path
				out.add(c)
			}
		}
	}
	for _, copy := range si.copies {
		var work skillWork
		removeCopy := remove
		copyUnit := unit
		if h.command != nil {
			var ok bool
			work, ok = h.command.work[copy.root.target][copy.skill.Name]
			if !ok {
				continue
			}
			removeCopy = work.remove
			if h.command.startup {
				copyUnit = digestParts("skill-update", copy.root.path, copy.skill.Name)
			}
		}
		selected := slices.Contains(targets, copy.root.target) && slices.Contains(names, copy.skill.Name)
		was := slices.Contains(si.policy.Targets, copy.root.target) && slices.Contains(si.policy.Enabled, copy.skill.Name)
		targetedRepair := slices.ContainsFunc(copy.files, func(f *fileResource) bool { return repairs[f.row.Id] != nil })
		if h.command == nil && !targetedRepair && (!requested || !selected) {
			if was && !selected {
				for _, f := range copy.files {
					if f.file.missing == "" {
						retained = append(retained, f.row.Path)
						if si.policy.AutoSync {
							leaving = append(leaving, f.row.Path)
						}
					}
				}
			}
			continue
		}
		if !copy.root.eligible || copy.problem != "" {
			if h.command != nil {
				if info, e := os.Lstat(copy.root.path); e == nil && info.Mode().IsRegular() {
					return fmt.Errorf("skill root %s is not a directory", copy.root.path)
				}
				return fmt.Errorf("%w: %s", skills.ErrUnsafeSymlink, copy.root.path)
			}
			unresolved = true
			out.response.Notes = append(out.response.Notes, "Review "+copy.root.path+" before managing "+copy.skill.Name+".")
			continue
		}
		if h.command != nil {
			protected := slices.IndexFunc(copy.files, func(f *fileResource) bool {
				return f.row.State == pb.SetupState_SETUP_STATE_UNMANAGED || f.row.State == pb.SetupState_SETUP_STATE_MODIFIED
			})
			if bad := slices.IndexFunc(copy.files, func(f *fileResource) bool {
				return !f.observed || f.row.State == pb.SetupState_SETUP_STATE_NEEDS_REVIEW
			}); bad >= 0 {
				return fmt.Errorf("%w: %s", skills.ErrUnsafeSymlink, copy.files[bad].row.Path)
			}
			if removeCopy && !work.options.Force && protected >= 0 && work.options.SkipProtected {
				c := fileChange(copy.files[protected], pb.SetupAction_SETUP_ACTION_REMOVE_OWNED, "Keep the skill because it contains a local edit.")
				c.outcome = pb.SetupOutcome_SETUP_OUTCOME_SKIPPED
				out.add(c)
				continue
			}
		}
		if !removeCopy && !targetedRepair && (h.command == nil || h.command.startup) {
			if reason := overlapReason(copy, si.copies, targets); reason != "" {
				out.response.Notes = append(out.response.Notes, reason)
				continue
			}
		}
		current := map[string]string{}
		if copy.marker != nil {
			maps.Copy(current, copy.marker.Files)
		}
		desired := maps.Clone(current)
		physical := []string{digestParts("skill", copy.root.pin.ParentID, copy.root.pin.Path, copy.skill.Name), digestParts("skill-root-and-name", copy.root.path, copy.skill.Name)}
		for _, f := range copy.files {
			r := repairs[f.row.Id]
			if targetedRepair && r == nil {
				continue
			}
			bundleIdx := slices.IndexFunc(copy.skill.Files, func(file skills.SkillFile) bool { return file.RelPath == f.row.Name })
			var bundled *skills.SkillFile
			if bundleIdx >= 0 {
				bundled = &copy.skill.Files[bundleIdx]
			}
			retiring := removeCopy || bundled == nil
			if !retiring && next.AutoSync && (!was || !si.policy.AutoSync) {
				joining = append(joining, f.row.Path)
			}
			if (!next.AutoSync || !selected) && was && si.policy.AutoSync {
				leaving = append(leaving, f.row.Path)
			}
			if retiring && f.file.missing != "" {
				delete(desired, f.row.Name)
				continue
			}
			if retiring && current[f.row.Name] == "" && r == nil && !work.options.Force {
				retained = append(retained, f.row.Path)
				continue
			}
			action := pb.SetupAction_SETUP_ACTION_INSTALL_SKILL
			if retiring {
				action = pb.SetupAction_SETUP_ACTION_REMOVE_OWNED
			}
			c := fileChange(f, action, "Install "+copy.skill.Name+" in "+copy.root.path)
			c.review.UnitId = copyUnit
			if !f.observed || f.row.State == pb.SetupState_SETUP_STATE_NEEDS_REVIEW {
				unresolved = true
				c.needsReview(f.row.Reason)
				out.add(c)
				continue
			}
			protected := f.row.State == pb.SetupState_SETUP_STATE_UNMANAGED || f.row.State == pb.SetupState_SETUP_STATE_MODIFIED
			if protected {
				if h.command != nil {
					switch {
					case work.options.Force:
						r = &pb.SetupRepair{ResourceId: f.row.Id, Revision: f.row.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}
					case work.options.SkipProtected:
						c.outcome = pb.SetupOutcome_SETUP_OUTCOME_SKIPPED
						c.review.Summary = "Keep the local skill file."
						out.add(c)
						continue
					default:
						if f.row.State == pb.SetupState_SETUP_STATE_UNMANAGED {
							return skills.ErrSkillUnmanaged
						}
						return skills.ErrSkillModified
					}
				}
				if r == nil && f.managed.GetKeptRevision() == f.row.Revision {
					retained = append(retained, f.row.Path)
					continue
				}
				if r == nil {
					c.needsReview("Review the local skill file before replacing it.")
					c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
					unresolved = true
					out.add(c)
					continue
				}
				if r.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
					c = keepFile(f)
					c.review.UnitId = copyUnit
					c.step.UnitId = copyUnit
					out.add(c)
					retained = append(retained, f.row.Path)
					continue
				}
				if !s.principal.CanReadFiles && h.command == nil {
					return ErrFileReadRequired
				}
				c.review.Action = pb.SetupAction_SETUP_ACTION_BACK_UP_AND_REPLACE
				if h.command == nil {
					disk, e := observeRegular(ctx, f.row.Path, true)
					if e != nil {
						return e
					}
					if disk.revision() != f.file.revision() {
						return ErrReviewChanged
					}
					newText := ""
					if !retiring {
						newText = bundled.Content
					}
					c.review.Diff = skills.UnifiedDiff("a/"+f.row.Name, "b/"+f.row.Name, string(disk.content), newText)
				}
			}
			if retiring {
				c.review.Summary = "Remove the reviewed skill file."
				c.prepare(f, nil, nil, "", "")
				c.step.RemoveFile = true
				delete(desired, f.row.Name)
			} else {
				if f.row.State == pb.SetupState_SETUP_STATE_CURRENT {
					continue
				}
				c.prepare(f, []byte(bundled.Content), nil, "", "")
				desired[f.row.Name] = bundled.ContentHash
			}
			c.step.PhysicalKeys = physical
			c.step.FileReadRequired = protected && h.command == nil
			out.add(c)
		}
		if !maps.Equal(desired, current) || !removeCopy && len(desired) > 0 && copy.marker != nil && copy.marker.Version != skills.BundledVersion() {
			f := copy.markerFile
			c := fileChange(f, pb.SetupAction_SETUP_ACTION_INSTALL_SKILL, "Update the ownership marker for "+copy.skill.Name+".")
			c.review.UnitId = copyUnit
			if len(desired) == 0 {
				c.prepare(f, nil, nil, "", "")
				c.step.RemoveFile = true
			} else {
				data, err := skills.RecordBytes(skills.NewMarker(copy.skill, desired))
				if err != nil {
					return err
				}
				c.prepare(f, data, nil, "", "")
			}
			c.step.PhysicalKeys = physical
			out.add(c)
		}
	}
	if remove {
		next.Enabled = slices.DeleteFunc(slices.Clone(si.policy.Enabled), func(n string) bool { return slices.Contains(names, n) })
		next.Targets = slices.Clone(si.policy.Targets)
		next.AutoSync = si.policy.AutoSync
	}
	if requested && (h.command == nil || h.command.policy != nil) {
		c, err := h.skillPolicyChange(scan, next, unit)
		if err != nil {
			return err
		}
		if c != nil {
			c.review.FilesJoiningUpdates = joining
			c.review.FilesLeavingUpdates = leaving
			c.review.RetainedFiles = retained
			out.add(c)
		}
	}
	if unresolved {
		for _, c := range out.changes[start:] {
			if c.review.Actionable {
				c.review.Actionable = false
				c.step = nil
				c.outcome = pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED
				c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
			}
		}
	}
	return nil
}

// A startup-only choice keeps the Worker's enrolled files and pinned roots.
func startupPolicyChoice(intent *pb.SetupIntent) *pb.SetupChoice {
	if intent.GetMode() != pb.SetupMode_SETUP_MODE_CONFIGURE || slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_SKILLS) {
		return nil
	}
	for _, c := range intent.Changes {
		if c.Key.GetStartupUpdates() != nil {
			return c
		}
	}
	return nil
}

func (h *Host) planStartupPolicy(scan *inventory, p Principal, enabled bool, out *destinationPlan) error {
	si := scan.skills
	if si.policyFile == nil {
		return errors.New("startup updates require a bound Worker policy")
	}
	binding := &pb.SetupPolicyBinding{AuthorityId: p.AuthorityID, WorkerId: p.WorkerID, OwnerId: p.UserID, StoreId: p.PolicyStoreID}
	if si.policy.PolicyBinding != nil && !sameBinding(si.policy.PolicyBinding, binding) {
		return errors.New("the saved startup policy belongs to another Worker registration")
	}
	if si.policy.AutoSync == enabled {
		return nil
	}
	next := si.policy
	next.PolicyBinding = binding
	next.AutoSync = enabled
	change, err := h.skillPolicyChange(scan, next, digestParts("startup-policy", p.WorkerID, p.PolicyStoreID))
	if err != nil || change == nil {
		return err
	}
	change.review.Summary = "Change automatic skill updates at Worker startup."
	change.review.Before = fmt.Sprint(si.policy.AutoSync)
	change.review.After = fmt.Sprint(enabled)
	for _, t := range next.Targets {
		pin := next.ResolvedRoots[t]
		if len(next.Enabled) == 0 {
			continue
		}
		if pin.Path == "" || pin.DirectoryID == "" {
			out.response.Notes = append(out.response.Notes, "Review skill root "+string(t)+" before using it for startup updates.")
			continue
		}
		for _, name := range next.Enabled {
			bundle, ok := skills.Lookup(name)
			if !ok {
				continue
			}
			for _, file := range bundle.Files {
				path := filepath.Join(pin.Path, name, filepath.FromSlash(file.RelPath))
				if enabled {
					change.review.FilesJoiningUpdates = append(change.review.FilesJoiningUpdates, path)
				} else {
					change.review.FilesLeavingUpdates = append(change.review.FilesLeavingUpdates, path)
				}
			}
		}
	}
	if !enabled {
		for _, copy := range si.copies {
			saved, ok := next.ResolvedRoots[copy.root.target]
			if !ok || saved != copy.root.pin || !slices.Contains(next.Targets, copy.root.target) || !slices.Contains(next.Enabled, copy.skill.Name) {
				continue
			}
			for _, file := range copy.files {
				if file.observed && file.file.missing == "" {
					change.review.RetainedFiles = append(change.review.RetainedFiles, file.row.Path)
				}
			}
		}
	}
	out.add(change)
	return nil
}

var ErrFileReadRequired = errors.New("file:read is required to compare or replace a protected skill file")

func (h *Host) skillPolicyChange(scan *inventory, next skills.WorkerState, unit string) (*plannedChange, error) {
	si := scan.skills
	if f := si.policyFile; f != nil {
		data, err := skills.RecordBytes(next)
		if err != nil {
			return nil, err
		}
		if string(data) == string(f.file.content) && !si.suspended {
			return nil, nil
		}
		c := fileChange(f, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, "Save the selected skills and startup setting on this Worker.")
		c.review.UnitId = unit
		c.review.Key = updatesKey()
		c.prepare(f, data, nil, "", "")
		c.step.ConfirmPolicy = proto.CloneOf(next.PolicyBinding)
		if string(data) == string(f.file.content) {
			// Only the saved authorization changed. Preserve the policy file.
			c.step.Path = ""
			c.step.ReviewedPayload = nil
		}
		c.review.Before = fmt.Sprintf("Startup updates %t. Skills %v. Directories %v.", si.policy.AutoSync, si.policy.Enabled, si.policy.Targets)
		c.review.After = fmt.Sprintf("Startup updates %t. Skills %v. Directories %v.", next.AutoSync, next.Enabled, next.Targets)

		c.step.PhysicalKeys = []string{digestParts("worker-policy", h.principal.PolicyStoreID)}
		return c, nil
	}
	if si.hadSelection && slices.Equal(si.policy.Targets, next.Targets) && slices.Equal(si.policy.Enabled, next.Enabled) {
		return nil, nil
	}
	id := digestParts("standalone-skill-selection", scan.account.destinationID())
	c := &plannedChange{review: &pb.SetupChange{Id: id, UnitId: unit, ResourceId: id, Key: toolKey(pb.SetupTool_SETUP_TOOL_SKILLS), Action: pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, Summary: "Save this OS account's skill selection.", Actionable: true}, outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED}
	standalone := &pb.SetupStandaloneSkills{SelectedSkills: slices.Clone(next.Enabled)}
	for _, t := range next.Targets {
		standalone.SelectedTargets = append(standalone.SelectedTargets, string(t))
	}
	c.step = &pb.SetupJournalStep{UnitId: unit, ChangeId: id, StandaloneSelection: standalone, PhysicalKeys: []string{id}}
	return c, nil
}

func overlapReason(target *installedSkill, copies []*installedSkill, selected []skills.Target) string {
	for _, other := range copies {
		if other == target || other.skill.Name != target.skill.Name {
			continue
		}
		redundant := sameDirectory(target.root.path, other.root.path) || skillRootsOverlap(target.root.target, other.root.target)
		if !redundant {
			continue
		}
		if target.occupied && other.occupied {
			continue
		}
		if other.occupied {
			return fmt.Sprintf("Keep %s in %s. Adding it in %s would create a duplicate.", target.skill.Name, other.root.path, target.root.path)
		}
		if !target.occupied && other.root.target == skills.TargetAgents && slices.Contains(selected, skills.TargetAgents) {
			return fmt.Sprintf("%s in %s also covers %s.", target.skill.Name, other.root.path, target.root.path)
		}
	}
	return ""
}
func skillRootsOverlap(a, b skills.Target) bool {
	if a != skills.TargetAgents && b != skills.TargetAgents {
		return false
	}
	other := a
	if a == skills.TargetAgents {
		other = b
	}
	return slices.Contains([]skills.Target{skills.TargetCodex, skills.TargetCursor, skills.TargetGemini, skills.TargetAntigravity}, other)
}

func finalizeSkillPolicy(step *pb.SetupJournalStep, j *pb.SetupJournal) error {
	// A startup-only policy carries its existing pins verbatim. There are no
	// new target directories whose identities need to be recorded.
	if startupPolicyChoice(j.GetRequest().GetIntent()) != nil {
		return nil
	}
	if step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		return nil
	}
	var policy skills.WorkerState
	if err := json.Unmarshal(step.ReviewedPayload, &policy); err != nil {
		return err
	}
	for t, reviewed := range policy.ResolvedRoots {
		current, ok, e := inspectSkillRootPin(reviewed.Path)
		if e != nil || !ok {
			return ErrReviewChanged
		}
		if current != reviewed {
			if reviewed.DirectoryID != "" || !slices.ContainsFunc(j.CreatedDirectories, func(d *pb.SetupCreatedDirectory) bool {
				return d.Path == reviewed.Path && d.ObjectId == current.DirectoryID
			}) {
				return ErrReviewChanged
			}
		}
		policy.ResolvedRoots[t] = current
	}
	data, e := skills.RecordBytes(policy)
	if e != nil {
		return e
	}
	step.ReviewedPayload = data
	step.ExpectedDigest = blockDigest(string(data))
	return nil
}
