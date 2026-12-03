package developertools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

func managedBlock(text []byte) string {
	s, _, err := decodeProfile(text)
	if err != nil {
		return ""
	}
	start := false
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if line == profileBegin {
			if start {
				return ""
			}
			start = true
		}
		if start {
			lines = append(lines, line)
		}
		if start && line == profileEnd {
			return strings.Join(lines, "\n") + "\n"
		}
	}
	return ""
}

func compareBackup(ctx context.Context, s journalStore, id string) (*plannedChange, error) {
	if !s.principal.CanReadFiles {
		return nil, ErrFileReadRequired
	}
	list, err := s.all(ctx)
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		for _, item := range j.Receipt.Items {
			if item.BackupResourceId == "" || item.BackupResourceId != id {
				continue
			}
			for _, st := range j.Steps {
				if st.ChangeId != item.ChangeId {
					continue
				}
				path := filepath.Join(s.account.stateRoot(), "backups", s.principal.namespace(s.account), j.Receipt.OperationId, digestParts(st.ChangeId), "backup")
				if path != item.BackupPath || path != st.BackupPath {
					return nil, ErrReviewChanged
				}
				c := &plannedChange{review: &pb.SetupChange{Id: digestParts("compare", id), ResourceId: id, Key: item.Key, Paths: []string{path, st.Path}, Action: item.Action, Summary: "Compare the retained backup with the current file."}, outcome: pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED}
				if item.Key.GetCliDirectory() != 0 {
					c.review.Summary = "The backup contains the original executable."
					return c, nil
				}
				old, e := observeRegular(ctx, path, true)
				if e != nil {
					return nil, e
				}
				if old.digest != st.BeforeDigest {
					return nil, ErrReviewChanged
				}
				now, e := observeRegular(ctx, st.Path, true)
				if e != nil {
					return nil, e
				}
				if item.Key.GetStartupProfileId() != "" {
					c.review.Diff = narrowDiff(managedBlock(old.content), managedBlock(now.content))
				} else {
					c.review.Diff = skills.UnifiedDiff("backup/"+filepath.Base(st.Path), "current/"+filepath.Base(st.Path), string(old.content), string(now.content))
				}
				return c, nil
			}
		}
	}
	return nil, errors.New("unknown setup comparison resource")
}
