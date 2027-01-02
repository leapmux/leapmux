package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/repopaths"
	"golang.org/x/sync/errgroup"
)

type rollbackWorktree struct {
	createdIdentity   *selectedWorktreeIdentity
	destinationGuards *directoryGuards
	WorktreeID        string
	WorktreePath      string
	RepoRoot          string
	RepoGitDir        string
	BranchName        string
	// Creation evidence and the failing tab are runtime-only. Recovery drops rollback rights.
	initialBranchCommit string
	startup             worktreeRollbackStartup
}

type worktreeRollbackStartup struct {
	key      ownedTabKey
	registry *startupCore
	entry    *startupEntry
}

func (startup worktreeRollbackStartup) preservesArtifact() bool {
	if startup.registry == nil || startup.entry == nil {
		return false
	}
	_, closeRaced := startup.registry.dispositionOf(startup.entry)
	stopped := startup.registry.archiveStopped(startup.entry) || startup.registry.runEnded(startup.entry) || startup.registry.shutdownStopped(startup.entry)
	return closeRaced || stopped && startup.registry.phase0Complete(startup.entry)
}

type rollbackBranch struct {
	sourceGuards *directoryGuards
	// RepoGitDir captures the common directory used to choose gitIndexLocks.
	// Later probes validate that authority and never replace it with another repository.
	RepoRoot         string
	RepoGitDir       string
	WorkingDir       string
	CreatedBranch    string
	OriginalBranch   string
	OriginalCommit   string
	OriginalDetached bool
	// initialBranchCommit comes from the immutable creation intent. Recovered
	// phase-0 results discard rollback rights, so this evidence stays runtime-only.
	initialBranchCommit string
}

type gitModeRollback struct {
	CreatedWorktree *rollbackWorktree
	CreatedBranch   *rollbackBranch
}

// HasPartialMutation reports whether executeGitMode made any rollback-worthy
// change before returning (branch creation or worktree creation). Used by the
// startup goroutines to decide whether to emit a rollback-in-progress label.
func (r gitModeRollback) HasPartialMutation() bool {
	return r.CreatedBranch != nil || r.CreatedWorktree != nil
}

// gitModeKind identifies which git-mode operation a plan describes.
type gitModeKind int

const (
	gitModeUseCurrent gitModeKind = iota
	gitModeCreateWorktree
	gitModeUseWorktree
	gitModeCreateBranch
	gitModeCheckoutBranch
)

// gitModePlan is the validated intent of a git-mode request produced by
// validateGitMode. It is consumed later by executeGitMode on the async
// startup goroutine, which performs the (potentially slow) mutations.
type gitModePlan struct {
	afterUpsert                     func()
	sourceGuards, destinationGuards *directoryGuards
	// Retain the verified source across publication even if the user unpins it.
	PinnedSource *pinnedLocation `json:",omitempty"`
	Mode         gitModeKind

	// WorkingDir is the input directory, with tilde expanded. It is the
	// dir the user picked; for createWorktree it is the parent repo.
	WorkingDir string

	// PlannedWorkingDir is where the tab will run. Creating or selecting a
	// worktree can choose a directory different from WorkingDir.
	PlannedWorkingDir string

	// RepoRoot supplies placement. RepoGitDir supplies stable identity
	// and the administrative context for repository-wide commands.
	RepoRoot   string
	RepoGitDir string

	// BranchName is the expected local attachment after creation or checkout.
	BranchName string

	// BaseBranch is the starting point for branch/worktree creation. May
	// be empty, which means "current branch or HEAD" (createWorktree) or
	// "HEAD" (createBranch).
	BaseBranch string

	// StartPoint is the resolved start ref for `git worktree add`.
	StartPoint string

	// CheckoutTarget is the branch being switched to (checkoutBranch).
	CheckoutTarget string

	// WorktreePath is the path of the new or selected worktree.
	WorktreePath             string
	WorktreeAncestorPath     string
	PlannedRegistrationToken string `json:",omitempty"`

	// SelectedWorktree identifies the checkout chosen by the existing-worktree mode.
	SelectedWorktree *selectedWorktreeIdentity
}

// PhaseLabel returns the user-visible "now doing X" label for this plan's
// mode. Empty string means "no dedicated phase-0 broadcast" (useCurrent —
// no mutation to announce).
func (p gitModePlan) PhaseLabel() string {
	switch p.Mode {
	case gitModeCreateWorktree:
		return fmt.Sprintf("Creating worktree %q…", p.BranchName)
	case gitModeUseWorktree:
		return fmt.Sprintf("Switching to worktree %q…", filepath.Base(p.WorktreePath))
	case gitModeCreateBranch:
		return fmt.Sprintf("Creating branch %q…", p.BranchName)
	case gitModeCheckoutBranch:
		return fmt.Sprintf("Switching to branch %q…", p.CheckoutTarget)
	default:
		return ""
	}
}

// rollbackLabelFromRollback returns the user-visible "now rolling back X"
// label for a partial git-mode mutation, derived from the rollback metadata
// on a gitModeResult. Only createWorktree and createBranch mutate state
// that we roll back on failure; the other modes return an empty label so
// the startup goroutine can skip the pre-failure broadcast.
func rollbackLabelFromRollback(r gitModeRollback) string {
	if r.CreatedWorktree != nil && r.CreatedWorktree.BranchName != "" {
		return fmt.Sprintf("Rolling back worktree %q…", r.CreatedWorktree.BranchName)
	}
	if r.CreatedBranch != nil && r.CreatedBranch.CreatedBranch != "" {
		return fmt.Sprintf("Rolling back branch %q…", r.CreatedBranch.CreatedBranch)
	}
	return ""
}

// refExistence captures whether a ref resolves locally and/or as a remote.
// Both default to false when the underlying LookupRef errored — the gate
// logic in callers treats that as "doesn't exist", matching git's own
// "ref not found" behaviour.
type refExistence struct {
	Local, Remote bool
}

// probeRef fans out a single LookupRef inside the supplied errgroup. The
// result is written into out on success; errors are swallowed so a flaky
// probe doesn't fail the whole validation pass (callers treat absent refs
// as "doesn't exist" anyway). Always returns nil so the group never
// short-circuits on a failed probe.
func probeRef(ctx context.Context, g *errgroup.Group, dir, ref string, out *refExistence) {
	g.Go(func() error {
		local, remote, err := gitutil.LookupRef(ctx, dir, ref)
		if err == nil {
			out.Local, out.Remote = local, remote
		}
		return nil
	})
}

func probeCreationBase(ctx context.Context, g *errgroup.Group, dir, ref string, out *refExistence) {
	prefix, name := splitBranchRef(ref)
	if prefix == "" {
		probeRef(ctx, g, dir, name, out)
		return
	}
	g.Go(func() error {
		refs, err := gitutil.HasRefs(ctx, dir, ref)
		if err != nil {
			return err
		}
		out.Local = prefix == localBranchPrefix && refs[ref]
		out.Remote = prefix == remoteBranchPrefix && refs[ref]
		return nil
	})
}

// probeIsRepo fans out a queryGitPathInfo probe inside the supplied
// errgroup so a "is this dir a repo?" check can race against the
// independent LookupRef probes. The result is written into out; non-
// errNotGitRepo failures (ctx.Canceled, permission, dubious-ownership,
// transient I/O) are logged at Warn so operators can diagnose why a
// user sees "not inside a git repository" for what is in fact a real
// repo the worker simply can't read. Always returns nil so the
// errgroup doesn't short-circuit on a probe failure — callers gate the
// out-var with their own ctx.Err() check after g.Wait().
func probeIsRepo(ctx context.Context, g *errgroup.Group, dir string, out *bool) {
	g.Go(func() error {
		_, err := discoverGitRepository(ctx, dir, gitutil.QueryWorktreePaths)
		*out = err == nil
		if err != nil && !errors.Is(err, errNotGitRepo) && ctx.Err() == nil {
			slog.Warn("probeIsRepo: rev-parse failed against a dir we will report as 'not a git repo'",
				"dir", dir, "error", err)
		}
		return nil
	})
}

func (svc *Service) validateGitMode(ctx context.Context, workingDir string, setup *leapmuxv1.GitSetup) (gitModePlan, error) {
	return svc.validateLaunchGitMode(ctx, workingDir, setup, nil, nil)
}

// validateLaunchGitMode enrolls an explicitly selected worktree and
// returns a gitModePlan describing what executeGitMode will do.
// All returned errors are CodeInvalidArgument-eligible — callers should
// surface them via sendInvalidArgument so bad user input fails fast at the
// RPC boundary before creating a tab. Shared registration metadata may remain.
//
// Every input has one defined result. An absent setup uses the directory as
// it is. A present setup that selects no mode, or a mode whose required value
// is empty, is refused here, before any git command runs. The semantic checks
// (whether a branch exists, whether a path is a worktree) run in the per-mode
// validators.
func (svc *Service) validateLaunchGitMode(ctx context.Context, workingDir string, setup *leapmuxv1.GitSetup, source, destination *directoryGuards) (gitModePlan, error) {
	if setup == nil {
		// useCurrent: no mutation, nothing to validate against beyond the dir
		// existing. If the dir happens to be inside a managed worktree we'll
		// register the association during executeGitMode.
		return gitModePlan{
			Mode:              gitModeUseCurrent,
			WorkingDir:        workingDir,
			PlannedWorkingDir: workingDir,
		}, nil
	}
	switch mode := setup.GetMode().(type) {
	case *leapmuxv1.GitSetup_CreateWorktree:
		branch := mode.CreateWorktree.GetBranch()
		if branch == "" {
			return gitModePlan{}, errors.New("create_worktree.branch is required")
		}
		return svc.validateCreateWorktree(ctx, createWorktreeValidation{
			workingDir: workingDir, sourceGuards: source,
			branch:     branch,
			baseBranch: mode.CreateWorktree.GetBaseBranch(),
		})
	case *leapmuxv1.GitSetup_UseWorktree:
		return svc.validateUseWorktree(ctx, workingDir, mode.UseWorktree, destination)
	case *leapmuxv1.GitSetup_CheckoutBranch:
		if mode.CheckoutBranch == "" {
			return gitModePlan{}, errors.New("checkout_branch is required")
		}
		return svc.validateCheckoutBranch(ctx, workingDir, mode.CheckoutBranch)
	case *leapmuxv1.GitSetup_CreateBranch:
		name := mode.CreateBranch.GetName()
		if name == "" {
			return gitModePlan{}, errors.New("create_branch.name is required")
		}
		return svc.validateCreateBranch(ctx, workingDir, name, mode.CreateBranch.GetBaseBranch())
	default:
		return gitModePlan{}, errors.New("git_setup selects no mode")
	}
}

var errWorktreePathExists = errors.New("already exists on disk")

type createWorktreeValidation struct {
	sourceGuards    *directoryGuards
	workingDir      string
	branch          string
	baseBranch      string
	explicitPath    string
	allowBaseCommit bool
}

