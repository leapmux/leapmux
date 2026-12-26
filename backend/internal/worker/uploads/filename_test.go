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
