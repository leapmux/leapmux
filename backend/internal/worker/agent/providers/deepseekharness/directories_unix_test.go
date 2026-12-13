//go:build unix

package deepseekharness

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
)

func TestNativePrimaryDirectoryLaunch(t *testing.T) {
	agenttest.CheckPrimaryDirectoryLaunch(t, Registration(), agent.Options{
		AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{agentDirSpec()}),
	})
}
