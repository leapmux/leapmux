package opencode

import (
	"encoding/base64"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openCodeAudioModel returns a native model whose catalog lists the given input kinds.
func openCodeAudioModel(input ...string) *openCodeModelInfo {
	model := &openCodeModelInfo{Name: "Voice model"}
	model.Capabilities.Input = input
	return model
}

func TestOpenCodePromptSendsAudioToAModelWithAudioInput(t *testing.T) {
	t.Parallel()
	for _, mime := range []string{"audio/wav", "audio/flac"} {
		for _, content := range []string{"", "listen"} {
			t.Run(mime+"/"+content, func(t *testing.T) {
				t.Parallel()
				data := []byte{0, 255, 1}
				attachments := []*leapmuxv1.Attachment{{Filename: "voice." + strings.TrimPrefix(mime, "audio/"), MimeType: mime, Data: data}}
				classified := agent.ClassifyAttachments(attachments)
				require.Len(t, classified, 1)
				require.NoError(t, Registration().Plugin.ValidateAttachment(classified[0]))
				request, err := buildOpenCodePrompt(content, attachments, openCodeAudioModel("text", "audio"))
				require.NoError(t, err)
				assert.Equal(t, content, request.Text, "the recording adds no text block")
				require.Len(t, request.Files, 1)
				assert.Equal(t, attachments[0].Filename, request.Files[0].Name)
				assert.Equal(t, "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data), request.Files[0].URI)
				assert.Equal(t, []byte{0, 255, 1}, attachments[0].Data)
			})
		}
	}
}

func TestOpenCodePromptRefusesAudioThatTheModelCannotTake(t *testing.T) {
	t.Parallel()
	wav := []*leapmuxv1.Attachment{{Filename: "voice.wav", MimeType: "audio/wav", Data: []byte{0, 255, 1}}}
	for _, tc := range []struct {
		name, reason string
		model        *openCodeModelInfo
	}{
		{"no audio input", `OpenCode model "Voice model" does not accept audio attachments; choose a model that accepts audio input`, openCodeAudioModel("text", "image")},
		{"no input listed", "does not accept audio attachments", openCodeAudioModel()},
		{"unknown model", "the selected OpenCode model is unknown", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request, err := buildOpenCodePrompt("listen", wav, tc.model)
			require.ErrorContains(t, err, tc.reason)
			assert.Equal(t, openCodePrompt{}, request, "a refused recording must expose no partially encoded input")
			assert.Equal(t, []byte{0, 255, 1}, wav[0].Data)
		})
	}
	request, err := buildOpenCodePrompt("listen", []*leapmuxv1.Attachment{{Filename: "voice.wav", MimeType: "audio/wav"}}, openCodeAudioModel("audio"))
	require.ErrorContains(t, err, "cannot send the OpenCode audio attachment")
	assert.Equal(t, openCodePrompt{}, request)
}

func TestOpenCodeAudioFormatPolicy(t *testing.T) {
	t.Parallel()
	validate := Registration().Plugin.ValidateAttachment
	for _, mime := range []string{"audio/wav", "audio/mpeg", "audio/mp3", "audio/aac", "audio/ogg", "audio/flac"} {
		require.NoError(t, validate(agent.ClassifiedAttachment{Kind: "audio", Filename: "voice", MIMEType: mime, Data: []byte{1}}), mime)
		require.ErrorContains(t, validate(agent.ClassifiedAttachment{Kind: "audio", Filename: "voice", MIMEType: mime}), "cannot send the OpenCode audio attachment", mime)
	}
	// OpenCode reads WebM as video, and M4A as audio or video by its brand.
	for _, mime := range []string{"audio/webm", "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/x-wav", "audio/x-flac", "audio/unknown"} {
		require.ErrorContains(t, validate(agent.ClassifiedAttachment{Kind: "audio", Filename: "voice", MIMEType: mime, Data: []byte{1}}), "with media type "+mime, mime)
		_, err := buildOpenCodePrompt("", []*leapmuxv1.Attachment{{Filename: "voice", MimeType: mime, Data: []byte{1}}}, openCodeAudioModel("audio"))
		require.ErrorContains(t, err, "with media type "+mime, mime)
	}
}

func TestOpenCodePromptSendsVideoToAModelWithVideoInput(t *testing.T) {
	t.Parallel()
	for _, mime := range []string{"video/mp4", "video/webm", "video/quicktime", "video/3gpp"} {
		for _, content := range []string{"", "watch"} {
			t.Run(mime+"/"+content, func(t *testing.T) {
				t.Parallel()
				data := []byte{0, 255, 1}
				attachments := []*leapmuxv1.Attachment{{Filename: "clip", MimeType: mime, Data: data}}
				classified := agent.ClassifyAttachments(attachments)
				require.Len(t, classified, 1)
				require.NoError(t, Registration().Plugin.ValidateAttachment(classified[0]))
				request, err := buildOpenCodePrompt(content, attachments, openCodeAudioModel("text", "video"))
				require.NoError(t, err)
				assert.Equal(t, content, request.Text, "the video adds no text block")
				require.Len(t, request.Files, 1)
				assert.Equal(t, "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data), request.Files[0].URI)
			})
		}
	}
}

func TestOpenCodePromptRefusesVideoThatTheModelCannotTake(t *testing.T) {
	t.Parallel()
	clip := []*leapmuxv1.Attachment{{Filename: "clip.mp4", MimeType: "video/mp4", Data: []byte{0, 255, 1}}}
	for _, tc := range []struct {
		name, reason string
		model        *openCodeModelInfo
	}{
		{"no video input", `OpenCode model "Voice model" does not accept video attachments; choose a model that accepts video input`, openCodeAudioModel("text", "image", "audio")},
		{"unknown model", "the selected OpenCode model is unknown", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request, err := buildOpenCodePrompt("watch", clip, tc.model)
			require.ErrorContains(t, err, tc.reason)
			assert.Equal(t, openCodePrompt{}, request)
		})
	}
	request, err := buildOpenCodePrompt("watch", []*leapmuxv1.Attachment{{Filename: "clip.mp4", MimeType: "video/mp4"}}, openCodeAudioModel("video"))
	require.ErrorContains(t, err, "is empty")
	assert.Equal(t, openCodePrompt{}, request)
}

// OpenCode sends only the video types of Mime.audioVideo to a model. Any other binary file never reaches it.
func TestOpenCodeVideoFormatPolicy(t *testing.T) {
	t.Parallel()
	validate := Registration().Plugin.ValidateAttachment
	for _, mime := range []string{"video/mp4", "video/mpeg", "video/quicktime", "video/x-msvideo", "video/x-flv", "video/webm", "video/x-ms-wmv", "video/3gpp"} {
		require.NoError(t, validate(agent.ClassifiedAttachment{Kind: "binary", Filename: "clip", MIMEType: mime, Data: []byte{1}}), mime)
	}
	for _, mime := range []string{"video/x-matroska", "video/ogg", "application/octet-stream", "application/zip"} {
		require.ErrorContains(t, validate(agent.ClassifiedAttachment{Kind: "binary", Filename: "clip", MIMEType: mime, Data: []byte{1}}), "does not support this binary attachment", mime)
		_, err := buildOpenCodePrompt("", []*leapmuxv1.Attachment{{Filename: "clip", MimeType: mime, Data: []byte{0xff, 0xfe, 0xfd}}}, openCodeAudioModel("video"))
		require.ErrorContains(t, err, "does not support this binary attachment", mime)
	}
}
