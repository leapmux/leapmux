package gitutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/util/pathutil"
)

// Repository identifies common administrative storage, independent of a checkout.
type Repository struct{ GitDir string }

func (repository Repository) commandArgs(args ...string) ([]string, error) {
	if !filepath.IsAbs(repository.GitDir) {
		return nil, errors.New("the Git administrative directory must be absolute")
	}
	// Pin Git's working directory to the administrative directory so --git-dir
	// commands never inherit a deleted or unrelated worker process CWD.
	// Using -C (rather than cmd.Dir) also matches runGit and keeps missing
	// directory failures as native Git exit errors.
	full := make([]string, 0, len(args)+3)
	full = append(full, "-C", repository.GitDir, "--git-dir="+repository.GitDir)
	full = append(full, args...)
	return full, nil
}

func (repository Repository) capture(ctx context.Context, args ...string) (stdout, stderr []byte, err error) {
	full, err := repository.commandArgs(args...)
	if err != nil {
		return nil, nil, err
	}
	out, diagnostic, err := captureGitCommand(ctx, full...)
	if err != nil {
		err = wrapWithStderr(err, diagnostic)
	}
	return out.Bytes(), diagnostic.Bytes(), err
}

func (repository Repository) Output(ctx context.Context, args ...string) (string, error) {
	output, _, err := repository.capture(ctx, args...)
	if err != nil {
		return "", err
	}
	return string(output), nil
}
func (repository Repository) Bytes(ctx context.Context, args ...string) ([]byte, error) {
	output, _, err := repository.capture(ctx, args...)
	if err != nil {
		return nil, err
	}
	return output, nil
}
func (repository Repository) Run(ctx context.Context, args ...string) error {
	_, _, err := repository.capture(ctx, args...)
	return err
}
func (repository Repository) DeleteBranch(ctx context.Context, branch string) error {
	if err := ValidateBranchName(branch); err != nil {
		return err
	}
	full, err := repository.commandArgs("branch", "-D", branch)
	if err != nil {
		return err
	}
	return deleteBranchCommand(ctx, NewGitCmd(ctx, full...), branch)
}

// WorktreeEntry retains the bare marker and unrestricted NUL-framed paths.
type WorktreeEntry struct {
	Path, Branch         string
	IsMain, Bare, Locked bool
	LockReason           string
	// Head is the commit of the worktree. It is empty for a bare repository, and all zeros before the first
	// commit.
	Head string
}

func (repository Repository) Worktrees(ctx context.Context) ([]WorktreeEntry, error) {
	output, err := repository.Bytes(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("git worktree list: %w", err)
	}
	return parseWorktrees(output)
}

func parseWorktrees(output []byte) ([]WorktreeEntry, error) {
	if len(output) == 0 || output[len(output)-1] != 0 {
		return nil, errors.New("git returned an unframed worktree list")
	}
	var entries []WorktreeEntry
	var current *WorktreeEntry
	for _, field := range SplitNUL(output) {
		if field == "" {
			current = nil
			continue
		}
		if path, found := strings.CutPrefix(field, "worktree "); found {
			if path == "" || current != nil {
				return nil, errors.New("git returned invalid worktree framing")
			}
			entries = append(entries, WorktreeEntry{Path: path, IsMain: len(entries) == 0})
			current = &entries[len(entries)-1]
			continue
		}
		if current == nil {
			return nil, errors.New("git returned a worktree field without a path")
		}
		switch {
		case strings.HasPrefix(field, "HEAD "):
			current.Head = strings.TrimPrefix(field, "HEAD ")
		case strings.HasPrefix(field, "branch refs/heads/"):
			current.Branch = strings.TrimPrefix(field, "branch refs/heads/")
		case field == "bare":
			current.Bare = true
		case field == "locked":
			current.Locked = true
		case strings.HasPrefix(field, "locked "):
			current.Locked = true
			current.LockReason = strings.TrimPrefix(field, "locked ")
		}
	}
	if current != nil {
		return nil, errors.New("git returned an incomplete worktree record")
	}
	if len(entries) == 0 {
		return nil, errors.New("git returned no repository worktree entry")
	}
	return entries, nil
}

func (repository Repository) IsBranchInUse(ctx context.Context, branch string) (bool, error) {
	if err := ValidateBranchName(branch); err != nil {
		return false, err
	}
	entries, err := repository.Worktrees(ctx)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Branch == branch {
			return true, nil
		}
	}
	return false, nil
}

// VerifiedMainWorktreeRoot verifies the first worktree entry before publishing
// it as the repository's main checkout root. A separate administrative
// directory can occupy Git's non-bare first entry. queryCandidate inspects a
// candidate differing from selected.TopLevel and reports (paths, ok, err),
// where ok=false means the candidate is not a Git repository.
func VerifiedMainWorktreeRoot(
	ctx context.Context,
	selected WorktreePaths,
	entries []WorktreeEntry,
	queryCandidate func(context.Context, string) (WorktreePaths, bool, error),
) (string, error) {
	if len(entries) == 0 {
		return "", errors.New("git returned no main worktree candidate")
	}
	if entries[0].Bare {
		return "", nil
	}
	candidate := pathutil.Canonicalize(entries[0].Path)
	if pathutil.SamePath(candidate, selected.CommonDir) {
		return "", nil
	}
	stat, err := os.Stat(candidate)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect the main worktree candidate: %w", err)
	}
	if !stat.IsDir() {
		return "", nil
	}
	paths := selected
	if !pathutil.SamePath(selected.TopLevel, candidate) {
		var ok bool
		paths, ok, err = queryCandidate(ctx, candidate)
		if err != nil {
			return "", fmt.Errorf("verify the main worktree candidate: %w", err)
		}
		if !ok {
			return "", nil
		}
	}
	if !pathutil.SamePath(paths.TopLevel, candidate) || !pathutil.SamePath(paths.CommonDir, selected.CommonDir) || !pathutil.SamePath(paths.GitDir, paths.CommonDir) {
		return "", nil
	}
	return candidate, nil
}
