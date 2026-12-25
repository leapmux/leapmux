package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

const (
	statusModified  = leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED
	statusAdded     = leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_ADDED
	statusDeleted   = leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_DELETED
	statusRenamed   = leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_RENAMED
	statusUntracked = leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED
)

func writeRepoFile(t *testing.T, repo, name, content string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func commitAll(t *testing.T, repo, message string) {
	t.Helper()
	run(t, repo, "git", "add", "-A")
	run(t, repo, "git", "commit", "-m", message)
}

func listBranchChangesRPC(t *testing.T, d testRPCDispatcher, request *leapmuxv1.ListGitBranchChangesRequest) *leapmuxv1.ListGitBranchChangesResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, request, w)
	return decodeResponse(t, w, &leapmuxv1.ListGitBranchChangesResponse{})
}

// workingOID is the ID that Git gives to the present content of a file.
func workingOID(t *testing.T, repo, name string) string {
	t.Helper()
	return strings.TrimSpace(run(t, repo, "git", "hash-object", "--", name))
}

func TestListGitBranchChanges_ListsEachKindOfChange(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	long := strings.Repeat("a line that stays\n", 20)
	writeRepoFile(t, repo, "committed.txt", "one\n")
	writeRepoFile(t, repo, "deleted.txt", "gone\nsoon\n")
	writeRepoFile(t, repo, "old name.txt", long)
	writeRepoFile(t, repo, "image.png", "\x00\x01")
	writeRepoFile(t, repo, "untouched.txt", "same\n")
	writeRepoFile(t, repo, "uncached.txt", "tracked\n")
	writeRepoFile(t, repo, ".gitignore", "ignored/\n")
	commitAll(t, repo, "base")
	base := headCommitOf(t, repo)

	run(t, repo, "git", "switch", "-c", "feat")
	writeRepoFile(t, repo, "committed.txt", "one\ntwo\n")
	run(t, repo, "git", "mv", "old name.txt", "new name.txt")
	writeRepoFile(t, repo, "image.png", "\x00\x02")
	writeRepoFile(t, repo, "added.go", "package a\n")
	commitAll(t, repo, "feature")
	// A commit of the base after the fork is no change of the branch.
	run(t, repo, "git", "switch", "main")
	writeRepoFile(t, repo, "only-on-main.txt", "x\n")
	commitAll(t, repo, "main moves on")
	run(t, repo, "git", "switch", "feat")

	writeRepoFile(t, repo, "added.go", "package a\n\nvar x int\n")
	require.NoError(t, os.Remove(filepath.Join(repo, "deleted.txt")))
	run(t, repo, "git", "rm", "--cached", "uncached.txt")
	writeRepoFile(t, repo, "uncached.txt", "tracked\nagain\n")
	writeRepoFile(t, repo, "dir/untracked.txt", "a\nb\nno newline")
	writeRepoFile(t, repo, "ignored/file", "x\n")

	_, d, _ := setupTestService(t)
	// A tab below the root of the checkout gets the same list.
	got := listBranchChangesRPC(t, d, &leapmuxv1.ListGitBranchChangesRequest{Path: filepath.Join(repo, "dir")})
	assert.Equal(t, "feat", got.GetBranch())
	assert.Equal(t, "main", got.GetBaseRef(), "without origin/HEAD, the default is main")
	assert.Equal(t, base, got.GetMergeBaseOid())
	assert.False(t, got.GetTruncated())
	want := []*leapmuxv1.GitBranchChange{
		{Path: "added.go", Status: statusAdded, LinesAdded: 3},
		{Path: "committed.txt", Status: statusModified, LinesAdded: 1},
		{Path: "deleted.txt", Status: statusDeleted, LinesDeleted: 2},
		{Path: "dir/untracked.txt", Status: statusUntracked, LinesAdded: 3},
		{Path: "image.png", Status: statusModified, Binary: true},
		{Path: "new name.txt", OldPath: "old name.txt", Status: statusRenamed},
		{Path: "uncached.txt", Status: statusModified, LinesAdded: 2, LinesDeleted: 1},
	}
	for _, file := range want {
		if file.GetStatus() != statusDeleted {
			file.BlobOid = workingOID(t, repo, file.GetPath())
		}
	}
	require.Len(t, got.GetFiles(), len(want))
	for i, file := range want {
		assert.True(t, proto.Equal(file, got.GetFiles()[i]), "want %v\ngot  %v", file, got.GetFiles()[i])
	}
}

