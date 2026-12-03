package developertools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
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

func (c *plannedChange) prepare(r *fileResource, payload []byte, manifest *pb.SetupManagedFile, source, sourceRevision string) {
	c.review.Actionable = true
	c.outcome = pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED
	c.step = &pb.SetupJournalStep{ChangeId: c.review.Id, UnitId: c.review.UnitId, Path: r.row.Path,
		ParentIdentity: r.file.ancestor, BeforeIdentity: r.file.revision(), BeforeObjectId: r.file.identity.object, BeforeDigest: r.file.digest,
		ReviewedPayload: payload, ExpectedDigest: blockDigest(string(payload)), ManagedAfter: manifest, StableSource: source, SourceRevision: sourceRevision}
	if r.file.missing != "" {
		parts := strings.Split(r.file.missing, string(filepath.Separator))
		c.step.MissingParentComponents = slices.Clone(parts[:len(parts)-1])
	}
}

func (h *Host) planCommand(ctx context.Context, r *fileResource, repair *pb.SetupRepair, scan *inventory) (*plannedChange, error) {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND, "The command is already available.")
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
		(r.row.Key.GetCliDirectory() != pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM || systemSourceTrusted(filepath.Dir(r.row.Path))) {
		c.review.Summary = "The externally managed link already points to this CLI."
		return c, nil
	}
	if r.row.State == pb.SetupState_SETUP_STATE_UNMANAGED && (samePath(h.config.CommandSource, r.row.Path) || externalLeapMux(r.row.Path) || packageLocation(r.row.Path)) {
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
	c.prepare(r, nil, m, source, src.commandSourceRevision())
	if r.row.Key.GetCliDirectory() == pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM {
		canWrite, ro, e := writableSystemDirectory(r.row.Path)
		switch {
		case e != nil || ro || !canWrite && r.file.missing == "":
			c.step = nil
			c.review.Actionable = false
			c.needsReview("The system directory does not allow this change.")
			if ro {
				c.review.Summary = "The system directory is on a read-only volume."
			}
			if e != nil {
				c.review.Summary = e.Error()
			}
		case !canWrite:
			c.review.Action = pb.SetupAction_SETUP_ACTION_MANUAL_STEP
			c.manual = manualLinkCommand(source, r.row.Path)
			c.review.Summary = "Save the manual step for the missing system command."
			c.review.After = c.manual
			c.recovery = pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK
			c.expectedRevision = manualLinkRevision(r.row.Path, source, c.step.SourceRevision)
			c.step.ManagedAfter = nil
		}
	}
	return c, nil
}

func keepFile(r *fileResource) *plannedChange {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_KEEP_EDIT, "Keep the reviewed file.")
	m := proto.CloneOf(r.managed)
	if m == nil {
		m = &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path}
	}
	m.KeptRevision = r.row.Revision
	c.prepare(r, nil, m, "", "")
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
		c.prepare(r, nil, nil, "", "")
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
	c.prepare(r, data, &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path, InstalledDigest: digest, BundleVersion: version.Format()}, "", "")
	c.recovery = pb.SetupRecovery_SETUP_RECOVERY_VERIFY
	return c
}

func planProfile(ctx context.Context, r *fileResource, fields map[string]bool, remove bool, repair *pb.SetupRepair) (*plannedChange, error) {
	c := fileChange(r, pb.SetupAction_SETUP_ACTION_EDIT_PROFILE, "Update the shell startup file.")
	if repair == nil && !remove && r.managed.GetKeptRevision() == r.row.Revision {
		c.outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
		c.review.Summary = "The reviewed startup edit is kept."
		return c, nil
	}
	primary := r.profiles[0]
	if !remove {
		enabled := 0
		compatible := true
		for _, profile := range r.profiles {
			if included(fields, profileKey(profile.installation.ProfileId)) {
				enabled++
				compatible = compatible && profile.loader == primary.loader
			}
		}
		if enabled == 0 {
			c.review.Summary = "Keep the startup file with the current profile choices."
			return c, nil
		}
		if enabled != len(r.profiles) || !compatible {
			c.needsReview("Several shell profiles share this path. Align their startup choices to edit it.")
			return c, nil
		}
	}

	if !r.observed || r.file.identity.links > 1 {
		c.needsReview("The startup file cannot be safely edited.")
		return c, nil
	}
	if remove && r.managed == nil {
		return nil, nil
	}
	if repair != nil && repair.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
		return keepFile(r), nil
	}
	file, err := observeRegular(ctx, r.row.Path, true)
	if err != nil || file.revision() != r.file.revision() {
		c.needsReview("Inspect the startup file again before updating it.")
		return c, nil
	}
	prior := r.managed.GetInstalledDigest()
	edit, err := editStartupProfile(file.content, *primary, prior, remove, repair != nil)
	if err != nil {
		c.needsReview(err.Error())
		c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
		return c, nil
	}
	if bytes.Equal(file.content, edit.content) {
		c.review.Summary = "The startup file needs no change."
		return c, nil
	}
	c.prepare(r, edit.content, &pb.SetupManagedFile{ResourceId: r.row.Id, Path: r.row.Path, InstalledDigest: edit.blockDigest, BundleVersion: version.Format()}, "", "")
	switch {
	case remove:
		c.review.Summary = fmt.Sprintf("Remove the unchanged LeapMux block at line %d.", edit.line)
	case primary.installation.Shell == pb.SetupShell_SETUP_SHELL_ZSH:
		c.review.Summary = fmt.Sprintf("Set the completion directory at line %d before zsh initializes completion.", edit.line)
	default:
		c.review.Summary = fmt.Sprintf("Update shell completion at line %d.", edit.line)
	}
	c.review.Diff = narrowDiff(edit.removed, edit.added)
	c.step.RemoveManagedRecord = remove
	c.recovery = pb.SetupRecovery_SETUP_RECOVERY_VERIFY
	return c, nil
}

