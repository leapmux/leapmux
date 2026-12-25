package service

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/validate"
)

// maxBranchChanges is the largest number of files in one ListGitBranchChanges reply.
const maxBranchChanges = 5000

// maxCountedFileBytes is the size up to which the Worker counts the lines of an untracked file.
// Git counts the lines of every tracked file itself.
const maxCountedFileBytes = 16 << 20

// binaryProbeBytes is the length of the prefix in which Git looks for a NUL byte to tell a
// binary file from a text file.
const binaryProbeBytes = 8000

// branchBase is the commit from which a branch and its base branch went different ways.
type branchBase struct {
	// baseRef is the base for the user: the requested one, or the default that Git resolved.
	baseRef string
	oid     string
}

// gitBaseError reports a base that no comparison can use. Its message is for the user.
type gitBaseError struct {
	code    codes.Code
	message string
}

func (e *gitBaseError) Error() string { return e.message }

func sendGitBaseError(sender channel.ResponseWriter, err error) {
	if base, ok := errors.AsType[*gitBaseError](err); ok {
		_ = sender.SendError(int32(base.code), base.message)
		return
	}
	sendInternalError(sender, err.Error())
}

// resolveMergeBase returns the merge base of HEAD and baseRef. An empty baseRef means the
// default base: origin/HEAD, then the branch main, then the branch master.
func resolveMergeBase(ctx context.Context, root, baseRef string) (branchBase, error) {
	base, revision, err := resolveBaseRef(ctx, root, gitutil.TrimRefPadding(baseRef))
	if err != nil {
		return branchBase{}, err
	}
	baseOID, err := resolveCommit(ctx, root, revision)
	if err != nil {
		return branchBase{}, err
	}
	if baseOID == "" {
		return branchBase{}, &gitBaseError{codes.NotFound, fmt.Sprintf("The base branch %s does not exist.", refLabel(base))}
	}
	head, err := resolveCommit(ctx, root, "HEAD")
	if err != nil {
		return branchBase{}, err
	}
	if head == "" {
		return branchBase{}, &gitBaseError{codes.FailedPrecondition, "This branch has no commits yet."}
	}
	oid, err := gitutil.Output(ctx, root, "merge-base", head, baseOID)
	if err != nil {
		// Git exits with 1, and prints nothing, when the two have no common commit.
		if native := nativeGitExit(err); native != nil && native.ExitCode() == 1 && len(native.Stderr) == 0 {
			return branchBase{}, &gitBaseError{codes.FailedPrecondition, fmt.Sprintf("This branch and %s have no common history.", refLabel(base))}
		}
		return branchBase{}, fmt.Errorf("find the merge base: %w", err)
	}
	return branchBase{baseRef: base, oid: strings.TrimSpace(oid)}, nil
}

// refLabel returns what a user reads for a ref: release/1.4 for refs/heads/release/1.4. The app
// sends the full name, because a tag can have the short one also.
func refLabel(ref string) string {
	for _, prefix := range []string{"refs/heads/", "refs/remotes/"} {
		if label, ok := strings.CutPrefix(ref, prefix); ok {
			return label
		}
	}
	return ref
}

// resolveBaseRef returns the base for the user, and the revision that Git reads for it.
func resolveBaseRef(ctx context.Context, root, baseRef string) (base, revision string, err error) {
	if strings.HasPrefix(baseRef, "-") {
		return "", "", &gitBaseError{codes.InvalidArgument, "base_ref must not start with '-'"}
	}
	if baseRef != "" {
		// A branch wins over a tag with the same name, because the user chooses a branch.
		local, remote, err := gitutil.LookupRef(ctx, root, baseRef)
		switch {
		case err != nil:
			return "", "", err
		case local:
			return baseRef, "refs/heads/" + baseRef, nil
		case remote:
			return baseRef, "refs/remotes/" + baseRef, nil
		default:
			return baseRef, baseRef, nil
		}
	}
	const originHead = "refs/remotes/origin/HEAD"
	found, err := gitutil.HasRefs(ctx, root, originHead, "refs/heads/main", "refs/heads/master")
	if err != nil {
		return "", "", err
	}
	switch {
	case found[originHead]:
		// The name of the branch says more than "origin/HEAD".
		if name, err := gitutil.Output(ctx, root, "symbolic-ref", "--quiet", "--short", originHead); err == nil {
			return gitutil.TrimRefPadding(name), originHead, nil
		}
		return "origin/HEAD", originHead, nil
	case found["refs/heads/main"]:
		return "main", "refs/heads/main", nil
	case found["refs/heads/master"]:
		return "master", "refs/heads/master", nil
	}
	return "", "", &gitBaseError{codes.FailedPrecondition, "This repository has no default base branch. Choose a base branch."}
}

