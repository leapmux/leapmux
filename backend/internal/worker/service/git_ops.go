package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/validate"
	"google.golang.org/grpc/codes"
)

const (
	defaultGitLogLimit = 20
	maxGitLogLimit     = 200
	// gitDiffProtoOverhead reserves headroom for GetGitDiffResponse protobuf
	// framing (tag + varint length + truncated bool + total_size varint) so a
	// budget-capped diff never trips channel MaxPayloadBudget after marshaling.
	gitDiffProtoOverhead = 64
)

func registerGitOpsHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitDiffProcedure, dispatchPlain, svc.handleGetGitDiff)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitLogProcedure, dispatchPlain, svc.handleGetGitLog)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGitCommitProcedure, dispatchTracked, svc.handleGitCommit)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, dispatchTracked, svc.handleCreateGitWorktree)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, dispatchTracked, svc.handleRemoveGitWorktree)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, dispatchTracked, svc.handleRemoveReviewedWorktree)
}

func sendGitReadError(sender channel.ResponseWriter, stderrStr string, err error) {
	msg := strings.TrimSpace(stderrStr)
	if msg == "" {
		msg = err.Error()
	}
	if native := nativeGitExit(err); native != nil && (native.ExitCode() == 128 || native.ExitCode() == 129) {
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "not a git repository") || strings.Contains(lower, "unknown revision") || strings.Contains(lower, "bad revision") {
			sendInvalidArgument(sender, msg)
			return
		}
	}
	sendInternalError(sender, msg)
}

func (svc *Service) handleGetGitDiff(ctx context.Context, _ channel.Caller, r *leapmuxv1.GetGitDiffRequest, sender channel.ResponseWriter) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	if r.GetLimit() < 0 {
		sendInvalidArgument(sender, "limit must not be negative")
		return
	}
	baseRef := gitutil.TrimRefPadding(r.GetBaseRef())
	if strings.HasPrefix(baseRef, "-") {
		sendInvalidArgument(sender, "base_ref must not start with '-'")
		return
	}
	filePaths := r.GetFilePaths()
	for _, fp := range filePaths {
		if strings.TrimSpace(fp) == "" {
			sendInvalidArgument(sender, "file_paths must not contain empty paths")
			return
		}
		if strings.HasPrefix(fp, "-") {
			sendInvalidArgument(sender, "file_paths must not start with '-'")
			return
		}
	}

	maxDiffBytes := max(svc.payloadBudget(sender)-gitDiffProtoOverhead, 0)
	limit := min(svc.readLimit(r.GetLimit(), sender), maxDiffBytes)
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()

	var args []string
	if r.GetStaged() {
		args = append(args, "--cached")
	}
	switch {
	case baseRef == "":
	case r.GetExactBase():
		args = append(args, baseRef)
	default:
		base, err := resolveMergeBase(ctx, dirPath, baseRef)
		if err != nil {
			sendStatusError(sender, err)
			return
		}
		args = append(args, base.oid)
	}
	args = append(args, "--")
	args = append(args, filePaths...)

	limited := &limitedByteCounter{limit: limit}
	stderr, err := gitutil.DiffToWriter(ctx, dirPath, limited, args...)
	if err != nil {
		sendGitReadError(sender, string(stderr), err)
		return
	}
	diffText, truncated := sanitizeUTF8TruncatedWithinBudget(limited.buf.Bytes(), limited.total > limit, maxDiffBytes)
	sendProtoResponse(sender, &leapmuxv1.GetGitDiffResponse{
		Diff:      diffText,
		Truncated: truncated,
		TotalSize: limited.total,
	})
}

