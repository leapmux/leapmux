package developertools

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/version"
)

func completionPrimary(profile *shellProfile) string {
	return filepath.Join(profile.scriptDir, completionFileNames(profile.installation.Shell)[0])
}

func fishPrimaryForWrapper(profile *shellProfile, path string) string {
	if profile.installation.Shell == pb.SetupShell_SETUP_SHELL_FISH && filepath.Base(path) == "lmx.fish" {
		return completionPrimary(profile)
	}
	return ""
}

func completionWritesByPath(plan *destinationPlan) map[string]*plannedChange {
	writes := make(map[string]*plannedChange)
	for _, c := range plan.changes {
		if c.step == nil || !writesSetupFile(c.step, c.review.Action) {
			continue
		}
		if c.review.Key.GetCompletion() != 0 || c.review.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			writes[c.step.Path] = c
			for _, alias := range c.step.ProfilePaths {
				writes[alias.Path] = c
			}
		}
	}
	return writes
}

func addCompletionPrerequisites(scan *inventory, plan *destinationPlan) {
	writes := completionWritesByPath(plan)
	for _, c := range plan.changes {
		if c.step == nil || !writesSetupFile(c.step, c.review.Action) {
			continue
		}
		resource := scan.files[c.review.ResourceId]
		if resource == nil || resource.shell == nil {
			continue
		}
		paths := make(map[string]pb.SetupShell)
		if c.review.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			for _, profile := range resource.profiles {
				paths[completionPrimary(profile)] = profile.installation.Shell
			}
		} else if path := fishPrimaryForWrapper(resource.shell, c.step.Path); path != "" {
			paths[path] = resource.shell.installation.Shell
		}
		// The prerequisite records participate in the signed review.
		var ordered []string
		for path := range paths {
			ordered = append(ordered, path)
		}
		slices.Sort(ordered)
		for _, path := range ordered {
			proof := &pb.SetupCompletionPrerequisite{Path: path}
			if script := writes[path]; script != nil && script.step != nil {
				proof.Evidence = &pb.SetupCompletionPrerequisite_ChangeId{ChangeId: script.review.Id}
			} else {
				id := digestParts("completion", paths[path].String(), path)
				r := scan.files[id]
				if r == nil || !r.observed || r.file.missing != "" || r.file.identity.links != 1 ||
					r.managed.GetInstalledObjectId() != r.file.identity.object || r.managed.GetInstalledDigest() != r.file.digest ||
					r.managed.GetBundleVersion() != version.Format() {
					blockCompletionWrite(c, "This change needs a current completion script. Install or repair the script first.")
					break
				}
				proof.Evidence = &pb.SetupCompletionPrerequisite_ReviewedRevision{ReviewedRevision: r.file.revision()}
			}
			c.step.CompletionPrerequisites = append(c.step.CompletionPrerequisites, proof)
		}
	}
	orderCompletionWrites(plan)
}

func blockCompletionWrite(change *plannedChange, reason string) {
	change.step = nil
	change.review.Actionable = false
	change.review.Diff = ""
	change.needsReview(reason)
}

func orderCompletionWrites(plan *destinationPlan) {
	changes := make(map[string]*plannedChange, len(plan.changes))
	for _, change := range plan.changes {
		changes[change.review.Id] = change
	}
	ordered := make([]*plannedChange, 0, len(plan.changes))
	visited := make(map[*plannedChange]bool, len(plan.changes))
	var appendWithPrerequisites func(*plannedChange)
	appendWithPrerequisites = func(change *plannedChange) {
		if change == nil || visited[change] {
			return
		}
		visited[change] = true
		for _, proof := range change.step.GetCompletionPrerequisites() {
			appendWithPrerequisites(changes[proof.GetChangeId()])
		}
		ordered = append(ordered, change)
	}
	for _, change := range plan.changes {
		appendWithPrerequisites(change)
	}
	plan.changes = ordered
	for i, change := range ordered {
		plan.response.Changes[i] = change.review
	}
}

func validateCompletionPrerequisites(ctx context.Context, step *pb.SetupJournalStep, journal *pb.SetupJournal, steps map[string]*pb.SetupJournalStep) error {
	for _, prerequisite := range step.GetCompletionPrerequisites() {
		path := prerequisite.GetPath()
		observed, err := observeRegular(ctx, path, false)
		if err == nil {
			switch e := prerequisite.Evidence.(type) {
			case *pb.SetupCompletionPrerequisite_ReviewedRevision:
				if observed.revision() == e.ReviewedRevision {
					continue
				}
			case *pb.SetupCompletionPrerequisite_ChangeId:
				write := steps[e.ChangeId]
				if (samePath(write.GetPath(), path) || slices.ContainsFunc(write.GetProfilePaths(), func(alias *pb.SetupProfilePath) bool {
					return samePath(alias.Path, path)
				})) && committedFileMatches(path, observed, journal, write) {
					continue
				}
			}
		}
		return errors.New("a reviewed completion dependency changed. Inspect it again before continuing")
	}
	return nil
}
