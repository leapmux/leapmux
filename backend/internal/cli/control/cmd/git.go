package cmd

import (
	"io"
	"os"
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
	"github.com/leapmux/leapmux/locallisten"
)

func requireGitRefArg(inv *cli.Invocation, name string) (string, error) {
	ref := gitutil.TrimRefPadding(inv.Arg(name))
	if ref == "" {
		return "", cli.Usagef("<%s> is empty", name)
	}
	return ref, nil
}

// The `git` group reads and changes the git state of a directory on a
// Worker. Commands default --dir to the tab's working directory on the same
// worker, or to the local current working directory when targeting a local Hub
// or tab without $LEAPMUX_CONTROL_WORKING_DIR.
func newGitCommand() *cobra.Command {
	workingDirFlags := func(fs *pflag.FlagSet) {
		addWorkingDirFlag(fs, "a directory inside the git working tree")
		addWorkerFlag(fs)
	}
	return withSshPolicy(cli.Group("git", "Read and change the git state of a directory on a Worker",
		cli.NewLeaf(cli.Leaf{
			Use:              "status",
			Short:            "Show the branch and the changed files of a working tree",
			QuietUnsupported: true,
			Examples: []cli.Example{
				{Command: "leapmux git status"},
				{Command: "leapmux git status --dir '~/src/app' --worker name:build-box"},
			},
			Flags: workingDirFlags,
			Run:   runGitStatus,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "read <path>",
			Aliases:          []string{"cat"},
			Short:            "Print a file as the last commit, the index, or the merge base holds it",
			QuietUnsupported: true,
			Long: `Print a file as the last commit, the index, or the merge base holds it. The path
is the file's absolute path on the Worker; the Worker finds its repository.

The merge base is the last commit that the branch and its base branch share. It
holds the file as it was before the changes of the branch.`,
			Examples: []cli.Example{
				{Command: "leapmux git read ~/src/app/main.go"},
				{Command: "leapmux git read ~/src/app/main.go --ref staged"},
				{Command: "leapmux git read ~/src/app/main.go --ref merge_base --base release/1.4"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("ref", "head", "the version to read")
				cli.SetEnum(fs, "ref", "head", "staged", "merge_base")
				addReviewBaseFlag(fs)
				fs.Int64("limit", 0, readLimitUsage)
				addWorkerFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"base": completeGitBranchFlag,
			},
			Run: runGitRead,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "checkout <branch>",
			Short:            "Check out a branch",
			Mutates:          true,
			QuietUnsupported: true,
			Examples: []cli.Example{
				{Command: "leapmux git checkout main"},
				{Comment: "Check out a remote branch.", Command: "leapmux git checkout origin/feature"},
			},
			Flags: workingDirFlags,
			Complete: func(cmd *cobra.Command, _ cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
				return completeGitBranches(cmd, word, gitCheckoutCandidates(""))
			},
			Run: func(inv *cli.Invocation) (any, error) {
				branch, err := requireGitRefArg(inv, "branch")
				if err != nil {
					return nil, err
				}
				return runGitWrite(inv, leapmuxv1connect.WorkerGitServiceCheckoutBranchProcedure, func(dir string) proto.Message {
					return &leapmuxv1.CheckoutBranchRequest{Path: dir, Branch: branch}
				}, &leapmuxv1.CheckoutBranchResponse{})
			},
		}),
		cli.Group("branch", "List, create, inspect and delete branches",
			cli.NewLeaf(cli.Leaf{
				Use:     "list",
				Aliases: []string{"ls"},
				Short:   "List the branches of a repository",
				Examples: []cli.Example{
					{Command: "leapmux git branch list"},
				},
				Flags: workingDirFlags,
				Run:   runGitBranches,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:              "create <name>",
				Aliases:          []string{"new"},
				Short:            "Create a branch and check it out",
				Mutates:          true,
				QuietUnsupported: true,
				Examples: []cli.Example{
					{Command: "leapmux git branch create fix-login --base main"},
				},
				Flags: func(fs *pflag.FlagSet) {
					workingDirFlags(fs)
					fs.String("base", "", "the branch to start from (default: the current branch)")
				},
				FlagComplete: map[string]cobra.CompletionFunc{
					"base": completeGitBranchFlag,
				},
				Run: func(inv *cli.Invocation) (any, error) {
					name, err := requireGitRefArg(inv, "name")
					if err != nil {
						return nil, err
					}
					base := gitutil.TrimRefPadding(stringFlag(inv, "base"))
					if inv.Changed("base") && base == "" {
						return nil, cli.Usagef("--base is empty")
					}
					return runGitWrite(inv, leapmuxv1connect.WorkerGitServiceCreateBranchProcedure, func(dir string) proto.Message {
						return &leapmuxv1.CreateBranchRequest{Path: dir, NewBranch: name, BaseBranch: base}
					}, &leapmuxv1.CreateBranchResponse{})
				},
			}),
			cli.NewLeaf(cli.Leaf{
				Use:     "delete <name>",
				Aliases: []string{"rm"},
				Short:   "Delete a local branch",
				Long: `Delete a local branch.

The command refuses to delete a branch with commits that no other local branch,
no tag, and no remote-tracking ref holds. It also refuses when the Worker cannot
count these commits. A squash merge makes a new commit, so it does not save the
commits of the branch. --force deletes such a branch, and its commits are lost.

The result gives the commit ID that the branch had, and the command that
restores the branch. Git removes the commits some time after the deletion.

When you delete the current branch, the Worker first checks out the branch that
--switch-to gives, or else main or master.`,
				Mutates:          true,
				Destructive:      true,
				QuietUnsupported: true,
				Examples: []cli.Example{
					{Command: "leapmux git branch delete fix-login"},
					{Comment: "Delete the current branch and switch to develop.", Command: "leapmux git branch delete fix-login --switch-to develop"},
					{Comment: "Delete a branch after a squash merge.", Command: "leapmux git branch delete fix-login --force"},
				},
				Flags: func(fs *pflag.FlagSet) {
					workingDirFlags(fs)
					fs.String("switch-to", "", "the branch to check out before deleting the current branch (default: keep HEAD if deleting another branch, else main/master)")
					fs.Bool("force", false, "delete the branch also when this loses commits that no other ref holds")
				},
				FlagComplete: map[string]cobra.CompletionFunc{
					"switch-to": func(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
						var deleting string
						if len(args) > 0 {
							deleting = gitutil.TrimRefPadding(args[0])
						}
						return completeGitBranches(cmd, word, gitCheckoutCandidates(deleting))
					},
				},
				Run: runGitBranchDelete,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:              "inspect",
				Short:            "Check whether the current branch or worktree has uncommitted or unpushed work before deletion",
				Long:             "Check whether the current branch or worktree has uncommitted or unpushed work before deletion.\n\n" + lostCommitsHelp,
				QuietUnsupported: true,
				Examples: []cli.Example{
					{Command: "leapmux git branch inspect"},
				},
				Flags: workingDirFlags,
				Run:   runGitBranchInspect,
			}),
		),
		cli.NewLeaf(cli.Leaf{
			Use:   "push",
			Short: "Push the current branch, with a work-in-progress commit when the tree has changes",
			Long: `Push the current branch. When the working tree has changes, the Worker first
commits all of them, new files included, with the message "WIP". To choose the
message yourself, run "leapmux git commit" first.`,
			Mutates:          true,
			QuietUnsupported: true,
			Examples: []cli.Example{
				{Command: "leapmux git push"},
			},
			Flags: workingDirFlags,
			Run: func(inv *cli.Invocation) (any, error) {
				return runGitWrite(inv, leapmuxv1connect.WorkerGitServicePushBranchProcedure, func(dir string) proto.Message {
					return &leapmuxv1.PushBranchRequest{WorkingDir: dir}
				}, &leapmuxv1.PushBranchResponse{})
			},
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "diff [path]...",
			Short:            "Show the unstaged changes, the staged changes, or every change since a base branch",
			QuietUnsupported: true,
			Long: `Show the unstaged changes of a working tree. --staged shows the staged changes.

--base shows every change of the branch, committed or not. It compares with the
merge base, which is the last commit that the branch and the base share. So a
commit that only the base has does not appear as a change that the branch
undoes. --exact-base compares with the base itself.`,
			Examples: []cli.Example{
				{Command: "leapmux git diff"},
				{Command: "leapmux git diff --staged"},
				{Command: "leapmux git diff --base main backend/cmd/leapmux"},
			},
			Flags: func(fs *pflag.FlagSet) {
				workingDirFlags(fs)
				fs.Bool("staged", false, "show staged changes (--cached)")
				fs.String("base", "", "compare with the merge base of the branch and this ref (such as main or HEAD~1)")
				fs.Bool("exact-base", false, "compare with --base itself, not with the merge base")
				fs.Int64("limit", 0, readLimitUsage)
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"base": completeGitBranchFlag,
			},
			Run: runGitDiff,
		}),
		newGitReviewCommand(workingDirFlags),
		cli.NewLeaf(cli.Leaf{
			Use:   "log",
			Short: "Show recent commits of a repository",
			Examples: []cli.Example{
				{Command: "leapmux git log"},
				{Command: "leapmux git log -n 10 --ref main"},
			},
			Flags: func(fs *pflag.FlagSet) {
				workingDirFlags(fs)
				fs.IntP("limit", "n", 20, "maximum number of commits to show (max 200)")
				fs.String("ref", "", "starting ref (default: HEAD)")
			},
			Run: runGitLog,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "commit",
			Short:   "Create a git commit in a working tree",
			Mutates: true,
			Examples: []cli.Example{
				{Command: `leapmux git commit -m "Fix timeout handling"`},
				{Command: `leapmux git commit -a -m "Checkpoint changes"`},
			},
			Flags: func(fs *pflag.FlagSet) {
				workingDirFlags(fs)
				fs.StringP("message", "m", "", "commit message")
				cli.MarkRequired(fs, "message")
				fs.BoolP("all", "a", false, "stage all modified and untracked files (git add -A) before committing")
			},
			Run: runGitCommit,
		}),
	), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

// workingDirEnv returns the spawning tab's working directory as
// injected by the worker on tab spawn. It is the default of --dir, so a
// user running from inside a remote tab doesn't have to repeat the path on
// every invocation.
func workingDirEnv() string {
	return os.Getenv(controlenv.WorkingDirVariable)
}

// isTabEnvWorker reports whether workerID refers to the tab environment's own
// worker. When $LEAPMUX_CONTROL_WORKER_ID is set, workerID must match it;
// otherwise an explicit --worker flag targets another worker.
func isTabEnvWorker(workerID string, explicitWorker bool) bool {
	envWorkerID := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	if envWorkerID != "" {
		return workerID == envWorkerID
	}
	return !explicitWorker
}

// tabWorkingDirForWorker returns $LEAPMUX_CONTROL_WORKING_DIR when workerID
// matches the calling tab's worker, or "" when targeting another worker.
func tabWorkingDirForWorker(workerID string, explicitWorker bool) string {
	if !isTabEnvWorker(workerID, explicitWorker) {
		return ""
	}
	return strings.TrimSpace(workingDirEnv())
}

// inTabEnv reports whether the current process carries LeapMux tab environment
// variables injected when a Worker spawns a tab.
func inTabEnv() bool {
	return strings.TrimSpace(os.Getenv(controlenv.SocketVariable)) != "" ||
		strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)) != "" ||
		strings.TrimSpace(os.Getenv(controlenv.TabIDVariable)) != ""
}

// tabWorkingDir returns $LEAPMUX_CONTROL_WORKING_DIR when s targets the
// calling tab's own worker over local tab IPC (or over a local Hub without
// an explicit remote --hub). Targeting a remote Hub never reuses a local
// tab's working directory.
func (s *session) tabWorkingDir(workerID string) string {
	if s.isTargetingSsh() {
		return ""
	}
	sameEnvWorker := s.isTargetingTabEnvWorker(workerID)
	switch c := s.c.(type) {
	case *control.WorkerIPCClient:
		if !sameEnvWorker {
			return ""
		}
		return strings.TrimSpace(workingDirEnv())
	case *control.HubClient:
		if !locallisten.IsLocal(c.HubURL) {
			return ""
		}
		if s.inv != nil && s.inv.Command != nil {
			if hub := explicitHub(s.inv.Command); hub != "" && !locallisten.IsLocal(hub) {
				return ""
			}
		}
		if envWorkerID := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)); envWorkerID != "" {
			if workerID != envWorkerID {
				return ""
			}
			return strings.TrimSpace(workingDirEnv())
		}
		if !s.canUseLocalCwdFallback(sameEnvWorker) {
			return ""
		}
		return strings.TrimSpace(workingDirEnv())
	default:
		return ""
	}
}

