package cmd

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShowCommandParsesAndFormatsMentionURI(t *testing.T) {
	t.Parallel()

	cmd := NewCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"show", "leapmux:artifact/art_123,worker=wk_1,rev=rev_7", "--json"})

	err := cmd.Execute()
	require.NoError(t, err, "stderr=%s", stderr.String())

	var env struct {
		Data showResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), "stdout=%s", stdout.String())
	got := env.Data
	assert.Equal(t, "artifact", got.Kind)
	assert.Equal(t, "art_123", got.ID)
	assert.Equal(t, "wk_1", got.WorkerID)
	assert.Equal(t, "leapmux:artifact/art_123,worker=wk_1,rev=rev_7", got.URI)
	require.NotEmpty(t, got.SuggestedCommands)
	assert.Contains(t, got.SuggestedCommands[0], "leapmux artifact get art_123 --revision rev_7 --worker wk_1")
}

func TestShowCommandRejectsInvalidURI(t *testing.T) {
	t.Parallel()

	cmd := NewCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"show", "https://example.com"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid mention address")
}

func TestShowCommandTextOutput(t *testing.T) {
	t.Parallel()

	cmd := NewCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"show", "leapmux:file/src/app.ts,dir=/repo"})

	err := cmd.Execute()
	require.NoError(t, err, "stderr=%s", stderr.String())
	text := stdout.String()
	assert.Contains(t, text, "kind:")
	assert.Contains(t, text, "file")
	assert.Contains(t, text, "src/app.ts")
	assert.Contains(t, text, "dir: /repo")
	assert.Contains(t, text, `leapmux file read "src/app.ts"`)
}
