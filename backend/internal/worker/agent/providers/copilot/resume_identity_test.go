//go:build unix

package copilot

import (
	"testing"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	for _, id := range []string{"expected", "other"} {
		t.Run(id, func(t *testing.T) {
			// The fake CLI changes PATH.
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection", WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_SESSION_RETURN_ID=" + id}})
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput("expected", "expected", func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
			opts := agent.Options{AgentID: "restart", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Session: agent.ResumeSession("expected"), ResumeOutput: proof}
			provider, cleanup, err := openCopilotCatalogSession(t.Context(), opts, agenttest.Nop(), quartz.NewReal())
			if cleanup != nil {
				defer cleanup()
			}
			if id != "expected" {
				require.ErrorContains(t, err, "different session ID")
				assert.Nil(t, provider)
				assert.False(t, proof.OutputAdmitted())
				return
			}
			require.NoError(t, err)
			require.NotNil(t, provider)
			assert.True(t, proof.OutputAdmitted())
		})
	}
}
