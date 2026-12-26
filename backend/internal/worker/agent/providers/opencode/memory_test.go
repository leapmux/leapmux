package opencode

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestOpenCodeMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, deliver func(*openCodeSessionRuntime) error) []byte {
		var sent []byte
		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			var prompt openCodePrompt
			assert.NoError(t, json.Unmarshal(raw, &prompt))
			sent = raw
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		})
		require.NoError(t, deliver(inputRuntime(t, rpc, &agenttest.Sink{})))
		return sent
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, func(r *openCodeSessionRuntime) error { _, err := r.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, func(r *openCodeSessionRuntime) error {
				require.NoError(t, sendOpenCodeTestInput(r, "Work."))
				_, err := r.steerQueuedInput(nil, request)
				return err
			})
		},
	})
}
