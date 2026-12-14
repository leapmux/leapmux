//go:build unix

package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{Fresh: true, Resume: true, Fork: true})
	forkDir := filepath.Join(t.TempDir(), "fork source")
	require.NoError(t, os.Mkdir(forkDir, 0o700))
	agenttest.CheckDirectoryLaunchArgs(t, "claude", "--add-dir",
		[]agent.SessionInit{
			agent.FreshSession(),
			agent.ResumeSession("61c85e0b-c5a4-43c2-9fbb-9fde4f8869b1"),
			agent.ForkSession("61c85e0b-c5a4-43c2-9fbb-9fde4f8869b1", forkDir),
		},
		Start,
	)
}
