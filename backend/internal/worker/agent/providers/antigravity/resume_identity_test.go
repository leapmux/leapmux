package antigravity

import (
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, present := range []bool{true, false} {
		a, _ := testAgent(t)
		defer a.streamCancel()
		a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
			if !present {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", connectJSONContentType)
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":0}}}}`)))
		})
		var proof *agent.ResumeOutput
		proof = agent.NewResumeOutput(a.root.id, a.root.id, func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
		a.resumeOutput = proof
		err := a.seedStepCount(t.Context(), a.root)
		assert.Equal(t, present, err == nil)
		assert.Equal(t, present, proof.OutputAdmitted())
	}
}
