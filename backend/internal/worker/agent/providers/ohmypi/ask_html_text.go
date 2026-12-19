package ohmypi

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// askMarks is the set of the styles around a run of text that Markdown
// writes: bold, italic and code.
type askMarks uint8

const (
	askMarkStrong askMarks = 1 << iota
	askMarkEm
	askMarkCode
)

// askTextStyle is the style of a run of text. native is omp's own: the style
// of the innermost element that styles the text (`STYLE_OF`), by which omp
// collapses white space. marks are the styles of every element around the
// text, which Markdown writes.
type askTextStyle struct {
	native string
	marks  askMarks
}

// askHTMLSpan is a run of text of one native style, in the parts that the
// form states, each with its own marks.
type askHTMLSpan struct {
	style string
	parts []askHTMLSpanPart
}

type askHTMLSpanPart struct {
	text  string
	marks askMarks
}

func askHTMLSpace(character rune) bool {
	return character == '\uFEFF' || character != '\u0085' && unicode.IsSpace(character)
}

// askHTMLStyle is the style of the text inside an element of the tag, within
// text of the inherited style.
func askHTMLStyle(tag string, inherited askTextStyle) askTextStyle {
	switch tag {
	case "b", "strong":
		return askTextStyle{native: "strong", marks: inherited.marks | askMarkStrong}
	case "code", "kbd", "samp", "tt":
		return askTextStyle{native: "code", marks: inherited.marks | askMarkCode}
	case "em", "i":
		return askTextStyle{native: "em", marks: inherited.marks | askMarkEm}
	default:
		return inherited
	}
}

func appendAskHTMLSpan(spans *[]askHTMLSpan, text string, style askTextStyle) {
	if text == "" {
		return
	}
	part := askHTMLSpanPart{text: text, marks: style.marks}
	if count := len(*spans); count > 0 && (*spans)[count-1].style == style.native {
		(*spans)[count-1].parts = append((*spans)[count-1].parts, part)
		return
	}
	*spans = append(*spans, askHTMLSpan{style: style.native, parts: []askHTMLSpanPart{part}})
}

// askHTMLSpanText is the text of the spans, with the marks of each
// character. Native normalizeSpans collapses each style run separately. It
// preserves newlines and keeps spaces on opposite sides of a style boundary
// separate. A collapsed run of white space keeps the marks of its first
// character.
func askHTMLSpanText(spans []askHTMLSpan) askStyledText {
	parts := make([]askStyledText, 0, len(spans))
	for _, span := range spans {
		var normalized askStyledText
		space := false
		for _, part := range span.parts {
			for _, character := range part.text {
				if character != '\n' && askHTMLSpace(character) {
					if !space {
						normalized = append(normalized, askStyledRune{character: ' ', marks: part.marks})
					}
					space = true
				} else {
					normalized = append(normalized, askStyledRune{character: character, marks: part.marks})
					space = false
				}
			}
		}
		text := normalized.dropPairs(' ', '\n', 0).dropPairs('\n', ' ', 1)
		if len(text) > 0 {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	parts[0] = parts[0].trimLeft()
	last := len(parts) - 1
	parts[last] = parts[last].trimRight()
	return slices.Concat(parts...)
}

func askHTMLSpansText(node *html.Node) string {
	return askHTMLSpansStyledText(node).plain()
}

// askHTMLSpansStyledText is the text of the element with the marks of each
// character.
func askHTMLSpansStyledText(node *html.Node) askStyledText {
	var spans []askHTMLSpan
	var visit func(*html.Node, askTextStyle)
	visit = func(current *html.Node, style askTextStyle) {
		if current.Type == html.TextNode {
			appendAskHTMLSpan(&spans, current.Data, style)
			return
		}
		if current.Type != html.ElementNode || askHTMLSkipped(current.Data) || askHTMLControl(current) || current.Data == "svg" {
			return
		}
		switch current.Data {
		case "br":
			appendAskHTMLSpan(&spans, "\n", askTextStyle{})
			return
		case "img":
			appendAskHTMLSpan(&spans, askHTMLValue(current, "alt"), style)
			return
		}
		if askHTMLBlock(current.Data) {
			appendAskHTMLSpan(&spans, " ", askTextStyle{})
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			visit(child, askHTMLStyle(current.Data, style))
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		visit(child, askTextStyle{})
	}
	return askHTMLSpanText(spans)
}

// askHTMLListBlock is the block of a list that holds no control: one line
// for each item that states text, after a dash or its number. It reports
// false for a list of no such item.
func askHTMLListBlock(node *html.Node, ordered bool) (*askHTMLFormBlock, bool) {
	var items []askStyledText
	var lines []string
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode || child.Data != "li" {
			continue
		}
		item := askHTMLSpansStyledText(child)
		if len(item) == 0 {
			continue
		}
		prefix := "- "
		if ordered {
			prefix = strconv.Itoa(len(items)+1) + ". "
		}
		items = append(items, item)
		lines = append(lines, prefix+item.plain())
	}
	if len(items) == 0 {
		return nil, false
	}
	return &askHTMLFormBlock{text: strings.Join(lines, "\n"), markdown: askMarkdownList(items, ordered)}, true
}

// askHTMLTableBlock is the block of a table that holds no control: one line
// for each of its rows, its cells joined by " | ". Its leading rows inside a
// <thead>, or of <th> cells alone, are its header rows, as omp reads them
// (`#table`, omp 19.6.0). It reports false for a table of no cell.
func askHTMLTableBlock(table *html.Node) (*askHTMLFormBlock, bool) {
	var rows [][]askStyledText
	var lines []string
	headerRows := 0
	header := true
	cellsFound := false
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node != table && node.Type == html.ElementNode && node.Data == "table" {
			return
		}
		if node.Type == html.ElementNode && node.Data == "tr" {
			var cells []askStyledText
			var texts []string
			heading := true
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				if child.Type == html.ElementNode && (child.Data == "td" || child.Data == "th") {
					cell := askHTMLSpansStyledText(child)
					cells = append(cells, cell)
					texts = append(texts, cell.plain())
					heading = heading && child.Data == "th"
				}
			}
			if head := askHTMLClosest(node, "thead"); head != nil && askHTMLContains(table, head) {
				heading = true
			}
			header = header && heading
			if header {
				headerRows++
			}
			cellsFound = cellsFound || len(cells) > 0
			rows = append(rows, cells)
			lines = append(lines, strings.Join(texts, " | "))
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(table)
	if !cellsFound {
		return nil, false
	}
	return &askHTMLFormBlock{text: strings.Join(lines, "\n"), markdown: askMarkdownTable(rows, headerRows)}, true
}