func (svc *Service) validateCreateWorktree(ctx context.Context, opts createWorktreeValidation) (gitModePlan, error) {
	workingDir, branch, baseBranch, explicitPath, allowBaseCommit := opts.workingDir, opts.branch, opts.baseBranch, opts.explicitPath, opts.allowBaseCommit
	if err := gitutil.ValidateBranchName(branch); err != nil {
		return gitModePlan{}, err
	}

	info, err := queryGitPathInfo(ctx, workingDir)
	if err != nil {
		return gitModePlan{}, fmt.Errorf("%s is not inside a git repository", workingDir)
	}
	repoRoot := info.RepoRoot
	if opts.sourceGuards != nil {
		dir, err := nativeDirectory(workingDir)
		if err != nil {
			return gitModePlan{}, err
		}
		if err := opts.sourceGuards.addInput(workingDir, dir); err != nil {
			return gitModePlan{}, err
		}
		if err := opts.sourceGuards.add(info.TopLevel, info.GitDir, info.CommonDir); err != nil {
			return gitModePlan{}, err
		}
	}
	// Fan out the existence probes. The branch + base LookupRef calls each
	// roll local + remote ref checks into a single `git show-ref`; the
	// IsBranchInUse probe runs `git worktree list --porcelain` against the
	// repo root. All three are independent. On a slow filesystem each fork
	// costs 30–80ms, so running them serially makes the dialog spinner
	// stick. The gate logic below uses the captured booleans to preserve
	// the original error-message ordering.
	var (
		branchRef   refExistence
		baseRef     refExistence
		branchInUse bool
	)
	g, gctx := errgroup.WithContext(ctx)
	probeRef(gctx, g, workingDir, branch, &branchRef)
	g.Go(func() error {
		// Propagate the IsBranchInUse error rather than treating it as
		// "branch is free": when gctx cancels (sibling probe failed,
		// outer ctx cancelled) or git itself fails, returning ok=false
		// here would let executeCreateWorktree run `git worktree add
		// -b X` against a branch that IS in use, and the user would see
		// git's bare error instead of the validator's curated
		// "branch X is checked out in another worktree".
		inUse, err := (gitutil.Repository{GitDir: info.CommonDir}).IsBranchInUse(gctx, branch)
		if err != nil {
			return err
		}
		branchInUse = inUse
		return nil
	})
	if baseBranch != "" {
		probeCreationBase(gctx, g, workingDir, baseBranch, &baseRef)
	}
	if err := g.Wait(); err != nil {
		return gitModePlan{}, err
	}

	// Surface ctx cancellation before interpreting the probe out-vars
	// (mirrors validateCreateBranch / validateCheckoutBranch). probeRef
	// swallows LookupRef errors and leaves the refExistence at zero on
	// ctx.Canceled; without this gate, a cancellation-zeroed branchRef
	// would silently bypass the "branch already exists" check and let
	// executeCreateWorktree run `git worktree add -b <existing>` only
	// to surface git's raw "fatal: branch already exists" message
	// instead of the curated validator error.
	if err := ctx.Err(); err != nil {
		return gitModePlan{}, err
	}

	if branchRef.Local {
		return gitModePlan{}, fmt.Errorf("branch %q already exists", branch)
	}
	if branchInUse {
		return gitModePlan{}, fmt.Errorf("branch %q is checked out in another worktree", branch)
	}

	// Resolve the start point up front so the user sees a base-branch
	// error before we create the new tab row.
	startPoint := "HEAD"
	if baseBranch != "" {
		if !baseRef.Local && !baseRef.Remote {
			if prefix, _ := splitBranchRef(baseBranch); !allowBaseCommit || prefix != "" {
				return gitModePlan{}, fmt.Errorf("base branch %q does not exist", baseBranch)
			}
			// Resolve checkout-relative commit specs (e.g. HEAD~1) in workingDir
			// so executeCreateWorktree receives an immutable commit SHA usable
			// from the common repository directory.
			resolved, err := gitutil.Output(ctx, workingDir, "rev-parse", "--verify", "--quiet", baseBranch+"^{commit}")
			if err != nil {
				return gitModePlan{}, fmt.Errorf("base branch %q does not exist", baseBranch)
			}
			startPoint = strings.TrimSpace(resolved)
		} else {
			startPoint = baseBranch
		}
	} else if info.BranchName != "" {
		startPoint = localBranchPrefix + info.BranchName
	}

	// The worktree path follows a stable formula (<repo-parent>/<repo>-worktrees/<branch>)
	// unless the caller specified an explicit destination path.
	worktreePath := explicitPath
	if worktreePath == "" {
		worktreePath = filepath.Join(filepath.Dir(repoRoot), filepath.Base(repoRoot)+"-worktrees", branch)
	}
	if _, err := os.Stat(worktreePath); err == nil {
		return gitModePlan{}, fmt.Errorf(`worktree path "%s" %w`, worktreePath, errWorktreePathExists)
	} else if !os.IsNotExist(err) {
		return gitModePlan{}, fmt.Errorf(`worktree path "%s": %w`, worktreePath, err)
	}
	worktreePath, ancestor, err := resolvePlannedDirectory(worktreePath)
	if err != nil {
		return gitModePlan{}, err
	}

	if err := opts.sourceGuards.add(ancestor); err != nil {
		return gitModePlan{}, err
	}
	return gitModePlan{
		sourceGuards:             opts.sourceGuards,
		Mode:                     gitModeCreateWorktree,
		WorkingDir:               workingDir,
		PlannedWorkingDir:        worktreePath,
		RepoRoot:                 repoRoot,
		RepoGitDir:               info.CommonDir,
		BranchName:               branch,
		BaseBranch:               baseBranch,
		StartPoint:               startPoint,
		WorktreePath:             worktreePath,
		WorktreeAncestorPath:     ancestor,
		PlannedRegistrationToken: id.Generate(),
	}, nil
}

func (svc *Service) validateUseWorktree(ctx context.Context, workingDir string, selector *leapmuxv1.GitWorktreeSelector, guards *directoryGuards) (gitModePlan, error) {
	checkout, _, err := svc.resolveGitWorktree(ctx, workingDir, selector)
	if err != nil {
		return gitModePlan{}, err
	}
	if !checkout.IsWorktree {
		return gitModePlan{}, errors.New("select a linked worktree or open the main checkout as the working directory")
	}
	if err := guards.add(checkout.TopLevel, checkout.GitDir, checkout.CommonDir); err != nil {
		return gitModePlan{}, err
	}
	defer svc.lockGitIndex(checkout.CommonDir)()
	check := func() error {
		current, err := queryGitPathInfo(ctx, checkout.TopLevel)
		if err != nil {
			return err
		}
		if !current.IsWorktree || current.TopLevel != checkout.TopLevel || current.GitDir != checkout.GitDir || current.CommonDir != checkout.CommonDir || selector.GetBranch() != "" && current.BranchName != checkout.BranchName {
			return errSelectedWorktreeChanged
		}
		return guards.verify()
	}
	if err := check(); err != nil {
		return gitModePlan{}, err
	}
	selection, err := captureSelectedWorktree(checkout)
	if err != nil {
		return gitModePlan{}, err
	}
	if err := check(); err != nil {
		return gitModePlan{}, err
	}
	if err := verifyWorktreeRegistration(selection.paths(), selection.RegistrationToken); err != nil {
		return gitModePlan{}, err
	}
	if selector.GetBranch() != "" {
		selection.RequiredBranch = checkout.BranchName
	}
	return gitModePlan{
		Mode:              gitModeUseWorktree,
		WorkingDir:        workingDir,
		PlannedWorkingDir: checkout.TopLevel,
		RepoRoot:          checkout.RepoRoot,
		RepoGitDir:        checkout.CommonDir,
		WorktreePath:      checkout.TopLevel,
		SelectedWorktree:  &selection,
	}, nil
}

func (plan gitModePlan) readSelectedWorktree(ctx context.Context) (*gitPathInfo, error) {
	if plan.SelectedWorktree == nil {
		return nil, errSelectedWorktreeChanged
	}
	return plan.SelectedWorktree.read(ctx)
}

func (svc *Service) validateCreateBranch(ctx context.Context, workingDir, branch, base string) (gitModePlan, error) {
	if err := gitutil.ValidateBranchName(branch); err != nil {
		return gitModePlan{}, err
	}

	// Fan out the existence probes — the queryGitPathInfo probe is
	// independent of the LookupRef calls, and each LookupRef rolls local
	// + remote ref checks into a single `git show-ref` fork. Running
	// them in parallel collapses 2–3 sequential forks to one wall-time.
	var (
		isRepo    bool
		branchRef refExistence
		baseRef   refExistence
	)
	g, gctx := errgroup.WithContext(ctx)
	probeIsRepo(gctx, g, workingDir, &isRepo)
	probeRef(gctx, g, workingDir, branch, &branchRef)
	if base != "" {
		probeCreationBase(gctx, g, workingDir, base, &baseRef)
	}
	if err := g.Wait(); err != nil {
		return gitModePlan{}, err
	}

	// Surface ctx cancellation before interpreting the probe out-vars:
	// probeIsRepo/probeRef swallow their own errors and leave the
	// out-vars at zero values on ctx.Canceled, which would otherwise
	// make the caller report a misleading "not inside a git repository"
	// for what was actually a dialog dismissal / channel teardown.
	if err := ctx.Err(); err != nil {
		return gitModePlan{}, err
	}
	if !isRepo {
		return gitModePlan{}, fmt.Errorf("%s is not inside a git repository", workingDir)
	}
	if branchRef.Local {
		return gitModePlan{}, fmt.Errorf("branch %q already exists", branch)
	}
	if base != "" && !baseRef.Local && !baseRef.Remote {
		return gitModePlan{}, fmt.Errorf("base branch %q does not exist", base)
	}
	return gitModePlan{
		Mode:              gitModeCreateBranch,
		WorkingDir:        workingDir,
		PlannedWorkingDir: workingDir,
		BranchName:        branch,
		BaseBranch:        base,
	}, nil
}

func (svc *Service) validateCheckoutBranch(ctx context.Context, workingDir, branch string) (gitModePlan, error) {
	// queryGitPathInfo and LookupRef are independent existence probes;
	// run them concurrently so a dialog click pays one fork latency
	// instead of two.
	var (
		isRepo    bool
		branchRef refExistence
	)
	g, gctx := errgroup.WithContext(ctx)
	probeIsRepo(gctx, g, workingDir, &isRepo)
	ref, _, err := splitCheckoutSelection(branch)
	if err != nil {
		_ = g.Wait()
		return gitModePlan{}, err
	}
	prefix, name := splitBranchRef(ref)
	probeRef(gctx, g, workingDir, name, &branchRef)
	_ = g.Wait()

	// See validateCreateBranch: ctx.Err() takes precedence so a
	// cancellation doesn't surface as "not inside a git repository".
	if err := ctx.Err(); err != nil {
		return gitModePlan{}, err
	}
	if !isRepo {
		return gitModePlan{}, fmt.Errorf("%s is not inside a git repository", workingDir)
	}
	if (!branchRef.Local || prefix == remoteBranchPrefix) && (!branchRef.Remote || prefix == localBranchPrefix) {
		return gitModePlan{}, fmt.Errorf("branch %q does not exist", branch)
	}
	expected := name
	if prefix == remoteBranchPrefix || (!branchRef.Local && branchRef.Remote) {
		target, err := resolveBranchCheckout(ctx, workingDir, branch, "")
		if err != nil {
			return gitModePlan{}, err
		}
		expected = target.local
		if target.trackingRef != "" {
			branch = target.trackingRef + ":" + localBranchPrefix + expected
		} else {
			branch = localBranchPrefix + expected
		}
	}
	return gitModePlan{
		Mode:              gitModeCheckoutBranch,
		WorkingDir:        workingDir,
		PlannedWorkingDir: workingDir,
		CheckoutTarget:    branch,
		BranchName:        expected,
	}, nil
}