// Git gives a nested repository a slash at the end, and a mark stores the path without one.
func TestListGitBranchChanges_KeepsANestedRepositoryViewed(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	require.NoError(t, os.Rename(initRepo(t), filepath.Join(f.repo, "nested")))
	list := func() *leapmuxv1.GitBranchChange {
		response := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, &leapmuxv1.ListGitBranchChangesRequest{Path: f.repo, BaseRef: "main"}), &leapmuxv1.ListGitBranchChangesResponse{})
		for _, change := range response.GetFiles() {
			if strings.HasPrefix(change.GetPath(), "nested") {
				return change
			}
		}
		return nil
	}
	nested := list()
	require.NotNil(t, nested)
	require.NotEmpty(t, nested.GetBlobOid(), "the commit of the nested repository")
	decodeResponse(t, f.mark(nested.GetPath(), nested.GetBlobOid()), &leapmuxv1.MarkFileReviewedResponse{})
	assert.Equal(t, map[string]string{list().GetPath(): list().GetBlobOid()}, f.marks(f.repo))
}

func TestListGitBranchChanges_ListsAConflictingFileAsModified(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	writeRepoFile(t, repo, "a.txt", "base\n")
	commitAll(t, repo, "base")
	run(t, repo, "git", "switch", "-c", "feat")
	writeRepoFile(t, repo, "a.txt", "feat\n")
	commitAll(t, repo, "feat")
	run(t, repo, "git", "switch", "main")
	writeRepoFile(t, repo, "a.txt", "main\n")
	commitAll(t, repo, "main")
	run(t, repo, "git", "switch", "feat")
	// The merge ends with a conflict, so its exit status is not zero.
	run(t, repo, "sh", "-c", "git merge main || true")

	_, d, _ := setupTestService(t)
	got := listBranchChangesRPC(t, d, &leapmuxv1.ListGitBranchChangesRequest{Path: repo})
	require.Len(t, got.GetFiles(), 1)
	assert.Equal(t, "a.txt", got.GetFiles()[0].GetPath())
	// Git gives the conflict itself only against the index, as GetGitFileStatus reports it.
	assert.Equal(t, statusModified, got.GetFiles()[0].GetStatus())
	assert.Equal(t, workingOID(t, repo, "a.txt"), got.GetFiles()[0].GetBlobOid())
}

