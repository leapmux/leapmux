package developertools

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

// An intent with only the predecessor asks to reconcile its verified marker.
// Tool selection or an explicit repair uses the ordinary setup planner.
func markerReviewPredecessor(intent *pb.SetupIntent) *pb.SetupPredecessor {
	if intent.Mode != pb.SetupMode_SETUP_MODE_CONFIGURE || len(intent.Predecessors) != 1 ||
		len(intent.Tools) != 0 || len(intent.Changes) != 0 || len(intent.Repairs) != 0 ||
		len(intent.CompareResourceIds) != 0 || intent.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
		return nil
	}
	return intent.Predecessors[0]
}

type markerEvidence struct {
	journal *pb.SetupJournal
	step    *pb.SetupJournalStep
}

func markerStep(prior *pb.SetupJournal, unitID string) (*pb.SetupJournalStep, error) {
	var marker *pb.SetupJournalStep
	for _, step := range prior.Steps {
		if step.UnitId == unitID && filepath.Base(step.Path) == skills.MarkerFileName {
			if marker != nil {
				return nil, ErrReviewChanged
			}
			marker = step
		}
	}
	if marker == nil {
		return nil, ErrReviewChanged
	}
	return marker, nil
}

// Marker-only successors carry no payload writes. Follow their admitted
// transfers to the startup journal that still holds that evidence.
func (s journalStore) markerReviewLineage(ctx context.Context, prior *pb.SetupJournal, unitID string) ([]markerEvidence, error) {
	var lineage []markerEvidence
	seen := make(map[unitIdentity]bool)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := journalUnitIdentity(prior, unitID)
		if seen[id] {
			return nil, ErrReviewChanged
		}
		seen[id] = true
		i := slices.IndexFunc(prior.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == unitID })
		if i < 0 || prior.Units[i].ReservationState != pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
			return nil, ErrReviewChanged
		}
		marker, err := markerStep(prior, unitID)
		if err != nil {
			return nil, err
		}
		if len(lineage) > 0 {
			current := lineage[0].step
			if marker.Path != current.Path || marker.RemoveFile != current.RemoveFile {
				return nil, ErrReviewChanged
			}
		}
		lineage = append(lineage, markerEvidence{journal: prior, step: marker})
		if prior.GetStartupRefresh() != nil {
			return lineage, nil
		}
		link := prior.Units[i].GetAcceptedPredecessor()
		if prior.GetRequest() == nil || marker.SkillMarkerFilesRevision == "" || link == nil {
			return nil, ErrReviewChanged
		}
		// Admission checked the predecessor revision before it transferred
		// ownership. Other units can still change that journal's revision.
		prior, err = s.load(link.OperationId)
		if err != nil {
			return nil, errors.Join(ErrReviewChanged, err)
		}
		unitID = link.UnitId
	}
}

func (s journalStore) planStartupMarkerReview(ctx context.Context, scan *inventory, predecessor *pb.SetupPredecessor) (*plannedChange, error) {
	prior, err := s.load(predecessor.OperationId)
	if err != nil {
		return nil, err
	}
	if prior.Receipt.JournalRevision != predecessor.JournalRevision {
		return nil, ErrReviewChanged
	}
	lineage, err := s.markerReviewLineage(ctx, prior, predecessor.UnitId)
	if err != nil {
		return nil, err
	}
	marker := lineage[0].step
	i := slices.IndexFunc(scan.skills.copies, func(copy *installedSkill) bool {
		return copy.root.eligible && copy.markerFile.observed && copy.markerFile.row.Path == marker.Path
	})
	if i < 0 {
		return nil, ErrReviewChanged
	}
	copy := scan.skills.copies[i]
	proof, err := s.reviewedMarkerPayload(ctx, lineage, copy.markerFile.file)
	if err != nil {
		return nil, err
	}
	var payload []byte
	if !marker.RemoveFile {
		payload, err = skills.RecordBytes(proof.desired)
		if err != nil {
			return nil, err
		}
	}
	action := pb.SetupAction_SETUP_ACTION_INSTALL_SKILL
	summary := "Restore the verified ownership marker for " + copy.skill.Name + "."
	onDisk := copy.markerFile.file
	if marker.RemoveFile {
		summary = "Remove the retired ownership marker for " + copy.skill.Name + "."
	}
	if marker.RemoveFile && onDisk.missing != "" || !marker.RemoveFile && onDisk.digest == blockDigest(string(payload)) {
		action = pb.SetupAction_SETUP_ACTION_KEEP_EDIT
		summary = "Keep the verified ownership marker state for " + copy.skill.Name + "."
	}
	change := fileChange(copy.markerFile, action, summary)
	change.review.UnitId = predecessor.UnitId
	change.prepare(copy.markerFile, payload, nil, "", "")
	change.step.RemoveFile = marker.RemoveFile
	change.step.PhysicalKeys = slices.Clone(marker.PhysicalKeys)
	change.step.SkillMarkerFilesRevision = proof.revision
	change.step.SkillMarkerRetiredFiles = proof.retiredFiles
	return change, nil
}

