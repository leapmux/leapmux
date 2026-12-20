package muse

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"session", "other"} {
		a, _ := testAgent(t)
		var proof *agent.ResumeOutput
		proof = agent.NewResumeOutput("session", "session", func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
		a.resumeOutput = proof
		a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
			require.Equal(t, methodSessionResume, method)
			return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"` + id + `"},"viewCursor":"head","history":{"mode":"inline","items":[],"snapshot":null}}`)}
		}})
		err := a.openSession(agent.ResumeSession("session"), sessionStart{}, time.Second)
		assert.Equal(t, id == "session", err == nil)
		assert.Equal(t, id == "session", proof.OutputAdmitted())
	}
}
