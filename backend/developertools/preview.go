package developertools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/util/version"
	"google.golang.org/protobuf/proto"
)

type plannedChange struct {
	review           *pb.SetupChange
	step             *pb.SetupJournalStep
	outcome          pb.SetupOutcome
	recovery         pb.SetupRecovery
	manual           string
	expectedRevision string
	skillOutcome     skills.Action
}

type destinationPlan struct {
	response *pb.PreviewSetupResponse
	intent   *pb.SetupIntent
	changes  []*plannedChange
}

func (p *destinationPlan) add(c *plannedChange) {
	p.changes = append(p.changes, c)
	p.response.Changes = append(p.response.Changes, c.review)
}

func fileChange(r *fileResource, action pb.SetupAction, summary string) *plannedChange {
	id := digestParts("change-v1", r.row.Id)
	return &plannedChange{expectedRevision: r.row.Revision, review: &pb.SetupChange{Id: id, Action: action, Key: r.row.Key, Paths: []string{r.row.Path}, Summary: summary, ResourceId: r.row.Id, UnitId: id, Before: r.row.State.String()}, outcome: pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED}
}

func (c *plannedChange) needsReview(reason string) {
	c.review.Summary = reason
	c.outcome = pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
	c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
}

func (c *plannedChange) prepare(operation pb.SetupStepOperation, r *fileResource, payload []byte, manifest *pb.SetupManagedFile, source, sourceRevision string) {
	c.review.Actionable = true
	c.outcome = pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED
	c.step = &pb.SetupJournalStep{Operation: operation, ChangeId: c.review.Id, UnitId: c.review.UnitId, Path: r.row.Path,
		ParentIdentity: r.file.ancestor, BeforeIdentity: r.file.revision(), BeforeObjectId: r.file.identity.object, BeforeDigest: r.file.digest,
		ReviewedPayload: payload, ExpectedDigest: blockDigest(string(payload)), ManagedAfter: manifest, StableSource: source, SourceRevision: sourceRevision}
	if r.startupEntry.key != "" {
		c.step.PhysicalKeys = []string{r.startupEntry.key}
	}
	if r.file.missing != "" {
		parts := strings.Split(r.file.missing, string(filepath.Separator))
		c.step.MissingParentComponents = slices.Clone(parts[:len(parts)-1])
	}
}

