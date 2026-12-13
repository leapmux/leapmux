package cline

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestValidateAttachment(t *testing.T) {
	t.Parallel()
	agenttest.CheckPDFPolicy(t, validateAttachment)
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
		assert.True(t, strings.HasPrefix(in.userFiles[i], uploadsDir(r)+string(filepath.Separator)), "the files go to the uploads of the LeapMux directory")
	}
	assert.Equal(t, filepath.Dir(in.userFiles[0]), filepath.Dir(in.userFiles[1]), "one message has one directory")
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
	assert.True(t, strings.HasPrefix(dir, uploadsDir(r)+string(filepath.Separator)), "the files stay in the agent's upload directory")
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
	// A file where the uploads directory belongs.
	require.NoError(t, os.MkdirAll(filepath.Join(r.agent.opts.WorkingDir, ".leapmux"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(r.agent.opts.WorkingDir, ".leapmux", "uploads"), []byte("x"), 0o600))
	_, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "prepare the attachment directory")
}

// A working directory that someone deleted fails the message, and the worker
// creates no directory in its place.
func TestBuildInputFailsForAMissingWorkingDirectory(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "deleted")
	r := newRig(t, func(c *rigConfig) {
		c.noSession = true
		c.opts.WorkingDir = missing
	})
	_, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "prepare the attachment directory")
	assert.Contains(t, err.Error(), strconv.Quote(missing))
	assert.NoDirExists(t, missing)
}

// The uploads go to the LeapMux directory at the Git toplevel, also when the
// agent works in a subdirectory of the repository.
func TestBuildInputWritesIntoTheRepositoryRoot(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "pkg", "inner")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	r := newRig(t, func(c *rigConfig) {
		c.noSession = true
		c.opts.WorkingDir = sub
	})
	in, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}})
	require.NoError(t, err)
	require.Len(t, in.userFiles, 1)
	want := filepath.Join(repo, ".leapmux", "uploads", r.agent.AgentID()) + string(filepath.Separator)
	assert.True(t, strings.HasPrefix(in.userFiles[0], want), "%s is under %s", in.userFiles[0], want)
	assert.NoDirExists(t, filepath.Join(sub, ".leapmux"))
}

// The files of an earlier message survive a later agent with the same ID, as
// after a restart of the Worker: a counter that restarts at 1 would overwrite
// them.
func TestBuildInputKeepsEarlierMessagesAfterARestart(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	var prompts []string
	attach := func(data string) string {
		r := newRig(t, func(c *rigConfig) {
			c.noSession = true
			c.opts.WorkingDir = workDir
		})
		in, err := r.agent.buildInput("", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte(data)}, agenttest.PDFAttachment()})
		prompts = append(prompts, in.prompt)
		require.NoError(t, err)
		require.Len(t, in.userFiles, 1)
		return in.userFiles[0]
	}
	first := attach("before the restart")
	second := attach("after the restart")
	require.Len(t, prompts, 2)
	assert.NotEqual(t, prompts[0], prompts[1])
	for _, text := range prompts {
		require.NoError(t, agenttest.CheckPDFPrompt(workDir, text))
	}
	assert.NotEqual(t, first, second)
	for path, want := range map[string]string{first: "before the restart", second: "after the restart"} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
	}
}

// The directory of one message starts with the UTC time of the message, so
// the names sort in time order whatever the time zone of the Worker.
func TestBuildInputNamesTheDirectoryAfterTheUTCTime(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	before := time.Now().UTC().Truncate(time.Second)
	in, err := r.agent.buildInput("", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}})
	require.NoError(t, err)
	after := time.Now().UTC()
	require.Len(t, in.userFiles, 1)

	name := filepath.Base(filepath.Dir(in.userFiles[0]))
	stamp, random, found := strings.Cut(name, "-")
	require.True(t, found, "%q holds a time and a random part", name)
	assert.NotEmpty(t, random, "%q ends with a random part", name)
	at, err := time.Parse(uploadDirTimeLayout, stamp)
	require.NoError(t, err, "%q starts with the time", name)
	assert.False(t, at.Before(before) || at.After(after), "%s is not between %s and %s", at, before, after)
}

// The conversation refers to an attached file after the agent stops. The stop
// removes the agent's private directory, and keeps the attachments.
func TestStopKeepsTheAttachedFiles(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	in, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}, agenttest.PDFAttachment()})
	require.NoError(t, err)
	require.Len(t, in.userFiles, 1)
	private := r.agent.dir.Path()

	r.agent.Stop()
	require.NoError(t, agenttest.CheckPDFPrompt(r.agent.opts.WorkingDir, in.prompt))

	assert.NoDirExists(t, private, "the stop removes the agent's private directory")
	data, err := os.ReadFile(in.userFiles[0])
	require.NoError(t, err, "the stop keeps the attached file")
	assert.Equal(t, "A", string(data))
}

func TestBuildInputLeavesNoTextUploadsWhenPDFWriteFails(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.noSession = true })
	// Block .leapmux/uploads/pdfs with a regular file so plan.Write() fails.
	uploads := filepath.Join(r.agent.opts.WorkingDir, ".leapmux", "uploads")
	require.NoError(t, os.MkdirAll(uploads, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(uploads, "pdfs"), []byte("blocker"), 0o600))

	_, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{
		{Filename: "note.txt", MimeType: "text/plain", Data: []byte("hello")},
		agenttest.PDFAttachment(),
	})
	require.Error(t, err)
	assert.NoDirExists(t, uploadsDir(r), "a failed PDF write must not leave orphaned text uploads")
}

// uploadsDir is the directory that holds the attachments of the rig's agent.
func uploadsDir(r *rig) string {
	return filepath.Join(r.agent.opts.WorkingDir, ".leapmux", "uploads", r.agent.AgentID())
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
	assert.NoDirExists(t, filepath.Join(r.agent.opts.WorkingDir, ".leapmux"), "no text file, no directory")
}

func TestBuildInputRejectsSymlinkedUploadsDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, ".leapmux")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	r := newRig(t, func(c *rigConfig) {
		c.noSession = true
		c.opts.WorkingDir = dir
	})
	_, err := r.agent.buildInput("Read.", []*leapmuxv1.Attachment{{Filename: "a.md", MimeType: "text/markdown", Data: []byte("A")}})
	require.ErrorContains(t, err, "prepare the attachment directory")
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, entries, "symlinked .leapmux must receive no uploaded files")
}
