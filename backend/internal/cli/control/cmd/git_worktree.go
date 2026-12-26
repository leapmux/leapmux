package cmd

import (
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

func newWorktreeCommand() *cobra.Command {
	workingDirFlags := func(fs *pflag.FlagSet) {
		addWorkingDirFlag(fs, "a directory inside the git working tree")
		addWorkerFlag(fs)
	}
	group := cli.Group("worktree", "Compare, verify and manage Git worktrees on a Worker",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List the worktrees of a repository",
			Examples: []cli.Example{
				{Command: "leapmux worktree list"},
			},
			Flags: workingDirFlags,
			Run:   runGitWorktrees,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "get [selector]",
			Short: "Show a worktree by path, attached branch, or calling tab (default: self)",
			Long: `Use a bare path, path:<path>, branch:<branch>, or self (the default). The
Worker matches the attached branch in the repository selected by --dir. A local
tab can supply the repository directory for a branch on the same Worker. An
explicit path can select its own repository. Use self to find the calling local
tab's checkout.`,
			Examples: []cli.Example{
				{Command: "leapmux worktree get"},
				{Command: "leapmux worktree get branch:feature/login"},
				{Command: "leapmux worktree get /path/to/worktree"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addWorkingDirFlag(fs, "repository directory on the selected Worker")
				addWorkerFlag(fs)
			},
			Run: runGitWorktreeGet,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create <branch>",
			Aliases: []string{"new"},
			Short:   "Create a new linked git worktree on a new branch",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux worktree create feat/cli-v2"},
				{Command: "leapmux worktree create feat/cli-v2 --base main --path ~/wt/cli-v2"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addWorkingDirFlag(fs, "repository directory on the Worker")
				fs.String("base", "", "branch or commit that the new branch starts from (default: the current branch)")
				fs.String("path", "", "path of the new worktree on the Worker (default: <parent>/<repository>-worktrees/<branch>, beside the main checkout)")
				addWorkerFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"base": completeGitBranchFlag,
			},
			Run: runGitWorktreeCreate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "remove <path>",
			Aliases: []string{"rm", "delete"},
			Short:   "Remove a linked git worktree and its branch",
			Long: `Remove a linked worktree, and delete the local branch that it had checked out.
--keep-branch keeps the branch.

The command refuses to lose work, and then changes nothing:
  - Commits that no other local branch, no tag, and no remote-tracking ref
    holds. A squash merge makes a new commit, so it does not save the commits
    of the branch. The rule also holds for a worktree with a detached HEAD.
    --keep-branch does not help there, because no branch holds the commits.
  - Uncommitted changes, an initialized submodule, a nested Git checkout, or a
    Git filter that the Worker could not inspect.

--force removes the worktree and its branch also in these cases, and this work
is lost. A locked worktree needs "git worktree unlock" first, also with --force.

The result gives the commit ID that the branch or the detached HEAD had, and the
command that restores it. Git removes the commits some time after the deletion.`,
			Mutates:     true,
			Destructive: true,
			Examples: []cli.Example{
				{Command: "leapmux worktree remove ~/wt/cli-v2"},
				{Command: "leapmux worktree remove ~/wt/cli-v2 --force"},
				{Command: "leapmux worktree remove ~/wt/cli-v2 --keep-branch"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("force", false, "remove the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds")
				fs.Bool("keep-branch", false, "keep the local branch that the worktree had checked out")
				addWorkingDirFlag(fs, "repository directory when resolving a branch:<branch> selector")
				addWorkerFlag(fs)
			},
			Run: runGitWorktreeRemove,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "inspect [path]",
			Short:            "Check whether a worktree is locked, dirty, or has unpushed commits before removal",
			Long:             "Check whether a worktree is locked, dirty, or has unpushed commits before removal.\n\n" + lostCommitsHelp,
			QuietUnsupported: true,
			Examples: []cli.Example{
				{Command: "leapmux worktree inspect"},
				{Command: "leapmux worktree inspect ~/wt/cli-v2"},
			},
			Flags: func(fs *pflag.FlagSet) {
				workingDirFlags(fs)
				fs.Bool("verbose", false, "show processes, TCP listeners and GitHub pull request checks")
			},
			Run: runGitWorktreeInspect,
		}))
	group.AddCommand(newWorktreeCommands()...)
	return withSshPolicy(cli.SetAliases(group, "wt"), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

// gitWorktreeList is the result of `worktree list`.
type gitWorktreeList struct {
	Worktrees []GitWorktreeRow `json:"worktrees"`
}

func (l gitWorktreeList) QuietLines() []string {
	out := make([]string, 0, len(l.Worktrees))
	for _, w := range l.Worktrees {
		out = append(out, w.Path)
	}
	return out
}

// GitWorktreeRow is the display row shared by worktree listing and lookup.
type GitWorktreeRow struct {
	Path       string `json:"path" table:"PATH"`
	Branch     string `json:"branch" table:"BRANCH"`
	Main       bool   `json:"main" table:"MAIN"`
	Locked     bool   `json:"locked" table:"LOCKED"`
	LockReason string `json:"lock_reason,omitempty"`
}

func gitWorktreeOf(worktree *leapmuxv1.GitWorktreeEntry) GitWorktreeRow {
	return GitWorktreeRow{Path: worktree.GetPath(), Branch: worktree.GetBranch(), Main: worktree.GetIsMain(), Locked: worktree.GetLocked(), LockReason: worktree.GetLockReason()}
}

func runGitWorktrees(inv *cli.Invocation) (any, error) {
	var resp leapmuxv1.ListGitWorktreesResponse
	if err := callOnWorkerWithDir(inv, leapmuxv1connect.WorkerGitServiceListGitWorktreesProcedure, func(dir string) proto.Message {
		return &leapmuxv1.ListGitWorktreesRequest{Path: dir}
	}, &resp); err != nil {
		return nil, err
	}
	out := gitWorktreeList{Worktrees: make([]GitWorktreeRow, 0, len(resp.GetWorktrees()))}
	for _, w := range resp.GetWorktrees() {
		out.Worktrees = append(out.Worktrees, gitWorktreeOf(w))
	}
	return out, nil
}

// Only branch selectors carry Git ref names. Keep the CLI's path and
// self handling independent of the rules for ref padding.
func trimWorktreeSelector(raw string) string {
	if selector := gitutil.TrimRefPadding(raw); strings.HasPrefix(selector, "branch:") {
		return selector
	}
	return strings.TrimSpace(raw)
}

func parseWorktreeSelector(raw string) (*leapmuxv1.GitWorktreeSelector, error) {
	if branch, ok := strings.CutPrefix(raw, "branch:"); ok {
		branch = gitutil.TrimRefPadding(branch)
		if branch == "" {
			return nil, cli.Usagef("the worktree branch is empty")
		}
		return &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Branch{Branch: branch}}, nil
	}
	path, _ := strings.CutPrefix(raw, "path:")
	if strings.TrimSpace(path) == "" {
		return nil, cli.Usagef("the worktree path is empty")
	}
	return &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: path}}, nil
}

