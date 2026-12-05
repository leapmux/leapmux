package developertools

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZshProfileKeepsOriginalBytesAcrossInstallAndUninstall(t *testing.T) {
	t.Parallel()
	p := shellProfile{installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_ZSH, ProfileResolved: true}, loader: `fpath=('/home/Example User/completions' $fpath)`}
	for _, initial := range []string{"", "export LANG=C", "autoload -Uz compinit\ncompinit -i\n", "# private comment\r\nsource \"$ZSH/oh-my-zsh.sh\"\r\n"} {
		for _, enc := range []profileEncoding{{}, {bom: []byte{0xef, 0xbb, 0xbf}}, {bom: []byte{0xff, 0xfe}, order: binary.LittleEndian}} {
			raw := enc.encode(initial)
			result, err := editStartupProfile(raw, p, "", false, false)
			require.NoError(t, err)
			text, _, err := decodeProfile(result.content)
			require.NoError(t, err)
			assert.Contains(t, text, p.loader)
			assert.NotContains(t, result.added, "private comment")
			again, err := editStartupProfile(result.content, p, result.blockDigest, false, false)
			require.NoError(t, err)
			assert.Equal(t, result.content, again.content)
			reverted, err := editStartupProfile(result.content, p, result.blockDigest, true, false)
			require.NoError(t, err)
			assert.Equal(t, raw, reverted.content)
		}
	}
}

func TestProfileKeepsLocalEditsAndUnownedLoaders(t *testing.T) {
	t.Parallel()
	p := shellProfile{installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_ZSH, ProfileResolved: true}, loader: "fpath=('dir' $fpath)"}
	for _, input := range []string{"if enabled; then\ncompinit\nfi\n", "export TEXT='open\ncompinit\n'\n", profileBegin + "\n", profileEnd + "\n", profileBegin + "\n" + profileEnd + "\n", "x\r\ny\n"} {
		_, err := editStartupProfile([]byte(input), p, "", false, false)
		assert.Error(t, err)
	}
	external := []byte(p.loader + "\ncompinit\n")
	result, err := editStartupProfile(external, p, "", false, false)
	require.NoError(t, err)
	assert.Equal(t, external, result.content)
	assert.Empty(t, result.blockDigest)
	original, err := editStartupProfile([]byte("compinit\n"), p, "", false, false)
	require.NoError(t, err)
	changed := bytes.Replace(original.content, []byte(p.loader), []byte("my edit"), 1)
	_, err = editStartupProfile(changed, p, original.blockDigest, false, false)
	require.Error(t, err)
	_, err = editStartupProfile(changed, p, original.blockDigest, true, true)
	require.Error(t, err)
	repaired, err := editStartupProfile(changed, p, original.blockDigest, false, true)
	require.NoError(t, err)
	assert.Equal(t, original.content, repaired.content)
}

func TestUserZshLoaderMustRunBeforeCompinit(t *testing.T) {
	t.Parallel()
	p := shellProfile{installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_ZSH, ProfileResolved: true}, loader: "fpath=('dir' $fpath)"}
	for _, text := range []string{"compinit\n" + p.loader + "\n", "if false; then\n" + p.loader + "\nfi\ncompinit\n", p.loader + "\n"} {
		_, err := editStartupProfile([]byte(text), p, "", false, false)
		assert.Error(t, err)
	}
}

func TestSharedProfileRespectsUnanimousOptOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	for _, tc := range []struct {
		first, second bool
		want          leapmuxv1.SetupOutcome
	}{
		{false, false, leapmuxv1.SetupOutcome_SETUP_OUTCOME_UNCHANGED},
		{true, false, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW},
		{false, true, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW},
		{true, true, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NOT_STARTED},
	} {
		h, a := fileTestHost(t)
		first := filepath.Join(a.Home, "one", "zsh")
		second := filepath.Join(a.Home, "two", "zsh")
		h.config.Shells = func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{first, second}, Default: first}
		}
		firstID := resolveShellProfile(a, h.config.Getenv, first, first).installation.ProfileId
		secondID := resolveShellProfile(a, h.config.Getenv, second, first).installation.ProfileId
		intent := completionIntent(a)
		intent.Changes = []*leapmuxv1.SetupChoice{
			{Key: completionKey(leapmuxv1.SetupShell_SETUP_SHELL_ZSH), Selected: true},
			{Key: profileKey(firstID), Selected: tc.first},
			{Key: profileKey(secondID), Selected: tc.second},
		}
		profile := filepath.Join(a.Home, ".zshrc")
		original := []byte("export LANG=C\ncompinit\n")
		require.NoError(t, os.WriteFile(profile, original, 0o600))
		req, review := reviewedRequest(t, h, intent)
		count := 0
		for _, c := range review.Changes {
			if c.Action == leapmuxv1.SetupAction_SETUP_ACTION_EDIT_PROFILE && slices.Contains(c.Paths, profile) {
				count++
				assert.Equal(t, tc.want, c.Outcome, "%t,%t", tc.first, tc.second)
				assert.Equal(t, tc.first && tc.second, c.Diff != "")
			}
		}
		require.Equal(t, 1, count)
		result, err := h.Apply(t.Context(), req)
		require.NoError(t, err)
		count = 0
		for _, item := range result.Receipt.Items {
			if !slices.Contains(item.Paths, profile) {
				continue
			}
			count++
			if tc.first && tc.second {
				assert.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome)
				backup, err := os.ReadFile(item.BackupPath)
				require.NoError(t, err)
				assert.Equal(t, original, backup)
			} else {
				assert.Equal(t, tc.want, item.Outcome)
			}
		}
		require.Equal(t, 1, count)
		actual, err := os.ReadFile(profile)
		require.NoError(t, err)
		if tc.first && tc.second {
			assert.Equal(t, 1, strings.Count(string(actual), profileBegin))
		} else {
			assert.Equal(t, original, actual)
		}
	}
}

func TestZshRecognizesAnExistingHomeLoaderAndFrameworkStartup(t *testing.T) {
	h, a := newTestHost(t)
	p := resolveShellProfile(a, h.config.Getenv, "/bin/zsh", "/bin/zsh")
	initializer := "plugins=(git docker)\nsource \"$ZSH/oh-my-zsh.sh\"\n"
	cfg := []byte("fpath=(\"$HOME/.zsh/completions\" $fpath)\n" + initializer)
	edit, err := editStartupProfile(cfg, p, "", false, false)
	require.NoError(t, err)
	assert.Equal(t, cfg, edit.content)
	edit, err = editStartupProfile([]byte(initializer), p, "", false, false)
	require.NoError(t, err)
	assert.Equal(t, 2, edit.line)
	assert.Less(t, strings.Index(string(edit.content), "fpath="), strings.Index(string(edit.content), "source "))
}

func TestBashProfileDoesNotTreatUnreachableLoadersAsConfigured(t *testing.T) {
	p := shellProfile{
		installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_BASH, ProfileResolved: true},
		loader:       "source '/example/completions/leapmux'",
	}
	for _, tc := range []struct{ name, text string }{
		{"conditional existing loader", "if false; then\n  " + p.loader + "\nfi\n"},
		{"unconditional return", "return\n"},
		{"unreachable managed loader", "return\n" + profileBegin + "\n" + p.loader + "\n" + profileEnd + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := ""
			if strings.Contains(tc.text, profileBegin) {
				prior = blockDigest(strings.TrimPrefix(tc.text, "return\n"))
			}
			_, err := editStartupProfile([]byte(tc.text), p, prior, false, false)
			require.Error(t, err)
		})
	}
}

func TestApplyInstallsBashCompletionScriptWhenStartupNeedsReview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	path := filepath.Join(a.Home, ".bashrc")
	original := []byte("return\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	req, review := reviewedRequest(t, h, completionIntent(a))
	found := false
	for _, change := range review.Changes {
		if change.GetAction() == leapmuxv1.SetupAction_SETUP_ACTION_EDIT_PROFILE && slices.Contains(change.GetPaths(), path) {
			found = true
			assert.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.Outcome)
			assert.False(t, change.Actionable)
		}
	}
	require.True(t, found)
	_, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	bytes, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, original, bytes)
	profile := resolveShellProfile(a, h.config.Getenv, "/bin/bash", "/bin/bash")
	for _, name := range completionFileNames(leapmuxv1.SetupShell_SETUP_SHELL_BASH) {
		assert.FileExists(t, filepath.Join(profile.scriptDir, name))
	}
}

