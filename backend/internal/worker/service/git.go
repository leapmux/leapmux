package service

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// gitFileStatusProbe holds the repository summary implementation for
// GetGitFileStatus. Package tests may swap gitFileStatusProbe.status.
var gitFileStatusProbe = struct {
	status func(context.Context, string) *leapmuxv1.GitRepoStatus
}{
	status: gitutil.GetWorktreeStatusSummary,
}

// pushBranchTimeout caps the worker-side git push (and its preceding
// `add` / `commit -m WIP`) so a credential helper, hung SSH passphrase
// prompt, or unreachable remote can't leak a git subprocess after the
// frontend has already given up (frontend RPC deadline is ~10s by
// default). 60s leaves margin for slow remotes while still being short
// enough that a hung helper bites cleanly.
const pushBranchTimeout = 60 * time.Second

// branchMutationTimeout limits local-only branch-mutation subprocesses
// (`git checkout`, `git checkout -b`, `git branch -D`) so a stuck hook
// or held lockfile can't leak past the frontend's RPC deadline. These
// don't hit the network, so 30s is plenty.
const branchMutationTimeout = 30 * time.Second

// gitReadTimeout limits read-only git probes (rev-parse, for-each-ref,
// worktree list, diff stats, push status) used by dialog-open handlers.
// Belt-and-braces with the inbound RPC ctx (now plumbed through the
// dispatcher): a client disconnect cancels the subprocess via ctx, and
// a wedged probe on a still-open channel hits the timeout. 30s is
// enough headroom for slow first probes on large repos while still
// bounding the worst case.
const gitReadTimeout = 30 * time.Second

// gitBlobWaitDelay is the longest time that readGitBlobRange waits, after it kills
// `git cat-file`, for a process that still holds its pipes, such as a child of
// git that hangs. Wait then closes the pipes and returns. The read has its
// result by then, so an early close loses nothing that it answers.
const gitBlobWaitDelay = time.Second

// wipCommitMessage is the placeholder commit message used to sweep up
// uncommitted changes before `pushBranch` runs `git push`. Centralised so
// tests and future call sites grep for the same string.
const wipCommitMessage = "WIP"

// runBranchMutation runs a local-only branch-mutation subprocess under
// branchMutationTimeout and maps the result to an RPC response. On
// success, `success` is sent back via sendProtoResponse. Anything
// wrapping gitutil.ErrInvalidArgument (including gitutil.BranchNameError
// via its Unwrap) becomes InvalidArgument; everything else becomes
// Internal.
//
// `parent` MUST be a detached background ctx (typically bgCtx()), NOT
// the inbound RPC ctx. A client disconnect mid-mutation would SIGKILL
// `git checkout` / `git branch -D` halfway through and leave the
// working tree on an inconsistent state (half-moved HEAD, dangling
// branch ref). The 30s branchMutationTimeout applied here is the only
// bound; callers detach the parent on purpose so the mutation runs to
// completion or its own timeout, regardless of client liveness.
//
// Use runBranchMutationCustom when the operation chains multiple git
// subprocesses (e.g. deleteBranchInDir's checkout + branch -D pair):
// sharing branchMutationTimeout across both phases lets the first one
// drain the budget and leave the second with no time to run.
func runBranchMutation(parent context.Context, sender channel.ResponseWriter, success proto.Message, fn func(ctx context.Context) error) {
	runBranchMutationCustom(parent, branchMutationTimeout, sender, success, fn)
}

// runBranchMutationCustom is runBranchMutation with a caller-supplied
// outer timeout. Multi-phase mutations pass a budget large enough that
// each phase can apply its own per-subprocess timeout internally
// without being starved by sibling phases.
func runBranchMutationCustom(parent context.Context, timeout time.Duration, sender channel.ResponseWriter, success proto.Message, fn func(ctx context.Context) error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := fn(ctx); err != nil {
		if errors.Is(err, gitutil.ErrInvalidArgument) {
			sendInvalidArgument(sender, err.Error())
		} else {
			sendInternalError(sender, err.Error())
		}
		return
	}
	sendProtoResponse(sender, success)
}

// errGitBlobNotFound reports that a spec names no blob: the path does not
// exist at the ref, or it names a directory.
var errGitBlobNotFound = errors.New("no file at the ref")
var errGitBlobChanged = errors.New("the selected git file changed")
var errGitBlobOffset = errors.New("offset exceeds the git file length")

// gitBlob holds the requested range and the identity of the complete blob.
type gitBlob struct {
	// content holds at most the limit that the read was given.
	content []byte
	// totalSize is the size of the whole blob.
	totalSize int64
	oid       string
}

type gitBlobRange struct {
	limit       int64
	offset      int64
	expectedOID string
}

// readGitBlobRange reads the requested portion and the size of the blob that
// spec identifies. It returns errGitBlobNotFound when spec gives no blob.
//
// The read resolves spec to an object ID, so the size and content come from
// one object even when the ref or index changes between Git commands. It sends
// that ID to `git cat-file --batch`, which reads one name per line. A path can
// contain a newline. The reader allocates only enough bytes for the range.
func readGitBlobRange(ctx context.Context, repoRoot, spec string, req gitBlobRange) (gitBlob, error) {
	oid, err := gitutil.Output(ctx, repoRoot, "--no-replace-objects", "rev-parse", "--verify", "--quiet", spec)
	if err != nil {
		// `--verify --quiet` exits with 1, and prints nothing, for a name that
		// resolves to no object. Every other failure is an error of the read.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			if req.expectedOID != "" {
				return gitBlob{}, errGitBlobChanged
			}
			return gitBlob{}, errGitBlobNotFound
		}
		return gitBlob{}, fmt.Errorf("resolve %s: %w", spec, err)
	}
	oid = strings.TrimSpace(oid)
	if req.expectedOID != "" && req.expectedOID != oid {
		return gitBlob{}, errGitBlobChanged
	}

	// Cancelling readCtx kills git, which may still be writing the rest of a
	// blob that the read does not need.
	readCtx, stopRead := context.WithCancel(ctx)
	defer stopRead()
	cmd := gitutil.NewGitCmd(readCtx, "-C", repoRoot, "--no-replace-objects", "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(oid + "\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = gitBlobWaitDelay
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return gitBlob{}, fmt.Errorf("pipe the output of git cat-file: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return gitBlob{}, fmt.Errorf("start git cat-file: %w", err)
	}
	blob, readErr := readBatchBlobRange(stdout, req)
	// The kill alone does not end every process that holds the pipes. On
	// Windows, the git on PATH is a launcher that runs the real git as a child
	// process, and the kill ends the launcher only. The real git keeps stderr
	// open while it waits to write the rest of the blob, so Wait, which closes
	// this pipe only after stderr ends, would never return. Closing the pipe
	// first fails that write, and the real git exits.
	_ = stdout.Close()
	stopRead()
	// The kill above ends git with an error that says nothing about the bytes
	// already read, so the result of Wait matters only when the read failed.
	waitErr := cmd.Wait()
	if readErr == nil || errors.Is(readErr, errGitBlobNotFound) || errors.Is(readErr, errGitBlobOffset) || errors.Is(readErr, errGitBlobChanged) {
		return blob, readErr
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return gitBlob{}, fmt.Errorf("%w: %s", readErr, msg)
	}
	if waitErr != nil {
		return gitBlob{}, fmt.Errorf("%w: %w", readErr, waitErr)
	}
	return gitBlob{}, readErr
}

// readBatchBlobRange reads the header from `git cat-file --batch`, skips to the
// requested offset and reads the selected bytes. A limit of zero skips the
// content read. A missing object or a tree returns errGitBlobNotFound unless
// the request requires a particular object ID and the object changed.
func readBatchBlobRange(r io.Reader, req gitBlobRange) (gitBlob, error) {
	br := bufio.NewReader(r)
	header, err := br.ReadString('\n')
	if err != nil {
		return gitBlob{}, fmt.Errorf("read the header of git cat-file: %w", err)
	}
	fields := strings.Fields(header)
	switch {
	case len(fields) == 2 && (fields[1] == "missing" || fields[1] == "ambiguous"):
		if req.expectedOID != "" {
			return gitBlob{}, errGitBlobChanged
		}
		return gitBlob{}, errGitBlobNotFound
	case len(fields) != 3:
		return gitBlob{}, fmt.Errorf("unexpected header of git cat-file: %q", strings.TrimSpace(header))
	case fields[1] != "blob":
		return gitBlob{}, errGitBlobNotFound
	case req.expectedOID != "" && fields[0] != req.expectedOID:
		return gitBlob{}, errGitBlobChanged
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return gitBlob{}, fmt.Errorf("unexpected size in the header of git cat-file: %q", fields[2])
	}
	if req.offset < 0 || req.offset > size {
		return gitBlob{}, errGitBlobOffset
	}
	blob := gitBlob{totalSize: size, oid: fields[0]}
	count := min(size-req.offset, max(req.limit, 0))
	if count == 0 {
		return blob, nil
	}
	if req.offset > 0 {
		if _, err := io.CopyN(io.Discard, br, req.offset); err != nil {
			return gitBlob{}, fmt.Errorf("reach the offset of git cat-file: %w", err)
		}
	}
	blob.content = make([]byte, count)
	if _, err := io.ReadFull(br, blob.content); err != nil {
		return gitBlob{}, fmt.Errorf("read the content of git cat-file: %w", err)
	}
	return blob, nil
}

