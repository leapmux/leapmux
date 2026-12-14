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
// along with its summary metadata.
type BrowserMarkdownReport struct {
	Markdown []byte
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
	title       string
	headerBlock string
	rows        []string
	totalRows   int
	rowsBytes   int
}

func newMarkdownTableSection(title string, headers []string, rawRows [][]string) *markdownTableSection {
	var hdr bytes.Buffer
	writeMarkdownTableRow(&hdr, headers)
	hdr.WriteByte('|')
	for range headers {
		hdr.WriteString(" --- |")
	}
	hdr.WriteByte('\n')

	rendered := make([]string, 0, len(rawRows))
	total := 0
	var rowBuf bytes.Buffer
	for _, row := range rawRows {
		rowBuf.Reset()
		writeMarkdownTableRow(&rowBuf, row)
		line := rowBuf.String()
		rendered = append(rendered, line)
		total += len(line)
	}
	return &markdownTableSection{
		title:       title,
		headerBlock: hdr.String(),
		rows:        rendered,
		totalRows:   len(rendered),
		rowsBytes:   total,
	}
}

func (s *markdownTableSection) countLabel() string {
	if len(s.rows) < s.totalRows {
		return fmt.Sprintf("%d of %d", len(s.rows), s.totalRows)
	}
	return strconv.Itoa(len(s.rows))
}

func (s *markdownTableSection) omittedBody() string {
	return fmt.Sprintf("%d entries omitted to fit size limit.\n\n", s.totalRows)
}

func (s *markdownTableSection) exactBytes() int {
	// "## <title> (<count>)\n\n"
	n := len("## ") + len(s.title) + len(" (") + len(s.countLabel()) + len(")\n\n")
	if len(s.rows) == 0 {
		if s.totalRows > 0 {
			return n + len(s.omittedBody())
		}
		return n + len("No entries.\n\n")
	}
	// headerBlock + rows + "\n"
	return n + len(s.headerBlock) + s.rowsBytes + 1
}

type markdownImageSection struct {
	heading string
	mime    string
	data    []byte
	alt     string
	caption string
}

func newMarkdownImageSection(heading, mime string, data []byte, alt, caption string) markdownImageSection {
	return markdownImageSection{
		heading: escapeMarkdownInline(heading),
		mime:    mime,
		data:    data,
		alt:     escapeMarkdownImageAlt(alt),
		caption: escapeMarkdownInline(caption),
	}
}

func (s markdownImageSection) exactBytes() int {
	// "## <heading>\n\n![<alt>](data:<mime>;base64,<b64>)\n\n<caption>\n\n"
	return len("## ") + len(s.heading) + len("\n\n![") + len(s.alt) +
		len("](data:") + len(s.mime) + len(";base64,") +
		base64.StdEncoding.EncodedLen(len(s.data)) +
		len(")\n\n") + len(s.caption) + len("\n\n")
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
		newMarkdownTableSection("Console", []string{"Level", "Time", "Message", "Source"}, consoleRows),
		newMarkdownTableSection("Network", []string{"Status", "Method", "URL", "Type", "Duration (ms)", "Bytes", "Failure"}, networkRows),
		newMarkdownTableSection("Activity", []string{"Time", "Actor", "Command", "Target", "Result"}, activityRows),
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
		shotSection markdownImageSection
		hasImage    bool
	)
	if shot := in.Screenshot; shot != nil && len(shot.GetImage()) > 0 {
		mimeType, err := inspectRaster(shot.GetImage())
		if err != nil {
			return BrowserMarkdownReport{}, fmt.Errorf("diagnostic screenshot: %w", err)
		}
		alt := "Diagnostic screenshot"
		caption := fmt.Sprintf("Captured %dx%d", shot.GetWidth(), shot.GetHeight())
		if sanitizedPageURL != "" {
			alt = "Diagnostic screenshot of " + sanitizedPageURL
			caption = fmt.Sprintf("Captured at %s (%dx%d)", sanitizedPageURL, shot.GetWidth(), shot.GetHeight())
		}
		shotSection = newMarkdownImageSection(
			"Page screenshot",
			mimeType,
			shot.GetImage(),
			truncateReportRunes(alt, maxMarkdownImageAlt),
			truncateReportRunes(caption, maxMarkdownImageCaption),
		)
		hasImage = true
	}

	var prefix bytes.Buffer
	writeMarkdownReportHeader(&prefix, escapeMarkdownInline(title), escapeMarkdownInline(summary))
	prefix.WriteString("| Metric | Value |\n| --- | --- |\n")
	writeMarkdownTableRow(&prefix, []string{"Viewport", vpLabel})
	writeMarkdownTableRow(&prefix, []string{"Console errors", strconv.Itoa(errorCount)})
	writeMarkdownTableRow(&prefix, []string{"Failed requests", strconv.Itoa(failedCount)})
	writeMarkdownTableRow(&prefix, []string{"Actions", strconv.Itoa(len(activityEntries))})
	prefix.WriteByte('\n')

	trimLargestTable := func() bool {
		var largest *markdownTableSection
		for _, tbl := range tables {
			if len(tbl.rows) == 0 {
				continue
			}
			if largest == nil || tbl.rowsBytes > largest.rowsBytes {
				largest = tbl
			}
		}
		if largest == nil {
			return false
		}
		keep := len(largest.rows) / 2
		drop := len(largest.rows) - keep
		for _, row := range largest.rows[:drop] {
			largest.rowsBytes -= len(row)
		}
		largest.rows = largest.rows[drop:]
		return true
	}

	includeImage := hasImage
	totalBytes := 0
	for {
		totalBytes = prefix.Len()
		if includeImage {
			totalBytes += shotSection.exactBytes()
		}
		for _, tbl := range tables {
			totalBytes += tbl.exactBytes()
		}
		if totalBytes <= maxBytes {
			break
		}
		if trimLargestTable() {
			continue
		}
		if includeImage {
			includeImage = false
			continue
		}
		return BrowserMarkdownReport{}, invalid("diagnostic report exceeds %d bytes even after trimming", maxBytes)
	}

	var buf bytes.Buffer
	buf.Grow(totalBytes)
	buf.Write(prefix.Bytes())
	if includeImage {
		writeMarkdownImageSection(&buf, shotSection)
	}
	for _, tbl := range tables {
		writeMarkdownTableSection(&buf, tbl)
	}
	return BrowserMarkdownReport{Markdown: buf.Bytes(), Summary: summary}, nil
}

