package cline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestValidateAttachment(t *testing.T) {
	t.Parallel()
	require.NoError(t, validateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindText, Filename: "a.txt", Data: []byte("x")}))
	require.NoError(t, validateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindText, Filename: "big.txt", Data: make([]byte, maxTextAttachmentBytes)}), "the limit itself is accepted")
	err := validateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindText, Filename: "huge.txt", Data: make([]byte, maxTextAttachmentBytes+1)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "huge.txt")
	require.NoError(t, validateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindImage, Filename: "a.png"}))
	assert.ErrorContains(t, validateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindPdf, Filename: "a.pdf"}), "PDF")
	assert.ErrorContains(t, validateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindBinary, Filename: "a.bin"}), "binary")
}

func TestBuildInputWritesEachTextFileOfAMessage(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	in, err := r.agent.buildInput("Read these.", []*leapmuxv1.Attachment{
		{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")},
		{Filename: "a.md", MimeType: "text/markdown", Data: []byte("B")},
	})
	require.NoError(t, err)
	require.Len(t, in.userFiles, 2)
	assert.Equal(t, "a.md", filepath.Base(in.userFiles[0]))
	assert.Equal(t, "a-2.md", filepath.Base(in.userFiles[1]))
	for i, want := range []string{"A", "B"} {
		data, err := os.ReadFile(in.userFiles[i])
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
		assert.True(t, strings.HasPrefix(in.userFiles[i], r.agent.dir.Path()), "the files stay in the agent's directory")
	}
	second, err := r.agent.buildInput("", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("C")}})
	require.NoError(t, err)
	assert.NotEqual(t, filepath.Dir(in.userFiles[0]), filepath.Dir(second.userFiles[0]), "each message has a directory of its own")
}

// A name that would leave the message's directory keeps its base name inside
// it, and a text file with no name takes Cline's fallback name.
func TestBuildInputKeepsEachTextFileInsideTheMessageDirectory(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	in, err := r.agent.buildInput("Read these.", []*leapmuxv1.Attachment{
		{Filename: "../../evil.md", MimeType: "text/markdown", Data: []byte("A")},
		{Filename: "", MimeType: "text/plain", Data: []byte("B")},
		{Filename: `C:\notes\c:d.md`, MimeType: "text/markdown", Data: []byte("C")},
	})
	require.NoError(t, err)
	require.Len(t, in.userFiles, 3)
	dir := filepath.Dir(in.userFiles[0])
	for i, want := range []struct{ name, data string }{
		{"evil.md", "A"},
		{"attachment.txt", "B"},
		{"c_d.md", "C"},
	} {
		assert.Equal(t, dir, filepath.Dir(in.userFiles[i]), "every file of the message shares its directory")
		assert.Equal(t, want.name, filepath.Base(in.userFiles[i]))
		data, err := os.ReadFile(in.userFiles[i])
		require.NoError(t, err)
		assert.Equal(t, want.data, string(data))
	}
	assert.True(t, strings.HasPrefix(dir, r.agent.dir.Path()), "the files stay in the agent's directory")
}

func TestInputPayload(t *testing.T) {
	t.Parallel()
	plain := clineInput{prompt: "Hi"}.payload("s", sessionModeAct, "")
	assert.Equal(t, map[string]any{"sessionId": "s", "prompt": "Hi", "mode": sessionModeAct}, plain)
	steer := clineInput{prompt: "Also", userImages: []string{"data:image/png;base64,AA"}, userFiles: []string{"/f"}}.payload("s", sessionModePlan, deliverySteer)
	assert.Equal(t, deliverySteer, steer["delivery"])
	assert.Equal(t, map[string]any{"userImages": []string{"data:image/png;base64,AA"}, "userFiles": []string{"/f"}}, steer["attachments"])
}

// A text file that cannot be written fails the message before anything leaves.
func TestBuildInputFailsWhenItCannotWriteTheFile(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	// A file where the directory of the attachments belongs.
	require.NoError(t, os.WriteFile(filepath.Join(r.agent.dir.Path(), attachmentsDir), []byte("x"), 0o600))
	_, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "prepare the attachment directory")
}

// A message of images alone needs no text, and writes no file.
func TestBuildInputTakesImagesAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	in, err := r.agent.buildInput("", []*leapmuxv1.Attachment{
		{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}},
	})
	require.NoError(t, err)
	require.Len(t, in.userImages, 1)
	assert.Empty(t, in.userFiles)
	assert.NoDirExists(t, filepath.Join(r.agent.dir.Path(), attachmentsDir), "no text file, no directory")
}
