package devin

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The frames come from a Devin process whose model stream failed twice after partial text.
func TestDevinRetryAttempt(t *testing.T) {
	t.Parallel()
	agenttest.RunRetryAttemptCase(t, agenttest.RetryAttemptCase{
		Name:       "a failed stream leaves no text behind",
		FramesPath: "testdata/retry_attempt.jsonl",
		NewAgent: func(t *testing.T, sink *agenttest.Sink) func([]byte) {
			p := newDevinPeer(t, nil)
			p.recordTo(sink)
			p.agent.SetPromptActiveForTest(true)
			return func(frame []byte) {
				var reply struct {
					ID     *int64          `json:"id"`
					Result json.RawMessage `json:"result"`
				}
				if json.Unmarshal(frame, &reply) == nil && reply.ID != nil && len(reply.Result) > 0 {
					p.agent.FinishPromptRequestForTest(devinTestSession, reply.Result, nil)
					return
				}
				p.agent.HandleOutput(frame)
			}
		},
		Want:      []agenttest.RetryAttemptText{{Text: "FULL answer", Completion: agent.MessageCompletionComplete}},
		Discarded: []string{"PARTIAL one ", "PARTIAL two "},
	})
}
