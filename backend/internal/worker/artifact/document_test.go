package artifact

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestValidateSourceUsesVerifiedMedia(t *testing.T) {
	t.Parallel()
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	tests := []struct {
		label             string
		kind              leapmuxv1.ArtifactKind
		input             []byte
		claimed, expected string
		inline            bool
		reason            string
	}{
		{"image", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, encoded.Bytes(), "IMAGE/PNG", "image/png", true, ""},
		{"mismatched image", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, encoded.Bytes(), "image/jpeg", "", false, "does not match"},
		{"incomplete image", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, encoded.Bytes()[:10], "", "", false, "image header"},
		{"binary", leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, []byte{0, 0xff}, "", "application/octet-stream", false, ""},
		{"declared binary", leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, []byte{0, 0xff}, "text/html; charset=utf-8", "text/html", false, ""},
		{"wildcard type", leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, []byte{0, 0xff}, "application/*", "", false, "media type"},
		{"HTML", leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML, []byte("<h1>Report</h1>"), "", "text/html", false, ""},
		{"invalid UTF-8 HTML", leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML, []byte{0xff}, "", "", false, "UTF-8"},
		{"empty binary", leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, nil, "", "", false, "source"},
	}
	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			doc, err := ValidateSource(tc.kind, tc.input, tc.claimed, `..\fixtures\output?.bin`)
			if tc.reason != "" {
				var inputErr *InputError
				require.ErrorAs(t, err, &inputErr)
				require.ErrorContains(t, err, tc.reason)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, doc.MediaType)
			assert.Equal(t, tc.inline, doc.Inline)
			assert.Equal(t, "output_.bin", doc.FileName)
		})
	}
}
