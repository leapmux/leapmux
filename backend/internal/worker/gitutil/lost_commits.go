package gitutil

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// commitHolders lists the ref namespaces that keep a commit, each with the
// rev-list option that selects all of its refs.
var commitHolders = []struct{ namespace, option string }{
	{"refs/heads/", "--branches"},
	{"refs/tags/", "--tags"},
	{"refs/remotes/", "--remotes"},
}

// CountLostCommits counts the commits that the repository loses when branch
// goes away at tip: the commits that no other local branch, no tag, and no
// remote-tracking ref holds. An empty branch selects a detached HEAD at tip,
// and an empty tip selects an unborn HEAD, which loses nothing.
//
// A squash merge copies the changes and not the commits, so it counts as a
// loss. So does a push without a remote-tracking ref in this repository.
func (repository Repository) CountLostCommits(ctx context.Context, branch, tip string) (int32, error) {
	if tip == "" {
		return 0, nil
	}
	if !isGitObjectID(tip) {
		return 0, fmt.Errorf("count the lost commits: %q is not a commit ID", tip)
	}
	var excluded []string
	if branch != "" {
		var err error
		if excluded, err = repository.refsWithoutOwnCommits(ctx, branch); err != nil {
			return 0, fmt.Errorf("count the lost commits: %w", err)
		}
	}
	args := []string{"rev-list", "--count", tip, "--not"}
	for _, holder := range commitHolders {
		for _, ref := range excluded {
			if name, ok := strings.CutPrefix(ref, holder.namespace); ok {
				// The option takes a pattern, and applies only to the option after
				// it. A Git ref name holds no pattern character, so it matches one
				// ref.
				args = append(args, "--exclude="+name)
			}
		}
		args = append(args, holder.option)
	}
	output, err := repository.Output(ctx, args...)
	if err != nil {
		return 0, fmt.Errorf("count the lost commits: %w", err)
	}
	count, err := strconv.ParseInt(strings.TrimSpace(output), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("count the lost commits: %w", err)
	}
	return int32(count), nil
}

// refsWithoutOwnCommits lists the refs that the count must not take for a
// holder when branch goes away: the branch, and every symbolic ref. A symbolic
// ref holds only what its target holds, and the target counts itself. A
// "master" that follows a deleted "main" holds nothing.
//
// It refuses a branch name that Git does not list byte for byte. On a
// case-insensitive file system, HEAD can be refs/heads/Feat while the ref is
// refs/heads/feat. --exclude then misses the branch, which holds its own
// commits, and the count is 0.
func (repository Repository) refsWithoutOwnCommits(ctx context.Context, branch string) ([]string, error) {
	args := []string{"for-each-ref", "--format=%(refname) %(symref)"}
	for _, holder := range commitHolders {
		args = append(args, holder.namespace)
	}
	output, err := repository.Output(ctx, args...)
	if err != nil {
		return nil, err
	}
	listed := false
	var refs []string
	for _, line := range ParseLines(output) {
		ref, _, symbolic := strings.Cut(line, " ")
		deleted := ref == "refs/heads/"+branch
		listed = listed || deleted
		if deleted || symbolic {
			refs = append(refs, ref)
		}
	}
	if !listed {
		return nil, fmt.Errorf("git does not list a local branch %q", branch)
	}
	return refs, nil
}
