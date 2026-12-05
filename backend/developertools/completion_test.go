package developertools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompletionUsesOnlyTheSuppliedVersionMatchedCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the generator fixture is a POSIX executable")
	}
	dir := t.TempDir()
	cli := filepath.Join(dir, "leapmux")
	log := filepath.Join(dir, "calls")
	message := `{"data":{"build_identity":` + strconv.Quote(version.Format()) + `,"script":"zsh"}}`
	testutil.WriteExecutable(t, cli, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+quoteSh(log)+"\nprintf '%s\\n' "+quoteSh(message)+"\n")
	got, err := completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, err)
	assert.Equal(t, "zsh", string(got))
	calls, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Equal(t, "completion zsh --json\n", string(calls))
	_, err = completionScript(t.Context(), "leapmux", leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.ErrorContains(t, err, "trusted completion generator")
	testutil.WriteCompletionGenerator(t, cli, "another-build", "completion script")
	_, err = completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.ErrorContains(t, err, "different build identities")
}

func TestFishLoadsEachCommandFromItsOwnFile(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish is unavailable")
	}
	dir := t.TempDir()
	for _, file := range completionFileNames(leapmuxv1.SetupShell_SETUP_SHELL_FISH) {
		b := completionFileContent(file, []byte("complete -c leapmux -f -a completion\n"))
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), b, 0o600))
	}
	for _, name := range []string{"lmx", "leapmux"} {
		cmd := exec.CommandContext(t.Context(), fish, "--no-config", "-c", `set fish_complete_path $argv[1]; complete -C "$argv[2] completi"`, dir, name)
		cmd.Env = []string{"HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_DATA_HOME=" + dir, "PATH=" + os.Getenv("PATH")}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		assert.Contains(t, string(output), "completion", name)
	}
}

func TestBashLoginProfilePrecedence(t *testing.T) {
	home := t.TempDir()
	assert.Empty(t, bashLoginProfile(home))
	for _, file := range []string{".profile", ".bash_login", ".bash_profile"} {
		path := filepath.Join(home, file)
		require.NoError(t, os.WriteFile(path, []byte("# interactive configuration\n"), 0o600))
		assert.Equal(t, path, bashLoginProfile(home))
	}
}

func TestCompletionGenerationUsesTheBuildIdentityFromTheSameInvocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX generator fixtures")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	generator := filepath.Join(dir, "leapmux")
	other := filepath.Join(dir, "another-build")
	testutil.WriteExecutable(t, other, "#!/bin/sh\nprintf 'replacement script'\n")
	message := `{"data":{"build_identity":` + strconv.Quote(version.Format()) + `,"script":"reviewed script"}}`
	testutil.WriteExecutable(t, generator, "#!/bin/sh\nif [ \"$1\" = --version ]; then\n/bin/mv "+quoteSh(other)+" "+quoteSh(generator)+"\nprintf '%s\\n' "+quoteSh(version.Format())+"\nelse\nprintf '%s\\n' "+quoteSh(message)+"\nfi\n")

	script, err := completionScript(t.Context(), generator, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, err)
	assert.Equal(t, "reviewed script", string(script))
	assert.FileExists(t, other)
}