// BuildBrowserViewportMatrixReport assembles a multi-viewport self-contained
// Markdown document, enforces MaxBrowserViewportMatrixCount and
// MaxArtifactMarkupBytes, and returns the Markdown plus summary metadata.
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

	shots := make([]markdownImageSection, 0, len(in.Shots))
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
		shots = append(shots, newMarkdownImageSection(
			fmt.Sprintf("Viewport %s", label),
			mimeType,
			shot.GetImage(),
			truncateReportRunes(fmt.Sprintf("Screenshot at %s", label), maxMarkdownImageAlt),
			truncateReportRunes(caption, maxMarkdownImageCaption),
		))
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

	escapedTitle := escapeMarkdownInline(title)
	escapedSummary := escapeMarkdownInline(summary)
	totalBytes := markdownReportHeaderBytes(escapedTitle, escapedSummary)
	for _, s := range shots {
		totalBytes += s.exactBytes()
	}
	if totalBytes > maxBytes {
		return BrowserMarkdownReport{}, invalid("viewport matrix report exceeds %d bytes", maxBytes)
	}

	var buf bytes.Buffer
	buf.Grow(totalBytes)
	writeMarkdownReportHeader(&buf, escapedTitle, escapedSummary)
	for _, s := range shots {
		writeMarkdownImageSection(&buf, s)
	}
	return BrowserMarkdownReport{Markdown: buf.Bytes(), Summary: summary}, nil
}

func markdownReportHeaderBytes(escapedTitle, escapedSummary string) int {
	return len("# ") + len(escapedTitle) + len("\n\n") + len(escapedSummary) + len("\n\n")
}

func writeMarkdownReportHeader(buf *bytes.Buffer, escapedTitle, escapedSummary string) {
	buf.WriteString("# ")
	buf.WriteString(escapedTitle)
	buf.WriteString("\n\n")
	buf.WriteString(escapedSummary)
	buf.WriteString("\n\n")
}

func writeMarkdownImageSection(buf *bytes.Buffer, section markdownImageSection) {
	buf.WriteString("## ")
	buf.WriteString(section.heading)
	buf.WriteString("\n\n![")
	buf.WriteString(section.alt)
	buf.WriteString("](data:")
	buf.WriteString(section.mime)
	buf.WriteString(";base64,")
	enc := base64.NewEncoder(base64.StdEncoding, buf)
	_, _ = enc.Write(section.data)
	_ = enc.Close()
	buf.WriteString(")\n\n")
	buf.WriteString(section.caption)
	buf.WriteString("\n\n")
}

func writeMarkdownTableSection(buf *bytes.Buffer, tbl *markdownTableSection) {
	buf.WriteString("## ")
	buf.WriteString(tbl.title)
	buf.WriteString(" (")
	buf.WriteString(tbl.countLabel())
	buf.WriteString(")\n\n")
	if len(tbl.rows) == 0 {
		if tbl.totalRows > 0 {
			buf.WriteString(tbl.omittedBody())
		} else {
			buf.WriteString("No entries.\n\n")
		}
		return
	}
	buf.WriteString(tbl.headerBlock)
	for _, row := range tbl.rows {
		buf.WriteString(row)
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
	// Escaping backticks alongside Markdown punctuation prevents CommonMark
	// code spans from disabling backslash escapes (which would otherwise double
	// backslashes) and neutralizes injected links, images, HTML tags, fences,
	// and emphasis in untrusted page metadata and console/network output.
	markdownInlineReplacer = strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
		"\\", "\\\\",
		"`", "\\`",
		"[", "\\[",
		"]", "\\]",
		"(", "\\(",
		")", "\\)",
		"!", "\\!",
		"<", "\\<",
		">", "\\>",
		"*", "\\*",
		"_", "\\_",
		"~", "\\~",
		"#", "\\#",
		"|", "\\|",
	)
	markdownImageAltReplacer = strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
		"\\", "\\\\",
		"`", "\\`",
		"[", "\\[",
		"]", "\\]",
	)
)

func escapeMarkdownInline(s string) string {
	return markdownInlineReplacer.Replace(stripReportNUL(s))
}

func escapeMarkdownTableCell(s string) string {
	return markdownInlineReplacer.Replace(stripReportNUL(s))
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
