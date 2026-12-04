package developertools

import (
	"context"
	"errors"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/version"
)

func addCompletionPrerequisites(scan *inventory, plan *destinationPlan) {
	scripts := make(map[string]*plannedChange)
	for _, c := range plan.changes {
		if c.step != nil && (c.review.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION || c.review.Action == pb.SetupAction_SETUP_ACTION_BACK_UP_AND_REPLACE && c.review.Key.GetCompletion() != 0) {
			scripts[c.step.Path] = c
		}
	}
	for _, c := range plan.changes {
		if c.review.Action != pb.SetupAction_SETUP_ACTION_EDIT_PROFILE || c.step == nil || c.step.Path == "" {
			continue
		}
		profiles := scan.files[c.review.ResourceId].profiles
		paths := make(map[string]bool)
		for _, p := range profiles {
			// The first file is the script sourced by the startup loader.
			name := completionFileNames(p.installation.Shell)[0]
			path := filepath.Join(p.scriptDir, name)
			if paths[path] {
				continue
			}
			paths[path] = true
			proof := &pb.SetupCompletionPrerequisite{Path: path}
			if script := scripts[path]; script != nil {
				proof.Evidence = &pb.SetupCompletionPrerequisite_ChangeId{ChangeId: script.review.Id}
			} else {
				id := digestParts("completion", p.installation.Shell.String(), path)
				r := scan.files[id]
				if r == nil || !r.observed || r.file.missing != "" || r.file.identity.links != 1 ||
					r.managed.GetInstalledObjectId() != r.file.identity.object || r.managed.GetInstalledDigest() != r.file.digest ||
					r.managed.GetBundleVersion() != version.Format() {
					c.step = nil
					c.review.Actionable = false
					c.review.Diff = ""
					c.needsReview("The startup edit needs a current completion script. Install or repair the script first.")
					break
				}
				proof.Evidence = &pb.SetupCompletionPrerequisite_ReviewedRevision{ReviewedRevision: r.file.revision()}
			}
			c.step.CompletionPrerequisites = append(c.step.CompletionPrerequisites, proof)
		}
	}
}

func validateCompletionPrerequisites(ctx context.Context, step *pb.SetupJournalStep, journal *pb.SetupJournal, steps map[string]*pb.SetupJournalStep) error {
	for _, prerequisite := range step.GetCompletionPrerequisites() {
		path := prerequisite.GetPath()
		observed, err := observeRegular(ctx, path, false)
		if err == nil && observed.missing == "" {
			switch e := prerequisite.Evidence.(type) {
			case *pb.SetupCompletionPrerequisite_ReviewedRevision:
				if observed.revision() == e.ReviewedRevision {
					continue
				}
			case *pb.SetupCompletionPrerequisite_ChangeId:
				write := steps[e.ChangeId]
				if write.GetPath() == path && committedFileMatches(path, observed, journal, write) {
					continue
				}
			}
		}
		return errors.New("the reviewed completion script is unavailable. Inspect it again before editing the startup file")
	}
	return nil
}
