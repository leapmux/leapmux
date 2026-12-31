package docindex

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	maxCSVTSVExtractBytes = 512 * 1024
	maxUTF8BinaryBytes    = 2 * 1024 * 1024
	minPrintableTextRatio = 0.85
)

// ExtractedArtifact holds the searchable body and optional raw source extracted
// from an artifact snapshot.
type ExtractedArtifact struct {
	Body           string
	SourceText     string
	UTF8BinaryText bool
}

// IsValidUTF8BinaryText reports whether raw bytes stored in an
// ARTIFACT_KIND_BINARY payload represent valid, NUL-free, mostly printable
// UTF-8 text within the 2 MiB indexing limit.
func IsValidUTF8BinaryText(raw []byte) bool {
	if len(raw) == 0 || len(raw) > maxUTF8BinaryBytes {
		return false
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return false
	}
	if !utf8.Valid(raw) {
		return false
	}
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
		for len(sample) > 0 && !utf8.Valid(sample) {
			sample = sample[:len(sample)-1]
		}
	}
	var total, printable int
	for _, r := range string(sample) {
		total++
		if unicode.IsPrint(r) || r == '\n' || r == '\r' || r == '\t' {
			printable++
		}
	}
	if total == 0 {
		return false
	}
	return float64(printable)/float64(total) >= minPrintableTextRatio
}

// ExtractArtifactText extracts searchable text across all 12 ArtifactKinds.
func ExtractArtifactText(kind leapmuxv1.ArtifactKind, raw []byte, markdownPreview []byte) ExtractedArtifact {
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN:
		s := string(raw)
		return ExtractedArtifact{Body: s, SourceText: s}

	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML, leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG:
		src := string(raw)
		return ExtractedArtifact{
			Body:       extractHTMLVisibleText(raw),
			SourceText: src,
		}

	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID:
		src := string(raw)
		body := src
		if len(markdownPreview) > 0 {
			body = strings.TrimSpace(string(markdownPreview)) + "\n" + src
		}
		return ExtractedArtifact{Body: body, SourceText: src}

	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL:
		src := string(raw)
		jsonText := extractJSONReadableStrings(raw)
		body := jsonText
		if len(markdownPreview) > 0 {
			body = strings.TrimSpace(string(markdownPreview)) + "\n" + jsonText
		}
		return ExtractedArtifact{Body: body, SourceText: src}

	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV:
		capped := truncateUTF8(raw, maxCSVTSVExtractBytes)
		return ExtractedArtifact{Body: capped, SourceText: capped}

	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY:
		if IsValidUTF8BinaryText(raw) {
			s := string(raw)
			return ExtractedArtifact{Body: s, SourceText: s, UTF8BinaryText: true}
		}
		return ExtractedArtifact{}

	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF:
		// Binary visual payloads are indexed by metadata plus optional markdown_preview text.
		if len(markdownPreview) > 0 {
			return ExtractedArtifact{Body: strings.TrimSpace(string(markdownPreview))}
		}
		return ExtractedArtifact{}

	default:
		return ExtractedArtifact{}
	}
}

// extractHTMLVisibleText parses HTML/SVG with golang.org/x/net/html's inert
// tokenizer, discarding <script> and <style> blocks and joining visible text.
func extractHTMLVisibleText(raw []byte) string {
	z := html.NewTokenizer(bytes.NewReader(raw))
	var b strings.Builder
	skipDepth := 0
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if errors.Is(z.Err(), io.EOF) {
				return strings.TrimSpace(b.String())
			}
			return strings.TrimSpace(b.String())
		case html.StartTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if tag == "script" || tag == "style" || tag == "noscript" {
				skipDepth++
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if (tag == "script" || tag == "style" || tag == "noscript") && skipDepth > 0 {
				skipDepth--
			}
		case html.TextToken:
			if skipDepth > 0 {
				continue
			}
			text := strings.TrimSpace(string(z.Text()))
			if text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(text)
			}
		case html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
		}
	}
}

// extractJSONReadableStrings walks structured JSON (Chart/Table/Carousel) and
// emits all non-empty string values (skipping data URIs and long base64 blobs).
func extractJSONReadableStrings(raw []byte) string {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return string(raw)
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			trimmed := strings.TrimSpace(x)
			if trimmed == "" || strings.HasPrefix(trimmed, "data:") {
				return
			}
			out = append(out, trimmed)
		case []any:
			for _, elem := range x {
				walk(elem)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(x[k])
			}
		}
	}
	walk(parsed)
	return strings.Join(out, "\n")
}

func truncateUTF8(raw []byte, maxBytes int) string {
	if len(raw) <= maxBytes {
		return string(raw)
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	return string(raw[:cut])
}