// checkGitDirInput validates --dir before opening a session. An explicit blank
// --dir, a whitespace-only $LEAPMUX_CONTROL_WORKING_DIR, an explicit remote
// --hub without --dir, an active SSH target without --dir, or an explicit
// --worker outside a tab without --dir all fail before dialing. Otherwise, an
// omitted --dir resolves after opening the session.
func checkGitDirInput(inv *cli.Invocation) error {
	if inv.Changed("dir") {
		if strings.TrimSpace(stringFlag(inv, "dir")) == "" {
			return cli.Usagef("--dir is empty")
		}
		return nil
	}
	intent, err := extractWorkerTargetIntent(inv)
	if err != nil {
		return err
	}
	if inv.Command != nil {
		if hub := explicitHub(inv.Command); hub != "" && !locallisten.IsLocal(hub) {
			return cli.Usagef("--dir is required (pass --dir <path> or run inside a tab)")
		}
		if intent.isSSH() {
			return cli.Usagef("--dir is required when targeting an SSH host")
		}
	}
	rawEnv := workingDirEnv()
	if rawEnv != "" && strings.TrimSpace(rawEnv) == "" {
		return cli.Usagef("--dir is empty")
	}
	if intent.source == targetSourceExplicitWorkerFlag && intent.value != "" && !inTabEnv() {
		return cli.Usagef("--dir is required when targeting another Worker")
	}
	return nil
}

