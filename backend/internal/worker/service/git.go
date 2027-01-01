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
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	"golang.org/x/text/unicode/norm"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// pushBranchTimeout caps the worker-side git push (and its preceding
// `add` / `commit -m WIP`) so a credential helper, hung SSH passphrase
// prompt, or unreachable remote can't leak a git subprocess after the
// frontend has already given up (frontend RPC deadline is ~10s by
// default). 60s leaves margin for slow remotes while still being short
// enough that a hung helper bites cleanly.
const pushBranchTimeout = 60 * time.Second

// branchMutationTimeout limits each local checkout or branch deletion.
// The Worker can finish a mutation after the client stops waiting.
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
// via its Unwrap) becomes InvalidArgument. An expired review and a deletion
// that needs the force return FailedPrecondition. Other failures return Internal.
//
// `parent` MUST be a detached background ctx (typically bgCtx()), NOT
// the inbound RPC ctx. A client disconnect mid-mutation would SIGKILL
// `git checkout` / `git branch -D` halfway through and leave the
// working tree on an inconsistent state (half-moved HEAD, dangling
// branch ref). The 30s branchMutationTimeout applied here is the only
// bound; callers detach the parent on purpose so the mutation runs to
// completion or its own timeout, regardless of client liveness.
func runBranchMutation(parent context.Context, sender channel.ResponseWriter, success proto.Message, fn func(ctx context.Context) error) {
	ctx, cancel := context.WithTimeout(parent, branchMutationTimeout)
	defer cancel()
	sendBranchMutationResult(sender, success, fn(ctx))
}