// registerGitHandlers registers handlers for git operations on the local filesystem.
func registerGitHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetGitInfoRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		resp := &leapmuxv1.GetGitInfoResponse{}

		probe, err := preflightGitRepository(ctx, dirPath)
		if err != nil {
			if hint, report := gitDiscoveryHint(err); report {
				resp.ErrorHint = hint
				sendProtoResponse(sender, resp)
				return
			}
			sendInternalError(sender, err.Error())
			return
		}
		// Read refs and config concurrently. Git status can execute the
		// repository's clean filters while the user browses directories.
		var (
			info    *gitPathInfo
			infoErr error
		)
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			info, infoErr = readGitPathInfo(gctx, dirPath, probe)
			return nil
		})
		g.Go(func() error {
			resp.OriginUrl = gitutil.GetOriginURL(gctx, dirPath)
			return nil
		})
		_ = g.Wait()
		if infoErr != nil {
			if hint, report := gitDiscoveryHint(infoErr); report {
				sendProtoResponse(sender, &leapmuxv1.GetGitInfoResponse{ErrorHint: hint})
				return
			}
			sendInternalError(sender, infoErr.Error())
			return
		}
		canonDirPath := pathutil.Canonicalize(dirPath)
		resp.IsGitRepo = true
		resp.RepoRoot = info.RepoRoot
		resp.RepoDirName = filepath.Base(info.RepoRoot)
		resp.IsRepoRoot = !info.IsWorktree && pathutil.SamePath(canonDirPath, info.TopLevel)
		resp.IsWorktree = info.IsWorktree
		if info.IsWorktree {
			resp.IsWorktreeRoot = pathutil.SamePath(canonDirPath, info.TopLevel)
		}
		resp.CurrentBranch = branchOrShortSHA(info)
		resp.AttachedBranch = info.BranchName
		resp.MainWorktreeRoot = info.MainWorktreeRoot
		resp.CheckoutRoot = info.TopLevel
		sendProtoResponse(sender, resp)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetGitWorkingTreeStateRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		dirty, err := isDirty(ctx, dirPath)
		if ctx.Err() != nil {
			sendInternalError(sender, ctx.Err().Error())
			return
		}
		if err != nil {
			slog.Warn("failed to read git working tree state", "path", dirPath, "error", err)
			sendInternalError(sender, "working-tree status is unavailable")
			return
		}
		sendProtoResponse(sender, &leapmuxv1.GetGitWorkingTreeStateResponse{IsDirty: dirty})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetGitFileStatusRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()

		probe, err := preflightGitRepository(ctx, dirPath)
		var topLevel string
		if err == nil {
			topLevel, err = queryDiscoveredRepository(ctx, dirPath, probe, gitutil.QueryToplevel)
		}
		if err != nil {
			if hint, report := gitDiscoveryHint(err); report {
				sendProtoResponse(sender, &leapmuxv1.GetGitFileStatusResponse{ErrorHint: hint})
				return
			}
			sendInternalError(sender, err.Error())
			return
		}

		// Git confirmed the checkout. Read its metadata and status concurrently.
		var (
			info      *gitPathInfo
			infoErr   error
			files     []*leapmuxv1.GitFileStatusEntry
			filesErr  error
			gitStatus *leapmuxv1.GitRepoStatus
			originURL string
		)
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			paths, err := gitutil.QueryWorktreePathsFromTopLevel(gctx, dirPath, topLevel)
			if err != nil {
				infoErr = err
				return nil
			}
			info, infoErr = buildGitPathInfo(gctx, dirPath, probe.Directory, paths)
			return nil
		})
		g.Go(func() error {
			files, filesErr = getGitFileStatusEntries(gctx, dirPath)
			return nil
		})
		g.Go(func() error {
			gitStatus = gitFileStatusProbe.status(gctx, dirPath)
			return nil
		})
		g.Go(func() error {
			originURL = gitutil.GetOriginURL(gctx, dirPath)
			return nil
		})
		_ = g.Wait()
		if infoErr != nil {
			sendInternalError(sender, infoErr.Error())
			return
		}

		// Stat the changed files here rather than inside
		// getGitFileStatusEntries: only this handler knows the working-tree
		// root the status paths are relative to, and the unsaved-work caller
		// of that function never reads these fields.
		annotateFileStats(info.TopLevel, files)
		// queryGitPathInfo canonicalizes its paths. Normalize the response path
		// to native separators for comparison with agent.workingDir.
		// `repo_root` is intentionally the main repo root (not TopLevel)
		// — the sidebar groups worktree tabs with their parent repo so
		// `is_worktree` describes the QUERIED dirPath (not repo_root). The
		// frontend keys repo state by `toplevel` so a worktree refresh
		// updates only that worktree's tabs.
		//
		// GetGitStatus may return nil (porcelain failure) or omit identity
		// fields while path-info still succeeded. Backfill branch / origin /
		// worktree / toplevel from path-info so a partial probe cannot wipe
		// good frontend store state. Always canonicalize toplevel the same
		// way as repo_root so repo keys do not split on /var vs /private/var.
		status := mergeGitFileStatusFromPathInfo(gitStatus, info, originURL)
		resp := &leapmuxv1.GetGitFileStatusResponse{
			RepoRoot: pathutil.NormalizeNative(info.RepoRoot),
			Files:    files,
			Status:   status,
		}
		// Report file status failures while keeping verified repository metadata.
		if filesErr != nil {
			resp.ErrorHint = filesErr.Error()
		}
		sendProtoResponse(sender, resp)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ReadGitFileRequest, sender channel.ResponseWriter) {
		absPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		if r.GetLimit() < 0 {
			sendInvalidArgument(sender, "limit must not be negative")
			return
		}
		if r.GetOffset() < 0 || (r.GetOffset() > 0 && r.GetExpectedBlobOid() == "") {
			sendInvalidArgument(sender, "offset must be nonnegative and a nonzero offset requires the selected blob ID")
			return
		}
		limit := svc.readLimit(r.GetLimit(), sender)

		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()

		// Resolve repo root from the file's directory.
		fileDir, err := filepath.EvalSymlinks(filepath.Dir(absPath))
		if err != nil {
			sendInternalError(sender, "failed to resolve file directory")
			return
		}
		repoRoot, err := gitutil.QueryToplevel(ctx, fileDir)
		if err != nil {
			sendInternalError(sender, "not a git repository")
			return
		}

		// Resolve directory aliases, retaining a final symlink as the Git blob.
		lookupPath := filepath.Join(fileDir, filepath.Base(absPath))
		relPath, err := filepath.Rel(repoRoot, lookupPath)
		if err != nil {
			sendInternalError(sender, "failed to compute relative path")
			return
		}

		// Determine the git ref string. Unspecified / unknown values
		// reject explicitly — falling back to HEAD would mask a future
		// enum addition that callers haven't been taught about yet.
		var refStr string
		switch r.GetRef() {
		case leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD:
			refStr = "HEAD"
		case leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED:
			refStr = ":0"
		default:
			sendInvalidArgument(sender, "ref is required")
			return
		}

		// A tree path in a git spec separates its parts with "/" only, while
		// filepath.Rel separates them with "\" on Windows.
		blob, err := readGitBlobRange(ctx, repoRoot, refStr+":"+filepath.ToSlash(relPath), gitBlobRange{
			limit: limit, offset: r.GetOffset(), expectedOID: r.GetExpectedBlobOid(),
		})
		if errors.Is(err, errGitBlobChanged) {
			_ = sender.SendError(int32(codes.Aborted), errGitBlobChanged.Error())
			return
		}
		if errors.Is(err, errGitBlobOffset) {
			sendInvalidArgument(sender, errGitBlobOffset.Error())
			return
		}
		if errors.Is(err, errGitBlobNotFound) {
			sendProtoResponse(sender, &leapmuxv1.ReadGitFileResponse{
				Path:   absPath,
				Exists: false,
			})
			return
		}
		if err != nil {
			slog.Debug("read git file failed", "method", leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, "status", codes.Internal)
			sendInternalError(sender, "failed to read the file from git")
			return
		}
		sendProtoResponse(sender, &leapmuxv1.ReadGitFileResponse{
			Path:      absPath,
			Content:   blob.content,
			Exists:    true,
			TotalSize: blob.totalSize,
			BlobOid:   blob.oid,
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceListGitBranchesProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListGitBranchesRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()

		info, err := queryGitPathInfo(ctx, dirPath)
		if err != nil {
			sendInternalError(sender, "not a git repository")
			return
		}

		branches, err := listRepositoryBranches(ctx, gitutil.Repository{GitDir: info.CommonDir})
		if err != nil {
			sendInternalError(sender, "failed to list branches")
			return
		}

		sendProtoResponse(sender, &leapmuxv1.ListGitBranchesResponse{
			Branches:       branches,
			CurrentBranch:  branchOrShortSHA(info),
			AttachedBranch: info.BranchName,
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceListGitWorktreesProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListGitWorktreesRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		worktrees, err := listGitWorktrees(ctx, dirPath)
		if err != nil {
			sendInternalError(sender, "failed to list worktrees: "+err.Error())
			return
		}

		sendProtoResponse(sender, &leapmuxv1.ListGitWorktreesResponse{
			Worktrees: worktrees,
		})
	})
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetGitWorktreeRequest, sender channel.ResponseWriter) {
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		selector := r.GetSelector()
		if target, ok := r.GetTarget().(*leapmuxv1.GetGitWorktreeRequest_Self); ok {
			if !target.Self || r.GetRepoDir() != "" {
				sendInvalidArgument(sender, "self takes its repository from the calling tab")
				return
			}
			var err error
			selector, err = svc.resolveCallingWorktree(ctx, caller)
			if err != nil {
				sendValidationError(sender, err)
				return
			}
		}
		info, worktree, err := svc.resolveGitWorktree(ctx, r.GetRepoDir(), selector)
		if err != nil {
			var ambiguity *worktreeAmbiguity
			if errors.As(err, &ambiguity) {
				sendProtoResponse(sender, &leapmuxv1.GetGitWorktreeResponse{AmbiguousPaths: ambiguity.paths})
				return
			}
			sendValidationError(sender, err)
			return
		}
		sendProtoResponse(sender, &leapmuxv1.GetGitWorktreeResponse{Worktree: gitWorktreeProto(worktree), RepoRoot: info.RepoRoot})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, dispatchTracked, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.InspectLastTabCloseRequest, sender channel.ResponseWriter) {
		// An absent tab reads as an empty id and an UNSPECIFIED type, which
		// inspectLastTabClose answers with no prompt and no error hint.
		tab := r.GetTab()

		// Tracked (dispatchTracked above): the dispatcher
		// adds to the bound Cleanup counter synchronously BEFORE the
		// handler goroutine launches, so the Cleanup wait in Shutdown can't
		// slip past an in-flight inspect (DB read + errgroup of git probes).
		traceTabClosePhase("inspect", tab.GetTabId(), "handler_begin")
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		resp, err := svc.inspectLastTabClose(ctx, tab.GetTabType(), tab.GetTabId(), caller.UserID.String())
		if err != nil {
			slog.Error("inspect last tab close failed", "tab_type", tab.GetTabType(), "tab_id", tab.GetTabId(), "error", err)
			traceTabClosePhase("inspect", tab.GetTabId(), "handler_error")
			sendInternalError(sender, err.Error())
			return
		}
		// The subagent tabs that go with this one, so a client can tombstone the
		// subtree in the SAME batch as the tab, children first. Attached here
		// rather than inside inspectLastTabClose because that function has many
		// early returns, and this answer is the same on every one of them.
		//
		// Best-effort: a failure costs the batched ordering, not the close. The
		// CloseTab response reports the list again, so a client still retires
		// the subtree -- just a round trip later.
		if tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT {
			ids, derr := svc.Queries.ListDescendantAgentIDs(ctx, sql.NullString{String: tab.GetTabId(), Valid: true})
			if derr != nil {
				slog.Warn("inspect last tab close: list descendants failed", "tab_id", tab.GetTabId(), "error", derr)
			} else {
				resp.DescendantAgentIds = ids
			}
		}
		traceTabClosePhase("inspect", tab.GetTabId(), "handler_end")
		sendProtoResponse(sender, resp)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, dispatchTracked, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.InspectTabsCloseRequest, sender channel.ResponseWriter) {
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		prepare := r.GetPrepareCheckoutActions() && caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE)
		response, err := svc.inspectCloseCheckouts(ctx, r.GetTabs(), caller.UserID, prepare)
		if err != nil {
			slog.Error("inspect tabs close failed", "tab_count", len(r.GetTabs()), "error", err)
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, response)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServicePushBranchProcedure, dispatchTracked, func(_ context.Context, caller channel.Caller, r *leapmuxv1.PushBranchRequest, sender channel.ResponseWriter) {
		// Tracked (dispatchTracked above): Shutdown.Wait
		// drains the git add/commit/push chain. A half-applied push is
		// observable in the repo until the next manual `git push`, so
		// abandoning it on Shutdown leaves the user with a confusing
		// "is my work pushed?" state.

		// Detach from the inbound RPC ctx and bound on a fresh timeout.
		// pushBranch runs `git add -A` → `git commit -m WIP` → `git push`
		// as a single conceptual mutation; cancelling between the
		// `commit` and the `push` would leave an unpushed WIP commit
		// the user expected to be on the remote. Hence bgCtx() and
		// dispatchTracked: every tracked git mutation pairs them for this
		// reason.
		// A stuck credential helper or SSH passphrase prompt is still
		// killed at pushBranchTimeout.
		ctx, cancel := context.WithTimeout(bgCtx(), pushBranchTimeout)
		defer cancel()
		if r.GetReviewedPushSelectionId() != "" {
			sendProtoResponse(sender, svc.pushReviewedCommit(ctx, caller, r))
			return
		}
		workingDir := r.GetWorkingDir()
		if workingDir == "" {
			sendInvalidArgument(sender, "working_dir is required")
			return
		}
		// The dir is client-supplied and about to host `git add -A` + commit +
		// push, so it has to be one this caller demonstrably has a tab in.
		owns, err := svc.userOwnsLiveTabInDir(ctx, caller.UserID, workingDir)
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		if !owns {
			sendInvalidArgument(sender, "no open tab in that directory")
			return
		}
		if err := svc.pushBranch(ctx, workingDir); err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, &leapmuxv1.PushBranchResponse{})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.InspectBranchDeletionRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Read-only handler: skip Cleanup.Add so Shutdown doesn't block
		// on in-flight dialog-open probes (mirrors GetGitInfo /
		// GetGitFileStatus). The dispatcher ctx already cancels the
		// subprocesses on channel teardown.
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		var resp *leapmuxv1.InspectBranchDeletionResponse
		if r.GetPrepareWorktreeRemoval() {
			resp, err = svc.inspectReviewedBranchDeletion(ctx, caller, dirPath)
		} else {
			resp, err = svc.inspectBranchDeletion(ctx, dirPath, r.GetBranchNameHint())
		}
		if err != nil {
			slog.Error("inspect branch deletion failed", "path", dirPath, "error", err)
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, resp)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.InspectWorktreeRemovalRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Read-only handler: skip Cleanup.Add for the same reason as
		// InspectBranchDeletion above.
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		if r.GetIncludeLiveTabs() {
			if r.GetRemovalSelectionId() != "" {
				sendInvalidArgument(sender, "inspect live checkout tabs without a removal selection")
				return
			}
			// The caller needs a complete checkout review. Check every tab read
			// grant before the lookup so a refusal reveals no checkout membership.
			for _, scope := range []leapmuxv1.Scope{
				leapmuxv1.Scope_SCOPE_WORKSPACE_READ, leapmuxv1.Scope_SCOPE_AGENT_READ,
				leapmuxv1.Scope_SCOPE_TERMINAL_READ, leapmuxv1.Scope_SCOPE_FILE_READ,
			} {
				if refuseUngranted(sender, caller, scope) {
					return
				}
			}
			tabs, err := svc.inspectWorktreeLiveTabs(ctx, caller.UserID, dirPath)
			if err != nil {
				sendInternalError(sender, err.Error())
				return
			}
			sendProtoResponse(sender, &leapmuxv1.InspectWorktreeRemovalResponse{LiveTabs: tabs})
			return
		}
		if selectionID := r.GetRemovalSelectionId(); selectionID != "" {
			if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_GIT_WRITE) {
				return
			}
			selection, err := svc.worktreeRemovalSelections.read(selectionID, caller.UserID, pathutil.CanonicalizeAbsent(dirPath), svc.Clock.Now(), false)
			if err == nil {
				var info *gitPathInfo
				info, err = selection.verify(ctx)
				if err == nil {
					err = svc.verifyReviewedRemovalEligibility(ctx, info, false)
					if err == nil {
						_, err = selection.verify(ctx)
					}
				}
			}
			if err == nil {
				_, err = svc.worktreeRemovalSelections.read(selectionID, caller.UserID, pathutil.CanonicalizeAbsent(dirPath), svc.Clock.Now(), false)
			}
			resp := &leapmuxv1.InspectWorktreeRemovalResponse{}
			if err != nil {
				resp.BlockedReason = err.Error()
			}
			sendProtoResponse(sender, resp)
			return
		}
		resp, err := svc.inspectWorktreeRemoval(ctx, dirPath)
		if err != nil {
			slog.Error("inspect worktree removal failed", "path", dirPath, "error", err)
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, resp)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceInspectBranchChangeProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.InspectBranchChangeRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Read-only handler: skip Cleanup.Add for the same reason as
		// InspectBranchDeletion above.
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		resp, err := svc.inspectBranchChange(ctx, dirPath)
		if err != nil {
			slog.Error("inspect branch change failed", "path", dirPath, "error", err)
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, resp)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceCheckoutBranchProcedure, dispatchTracked, func(_ context.Context, caller channel.Caller, r *leapmuxv1.CheckoutBranchRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Tracked (dispatchTracked above) so Shutdown
		// waits for the in-flight `git checkout` to finish. A SIGTERM
		// mid-checkout would otherwise leave the working tree in
		// whatever half-applied state git got to.

		// Destructive mutation — explicitly detach from the inbound RPC
		// ctx (which cancels on channel close / dialog dismissal). A
		// SIGKILL mid-`git checkout` from a client disconnect would
		// leave the working tree half-updated (some files at the new
		// branch's content, some at the old, index in a partial state).
		// PushBranch and DeleteBranch mitigate the same hazard the same
		// way; CheckoutBranch is the parallel case. branchMutationTimeout
		// still limits the operation.
		runBranchMutation(bgCtx(), sender, &leapmuxv1.CheckoutBranchResponse{}, func(ctx context.Context) error {
			// Under the repo's index lock: a checkout and a concurrent
			// `worktree add` from a starting agent in the same repository would
			// otherwise make one of the two fail on index.lock.
			return svc.withRepoIndexLockForDir(ctx, dirPath, func(_ *gitPathInfo) error {
				return checkoutBranchInDir(ctx, dirPath, r.GetBranch())
			})
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceCreateBranchProcedure, dispatchTracked, func(_ context.Context, caller channel.Caller, r *leapmuxv1.CreateBranchRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Tracked (dispatchTracked above): see
		// CheckoutBranch for the rationale.

		// Destructive mutation — see CheckoutBranch above for the
		// rationale. `git checkout -b` writes refs/heads/<new> before
		// the checkout step, so a cancel between them would leave a
		// branch ref alive on a working tree the user thought they
		// rolled back from.
		runBranchMutation(bgCtx(), sender, &leapmuxv1.CreateBranchResponse{}, func(ctx context.Context) error {
			// Under the repo's index lock, for the same reason CheckoutBranch and
			// DeleteBranch are: `git checkout -b` mutates the index, and git fails
			// the loser of an index.lock race outright rather than waiting. This
			// handler was the one branch mutation left unguarded, so creating a
			// branch while a sibling agent's startup ran `worktree add` (or a push
			// ran `add -A`/`commit`) surfaced a raw "Unable to create
			// '.git/index.lock': File exists." as "Failed to create branch".
			return svc.withRepoIndexLockForDir(ctx, dirPath, func(_ *gitPathInfo) error {
				return createBranchInDir(ctx, dirPath, r.GetNewBranch(), r.GetBaseBranch())
			})
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, dispatchTracked, func(_ context.Context, caller channel.Caller, r *leapmuxv1.DeleteBranchRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Tracked (dispatchTracked above) so Shutdown
		// waits for the checkout + branch -D pair to complete rather
		// than returning between the two.

		// Destructive two-step mutation (checkout switch-to → `git branch
		// -D`). Use bgCtx() rather than the inbound request ctx so a
		// dialog dismissed between the steps can't leave the working
		// directory parked on `switchTo` with `branchToDelete` still
		// alive — the shared rationale for dispatchTracked above.
		// Give both phases room to apply their own branchMutationTimeout
		// internally rather than starving the second phase by sharing a
		// single budget with the first.
		runBranchMutationCustom(bgCtx(), 2*branchMutationTimeout, sender, &leapmuxv1.DeleteBranchResponse{}, func(ctx context.Context) error {
			// One index-lock hold spans the whole switch-then-delete: releasing
			// between them would let another command interleave into the window
			// where HEAD has moved off the doomed branch but it is not yet gone.
			return svc.withRepoIndexLockForDir(ctx, dirPath, func(current *gitPathInfo) error {
				return deleteBranchInDirWithInfo(ctx, dirPath, current, r.GetBranchToDelete(), r.GetSwitchToBranch())
			})
		})
	})

	registerGitOpsHandlers(d, svc)
}

type tabGitContext struct {
	workingDir   string
	repoRoot     string
	repoGitDir   string
	branchName   string
	worktreeRoot string
	worktreeID   string
	isWorktree   bool
	// pathInfo carries the checkout identity discovered for this tab.
	pathInfo *gitPathInfo
}

func (t *tabGitContext) commitDir() string {
	if t.pathInfo != nil && t.pathInfo.TopLevel != "" {
		return t.pathInfo.TopLevel
	}
	return t.workingDir
}

func (svc *Service) inspectLastTabClose(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string) (*leapmuxv1.InspectLastTabCloseResponse, error) {
	// An empty tab id or an UNSPECIFIED type identifies no tab, so no git state
	// is in scope, exactly as for a tab with no working directory. The answer is
	// NONE with no error hint: a hint reports a git failure, and the user would
	// see a warning about a tab that the request never identified.
	if tabID == "" || tabType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
		return &leapmuxv1.InspectLastTabCloseResponse{Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE}, nil
	}

	trace := func(phase string) { traceTabClosePhase("inspect", tabID, phase) }

	tabCtx, atTopLevel, err := svc.loadTabGitContextForClose(ctx, tabType, tabID, userID)
	if err != nil {
		resp := &leapmuxv1.InspectLastTabCloseResponse{Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE}
		if !errors.Is(err, errNoTabWorkingDir) && !errors.Is(err, errNotGitRepo) {
			resp.ErrorHint = "working directory is not readable as a git repository; closed without checking for uncommitted changes"
		}
		return resp, nil
	}
	if !atTopLevel {
		return &leapmuxv1.InspectLastTabCloseResponse{
			Target:   leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE,
			RepoRoot: tabCtx.repoRoot, BranchName: branchOrShortSHA(tabCtx.pathInfo), WorkingDir: tabCtx.workingDir,
		}, nil
	}
	if tabCtx.isWorktree {
		other, err := svc.hasOtherLiveWorktreeTab(ctx, tabCtx.worktreeRoot, newOwnedTabKey(tabType, tabID, userID))
		if other || err != nil {
			resp := &leapmuxv1.InspectLastTabCloseResponse{
				Target:   leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				RepoRoot: tabCtx.repoRoot, BranchName: branchOrShortSHA(tabCtx.pathInfo),
				WorkingDir: tabCtx.workingDir, WorktreePath: tabCtx.worktreeRoot, WorktreeId: tabCtx.worktreeID,
			}
			if err != nil {
				resp.ErrorHint = "could not check live worktree references"
			}
			return resp, nil
		}
	}

	resp := &leapmuxv1.InspectLastTabCloseResponse{
		Target:     leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE,
		RepoRoot:   tabCtx.repoRoot,
		BranchName: branchOrShortSHA(tabCtx.pathInfo),
		// Echoed so a client that answers the prompt with "push" hands this
		// exact dir back to PushBranch instead of re-deriving one that might
		// not match a tab's recorded working dir.
		WorkingDir: tabCtx.workingDir,
	}

	// Non-worktree fast path: if there are sibling tabs on the same
	// branch, we'll never prompt regardless of git state — skip diff
	// and push.
	if !tabCtx.isWorktree {
		hasOther, err := svc.hasOtherNonWorktreeTabOnBranch(ctx, tabType, tabID, userID, tabCtx.repoGitDir, tabCtx.branchName)
		trace("branch_count_done")
		if err != nil {
			// This sibling-count scan used to hard-block the close
			// (return nil, err → Internal → "Failed to prepare tab
			// close"), which was inconsistent with the snapshot probe
			// right below: a flaky sibling count blocked the close
			// while a flaky snapshot let it through. Under the "close
			// always wins" policy, fall through to the snapshot and
			// let IT decide (the snapshot also degrades gracefully on
			// its own git failures). The only error this scan surfaces
			// is a collectTabDirs DB-query failure — per-dir rev-parse
			// probe errors are dropped inside scan (it returns the
			// hit/miss verdict, not the error) — so this log fires on
			// DB trouble, not on a sibling's broken working dir (which
			// resolves to a clean "no match" and never reaches here).
			slog.Warn("inspectLastTabClose: sibling-count scan failed; falling through to snapshot",
				"tab_type", tabType, "tab_id", tabID, "repo_root", tabCtx.repoRoot, "branch", tabCtx.branchName, "error", err)
		} else if hasOther {
			trace("fast_path_taken")
			return resp, nil
		}
	}

	// Cancellation can arrive after context loading. Skip the snapshot and report the missing check.
	if ctxErr := ctx.Err(); ctxErr != nil {
		slog.Warn("inspectLastTabClose: ctx cancelled before snapshot; closing without prompt",
			"tab_type", tabType, "tab_id", tabID, "error", ctxErr)
		trace("ctx_cancelled")
		resp.ErrorHint = "close request was cancelled; closed without checking for uncommitted or unpushed changes"
		return resp, nil
	}

	snap, pushErr, err := gatherCloseSnapshot(ctx, tabCtx.commitDir(), tabCtx.branchName)
	if err != nil {
		// The snapshot populates the confirmation dialog (diff stats,
		// unpushed commit count) AND, for non-worktree last-tab closes,
		// is the sole determinant of whether to prompt at all (lines
		// below: should_prompt is set from snap.hasChanges / Unpushed /
		// RemoteMissing). If the DIFF half of the snapshot failed here
		// — corrupt repo, a transient .git/index.lock race, a
		// dubious-ownership rejection that rev-parse tolerated but
		// `git status` rejected, a gitReadTimeout deadline on a large
		// diff, or a working tree that vanished after the initial path probe — we
		// skip the prompt rather than block the close:
		// the user's ability to close takes priority. But because
		// skipping can hide real uncommitted work, surface an error_hint
		// so the frontend warns the user (toast) that the check was
		// skipped, instead of closing silently. The underlying error is
		// also slog.Warn'd for server-side observability. (A push-only
		// failure does NOT reach here: gatherCloseSnapshot keeps the
		// diff result in that case and returns pushErr separately, so
		// the uncommitted-work warning survives a flaky origin.)
		slog.Warn("inspectLastTabClose: git snapshot failed; closing without prompt",
			"tab_type", tabType, "tab_id", tabID,
			"commit_dir", tabCtx.commitDir(), "branch", tabCtx.branchName, "error", err)
		trace("snapshot_failed")
		// Surface the underlying git diagnostic (gitutil.Output already
		// folds git's stderr into the error message) so the user can act
		// on the real cause — e.g. dubious-ownership points at the
		// `safe.directory` fix. Mirrors GetGitInfo's error_hint pattern.
		// Cap the length so a noisy multi-line stderr stays toast-readable.
		detail := truncateGitHint(err.Error(), maxDegradedHintDetail)
		resp.ErrorHint = "git state unavailable; closed without checking for uncommitted or unpushed changes" + detail
		return resp, nil
	}
	if pushErr != nil {
		// Keep the diff and any verified push facts. Leave the failed
		// commit count absent.
		slog.Warn("inspectLastTabClose: push-status probe failed; keeping diff-driven snapshot",
			"tab_type", tabType, "tab_id", tabID,
			"commit_dir", tabCtx.commitDir(), "branch", tabCtx.branchName, "error", pushErr)
		trace("push_status_failed")
	}
	// Single emission covers both parallel calls completing — their
	// individual timestamps are no longer meaningful once they race.
	trace("diff_and_push_done")
	resp.GitState = snap.toProto(tabCtx.branchName)

	if tabCtx.isWorktree {
		// If we reached here, the worktree fast path didn't apply
		// (no other live tab uses this worktree). The last-tab case is
		// the only reason we still need worktree details in the
		// response.
		resp.Target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
		resp.ShouldPrompt = true
		resp.WorktreePath = tabCtx.worktreeRoot
		resp.WorktreeId = tabCtx.worktreeID
		if tabCtx.worktreeID == "" {
			resp.WorktreeRemovalBlockedReason = "LeapMux does not track this worktree. Open an agent or terminal at its root before deletion."
			return resp, nil
		}
		// This is the ONE response that offers a worktree removal, so it also
		// carries whether git would refuse one. Both clients decide from it
		// while the tab is still open -- the frontend disables its "Delete
		// worktree" button, and `control tab close` refuses
		// `--worktree=discard` before it tombstones anything. The removal
		// itself runs after the tab is gone, so a refusal that arrives later
		// has no dialog and no command left to report it.
		//
		// Sequential, not raced against the snapshot above: the one extra git
		// fork is small next to the diff and push probes that just ran (the
		// rev-parse it would otherwise pay for comes free from tabCtx.pathInfo),
		// and a goroutine writing this field would have to be joined on all four
		// of that snapshot's return paths to stay race-free.
		if reason, err := svc.worktreeRemovalBlockedReason(ctx, tabCtx.worktreeRoot, tabCtx.pathInfo); err != nil {
			// An unknown verdict must NOT read as "blocked": that would hide a
			// removal the user can still have. Leave the field empty, which
			// returns this close to reporting the outcome afterwards -- the
			// behaviour every close had before the preflight existed.
			//
			// error_hint, not a log line alone: an empty reason is also what a
			// clean worktree sends, so without the hint the user cannot tell a
			// removal git accepts from one nobody checked. Both clients already
			// surface this field, and every other degraded path in this function
			// sets it for the same reason.
			slog.Warn("inspectLastTabClose: worktree removal preflight failed; offering the removal unqualified",
				"tab_type", tabType, "tab_id", tabID, "worktree_path", tabCtx.worktreeRoot, "error", err)
			resp.ErrorHint = "could not check whether git will remove this worktree" +
				truncateGitHint(err.Error(), maxDegradedHintDetail)
		} else {
			resp.WorktreeRemovalBlockedReason = reason
		}
		return resp, nil
	}

	// Non-worktree, last tab on branch: prompt only if the branch has
	// state the user might lose.
	if snap.needsCloseWarning() {
		resp.Target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH
		resp.ShouldPrompt = true
	} else if pushErr != nil {
		resp.ErrorHint = commitComparisonAdvisory(pushErr)
	}

	return resp, nil
}

type tabTypeIDKey struct {
	tabType leapmuxv1.TabType
	tabID   string
}

type closeSnapshotKey struct {
	commitDir string
	branch    string
}

type cachedCloseSnapshot struct {
	snap    branchSnapshot
	pushErr error
	err     error
}

type branchSiblingKey struct {
	repoGitDir string
	branch     string
}

type worktreeSiblingResult struct {
	hasOther bool
	err      error
}

// inspectTabsClose inspects a batch of tabs that are closing together. Every
// tab in the request is excluded from sibling checks, so closing all tabs on a
// shared worktree or branch still runs the git snapshot once per canonical
// checkout and surfaces uncommitted changes, unpushed commits, or an unpushed
// local branch.
func (svc *Service) inspectTabsClose(ctx context.Context, tabs []*leapmuxv1.TabIdent, userID string) (*leapmuxv1.InspectTabsCloseResponse, error) {
	if len(tabs) == 0 {
		return &leapmuxv1.InspectTabsCloseResponse{}, nil
	}

	closingWorktreeKeys := make(map[ownedTabKey]struct{}, len(tabs))
	closingBranchKeys := make(map[tabTypeIDKey]struct{}, len(tabs))
	for _, tab := range tabs {
		if tab == nil || tab.GetTabId() == "" || tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			continue
		}
		closingWorktreeKeys[newOwnedTabKey(tab.GetTabType(), tab.GetTabId(), userID)] = struct{}{}
		closingBranchKeys[tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}] = struct{}{}
	}

	var (
		liveWTLoaded bool
		liveWT       []liveWorktreeTab
		liveWTErr    error

		branchDirsLoaded bool
		branchDirs       []string
		branchDirsErr    error

		pathProbe            = newBranchInfoProbe(branchProbeConcurrency)
		pathErrCache         = make(map[string]error)
		snapshotCache        = make(map[closeSnapshotKey]cachedCloseSnapshot)
		branchSiblingCache   = make(map[branchSiblingKey]bool)
		worktreeSiblingCache = make(map[string]worktreeSiblingResult)
	)

	lookupPathInfo := func(dir string) (*gitPathInfo, error) {
		if cachedErr, failed := pathErrCache[dir]; failed {
			return nil, cachedErr
		}
		info, err := pathProbe.lookup(ctx, dir)
		if err != nil {
			pathErrCache[dir] = err
			return nil, err
		}
		return info, nil
	}

	loadLiveWorktrees := func() ([]liveWorktreeTab, error) {
		if !liveWTLoaded {
			liveWT, liveWTErr = svc.liveWorktreeTabs(ctx)
			liveWTLoaded = true
		}
		return liveWT, liveWTErr
	}

	loadSurvivingBranchDirs := func() ([]string, error) {
		if !branchDirsLoaded {
			branchDirsLoaded = true
			owner, ok := userid.New(userID)
			if !ok {
				branchDirsErr = errors.New("branch sibling scan: owner required to scope the payload-backed scan")
			} else {
				branchDirs, branchDirsErr = svc.collectTabDirsExcluding(ctx, `
					SELECT tab_type, tab_id, working_dir
					FROM tab_locations
					WHERE working_dir <> '' AND (user_id = '' OR user_id = ?)`,
					[]any{owner.String()}, closingBranchKeys)
			}
		}
		return branchDirs, branchDirsErr
	}

	items := make([]*leapmuxv1.TabCloseInspection, 0, len(tabs))
	for _, tab := range tabs {
		item := &leapmuxv1.TabCloseInspection{Tab: tab}
		items = append(items, item)

		if tab == nil || tab.GetTabId() == "" || tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			continue
		}

		workingDir, err := svc.getTabWorkingDir(ctx, tab.GetTabType(), tab.GetTabId(), userID)
		if err != nil {
			if errors.Is(err, errNoTabWorkingDir) || errors.Is(err, sql.ErrNoRows) {
				continue
			}
			item.ErrorHint = "working directory could not be resolved" + truncateGitHint(err.Error(), maxDegradedHintDetail)
			continue
		}
		item.WorkingDir = workingDir

		info, err := lookupPathInfo(workingDir)
		atTopLevel, err := svc.verifyGitCheckoutForClose(ctx, newOwnedTabKey(tab.GetTabType(), tab.GetTabId(), userID), workingDir, info, err)
		if err != nil {
			if errors.Is(err, errNotGitRepo) {
				continue
			}
			item.ErrorHint = "working directory is not readable as a git repository; uncommitted or unpushed changes were not verified" +
				truncateGitHint(err.Error(), maxDegradedHintDetail)
			continue
		}
		item.BranchName = branchOrShortSHA(info)

		if !atTopLevel {
			continue
		}

		if info.IsWorktree {
			item.IsWorktree = true
			item.WorktreePath = info.TopLevel
			sibRes, cached := worktreeSiblingCache[info.TopLevel]
			if !cached {
				wtTabs, wtErr := loadLiveWorktrees()
				if wtErr != nil {
					sibRes = worktreeSiblingResult{err: wtErr}
				} else {
					other, checkErr := hasOtherLiveWorktreeTabExcluding(info.TopLevel, wtTabs, closingWorktreeKeys)
					sibRes = worktreeSiblingResult{hasOther: other, err: checkErr}
				}
				worktreeSiblingCache[info.TopLevel] = sibRes
			}
			if sibRes.err != nil {
				item.ErrorHint = "could not check live worktree references" + truncateGitHint(sibRes.err.Error(), maxDegradedHintDetail)
				continue
			}
			if sibRes.hasOther {
				continue
			}
		} else {
			dirs, dirErr := loadSurvivingBranchDirs()
			if dirErr != nil {
				slog.Warn("inspectTabsClose: sibling-count scan failed; falling through to snapshot",
					"tab_type", tab.GetTabType(), "tab_id", tab.GetTabId(), "repo_root", info.RepoRoot, "branch", info.BranchName, "error", dirErr)
			} else if len(dirs) > 0 {
				bkey := branchSiblingKey{repoGitDir: pathutil.Canonicalize(info.CommonDir), branch: info.BranchName}
				hasOther, cached := branchSiblingCache[bkey]
				if !cached {
					hasOther = hasOtherNonWorktreeTabInDirs(ctx, dirs, pathProbe, info.CommonDir, info.BranchName)
					branchSiblingCache[bkey] = hasOther
				}
				if hasOther {
					continue
				}
			}
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			slog.Warn("inspectTabsClose: ctx cancelled before snapshot",
				"tab_type", tab.GetTabType(), "tab_id", tab.GetTabId(), "error", ctxErr)
			item.ErrorHint = "close request was cancelled; uncommitted or unpushed changes were not verified"
			continue
		}

		commitDir := info.TopLevel
		if commitDir == "" {
			commitDir = workingDir
		}
		skey := closeSnapshotKey{commitDir: pathutil.Canonicalize(commitDir), branch: info.BranchName}
		snapRes, cached := snapshotCache[skey]
		if !cached {
			snap, pushErr, snapErr := gatherCloseSnapshot(ctx, commitDir, info.BranchName)
			snapRes = cachedCloseSnapshot{snap: snap, pushErr: pushErr, err: snapErr}
			snapshotCache[skey] = snapRes
		}
		if snapRes.err != nil {
			slog.Warn("inspectTabsClose: git snapshot failed",
				"tab_type", tab.GetTabType(), "tab_id", tab.GetTabId(),
				"commit_dir", commitDir, "branch", info.BranchName, "error", snapRes.err)
			item.ErrorHint = "git state unavailable; uncommitted or unpushed changes were not verified" +
				truncateGitHint(snapRes.err.Error(), maxDegradedHintDetail)
			continue
		}
		if snapRes.pushErr != nil {
			slog.Warn("inspectTabsClose: push-status probe failed; keeping diff-driven snapshot",
				"tab_type", tab.GetTabType(), "tab_id", tab.GetTabId(),
				"commit_dir", commitDir, "branch", info.BranchName, "error", snapRes.pushErr)
		}
		item.GitState = snapRes.snap.toProto(info.BranchName)
		if snapRes.snap.needsCloseWarning() {
			item.ShouldPrompt = true
		} else if snapRes.pushErr != nil {
			item.AdvisoryHint = commitComparisonAdvisory(snapRes.pushErr)
		}
	}

	return &leapmuxv1.InspectTabsCloseResponse{Items: items}, nil
}

// hasOtherLiveWorktreeTabExcluding reports whether any live tab outside
// closing holds target open.
func hasOtherLiveWorktreeTabExcluding(target string, tabs []liveWorktreeTab, closing map[ownedTabKey]struct{}) (bool, error) {
	top, err := canonicalGitDirectory(target)
	if err != nil {
		return false, err
	}
	var dirs []string
	for _, tab := range tabs {
		if _, isClosing := closing[tab.key]; isClosing {
			continue
		}
		if tab.err != nil {
			return false, tab.err
		}
		dirs = append(dirs, tab.workingDir, tab.linkDir)
	}
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		if _, duplicate := seen[dir]; duplicate {
			continue
		}
		seen[dir] = struct{}{}
		canonical, err := worktreeDirectoryCandidate(dir, top)
		if err != nil || canonical != "" {
			return canonical != "", err
		}
	}
	return false, nil
}

