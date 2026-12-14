//go:build unix

package antigravity

import (
	"context"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
)

func TestNativeDirectoryLaunch(t *testing.T) {
	dirs := agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "antigravity"}})
	agenttest.CheckDirectoryLaunchArgs(t, "agy", "--add-dir", []agent.SessionInit{
		agent.FreshSession(),
		agent.ResumeSession("saved-session"),
	}, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		opts.AgentDirs = dirs
		return Start(ctx, opts, sink)
	})
}