func (h *Host) makePlan(ctx context.Context, s journalStore, intent *pb.SetupIntent) (*destinationPlan, error) {
	state, err := readAccountState(s.account)
	if err != nil {
		return nil, err
	}
	scan, err := h.newInventory(ctx, s.account, state)
	if err != nil {
		return nil, err
	}
	fields, err := scan.choices(intent)
	if err != nil {
		return nil, err
	}
	out := &destinationPlan{intent: intent, response: &pb.PreviewSetupResponse{DestinationId: s.account.destinationID()}}
	repairs := make(map[string]*pb.SetupRepair)
	for _, r := range intent.Repairs {
		resource := scan.files[r.ResourceId]
		if resource == nil || resource.row.Revision != r.Revision {
			return nil, ErrReviewChanged
		}
		repairs[r.ResourceId] = r
	}
	scripts := map[pb.SetupShell][]byte{}
	scriptErrors := map[pb.SetupShell]error{}
	for _, row := range scan.reply.Resources {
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
			c, err = h.planCommand(ctx, r, repair, scan)
		case r.shell != nil:
			family := r.shell.installation.Shell
			if repair == nil && (!slices.Contains(intent.Tools, pb.SetupTool_SETUP_TOOL_COMPLETION) || !included(fields, completionKey(family))) {
				continue
			}
			remove := intent.Mode == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
			if len(r.profiles) > 0 {
				c, err = planProfile(ctx, r, fields, remove, repair)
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
		if !p.installation.ProfileResolved && p.installation.Shell != pb.SetupShell_SETUP_SHELL_FISH {
			out.response.Notes = append(out.response.Notes, p.reason)
		}
		k := profileKey(p.installation.ProfileId)
		changed := slices.ContainsFunc(intent.Changes, func(ch *pb.SetupChoice) bool {
			return proto.Equal(ch.Key, k) || ch.Key.GetStartupFile() == p.installation.Shell
		})
		value := included(fields, k)
		if !changed || (value != slices.Contains(state.DeclinedProfileIds, p.installation.ProfileId)) {
			continue
		}
		id := digestParts("profile-choice", p.installation.ProfileId)
		c := &plannedChange{review: &pb.SetupChange{Id: id, ResourceId: id, UnitId: id, Key: k, Action: pb.SetupAction_SETUP_ACTION_EDIT_PROFILE, Summary: "Save the startup-file preference for " + p.installation.Edition, After: fmt.Sprint(value), Actionable: true},
			step: &pb.SetupJournalStep{ChangeId: id, UnitId: id, SavedChoices: []*pb.SetupChoice{{Key: k, Selected: value}}}, outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED}
		out.add(c)
	}
	if value := intent.SetSuggestions; value != 0 && value != state.Suggestions {
		id := "suggestions"
		out.add(&plannedChange{review: &pb.SetupChange{Id: id, ResourceId: id, UnitId: id, Action: pb.SetupAction_SETUP_ACTION_SUGGESTIONS, Summary: "Change setup suggestions.", Before: state.Suggestions.String(), After: value.String(), Actionable: true}, step: &pb.SetupJournalStep{ChangeId: id, UnitId: id}, outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED})
	}
	for _, id := range intent.CompareResourceIds {
		if !s.principal.CanReadFiles {
			return nil, ErrFileReadRequired
		}
		r := scan.files[id]
		if r == nil {
			c, e := compareBackup(ctx, s, id)
			if e != nil {
				return nil, e
			}
			out.add(c)
			continue
		}
		if r != nil && r.skill != nil {
			disk, e := observeRegular(ctx, r.row.Path, true)
			if e != nil {
				return nil, e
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
			c.review.Diff = skills.UnifiedDiff("a/"+r.row.Name, "b/"+r.row.Name, string(disk.content), want)
			out.add(c)
			continue
		}
		if r == nil || r.shell == nil || len(r.profiles) != 0 {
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
	for _, c := range out.changes {
		c.review.Outcome = c.outcome
		c.review.NextAction = c.recovery
		c.review.ManualCommand = c.manual
		if len(c.review.Diff) > 64<<10 {
			// Avoid splitting a UTF-8 sequence before protobuf serialization.
			c.review.Diff = strings.ToValidUTF8(c.review.Diff[:64<<10], "")
			c.review.DiffTruncated = true
		}
		if c.step != nil {
			evidence, err := revision(c.step)
			if err != nil {
				return nil, err
			}
			c.review.Precondition = digestParts(evidence, c.review.Before, c.review.After, c.review.Action.String())
		}
	}
	projected := make(map[string]*pb.SetupJournalStep)
	for _, c := range out.changes {
		if c.step != nil && c.step.Path != "" {
			projected[c.step.Path] = c.step
		}
	}
	for _, c := range out.changes {
		if c.recovery == pb.SetupRecovery_SETUP_RECOVERY_VERIFY {
			evidence, e := h.verificationTarget(ctx, scan, c.review.ResourceId, projected)
			if e == nil {
				c.expectedRevision = evidence.revision
			} else {
				c.recovery = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			}
		}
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
	plan, err := h.makePlan(ctx, s, intent)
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
