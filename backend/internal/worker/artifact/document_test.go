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
	encodeChart := func(seriesCount int) string {
		points := point + strings.Repeat(","+point, contracts.MaxArtifactRows-1)
		var series []string
		for i := range seriesCount {
			series = append(series, `{"id":"series-`+strconv.Itoa(i)+`","points":{"points":[`+points+`]}}`)
		}
		return `{"shape":"` + shape + `","series":[` + strings.Join(series, ",") + `]}`
	}
	// A 24-series scatter chart stays valid under the 10 MiB decoded limit.
	chartSource := []byte(encodeChart(maxChartSeries))
	doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART, chartSource, "", "")
	require.NoError(t, err)
	assert.True(t, doc.Inline)

	// Repeat compact chart snapshots inside a single report so the JSON stays
	// under MaxArtifactMarkupBytes while the decoded protobuf size exceeds it.
	snapshot := encodeChart(maxChartSeries)
	var blocks []string
	for i := range 22 {
		blocks = append(blocks, `{"id":"b-`+strconv.Itoa(i)+`","title":"Chart","chart":{"snapshot":`+snapshot+`}}`)
	}
	reportSource := []byte(`{"version":1,"title":"Dense report","blocks":[` + strings.Join(blocks, ",") + `]}`)
	require.LessOrEqual(t, len(reportSource), contracts.MaxArtifactMarkupBytes)
	var decoded leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(reportSource, &decoded))
	require.Greater(t, proto.Size(&decoded), contracts.MaxArtifactMarkupBytes)
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, reportSource, "", "")
	require.ErrorContains(t, err, "decoded report exceeds")
}

func TestValidateSourceSVGAndPDF(t *testing.T) {
	t.Parallel()
	validSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>`)
	doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, validSVG, "", "diagram.svg")
	require.NoError(t, err)
	assert.Equal(t, "image/svg+xml", doc.MediaType)
	assert.True(t, doc.Inline)
	assert.Equal(t, "diagram.svg", doc.FileName)

	// Missing xmlns rejected with clear error.
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, []byte(`<svg viewBox="0 0 10 10"></svg>`), "", "")
	require.ErrorContains(t, err, `xmlns="http://www.w3.org/2000/svg"`)

	// Trailing second root / malformed XML rejected.
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, append(append([]byte(nil), validSVG...), []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)...), "", "")
	require.ErrorContains(t, err, "single root")
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, append(append([]byte(nil), validSVG...), []byte(`<broken`)...), "", "")
	require.ErrorContains(t, err, "invalid SVG XML")
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, []byte(`<html></html>`), "", "")
	require.ErrorContains(t, err, "root element must be <svg>")

	// Valid PDF (at offset 0 and with leading offset < 1024).
	validPDF := []byte("%PDF-1.7\n%binary\x80\xff\n%%EOF\n")
	doc, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, validPDF, "", "paper.pdf")
	require.NoError(t, err)
	assert.Equal(t, "application/pdf", doc.MediaType)
	assert.False(t, doc.Inline)

	offsetPDF := append(bytes.Repeat([]byte(" "), 512), validPDF...)
	doc, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, offsetPDF, "application/pdf", "")
	require.NoError(t, err)
	assert.Equal(t, "application/pdf", doc.MediaType)

	// Non-PDF bytes rejected (and header past 1024 bytes rejected).
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, []byte("not a pdf"), "", "")
	require.ErrorContains(t, err, "%PDF-")
	latePDF := append(bytes.Repeat([]byte(" "), 1024), validPDF...)
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, latePDF, "", "")
	require.ErrorContains(t, err, "%PDF-")

	// Exact 10 MiB passes, 10 MiB + 1 fails.
	exactLimit := make([]byte, contracts.MaxArtifactSourceBytes)
	copy(exactLimit, validPDF)
	doc, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, exactLimit, "", "")
	require.NoError(t, err)
	assert.Equal(t, "application/pdf", doc.MediaType)

	overLimit := make([]byte, contracts.MaxArtifactSourceBytes+1)
	copy(overLimit, validPDF)
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, overLimit, "", "")
	require.ErrorContains(t, err, "artifact source must have between")
}

func TestInferKindFromPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		want leapmuxv1.ArtifactKind
		ok   bool
	}{
		{"notes.md", leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, true},
		{"docs/SPEC.MARKDOWN", leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, true},
		{"report.html", leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML, true},
		{"index.HTM", leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML, true},
		{"diagram.svg", leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, true},
		{"paper.PDF", leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, true},
		{"metrics.csv", leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, true},
		{"table.TSV", leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV, true},
		{"flow.mmd", leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, true},
		{"arch.MERMAID", leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, true},
		{"shot.png", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, true},
		{"photo.JPG", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, true},
		{"photo.jpeg", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, true},
		{"anim.gif", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, true},
		{"img.webp", leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, true},
		{"C:\\dir\\chart.SVG", leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, true},
		{"archive.bin", leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, false},
		{"README", leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, false},
	}
	for _, tc := range cases {
		got, ok := InferKindFromPath(tc.path)
		assert.Equal(t, tc.ok, ok, tc.path)
		assert.Equal(t, tc.want, got, tc.path)
	}
}

func TestInferValidatedKind(t *testing.T) {
	t.Parallel()

	kind, doc := InferValidatedKind("metrics.csv", []byte("a,b\n1,2\n"), "custom.csv")
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, kind)
	require.NotNil(t, doc)
	assert.Equal(t, "text/csv", doc.MediaType)
	assert.Equal(t, "custom.csv", doc.FileName)

	// Invalid bytes for an inferred extension fall back to BINARY with nil Document.
	kind, doc = InferValidatedKind("corrupt.csv", []byte{0xff, 0xfe, 0x00, 0x01}, "corrupt.csv")
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, kind)
	assert.Nil(t, doc)

	// Unknown extension falls back to BINARY with nil Document.
	kind, doc = InferValidatedKind("archive.bin", []byte("plain"), "archive.bin")
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, kind)
	assert.Nil(t, doc)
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