func (h *Host) planCommand(ctx context.Context, r *fileResource, repair *pb.SetupRepair, scan *inventory) (*plannedChange, error) {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND, "The command is already available.")
	if r.row.Path == "" {
		c.review.Paths = nil
	}
	option := slices.IndexFunc(scan.reply.Options, func(opt *pb.SetupOption) bool { return proto.Equal(opt.Key, r.row.Key) })
	if option < 0 || !scan.reply.Options[option].Applicable {
		c.needsReview("This command directory is unavailable.")
		if option >= 0 {
			c.review.Summary = scan.reply.Options[option].Reason
		}
		return c, nil
	}
	if repair == nil && r.managed.GetKeptRevision() == r.row.Revision {
		c.outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
		c.review.Summary = "The reviewed command file is kept."
		return c, nil
	}
	// A manually installed link stays external even after its exact target
	// satisfies this request. A link to a different executable needs review.
	if r.row.State == pb.SetupState_SETUP_STATE_UNMANAGED && r.observed && matchesReviewedSymlink(r.file.link, h.config.CommandSource) &&
		commandIsExecutable(r.row.Path) && (r.row.Key.GetCliDirectory() != pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM || systemSourceTrusted(filepath.Dir(r.row.Path))) {
		c.review.Summary = "The externally managed link already points to this CLI."
		return c, nil
	}
	if r.row.State == pb.SetupState_SETUP_STATE_UNMANAGED && (samePath(h.config.CommandSource, r.row.Path) && commandIsExecutable(r.row.Path) || externalLeapMux(r.row.Path)) {
		c.review.Summary = "Keep the existing CLI installation."
		return c, nil
	}
	switch r.row.State {
	case pb.SetupState_SETUP_STATE_CURRENT:
		return c, nil
	case pb.SetupState_SETUP_STATE_SHADOWED:
		c.needsReview(r.row.Reason)
		return c, nil
	case pb.SetupState_SETUP_STATE_ABSENT, pb.SetupState_SETUP_STATE_OWNED_BROKEN, pb.SetupState_SETUP_STATE_OUTDATED:
	case pb.SetupState_SETUP_STATE_UNMANAGED, pb.SetupState_SETUP_STATE_MODIFIED:
		if !r.observed || r.file.link != "" || r.file.identity.links != 1 {
			c.needsReview("Keep the externally managed command at this path.")
			if r.file.link != "" {
				_, targetErr := os.Stat(r.row.Path)
				if errors.Is(targetErr, os.ErrNotExist) {
					entry, err := observeCommand(ctx, r.row.Path)
					if err == nil && entry.revision() == r.file.revision() {
						c.review.Summary = fmt.Sprintf("Check that %s is still the dangling link to %s, then move it aside and review installation again.", r.row.Path, r.file.link)
						c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
					}
				}
			}
			return c, nil
		}
		if repair == nil {
			c.needsReview("A file already occupies the command path.")
			c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
			return c, nil
		}
		if repair.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
			return keepFile(r), nil
		}
		c.review.Action = pb.SetupAction_SETUP_ACTION_BACK_UP_AND_REPLACE
	default:
		c.needsReview(r.row.Reason)
		return c, nil
	}
	if !r.observed {
		c.needsReview("The command entry needs a new ownership review.")
		return c, nil
	}
	source := h.config.CommandSource
	src, err := scan.executable(ctx, source)
	if err != nil || src.missing != "" {
		c.needsReview("The persistent CLI source is unavailable.")
		return c, nil
	}
	if samePath(source, r.row.Path) || src.identity.object == r.file.identity.object && r.file.identity.object != "" {
		c.review.Summary = "The supplied CLI already occupies this path."
		return c, nil
	}
	c.review.Summary = "Install " + r.row.Name + " from " + source
	c.review.After = source
	m := &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path, LinkTarget: source, InstalledDigest: src.digest, BundleVersion: version.Format()}
	c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, r, nil, m, source, src.commandSourceRevision())
	if r.row.Key.GetCliDirectory() == pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM {
		directory, err := inspectSystemCommandDirectory(r.row.Path, systemSourceTrusted)
		planSystemCommand(c, src, directory, err)
	}
	return c, nil
}

func planSystemCommand(c *plannedChange, source observedFile, directory systemDirectoryReview, err error) {
	step := c.step
	var blocked string
	switch {
	case err != nil:
		blocked = err.Error()
	case directory.readOnly:
		blocked = "The system directory is on a read-only volume."
	case !directory.writable && step.BeforeObjectId != "":
		blocked = "The system directory does not allow this change."
	case directory.missing:
		dir := filepath.Dir(step.Path)
		c.review.Paths = []string{dir}
		c.review.Action = pb.SetupAction_SETUP_ACTION_MANUAL_STEP
		step.Operation = pb.SetupStepOperation_SETUP_STEP_OPERATION_RECORD_MANUAL_STEP
		c.manual = "sudo mkdir -p " + quoteSh(dir)
		c.review.Summary = "Create the system command directory and review link installation again."
		c.review.After = c.manual
		c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
		c.step.ManagedAfter = nil
	case !directory.writable:
		if runtime.GOOS == "windows" && (directory.volume == "" || filesystemVolume(source.identity.object) != directory.volume) {
			blocked = "The system directory and CLI must be on the same volume for a hard link."
			break
		}
		c.review.Action = pb.SetupAction_SETUP_ACTION_MANUAL_STEP
		step.Operation = pb.SetupStepOperation_SETUP_STEP_OPERATION_RECORD_MANUAL_STEP
		c.manual = manualLinkCommand(step.StableSource, step.Path)
		c.review.Summary = "Save the manual step for the missing system command."
		c.review.After = c.manual
		c.recovery = pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK
		c.expectedRevision = manualLinkRevision(step.Path, step.ParentIdentity, step.StableSource, step.SourceRevision)
		c.step.ManagedAfter = nil
	}
	if blocked != "" {
		c.step = nil
		c.review.Actionable = false
		c.needsReview(blocked)
	}
}

