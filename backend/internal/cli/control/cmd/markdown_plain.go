package cmd

import (
	"fmt"
	"strings"

	"github.com/rivo/uniseg"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	extensionast "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

// markdownMIMEType is the media type that the JSON form states for a field
// that holds Markdown (RFC 7763).
const markdownMIMEType = "text/markdown"

// markdownParser reads Markdown as the browser does: CommonMark, with the
// tables of GFM and the strikethrough of doubleTildeParser.
// parseCJKFriendlyDelimiter also closes a format between a sign and a Chinese,
// Japanese, or Korean letter, as in "**굵게(bold)**은". CommonMark expects a
// space there, and these scripts write none. See remarkCjkFormats.ts for the
// browser.
var markdownParser = parser.New(
	// parser.New already registers the CommonMark parsers. Never add
	// parser.NewCommonMark as an extension: that registers each of them twice,
	// and the second list parser nests a list in a list, which panics.
	parser.WithParseDelimiterFunc(parseCJKFriendlyDelimiter),
	parser.WithExtensions(extension.NewTableParser()),
	parser.WithInlineParsers(
		// The priority that extension.NewStrikethroughParser uses.
		util.Prioritized[parser.InlineParser](doubleTildeParser{}, 500),
	),
)

// doubleTildeDelimiterProcessor matches "~~" runs into GFM strikethrough nodes.
type doubleTildeDelimiterProcessor struct{}

func (doubleTildeDelimiterProcessor) IsDelimiter(b byte) bool {
	return b == '~'
}

func (doubleTildeDelimiterProcessor) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	return opener.Char == closer.Char
}

func (doubleTildeDelimiterProcessor) OnMatch(_ int) ast.Node {
	return extensionast.NewStrikethrough()
}

// doubleTildeParser strikes a text through only between "~~". GFM also lets a
// single "~" do it, and the plain text then loses the character: "3~5, 10~15"
// becomes "35, 1015", and "~/a:~/b" becomes "/a:/b".
type doubleTildeParser struct{}

func (doubleTildeParser) Trigger() []byte {
	return []byte{'~'}
}

func (doubleTildeParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	if block.PrecedingCharacter() == '~' {
		return nil
	}
	line, _ := block.PeekLine()
	count := 0
	for count < len(line) && line[count] == '~' {
		count++
	}
	if count != 2 {
		return nil
	}
	return parseCJKFriendlyDelimiter(block, 2, doubleTildeDelimiterProcessor{}, pc)
}

// markdownPlainText renders Markdown as plain text for a terminal:
//
//   - Text shows without its escapes, entities and styles, with its line
//     breaks. A link shows its text and then its address.
//   - A list keeps its markers, and a quote its "> ".
//   - A table shows its cells in aligned columns, with a line under its
//     header.
//   - A code block, a Mermaid diagram included, shows its source between
//     fences, with its language.
//   - Raw HTML shows as it is.
//
// Blocks stand between blank lines.
func markdownPlainText(markdown string) string {
	source := []byte(markdown)
	renderer := markdownPlainRenderer{source: source}
	return strings.Join(renderer.blocks(markdownParser.Parse(source)), "\n\n")
}

type markdownPlainRenderer struct {
	source []byte
}

