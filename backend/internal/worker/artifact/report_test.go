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
	"google.golang.org/protobuf/encoding/protojson"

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
			Text:       fmt.Sprintf("msg-%d %s", i, strings.Repeat("한", 400)),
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
	raw, err := BuildBrowserDiagnosticReport(BrowserDiagnosticInput{
		PageTitle:  "My App\x00",
		PageURL:    longURL,
		Viewport:   &leapmuxv1.BrowserViewport{Width: 1280, Height: 800, DeviceScaleFactor: 1},
		Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: testReportJPEG(t, 40, 30), Width: 40, Height: 30},
		Console:    console,
		Network:    network,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), contracts.MaxArtifactMarkupBytes)

	var report leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &report))
	require.NoError(t, ValidateReport(&report))
	assert.NotContains(t, report.GetTitle(), "\x00")
	for _, blk := range report.GetBlocks() {
		if img := blk.GetImage(); img != nil {
			assert.LessOrEqual(t, utf8.RuneCountInString(img.GetAlt()), MaxReportImageAlt)
			assert.LessOrEqual(t, utf8.RuneCountInString(img.GetCaption()), MaxReportImageCaption)
		}
	}
	for _, tbl := range report.GetTables() {
		for _, row := range tbl.GetRows() {
			for _, cell := range row.GetCells() {
				assert.True(t, utf8.ValidString(cell.GetText()))
				assert.LessOrEqual(t, len(cell.GetText()), diagnosticCellMaxBytes)
			}
		}
	}
}

func TestMarshalCappedDiagnosticReportTrimsTablesThenDropsImage(t *testing.T) {
	t.Parallel()
	rows := make([]*leapmuxv1.ArtifactReportRow, 0, 20)
	for i := range 20 {
		rows = append(rows, &leapmuxv1.ArtifactReportRow{
			Id:    fmt.Sprintf("r-%d", i),
			Cells: []*leapmuxv1.ArtifactReportCell{reportTextCell(strings.Repeat("x", 200))},
		})
	}
	report := &leapmuxv1.ArtifactReport{
		Version: SchemaVersion,
		Title:   "Trimmed",
		Tables: []*leapmuxv1.ArtifactReportTable{
			{Id: "t", Title: "T", Columns: []*leapmuxv1.ArtifactReportColumn{{Id: "c", Label: "C"}}, Rows: rows},
		},
		Blocks: []*leapmuxv1.ArtifactReportBlock{
			{Id: "img", Title: "Shot", Body: &leapmuxv1.ArtifactReportBlock_Image{Image: &leapmuxv1.ArtifactReportImage{Data: bytes.Repeat([]byte{0xFF}, 800), Alt: "a"}}},
			{Id: "tbl", Title: "T", Body: &leapmuxv1.ArtifactReportBlock_TableId{TableId: "t"}},
		},
	}
	raw, err := marshalCappedDiagnosticReport(report, 1000)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), 1000)

	var decoded leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &decoded))
	for _, blk := range decoded.GetBlocks() {
		assert.Nil(t, blk.GetImage(), "oversized image block must be dropped once tables are empty")
	}
}

func TestBuildBrowserViewportMatrixReportValidatesAndEnforcesByteCap(t *testing.T) {
	t.Parallel()
	img := testReportJPEG(t, 64, 48)
	raw, err := BuildBrowserViewportMatrixReport(BrowserViewportMatrixInput{
		PageTitle: "Landing\x00Page",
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

	var report leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &report))
	require.NoError(t, ValidateReport(&report))
	require.Len(t, report.GetBlocks(), 2)
	assert.Equal(t, "LandingPage · Responsive views", report.GetTitle())
	assert.Contains(t, report.GetSummary(), "1440x900, 390x844")

	// Post-marshal MaxArtifactMarkupBytes guard rejects oversized matrix payloads.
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
}
