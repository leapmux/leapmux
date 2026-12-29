package service

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// The entry owns these handles until startup, including rollback, finishes.
// Reviews share a set across inspection, consumption and expiry.
type directoryGuards struct {
	source  *gitutil.WorktreePaths
	mu      sync.Mutex
	closed  bool
	handles map[string]*gitutil.DirectoryGuard
}

func guardDirectories(paths ...string) (*directoryGuards, error) {
	g := &directoryGuards{}
	if err := g.add(paths...); err != nil {
		g.close()
		return nil, err
	}
	return g, nil
}

func (g *directoryGuards) add(paths ...string) error {
	for _, path := range paths {
		if err := g.addInput(path, path); err != nil {
			return err
		}
	}
	return nil
}

// Git can receive the user's original spelling. Hold that route as well
// as the resolved path so a symlink change cannot redirect a mutation.
func (g *directoryGuards) addInput(input, expected string) error {
	if g == nil || input == "" {
		return nil
	}
	path, err := g.hold(input)
	if err != nil {
		return err
	}
	if path != expected {
		return fmt.Errorf("the selected directory changed: %s", input)
	}
	return nil
}

func (g *directoryGuards) hold(input string) (string, error) {
	if g == nil {
		return nativeDirectory(input)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return "", errSelectedWorktreeChanged
	}
	if h := g.handles[input]; h != nil {
		return h.Path(), h.Verify()
	}
	h, err := gitutil.OpenDirectoryGuard(input)
	if err != nil {
		return "", fmt.Errorf("the selected directory changed: %w", err)
	}
	if g.handles == nil {
		g.handles = make(map[string]*gitutil.DirectoryGuard)
	}
	g.handles[input] = h
	return h.Path(), nil
}

func (g *directoryGuards) verify() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.verifyLocked()
}

func (g *directoryGuards) verifyLocked() error {
	if g.closed {
		return errSelectedWorktreeChanged
	}
	for _, h := range g.handles {
		if err := h.Verify(); err != nil {
			return fmt.Errorf("the selected launch directory changed: %w", err)
		}
	}
	return nil
}

// releasePrimary ends the source hold once an independent worktree takes
// its place. An additional directory can also be a source repository path.
func (g *directoryGuards) releasePrimary(additional []launchDirectorySelection) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for path, h := range g.handles {
		keep := false
		for _, extra := range additional {
			if extra.Path == h.Path() {
				keep = true
				break
			}
		}
		if !keep {
			_ = h.Close()
			delete(g.handles, path)
		}
	}
}

func (g *directoryGuards) close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closeLocked()
}

// A consuming review can wait for the timer and for concurrent readers.
// Check after both waits and revoke all borrowed copies before unlocking.
func (g *directoryGuards) verifyAndClose() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	defer g.closeLocked()
	return g.verifyLocked()
}

func (g *directoryGuards) closeLocked() {
	g.closed = true
	for _, h := range g.handles {
		_ = h.Close()
	}
	g.handles = nil
}

func nativeDirectory(path string) (string, error) {
	h, err := gitutil.OpenDirectoryGuard(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = h.Close() }()
	return h.Path(), nil
}

func (g *directoryGuards) guardSource(ctx context.Context, plan gitModePlan) error {
	switch plan.Mode {
	case gitModeUseCurrent:
		if plan.WorkingDir != "" {
			if _, err := g.hold(plan.WorkingDir); err != nil {
				return err
			}
		}
	case gitModeCreateBranch, gitModeCheckoutBranch, gitModeCreateWorktree:
		_, err := g.hold(plan.WorkingDir)
		if err != nil {
			return err
		}
		if err = g.add(plan.WorktreeAncestorPath); err != nil {
			return err
		}
		info, err := queryGitPathInfo(ctx, plan.WorkingDir)
		if err != nil {
			return err
		}
		if plan.RepoGitDir != "" && plan.RepoGitDir != info.CommonDir {
			return errors.New("the source repository changed")
		}
		g.source = &gitutil.WorktreePaths{TopLevel: info.TopLevel, GitDir: info.GitDir, CommonDir: info.CommonDir}
		if err = g.add(info.TopLevel, info.GitDir, info.CommonDir); err != nil {
			return err
		}
	default:
	}
	return g.verify()
}

func (g *directoryGuards) verifySource(ctx context.Context, dir string) error {
	if g != nil && g.source != nil {
		paths, err := gitutil.QueryWorktreePaths(ctx, dir)
		if err != nil {
			return err
		}
		if paths != *g.source {
			return errSelectedWorktreeChanged
		}
	}
	return g.verify()
}

func (h *startupEntry) restoreDirectories(ctx context.Context, intent *creationStartupIntent, dirs agentDirectorySelection) error {
	plan := &intent.Plan
	if h.destinationGuards == nil {
		h.destinationGuards = &directoryGuards{}
	}
	plan.destinationGuards = h.destinationGuards
	if selection := plan.SelectedWorktree; selection != nil {
		if err := h.destinationGuards.add(selection.Path, selection.GitDir, selection.CommonDir); err != nil {
			return err
		}
	}
	if result := intent.Result; result != nil && result.CreatedGitIdentity != nil {
		if err := h.destinationGuards.add(result.WorkingDir, result.CreatedGitIdentity.GitDir, result.CreatedGitIdentity.CommonDir); err != nil {
			return err
		}
	}
	if h.launchDirectories != nil {
		plan.sourceGuards = h.launchDirectories
		return errors.Join(h.launchDirectories.verify(), h.destinationGuards.verify())
	}
	g := &directoryGuards{}
	h.launchDirectories = g
	plan.sourceGuards = g
	for _, extra := range dirs.Additional {
		if err := g.add(extra.Path); err != nil {
			return err
		}
	}
	if dirs.Primary != nil {
		if err := g.addInput(plan.WorkingDir, dirs.Primary.Path); err != nil {
			return err
		}
	}
	if intent.Result == nil {
		return g.guardSource(ctx, *plan)
	}
	return g.verify()
}
