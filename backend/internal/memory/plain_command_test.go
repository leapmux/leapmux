package memory

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

type plainCommandCases struct {
	Cases []struct {
		Name    string `json:"name"`
		Command string `json:"command"`
		Plain   bool   `json:"plain"`
	} `json:"cases"`
}

func TestPlainCommand_Conformance(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "memory_plain_command_conformance.json"))
	require.NoError(t, err)
	var fixture plainCommandCases
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.NotEmpty(t, fixture.Cases)
	for _, c := range fixture.Cases {
		assert.Equal(t, c.Plain, PlainCommand(c.Command), "%s: %q", c.Name, c.Command)
	}
}

// The JSON file cannot show these well.
func TestPlainCommand_Lengths(t *testing.T) {
	t.Parallel()
	const start = `leapmux memory create "`
	longest := start + strings.Repeat("x", maxPlainCommandBytes-len(start)-1) + `"`
	assert.True(t, PlainCommand(longest))
	assert.False(t, PlainCommand(longest+" "))
	assert.False(t, PlainCommand("leapmux memory create 'a\xffb'"), "no text in UTF-8")
}

func TestPlainCommand_FlagAllowlist(t *testing.T) {
	t.Parallel()
	assert.False(t, PlainCommand("leapmux memory list --unknown"))
	assert.False(t, PlainCommand("leapmux memory create text --title T --output out.txt"))
	assert.False(t, PlainCommand("leapmux memory list -f"))
	assert.False(t, PlainCommand("leapmux memory list --title T"), "flag of another verb")
	assert.False(t, PlainCommand("leapmux memory instructions get user --all"), "flag of another verb")
	assert.False(t, PlainCommand("leapmux memory create --title -"), "stdin dash as value")
	assert.True(t, PlainCommand("leapmux memory edit 8f2k --replace '--old' --with '--new'"))
	assert.True(t, PlainCommand("leapmux memory create -- '--starts-with-dash' --title T"))
	assert.True(t, PlainCommand("leapmux memory ls --deleted --json -q"))
	assert.False(t, PlainCommand("leapmux memory create text --title T --ask 'why'"))
	assert.False(t, PlainCommand("leapmux memory revert 8f2k"))
	assert.False(t, PlainCommand("leapmux memory dismiss 8f2k"))
	assert.False(t, PlainCommand("leapmux memory notices"))
	assert.False(t, PlainCommand("leapmux role restore oncall"))
}

// A real shell must read an accepted command as plainWords does. Otherwise LeapMux would allow
// another command than the one that it looked at.
func FuzzPlainCommand(f *testing.F) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		f.Skip("no sh on this machine")
	}
	for _, seed := range []string{
		"leapmux memory list",
		`lmx memory create "A fact with 'quotes' and a | pipe" --title 'Two  spaces'`,
		"leapmux memory create 'two\nlines\t' --title=x",
		`leapmux memory edit 8f2k@3 --replace "a" --with ""`,
		"leapmux memory get a;ls", "leapmux memory get $(ls)", `leapmux memory get "a""b"`, "leapmux memory get a#b", "leapmux memory get ~",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, command string) {
		if !PlainCommand(command) {
			return
		}
		words, ok := plainWords(command)
		require.True(t, ok)
		out, err := exec.CommandContext(t.Context(), shell, "-c", `printf '%s\0' `+command).Output()
		require.NoError(t, err)
		assert.Equal(t, words, strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"))
	})
}