func keepFile(r *fileResource) *plannedChange {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_KEEP_EDIT, "Keep the reviewed file.")
	m := proto.CloneOf(r.managed)
	if m == nil {
		m = &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path}
	}
	m.KeptRevision = r.row.Revision
	c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_KEPT_FILE, r, nil, m, "", "")
	return c
}

func planCompletion(r *fileResource, data []byte, remove bool, repair *pb.SetupRepair) *plannedChange {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION, "Install completion for "+r.row.Name)
	if !r.observed || r.file.identity.links > 1 {
		c.needsReview(r.row.Reason)
		return c
	}
	owned := r.managed != nil && r.managed.GetPath() == r.row.Path && r.managed.GetInstalledObjectId() == r.file.identity.object
	if remove {
		c.review.Action = pb.SetupAction_SETUP_ACTION_REMOVE_OWNED
		if r.file.missing != "" {
			c.review.Summary = "The completion file is already absent."
			return c
		}
		if !owned || r.file.digest != r.managed.InstalledDigest {
			c.needsReview("The completion file is unowned or edited. Keep it and review it manually.")
			return c
		}
		c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, r, nil, nil, "", "")
		c.step.RemoveManagedRecord = true
		c.step.RemoveFile = true
		c.review.Summary = "Remove the owned completion file."
		return c
	}
	if r.file.missing == "" && (!owned || r.managed.GetInstalledDigest() != r.file.digest) {
		if repair == nil {
			if r.managed.GetKeptRevision() == r.row.Revision {
				c.review.Summary = "The local edit is kept."
				c.outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
				return c
			}
			c.needsReview("Review the existing completion file.")
			c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
			return c
		}
		if repair.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
			return keepFile(r)
		}
		c.review.Action = pb.SetupAction_SETUP_ACTION_BACK_UP_AND_REPLACE
	}
	digest := blockDigest(string(data))
	if owned && r.file.digest == digest {
		c.review.Summary = "The completion file is current."
		return c
	}
	c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, r, data, &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path, InstalledDigest: digest, BundleVersion: version.Format()}, "", "")
	c.recovery = pb.SetupRecovery_SETUP_RECOVERY_VERIFY
	return c
}

