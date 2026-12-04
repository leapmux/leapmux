package developertools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

func managedBlock(raw []byte) (string, error) {
	text, _, err := decodeProfile(raw)
	if err != nil {
		return "", err
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	begin, end, err := profileMarkerOffsets(normalized)
	if err != nil || begin < 0 {
		return "", err
	}
	return normalized[begin:end], nil
}

var errUnknownComparison = errors.New("unknown setup comparison resource")

func backupResourceID(j *pb.SetupJournal, changeID string) string {
	return digestParts("backup-v1", j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, changeID)
}

// compareBackup resolves retained files while the account lock is held.
func (s journalStore) compareBackup(ctx context.Context, id string) (*plannedChange, error) {
	if !s.principal.CanReadFiles {
		return nil, ErrFileReadRequired
	}
	list, err := s.all(ctx)
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		for _, step := range j.Steps {
			if backupResourceID(j, step.ChangeId) != id {
				continue
			}
			index := slices.IndexFunc(j.Receipt.Items, func(item *pb.SetupResultItem) bool {
				return item.ChangeId == step.ChangeId
			})
			if index < 0 {
				return nil, errUnknownComparison
			}
			item := j.Receipt.Items[index]
			if item.BackupResourceId == "" {
				if !writesSetupFile(step, item.Action) || step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED ||
					!slices.ContainsFunc(j.Units, func(unit *pb.SetupJournalUnit) bool {
						return unit.UnitId == step.UnitId && unit.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
					}) {
					return nil, errUnknownComparison
				}
				evidence, err := s.fileEvidence(ctx, j, step)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if evidence.backupPath == "" {
					if err != nil {
						return nil, err
					}
					return nil, errUnknownComparison
				}
				return compareBackupFile(ctx, id, item, step, evidence.backupPath)
			}
			recovery, err := privateParent(s.recoveryPath(j, step), false)
			if err != nil {
				return nil, err
			}
			defer recovery.parent.close()
			path, err := verifiedBackup(ctx, recovery, step)
			if err != nil {
				return nil, err
			}
			if item.BackupResourceId != id || item.BackupPath != path || step.BackupPath != path {
				return nil, ErrReviewChanged
			}
			return compareBackupFile(ctx, id, item, step, path)
		}
	}
	return nil, errUnknownComparison
}

func compareBackupFile(ctx context.Context, id string, item *pb.SetupResultItem, step *pb.SetupJournalStep, path string) (*plannedChange, error) {
	c := &plannedChange{review: &pb.SetupChange{Id: digestParts("compare", id), ResourceId: id, Key: item.Key, Paths: []string{path, step.Path}, Action: item.Action, Summary: "Compare the retained backup with the current file."}, outcome: pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED}
	if item.Key.GetCliDirectory() != 0 {
		c.review.Summary = "The backup contains the original executable."
		return c, nil
	}
	old, err := observeRegular(ctx, path, true)
	if err != nil {
		return nil, err
	}
	if old.digest != step.BeforeDigest {
		return nil, ErrReviewChanged
	}
	now, err := observeRegular(ctx, step.Path, true)
	if err != nil {
		return nil, err
	}
	if item.Key.GetStartupProfileId() != "" {
		original, err := managedBlock(old.content)
		if err != nil {
			return nil, fmt.Errorf("compare the backup: %w", err)
		}
		current, err := managedBlock(now.content)
		if err != nil {
			return nil, fmt.Errorf("compare the current file: %w", err)
		}
		c.review.Diff = narrowDiff(original, current)
	} else {
		c.review.Diff = skills.UnifiedDiff("backup/"+filepath.Base(step.Path), "current/"+filepath.Base(step.Path), string(old.content), string(now.content))
	}
	return c, nil
}
