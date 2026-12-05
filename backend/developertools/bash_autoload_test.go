package developertools

import (
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBashCompletionSources(t *testing.T) {
	t.Parallel()
	guard := "# Only interactive shells use this profile.\ncase $- in\n  *i*) ;;\n  *) return;;\nesac\n"
	load := "source " + bashCompletionPackageScript + "\n"
	packageGuard := strings.Join(bashCompletionPackageGuard, "\n") + "\n"
	stock := guard + "shopt -s histappend\nalias ll='ls -l'\n" + packageGuard
	for _, tc := range []struct {
		name, text string
		template   bool
		want       []string
	}{
		{"direct package source after login PATH assignment", `export PATH="$HOME/interactive/bin:$HOME/.local/bin:$PATH"` + "\n" + load, false, []string{bashCompletionPackageScript}},
		{"guarded package source", guard + packageGuard, false, []string{bashCompletionPackageScript, bashCompletionLegacyScript}},
		{"trusted stock template", stock, true, []string{bashCompletionPackageScript, bashCompletionLegacyScript}},
		{"modified stock template", stock, false, nil},
		{"source under unknown condition", "if false; then\n" + load + "fi\n", false, nil},
		{"source after return", "return\n" + load, false, nil},
		{"source after readonly assignment", "export SHELLOPTS=braceexpand\n" + load, false, nil},
		{"source followed by unknown code", load + "unset -f _comp_load\n", false, nil},
		{"source after changing completion directory", "BASH_COMPLETION_USER_DIR=/another\n" + load, false, nil},
		{"source after unresolved PATH expansion", `export PATH="$HOME_OTHER:$PATH"` + "\n" + load, false, nil},
		{"guard with a return for interactive shells", strings.Replace(guard, "*i*) ;;", "*i*) return;;", 1) + packageGuard, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, bashCompletionSources(tc.text, tc.template))
		})
	}
}

func TestBashStartupEditorPreservesExistingAutoloadAndSupportsInteractiveGuard(t *testing.T) {
	t.Parallel()
	profile := shellProfile{
		installation: &pb.SetupShellInstallation{Shell: pb.SetupShell_SETUP_SHELL_BASH, ProfileResolved: true},
		loader:       "source '/example/completions/leapmux'",
	}
	guard := "case $- in\n  *i*) ;;\n  *) return;;\nesac\n"
	raw := []byte(guard + "export KEEP_SETTING=first\n")
	edit, err := editStartupProfile(raw, profile, "", false, false)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(edit.content), string(raw)))
	assert.Contains(t, string(edit.content), profile.loader)

	profile.usesBashAutoload = true
	raw = []byte(guard + strings.Join(bashCompletionPackageGuard, "\n") + "\n")
	edit, err = editStartupProfile(raw, profile, "", false, false)
	require.NoError(t, err)
	assert.Equal(t, raw, edit.content)
	assert.Empty(t, edit.blockDigest)
}