func TestListGitBranchChanges_ChoosesTheBase(t *testing.T) {
	t.Parallel()
	// The histories: main and other start at the first commit, and feat starts at the second one of main.
	repo := initRepo(t)
	run(t, repo, "git", "branch", "other")
	writeRepoFile(t, repo, "main.txt", "x\n")
	commitAll(t, repo, "second")
	run(t, repo, "git", "switch", "-c", "feat")
	writeRepoFile(t, repo, "feat.txt", "x\n")
	commitAll(t, repo, "third")
	_, d, _ := setupTestService(t)
	paths := func(baseRef string) (string, []string) {
		got := listBranchChangesRPC(t, d, &leapmuxv1.ListGitBranchChangesRequest{Path: repo, BaseRef: baseRef})
		var out []string
		for _, file := range got.GetFiles() {
			out = append(out, file.GetPath())
		}
		return got.GetBaseRef(), out
	}

	base, files := paths("")
	assert.Equal(t, "main", base)
	assert.Equal(t, []string{"feat.txt"}, files)
	base, files = paths(" other\n")
	assert.Equal(t, "other", base)
	assert.Equal(t, []string{"feat.txt", "main.txt"}, files)

	// A branch wins over a tag with its name.
	run(t, repo, "git", "tag", "other", "feat")
	_, files = paths("other")
	assert.Equal(t, []string{"feat.txt", "main.txt"}, files)
	// Any revision works, for the command line.
	_, files = paths("HEAD~1")
	assert.Equal(t, []string{"feat.txt"}, files)

	// origin/HEAD wins over main, and the reply gives the branch that it points at.
	run(t, repo, "git", "update-ref", "refs/remotes/origin/develop", "refs/heads/other")
	run(t, repo, "git", "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	base, files = paths("")
	assert.Equal(t, "origin/develop", base)
	assert.Equal(t, []string{"feat.txt", "main.txt"}, files)
	base, _ = paths("origin/develop")
	assert.Equal(t, "origin/develop", base)
	// Some tools write a commit into origin/HEAD and not the name of a branch.
	run(t, repo, "git", "update-ref", "--no-deref", "refs/remotes/origin/HEAD", "refs/heads/other")
	base, files = paths("")
	assert.Equal(t, "origin/HEAD", base)
	assert.Equal(t, []string{"feat.txt", "main.txt"}, files)
	run(t, repo, "git", "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	// A clone keeps origin/HEAD after its branch is gone.
	run(t, repo, "git", "update-ref", "-d", "refs/remotes/origin/develop")
	base, _ = paths("")
	assert.Equal(t, "main", base)

	run(t, repo, "git", "branch", "-m", "main", "master")
	base, _ = paths("")
	assert.Equal(t, "master", base)
}

func TestGitMergeBase_Refusals(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	writeRepoFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	run(t, repo, "git", "switch", "--orphan", "island")
	writeRepoFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "island")
	unborn := filepath.Join(t.TempDir(), "unborn")
	run(t, repo, "git", "init", "--initial-branch=trunk", unborn)
	run(t, unborn, "git", "fetch", repo, "main:refs/remotes/origin/main")
	bare := initRepo(t)
	run(t, bare, "git", "branch", "-m", "main", "trunk")

	_, d, _ := setupTestService(t)
	for _, tc := range []struct {
		name, dir, base string
		code            int32
		message         string
	}{
		{"no common commit", repo, "main", codeFailedPrecondition, "This branch and main have no common history."},
		{"no common commit, by the full name", repo, "refs/heads/main", codeFailedPrecondition, "This branch and main have no common history."},
		{"an option", repo, "-n", codeInvalidArgument, "base_ref must not start with '-'"},
		{"a deleted branch", repo, "gone", codeNotFound, "The base branch gone does not exist."},
		{"a deleted branch, by its full name", repo, "refs/heads/release/1.4", codeNotFound, "The base branch release/1.4 does not exist."},
		{"a deleted remote branch", repo, "refs/remotes/origin/gone", codeNotFound, "The base branch origin/gone does not exist."},
		{"no default base", bare, "", codeFailedPrecondition, "This repository has no default base branch. Choose a base branch."},
		{"no commit", unborn, "origin/main", codeFailedPrecondition, "This branch has no commits yet."},
	} {
		for procedure, request := range map[string]proto.Message{
			leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure: &leapmuxv1.ListGitBranchChangesRequest{Path: tc.dir, BaseRef: tc.base},
			leapmuxv1connect.WorkerGitServiceReadGitFileProcedure: &leapmuxv1.ReadGitFileRequest{
				Path: filepath.Join(tc.dir, "a.txt"), Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_MERGE_BASE, BaseRef: tc.base,
			},
		} {
			w := newTestWriter()
			dispatch(d, procedure, request, w)
			require.Len(t, w.rejections(), 1, "%s: %s", tc.name, procedure)
			assert.Equal(t, testError{code: tc.code, message: tc.message}, w.rejections()[0], "%s: %s", tc.name, procedure)
		}
	}
}

func TestListBranchChanges_CutsALongList(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	base := headCommitOf(t, repo)
	for _, name := range []string{"c", "a", "b"} {
		writeRepoFile(t, repo, name, "x\n")
	}
	files, truncated, err := listBranchChanges(t.Context(), repo, base, 2)
	require.NoError(t, err)
	assert.True(t, truncated)
	require.Len(t, files, 2)
	assert.Equal(t, "a", files[0].GetPath())
	assert.Equal(t, "b", files[1].GetPath())
	assert.NotEmpty(t, files[1].GetBlobOid())

	_, truncated, err = listBranchChanges(t.Context(), repo, base, 3)
	require.NoError(t, err)
	assert.False(t, truncated)

	// The reply also has to fit in one message.
	response := &leapmuxv1.ListGitBranchChangesResponse{Branch: "feat"}
	fitBranchChanges(response, files, int64(proto.Size(response)+proto.Size(files[0]))+20)
	assert.Len(t, response.GetFiles(), 1)
	assert.True(t, response.GetTruncated())
	response = &leapmuxv1.ListGitBranchChangesResponse{}
	fitBranchChanges(response, files, 1<<20)
	assert.Len(t, response.GetFiles(), 2)
	assert.False(t, response.GetTruncated())
}

func TestCountWorkingLines(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		content string
		lines   int32
		binary  bool
	}{
		"empty":           {"", 0, false},
		"one-line":        {"a\n", 1, false},
		"no-newline":      {"a\nb", 2, false},
		"only-newlines":   {"\n\n", 2, false},
		"binary":          {"a\x00b\n", 0, true},
		"nul-after-probe": {strings.Repeat("a", binaryProbeBytes) + "\x00\n", 1, false},
	} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o600))
		lines, binary := countWorkingLines(path)
		assert.Equal(t, tc.lines, lines, name)
		assert.Equal(t, tc.binary, binary, name)
	}
	for _, name := range []string{"absent", "."} {
		lines, binary := countWorkingLines(filepath.Join(dir, name))
		assert.Zero(t, lines, name)
		assert.False(t, binary, name)
	}
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink("binary", filepath.Join(dir, "link")))
		lines, binary := countWorkingLines(filepath.Join(dir, "link"))
		assert.Equal(t, int32(1), lines)
		assert.False(t, binary)
	}
}

