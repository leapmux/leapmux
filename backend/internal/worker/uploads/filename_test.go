package uploads

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// textName names one text attachment.
func textName(filename string, taken map[string]bool) string {
	return FileNameForAttachment(filename, "text/plain", contracts.AttachmentMediaKindText, taken)
}

// Linux limits a file name to 255 bytes, and one Hangul or CJK character takes
// three of them, so a name that macOS or Windows accepts can be too long here.
func TestFileNameForAttachmentFitsTheFileNameLimit(t *testing.T) {
	t.Parallel()
	const png = contracts.AttachmentMediaImageMIMEPng
	for _, tc := range []struct {
		name      string
		filename  string
		mimeType  string
		kind      contracts.AttachmentMediaKind
		extension string
	}{
		{"decomposed Hangul", strings.Repeat("\u1112\u1161\u11ab", 40) + ".txt", "text/plain", contracts.AttachmentMediaKindText, ".txt"},
		{"composed Hangul", strings.Repeat("\ud55c", 90) + ".pdf", contracts.AttachmentMediaDocumentMIMEPdf, contracts.AttachmentMediaKindPdf, ".pdf"},
		{"an image that gets its extension", strings.Repeat("s", 253), png, contracts.AttachmentMediaKindImage, ".png"},
		{"a title that holds a dot", "1. " + strings.Repeat("title ", 100), "text/plain", contracts.AttachmentMediaKindText, ""},
		{"the longest name that the queue accepts", strings.Repeat("n", 1020) + ".log", "text/plain", contracts.AttachmentMediaKindText, ".log"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			taken := map[string]bool{}
			first := FileNameForAttachment(tc.filename, tc.mimeType, tc.kind, taken)
			second := FileNameForAttachment(tc.filename, tc.mimeType, tc.kind, taken)
			assert.NotEqual(t, first, second, "two files of one batch need two names")
			for _, leaf := range []string{first, second} {
				assert.NotEmpty(t, leaf)
				assert.LessOrEqual(t, len(leaf), 255)
				assert.True(t, utf8.ValidString(leaf), "the cut must not split a character: %q", leaf)
				assert.True(t, strings.HasSuffix(leaf, tc.extension), "%q keeps the extension %q", leaf, tc.extension)
			}

			batch, err := PlanBatch(t.TempDir(), []File{{Leaf: first, Data: []byte("1")}, {Leaf: second, Data: []byte("2")}})
			require.NoError(t, err)
			require.NoError(t, batch.Write())
		})
	}
}

// macOS treats the composed and the decomposed form of a name as one file.
func TestFileNameForAttachmentTreatsNormalizationFormsAsOneName(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{}
	assert.Equal(t, "\u00e9.txt", textName("\u00e9.txt", taken))
	assert.Equal(t, "e\u0301-2.txt", textName("e\u0301.txt", taken))
}

func TestFileNameForAttachmentPrefixesEveryReservedDeviceName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"CON", "nul.txt", "CONIN$", "CONOUT$.txt", "COM0", "LPT0.txt", "COM\u00b9.txt", "aux .log"} {
		assert.Equal(t, "_"+name, textName(name, map[string]bool{}))
	}
	assert.Equal(t, "console.txt", textName("console.txt", map[string]bool{}))
}

func TestFileNameForAttachmentStaysInsideAndUnique(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{}
	assert.Equal(t, "notes.md", textName("notes.md", taken))
	assert.Equal(t, "notes-2.md", textName("notes.md", taken))
	assert.Equal(t, "notes-3.md", textName("dir/notes.md", taken))
	assert.Equal(t, "passwd", textName("../../etc/passwd", taken), "a path cannot leave the directory")
	assert.Equal(t, "evil.txt", textName(`..\..\evil.txt`, taken))
	assert.Equal(t, "attachment.txt", textName("", taken))
	assert.Equal(t, "attachment-2.txt", textName("..", taken))
	assert.Equal(t, ".gitignore", textName(".gitignore", taken), "a dot file keeps its name")
	taken = map[string]bool{"a-2.txt": true}
	assert.Equal(t, "a.txt", textName("a.txt", taken))
	assert.Equal(t, "a-3.txt", textName("a.txt", taken), "a number another file took is skipped")
}

