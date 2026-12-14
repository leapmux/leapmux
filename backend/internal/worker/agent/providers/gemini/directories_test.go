//go:build unix

package gemini

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{Fresh: true, Resume: true, NoCommaOrOuterSpace: true})
	agenttest.CheckDirectoryLaunchArgs(t, "gemini", "--include-directories",
		[]agent.SessionInit{agent.FreshSession(), agent.ResumeSession("61c85e0b-c5a4-43c2-9fbb-9fde4f8869b1")},
		Start,
	)
	for _, bad := range []string{"/two,paths", "/spaces "} {
		require.ErrorContains(t, Registration().Directories.Validate(agent.SessionInitFresh, []string{bad}), "additional directory")
		_, err := Start(t.Context(), agent.Options{AdditionalDirs: []string{bad}}, agent.NewProviderServices(&agenttest.Sink{}))
		require.ErrorContains(t, err, "additional directory")
	}
}