// sanitizeUTF8Truncated trims an incomplete trailing UTF-8 sequence when b was
// cut mid-rune, then replaces any remaining non-UTF-8 bytes so proto3 string
// marshaling never fails. It inspects only the trailing utf8.UTFMax bytes so
// invalid bytes earlier in b never strip valid trailing runes.
func sanitizeUTF8Truncated(b []byte, truncated bool) string {
	if truncated && len(b) > 0 {
		// Walk back across up to utf8.UTFMax-1 continuation bytes to the start
		// of the final rune, and drop it only if the trailing sequence is incomplete.
		start := len(b) - 1
		for steps := 0; start > 0 && steps < utf8.UTFMax-1 && !utf8.RuneStart(b[start]); steps++ {
			start--
		}
		if utf8.RuneStart(b[start]) && !utf8.FullRune(b[start:]) {
			b = b[:start]
		}
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// sanitizeUTF8TruncatedWithinBudget sanitizes b and ensures the resulting UTF-8
// string fits within maxBytes (accounting for invalid-byte -> 3-byte U+FFFD
// expansion) without splitting a multi-byte rune.
func sanitizeUTF8TruncatedWithinBudget(b []byte, truncated bool, maxBytes int64) (string, bool) {
	s := sanitizeUTF8Truncated(b, truncated)
	if maxBytes >= 0 && int64(len(s)) > maxBytes {
		cut := int(maxBytes)
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
		truncated = true
	}
	return s, truncated
}

// limitedByteCounter keeps at most limit bytes while counting total bytes written.
type limitedByteCounter struct {
	limit int64
	total int64
	buf   bytes.Buffer
}

func (l *limitedByteCounter) Write(p []byte) (int, error) {
	l.total += int64(len(p))
	rem := l.limit - int64(l.buf.Len())
	if rem > 0 {
		if int64(len(p)) <= rem {
			l.buf.Write(p)
		} else {
			l.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (svc *Service) handleGetGitLog(ctx context.Context, _ channel.Caller, r *leapmuxv1.GetGitLogRequest, sender channel.ResponseWriter) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	limit, err := resolveSearchLimit(r.GetLimit(), defaultGitLogLimit, maxGitLogLimit)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	ref := gitutil.TrimRefPadding(r.GetRef())
	if strings.HasPrefix(ref, "-") {
		sendInvalidArgument(sender, "ref must not start with '-'")
		return
	}

	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()

	args := []string{
		"log",
		fmt.Sprintf("-n%d", limit),
		"--format=%H%x1f%h%x1f%an%x1f%ae%x1f%aI%x1f%s%x1e",
	}
	if ref != "" {
		args = append(args, ref)
	}
	args = append(args, "--")

	stdout, stderr, err := gitutil.Capture(ctx, dirPath, args...)
	if err != nil {
		if native := nativeGitExit(err); native != nil && native.ExitCode() == 128 &&
			strings.Contains(strings.ToLower(strings.TrimSpace(string(stderr))), "does not have any commits yet") {
			sendProtoResponse(sender, &leapmuxv1.GetGitLogResponse{})
			return
		}
		sendGitReadError(sender, string(stderr), err)
		return
	}

	var commits []*leapmuxv1.GitCommitEntry
	for rec := range strings.SplitSeq(string(stdout), "\x1e") {
		rec = strings.Trim(rec, "\r\n")
		if rec == "" {
			continue
		}
		fields := strings.SplitN(rec, "\x1f", 6)
		if len(fields) < 6 {
			continue
		}
		commits = append(commits, &leapmuxv1.GitCommitEntry{
			Hash:        fields[0],
			ShortHash:   fields[1],
			AuthorName:  strings.ToValidUTF8(fields[2], "\uFFFD"),
			AuthorEmail: strings.ToValidUTF8(fields[3], "\uFFFD"),
			AuthoredAt:  fields[4],
			Subject:     strings.ToValidUTF8(fields[5], "\uFFFD"),
		})
	}
	sendProtoResponse(sender, &leapmuxv1.GetGitLogResponse{Commits: commits})
}

func (svc *Service) handleGitCommit(_ context.Context, _ channel.Caller, r *leapmuxv1.GitCommitRequest, sender channel.ResponseWriter) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	message := strings.TrimSpace(r.GetMessage())
	if message == "" {
		sendInvalidArgument(sender, "commit message is required")
		return
	}

	ctx, cancel := context.WithTimeout(bgCtx(), branchMutationTimeout)
	defer cancel()

	var resp leapmuxv1.GitCommitResponse
	err = svc.withRepoIndexLockForDir(ctx, dirPath, func(_ *gitPathInfo) error {
		if r.GetStageAll() {
			if err := runGitCommand(ctx, dirPath, nil, "add", "-A"); err != nil {
				return err
			}
		}
		if err := runGitCommand(ctx, dirPath, strings.NewReader(message+"\n"), "commit", "-F", "-"); err != nil {
			return err
		}
		out, err := gitutil.Output(ctx, dirPath, "log", "-1", "--format=%H%x1f%s")
		if err != nil {
			return fmt.Errorf("read created commit: %w", err)
		}
		parts := strings.SplitN(strings.TrimSpace(out), "\x1f", 2)
		if len(parts) == 2 {
			resp.Hash = parts[0]
			resp.Subject = strings.ToValidUTF8(parts[1], "\uFFFD")
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, gitutil.ErrInvalidArgument) || errors.Is(err, errNotGitRepo) {
			sendInvalidArgument(sender, err.Error())
			return
		}
		if native := nativeGitExit(err); native != nil && (native.ExitCode() == 1 || native.ExitCode() == 128) &&
			isGitCommitPreconditionError(strings.ToLower(err.Error())) {
			sendFailedPrecondition(sender, err.Error())
			return
		}
		sendInternalError(sender, err.Error())
		return
	}
	if svc.GitRepos != nil {
		svc.GitRepos.TriggerRefresh(dirPath)
	}
	sendProtoResponse(sender, &resp)
}

func isGitCommitPreconditionError(lower string) bool {
	for _, needle := range []string{
		"nothing to commit",
		"no changes added to commit",
		"nothing added to commit",
		"unmerged",
		"unresolved conflict",
		"author identity unknown",
		"please tell me who you are",
		"cannot do a partial commit during a merge",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

type gitCommandOutputError struct {
	msg string
	err error
}

func (e *gitCommandOutputError) Error() string { return e.msg }
func (e *gitCommandOutputError) Unwrap() error { return e.err }

func runGitCommand(ctx context.Context, dir string, stdin io.Reader, args ...string) error {
	combined, err := gitutil.RunCombinedWithStdin(ctx, dir, stdin, args...)
	if err != nil {
		msg := strings.TrimSpace(string(combined))
		if msg != "" {
			return &gitCommandOutputError{msg: msg, err: err}
		}
		return err
	}
	return nil
}

func (svc *Service) handleCreateGitWorktree(_ context.Context, _ channel.Caller, r *leapmuxv1.CreateGitWorktreeRequest, sender channel.ResponseWriter) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	branch := gitutil.TrimRefPadding(r.GetBranch())
	if branch == "" {
		sendInvalidArgument(sender, "branch is required")
		return
	}
	baseBranch := gitutil.TrimRefPadding(r.GetBaseBranch())
	if strings.HasPrefix(baseBranch, "-") {
		sendInvalidArgument(sender, "base_branch must not start with '-'")
		return
	}

	var explicitPath string
	if raw := r.GetWorktreePath(); raw != "" {
		explicitPath, err = validate.ResolveLiteralPath(raw, svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}
	}

	ctx, cancel := context.WithTimeout(bgCtx(), branchMutationTimeout)
	defer cancel()

	source, destination := &directoryGuards{}, &directoryGuards{}
	defer source.close()
	defer destination.close()
	plan, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
		sourceGuards:    source,
		workingDir:      dirPath,
		branch:          branch,
		baseBranch:      baseBranch,
		explicitPath:    explicitPath,
		allowBaseCommit: true,
	})
	if err != nil {
		if errors.Is(err, errWorktreePathExists) {
			sendFailedPrecondition(sender, err.Error())
			return
		}
		sendValidationError(sender, err)
		return
	}

	plan.destinationGuards = destination
	res, err := svc.executeCreateWorktree(ctx, plan)
	if err != nil {
		if res.Rollback.CreatedWorktree != nil {
			svc.rollbackGitMode(res)
		}
		sendInternalError(sender, err.Error())
		return
	}
	if svc.GitRepos != nil {
		svc.GitRepos.TriggerDirs([]string{dirPath, res.WorkingDir})
	}
	sendProtoResponse(sender, &leapmuxv1.CreateGitWorktreeResponse{
		WorktreePath: res.WorkingDir,
		Branch:       branch,
		RepoRoot:     res.RepoRoot,
	})
}

// handleRemoveReviewedWorktree removes a checkout that InspectBranchDeletion or
// InspectTabsClose reviewed. The removal runs on bgCtx, so a caller that
// disconnects does not end it.
func (svc *Service) handleRemoveReviewedWorktree(_ context.Context, caller channel.Caller, r *leapmuxv1.RemoveReviewedWorktreeRequest, sender channel.ResponseWriter) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	sendProtoResponse(sender, svc.removeReviewedWorktree(bgCtx(), caller, r, dirPath))
}

// handleRemoveGitWorktree removes the worktree on bgCtx, so a caller that disconnects does not end it.
func (svc *Service) handleRemoveGitWorktree(_ context.Context, _ channel.Caller, r *leapmuxv1.RemoveGitWorktreeRequest, sender channel.ResponseWriter) {
	response, err := svc.removeGitWorktree(bgCtx(), r)
	if err != nil {
		sendStatusError(sender, err)
		return
	}
	sendProtoResponse(sender, response)
}

// removeGitWorktree removes the linked worktree of a request (see removeLinkedWorktree).
func (svc *Service) removeGitWorktree(ctx context.Context, r *leapmuxv1.RemoveGitWorktreeRequest) (*leapmuxv1.RemoveGitWorktreeResponse, error) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		return nil, &rpcStatusError{code: codes.PermissionDenied, message: "access denied", cause: err}
	}
	return svc.removeLinkedWorktree(ctx, worktreeRemoval{path: dirPath, force: r.GetForce(), keepBranch: r.GetKeepBranch()})
}