// A drive prefix, a Windows stream name, and a control character never reach
// the file system or break the line that states the name.
func TestFileNameForAttachmentReplacesColonsAndControlCharacters(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{}
	assert.Equal(t, "C_evil.txt", textName("C:evil.txt", taken))
	assert.Equal(t, "evil.txt", textName(`C:\Users\me\evil.txt`, taken))
	assert.Equal(t, "file.txt_stream", textName("file.txt:stream", taken))
	assert.Equal(t, "two_lines.png", textName("two\nlines.png", taken))
	assert.Equal(t, "tab_and_bell_.png", textName("tab\tand\abell\x7f.png", taken))
}

func TestFileNameForAttachmentDeduplicatesCaseInsensitively(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{}
	assert.Equal(t, "Notes.md", textName("Notes.md", taken))
	assert.Equal(t, "notes-2.md", textName("notes.md", taken))
	assert.Equal(t, "NOTES-3.md", textName("NOTES.md", taken))
}

func TestFileNameForAttachmentSanitizesWindowsIllegalNames(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{}
	assert.Equal(t, "a_b_c_d_e_f.txt", textName(`a<b>c"d|e?f.txt`, taken))
	assert.Equal(t, "star_.txt", textName("star*.txt", taken))
	assert.Equal(t, "trailing", textName("trailing. . ", taken))
	assert.Equal(t, "attachment.txt", textName("...", taken))
	assert.Equal(t, "attachment-2.txt", textName("   ", taken))
	assert.Equal(t, "_CON", textName("CON", taken))
	assert.Equal(t, "_nul.txt", textName("nul.txt", taken))
	assert.Equal(t, "_Com1.tar.gz", textName("Com1.tar.gz", taken))
	assert.Equal(t, "_LPT9", textName("LPT9", taken))
	assert.Equal(t, "console.txt", textName("console.txt", taken))
}

// An agent's file reader decides by the extension whether a file is an image.
// So each type that the Worker classifies as an image has an extension in
// imageExtensions, and each of those extensions reads back as that type. A new
// image type without an extension would give a nameless image a file that no
// agent reads as an image.
func TestImageExtensionsCoverEveryImageType(t *testing.T) {
	t.Parallel()
	candidates := []string{
		contracts.AttachmentMediaImageMIMEPng,
		contracts.AttachmentMediaImageMIMEJpeg,
		contracts.AttachmentMediaImageMIMEGif,
		contracts.AttachmentMediaImageMIMEWebp,
		"image/avif",
		"image/bmp",
		"image/heic",
		"image/heif",
		"image/apng",
		"image/tiff",
		"image/x-icon",
		"image/svg+xml",
	}
	imageTypes := 0
	for _, mimeType := range candidates {
		classified := agent.ClassifyAttachments([]*leapmuxv1.Attachment{{Filename: "shot", MimeType: mimeType, Data: []byte{0x89}}})
		require.Len(t, classified, 1)
		if classified[0].Kind != contracts.AttachmentMediaKindImage {
			assert.NotContains(t, imageExtensions, mimeType, "%s is no image type, so it needs no extension", mimeType)
			continue
		}
		imageTypes++
		extensions := imageExtensions[mimeType]
		require.NotEmpty(t, extensions, "the image type %s has no file extension", mimeType)

		name := FileNameForAttachment("shot", mimeType, classified[0].Kind, map[string]bool{})
		assert.Equal(t, "shot"+extensions[0], name, "a name without an extension takes the first one of %s", mimeType)

		for _, extension := range extensions {
			byName := agent.ClassifyAttachments([]*leapmuxv1.Attachment{{Filename: "shot" + extension, Data: []byte{0x89}}})
			require.Len(t, byName, 1)
			assert.Equal(t, mimeType, byName[0].MIMEType, "the extension %s reads back as %s", extension, mimeType)
			assert.Equal(t, extension, filepath.Ext("shot"+extension))
		}
	}
	assert.Len(t, imageExtensions, imageTypes, "every entry belongs to a type that the Worker classifies as an image")
}
