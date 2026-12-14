package artifact

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	diagnosticCellMaxBytes  = 1000
	maxMarkdownImageAlt     = 256
	maxMarkdownImageCaption = 500
)

// BrowserMarkdownReport holds a generated self-contained Markdown artifact
// along with its default title and summary metadata.
type BrowserMarkdownReport struct {
	Markdown []byte
	Title    string
	Summary  string
}

// BrowserDiagnosticInput holds the structured browser capture data that
// BuildBrowserDiagnosticReport assembles into a capped self-contained Markdown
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
// BuildBrowserViewportMatrixReport assembles into a capped self-contained
// Markdown document. PageURL must already be a sanitized provenance URL.
type BrowserViewportMatrixInput struct {
	PageTitle string
	PageURL   string
	Shots     []BrowserViewportShot
}

type markdownTableSection struct {
	title   string
	headers []string
	rows    [][]string
}

func (s *markdownTableSection) estimatedBytes() int {
	total := 0
	for _, row := range s.rows {
		for _, cell := range row {
			total += len(cell) + 4
		}
	}
	return total
}

// BuildBrowserDiagnosticReport assembles a self-contained Markdown diagnostic
// report with summary metrics, an optional embedded screenshot, and Console,
// Network, and Activity tables, enforcing MaxArtifactRows,
// MaxArtifactDelimitedCells, and MaxArtifactMarkupBytes.
func BuildBrowserDiagnosticReport(in BrowserDiagnosticInput) (BrowserMarkdownReport, error) {
	return buildBrowserDiagnosticReport(in, contracts.MaxArtifactMarkupBytes)
}