func TestBashProfileKeepsPlainAssignmentsAndRejectsReadonlyStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Bash with native POSIX paths")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("requires Bash")
	}
	dir := t.TempDir()
	startup := filepath.Join(dir, ".bashrc")
	script := filepath.Join(dir, "completion")
	require.NoError(t, os.WriteFile(script, []byte("printf 'loader:%s\\n' \"$KEEP_SETTING\"\n"), 0o600))
	p := shellProfile{
		installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_BASH, ProfileResolved: true},
		loader:       "source " + quoteSh(script),
	}
	sourceFixture := func(content []byte) ([]byte, error) {
		t.Helper()
		require.NoError(t, os.WriteFile(startup, content, 0o600))
		cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", "-c", `source "$1"`, "setup-test", startup)
		cmd.Env = []string{"HOME=" + dir, "SHELLOPTS=errexit"}
		return cmd.CombinedOutput()
	}

	t.Run("plain assignments", func(t *testing.T) {
		original := []byte("# User profile\nexport KEEP_SETTING=first\nKEEP_EMPTY=\n")
		edit, err := editStartupProfile(original, p, "", false, false)
		require.NoError(t, err)
		assert.True(t, bytes.HasPrefix(edit.content, original))
		output, err := sourceFixture(edit.content)
		require.NoError(t, err, "%s", output)
		assert.Equal(t, "loader:first\n", string(output))

		trailing := []byte("export KEEP_SETTING_AFTER=second\n")
		withLocalChange := append(bytes.Clone(edit.content), trailing...)
		again, err := editStartupProfile(withLocalChange, p, edit.blockDigest, false, false)
		require.NoError(t, err)
		assert.Equal(t, withLocalChange, again.content)
		reverted, err := editStartupProfile(withLocalChange, p, again.blockDigest, true, false)
		require.NoError(t, err)
		assert.Equal(t, append(bytes.Clone(original), trailing...), reverted.content)
	})

	t.Run("readonly assignment under errexit", func(t *testing.T) {
		readonlyAssignment := "export SHELLOPTS=braceexpand\n"
		output, err := sourceFixture([]byte(readonlyAssignment + p.loader + "\n"))
		require.Error(t, err)
		assert.Contains(t, string(output), "SHELLOPTS")
		assert.Contains(t, string(output), "readonly")
		assert.NotContains(t, string(output), "loader:")

		for _, text := range []string{readonlyAssignment, readonlyAssignment + p.loader + "\n"} {
			_, err := editStartupProfile([]byte(text), p, "", false, false)
			require.Error(t, err)
		}
	})
}

func TestZshUninstallKeepsTheBoundaryBetweenUserLines(t *testing.T) {
	profile := shellProfile{
		installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_ZSH, ProfileResolved: true},
		loader:       "fpath=('dir' $fpath)",
	}
	before, err := editStartupProfile([]byte("export LANG=C"), profile, "", false, false)
	require.NoError(t, err)
	withLocalEdit := append(before.content, []byte("export EDITOR=vi\n")...)
	removed, err := editStartupProfile(withLocalEdit, profile, before.blockDigest, true, false)
	require.NoError(t, err)
	assert.Equal(t, "export LANG=C\nexport EDITOR=vi\n", string(removed.content))
}

func TestManagedZshLoaderRequiresItsOriginalPlacement(t *testing.T) {
	profile := shellProfile{
		installation: &leapmuxv1.SetupShellInstallation{Shell: leapmuxv1.SetupShell_SETUP_SHELL_ZSH, ProfileResolved: true},
		loader:       "fpath=('dir' $fpath)",
	}
	installed, err := editStartupProfile([]byte("autoload -Uz compinit\ncompinit\n"), profile, "", false, false)
	require.NoError(t, err)
	earlier := "autoload -Uz compinit\ncompinit\n" + installed.added
	_, err = editStartupProfile([]byte(earlier), profile, installed.blockDigest, false, false)
	assert.Error(t, err)

	for _, input := range []string{"compinit () { :; }\n", profile.loader + "\ncompinit () { :; }\n"} {
		_, err := editStartupProfile([]byte(input), profile, "", false, false)
		assert.Error(t, err)
	}
}
