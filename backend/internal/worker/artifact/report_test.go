package artifact

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func testReportJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 120, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}))
	return buf.Bytes()
}

func TestBuildBrowserDiagnosticReportValidatesAndCapsLimits(t *testing.T) {
	t.Parallel()
	longURL := "https://example.test/" + strings.Repeat("a", 600)
	var console []*leapmuxv1.BrowserConsoleEntry
	for i := range 300 {
		console = append(console, &leapmuxv1.BrowserConsoleEntry{
			Level:      leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
			Text:       fmt.Sprintf("msg-%d | line1\nline2 %s", i, strings.Repeat("한", 400)),
			Url:        longURL,
			Line:       int32(i + 1),
			TimeUnixMs: 1_700_000_000_000,
		})
	}
	var network []*leapmuxv1.BrowserNetworkEntry
	for range 400 {
		network = append(network, &leapmuxv1.BrowserNetworkEntry{
			Status:       500,
			Method:       "GET",
			Url:          longURL,
			ResourceType: "Fetch",
			DurationMs:   15,
			EncodedBytes: 128,
		})
	}
	report, err := BuildBrowserDiagnosticReport(BrowserDiagnosticInput{
		PageTitle:  "My App\n[v2]\x00",
		PageURL:    longURL,
		Viewport:   &leapmuxv1.BrowserViewport{Width: 1280, Height: 800, DeviceScaleFactor: 1},
		Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: testReportJPEG(t, 40, 30), Width: 40, Height: 30},
		Console:    console,
		Network:    network,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(report.Markdown), contracts.MaxArtifactMarkupBytes)
	assert.True(t, utf8.Valid(report.Markdown))
	assert.NotContains(t, report.Title, "\x00")
	assert.Contains(t, report.Summary, "300 console")
	assert.Contains(t, report.Summary, "400 network")

	doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, report.Markdown, "text/markdown", "diagnostic-report.md")
	require.NoError(t, err)
	assert.Equal(t, "text/markdown", doc.MediaType)

	md := string(report.Markdown)
	assert.True(t, strings.HasPrefix(md, "# My App [v2] · Diagnostic report\n"))
	assert.Contains(t, md, "](data:image/jpeg;base64,")
	assert.Contains(t, md, "msg-0 \\| line1 line2")
	assert.Contains(t, md, "## Console (300)")
	assert.Contains(t, md, "## Network (400)")
	assert.Contains(t, md, "## Activity (0)")
}

func TestBuildBrowserDiagnosticReportTrimsTablesThenDropsImage(t *testing.T) {
	t.Parallel()
	var console []*leapmuxv1.BrowserConsoleEntry
	for i := range 20 {
		console = append(console, &leapmuxv1.BrowserConsoleEntry{
			Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
			Text:  fmt.Sprintf("row-%d-%s", i, strings.Repeat("x", 200)),
		})
	}
	shot := testReportJPEG(t, 120, 90)
	// First verify a cap that keeps the shell + empty tables without the image.
	shellOnly, err := buildBrowserDiagnosticReport(BrowserDiagnosticInput{PageTitle: "Trimmed"}, contracts.MaxArtifactMarkupBytes)
	require.NoError(t, err)
	budget := len(shellOnly.Markdown) + 256
	require.Greater(t, len(shellOnly.Markdown)+len(shot), budget)

	report, err := buildBrowserDiagnosticReport(BrowserDiagnosticInput{
		PageTitle:  "Trimmed",
		Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: shot, Width: 120, Height: 90},
		Console:    console,
	}, budget)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(report.Markdown), budget)
	assert.NotContains(t, string(report.Markdown), "](data:", "oversized screenshot must be dropped once tables are empty")
}