// resolveCommit returns the commit of a revision, or "" when Git finds none.
func resolveCommit(ctx context.Context, root, revision string) (string, error) {
	oid, err := gitutil.Output(ctx, root, "rev-parse", "--verify", "--quiet", "--end-of-options", revision+"^{commit}")
	if err != nil {
		if native := nativeGitExit(err); native != nil && native.ExitCode() == 1 {
			return "", nil
		}
		return "", fmt.Errorf("resolve %s: %w", revision, err)
	}
	return strings.TrimSpace(oid), nil
}

func (svc *Service) handleListGitBranchChanges(ctx context.Context, _ channel.Caller, r *leapmuxv1.ListGitBranchChangesRequest, sender channel.ResponseWriter) {
	dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	info, err := queryGitPathInfo(ctx, dirPath)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	base, err := resolveMergeBase(ctx, info.TopLevel, r.GetBaseRef())
	if err != nil {
		sendGitBaseError(sender, err)
		return
	}
	files, truncated, err := listBranchChanges(ctx, info.TopLevel, base.oid, maxBranchChanges)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	response := &leapmuxv1.ListGitBranchChangesResponse{
		RepoRoot:     info.RepoRoot,
		Branch:       info.BranchName,
		BaseRef:      base.baseRef,
		MergeBaseOid: base.oid,
		Truncated:    truncated,
	}
	fitBranchChanges(response, files, svc.payloadBudget(sender))
	sendProtoResponse(sender, response)
}

// fitBranchChanges puts the first files that fit in budget into response.
func fitBranchChanges(response *leapmuxv1.ListGitBranchChangesResponse, files []*leapmuxv1.GitBranchChange, budget int64) {
	// The tag and the length of one entry take at most 6 bytes.
	const entryOverhead = 6
	used := int64(proto.Size(response)) + entryOverhead
	for i, file := range files {
		used += int64(proto.Size(file)) + entryOverhead
		if used > budget {
			response.Files, response.Truncated = files[:i], true
			return
		}
	}
	response.Files = files
}

