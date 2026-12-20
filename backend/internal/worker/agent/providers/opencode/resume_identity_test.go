package opencode

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"matching root", `{"data":{"id":"ses_old","agent":"build","location":{"directory":"/work"}}}`, true},
		{"foreign root", `{"data":{"id":"ses_other","agent":"build","location":{"directory":"/work"}}}`, false},
		{"no ID", `{"data":{"agent":"build","location":{"directory":"/work"}}}`, false},
		{"child of another root", `{"data":{"id":"ses_old","parentID":"ses_parent","agent":"build","location":{"directory":"/work"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			var a *Agent
			recording := &agenttest.ControlSink{}
			form := func(session, id string) []byte {
				return []byte(fmt.Sprintf(`{"id":%q,"type":"form.created","created":1,"data":{"form":{"id":%q,"sessionID":%q,"fields":[{"key":"value","type":"string"}],"metadata":{"kind":"mcp-elicitation"}}}}`, id, id, session))
			}
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "GET /api/session/ses_old", r.Method+" "+r.URL.Path)
				// These are the same decoded events that the SSE reader dispatches.
				// While the GET is pending, neither scope owns a run for a form.
				assert.NoError(t, a.acceptNativeEvent(r.Context(), form("ses_old", "frm_early")))
				assert.NoError(t, a.acceptNativeEvent(r.Context(), form("global", "frm_global")))
				assert.Empty(t, recording.PublishedControls())
				_, _ = w.Write([]byte(tc.body))
			})
			a = &Agent{rpc: rpc, catalog: openCodeCatalogFixture(t), sink: agent.NewProviderServices(recording),
				Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context()})}
			var proof *agent.ResumeOutput
			proofs := 0
			proof = agent.NewResumeOutput("ses_old", "ses_old", func(agent.ResumeProof) error {
				assert.Empty(t, recording.PublishedControls())
				proofs++
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			info, _, err := a.openRootSession(t.Context(), agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("ses_old"), ResumeOutput: proof})
			if tc.valid {
				require.NoError(t, err)
				assert.Equal(t, 1, proofs)
				controls, controlErr := newOpenCodeControls(t.Context(), a.rpc, a.requestRecovery)
				require.NoError(t, controlErr)
				a.controls = controls
				defer controls.close()
				run, runErr := a.newRun(info, a.sink)
				require.NoError(t, runErr)
				defer run.cancel()
				a.root, a.runs = run, map[string]*openCodeRun{info.ID: run}
				for _, id := range []string{"frm_first", "frm_second"} {
					require.NoError(t, a.acceptNativeEvent(t.Context(), form(info.ID, id)))
				}
				requests := recording.PublishedControls()
				require.Len(t, requests, 2)
				assert.Contains(t, requests[0].RequestID, "frm_first")
				assert.Contains(t, requests[1].RequestID, "frm_second")
			} else {
				require.Error(t, err)
				assert.Zero(t, proofs)
				assert.Empty(t, recording.PublishedControls())
				assert.Empty(t, a.runs)
			}
			assert.Equal(t, tc.valid, proof.OutputAdmitted())
			assert.EqualValues(t, 1, requests.Load(), "startup does not create another session")
			assert.Empty(t, recording.Messages())
			assert.Empty(t, recording.BackgroundTasks())
		})
	}
}