func (s journalStore) planProfile(ctx context.Context, r *fileResource, fields map[string]bool, remove bool, repair *pb.SetupRepair) (*plannedChange, error) {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_EDIT_PROFILE, "Update the shell startup file.")
	for _, alias := range r.profilePaths {
		if alias.Path != r.row.Path {
			c.review.Paths = append(c.review.Paths, alias.Path)
		}
	}
	if repair == nil && !remove && r.managed.GetKeptRevision() == r.row.Revision {
		c.outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
		c.review.Summary = "The reviewed startup edit is kept."
		return c, nil
	}
	primary := r.profiles[0]
	shared := ""
	if len(r.profiles) > 1 {
		profiles := make([]string, 0, len(r.profiles))
		for _, profile := range r.profiles {
			inst := profile.installation
			profiles = append(profiles, fmt.Sprintf("%s %s (%s)", inst.Edition, inst.ProfileScope, inst.Executable))
		}
		shared = "The startup file is shared by " + strings.Join(profiles, ", ") + "."
	}
	// Recovery of an admitted profile change supplies no new choices.
	if fields != nil {
		enabled := 0
		compatible := true
		for _, profile := range r.profiles {
			if included(fields, profileKey(profile.installation.ProfileId)) {
				enabled++
				compatible = compatible && (remove || profile.loader == primary.loader)
			}
		}
		if enabled == 0 {
			c.review.Summary = "Keep the startup file with the current profile choices."
			return c, nil
		}
		if enabled != len(r.profiles) || !compatible {
			c.needsReview(shared + " Align their startup choices and loader placement to edit it.")
			return c, nil
		}
	}

	if r.row.State == pb.SetupState_SETUP_STATE_NEEDS_REVIEW {
		c.needsReview(r.row.Reason)
		if !remove && r.observed && r.file.missing == "" && r.file.identity.links == 1 &&
			r.managed.GetPath() == r.row.Path && r.managed.GetInstalledDigest() != "" &&
			r.managed.GetInstalledObjectId() != r.file.identity.object && profileWritable(r.row.Path, r.file) {
			if repair.GetDecision() == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
				return keepFile(r), nil
			}
			c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
		}
		if !r.observed && (repair == nil || repair.Decision != pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP) {
			if err := s.planManualProfile(ctx, c, r, *primary, remove, repair != nil); err != nil {
				return nil, err
			}
		}
		return c, nil
	}
	if remove && r.managed == nil {
		return nil, nil
	}
	if repair != nil && repair.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
		return keepFile(r), nil
	}
	file, err := observeRegular(ctx, r.row.Path, true)
	if err != nil || file.revision() != r.file.revision() || file.missing == "" && !profileWritable(r.row.Path, file) {
		c.needsReview("Inspect the startup file again before updating it.")
		return c, nil
	}
	prior := r.managed.GetInstalledDigest()
	profile := *primary
	if !remove && profile.installation.Shell == pb.SetupShell_SETUP_SHELL_BASH {
		profile.usesBashAutoload = existingBashAutoload(ctx, file.content)
	}
	edit, err := editStartupProfile(file.content, profile, prior, remove, repair != nil)
	if err != nil {
		c.needsReview(err.Error())
		c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
		return c, nil
	}
	if bytes.Equal(file.content, edit.content) {
		c.review.Summary = "The startup file needs no change."
		if profile.usesBashAutoload {
			c.review.Summary = "The startup file already initializes standard Bash completion. Verify completion in a fresh shell."
		}
		return c, nil
	}
	c.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE, r, edit.content, &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path, InstalledDigest: edit.blockDigest, BundleVersion: version.Format()}, "", "")
	c.step.ProfilePaths = r.profilePaths
	switch {
	case remove:
		c.review.Summary = fmt.Sprintf("Remove the unchanged LeapMux block at line %d.", edit.line)
	case primary.installation.Shell == pb.SetupShell_SETUP_SHELL_ZSH:
		c.review.Summary = fmt.Sprintf("Set the completion directory at line %d before zsh initializes completion.", edit.line)
	default:
		c.review.Summary = fmt.Sprintf("Update shell completion at line %d.", edit.line)
	}
	if shared != "" {
		c.review.Summary += " " + shared
	}
	if err := c.setStartupDiff(edit, prior, s.principal.CanReadFiles); err != nil {
		return nil, err
	}
	c.step.RemoveManagedRecord = remove
	if !remove {
		c.recovery = pb.SetupRecovery_SETUP_RECOVERY_VERIFY
	}
	return c, nil
}

// A managed block can contain a local edit. The same grant covers disclosing
// that edit in a manual diff and replacing it in an approved operation.
func (c *plannedChange) setStartupDiff(edit profileEdit, installedDigest string, canReadFiles bool) error {
	changedBlock := edit.removed != "" && blockDigest(edit.removed) != installedDigest
	if changedBlock && !canReadFiles {
		return ErrFileReadRequired
	}
	if c.step != nil {
		c.step.FileReadRequired = changedBlock
	}
	c.review.Diff = narrowDiff(edit.removed, edit.added)
	return nil
}

