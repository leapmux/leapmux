package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

const (
	localBranchPrefix  = "refs/heads/"
	remoteBranchPrefix = "refs/remotes/"
)

// A qualified selection pins the namespace. A short argument lets the
// Worker resolve the name at execution time.
func splitBranchRef(ref string) (prefix, name string) {
	for _, prefix := range []string{localBranchPrefix, remoteBranchPrefix} {
		if name, ok := strings.CutPrefix(ref, prefix); ok {
			return prefix, name
		}
	}
	return "", ref
}

// A tag can have the literal name refs/remotes/origin/main. Git's
// revision parser can resolve that tag even after the selected ref vanishes.
func exactBranchCommitArgs(ref string) []string {
	return []string{"show-ref", "--verify", "--hash", "--", ref}
}

func exactBranchCommit(ctx context.Context, dir, ref string) (string, error) {
	out, err := gitutil.Output(ctx, dir, exactBranchCommitArgs(ref)...)
	if err != nil {
		return "", fmt.Errorf("resolve branch %q: %w", ref, err)
	}
	return strings.TrimSpace(out), nil
}

func creationCommit(ctx context.Context, dir, ref string) (string, error) {
	if prefix, _ := splitBranchRef(ref); prefix != "" {
		return exactBranchCommit(ctx, dir, ref)
	}
	out, err := gitutil.Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(out), err
}

// Reuse Git's remote fetch configuration for all entries in a listing.
// An exact or wildcard destination must identify a single source branch.
type fetchMappings map[string][]string

func readFetchMappings(ctx context.Context, dir string) (fetchMappings, error) {
	values, err := readGitConfigValues(ctx, dir, "^remote[.].+[.]fetch$")
	if err != nil {
		return nil, fmt.Errorf("read remote fetch configuration: %w", err)
	}
	return values, nil
}

type trackingSource struct {
	remote string
	branch string
}

func (m fetchMappings) source(ref string) (trackingSource, error) {
	var found trackingSource
	for key, specs := range m {
		remote := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".fetch")
		for _, spec := range specs {
			source, destination, ok := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
			if !ok || !strings.HasPrefix(source, localBranchPrefix) {
				continue
			}
			part, matches := matchFetchSource(ref, destination)
			if !matches {
				continue
			}
			source = strings.Replace(source, "*", part, 1)
			if excludedFetchSource(source, specs) {
				continue
			}
			candidate := trackingSource{remote: remote, branch: strings.TrimPrefix(source, localBranchPrefix)}
			if found.remote != "" && found != candidate {
				return trackingSource{}, fmt.Errorf("more than one fetch mapping matches %q: %w", ref, gitutil.ErrInvalidArgument)
			}
			found = candidate
		}
	}
	if found.remote == "" {
		return trackingSource{}, fmt.Errorf("no branch fetch mapping matches %q: %w", ref, gitutil.ErrInvalidArgument)
	}
	if err := gitutil.ValidateBranchName(found.branch); err != nil {
		return trackingSource{}, err
	}
	if found.branch == "HEAD" {
		return trackingSource{}, fmt.Errorf("cannot check out HEAD as a local branch: %w", gitutil.ErrInvalidArgument)
	}
	return found, nil
}

func excludedFetchSource(source string, specs []string) bool {
	for _, spec := range specs {
		if pattern, excluded := strings.CutPrefix(spec, "^"); excluded {
			if _, matches := matchFetchSource(source, pattern); matches {
				return true
			}
		}
	}
	return false
}

// A selected remote carries its expected destination as a Git refspec.
// Check the destination against live configuration before the mutation.
func splitCheckoutSelection(selection string) (ref, expected string, err error) {
	ref, destination, paired := strings.Cut(gitutil.TrimRefPadding(selection), ":")
	if !paired {
		return ref, "", nil
	}
	expected, ok := strings.CutPrefix(destination, localBranchPrefix)
	if !strings.HasPrefix(ref, remoteBranchPrefix) || !ok || expected == "" {
		return "", "", fmt.Errorf("invalid checkout selection: %w", gitutil.ErrInvalidArgument)
	}
	return ref, expected, gitutil.ValidateBranchName(expected)
}

var errCheckoutChanged = errors.New("the checkout choices changed. Select the branch again")
