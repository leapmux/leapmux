package testutil

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteCompletionGenerator(t *testing.T) {
	t.Parallel()
	name := "leapmux-gen"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)

	run := func() (string, string) {
		t.Helper()
		cmd := exec.CommandContext(WallClockContext(t), path, "completion", "zsh", "--json")
		cmd.Env = []string{}
		for _, key := range []string{"SystemRoot", "TZ"} {
			if value, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		var resp struct {
			Data struct {
				BuildIdentity string `json:"build_identity"`
				Script        string `json:"script"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(out, &resp))
		return resp.Data.BuildIdentity, resp.Data.Script
	}

	firstScript := "#compdef leapmux\nprint -r -- 'quoted \"path\" \\\\ line'\n"
	WriteCompletionGenerator(t, path, "1.2.3-dev", firstScript)
	id, script := run()
	assert.Equal(t, "1.2.3-dev", id)
	assert.Equal(t, firstScript, script)

	// Overwriting in place updates both identity and script, including empty and multi-KB scripts.
	for _, tc := range []struct {
		id     string
		script string
	}{
		{id: "2.0.0", script: ""},
		{id: "2.1.0", script: strings.Repeat("# line with 'single' and \"double\" quotes\n", 200)},
	} {
		WriteCompletionGenerator(t, path, tc.id, tc.script)
		id, script = run()
		assert.Equal(t, tc.id, id)
		assert.Equal(t, tc.script, script)
	}
}