// defaultWorkerDir returns the implicit working directory for workerID:
// $LEAPMUX_CONTROL_WORKING_DIR when s targets the calling tab's worker,
// else the local current working directory when canUseLocalCwdFallback holds.
func (s *session) defaultWorkerDir(workerID string) string {
	if dir := s.tabWorkingDir(workerID); dir != "" {
		return dir
	}
	if s.canUseLocalCwdFallback(s.isTargetingTabEnvWorker(workerID)) {
		if cwd, err := os.Getwd(); err == nil && cwd != "" {
			return cwd
		}
	}
	return ""
}

// resolveGitDir resolves the directory of a git or quake command on workerID:
//  1. Explicit --dir (rejecting blank values while preserving literal spaces).
//  2. $LEAPMUX_CONTROL_WORKING_DIR when connected over local tab IPC (or a
//     local Hub) and workerID matches the calling tab's worker.
//  3. The local current working directory when targeting the local IPC worker
//     or a local Hub without an explicit or saved remote worker.
//  4. Otherwise fails cleanly with a usage error.
func (s *session) resolveGitDir(workerID string) (string, error) {
	if s.inv.Changed("dir") {
		dir := stringFlag(s.inv, "dir")
		if strings.TrimSpace(dir) == "" {
			return "", cli.Usagef("--dir is empty")
		}
		return dir, nil
	}
	if !s.isTargetingTabEnvWorker(workerID) {
		return "", cli.Usagef("--dir is required when targeting another Worker")
	}
	if rawEnv := workingDirEnv(); rawEnv != "" && strings.TrimSpace(rawEnv) == "" {
		return "", cli.Usagef("--dir is empty")
	}
	if dir := s.defaultWorkerDir(workerID); dir != "" {
		return dir, nil
	}
	return "", cli.Usagef("--dir is required (pass --dir <path> or run inside a tab)")
}

