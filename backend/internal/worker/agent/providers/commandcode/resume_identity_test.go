package commandcode

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"expected", "other"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
				require.Equal(t, methodInitialize, method)
				return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"expected","model":"native/model","permissionMode":"plan"}}`)}
			})
			a.sessionID = ""
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput(id, id, func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
			err := a.initializeSession(agent.Options{Session: agent.ResumeSession(id), ResumeOutput: proof})
			if id == "other" {
				assert.Error(t, err)
				assert.Empty(t, a.sessionID)
				return
			}
			require.NoError(t, err)
			assert.True(t, proof.OutputAdmitted())
		})
	}
}