func TestBuildBrowserViewportMatrixReportValidatesAndEnforcesByteCap(t *testing.T) {
	t.Parallel()
	img := testReportJPEG(t, 64, 48)
	report, err := BuildBrowserViewportMatrixReport(BrowserViewportMatrixInput{
		PageTitle: "Landing\x00 [Page]",
		PageURL:   "https://example.test/landing",
		Shots: []BrowserViewportShot{
			{
				Viewport: &leapmuxv1.BrowserViewport{Width: 1440, Height: 900, DeviceScaleFactor: 1},
				Shot:     &leapmuxv1.BrowserScreenshotResult{Image: img, Width: 64, Height: 48},
				PageURL:  "https://example.test/landing",
			},
			{
				Viewport: &leapmuxv1.BrowserViewport{Width: 390, Height: 844, DeviceScaleFactor: 2},
				Shot:     &leapmuxv1.BrowserScreenshotResult{Image: img, Width: 64, Height: 48},
				PageURL:  "https://example.test/landing",
			},
		},
	})
	require.NoError(t, err)

	doc, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, report.Markdown, "text/markdown", "viewport-matrix.md")
	require.NoError(t, err)
	assert.Equal(t, "text/markdown", doc.MediaType)
	assert.Equal(t, "Landing [Page] · Responsive views", report.Title)
	assert.Contains(t, report.Summary, "1440x900, 390x844")

	md := string(report.Markdown)
	assert.Equal(t, 2, strings.Count(md, "](data:image/jpeg;base64,"))
	assert.Contains(t, md, "## Viewport 1440x900")
	assert.Contains(t, md, "## Viewport 390x844")

	// Post-render MaxArtifactMarkupBytes guard rejects oversized matrix payloads.
	_, err = buildBrowserViewportMatrixReport(BrowserViewportMatrixInput{
		PageTitle: "Big",
		Shots: []BrowserViewportShot{
			{
				Viewport: &leapmuxv1.BrowserViewport{Width: 1440, Height: 900},
				Shot:     &leapmuxv1.BrowserScreenshotResult{Image: img, Width: 64, Height: 48},
			},
		},
	}, 200)
	var inputErr *InputError
	require.ErrorAs(t, err, &inputErr)
	assert.Contains(t, inputErr.Error(), "exceeds 200 bytes")

	// Empty shots list is rejected.
	_, err = BuildBrowserViewportMatrixReport(BrowserViewportMatrixInput{})
	require.ErrorAs(t, err, &inputErr)

	// Too many viewports, missing image bytes, and corrupt raster bytes are rejected.
	tooMany := make([]BrowserViewportShot, MaxBrowserViewportMatrixCount+1)
	for i := range tooMany {
		tooMany[i] = BrowserViewportShot{
			Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600},
			Shot:     &leapmuxv1.BrowserScreenshotResult{Image: img, Width: 64, Height: 48},
		}
	}
	_, err = BuildBrowserViewportMatrixReport(BrowserViewportMatrixInput{Shots: tooMany})
	require.ErrorAs(t, err, &inputErr)

	_, err = BuildBrowserViewportMatrixReport(BrowserViewportMatrixInput{
		Shots: []BrowserViewportShot{{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600}}},
	})
	require.ErrorAs(t, err, &inputErr)

	_, err = BuildBrowserViewportMatrixReport(BrowserViewportMatrixInput{
		Shots: []BrowserViewportShot{{
			Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600},
			Shot:     &leapmuxv1.BrowserScreenshotResult{Image: []byte("not-a-raster")},
		}},
	})
	require.ErrorAs(t, err, &inputErr)
}

func TestBuildBrowserDiagnosticReportEmptyEscapingAndErrors(t *testing.T) {
	t.Parallel()
	empty, err := BuildBrowserDiagnosticReport(BrowserDiagnosticInput{})
	require.NoError(t, err)
	assert.Equal(t, "Browser diagnostic report", empty.Title)
	assert.Equal(t, "0 console · 0 network · 0 activity", empty.Summary)
	emptyMD := string(empty.Markdown)
	assert.Contains(t, emptyMD, "| Viewport | unknown |")
	assert.Equal(t, 3, strings.Count(emptyMD, "No entries."))
	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, empty.Markdown, "text/markdown", "diagnostic-report.md")
	require.NoError(t, err)

	// Escape backslashes, pipes, newlines, and image alt brackets.
	escaped, err := BuildBrowserDiagnosticReport(BrowserDiagnosticInput{
		PageURL:    "https://example.test/[a]\\b",
		Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: testReportJPEG(t, 20, 20), Width: 20, Height: 20},
		Console: []*leapmuxv1.BrowserConsoleEntry{{
			Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING,
			Text:  `path\to|col` + "\r\nnext",
		}},
	})
	require.NoError(t, err)
	escapedMD := string(escaped.Markdown)
	assert.Contains(t, escapedMD, `![Diagnostic screenshot of https://example.test/\[a\]\\b](data:image/jpeg;base64,`)
	assert.Contains(t, escapedMD, `| path\\to\|col next |`)

	// Corrupt screenshot bytes fail cleanly.
	_, err = BuildBrowserDiagnosticReport(BrowserDiagnosticInput{
		Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: []byte("not-a-raster")},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "diagnostic screenshot:")

	// Impossible byte cap fails after dropping tables and screenshot.
	_, err = buildBrowserDiagnosticReport(BrowserDiagnosticInput{PageTitle: "Tiny"}, 16)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds 16 bytes")
}
