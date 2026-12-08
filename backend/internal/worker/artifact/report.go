package artifact

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/validate"
)

const diagnosticCellMaxBytes = 1000

// BrowserDiagnosticInput holds the structured browser capture data that
// BuildBrowserDiagnosticReport assembles into a capped ArtifactReport JSON
// document. PageURL and every console/network entry URL must already be
// sanitized provenance URLs.
type BrowserDiagnosticInput struct {
	PageTitle  string
	PageURL    string
	Viewport   *leapmuxv1.BrowserViewport
	Screenshot *leapmuxv1.BrowserScreenshotResult
	Console    []*leapmuxv1.BrowserConsoleEntry
	Network    []*leapmuxv1.BrowserNetworkEntry
	Activity   []*leapmuxv1.BrowserActivityEntry
}

// BrowserViewportShot is one captured viewport image inside
// BrowserViewportMatrixInput. PageURL must already be a sanitized provenance URL.
type BrowserViewportShot struct {
	Viewport *leapmuxv1.BrowserViewport
	Shot     *leapmuxv1.BrowserScreenshotResult
	PageURL  string
}

// BrowserViewportMatrixInput holds the structured multi-viewport captures that
// BuildBrowserViewportMatrixReport assembles into a capped ArtifactReport JSON
// document. PageURL must already be a sanitized provenance URL.
type BrowserViewportMatrixInput struct {
	PageTitle string
	PageURL   string
	Shots     []BrowserViewportShot
}

