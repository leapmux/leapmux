package devtools

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	payload, err := json.Marshal(map[string]map[string]any{
		"data": {"build_identity": version.CurrentIdentity(), "script": "zsh"},
	})
	require.NoError(t, err)
	testutil.WriteExecutable(t, cli, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shellquote.POSIX.Quote(log)+"\nprintf '%s\\n' "+shellquote.POSIX.Quote(string(payload))+"\n")
	got, err := completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, err)
	assert.Equal(t, "zsh", string(got))
	calls, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Equal(t, "completion zsh --json\n", string(calls))
	_, err = completionScript(t.Context(), "leapmux", leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.ErrorContains(t, err, "trusted completion generator")
	testutil.WriteCompletionGenerator(t, cli, version.Identity{Version: "another-build"}, "completion script")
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
	h, a := setupShellTestHost(t, []string{"zsh"})
	h.cfg.CommandSource = ""
	testutil.WriteCompletionGenerator(t, h.cfg.Generator, version.Identity{Version: "another-build"}, "completion script")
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

func TestCompletionMatchesSameSourceBuiltAtDifferentTimes(t *testing.T) {
	savedValue, savedHash, savedCommitTime, savedBuildTime, savedBranch, savedDirty :=
		version.Value, version.CommitHash, version.CommitTime, version.BuildTime, version.Branch, version.IsDirty
	defer func() {
		version.Value, version.CommitHash, version.CommitTime, version.BuildTime, version.Branch, version.IsDirty =
			savedValue, savedHash, savedCommitTime, savedBuildTime, savedBranch, savedDirty
	}()

	version.Value = "0.0.1-dev"
	version.CommitHash = "73fa65655"
	version.CommitTime = "2026-12-23T16:20:45Z"
	version.Branch = "main"
	version.IsDirty = false
	version.BuildTime = "2026-12-23T16:32:19Z"

	cli := filepath.Join(t.TempDir(), commandFilename("leapmux"))
	testutil.WriteCompletionGenerator(t, cli, version.CurrentIdentity(), "#compdef leapmux\n")

	// Simulate the Desktop sidecar compiled 11 seconds later from the same commit.
	version.BuildTime = "2026-12-23T16:32:30Z"
	got, err := completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, err)
	assert.Equal(t, "#compdef leapmux\n", string(got))

	// Equivalent CommitTime offset and shorter CommitHash prefix still match.
	testutil.WriteCompletionGenerator(t, cli, version.Identity{
		Version:    "0.0.1-dev",
		CommitHash: "73fa656",
		CommitTime: "2026-12-24T01:20:45+09:00",
		Branch:     "",
		IsDirty:    false,
	}, "#compdef leapmux\n")
	got, err = completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
	require.NoError(t, err)
	assert.Equal(t, "#compdef leapmux\n", string(got))

	// Mismatches on any source identity field (or an empty identity) are rejected.
	for _, tc := range []struct {
		name string
		id   version.Identity
	}{
		{name: "empty identity", id: version.Identity{}},
		{name: "different version", id: version.Identity{Version: "0.0.2-dev", CommitHash: "73fa65655", CommitTime: "2026-12-23T16:20:45Z"}},
		{name: "different commit hash", id: version.Identity{Version: "0.0.1-dev", CommitHash: "abcdef123", CommitTime: "2026-12-23T16:20:45Z"}},
		{name: "different commit time", id: version.Identity{Version: "0.0.1-dev", CommitHash: "73fa65655", CommitTime: "2026-12-23T16:20:46Z"}},
		{name: "different branch", id: version.Identity{Version: "0.0.1-dev", CommitHash: "73fa65655", CommitTime: "2026-12-23T16:20:45Z", Branch: "feature/x"}},
		{name: "different dirty state", id: version.Identity{Version: "0.0.1-dev", CommitHash: "73fa65655", CommitTime: "2026-12-23T16:20:45Z", IsDirty: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testutil.WriteCompletionGenerator(t, cli, tc.id, "#compdef leapmux\n")
			_, err := completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
			require.ErrorIs(t, err, errGeneratorVersion)
		})
	}

	t.Run("non-object build_identity returns invalid response error", func(t *testing.T) {
		testutil.WriteCompletionGenerator(t, cli, "0.0.1-dev", "#compdef leapmux\n")
		_, err := completionScript(t.Context(), cli, leapmuxv1.SetupShell_SETUP_SHELL_ZSH)
		require.ErrorContains(t, err, "invalid completion response")
	})
}

func TestRefreshOnStartupSkipsGeneratorWhenOnlyBuildTimeDiffers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix zsh fixture")
	}
	savedValue, savedHash, savedCommitTime, savedBuildTime, savedBranch, savedDirty :=
		version.Value, version.CommitHash, version.CommitTime, version.BuildTime, version.Branch, version.IsDirty
	defer func() {
		version.Value, version.CommitHash, version.CommitTime, version.BuildTime, version.Branch, version.IsDirty =
			savedValue, savedHash, savedCommitTime, savedBuildTime, savedBranch, savedDirty
	}()

	version.Value = "0.0.1-dev"
	version.CommitHash = "73fa65655"
	version.CommitTime = "2026-12-23T16:20:45Z"
	version.Branch = "main"
	version.IsDirty = false
	version.BuildTime = "2026-12-23T16:32:19Z"

	h, a := setupShellTestHost(t, []string{"/bin/zsh"})
	on := true
	res, err := h.Set(t.Context(), &leapmuxv1.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, res.ApplyError)
	require.Empty(t, res.Warnings)

	// Replace the generator with one that fails if invoked, then simulate a
	// second binary from the same source compiled at a different BuildTime.
	testutil.WriteExecutable(t, h.cfg.Generator, "#!/bin/sh\nexit 1\n")
	version.BuildTime = "2026-12-23T16:32:30Z"
	require.NoError(t, h.RefreshOnStartup(t.Context()))

	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, version.CurrentIdentity().String(), state.LastVersion)
}
