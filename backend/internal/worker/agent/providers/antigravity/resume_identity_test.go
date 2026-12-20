package antigravity

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		valid      bool
	}{
		{"empty steps projection", `{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{}}}}`, http.StatusOK, true},
		{"zero steps", `{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":0}}}}`, http.StatusOK, true},
		{"null projection", `{"update":{"mainTrajectoryUpdate":{"stepsUpdate":null}}}`, http.StatusOK, false},
		{"missing projection", `{"update":{"mainTrajectoryUpdate":{}}}`, http.StatusOK, false},
		{"failed addressed read", "", http.StatusNotFound, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			defer a.streamCancel()
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if !assert.NoError(t, err) {
					return
				}
				assert.True(t, bytes.Contains(body, []byte(a.root.id)), "the read must address the saved cascade")
				assert.Empty(t, sink.Messages())
				if tc.status != http.StatusOK {
					w.WriteHeader(tc.status)
					return
				}
				w.Header().Set("Content-Type", connectJSONContentType)
				_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"RUNNING"}}`)))
				_, _ = w.Write(encodeSingleFrame([]byte(tc.body)))
			})
			var proof *agent.ResumeOutput
			var proofs int
			proof = agent.NewResumeOutput(a.root.id, a.root.id, func(agent.ResumeProof) error {
				assert.Empty(t, sink.Messages())
				proofs++
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			a.resumeOutput = proof
			err := a.seedStepCount(t.Context(), a.root)
			if tc.valid {
				require.NoError(t, err)
				assert.Zero(t, a.root.seededCount)
				assert.Equal(t, 1, proofs)
			} else {
				require.Error(t, err)
				assert.Zero(t, proofs)
			}
			assert.Equal(t, tc.valid, proof.OutputAdmitted())
			assert.Empty(t, sink.Messages())
			assert.Empty(t, sink.BackgroundTasks())
		})
	}
}
