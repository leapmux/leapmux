package artifact

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"mime"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/webp"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const SchemaVersion = 1

// Document supplies validated metadata and optional Markdown for rendering.
type Document struct {
	MediaType       string
	FileName        string
	Inline          bool
	Title           string
	Summary         string
	MarkdownPreview *Snapshot
}

// InputError describes an invalid artifact source or its associated metadata.
type InputError struct{ message string }

func (e *InputError) Error() string { return e.message }

func invalid(format string, args ...any) error {
	return &InputError{message: fmt.Sprintf(format, args...)}
}

func validateSourceBytes(data []byte) error {
	if len(data) == 0 || len(data) > contracts.MaxArtifactSourceBytes {
		return invalid("artifact source must have between 1 and %d bytes", contracts.MaxArtifactSourceBytes)
	}
	return nil
}

func validateMarkupBytes(data []byte) error {
	if len(data) == 0 || len(data) > contracts.MaxArtifactMarkupBytes {
		return invalid("artifact markup must have between 1 and %d bytes", contracts.MaxArtifactMarkupBytes)
	}
	return nil
}

func ValidateMetadata(title, summary string) error {
	if !utf8.ValidString(title) || strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > contracts.MaxArtifactTitleChars {
		return invalid("artifact title must have between 1 and %d characters", contracts.MaxArtifactTitleChars)
	}
	if !utf8.ValidString(summary) || utf8.RuneCountInString(summary) > contracts.MaxArtifactSummaryChars {
		return invalid("artifact summary may have at most %d characters", contracts.MaxArtifactSummaryChars)
	}
	if strings.ContainsRune(title, 0) || strings.ContainsRune(summary, 0) {
		return invalid("artifact metadata cannot contain NUL")
	}
	return nil
}

// ValidateSource selects the renderer by kind and verifies the source against
// the same grammar that the viewer uses. A claimed MIME type carries no authority.
func ValidateSource(kind leapmuxv1.ArtifactKind, data []byte, claimedType, suppliedFilename string) (Document, error) {
	if err := validateSourceBytes(data); err != nil {
		return Document{}, err
	}
	mediaType, err := normalizeMediaType(claimedType)
	if err != nil {
		return Document{}, err
	}
	fileName, err := normalizeFilename(suppliedFilename)
	if err != nil {
		return Document{}, err
	}
	doc := Document{FileName: fileName}
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY:
		doc.MediaType = mediaType
		if doc.MediaType == "" {
			doc.MediaType = "application/octet-stream"
		}
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE:
		doc.MediaType, err = inspectRaster(data)
		doc.Inline = true
	default:
		if !utf8.Valid(data) {
			return Document{}, invalid("text artifact source must be UTF-8")
		}
		if err := validateMarkupBytes(data); err != nil {
			return Document{}, err
		}
		err = validateText(kind, data, &doc)
	}
	if err != nil {
		return Document{}, err
	}
	if mediaType != "" && mediaType != doc.MediaType {
		return Document{}, invalid("artifact media type %q does not match %q", mediaType, doc.MediaType)
	}
	return doc, nil
}

func isMarkdownKind(kind leapmuxv1.ArtifactKind) bool {
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE:
		return true
	default:
		return false
	}
}

// ValidateMarkdownPreview checks the optional rendering text without changing the source.
func ValidateMarkdownPreview(kind leapmuxv1.ArtifactKind, preview string) error {
	if preview == "" {
		return nil
	}
	if !isMarkdownKind(kind) {
		return invalid("this artifact has no Markdown preview representation")
	}
	if len(preview) > contracts.MaxArtifactMarkupBytes {
		return invalid("Markdown preview may have at most %d bytes", contracts.MaxArtifactMarkupBytes)
	}
	if !utf8.ValidString(preview) || strings.TrimSpace(preview) == "" {
		return invalid("Markdown preview must contain visible UTF-8 content")
	}
	return nil
}