func (s journalStore) planManualProfile(ctx context.Context, c *plannedChange, r *fileResource, profile shellProfile, remove, replace bool) error {
	if remove && r.managed == nil {
		return nil
	}
	instruction := "Review the startup file and add its LeapMux completion loader manually."
	if remove {
		instruction = "Review the startup file and remove the LeapMux completion block manually."
	}
	content, err := readManualProfile(ctx, r.row.Path)
	if errors.Is(err, errSetupTextTooLarge) {
		c.needsReview(err.Error())
		return nil
	}
	if err == nil {
		edit, err := editStartupProfile(content, profile, r.managed.GetInstalledDigest(), remove, replace)
		if err == nil {
			if err := c.setStartupDiff(edit, r.managed.GetInstalledDigest(), s.principal.CanReadFiles); err != nil {
				return err
			}
			if c.review.Diff != "" {
				instruction = fmt.Sprintf("Apply the shown change manually at line %d.", edit.line)
			} else {
				instruction = "The startup file needs no manual change."
			}
		}
	}
	c.needsReview(instruction)
	return ctx.Err()
}

type planOptions struct {
	rebuildingReview bool
	compareBackup    func(string) (*plannedChange, error)
}

func (h *Host) makePlan(ctx context.Context, s journalStore, intent *pb.SetupIntent) (*destinationPlan, error) {
	return h.planDestination(ctx, s, intent, planOptions{})
}