func sendBranchMutationResult(sender channel.ResponseWriter, success proto.Message, err error) {
	if err != nil {
		if _, ok := errors.AsType[*commitLossError](err); ok {
			sendStatusError(sender, needsForce(err))
		} else if errors.Is(err, errBranchReviewChanged) || errors.Is(err, errBranchMoved) || errors.Is(err, errCheckoutChanged) || errors.Is(err, errPinChanged) {
			sendFailedPrecondition(sender, err.Error())
		} else if errors.Is(err, gitutil.ErrInvalidArgument) {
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

func resolveGitBlobOID(ctx context.Context, repoRoot, spec string) (string, error) {
	oid, err := gitutil.Output(ctx, repoRoot, "--no-replace-objects", "rev-parse", "--verify", "--quiet", spec)
	if err != nil {
		// `--verify --quiet` exits with 1, and prints nothing, for a name that
		// resolves to no object. Every other failure is an error of the read.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", errGitBlobNotFound
		}
		return "", fmt.Errorf("resolve %s: %w", spec, err)
	}
	return strings.TrimSpace(oid), nil
}

// gitFileSpec gives the object of a file at ref. It is empty for a reviewed version that does not exist.
// An unknown ref is an error, because a fallback to HEAD would hide an enum value that this code does not
// know yet.
func (svc *Service) gitFileSpec(ctx context.Context, userID userid.UserID, repoRoot, relative string, ref leapmuxv1.GitFileRef, baseRef string) (string, error) {
	switch ref {
	case leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD:
		return "HEAD:" + relative, nil
	case leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED:
		return ":0:" + relative, nil
	case leapmuxv1.GitFileRef_GIT_FILE_REF_MERGE_BASE:
		base, err := resolveMergeBase(ctx, repoRoot, baseRef)
		if err != nil {
			return "", err
		}
		return base.oid + ":" + relative, nil
	case leapmuxv1.GitFileRef_GIT_FILE_REF_REVIEWED:
		return svc.reviewedBlobSpec(ctx, userID, repoRoot, relative)
	default:
		return "", &rpcStatusError{code: codes.InvalidArgument, message: "ref is required"}
	}
}

// readGitBlobRange reads the requested portion and the size of the blob that
// spec identifies. It returns errGitBlobNotFound when spec gives no blob.
//
// The read resolves spec to an object ID, so the size and content come from
// one object even when the ref or index changes between Git commands. It sends
// that ID to `git cat-file --batch`, which reads one name per line. A path can
// contain a newline. The reader allocates only enough bytes for the range.
func readGitBlobRange(ctx context.Context, repoRoot, spec string, req gitBlobRange) (gitBlob, error) {
	oid, err := resolveGitBlobOID(ctx, repoRoot, spec)
	if err != nil {
		if req.expectedOID != "" && errors.Is(err, errGitBlobNotFound) {
			return gitBlob{}, errGitBlobChanged
		}
		return gitBlob{}, err
	}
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

func readBatchBlobHeader(br *bufio.Reader, expectedOID string) (gitBlob, error) {
	header, err := br.ReadString('\n')
	if err != nil {
		return gitBlob{}, fmt.Errorf("read the header of git cat-file: %w", err)
	}
	fields := strings.Fields(header)
	switch {
	case len(fields) == 2 && (fields[1] == "missing" || fields[1] == "ambiguous"):
		if expectedOID != "" {
			return gitBlob{}, errGitBlobChanged
		}
		return gitBlob{}, errGitBlobNotFound
	case len(fields) != 3:
		return gitBlob{}, fmt.Errorf("unexpected header of git cat-file: %q", strings.TrimSpace(header))
	case fields[1] != "blob":
		return gitBlob{}, errGitBlobNotFound
	case expectedOID != "" && fields[0] != expectedOID:
		return gitBlob{}, errGitBlobChanged
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return gitBlob{}, fmt.Errorf("unexpected size in the header of git cat-file: %q", fields[2])
	}
	return gitBlob{totalSize: size, oid: fields[0]}, nil
}

// readBatchBlobRange reads the header from `git cat-file --batch`, skips to the
// requested offset and reads the selected bytes. A limit of zero skips the
// content read. A missing object or a tree returns errGitBlobNotFound unless
// the request requires a particular object ID and the object changed.
func readBatchBlobRange(r io.Reader, req gitBlobRange) (gitBlob, error) {
	br := bufio.NewReader(r)
	blob, err := readBatchBlobHeader(br, req.expectedOID)
	if err != nil {
		return gitBlob{}, err
	}
	size := blob.totalSize
	if req.offset < 0 || req.offset > size {
		return gitBlob{}, errGitBlobOffset
	}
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

func (svc *Service) handleGetGitFileStatus(
	ctx context.Context,
	r *leapmuxv1.GetGitFileStatusRequest,
	sender channel.ResponseWriter,
	summary func(context.Context, string) *leapmuxv1.GitRepoStatus,
) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}

	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()

	probe, err := preflightGitRepository(ctx, dirPath)
	var paths gitutil.WorktreePathsAndHead
	if err == nil {
		paths, err = queryDiscoveredRepository(ctx, dirPath, probe, gitutil.QueryWorktreePathsAndHead)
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
		remote    gitutil.RemoteIdentity
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		info, infoErr = buildGitPathInfo(gctx, dirPath, probe.Directory, paths)
		return nil
	})
	g.Go(func() error {
		files, filesErr = getGitFileStatusEntries(gctx, dirPath)
		return nil
	})
	g.Go(func() error {
		gitStatus = summary(gctx, dirPath)
		return nil
	})
	g.Go(func() error {
		remote = gitutil.ReadRemoteIdentity(gctx, dirPath)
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
	// GetWorktreeStatusSummary may return nil or omit identity
	// fields while path-info still succeeded. Backfill branch / origin /
	// worktree / toplevel from path-info so a partial probe cannot wipe
	// good frontend store state. Always canonicalize toplevel the same
	// way as repo_root so repo keys do not split on /var vs /private/var.
	status := mergeGitFileStatusFromPathInfo(gitStatus, info, remote)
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
}

// registerGitHandlers registers handlers for git operations on the local filesystem.
func registerGitHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceResolveCheckoutRootsProcedure, dispatchPlain, svc.resolveCheckoutRoots)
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
			if diagnostic := gitInfoDiscoveryDiagnostic(err); diagnostic != nil {
				sendProtoResponse(sender, diagnostic)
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
			remote := gitutil.ReadRemoteIdentity(gctx, dirPath)
			resp.OriginUrl, resp.RepositoryKey = remote.OriginURL, remote.RepositoryKey
			return nil
		})
		_ = g.Wait()
		if infoErr != nil {
			if diagnostic := gitInfoDiscoveryDiagnostic(infoErr); diagnostic != nil {
				sendProtoResponse(sender, diagnostic)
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
		resp.CheckoutDiscovery = leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_WORKTREE_FOUND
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
		svc.handleGetGitFileStatus(ctx, r, sender, gitutil.GetWorktreeStatusSummary)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetGitFileMetadataRequest, sender channel.ResponseWriter) {
		path, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		root, relative, err := gitFileLocation(ctx, path)
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		specs := []string{"HEAD:" + relative, ":0:" + relative}
		if r.GetBaseRef() != "" {
			base, err := resolveMergeBase(ctx, root, r.GetBaseRef())
			if err != nil {
				// The caller learns the reason from ListGitBranchChanges. Here, a failed
				// lookup omits its field, as it does for the other refs.
				slog.Debug("no merge base for the metadata of a file", "error", err)
			} else {
				specs = append(specs, base.oid+":"+relative)
			}
		}
		refs := gitFileMetadata(ctx, root, specs)
		response := &leapmuxv1.GetGitFileMetadataResponse{Head: refs[0], Staged: refs[1]}
		if len(refs) > 2 {
			response.MergeBase = refs[2]
		}
		if response.Head == nil && response.Staged == nil && response.MergeBase == nil {
			sendInternalError(sender, "failed to read Git file metadata")
			return
		}
		sendProtoResponse(sender, response)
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

		repoRoot, relPath, err := gitFileLocation(ctx, absPath)
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}

		spec, err := svc.gitFileSpec(ctx, caller.UserID, repoRoot, relPath, r.GetRef(), r.GetBaseRef())
		if err != nil {
			sendStatusError(sender, err)
			return
		}
		if spec == "" {
			sendProtoResponse(sender, &leapmuxv1.ReadGitFileResponse{Path: absPath})
			return
		}

		blob, err := readGitBlobRange(ctx, repoRoot, spec, gitBlobRange{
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
			if ambiguity, ok := errors.AsType[*worktreeAmbiguity](err); ok {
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
		for _, tab := range r.GetTabs() {
			if tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_FILE && refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_FILE_READ) {
				return
			}
		}
		if r.GetPrepareCheckoutActions() && r.GetSkipTreeWalk() {
			sendInvalidArgument(sender, "prepare_checkout_actions needs the walk that skip_tree_walk leaves out")
			return
		}
		ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		defer cancel()
		response, err := svc.inspectCloseCheckouts(ctx, r.GetTabs(), caller.UserID, closeReviewOptions{
			prepare:      r.GetPrepareCheckoutActions() && caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE),
			skipTreeWalk: r.GetSkipTreeWalk(),
		})
		if err != nil {
			slog.Error("inspect tabs close failed", "tab_count", len(r.GetTabs()), "error", err)
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, response)
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure, dispatchTracked, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.PrepareReviewedPushRequest, sender channel.ResponseWriter) {
		if r.GetWorkingDir() == "" {
			sendInvalidArgument(sender, "working_dir is required")
			return
		}
		// The dry run changes nothing, so it stops when the client leaves.
		ctx, cancel := context.WithTimeout(ctx, pushBranchTimeout)
		defer cancel()
		response := &leapmuxv1.PrepareReviewedPushResponse{}
		push, err := svc.prepareRequestedPush(ctx, caller.UserID, r)
		if err != nil {
			response.UnavailableReason = reviewedGitDiagnostic(err.Error())
		} else {
			response.Push = push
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
		if r.ReviewedPushSelectionId != nil {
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
		if svc.GitRepos != nil {
			svc.GitRepos.TriggerRefresh(workingDir)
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
		pin, pinErr := svc.verifyPinnedGit(ctx, caller.UserID, r.GetCheckoutPinId(), dirPath)
		if pinErr != nil {
			sendFailedPrecondition(sender, pinErr.Error())
			return
		}
		var resp *leapmuxv1.InspectBranchDeletionResponse
		if r.GetPrepareWorktreeRemoval() {
			resp, err = svc.inspectReviewedBranchDeletion(ctx, caller, dirPath, pin)
		} else {
			resp, err = svc.inspectBranchDeletion(ctx, dirPath)
			if err == nil {
				err = pin.verify(ctx)
			}
		}
		if errors.Is(err, errDetachedBranchDeletion) {
			sendFailedPrecondition(sender, "HEAD is detached. Check out a branch before deleting it.")
			return
		}
		if errors.Is(err, errPinChanged) {
			sendFailedPrecondition(sender, err.Error())
			return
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
			review, err := svc.inspectWorktreeLiveTabs(ctx, caller.UserID, dirPath)
			if err != nil {
				sendInternalError(sender, err.Error())
				return
			}
			sendProtoResponse(sender, review)
			return
		}
		if selectionID := r.GetRemovalSelectionId(); selectionID != "" {
			if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_GIT_WRITE) {
				return
			}
			canonical, err := nativeDirectory(dirPath)
			if err != nil {
				sendProtoResponse(sender, &leapmuxv1.InspectWorktreeRemovalResponse{BlockedReason: errSelectedWorktreeChanged.Error()})
				return
			}
			selection, err := svc.worktreeRemovalSelections.read(selectionID, caller.UserID, canonical, svc.Clock.Now(), false)
			if err == nil {
				var info *gitPathInfo
				info, err = selection.verify(ctx)
				if err == nil {
					err = svc.verifyReviewedRemovalEligibility(ctx, info, false, r.GetForce(), selection.forceReasons)
					if err == nil {
						_, err = selection.verify(ctx)
					}
				}
			}
			if err == nil {
				_, err = svc.worktreeRemovalSelections.read(selectionID, caller.UserID, canonical, svc.Clock.Now(), false)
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
		pin, pinErr := svc.verifyPinnedGit(ctx, caller.UserID, r.GetCheckoutPinId(), dirPath)
		if pinErr != nil {
			sendFailedPrecondition(sender, pinErr.Error())
			return
		}
		resp, err := svc.inspectBranchChange(ctx, dirPath)
		if err == nil {
			err = pin.verify(ctx)
		}
		if errors.Is(err, errPinChanged) {
			sendFailedPrecondition(sender, err.Error())
			return
		}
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
				if _, err := svc.verifyPinnedGit(ctx, caller.UserID, r.GetCheckoutPinId(), dirPath); err != nil {
					return err
				}
				if err := checkoutBranchInDir(ctx, dirPath, r.GetBranch()); err != nil {
					return err
				}
				if svc.GitRepos != nil {
					svc.GitRepos.TriggerRefresh(dirPath)
				}
				return nil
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
				if _, err := svc.verifyPinnedGit(ctx, caller.UserID, r.GetCheckoutPinId(), dirPath); err != nil {
					return err
				}
				if err := createBranchInDir(ctx, dirPath, r.GetNewBranch(), r.GetBaseBranch()); err != nil {
					return err
				}
				if svc.GitRepos != nil {
					svc.GitRepos.TriggerRefresh(dirPath)
				}
				return nil
			})
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, dispatchTracked, svc.handleDeleteBranch)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure, dispatchPlain, svc.handleGetBranchDeletionStatus)

	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, dispatchPlain, svc.handleListGitBranchChanges)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, dispatchPlain, svc.handleListReviewMarks)
	registerUserOnly(d, leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, dispatchTracked, svc.handleMarkFileReviewed)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, dispatchPlain, svc.handleListReviewDraftComments)
	registerUserOnly(d, leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, dispatchPlain, svc.handleGetReviewDraftAttachment)
	registerUserOnly(d, leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, dispatchTracked, svc.handleSaveReviewDraftComment)
	registerUserOnly(d, leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, dispatchTracked, svc.handleClaimReviewDraftComments)
	registerUserOnly(d, leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure, dispatchTracked, svc.handleReleaseReviewDraftComments)
	registerUserOnly(d, leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, dispatchTracked, svc.handleDeleteReviewDraftComments)

	registerGitOpsHandlers(d, svc)
}