type markerPayloadProof struct {
	desired      *skills.Marker
	revision     string
	retiredFiles []string
}

// reviewedMarkerPayload checks the startup evidence and the current marker
// baseline before offering a marker-only review.
func (s journalStore) reviewedMarkerPayload(ctx context.Context, lineage []markerEvidence, onDisk observedFile) (markerPayloadProof, error) {
	baseline, err := s.markerLineageBaseline(ctx, lineage, onDisk)
	if err != nil {
		return markerPayloadProof{}, err
	}
	startup := lineage[len(lineage)-1]
	skillName := filepath.Base(filepath.Dir(startup.step.Path))
	desired, err := markerFromStep(startup.step, skillName)
	if err != nil {
		return markerPayloadProof{}, err
	}
	retired, err := retiredMarkerFiles(lineage, baseline, desired)
	if err != nil {
		return markerPayloadProof{}, err
	}
	files, revision, err := observeMarkerFiles(ctx, startup.step.Path, desired, retired)
	if err != nil {
		return markerPayloadProof{}, err
	}
	if err := s.confirmMarkerOwnership(ctx, startup.journal, startup.step, baseline, desired, files); err != nil {
		return markerPayloadProof{}, err
	}
	return markerPayloadProof{desired: desired, revision: revision, retiredFiles: retired}, nil
}

func retiredMarkerFiles(lineage []markerEvidence, baseline, desired *skills.Marker) ([]string, error) {
	retired := map[string]struct{}{}
	for rel := range baseline.Files {
		if _, retained := desired.Files[rel]; !retained {
			retired[rel] = struct{}{}
		}
	}
	// A prior marker publication can already have removed a name from the
	// live baseline. Carry its reviewed absence through the next review.
	for _, evidence := range lineage {
		for _, rel := range evidence.step.SkillMarkerRetiredFiles {
			retired[rel] = struct{}{}
		}
	}
	startup := lineage[len(lineage)-1]
	dir := filepath.Dir(startup.step.Path)
	for _, step := range startup.journal.Steps {
		if step.UnitId != startup.step.UnitId || step.Path == startup.step.Path || !step.RemoveFile {
			continue
		}
		rel, err := filepath.Rel(dir, step.Path)
		if err != nil {
			return nil, errors.Join(ErrReviewChanged, err)
		}
		retired[filepath.ToSlash(rel)] = struct{}{}
	}
	return slices.Sorted(maps.Keys(retired)), nil
}

// A successor can first see the marker after an earlier operation captured it.
// Validate each newer observation of the absence before using the capture.
func (s journalStore) markerLineageBaseline(ctx context.Context, lineage []markerEvidence, onDisk observedFile) (*skills.Marker, error) {
	for _, evidence := range lineage {
		baseline, err := s.reviewedMarkerBaseline(ctx, evidence.journal, evidence.step, onDisk)
		if err != nil || len(baseline.Files) != 0 {
			return baseline, err
		}
	}
	return &skills.Marker{}, nil
}