// BuildBrowserDiagnosticReport assembles a self-contained ArtifactReport with
// summary metrics, an optional screenshot, and Console, Network, and Activity
// tables, enforces all report limits (MaxArtifactRows,
// MaxArtifactDelimitedCells, MaxReportImageAlt, MaxReportImageCaption, and
// MaxArtifactMarkupBytes), and returns its protojson encoding.
func BuildBrowserDiagnosticReport(in BrowserDiagnosticInput) ([]byte, error) {
	consoleEntries := in.Console
	networkEntries := in.Network
	activityEntries := in.Activity

	// Cap combined rows/cells to stay strictly within contracts/artifacts.json
	// limits (MaxArtifactRows=2000, MaxArtifactDelimitedCells=20000).
	// Console has 4 cols, Network has 7 cols, Activity has 5 cols.
	const (
		consoleCols  = 4
		networkCols  = 7
		activityCols = 5
	)
	remainingRows := contracts.MaxArtifactRows
	remainingCells := contracts.MaxArtifactDelimitedCells
	capSlice := func(count, cols int) int {
		maxByRows := remainingRows
		maxByCells := remainingCells / cols
		allowed := min(count, maxByRows, maxByCells)
		if allowed < 0 {
			allowed = 0
		}
		remainingRows -= allowed
		remainingCells -= allowed * cols
		return allowed
	}
	if n := capSlice(len(consoleEntries), consoleCols); n < len(consoleEntries) {
		consoleEntries = consoleEntries[len(consoleEntries)-n:]
	}
	if n := capSlice(len(networkEntries), networkCols); n < len(networkEntries) {
		networkEntries = networkEntries[len(networkEntries)-n:]
	}
	if n := capSlice(len(activityEntries), activityCols); n < len(activityEntries) {
		activityEntries = activityEntries[len(activityEntries)-n:]
	}

	sanitizedPageURL := stripReportNUL(in.PageURL)
	vpLabel := "unknown"
	if vp := in.Viewport; vp != nil && vp.GetWidth() > 0 && vp.GetHeight() > 0 {
		vpLabel = fmt.Sprintf("%dx%d", vp.GetWidth(), vp.GetHeight())
	}

	errorCount := 0
	for _, entry := range consoleEntries {
		if entry.GetLevel() == leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR {
			errorCount++
		}
	}
	failedCount := 0
	for _, entry := range networkEntries {
		if entry.GetFailure() != "" || entry.GetStatus() >= 400 {
			failedCount++
		}
	}

	metricDetail := fmt.Sprintf("%d console errors · %d failed requests · %d actions", errorCount, failedCount, len(activityEntries))
	if sanitizedPageURL != "" {
		metricDetail = sanitizedPageURL + " · " + metricDetail
	}
	blocks := []*leapmuxv1.ArtifactReportBlock{
		{
			Id:    "metric-summary",
			Title: "Page snapshot",
			Body: &leapmuxv1.ArtifactReportBlock_Metric{
				Metric: &leapmuxv1.ArtifactReportMetric{
					Label:  "Viewport",
					Value:  vpLabel,
					Detail: metricDetail,
				},
			},
		},
	}

	if shot := in.Screenshot; shot != nil && len(shot.GetImage()) > 0 {
		alt := "Diagnostic screenshot"
		caption := fmt.Sprintf("Captured %dx%d", shot.GetWidth(), shot.GetHeight())
		if sanitizedPageURL != "" {
			alt = "Diagnostic screenshot of " + sanitizedPageURL
			caption = fmt.Sprintf("Captured at %s (%dx%d)", sanitizedPageURL, shot.GetWidth(), shot.GetHeight())
		}
		blocks = append(blocks, &leapmuxv1.ArtifactReportBlock{
			Id:    "screenshot",
			Title: "Page screenshot",
			Body: &leapmuxv1.ArtifactReportBlock_Image{
				Image: &leapmuxv1.ArtifactReportImage{
					Data:    shot.GetImage(),
					Alt:     truncateReportRunes(alt, MaxReportImageAlt),
					Caption: truncateReportRunes(caption, MaxReportImageCaption),
				},
			},
		})
	}

	var (
		tables  []*leapmuxv1.ArtifactReportTable
		filters []*leapmuxv1.ArtifactReportFilter
	)

	consoleRows := make([]*leapmuxv1.ArtifactReportRow, 0, len(consoleEntries))
	for i, entry := range consoleEntries {
		source := stripReportNUL(entry.GetUrl())
		if source != "" && entry.GetLine() > 0 {
			source = fmt.Sprintf("%s:%d", source, entry.GetLine())
		}
		consoleRows = append(consoleRows, &leapmuxv1.ArtifactReportRow{
			Id: fmt.Sprintf("c-%d", i+1),
			Cells: []*leapmuxv1.ArtifactReportCell{
				reportTextCell(consoleLevelLabel(entry.GetLevel())),
				reportTextCell(formatReportTime(entry.GetTimeUnixMs())),
				reportTextCell(entry.GetText()),
				reportTextCell(source),
			},
		})
	}
	tables = append(tables, &leapmuxv1.ArtifactReportTable{
		Id:    "console",
		Title: "Console",
		Columns: []*leapmuxv1.ArtifactReportColumn{
			{Id: "level", Label: "Level"},
			{Id: "time", Label: "Time"},
			{Id: "text", Label: "Message"},
			{Id: "source", Label: "Source"},
		},
		Rows: consoleRows,
	})
	filters = append(filters, &leapmuxv1.ArtifactReportFilter{
		Id:       "console-level",
		Label:    "Console level",
		TableId:  "console",
		ColumnId: "level",
	})
	blocks = append(blocks, &leapmuxv1.ArtifactReportBlock{
		Id:    "block-console",
		Title: "Console",
		Body:  &leapmuxv1.ArtifactReportBlock_TableId{TableId: "console"},
	})

	networkRows := make([]*leapmuxv1.ArtifactReportRow, 0, len(networkEntries))
	for i, entry := range networkEntries {
		statusText := "-"
		if entry.GetStatus() > 0 {
			statusText = strconv.Itoa(int(entry.GetStatus()))
		}
		networkRows = append(networkRows, &leapmuxv1.ArtifactReportRow{
			Id: fmt.Sprintf("n-%d", i+1),
			Cells: []*leapmuxv1.ArtifactReportCell{
				reportTextCell(statusText),
				reportTextCell(entry.GetMethod()),
				reportTextCell(entry.GetUrl()),
				reportTextCell(entry.GetResourceType()),
				reportNumCell(float64(entry.GetDurationMs())),
				reportNumCell(float64(entry.GetEncodedBytes())),
				reportTextCell(entry.GetFailure()),
			},
		})
	}
	tables = append(tables, &leapmuxv1.ArtifactReportTable{
		Id:    "network",
		Title: "Network",
		Columns: []*leapmuxv1.ArtifactReportColumn{
			{Id: "status", Label: "Status"},
			{Id: "method", Label: "Method"},
			{Id: "url", Label: "URL"},
			{Id: "type", Label: "Type"},
			{Id: "duration_ms", Label: "Duration (ms)"},
			{Id: "bytes", Label: "Bytes"},
			{Id: "failure", Label: "Failure"},
		},
		Rows: networkRows,
	})
	filters = append(filters, &leapmuxv1.ArtifactReportFilter{
		Id:       "network-type",
		Label:    "Resource type",
		TableId:  "network",
		ColumnId: "type",
	})
	blocks = append(blocks, &leapmuxv1.ArtifactReportBlock{
		Id:    "block-network",
		Title: "Network",
		Body:  &leapmuxv1.ArtifactReportBlock_TableId{TableId: "network"},
	})

	activityRows := make([]*leapmuxv1.ArtifactReportRow, 0, len(activityEntries))
	for i, entry := range activityEntries {
		actorLabel := "user"
		if id := entry.GetAgentId(); id != "" {
			actorLabel = id
		}
		targetText := strings.TrimSpace(strings.Join([]string{entry.GetRef(), entry.GetElement(), entry.GetOrigin()}, " "))
		activityRows = append(activityRows, &leapmuxv1.ArtifactReportRow{
			Id: fmt.Sprintf("a-%d", i+1),
			Cells: []*leapmuxv1.ArtifactReportCell{
				reportTextCell(formatReportTime(entry.GetTimeUnixMs())),
				reportTextCell(actorLabel),
				reportTextCell(entry.GetVerb()),
				reportTextCell(targetText),
				reportTextCell(entry.GetResult()),
			},
		})
	}
	tables = append(tables, &leapmuxv1.ArtifactReportTable{
		Id:    "activity",
		Title: "Activity",
		Columns: []*leapmuxv1.ArtifactReportColumn{
			{Id: "time", Label: "Time"},
			{Id: "actor", Label: "Actor"},
			{Id: "command", Label: "Command"},
			{Id: "target", Label: "Target"},
			{Id: "result", Label: "Result"},
		},
		Rows: activityRows,
	})
	blocks = append(blocks, &leapmuxv1.ArtifactReportBlock{
		Id:    "block-activity",
		Title: "Activity",
		Body:  &leapmuxv1.ArtifactReportBlock_TableId{TableId: "activity"},
	})

	title := "Browser diagnostic report"
	if pageTitle := strings.TrimSpace(stripReportNUL(in.PageTitle)); pageTitle != "" {
		title = truncateReportRunes(pageTitle+" · Diagnostic report", contracts.MaxArtifactTitleChars)
	}
	summaryText := fmt.Sprintf("%d console · %d network · %d activity", len(consoleEntries), len(networkEntries), len(activityEntries))
	if sanitizedPageURL != "" {
		summaryText = sanitizedPageURL + " · " + summaryText
	}
	summary := truncateReportRunes(stripReportNUL(summaryText), contracts.MaxArtifactSummaryChars)
	report := &leapmuxv1.ArtifactReport{
		Version: SchemaVersion,
		Title:   title,
		Summary: strings.TrimSpace(summary),
		Tables:  tables,
		Filters: filters,
		Blocks:  blocks,
	}
	raw, err := marshalCappedDiagnosticReport(report, contracts.MaxArtifactMarkupBytes)
	if err != nil {
		return nil, fmt.Errorf("marshal diagnostic report: %w", err)
	}
	return raw, nil
}