func buildBrowserDiagnosticReport(in BrowserDiagnosticInput, maxBytes int) (BrowserMarkdownReport, error) {
	consoleEntries := in.Console
	networkEntries := in.Network
	activityEntries := in.Activity

	// Cap combined rows/cells to stay strictly within contracts/artifacts.json
	// limits (MaxArtifactRows=2000, MaxArtifactDelimitedCells=20000).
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

	consoleRows := make([][]string, 0, len(consoleEntries))
	for _, entry := range consoleEntries {
		source := stripReportNUL(entry.GetUrl())
		if source != "" && entry.GetLine() > 0 {
			source = fmt.Sprintf("%s:%d", source, entry.GetLine())
		}
		consoleRows = append(consoleRows, []string{
			truncateDiagnosticCell(consoleLevelLabel(entry.GetLevel())),
			truncateDiagnosticCell(formatReportTime(entry.GetTimeUnixMs())),
			truncateDiagnosticCell(entry.GetText()),
			truncateDiagnosticCell(source),
		})
	}

	networkRows := make([][]string, 0, len(networkEntries))
	for _, entry := range networkEntries {
		statusText := "-"
		if entry.GetStatus() > 0 {
			statusText = strconv.Itoa(int(entry.GetStatus()))
		}
		networkRows = append(networkRows, []string{
			truncateDiagnosticCell(statusText),
			truncateDiagnosticCell(entry.GetMethod()),
			truncateDiagnosticCell(entry.GetUrl()),
			truncateDiagnosticCell(entry.GetResourceType()),
			strconv.FormatInt(entry.GetDurationMs(), 10),
			strconv.FormatInt(entry.GetEncodedBytes(), 10),
			truncateDiagnosticCell(entry.GetFailure()),
		})
	}

	activityRows := make([][]string, 0, len(activityEntries))
	for _, entry := range activityEntries {
		actorLabel := "user"
		if id := entry.GetAgentId(); id != "" {
			actorLabel = id
		}
		targetText := strings.TrimSpace(strings.Join([]string{entry.GetRef(), entry.GetElement(), entry.GetOrigin()}, " "))
		activityRows = append(activityRows, []string{
			truncateDiagnosticCell(formatReportTime(entry.GetTimeUnixMs())),
			truncateDiagnosticCell(actorLabel),
			truncateDiagnosticCell(entry.GetVerb()),
			truncateDiagnosticCell(targetText),
			truncateDiagnosticCell(entry.GetResult()),
		})
	}

	tables := []*markdownTableSection{
		{
			title:   "Console",
			headers: []string{"Level", "Time", "Message", "Source"},
			rows:    consoleRows,
		},
		{
			title:   "Network",
			headers: []string{"Status", "Method", "URL", "Type", "Duration (ms)", "Bytes", "Failure"},
			rows:    networkRows,
		},
		{
			title:   "Activity",
			headers: []string{"Time", "Actor", "Command", "Target", "Result"},
			rows:    activityRows,
		},
	}

	title := "Browser diagnostic report"
	if pageTitle := strings.TrimSpace(stripReportNUL(in.PageTitle)); pageTitle != "" {
		title = truncateReportRunes(pageTitle+" · Diagnostic report", contracts.MaxArtifactTitleChars)
	}
	summaryText := fmt.Sprintf("%d console · %d network · %d activity", len(consoleEntries), len(networkEntries), len(activityEntries))
	if sanitizedPageURL != "" {
		summaryText = sanitizedPageURL + " · " + summaryText
	}
	summary := strings.TrimSpace(truncateReportRunes(stripReportNUL(summaryText), contracts.MaxArtifactSummaryChars))

	var (
		shotBytes   []byte
		shotMIME    string
		shotAlt     string
		shotCaption string
	)
	if shot := in.Screenshot; shot != nil && len(shot.GetImage()) > 0 {
		mimeType, err := inspectRaster(shot.GetImage())
		if err != nil {
			return BrowserMarkdownReport{}, fmt.Errorf("diagnostic screenshot: %w", err)
		}
		shotBytes = shot.GetImage()
		shotMIME = mimeType
		alt := "Diagnostic screenshot"
		caption := fmt.Sprintf("Captured %dx%d", shot.GetWidth(), shot.GetHeight())
		if sanitizedPageURL != "" {
			alt = "Diagnostic screenshot of " + sanitizedPageURL
			caption = fmt.Sprintf("Captured at %s (%dx%d)", sanitizedPageURL, shot.GetWidth(), shot.GetHeight())
		}
		shotAlt = truncateReportRunes(alt, maxMarkdownImageAlt)
		shotCaption = truncateReportRunes(caption, maxMarkdownImageCaption)
	}

	trimLargestTable := func() bool {
		var largest *markdownTableSection
		largestBytes := 0
		for _, tbl := range tables {
			if len(tbl.rows) == 0 {
				continue
			}
			if n := tbl.estimatedBytes(); largest == nil || n > largestBytes {
				largest = tbl
				largestBytes = n
			}
		}
		if largest == nil {
			return false
		}
		keep := len(largest.rows) / 2
		largest.rows = largest.rows[len(largest.rows)-keep:]
		return true
	}

	renderDoc := func(includeImage bool) []byte {
		var buf bytes.Buffer
		buf.WriteString("# ")
		buf.WriteString(escapeMarkdownSingleLine(title))
		buf.WriteString("\n\n")
		buf.WriteString(escapeMarkdownSingleLine(summary))
		buf.WriteString("\n\n")

		buf.WriteString("| Metric | Value |\n| --- | --- |\n")
		writeMarkdownTableRow(&buf, []string{"Viewport", vpLabel})
		writeMarkdownTableRow(&buf, []string{"Console errors", strconv.Itoa(errorCount)})
		writeMarkdownTableRow(&buf, []string{"Failed requests", strconv.Itoa(failedCount)})
		writeMarkdownTableRow(&buf, []string{"Actions", strconv.Itoa(len(activityEntries))})
		buf.WriteByte('\n')

		if includeImage && len(shotBytes) > 0 {
			buf.WriteString("## Page screenshot\n\n")
			writeMarkdownDataImage(&buf, shotMIME, shotBytes, shotAlt)
			buf.WriteString("\n\n")
			buf.WriteString(escapeMarkdownSingleLine(shotCaption))
			buf.WriteString("\n\n")
		}

		for _, tbl := range tables {
			writeMarkdownTableSection(&buf, tbl)
		}
		return buf.Bytes()
	}

	// Trim tables before base64-encoding a large screenshot so large captures
	// avoid repeated base64 passes.
	if len(shotBytes) > 0 {
		imgOverhead := base64.StdEncoding.EncodedLen(len(shotBytes)) + len(shotMIME) + len(shotAlt) + len(shotCaption) + 64
		for {
			rawNoImage := renderDoc(false)
			if len(rawNoImage)+imgOverhead <= maxBytes {
				break
			}
			if !trimLargestTable() {
				break
			}
		}
	}

	includeImage := len(shotBytes) > 0
	for {
		raw := renderDoc(includeImage)
		if len(raw) <= maxBytes {
			return BrowserMarkdownReport{Markdown: raw, Title: title, Summary: summary}, nil
		}
		if trimLargestTable() {
			continue
		}
		if includeImage {
			includeImage = false
			continue
		}
		return BrowserMarkdownReport{}, fmt.Errorf("diagnostic report exceeds %d bytes even after trimming", maxBytes)
	}
}

// BuildBrowserViewportMatrixReport assembles a multi-viewport self-contained
// Markdown document, enforces MaxBrowserViewportMatrixCount and
// MaxArtifactMarkupBytes, and returns the Markdown plus default title and
// summary.
func BuildBrowserViewportMatrixReport(in BrowserViewportMatrixInput) (BrowserMarkdownReport, error) {
	return buildBrowserViewportMatrixReport(in, contracts.MaxArtifactMarkupBytes)
}

