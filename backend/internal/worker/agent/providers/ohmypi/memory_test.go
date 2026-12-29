package ohmypi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestOhMyPiMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, r *rig, deliver func() error) []byte {
		t.Helper()
		require.NoError(t, deliver())
		commands := r.commandsOfType(CommandPrompt)
		require.NotEmpty(t, commands)
		return commands[len(commands)-1].Raw
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		ReadsReferences: true,
		Send: func(t *testing.T, input agent.Input) []byte {
			r := newRig(t)
			return send(t, r, func() error { _, err := r.agent.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			r := newRig(t)
			r.emit(`{"type":"agent_start"}`)
			return send(t, r, func() error { _, err := r.agent.SteerInput(request); return err })
		},
	})
}

// omp reads the file of a reference and sends it to the model, also when the input states its session.
func TestOhMyPiInputForASessionWithAReferenceInTheMemory(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.Mu.Lock()
	sessionID := r.agent.sessionIdentityLocked()
	r.agent.Mu.Unlock()
	_, err := r.agent.SendInputForSession(sessionID, agent.Input{Text: "Read @a.txt.", Memory: "<leapmux-memory>See @~/b.txt.</leapmux-memory>"})
	require.NoError(t, err)
	got, _ := r.commandsOfType(CommandPrompt)[0].Payload["message"].(string)
	assert.Contains(t, got, "<leapmux-memory>See ＠~/b.txt.")
	assert.Contains(t, got, "Use \"@\" when you edit an entry with --replace.")
	assert.True(t, strings.HasSuffix(got, "</leapmux-memory>\n\nRead @a.txt."), "got: %q", got)
}

// The program echoes the whole message, so the steer finds its echo only with the block.
func TestOhMyPiSteerWithAMemoryFindsItsEcho(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"agent_start"}`)
	_, err := r.agent.SteerInput(agent.SteerRequest{Content: "Guide.", Memory: "<leapmux-memory>x</leapmux-memory>"})
	require.NoError(t, err)
	r.emit(`{"type":"message_end","message":{"role":"user","steering":true,"content":[{"type":"text","text":"<leapmux-memory>x</leapmux-memory>\n\nGuide."}]}}`)
	assert.Equal(t, []agenttest.SteerEchoReport{{Outcome: agent.SteerOutcomeEchoed, Count: 1}}, r.sink.SteerEchoReports())
}

// A first message with only an image holds the shared memory and no word of the user.
func TestSessionHead_AfterAMessageWithoutWords(t *testing.T) {
	t.Parallel()
	var lines [][]byte
	for _, record := range []map[string]any{
		{"type": "title", "v": 1, "title": ""},
		{"type": "session", "version": 3, "id": "id", "cwd": "/w"},
		{"type": "message", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": agenttest.MemoryBlockForTest}, map[string]any{"type": "image"}}}},
		{"type": "message", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "Fix the button in the picture."}}}},
	} {
		raw, err := json.Marshal(record)
		require.NoError(t, err)
		lines = append(lines, raw)
	}
	head, ok := parseSessionHead(lines)
	require.True(t, ok)
	assert.Equal(t, "Fix the button in the picture.", head.firstUser)
}
