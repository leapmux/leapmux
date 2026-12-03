package developertools

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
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
	h, a := newTestHost(t)
	first := filepath.Join(a.Home, "one", "zsh")
	second := filepath.Join(a.Home, "two", "zsh")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{first, second}, Default: first}
	}
	firstID := resolveShellProfile(a, h.config.Getenv, first, first).installation.ProfileId
	secondID := resolveShellProfile(a, h.config.Getenv, second, first).installation.ProfileId
	for _, tc := range []struct {
		first, second bool
		want          leapmuxv1.SetupOutcome
	}{
		{false, false, leapmuxv1.SetupOutcome_SETUP_OUTCOME_UNCHANGED},
		{true, false, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW},
		{false, true, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW},
		{true, true, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NOT_STARTED},
	} {
		req := &leapmuxv1.PreviewSetupRequest{Intent: &leapmuxv1.SetupIntent{DestinationId: a.destinationID(), Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE,
			Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMPLETION}, Changes: []*leapmuxv1.SetupChoice{{Key: completionKey(leapmuxv1.SetupShell_SETUP_SHELL_ZSH), Selected: true}, {Key: profileKey(firstID), Selected: tc.first}, {Key: profileKey(secondID), Selected: tc.second}}}}
		review, err := h.Preview(t.Context(), req)
		require.NoError(t, err)
		count := 0
		for _, c := range review.Changes {
			if c.Action == leapmuxv1.SetupAction_SETUP_ACTION_EDIT_PROFILE && slices.Contains(c.Paths, filepath.Join(a.Home, ".zshrc")) {
				count++
				assert.Equal(t, tc.want, c.Outcome, "%t,%t", tc.first, tc.second)
			}
		}
		require.Equal(t, 1, count)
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