// blocks renders each block below parent.
func (r markdownPlainRenderer) blocks(parent ast.Node) []string {
	var blocks []string
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		if block := r.block(node); block != "" {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

func (r markdownPlainRenderer) block(node ast.Node) string {
	switch node := node.(type) {
	case *ast.Paragraph, *ast.Heading:
		return r.inline(node)
	case *ast.ThematicBreak:
		return "----"
	case *ast.CodeBlock:
		language, _ := node.Language(r.source)
		return markdownFence(language, node.Value.Str(r.source))
	case *ast.HTMLBlock:
		return strings.TrimRight(node.Value.Str(r.source), "\n")
	case *ast.Blockquote:
		return markdownPrefixLines(strings.Join(r.blocks(node), "\n\n"), "> ", "> ")
	case *ast.List:
		return r.list(node)
	case *extensionast.Table:
		return r.table(node)
	default:
		return strings.Join(r.blocks(node), "\n\n")
	}
}

// list renders each item after its marker, with its later lines under its
// first one. A loose list keeps a blank line between its items and between
// the blocks of an item.
func (r markdownPlainRenderer) list(list *ast.List) string {
	gap := "\n"
	if !list.IsTight {
		gap = "\n\n"
	}
	var items []string
	number := list.Start
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		marker := "- "
		if list.IsOrdered() {
			marker = fmt.Sprintf("%d%c ", number, list.Marker)
			number++
		}
		content := strings.Join(r.blocks(item), gap)
		items = append(items, markdownPrefixLines(content, marker, strings.Repeat(" ", len(marker))))
	}
	return strings.Join(items, gap)
}

// table renders the cells of a table in aligned columns, two spaces apart,
// with a line of dashes under its header. A header of empty cells, which a
// GFM table needs and a table of no header states, does not show.
func (r markdownPlainRenderer) table(table *extensionast.Table) string {
	var rows [][]string
	header := false
	cellsOf := func(row ast.Node) []string {
		var cells []string
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, strings.ReplaceAll(r.inline(cell), "\n", " "))
		}
		return cells
	}
	for section := table.FirstChild(); section != nil; section = section.NextSibling() {
		switch section := section.(type) {
		case *extensionast.TableHeader:
			if cells := cellsOf(section); strings.Join(cells, "") != "" {
				rows = append(rows, cells)
				header = true
			}
		case *extensionast.TableBody:
			for row := section.FirstChild(); row != nil; row = row.NextSibling() {
				rows = append(rows, cellsOf(row))
			}
		}
	}
	var widths []int
	for _, row := range rows {
		for column, cell := range row {
			if column >= len(widths) {
				widths = append(widths, 0)
			}
			widths[column] = max(widths[column], uniseg.StringWidth(cell))
		}
	}
	line := func(cells []string) string {
		var written strings.Builder
		for column, cell := range cells {
			if column > 0 {
				written.WriteString("  ")
			}
			written.WriteString(cell)
			written.WriteString(strings.Repeat(" ", widths[column]-uniseg.StringWidth(cell)))
		}
		return strings.TrimRight(written.String(), " ")
	}
	lines := make([]string, 0, len(rows)+1)
	for index, row := range rows {
		lines = append(lines, line(row))
		if index == 0 && header {
			dashes := make([]string, len(widths))
			for column, width := range widths {
				dashes[column] = strings.Repeat("-", width)
			}
			lines = append(lines, line(dashes))
		}
	}
	return strings.Join(lines, "\n")
}

// inline renders the inline content of a node.
func (r markdownPlainRenderer) inline(parent ast.Node) string {
	var written strings.Builder
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		switch node := node.(type) {
		case *ast.Text:
			written.WriteString(node.Value.Value(r.source))
			if node.SoftLineBreak() || node.HardLineBreak() {
				written.WriteByte('\n')
			}
		case *ast.CodeSpan:
			written.WriteString(node.Value.Value(r.source))
		case *ast.AutoLink:
			written.WriteString(node.Label.Value(r.source))
		case *ast.Link:
			label := r.inline(node)
			written.WriteString(label)
			if destination := node.Destination.Value(r.source); destination != "" && destination != label {
				written.WriteString(" (" + destination + ")")
			}
		case *ast.Image:
			label := r.inline(node)
			written.WriteString(label)
			if destination := node.Destination.Value(r.source); destination != "" {
				if label != "" {
					written.WriteByte(' ')
				}
				written.WriteString("(" + destination + ")")
			}
		case *ast.RawHTML:
			written.WriteString(node.Value.Str(r.source))
		default:
			written.WriteString(r.inline(node))
		}
	}
	return strings.TrimRight(written.String(), "\n")
}

// markdownFence is the source of a code block between fences of backticks
// that outgrow every run of backticks in it, with its language.
func markdownFence(language, source string) string {
	longest, run := 0, 0
	for _, character := range source {
		if character == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + language + "\n" + strings.TrimRight(source, "\n") + "\n" + fence
}

// markdownPrefixLines puts first before the first line of text and rest
// before each later line. A blank line takes rest without its trailing
// spaces.
func markdownPrefixLines(text, first, rest string) string {
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		prefix := rest
		if index == 0 {
			prefix = first
		}
		if line == "" {
			prefix = strings.TrimRight(prefix, " ")
		}
		lines[index] = prefix + line
	}
	return strings.Join(lines, "\n")
}
