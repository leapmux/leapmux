//go:build unix

package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The Worker reads the settings of a repository before it starts Claude Code there. Git stores
// a symbolic link with any target, so a clone can point the file at a device that never ends.
// The Worker skips such a file, and it still reads the other settings.
func TestTheSettingsOfARepositoryCannotHoldTheWorker(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"settings.json", "settings.local.json"} {
		for _, kind := range []string{"a FIFO", "a link to a FIFO", "a link to a device"} {
			t.Run(name+" is "+kind, func(t *testing.T) {
				t.Parallel()
				homeDir, workingDir := t.TempDir(), t.TempDir()
				agenttest.WriteFixtureFile(t, filepath.Join(homeDir, ".claude", "settings.json"), `{"env":{"CLAUDE_CODE_USE_BEDROCK":"1"}}`)
				settings := filepath.Join(workingDir, ".claude", name)
				require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o700))
				fifo := filepath.Join(t.TempDir(), "fifo")
				switch kind {
				case "a FIFO":
					fifo = settings
				case "a link to a FIFO":
					require.NoError(t, os.Symlink(fifo, settings))
				case "a link to a device":
					require.NoError(t, os.Symlink("/dev/null", settings))
				}
				var thirdParty bool
				testutil.RequireNoFIFOWait(t, fifo, func() { thirdParty = detectThirdPartyProvider(homeDir, workingDir) })
				assert.True(t, thirdParty, "the settings of the user still count")
			})
		}
	}
}

// HandleOutput dispatches every frame of the agent, so a plan file that is a FIFO must not
// hold it. The plan has no text then.
func TestAnEditOfAPlanFIFODoesNotHoldTheOutput(t *testing.T) {
	t.Parallel()
	sink := &outputTestSink{}
	a := newTestAgent(agent.NewProviderServices(sink))
	a.homeDir = t.TempDir()
	plans := filepath.Join(a.homeDir, ".claude", "plans")
	require.NoError(t, os.MkdirAll(plans, 0o700))
	input, err := json.Marshal(map[string]string{"file_path": filepath.Join(plans, "plan.md"), "old_string": "a", "new_string": "b"})
	require.NoError(t, err)
	frame := fmt.Appendf(nil, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-plan","name":"Edit","input":%s}]}}`, input)
	testutil.RequireNoFIFOWait(t, filepath.Join(plans, "plan.md"), func() { a.HandleOutput(frame) })
	calls := sink.PlanCalls()
	require.Len(t, calls, 1)
	assert.Empty(t, calls[0].Title)
}
