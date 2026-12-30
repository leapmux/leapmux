package devin

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// joinedText returns the text that the model reads: Devin joins the text blocks with nothing between them.
func joinedText(t *testing.T, prompt any) string {
	t.Helper()
	blocks, ok := prompt.([]any)
	require.True(t, ok)
	var text strings.Builder
	for _, entry := range blocks {
		block := entry.(map[string]any)
		assert.NotEqual(t, "resource", block["type"], "Devin drops the name of a resource")
		if block["type"] == "text" {
			text.WriteString(block["text"].(string))
		}
	}
	return text.String()
}

func TestDevinPromptStatesTheNameOfEachTextFile(t *testing.T) {
	t.Parallel()
	notes := &leapmuxv1.Attachment{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("line one\n")}
	empty := &leapmuxv1.Attachment{Filename: "empty.md", MimeType: "text/markdown"}
	image := &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}}
	const notesBlock = "<attached-file name=\"notes.txt\" mime-type=\"text/plain\">\nline one\n</attached-file>"
	const emptyBlock = "<attached-file name=\"empty.md\" mime-type=\"text/markdown\">\n\n</attached-file>"

	for name, tc := range map[string]struct {
		content     string
		attachments []*leapmuxv1.Attachment
		want        string
	}{
		"a file after the message":       {"Read it", []*leapmuxv1.Attachment{notes}, "Read it\n\n" + notesBlock},
		"a file without a message":       {"", []*leapmuxv1.Attachment{notes}, notesBlock},
		"two files and an image between": {"Read them", []*leapmuxv1.Attachment{notes, image, empty}, "Read them\n\n" + notesBlock + "\n\n" + emptyBlock},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			_, err := p.agent.SendInput(agent.Input{Text: tc.content, Attachments: tc.attachments})
			require.NoError(t, err)
			request := p.await(acp.MethodSessionPrompt)
			assert.Equal(t, tc.want, joinedText(t, request.Params["prompt"]))
			images := 0
			for _, block := range request.Params["prompt"].([]any) {
				if block.(map[string]any)["type"] == "image" {
					images++
				}
			}
			assert.Equal(t, len(tc.attachments) == 3, images == 1, "the image keeps its own block")
			p.finish(request, "end_turn")
		})
	}
}

func TestDevinSteerStatesTheNameOfATextFile(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("count to ten")
	steer := p.steer("also read this", "a1", &leapmuxv1.Attachment{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("line one")})
	assert.Equal(t, "also read this\n\n<attached-file name=\"notes.txt\" mime-type=\"text/plain\">\nline one\n</attached-file>", joinedText(t, steer.Params["prompt"]))
	p.finish(prompt, "end_turn")
}

func TestPrepareTextAttachmentsLeavesOtherBlocksAlone(t *testing.T) {
	t.Parallel()
	prompt := acp.BuildPromptBlocks("look", []agent.ClassifiedAttachment{{Filename: "data.bin", MIMEType: "application/octet-stream", Data: []byte{0, 1}}})
	before := append([]map[string]any{}, prompt...)
	require.NoError(t, prepareTextAttachments("", nil, prompt))
	assert.Equal(t, before, prompt)
}