func ambiguousWorktreeError(raw string, paths []string) error {
	sorted := slices.Clone(paths)
	slices.Sort(sorted)
	err := cli.Newf(cli.CodeAmbiguousTarget, "worktree selector %q matches %d checkouts", raw, len(sorted)).
		WithHint("give one of the path selectors")
	for _, path := range sorted {
		err.Candidates = append(err.Candidates, cli.Candidate{ID: "path:" + path, Kind: "worktree"})
	}
	return err
}

func (s *session) worktreeRepoDir(workerID string, selector *leapmuxv1.GitWorktreeSelector) (string, error) {
	if s.inv.Changed("dir") {
		dir := stringFlag(s.inv, "dir")
		if strings.TrimSpace(dir) == "" {
			return "", cli.Usagef("--dir is empty")
		}
		return dir, nil
	}
	if selector.GetBranch() == "" {
		return "", nil
	}
	if dir := s.defaultWorkerDir(workerID); dir != "" {
		return dir, nil
	}
	return "", cli.Usagef("branch selection requires --dir on the selected Worker")
}

type gitWorktreeLookup struct {
	GitWorktreeRow
	WorkerID string `json:"worker_id" table:"WORKER"`
	RepoRoot string `json:"repo_root" table:"REPOSITORY"`
}