// hasOtherNonWorktreeTabInDirs reports whether any working directory in dirs
// belongs to a non-worktree checkout of repoGitDir on branchName.
func hasOtherNonWorktreeTabInDirs(ctx context.Context, dirs []string, probe *branchInfoProbe, repoGitDir, branchName string) bool {
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()
	probeG, probeCtx := errgroup.WithContext(gctx)
	probeG.SetLimit(branchProbeConcurrency)
	var hit atomic.Bool
	for _, dir := range dirs {
		if hit.Load() {
			break
		}
		probeG.Go(func() error {
			if hit.Load() {
				return nil
			}
			matches, err := probe.matches(probeCtx, dir, repoGitDir, branchName)
			if err == nil && matches {
				hit.Store(true)
				cancel()
			}
			return nil
		})
	}
	_ = probeG.Wait()
	return hit.Load()
}

// inspectBranchDeletion gathers the git state needed to render the Delete
// Branch confirmation dialog. Always returns full info — there's no
// fast-path skip like inspectLastTabClose has, because the caller always
// shows the dialog. Returns the branch picker's switch-to candidates
// alongside the snapshot when the dialog will render the non-worktree
// variant, so the dialog needs only one RPC at open time.
//
// `branchNameHint` is the branch label the caller already knows (the row
// the user opened the dialog from). When non-empty, queryGitPathInfo runs
// in parallel with the snapshot since the snapshot already has the
// branch name; when empty, queryGitPathInfo must finish first so we can
// derive both the branch name and the worktree-aware statsPath before
// dispatching the snapshot.
//
// listGitBranches always runs concurrently with the path probe and the
// snapshot so the response is correct regardless of the path's worktree
// disposition. The non-worktree response uses Branches for the dialog's
// switch-target picker; the worktree response strips Branches because
// the worktree dialog renders no picker. Both paths are limited by
// max(probe, snapshot, branches) instead of summing them.
func (svc *Service) inspectBranchDeletion(ctx context.Context, dirPath, branchNameHint string) (*leapmuxv1.InspectBranchDeletionResponse, error) {
	var (
		info        *gitPathInfo
		infoErr     error
		snap        branchSnapshot
		snapshotErr error
		branches    []*leapmuxv1.GitBranchEntry
		branchesErr error
	)

	// The hint is used only to start the snapshot in parallel with the
	// path probe — the response branchName is always derived from
	// queryGitPathInfo. A stale hint (e.g. the sidebar row was cached
	// while the worktree was on 'feature-A' but an external `git
	// checkout feature-B` has since switched it) would otherwise make
	// the snapshot's upstream and comparison fields reflect
	// a different branch than the dialog actually renders.
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		// Capture the error without propagating it through the errgroup:
		// the worktree response variant discards Branches anyway, so a
		// transient for-each-ref failure shouldn't block a dialog whose
		// rendered shape doesn't need the list. The check below routes
		// the error only when the response actually needs branches.
		b, err := listGitBranches(gctx, dirPath)
		if err != nil {
			branchesErr = err
			return nil
		}
		branches = b
		return nil
	})
	var hintSnapshotPath string
	if branchNameHint != "" {
		// Fast path: the hint lets the snapshot start without waiting
		// for queryGitPathInfo. If queryGitPathInfo returns a different
		// branch name OR a different statsPath we DROP the hint-derived
		// snapshot below and re-probe with the authoritative inputs.
		// This races but doesn't race-window: the dialog already locks
		// the user out of the repo (no actions fire until the response
		// lands).
		//
		// Canonicalize dirPath up front so the hint snapshot runs from
		// the same path string the post-wait gate compares against
		// (snapshotStatsPath also returns a canonical path for the
		// non-worktree case). Without this both branches diverge on a
		// symlinked ancestor — `/tmp` -> `/private/tmp` on macOS — and
		// the gate fires every dialog open even when the hint was
		// correct, doubling open latency.
		hintSnapshotPath = pathutil.Canonicalize(dirPath)
		g.Go(func() error {
			info, infoErr = queryGitPathInfo(gctx, dirPath)
			// Surface the raw error to the errgroup so a ctx.Canceled
			// (propagated by a sibling goroutine's failure) doesn't get
			// masked as errNotGitRepo. The g.Wait() handler below routes
			// the user-visible message based on whether infoErr is truly
			// errNotGitRepo — anything else (DeadlineExceeded, ctx-cancel
			// from a sibling, permission) must surface as itself.
			return infoErr
		})
		g.Go(func() error {
			// A stale hint can fail independently of the live checkout.
			// Keep the path probe running so it can decide which result to use.
			snap, snapshotErr = gatherBranchSnapshot(gctx, hintSnapshotPath, branchNameHint)
			return nil
		})
	} else {
		// queryGitPathInfo must land before gatherBranchSnapshot — the
		// branch name and (for worktrees) the statsPath come from it.
		// Both run inside this single goroutine so the errgroup still
		// races them against the branches probe above.
		g.Go(func() error {
			info, infoErr = queryGitPathInfo(gctx, dirPath)
			if infoErr != nil {
				// See the hint branch goroutine above: returning the raw
				// error keeps ctx.Canceled and friends distinguishable
				// from errNotGitRepo at g.Wait().
				return infoErr
			}
			name := info.BranchName
			s, err := gatherBranchSnapshot(gctx, snapshotStatsPath(info, dirPath), name)
			if err != nil {
				return err
			}
			snap = s
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		// Only the canonical "git says this isn't a work tree" signal
		// (errNotGitRepo) maps to the user-facing "not a git repository".
		// A ctx.Canceled / DeadlineExceeded / permission error stored in
		// infoErr by a sibling-cancelled goroutine must NOT be conflated
		// with that — earlier revisions wrapped every queryGitPathInfo
		// failure as errNotGitRepo, which silently turned dialog
		// dismissals and probe timeouts into "this isn't a repo" toasts
		// against real repos.
		if errors.Is(infoErr, errNotGitRepo) {
			return nil, errors.New("not a git repository")
		}
		return nil, err
	}

	// Re-probe the snapshot when the hint disagrees with the
	// authoritative info — either the branch name has changed since the
	// sidebar row was cached, or the hint path used dirPath while the
	// authoritative statsPath is info.TopLevel (worktree variant).
	// Either disagreement means the hint-derived snapshot reflects a
	// different shape than the dialog will render.
	//
	// Apply the same canonicalization to both paths before comparing them.
	// Otherwise a symlinked ancestor or a redundant path component can
	// discard a usable hint snapshot and trigger another probe.
	branchName := info.BranchName
	statsPath := snapshotStatsPath(info, dirPath)
	if branchNameHint != "" && (branchNameHint != branchName || statsPath != hintSnapshotPath) {
		snap, snapshotErr = gatherBranchSnapshot(ctx, statsPath, branchName)
	}
	if snapshotErr != nil {
		return nil, snapshotErr
	}

	// Surface the branches error ONLY when the response variant needs
	// the list. Worktree dialogs render no picker and strip Branches
	// from the response, so a transient for-each-ref failure on a
	// worktree path shouldn't block the dialog from opening.
	if branchesErr != nil {
		if !info.IsWorktree {
			return nil, branchesErr
		}
		// Log the swallowed error so a future call site that adds a
		// branch picker to the worktree variant (or an operator
		// triaging "no branches" reports against a corrupted-refs
		// repo) has a breadcrumb instead of silent zero. Warn-level
		// because the dialog still opens correctly; the user just
		// loses the branch list this one render.
		slog.Warn("inspectBranchDeletion: branches probe failed on worktree path; response omits branches",
			"dir", dirPath, "error", branchesErr)
	}

	resp := &leapmuxv1.InspectBranchDeletionResponse{
		IsWorktree: info.IsWorktree,
		BranchName: branchOrShortSHA(info),
		GitState:   snap.toProto(branchName),
	}
	if info.IsWorktree {
		resp.WorktreePath = info.TopLevel
		// Look up the worktree DB row so the dialog can tell a tracked
		// worktree (has a row, so closing its tabs with REMOVE actually
		// deletes the dir) from an untracked one. Treat sql.ErrNoRows as
		// "untracked worktree" and return worktree_id="" so the dialog
		// toasts honestly instead of promising a removal the coupled
		// tab-close path can't make.
		// Surface every other lookup error so a transient DB failure
		// doesn't silently strip the id and force the fallback path.
		wt, wtErr := svc.Queries.GetWorktreeByPath(ctx, pathutil.Canonicalize(info.TopLevel))
		if wtErr == nil {
			resp.WorktreeId = wt.ID
		} else if !errors.Is(wtErr, sql.ErrNoRows) {
			return nil, wtErr
		}
		// The removal verdict rides on the OPEN-time response so the dialog
		// disables its Delete button before the user arms a destructive
		// two-click confirm. `info` is already resolved, so this costs one
		// `git worktree list` and no second rev-parse.
		//
		// A probe that cannot answer leaves the field empty and says so in
		// error_hint, exactly as inspectLastTabClose does: an unknown verdict
		// must not read as "blocked", because that would hide a removal the
		// user can still have.
		if reason, reasonErr := svc.worktreeRemovalBlockedReason(ctx, info.TopLevel, info); reasonErr != nil {
			slog.Warn("inspectBranchDeletion: worktree removal preflight failed; offering the removal unqualified",
				"dir", dirPath, "worktree_path", info.TopLevel, "error", reasonErr)
			resp.ErrorHint = "could not check whether git will remove this worktree" +
				truncateGitHint(reasonErr.Error(), maxDegradedHintDetail)
		} else {
			resp.WorktreeRemovalBlockedReason = reason
		}
	} else {
		// Worktree path renders no branch picker — saving the bytes.
		// Non-worktree path needs the candidates for the switch-to
		// dropdown; filtering out the doomed branch happens client-side.
		resp.Branches = branches
	}
	return resp, nil
}

// inspectWorktreeRemoval reports whether `git worktree remove` can run against
// the working tree at dirPath. It is the RPC face of worktreeRemovalBlockedReason,
// which DeleteBranchDialog calls at CONFIRM time. That dialog hands the removal
// to the coupled tab closes and dismisses itself, so a refusal that arrives
// later has no dialog left to render it.
func (svc *Service) inspectWorktreeRemoval(ctx context.Context, dirPath string) (*leapmuxv1.InspectWorktreeRemovalResponse, error) {
	reason, err := svc.worktreeRemovalBlockedReason(ctx, dirPath, nil)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.InspectWorktreeRemovalResponse{BlockedReason: reason}, nil
}

// worktreeRemovalBlockedReason is the single definition of when `git worktree
// remove` is refused. It returns the user-facing sentence, or "" when nothing
// known refuses the removal. It reaches the clients three ways: the RPC above,
// and the two inspects they already fetch -- inspectLastTabClose's WORKTREE
// prompt and inspectBranchDeletion -- where the dialogs and `control tab close`
// learn it at no extra round trip.
//
// It reaches the removal site too. removeWorktreeIfLastReference calls it
// inside the per-worktree removal lock it already holds, so a client that
// ignores the verdict is still refused at the line that runs the removal, and a
// `git worktree lock` taken after a dialog opened beats the answer that dialog
// was given. A refusal this does NOT predict (a permission error, a file
// another process holds open) still reaches `git worktree remove`, and
// removeWorktreeFromDisk tells one of those apart from a removal that had
// nothing left to do with gitStillListsWorktree.
//
// Every refusal comes from ONE source, `git worktree list`, so the verdict
// states what git itself records instead of a guess assembled from several
// probes:
//
//   - git does not list the path as a working tree of this repository,
//   - it is the repository's MAIN working tree, which git removes never,
//   - `git worktree lock` holds it, which the single `--force` of
//     removeWorktreeFromDisk does not override.
//
// Each one is a property of the repository, so it holds whether the close runs
// or not. That is what makes a block trustworthy.
//
// A live reference count ("a tab outside this branch group still holds the
// worktree") is deliberately NOT a blocking reason, although the worker can
// read one. The close DROPS those links, so a count read here describes a state
// the close then changes, and a block on it would refuse removals that would
// have succeeded. The same holds for an untracked worktree, which the close
// degrades to KEEP. Both stay with the close, which reports what actually
// happened -- see worktreeRemovalToast on the frontend.
//
// A probe that cannot answer returns an ERROR, never a block. Every caller
// fails open on an error and lets the close report the real outcome, which is
// what every close did before the preflight existed. A block the worker cannot
// confirm refuses a removal the user can actually have, and it refuses it in
// the one dialog that would otherwise have gone through.
//
// info is the rev-parse result for dirPath when the caller already holds one,
// and nil when it does not.
func (svc *Service) worktreeRemovalBlockedReason(ctx context.Context, dirPath string, info *gitPathInfo) (string, error) {
	repository, target, err := svc.worktreeListingFor(ctx, dirPath, info)
	if err != nil {
		return "", err
	}
	entries, err := listRepositoryWorktrees(ctx, repository)
	if err != nil {
		return "", err
	}
	entry := worktreeEntryFor(entries, target)
	switch {
	case entry == nil:
		// git matches a removal argument against the paths it recorded, so a
		// path it does not list is one `git worktree remove` refuses with "is
		// not a working tree". A directory the user moved with `mv` instead of
		// `git worktree move` is the common cause.
		return "git no longer lists this directory as a working tree of the repository, so it cannot remove it.", nil
	case entry.GetIsMain():
		return "This is the repository's main working tree. git removes linked worktrees only.", nil
	case entry.GetLocked():
		if reason := entry.GetLockReason(); reason != "" {
			return fmt.Sprintf("This worktree is locked (%s). Unlock it with `git worktree unlock` first.", reason), nil
		}
		return "This worktree is locked. Unlock it with `git worktree unlock` first.", nil
	}
	return "", nil
}

// worktreeListingFor retains repository access after a tracked checkout disappears.
func (svc *Service) worktreeListingFor(ctx context.Context, dirPath string, info *gitPathInfo) (repository gitutil.Repository, target string, err error) {
	if info == nil {
		probed, probeErr := queryGitPathInfo(ctx, dirPath)
		if probeErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return gitutil.Repository{}, "", errors.Join(ctxErr, probeErr)
			}
			wt, dbErr := svc.Queries.GetWorktreeByPath(ctx, pathutil.CanonicalizeAbsent(dirPath))
			if dbErr != nil {
				return gitutil.Repository{}, "", probeErr
			}
			return gitutil.Repository{GitDir: wt.RepoGitDir}, wt.WorktreePath, nil
		}
		info = probed
	}
	return gitutil.Repository{GitDir: info.CommonDir}, info.TopLevel, nil
}