func gitFileLocation(ctx context.Context, path string) (root, relative string, err error) {
	dir, lookup, err := resolveGitFileDirectory(path)
	if err != nil {
		return "", "", errors.New("failed to resolve file directory")
	}
	root, err = gitutil.QueryToplevel(ctx, dir)
	if err != nil {
		return "", "", errors.New("not a git repository")
	}
	relative, err = filepath.Rel(root, lookup)
	if err != nil {
		return "", "", errors.New("failed to compute relative path")
	}
	// Git uses slash separators in tree paths, including on Windows.
	return root, filepath.ToSlash(relative), nil
}

// Resolve each ref independently. Only object IDs enter Git's line-based
// batch input. A failed resolution must not look like a deleted file.
// The result has one entry for each spec, which is nil after a failed lookup.
func gitFileMetadata(ctx context.Context, root string, specs []string) []*leapmuxv1.GitFileMetadata {
	refs := make([]*leapmuxv1.GitFileMetadata, len(specs))
	ids := make([]string, len(specs))
	var group sync.WaitGroup
	for i, spec := range specs {
		group.Go(func() {
			oid, err := resolveGitBlobOID(ctx, root, spec)
			switch {
			case errors.Is(err, errGitBlobNotFound):
				refs[i] = &leapmuxv1.GitFileMetadata{}
			case err == nil:
				ids[i] = oid
			}
		})
	}
	group.Wait()

	var input strings.Builder
	for _, oid := range ids {
		if oid != "" {
			input.WriteString(oid)
			input.WriteByte('\n')
		}
	}
	if input.Len() == 0 {
		return refs
	}
	cmd := gitutil.NewGitCmd(ctx, "-C", root, "--no-replace-objects", "cat-file", "--batch-check")
	cmd.Stdin = strings.NewReader(input.String())
	output, err := cmd.Output()
	if err != nil {
		// A ref that did not resolve to an object still has a conclusive
		// absence even when the other ref's metadata could not be read.
		return refs
	}
	reader := bufio.NewReader(bytes.NewReader(output))
	for i, oid := range ids {
		if oid == "" {
			continue
		}
		blob, err := readBatchBlobHeader(reader, oid)
		switch {
		case errors.Is(err, errGitBlobNotFound):
			refs[i] = &leapmuxv1.GitFileMetadata{}
		case err == nil:
			refs[i] = &leapmuxv1.GitFileMetadata{Exists: true, BlobOid: blob.oid, TotalSize: blob.totalSize}
		}
	}
	return refs
}