func buildBrowserViewportMatrixReport(in BrowserViewportMatrixInput, maxBytes int) (BrowserMarkdownReport, error) {
	if len(in.Shots) == 0 {
		return BrowserMarkdownReport{}, invalid("viewport matrix report requires at least one captured viewport")
	}
	if len(in.Shots) > MaxBrowserViewportMatrixCount {
		return BrowserMarkdownReport{}, invalid("viewport matrix report accepts at most %d viewports", MaxBrowserViewportMatrixCount)
	}

	type encodedShot struct {
		heading string
		mime    string
		data    []byte
		alt     string
		caption string
	}

	shots := make([]encodedShot, 0, len(in.Shots))
	sizeLabels := make([]string, 0, len(in.Shots))
	sanitizedURL := stripReportNUL(in.PageURL)
	for i, item := range in.Shots {
		vp := item.Viewport
		shot := item.Shot
		if shot == nil || len(shot.GetImage()) == 0 {
			return BrowserMarkdownReport{}, invalid("viewport %d requires raster screenshot data", i+1)
		}
		mimeType, err := inspectRaster(shot.GetImage())
		if err != nil {
			return BrowserMarkdownReport{}, invalid("viewport %d screenshot: %v", i+1, err)
		}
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
		shots = append(shots, encodedShot{
			heading: fmt.Sprintf("Viewport %s", label),
			mime:    mimeType,
			data:    shot.GetImage(),
			alt:     truncateReportRunes(fmt.Sprintf("Screenshot at %s", label), maxMarkdownImageAlt),
			caption: truncateReportRunes(caption, maxMarkdownImageCaption),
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
	summary := strings.TrimSpace(truncateReportRunes(stripReportNUL(summaryText), contracts.MaxArtifactSummaryChars))

	var buf bytes.Buffer
	buf.WriteString("# ")
	buf.WriteString(escapeMarkdownSingleLine(title))
	buf.WriteString("\n\n")
	buf.WriteString(escapeMarkdownSingleLine(summary))
	buf.WriteString("\n\n")
	for _, s := range shots {
		buf.WriteString("## ")
		buf.WriteString(escapeMarkdownSingleLine(s.heading))
		buf.WriteString("\n\n")
		writeMarkdownDataImage(&buf, s.mime, s.data, s.alt)
		buf.WriteString("\n\n")
		buf.WriteString(escapeMarkdownSingleLine(s.caption))
		buf.WriteString("\n\n")
	}

	raw := buf.Bytes()
	if len(raw) > maxBytes {
		return BrowserMarkdownReport{}, invalid("viewport matrix report exceeds %d bytes", maxBytes)
	}
	return BrowserMarkdownReport{Markdown: raw, Title: title, Summary: summary}, nil
}

func writeMarkdownDataImage(buf *bytes.Buffer, mimeType string, data []byte, alt string) {
	buf.WriteString("![")
	buf.WriteString(escapeMarkdownImageAlt(alt))
	buf.WriteString("](data:")
	buf.WriteString(mimeType)
	buf.WriteString(";base64,")
	buf.WriteString(base64.StdEncoding.EncodeToString(data))
	buf.WriteByte(')')
}

func writeMarkdownTableSection(buf *bytes.Buffer, tbl *markdownTableSection) {
	buf.WriteString("## ")
	buf.WriteString(tbl.title)
	buf.WriteString(" (")
	buf.WriteString(strconv.Itoa(len(tbl.rows)))
	buf.WriteString(")\n\n")
	if len(tbl.rows) == 0 {
		buf.WriteString("No entries.\n\n")
		return
	}
	writeMarkdownTableRow(buf, tbl.headers)
	buf.WriteByte('|')
	for range tbl.headers {
		buf.WriteString(" --- |")
	}
	buf.WriteByte('\n')
	for _, row := range tbl.rows {
		writeMarkdownTableRow(buf, row)
	}
	buf.WriteByte('\n')
}

func writeMarkdownTableRow(buf *bytes.Buffer, cells []string) {
	buf.WriteByte('|')
	for _, cell := range cells {
		buf.WriteByte(' ')
		buf.WriteString(escapeMarkdownTableCell(cell))
		buf.WriteString(" |")
	}
	buf.WriteByte('\n')
}

var (
	markdownSingleLineReplacer = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")
	markdownTableCellReplacer  = strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
		"\\", "\\\\",
		"|", "\\|",
	)
	markdownImageAltReplacer = strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
		"\\", "\\\\",
		"[", "\\[",
		"]", "\\]",
	)
)

func escapeMarkdownSingleLine(s string) string {
	return markdownSingleLineReplacer.Replace(stripReportNUL(s))
}

func escapeMarkdownTableCell(s string) string {
	return markdownTableCellReplacer.Replace(stripReportNUL(s))
}

func escapeMarkdownImageAlt(s string) string {
	return markdownImageAltReplacer.Replace(stripReportNUL(s))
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

func truncateDiagnosticCell(v string) string {
	return validate.TruncateToBytes(stripReportNUL(v), diagnosticCellMaxBytes)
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
