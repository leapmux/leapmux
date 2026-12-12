package devtools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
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
	testutil.WriteExecutable(t, cli, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shellquote.POSIX.Quote(log)+"\nprintf '%s\\n' "+shellquote.POSIX.Quote(message)+"\n")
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
	h, a := setupShellTestHost(t, []string{"/bin/zsh"})
	on := true
	_, err = h.Set(t.Context(), &leapmuxv1.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	init := initScriptPath(a, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	before, err := os.ReadFile(init)
	require.NoError(t, err)
	h.cfg.Generator = cli
	res, err := h.Set(t.Context(), &leapmuxv1.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "version")
	assert.NotContains(t, res.Warnings[0], "identities")
	after, err := os.ReadFile(init)
	require.NoError(t, err)
	assert.Equal(t, before, after)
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

func TestSet_GeneratorOnlyFailureLeavesTerminalOff(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the generator fixture is a POSIX executable")
	}
	h, a := setupShellTestHost(t, []string{"zsh"})
	h.cfg.CommandSource = ""
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, "another-build", "completion script")
	on := true
	result, err := h.Set(t.Context(), &leapmuxv1.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.NotEmpty(t, result.ApplyError)
	warnings := strings.Join(result.Warnings, "\n")
	assert.Contains(t, warnings, "Install the matching version")
	assert.NotContains(t, warnings, "identities")
	assert.Empty(t, result.Changes)
	assert.False(t, result.TerminalConfigured)
	assert.Equal(t, leapmuxv1.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, result.Status.Terminal.State)
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.False(t, state.TerminalEnabled)
	assert.False(t, state.SuggestionClaimed)
}