// gitModeResult holds the final working directory and worktree ID after
// executeGitMode completes (or partially completes before failing).
type gitModeResult struct {
	WorkingDir string
	WorktreeID string
	// RepoRoot supplies placement. RepoGitDir supplies identity and the mutex
	// key from the existing metadata probe. Both are empty outside Git.
	RepoRoot         string
	RepoGitDir       string
	Rollback         gitModeRollback
	CreatedDirectory *launchDirectorySelection `json:",omitempty"`
	// CreatedGitIdentity verifies the destination independently of the source checkout.
	CreatedGitIdentity *createdWorktreeGitIdentity `json:",omitempty"`
}

func (plan gitModePlan) sourcePinForWorkingDir(workingDir string) *pinnedLocation {
	if pin := plan.PinnedSource; pin != nil && pathutil.SamePath(pin.Path, workingDir) {
		return pin
	}
	return nil
}

// bindCreatedWorktreeStartup identifies the startup tab excluded from rollback's live-owner check.
func (result *gitModeResult) bindCreatedWorktreeStartup(startup worktreeRollbackStartup) {
	if created := result.Rollback.CreatedWorktree; created != nil {
		created.startup = startup
	}
}

// executeGitMode performs the mutations described by plan. Runs on the async
// startup goroutine. Returns partial results with Rollback populated even on
// error, so the caller can decide whether to emit a rollback label and then
// call rollbackGitMode. Honors ctx cancellation between shell-outs so
// CloseTab can abort an in-progress phase 0.
func (svc *Service) executeGitMode(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	result, err := svc.applyGitMode(ctx, plan)
	if err == nil && plan.Mode != gitModeUseCurrent {
		// The tab states its directory before this mutation runs, so a probe can already have
		// cached the state from before it, such as "not a repository" for a new worktree.
		svc.GitRepos.TriggerRefresh(result.WorkingDir)
	}
	return result, err
}

func (svc *Service) applyGitMode(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	if err := ctx.Err(); err != nil {
		return gitModeResult{}, err
	}

	switch plan.Mode {
	case gitModeCreateWorktree:
		return svc.executeCreateWorktree(ctx, plan)
	case gitModeUseWorktree:
		return svc.executeUseWorktree(ctx, plan)
	case gitModeCreateBranch:
		return svc.executeCreateBranch(ctx, plan)
	case gitModeCheckoutBranch:
		return svc.executeCheckoutBranch(ctx, plan)
	default:
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return gitModeResult{}, err
		}
		return svc.executeUseCurrent(ctx, plan)
	}
}

func (svc *Service) executeCreateWorktree(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	if !id.IsGenerated(plan.PlannedRegistrationToken) {
		return gitModeResult{}, errSelectedWorktreeChanged
	}

	releaseAdmission := svc.worktreeLifecycle.beginCreation(plan.WorktreePath, plan.WorktreeAncestorPath)
	defer releaseAdmission()
	if err := plan.verifyWorktreeAncestor(); err != nil {
		return gitModeResult{}, err
	}
	var result gitModeResult
	// Logged BEFORE the lock, with the lock key, so a repeat of the
	// `index.lock: File exists` failure below is readable from the log alone:
	// two of these for one branch means two adds really did race (and, if their
	// repo_git_dir strings differ, that they serialized on different keys), while
	// one means the leftover predates this process.
	slog.Info("creating worktree",
		"repo_root", plan.RepoRoot, "repo_git_dir", plan.RepoGitDir, "worktree_path", plan.WorktreePath, "branch_name", plan.BranchName)

	// Under the repo's index lock: a concurrent checkout / commit / second
	// worktree add in the same repository would otherwise make one of the two
	// fail outright on index.lock rather than wait.
	addErr := svc.withGitIndexLock(plan.RepoGitDir, func() error {
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return err
		}
		if err := plan.verifyWorktreeAncestor(); err != nil {
			return err
		}
		if plan.StartPoint == "" {
			return errors.New("worktree startup requires an initial commit")
		}
		repository := gitutil.Repository{GitDir: plan.RepoGitDir}
		var resolved string
		var err error
		if prefix, _ := splitBranchRef(plan.StartPoint); prefix != "" {
			resolved, err = repository.Output(ctx, exactBranchCommitArgs(plan.StartPoint)...)
		} else if plan.StartPoint == "HEAD" {
			// HEAD belongs to the selected checkout. Other refs, including the
			// immutable durable intent's object ID, use the common repository.
			resolved, err = gitutil.Output(ctx, plan.WorkingDir, "rev-parse", "--verify", plan.StartPoint+"^{commit}")
		} else {
			resolved, err = repository.Output(ctx, "rev-parse", "--verify", plan.StartPoint+"^{commit}")
		}
		if err != nil {
			return fmt.Errorf("resolve the worktree's initial commit from %q: %w", plan.StartPoint, err)
		}
		initial := strings.TrimSpace(resolved)
		if initial == "" {
			return errors.New("worktree startup requires a resolved initial commit")
		}

		// Prune first, and this is not hygiene -- it is required for the add to
		// succeed at all after an interrupted attempt.
		//
		// `git worktree add` creates the ADMIN dir (.git/worktrees/<name>/, index
		// and lock included) before it creates the worktree directory. A ctx
		// cancellation in that window -- an agent closed during startup, a channel
		// dropped -- leaves the admin dir behind with no worktree beside it. The
		// validator's collision check cannot see that: it stats the WORKTREE path,
		// which does not exist. So every later add for the same branch name dies
		// with `Unable to create '.git/worktrees/<name>/index.lock': File exists`,
		// permanently, until someone prunes by hand.
		//
		// `worktree prune` removes exactly those orphaned admin entries and
		// nothing else -- an entry whose worktree directory is still present is
		// left alone -- so it cannot disturb a live worktree. Best effort: a prune
		// failure should not mask the add's own error.
		//
		// That "left alone" is also this guard's limit, and the limit is not
		// theoretical. An add interrupted AFTER the worktree directory appeared
		// leaves the directory AND the admin dir's index.lock; prune keeps such
		// an entry (its worktree is present), and the next add for that branch
		// name dies on `Unable to create '.git/worktrees/<name>/index.lock':
		// File exists`. Observed once under an 8-worker e2e load, on a repo
		// whose worktree had never been created successfully. Not reproduced
		// deterministically yet, so deliberately NOT patched by hand here:
		// deleting an index.lock that a live git process still holds trades a
		// rare failure for a corrupt index.
		if err := plan.sourceGuards.verify(); err != nil {
			return err
		}
		if pruneErr := repository.Run(ctx, "worktree", "prune"); pruneErr != nil {
			slog.Warn("worktree prune before add failed; continuing",
				"repo_root", plan.RepoRoot, "error", pruneErr)
		}
		if err := plan.verifyWorktreeAncestor(); err != nil {
			return err
		}
		if err := repository.Run(ctx, "worktree", "add", "-b", plan.BranchName, plan.WorktreePath, initial); err != nil {
			return err
		}
		slog.Info("worktree created", "worktree_path", plan.WorktreePath, "branch_name", plan.BranchName)
		var errTrack error
		result, errTrack = svc.enrollCreatedWorktreeLocked(ctx, plan, initial, true)
		return errTrack
	})
	if addErr != nil {
		return result, fmt.Errorf("failed to create worktree: %w", addErr)
	}
	return result, nil
}

// The creation and index locks cover registration and tracking. A successful
// add alone cannot authorize cleanup of whatever later occupies that path.
func (svc *Service) enrollCreatedWorktreeLocked(ctx context.Context, plan gitModePlan, initial string, ownsAdd bool) (gitModeResult, error) {
	info, err := queryGitPathInfo(ctx, plan.WorktreePath)
	if err != nil || info.HeadSHA != initial {
		return gitModeResult{}, fmt.Errorf("the new worktree was kept on disk: %w", errors.Join(errSelectedWorktreeChanged, err))
	}
	origin := recoveredAdd
	if ownsAdd {
		origin = originalAdd
	}
	return svc.recordCreatedWorktree(ctx, plan, info, origin)
}

// Only the uninterrupted add can roll back. Both successful adds must
// publish a new registration. Adoption must verify the saved one.
type worktreeOrigin uint8

const (
	recoveredRegistration worktreeOrigin = iota
	recoveredAdd
	originalAdd
)

func (svc *Service) recordCreatedWorktree(ctx context.Context, plan gitModePlan, info *gitPathInfo, origin worktreeOrigin) (gitModeResult, error) {
	result := gitModeResult{WorkingDir: plan.WorktreePath, RepoRoot: plan.RepoRoot, RepoGitDir: plan.RepoGitDir}
	kept := func(err error) (gitModeResult, error) {
		result.Rollback = gitModeRollback{}
		return result, fmt.Errorf("the worktree was created and kept on disk: %w", err)
	}
	if !id.IsGenerated(plan.PlannedRegistrationToken) || !info.IsWorktree || info.TopLevel != plan.WorktreePath || info.CommonDir != plan.RepoGitDir || info.BranchName != plan.BranchName {
		return kept(errSelectedWorktreeChanged)
	}
	destination := plan.destinationGuards
	if destination == nil {
		destination = &directoryGuards{}
		defer destination.close()
	}
	if err := destination.add(info.TopLevel, info.CommonDir, info.GitDir); err != nil {
		return kept(err)
	}
	identity := &selectedWorktreeIdentity{Path: info.TopLevel, CommonDir: info.CommonDir, GitDir: info.GitDir, RegistrationToken: plan.PlannedRegistrationToken}
	if origin != recoveredRegistration {
		admin, err := identity.paths().openAdmin()
		if err != nil {
			return kept(err)
		}
		if err := errors.Join(plan.sourceGuards.verify(), destination.verify()); err != nil {
			admin.close()
			return kept(err)
		}
		_, err = publishWorktreeMarker(admin, worktreeRegistrationMarker, identity.RegistrationToken, false)
		admin.close()
		if err != nil {
			return kept(err)
		}
	}
	verify := func() error {
		if err := destination.verify(); err != nil {
			return errors.Join(errSelectedWorktreeChanged, err)
		}
		return verifyWorktreeRegistration(identity.paths(), identity.RegistrationToken)
	}
	if err := verify(); err != nil {
		return kept(err)
	}
	current, err := queryGitPathInfo(ctx, plan.WorktreePath)
	if err != nil || current.BranchName != info.BranchName || current.HeadSHA != info.HeadSHA || identity.verify(current, false) != nil {
		return kept(errors.Join(errSelectedWorktreeChanged, err))
	}
	result.CreatedDirectory = &launchDirectorySelection{Path: info.TopLevel}
	result.CreatedGitIdentity = &createdWorktreeGitIdentity{GitDir: info.GitDir, CommonDir: info.CommonDir, RegistrationToken: identity.RegistrationToken}
	if origin == originalAdd {
		result.Rollback.CreatedWorktree = &rollbackWorktree{createdIdentity: identity, destinationGuards: plan.destinationGuards, WorktreePath: info.TopLevel, RepoRoot: plan.RepoRoot, RepoGitDir: info.CommonDir, BranchName: info.BranchName, initialBranchCommit: info.HeadSHA}
	}
	row, err := svc.trackWorktree(ctx, db.CreateWorktreeParams{WorktreePath: info.TopLevel, RepoRoot: plan.RepoRoot, RepoGitDir: info.CommonDir, BranchName: info.BranchName}, info, verify, plan.afterUpsert)
	if err != nil {
		if errors.Is(err, errTrackedWorktreeRepository) || errors.Is(err, errSelectedWorktreeChanged) || verify() != nil {
			return kept(err)
		}
		return result, fmt.Errorf("failed to track worktree: %w", err)
	}
	result.WorktreeID = row.ID
	if origin == originalAdd {
		result.Rollback.CreatedWorktree.WorktreeID = row.ID
	}
	return result, nil
}