// BuildBrowserViewportMatrixReport assembles a multi-viewport ArtifactReport,
// enforces MaxReportImageAlt, MaxReportImageCaption, and
// MaxArtifactMarkupBytes, and returns its protojson encoding.
func BuildBrowserViewportMatrixReport(in BrowserViewportMatrixInput) ([]byte, error) {
	return buildBrowserViewportMatrixReport(in, contracts.MaxArtifactMarkupBytes)
}

func buildBrowserViewportMatrixReport(in BrowserViewportMatrixInput, maxBytes int) ([]byte, error) {
	if len(in.Shots) == 0 {
		return nil, invalid("viewport matrix report requires at least one captured viewport")
	}
	if len(in.Shots) > MaxBrowserViewportMatrixCount {
		return nil, invalid("viewport matrix report accepts at most %d viewports", MaxBrowserViewportMatrixCount)
	}
	blocks := make([]*leapmuxv1.ArtifactReportBlock, 0, len(in.Shots))
	sizeLabels := make([]string, 0, len(in.Shots))
	sanitizedURL := stripReportNUL(in.PageURL)
	for i, item := range in.Shots {
		vp := item.Viewport
		shot := item.Shot
		label := fmt.Sprintf("%dx%d", vp.GetWidth(), vp.GetHeight())
		sizeLabels = append(sizeLabels, label)
		shotURL := stripReportNUL(item.PageURL)
		if shotURL == "" {
			shotURL = sanitizedURL
		} else {
			sanitizedURL = shotURL
		}
		caption := fmt.Sprintf("Viewport %s (captured %dx%d)", label, shot.GetWidth(), shot.GetHeight())
		if shotURL != "" {
			caption = fmt.Sprintf("%s · %s", shotURL, caption)
		}
		blocks = append(blocks, &leapmuxv1.ArtifactReportBlock{
			Id:    fmt.Sprintf("viewport-%d", i+1),
			Title: fmt.Sprintf("Viewport %s", label),
			Body: &leapmuxv1.ArtifactReportBlock_Image{
				Image: &leapmuxv1.ArtifactReportImage{
					Data:    shot.GetImage(),
					Alt:     truncateReportRunes(fmt.Sprintf("Screenshot at %s", label), MaxReportImageAlt),
					Caption: truncateReportRunes(caption, MaxReportImageCaption),
				},
			},
		})
	}
	title := "Responsive views"
	if pageTitle := strings.TrimSpace(stripReportNUL(in.PageTitle)); pageTitle != "" {
		title = truncateReportRunes(pageTitle+" · Responsive views", contracts.MaxArtifactTitleChars)
	}
	summaryText := strings.Join(sizeLabels, ", ")
	if sanitizedURL != "" {
		summaryText = fmt.Sprintf("%s (%s)", sanitizedURL, summaryText)
	}
	summary := truncateReportRunes(stripReportNUL(summaryText), contracts.MaxArtifactSummaryChars)
	report := &leapmuxv1.ArtifactReport{
		Version: SchemaVersion,
		Title:   title,
		Summary: strings.TrimSpace(summary),
		Blocks:  blocks,
	}
	raw, err := protojson.Marshal(report)
	if err != nil {
		return nil, fmt.Errorf("marshal viewport matrix report: %w", err)
	}
	if len(raw) > maxBytes {
		return nil, invalid("viewport matrix report exceeds %d bytes", maxBytes)
	}
	return raw, nil
}

