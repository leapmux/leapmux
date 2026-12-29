package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
)

// addFolderToRun stores the new worktree or the scratch folder of this creation with the Automation run of its tab, so
// the cleanup of old runs finds the folder. The link between a tab and its folder is gone after the close of the tab.
// It does nothing for a tab without a run, and for a folder that existed before, such as a selected worktree.
//
// The own agent of a run can also create only a branch, in a folder that existed before. The run then gets the repository
// of this branch.
//
// The transaction that stores the tab calls it, before the worktree exists. Only the file of the worktree says later that
// this tab created it (see markWorktree).
func (op *creationOperation) addFolderToRun(ctx context.Context, q *db.Queries, runtime creationRuntime) error {
	folder := stored.Folder{TabID: op.key().tabID}
	startup := runtime.startupIntent()
	if startup != nil && startup.Plan.Mode == gitModeCreateBranch {
		return q.SetBranchRepositoryOfRun(ctx, db.SetBranchRepositoryOfRunParams{Repository: startup.Plan.RepoGitDir, AgentID: folder.TabID})
	}
	switch {
	case op.scratch != nil:
		folder.ScratchID = op.scratch.row.ScratchID
	case startup != nil && startup.Plan.Mode == gitModeCreateWorktree:
		// The plan has the path in the form of worktrees.worktree_path already.
		folder.Worktree, folder.Repository, folder.Branch = startup.Plan.WorktreePath, startup.Plan.RepoGitDir, startup.Plan.BranchName
	default:
		return nil
	}
	run, err := runOfTab(ctx, q, folder.TabID)
	if err != nil || run == nil {
		return err
	}
	return q.SetAutomationRunFolders(ctx, db.SetAutomationRunFoldersParams{ID: run.ID, Folders: stored.WithFolder(run.Folders, folder)})
}

// worktreeTabFile is a file in the Git directory of a new worktree. It has the ID of the tab that created the worktree.
//
// The cleanup of old runs needs it, because a path proves nothing: somebody can remove the worktree with Git, and create
// another one there. Git deletes the file with the worktree, and a backup or a copy to another disk keeps it.
const worktreeTabFile = "leapmux-tab"

// markWorktree writes which tab created a new worktree.
func markWorktree(ctx context.Context, path, tabID string) error {
	info, err := queryGitPathInfo(ctx, path)
	if err == nil && !info.IsWorktree {
		err = errSelectedWorktreeChanged
	}
	if err == nil {
		err = atomicfile.WriteFileDurable(filepath.Join(info.GitDir, worktreeTabFile), []byte(tabID), 0o600)
	}
	if err != nil {
		return fmt.Errorf("mark the new worktree: %w", err)
	}
	return nil
}

// isWorktreeOfTab reports whether info is the worktree that a tab created for this folder, at the path where it created it.
func isWorktreeOfTab(info *gitPathInfo, folder stored.Folder) (bool, error) {
	if !pathutil.SamePath(info.TopLevel, folder.Worktree) {
		return false, nil // The path is a link now, or a part of something else.
	}
	creator, err := creatorOfWorktree(info)
	return creator == folder.TabID, err
}

// creatorOfWorktree returns the tab that created a worktree, or "" when no tab of this Worker did.
func creatorOfWorktree(info *gitPathInfo) (string, error) {
	tabID, err := regularfile.Read(filepath.Join(info.GitDir, worktreeTabFile), tabcreation.MaxTabIDBytes)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(tabID), err
}