// worktreeRemoval is one removal of a linked worktree.
type worktreeRemoval struct {
	path string
	// force removes the worktree although work goes with it. keepBranch keeps its branch.
	force, keepBranch bool
	// checkTarget refuses a worktree that is not the one that the caller means, because the path can hold another one
	// now. It runs before everything else, and again directly before the removal, under the index lock. Nil accepts the
	// worktree at the path.
	checkTarget func(*gitPathInfo) error
	// dropIgnoredCheckouts removes the checkouts in ignored folders also without force (see checkoutsWithOwnWork).
	dropIgnoredCheckouts bool
	// trash is a free path beside the worktree, for a removal that nobody waits for. The worktree then moves there in one
	// step, and Git forgets it. The caller deletes the files, also after an error (see finishWorktree). So the deletion
	// of many files holds no lock, and a stop in the middle leaves no worktree with missing files. Empty lets Git delete
	// the files.
	trash string
}

// keepsCommits reports whether the commits of the worktree stay with its branch. A detached HEAD has no branch to keep.
func (r worktreeRemoval) keepsCommits(info *gitPathInfo) bool {
	return r.keepBranch && info.BranchName != ""
}

// removeLinkedWorktree removes a linked worktree, and its branch unless the caller keeps the branch.
//
// An error without a status is a failure of Git or of the database, and it can pass. The cause of a refusal
// says what lifts it: *folderInUseError passes with time, and *worktreeForceRequiredError needs force. Every
// other refusal stays until the caller or the worktree changes.
func (svc *Service) removeLinkedWorktree(ctx context.Context, r worktreeRemoval) (*leapmuxv1.RemoveGitWorktreeResponse, error) {
	dirPath, checkTarget := r.path, r.checkTarget
	if checkTarget == nil {
		checkTarget = func(*gitPathInfo) error { return nil }
	}
	ctx, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	defer cancel()

	info, err := queryGitPathInfo(ctx, dirPath)
	if err != nil {
		if errors.Is(err, errNotGitRepo) {
			return nil, &rpcStatusError{code: codes.InvalidArgument, message: fmt.Sprintf("%s is not inside a git repository", dirPath), cause: err}
		}
		return nil, err
	}
	if !info.IsWorktree {
		return nil, withStatus(codes.InvalidArgument, errors.New("cannot remove the main git working tree; pass a linked worktree path"))
	}
	if err := checkTarget(info); err != nil {
		return nil, err
	}

	// Capture the canonical path BEFORE deletion so DB tracking cleanup matches
	// even through symlinked roots (e.g. macOS /var -> /private/var).
	paths, err := verifiedWorktreePaths(info)
	if err != nil {
		return nil, withStatus(codes.FailedPrecondition, err)
	}
	canonicalPath := paths.Path
	guards, err := guardDirectories(paths.Path, paths.GitDir, paths.CommonDir)
	if err != nil {
		return nil, withStatus(codes.FailedPrecondition, err)
	}
	defer guards.close()
	common, err := openRemovalCommon(info.CommonDir)
	if err != nil {
		return nil, withStatus(codes.FailedPrecondition, err)
	}
	defer func() { _ = common.Close() }()

	// Serialize against concurrent tab admission and verify no live tab uses
	// this worktree while holding the removal write lock.
	unlock := svc.worktreeLifecycle.remove(canonicalPath)
	defer unlock()

	_, statErr := os.Lstat(canonicalPath)
	if !errors.Is(statErr, os.ErrNotExist) {
		if err := guards.verify(); err != nil {
			return nil, withStatus(codes.FailedPrecondition, err)
		}
		if err := svc.checkWorktreeUnused(ctx, canonicalPath); err != nil {
			return nil, err
		}

		// Run the read-only containment walk and removal policy check before
		// taking the repository-wide index lock so large working trees do not block
		// concurrent Git operations across sibling worktrees.
		if err := svc.checkWorktreeRemovable(ctx, info, r); err != nil {
			return nil, err
		}
	}

	response := &leapmuxv1.RemoveGitWorktreeResponse{}
	// Hold the index lock from the live check through branch cleanup to
	// serialize these steps with other LeapMux Git mutations.
	if err := svc.withGitIndexLock(info.CommonDir, func() error {
		wt := db.Worktree{WorktreePath: paths.Path, RepoRoot: info.RepoRoot, RepoGitDir: paths.CommonDir}
		if svc.confirmWorktreeAbsent(ctx, wt, common) {
			return nil
		}
		if err := guards.verify(); err != nil {
			return withStatus(codes.FailedPrecondition, errSelectedWorktreeChanged)
		}
		liveInfo, probeErr := queryGitPathInfo(ctx, info.TopLevel)
		if probeErr != nil {
			return probeErr
		}
		current, err := verifiedWorktreePaths(liveInfo)
		if err != nil || paths != current {
			return withStatus(codes.FailedPrecondition, errSelectedWorktreeChanged)
		}
		if lockReason, lockErr := svc.worktreeRemovalBlockedReason(ctx, liveInfo.TopLevel, liveInfo); lockErr != nil {
			return lockErr
		} else if lockReason != "" {
			return withStatus(codes.FailedPrecondition, errors.New(lockReason))
		}
		if _, err := svc.verifyFinalWorktreeContainment(ctx, paths.Path, ownedTabKey{}); err != nil {
			return withStatus(codes.FailedPrecondition, err)
		}
		readUnchanged := func() (*gitPathInfo, error) {
			now, err := queryGitPathInfo(ctx, paths.Path)
			if err != nil {
				return nil, err
			}
			nowPaths, err := verifiedWorktreePaths(now)
			if err != nil || nowPaths != paths || now.BranchName != liveInfo.BranchName || now.HeadSHA != liveInfo.HeadSHA {
				return nil, withStatus(codes.FailedPrecondition, errSelectedWorktreeChanged)
			}
			return now, nil
		}
		// The inventory can wait on external processes. Recheck the attachment
		// and tip before deciding which commits this operation could remove.
		finalInfo, err := readUnchanged()
		if err != nil {
			return err
		}
		repository := gitutil.Repository{GitDir: finalInfo.CommonDir}
		if !r.force && !r.keepsCommits(finalInfo) {
			loss, lossErr := readCommitLoss(ctx, repository, finalInfo.BranchName, finalInfo.HeadSHA)
			if lossErr != nil {
				return lossErr
			}
			if loss != nil {
				return needsForce(&worktreeForceRequiredError{[]worktreeForceReason{{kind: worktreeForceReasonCommitLoss, loss: *loss}}})
			}
		}

		lastCheck := func() error {
			info, err := readUnchanged()
			if err != nil {
				return err
			}
			if err := checkTarget(info); err != nil {
				return err
			}
			if err := errors.Join(common.Verify(), guards.verify()); err != nil {
				return withStatus(codes.FailedPrecondition, err)
			}
			return nil
		}
		if err := svc.stopSideChatsIn(ctx, paths.Path, lastCheck); err != nil {
			return err
		}
		if r.trash != "" {
			if err := moveWorktreeAway(ctx, finalInfo.TopLevel, r); err != nil {
				return err
			}
		}
		if removeErr := repository.Run(ctx, worktreeRemoveArgs(finalInfo.TopLevel, r.force)...); removeErr != nil {
			if !svc.confirmWorktreeAbsent(ctx, wt, common) {
				if native := nativeGitExit(removeErr); native != nil && native.ExitCode() == 128 {
					lower := strings.ToLower(string(native.Stderr))
					if strings.Contains(lower, "contains modified or untracked files") ||
						strings.Contains(lower, "working trees containing submodules") {
						return withStatus(codes.FailedPrecondition, removeErr)
					}
				}
				return removeErr
			}
			if finalInfo.BranchName == "" {
				response.DetachedHeadCommit = finalInfo.HeadSHA
			} else if !r.keepBranch {
				response.BranchCleanup = observeRemovedWorktreeBranch(ctx, common, worktreeRemovalCheckpoint{Branch: finalInfo.BranchName, Commit: finalInfo.HeadSHA}, branchKeptUnconfirmed)
			}
			return nil
		}

		if err := svc.retireRemovedCheckoutTracking(ctx, finalInfo); err != nil {
			slog.Warn("The Worker could not retire worktree tracking.", "path", canonicalPath, "error", err)
		}

		// The deletion uses the commit that the removal read, so a branch that
		// moved stays. A kept branch is reported, not a failed RPC.
		if finalInfo.BranchName == "" {
			response.DetachedHeadCommit = finalInfo.HeadSHA
		} else if !r.keepBranch {
			response.BranchCleanup = deleteRemovedWorktreeBranch(ctx, common, finalInfo.BranchName, finalInfo.HeadSHA, func(commitLoss) bool { return r.force })
		}
		return nil
	}); err != nil {
		return nil, err
	}

	if svc.Search != nil {
		svc.Search.ForgetCodeRoot(context.WithoutCancel(ctx), canonicalPath)
	}
	if svc.GitRepos != nil {
		// Probe both the deleted worktree dir (evicting its cached entry) and
		// the surviving repository root (refreshing its worktree status).
		svc.GitRepos.TriggerDirs([]string{dirPath, info.RepoRoot})
	}
	return response, nil
}