// lostCommitsHelp explains the commit counts of `git branch inspect` and
// `worktree inspect`.
const lostCommitsHelp = `unpushed_commits compares the branch with its remote. lost_commits counts the
commits that the deletion loses, because no other local branch, no tag, and no
remote-tracking ref holds them. This count needs no remote. The deletion needs
--force when lost_commits has a value, or when commit_loss_reason says that the
Worker could not count the commits.`

// gitBranchInspectResult is the result of `git branch inspect`.
type gitBranchInspectResult struct {
	IsWorktree            bool   `json:"is_worktree"`
	WorktreePath          string `json:"worktree_path,omitempty"`
	WorktreeID            string `json:"worktree_id,omitempty"`
	BranchName            string `json:"branch_name,omitempty"`
	DetachedHeadCommit    string `json:"detached_head_commit,omitempty"`
	HasUncommittedChanges bool   `json:"has_uncommitted_changes"`
	DiffAdded             int32  `json:"diff_added,omitempty"`
	DiffDeleted           int32  `json:"diff_deleted,omitempty"`
	DiffUntracked         int32  `json:"diff_untracked,omitempty"`
	gitInspectionFacts
	WorktreeRemovalBlockedReason string      `json:"worktree_removal_blocked_reason,omitempty"`
	WorktreeRemovalForceReasons  []string    `json:"worktree_removal_force_reasons,omitempty"`
	ErrorHint                    string      `json:"error_hint,omitempty"`
	SwitchBranches               []gitBranch `json:"switch_branches,omitempty"`
}

