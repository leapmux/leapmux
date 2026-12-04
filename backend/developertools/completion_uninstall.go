package developertools

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type completionReference struct {
	path    string
	profile *shellProfile
}

func completionReferences(scan *inventory, resource *fileResource) []completionReference {
	p := resource.shell
	family := p.installation.Shell
	if family != pb.SetupShell_SETUP_SHELL_BASH && resource.row.Path != completionPrimary(p) {
		return nil
	}
	if family == pb.SetupShell_SETUP_SHELL_FISH {
		for _, name := range completionFileNames(family) {
			path := filepath.Join(p.scriptDir, name)
			if fishPrimaryForWrapper(p, path) == resource.row.Path {
				return []completionReference{{path: path}}
			}
		}
	}
	// Zsh adds a directory to fpath. Its loader does not source the script.
	if family == pb.SetupShell_SETUP_SHELL_ZSH {
		return nil
	}
	var references []completionReference
	for i := range scan.profiles {
		profile := &scan.profiles[i]
		if family != profile.installation.Shell || !sameDirectory(p.scriptDir, profile.scriptDir) {
			continue
		}
		for _, path := range []string{profile.installation.InteractiveProfile, profile.loginFile} {
			if path != "" && !slices.ContainsFunc(references, func(ref completionReference) bool {
				return samePath(ref.path, path)
			}) {
				references = append(references, completionReference{path: path, profile: profile})
			}
		}
	}
	return references
}

func addCompletionRemovalPrerequisites(ctx context.Context, scan *inventory, plan *destinationPlan) error {
	writes := completionWritesByPath(plan)
	reported := make(map[string]bool)
	for _, change := range plan.changes {
		if change.step == nil || !change.step.RemoveFile || change.review.Key.GetCompletion() == 0 {
			continue
		}
		script := change.step.Path
		for _, ref := range completionReferences(scan, scan.files[change.review.ResourceId]) {
			proof := &pb.SetupCompletionPrerequisite{Path: ref.path}
			var data []byte
			if dependent := writes[ref.path]; dependent != nil && dependent.step != nil {
				data = dependent.step.ReviewedPayload
				proof.Evidence = &pb.SetupCompletionPrerequisite_ChangeId{ChangeId: dependent.review.Id}
			} else {
				current, err := observeRegular(ctx, ref.path, true)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					blockCompletionWrite(change, "Inspect the completion dependency at "+ref.path+" before removing this script.")
					break
				}
				data = current.content
				proof.Evidence = &pb.SetupCompletionPrerequisite_ReviewedRevision{ReviewedRevision: current.revision()}
			}
			text, _, err := decodeProfile(data)
			if err != nil {
				blockCompletionWrite(change, "Review the completion dependency at "+ref.path+" before removing this script.")
				break
			}
			if ref.profile == nil {
				if strings.TrimSpace(text) == strings.TrimSpace(string(completionFileContent("lmx.fish", nil))) {
					blockCompletionWrite(change, "Remove the fish completion wrapper at "+ref.path+" before removing this script.")
					break
				}
			} else if hasCompletionLoader(text, ref.profile, script) {
				blockCompletionWrite(change, "Remove the completion loader at "+ref.path+" before removing this script.")
				if !reported[ref.path] {
					reported[ref.path] = true
					id := digestParts("retained-completion-loader", ref.path)
					plan.add(&plannedChange{
						review: &pb.SetupChange{Id: id, UnitId: id, ResourceId: id,
							Key: profileKey(ref.profile.installation.ProfileId), Paths: []string{ref.path, script},
							Action:  pb.SetupAction_SETUP_ACTION_MANUAL_STEP,
							Summary: "Remove the completion loader from the startup file before uninstalling the script."},
						outcome: pb.SetupOutcome_SETUP_OUTCOME_KEPT, recovery: pb.SetupRecovery_SETUP_RECOVERY_REINSPECT,
					})
				}
				break
			}
			change.step.CompletionPrerequisites = append(change.step.CompletionPrerequisites, proof)
		}
	}
	orderCompletionWrites(plan)
	return nil
}

func hasCompletionLoader(text string, profile *shellProfile, script string) bool {
	for raw := range strings.SplitSeq(text, "\n") {
		if matchesCompletionLoader(strings.TrimSpace(raw), profile, script) {
			return true
		}
	}
	return false
}

func matchesCompletionLoader(line string, profile *shellProfile, script string) bool {
	if profile.installation.Shell != pb.SetupShell_SETUP_SHELL_BASH {
		return line != "" && (line == profile.loader || slices.Contains(profile.existingLoaders, line))
	}
	separator := strings.IndexAny(line, " \t")
	if separator < 0 {
		return false
	}
	command := line[:separator]
	if command != "source" && command != "." {
		return false
	}
	argument := strings.TrimSpace(line[separator:])
	hasLiteral := func(literal string) bool {
		rest, ok := strings.CutPrefix(argument, literal)
		return ok && (rest == "" || strings.ContainsRune(" \t\r;|&<>", rune(rest[0])))
	}
	if hasLiteral(quoteSh(script)) {
		return true
	}
	if !strings.ContainsAny(script, "\\`$!\"") && hasLiteral(`"`+script+`"`) {
		return true
	}
	return !strings.ContainsAny(script, " \t\r\n\\`$!\"'&;()<>|*?[") && hasLiteral(script)
}
