package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
	"github.com/stretchr/testify/assert"
)

func TestPiMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, active bool, deliver func(*Agent) error) []byte {
		rig := newPiTestRig(t, agenttest.Nop())
		rig.agent.currentTurnActive = active
		rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
			return json.RawMessage(`{"disposition":"queued"}`), true, ""
		})
		require.NoError(t, deliver(rig.agent))
		var raw []byte
		testutil.RequireEventually(t, func() bool {
			for _, request := range rig.requests() {
				if request.Type == CommandPrompt {
					var err error
					raw, err = json.Marshal(request.Payload)
					return err == nil
				}
			}
			return false
		})
		return raw
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, false, func(a *Agent) error { _, err := a.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, true, func(a *Agent) error { _, err := a.SteerInput(request); return err })
		},
	})
}

// A first message with only an image holds the shared memory and no word of the user.
func TestPiSessionTitle_AfterAMessageWithoutWords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "2026-12-26T00-00-00-000Z_id.jsonl")
	var lines []byte
	for _, record := range []map[string]any{
		{"type": "session", "id": "id", "cwd": dir},
		{"type": "message", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": agenttest.MemoryBlockForTest}, map[string]any{"type": "image"}}}},
		{"type": "message", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "Fix the button in the picture."}}}},
	} {
		raw, err := json.Marshal(record)
		require.NoError(t, err)
		lines = append(append(lines, raw...), '\n')
	}
	require.NoError(t, os.WriteFile(path, lines, 0o600))
	session, ok := readPiSession(sessionstore.Entry{Path: path, Name: filepath.Base(path)}, dir)
	require.True(t, ok)
	assert.Equal(t, "Fix the button in the picture.", session.Title)
}
