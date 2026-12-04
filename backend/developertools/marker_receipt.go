package developertools

import (
	"context"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

// Offer marker-only review for a held unit with proven payloads in an eligible skill root.
func (s journalStore) projectMarkerRecovery(ctx context.Context, journal *pb.SetupJournal, receipt *pb.SetupReceipt, steps map[string]*pb.SetupJournalStep) error {
	if receipt.State != pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED && receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
		return nil
	}
	for _, item := range receipt.Items {
		step := steps[item.ChangeId]
		if !item.CanSupersede || item.NextAction != pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN ||
			step == nil || filepath.Base(step.Path) != skills.MarkerFileName ||
			(journal.GetStartupRefresh() == nil && step.SkillMarkerFilesRevision == "") {
			continue
		}
		if s.canReviewMarker(ctx, journal, step) {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_MARKER
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s journalStore) canReviewMarker(ctx context.Context, journal *pb.SetupJournal, step *pb.SetupJournalStep) bool {
	lineage, err := s.markerReviewLineage(ctx, journal, step.UnitId)
	if err != nil {
		return false
	}
	// The marker lives directly inside the skill directory. Inspect its root
	// with the same ownership and filesystem checks used by the preview.
	root := filepath.Dir(filepath.Dir(step.Path))
	pin, eligible, err := inspectSkillRootPin(root)
	if err != nil || !eligible || pin.DirectoryID == "" {
		return false
	}
	onDisk, err := observeRegularWithSkillPin(ctx, step.Path, true, &pin)
	if err != nil {
		return false
	}
	_, err = s.reviewedMarkerPayload(ctx, lineage, onDisk)
	return err == nil
}
