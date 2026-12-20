package opencode

import (
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"ses_old", "ses_other"} {
		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "GET /api/session/ses_old", r.Method+" "+r.URL.Path)
			_, _ = w.Write([]byte(`{"data":{"id":"` + id + `","agent":"build","location":{"directory":"/work"}}}`))
		})
		a := &Agent{rpc: rpc, catalog: openCodeCatalogFixture(t)}
		var proof *agent.ResumeOutput
		proof = agent.NewResumeOutput("ses_old", "ses_old", func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
		_, _, err := a.openRootSession(t.Context(), agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("ses_old"), ResumeOutput: proof})
		assert.Equal(t, id == "ses_old", err == nil)
		assert.Equal(t, id == "ses_old", proof.OutputAdmitted())
	}
}
