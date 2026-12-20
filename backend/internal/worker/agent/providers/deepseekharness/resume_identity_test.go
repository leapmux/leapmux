package deepseekharness

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply map[string]any
		ok    bool
	}{
		{"missing projection", map[string]any{"ok": true, "value": nil}, false},
		{"foreign directory", map[string]any{"ok": true, "value": map[string]any{"values": map[string]any{"workingDirectory": "/elsewhere"}}}, false},
		{"failed addressed read", map[string]any{"ok": false, "error": map[string]any{"code": "gateway/internal", "message": "store unavailable"}}, false},
		{"stored session", map[string]any{"ok": true, "value": map[string]any{"values": map[string]any{"workingDirectory": "/workspace"}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.sessionID = ""
			delete(a.streams, "root")
			proofCount := 0
			a.resumeOutput = agent.NewResumeOutput("stored", "stored", func(agent.ResumeProof) error {
				assert.Empty(t, sink.SessionIDs())
				assert.Empty(t, sink.Messages())
				proofCount++
				return a.resumeOutput.CommitIfPending(func() error { return nil })
			}, nil)
			calls := serveNativeReplies(t, a, map[string]map[string]any{
				"session/projections": tc.reply,
				"session/create":      {"ok": true, "value": map[string]any{"sessionId": "stored"}},
			}, func(method string) {
				assert.Equal(t, "session/projections", method)
				// The stream does not own a native root while startup reads the projection.
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"snapshot","cursor":1}}`))
				assert.Empty(t, sink.Messages())
				assert.Empty(t, sink.BackgroundTasks())
			})
			id, err := a.createSession(t.Context(), "stored")
			if tc.ok {
				require.NoError(t, err)
				assert.Equal(t, "stored", id)
				assert.Equal(t, 1, proofCount)
			} else {
				require.Error(t, err)
				assert.Empty(t, id)
				assert.Zero(t, proofCount)
			}
			assert.Equal(t, tc.ok, a.resumeOutput.OutputAdmitted())
			require.Equal(t, []string{"session/projections"}, calls.methods())
			assert.Equal(t, map[string]any{"sessionId": "stored"}, calls.first("session/projections")["request"])
			assert.Empty(t, sink.SessionIDs())
			assert.Empty(t, sink.Messages())
		})
	}
}