func (h *Host) planDestination(ctx context.Context, s journalStore, intent *pb.SetupIntent, options planOptions) (*destinationPlan, error) {
	state, err := readAccountState(s.account)
	if err != nil {
		return nil, err
	}
	scan, err := h.newInventory(ctx, s.account, state)
	if err != nil {
		return nil, err
	}
	out := &destinationPlan{intent: intent, response: &pb.PreviewSetupResponse{DestinationId: s.account.destinationID(), RecoveryScopeId: s.recoveryScope()}}
	if intent.Mode == pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT ||
		len(intent.Predecessors) != 0 && intent.Mode != pb.SetupMode_SETUP_MODE_CONFIGURE {
		if err := s.planUninstallRecovery(ctx, scan, state, out, options.rebuildingReview); err != nil {
			return nil, err
		}
		return h.finishPlan(ctx, s, scan, out)
	}
	pendingRemovals, err := s.observePredecessorPayloads(ctx, scan, intent.Predecessors)
	if err != nil {
		return nil, err
	}
	fields, err := scan.choices(intent, options.rebuildingReview)
	if err != nil {
		return nil, err
	}
	if slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_COMMANDS) {
		if !scan.path.precedenceKnown {
			out.response.Notes = append(out.response.Notes, unknownPATHPrecedence)
		}
		for _, dir := range scan.directories {
			if dir.path != "" && !dir.onPath && included(fields, directoryKey(dir.kind)) {
				out.response.Notes = append(out.response.Notes, "Add "+dir.path+" to your interactive PATH to use commands installed there.")
			}
		}
	}
	if predecessor := markerReviewPredecessor(intent); predecessor != nil {
		change, err := s.planStartupMarkerReview(ctx, scan, predecessor)
		if err != nil {
			if !options.rebuildingReview || !errors.Is(err, ErrReviewChanged) {
				return nil, err
			}
		} else {
			out.add(change)
		}
	}
	repairs := make(map[string]*pb.SetupRepair)
	for _, r := range intent.Repairs {
		resource := scan.files[r.ResourceId]
		if resource == nil || resource.row.Revision != r.Revision {
			if options.rebuildingReview {
				// The signed approval for this repair still carries its original
				// unit. Admission rejects that unit if the repair is absent.
				continue
			}
			return nil, ErrReviewChanged
		}
		repairs[r.ResourceId] = r
	}
	scripts := map[pb.SetupShell][]byte{}
	scriptErrors := map[pb.SetupShell]error{}
	rows := slices.Clone(scan.reply.Resources)
	slices.SortStableFunc(rows, func(a, b *pb.SetupResource) int {
		aProfile := scan.files[a.Id] != nil && len(scan.files[a.Id].profiles) > 0
		bProfile := scan.files[b.Id] != nil && len(scan.files[b.Id].profiles) > 0
		switch {
		case aProfile == bProfile:
			return 0
		case aProfile:
			return 1
		default:
			return -1
		}
	})
	var manualReviews []staleManualLink
	loadedManualReviews := false
	for _, row := range rows {
		r := scan.files[row.Id]
		repair := repairs[row.Id]
		var c *plannedChange
		switch {
		case row.Key.GetCliDirectory() != 0:
			if repair == nil && (!slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_COMMANDS) || !included(fields, row.Key)) {
				continue
			}
			if intent.Mode != pb.SetupMode_SETUP_MODE_CONFIGURE {
				return nil, errors.New("command installation requires configure mode")
			}
			if r == nil {
				r = &fileResource{row: row}
			}
			c, err = h.planCommand(ctx, r, repair, scan)
			if err == nil && c.step == nil && c.outcome == pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED && row.ResolvedPath != "" {
				if !loadedManualReviews {
					journals, loadErr := s.all(ctx)
					if loadErr != nil {
						return nil, loadErr
					}
					manualReviews = staleManualLinks(journals)
					loadedManualReviews = true
				}
				h.addManualReinspection(ctx, out, s.account, row, manualReviews)
			}
		case r.shell != nil:
			family := r.shell.installation.Shell
			if repair == nil && (!slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_COMPLETION) || !included(fields, completionKey(family))) {
				continue
			}
			remove := intent.Mode == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
			if len(r.profiles) > 0 {
				c, err = s.planProfile(ctx, r, fields, remove, repair)
			} else {
				if _, done := scripts[family]; !done && !remove {
					scripts[family], scriptErrors[family] = completionScript(ctx, h.config.Generator, family)
				}
				if e := scriptErrors[family]; e != nil {
					c = fileChange(r, pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION, e.Error())
					c.needsReview(e.Error())
				} else {
					c = planCompletion(r, completionFileContent(filepath.Base(row.Path), scripts[family]), remove, repair)
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if c != nil {
			out.add(c)
		}
	}
	if err := h.planSkills(ctx, s, scan, intent, fields, repairs, out); err != nil {
		return nil, err
	}
	for _, p := range scan.profiles {
		if !slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_COMPLETION) || !included(fields, completionKey(p.installation.Shell)) {
			continue
		}
		k := profileKey(p.installation.ProfileId)
		changed := slices.ContainsFunc(intent.Changes, func(ch *pb.SetupChoice) bool {
			return proto.Equal(ch.Key, k)
		})
		value := included(fields, k)
		declined := slices.Contains(state.DeclinedProfileIds, p.installation.ProfileId)
		wantsProfile := value || !changed && !declined
		if intent.Mode == pb.SetupMode_SETUP_MODE_CONFIGURE && wantsProfile && !p.installation.ProfileResolved && p.installation.Shell != pb.SetupShell_SETUP_SHELL_FISH {
			id := digestParts("unresolved-profile", p.installation.ProfileId)
			out.add(&plannedChange{
				review: &pb.SetupChange{Id: id, UnitId: id, ResourceId: p.installation.ProfileId, Key: k,
					Action:  pb.SetupAction_SETUP_ACTION_EDIT_PROFILE,
					Summary: fmt.Sprintf("%s (%s) needs a startup profile. %s", p.installation.Edition, p.installation.Executable, p.reason)},
				outcome:  pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW,
				recovery: pb.SetupRecovery_SETUP_RECOVERY_RESOLVE_PROFILE,
			})
		}
		if !changed || value != declined {
			continue
		}
		id := digestParts("profile-choice", p.installation.ProfileId)
		c := &plannedChange{review: &pb.SetupChange{Id: id, ResourceId: id, UnitId: id, Key: k, Action: pb.SetupAction_SETUP_ACTION_EDIT_PROFILE, Summary: "Save the startup-file preference for " + p.installation.Edition, After: fmt.Sprint(value), Actionable: true},
			step: &pb.SetupJournalStep{Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_PROFILE_CHOICES, ChangeId: id, UnitId: id, SavedChoices: []*pb.SetupChoice{{Key: k, Selected: value}}}, outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED}
		out.add(c)
	}
	if value := intent.SetSuggestions; value != 0 && value != state.Suggestions {
		id := "suggestions"
		out.add(&plannedChange{review: &pb.SetupChange{Id: id, ResourceId: id, UnitId: id, Action: pb.SetupAction_SETUP_ACTION_SUGGESTIONS, Summary: "Change setup suggestions.", Before: state.Suggestions.String(), After: value.String(), Actionable: true}, step: &pb.SetupJournalStep{Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_SUGGESTIONS, ChangeId: id, UnitId: id}, outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED})
	}
	for _, id := range intent.CompareResourceIds {
		if !s.principal.CanReadFiles {
			return nil, ErrFileReadRequired
		}
		r := scan.files[id]
		if r == nil {
			if options.compareBackup == nil {
				return nil, errUnknownComparison
			}
			c, e := options.compareBackup(id)
			if e != nil {
				return nil, e
			}
			out.add(c)
			continue
		}
		if r.skill != nil {
			if h.beforeSkillComparison != nil {
				h.beforeSkillComparison(r.row.Path)
			}
			if !r.observed {
				return nil, ErrReviewChanged
			}
			disk, err := observeRegular(ctx, r.row.Path, true)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil || disk.revision() != r.file.revision() {
				return nil, errors.Join(ErrReviewChanged, err)
			}
			want := ""
			for _, f := range r.skill.skill.Files {
				if f.RelPath == r.row.Name {
					want = f.Content
					break
				}
			}
			c := fileChange(r, pb.SetupAction_SETUP_ACTION_INSTALL_SKILL, "Compare the installed and bundled skill file.")
			c.review.Id = digestParts("compare", id)
			c.review.Diff, c.review.DiffTruncated = skills.ReviewUnifiedDiff("a/"+r.row.Name, "b/"+r.row.Name, string(disk.content), want)
			out.add(c)
			continue
		}
		if r.shell == nil || len(r.profiles) != 0 {
			return nil, errors.New("unknown completion comparison resource")
		}
		file, err := observeRegular(ctx, r.row.Path, true)
		if err != nil {
			return nil, err
		}
		data, err := completionScript(ctx, h.config.Generator, r.shell.installation.Shell)
		if err != nil {
			return nil, err
		}
		c := fileChange(r, pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION, "Compare the installed and bundled shell completion.")
		c.review.Diff = narrowDiff(string(file.content), string(completionFileContent(filepath.Base(r.row.Path), data)))
		// Comparison is informational even when the same resource has a write.
		c.review.Id = digestParts("compare", id)
		out.add(c)
	}
	for _, change := range out.changes {
		if step := change.step; step != nil && pendingRemovals[step.Path] &&
			!step.RemoveFile && writesSetupFile(step) {
			return nil, errors.New("this interrupted operation was removing the reviewed skill file")
		}
	}
	return h.finishPlan(ctx, s, scan, out)
}