// worktreeEntryFor finds the `git worktree list` entry for one working-tree
// path, or nil when git does not list it.
//
// Both sides are canonicalized because they come from different sources: git
// prints the path it recorded at `worktree add` time, while the caller carries
// a rev-parse result. On macOS those two spellings differ by the /var ->
// /private/var symlink alone, and a raw string compare then matches nothing --
// which would silently turn every lock check into "not listed". The compare
// itself is pathutil.SamePath, not ==, because Canonicalize falls back to
// filepath.Clean when it cannot resolve a path, and a cleaned Windows path
// still differs from its match by letter case alone.
func worktreeEntryFor(entries []*leapmuxv1.GitWorktreeEntry, path string) *leapmuxv1.GitWorktreeEntry {
	target := pathutil.Canonicalize(path)
	for _, entry := range entries {
		if pathutil.SamePath(pathutil.Canonicalize(entry.GetPath()), target) {
			return entry
		}
	}
	return nil
}

// inspectBranchChange reads path info and branches in one errgroup.
// ChangeBranchDialog opens against a fixed (workerId, gitToplevel) and needs both;
// returning them in a single RPC shares one queryGitPathInfo call instead of
// repeating it in GetGitInfo and ListGitBranches. The dialog requests working-tree
// state separately when the active mode needs a dirty-tree warning.
//
// Failure model mirrors inspectBranchDeletion: errNotGitRepo from the
// path probe surfaces as "not a git repository"; any other goroutine's
// failure aborts the rest via gctx and returns the raw error.
func (svc *Service) inspectBranchChange(ctx context.Context, dirPath string) (*leapmuxv1.InspectBranchChangeResponse, error) {
	var (
		info     *gitPathInfo
		infoErr  error
		branches []*leapmuxv1.GitBranchEntry
	)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		info, infoErr = queryGitPathInfo(gctx, dirPath)
		// Surface the raw error so ctx.Canceled (from a sibling failure)
		// stays distinguishable from errNotGitRepo at g.Wait(). The
		// wait-handler below maps errNotGitRepo to "not a git
		// repository" and surfaces everything else verbatim.
		return infoErr
	})
	g.Go(func() error {
		// `git for-each-ref` works from any subdir; passing dirPath lets
		// this race against queryGitPathInfo instead of waiting for the
		// resolved RepoRoot.
		b, err := listGitBranches(gctx, dirPath)
		if err != nil {
			return err
		}
		branches = b
		return nil
	})

	if err := g.Wait(); err != nil {
		// Only the canonical "git says this isn't a work tree" signal
		// (errNotGitRepo) maps to the user-facing "not a git
		// repository". A ctx.Canceled / DeadlineExceeded / permission
		// error stored in infoErr by a sibling-cancelled goroutine must
		// NOT be conflated with that — earlier revisions wrapped every
		// queryGitPathInfo failure as errNotGitRepo, which silently
		// turned dialog dismissals and probe timeouts into "this isn't
		// a repo" toasts against real repos.
		if errors.Is(infoErr, errNotGitRepo) {
			return nil, errors.New("not a git repository")
		}
		return nil, err
	}

	return &leapmuxv1.InspectBranchChangeResponse{
		RepoRoot:       info.RepoRoot,
		Toplevel:       info.TopLevel,
		IsWorktree:     info.IsWorktree,
		CurrentBranch:  branchOrShortSHA(info),
		AttachedBranch: info.BranchName,
		Branches:       branches,
	}, nil
}

// snapshotStatsPath returns the directory for gatherBranchSnapshot's diff
// and push probes. A linked worktree uses its already canonical info.TopLevel;
// other paths use pathutil.Canonicalize(dirPath). The hint comparison uses the
// same canonicalization, so equivalent path spellings do not trigger another
// snapshot. Canonicalize resolves symlinks when possible and otherwise cleans
// the path, using the host's native separators.
func snapshotStatsPath(info *gitPathInfo, dirPath string) string {
	if info != nil && info.IsWorktree {
		// info.TopLevel was already canonicalized by queryGitPathInfo.
		return info.TopLevel
	}
	return pathutil.Canonicalize(dirPath)
}

// branchSnapshot bundles the diff/push state captured by gatherBranchSnapshot.
type branchSnapshot struct {
	diffAdded     int32
	diffDeleted   int32
	diffUntracked int32
	hasChanges    bool
	push          pushStatus
}

func (s branchSnapshot) needsCloseWarning() bool {
	return s.hasChanges || s.push.hasUnpushedCommits() || s.push.RemoteMissing
}

func commitComparisonAdvisory(err error) string {
	return "could not check for unpushed commits before closing" +
		truncateGitHint(err.Error(), maxDegradedHintDetail)
}

// maxDegradedHintDetail caps how much of the underlying git error is appended
// to a degraded-close error_hint. gitutil.Output folds git's entire trimmed
// stderr into the error string, which for some failures (a corrupt index, a
// multi-ref dubious-ownership dump) can be many lines — a warn toast is the
// wrong surface for a wall of text. The cap keeps the actionable prefix
// (e.g. "fatal: detected dubious ownership ...") while letting the full
// diagnostic live in the slog.Warn above for server-side triage.
const maxDegradedHintDetail = 160

// truncateGitHint renders the appended-detail suffix for a degraded-close
// error_hint: `: <detail>` when non-empty and within the cap, `: <truncated>`
// when over, or "" when there is nothing useful to surface. It trims only the
// first line of a multi-line git stderr so the hint stays a single toast line.
func truncateGitHint(detail string, cap int) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	if i := strings.IndexByte(detail, '\n'); i >= 0 {
		detail = detail[:i]
	}
	if len(detail) > cap {
		detail = detail[:cap-1] + "…"
	}
	return ": " + detail
}

// toProto projects the snapshot onto the shared BranchGitState submessage
// that both InspectLastTabClose and InspectBranchDeletion responses embed.
func (s branchSnapshot) toProto(branchName string) *leapmuxv1.BranchGitState {
	return &leapmuxv1.BranchGitState{
		DiffAdded:             s.diffAdded,
		DiffDeleted:           s.diffDeleted,
		DiffUntracked:         s.diffUntracked,
		Comparison:            s.push.Comparison,
		HasUncommittedChanges: s.hasChanges,
		UpstreamExists:        s.push.UpstreamExists,
		RemoteBranchMissing:   s.push.RemoteMissing,
		OriginExists:          s.push.OriginExists,
		CanPush:               s.push.CanPush(branchName),
		Publication:           s.push.Publication,
	}
}

// gatherBranchSnapshot keeps commit comparison failures in the typed result
// so the delete dialog can still show the verified diff and configuration.
func gatherBranchSnapshot(ctx context.Context, statsPath, branchName string) (branchSnapshot, error) {
	snap, comparisonErr, err := gatherCloseSnapshot(ctx, statsPath, branchName)
	if comparisonErr != nil && err == nil {
		slog.Warn("inspect branch: could not compare commits", "dir", statsPath, "branch", branchName, "error", comparisonErr)
	}
	return snap, err
}

// gatherCloseSnapshot runs the diff and push inspection concurrently. The
// caller can still use the verified diff when commit comparison fails.
//
// Returns:
//   - snap: always populated up to whichever halves succeeded.
//   - pushErr: an operational commit comparison failure.
//   - err: non-nil iff DIFF failed — the caller's hard-degrade trigger,
//     because a failed diff means the uncommitted-work signal itself is
//     gone and the close must warn. A push-only failure (err == nil,
//     pushErr != nil) preserves the diff and any verified push facts.
func gatherCloseSnapshot(ctx context.Context, statsPath, branchName string) (snap branchSnapshot, pushErr error, err error) {
	g, gctx := errgroup.WithContext(ctx)
	var diffErr error
	g.Go(func() error {
		a, d, u, hc, e := diffStatsForPath(gctx, statsPath)
		diffErr = e
		snap.diffAdded, snap.diffDeleted, snap.diffUntracked, snap.hasChanges = a, d, u, hc
		return nil
	})
	g.Go(func() error {
		ps, e := pushStatusForPath(gctx, statsPath, branchName)
		snap.push = ps
		if e != nil {
			pushErr = fmt.Errorf("failed to inspect push status: %w", e)
		}
		return nil
	})
	_ = g.Wait()
	if diffErr != nil {
		return snap, pushErr, fmt.Errorf("failed to inspect diff stats: %w", diffErr)
	}
	return snap, pushErr, nil
}