// checkWorktreeRemovable refuses the removal of a worktree that something keeps in place, such as a lock of Git, or that
// loses work without a force. It changes nothing.
func (svc *Service) checkWorktreeRemovable(ctx context.Context, info *gitPathInfo, r worktreeRemoval) error {
	policy, err := svc.evaluateLiveWorktreeRemovalPolicy(ctx, info, policyEvalOptions{
		hardBlocksOnly:    r.force,
		needStatusDetails: false,
		skipCommitLoss:    r.keepsCommits(info),

		dropIgnoredCheckouts: r.dropIgnoredCheckouts,
	})
	if err != nil {
		return err
	}
	if policy.hardBlock != "" {
		return withStatus(codes.FailedPrecondition, errors.New(policy.hardBlock))
	}
	if !r.force && len(policy.forceReasons) > 0 {
		return needsForce(&worktreeForceRequiredError{policy.forceReasons})
	}
	return nil
}

// moveWorktreeAway moves a worktree to its trash. "git worktree remove" does not look at the files of a worktree that is
// not at its path, so this makes the same check before.
func moveWorktreeAway(ctx context.Context, path string, r worktreeRemoval) error {
	if !r.force {
		status, err := gitutil.Bytes(ctx, path, "status", "--porcelain", "-z", "--untracked-files=normal", "--ignore-submodules=none")
		if err != nil {
			return err
		}
		if len(status) > 0 {
			return needsForce(&worktreeForceRequiredError{[]worktreeForceReason{{kind: worktreeForceReasonUncommittedChanges}}})
		}
	}
	return os.Rename(path, r.trash)
}

