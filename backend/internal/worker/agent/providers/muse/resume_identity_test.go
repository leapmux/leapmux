package muse

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"session", "other", ""} {
		t.Run("native ID "+id, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			sink.UpdateSessionID("session")
			var proof *agent.ResumeOutput
			proofs := 0
			proof = agent.NewResumeOutput("session", "session", func(agent.ResumeProof) error {
				assert.Empty(t, sink.TurnActiveCalls)
				proofs++
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			a.resumeOutput = proof
			a.resumeFrames = providerkit.NewResumeFrames(proof)
			a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
				require.Equal(t, methodSessionResume, method)
				a.HandleOutput([]byte(`{"method":"turn/started","params":{"sessionId":"session","turnId":"turn"}}`))
				a.HandleOutput([]byte(`{"method":"turn/completed","params":{"sessionId":"session","turnId":"turn","terminal":"completed"}}`))
				assert.Empty(t, sink.TurnActiveCalls)
				return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"` + id + `"},"viewCursor":"head","history":{"mode":"inline","items":[],"snapshot":null}}`)}
			}})
			err := a.openSession(agent.ResumeSession("session"), sessionStart{}, time.Second)
			if id != "session" {
				require.Error(t, err)
				assert.False(t, proof.OutputAdmitted())
				assert.Zero(t, proofs)
				a.resumeFrames.Discard()
				a.resumeFrames.Release()
				assert.Empty(t, sink.TurnActiveCalls)
				assert.Empty(t, sink.Messages())
				assert.Empty(t, sink.BackgroundTasks())
				return
			}
			require.NoError(t, err)
			require.True(t, proof.OutputAdmitted())
			assert.Equal(t, 1, proofs)
			a.resumeFrames.Release()
			assert.Equal(t, []bool{true, false}, sink.TurnActiveCalls)
		})
	}
}

func TestManualResumeRoutesAnEarlyChildMessage(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	// Run the child view synchronization after root startup so the staged
	// frame can only reach the transcript through the restored child route.
	a.viewWork.CloseAndWait()
	live := childHistoryItemEvent(t, "after-resume", json.RawMessage(`{"itemId":"live","revision":1,"kind":"agentMessage","status":"completed","text":"Early child reply"}`), 2)
	prefix := childHistoryItemEvent(t, "stored", json.RawMessage(`{"itemId":"stored","revision":1,"kind":"agentMessage","status":"completed","text":"Stored child reply"}`), 1)
	var proof *agent.ResumeOutput
	proof = agent.NewResumeOutput("session", "session", func(agent.ResumeProof) error {
		assert.Empty(t, sink.ChildAgentIDs(), "child route installation requires proof")
		return proof.CommitIfPending(func() error { return nil })
	}, nil)
	a.resumeOutput = proof
	a.resumeFrames = providerkit.NewResumeFrames(proof)
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
		switch method {
		case methodSessionResume:
			a.HandleOutput(live)
			return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"session"},"viewCursor":"head","history":{"mode":"inline","items":[{"itemId":"spawn","revision":1,"kind":"subagent","subagentId":"child","childSessionId":"child","status":"inProgress"}]}}`)}
		case methodSessionRead:
			return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"child"},"viewCursor":"stored","history":{"mode":"none","items":null,"snapshot":null}}`)}
		case methodViewPage:
			return agenttest.RPCReply{Result: json.RawMessage(`{"events":[` + string(prefix) + `],"nextCursor":null}`)}
		case methodViewSubscribe:
			return agenttest.RPCReply{Result: json.RawMessage(`{"viewCursor":"after-resume"}`)}
		default:
			t.Errorf("unexpected native method %s", method)
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"unexpected method"}`)}
		}
	}})
	require.NoError(t, a.openSession(agent.ResumeSession("session"), sessionStart{}, time.Second))
	child := a.sessions["child"]
	require.NotNil(t, child)
	seedChildNativeSources(t, a, "child", child, 2)
	a.syncView("child")
	ids := sink.ChildAgentIDs()
	require.Len(t, ids, 1)
	messages := sink.Child(ids[0]).Messages()
	require.NotEmpty(t, messages)
	assert.Equal(t, []byte(prefix), messages[0].Content)
	require.Len(t, messages, 2, "retain the child frame received before the resume response")
	assert.Equal(t, []byte(live), messages[1].Content)
}
