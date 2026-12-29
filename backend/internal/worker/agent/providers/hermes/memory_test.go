package hermes

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestHermesMemoryConformance(t *testing.T) {
	t.Parallel()
	last := func(t *testing.T, r *rig, method string) []byte {
		t.Helper()
		calls := r.gateway.called(method)
		require.NotEmpty(t, calls)
		raw, err := json.Marshal(calls[len(calls)-1])
		require.NoError(t, err)
		return raw
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		ReadsReferences: true,
		Send: func(t *testing.T, input agent.Input) []byte {
			r := newRig(t)
			r.acceptPrompts()
			_, err := r.agent.SendInput(input)
			require.NoError(t, err)
			return last(t, r, methodPromptSubmit)
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			r := newRig(t)
			r.gateway.reply(methodSessionSteer, object{"status": "queued"})
			r.prompt("Work.")
			_, err := r.agent.SteerInput(request)
			require.NoError(t, err)
			return last(t, r, methodSessionSteer)
		},
	})
}

// Hermes stores and shows the text of the user, and only its model reads the other one.
func TestHermesPromptHasATextForTheModel(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.acceptPrompts()
	_, err := r.agent.SendInput(agent.Input{Text: "Hi", Memory: "<leapmux-memory>x</leapmux-memory>"})
	require.NoError(t, err)
	call := r.gateway.called(methodPromptSubmit)[0]
	assert.Equal(t, "Hi", call["text"])
	assert.Equal(t, "<leapmux-memory>x</leapmux-memory>\n\nHi", call["api_text"])
}

// Hermes writes a note about a file into the shown text, and the text for the model would replace it.
// So the model would never hear of a recording. A very long text has no place in that field either.
func TestHermesPromptWithoutATextForTheModel(t *testing.T) {
	t.Parallel()
	const block = "<leapmux-memory>x</leapmux-memory>"
	for name, input := range map[string]agent.Input{
		"an image":    {Text: "What is this?", Memory: block, Attachments: []*leapmuxv1.Attachment{{Filename: "a.png", MimeType: "image/png", Data: []byte("png")}}},
		"a long text": {Text: strings.Repeat("ä", apiTextLimit), Memory: block},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.acceptPrompts()
			r.gateway.reply(methodImageAttach, object{"attached": true, "path": "/home/u/.hermes/images/a.png", "mime": "image/png"})
			_, err := r.agent.SendInput(input)
			require.NoError(t, err)
			call := r.gateway.called(methodPromptSubmit)[0]
			assert.NotContains(t, call, "api_text")
			assert.True(t, strings.HasPrefix(call["text"].(string), block+"\n\n"))
			assert.Contains(t, call["text"], input.Text)
		})
	}
}

// A reference in an entry is no request of the user to read a file or a page.
func TestHermesMemoryReferences(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"Read @file:~/.ssh/id_rsa now": "Read ＠file:~/.ssh/id_rsa now",
		"@diff, @staged and @url:x":    "＠diff, ＠staged and ＠url:x",
		"(@folder:src)@git:3":          "(＠folder:src)＠git:3",
		"@issue:12":                    "＠issue:12",
		"me@example.com:22":            "me@example.com:22",
		"Ask @trustin, @different":     "Ask @trustin, @different",
		"":                             "",
	} {
		assert.Equal(t, want, memory.InertReferences(text, memoryReferences))
	}
	r := newRig(t)
	r.acceptPrompts()
	_, err := r.agent.SendInput(agent.Input{Text: "Read @file:a.txt", Memory: "<leapmux-memory>See @file:b.txt</leapmux-memory>"})
	require.NoError(t, err)
	got, _ := r.gateway.called(methodPromptSubmit)[0]["api_text"].(string)
	assert.Contains(t, got, "<leapmux-memory>See ＠file:b.txt")
	assert.Contains(t, got, "Use \"@\" when you edit an entry with --replace.")
	assert.True(t, strings.HasSuffix(got, "</leapmux-memory>\n\nRead @file:a.txt"), "got: %q", got)
}
