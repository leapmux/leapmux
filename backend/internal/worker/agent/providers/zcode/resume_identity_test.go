package zcode

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"stored", "other"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			stdin := &zcodeRecordedStdin{}
			sink := &agenttest.Sink{}
			a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
			a.sessionID = ""
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput("stored", "stored", func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
			a.resumeOutput = proof
			answerZCodeRequest(t, a, stdin, MethodSessionResume, `{"session":{"sessionId":"stored"},"runtime":{"eventSeq":42}}`)
			answerZCodeRequest(t, a, stdin, MethodSessionSubscribe, `{"sessionId":"`+id+`","eventSeq":42,"events":[]}`)
			require.NoError(t, a.openSession("stored", zcodeTestRPCTimeout))
			assert.Equal(t, []string{"sess-1"}, sink.SessionIDs())
			err := a.subscribe(zcodeTestRPCTimeout)
			if id == "other" {
				require.Error(t, err)
				assert.Equal(t, []string{"sess-1"}, sink.SessionIDs())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{"sess-1", "stored"}, sink.SessionIDs())
		})
	}
}