// checkoutBranchInDir runs `git checkout <branch>` (or
// `git checkout -b <local> --track <remote>` for a remote-tracking ref
// without a matching local branch) in the given working directory.
// Returns a *gitutil.BranchNameError when branch is invalid — it unwraps
// to gitutil.ErrInvalidArgument so runBranchMutation surfaces it as
// InvalidArgument.
//
// Validate the input before probing Git. Validate a stripped local name only
// when a remote ref requires substitution or creation. A remote could push
// `refs/heads/--help` that fetch mirrors into `refs/remotes/origin/--help`,
// so StripRemotePrefix output is not safe to forward as a positional arg
// without a second ValidateBranchName pass.
func checkoutBranchInDir(ctx context.Context, workingDir, branch string) error {
	branch = strings.TrimSpace(branch)
	if err := gitutil.ValidateBranchName(branch); err != nil {
		return err
	}
	target := branch

	// When the input looks like a remote ref ("origin/foo"), one
	// `git show-ref refs/remotes/<target> refs/heads/<localName>` call
	// resolves both the remote-exists and local-exists probes in a
	// single fork instead of two sequential `git rev-parse --verify`s.
	if strings.Contains(target, "/") {
		localName := gitutil.StripRemotePrefix(target)
		// `refs/heads/<target>` exists iff the user picked a LOCAL
		// branch whose name happens to contain a slash (e.g. literal
		// "feature/auth"). In that case the prefix-strip heuristic
		// must NOT redirect to "auth": a non-origin remote
		// ("upstream/auth") shares its name with the local branch's
		// suffix, so silently substituting would land HEAD on the
		// wrong branch. Probing this ref first lets us short-circuit
		// the prefix-strip path when the user's pick is itself a
		// local branch.
		originalLocalRef := "refs/heads/" + target
		remoteRef := "refs/remotes/" + target
		localRef := "refs/heads/" + localName
		// Surface HasRefs failures rather than silently falling through to
		// `git checkout origin/foo`: with checkout.guess=false (set in some
		// corporate/hardened installs) that bare command lands on a
		// detached HEAD on the remote-tracking commit, and a user picking
		// "origin/foo" from the branch dropdown silently starts working
		// against dangling commits.
		found, err := gitutil.HasRefs(ctx, workingDir, originalLocalRef, remoteRef, localRef)
		if err != nil {
			return fmt.Errorf("failed to resolve %q: %w", branch, err)
		}
		if !found[originalLocalRef] && found[remoteRef] {
			if err := gitutil.ValidateBranchName(localName); err != nil {
				return err
			}
			if found[localRef] {
				// Verify the local branch isn't already tracking a
				// DIFFERENT remote before substituting. Without this
				// check, a repo with multiple remotes (origin + upstream
				// + fork) silently lands the user on a same-named local
				// that tracks a different remote. Example: local
				// `feature/auth` tracks `origin/feature/auth`; user
				// picks `upstream/feature/auth`; the substitution would
				// put HEAD on the origin-tracking local even though the
				// user explicitly chose upstream's branch.
				//
				// `branch.<localName>.remote` is the remote-name half
				// of the upstream config (the other half is
				// `branch.<localName>.merge`). We refuse substitution
				// ONLY when the local tracks a remote that DOESN'T
				// match the picked prefix. The "no upstream configured"
				// case is intentionally permitted: the local was
				// created without `--track` (common for branches the
				// user made before adding a remote), and substituting
				// onto it matches the historical UX (and what every
				// existing call site relied on). The substituting-onto-
				// a-divergent-tracking-branch case — the actual bug
				// behind this gate — only happens when the config IS
				// set and disagrees with the user's pick.
				slash := strings.IndexByte(branch, '/')
				if slash <= 0 {
					// Defensive: StripRemotePrefix's `/`-presence check
					// already guaranteed `branch` contains a `/` at a
					// positive index. Unreachable in practice but cheap
					// to gate.
					return fmt.Errorf("internal: cannot compute remote prefix for %q", branch)
				}
				remotePrefix := branch[:slash]
				cfg, configErr := readGitConfigRegexp(ctx, workingDir,
					fmt.Sprintf(`^branch\.%s\.remote$`, regexp.QuoteMeta(localName)))
				if configErr != nil {
					return fmt.Errorf("read local branch tracking configuration: %w", configErr)
				}
				localRemote := strings.TrimSpace(cfg["branch."+localName+".remote"])
				if localRemote != "" && localRemote != remotePrefix {
					return fmt.Errorf(
						"refusing to check out %q: a local branch %q already exists but tracks %q, not %q — rename the local or pick the remote-tracking variant explicitly",
						branch, localName, localRemote, remotePrefix,
					)
				}
				target = localName
			} else {
				stderr, err := gitutil.OutputStderr(ctx, workingDir, "checkout", "-b", localName, "--track", branch)
				if err != nil {
					return wrapGitErr("check out branch", stderr, err)
				}
				return nil
			}
		}
	}

	stderr, err := gitutil.OutputStderr(ctx, workingDir, "checkout", target)
	if err != nil {
		return wrapGitErr("check out branch", stderr, err)
	}
	return nil
}

// wrapGitErr formats a git subprocess failure as an error with the stderr
// trimmed in, falling back to the error message when stderr is empty.
func wrapGitErr(action, stderr string, err error) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = err.Error()
	}
	return &gitOperationError{message: fmt.Sprintf("failed to %s: %s", action, msg), cause: err}
}

type gitOperationError struct {
	message string
	cause   error
}

func (failure *gitOperationError) Error() string { return failure.message }
func (failure *gitOperationError) Unwrap() error { return failure.cause }

// switchToResolvesTo reports whether checkoutBranchInDir(switchTo) would
// collapse onto `target` via the remote-prefix-strip rule. The rule
// fires only when switchTo contains a `/`, the suffix after the first
// `/` equals target, the input is NOT itself an existing local branch,
// AND both `refs/remotes/<switchTo>` and `refs/heads/<target>` exist —
// mirroring the same gate checkoutBranchInDir applies before substituting
// localName. The probe is a single `git show-ref` fork.
//
// Returns (collides, err). The error path is fail-CLOSED: callers must
// treat a non-nil err as "might collide, refuse" rather than silently
// falling through to a destructive op. The probe runs under its own
// per-call timeout so a wedged `git show-ref` can't starve the calling
// branchMutationTimeout budget.
func switchToResolvesTo(parent context.Context, workingDir, switchTo, target string) (bool, error) {
	if !strings.Contains(switchTo, "/") {
		return false, nil
	}
	if gitutil.StripRemotePrefix(switchTo) != target {
		return false, nil
	}
	probeCtx, cancel := context.WithTimeout(parent, gitReadTimeout)
	defer cancel()
	// `refs/heads/<switchTo>` rules the prefix-strip path out: when the
	// caller picked a literal local branch whose name happens to
	// collide with `<remote>/<target>`, checkoutBranchInDir defers to
	// the local. switchToResolvesTo must do the same so a delete with
	// `switch_to = "feature/foo"` (local) against `branch_to_delete = "foo"`
	// is not falsely rejected as a self-collision.
	originalLocalRef := "refs/heads/" + switchTo
	remoteRef := "refs/remotes/" + switchTo
	localRef := "refs/heads/" + target
	found, err := gitutil.HasRefs(probeCtx, workingDir, originalLocalRef, remoteRef, localRef)
	if err != nil {
		return false, err
	}
	if found[originalLocalRef] {
		return false, nil
	}
	return found[remoteRef] && found[localRef], nil
}

// deleteBranchInDir force-deletes branchToDelete in workingDir. When switchTo
// is non-empty, it checks out switchTo first. When switchTo is empty and
// workingDir is not currently on branchToDelete (including detached HEAD), it
// deletes branchToDelete directly without changing HEAD. When switchTo is empty
// and workingDir is currently on branchToDelete, it switches to a local fallback
// branch (main, master, or the sole remaining local branch) before deleting.
//
// If checkout succeeds but deletion fails, it keeps the checkout and returns
// the deletion error. Invalid-argument returns wrap gitutil.ErrInvalidArgument
// so runBranchMutation surfaces them as InvalidArgument.
//
// `parent` is expected to be a generous outer ctx (e.g. 2*branchMutationTimeout)
// rather than a single branchMutationTimeout-limited ctx: each phase
// applies its own branchMutationTimeout, and sharing a single 30s budget
// across checkout + delete would let a slow first phase starve the
// second.
func deleteBranchInDir(parent context.Context, workingDir, branchToDelete, switchTo string) error {
	return deleteBranchInDirWithInfo(parent, workingDir, nil, branchToDelete, switchTo)
}

func deleteBranchInDirWithInfo(parent context.Context, workingDir string, current *gitPathInfo, branchToDelete, switchTo string) error {
	branchToDelete = strings.TrimSpace(branchToDelete)
	switchTo = strings.TrimSpace(switchTo)
	if err := gitutil.ValidateBranchName(branchToDelete); err != nil {
		return err
	}

	if switchTo == "" {
		if current == nil {
			probeCtx, cancel := context.WithTimeout(parent, gitReadTimeout)
			info, err := queryGitPathInfo(probeCtx, workingDir)
			cancel()
			if err != nil {
				return err
			}
			current = info
		}
		if current.BranchName != branchToDelete {
			deleteCtx, cancelDelete := context.WithTimeout(parent, branchMutationTimeout)
			defer cancelDelete()
			return gitutil.DeleteBranch(deleteCtx, workingDir, branchToDelete)
		}
		probeCtx, cancel := context.WithTimeout(parent, gitReadTimeout)
		chosen, err := pickDefaultSwitchBranch(probeCtx, gitutil.Repository{GitDir: current.CommonDir}, branchToDelete)
		cancel()
		if err != nil {
			return err
		}
		switchTo = chosen
	} else {
		// Plain string equality is insufficient: checkoutBranchInDir
		// transparently resolves a remote ref like `origin/main` to the
		// local `main` when both refs exist, so picking `origin/main` while
		// on `main` would slip past the guard, the checkout below would be
		// a no-op, and `git branch -D main` would then fail with "cannot
		// delete branch checked out at ...". Reject the resolved-collision
		// case up front with the same InvalidArgument shape so the dialog
		// surfaces a clear message instead of a downstream git error.
		//
		// Fail-CLOSED on probe error: a transient `git show-ref` failure
		// (index.lock contention, slow disk, dubious-ownership) must NOT
		// silently let the destructive op proceed. Returning the probe
		// error here parks HEAD on its current branch and lets the user
		// retry once the underlying issue clears.
		if branchToDelete == switchTo {
			return fmt.Errorf("switch_to_branch must differ from branch_to_delete: %w", gitutil.ErrInvalidArgument)
		}
		collides, probeErr := switchToResolvesTo(parent, workingDir, switchTo, branchToDelete)
		if probeErr != nil {
			return fmt.Errorf("failed to validate switch_to_branch: %w", probeErr)
		}
		if collides {
			return fmt.Errorf("switch_to_branch must differ from branch_to_delete: %w", gitutil.ErrInvalidArgument)
		}
	}

	checkoutCtx, cancelCheckout := context.WithTimeout(parent, branchMutationTimeout)
	defer cancelCheckout()
	if err := checkoutBranchInDir(checkoutCtx, workingDir, switchTo); err != nil {
		return err
	}

	deleteCtx, cancelDelete := context.WithTimeout(parent, branchMutationTimeout)
	defer cancelDelete()
	if delErr := gitutil.DeleteBranch(deleteCtx, workingDir, branchToDelete); delErr != nil {
		// Do NOT roll back the checkout: the user explicitly picked
		// `switch_to` (or a fallback branch) as their destination, so
		// leaving HEAD on it is the least-surprising outcome on partial
		// failure. An earlier revision tried to restore HEAD to
		// `branchToDelete`, but that assumed the user was originally on
		// `branchToDelete` — which only holds when DeleteBranch was
		// invoked from a current-branch context. From the sidebar context
		// menu the user can pick any branch, so restoring to
		// `branchToDelete` parks them on a branch they may have never been
		// on. Surface the delete error verbatim and let the dialog tell the
		// user the switch succeeded but the delete didn't.
		return delErr
	}
	return nil
}

// pickDefaultSwitchBranch chooses a local fallback branch to check out before
// deleting the currently checked-out branch when switch_to_branch is omitted:
// prefer main, else master, else the sole remaining local branch.
func pickDefaultSwitchBranch(ctx context.Context, repository gitutil.Repository, branchToDelete string) (string, error) {
	out, err := repository.Output(ctx, "for-each-ref", "--format=%(refname)", "refs/heads")
	if err != nil {
		return "", fmt.Errorf("failed to list local branches: %w", err)
	}
	const headsPrefix = "refs/heads/"
	var (
		hasMain     bool
		hasMaster   bool
		otherLocals []string
	)
	for _, ref := range gitutil.ParseLines(out) {
		name, ok := strings.CutPrefix(ref, headsPrefix)
		if !ok || name == "" || name == branchToDelete {
			continue
		}
		switch name {
		case "main":
			hasMain = true
		case "master":
			hasMaster = true
		}
		otherLocals = append(otherLocals, name)
	}
	switch {
	case hasMain:
		return "main", nil
	case hasMaster:
		return "master", nil
	case len(otherLocals) == 1:
		return otherLocals[0], nil
	default:
		return "", fmt.Errorf("cannot choose a branch to switch to before deleting current branch %q; specify switch_to_branch: %w", branchToDelete, gitutil.ErrInvalidArgument)
	}
}

// createBranchInDir runs `git checkout -b <newBranch> [<baseBranch>]` in
// the given working directory. Validates both newBranch and baseBranch
// with the git-check-ref-format rules before invoking git — without the
// baseBranch validation an authenticated caller can inject git flags
// (`-f`, `--orphan`, `-c<k>=<v>`) through the base-branch field, since
// it lands in argv as a positional after `-b <newBranch>`.
func validateBranchCreationArgs(newBranch, baseBranch string) (string, string, error) {
	newBranch = strings.TrimSpace(newBranch)
	if err := gitutil.ValidateBranchName(newBranch); err != nil {
		return "", "", err
	}
	baseBranch = strings.TrimSpace(baseBranch)
	if baseBranch != "" {
		if err := gitutil.ValidateBranchName(baseBranch); err != nil {
			return "", "", err
		}
	}
	return newBranch, baseBranch, nil
}

func createBranchInDir(ctx context.Context, workingDir, newBranch, baseBranch string) error {
	newBranch, baseBranch, err := validateBranchCreationArgs(newBranch, baseBranch)
	if err != nil {
		return err
	}
	args := []string{"checkout", "-b", newBranch}
	if baseBranch != "" {
		args = append(args, baseBranch)
	}
	stderr, err := gitutil.OutputStderr(ctx, workingDir, args...)
	if err != nil {
		return wrapGitErr("create branch", stderr, err)
	}
	return nil
}

// pushBranch commits uncommitted changes and pushes the current branch from
// workingDir. The RPC handler requires a live tab in this directory before
// calling pushBranch.
func (svc *Service) pushBranch(ctx context.Context, workingDir string) error {
	tabCtx, err := svc.loadGitContextForDir(ctx, workingDir)
	if err != nil {
		return err
	}

	lockedRepoGitDir := tabCtx.repoGitDir
	var commitDir string

	// Hold the repo mutex while reading push configuration, checking for
	// changes, staging, and committing. This serializes the checkout with
	// other LeapMux operations that can take Git's index.lock.
	//
	// Run the network push after releasing the index lock. The explicit branch
	// refspec keeps a later checkout from choosing a different branch to push.
	// Git resolves that branch's current commit when the push runs.
	// Holding across the push made every unrelated
	// `worktree add` (a second agent starting in this repo) or `checkout` wait for
	// up to pushBranchTimeout, and sync.Mutex is not ctx-aware, so it kept waiting
	// even after its own startup context was cancelled.
	var push pushStatus
	if err := svc.withGitIndexLock(lockedRepoGitDir, func() error {
		// Checkout uses this mutex too. Reload HEAD after taking it so the
		// commit and the explicit push target describe the same branch.
		current, err := svc.loadGitContextForDir(ctx, workingDir)
		if err != nil {
			return err
		}
		if !pathutil.SamePath(current.repoGitDir, lockedRepoGitDir) {
			return errors.New("git repository changed before push")
		}
		if current.branchName == "" {
			return errors.New("cannot push a detached HEAD")
		}
		// Validate the resolved branch before using it as a positional argument.
		if err := gitutil.ValidateBranchName(current.branchName); err != nil {
			return err
		}
		tabCtx = current
		commitDir = current.commitDir()
		readConfiguration := func() error {
			config, err := readPushConfiguration(ctx, commitDir, current.branchName)
			if err != nil {
				return err
			}
			if !config.OriginExists {
				return errors.New("cannot push: remote origin does not exist")
			}
			if !config.CanPush(current.branchName) {
				return errors.New("cannot push this branch")
			}
			push = config
			return nil
		}
		if err := readConfiguration(); err != nil {
			return err
		}
		hasChanges, err := dirtyTreeForPush(ctx, commitDir)
		if err != nil {
			return err
		}
		if !hasChanges {
			return nil
		}
		// Keep Git's diagnostic for index, permission, and hook failures.
		stderr, err := gitutil.OutputStderr(ctx, commitDir, "add", "-A")
		if err != nil {
			return wrapGitErr("git add", stderr, err)
		}
		stderr, err = gitutil.OutputStderr(ctx, commitDir, "commit", "-m", wipCommitMessage)
		if err != nil {
			return wrapGitErr("commit "+wipCommitMessage, stderr, err)
		}
		// A commit hook can configure an upstream. Use that configuration
		// to decide whether the push should set one.
		return readConfiguration()
	}); err != nil {
		return err
	}

	// Always name the branch, even when an upstream exists. A bare `git push`
	// resolves the refspec from the worktree's HEAD at push time, so with the lock
	// released a concurrent checkout in this directory could redirect the push to
	// a different branch. Naming it pins what we resolved under the lock.
	pushArgs := []string{"push"}
	if !push.UpstreamExists {
		pushArgs = append(pushArgs, "-u")
	}
	pushArgs = append(pushArgs, "origin", "refs/heads/"+tabCtx.branchName)
	stderr, err := gitutil.OutputStderr(ctx, commitDir, pushArgs...)
	if err != nil {
		return wrapGitErr("push", stderr, err)
	}
	return nil
}

