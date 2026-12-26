package agenttest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MemoryWire sends one input through a provider and returns the native request, also of several
// frames. The conformance suite calls it once for each case, so each call builds an agent.
type MemoryWire struct {
	Send func(t *testing.T, input agent.Input) []byte
	// Steer is nil for a provider that cannot send into a running turn.
	Steer func(t *testing.T, request agent.SteerRequest) []byte
	// BlockBehind is for a program that makes the title of a session out of the start of a message.
	BlockBehind bool
	// ReadsReferences is for a program that replaces a reference to a file in a message by the content
	// of the file.
	ReadsReferences bool
}

// MemoryBlockForTest is a block of the shared memory as the Worker makes it.
var MemoryBlockForTest = memory.Block(
	memory.SessionKnowledge{General: memory.GeneralOn, Objects: map[string]memory.Known{}},
	memory.AgentView{Enabled: true, Entries: []memory.AgentEntry{{ID: "e1", ChangeID: "c1", ShortID: "e1", Title: "The staging port", Text: memoryFactForTest}}},
	nil,
).Text

const (
	memoryFactForTest = "The staging port is 4327."
	memoryTagForTest  = "leapmux-memory"
)

// RunMemoryConformance pins how the shared memory goes with an input:
//   - The model reads the block once, and before the text of the user, except with BlockBehind.
//   - A text that holds only the words of the user stays free of the block.
//   - An input without a block has no trace of one.
//   - A reference to a file in the block is inert with ReadsReferences, and it stays as it stands
//     without. A reference in the text of the user always stays, because the user asks for the file.
func RunMemoryConformance(t *testing.T, wire MemoryWire) {
	t.Helper()
	const (
		reference = "@file:notes.txt"
		text      = "Which port does the server of " + reference + " use?"
	)
	send := map[string]func(*testing.T, string) []byte{"an input": func(t *testing.T, block string) []byte {
		return wire.Send(t, agent.Input{Text: text, Memory: block})
	}}
	if wire.Steer != nil {
		send["a steer"] = func(t *testing.T, block string) []byte {
			return wire.Steer(t, agent.SteerRequest{InputID: "input", AttemptID: "attempt", Content: text, Memory: block})
		}
	}
	for name, send := range send {
		t.Run(name, func(t *testing.T) {
			without := requestStrings(t, send(t, ""))
			assert.Contains(t, without, text, "the program reads the text of the user as it stands")
			assert.False(t, slices.ContainsFunc(without, func(s string) bool { return strings.Contains(s, memoryTagForTest) }), "no block and no trace of one: %q", without)

			with := requestStrings(t, send(t, MemoryBlockForTest))
			var blocks []string
			for _, s := range with {
				if strings.Contains(s, memoryFactForTest) {
					blocks = append(blocks, s)
				}
			}
			require.Len(t, blocks, 1, "the model reads the block once: %q", with)
			if blocks[0] == MemoryBlockForTest || blocks[0] == memory.BlockContent(MemoryBlockForTest) {
				assert.Contains(t, with, text, "the block stands alone, so the text does also")
				return
			}
			want := MemoryBlockForTest + "\n\n" + text
			if wire.BlockBehind {
				want = text + "\n\n" + MemoryBlockForTest
			}
			assert.Equal(t, want, blocks[0])
		})
		t.Run(name+" with a reference in the block", func(t *testing.T) {
			want := reference
			if wire.ReadsReferences {
				want = "＠file:notes.txt"
			}
			const fact = "The other ports stand in "
			sent := strings.Join(requestStrings(t, send(t, strings.Replace(MemoryBlockForTest, memoryFactForTest, fact+reference, 1))), "\n")
			assert.Contains(t, sent, fact+want)
			assert.Contains(t, sent, text)
		})
	}
}

// requestStrings returns each string of the JSON frames of a native request.
func requestStrings(t *testing.T, raw []byte) []string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	var out []string
	var collect func(any)
	collect = func(value any) {
		switch v := value.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, item := range v {
				collect(item)
			}
		case map[string]any:
			for _, item := range v {
				collect(item)
			}
		}
	}
	for decoder.More() {
		var frame any
		require.NoError(t, decoder.Decode(&frame), "%s", raw)
		collect(frame)
	}
	require.NotEmpty(t, out, "the provider sent nothing")
	return out
}
