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
	for _, id := range []string{"expected", "other", ""} {
		t.Run("native ID "+id, func(t *testing.T) {
			// The fake CLI changes PATH.
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection", WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_SESSION_RETURN_ID=" + id, "LEAPMUX_TEST_COPILOT_RESUME_OUTPUT=true"}})
			sink := &agenttest.Sink{}
			if id == "" {
				t.Setenv("LEAPMUX_TEST_COPILOT_SESSION_NO_ID", "true")
			}
			var proof *agent.ResumeOutput
			proofs := 0
			proof = agent.NewResumeOutput("expected", "expected", func(agent.ResumeProof) error {
				assert.Empty(t, sink.Messages())
				proofs++
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			opts := agent.Options{AgentID: "restart", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Session: agent.ResumeSession("expected"), ResumeOutput: proof}
			provider, cleanup, err := openCopilotCatalogSession(t.Context(), opts, agent.NewProviderServices(sink), quartz.NewReal())
			if cleanup != nil {
				defer cleanup()
			}
			if id != "expected" {
				require.ErrorContains(t, err, "different session ID")
				assert.Nil(t, provider)
				assert.False(t, proof.OutputAdmitted())
				assert.Zero(t, proofs)
				assert.Empty(t, sink.Messages())
				assert.Empty(t, sink.BackgroundTasks())
				return
			}
			require.NoError(t, err)
			require.NotNil(t, provider)
			assert.True(t, proof.OutputAdmitted())
			assert.Equal(t, 1, proofs)
			messages := sink.Messages()
			require.Len(t, messages, 3)
			assert.Contains(t, string(messages[0].Content), "probe.notification")
			assert.Contains(t, string(messages[1].Content), "first")
			assert.Contains(t, string(messages[2].Content), "second")
		})
	}
}