func validateText(kind leapmuxv1.ArtifactKind, data []byte, doc *Document) error {
	if isMarkdownKind(kind) {
		if strings.TrimSpace(string(data)) == "" {
			return invalid("artifact source must contain visible content")
		}
		doc.MediaType, doc.Inline = "text/markdown", true
		return nil
	}
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT:
		var report leapmuxv1.ArtifactReport
		if err := protojson.Unmarshal(data, &report); err != nil {
			return invalid("invalid report: %v", err)
		}
		if err := ValidateReport(&report); err != nil {
			return err
		}
		doc.MediaType, doc.Title, doc.Summary = "application/json", report.Title, report.Summary
		doc.Inline = len(report.Blocks) == 1
		return nil
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART:
		var chart leapmuxv1.ArtifactChartSnapshot
		if err := protojson.Unmarshal(data, &chart); err != nil {
			return invalid("invalid chart: %v", err)
		}
		if err := validateDecodedSize(&chart, "chart"); err != nil {
			return err
		}
		doc.MediaType, doc.Inline = "application/json", true
		return validateChart(&chart, "chart")
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV:
		_, err := ParseDelimitedTable(kind, data)
		doc.MediaType, doc.Inline = "text/csv", true
		return err
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV:
		_, err := ParseDelimitedTable(kind, data)
		doc.MediaType, doc.Inline = "text/tab-separated-values", true
		return err
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML:
		doc.MediaType = "text/html"
		return nil
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN:
		text := string(data)
		if strings.TrimSpace(text) == "" {
			return invalid("artifact source must contain visible content")
		}
		doc.MediaType = "text/markdown"
		doc.Title = markdownDocumentTitle(text)
		return nil
	default:
		return invalid("unsupported artifact kind %s", kind)
	}
}

func markdownDocumentTitle(source string) string {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	i := 0
	// Skip leading blank lines and optional YAML frontmatter.
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i < len(lines) && strings.TrimSpace(lines[i]) == "---" {
		i++
		for i < len(lines) && strings.TrimSpace(lines[i]) != "---" {
			i++
		}
		if i < len(lines) {
			i++
		}
	}
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) {
		return ""
	}
	line := strings.TrimSpace(lines[i])
	if !strings.HasPrefix(line, "# ") {
		return ""
	}
	title := strings.TrimSpace(strings.TrimPrefix(line, "# "))
	title = strings.TrimSpace(strings.TrimRight(title, "#"))
	if title == "" {
		return ""
	}
	runes := []rune(title)
	if len(runes) > contracts.MaxArtifactTitleChars {
		title = strings.TrimSpace(string(runes[:contracts.MaxArtifactTitleChars]))
	}
	return title
}

func normalizeMediaType(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if len(value) > 127 {
		return "", invalid("artifact media type may have at most 127 bytes")
	}
	base, _, err := mime.ParseMediaType(value)
	if err != nil || strings.Count(base, "/") != 1 || strings.ContainsRune(base, '*') {
		return "", invalid("invalid artifact media type")
	}
	return base, nil
}

func normalizeFilename(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !utf8.ValidString(value) {
		return "", invalid("artifact filename must be UTF-8")
	}
	name := path.Base(strings.ReplaceAll(value, "\\", "/"))
	name = strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune("<>:\"|?*", r) {
			return '_'
		}
		return r
	}, name), " .")
	if name == "" || name == "/" || utf8.RuneCountInString(name) > 255 {
		return "", invalid("artifact filename must have between 1 and 255 basename characters")
	}
	return name, nil
}

func inspectRaster(data []byte) (string, error) {
	var config image.Config
	var mediaType string
	var err error
	stream := bytes.NewReader(data)
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		mediaType = "image/png"
		config, err = png.DecodeConfig(stream)
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		mediaType = "image/jpeg"
		config, err = jpeg.DecodeConfig(stream)
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		mediaType = "image/gif"
		config, err = gif.DecodeConfig(stream)
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		mediaType = "image/webp"
		config, err = webp.DecodeConfig(stream)
	default:
		return "", invalid("artifact image must be PNG, JPEG, GIF, or WebP")
	}
	if err != nil {
		return "", invalid("invalid %s image header: %v", mediaType, err)
	}
	if config.Width < 1 || config.Height < 1 || config.Width > contracts.MaxArtifactRasterDimension ||
		config.Height > contracts.MaxArtifactRasterDimension || config.Width*config.Height > contracts.MaxArtifactRasterPixels {
		return "", invalid("artifact image dimensions must fit %d pixels per side and %d total pixels",
			contracts.MaxArtifactRasterDimension, contracts.MaxArtifactRasterPixels)
	}
	return mediaType, nil
}
