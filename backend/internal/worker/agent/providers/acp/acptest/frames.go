package acptest

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/require"
)

// Chunk builds a streamed chunk for the specified provider session.
func Chunk(sessionID, sessionUpdate, text string) []byte {
	content, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update": map[string]any{
				"sessionUpdate": sessionUpdate,
				"content":       map[string]string{"type": "text", "text": text},
			},
		},
	})
	if err != nil {
		panic(err)
	}
	return content
}

// SessionUpdate builds a session/update JSON-RPC notification carrying update.
func SessionUpdate(t *testing.T, sessionID string, update json.RawMessage) []byte {
	t.Helper()
	packet, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update":    update,
		},
	})
	require.NoError(t, err)
	return packet
}

// WaitPromptIdle waits until the ACP agent clears its active prompt flag.
func WaitPromptIdle(t *testing.T, agent interface{ PromptActive() bool }) {
	t.Helper()
	testutil.RequireEventually(t, func() bool { return !agent.PromptActive() })
}