func stripReportNUL(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

func truncateReportRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

func consoleLevelLabel(level leapmuxv1.BrowserConsoleLevel) string {
	switch level {
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG:
		return "debug"
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO:
		return "info"
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING:
		return "warning"
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR:
		return "error"
	default:
		return "info"
	}
}

func formatReportTime(unixMs int64) string {
	if unixMs <= 0 {
		return ""
	}
	return time.UnixMilli(unixMs).UTC().Format("15:04:05.000")
}

func reportTextCell(v string) *leapmuxv1.ArtifactReportCell {
	return &leapmuxv1.ArtifactReportCell{Value: &leapmuxv1.ArtifactReportCell_Text{Text: validate.TruncateToBytes(stripReportNUL(v), diagnosticCellMaxBytes)}}
}

func reportNumCell(v float64) *leapmuxv1.ArtifactReportCell {
	return &leapmuxv1.ArtifactReportCell{Value: &leapmuxv1.ArtifactReportCell_Number{Number: v}}
}

func tableEstimatedBytes(t *leapmuxv1.ArtifactReportTable) int {
	total := 0
	for _, row := range t.GetRows() {
		for _, cell := range row.GetCells() {
			total += len(cell.GetText()) + 32
		}
	}
	return total
}

func marshalCappedDiagnosticReport(report *leapmuxv1.ArtifactReport, maxBytes int) ([]byte, error) {
	// Detach embedded image bytes while halving tables so a large screenshot
	// is base64-encoded at most once instead of once per trim iteration.
	var (
		imgBlock    *leapmuxv1.ArtifactReportImage
		savedData   []byte
		imgOverhead int
	)
	for _, blk := range report.GetBlocks() {
		if img := blk.GetImage(); img != nil && len(img.GetData()) > 0 {
			imgBlock = img
			savedData = img.Data
			imgOverhead = base64.StdEncoding.EncodedLen(len(savedData)) + 16
			break
		}
	}
	defer func() {
		if imgBlock != nil && imgBlock.Data == nil {
			imgBlock.Data = savedData
		}
	}()
	trimLargestTable := func() bool {
		var largest *leapmuxv1.ArtifactReportTable
		largestBytes := 0
		for _, tbl := range report.GetTables() {
			if len(tbl.GetRows()) == 0 {
				continue
			}
			if n := tableEstimatedBytes(tbl); largest == nil || n > largestBytes {
				largest = tbl
				largestBytes = n
			}
		}
		if largest == nil {
			return false
		}
		keep := len(largest.Rows) / 2
		largest.Rows = largest.Rows[len(largest.Rows)-keep:]
		return true
	}
	if imgBlock != nil {
		imgBlock.Data = nil
		for {
			rawNoImage, err := protojson.Marshal(report)
			if err != nil {
				return nil, err
			}
			if len(rawNoImage)+imgOverhead <= maxBytes {
				break
			}
			if !trimLargestTable() {
				break
			}
		}
		imgBlock.Data = savedData
	}
	for {
		raw, err := protojson.Marshal(report)
		if err != nil {
			return nil, err
		}
		if len(raw) <= maxBytes {
			return raw, nil
		}
		if trimLargestTable() {
			continue
		}
		// All tables are empty; drop the screenshot block if present.
		droppedImage := false
		for i, blk := range report.Blocks {
			if blk.GetImage() != nil {
				report.Blocks = append(report.Blocks[:i], report.Blocks[i+1:]...)
				imgBlock = nil
				droppedImage = true
				break
			}
		}
		if !droppedImage {
			return nil, fmt.Errorf("diagnostic report exceeds %d bytes even after trimming", maxBytes)
		}
	}
}

// DefaultScreenshotSummary formats the default summary for a published browser
// screenshot from its sanitized URL and pixel dimensions.
func DefaultScreenshotSummary(sanitizedURL string, width, height int32) string {
	sanitizedURL = stripReportNUL(sanitizedURL)
	dims := ""
	if width > 0 && height > 0 {
		dims = fmt.Sprintf("%dx%d", width, height)
	}
	switch {
	case sanitizedURL != "" && dims != "":
		return truncateReportRunes(sanitizedURL+" · "+dims, contracts.MaxArtifactSummaryChars)
	case sanitizedURL != "":
		return truncateReportRunes(sanitizedURL, contracts.MaxArtifactSummaryChars)
	default:
		return dims
	}
}