func runGitBranchInspect(inv *cli.Invocation) (any, error) {
	var resp leapmuxv1.InspectBranchDeletionResponse
	if err := callOnWorkerWithDir(inv, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, func(dir string) proto.Message {
		return &leapmuxv1.InspectBranchDeletionRequest{
			Path: dir,
		}
	}, &resp); err != nil {
		return nil, err
	}
	gs := resp.GetGitState()
	branches := make([]gitBranch, 0, len(resp.GetBranches()))
	for _, b := range resp.GetBranches() {
		branches = append(branches, gitBranch{Name: b.GetName(), Remote: b.GetIsRemote()})
	}
	result := gitBranchInspectResult{
		IsWorktree:                   resp.GetIsWorktree(),
		WorktreePath:                 resp.GetWorktreePath(),
		WorktreeID:                   resp.GetWorktreeId(),
		BranchName:                   resp.GetBranchName(),
		DetachedHeadCommit:           resp.GetDetachedHeadCommit(),
		HasUncommittedChanges:        gs.GetHasUncommittedChanges(),
		DiffAdded:                    gs.GetDiffAdded(),
		DiffDeleted:                  gs.GetDiffDeleted(),
		DiffUntracked:                gs.GetDiffUntracked(),
		gitInspectionFacts:           inspectionFacts(&resp),
		WorktreeRemovalBlockedReason: resp.GetWorktreeRemovalVerdict().GetBlockedReason(),
		WorktreeRemovalForceReasons:  resp.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(),
		ErrorHint:                    resp.GetErrorHint(),
		SwitchBranches:               branches,
	}
	return nil, inv.Printer.Record(result)
}

type gitInspectionFacts struct {
	UpstreamExists      bool   `json:"upstream_exists"`
	RemoteBranchMissing bool   `json:"remote_branch_missing"`
	OriginExists        bool   `json:"origin_exists"`
	CanPush             bool   `json:"can_push"`
	UnpushedCommits     *int32 `json:"unpushed_commits,omitempty"`
	// LostCommits is the number of commits that the deletion loses. It is
	// absent when the deletion loses none, and also when the Worker could not
	// count them. CommitLossReason tells the two cases apart: it is set whenever
	// the commits need the force.
	LostCommits       int32  `json:"lost_commits,omitempty"`
	CommitLossReason  string `json:"commit_loss_reason,omitempty"`
	ComparisonBasis   string `json:"comparison_basis,omitempty"`
	ComparisonFailure string `json:"comparison_failure,omitempty"`
	PushDestination   string `json:"push_destination,omitempty"`
	PushStatus        string `json:"push_status,omitempty"`
}

func inspectionFacts(inspection *leapmuxv1.InspectBranchDeletionResponse) gitInspectionFacts {
	state := inspection.GetGitState()
	fields := gitInspectionFacts{
		UpstreamExists:      state.GetUpstreamExists(),
		RemoteBranchMissing: state.GetRemoteBranchMissing(),
		OriginExists:        state.GetOriginExists(),
		CanPush:             state.GetCanPush(),
		LostCommits:         inspection.GetCommitLoss().GetCommitCount(),
		CommitLossReason:    inspection.GetCommitLoss().GetReason(),
	}
	if comparison := state.GetComparison(); comparison != nil {
		if count, ok := comparison.GetResult().(*leapmuxv1.GitCommitComparison_AheadCount); ok {
			fields.UnpushedCommits = &count.AheadCount
		}
		if basis := comparison.GetBasis(); basis != 0 {
			fields.ComparisonBasis = strings.ToLower(strings.TrimPrefix(basis.String(), "GIT_COMMIT_COMPARISON_BASIS_"))
		}
		if failure := comparison.GetUnavailable(); failure != 0 {
			fields.ComparisonFailure = strings.ToLower(strings.TrimPrefix(failure.String(), "GIT_COMMIT_COMPARISON_FAILURE_"))
		}
	}
	if publication := state.GetPublication(); publication != nil {
		fields.PushDestination = publication.GetDestinationRef()
		if status := publication.GetState(); status != 0 {
			fields.PushStatus = strings.ToLower(strings.TrimPrefix(status.String(), "GIT_PUBLICATION_STATE_"))
		}
	}
	return fields
}