// Git needs an existing working directory even when only the index or HEAD
// still contains the file. Resolve directory aliases but keep the final
// component literal so that Git reads a tracked symlink as a blob.
func resolveGitFileDirectory(path string) (directory, lookupPath string, err error) {
	for parent := filepath.Dir(path); ; {
		info, err := os.Lstat(parent)
		switch {
		case err != nil:
			if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return "", "", err
			}
		case info.IsDir() || info.Mode()&os.ModeSymlink != 0:
			directory, err := filepath.EvalSymlinks(parent)
			if err != nil {
				return "", "", err
			}
			if !info.IsDir() {
				target, err := os.Stat(directory)
				if err != nil {
					return "", "", err
				}
				if !target.IsDir() {
					break
				}
			}
			suffix, err := filepath.Rel(parent, path)
			if err != nil {
				return "", "", err
			}
			return directory, filepath.Join(directory, suffix), nil
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "", "", os.ErrNotExist
		}
		parent = next
	}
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
			// The dialog adopts every refreshed response, so this one carries the
			// commit too: an empty commit would pin an unborn HEAD.
			resp := &leapmuxv1.InspectLastTabCloseResponse{
				Target:   leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				RepoRoot: tabCtx.repoRoot, BranchName: branchOrShortSHA(tabCtx.pathInfo),
				WorkingDir: tabCtx.workingDir, WorktreePath: tabCtx.worktreeRoot, WorktreeId: tabCtx.worktreeID,
				HeadCommit: tabCtx.pathInfo.HeadSHA,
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

	var (
		snap    branchSnapshot
		policy  worktreeRemovalPolicy
		pushErr error
		snapErr error
	)
	if tabCtx.isWorktree {
		resp.Target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
		resp.ShouldPrompt = true
		resp.WorktreePath = tabCtx.worktreeRoot
		resp.WorktreeId = tabCtx.worktreeID
		// The commit that a confirmed removal pins (CloseTabRequest.expected_head_commit).
		resp.HeadCommit = tabCtx.pathInfo.HeadSHA

		var policyErr error
		if tabCtx.worktreeID == "" {
			// Untracked worktrees are always hard-blocked for removal; skip the
			// containment walk and git worktree list while still reading status safely.
			policy, policyErr = svc.evaluateWorktreeRemovalPolicyWithOptions(ctx, tabCtx.pathInfo, worktreeContainment{}, policyEvalOptions{
				needStatusDetails:     true,
				skipWorktreeLockCheck: true,
				skipCommitLoss:        true,
			})
		} else {
			policy, policyErr = svc.evaluateLiveWorktreeRemovalPolicy(ctx, tabCtx.pathInfo, policyEvalOptions{
				needStatusDetails: true,
			})
		}
		if policyErr != nil {
			if ctx.Err() != nil {
				slog.Warn("inspectLastTabClose: ctx cancelled during policy probe; closing without prompt",
					"tab_type", tabType, "tab_id", tabID, "error", policyErr)
				trace("ctx_cancelled")
				resp.Target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE
				resp.ShouldPrompt = false
				resp.ErrorHint = "close request was cancelled; closed without checking for uncommitted or unpushed changes"
				return resp, nil
			}
			// Keep prompting with an ErrorHint instead of silently closing a worktree tab.
			slog.Warn("inspectLastTabClose: worktree policy check failed; prompting with hint",
				"tab_type", tabType, "tab_id", tabID, "worktree", tabCtx.worktreeRoot, "error", policyErr)
			trace("policy_failed")
			resp.ErrorHint = "could not check whether git will remove this worktree" + truncateGitHint(policyErr.Error(), maxDegradedHintDetail)
			if tabCtx.worktreeID == "" {
				resp.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict("LeapMux does not track this worktree. Open an agent or terminal at its root before deletion.")
			}
			return resp, nil
		}
		snap, pushErr, snapErr = reviewedCheckoutSnapshot(ctx, tabCtx.pathInfo, policy)
	} else {
		var policyErr error
		policy, policyErr = svc.evaluateWorktreeRemovalPolicyWithOptions(ctx, tabCtx.pathInfo, worktreeContainment{}, policyEvalOptions{
			needStatusDetails:     true,
			skipWorktreeLockCheck: true,
		})
		if policyErr != nil {
			snapErr = policyErr
		} else {
			snap, pushErr, snapErr = reviewedCheckoutSnapshot(ctx, tabCtx.pathInfo, policy)
		}
	}
	if snapErr != nil {
		slog.Warn("inspectLastTabClose: git snapshot failed; closing without prompt",
			"tab_type", tabType, "tab_id", tabID,
			"commit_dir", tabCtx.commitDir(), "branch", tabCtx.branchName, "error", snapErr)
		trace("snapshot_failed")
		resp.Target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE
		resp.ShouldPrompt = false
		detail := truncateGitHint(snapErr.Error(), maxDegradedHintDetail)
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
	trace("diff_and_push_done")
	resp.GitState = snap.toProto(tabCtx.branchName)

	if tabCtx.isWorktree {
		if tabCtx.worktreeID == "" {
			resp.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict("LeapMux does not track this worktree. Open an agent or terminal at its root before deletion.")
			return resp, nil
		}
		if policy.hardBlock != "" {
			resp.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(policy.hardBlock)
			return resp, nil
		}
		resp.WorktreeRemovalVerdict = worktreeRemovalForceVerdict(policy.forceReasons)
		return resp, nil
	}

	// Non-worktree, last tab on branch: prompt only if the branch has
	// state the user might lose, or if working files could not be inspected.
	if policy.statusSkipped {
		resp.Target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH
		resp.ShouldPrompt = true
		resp.ErrorHint = policy.firstUninspectedReason()
	} else if snap.needsCloseWarning() {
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
// The branch list runs concurrently with the path probe so the response is
// correct regardless of the path's worktree disposition. The non-worktree
// response uses Branches for the dialog's switch-target picker; the worktree
// response strips Branches because the worktree dialog renders no picker.
func (svc *Service) inspectBranchDeletion(ctx context.Context, dirPath string) (*leapmuxv1.InspectBranchDeletionResponse, error) {
	return svc.inspectBranchDeletionWithPathInfo(ctx, dirPath, nil)
}

// inspectBranchDeletionWithPathInfo is inspectBranchDeletion for a caller that
// already discovered the checkout. Both worktrees and non-worktree checkouts
// route through evaluateWorktreeRemovalPolicyWithOptions and
// reviewedCheckoutSnapshot so local and submodule Git filters never execute.
func (svc *Service) inspectBranchDeletionWithPathInfo(ctx context.Context, dirPath string, discoveredInfo *gitPathInfo) (*leapmuxv1.InspectBranchDeletionResponse, error) {
	var (
		info        *gitPathInfo
		infoErr     error
		snap        branchSnapshot
		policy      worktreeRemovalPolicy
		policyErr   error
		branches    []*leapmuxv1.GitBranchEntry
		branchesErr error
		// branchLoss is what the in-place deletion of the current branch loses.
		branchLoss *commitLoss
	)
	if discoveredInfo != nil {
		info = discoveredInfo
	}

	g, gctx := errgroup.WithContext(ctx)
	if discoveredInfo == nil || !discoveredInfo.IsWorktree {
		g.Go(func() error {
			var (
				b   []*leapmuxv1.GitBranchEntry
				err error
			)
			if discoveredInfo != nil {
				b, err = listRepositoryBranches(gctx, gitutil.Repository{GitDir: discoveredInfo.CommonDir})
			} else {
				b, err = listGitBranches(gctx, dirPath)
			}
			if err != nil {
				branchesErr = err
				return nil
			}
			branches = b
			return nil
		})
	}
	g.Go(func() error {
		if discoveredInfo == nil {
			info, infoErr = queryGitPathInfo(gctx, dirPath)
			if infoErr != nil {
				return infoErr
			}
		}
		if info.IsWorktree {
			p, err := svc.evaluateLiveWorktreeRemovalPolicy(gctx, info, policyEvalOptions{
				needStatusDetails: true,
			})
			if err != nil {
				if gctx.Err() != nil {
					return err
				}
				policyErr = err
				s, _, snapErr := reviewedCheckoutSnapshot(gctx, info, worktreeRemovalPolicy{statusSkipped: true})
				if snapErr == nil {
					snap = s
				}
				return nil
			}
			s, _, err := reviewedCheckoutSnapshot(gctx, info, p)
			if err != nil {
				return err
			}
			policy = p
			snap = s
			return nil
		}
		p, err := svc.evaluateWorktreeRemovalPolicyWithOptions(gctx, info, worktreeContainment{}, policyEvalOptions{
			needStatusDetails:     true,
			skipWorktreeLockCheck: true,
		})
		if err != nil {
			return err
		}
		s, _, err := reviewedCheckoutSnapshot(gctx, info, p)
		if err != nil {
			return err
		}
		if info.BranchName != "" {
			branchLoss, err = readCommitLoss(gctx, gitutil.Repository{GitDir: info.CommonDir}, info.BranchName, info.HeadSHA)
			if err != nil {
				return err
			}
		}
		policy = p
		snap = s
		return nil
	})
	if err := g.Wait(); err != nil {
		if errors.Is(infoErr, errNotGitRepo) {
			return nil, errors.New("not a git repository")
		}
		return nil, err
	}

	if branchesErr != nil {
		if !info.IsWorktree {
			return nil, branchesErr
		}
		slog.Warn("inspectBranchDeletion: branches probe failed on worktree path; response omits branches",
			"dir", dirPath, "error", branchesErr)
	}

	resp := &leapmuxv1.InspectBranchDeletionResponse{
		IsWorktree: info.IsWorktree,
		BranchName: info.BranchName,
		GitState:   snap.toProto(info.BranchName),
	}
	if info.BranchName == "" {
		resp.DetachedHeadCommit = info.HeadSHA
	}
	if info.IsWorktree {
		resp.WorktreePath = info.TopLevel
		wt, wtErr := svc.Queries.GetWorktreeByPath(ctx, pathutil.Canonicalize(info.TopLevel))
		if wtErr == nil {
			resp.WorktreeId = wt.ID
		} else if !errors.Is(wtErr, sql.ErrNoRows) {
			return nil, wtErr
		}
		if policyErr != nil {
			slog.Warn("inspectBranchDeletion: worktree policy check failed; returning degraded response",
				"dir", dirPath, "error", policyErr)
			resp.ErrorHint = "could not check whether git will remove this worktree" + truncateGitHint(policyErr.Error(), maxDegradedHintDetail)
			return resp, nil
		}
		if policy.hardBlock != "" {
			resp.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(policy.hardBlock)
		} else {
			resp.WorktreeRemovalVerdict = worktreeRemovalForceVerdict(policy.forceReasons)
			resp.CommitLoss = commitLossIn(policy.forceReasons).toProto()
		}
	} else {
		resp.Branches = branches
		if info.BranchName != "" {
			resp.ReviewedTip = info.HeadSHA
			resp.CommitLoss = branchLoss.toProto()
		}
		if policy.statusSkipped {
			resp.ErrorHint = policy.firstUninspectedReason()
		}
	}
	return resp, nil
}

// inspectWorktreeRemoval reports whether `git worktree remove` can run against
// the working tree at dirPath. It is the legacy non-selection RPC face of
// worktreeRemovalBlockedReason; reviewed removals pass a removal_selection_id
// and verify through verifyReviewedRemovalEligibility instead.
func (svc *Service) inspectWorktreeRemoval(ctx context.Context, dirPath string) (*leapmuxv1.InspectWorktreeRemovalResponse, error) {
	reason, err := svc.worktreeRemovalBlockedReason(ctx, dirPath, nil)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.InspectWorktreeRemovalResponse{BlockedReason: reason}, nil
}

// worktreeRemovalBlockedReason checks Git's own `git worktree list` metadata
// for repository-level hard blocks that neither safe nor single-`--force`
// `git worktree remove` can override:
//
//   - git does not list the path as a working tree of this repository,
//   - it is the repository's MAIN working tree, which git removes never,
//   - `git worktree lock` holds it, which requires two `--force` flags
//     (LeapMux emits at most one).
//
// Callers reach this check through evaluateWorktreeRemovalPolicy (for inspect,
// close, and removal paths) or through the legacy non-selection
// inspectWorktreeRemoval RPC above.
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
	entry, err := worktreeEntryFor(entries, target)
	if err != nil {
		return "", err
	}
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

// worktreeEntryFor finds a registration by exact native path. A listing
// can contain missing directories, including the target during removal replay.
func worktreeEntryFor(entries []*leapmuxv1.GitWorktreeEntry, path string) (*leapmuxv1.GitWorktreeEntry, error) {
	target, targetAncestor, err := projectDirectory(path)
	if err != nil {
		return nil, err
	}
	var match *leapmuxv1.GitWorktreeEntry
	var unresolved error
	for _, entry := range entries {
		listed, err := gitWorktreeInventoryPath(entry)
		if err != nil {
			return nil, err
		}
		projected, ancestor, err := projectDirectory(listed)
		if err != nil {
			unresolved = fmt.Errorf("cannot resolve the worktree path from Git: %w", err)
			continue
		}
		if projected == target {
			if match != nil {
				return nil, errors.New("multiple worktree registrations share the same native path")
			}
			match = entry
			continue
		}
		// Missing paths under the same native ancestor can differ in case
		// or Unicode normalization and still denote the same directory.
		if unresolved == nil && target != targetAncestor && projected != ancestor && ancestor == targetAncestor &&
			strings.EqualFold(norm.NFC.String(projected), norm.NFC.String(target)) {
			unresolved = errors.New("cannot confirm the registration of the missing worktree")
		}
	}
	if match != nil {
		return match, nil
	}
	return nil, unresolved
}

func gitWorktreeInventoryPath(entry *leapmuxv1.GitWorktreeEntry) (string, error) {
	path := filepath.FromSlash(entry.GetPath())
	if !validAbsolutePath(path) {
		return "", errors.New("the worktree path from Git is invalid")
	}
	return path, nil
}

// inspectBranchChange reads path info and branches in one errgroup.
// ChangeBranchDialog opens against a fixed (workerId, gitToplevel) and needs both;
// returning them in a single RPC shares one queryGitPathInfo call instead of
// repeating it in GetGitInfo and ListGitBranches. The dialog requests working-tree
// state separately when the active mode needs a dirty-tree warning.
//
// Either failure cancels the other probe. Map errNotGitRepo from path
// discovery to "not a git repository" and propagate other errors.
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
		// Resolve the common Git directory independently of the path probe
		// so enumeration can run concurrently with checkout discovery.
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

// snapshotStatsPath selects the directory for Git probes.
// A linked worktree uses its already canonical info.TopLevel.
// Other paths use pathutil.Canonicalize(dirPath). Canonicalize resolves
// symlinks when possible and otherwise cleans the path, using the host's
// native separators.
func snapshotStatsPath(info *gitPathInfo, dirPath string) string {
	if info != nil && info.IsWorktree {
		// info.TopLevel was already canonicalized by queryGitPathInfo.
		return info.TopLevel
	}
	return pathutil.Canonicalize(dirPath)
}

// branchSnapshot holds the diff and push state from reviewedCheckoutSnapshot.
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
	return ": " + truncateGitDiagnostic(detail, cap)
}

func truncateGitDiagnostic(detail string, limit int) string {
	text, truncated := sanitizeUTF8TruncatedWithinBudget([]byte(detail), false, int64(limit))
	if truncated && limit >= len("…") {
		text, _ = sanitizeUTF8TruncatedWithinBudget([]byte(text), false, int64(limit-len("…")))
		return text + "…"
	}
	return text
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

type branchCheckout struct {
	local       string
	trackingRef string
	guess       bool
}

// Resolve both the checkout and the optional deletion against one inventory.
// An exact local spelling takes precedence for an unqualified CLI argument.
func resolveBranchCheckout(ctx context.Context, dir, selection, deleting string) (branchCheckout, error) {
	ref, expected, err := splitCheckoutSelection(selection)
	if err != nil {
		return branchCheckout{}, err
	}
	prefix, name := splitBranchRef(ref)
	if err := gitutil.ValidateBranchName(name); err != nil {
		return branchCheckout{}, err
	}
	if deleting == name {
		return branchCheckout{}, fmt.Errorf("switch_to_branch must differ from branch_to_delete: %w", gitutil.ErrInvalidArgument)
	}
	local := branchCheckout{local: name}
	if deleting == "" && prefix == localBranchPrefix {
		return local, nil
	}
	if deleting == "" && prefix == "" && !strings.Contains(name, "/") {
		return branchCheckout{local: name, guess: true}, nil
	}
	literalRef := localBranchPrefix + name
	remoteRef := remoteBranchPrefix + name
	refs := []string{literalRef, remoteRef}
	if deleting != "" {
		refs = append(refs, localBranchPrefix+deleting)
	}
	found, err := gitutil.HasRefs(ctx, dir, refs...)
	if err != nil {
		return branchCheckout{}, fmt.Errorf("failed to resolve %q: %w", name, err)
	}
	if deleting != "" && !found[localBranchPrefix+deleting] {
		return branchCheckout{}, fmt.Errorf("local branch %q does not exist: %w", deleting, gitutil.ErrInvalidArgument)
	}
	if prefix == localBranchPrefix {
		return local, nil
	}
	if prefix == remoteBranchPrefix && (!found[remoteRef] || found[literalRef]) {
		return branchCheckout{}, errCheckoutChanged
	}
	if found[literalRef] || !found[remoteRef] {
		return branchCheckout{local: name, guess: !found[literalRef]}, nil
	}

	mappings, err := readFetchMappings(ctx, dir)
	if err != nil {
		return branchCheckout{}, err
	}
	source, err := mappings.source(remoteRef)
	if err != nil {
		return branchCheckout{}, err
	}
	if expected != "" && source.branch != expected {
		return branchCheckout{}, errCheckoutChanged
	}
	if source.branch == deleting {
		return branchCheckout{}, fmt.Errorf("switch_to_branch must differ from branch_to_delete: %w", gitutil.ErrInvalidArgument)
	}
	destination := localBranchPrefix + source.branch
	locals, err := gitutil.HasRefs(ctx, dir, destination)
	if err != nil {
		return branchCheckout{}, fmt.Errorf("check local destination: %w", err)
	}
	if !locals[destination] {
		return branchCheckout{local: source.branch, trackingRef: remoteRef}, nil
	}
	if prefix == remoteBranchPrefix {
		return branchCheckout{}, errCheckoutChanged
	}
	// Only short CLI arguments may reuse an existing local branch. Refuse
	// substitution when the branch already tracks a different remote.
	cfg, err := readGitConfigRegexp(ctx, dir, fmt.Sprintf("^branch\\.%s\\.remote$", regexp.QuoteMeta(source.branch)))
	if err != nil {
		return branchCheckout{}, fmt.Errorf("read local branch tracking configuration: %w", err)
	}
	if tracking := cfg["branch."+source.branch+".remote"]; tracking != "" && tracking != source.remote {
		return branchCheckout{}, fmt.Errorf("refusing to check out %q: a local branch %q already exists but tracks %q, not %q", name, source.branch, tracking, source.remote)
	}
	return branchCheckout{local: source.branch}, nil
}

func (target branchCheckout) apply(ctx context.Context, dir string) error {
	// Branch-only switching cannot restore a file when a branch disappears.
	args := []string{"switch", "--no-guess", target.local}
	switch {
	case target.trackingRef != "":
		args = []string{"checkout", "-b", target.local, "--track", target.trackingRef}
	case target.guess:
		args = []string{"switch", target.local}
	}
	stderr, err := gitutil.OutputStderr(ctx, dir, args...)
	if err != nil {
		return wrapGitErr("check out branch", stderr, err)
	}
	return nil
}

func checkoutBranchInDir(ctx context.Context, dir, branch string) error {
	target, err := resolveBranchCheckout(ctx, dir, branch, "")
	if err != nil {
		return err
	}
	return target.apply(ctx, dir)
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

var (
	errBranchReviewChanged = errors.New("the checked out branch or its tip changed after review")
	errBranchMoved         = errors.New("the deletion stopped because the branch moved to another commit")
)

// branchDeletion is what deleteBranchInDirWithInfo did.
type branchDeletion struct {
	// switched means that the checkout completed. An error then describes the
	// deletion alone.
	switched bool
	// deletedCommit is the commit of the deleted branch, or "" when the branch
	// stays.
	deletedCommit string
}

// deleteBranchInDirWithInfo deletes the requested branch in workingDir. When
// switch_to_branch is non-empty, it checks out that branch first. When it is
// empty and workingDir is not currently on the branch to delete (including
// detached HEAD), it deletes the branch directly without changing HEAD. When it
// is empty and workingDir is currently on the branch to delete, it switches to a
// local fallback branch (main, master, or the sole remaining local branch)
// before deleting.
//
// Without force, it refuses a deletion that loses commits with a
// commitLossError, before the checkout.
//
// If checkout succeeds but deletion fails, it keeps the checkout and returns
// the deletion error with the checkout result. Invalid arguments wrap
// gitutil.ErrInvalidArgument so sendBranchMutationResult reports
// InvalidArgument.
//
// The caller holds the index lock of the repository, and current is the
// checkout that it read under that lock.
//
// `parent` is expected to be a generous outer ctx (e.g. 2*branchMutationTimeout)
// rather than a single branchMutationTimeout-limited ctx: each phase
// applies its own branchMutationTimeout, and sharing a single 30s budget
// across checkout + delete would let a slow first phase starve the
// second.
func deleteBranchInDirWithInfo(parent context.Context, workingDir string, current *gitPathInfo, request *leapmuxv1.DeleteBranchRequest) (branchDeletion, error) {
	branchToDelete := gitutil.TrimRefPadding(request.GetBranchToDelete())
	switchTo := gitutil.TrimRefPadding(request.GetSwitchToBranch())
	if request.ReviewedTip != nil && (current.IsWorktree || current.BranchName != branchToDelete ||
		current.HeadSHA == "" || current.HeadSHA != request.GetReviewedTip()) {
		return branchDeletion{}, errBranchReviewChanged
	}
	if err := gitutil.ValidateBranchName(branchToDelete); err != nil {
		return branchDeletion{}, err
	}
	repository := gitutil.Repository{GitDir: current.CommonDir}

	var target *branchCheckout
	if switchTo != "" || current.BranchName == branchToDelete {
		probeCtx, cancel := context.WithTimeout(parent, gitReadTimeout)
		defer cancel()
		if switchTo == "" {
			chosen, err := pickDefaultSwitchBranch(probeCtx, repository, branchToDelete)
			if err != nil {
				return branchDeletion{}, err
			}
			switchTo = localBranchPrefix + chosen
		}
		resolved, err := resolveBranchCheckout(probeCtx, workingDir, switchTo, branchToDelete)
		if err != nil {
			return branchDeletion{}, err
		}
		target = &resolved
	}
	tip, err := readDeletableTip(parent, repository, workingDir, branchToDelete, request.GetForce())
	if err != nil {
		return branchDeletion{}, err
	}
	if request.ReviewedTip != nil && tip != request.GetReviewedTip() {
		return branchDeletion{}, errBranchReviewChanged
	}

	var deletion branchDeletion
	if target != nil {
		checkoutCtx, cancelCheckout := context.WithTimeout(parent, branchMutationTimeout)
		defer cancelCheckout()
		if err := target.apply(checkoutCtx, workingDir); err != nil {
			return branchDeletion{}, err
		}
		deletion.switched = true
	}

	deleteCtx, cancelDelete := context.WithTimeout(parent, branchMutationTimeout)
	defer cancelDelete()
	if err := deleteBranchAtTip(deleteCtx, workingDir, branchToDelete, tip); err != nil {
		if deletion.switched {
			// Keep the completed checkout. The branch to delete may differ from
			// the previous checkout, so switching back to it could misdirect the user.
			err = fmt.Errorf("checkout succeeded, but %w", err)
		}
		return deletion, err
	}
	deletion.deletedCommit = tip
	return deletion, nil
}

// deleteBranchAtTip deletes branch while it still points at tip. A checkout
// hook or another Git process can move the branch after readDeletableTip, and
// no check covered the commits of the new tip.
func deleteBranchAtTip(ctx context.Context, workingDir, branch, tip string) error {
	now, err := exactRefFields(ctx, workingDir, localBranchPrefix+branch, "%(objectname)")
	if err != nil {
		return fmt.Errorf("the Worker could not verify the tip of branch %q. %w", branch, err)
	}
	if now != tip {
		return errBranchMoved
	}
	// Keep Git's own checked-out-branch protection when deleting the branch.
	if err := gitutil.DeleteBranch(ctx, workingDir, branch); err != nil {
		// Git can fail after it deleted the ref, so the message gives the commit
		// that restores the branch.
		return fmt.Errorf("the Worker could not confirm the deletion of branch %q at commit %s. %w", branch, tip, err)
	}
	return nil
}

// readDeletableTip returns the commit that branch points at. Without force, it
// refuses a branch whose deletion loses commits.
func readDeletableTip(parent context.Context, repository gitutil.Repository, workingDir, branch string, force bool) (string, error) {
	ctx, cancel := context.WithTimeout(parent, gitReadTimeout)
	defer cancel()
	tip, err := exactRefFields(ctx, workingDir, localBranchPrefix+branch, "%(objectname)")
	if err != nil {
		return "", fmt.Errorf("read the tip of branch %q: %w", branch, err)
	}
	if tip == "" {
		return "", fmt.Errorf("local branch %q does not exist: %w", branch, gitutil.ErrInvalidArgument)
	}
	if force {
		return tip, nil
	}
	loss, err := readCommitLoss(ctx, repository, branch, tip)
	if err != nil {
		return "", err
	}
	if loss != nil {
		return "", &commitLossError{*loss}
	}
	return tip, nil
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

// validateBranchCreationArgs applies the Git ref rules to both arguments.
// A flag such as --orphan in the base field would change the checkout command.
func validateBranchCreationArgs(newBranch, baseBranch string) (string, string, error) {
	newBranch = gitutil.TrimRefPadding(newBranch)
	if err := gitutil.ValidateBranchName(newBranch); err != nil {
		return "", "", err
	}
	baseBranch = gitutil.TrimRefPadding(baseBranch)
	if baseBranch != "" {
		_, name := splitBranchRef(baseBranch)
		if err := gitutil.ValidateBranchName(name); err != nil {
			return "", "", err
		}
	}
	return newBranch, baseBranch, nil
}

// createBranchInDir uses an explicit base only as a starting point, even
// when branch.autoSetupMerge would configure an upstream for the new branch.
func createBranchInDir(ctx context.Context, workingDir, newBranch, baseBranch string) error {
	newBranch, baseBranch, err := validateBranchCreationArgs(newBranch, baseBranch)
	if err != nil {
		return err
	}
	if prefix, _ := splitBranchRef(baseBranch); prefix != "" {
		baseBranch, err = exactBranchCommit(ctx, workingDir, baseBranch)
		if err != nil {
			return err
		}
	}
	args := []string{"checkout", "-b", newBranch}
	if baseBranch != "" {
		args = append(args, "--no-track", baseBranch)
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
	if !filepath.IsAbs(first) || !filepath.IsAbs(second) {
		return false, nil
	}
	if first == second {
		return true, nil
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

// errNoTabWorkingDir distinguishes a tab without a working directory from
// a tab whose directory is unreadable. Image and artifact tabs have none.
var errNoTabWorkingDir = errors.New("tab has no working directory recorded")

// getTabWorkingDir resolves the directory for a tab's Git operations.
// Agents and terminals store it on their own rows. File and browser tabs
// store it in a payload keyed by user and tab ID, so they require userID.
// Agent and terminal IDs are globally unique and allow an empty userID here.
//
// hasOtherNonWorktreeTabOnBranch requires an owner for every tab type.
// Even when an agent closes, the scan must include the user's file and
// browser tabs to determine whether another tab still uses the branch.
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
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_BROWSER:
		payload, err := svc.TabPayloads.Get(ctx, userID, tabID)
		if err != nil {
			return "", fmt.Errorf("resolve tab payload working dir: %w", err)
		}
		return payload.GetWorkingDir(), nil
	case leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, leapmuxv1.TabType_TAB_TYPE_USAGE, leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS:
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
	return hasOtherNonWorktreeTabInDirs(gctx, dirs, probe, repoGitDir, branchName), nil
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
		// (their parent scan found a hit and cancelled). Retry with our
		// own context up to branchInfoProbeMaxRetries times.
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
	var added64, deleted64 int64
	for _, f := range entries {
		added64 += int64(f.GetLinesAdded()) + int64(f.GetStagedLinesAdded())
		deleted64 += int64(f.GetLinesDeleted()) + int64(f.GetStagedLinesDeleted())
	}
	return clampNonNegativeInt32(added64), clampNonNegativeInt32(deleted64), untracked, hasChanges, nil
}

// clampNonNegativeInt32 clamps a signed int64 count into [0, math.MaxInt32].
func clampNonNegativeInt32(n int64) int32 {
	if n <= 0 {
		return 0
	}
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n)
}

// parseNonNegativeInt32 parses a decimal line count into a non-negative int32,
// clamping overflows to math.MaxInt32 and treating invalid or negative input as 0.
func parseNonNegativeInt32(raw string) int32 {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) && n > 0 {
			return math.MaxInt32
		}
		return 0
	}
	return clampNonNegativeInt32(n)
}

// parseDiffShortstat extracts (added, deleted) line counts from
// `git diff --shortstat` output. Empty or unparseable input yields (0,0).
func parseDiffShortstat(out string) (added, deleted int32) {
	if m := shortstatInsRe.FindStringSubmatch(out); m != nil {
		added = parseNonNegativeInt32(m[1])
	}
	if m := shortstatDelRe.FindStringSubmatch(out); m != nil {
		deleted = parseNonNegativeInt32(m[1])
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
		gitutil.TrimRefPadding(cfg["branch."+branchName+".remote"]) != "" &&
		gitutil.TrimRefPadding(cfg["branch."+branchName+".merge"]) != ""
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
			f.Size = new(s.size)
			f.ModTime = new(s.modTime)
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

// readLocalGitConfigRegexp reads repository and worktree configuration
// (including local includes) while ignoring user-global and system Git config
// so host-wide tools such as git-lfs in ~/.gitconfig do not look like
// repository-configured filters.
func readLocalGitConfigRegexp(ctx context.Context, dir, pattern string) (map[string]string, error) {
	output, diagnostic, err := gitutil.CaptureWithEnv(
		ctx,
		dir,
		[]string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull},
		"config", "-z", "--get-regexp", pattern,
	)
	return parseGitConfigRegexpOutput(ctx, output, diagnostic, err)
}

// readGitConfigValues keeps repeated values in Git's configuration order.
func readGitConfigValues(ctx context.Context, dir, pattern string) (map[string][]string, error) {
	output, diagnostic, err := gitutil.Capture(ctx, dir, "config", "-z", "--get-regexp", pattern)
	return parseGitConfigValuesOutput(ctx, output, diagnostic, err)
}

func parseGitConfigRegexpOutput(ctx context.Context, output, diagnostic []byte, err error) (map[string]string, error) {
	values, parseErr := parseGitConfigValuesOutput(ctx, output, diagnostic, err)
	if parseErr != nil || len(values) == 0 {
		return nil, parseErr
	}
	result := make(map[string]string, len(values))
	for key, entries := range values {
		result[key] = entries[len(entries)-1]
	}
	return result, nil
}

func parseGitConfigValuesOutput(ctx context.Context, output, diagnostic []byte, err error) (map[string][]string, error) {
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
	native, _ := errors.AsType[*exec.ExitError](commandError.RunError)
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
	if absent, ok := errors.AsType[*notGitRepoErr](err); ok {
		if absent.underlying != nil {
			return absent.underlying.Error(), true
		}
		return "", true
	}
	if diagnostic, ok := errors.AsType[*gitDiscoveryError](err); ok {
		return diagnostic.Error(), true
	}
	return "", errors.Is(err, errNotGitRepo)
}

func gitInfoDiscoveryDiagnostic(err error) *leapmuxv1.GetGitInfoResponse {
	hint, report := gitDiscoveryHint(err)
	if !report {
		return nil
	}
	discovery := leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE
	if errors.Is(err, errNotGitRepo) {
		discovery = leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_NO_WORKTREE
	}
	return &leapmuxv1.GetGitInfoResponse{ErrorHint: hint, CheckoutDiscovery: discovery}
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

// nthField returns the content after the nth space in s, counting from one.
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

		addedVal := parseNonNegativeInt32(tabs[0])
		deletedVal := parseNonNegativeInt32(tabs[1])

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
	paths, err := queryDiscoveredRepository(ctx, dirPath, probe, gitutil.QueryWorktreePathsAndHead)
	if err != nil {
		return nil, err
	}
	return buildGitPathInfo(ctx, dirPath, probe.Directory, paths)
}

func buildGitPathInfo(ctx context.Context, dirPath, directory string, paths gitutil.WorktreePathsAndHead) (*gitPathInfo, error) {
	info := &gitPathInfo{Directory: directory, TopLevel: paths.TopLevel, GitDir: paths.GitDir, CommonDir: paths.CommonDir,
		IsWorktree: !pathutil.SamePath(paths.GitDir, paths.CommonDir)}
	var err error
	info.MainWorktreeRoot, err = resolveMainWorktreeRoot(ctx, paths.WorktreePaths, info.IsWorktree)
	if err != nil {
		return nil, err
	}
	info.RepoRoot = paths.CommonDir
	if info.MainWorktreeRoot != "" {
		info.RepoRoot = info.MainWorktreeRoot
	}
	if paths.HeadResolved {
		info.HeadSHA = paths.HeadSHA
		if branch, attached := strings.CutPrefix(paths.HeadRef, "refs/heads/"); attached {
			info.BranchName = branch
		}
		return info, nil
	}
	if !paths.HeadUnborn {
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

// resolveMainWorktreeRoot avoids spawning `git worktree list --porcelain -z`
// for standard `.git` layouts where the main checkout root is already proved
// by rev-parse, falling back to the full worktree catalog for separate git
// dirs, submodules, bare repositories, symlinks, and any mismatch.
func resolveMainWorktreeRoot(ctx context.Context, paths gitutil.WorktreePaths, isWorktree bool) (string, error) {
	if !isWorktree {
		if paths.TopLevel != "" &&
			!pathutil.SamePath(paths.TopLevel, paths.CommonDir) &&
			pathutil.SamePath(filepath.Join(paths.TopLevel, ".git"), paths.CommonDir) {
			if st, err := os.Lstat(paths.CommonDir); err == nil && st.IsDir() {
				return paths.TopLevel, nil
			}
		}
	} else if filepath.Base(paths.CommonDir) == ".git" {
		candidate := pathutil.Canonicalize(filepath.Dir(paths.CommonDir))
		if !pathutil.SamePath(candidate, paths.CommonDir) {
			if st, err := os.Lstat(paths.CommonDir); err == nil && st.IsDir() {
				if cst, err := os.Stat(candidate); err == nil && cst.IsDir() {
					if isStandardMainWorktreeConfig(paths.CommonDir) {
						return candidate, nil
					}
					candPaths, err := discoverGitRepository(ctx, candidate, gitutil.QueryWorktreePaths)
					if err == nil &&
						pathutil.SamePath(candPaths.TopLevel, candidate) &&
						pathutil.SamePath(candPaths.CommonDir, paths.CommonDir) &&
						pathutil.SamePath(candPaths.GitDir, paths.CommonDir) {
						return candidate, nil
					}
					if ctx.Err() != nil {
						return "", ctx.Err()
					}
				}
			}
		}
	}
	entries, err := (gitutil.Repository{GitDir: paths.CommonDir}).Worktrees(ctx)
	if err != nil {
		return "", err
	}
	return verifiedMainWorktreeRoot(ctx, paths, entries)
}

// isStandardMainWorktreeConfig reports whether commonDir/config proves that
// filepath.Dir(commonDir) is a non-bare main worktree without spawning git.
// It fails closed on any non-standard directive (includes, core.worktree,
// bare != false, line continuations, or external git config env overrides) so
// callers fall back to git for every unusual repository layout.
func isStandardMainWorktreeConfig(commonDir string) bool {
	if os.Getenv("GIT_CONFIG_GLOBAL") != "" ||
		os.Getenv("GIT_CONFIG_PARAMETERS") != "" ||
		os.Getenv("GIT_CONFIG_COUNT") != "" {
		return false
	}
	if _, err := os.Lstat(filepath.Join(commonDir, "HEAD")); err != nil {
		return false
	}
	configPath := filepath.Join(commonDir, "config")
	st, err := os.Lstat(configPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return false
	}
	data, err := regularfile.Read(configPath, 64<<10)
	if err != nil {
		return false
	}
	section := ""
	bareFalse := false
	for rawLine := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasSuffix(line, `\`) {
			return false
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				return false
			}
			if rest := strings.TrimSpace(line[end+1:]); rest != "" && rest[0] != '#' && rest[0] != ';' {
				return false
			}
			header := strings.TrimSpace(line[1:end])
			name := header
			if sp := strings.IndexAny(header, " \t\""); sp >= 0 {
				name = header[:sp]
			}
			section = strings.ToLower(name)
			if section == "include" || section == "includeif" {
				return false
			}
			continue
		}
		if section != "core" {
			continue
		}
		// Strip trailing comments outside quotes; fall back on quoted values.
		if strings.ContainsRune(line, '"') {
			return false
		}
		if idx := strings.IndexAny(line, "#;"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		key, val, hasEq := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "worktree" {
			return false
		}
		if key == "bare" {
			if !hasEq || strings.ToLower(strings.TrimSpace(val)) != "false" {
				return false
			}
			bareFalse = true
		}
	}
	return bareFalse
}

// verifiedMainWorktreeRoot verifies the catalog's candidate before publishing it.
// A separate administrative directory can occupy Git's non-bare first entry.
func verifiedMainWorktreeRoot(ctx context.Context, selected gitutil.WorktreePaths, entries []gitutil.WorktreeEntry) (string, error) {
	return gitutil.VerifiedMainWorktreeRoot(ctx, selected, entries, func(ctx context.Context, candidate string) (gitutil.WorktreePaths, bool, error) {
		paths, err := discoverGitRepository(ctx, candidate, gitutil.QueryWorktreePaths)
		if errors.Is(err, errNotGitRepo) {
			return gitutil.WorktreePaths{}, false, nil
		}
		if err != nil {
			return gitutil.WorktreePaths{}, false, err
		}
		return paths, true, nil
	})
}

// mergeGitFileStatusFromPathInfo backfills identity fields from path-info when
// GetWorktreeStatusSummary returned nil or omitted them. Path-info is authoritative for
// branch / toplevel / worktree / origin on the queried dir; porcelain-derived
// counters on the input status are preserved.
func mergeGitFileStatusFromPathInfo(
	status *leapmuxv1.GitRepoStatus,
	info *gitPathInfo,
	remote gitutil.RemoteIdentity,
) *leapmuxv1.GitRepoStatus {
	if status == nil {
		status = &leapmuxv1.GitRepoStatus{}
	} else {
		status = proto.Clone(status).(*leapmuxv1.GitRepoStatus)
	}
	status.Toplevel = pathutil.NormalizeNative(pathutil.Canonicalize(info.TopLevel))
	status.RepoRoot = pathutil.NormalizeNative(info.RepoRoot)
	status.Branch = branchOrShortSHA(info)
	status.OriginUrl, status.RepositoryKey = remote.OriginURL, remote.RepositoryKey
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
	return shortCommit(info.HeadSHA)
}

// shortCommit shortens a commit ID to shortSHALen characters. It returns a
// shorter ID, such as the "" of an unborn HEAD, unchanged.
func shortCommit(sha string) string {
	if len(sha) < shortSHALen {
		return sha
	}
	return sha[:shortSHALen]
}

// listGitBranches returns local and remote-tracking branches in one query.
// Each ref is a distinct creation base even when the two tips currently match.
func listGitBranches(ctx context.Context, dir string) ([]*leapmuxv1.GitBranchEntry, error) {
	paths, err := gitutil.QueryWorktreePaths(ctx, dir)
	if err != nil {
		return nil, err
	}
	return listRepositoryBranches(ctx, gitutil.Repository{GitDir: paths.CommonDir})
}

func listRepositoryBranches(ctx context.Context, repository gitutil.Repository) ([]*leapmuxv1.GitBranchEntry, error) {
	out, err := repository.Output(ctx, "for-each-ref",
		"--format=%(refname)%00%(symref)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}

	const (
		headsPrefix   = "refs/heads/"
		remotesPrefix = "refs/remotes/"
	)
	var (
		localBranches  []*leapmuxv1.GitBranchEntry
		remoteBranches []*leapmuxv1.GitBranchEntry
	)
	for _, record := range gitutil.ParseLines(out) {
		ref, symbolicTarget, _ := strings.Cut(record, "\x00")
		switch {
		case strings.HasPrefix(ref, headsPrefix):
			name := ref[len(headsPrefix):]
			if name == "" {
				continue
			}
			localBranches = append(localBranches, &leapmuxv1.GitBranchEntry{Name: name, IsRemote: false})
		case strings.HasPrefix(ref, remotesPrefix):
			name := ref[len(remotesPrefix):]
			// A direct origin/feature/HEAD is a branch. A symbolic
			// group/origin/HEAD can identify the default of a nested remote.
			_, suffix, hasSlash := strings.Cut(name, "/")
			if !hasSlash || suffix == "HEAD" || (symbolicTarget != "" && strings.HasSuffix(name, "/HEAD")) {
				continue
			}
			remoteBranches = append(remoteBranches, &leapmuxv1.GitBranchEntry{Name: name, IsRemote: true})
		}
	}

	if len(remoteBranches) > 0 {
		mappings, err := readFetchMappings(ctx, repository.GitDir)
		if err != nil {
			return nil, err
		}
		for _, entry := range remoteBranches {
			// Unmapped and ambiguous refs remain available as creation bases.
			if source, err := mappings.source(remoteBranchPrefix + entry.Name); err == nil {
				entry.CheckoutBranch = new(source.branch)
			}
		}
	}
	return append(localBranches, remoteBranches...), nil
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