func (h *Host) finishPlan(ctx context.Context, s journalStore, scan *inventory, out *destinationPlan) (*destinationPlan, error) {
	intent := out.intent
	unavailable := make(map[string]error)
	for _, c := range out.changes {
		if c.step == nil || !writesSetupFile(c.step) {
			continue
		}
		if err := reviewPublication(s.account, c.step); err != nil {
			unavailable[c.review.UnitId] = err
		}
	}
	for _, c := range out.changes {
		if err := unavailable[c.review.UnitId]; err != nil && c.step != nil {
			c.step = nil
			c.review.Actionable = false
			if c.review.Diff != "" {
				c.needsReview("Apply the shown change manually because setup cannot safely publish files for this unit.")
			} else {
				c.needsReview(err.Error())
			}
		}
	}
	if intent.Mode == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION {
		if err := addCompletionRemovalPrerequisites(ctx, scan, out); err != nil {
			return nil, err
		}
	} else {
		addCompletionPrerequisites(scan, out)
	}
	projected := make(map[string]*pb.SetupJournalStep)
	for _, c := range out.changes {
		if c.step != nil && writesSetupFile(c.step) {
			projectFile(projected, c.step)
		}
	}
	for _, c := range out.changes {
		if c.step != nil && c.recovery == pb.SetupRecovery_SETUP_RECOVERY_VERIFY {
			evidence, e := h.verificationTarget(ctx, scan, c.review.ResourceId, projected)
			c.expectedRevision = ""
			if e == nil {
				c.step.VerificationProjection = evidence.revision
			} else {
				c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			}
		}
	}
	for _, c := range out.changes {
		c.review.Outcome = c.outcome
		c.review.NextAction = c.recovery
		c.review.ManualCommand = c.manual
		displayDiff, truncated := skills.FormatReviewDiff(c.review.Diff)
		c.review.Diff = displayDiff
		c.review.DiffTruncated = c.review.DiffTruncated || truncated
		if c.step != nil {
			c.review.BacksUpOriginal = c.review.Actionable && c.step.BeforeObjectId != "" && c.step.RecoveryOperationId == "" && writesSetupFile(c.step)
			fileStep := proto.CloneOf(c.step)
			fileStep.VerificationProjection = ""
			evidence, err := revision(fileStep)
			if err != nil {
				return nil, err
			}
			c.review.Precondition = digestParts(evidence, c.review.Before, c.review.After, c.review.Action.String())
			if c.review.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION {
				c.review.Precondition = digestParts(c.review.Precondition,
					digestParts(c.review.FilesJoiningUpdates...),
					digestParts(c.review.FilesLeavingUpdates...),
					digestParts(c.review.RetainedFiles...))
			}
			if pin := c.step.VerificationProjection; pin != "" {
				c.review.Precondition += ":" + pin
			}
		}
	}
	if slices.ContainsFunc(out.changes, func(change *plannedChange) bool {
		return change.review.BacksUpOriginal && usesWindowsInPlace(change.step)
	}) {
		out.response.Notes = append(out.response.Notes, "If Windows stops while updating an existing file, it can leave a partial update. LeapMux checks the file and its backup the next time it starts. It preserves intervening edits.")
	}
	approvals, err := approvedChanges(out.response.Changes)
	if err != nil {
		return nil, err
	}
	if len(approvals) > 0 {
		out.response.ReviewDigest, err = reviewSignature(h.signingKey[:], s.principal.namespace(s.account), s.principal.DesktopSession, bundleIdentity(), intent, approvals)
		if err != nil {
			return nil, err
		}
	}
	if proto.Size(out.response) > contracts.MaxMessageSize {
		return nil, errors.New("review fewer tools at once to fit the setup response limit")
	}
	return out, nil
}