// gitStatusResult is the result of `git status`.
type gitStatusResult struct {
	IsRepo           bool            `json:"is_repo"`
	RepoRoot         string          `json:"repo_root,omitempty"`
	Toplevel         string          `json:"toplevel,omitempty"`
	MainWorktreeRoot string          `json:"main_worktree_root,omitempty"`
	IsWorktree       bool            `json:"is_worktree,omitempty"`
	Branch           string          `json:"branch,omitempty"`
	AttachedBranch   string          `json:"attached_branch,omitempty"`
	OriginURL        string          `json:"origin_url,omitempty"`
	Ahead            int32           `json:"ahead,omitempty"`
	Behind           int32           `json:"behind,omitempty"`
	Conflicted       bool            `json:"conflicted,omitempty"`
	Stashed          bool            `json:"stashed,omitempty"`
	ErrorHint        string          `json:"error_hint,omitempty"`
	Files            []gitFileStatus `json:"files"`
}

// gitFileStatus is one changed file.
type gitFileStatus struct {
	Path               string `json:"path" table:"PATH"`
	Staged             string `json:"staged,omitempty" table:"STAGED"`
	Unstaged           string `json:"unstaged,omitempty" table:"UNSTAGED"`
	LinesAdded         int32  `json:"lines_added,omitempty" table:"ADDED"`
	LinesDeleted       int32  `json:"lines_deleted,omitempty" table:"DELETED"`
	StagedLinesAdded   int32  `json:"staged_lines_added,omitempty"`
	StagedLinesDeleted int32  `json:"staged_lines_deleted,omitempty"`
	OldPath            string `json:"old_path,omitempty"`
}

func runGitStatus(inv *cli.Invocation) (any, error) {
	s, workerID, dir, err := openWorkerSessionWithDir(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	// `git status` issues two inner RPCs (GetGitInfo and GetGitFileStatus)
	// against the same worker. Share one Noise_NK channel and run both calls
	// concurrently so the handshake and round-trip latency are paid once.
	var info leapmuxv1.GetGitInfoResponse
	var files leapmuxv1.GetGitFileStatusResponse
	if err := withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		g, gctx := errgroup.WithContext(s.ctx)
		g.Go(func() error {
			return w.Call(gctx, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: dir}, &info)
		})
		g.Go(func() error {
			return w.Call(gctx, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{Path: dir}, &files)
		})
		return g.Wait()
	}); err != nil {
		return nil, err
	}
	errHint := info.GetErrorHint()
	if errHint == "" {
		errHint = files.GetErrorHint()
	}
	repoStatus := files.GetStatus()
	out := gitStatusResult{
		IsRepo:           info.GetIsGitRepo(),
		RepoRoot:         info.GetRepoRoot(),
		Toplevel:         repoStatus.GetToplevel(),
		MainWorktreeRoot: info.GetMainWorktreeRoot(),
		IsWorktree:       info.GetIsWorktree(),
		Branch:           info.GetCurrentBranch(),
		AttachedBranch:   info.GetAttachedBranch(),
		OriginURL:        info.GetOriginUrl(),
		Ahead:            repoStatus.GetAhead(),
		Behind:           repoStatus.GetBehind(),
		Conflicted:       repoStatus.GetConflicted(),
		Stashed:          repoStatus.GetStashed(),
		ErrorHint:        errHint,
		Files:            make([]gitFileStatus, 0, len(files.GetFiles())),
	}
	for _, f := range files.GetFiles() {
		out.Files = append(out.Files, gitFileStatus{
			Path:               f.GetPath(),
			Staged:             enumToken(f.GetStagedStatus()),
			Unstaged:           enumToken(f.GetUnstagedStatus()),
			LinesAdded:         f.GetLinesAdded(),
			LinesDeleted:       f.GetLinesDeleted(),
			StagedLinesAdded:   f.GetStagedLinesAdded(),
			StagedLinesDeleted: f.GetStagedLinesDeleted(),
			OldPath:            f.GetOldPath(),
		})
	}
	return out, nil
}