func (s journalStore) reviewedMarkerBaseline(ctx context.Context, prior *pb.SetupJournal, marker *pb.SetupJournalStep, onDisk observedFile) (*skills.Marker, error) {
	dst, err := parentForStep(marker, prior, nil, nil)
	if err != nil {
		return nil, err
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 || dst.parent.ancestry != onDisk.ancestor {
		return nil, ErrReviewChanged
	}
	skillName := filepath.Base(filepath.Dir(marker.Path))
	if onDisk.missing == "" && captureMatches(onDisk, marker) {
		return skills.DecodeMarker(onDisk.content, skillName)
	}
	evidence, err := s.fileEvidence(ctx, prior, marker)
	if onDisk.missing == "" {
		if err == nil && evidence.published {
			return skills.DecodeMarker(onDisk.content, skillName)
		}
		return nil, errors.Join(ErrReviewChanged, err)
	}
	if marker.BeforeObjectId == "" {
		return &skills.Marker{}, nil
	}
	if evidence.backupPath == "" {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	backup, err := observeRegular(ctx, evidence.backupPath, true)
	if err != nil || backup.digest != marker.BeforeDigest {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	return skills.DecodeMarker(backup.content, skillName)
}

func markerFromStep(step *pb.SetupJournalStep, skillName string) (*skills.Marker, error) {
	if step.RemoveFile {
		return &skills.Marker{}, nil
	}
	return skills.DecodeMarker(step.ReviewedPayload, skillName)
}

func observeMarkerFiles(ctx context.Context, markerPath string, marker *skills.Marker, retiredFiles []string) (map[string]observedFile, string, error) {
	dir := filepath.Dir(markerPath)
	pin, eligible, err := inspectSkillRootPin(filepath.Dir(dir))
	if err != nil || !eligible || pin.DirectoryID == "" {
		return nil, "", errors.Join(ErrReviewChanged, err)
	}
	parent, err := inspectParentChecked(markerPath, &pin, nil)
	if err != nil {
		return nil, "", err
	}
	complete := len(parent.remaining) == 1
	parent.close()
	if !complete {
		return nil, "", ErrReviewChanged
	}
	files := make(map[string]observedFile, len(marker.Files))
	revisions := []string{"skill-marker-files-v2"}
	for _, rel := range slices.Sorted(maps.Keys(marker.Files)) {
		file, err := observeRegularWithSkillPin(ctx, filepath.Join(dir, filepath.FromSlash(rel)), false, &pin)
		id := marker.FileIdentities[rel]
		if err != nil || file.missing != "" || file.identity.links != 1 ||
			file.digest != marker.Files[rel] || id != "" && file.identity.object != id {
			return nil, "", errors.Join(ErrReviewChanged, err)
		}
		files[rel] = file
		revisions = append(revisions, rel, file.revision())
	}
	for _, rel := range retiredFiles {
		local := filepath.FromSlash(rel)
		_, retained := marker.Files[rel]
		if retained || local == "." || local == skills.MarkerFileName || !filepath.IsLocal(local) || filepath.Clean(local) != local {
			return nil, "", ErrReviewChanged
		}
		file, err := observeRegularWithSkillPin(ctx, filepath.Join(dir, local), false, &pin)
		if err != nil || file.missing == "" {
			return nil, "", errors.Join(ErrReviewChanged, err)
		}
		revisions = append(revisions, rel, file.revision())
	}
	return files, digestParts(revisions...), nil
}

func (s journalStore) confirmMarkerOwnership(ctx context.Context, prior *pb.SetupJournal, step *pb.SetupJournalStep, baseline, desired *skills.Marker, files map[string]observedFile) error {
	if desired.FileIdentities == nil {
		desired.FileIdentities = make(map[string]string, len(files))
	}
	payloads := make(map[string]*pb.SetupJournalStep)
	for _, payload := range prior.Steps {
		if payload.UnitId == step.UnitId && payload != step && !payload.RemoveFile {
			payloads[payload.Path] = payload
		}
	}
	for rel, file := range files {
		if baseline.Files[rel] != file.digest || baseline.FileIdentities[rel] != file.identity.object {
			path := filepath.Join(filepath.Dir(step.Path), filepath.FromSlash(rel))
			payload := payloads[path]
			if payload == nil {
				return ErrReviewChanged
			}
			evidence, err := s.fileEvidence(ctx, prior, payload)
			if err != nil || !evidence.published {
				return errors.Join(ErrReviewChanged, err)
			}
		}
		desired.FileIdentities[rel] = file.identity.object
	}
	return nil
}

// reviewedMarkerPrerequisite binds a marker-only review to the exact payload
// files and retired paths proved by its admitted startup lineage.
func (s journalStore) reviewedMarkerPrerequisite(ctx context.Context, predecessor *pb.SetupPredecessor, step *pb.SetupJournalStep) (func() error, error) {
	prior, err := s.load(predecessor.GetOperationId())
	if err != nil {
		return nil, err
	}
	lineage, err := s.markerReviewLineage(ctx, prior, predecessor.UnitId)
	if err != nil {
		return nil, err
	}
	startup := lineage[len(lineage)-1]
	if startup.step.Path != step.Path || startup.step.RemoveFile != step.RemoveFile {
		return nil, ErrReviewChanged
	}
	desired, err := markerFromStep(step, filepath.Base(filepath.Dir(step.Path)))
	if err != nil {
		return nil, err
	}
	return func() error {
		_, revision, err := observeMarkerFiles(ctx, step.Path, desired, step.SkillMarkerRetiredFiles)
		if err != nil || revision != step.SkillMarkerFilesRevision {
			return errors.Join(ErrReviewChanged, err)
		}
		return nil
	}, nil
}

func (s journalStore) writeReviewedSkillMarker(ctx context.Context, writer fileWriter, journal *pb.SetupJournal, unit *pb.SetupJournalUnit, step *pb.SetupJournalStep, action pb.SetupAction) error {
	check, err := s.reviewedMarkerPrerequisite(ctx, unit.GetAcceptedPredecessor(), step)
	if err != nil {
		return err
	}
	if action == pb.SetupAction_SETUP_ACTION_KEEP_EDIT {
		if err := check(); err != nil {
			return err
		}
		return s.checkPendingFile(ctx, journal, step)
	}
	writer.checkPrerequisite = check
	return writer.write(ctx, step)
}
