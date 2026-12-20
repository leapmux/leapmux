package zcode

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"stored", "other", ""} {
		t.Run("subscription ID "+id, func(t *testing.T) {
			t.Parallel()
			stdin := &zcodeRecordedStdin{}
			sink := &agenttest.Sink{}
			a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)
			a.sessionID = ""
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput("stored", "stored", func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
			a.resumeOutput = proof
			a.resumeFrames = providerkit.NewResumeFrames(proof)
			answerZCodeRequest(t, a, stdin, MethodSessionResume, `{"session":{"sessionId":"stored"},"runtime":{"eventSeq":42,"activeTurnId":"turn"}}`)
			require.NoError(t, a.openSession("stored", zcodeTestRPCTimeout))
			assert.Equal(t, []string{"sess-1"}, sink.SessionIDs())
			result := make(chan error, 1)
			go func() { result <- a.subscribe(zcodeTestRPCTimeout) }()
			request := waitZCodeRequest(t, stdin, MethodSessionSubscribe)
			requestID := zcodeSentRequestID(t, request)
			a.HandleOutput(zcodeTurnEventLineForSession(t, "stored", 43, "turn", contracts.ZCodeEventSessionUpdated,
				`{"type":"model_request_started","requestId":"request","attempt":1,"querySource":"main_turn"}`))
			a.HandleOutput(zcodeTurnEventLineForSession(t, "stored", 44, "turn", contracts.ZCodeEventSessionUpdated,
				`{"type":"model_retry_scheduled","requestId":"request","nextAttempt":2,"maxAttempts":5,"querySource":"main_turn"}`))
			assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
			receipt := zcodeReplyLine(t, requestID, json.RawMessage(`{"sessionId":"`+id+`","eventSeq":42,"events":[]}`))
			a.HandleOutput(receipt)
			err := testutil.Receive(t, result, "subscription proof")
			if id != "stored" {
				require.Error(t, err)
				a.resumeFrames.Discard()
				a.HandleOutput(receipt)
				assert.False(t, a.IsPendingForTest(requestID))
				assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
				assert.Empty(t, sink.Messages())
				assert.Equal(t, []string{"sess-1"}, sink.SessionIDs())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{"sess-1"}, sink.SessionIDs(), "the proof owns adoption of the same native lifetime")
			retry, seen := sink.LastSessionInfoValue(contracts.SessionInfoKeyModelAPIRetry)
			require.True(t, seen)
			assert.Equal(t, map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5)}, retry)
		})
	}
}

type resumeControlSink struct {
	agenttest.ControlSink
	published chan agent.ControlRequest
}

func (s *resumeControlSink) PublishControlRequest(request agent.ControlRequest) error {
	if err := s.ControlSink.PublishControlRequest(request); err != nil {
		return err
	}
	s.published <- request
	return nil
}

func TestManualResumeControlFollowsStagedInvocation(t *testing.T) {
	t.Parallel()
	for _, seq := range []int64{1, 6} {
		for _, tc := range []struct{ method, params, id string }{
			{contracts.ZCodeMethodRequestPermission, zcodePermissionParams, "req-1"},
			{contracts.ZCodeMethodRequestUserInput, strings.ReplaceAll(zcodeQuestionParams, "call-q", "call-1"), "req-q"},
		} {
			t.Run(fmt.Sprintf("%s/seq%d", tc.method, seq), func(t *testing.T) {
				t.Parallel()
				sink := &resumeControlSink{published: make(chan agent.ControlRequest, 1)}
				a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
				zcodeStartTestTurn(t, a, `{"turnNumber":1}`)
				proof := agent.NewResumeOutput("sess-1", "sess-1", func(agent.ResumeProof) error {
					return a.resumeOutput.CommitIfPending(func() error { return nil })
				}, nil)
				a.resumeOutput = proof
				a.resumeFrames = providerkit.NewResumeFrames(proof)
				if seq > 1 {
					a.lastSeq = 3
					zcodeRespondToRequestsForTest(t, a, func(r zcodeSentRequest) json.RawMessage {
						assert.Equal(t, MethodSessionEvents, r.Method)
						assert.Empty(t, sink.published)
						return zcodeEventsReply(t, seq, []json.RawMessage{}...)
					})
				}
				a.HandleOutput(zcodeEventLine(t, seq, contracts.ZCodeEventToolUpdated, `{"kind":"scheduled","toolCallId":"call-1","toolName":"Bash","inputOmitted":true}`))
				require.NoError(t, proof.Confirm(agent.ResumeProof{ExpectedID: "sess-1", ObservedID: "sess-1"}))
				// The subscription has proved its identity but has yet to release its snapshot.
				line := providerkit.ParseLine(zcodeRequestLine(t, 7, tc.method, tc.params))
				require.True(t, a.interceptResponse(line))
				a.Mu.Lock()
				reserved := a.pendingControls[tc.id] != nil
				a.Mu.Unlock()
				assert.False(t, reserved, "the preceding invocation must be dispatched before control admission")
				a.resumeFrames.Release()
				request := testutil.Receive(t, sink.published, "resumed control")
				assert.Equal(t, tc.id, request.RequestID)
				require.NotEmpty(t, request.SpanID)
				assert.Equal(t, zcodeTestSpanID(t, sink, "call-1"), request.SpanID)
				assert.Equal(t, 1, sink.PublishedControlCount())
			})
		}
	}
}
