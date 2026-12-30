package hermes

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The gateway stores each upload, and the prompt refers to the stored file.
func TestAttachments(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.acceptPrompts()
	r.gateway.reply(methodImageAttach, object{"attached": true, "path": "/home/u/.hermes/images/a.png", "mime": "image/png"})
	r.gateway.reply(methodMediaAttach, object{"attached": true, "path": "/home/u/.hermes/media/b.mp3", "mime": "audio/mpeg"})
	r.gateway.handle(methodFileAttach, func(params map[string]any) any {
		return object{"attached": true, "ref_text": "@file:`/home/u/.hermes/uploads/" + params["name"].(string) + "`"}
	})
	pdf := agenttest.PDFAttachment()
	_, err := r.agent.SendInput(agent.Input{Text: "Look at these.", Attachments: []*leapmuxv1.Attachment{
		{Filename: "a.png", MimeType: "image/png", Data: []byte("png")},
		{Filename: "b.mp3", MimeType: "audio/mpeg", Data: []byte("mp3")},
		{Filename: "c.txt", MimeType: "text/plain", Data: []byte("text")},
		{Filename: "d.bin", Data: []byte{0xff, 0, 1}},
		pdf,
	}})
	require.NoError(t, err)

	prompt := r.gateway.called(methodPromptSubmit)[0]
	assert.Equal(t, "@file:`/home/u/.hermes/uploads/c.txt`\n@file:`/home/u/.hermes/uploads/d.bin`\n@file:`/home/u/.hermes/uploads/"+pdf.GetFilename()+"`\n\nLook at these.", prompt["text"])
	assert.Equal(t, []any{
		object{"path": "/home/u/.hermes/images/a.png", "mime": "image/png"}, object{"path": "/home/u/.hermes/media/b.mp3", "mime": "audio/mpeg"},
	}, prompt["attachments"])
	image := r.gateway.called(methodImageAttach)[0]
	assert.Equal(t, "a.png", image["filename"])
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("png")), image["content_base64"])
	files := r.gateway.called(methodFileAttach)
	require.Len(t, files, 3)
	assert.Equal(t, "data:text/plain;base64,"+base64.StdEncoding.EncodeToString([]byte("text")), files[0]["data_url"])
	assert.Equal(t, "data:application/octet-stream;base64,/wAB", files[1]["data_url"], "every byte reaches Hermes")
}

func TestAnAttachmentWithoutAMessage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.acceptPrompts()
	r.gateway.reply(methodFileAttach, object{"attached": true, "ref_text": "@file:a.txt"})
	_, err := r.agent.SendInput(agent.Input{Text: "", Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("x")}}})
	require.NoError(t, err)
	assert.Equal(t, "@file:a.txt", r.gateway.called(methodPromptSubmit)[0]["text"])
}

// A command takes no attachment, so a message with one stays a prompt.
func TestACommandWithAnAttachmentIsAPrompt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.acceptPrompts()
	r.gateway.reply(methodFileAttach, object{"attached": true, "ref_text": "@file:a.txt"})
	_, err := r.agent.SendInput(agent.Input{Text: "/status", Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("x")}}})
	require.NoError(t, err)
	assert.Empty(t, r.gateway.called(methodSlashExec))
	assert.Equal(t, "@file:a.txt\n\n/status", r.gateway.called(methodPromptSubmit)[0]["text"])
}

func TestAnAttachmentThatHermesDoesNotStore(t *testing.T) {
	t.Parallel()
	image := &leapmuxv1.Attachment{Filename: "a.png", MimeType: "image/png", Data: []byte("png")}
	text := &leapmuxv1.Attachment{Filename: "a.txt", MimeType: "text/plain", Data: []byte("x")}
	for name, tc := range map[string]struct {
		file   *leapmuxv1.Attachment
		method string
		answer any
		want   string
	}{
		"a refused image":       {image, methodImageAttach, fakeRefusal{"too_large"}, "too_large"},
		"an image without path": {image, methodImageAttach, object{"attached": true, "message": "odd"}, "could not attach a.png: odd"},
		"a refused file":        {text, methodFileAttach, fakeRefusal{"too_large"}, "too_large"},
		"a file without path":   {text, methodFileAttach, object{"attached": false}, "could not attach a.txt"},
		"an absent file":        {nil, "", nil, "absent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			if tc.method != "" {
				r.gateway.reply(tc.method, tc.answer)
			}
			_, err := r.agent.SendInput(agent.Input{Text: "Look.", Attachments: []*leapmuxv1.Attachment{tc.file}})
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, r.gateway.called(methodPromptSubmit))
			assert.False(t, r.agent.PublishTurnActive().Active)
		})
	}
}
