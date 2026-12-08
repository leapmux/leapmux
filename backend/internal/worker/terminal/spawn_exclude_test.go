package terminal

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// A terminal that starts in a Git repository takes the LeapMux directory out of
// `git status`: the shell gets LEAPMUX_DIR, and files under its excluded
// categories must not show as untracked work.
func TestStartTerminal_ExcludesTheLeapMuxDirectories(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(excludePath, nil, 0o644))

	m := NewManager()
	require.NoError(t, m.StartTerminal(context.Background(), Options{
		ID:         "exclude-terminal",
		Shell:      testutil.TestShell(),
		WorkingDir: repo,
		Cols:       80,
		Rows:       24,
	}, func(Output) {}, nil))
	testutil.RegisterTerminalCleanup(t, m, "exclude-terminal")

	raw, err := os.ReadFile(excludePath)
	require.NoError(t, err)
	assert.Equal(t, ".leapmux/plans/\n.leapmux/ledgers/\n.leapmux/uploads/\n.leapmux/tmp/\n", string(raw))
}

// A terminal outside any repository starts normally and writes no exclude file.
func TestStartTerminal_OutsideARepositoryWritesNoExcludeFile(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()

	m := NewManager()
	require.NoError(t, m.StartTerminal(context.Background(), Options{
		ID:         "plain-terminal",
		Shell:      testutil.TestShell(),
		WorkingDir: workDir,
		Cols:       80,
		Rows:       24,
	}, func(Output) {}, nil))
	testutil.RegisterTerminalCleanup(t, m, "plain-terminal")

	assert.NoDirExists(t, filepath.Join(workDir, ".git"))
	assert.NoDirExists(t, filepath.Join(workDir, ".leapmux"), "the start creates no LeapMux directory")
}
