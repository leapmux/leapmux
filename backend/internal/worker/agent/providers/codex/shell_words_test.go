package codex

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplitPOSIXWords(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		"":                             nil,
		"  a  b ":                      {"a", "b"},
		`''`:                           {""},
		`'a b' "c d"`:                  {"a b", "c d"},
		`"it's "'$5'`:                  {"it's $5"},
		`"\$ \` + "`" + ` \" \\"`:      {"$ ` \" \\"},
		"'two\nlines'":                 {"two\nlines"},
		`/bin/zsh -lc 'a "b" | c; $d'`: {"/bin/zsh", "-lc", `a "b" | c; $d`},
		"é'":                           nil,
	} {
		got, ok := splitPOSIXWords(text)
		assert.Equal(t, want, got, "%q", text)
		assert.Equal(t, text != "é'", ok, "%q", text)
	}
	for _, text := range []string{
		`'open`, `"open`, `"open\`, `"\n"`, "\"\\\n\"", `"$x"`, "\"`ls`\"", `"!x"`, `$x`, `a;b`, `a|b`, `a\ b`, "a\nb", "a\tb",
		`~`, `*`, `a#`, `(a)`, `{a,b}`, `<a`, `é`,
	} {
		_, ok := splitPOSIXWords(text)
		assert.False(t, ok, "%q", text)
	}
}

func TestCodexCommandOfShell(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		`/bin/sh -lc 'x y'`:              "x y",
		`/opt/homebrew/bin/bash -lc "x"`: "x",
		`x 'y z'`:                        `x 'y z'`,
		``:                               "",
		`/bin/zsh`:                       "",
		`/bin/zsh -lc ''`:                "",
		`/bin/zsh -c x`:                  "",
		`/bin/zsh -lc x y`:               "",
		`/bin/fish -lc x`:                "",
		`/bin/../tmp/zsh -lc x`:          "",
		`/tmp/bin/zsh -lc x`:             "",
		`/usr/bin/env zsh`:               "",
		`/bin/zsh -lc x; /bin/rm y`:      "",
	} {
		got, ok := codexCommandOfShell(text)
		assert.Equal(t, want, got, "%q", text)
		assert.Equal(t, want != "", ok, "%q", text)
	}
}

// A real shell must read an accepted text as splitPOSIXWords does. Otherwise LeapMux would look at
// another command than the one that runs.
func FuzzSplitPOSIXWords(f *testing.F) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		f.Skip("no sh on this machine")
	}
	for _, seed := range []string{`a 'b c' "d\"e"`, `''"" x`, `"a'b"'c"d'`, `a=b c`, `=ls`, `x%y ^`, `"\\"`, `a@b:c,d+e`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		words, ok := splitPOSIXWords(text)
		if !ok || len(words) == 0 || strings.ContainsRune(text, 0) {
			return
		}
		output, err := exec.Command(shell, "-c", `printf '%s\0' `+text).Output()
		require.NoError(t, err, "%q", text)
		assert.Equal(t, strings.Join(words, "\x00")+"\x00", string(output), "%q", text)
	})
}