// isDirty reports whether the working tree at `dir` has uncommitted
// changes via the lightweight `git status --porcelain` probe. Boolean-
// only — no numstat parsing, unlike diffStatsForPath.
func isDirty(ctx context.Context, dir string) (bool, error) {
	status, err := gitutil.Output(ctx, dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(status) != "", nil
}

// dirtyTreeForPush decides whether the commit-dir has uncommitted changes
// the WIP-commit step should sweep up.
//
// Always probes at push time. The caller's snapshot may have raced an
// out-of-band file write or commit (another agent, an external editor,
// a terminal `git commit`) in the inspect→push interval, and trusting
// the stale hint either skips a real WIP commit or pushes an empty WIP
// commit. The probe is one `git status --porcelain` fork — cheap next to
// the push itself.
func dirtyTreeForPush(ctx context.Context, dir string) (bool, error) {
	dirty, err := isDirty(ctx, dir)
	if err != nil {
		return false, fmt.Errorf("failed to inspect git status: %w", err)
	}
	return dirty, nil
}

// userID scopes working-directory lookup for payload-backed tabs.
func (svc *Service) loadTabGitContextForClose(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string) (*tabGitContext, bool, error) {
	workingDir, err := svc.getTabWorkingDir(ctx, tabType, tabID, userID)
	if err != nil {
		return nil, false, err
	}
	tabCtx, err := svc.loadGitContextForDir(ctx, workingDir)
	var info *gitPathInfo
	if tabCtx != nil {
		info = tabCtx.pathInfo
	}
	atTopLevel, err := svc.verifyGitCheckoutForClose(ctx, newOwnedTabKey(tabType, tabID, userID), workingDir, info, err)
	return tabCtx, atTopLevel, err
}

// verifyGitCheckoutForClose considers tracked worktree identity separately
// from discovery, which can find an enclosing checkout after metadata disappears.
func (svc *Service) verifyGitCheckoutForClose(ctx context.Context, key ownedTabKey, workingDir string, info *gitPathInfo, gitErr error) (bool, error) {
	var directory, topLevel string
	if gitErr != nil {
		var absent *notGitRepoErr
		if !errors.As(gitErr, &absent) {
			return false, gitErr
		}
		if absent.underlying != nil {
			return false, absent.underlying
		}
		directory = absent.directory
	} else {
		directory, topLevel = info.Directory, info.TopLevel
		if directory == "" {
			// The optional filesystem scan had no slot. Ask Git where it
			// entered the working tree, including when the path is a symlink.
			prefix, err := gitutil.Output(ctx, workingDir, "rev-parse", "--show-prefix")
			return err == nil && prefix == "\n", err
		}
		atTop, err := sameDiscoveryDirectory(ctx, directory, topLevel)
		if err != nil || atTop {
			return atTop, err
		}
	}
	candidates, err := closeCheckoutAncestors(ctx, directory, topLevel)
	if err != nil {
		return false, fmt.Errorf("check the Git checkout directory: %w", err)
	}
	if len(candidates) == 0 {
		return false, gitErr
	}
	if _, err := svc.Queries.GetWorktreeByPaths(ctx, candidates); err == nil {
		return false, errTrackedCheckoutMissingGit
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("look up the tracked worktree: %w", err)
	}
	// The tab link can identify a directory whose spelling differs from the
	// stored path. A file tab can also link to a different checkout altogether.
	tracked, err := svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{
		TabType: key.tabType, TabID: key.tabID, UserID: key.userID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, gitErr
	}
	if err != nil {
		return false, fmt.Errorf("look up the tab's worktree: %w", err)
	}
	for _, candidate := range candidates {
		matches, err := sameDiscoveryDirectory(ctx, candidate, tracked.WorktreePath)
		if err != nil {
			return false, fmt.Errorf("check the tracked worktree directory: %w", err)
		}
		if matches {
			return false, errTrackedCheckoutMissingGit
		}
	}
	return false, gitErr
}

var errTrackedCheckoutMissingGit = errors.New("the tracked worktree has no readable Git metadata")

// closeCheckoutAncestors stops at a verified Git root so a nested repository
// keeps its own close behavior.
func closeCheckoutAncestors(ctx context.Context, directory, topLevel string) ([]string, error) {
	var candidates []string
	for ancestor := directory; filepath.IsAbs(ancestor); ancestor = filepath.Dir(ancestor) {
		atTop, err := sameDiscoveryDirectory(ctx, ancestor, topLevel)
		if err != nil {
			return nil, err
		}
		if atTop {
			return candidates, nil
		}
		candidates = append(candidates, ancestor)
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
	if topLevel != "" {
		return nil, nil
	}
	return candidates, nil
}

func sameDiscoveryDirectory(ctx context.Context, first, second string) (bool, error) {
	if pathutil.SamePath(first, second) {
		return true, nil
	}
	if !strings.EqualFold(first, second) {
		return false, nil
	}
	same, err := gitutil.SameRepositoryDirectory(ctx, first, second)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return same, err
}

// loadGitContextForDir resolves the Git context for close inspection and push.
func (svc *Service) loadGitContextForDir(ctx context.Context, workingDir string) (*tabGitContext, error) {
	info, err := queryGitPathInfo(ctx, workingDir)
	if err != nil {
		if errors.Is(err, errNotGitRepo) {
			return nil, &gitOperationError{message: "tab is not in a git repository", cause: err}
		}
		return nil, fmt.Errorf("read tab git context: %w", err)
	}

	branchName := info.BranchName
	var worktreeRoot string
	if info.IsWorktree {
		worktreeRoot = info.TopLevel
	}
	tabCtx := &tabGitContext{
		workingDir:   workingDir,
		repoRoot:     info.RepoRoot,
		repoGitDir:   info.CommonDir,
		branchName:   branchName,
		worktreeRoot: worktreeRoot,
		isWorktree:   info.IsWorktree,
		pathInfo:     info,
	}

	if tabCtx.isWorktree {
		wt, err := svc.Queries.GetWorktreeByPath(ctx, worktreeRoot)
		if err == nil {
			tabCtx.worktreeID = wt.ID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	return tabCtx, nil
}

// errNoTabWorkingDir marks a tab that never had a working directory, as opposed
// to one whose directory is unreadable. An IMAGE tab opened with no originating
// tab stores a blank by design (see resolveTabPayloadWorkingDir), so no git state
// was ever in scope for it -- a close that skips the inspection skipped nothing.
var errNoTabWorkingDir = errors.New("tab has no working directory recorded")

// getTabWorkingDir resolves the directory a tab's git questions are answered
// from. Every tab type has one: agents and terminals carry it on their own row,
// and a payload-backed tab (FILE or IMAGE) carries the working dir of the tab it
// was opened from (see the worker_tab_payloads.working_dir column comment).
//
// userID is only consulted for payload-backed tabs -- FILE and IMAGE -- whose
// ids are unique within a user
// rather than globally — worker_tab_payloads is keyed by (user_id, tab_id), so the
// owner is half the lookup. AGENT/TERMINAL ids are minted server-side and
// globally unique, so their callers may pass "" HERE.
//
// That latitude stops at this function. `hasOtherNonWorktreeTabOnBranch` takes
// the same string and requires a real owner whatever the closing tab's type is,
// because its payload-backed scan always runs: an agent close still has to see
// the user's file and image tabs to know whether it is the last tab on the
// branch.
func (svc *Service) getTabWorkingDir(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string) (string, error) {
	dir, err := svc.readTabWorkingDir(ctx, tabType, tabID, userID)
	if err != nil {
		return "", err
	}
	// All three working_dir columns are `NOT NULL DEFAULT ''`, so "absent" and
	// "empty" are the same value at rest, and `git -C ""` does not fail -- it
	// answers for the worker process's own cwd, exactly like the relative dirs
	// normalizeWorkingDir refuses at the write points. Refusing the blank here
	// covers every row those writers did not produce with one check instead of
	// three per-type column constraints.
	if dir == "" {
		return "", fmt.Errorf("tab %q has no working directory recorded: %w", tabID, errNoTabWorkingDir)
	}
	return dir, nil
}

func (svc *Service) readTabWorkingDir(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID string) (string, error) {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		agentRow, err := svc.Queries.GetAgentByID(ctx, tabID)
		if err != nil {
			return "", err
		}
		return agentRow.WorkingDir, nil
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		terminalRow, err := svc.Queries.GetTerminal(ctx, tabID)
		if err != nil {
			return "", err
		}
		return terminalRow.WorkingDir, nil
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE:
		payload, err := svc.TabPayloads.Get(ctx, userID, tabID)
		if err != nil {
			return "", fmt.Errorf("resolve tab payload working dir: %w", err)
		}
		return payload.GetWorkingDir(), nil
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACT:
		return "", errNoTabWorkingDir
	default:
		return "", errors.New("unsupported tab type")
	}
}

// branchProbeConcurrency caps the number of `git rev-parse` forks a single
// hasOtherNonWorktreeTabOnBranch CALL may have in flight at once. The probes
// are CPU+IO light but each forks a subprocess; 6 keeps the worker from
// thrashing on workspaces with hundreds of open tabs while still hiding
// rev-parse latency for the typical few-tab case.
//
// Enforced by branchInfoProbe, which is allocated once per call and shared by
// every per-type scan under it. It used to be a SetLimit on each scan's OWN
// errgroup -- and those scans run concurrently, so the number here was the
// number per SCAN: 12 with agents+terminals, 18 once the file-tab scan landed,
// 24 for the next tab type. Holding the budget at the fork site instead makes
// it independent of how the callers are fanned out.
const branchProbeConcurrency = 6

// hasOtherNonWorktreeTabOnBranch reports whether another open agent,
// terminal or payload-backed tab shares the given common directory and branchName.
// Payload-backed tabs count even when no agent or terminal remains open.
//
// userID scopes the payload-backed scan only; see getTabWorkingDir.
func (svc *Service) hasOtherNonWorktreeTabOnBranch(ctx context.Context, tabType leapmuxv1.TabType, tabID, userID, repoGitDir, branchName string) (bool, error) {
	// Require an owner before querying tab_locations. Payload-backed rows
	// require this owner filter; an empty owner would omit those siblings.
	owner, ok := userid.New(userID)
	if !ok {
		return false, errors.New("branch sibling scan: owner required to scope the payload-backed scan")
	}

	// gitPathInfo lookups dedupe at two levels:
	//   - `cache` persists results so post-completion lookups skip the fork
	//     (matters when two terminals share a workingDir and the second
	//     probe runs after the first has finished).
	//   - `sf` coalesces in-flight lookups so concurrent misses for the
	//     same key wait on the first goroutine instead of each forking
	//     their own rev-parse (matters when an agent and terminal in the
	//     same dir race to probe, and now when a file tab shares the dir
	//     of the agent it was opened from — the common case, not a corner).
	probe := newBranchInfoProbe(branchProbeConcurrency)

	// One cancellable ctx so the first match aborts the remaining in-flight
	// rev-parse calls.
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// ONE query over `tab_locations`, which is where the per-type rules live now
	// -- which tables hold tabs, what "open" means for each (agents/terminals
	// stamp closed_at; a file tab is hard-deleted, so presence IS openness), and
	// which types carry an owner. This used to be three hand-written SELECTs
	// fanned out across three goroutines, so each of those rules was stated three
	// times and a fourth tab type would have needed a fourth copy.
	//
	// The owner predicate is why a blank owner is refused at the top of this
	// function rather than passed through. `getTabWorkingDir` tells AGENT/TERMINAL
	// callers they may pass "" -- their ids are globally unique -- and this scan
	// takes that same string. Bound blank, `user_id = ?` would match no file-tab
	// row (the table's CHECK forbids a blank owner), so the FILE branch would
	// silently report "no siblings": closing the last agent on a branch would
	// announce itself as the last tab with the user's file tab still open on it,
	// and offer to delete the branch.
	//
	// Blank working dirs are dropped in SQL for the reason `getTabWorkingDir`
	// refuses one: `git -C ""` does not fail, it answers for the worker process's
	// own cwd, so a blank row would be matched against an unrelated repository.
	dirs, err := svc.collectTabDirs(gctx, `
		SELECT tab_type, tab_id, working_dir
		FROM tab_locations
		WHERE working_dir <> '' AND (user_id = '' OR user_id = ?)`,
		[]any{owner.String()}, tabType, tabID)
	if err != nil {
		return false, err
	}

	probeG, probeCtx := errgroup.WithContext(gctx)
	// Goroutine bound. The FORK budget lives on the probe (see
	// branchProbeConcurrency), which is what makes it per-call rather than
	// per-scan.
	probeG.SetLimit(branchProbeConcurrency)
	var hit atomic.Bool
	for _, dir := range dirs {
		if hit.Load() {
			break
		}
		probeG.Go(func() error {
			if hit.Load() {
				return nil
			}
			matches, err := probe.matches(probeCtx, dir, repoGitDir, branchName)
			if err == nil && matches {
				hit.Store(true)
				cancel()
			}
			return nil
		})
	}
	_ = probeG.Wait()
	return hit.Load(), nil
}

// collectTabDirs reads (tab_type, tab_id, working_dir) rows into a slice of
// working directories, excluding the caller's tab. It finishes reading and
// closes the row iterator before the caller starts Git probes. The row loop
// checks ctx between scans so caller cancellation can stop the drain.
//
// The self-skip matches on (tab_type, tab_id), not on tab_id alone. Across the
// unified relation an id is not unique by itself: agent and terminal ids are
// globally unique, but a payload-backed tab id is minted client-side as
// `<kind>-<millis>-<counter>` and only unique within a user, so a bare id match
// could drop a DIFFERENT tab that happens to share the string -- counting one
// fewer sibling and prompting to delete a branch someone is still on.
func (svc *Service) collectTabDirs(ctx context.Context, query string, args []any, selfType leapmuxv1.TabType, selfID string) ([]string, error) {
	return svc.collectTabDirsExcluding(ctx, query, args, map[tabTypeIDKey]struct{}{
		{tabType: selfType, tabID: selfID}: {},
	})
}

func (svc *Service) collectTabDirsExcluding(ctx context.Context, query string, args []any, closing map[tabTypeIDKey]struct{}) ([]string, error) {
	rows, err := svc.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close row iterator", "error", closeErr)
		}
	}()
	var dirs []string
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var tabType int32
		var id, workingDir string
		if err := rows.Scan(&tabType, &id, &workingDir); err != nil {
			return nil, err
		}
		if _, isClosing := closing[tabTypeIDKey{tabType: leapmuxv1.TabType(tabType), tabID: id}]; isClosing {
			continue
		}
		dirs = append(dirs, workingDir)
	}
	return dirs, rows.Err()
}

