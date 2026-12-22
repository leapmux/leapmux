//go:build unix

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// Git runs outside the index lock of LeapMux, for example in a terminal. A
// branch that moves while the Worker counts its commits then holds commits that
// no count covered.
//
// The test changes PATH and therefore must not run in parallel.
func TestDeleteBranchKeepsABranchThatMovesDuringTheCount(t *testing.T) {
	repo := initRepo(t)
	run(t, repo, "git", "branch", "feat")
	run(t, repo, "git", "switch", "-c", "scratch")
	moved := commitWork(t, repo, 1)
	run(t, repo, "git", "switch", "main")
	run(t, repo, "git", "branch", "-D", "scratch")
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	quote := shellquote.ForOS("linux").Arg
	wrapper := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(wrapper, "git"), fmt.Sprintf(`#!/bin/sh
case " $* " in
*" rev-list --count "*) %[1]s -C %[2]s update-ref refs/heads/feat %[3]s ;;
esac
exec %[1]s "$@"
`, quote(realGit), quote(repo), moved))
	_, d, _ := setupTestService(t)
	t.Setenv("PATH", wrapper+string(os.PathListSeparator)+os.Getenv("PATH"))

	w := dispatchDeleteBranch(d, &leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: "feat"})

	require.Len(t, w.errors, 1, "%v", w.responses)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Equal(t, errBranchMoved.Error(), w.errors[0].message)
	assert.Equal(t, moved, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/feat")))
}