// checkWorktreeUnused refuses the removal of a worktree that a tab uses or still leaves. The
// caller holds the exclusive lock of the worktree.
func (svc *Service) checkWorktreeUnused(ctx context.Context, canonicalPath string) error {
	inUse := func(message string) error {
		return withStatus(codes.FailedPrecondition, &folderInUseError{message})
	}
	usage, err := svc.liveWorktreeUsage(ctx, canonicalPath)
	switch {
	case err != nil:
		return fmt.Errorf("check live tabs in worktree: %w", err)
	case usage.secondaryOnly > 0:
		return inUse(secondaryCheckoutBlock)
	case usage.primary > 0:
		return inUse(fmt.Sprintf("cannot remove worktree %s: %d live tab(s) still use it; close those tabs first", canonicalPath, usage.primary))
	}
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return err
	}
	usage, err = classifyWorktreeUsers(retiring, canonicalPath)
	if err != nil {
		return err
	}
	if usage.primary > 0 || usage.secondaryOnly > 0 {
		return inUse("a tab in this worktree is still stopping")
	}
	return nil
}

// worktreeForceRequiredError refuses a removal that loses work, because the caller does not set force.
type worktreeForceRequiredError struct{ reasons []worktreeForceReason }

func (e *worktreeForceRequiredError) Error() string { return worktreeRemoveForceMessage(e.reasons) }