// openWorkerSession opens a control session, resolves the target worker, and
// runs the worker preflight check. The caller closes the returned session.
func openWorkerSession(inv *cli.Invocation) (*session, string, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, "", err
	}
	workerID, err := s.workerScope()
	if err != nil {
		s.Close()
		return nil, "", err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		s.Close()
		return nil, "", err
	}
	return s, workerID, nil
}

// callOnWorker resolves the worker of a command that runs on one worker, and makes the
// call.
func callOnWorker(inv *cli.Invocation, method string, req, resp proto.Message) error {
	_, err := callOnWorkerWithID(inv, method, req, resp)
	return err
}

func callOnWorkerWithID(inv *cli.Invocation, method string, req, resp proto.Message) (string, error) {
	s, workerID, err := openWorkerSession(inv)
	if err != nil {
		return "", err
	}
	defer s.Close()
	return workerID, callInnerRPC(s.ctx, s.c, workerID, method, req, resp)
}

// openWorkerSessionWithDir validates --dir before dialing, opens a session and
// resolves the target worker, resolves the directory for that worker, and runs
// the worker preflight check. The caller closes the returned session.
func openWorkerSessionWithDir(inv *cli.Invocation) (*session, string, string, error) {
	if err := checkGitDirInput(inv); err != nil {
		return nil, "", "", err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, "", "", err
	}
	workerID, err := s.workerScope()
	if err != nil {
		s.Close()
		return nil, "", "", err
	}
	dir, err := s.resolveGitDir(workerID)
	if err != nil {
		s.Close()
		return nil, "", "", err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		s.Close()
		return nil, "", "", err
	}
	return s, workerID, dir, nil
}

// callOnWorkerWithDir validates --dir before dialing, resolves the target
// worker and its git directory, and makes the inner RPC built from dir.
func callOnWorkerWithDir(inv *cli.Invocation, method string, build func(dir string) proto.Message, resp proto.Message) error {
	s, workerID, dir, err := openWorkerSessionWithDir(inv)
	if err != nil {
		return err
	}
	defer s.Close()
	return callInnerRPC(s.ctx, s.c, workerID, method, build(dir), resp)
}

// gitBranchList is the result of `git branch list`.
type gitBranchList struct {
	Current  string      `json:"current,omitempty"`
	Attached string      `json:"attached,omitempty"`
	Branches []gitBranch `json:"branches"`
}

func (l gitBranchList) QuietLines() []string {
	out := make([]string, 0, len(l.Branches))
	for _, b := range l.Branches {
		out = append(out, b.Name)
	}
	return out
}

type gitBranch struct {
	Name   string `json:"name" table:"NAME"`
	Remote bool   `json:"remote" table:"REMOTE"`
}

func runGitBranches(inv *cli.Invocation) (any, error) {
	var resp leapmuxv1.ListGitBranchesResponse
	if err := callOnWorkerWithDir(inv, leapmuxv1connect.WorkerGitServiceListGitBranchesProcedure, func(dir string) proto.Message {
		return &leapmuxv1.ListGitBranchesRequest{Path: dir}
	}, &resp); err != nil {
		return nil, err
	}
	out := gitBranchList{Current: resp.GetCurrentBranch(), Attached: resp.GetAttachedBranch(), Branches: make([]gitBranch, 0, len(resp.GetBranches()))}
	for _, b := range resp.GetBranches() {
		out.Branches = append(out.Branches, gitBranch{Name: b.GetName(), Remote: b.GetIsRemote()})
	}
	return out, nil
}

// fileContent is a file's content in a result. Its text form writes the
// content as it is.
type fileContent struct {
	Path      string `json:"path"`
	Ref       string `json:"ref,omitempty"`
	Exists    *bool  `json:"exists,omitempty"`
	TotalSize int64  `json:"total_size"`
	ModTime   string `json:"mod_time,omitempty"`
	Content   string `json:"content"`
}

func (f fileContent) RenderText(w io.Writer) error {
	_, err := io.WriteString(w, f.Content)
	return err
}