// listBranchChanges returns every file that differs between the commit base and the working
// tree, untracked files included, ordered by path. truncated reports that more than limit exist.
func listBranchChanges(ctx context.Context, root, base string, limit int) (files []*leapmuxv1.GitBranchChange, truncated bool, err error) {
	var (
		diff, untracked       []byte
		diffErr, untrackedErr error
		group                 sync.WaitGroup
	)
	group.Go(func() {
		diff, diffErr = gitutil.DiffBytes(ctx, root, "--raw", "--numstat", "--find-renames", "-z", base, "--")
	})
	group.Go(func() {
		untracked, untrackedErr = gitutil.Bytes(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	})
	group.Wait()
	if err := errors.Join(diffErr, untrackedErr); err != nil {
		return nil, false, fmt.Errorf("compare the working tree with the merge base: %w", err)
	}

	files = parseBranchDiff(diff)
	byPath := make(map[string]*leapmuxv1.GitBranchChange, len(files))
	for _, file := range files {
		byPath[file.GetPath()] = file
	}
	// The files whose lines Git did not count.
	uncounted := map[string]bool{}
	for _, path := range gitutil.SplitNUL(untracked) {
		// A nested repository has a slash at the end, but a review mark stores its path without one.
		path = strings.TrimSuffix(path, "/")
		uncounted[path] = true
		if deleted := byPath[path]; deleted != nil {
			// `git rm --cached` leaves the file in the working tree.
			deleted.Status = leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED
			continue
		}
		files = append(files, &leapmuxv1.GitBranchChange{
			Path: path, Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED,
		})
	}
	slices.SortFunc(files, func(a, b *leapmuxv1.GitBranchChange) int { return cmp.Compare(a.GetPath(), b.GetPath()) })
	if len(files) > limit {
		files, truncated = files[:limit], true
	}

	paths := make([]string, len(files))
	for i, file := range files {
		paths[i] = file.GetPath()
	}
	hashes, err := gitutil.HashWorkingFiles(ctx, root, paths, false)
	if err != nil {
		return nil, false, fmt.Errorf("hash the changed files: %w", err)
	}
	for _, file := range files {
		path := file.GetPath()
		file.BlobOid = hashes[path]
		if uncounted[path] {
			file.LinesAdded, file.Binary = countWorkingLines(filepath.Join(root, filepath.FromSlash(path)))
		}
		// A string field of a reply holds only UTF-8.
		file.Path = strings.ToValidUTF8(path, "\uFFFD")
		file.OldPath = strings.ToValidUTF8(file.GetOldPath(), "\uFFFD")
	}
	return files, truncated, nil
}

// parseBranchDiff reads `git diff --raw --numstat -z`. Git prints every raw record first, and
// then the line counts of the same files.
func parseBranchDiff(output []byte) []*leapmuxv1.GitBranchChange {
	var files []*leapmuxv1.GitBranchChange
	byPath := map[string]*leapmuxv1.GitBranchChange{}
	fields := gitutil.SplitNUL(output)
	// next returns the field after the present one, or "" at the end of a cut output.
	next := func(i *int) string {
		*i++
		if *i >= len(fields) {
			return ""
		}
		return fields[*i]
	}
	for i := 0; i < len(fields); i++ {
		if raw, ok := strings.CutPrefix(fields[i], ":"); ok {
			// ":<old mode> <new mode> <old ID> <new ID> <status>", then the path, or the old
			// and the new path of a rename.
			parts := strings.Fields(raw)
			if len(parts) != 5 {
				continue
			}
			file := &leapmuxv1.GitBranchChange{Status: parseGitStatusCode(parts[4][0])}
			file.Path = next(&i)
			if parts[4][0] == 'R' || parts[4][0] == 'C' {
				file.OldPath, file.Path = file.GetPath(), next(&i)
			}
			if file.GetPath() == "" {
				continue
			}
			byPath[file.GetPath()] = file
			files = append(files, file)
			continue
		}
		counts := strings.SplitN(fields[i], "\t", 3)
		if len(counts) != 3 {
			continue
		}
		path := counts[2]
		if path == "" {
			// The counts of a rename precede both paths.
			_ = next(&i)
			path = next(&i)
		}
		file := byPath[path]
		if file == nil {
			continue
		}
		if counts[0] == "-" {
			file.Binary = true
			continue
		}
		file.LinesAdded, file.LinesDeleted = parseNonNegativeInt32(counts[0]), parseNonNegativeInt32(counts[1])
	}
	return files
}

// countWorkingLines counts the lines of a file as Git does when the whole file is new. It
// counts none in a binary file, in a file that it cannot read, and in a very large one.
func countWorkingLines(name string) (lines int32, binary bool) {
	if info, err := os.Lstat(name); err == nil && info.Mode()&os.ModeSymlink != 0 {
		// Git stores the target path, which has one line.
		return 1, false
	}
	content, err := regularfile.Read(name, maxCountedFileBytes)
	if err != nil {
		return 0, false
	}
	if bytes.IndexByte(content[:min(len(content), binaryProbeBytes)], 0) >= 0 {
		return 0, true
	}
	count := bytes.Count(content, []byte{'\n'})
	if len(content) > 0 && content[len(content)-1] != '\n' {
		count++
	}
	return clampNonNegativeInt32(int64(count)), false
}
