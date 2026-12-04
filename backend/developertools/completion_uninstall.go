package developertools

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func addRetainedCompletionLoaders(ctx context.Context, scan *inventory, plan *destinationPlan) error {
	removed := make(map[string]bool)
	profiles := make(map[string][]byte)
	for _, change := range plan.changes {
		if change.step == nil {
			continue
		}
		switch change.review.Action {
		case pb.SetupAction_SETUP_ACTION_REMOVE_OWNED:
			removed[change.step.Path] = true
		case pb.SetupAction_SETUP_ACTION_EDIT_PROFILE:
			profiles[change.step.Path] = change.step.ReviewedPayload
		default:
			// Only removals and startup-file edits affect these loaders.
		}
	}
	if len(removed) == 0 {
		return nil
	}
	for _, row := range scan.reply.Resources {
		profile := scan.files[row.Id]
		if profile == nil || len(profile.profiles) == 0 || !profile.observed || profile.file.missing != "" {
			continue
		}
		data, edited := profiles[row.Path]
		if !edited {
			current, err := observeRegular(ctx, row.Path, true)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || current.revision() != profile.file.revision() {
				continue
			}
			data = current.content
		}
		text, _, err := decodeProfile(data)
		if err != nil {
			continue
		}
		var paths []string
		for _, shell := range profile.profiles {
			for _, name := range completionFileNames(shell.installation.Shell) {
				path := filepath.Join(shell.scriptDir, name)
				if removed[path] && hasUserCompletionLoader(text, shell, path) {
					paths = append(paths, path)
				}
			}
		}
		if len(paths) == 0 {
			continue
		}
		slices.Sort(paths)
		change := fileChange(profile, pb.SetupAction_SETUP_ACTION_MANUAL_STEP,
			"Review the retained completion loader. Remove the completion loader from the startup file if you no longer need it.")
		change.review.Id = digestParts("retained-completion-loader", row.Id)
		change.review.UnitId = change.review.Id
		change.review.Paths = append(change.review.Paths, slices.Compact(paths)...)
		change.outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
		change.recovery = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
		plan.add(change)
	}
	return nil
}

func hasUserCompletionLoader(text string, profile *shellProfile, script string) bool {
	inManagedBlock := false
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		switch line {
		case profileBegin:
			inManagedBlock = true
		case profileEnd:
			inManagedBlock = false
		default:
			if !inManagedBlock && matchesCompletionLoader(line, profile, script) {
				return true
			}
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
	literal := strings.TrimSpace(line[separator:])
	if literal == quoteSh(script) {
		return true
	}
	if !strings.ContainsAny(script, "\\`$!\"") && literal == `"`+script+`"` {
		return true
	}
	return !strings.ContainsAny(script, " \t\r\n\\`$!\"'&;()<>|*?[") && literal == script
}