func ensureWorktreeExcluded(path, common string, verify func() error) error {
	var err error
	if verify == nil {
		err = repopaths.EnsureExcluded(path)
	} else {
		err = repopaths.EnsureExcludedInCommonDir(common, verify)
		if errors.Is(err, errSelectedWorktreeChanged) {
			return err
		}
	}
	if err != nil {
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.", "worktree_path", path, "error", err)
	}
	return nil
}

func (svc *Service) executeUseWorktree(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	var result gitModeResult
	err := svc.withGitIndexLock(plan.RepoGitDir, func() error {
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return err
		}
		selection := plan.SelectedWorktree
		if selection == nil || selection.Path != plan.WorktreePath || selection.CommonDir != plan.RepoGitDir {
			return errSelectedWorktreeChanged
		}
		destination := plan.destinationGuards
		if destination == nil {
			var err error
			destination, err = guardDirectories(selection.Path, selection.CommonDir, selection.GitDir)
			if err != nil {
				return errors.Join(errSelectedWorktreeChanged, err)
			}
			defer destination.close()
		}
		verifyDirectories := func() error {
			if err := destination.verify(); err != nil {
				return errors.Join(errSelectedWorktreeChanged, err)
			}
			return nil
		}
		verify := func() error {
			if err := verifyDirectories(); err != nil {
				return err
			}
			return verifyWorktreeRegistration(selection.paths(), selection.RegistrationToken)
		}
		if err := verifyDirectories(); err != nil {
			return err
		}
		tracked, err := svc.Queries.GetWorktreeByPath(ctx, selection.Path)
		found := err == nil
		if !found && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := verifyDirectories(); err != nil {
			return err
		}
		info, err := plan.readSelectedWorktree(ctx)
		if err != nil {
			return err
		}
		if err := verifyDirectories(); err != nil {
			return err
		}
		switch {
		case !found:
			if err := ensureWorktreeExcluded(info.TopLevel, info.CommonDir, verify); err != nil {
				return err
			}
			params := db.CreateWorktreeParams{WorktreePath: info.TopLevel, RepoRoot: info.RepoRoot, RepoGitDir: info.CommonDir, BranchName: info.BranchName}
			tracked, err = svc.storeGuardedWorktree(ctx, params, info, verify, nil)
		case tracked.DeletedAt.Valid || tracked.WorktreePath != plan.WorktreePath || tracked.RepoGitDir != plan.RepoGitDir:
			return errSelectedWorktreeChanged
		case info.BranchName != "" && tracked.BranchName != info.BranchName:
			tracked, err = svc.commitGuardedWorktreeTracking(ctx, verify, func(q *db.Queries) (db.Worktree, error) {
				return verifyTrackedWorktreeWithInfo(ctx, q, tracked, info.TopLevel, info.CommonDir, info.BranchName, info)
			})
		}
		if err != nil {
			return err
		}
		result = gitModeResult{WorkingDir: plan.WorktreePath, WorktreeID: tracked.ID, RepoRoot: tracked.RepoRoot, RepoGitDir: tracked.RepoGitDir}
		return nil
	})
	return result, err
}

func (svc *Service) executeCreateBranch(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	branch, base, err := validateBranchCreationArgs(plan.BranchName, plan.BaseBranch)
	if err != nil {
		return gitModeResult{}, err
	}
	var result gitModeResult
	err = svc.withRepoIndexLockForDir(ctx, plan.WorkingDir, func(current *gitPathInfo) error {
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return err
		}
		if plan.RepoGitDir != "" && plan.RepoGitDir != current.CommonDir {
			return errors.New("the planned checkout belongs to a different git repository")
		}
		reference := "refs/heads/" + branch
		found, err := gitutil.HasRefs(ctx, plan.WorkingDir, reference)
		if err != nil {
			return err
		}
		if found[reference] {
			return fmt.Errorf("branch %q already exists", branch)
		}
		target, err := rollbackBranchFromPathInfo(plan.WorkingDir, current)
		if err != nil {
			return err
		}
		initialCommit := current.HeadSHA
		if base != "" {
			resolved, err := creationCommit(ctx, plan.WorkingDir, base)
			if err != nil {
				return fmt.Errorf("resolve the new branch's initial commit: %w", err)
			}
			initialCommit = strings.TrimSpace(resolved)
		}
		if initialCommit == "" {
			return errors.New("branch startup requires a resolved initial commit")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := plan.sourceGuards.verifySource(ctx, plan.WorkingDir); err != nil {
			return err
		}
		target.sourceGuards = plan.sourceGuards
		target.CreatedBranch = branch
		target.initialBranchCommit = initialCommit
		mutationErr := createBranchInDir(ctx, plan.WorkingDir, branch, initialCommit)
		if mutationErr != nil {
			// A canceled start or an early Git refusal creates no branch. Verify the
			// artifact while this mutex still excludes another service creator.
			probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitReadTimeout)
			created, probeErr := gitutil.HasRefs(probeCtx, plan.WorkingDir, reference)
			cancel()
			if probeErr != nil {
				slog.Warn("branch rollback ownership could not be verified; keeping git state", "branch", branch, "error", probeErr)
				return mutationErr
			}
			if !created[reference] {
				return mutationErr
			}
		}
		result = gitModeResult{WorkingDir: plan.WorkingDir, RepoRoot: current.RepoRoot, RepoGitDir: current.CommonDir, Rollback: gitModeRollback{CreatedBranch: target}}
		if mutationErr != nil {
			return mutationErr
		}
		// Association and mutation share the same repository hold. A later tab
		// operation cannot change HEAD between this operation and its tracking read.
		return svc.attachWorktreeIfPresent(ctx, &result, plan.WorkingDir)
	})
	return result, err
}

func (svc *Service) executeCheckoutBranch(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	result := gitModeResult{WorkingDir: plan.WorkingDir}
	err := svc.withRepoIndexLockForDir(ctx, plan.WorkingDir, func(current *gitPathInfo) error {
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return err
		}
		if plan.RepoGitDir != "" && plan.RepoGitDir != current.CommonDir {
			return errors.New("the planned checkout belongs to a different git repository")
		}
		if err := plan.sourceGuards.verifySource(ctx, plan.WorkingDir); err != nil {
			return err
		}
		// Register before checkout: a failed association must leave HEAD alone.
		if err := svc.attachWorktreeIfPresent(ctx, &result, plan.WorkingDir); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := plan.sourceGuards.verifySource(ctx, plan.WorkingDir); err != nil {
			return err
		}
		if err := checkoutBranchInDir(ctx, plan.WorkingDir, plan.CheckoutTarget); err != nil {
			return err
		}
		// This best-effort read stays under the same hold as its own checkout.
		svc.restampWorktreeBranch(ctx, result.WorktreeID, plan.WorkingDir)
		return nil
	})
	return result, err
}

// restampWorktreeBranch refreshes the worktree row's branch_name from
// a live HEAD probe. No-op when the working dir isn't tracked as a
// worktree (worktreeID empty). Best-effort: probe + row failures log
// and continue so a transient hiccup doesn't block the user's
// checkout. Exposed at package scope so tests can pin the re-stamp
// invariant without going through the full executeCheckoutBranch
// pipeline.
func (svc *Service) restampWorktreeBranch(ctx context.Context, worktreeID, workingDir string) {
	if worktreeID == "" {
		return
	}
	info, err := queryGitPathInfo(ctx, workingDir)
	if err != nil {
		slog.Warn("worktree branch re-stamp skipped: path probe failed",
			"worktree_id", worktreeID, "working_dir", workingDir, "error", err)
		return
	}
	// Detached HEAD has no attached branch and keeps the previous stored name.
	// An unborn symbolic HEAD still supplies its branch name.
	// A future detached-HEAD-aware schema could distinguish the two,
	// but as long as removeWorktreeFromDiskRecordedLocked re-probes live HEAD before
	// trusting wt.BranchName, an out-of-sync row is recoverable.
	if info.BranchName == "" {
		return
	}
	if err := svc.Queries.UpdateWorktreeBranchName(ctx, db.UpdateWorktreeBranchNameParams{
		BranchName: info.BranchName,
		ID:         worktreeID,
	}); err != nil {
		slog.Warn("worktree branch re-stamp failed",
			"worktree_id", worktreeID, "branch", info.BranchName, "error", err)
	}
}

func (svc *Service) executeUseCurrent(ctx context.Context, plan gitModePlan) (gitModeResult, error) {
	// Same return-on-error shape as executeCheckoutBranch /
	// executeCreateBranch: pass `result` back so any WorktreeID the
	// attach already wrote stays observable.
	result := gitModeResult{WorkingDir: plan.WorkingDir}
	if err := svc.attachWorktreeIfPresent(ctx, &result, plan.WorkingDir); err != nil {
		return result, err
	}
	return result, nil
}

// attachWorktreeIfPresent reads Git metadata for the tab's actual directory.
// Only a tab at the linked worktree top level creates a tracking record.
// A nested tab can link to an existing record. Detection never owns an existing artifact.
// A non-repository directory needs no association. Other reported errors reach the caller.
func (svc *Service) attachWorktreeIfPresent(ctx context.Context, result *gitModeResult, dir string) error {
	info, err := queryGitPathInfo(ctx, dir)
	if err != nil {
		if errors.Is(err, errNotGitRepo) {
			return nil
		}
		return fmt.Errorf("failed to probe worktree at %q: %w", dir, err)
	}
	// Recorded regardless of IsWorktree: the checkout paths need the index-lock
	// key even when the dir is the main repo itself.
	result.RepoRoot = info.RepoRoot
	result.RepoGitDir = info.CommonDir
	if !info.IsWorktree {
		return nil
	}
	if !isGitTopLevel(dir, info) {
		wt, err := svc.Queries.GetWorktreeByPath(ctx, pathutil.Canonicalize(info.TopLevel))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		wt, err = verifyTrackedWorktreeWithInfo(ctx, svc.Queries, wt, info.TopLevel, info.CommonDir, info.BranchName, info)
		if err != nil {
			return err
		}
		result.WorktreeID = wt.ID
		return nil
	}
	wtID, err := svc.ensureTrackedWorktreeWith(ctx, info.TopLevel, info.RepoRoot, info.CommonDir, info.BranchName)
	if err != nil {
		return fmt.Errorf("failed to track worktree %q: %w", info.TopLevel, err)
	}
	result.WorktreeID = wtID
	return nil
}