// runGitRead reads a file at HEAD, in the index, or at the merge base. The worker resolves the
// file's repository, computes the path relative to its root, resolves
// "<ref>:<rel-path>" with "git rev-parse --verify", and reads that blob
// with "git cat-file --batch".
func runGitRead(inv *cli.Invocation) (any, error) {
	path, err := requireNonEmptyArg(inv, "path")
	if err != nil {
		return nil, err
	}
	limit, err := inv.Command.Flags().GetInt64("limit")
	if err != nil {
		return nil, err
	}
	if limit < 0 {
		return nil, cli.Usagef("--limit must not be negative")
	}
	refName := strings.ToLower(stringFlag(inv, "ref"))
	var ref leapmuxv1.GitFileRef
	switch refName {
	case "head":
		ref = leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD
	case "staged":
		ref = leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED
	case "merge_base":
		ref = leapmuxv1.GitFileRef_GIT_FILE_REF_MERGE_BASE
	default:
		return nil, cli.Usagef(`--ref must be "head", "staged" or "merge_base"; got %q`, refName)
	}
	base, err := reviewBase(inv)
	if err != nil {
		return nil, err
	}
	if base != "" && ref != leapmuxv1.GitFileRef_GIT_FILE_REF_MERGE_BASE {
		return nil, cli.Usagef("--base applies only with --ref merge_base")
	}
	var resp leapmuxv1.ReadGitFileResponse
	if err := callOnWorker(inv, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{Path: path, Ref: ref, Limit: limit, BaseRef: base}, &resp); err != nil {
		return nil, err
	}
	exists := resp.GetExists()
	return fileContent{Path: path, Ref: refName, Exists: &exists, TotalSize: resp.GetTotalSize(), Content: string(resp.GetContent())}, nil
}

// gitWriteResult is the result of a git command that changes the state.
type gitWriteResult struct {
	Dir string `json:"dir"`
	OK  bool   `json:"ok"`
}

// runGitWrite makes one git write on the target worker. It resolves --dir via
// openWorkerSessionWithDir, preserving literal spaces in explicit --dir values.
func runGitWrite(inv *cli.Invocation, method string, build func(dir string) proto.Message, resp proto.Message) (any, error) {
	s, workerID, dir, err := openWorkerSessionWithDir(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if err := callInnerRPC(s.ctx, s.c, workerID, method, build(dir), resp); err != nil {
		return nil, err
	}
	return gitWriteResult{Dir: dir, OK: true}, nil
}

// gitBranchDeleteResult is the result of `git branch delete`.
type gitBranchDeleteResult struct {
	gitWriteResult
	Branch string `json:"branch"`
	deletedCommit
}

// runGitBranchDelete deletes <name>. When --switch-to is omitted, it passes an
// empty switch_to_branch so the worker deletes non-current branches directly or
// chooses a local fallback branch atomically under the repository index lock.
func runGitBranchDelete(inv *cli.Invocation) (any, error) {
	name, err := requireGitRefArg(inv, "name")
	if err != nil {
		return nil, err
	}
	var switchTo string
	if inv.Changed("switch-to") {
		switchTo = gitutil.TrimRefPadding(stringFlag(inv, "switch-to"))
		if switchTo == "" {
			return nil, cli.Usagef("--switch-to is empty")
		}
	}
	request := &leapmuxv1.DeleteBranchRequest{
		BranchToDelete: name,
		SwitchToBranch: switchTo,
		Force:          boolFlag(inv, "force"),
	}
	var response leapmuxv1.DeleteBranchResponse
	if err := callOnWorkerWithDir(inv, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, func(dir string) proto.Message {
		request.Path = dir
		return request
	}, &response); err != nil {
		return nil, forceRequiredRefusal(err, "keep the branch, or check its commits and pass --force to delete it anyway")
	}
	if response.DeletionError != "" {
		if response.CheckedOutBranch != "" {
			return nil, cli.Newf(cli.CodeInternal, "%s. Current branch: %q", response.DeletionError, response.CheckedOutBranch)
		}
		return nil, cli.Newf(cli.CodeInternal, "%s", response.DeletionError)
	}
	return gitBranchDeleteResult{
		Dir: request.GetPath(), OK: true,
		Branch:        name,
		deletedCommit: deletedCommitOf(name, response.GetDeletedCommit()),
	}, nil
}