func TestGitFileMergeBase_ReadsTheOldContentAndItsMetadata(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	writeRepoFile(t, repo, "a.txt", "old\n")
	commitAll(t, repo, "base")
	run(t, repo, "git", "switch", "-c", "feat")
	writeRepoFile(t, repo, "a.txt", "new\n")
	writeRepoFile(t, repo, "b.txt", "new file\n")
	commitAll(t, repo, "feat")
	run(t, repo, "git", "switch", "main")
	writeRepoFile(t, repo, "a.txt", "main moved\n")
	commitAll(t, repo, "main")
	run(t, repo, "git", "switch", "feat")

	_, d, _ := setupTestService(t)
	read := func(name string) *leapmuxv1.ReadGitFileResponse {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
			Path: filepath.Join(repo, name), Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_MERGE_BASE,
		}, w)
		return decodeResponse(t, w, &leapmuxv1.ReadGitFileResponse{})
	}
	assert.Equal(t, "old\n", string(read("a.txt").GetContent()))
	assert.False(t, read("b.txt").GetExists())

	metadata := func(name, baseRef string) *leapmuxv1.GetGitFileMetadataResponse {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, &leapmuxv1.GetGitFileMetadataRequest{
			Path: filepath.Join(repo, name), BaseRef: baseRef,
		}, w)
		return decodeResponse(t, w, &leapmuxv1.GetGitFileMetadataResponse{})
	}
	got := metadata("a.txt", "main")
	assert.Equal(t, read("a.txt").GetBlobOid(), got.GetMergeBase().GetBlobOid())
	assert.Equal(t, int64(len("old\n")), got.GetMergeBase().GetTotalSize())
	assert.NotEqual(t, got.GetHead().GetBlobOid(), got.GetMergeBase().GetBlobOid())
	got = metadata("b.txt", "main")
	require.NotNil(t, got.GetMergeBase())
	assert.False(t, got.GetMergeBase().GetExists())
	assert.Nil(t, metadata("a.txt", "").GetMergeBase())
	// A failed lookup of the base omits its field only.
	got = metadata("a.txt", "gone")
	assert.Nil(t, got.GetMergeBase())
	assert.True(t, got.GetHead().GetExists())
	assert.True(t, got.GetStaged().GetExists())
}

// Git can end in the middle of a record, for example when its output has a limit.
func TestParseBranchDiff_StepsOverWhatItCannotRead(t *testing.T) {
	t.Parallel()
	const modified = ":100644 100644 1111111 2222222 M\x00a.go\x00"
	for name, tc := range map[string]struct {
		output string
		want   []*leapmuxv1.GitBranchChange
	}{
		"nothing":                       {"", nil},
		"a raw record without a path":   {":100644 100644 1111111 2222222 M\x00", nil},
		"a raw record of another shape": {":100644 100644 1111111\x00a.go\x00", nil},
		"a rename without its new path": {":100644 100644 1111111 2222222 R090\x00old.go\x00", nil},
		"counts without a raw record":   {"3\t1\tother.go\x00", nil},
		"a file without counts": {modified, []*leapmuxv1.GitBranchChange{
			{Path: "a.go", Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED},
		}},
		"the counts of a rename without its paths": {modified + "3\t1\t\x00", []*leapmuxv1.GitBranchChange{
			{Path: "a.go", Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED},
		}},
		"a complete record after a broken one": {":broken\x00" + modified + "3\t1\ta.go\x00", []*leapmuxv1.GitBranchChange{
			{Path: "a.go", Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED, LinesAdded: 3, LinesDeleted: 1},
		}},
	} {
		got := parseBranchDiff([]byte(tc.output))
		require.Len(t, got, len(tc.want), name)
		for i, want := range tc.want {
			assert.True(t, proto.Equal(want, got[i]), "%s: %v", name, got[i])
		}
	}
}