func (l gitWorktreeLookup) QuietLines() []string { return []string{l.Path} }

func runGitWorktreeGet(inv *cli.Invocation) (any, error) {
	var request leapmuxv1.GetGitWorktreeRequest
	raw := "self"
	if inv.HasArg("selector") {
		raw = trimWorktreeSelector(inv.Arg("selector"))
		if raw == "" {
			return nil, cli.Usagef("the worktree selector is empty")
		}
	}
	if raw == "self" {
		if inv.Changed("dir") {
			return nil, cli.Usagef("self takes its directory from the calling tab")
		}
		request.Target = &leapmuxv1.GetGitWorktreeRequest_Self{Self: true}
	} else {
		selector, err := parseWorktreeSelector(raw)
		if err != nil {
			return nil, err
		}
		request.Target = &leapmuxv1.GetGitWorktreeRequest_Selector{Selector: selector}
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	if request.GetSelf() {
		_, isIPC := s.c.(*control.WorkerIPCClient)
		if !isIPC || workerID != strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)) {
			return nil, cli.Usagef("self requires a calling tab on the selected Worker")
		}
	} else {
		request.RepoDir, err = s.worktreeRepoDir(workerID, request.GetSelector())
		if err != nil {
			return nil, err
		}
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	var response leapmuxv1.GetGitWorktreeResponse
	if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, &request, &response); err != nil {
		return nil, err
	}
	if paths := response.GetAmbiguousPaths(); len(paths) > 0 {
		return nil, ambiguousWorktreeError(raw, paths)
	}
	if response.GetWorktree() == nil {
		return nil, cli.Newf(cli.CodeInternal, "the Worker returned no worktree result")
	}
	return gitWorktreeLookup{GitWorktreeRow: gitWorktreeOf(response.GetWorktree()), WorkerID: workerID, RepoRoot: response.GetRepoRoot()}, nil
}

type worktreeCreateResult struct {
	Path     string `json:"path"`
	Branch   string `json:"branch"`
	RepoRoot string `json:"repo_root,omitempty"`
}

func (r worktreeCreateResult) QuietLines() []string {
	if r.Path == "" {
		return nil
	}
	return []string{r.Path}
}

func runGitWorktreeCreate(inv *cli.Invocation) (any, error) {
	if err := checkGitDirInput(inv); err != nil {
		return nil, err
	}
	branch := gitutil.TrimRefPadding(inv.Arg("branch"))
	if branch == "" {
		return nil, cli.Usagef("branch is empty")
	}
	var resp leapmuxv1.CreateGitWorktreeResponse
	if err := callOnWorkerWithDir(inv, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, func(dir string) proto.Message {
		return &leapmuxv1.CreateGitWorktreeRequest{
			Path:         dir,
			Branch:       branch,
			BaseBranch:   stringFlag(inv, "base"),
			WorktreePath: stringFlag(inv, "path"),
		}
	}, &resp); err != nil {
		return nil, err
	}
	return worktreeCreateResult{
		Path:     resp.GetWorktreePath(),
		Branch:   resp.GetBranch(),
		RepoRoot: resp.GetRepoRoot(),
	}, nil
}

type worktreeRemoveResult struct {
	Path    string `json:"path"`
	Removed bool   `json:"removed"`
	// Branch is the local branch that the worktree had checked out, when the
	// Worker tried to delete it.
	Branch string `json:"branch,omitempty"`
	// BranchRemoval is "deleted" or "kept".
	BranchRemoval    string `json:"branch_removal,omitempty"`
	BranchKeptReason string `json:"branch_kept_reason,omitempty"`
	deletedCommit
}

