package zcode

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	t.Parallel()
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{Fresh: true, Resume: true, Fork: true})
}

func TestZCodeResumeReplacesInheritedGrants(t *testing.T) {
	t.Parallel()
	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.Sink{}))
	for _, dirs := range [][]string{{"/one", "/two dir"}, {}} {
		a.additionalDirs = dirs
		params := a.buildZCodeResumeParams("session")
		require.Equal(t, dirs, params["additionalDirectories"])
	}
}