// userOwnsLiveTabInDir reports whether `workingDir` is the working dir of some
// OPEN tab this caller owns.
//
// The authorization floor for a client-supplied directory that a mutating git
// chain (`add -A`, `commit`, `push`) will run in. Naming a tab id used to give
// this implicitly -- you could only push where a tab you could name lived -- and
// this restores the same guarantee without the single-anchor fragility that
// indirection carried.
//
// Exact match, not containment: every client that pushes is sending back a
// `working_dir` it received from this worker for a tab it can see, so an exact
// comparison is what that value supports. A prefix check would additionally
// admit every parent directory of a tab's dir, up to and including the
// filesystem root.
func (svc *Service) userOwnsLiveTabInDir(ctx context.Context, owner userid.UserID, workingDir string) (bool, error) {
	// `user_id = ''` is the agent/terminal branch: those ids are globally unique
	// and carry no owner in `tab_locations` (see the view's doc), and the git
	// handlers already require the worker's owner, so matching them here is
	// the same reach a tab id gave.
	var n int
	err := svc.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tab_locations
		WHERE working_dir = ? AND (user_id = '' OR user_id = ?)`,
		workingDir, owner.String()).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// branchInfoProbe coalesces gitPathInfo lookups for a single
// hasOtherNonWorktreeTabOnBranch call. The struct is scoped to one call:
// `cache` persists across the call so a post-completion lookup is free,
// `sf` deduplicates concurrent misses so two probes for the same dir
// share one rev-parse fork.
//
// Cancellation contract: singleflight runs queryGitPathInfo on the
// FIRST caller's ctx, so if that ctx is cancelled (e.g. its parent
// errgroup short-circuits when a sibling found a hit), every joined
// waiter receives context.Canceled even though their own ctx is alive.
// `lookup` detects that mismatch and re-runs the probe with its own
// ctx — so a waiter never inherits a leader's cancellation. Limited
// retry count prevents a pathological storm of cancelling siblings
// from spinning forever.
type branchInfoProbe struct {
	mu    sync.Mutex
	cache map[string]*gitPathInfo
	sf    singleflight.Group
	// forks is a counting semaphore over the `git rev-parse` subprocess, held
	// only while `query` runs. One probe per hasOtherNonWorktreeTabOnBranch
	// call means ONE budget per call, however many per-type scans fan out
	// under it -- see branchProbeConcurrency.
	forks chan struct{}
	// query is queryGitPathInfo in production; a field so the probe's own unit
	// tests can drive the cache, the coalescing, the cancellation retry and the
	// fork budget without forking real git into real repositories.
	query func(ctx context.Context, dirPath string) (*gitPathInfo, error)
}

func newBranchInfoProbe(maxForks int) *branchInfoProbe {
	if maxForks < 1 {
		// An unbuffered channel would make every acquire below block forever.
		maxForks = 1
	}
	return &branchInfoProbe{
		cache: map[string]*gitPathInfo{},
		forks: make(chan struct{}, maxForks),
		query: queryGitPathInfo,
	}
}

// matches reports whether a tab's workingDir resolves to repoGitDir and is
// on branchName.
func (p *branchInfoProbe) matches(ctx context.Context, workingDir, repoGitDir, branchName string) (bool, error) {
	info, err := p.lookup(ctx, workingDir)
	if err != nil {
		return false, err
	}
	if !pathutil.SamePath(info.CommonDir, repoGitDir) || info.IsWorktree {
		return false, nil
	}
	return info.BranchName == branchName, nil
}

// branchInfoProbeMaxRetries caps how many times lookup retries when it
// inherits a sibling's cancellation. In normal operation one retry is
// enough: the first iteration either lands the cache hit or runs the
// leader; if the leader was cancelled, the second iteration becomes
// the new leader with the caller's own (live) ctx. The cap exists
// only so a pathological storm of cancelling siblings can't spin the
// loop forever — at most maxRetries waiters can pile up before one
// runs to completion.
const branchInfoProbeMaxRetries = 8

func (p *branchInfoProbe) lookup(ctx context.Context, workingDir string) (*gitPathInfo, error) {
	for attempt := 0; ; attempt++ {
		p.mu.Lock()
		if cached, ok := p.cache[workingDir]; ok {
			p.mu.Unlock()
			return cached, nil
		}
		p.mu.Unlock()

		v, err, _ := p.sf.Do(workingDir, func() (any, error) {
			// Re-check under the lock in case a sibling goroutine completed
			// between our miss and entering Do.
			p.mu.Lock()
			if cached, ok := p.cache[workingDir]; ok {
				p.mu.Unlock()
				return cached, nil
			}
			p.mu.Unlock()

			// Acquired INSIDE sf.Do so only the singleflight LEADER holds a
			// token: joined waiters block on singleflight rather than on the
			// semaphore, so a burst of probes for one dir cannot occupy slots
			// other dirs need. p.mu is released above, so a blocked acquire
			// cannot wedge the cache.
			select {
			case p.forks <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			fetched, err := p.query(ctx, workingDir)
			<-p.forks
			if err != nil {
				return nil, err
			}
			p.mu.Lock()
			p.cache[workingDir] = fetched
			p.mu.Unlock()
			return fetched, nil
		})
		if err == nil {
			return v.(*gitPathInfo), nil
		}
		// Inherited cancellation from another waiter: our own ctx is
		// still alive, sf.Do's leader was someone else whose ctx died
		// (their parent scan found a hit and cancelled). Retry once
		// with our own ctx as the new leader. The cap defends against
		// a pathological storm of cancelling siblings.
		isCtxErr := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		if isCtxErr && ctx.Err() == nil && attempt < branchInfoProbeMaxRetries {
			continue
		}
		return nil, err
	}
}

// shortstatInsRe / shortstatDelRe pull the integer counts out of
// `git diff --shortstat HEAD` output, e.g. " 3 files changed, 25
// insertions(+), 12 deletions(-)". Either side may be absent (a
// deletion-only or insertion-only diff drops the missing clause).
var (
	shortstatInsRe = regexp.MustCompile(`(\d+) insertion`)
	shortstatDelRe = regexp.MustCompile(`(\d+) deletion`)
)

// diffStatsForPath returns aggregate counters for the working tree at
// `dir`: total added/deleted lines vs HEAD (staged + unstaged combined),
// untracked file count, and whether the tree has any uncommitted changes
// at all. Two parallel git subprocesses — one `diff --shortstat HEAD`
// for line totals, one `status --porcelain` for untracked + hasChanges —
// avoid the per-file numstat parsing in getGitFileStatusEntries.
func diffStatsForPath(ctx context.Context, dir string) (added, deleted, untracked int32, hasChanges bool, err error) {
	var (
		shortstat    string
		shortstatErr error
		status       string
		statusErr    error
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		// `git diff --shortstat HEAD` sums staged + unstaged diffs against
		// HEAD. Failure modes are split below: unborn HEAD is recovered
		// via a per-file numstat fallback; real errors (permission,
		// corrupt index, dubious-ownership) are propagated so the
		// close-prompt does not silently report 0 added / 0 deleted on a
		// broken repo.
		raw, err := gitutil.DiffBytes(gctx, dir, "--shortstat", "HEAD")
		shortstat, shortstatErr = string(raw), err
		return nil
	})
	g.Go(func() error {
		out, e := gitutil.Output(gctx, dir, "status", "--porcelain")
		if e != nil {
			statusErr = e
			return nil
		}
		status = out
		return nil
	})
	_ = g.Wait()
	if statusErr != nil {
		return 0, 0, 0, false, statusErr
	}
	untracked, hasChanges = parseStatusPorcelainCounts(status)
	if shortstatErr == nil {
		added, deleted = parseDiffShortstat(shortstat)
		return added, deleted, untracked, hasChanges, nil
	}
	// shortstat failed but status worked, so the dir IS a repo — the
	// most common cause is an unborn HEAD (no initial commit yet, but
	// files have been staged). Fall back to summing per-file numstat
	// from getGitFileStatusEntries: that path uses per-file `--numstat`
	// which works against the empty tree, so it surfaces real line
	// counts where `diff --shortstat HEAD` returns nothing.
	entries, fallbackErr := getGitFileStatusEntries(ctx, dir)
	if fallbackErr != nil {
		// Both diff approaches failed but porcelain status worked.
		// Trust the more-specific error from the shortstat probe
		// (likely the same root cause) and surface it so the user
		// sees the underlying failure instead of zero stats.
		return 0, 0, 0, false, shortstatErr
	}
	// getGitFileStatusEntries now returns porcelain errors instead of (nil, nil).
	// If the outer porcelain status reported changes but the inner v2 status
	// returned no entries, the two probes disagree and we have no signal
	// to compute line counts. Surface the original shortstat error rather
	// than silently shipping 0/0 to the close-prompt; staging-only changes
	// would otherwise be invisible to the user about to close the tab.
	if hasChanges && len(entries) == 0 {
		return 0, 0, 0, false, shortstatErr
	}
	for _, f := range entries {
		added += f.GetLinesAdded() + f.GetStagedLinesAdded()
		deleted += f.GetLinesDeleted() + f.GetStagedLinesDeleted()
	}
	return added, deleted, untracked, hasChanges, nil
}

// parseDiffShortstat extracts (added, deleted) line counts from
// `git diff --shortstat` output. Empty or unparseable input yields (0,0).
func parseDiffShortstat(out string) (added, deleted int32) {
	if m := shortstatInsRe.FindStringSubmatch(out); m != nil {
		n, _ := strconv.Atoi(m[1])
		added = int32(n)
	}
	if m := shortstatDelRe.FindStringSubmatch(out); m != nil {
		n, _ := strconv.Atoi(m[1])
		deleted = int32(n)
	}
	return
}

// parseStatusPorcelainCounts walks `git status --porcelain` output and
// returns the number of untracked entries plus whether any change is
// present. Lines beginning with `??` are untracked; any other non-empty
// line is a tracked change.
func parseStatusPorcelainCounts(out string) (untracked int32, hasChanges bool) {
	for _, line := range gitutil.ParseLines(out) {
		hasChanges = true
		if strings.HasPrefix(line, "??") {
			untracked++
		}
	}
	return
}

type pushStatus struct {
	Comparison     *leapmuxv1.GitCommitComparison
	Publication    *leapmuxv1.GitPublication
	UpstreamExists bool
	RemoteMissing  bool
	OriginExists   bool
}

func (s pushStatus) hasUnpushedCommits() bool {
	return s.Comparison.GetAheadCount() > 0
}

// CanPush reports whether a branch can be pushed to origin. Detached HEAD and
// empty branch names are rejected even when origin exists.
func (s pushStatus) CanPush(branchName string) bool {
	return s.OriginExists && branchName != "" && branchName != "HEAD"
}

// unpushedAgainstOrigin counts commits reachable from HEAD that no origin ref
// has. It needs no branch and no configured upstream, which is what makes it
// usable for a detached HEAD and for a branch whose upstream was pruned.
//
// `rev-list --count HEAD --not --remotes=origin` collapses to HEAD's full
// ancestry when origin has zero fetched refs: `--remotes=origin` matches
// nothing, `--not` excludes nothing, and the user sees "<N> commits not pushed"
// over what is in fact a freshly-added remote (e.g. `git remote add origin URL`
// without a follow-up fetch, or a `--depth=1` clone with no namespace). So
// check for origin refs first. Report missing refs when there are none.
//
// Return comparison errors so callers can distinguish a failed check from
// a verified count of zero.
func unpushedAgainstOrigin(ctx context.Context, dir string) (*leapmuxv1.GitCommitComparison, error) {
	const basis = leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_FETCHED_ORIGIN
	// Use the same tips to decide whether comparison is possible and to
	// count commits. Pruning can remove a tracking ref between commands.
	exclusions, refsErr := gitutil.Output(ctx, dir, "for-each-ref", "--format=^%(objectname)", "refs/remotes/origin/")
	if refsErr != nil {
		return unavailableComparison(basis, leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_FETCHED_ORIGIN_REFS), fmt.Errorf("git for-each-ref: %w", refsErr)
	}
	if strings.TrimSpace(exclusions) == "" {
		return unavailableComparison(basis, leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_NO_FETCHED_ORIGIN_REFS), nil
	}
	// Send exclusions on stdin so their number does not limit the argument list.
	out, revErr := gitutil.OutputWithStdin(ctx, dir, strings.NewReader(exclusions), "rev-list", "--count", "HEAD", "--stdin")
	return commitCountResult(basis, out, revErr)
}

func commitCountResult(basis leapmuxv1.GitCommitComparisonBasis, out string, revErr error) (*leapmuxv1.GitCommitComparison, error) {
	const failure = leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_HISTORY
	if revErr != nil {
		return unavailableComparison(basis, failure), fmt.Errorf("git rev-list: %w", revErr)
	}
	count, scanErr := parseRevListCount(out)
	if scanErr != nil {
		return unavailableComparison(basis, failure), fmt.Errorf("git rev-list count: %w", scanErr)
	}
	return &leapmuxv1.GitCommitComparison{
		Basis: basis, Result: &leapmuxv1.GitCommitComparison_AheadCount{AheadCount: count},
	}, nil
}

func unavailableComparison(basis leapmuxv1.GitCommitComparisonBasis, failure leapmuxv1.GitCommitComparisonFailure) *leapmuxv1.GitCommitComparison {
	return &leapmuxv1.GitCommitComparison{
		Basis: basis, Result: &leapmuxv1.GitCommitComparison_Unavailable{Unavailable: failure},
	}
}

// readPushConfiguration reads the facts needed by a push independently of
// the commit comparison used by the inspection dialogs.
func readPushConfiguration(ctx context.Context, dir, branchName string) (pushStatus, error) {
	var s pushStatus

	// Read the origin URL and upstream configuration in one Git command.
	hasBranch := branchName != "" && branchName != "HEAD"
	pattern := `^remote\.origin\.url$`
	if hasBranch {
		pattern = fmt.Sprintf(`^(remote\.origin\.url|branch\.%s\.(remote|merge))$`, regexp.QuoteMeta(branchName))
	}
	cfg, configErr := readGitConfigRegexp(ctx, dir, pattern)
	if configErr != nil {
		return s, fmt.Errorf("read push configuration: %w", configErr)
	}

	if _, ok := cfg["remote.origin.url"]; ok {
		s.OriginExists = true
	}
	s.UpstreamExists = hasBranch &&
		strings.TrimSpace(cfg["branch."+branchName+".remote"]) != "" &&
		strings.TrimSpace(cfg["branch."+branchName+".merge"]) != ""
	return s, nil
}

func pushStatusForPath(ctx context.Context, dir, branchName string) (pushStatus, error) {
	s, err := readPushConfiguration(ctx, dir, branchName)
	if err != nil {
		s.Comparison = unavailableComparison(
			leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_UNSPECIFIED,
			leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_CONFIGURATION,
		)
		return s, err
	}
	var probe errgroup.Group
	if s.CanPush(branchName) {
		probe.Go(func() error {
			s.Publication = inspectGitPublication(ctx, dir, branchName)
			return nil
		})
	}
	err = s.compareCommits(ctx, dir, branchName)
	_ = probe.Wait()
	return s, err
}

func (s *pushStatus) compareCommits(ctx context.Context, dir, branchName string) error {
	if !s.UpstreamExists {
		// Detached HEAD and branches without an upstream compare HEAD to
		// the fetched origin refs, if there are any.
		if s.OriginExists {
			var err error
			s.Comparison, err = unpushedAgainstOrigin(ctx, dir)
			return err
		}
		s.Comparison = unavailableComparison(
			leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_FETCHED_ORIGIN,
			leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_NO_ORIGIN,
		)
		return nil
	}

	const basis = leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_UPSTREAM
	const failure = leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_UPSTREAM
	upstreamRef, err := configuredUpstreamRef(ctx, dir, branchName)
	if err != nil {
		s.Comparison = unavailableComparison(basis, failure)
		return err
	}
	var exists bool
	if upstreamRef != "" {
		found, err := gitutil.HasRefs(ctx, dir, upstreamRef)
		if err != nil {
			s.Comparison = unavailableComparison(basis, failure)
			return fmt.Errorf("read upstream ref %s: %w", upstreamRef, err)
		}
		exists = found[upstreamRef]
	}
	if !exists {
		s.RemoteMissing = true
		// The configured upstream is gone (`git fetch --prune` after the remote
		// branch was deleted or renamed), so `upstreamRef..HEAD` cannot be
		// counted -- but the commits may still be reachable from some OTHER
		// origin ref. Fall back to the branch-independent count rather than
		// losing the evidence of commits that no fetched origin ref contains.
		s.Comparison, err = unpushedAgainstOrigin(ctx, dir)
		return err
	}

	// Preserve the distinction between a failed comparison and zero commits.
	out, revErr := gitutil.Output(ctx, dir, "rev-list", "--count", upstreamRef+"..HEAD")
	s.Comparison, err = commitCountResult(basis, out, revErr)
	return err
}

func configuredUpstreamRef(ctx context.Context, dir, branchName string) (string, error) {
	upstream, err := exactRefFields(ctx, dir, "refs/heads/"+branchName, "%(upstream)")
	if err != nil {
		return "", fmt.Errorf("resolve upstream for %s: %w", branchName, err)
	}
	return upstream, nil
}

// parseRevListCount converts the (trimmed) stdout of `git rev-list --count`
// into an int32. Returns the parse error on bad input.
func parseRevListCount(out string) (int32, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(out), 10, 31)
	if err != nil {
		return 0, err
	}
	return int32(n), nil
}

// getGitFileStatusEntries computes per-file git status for the given repo
// root. Runs `git status --porcelain=v2 -z` first to learn whether the tree
// has any changes; bails before forking the two numstat probes when the
// tree is clean (the common case for sidebar refreshes). When changes do
// exist, the two numstat probes are issued in parallel as best-effort
// annotations. A failed status command returns its Git error.
func getGitFileStatusEntries(ctx context.Context, repoRoot string) ([]*leapmuxv1.GitFileStatusEntry, error) {
	statusOut, err := gitutil.Bytes(ctx, repoRoot, "status", "--porcelain=v2", "-z")
	if err != nil {
		return nil, err
	}

	files := parseStatusV2(statusOut)
	if len(files) == 0 {
		return nil, nil
	}

	// Skip the numstat fan-out when every entry is untracked. `git diff`
	// does not report untracked files, so both probes would return empty
	// output. The most common trigger is a stray directory that slipped
	// past .gitignore (e.g. a freshly-built node_modules) — saves two
	// subprocess forks per sidebar refresh for that case.
	if !hasTrackedChange(files) {
		return files, nil
	}

	var (
		unstagedOut, stagedOut []byte
		wg                     sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		// Failure is treated as "no annotation" — applyNumstat handles
		// nil/empty input — so the local err is intentionally discarded.
		unstagedOut, _ = gitutil.DiffBytes(ctx, repoRoot, "--numstat", "-z")
	}()
	go func() {
		defer wg.Done()
		stagedOut, _ = gitutil.DiffBytes(ctx, repoRoot, "--numstat", "--staged", "-z")
	}()
	wg.Wait()

	fileMap := make(map[string]*leapmuxv1.GitFileStatusEntry, len(files))
	for _, f := range files {
		fileMap[f.Path] = f
	}
	applyNumstat(unstagedOut, fileMap, false)
	applyNumstat(stagedOut, fileMap, true)
	return files, nil
}

// isUntrackedDirPath reports whether a status path is git's collapsed form
// for a whole untracked directory ("build/"). Git writes the trailing slash
// itself, so it is "/" on every platform regardless of the worker's OS. The
// frontend decodes the same convention in isUntrackedDirEntry.
func isUntrackedDirPath(path string) bool {
	return strings.HasSuffix(path, "/")
}

// annotateFileStats fills in Size and ModTime for each entry it can stat.
//
// topLevel MUST be the working-tree root, because `git status --porcelain=v2`
// emits paths relative to that root -- not to the directory the caller
// queried. Passing the queried directory instead silently produces
// "<repo>/frontend/frontend/src/..." whenever a tab's working directory is a
// subdirectory of the repo, and every stat then fails. The repo root is wrong
// for the same reason in a worktree, where it is the parent repo rather than
// the working tree.
//
// An entry that cannot be stat-ed keeps both fields unset. That covers a
// deleted file, a collapsed untracked directory, and a race with an agent
// removing the file mid-refresh. See the field comments in common.proto for
// why unset rather than zero.
// The sweep is LIMITED as a whole, because os.Stat ignores the handler's
// context: the RPC's context.WithTimeout cannot interrupt an in-flight stat, so
// a stalled mount (NFS, SMB, a macOS TCC-protected path) would hang the handler
// with no reply and leak one goroutine per refresh. See statSweepTimeout.
func annotateFileStats(topLevel string, files []*leapmuxv1.GitFileStatusEntry) {
	annotateFileStatsWithTimeout(topLevel, files, statSweepTimeout, os.Stat)
}

// statSweepTimeout limits the whole stat sweep, not one entry.
//
// These stats are decorative: `size` and `mod_time` carry explicit presence
// precisely so "unknown" is representable, and the frontend already sorts an
// unset value last. So dropping the whole sweep degrades the sidebar's size and
// modified orders to the name tiebreak, which is a far better outcome than an
// RPC that never answers. The budget is generous because a large status sweep
// on a cold filesystem can legitimately take a while.
const statSweepTimeout = 5 * time.Second

// annotateFileStatsWithTimeout is annotateFileStats with a caller-supplied
// timeout and stat function, exposed for tests.
//
// The goroutine writes into its OWN slice and hands it back on a buffered
// channel; the caller applies it only when the sweep finishes in time. An
// abandoned goroutine therefore mutates nothing the caller reads -- it only
// reads f.Path, which nothing else writes.
func annotateFileStatsWithTimeout(
	topLevel string,
	files []*leapmuxv1.GitFileStatusEntry,
	timeout time.Duration,
	stat func(string) (os.FileInfo, error),
) {
	if topLevel == "" {
		return
	}

	type fileStat struct {
		index   int
		isDir   bool
		size    int64
		modTime string
	}
	ch := make(chan []fileStat, 1)

	go func() {
		out := make([]fileStat, 0, len(files))
		for i, f := range files {
			// Git already said this is a whole untracked directory, so skip the
			// syscall. The IsDir check below catches a directory git did NOT
			// mark -- a submodule carries no trailing slash. Either way a
			// directory reports no size: its inode size would sort as a
			// fictional file size in the sidebar's flat list.
			if isUntrackedDirPath(f.Path) {
				out = append(out, fileStat{index: i, isDir: true})
				continue
			}
			info, err := stat(filepath.Join(topLevel, filepath.FromSlash(f.Path)))
			if err != nil {
				continue
			}
			if info.IsDir() {
				out = append(out, fileStat{index: i, isDir: true})
				continue
			}
			out = append(out, fileStat{
				index:   i,
				size:    info.Size(),
				modTime: formatModTime(info.ModTime()),
			})
		}
		ch <- out
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case stats := <-ch:
		for _, s := range stats {
			f := files[s.index]
			if s.isDir {
				f.IsDir = true
				continue
			}
			f.Size = proto.Int64(s.size)
			f.ModTime = proto.String(s.modTime)
		}
	case <-timer.C:
		// Every entry keeps its fields unset, which the wire format already
		// means "not stat-able".
		slog.Warn("git file stat sweep timed out; sizes and modification times omitted",
			"top_level", topLevel, "files", len(files), "timeout", timeout)
	}
}

// readGitConfigRegexp distinguishes a missing key from a failed config read.
// Each NUL-delimited entry has the form key LF value, preserving value newlines.
func readGitConfigRegexp(ctx context.Context, dir, pattern string) (map[string]string, error) {
	values, err := readGitConfigValues(ctx, dir, pattern)
	if err != nil || len(values) == 0 {
		return nil, err
	}
	result := make(map[string]string, len(values))
	for key, entries := range values {
		result[key] = entries[len(entries)-1]
	}
	return result, nil
}

// readGitConfigValues keeps repeated values in Git's configuration order.
func readGitConfigValues(ctx context.Context, dir, pattern string) (map[string][]string, error) {
	output, diagnostic, err := gitutil.Capture(ctx, dir, "config", "-z", "--get-regexp", pattern)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, errors.Join(ctxErr, err)
		}
		if native := nativeGitExit(err); native != nil && native.ExitCode() == 1 && len(output) == 0 && len(diagnostic) == 0 {
			return nil, nil
		}
		return nil, err
	}
	if len(output) == 0 {
		return nil, nil
	}
	result := make(map[string][]string)
	for _, entry := range gitutil.SplitNUL(output) {
		if entry == "" {
			continue
		}
		key, value, _ := strings.Cut(entry, "\n")
		result[key] = append(result[key], value)
	}
	return result, nil
}

func nativeGitExit(err error) *exec.ExitError {
	var commandError *gitutil.CommandError
	if !errors.As(err, &commandError) || commandError.CleanupError != nil {
		return nil
	}
	native, _ := commandError.RunError.(*exec.ExitError)
	return native
}

func isGitWorktreeAbsent(err error) bool {
	native := nativeGitExit(err)
	if native == nil || native.ExitCode() != 128 {
		return false
	}
	// Git reports "not a git repository" for damaged repositories too.
	// Only the explicit no-worktree diagnostic proves absence on its own.
	return string(native.Stderr) == "fatal: this operation must be run in a work tree\n"
}

var gitFilesystemBoundaryAbsence = regexp.MustCompile(`\Afatal: not a git repository \(or any parent up to mount point [^\n]+\)\nStopping at filesystem boundary \(GIT_DISCOVERY_ACROSS_FILESYSTEM not set\)\.\n\z`)

func isAmbiguousGitDiscoveryFailure(err error) bool {
	native := nativeGitExit(err)
	if native == nil || native.ExitCode() != 128 {
		return false
	}
	diagnostic := string(native.Stderr)
	return diagnostic == "fatal: not a git repository (or any of the parent directories): .git\n" ||
		gitFilesystemBoundaryAbsence.MatchString(diagnostic)
}

// gitDiscoveryError carries a native diagnostic that can also indicate
// damaged metadata. Close and mutation callers treat it as a failure.
type gitDiscoveryError struct{ cause error }

func (e *gitDiscoveryError) Error() string { return e.cause.Error() }
func (e *gitDiscoveryError) Unwrap() error { return e.cause }

func gitDiscoveryHint(err error) (hint string, report bool) {
	var absent *notGitRepoErr
	if errors.As(err, &absent) {
		if absent.underlying != nil {
			return absent.underlying.Error(), true
		}
		return "", true
	}
	var diagnostic *gitDiscoveryError
	if errors.As(err, &diagnostic) {
		return diagnostic.Error(), true
	}
	return "", errors.Is(err, errNotGitRepo)
}

// parseGitStatusCode converts a single character from git status --porcelain
// into a GitFileStatusCode enum value.
func parseGitStatusCode(c byte) leapmuxv1.GitFileStatusCode {
	switch c {
	case 'M':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED
	case 'A':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_ADDED
	case 'D':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_DELETED
	case 'R':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_RENAMED
	case 'C':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_COPIED
	case 'T':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_TYPE_CHANGED
	case '?':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED
	case 'U':
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNMERGED
	default:
		return leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED
	}
}

// hasTrackedChange reports whether any entry is something other than a
// plain untracked file. parseStatusV2 emits untracked entries with
// StagedStatus = UNSPECIFIED and UnstagedStatus = UNTRACKED; every other
// variant fills both fields via parseGitStatusCode.
func hasTrackedChange(files []*leapmuxv1.GitFileStatusEntry) bool {
	for _, f := range files {
		if f.GetStagedStatus() != leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED ||
			f.GetUnstagedStatus() != leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED {
			return true
		}
	}
	return false
}

// parseStatusV2 parses NUL-delimited `git status --porcelain=v2 -z` output
// into proto entries.
func parseStatusV2(data []byte) []*leapmuxv1.GitFileStatusEntry {
	var files []*leapmuxv1.GitFileStatusEntry
	parts := gitutil.SplitNUL(data)

	i := 0
	for i < len(parts) {
		entry := parts[i]
		if len(entry) == 0 {
			i++
			continue
		}

		switch entry[0] {
		case '1':
			// Ordinary changed entry: "1 XY sub mH mI mW hH hI path"
			if f := parseStatusV2Entry(entry, 8); f != nil {
				files = append(files, f)
			}
			i++

		case '2':
			// Renamed/copied entry: "2 XY sub mH mI mW hH hI Xscore path\0origPath"
			if f := parseStatusV2Entry(entry, 9); f != nil {
				if i+1 < len(parts) {
					f.OldPath = parts[i+1]
					i += 2
				} else {
					i++
				}
				files = append(files, f)
			} else {
				i++
			}

		case 'u':
			// Unmerged entry: "u XY sub m1 m2 m3 hH h1 h2 h3 path"
			if f := parseStatusV2Entry(entry, 10); f != nil {
				files = append(files, f)
			}
			i++

		case '?':
			// Untracked: "? path"
			if len(entry) > 2 {
				files = append(files, &leapmuxv1.GitFileStatusEntry{
					Path:           entry[2:],
					StagedStatus:   leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED,
					UnstagedStatus: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED,
				})
			}
			i++

		default:
			i++
		}
	}

	return files
}

// parseStatusV2Entry parses one porcelain=v2 record into a status entry.
// Every variant of the record (ordinary "1", rename "2", unmerged "u")
// puts XY (the staged/unstaged status pair) at positions 2 and 3, with
// the file path after a variant-specific number of space-delimited
// fields. Callers pass `pathField` per variant (8 / 9 / 10). Returns
// nil if the entry is too short to carry XY or if the path field is
// empty.
func parseStatusV2Entry(entry string, pathField int) *leapmuxv1.GitFileStatusEntry {
	if len(entry) < 4 {
		return nil
	}
	path := nthField(entry, pathField)
	if path == "" {
		return nil
	}
	return &leapmuxv1.GitFileStatusEntry{
		Path:           path,
		StagedStatus:   parseGitStatusCode(entry[2]),
		UnstagedStatus: parseGitStatusCode(entry[3]),
	}
}

// nthField returns the content after the nth space in s (0-indexed).
func nthField(s string, n int) string {
	count := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			count++
			if count == n {
				return s[i+1:]
			}
		}
	}
	return ""
}

// applyNumstat parses NUL-delimited `git diff --numstat -z` output and applies
// line counts to the file map. When staged is true, it populates
// StagedLinesAdded/StagedLinesDeleted; otherwise LinesAdded/LinesDeleted.
func applyNumstat(data []byte, fileMap map[string]*leapmuxv1.GitFileStatusEntry, staged bool) {
	parts := gitutil.SplitNUL(data)
	i := 0
	for i < len(parts) {
		line := parts[i]
		if line == "" {
			i++
			continue
		}

		tabs := strings.SplitN(line, "\t", 3)
		if len(tabs) < 3 {
			i++
			continue
		}

		added, _ := strconv.Atoi(tabs[0])
		deleted, _ := strconv.Atoi(tabs[1])
		addedVal := int32(added)
		deletedVal := int32(deleted)

		filePath := tabs[2]
		if filePath == "" {
			// Rename: next two parts are oldpath and newpath.
			if i+2 < len(parts) {
				filePath = parts[i+2]
				i += 3
			} else {
				i++
				continue
			}
		} else {
			i++
		}

		if f, ok := fileMap[filePath]; ok {
			if staged {
				f.StagedLinesAdded = addedVal
				f.StagedLinesDeleted = deletedVal
			} else {
				f.LinesAdded = addedVal
				f.LinesDeleted = deletedVal
			}
		}
	}
}

type gitPathInfo struct {
	Directory        string // physical directory used for discovery
	RepoRoot         string // placement anchor for new worktrees
	TopLevel         string // selected checkout root
	GitDir           string // selected checkout's administrative directory
	CommonDir        string // repository-wide administrative directory
	MainWorktreeRoot string // verified main checkout; empty when none is verified
	BranchName       string // actual attached local branch; empty when detached
	HeadSHA          string // full HEAD object ID; empty on unborn HEAD
	IsWorktree       bool
}

const shortSHALen = 7

func discoverGitRepository[T any](ctx context.Context, dirPath string, query func(context.Context, string) (T, error)) (T, error) {
	var empty T
	probe, err := preflightGitRepository(ctx, dirPath)
	if err != nil {
		return empty, err
	}
	return queryDiscoveredRepository(ctx, dirPath, probe, query)
}

func preflightGitRepository(ctx context.Context, dirPath string) (gitutil.RepositoryProbe, error) {
	probe, err := gitutil.ProbeRepository(ctx, dirPath)
	if err == nil && probe.Absent {
		err = &notGitRepoErr{directory: probe.Directory}
	}
	return probe, err
}

func queryDiscoveredRepository[T any](ctx context.Context, dirPath string, probe gitutil.RepositoryProbe, query func(context.Context, string) (T, error)) (T, error) {
	var empty T
	result, err := query(ctx, dirPath)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return empty, errors.Join(ctxErr, err)
		}
		if isGitWorktreeAbsent(err) {
			return empty, &notGitRepoErr{directory: probe.Directory, underlying: err}
		}
		if isAmbiguousGitDiscoveryFailure(err) {
			return empty, &gitDiscoveryError{err}
		}
	}
	return result, err
}

// queryGitPathInfo keeps checkout paths, repository context and branch identity separate.
func queryGitPathInfo(ctx context.Context, dirPath string) (*gitPathInfo, error) {
	probe, err := preflightGitRepository(ctx, dirPath)
	if err != nil {
		return nil, err
	}
	return readGitPathInfo(ctx, dirPath, probe)
}

func readGitPathInfo(ctx context.Context, dirPath string, probe gitutil.RepositoryProbe) (*gitPathInfo, error) {
	paths, err := queryDiscoveredRepository(ctx, dirPath, probe, gitutil.QueryWorktreePaths)
	if err != nil {
		return nil, err
	}
	return buildGitPathInfo(ctx, dirPath, probe.Directory, paths)
}

func buildGitPathInfo(ctx context.Context, dirPath, directory string, paths gitutil.WorktreePaths) (*gitPathInfo, error) {
	entries, err := (gitutil.Repository{GitDir: paths.CommonDir}).Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	info := &gitPathInfo{Directory: directory, TopLevel: paths.TopLevel, GitDir: paths.GitDir, CommonDir: paths.CommonDir,
		IsWorktree: !pathutil.SamePath(paths.GitDir, paths.CommonDir)}
	info.MainWorktreeRoot, err = verifiedMainWorktreeRoot(ctx, paths, entries)
	if err != nil {
		return nil, err
	}
	info.RepoRoot = paths.CommonDir
	if info.MainWorktreeRoot != "" {
		info.RepoRoot = info.MainWorktreeRoot
	}
	revision, diagnostic, err := gitutil.Capture(ctx, dirPath, "rev-parse", "HEAD", "--symbolic-full-name", "HEAD")
	if err == nil {
		framed, ok := strings.CutSuffix(string(revision), "\n")
		fields := strings.Split(framed, "\n")
		if !ok || len(fields) != 2 || fields[0] == "" {
			return nil, errors.New("git returned invalid HEAD metadata")
		}
		info.HeadSHA = fields[0]
		if branch, attached := strings.CutPrefix(fields[1], "refs/heads/"); attached {
			info.BranchName = branch
		}
		return info, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, errors.Join(ctxErr, err)
	}
	// Only the native unresolved-HEAD diagnostic permits unborn fallback.
	// Config, policy, I/O and ownership cleanup failures remain errors.
	const missingHEAD = "fatal: ambiguous argument 'HEAD': unknown revision or path not in the working tree.\nUse '--' to separate paths from revisions, like this:\n'git <command> [<revision>...] -- [<file>...]'\n"
	native := nativeGitExit(err)
	if native == nil || native.ExitCode() != 128 || string(diagnostic) != missingHEAD {
		return nil, err
	}
	branch, branchDiagnostic, branchErr := gitutil.Capture(ctx, dirPath, "symbolic-ref", "--quiet", "HEAD")
	if branchErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, errors.Join(ctxErr, branchErr)
		}
		native := nativeGitExit(branchErr)
		if native != nil && native.ExitCode() == 1 && len(branch) == 0 && len(branchDiagnostic) == 0 {
			return info, nil
		}
		return nil, branchErr
	}
	symbolicRef, ok := strings.CutSuffix(string(branch), "\n")
	if !ok || symbolicRef == "" || strings.Contains(symbolicRef, "\n") {
		return nil, errors.New("git returned invalid symbolic HEAD metadata")
	}
	if attached, ok := strings.CutPrefix(symbolicRef, "refs/heads/"); ok {
		info.BranchName = attached
	}
	return info, nil
}

// verifiedMainWorktreeRoot verifies the catalog's candidate before publishing it.
// A separate administrative directory can occupy Git's non-bare first entry.
func verifiedMainWorktreeRoot(ctx context.Context, selected gitutil.WorktreePaths, entries []gitutil.WorktreeEntry) (string, error) {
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
		paths, err = discoverGitRepository(ctx, candidate, gitutil.QueryWorktreePaths)
		if err != nil {
			if errors.Is(err, errNotGitRepo) {
				return "", nil
			}
			return "", fmt.Errorf("verify the main worktree candidate: %w", err)
		}
	}
	if !pathutil.SamePath(paths.TopLevel, candidate) || !pathutil.SamePath(paths.CommonDir, selected.CommonDir) || !pathutil.SamePath(paths.GitDir, paths.CommonDir) {
		return "", nil
	}
	return candidate, nil
}

// mergeGitFileStatusFromPathInfo backfills identity fields from path-info when
// GetGitStatus returned nil or omitted them. Path-info is authoritative for
// branch / toplevel / worktree / origin on the queried dir; porcelain-derived
// counters on the input status are preserved.
func mergeGitFileStatusFromPathInfo(
	status *leapmuxv1.GitRepoStatus,
	info *gitPathInfo,
	originURL string,
) *leapmuxv1.GitRepoStatus {
	if status == nil {
		status = &leapmuxv1.GitRepoStatus{}
	} else {
		status = proto.Clone(status).(*leapmuxv1.GitRepoStatus)
	}
	status.Toplevel = pathutil.NormalizeNative(pathutil.Canonicalize(info.TopLevel))
	status.Branch = branchOrShortSHA(info)
	status.OriginUrl = strings.TrimSpace(originURL)
	status.IsWorktree = info.IsWorktree
	return status
}

// branchOrShortSHA returns info.BranchName when set, otherwise a short
// prefix of HeadSHA for the "detached HEAD" display case. Reads from the
// info struct only — the SHA was already resolved by queryGitPathInfo.
func branchOrShortSHA(info *gitPathInfo) string {
	if info.BranchName != "" {
		return info.BranchName
	}
	if len(info.HeadSHA) < shortSHALen {
		return info.HeadSHA
	}
	return info.HeadSHA[:shortSHALen]
}

// listGitBranches walks refs/heads + refs/remotes in one
// `git for-each-ref` call (vs. the prior pair of `git branch --list`
// invocations) and projects them onto GitBranchEntry. Remote-tracking
// refs under `origin/` whose suffix already exists locally are skipped
// — the caller would only use that remote variant to create a tracking
// local branch, and the existing local already serves the same purpose
// for the default-remote case. Refs under any other remote (upstream/,
// fork/, …) are always preserved because a same-named local branch may
// be tracking a different remote, and silently dropping the entry would
// lock the user out of explicitly picking it. Remote HEAD pseudo-refs
// ("origin/HEAD") and bare remote names (refs/remotes/origin) are
// filtered out too.
func listGitBranches(ctx context.Context, dir string) ([]*leapmuxv1.GitBranchEntry, error) {
	paths, err := gitutil.QueryWorktreePaths(ctx, dir)
	if err != nil {
		return nil, err
	}
	return listRepositoryBranches(ctx, gitutil.Repository{GitDir: paths.CommonDir})
}

func listRepositoryBranches(ctx context.Context, repository gitutil.Repository) ([]*leapmuxv1.GitBranchEntry, error) {
	out, err := repository.Output(ctx, "for-each-ref",
		"--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}

	const (
		headsPrefix   = "refs/heads/"
		remotesPrefix = "refs/remotes/"
		// Only origin/* gets the local-counterpart dedup. Non-origin
		// remotes are kept verbatim because StripRemotePrefix's
		// first-`/` heuristic does not know which remote a local branch
		// actually tracks, and dropping an entry on a name collision
		// would silently make `upstream/main` (or `fork/main`)
		// unselectable in any repo that also has a local `main`.
		originPrefix = "origin/"
	)
	var (
		localBranches  []*leapmuxv1.GitBranchEntry
		remoteBranches []*leapmuxv1.GitBranchEntry
		localSet       = make(map[string]bool)
	)
	for _, ref := range gitutil.ParseLines(out) {
		switch {
		case strings.HasPrefix(ref, headsPrefix):
			name := ref[len(headsPrefix):]
			if name == "" {
				continue
			}
			localSet[name] = true
			localBranches = append(localBranches, &leapmuxv1.GitBranchEntry{Name: name, IsRemote: false})
		case strings.HasPrefix(ref, remotesPrefix):
			name := ref[len(remotesPrefix):]
			// Skip "origin/HEAD" pseudo-refs and bare remote names like
			// "origin" — neither is a checkoutable branch.
			if name == "" || strings.HasSuffix(name, "/HEAD") || !strings.Contains(name, "/") {
				continue
			}
			remoteBranches = append(remoteBranches, &leapmuxv1.GitBranchEntry{Name: name, IsRemote: true})
		}
	}

	// Dedup origin/<branch> against local <branch> only. The UI would
	// otherwise show "main" and "origin/main" as separate options when
	// checking out either lands on the same local branch.
	branches := localBranches
	for _, r := range remoteBranches {
		if strings.HasPrefix(r.Name, originPrefix) && localSet[r.Name[len(originPrefix):]] {
			continue
		}
		branches = append(branches, r)
	}
	return branches, nil
}

// listGitWorktrees resolves a checkout before using explicit repository context.
func listGitWorktrees(ctx context.Context, dirPath string) ([]*leapmuxv1.GitWorktreeEntry, error) {
	if _, err := preflightGitRepository(ctx, dirPath); err != nil {
		return nil, err
	}
	paths, err := gitutil.QueryWorktreePaths(ctx, dirPath)
	if err != nil {
		return nil, err
	}
	return listRepositoryWorktrees(ctx, gitutil.Repository{GitDir: paths.CommonDir})
}

func listRepositoryWorktrees(ctx context.Context, repository gitutil.Repository) ([]*leapmuxv1.GitWorktreeEntry, error) {
	entries, err := repository.Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	worktrees := make([]*leapmuxv1.GitWorktreeEntry, 0, len(entries))
	for _, entry := range entries {
		worktrees = append(worktrees, gitWorktreeProto(entry))
	}
	return worktrees, nil
}

func gitWorktreeProto(entry gitutil.WorktreeEntry) *leapmuxv1.GitWorktreeEntry {
	return &leapmuxv1.GitWorktreeEntry{Path: entry.Path, Branch: entry.Branch, IsMain: entry.IsMain, Locked: entry.Locked, LockReason: entry.LockReason}
}