func (r worktreeRemoveResult) QuietLines() []string {
	if r.Path == "" {
		return nil
	}
	return []string{r.Path}
}

func runGitWorktreeRemove(inv *cli.Invocation) (any, error) {
	raw := trimWorktreeSelector(inv.Arg("path"))
	if raw == "" {
		return nil, cli.Usagef("path is empty")
	}
	selector, err := parseWorktreeSelector(raw)
	if err != nil {
		return nil, err
	}
	s, workerID, err := openWorkerSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	repoDir, err := s.worktreeRepoDir(workerID, selector)
	if err != nil {
		return nil, err
	}
	var path string
	var response leapmuxv1.RemoveGitWorktreeResponse
	if err := withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var rerr error
		path, rerr = resolveWorktreeSelectorPath(s, w, selector, repoDir, raw)
		if rerr != nil {
			return rerr
		}
		return w.Call(s.ctx, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, &leapmuxv1.RemoveGitWorktreeRequest{
			Path:       path,
			Force:      boolFlag(inv, "force"),
			KeepBranch: boolFlag(inv, "keep-branch"),
		}, &response)
	}); err != nil {
		// The message of the Worker states the flags that allow the removal.
		return nil, forceRequiredRefusal(err)
	}
	result := worktreeRemoveResult{Path: path, Removed: true, deletedCommit: deletedCommitOf("", response.GetDetachedHeadCommit())}
	if cleanup := response.GetBranchCleanup(); cleanup != nil {
		result.deletedCommit = deletedCommitOf(cleanup.GetBranchName(), cleanup.GetDeletedCommit())
		result.Branch = cleanup.GetBranchName()
		result.BranchRemoval = "deleted"
		if reason := cleanup.GetKeptReason(); reason != "" {
			result.BranchRemoval, result.BranchKeptReason = "kept", reason
		}
	}
	// A kept branch is a partial failure: the worktree is gone, and the branch
	// that the command was asked to delete is not.
	if result.BranchKeptReason != "" {
		if err := inv.Printer.Result(result); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitFailure}
	}
	return result, nil
}

// resolveWorktreeSelectorPath resolves a parsed bare path, "path:<path>", or
// "branch:<branch>" selector into a concrete worktree path over the open
// workerCall w.
func resolveWorktreeSelectorPath(s *session, w workerCall, selector *leapmuxv1.GitWorktreeSelector, repoDir, raw string) (string, error) {
	if p := selector.GetPath(); p != "" {
		return p, nil
	}
	var resp leapmuxv1.GetGitWorktreeResponse
	if err := w.Call(s.ctx, leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, &leapmuxv1.GetGitWorktreeRequest{
		RepoDir: repoDir,
		Target:  &leapmuxv1.GetGitWorktreeRequest_Selector{Selector: selector},
	}, &resp); err != nil {
		return "", err
	}
	if wt := resp.GetWorktree().GetPath(); wt != "" {
		return wt, nil
	}
	if paths := resp.GetAmbiguousPaths(); len(paths) > 0 {
		return "", ambiguousWorktreeError(raw, paths)
	}
	return "", cli.Newf(cli.CodeNotFound, "no worktree matches %q", raw)
}

type worktreeInspectResult struct {
	Activity              *leapmuxv1.InspectWorktreeActivityResponse `json:"activity,omitempty"`
	Path                  string                                     `json:"path"`
	IsWorktree            bool                                       `json:"is_worktree"`
	WorktreePath          string                                     `json:"worktree_path,omitempty"`
	WorktreeID            string                                     `json:"worktree_id,omitempty"`
	BranchName            string                                     `json:"branch_name,omitempty"`
	DetachedHeadCommit    string                                     `json:"detached_head_commit,omitempty"`
	RemovalBlockedReason  string                                     `json:"removal_blocked_reason,omitempty"`
	RemovalForceReasons   []string                                   `json:"removal_force_reasons,omitempty"`
	HasUncommittedChanges bool                                       `json:"has_uncommitted_changes"`
	DiffAdded             int32                                      `json:"diff_added,omitempty"`
	DiffDeleted           int32                                      `json:"diff_deleted,omitempty"`
	DiffUntracked         int32                                      `json:"diff_untracked,omitempty"`
	gitInspectionFacts
	ErrorHint string `json:"error_hint,omitempty"`
}