// registerTabForWorktree associates a tab with a worktree.
// No-op if worktreeID is empty. Used for AGENT/TERMINAL links only (FILE
// links go through TabPayloadStore.linkTabToWorktree), so user_id is
// left "" -- agent/terminal ids are globally unique, so neither
// worktree_tab_liveness nor the by-tab delete queries need the user id to
// disambiguate them. worktreeTabUserID is the read side of this same rule.
func (svc *Service) registerTabForWorktree(worktreeID string, tabType leapmuxv1.TabType, tabID string) {
	if worktreeID == "" {
		return
	}
	if err := svc.Queries.AddWorktreeTab(bgCtx(), db.AddWorktreeTabParams{
		WorktreeID: worktreeID,
		TabType:    tabType,
		TabID:      tabID,
		UserID:     worktreeTabUserID(tabType, ""),
	}); err != nil {
		slog.Warn("failed to register tab for worktree",
			"worktree_id", worktreeID, "tab_id", tabID, "error", err)
	}
}

// registerTabForWorktreeAfterClose links a tab after its Git startup phase.
// A close can finish before startup writes this link.
// A KEEP or REMOVE close skips the link for a closed tab.
// The caller combines the stored closed state with the startup close disposition.
// A read failure can leave a dead link, which the reconciler removes without deleting Git artifacts.
func (svc *Service) registerTabForWorktreeAfterClose(worktreeID string, tabType leapmuxv1.TabType, tabID string, closedDuringStartup bool, disposition closeWorktreeDisposition) {
	if !closedDuringStartup {
		svc.registerTabForWorktree(worktreeID, tabType, tabID)
		return
	}
	// A switch with no default so `exhaustive` fails the build if another
	// disposition is added without deciding whether it wants the link.
	switch disposition {
	case keepWorktreeOnClose, removeWorktreeOnClose, forceRemoveWorktreeOnClose:
		slog.Info("tab closed during startup; skipping worktree link",
			"tab_type", tabType, "tab_id", tabID, "worktree_id", worktreeID)
	}
}

func (svc *Service) ensureTrackedWorktree(ctx context.Context, worktreePath string) (string, error) {
	return svc.ensureTrackedWorktreeWith(ctx, worktreePath, "", "", "")
}

// ensureTrackedWorktreeWith is the same as ensureTrackedWorktree but
// lets the caller supply known repoRoot, repoGitDir and branchName values to skip
// the Git probe. Pass an empty field to query Git. New worktrees use
// trackWorktree directly with the guards from creation.
func (svc *Service) ensureTrackedWorktreeWith(ctx context.Context, worktreePath, repoRoot, repoGitDir, branchName string) (string, error) {
	canonicalPath := pathutil.Canonicalize(worktreePath)

	var queriedInfo *gitPathInfo
	if repoRoot == "" || repoGitDir == "" || branchName == "" {
		info, err := queryGitPathInfo(ctx, canonicalPath)
		if err != nil {
			return "", err
		}
		queriedInfo = info
		if repoRoot == "" {
			repoRoot = info.RepoRoot
		}
		if repoGitDir == "" {
			repoGitDir = info.CommonDir
		}
		if branchName == "" {
			branchName = info.BranchName
		}
	}
	row, err := svc.trackWorktree(ctx, db.CreateWorktreeParams{WorktreePath: canonicalPath, RepoRoot: repoRoot, RepoGitDir: repoGitDir, BranchName: branchName}, queriedInfo, nil, nil)
	return row.ID, err
}

func storeTrackedWorktree(ctx context.Context, q *db.Queries, params db.CreateWorktreeParams, info *gitPathInfo, afterWrite func() error) (db.Worktree, error) {
	params.ID = id.Generate()
	winner, err := q.CreateWorktree(ctx, params)
	if err != nil {
		return db.Worktree{}, err
	}
	if afterWrite != nil {
		if err := afterWrite(); err != nil {
			return db.Worktree{}, err
		}
	}
	return verifyTrackedWorktreeWithInfo(ctx, q, winner, params.WorktreePath, params.RepoGitDir, params.BranchName, info)
}

func (svc *Service) trackWorktree(ctx context.Context, params db.CreateWorktreeParams, info *gitPathInfo, verify func() error, afterUpsert func()) (db.Worktree, error) {
	path, common := params.WorktreePath, params.RepoGitDir
	prior, err := svc.Queries.GetWorktreeByPath(ctx, path)
	found := err == nil
	if !found && !errors.Is(err, sql.ErrNoRows) {
		return db.Worktree{}, err
	}
	if verify == nil {
		var row db.Worktree
		if found {
			row, err = verifyTrackedWorktreeWithInfo(ctx, svc.Queries, prior, path, common, params.BranchName, info)
		} else {
			row, err = storeTrackedWorktree(ctx, svc.Queries, params, info, nil)
		}
		if err != nil {
			return db.Worktree{}, err
		}
		if err := ensureWorktreeExcluded(path, common, nil); err != nil {
			return db.Worktree{}, err
		}
		if !found {
			svc.backfillWorktreeLinks(bgCtx(), row)
		}
		return row, nil
	}
	if err := verify(); err != nil {
		return db.Worktree{}, err
	}
	if found && (prior.WorktreePath != path || prior.RepoGitDir != common) {
		return db.Worktree{}, errTrackedWorktreeRepository
	}
	if err := ensureWorktreeExcluded(path, common, verify); err != nil {
		return db.Worktree{}, err
	}
	return svc.storeGuardedWorktree(ctx, params, info, verify, afterUpsert)
}

func (svc *Service) storeGuardedWorktree(ctx context.Context, params db.CreateWorktreeParams, info *gitPathInfo, verify func() error, afterUpsert func()) (db.Worktree, error) {
	path, common := params.WorktreePath, params.RepoGitDir
	candidates := svc.worktreeLinkCandidates(ctx, db.Worktree{WorktreePath: path, RepoGitDir: common})
	return svc.commitGuardedWorktreeTracking(ctx, verify, func(q *db.Queries) (db.Worktree, error) {
		winner, err := storeTrackedWorktree(ctx, q, params, info, func() error {
			if afterUpsert != nil {
				afterUpsert()
			}
			return verify()
		})
		if err != nil {
			return db.Worktree{}, err
		}
		addWorktreeLinks(ctx, q, winner.ID, candidates)
		return winner, nil
	})
}

