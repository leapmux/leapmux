//go:build !windows

package developertools

import (
	"context"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func (fileWriter) writeInPlace(context.Context, *pb.SetupJournalStep, *reviewedDirectory, *reviewedDirectory) error {
	return ErrReviewChanged
}

func inspectWritableWindowsFile(*inspectedParent) (bool, error) { return false, ErrReviewChanged }

func (*Host) RecoverInterruptedFiles(context.Context) error { return nil }

func (journalStore) inPlaceFileEvidence(context.Context, *pb.SetupJournal, *pb.SetupJournalStep) (setupFileEvidence, error) {
	return setupFileEvidence{}, ErrReviewChanged
}

func (fileWriter) writeNewWindowsFile(context.Context, *pb.SetupJournalStep, *reviewedDirectory) error {
	return ErrReviewChanged
}

func windowsNewFileAccessMatches(*pb.SetupJournalStep, *reviewedDirectory, observedFile) (bool, error) {
	return false, ErrReviewChanged
}

func checkPendingWindowsNewFile(context.Context, *pb.SetupJournalStep, *reviewedDirectory, observedFile) error {
	return ErrReviewChanged
}

func (fileWriter) clearSettledWindowsWrite() error { return nil }

func (journalStore) newWindowsFileEvidence(context.Context, *pb.SetupJournal, *pb.SetupJournalStep) (setupFileEvidence, error) {
	return setupFileEvidence{}, ErrReviewChanged
}