func runGitWorktreeInspect(inv *cli.Invocation) (any, error) {
	var raw string
	var selector *leapmuxv1.GitWorktreeSelector
	hasPathArg := inv.HasArg("path")
	if hasPathArg {
		raw = trimWorktreeSelector(inv.Arg("path"))
		if raw == "" {
			return nil, cli.Usagef("<path> is empty")
		}
		if strings.HasPrefix(raw, "path:") || strings.HasPrefix(raw, "branch:") {
			var err error
			selector, err = parseWorktreeSelector(raw)
			if err != nil {
				return nil, err
			}
		}
	} else {
		if err := checkGitDirInput(inv); err != nil {
			return nil, err
		}
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	if !hasPathArg {
		raw, err = s.resolveGitDir(workerID)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(raw, "path:") || strings.HasPrefix(raw, "branch:") {
			selector, err = parseWorktreeSelector(raw)
			if err != nil {
				return nil, err
			}
		}
	}
	var repoDir string
	if selector != nil {
		repoDir, err = s.worktreeRepoDir(workerID, selector)
		if err != nil {
			return nil, err
		}
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	path := raw
	var rmResp leapmuxv1.InspectWorktreeRemovalResponse
	var brResp leapmuxv1.InspectBranchDeletionResponse
	var activity *leapmuxv1.InspectWorktreeActivityResponse
	if err := withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		if selector != nil {
			var rerr error
			path, rerr = resolveWorktreeSelectorPath(s, w, selector, repoDir, raw)
			if rerr != nil {
				return rerr
			}
		}
		g, gctx := errgroup.WithContext(s.ctx)
		g.Go(func() error {
			return w.Call(gctx, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{Path: path}, &rmResp)
		})
		g.Go(func() error {
			return w.Call(gctx, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, &leapmuxv1.InspectBranchDeletionRequest{Path: path}, &brResp)
		})
		if err := g.Wait(); err != nil {
			return err
		}
		if boolFlag(inv, "verbose") {
			activity = &leapmuxv1.InspectWorktreeActivityResponse{}
			req := &leapmuxv1.InspectWorktreeActivityRequest{Path: path}
			if err := w.Call(s.ctx, leapmuxv1connect.WorkerDevelopmentServiceInspectWorktreeActivityProcedure, req, activity); err != nil {
				activity.Warnings = []string{err.Error()}
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	blocked := rmResp.GetBlockedReason()
	if blocked == "" {
		blocked = brResp.GetWorktreeRemovalVerdict().GetBlockedReason()
	}
	var forceReasons []string
	if blocked == "" {
		forceReasons = brResp.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons()
	}
	gs := brResp.GetGitState()
	return worktreeInspectResult{Activity: activity,
		Path:                  path,
		IsWorktree:            brResp.GetIsWorktree(),
		WorktreePath:          brResp.GetWorktreePath(),
		WorktreeID:            brResp.GetWorktreeId(),
		BranchName:            brResp.GetBranchName(),
		DetachedHeadCommit:    brResp.GetDetachedHeadCommit(),
		RemovalBlockedReason:  blocked,
		RemovalForceReasons:   forceReasons,
		HasUncommittedChanges: gs.GetHasUncommittedChanges(),
		DiffAdded:             gs.GetDiffAdded(),
		DiffDeleted:           gs.GetDiffDeleted(),
		DiffUntracked:         gs.GetDiffUntracked(),
		gitInspectionFacts:    inspectionFacts(&brResp),
		ErrorHint:             brResp.GetErrorHint(),
	}, nil
}
