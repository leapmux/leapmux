package artifact

import (
	"bytes"
	"image"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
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

func TestValidateSourceRejectsOversizedDecodedChart(t *testing.T) {
	t.Parallel()
	const shape = "ARTIFACT_CHART_SHAPE_SCATTER"
	const point = `{"x":1}`
	encode := func(seriesCount int) []byte {
		points := point + strings.Repeat(","+point, contracts.MaxArtifactRows-1)
		var series []string
		for i := range seriesCount {
			series = append(series, `{"id":"series-`+strconv.Itoa(i)+`","points":{"points":[`+points+`]}}`)
		}
		return []byte(`{"shape":"` + shape + `","series":[` + strings.Join(series, ",") + `]}`)
	}
	kind := leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART
	source := encode(maxChartSeries)
	require.Less(t, len(source), contracts.MaxArtifactMarkupBytes)
	var decoded leapmuxv1.ArtifactChartSnapshot
	require.NoError(t, protojson.Unmarshal(source, &decoded))
	require.Greater(t, proto.Size(&decoded), contracts.MaxArtifactMarkupBytes)
	_, err := ValidateSource(kind, source, "", "")
	require.ErrorContains(t, err, "decoded chart exceeds")

	doc, err := ValidateSource(kind, encode(maxChartSeries-1), "", "")
	require.NoError(t, err)
	assert.True(t, doc.Inline)
}

func TestValidateSourceDisplaysAnySingleReportBlockInline(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`"markdown":"One paragraph"`,
		`"metric":{"label":"Jobs","value":"0"}`,
		`"mermaid":"graph TD; A --> B"`,
	} {
		source := []byte(`{"version":1,"title":"One block","blocks":[{"id":"one","title":"Block",` + body + `}]}`)
		doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, source, "", "")
		require.NoError(t, err)
		assert.True(t, doc.Inline, "%s", body)
	}
	multiple := []byte(`{"version":1,"title":"Two blocks","blocks":[
		{"id":"first","title":"Notes","markdown":"One paragraph"},
		{"id":"second","title":"Summary","metric":{"label":"Jobs","value":"0"}}
	]}`)
	doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, multiple, "", "")
	require.NoError(t, err)
	assert.False(t, doc.Inline)
}

func TestValidateSourceRejectsOversizedRasterAndUnusableBasename(t *testing.T) {
	t.Parallel()
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, contracts.MaxArtifactRasterDimension+1, 1))))
	_, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, encoded.Bytes(), "image/png", "")
	require.ErrorContains(t, err, "image dimensions")

	for _, name := range []string{"../...", "/", strings.Repeat("a", 256)} {
		_, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, []byte{1}, "", name)
		assert.ErrorContains(t, err, "basename characters")
	}
}

func TestValidateSourceMarkdownDocument(t *testing.T) {
	t.Parallel()
	doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("# Implementation Plan\n\n- Step 1\n- Step 2\n"), "", "plan.md")
	require.NoError(t, err)
	assert.Equal(t, "text/markdown", doc.MediaType)
	assert.Equal(t, "Implementation Plan", doc.Title)
	assert.Equal(t, "plan.md", doc.FileName)
	assert.False(t, doc.Inline)

	frontmatter := []byte("---\ntitle: ignored\n---\n\n# Architecture RFC ##\n\nDetails.\n")
	doc, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, frontmatter, "text/markdown", "rfc.md")
	require.NoError(t, err)
	assert.Equal(t, "Architecture RFC", doc.Title)
	assert.False(t, doc.Inline)

	noHeading, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("Plain notes without a top heading.\n"), "", "notes.md")
	require.NoError(t, err)
	assert.Empty(t, noHeading.Title)

	longTitle := strings.Repeat("가", contracts.MaxArtifactTitleChars+12)
	doc, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("# "+longTitle+"\n\nBody.\n"), "", "long.md")
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("가", contracts.MaxArtifactTitleChars), doc.Title)

	unclosedFrontmatter, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("---\ntitle: open\n# Ignored\n"), "", "fm.md")
	require.NoError(t, err)
	assert.Empty(t, unclosedFrontmatter.Title)

	emptyHeading, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("#   ###\n\nBody.\n"), "", "blank-heading.md")
	require.NoError(t, err)
	assert.Empty(t, emptyHeading.Title)

	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("   \n\t "), "", "empty.md")
	require.ErrorContains(t, err, "visible content")

	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte{0xff, 0xfe}, "", "bad.md")
	require.ErrorContains(t, err, "UTF-8")

	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("# Plan\n"), "text/html", "plan.md")
	require.ErrorContains(t, err, "does not match")
}
