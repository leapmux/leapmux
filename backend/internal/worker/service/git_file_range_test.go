package service

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

func TestReadGitFilePinsHeadAndStagedRanges(t *testing.T) {
	t.Parallel()
	for name, ref := range map[string]leapmuxv1.GitFileRef{
		"head": leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD, "staged": leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, dispatcher, _ := setupTestService(t)
			repo := canonicalRepoDir(t)
			path := commitTrackedFile(t, repo, "abcdef")
			read := func(offset, limit int64, oid string) *testResponseWriter {
				writer := newTestWriter()
				dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
					Path: path, Ref: ref, Offset: offset, Limit: limit, ExpectedBlobOid: oid,
				}, writer)
				return writer
			}
			initial := readGitFileResponse(t, read(0, 2, ""))
			oid := initial.GetBlobOid()
			require.NotEmpty(t, oid)
			assert.Equal(t, "ab", string(initial.GetContent()))
			assert.EqualValues(t, 6, initial.GetTotalSize())

			// A replacement object of the same length must not affect the range.
			replacement := filepath.Join(repo, "replacement.txt")
			require.NoError(t, os.WriteFile(replacement, []byte("ABCDEF"), 0o600))
			otherOID := strings.TrimSpace(run(t, repo, "git", "hash-object", "-w", "replacement.txt"))
			run(t, repo, "git", "replace", oid, otherOID)
			middle := readGitFileResponse(t, read(2, math.MaxInt64, oid))
			assert.Equal(t, "cdef", string(middle.GetContent()))
			assert.Equal(t, oid, middle.GetBlobOid())
			end := readGitFileResponse(t, read(6, 2, oid))
			assert.Empty(t, end.GetContent())
			assert.Equal(t, oid, end.GetBlobOid())

			for _, bad := range []*testResponseWriter{read(-1, 1, oid), read(7, 1, oid), read(math.MaxInt64, 1, oid), read(1, 1, "")} {
				require.Empty(t, bad.responses)
				require.Len(t, bad.errors, 1)
				assert.EqualValues(t, codes.InvalidArgument, bad.errors[0].code)
			}
			for _, offset := range []int64{0, 2} {
				bad := read(offset, 1, otherOID)
				require.Len(t, bad.errors, 1)
				assert.EqualValues(t, codes.Aborted, bad.errors[0].code)
			}
			require.NoError(t, os.WriteFile(path, []byte("abcdefg"), 0o600))
			run(t, repo, "git", "add", "tracked.txt")
			if ref == leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD {
				run(t, repo, "git", "commit", "-m", "change tracked content")
			}
			changed := read(0, 1, oid)
			require.Empty(t, changed.responses)
			require.Len(t, changed.errors, 1)
			assert.EqualValues(t, codes.Aborted, changed.errors[0].code)
		})
	}
}