func (h *Host) Preview(ctx context.Context, req *pb.PreviewSetupRequest) (*pb.PreviewSetupResponse, error) {
	raw := req.GetIntent()
	s, err := h.journalStore(ctx, raw.GetDestinationId())
	if err != nil {
		return nil, err
	}
	intent, err := canonicalIntent(raw, s.account.destinationID())
	if err != nil {
		return nil, err
	}
	var plan *destinationPlan
	if len(intent.Predecessors) == 0 && len(intent.CompareResourceIds) == 0 {
		plan, err = h.makePlan(ctx, s, intent)
	} else {
		entered := false
		err = withExistingAccountLock(ctx, s.account, func() error {
			entered = true
			var err error
			plan, err = h.planDestination(ctx, s, intent, planOptions{compareBackup: func(id string) (*plannedChange, error) {
				return s.compareBackup(ctx, id)
			}})
			return err
		})
		if !entered && len(intent.Predecessors) == 0 && errors.Is(err, os.ErrNotExist) {
			plan, err = h.makePlan(ctx, s, intent)
		}
	}
	if err != nil {
		return nil, err
	}
	if h.config.EphemeralRegistration {
		plan.response.ReviewDigest = ""
		plan.response.Notes = append(plan.response.Notes, errPersistentWorker.Error())
		for _, c := range plan.response.Changes {
			if c.Actionable {
				c.Actionable = false
				c.Outcome = pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
				c.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			}
		}
	}
	return plan.response, nil
}