func (svc *Service) commitGuardedWorktreeTracking(ctx context.Context, verify func() error, write func(*db.Queries) (db.Worktree, error)) (db.Worktree, error) {
	if err := verify(); err != nil {
		return db.Worktree{}, err
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return db.Worktree{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := verify(); err != nil {
		return db.Worktree{}, err
	}
	winner, err := write(svc.Queries.WithTx(tx))
	if err != nil {
		return db.Worktree{}, err
	}
	if err := verify(); err != nil {
		return db.Worktree{}, err
	}
	if err := tx.Commit(); err != nil {
		return db.Worktree{}, fmt.Errorf("could not confirm tracking: %w", errors.Join(errSelectedWorktreeChanged, err))
	}
	if err := verify(); err != nil {
		return db.Worktree{}, err
	}
	return winner, nil
}

var errTrackedWorktreeRepository = errors.New("the tracking row belongs to a different Git repository")

func verifyTrackedWorktree(ctx context.Context, q *db.Queries, row db.Worktree, checkout, commonDir, branch string) (db.Worktree, error) {
	return verifyTrackedWorktreeWithInfo(ctx, q, row, checkout, commonDir, branch, nil)
}

func verifyTrackedWorktreeWithInfo(ctx context.Context, q *db.Queries, row db.Worktree, checkout, commonDir, branch string, info *gitPathInfo) (db.Worktree, error) {
	if row.RepoGitDir != commonDir || row.WorktreePath != checkout {
		return db.Worktree{}, errTrackedWorktreeRepository
	}
	if branch == "" || row.BranchName == branch {
		return row, nil
	}
	if info == nil {
		var err error
		info, err = queryGitPathInfo(ctx, checkout)
		if err != nil {
			return db.Worktree{}, errors.New("the checkout changed before the Worker could verify its branch")
		}
	}
	if !info.IsWorktree || info.TopLevel != checkout || info.CommonDir != commonDir || info.BranchName != branch {
		return db.Worktree{}, errors.New("the checkout changed before the Worker could verify its branch")
	}
	if err := q.UpdateWorktreeBranchName(ctx, db.UpdateWorktreeBranchNameParams{ID: row.ID, BranchName: branch}); err != nil {
		return db.Worktree{}, err
	}
	row.BranchName = branch
	return row, nil
}

// worktreeRemoveArgs builds the argv for `git worktree remove`.
//
// When force is false, it emits zero `--force` flags so Git removes only clean
// worktrees (including ones with uninitialized submodules). When force is true,
// it emits exactly one `--force` flag so Git removes dirty worktrees and
// initialized submodules while still refusing a locked worktree (`git worktree
// lock` requires two `--force` flags, which LeapMux never emits).
// TestWorktreeRemoveArgs_PinsThePreflightsAssumption pins both forms.
func worktreeRemoveArgs(worktreePath string, force bool) []string {
	if force {
		return []string{"worktree", "remove", "--force", worktreePath}
	}
	return []string{"worktree", "remove", worktreePath}
}

// gitStillListsWorktree reports whether `git worktree list` still carries an
// entry for wt. It reads the repository's admin directory, so it answers for a
// worktree whose working tree is already gone, which is exactly the case that
// tells a refusal apart from a removal that had nothing left to do.
//
// A listing this cannot read answers true: the caller uses it to suppress a
// failure report, and a failure the worker cannot disprove must reach the user.
func (svc *Service) gitStillListsWorktree(ctx context.Context, wt db.Worktree) bool {
	entries, err := listRepositoryWorktrees(ctx, gitutil.Repository{GitDir: wt.RepoGitDir})
	var entry *leapmuxv1.GitWorktreeEntry
	if err == nil {
		entry, err = worktreeEntryFor(entries, wt.WorktreePath)
	}
	if err != nil {
		slog.Warn("could not verify the worktree list after a failed removal",
			"worktree_id", wt.ID, "repo_root", wt.RepoRoot, "error", err)
		return true
	}
	return entry != nil
}

// removeWorktreeFromDiskRecorded keeps one destructive implementation for all
// closes. It reports what the removal did with the worktree's branch.
func (svc *Service) removeWorktreeFromDiskRecorded(ctx context.Context, wt db.Worktree, journal worktreeRemovalJournal, excluded ownedTabKey) (*leapmuxv1.WorktreeBranchCleanup, error) {
	defer svc.lockGitIndex(wt.RepoGitDir)()
	check := checkNativeRemoval
	if excluded.tabID != "" {
		check = checkReviewedRemoval
	}
	return svc.removeWorktreeFromDiskRecordedLocked(ctx, wt, journal, worktreeRemoveArgs(wt.WorktreePath, journal.ForceRemoval()), excluded, check, nil)
}

// checkoutChange is how a pinned checkout differs from the commit that the
// user reviewed.
type checkoutChange int

const (
	// checkoutHeadMoved: HEAD points at another commit, or is unborn now.
	checkoutHeadMoved checkoutChange = iota + 1
	// checkoutGainedFirstCommit: the reviewed HEAD was unborn, and it has a
	// commit now.
	checkoutGainedFirstCommit
	// checkoutHeadUnreadable: the Worker could not read HEAD.
	checkoutHeadUnreadable
)

// checkoutChangedAfterReviewError refuses the removal of a worktree whose HEAD
// no longer points at the commit that the Close Last Tab dialog read. Its text
// is the failure_detail of the refusal.
type checkoutChangedAfterReviewError struct {
	// expected is the reviewed commit, or "" for an unborn HEAD.
	expected string
	// actual is the commit of HEAD now, or "" for an unborn or unreadable HEAD.
	actual string
	change checkoutChange
}

func (e *checkoutChangedAfterReviewError) Error() string {
	switch e.change {
	case checkoutHeadUnreadable:
		return "The Worker could not read HEAD to compare it with the reviewed commit."
	case checkoutGainedFirstCommit:
		return "HEAD gained its first commit " + shortCommit(e.actual) + " after the Close Last Tab dialog read it."
	case checkoutHeadMoved:
		actual := "an unborn HEAD"
		if e.actual != "" {
			actual = shortCommit(e.actual)
		}
		return "HEAD moved from " + shortCommit(e.expected) + " to " + actual + " after the Close Last Tab dialog read it."
	}
	return "HEAD changed after the Close Last Tab dialog read it."
}

// reviewedHeadChange compares the live HEAD with expected, the commit that the
// user reviewed ("" for an unborn HEAD). It returns the refusal of a changed
// checkout, or nil when HEAD still points at expected. A nil info means that
// the Worker could not read HEAD.
func reviewedHeadChange(expected string, info *gitPathInfo) error {
	switch {
	case info == nil:
		return &checkoutChangedAfterReviewError{expected: expected, change: checkoutHeadUnreadable}
	case expected == "" && info.HeadSHA != "":
		return &checkoutChangedAfterReviewError{expected: expected, actual: info.HeadSHA, change: checkoutGainedFirstCommit}
	case expected != "" && info.HeadSHA != expected:
		return &checkoutChangedAfterReviewError{expected: expected, actual: info.HeadSHA, change: checkoutHeadMoved}
	}
	return nil
}

type removalCheck uint8

const (
	checkNativeRemoval removalCheck = iota
	checkReviewedRemoval
	checkAutomaticRollback
)

// The caller holds the index lock. Removal owners take the outer removal and
// lifecycle locks before entering this function. It reports what the removal
// did with the worktree's branch: nil before the branch step runs, or when the
// removal knew no branch.
// The rollback caller owns the original destination guards through cleanup.
func (svc *Service) removeWorktreeFromDiskRecordedLocked(ctx context.Context, wt db.Worktree, journal worktreeRemovalJournal, removeArgs []string, excluded ownedTabKey, policy removalCheck, originalDestination *directoryGuards) (*leapmuxv1.WorktreeBranchCleanup, error) {
	checkpoint := journal.Checkpoint()
	if checkpoint != nil && !checkpoint.matches(wt) {
		return nil, errors.New("the saved removal identifies a different worktree")
	}
	var common *gitutil.DirectoryGuard
	if checkpoint == nil || !checkpoint.DirectoryRemoved {
		var err error
		common, err = openRemovalCommon(wt.RepoGitDir)
		if err != nil {
			return nil, err
		}
		defer func(held *gitutil.DirectoryGuard) { _ = held.Close() }(common)
	}
	if checkpoint == nil {
		intent := worktreeRemovalCheckpoint{WorktreeID: wt.ID, WorktreePath: wt.WorktreePath, RepoRoot: wt.RepoRoot, RepoGitDir: wt.RepoGitDir}
		info, probeErr := queryGitPathInfo(ctx, wt.WorktreePath)
		if probeErr != nil {
			info = nil
		}
		if expected, pinned := journal.ExpectedHeadCommit(); pinned {
			if err := reviewedHeadChange(expected, info); err != nil {
				if probeErr != nil {
					slog.Warn("read worktree HEAD before a pinned removal failed; keeping the worktree", "worktree_id", wt.ID, "error", probeErr)
				}
				return nil, err
			}
		}
		// A failed live probe omits branch cleanup. The SQL branch can be stale.
		if info != nil {
			intent.Branch = info.BranchName
			intent.Commit = info.HeadSHA
		} else {
			slog.Warn("read worktree branch before removal failed; keeping its branch", "worktree_id", wt.ID, "error", probeErr)
		}
		if svc.afterWorktreeBranchProbeFn != nil {
			svc.afterWorktreeBranchProbeFn()
		}
		if err := journal.SaveIntent(ctx, intent); err != nil {
			return nil, &closeProgressWriteError{err}
		}
		checkpoint = journal.Checkpoint()
	}
	removedHere := false
	var removeErr error
	repository := gitutil.Repository{GitDir: wt.RepoGitDir}
	if !checkpoint.DirectoryRemoved {
		removed := svc.confirmWorktreeAbsent(ctx, wt, common)
		if !removed {
			info, err := readVerifiedRemovalWorktree(ctx, wt, journal.TargetIdentity())
			if err != nil {
				return nil, err
			}
			if info.BranchName != checkpoint.Branch || info.HeadSHA != checkpoint.Commit {
				return nil, errors.New("the worktree branch or commit changed after removal was prepared")
			}
			held, err := guardDirectories(info.TopLevel, info.GitDir)
			if err != nil {
				return nil, err
			}
			defer held.close()
			observation, err := svc.verifyFinalWorktreeContainment(ctx, wt.WorktreePath, excluded)
			if err != nil {
				return nil, err
			}
			if policy == checkReviewedRemoval {
				policy, err := svc.evaluateWorktreeRemovalPolicyWithOptions(ctx, info, observation, policyEvalOptions{skipCommitLoss: true})
				if err != nil {
					return nil, err
				}
				if policy.hardBlock != "" {
					return nil, errors.New(policy.hardBlock)
				}
				if len(policy.forceReasons) > 0 && (!journal.ForceRemoval() || !forceReasonStringsCoveredBy(policy.forceReasons, journal.ReviewedForceReasons())) {
					message := worktreeNeedsForce
					if journal.ForceRemoval() {
						message = worktreeChangedAfterReview
					}
					return nil, &lateRemovalRefusal{message: message, detail: strings.Join(formatWorktreeForceReasons(policy.forceReasons), "; ")}
				}
			}
			// Other refs can disappear while inventory and status run.
			loss, err := readCommitLoss(ctx, repository, checkpoint.Branch, checkpoint.Commit)
			if err != nil {
				return nil, err
			}
			if loss != nil && !journal.AcceptsCommitLoss(*loss) {
				return nil, &commitLossError{*loss}
			}
			if policy == checkAutomaticRollback {
				if err := verifyAutomaticRollback(ctx, wt.WorktreePath); err != nil {
					return nil, err
				}
			}
			// Recheck the operation marker and attachment before invoking Git.
			lastCheck := func() error {
				final, err := readVerifiedRemovalWorktree(ctx, wt, journal.TargetIdentity())
				if err != nil {
					return err
				}
				if final.BranchName != checkpoint.Branch || final.HeadSHA != checkpoint.Commit {
					return errSelectedWorktreeChanged
				}
				return errors.Join(held.verify(), common.Verify(), originalDestination.verify())
			}
			if err := svc.stopSideChatsIn(ctx, wt.WorktreePath, lastCheck); err != nil {
				return nil, err
			}
			removeErr = repository.Run(ctx, removeArgs...)
			removedHere = removeErr == nil
			removed = removedHere
		}
		if !removed {
			removed = svc.confirmWorktreeAbsent(ctx, wt, common)
		}
		if !removed {
			return nil, fmt.Errorf(`git worktree remove "%s": %w`, wt.WorktreePath, removeErr)
		}
		if err := journal.SaveRemoved(ctx, *checkpoint); err != nil {
			return nil, &closeProgressWriteError{err}
		}
		checkpoint = journal.Checkpoint()
	}
	var cleanup *leapmuxv1.WorktreeBranchCleanup
	if !removedHere {
		reason := branchKeptResumed
		if removeErr != nil {
			reason = branchKeptUnconfirmed
		}
		cleanup = observeRemovedWorktreeBranch(ctx, common, *checkpoint, reason)
		common = nil
	}
	branchCleanup, err := svc.finishRecordedWorktreeRemoval(ctx, wt, *checkpoint, common, cleanup, journal.AcceptsCommitLoss)
	if svc.Search != nil {
		svc.Search.ForgetCodeRoot(context.WithoutCancel(ctx), wt.WorktreePath)
	}
	if err != nil {
		return branchCleanup, journal.TrackingCleanupFailed(err)
	}
	return branchCleanup, nil
}

func (c worktreeRemovalCheckpoint) matches(wt db.Worktree) bool {
	return c.WorktreeID == wt.ID && c.WorktreePath == wt.WorktreePath && c.RepoGitDir == wt.RepoGitDir
}

func openRemovalCommon(path string) (*gitutil.DirectoryGuard, error) {
	guard, err := gitutil.OpenDirectoryGuard(path)
	if err != nil {
		return nil, err
	}
	if guard.Path() != path {
		_ = guard.Close()
		return nil, errSelectedWorktreeChanged
	}
	return guard, nil
}

func (svc *Service) confirmWorktreeAbsent(ctx context.Context, wt db.Worktree, common *gitutil.DirectoryGuard) bool {
	if common.Verify() != nil {
		return false
	}
	_, err := os.Lstat(wt.WorktreePath)
	if common.Verify() != nil || !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if svc.gitStillListsWorktree(ctx, wt) {
		return false
	}
	_, err = os.Lstat(wt.WorktreePath)
	return common.Verify() == nil && errors.Is(err, os.ErrNotExist)
}

// A live removal retains its original common directory through both writes.
// A resumed removal supplies an observation and has no branch deletion rights.
func (svc *Service) finishRecordedWorktreeRemoval(ctx context.Context, wt db.Worktree, checkpoint worktreeRemovalCheckpoint, common *gitutil.DirectoryGuard, branchCleanup *leapmuxv1.WorktreeBranchCleanup, acceptsLoss func(commitLoss) bool) (*leapmuxv1.WorktreeBranchCleanup, error) {
	var cleanup errgroup.Group
	if common != nil && checkpoint.Branch != "" && checkpoint.Commit != "" {
		cleanup.Go(func() error {
			branchCleanup = deleteRemovedWorktreeBranch(ctx, common, checkpoint.Branch, checkpoint.Commit, acceptsLoss)
			return nil
		})
	}
	cleanup.Go(func() error {
		// A path created after confirmed removal belongs to a new filesystem object.
		// Preserve its tracking row rather than detach a newly admitted resource.
		if _, err := os.Lstat(wt.WorktreePath); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return svc.Queries.DeleteWorktree(ctx, wt.ID)
	})
	// Wait orders the branch goroutine's write before this read.
	err := cleanup.Wait()
	return branchCleanup, err
}

// CleanupOrphanWorktreeLinks removes only links whose tabs are no longer live.
// Neither a missing tab nor a zero link count authorizes Git deletion.
func (svc *Service) CleanupOrphanWorktreeLinks(ctx context.Context, wt db.Worktree) error {
	mu := svc.worktreeRemovalLock(wt.ID)
	mu.Lock()
	defer mu.Unlock()
	return svc.Queries.DeleteDeadWorktreeTabs(ctx, wt.ID)
}

func rollbackBranchFromPathInfo(workingDir string, info *gitPathInfo) (*rollbackBranch, error) {
	if info == nil {
		return nil, errors.New("current checkout metadata is required")
	}
	if info.BranchName != "" {
		return &rollbackBranch{
			RepoRoot:       info.RepoRoot,
			RepoGitDir:     info.CommonDir,
			WorkingDir:     workingDir,
			OriginalBranch: info.BranchName,
		}, nil
	}
	if info.HeadSHA == "" {
		return nil, errors.New("failed to resolve current HEAD")
	}
	return &rollbackBranch{
		RepoRoot:         info.RepoRoot,
		RepoGitDir:       info.CommonDir,
		WorkingDir:       workingDir,
		OriginalCommit:   info.HeadSHA,
		OriginalDetached: true,
	}, nil
}

// rollbackGitModeAfterClose applies a confirmed close to a worktree that this request created.
// Detection of an existing worktree supplies no rollback ownership.
// KEEP preserves the artifact, even when the close interrupts startup.
// Recheck the directory and live references because the close can precede worktree registration.
func (svc *Service) rollbackGitModeAfterClose(result gitModeResult, disposition closeWorktreeDisposition) {
	// A switch with no default so `exhaustive` fails the build if another
	// disposition is added without deciding what it means here -- the no-op
	// case is spelled out rather than defaulted for that reason.
	switch disposition {
	case removeWorktreeOnClose, forceRemoveWorktreeOnClose:
		created := result.Rollback.CreatedWorktree
		if created == nil {
			return
		}
		force := disposition == forceRemoveWorktreeOnClose
		mu := svc.worktreeRemovalLock(created.WorktreeID)
		mu.Lock()
		defer mu.Unlock()
		defer svc.worktreeLifecycle.remove(created.WorktreePath)()
		verdict := svc.checkWorktreeRemovalEligibility(bgCtx(), result.WorkingDir, created.WorktreePath, ownedTabKey{})
		if verdict.refusal != "" || verdict.err != nil || verdict.otherLiveTabs {
			return
		}
		policy, err := svc.evaluateLiveWorktreeRemovalPolicy(bgCtx(), verdict.info, policyEvalOptions{
			hardBlocksOnly:    force,
			needStatusDetails: false,
		})
		if err != nil || policy.hardBlock != "" || (!force && len(policy.forceReasons) > 0) {
			return
		}
		wt, err := svc.createdWorktreeRecord(bgCtx(), *created)
		if err != nil {
			slog.Warn("read created worktree for confirmed removal failed", "error", err)
			return
		}
		defer svc.lockGitIndex(wt.RepoGitDir)()
		if created.createdIdentity == nil || created.destinationGuards.verify() != nil {
			return
		}
		identity, err := svc.captureWorktreeRemovalIdentityLocked(bgCtx(), wt, created.startup.key, created.createdIdentity)
		if err != nil {
			return
		}
		defer releaseRemovalIdentityBestEffort(identity)
		journal := &memoryWorktreeRemovalJournal{identity: identity, forceRemoval: force, acceptsAnyCommitLoss: force}
		if _, err := svc.removeWorktreeFromDiskRecordedLocked(bgCtx(), wt, journal, worktreeRemoveArgs(wt.WorktreePath, force), created.startup.key, checkNativeRemoval, created.destinationGuards); err != nil {
			slog.Warn("confirmed created-worktree removal failed", "worktree_path", created.WorktreePath, "error", err)
		}
	case keepWorktreeOnClose:
		// KEEP preserves Git artifacts.
	}
}

// rollbackGitModeAfterStartup applies the rollback policy for a startup that is
// ending without having handed its tab over.
//
// `raced` is closeDisposition's ok flag. A KEEP close and an ordinary failure
// both carry keepWorktreeOnClose, so the disposition alone cannot select the
// policy. An ordinary failure attempts guarded automatic cleanup. A close
// supplies the user's explicit worktree decision instead.
func (svc *Service) rollbackGitModeAfterStartup(result gitModeResult, disposition closeWorktreeDisposition, raced bool) {
	if !raced {
		svc.rollbackGitMode(result)
		return
	}
	svc.rollbackGitModeAfterClose(result, disposition)
}

func (svc *Service) rollbackGitMode(result gitModeResult) {
	if result.Rollback.CreatedBranch != nil {
		svc.rollbackCreatedBranch(*result.Rollback.CreatedBranch)
	}
	if result.Rollback.CreatedWorktree != nil {
		svc.rollbackCreatedWorktree(*result.Rollback.CreatedWorktree)
	}
}

func verifyAutomaticRollback(ctx context.Context, path string) error {
	// Rule out executable local Git filters before running `git status` so
	// automatic startup rollback never executes untrusted repository filters.
	if cfg, cfgErr := readLocalGitConfigRegexp(ctx, path, `^filter\..*\.(clean|process)$`); cfgErr != nil || len(cfg) > 0 {
		return errors.Join(errors.New("repository defines local Git filters or config is unreadable"), cfgErr)
	}
	// Git can remove ignored files without --force. Check them after inventory,
	// while skipping submodule status so submodule clean filters never execute.
	status, err := gitutil.Output(ctx, path, "status", "--porcelain", "--untracked-files=normal", "--ignored=matching", "--ignore-submodules=all")
	if err != nil || strings.TrimSpace(status) != "" {
		return errors.Join(errors.New("working-tree state is changed or unreadable"), err)
	}
	return nil
}

func (svc *Service) rollbackCreatedWorktree(r rollbackWorktree) {
	ctx := bgCtx()
	mutex := svc.worktreeRemovalLock(r.WorktreeID)
	mutex.Lock()
	defer mutex.Unlock()
	defer svc.worktreeLifecycle.remove(r.WorktreePath)()
	defer svc.lockGitIndex(r.RepoGitDir)()
	preserve := func(reason string, err error) {
		slog.Warn("automatic worktree rollback preserved its artifact", "worktree_path", r.WorktreePath, "reason", reason, "error", err)
	}
	if r.startup.preservesArtifact() {
		preserve("a lifecycle interruption owns the decision", nil)
		return
	}
	if r.createdIdentity == nil || r.destinationGuards.verify() != nil {
		preserve("unverified destination", nil)
		return
	}
	if r.initialBranchCommit == "" {
		preserve("initial commit evidence is missing", nil)
		return
	}
	if err := gitutil.ValidateBranchName(r.BranchName); err != nil {
		preserve("the created branch identity is invalid", err)
		return
	}
	verdict := svc.checkWorktreeRemovalEligibility(ctx, r.WorktreePath, r.WorktreePath, r.startup.key)
	if verdict.refusal != "" || verdict.err != nil || verdict.otherLiveTabs {
		preserve("the worktree is not exclusively eligible", verdict.err)
		return
	}
	info := verdict.info
	if info.CommonDir != r.RepoGitDir || info.BranchName != r.BranchName || info.HeadSHA != r.initialBranchCommit {
		preserve("repository, branch or commit changed after creation", nil)
		return
	}
	if _, err := svc.verifyFinalWorktreeContainment(ctx, r.WorktreePath, r.startup.key); err != nil {
		preserve("unverified containment", err)
		return
	}
	if reason, err := svc.worktreeRemovalBlockedReason(ctx, r.WorktreePath, info); err != nil || reason != "" {
		preserve("Git refuses worktree removal", err)
		return
	}
	wt, err := svc.createdWorktreeRecord(ctx, r)
	if err != nil {
		preserve("the tracking record changed or cannot be read", err)
		return
	}
	if err := r.destinationGuards.verify(); err != nil {
		preserve("destination changed", err)
		return
	}
	identity, err := svc.captureWorktreeRemovalIdentityLocked(ctx, wt, r.startup.key, r.createdIdentity)
	if err != nil {
		preserve("worktree identity cannot be captured", err)
		return
	}
	defer releaseRemovalIdentityBestEffort(identity)
	// The branch still points at the commit that LeapMux created it from, so its
	// deletion only restores the refs. The rollback needs no force for that, also
	// when no other ref holds the commit, as after a creation from a detached HEAD.
	journal := &memoryWorktreeRemovalJournal{identity: identity, acceptsAnyCommitLoss: true, checkpoint: &worktreeRemovalCheckpoint{
		WorktreeID: wt.ID, WorktreePath: wt.WorktreePath, RepoRoot: wt.RepoRoot, RepoGitDir: wt.RepoGitDir,
		Branch: r.BranchName, Commit: r.initialBranchCommit,
	}}
	// Automatic cleanup never authorizes Git to discard dirty or untracked
	// files. Native Git checks that refusal again at the actual removal.
	if r.startup.preservesArtifact() {
		preserve("a lifecycle interruption owns the decision", nil)
		return
	}
	if _, err := svc.removeWorktreeFromDiskRecordedLocked(ctx, wt, journal, worktreeRemoveArgs(wt.WorktreePath, false), r.startup.key, checkAutomaticRollback, r.destinationGuards); err != nil {
		preserve("native removal did not complete", err)
	}
}

func (svc *Service) createdWorktreeRecord(ctx context.Context, r rollbackWorktree) (db.Worktree, error) {
	if r.WorktreeID == "" {
		return db.Worktree{WorktreePath: r.WorktreePath, RepoRoot: r.RepoRoot, RepoGitDir: r.RepoGitDir, BranchName: r.BranchName}, nil
	}
	stored, err := svc.Queries.GetWorktreeByID(ctx, r.WorktreeID)
	if err != nil {
		return db.Worktree{}, err
	}
	if stored.DeletedAt.Valid || stored.WorktreePath != r.WorktreePath || stored.RepoGitDir != r.RepoGitDir {
		return db.Worktree{}, errors.New("the created worktree tracking identity changed")
	}
	return stored, nil
}

func (svc *Service) rollbackCreatedBranch(r rollbackBranch) {
	ctx := bgCtx()
	defer svc.lockGitIndex(r.RepoGitDir)()
	if err := gitutil.ValidateBranchName(r.CreatedBranch); err != nil {
		slog.Warn("branch rollback has an invalid branch identity; keeping git state", "error", err)
		return
	}
	current, err := queryGitPathInfo(ctx, r.WorkingDir)
	if err != nil || current.CommonDir != r.RepoGitDir {
		slog.Warn("branch rollback refused a changed or unreadable repository", "working_dir", r.WorkingDir, "error", err)
		return
	}
	if r.initialBranchCommit == "" {
		slog.Warn("branch rollback has no initial commit evidence; keeping git state", "branch", r.CreatedBranch)
		return
	}
	repository := gitutil.Repository{GitDir: r.RepoGitDir}
	reference := "refs/heads/" + r.CreatedBranch
	tip, err := repository.Output(ctx, "rev-parse", "--verify", reference+"^{commit}")
	if err != nil || strings.TrimSpace(tip) != r.initialBranchCommit {
		slog.Warn("branch changed after creation or cannot be read; keeping its checkout and ref", "branch", r.CreatedBranch, "error", err)
		return
	}
	// Preserve a later successful checkout. If restoration itself fails after
	// changing HEAD, owned-ref cleanup must still inspect whether deletion is safe.
	var restoreErr error
	if err := r.sourceGuards.verifySource(ctx, r.WorkingDir); err != nil {
		return
	}
	if current.BranchName == r.CreatedBranch {
		if r.OriginalDetached {
			restoreErr = gitutil.Run(ctx, r.WorkingDir, "checkout", "--detach", r.OriginalCommit)
		} else {
			restoreErr = gitutil.Run(ctx, r.WorkingDir, "checkout", r.OriginalBranch)
		}
		if restoreErr != nil {
			slog.Warn("failed to restore checkout before branch rollback", "working_dir", r.WorkingDir, "error", restoreErr)
		}
	}
	if err := r.sourceGuards.verifySource(ctx, r.WorkingDir); err != nil {
		return
	}
	if _, err := deleteUnusedBranchAtCommit(ctx, repository, r.CreatedBranch, r.initialBranchCommit, r.sourceGuards.verify); err != nil {
		slog.Warn("branch rollback cleanup did not complete", "branch", r.CreatedBranch, "error", err)
	}
}

// worktreeTabUserID returns the user_id a worktree_tabs row carries for a tab
// of this type. It is the single definition of that convention, shared by
// every by-tab read and delete so they cannot drift from what
// registerTabForWorktree / linkTabToWorktree wrote.
//
// FILE and IMAGE links carry the owning user because their tab ids are unique
// only within a user (worker_tab_payloads is keyed by (user_id, tab_id));
// AGENT/TERMINAL ids are globally unique, so their links carry "" and callers
// that only have an agent/terminal in hand need not know the user at all.
// Normalizing here -- rather than at each call site -- means passing the
// authenticated user for an AGENT close is harmless instead of a silent
// no-match.
// No `default:` case, so `exhaustive` (enabled in .golangci.yml) names this site
// when a tab kind is added. It has to: linkTabToWorktree writes the real owner
// for every payload-backed kind, and a new kind that silently fell to a default
// would read back "" -- GetWorktreeForTab then misses, and a requested
// WORKTREE_ACTION_REMOVE degrades to KEEP with nothing reported.
func worktreeTabUserID(tabType leapmuxv1.TabType, userID string) string {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, leapmuxv1.TabType_TAB_TYPE_BROWSER, leapmuxv1.TabType_TAB_TYPE_USAGE, leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS:
		return userID
	case leapmuxv1.TabType_TAB_TYPE_AGENT,
		leapmuxv1.TabType_TAB_TYPE_TERMINAL,
		leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
		return ""
	}
	return ""
}

// unregisterTabContext drops a tab's worktree association row. Worktree
// deletion itself is driven by the close handler when the caller
// passed WorktreeAction_REMOVE and no other tabs remain.
//
// userID is normalized through worktreeTabUserID, so AGENT/TERMINAL callers
// may pass either the authenticated user or "".
func (svc *Service) unregisterTabContext(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string) error {
	return svc.Queries.DeleteWorktreeTabsByTabID(ctx, db.DeleteWorktreeTabsByTabIDParams{TabType: tabType, TabID: tabID, UserID: worktreeTabUserID(tabType, userID)})
}

// removeTabFromWorktreeContext deletes only the association captured for this worktree.
func (svc *Service) removeTabFromWorktreeContext(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID, worktreeID string) error {
	if err := svc.Queries.RemoveWorktreeTab(ctx, db.RemoveWorktreeTabParams{
		WorktreeID: worktreeID,
		TabType:    tabType,
		TabID:      tabID,
		UserID:     worktreeTabUserID(tabType, userID),
	}); err != nil {
		slog.Warn("failed to remove worktree tab",
			"worktree_id", worktreeID, "tab_id", tabID, "error", err)
		return err
	}
	return nil
}

var errNotGitRepo = errors.New("path is not inside a git repository")

// notGitRepoErr retains the directory and any diagnostic from verified absence.
type notGitRepoErr struct {
	directory  string
	underlying error
}

func (n *notGitRepoErr) Error() string {
	if n == nil || n.underlying == nil {
		return errNotGitRepo.Error()
	}
	return errNotGitRepo.Error() + ": " + n.underlying.Error()
}

func (n *notGitRepoErr) Is(target error) bool {
	return target == errNotGitRepo
}

func (n *notGitRepoErr) Unwrap() error {
	if n == nil {
		return nil
	}
	return n.underlying
}

// errBranchCheckedOut marks the refusal of deleteUnusedBranchAtCommit for a
// branch that a worktree still has checked out. Its text completes the
// sentence "branch <name> ...".
var errBranchCheckedOut = errors.New("is still checked out in a worktree")

// The kept reasons of a removed worktree's branch, as WorktreeBranchCleanup
// reports them.
const (
	branchKeptCheckedOut = "Another worktree has this branch checked out."
	branchKeptMoved      = "The branch moved to another commit before the Worker could delete it."
	branchKeptGitFailed  = "Git could not delete the branch: "
)

const (
	branchKeptResumed       = "The Worker resumed cleanup after the worktree was gone."
	branchKeptUnconfirmed   = "Git did not confirm the removal of the worktree."
	branchStateUnknown      = "The Worker could not confirm the branch state."
	branchRepositoryChanged = "The repository changed. The Worker could not confirm the branch state."
)

// An empty tip proves absence only when the exact existence probe returned 2.
// Revision parsing can resolve a tag whose literal name is refs/heads/topic.
func readExactRemovalBranch(ctx context.Context, common *gitutil.DirectoryGuard, branch string) (string, error) {
	if err := gitutil.ValidateBranchName(branch); err != nil {
		return "", err
	}
	repo := gitutil.Repository{GitDir: common.Path()}
	read := func(args ...string) (string, error) {
		if err := common.Verify(); err != nil {
			return "", errSelectedWorktreeChanged
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		out, err := repo.Output(ctx, args...)
		if common.Verify() != nil {
			return "", errSelectedWorktreeChanged
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return out, err
	}
	ref := localBranchPrefix + branch
	out, err := read(exactBranchCommitArgs(ref)...)
	if err == nil {
		tip := strings.TrimSpace(out)
		if tip == "" {
			return "", errors.New("the branch tip from Git was empty")
		}
		return tip, nil
	}
	if nativeGitExit(err) == nil {
		return "", err
	}
	_, existsErr := read("show-ref", "--exists", "--", ref)
	if native := nativeGitExit(existsErr); native != nil && native.ExitCode() == 2 {
		return "", nil
	}
	return "", errors.Join(err, existsErr)
}

func observeRemovedWorktreeBranch(ctx context.Context, common *gitutil.DirectoryGuard, c worktreeRemovalCheckpoint, reason string) *leapmuxv1.WorktreeBranchCleanup {
	if c.Branch == "" || c.Commit == "" {
		return nil
	}
	if common == nil {
		var err error
		common, err = openRemovalCommon(c.RepoGitDir)
		if err != nil {
			return &leapmuxv1.WorktreeBranchCleanup{BranchName: c.Branch, KeptReason: branchStateUnknown + " The Worker did not attempt deletion."}
		}
		defer func() { _ = common.Close() }()
	}
	return removalBranchOutcome(ctx, common, c.Branch, c.Commit, reason)
}

func removalBranchOutcome(ctx context.Context, common *gitutil.DirectoryGuard, branch, commit, reason string) *leapmuxv1.WorktreeBranchCleanup {
	cleanup := &leapmuxv1.WorktreeBranchCleanup{BranchName: branch}
	tip, err := readExactRemovalBranch(ctx, common, branch)
	switch {
	case errors.Is(err, errSelectedWorktreeChanged):
		cleanup.KeptReason = branchRepositoryChanged
	case err != nil:
		cleanup.KeptReason = branchStateUnknown
		if strings.HasPrefix(reason, branchKeptGitFailed) {
			cleanup.KeptReason += " " + reason
		} else {
			cleanup.KeptReason += " The Worker did not attempt deletion."
		}
	case tip == "":
		cleanup.DeletedCommit = commit
	case tip != commit:
		cleanup.KeptReason = branchKeptMoved
	default:
		cleanup.KeptReason = reason
	}
	return cleanup
}

func deleteRemovedWorktreeBranch(ctx context.Context, common *gitutil.DirectoryGuard, branch, commit string, acceptsLoss func(commitLoss) bool) *leapmuxv1.WorktreeBranchCleanup {
	if branch == "" || commit == "" {
		return nil
	}
	repository := gitutil.Repository{GitDir: common.Path()}
	if err := common.Verify(); err != nil {
		return &leapmuxv1.WorktreeBranchCleanup{BranchName: branch, KeptReason: branchRepositoryChanged}
	}
	// Removing the directory and recording the result can take time.
	// Another ref may have stopped holding the commits since the review.
	loss, err := readCommitLoss(ctx, repository, branch, commit)
	if err != nil {
		return removalBranchOutcome(ctx, common, branch, commit, branchStateUnknown)
	}
	if loss != nil && !acceptsLoss(*loss) {
		return removalBranchOutcome(ctx, common, branch, commit, loss.String()+".")
	}
	deleted, err := deleteUnusedBranchAtCommit(ctx, repository, branch, commit, common.Verify)
	if deleted {
		if err != nil {
			slog.Warn("Git deleted the branch but could not finish configuration cleanup", "branch", branch, "error", err)
		}
		return &leapmuxv1.WorktreeBranchCleanup{BranchName: branch, DeletedCommit: commit}
	}
	if common.Verify() != nil {
		return &leapmuxv1.WorktreeBranchCleanup{BranchName: branch, KeptReason: branchRepositoryChanged}
	}
	if errors.Is(err, errBranchCheckedOut) {
		return &leapmuxv1.WorktreeBranchCleanup{BranchName: branch, KeptReason: branchKeptCheckedOut}
	}
	return removalBranchOutcome(ctx, common, branch, commit, branchKeptGitFailed+reviewedGitDiagnostic(err.Error()))
}

// A successful expected-value write is conclusive even if cleanup of the
// branch configuration later fails. Never clean up through a replacement.
func deleteUnusedBranchAtCommit(ctx context.Context, repository gitutil.Repository, branch, commit string, verify func() error) (bool, error) {
	if err := gitutil.ValidateBranchName(branch); err != nil {
		return false, err
	}
	if commit == "" {
		return false, errors.New("branch deletion requires an expected commit")
	}
	if err := verify(); err != nil {
		return false, err
	}
	inUse, err := repository.IsBranchInUse(ctx, branch)
	if check := verify(); check != nil {
		return false, check
	}
	if err != nil {
		return false, err
	}
	if inUse {
		return false, fmt.Errorf("branch %q %w", branch, errBranchCheckedOut)
	}
	if err := verify(); err != nil {
		return false, err
	}
	if err := repository.Run(ctx, "update-ref", "--no-deref", "-d", localBranchPrefix+branch, commit); err != nil {
		return false, err
	}
	if err := verify(); err != nil {
		return true, err
	}
	if err := repository.Run(ctx, "config", "--remove-section", "branch."+branch); err != nil {
		native := nativeGitExit(err)
		missing := "fatal: no such section: branch." + branch + "\n"
		if native == nil || native.ExitCode() != 128 || string(native.Stderr) != missing {
			return true, err
		}
	}
	return true, nil
}