// worktreeRemoveForceMessage refuses `worktree remove` for reasons, and states
// the flags that allow it.
func worktreeRemoveForceMessage(reasons []worktreeForceReason) string {
	message := formatForceRemovalRequired(reasons) + ". Pass --force to remove it anyway"
	loss := commitLossIn(reasons)
	switch {
	case loss == nil || loss.branch == "":
		return message
	case len(reasons) == 1:
		return message + ", or --keep-branch to keep the branch"
	default:
		return message + ". Add --keep-branch to keep the branch"
	}
}

type worktreeTabUsage struct {
	primary       int
	secondaryOnly int
}

// liveWorktreeUsage classifies live tabs using canonicalTop into primary
// occupants and secondary-only additional-directory users.
func (svc *Service) liveWorktreeUsage(ctx context.Context, canonicalTop string) (worktreeTabUsage, error) {
	if svc.Queries == nil {
		return worktreeTabUsage{}, nil
	}
	top, err := canonicalGitDirectory(canonicalTop)
	if err != nil {
		return worktreeTabUsage{}, err
	}
	tabs, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return worktreeTabUsage{}, err
	}
	return classifyWorktreeUsers(tabs, top)
}

func classifyWorktreeUsers(tabs []liveWorktreeTab, top string) (worktreeTabUsage, error) {
	dirs, err := worktreeReferenceDirs(tabs)
	if err != nil {
		return worktreeTabUsage{}, err
	}
	observed, err := observeWorktreeContainment(bgCtx(), top, dirs, nil)
	if err := errors.Join(err, observed.blocked); err != nil {
		return worktreeTabUsage{}, err
	}
	matched := observed.matched
	primary := make(map[ownedTabKey]bool)
	secondary := make(map[ownedTabKey]bool)
	for _, tab := range tabs {
		if !tab.touchesCheckout(matched) {
			continue
		}
		if tab.secondaryOnly(matched) {
			secondary[tab.key] = true
		} else {
			primary[tab.key] = true
		}
	}
	secondaryOnly := 0
	for key := range secondary {
		if !primary[key] {
			secondaryOnly++
		}
	}
	return worktreeTabUsage{
		primary:       len(primary),
		secondaryOnly: secondaryOnly,
	}, nil
}
