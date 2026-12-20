package qoder

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"opened-session", "other"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			a, _, _ := newGoalAgent(t)
			a.sessionID = ""
			a.opts.Session = agent.ResumeSession(id)
			a.opts.WorkingDir = "/work"
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput(id, id, func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
			a.opts.ResumeOutput = proof
			peer := &daemonHandshakeStdin{agent: a, directories: `{"directories":["/work"]}`}
			a.SetStdinForTest(peer)
			err := a.openDaemonSession([]string{"--resume", id})
			if id == "other" {
				assert.Error(t, err)
				assert.Empty(t, a.nativeSessionID())
				return
			}
			require.NoError(t, err)
			assert.True(t, proof.OutputAdmitted())
		})
	}
}
