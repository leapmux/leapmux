package developertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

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
	target          skills.Target
	path            string
	pin             skills.PinnedRoot
	eligible        bool
	profileCreation bool
	reason          string
	err             error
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
func checkSkillDirectory(dir *os.File) error {
	if !localSkillVolume(dir) {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("setup could not verify a fixed local drive for %s", dir.Name())
		}
		return fmt.Errorf("setup could not verify a supported local volume for %s", dir.Name())
	}
	if err := checkProfileOwnership(dir); err != nil {
		return fmt.Errorf("setup cannot use %s for skills: %w", dir.Name(), err)
	}
	return nil
}

func inspectSkillRootPin(path string) (skills.PinnedRoot, bool, error) {
	pin, _, err := inspectSkillTarget(path, nil)
	return pin, err == nil, err
}

func inspectSkillTarget(path string, account *Account) (skills.PinnedRoot, bool, error) {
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
	profileCreation := false
	if err := checkSkillDirectory(p.dir); err != nil {
		if runtime.GOOS != "windows" || account == nil || len(p.remaining) == 1 || !samePath(p.dir.Name(), account.Home) {
			return pin, false, err
		}
		profile, profileErr := nativeSkillCreationProfile(path)
		if profileErr != nil {
			return pin, false, fmt.Errorf("cannot use the Windows account profile for skills: %w", profileErr)
		}
		if profile.accountID != account.ID || !samePath(profile.home, p.dir.Name()) {
			return pin, false, err
		}
		if err := profile.checkHome(p.dir); err != nil {
			return pin, false, err
		}
		profileCreation = true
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
	return pin, profileCreation, nil
}

func (root *skillRoot) bindProfileCreation(step *pb.SetupJournalStep) error {
	if !root.profileCreation {
		return nil
	}
	if step.ParentIdentity != root.pin.ParentID || len(step.MissingParentComponents) == 0 {
		return ErrReviewChanged
	}
	step.CreateSkillRoot = root.path
	return nil
}
func (h *Host) inspectSkills(ctx context.Context, scan *inventory, state *pb.SetupAccountState) error {
	si := &skillInventory{}
	scan.skills = si
	si.policy.Targets = []skills.Target{skills.TargetAgents}
	si.policy.Enabled = []string{}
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
		if h.command != nil {
			if reviewed, ok := h.command.paths[t]; ok {
				path, err = reviewed, nil
			}
		}
		if err == nil && !utf8.ValidString(path) {
			path, err = "", errors.New("the skill directory contains invalid UTF-8")
		}
		root := &skillRoot{target: t, path: path}
		if err == nil {
			var resolved string
			resolved, err = skills.ResolveSkillRoot(path)
			if err == nil {
				root.path = resolved
				root.pin, root.profileCreation, err = inspectSkillTarget(resolved, &scan.account)
				root.eligible = err == nil
			}
		}
		if err != nil {
			root.reason, root.err = err.Error(), err
		} else if saved, ok := si.policy.ResolvedRoots[t]; ok && saved != root.pin {
			root.reason = "Review the changed skill directory before saving its new identity."
		}
		si.rootOptions = append(si.rootOptions, root)
		opt := &pb.SetupOption{Key: skillTargetKey(string(t)), Applicable: root.eligible, SelectedByDefault: t == skills.TargetAgents, Reason: root.reason}
		if root.path != "" {
			opt.ResolvedPaths = []string{root.path}
		}
		if si.hadSelection {
			opt.SavedChoice = proto.Bool(slices.Contains(si.policy.Targets, t))
		}
		scan.reply.Options = append(scan.reply.Options, opt)
	}
	if si.policyFile != nil {
		option := &pb.SetupOption{Key: updatesKey(), Applicable: true, SavedChoice: proto.Bool(si.policy.AutoSync)}
		if si.suspended {
			option.Reason = "Startup updates are suspended until you review and enable them again."
		} else if si.policy.AutoSync && len(si.policy.Enabled) != 0 {
			var paused []string
			for _, root := range si.rootOptions {
				if slices.Contains(si.policy.Targets, root.target) && (!root.eligible || root.pin.DirectoryID == "" || si.policy.ResolvedRoots[root.target] != root.pin) {
					paused = append(paused, root.path)
				}
			}
			if len(paused) != 0 {
				option.Reason = "Startup updates are paused for these directories until you review them: " + strings.Join(paused, ", ")
			}
		}
		scan.reply.Options = append(scan.reply.Options, option)
	}
	for _, s := range skills.Catalog() {
		opt := &pb.SetupOption{Key: skillKey(s.Name), Applicable: true, SelectedByDefault: true, Description: s.Description}
		if si.hadSelection {
			opt.SavedChoice = proto.Bool(slices.Contains(si.policy.Enabled, s.Name))
		}
		scan.reply.Options = append(scan.reply.Options, opt)
		for _, root := range si.rootOptions {
			if root.path == "" {
				continue
			}
			var pin *skills.PinnedRoot
			if h.command != nil && h.command.startup {
				if saved, ok := h.command.startupPins[root.target]; ok {
					pin = &saved
				}
			}
			if h.command != nil && h.command.work[root.target][s.Name].remove && root.eligible && root.pin.DirectoryID != "" {
				pin = &root.pin
			}
			instance := &installedSkill{root: root, skill: s}
			si.copies = append(si.copies, instance)
			dir := filepath.Join(root.path, s.Name)
			markerPath := filepath.Join(dir, skills.MarkerFileName)
			m, err := observeRegularWithSkillPin(ctx, markerPath, true, pin)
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
			if h.command != nil && h.command.work[root.target][s.Name].remove && root.eligible {
				files, err := skillCopyFiles(ctx, dir, root.pin)
				if err != nil {
					instance.problem = err.Error()
				}
				instance.occupied = instance.occupied || len(files) != 0
				if h.command.work[root.target][s.Name].options.Force {
					for _, rel := range files {
						hashes[rel] = ""
					}
				}
			}
			for _, rel := range slices.Sorted(maps.Keys(hashes)) {
				path := filepath.Join(dir, filepath.FromSlash(rel))
				id := digestParts("skill-file", string(root.target), s.Name, rel)
				row := &pb.SetupResource{Id: id, Name: rel, Path: path, Key: skillKey(s.Name), Qualifiers: []*pb.SetupKey{skillTargetKey(string(root.target)), toolKey(pb.SetupTool_SETUP_TOOL_SKILLS)}}
				o, err := observeRegularWithSkillPin(ctx, path, false, pin)
				r := &fileResource{row: row, file: o, observed: err == nil, skill: instance}
				if err == nil && o.missing == "" {
					instance.occupied = true
				}
				var baseline, baselineIdentity string
				if instance.marker != nil {
					baseline = instance.marker.Files[rel]
					baselineIdentity = instance.marker.FileIdentities[rel]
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
				case baselineIdentity != o.identity.object:
					row.State = pb.SetupState_SETUP_STATE_MODIFIED
					row.Reason = "The installed skill file has been replaced."
				case baseline != o.digest:
					row.State = pb.SetupState_SETUP_STATE_MODIFIED
				case wanted != o.digest:
					row.State = pb.SetupState_SETUP_STATE_OUTDATED
				default:
					row.State = pb.SetupState_SETUP_STATE_CURRENT
				}
				row.Revision = digestParts("skill-revision", path, o.revision(), baseline, baselineIdentity, wanted, s.ContentHash)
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

func skillCopyFiles(ctx context.Context, dir string, pin skills.PinnedRoot) ([]string, error) {
	var expected *skills.PinnedRoot
	if pin.DirectoryID != "" {
		expected = &pin
	}
	return readSkillRoot(ctx, dir, expected, func(root *os.Root) ([]string, error) {
		if root == nil {
			return nil, nil
		}
		var files []string
		err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() || path == skills.MarkerFileName {
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
				return fmt.Errorf("%w: %s", skills.ErrUnsafeSymlink, filepath.Join(dir, filepath.FromSlash(path)))
			}
			files = append(files, path)
			return nil
		})
		return files, err
	})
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

	if h.command != nil && h.command.policyRevision != "" {
		saved := si.policy
		if f := si.policyFile; f != nil && f.file.missing == "" {
			var err error
			saved, err = skills.DecodeWorkerState(f.file.content)
			if err != nil {
				return err
			}
		}
		if revision, err := skillPolicyRevision(saved); err != nil || revision != h.command.policyRevision {
			return errors.Join(ErrReviewChanged, err)
		}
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
	var unresolved, duplicateSelection bool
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
	next.ResolvedRoots = maps.Clone(si.policy.ResolvedRoots)
	if next.ResolvedRoots == nil {
		next.ResolvedRoots = map[skills.Target]skills.PinnedRoot{}
	}
	for target := range next.ResolvedRoots {
		if !slices.Contains(next.Targets, target) {
			delete(next.ResolvedRoots, target)
		}
	}
	if si.policyFile != nil {
		next.PolicyBinding = &pb.SetupPolicyBinding{AuthorityId: s.principal.AuthorityID, WorkerId: s.principal.WorkerID, OwnerId: s.principal.UserID, StoreId: s.principal.PolicyStoreID}
	}
	remove := h.command == nil && intent.Mode == pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	if remove {
		targets = equivalentSkillTargets(si.rootOptions, targets)
		previous := si.policy
		if si.suspended {
			// Removing copies leaves the saved startup choice suspended.
			previous, err = skills.DecodeWorkerState(si.policyFile.file.content)
			if err != nil {
				return err
			}
		}
		if slices.ContainsFunc(si.rootOptions, func(root *skillRoot) bool {
			return slices.Contains(targets, root.target) && skillRootEnrolled(si, root)
		}) {
			previous.Enabled = slices.DeleteFunc(slices.Clone(previous.Enabled), func(name string) bool {
				return slices.Contains(names, name)
			})
		}
		next = previous
	}
	createdRoots := make(map[string]bool)
	var retained []string
	start := len(out.changes)
	describeSharedSkillRoots(out, si.rootOptions, targets)
	for _, copy := range si.copies {
		if !copy.occupied || !slices.Contains(targets, copy.root.target) || !slices.Contains(names, copy.skill.Name) {
			continue
		}
		for _, other := range si.copies {
			if other == copy || !other.occupied || other.skill.Name != copy.skill.Name ||
				copy.root.physicalKey() == other.root.physicalKey() || !skillRootsOverlap(copy.root.target, other.root.target) {
				continue
			}
			paths := []string{copy.root.path, other.root.path}
			slices.Sort(paths)
			note := fmt.Sprintf("%s already has copies in %s and %s.", copy.skill.Name, paths[0], paths[1])
			if !slices.Contains(out.response.Notes, note) {
				out.response.Notes = append(out.response.Notes, note)
			}
		}
	}
	for _, root := range si.rootOptions {
		if !remove && slices.Contains(targets, root.target) && si.policyFile != nil {
			if saved, hadPin := next.ResolvedRoots[root.target]; h.command != nil && hadPin && h.command.work[root.target] == nil {
				next.ResolvedRoots[root.target] = saved
				continue
			}
			next.ResolvedRoots[root.target] = root.pin
			if root.pin.DirectoryID == "" && root.eligible && requested && (h.command == nil || h.command.policy != nil) && !createdRoots[root.physicalKey()] {
				createdRoots[root.physicalKey()] = true
				proof := filepath.Join(root.path, ".leapmux-directory-identity")
				o, err := observeRegular(ctx, proof, false)
				if err != nil {
					return err
				}
				r := &fileResource{file: o, row: &pb.SetupResource{Id: digestParts("skill-root", root.path), Key: skillTargetKey(string(root.target)), Path: proof}}
				c := fileChange(r, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, "Create the skill directory and record its identity.")
				c.review.UnitId = unit
				if h.command != nil {
					c.review.UnitId = root.commandUnit()
				}
				c.review.Paths = []string{root.path}
				c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_CREATE_DIRECTORY, r, nil, nil, "", "")
				if err := root.bindProfileCreation(c.step); err != nil {
					return err
				}
				out.add(c)
			}
		}
	}
	plannedCopies := make(map[string]bool)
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
			copyUnit = copy.root.commandUnit()
			if h.command.startup {
				if pin, ok := h.command.startupPins[copy.root.target]; !ok || !copy.root.eligible || copy.root.pin != pin {
					continue
				}
				copyUnit = startupSkillUnitID(copy.root.path, copy.skill.Name)
			}
		}
		selected := slices.Contains(targets, copy.root.target) && slices.Contains(names, copy.skill.Name)
		targetedRepair := slices.ContainsFunc(copy.files, func(f *fileResource) bool { return repairs[f.row.Id] != nil })
		if h.command == nil && !targetedRepair && (!requested || !selected) {
			continue
		}
		copyID := digestParts(copy.root.physicalKey(), copy.skill.Name)
		if plannedCopies[copyID] {
			continue
		}
		if h.command != nil && removeCopy && slices.ContainsFunc(si.rootOptions, func(root *skillRoot) bool {
			return root != copy.root && root.physicalKey() == copy.root.physicalKey() && next.Enrolls(root.target, copy.skill.Name)
		}) {
			continue
		}
		if !targetedRepair && slices.ContainsFunc(si.copies, func(other *installedSkill) bool {
			return other != copy && other.skill.Name == copy.skill.Name && other.root.physicalKey() == copy.root.physicalKey() &&
				slices.ContainsFunc(other.files, func(f *fileResource) bool { return repairs[f.row.Id] != nil })
		}) {
			continue
		}
		plannedCopies[copyID] = true
		if !copy.root.eligible || copy.problem != "" {
			if h.command != nil {
				if h.command.startup {
					continue
				}
				if !copy.root.eligible && copy.root.err != nil {
					if info, e := os.Lstat(copy.root.path); e == nil && info.Mode().IsRegular() {
						return fmt.Errorf("skill root %s is not a directory", copy.root.path)
					}
					return copy.root.err
				}
				return fmt.Errorf("%w: %s", skills.ErrUnsafeSymlink, filepath.Join(copy.root.path, copy.skill.Name))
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
				if h.command.startup {
					continue
				}
				return fmt.Errorf("%w: %s", skills.ErrUnsafeSymlink, copy.files[bad].row.Path)
			}
			if h.command.startup && protected >= 0 {
				continue
			}
			if removeCopy && !copy.occupied {
				c := skillCopyOutcome(copy, copyUnit, "The skill is not installed.", skills.ActionNotInstalled)
				out.add(c)
				continue
			}
			if removeCopy && copy.marker == nil && !work.options.Force {
				if !work.options.SkipProtected {
					return skills.ErrSkillUnmanaged
				}
				c := skillCopyOutcome(copy, copyUnit, "Keep the unmanaged skill.", skills.ActionSkippedUnmanaged)
				out.add(c)
				continue
			}
			if removeCopy && !work.options.Force && protected >= 0 && work.options.SkipProtected {
				c := fileChange(copy.files[protected], pb.SetupAction_SETUP_ACTION_REMOVE_OWNED, "Keep the skill because it contains a local edit.")
				c.outcome = pb.SetupOutcome_SETUP_OUTCOME_SKIPPED
				c.skillOutcome = protectedSkillOutcome(copy.files[protected])
				out.add(c)
				continue
			}
		}
		if !removeCopy && !targetedRepair && (h.command == nil || h.command.startup) {
			if reason := overlapReason(copy, si.copies, targets); reason != "" {
				out.response.Notes = append(out.response.Notes, reason)
				if h.command == nil && si.policyFile != nil && requested && selected {
					unresolved = true
					duplicateSelection = true
				}
				continue
			}
		}
		current := map[string]string{}
		if copy.marker != nil {
			maps.Copy(current, copy.marker.Files)
		}
		desired := maps.Clone(current)
		var retainedPayloads []*pb.SetupSkillFileEvidence
		identities := make(map[string]string)
		if copy.marker != nil {
			maps.Copy(identities, copy.marker.FileIdentities)
		}
		physical := []string{digestParts("skill", copy.root.pin.ParentID, copy.root.pin.Path, copy.skill.Name), digestParts("skill-root-and-name", copy.root.path, copy.skill.Name), digestParts("skill-physical-copy", copyID)}
		for _, f := range copy.files {
			r := repairs[f.row.Id]
			if targetedRepair && r == nil && (!requested || !selected) {
				if f.row.State == pb.SetupState_SETUP_STATE_CURRENT {
					desired[f.row.Name] = f.file.digest
					identities[f.row.Name] = f.file.identity.object
					retainedPayloads = append(retainedPayloads, &pb.SetupSkillFileEvidence{Path: f.row.Path, Revision: f.file.revision()})
				}
				continue
			}
			bundleIdx := slices.IndexFunc(copy.skill.Files, func(file skills.SkillFile) bool { return file.RelPath == f.row.Name })
			var bundled *skills.SkillFile
			if bundleIdx >= 0 {
				bundled = &copy.skill.Files[bundleIdx]
			}
			retiring := removeCopy || bundled == nil
			if retiring && f.file.missing != "" {
				delete(desired, f.row.Name)
				delete(identities, f.row.Name)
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
						c.skillOutcome = protectedSkillOutcome(f)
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
					c.step.PhysicalKeys = physical
					out.add(c)
					retained = append(retained, f.row.Path)
					continue
				}
				if !s.principal.CanReadFiles {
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
					c.review.Diff, c.review.DiffTruncated = skills.ReviewUnifiedDiff("a/"+f.row.Name, "b/"+f.row.Name, string(disk.content), newText)
				}
			}
			if retiring {
				c.review.Summary = "Remove the reviewed skill file."
				c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, f, nil, nil, "", "")
				c.step.RemoveFile = true
				delete(desired, f.row.Name)
				delete(identities, f.row.Name)
			} else {
				if f.row.State == pb.SetupState_SETUP_STATE_CURRENT {
					desired[f.row.Name] = bundled.ContentHash
					identities[f.row.Name] = f.file.identity.object
					retainedPayloads = append(retainedPayloads, &pb.SetupSkillFileEvidence{Path: f.row.Path, Revision: f.file.revision()})
					continue
				}
				c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, f, []byte(bundled.Content), nil, "", "")
				desired[f.row.Name] = bundled.ContentHash
				delete(identities, f.row.Name)
			}
			c.step.PhysicalKeys = physical
			c.step.FileReadRequired = protected
			if err := copy.root.bindProfileCreation(c.step); err != nil {
				return err
			}
			out.add(c)
		}
		if !maps.Equal(desired, current) || copy.marker != nil && !maps.Equal(identities, copy.marker.FileIdentities) || !removeCopy && len(desired) > 0 && copy.marker != nil && copy.marker.Version != skills.BundledVersion() {
			f := copy.markerFile
			c := fileChange(f, pb.SetupAction_SETUP_ACTION_INSTALL_SKILL, "Update the ownership marker for "+copy.skill.Name+".")
			c.review.UnitId = copyUnit
			if len(desired) == 0 {
				c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER, f, nil, nil, "", "")
				c.step.RemoveFile = true
			} else {
				marker := skills.NewMarker(copy.skill, desired)
				marker.FileIdentities = identities
				data, err := skills.RecordBytes(marker)
				if err != nil {
					return err
				}
				c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER, f, data, nil, "", "")
			}
			c.step.PhysicalKeys = physical
			c.step.SkillMarkerPayloads = retainedPayloads
			if err := copy.root.bindProfileCreation(c.step); err != nil {
				return err
			}
			out.add(c)
		}
	}
	selectionChanged := !remove || !slices.Equal(si.policy.Enabled, next.Enabled)
	if requested && selectionChanged && !duplicateSelection && (h.command == nil || h.command.policy != nil) {
		confirm := !remove && (h.command == nil || h.command.reauthorizesStartup)
		c, err := h.skillPolicyChange(scan, next, unit, confirm)
		if err != nil {
			return err
		}
		if c != nil {
			removedObjects := make(map[string]bool)
			for _, change := range out.changes[start:] {
				if change.step.GetRemoveFile() {
					removedObjects[change.step.BeforeObjectId] = true
				}
			}
			if remove && si.policyFile != nil {
				c.review.Summary = "Stop managing these skills in all selected directories on this Worker."
			}
			if si.suspended && !confirm {
				next.AutoSync = false
				c.review.After = skillPolicyReviewText(next)
			}
			setSkillSelectionDetails(c.review, si, next, removedObjects, retained)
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
	change, err := h.skillPolicyChange(scan, next, digestParts("startup-policy", p.WorkerID, p.PolicyStoreID), enabled)
	if err != nil || change == nil {
		return err
	}
	change.review.Summary = "Change automatic skill updates at Worker startup."
	change.review.Before = fmt.Sprint(si.policy.AutoSync)
	change.review.After = fmt.Sprint(enabled)
	displayNext := next
	if enabled && len(next.Enabled) != 0 {
		displayNext.ResolvedRoots = maps.Clone(next.ResolvedRoots)
		for _, target := range next.Targets {
			saved := next.ResolvedRoots[target]
			if saved.DirectoryID == "" || !slices.ContainsFunc(si.rootOptions, func(root *skillRoot) bool {
				return root.target == target && root.eligible && root.pin == saved
			}) {
				delete(displayNext.ResolvedRoots, target)
				out.response.Notes = append(out.response.Notes, "Review skill root "+string(target)+" before using it for startup updates.")
			}
		}
	}
	setEnrollmentChanges(change.review, si.policy, displayNext)
	if !enabled {
		for _, copy := range si.copies {
			saved, ok := next.ResolvedRoots[copy.root.target]
			if !ok || saved != copy.root.pin || !next.Enrolls(copy.root.target, copy.skill.Name) {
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

var ErrFileReadRequired = errors.New("file:read is required to compare or replace a protected file")

func (h *Host) skillPolicyChange(scan *inventory, next skills.WorkerState, unit string, confirm bool) (*plannedChange, error) {
	si := scan.skills
	if f := si.policyFile; f != nil {
		data, err := skills.RecordBytes(next)
		if err != nil {
			return nil, err
		}
		if string(data) == string(f.file.content) && (!si.suspended || !confirm) {
			return nil, nil
		}
		c := fileChange(f, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, "Save the selected skills and startup setting on this Worker.")
		c.review.UnitId = unit
		c.review.Key = updatesKey()
		c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_WORKER_SKILL_POLICY, f, data, nil, "", "")
		if confirm {
			c.step.ConfirmPolicy = proto.CloneOf(next.PolicyBinding)
		}
		if string(data) == string(f.file.content) {
			// Only the saved authorization changed. Preserve the policy file.
			c.step.Operation = pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_WORKER_SKILL_AUTHORIZATION
			c.step.Path = ""
			c.step.ReviewedPayload = nil
		}
		c.review.Before = skillPolicyReviewText(si.policy)
		c.review.After = skillPolicyReviewText(next)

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
	c.step = &pb.SetupJournalStep{Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_SKILL_SELECTION, UnitId: unit, ChangeId: id, StandaloneSelection: standalone, PhysicalKeys: []string{id}}
	return c, nil
}

func overlapReason(target *installedSkill, copies []*installedSkill, selected []skills.Target) string {
	for _, other := range copies {
		if other == target || other.skill.Name != target.skill.Name {
			continue
		}
		if target.root.physicalKey() == other.root.physicalKey() || !skillRootsOverlap(target.root.target, other.root.target) {
			continue
		}
		if !target.occupied && other.occupied {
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

func finalizeSkillPolicy(ctx context.Context, step *pb.SetupJournalStep, j *pb.SetupJournal) error {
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
	var previous skills.WorkerState
	if step.BeforeObjectId != "" {
		saved, err := observeRegular(ctx, step.Path, true)
		if err != nil || !captureMatches(saved, step) {
			return errors.Join(ErrReviewChanged, err)
		}
		previous, err = skills.DecodeWorkerState(saved.content)
		if err != nil {
			return err
		}
	}
	for t, reviewed := range policy.ResolvedRoots {
		if saved, ok := previous.ResolvedRoots[t]; ok && reviewed == saved {
			continue
		}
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

func (r *skillRoot) physicalKey() string {
	if r.eligible && r.pin.DirectoryID != "" {
		return digestParts("verified-skill-root", r.pin.Volume, r.pin.DirectoryID)
	}
	path := r.path
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return digestParts("skill-root-path", path)
}

func startupSkillUnitID(root, name string) string {
	return digestParts("skill-update", root, name)
}

func (r *skillRoot) commandUnit() string {
	return digestParts("explicit-skill-root", r.physicalKey())
}

func equivalentSkillTargets(roots []*skillRoot, selected []skills.Target) []skills.Target {
	physical := make(map[string]bool, len(selected))
	for _, root := range roots {
		if slices.Contains(selected, root.target) {
			physical[root.physicalKey()] = true
		}
	}
	var targets []skills.Target
	for _, root := range roots {
		if physical[root.physicalKey()] {
			targets = append(targets, root.target)
		}
	}
	return targets
}

func describeSharedSkillRoots(out *destinationPlan, roots []*skillRoot, selected []skills.Target) {
	type rootLabels struct {
		path   string
		labels []string
	}
	byRoot := make(map[string]rootLabels)
	for _, root := range roots {
		if !slices.Contains(selected, root.target) {
			continue
		}
		key := root.physicalKey()
		entry := byRoot[key]
		entry.path = root.path
		entry.labels = append(entry.labels, string(root.target))
		byRoot[key] = entry
	}
	for _, key := range slices.Sorted(maps.Keys(byRoot)) {
		entry := byRoot[key]
		if len(entry.labels) > 1 {
			out.response.Notes = append(out.response.Notes, fmt.Sprintf("The %s targets share %s.", strings.Join(entry.labels, ", "), entry.path))
		}
	}
}

func skillRootEnrolled(selection *skillInventory, root *skillRoot) bool {
	if selection.policyFile == nil {
		return slices.Contains(selection.policy.Targets, root.target)
	}
	if !root.eligible || root.pin.DirectoryID == "" {
		return false
	}
	return slices.ContainsFunc(selection.policy.Targets, func(target skills.Target) bool {
		pin := selection.policy.ResolvedRoots[target]
		return pin.Volume == root.pin.Volume && pin.DirectoryID == root.pin.DirectoryID
	})
}

func protectedSkillOutcome(file *fileResource) skills.Action {
	if file.row.State == pb.SetupState_SETUP_STATE_UNMANAGED {
		return skills.ActionSkippedUnmanaged
	}
	return skills.ActionSkippedModified
}

func skillCopyOutcome(copy *installedSkill, unit, summary string, outcome skills.Action) *plannedChange {
	change := fileChange(copy.markerFile, pb.SetupAction_SETUP_ACTION_REMOVE_OWNED, summary)
	change.review.UnitId = unit
	change.skillOutcome = outcome
	if outcome != skills.ActionNotInstalled {
		change.outcome = pb.SetupOutcome_SETUP_OUTCOME_SKIPPED
	}
	return change
}

func skillPolicyReviewText(policy skills.WorkerState) string {
	return fmt.Sprintf("Startup updates %t. Skills %v. Directories %v.", policy.AutoSync, policy.Enabled, policy.Targets)
}

func setSkillSelectionDetails(change *pb.SetupChange, selection *skillInventory, next skills.WorkerState, removedObjects map[string]bool, retained []string) {
	setEnrollmentChanges(change, selection.policy, next)
	for _, copy := range selection.copies {
		target := copy.root.target
		name := copy.skill.Name
		if !skillRootEnrolled(selection, copy.root) || !slices.Contains(selection.policy.Enabled, name) || next.Enrolls(target, name) {
			continue
		}
		for _, file := range copy.files {
			if file.observed && file.file.missing == "" && !removedObjects[file.file.identity.object] {
				retained = append(retained, file.row.Path)
			}
		}
	}
	change.RetainedFiles = slices.Compact(slices.Sorted(slices.Values(retained)))
}

func setEnrollmentChanges(change *pb.SetupChange, previous, next skills.WorkerState) {
	before, after := enrollmentPaths(previous), enrollmentPaths(next)
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if !after[path] {
			change.FilesLeavingUpdates = append(change.FilesLeavingUpdates, path)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(after)) {
		if !before[path] {
			change.FilesJoiningUpdates = append(change.FilesJoiningUpdates, path)
		}
	}
}

func enrollmentPaths(policy skills.WorkerState) map[string]bool {
	paths := map[string]bool{}
	if !policy.AutoSync {
		return paths
	}
	for _, target := range policy.Targets {
		pin := policy.ResolvedRoots[target]
		if pin.Path == "" {
			continue
		}
		for _, name := range policy.Enabled {
			bundle, ok := skills.Lookup(name)
			if !ok {
				continue
			}
			for _, file := range bundle.Files {
				paths[filepath.Join(pin.Path, name, filepath.FromSlash(file.RelPath))] = true
			}
		}
	}
	return paths
}

// Check every payload that the unit writes or retires. A keep decision leaves
// the existing marker baseline in place and does not claim the current bytes.
func checkSkillMarkerPayloads(ctx context.Context, marker *pb.SetupJournalStep, journal *pb.SetupJournal) error {
	dir := filepath.Dir(marker.Path)
	pin, eligible, err := inspectSkillRootPin(filepath.Dir(dir))
	if err != nil || !eligible || pin.DirectoryID == "" {
		return errors.Join(ErrReviewChanged, err)
	}
	for _, retained := range marker.SkillMarkerPayloads {
		file, err := observeRegularWithSkillPin(ctx, retained.Path, false, &pin)
		if err != nil || file.missing != "" || file.revision() != retained.Revision {
			return errors.Join(ErrReviewChanged, err)
		}
	}
	for _, payload := range journal.Steps {
		if payload == marker || payload.UnitId != marker.UnitId || !writesSetupFile(payload) {
			continue
		}
		rel, err := filepath.Rel(dir, payload.Path)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		file, err := observeRegularWithSkillPin(ctx, payload.Path, false, &pin)
		if err != nil || !committedFileMatches(payload.Path, file, journal, payload) {
			return errors.Join(ErrReviewChanged, err)
		}
	}
	return nil
}

// finalizeSkillMarker records each replacement identity from its completed
// journal step. The observation also detects a file that changed after that step.
func finalizeSkillMarker(ctx context.Context, step *pb.SetupJournalStep, journal *pb.SetupJournal, name string) error {
	if step.RemoveFile || step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		return nil
	}
	marker, err := skills.DecodeMarker(step.ReviewedPayload, name)
	if err != nil {
		return err
	}
	if marker.FileIdentities == nil {
		marker.FileIdentities = make(map[string]string, len(marker.Files))
	}
	writes := make(map[string]*pb.SetupJournalStep)
	for _, file := range journal.Steps {
		if file.UnitId == step.UnitId && file != step && file.AfterIdentity != "" && !file.RemoveFile {
			writes[file.Path] = file
		}
	}
	for rel, digest := range marker.Files {
		path := filepath.Join(filepath.Dir(step.Path), filepath.FromSlash(rel))
		write := writes[path]
		if write == nil {
			continue
		}
		if write.AfterIdentity == "" || write.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
			return ErrReviewChanged
		}
		identity := write.AfterIdentity
		actual, err := observeRegular(ctx, path, false)
		if err != nil {
			return err
		}
		if actual.identity.object != identity || actual.digest != digest || actual.identity.links != 1 {
			return ErrReviewChanged
		}
		marker.FileIdentities[rel] = identity
	}
	data, err := skills.RecordBytes(marker)
	if err != nil {
		return err
	}
	step.ReviewedPayload = data
	step.ExpectedDigest = blockDigest(string(data))
	return nil
}
