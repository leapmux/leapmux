package ohmypi

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leapmux/leapmux/internal/util/markdownfence"
)

// The context of a form as Markdown.
//
// The questions and the form of an elicitation show the context of a field
// or of a card as Markdown. The Worker writes each block of the context as
// Markdown that shows the block as omp's own form draws it:
//
//   - Text shows as it is. Each character that could start inline syntax is
//     escaped, and so is a marker at the start of a line that would start a
//     block (escapeMarkdownProse in frontend/src/lib/quoteUtils.ts). Each line
//     break is a hard break.
//   - Text inside <b> or <strong> is bold, inside <i> or <em> italic, and
//     inside <code>, <kbd>, <samp> or <tt> a code span (askStyledText).
//   - A list is a Markdown list, and a table is a GFM table.
//   - A <pre> block is a code block, and a Mermaid diagram is a mermaid code
//     block, which the browser draws as a diagram with the chat's Mermaid
//     renderer and its sanitizer.

// askMarkdownInline escapes each character that can start inline syntax:
// emphasis, a code span, a link, an autolink or raw HTML, an entity, a
// strikethrough, and a table cell.
var askMarkdownInline = strings.NewReplacer(
	`\`, `\\`,
	"`", "\\`",
	"*", `\*`,
	"_", `\_`,
	"[", `\[`,
	"]", `\]`,
	"~", `\~`,
	"<", `\<`,
	">", `\>`,
	"&", `\&`,
	"|", `\|`,
)

// askStyledRune is one character of text, with the styles around it.
type askStyledRune struct {
	character rune
	marks     askMarks
}

// askStyledText is text with the styles of each character: the text of a
// form as the reader reads it, which omp's own form draws with its styles.
type askStyledText []askStyledRune

// askUnstyled is text of no style.
func askUnstyled(text string) askStyledText {
	styled := make(askStyledText, 0, len(text))
	for _, character := range text {
		styled = append(styled, askStyledRune{character: character})
	}
	return styled
}

// plain is the text without its styles: what omp states to a host that
// cannot draw the form, and what the reader compares.
func (text askStyledText) plain() string {
	var plain strings.Builder
	for _, styled := range text {
		plain.WriteRune(styled.character)
	}
	return plain.String()
}

// trimLeft drops the white space at the start of the text.
func (text askStyledText) trimLeft() askStyledText {
	for len(text) > 0 && askHTMLSpace(text[0].character) {
		text = text[1:]
	}
	return text
}

// trimRight drops the white space at the end of the text.
func (text askStyledText) trimRight() askStyledText {
	for len(text) > 0 && askHTMLSpace(text[len(text)-1].character) {
		text = text[:len(text)-1]
	}
	return text
}

// trim drops the white space at both ends of the text.
func (text askStyledText) trim() askStyledText {
	return text.trimLeft().trimRight()
}

// dropPairs keeps one character of each pair of first and second, as
// strings.ReplaceAll keeps one in a scan from the left: the first one when
// keep is 0, the second one when keep is 1.
func (text askStyledText) dropPairs(first, second rune, keep int) askStyledText {
	kept := make(askStyledText, 0, len(text))
	for index := 0; index < len(text); index++ {
		if index+1 < len(text) && text[index].character == first && text[index+1].character == second {
			kept = append(kept, text[index+keep])
			index++
			continue
		}
		kept = append(kept, text[index])
	}
	return kept
}

// lines splits the text at its line breaks.
func (text askStyledText) lines() []askStyledText {
	var lines []askStyledText
	start := 0
	for index, styled := range text {
		if styled.character == '\n' {
			lines = append(lines, text[start:index])
			start = index + 1
		}
	}
	return append(lines, text[start:])
}

// markdown is the text as Markdown that shows it as omp's own form draws
// it: each line written with its styles (markdownLine), and each line break a
// hard break.
func (text askStyledText) markdown() string {
	return text.markdownLines("")
}

// markdownLines writes each line of the text, and joins the lines with hard
// breaks that indent continues.
func (text askStyledText) markdownLines(indent string) string {
	lines := text.lines()
	written := make([]string, len(lines))
	for index, line := range lines {
		written[index] = askMarkdownBlockEscape(line.markdownLine(false))
	}
	return strings.Join(written, "\\\n"+indent)
}

// markdownLine writes one line with its styles. Each character that can
// start inline syntax is escaped outside a code span, and a code span holds
// its text as it is. In a cell of a table, a pipe inside a code span is
// escaped too, which GFM requires.
//
// A style never starts or ends at white space: the white space at either end
// of a styled run moves outside its markers, since Markdown does not open
// emphasis before white space or close it after. A bold or italic run whose
// markers Markdown would not read as emphasis, such as `x**"y"**z`, shows
// without the style rather than with stray asterisks.
func (line askStyledText) markdownLine(cell bool) string {
	marks := make([]askMarks, len(line))
	for index, styled := range line {
		marks[index] = styled.marks
	}
	for _, mark := range []askMarks{askMarkStrong, askMarkEm, askMarkCode} {
		for _, run := range askMarkRuns(marks, mark) {
			start, end := run[0], run[1]
			for start < end && unicode.IsSpace(line[start].character) {
				marks[start] &^= mark
				start++
			}
			for end > start && unicode.IsSpace(line[end-1].character) {
				marks[end-1] &^= mark
				end--
			}
		}
	}
	for _, mark := range []askMarks{askMarkStrong, askMarkEm} {
		for _, run := range askMarkRuns(marks, mark) {
			if !askEmphasisReads(line, marks, run[0], run[1]) {
				for index := run[0]; index < run[1]; index++ {
					marks[index] &^= mark
				}
			}
		}
	}

	var written strings.Builder
	var open []askMarks
	for start := 0; start < len(line); {
		end := start + 1
		for end < len(line) && marks[end] == marks[start] {
			end++
		}
		want := marks[start] &^ askMarkCode
		kept := 0
		for kept < len(open) && want&open[kept] != 0 {
			kept++
		}
		for len(open) > kept {
			written.WriteString(askEmphasisMarker(open[len(open)-1]))
			open = open[:len(open)-1]
		}
		// A style that goes on longer opens first, outside the other, so that
		// the shorter one closes alone.
		var opening []askMarks
		for _, mark := range []askMarks{askMarkStrong, askMarkEm} {
			if want&mark != 0 && !slices.Contains(open, mark) {
				opening = append(opening, mark)
			}
		}
		slices.SortStableFunc(opening, func(left, right askMarks) int {
			return askMarkEnd(marks, start, right) - askMarkEnd(marks, start, left)
		})
		for _, mark := range opening {
			written.WriteString(askEmphasisMarker(mark))
			open = append(open, mark)
		}
		text := line[start:end].plain()
		if marks[start]&askMarkCode != 0 {
			written.WriteString(askCodeSpan(text, cell))
		} else {
			written.WriteString(askMarkdownInline.Replace(text))
		}
		start = end
	}
	for len(open) > 0 {
		written.WriteString(askEmphasisMarker(open[len(open)-1]))
		open = open[:len(open)-1]
	}
	return written.String()
}

// askMarkRuns lists the runs of characters that hold the mark, each as its
// start and its end.
func askMarkRuns(marks []askMarks, mark askMarks) [][2]int {
	var runs [][2]int
	for start := 0; start < len(marks); start++ {
		if marks[start]&mark == 0 {
			continue
		}
		end := askMarkEnd(marks, start, mark)
		runs = append(runs, [2]int{start, end})
		start = end
	}
	return runs
}

// askMarkEnd is the end of the run of the mark that starts at start.
func askMarkEnd(marks []askMarks, start int, mark askMarks) int {
	end := start
	for end < len(marks) && marks[end]&mark != 0 {
		end++
	}
	return end
}

// askEmphasisMarker is the Markdown marker of bold or italic text.
func askEmphasisMarker(mark askMarks) string {
	if mark == askMarkStrong {
		return "**"
	}
	return "*"
}

// askCharacterClass is how CommonMark reads a character beside a marker of
// emphasis.
type askCharacterClass int

const (
	askClassSpace askCharacterClass = iota
	askClassPunctuation
	askClassOther
)

// askEmphasisReads reports whether Markdown reads the markers of emphasis
// around the characters from start to end of line as emphasis: whether the
// opening marker is left-flanking and the closing one right-flanking. The
// markers of other emphasis at the same place join them into one run of
// asterisks, so the characters beyond the markers decide, and the backtick
// of a code span counts as punctuation.
func askEmphasisReads(line askStyledText, marks []askMarks, start, end int) bool {
	class := func(index int) askCharacterClass {
		if index < 0 || index >= len(line) {
			return askClassSpace
		}
		if marks[index]&askMarkCode != 0 {
			return askClassPunctuation
		}
		switch character := line[index].character; {
		case unicode.IsSpace(character):
			return askClassSpace
		case unicode.IsPunct(character) || unicode.IsSymbol(character):
			return askClassPunctuation
		default:
			return askClassOther
		}
	}
	first, before := class(start), class(start-1)
	last, after := class(end-1), class(end)
	opens := first != askClassSpace && (first != askClassPunctuation || before != askClassOther)
	closes := last != askClassSpace && (last != askClassPunctuation || after != askClassOther)
	return opens && closes
}

// askCodeSpan is a Markdown code span of code. Its fence of backticks is
// longer than any run of backticks in the code, and the code takes a space at
// each end when it starts or ends with a backtick, which Markdown then drops.
func askCodeSpan(code string, cell bool) string {
	if cell {
		code = strings.ReplaceAll(code, "|", `\|`)
	}
	fence := strings.Repeat("`", askLongestRun(code, '`')+1)
	if strings.HasPrefix(code, "`") || strings.HasSuffix(code, "`") {
		code = " " + code + " "
	}
	return fence + code + fence
}

// askLongestRun is the length of the longest run of the character in text.
func askLongestRun(text string, character rune) int {
	longest, run := 0, 0
	for _, each := range text {
		if each == character {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// askMarkdownText is text of no style as Markdown that shows it as it is:
// each line escaped, and each line break a hard break.
func askMarkdownText(text string) string {
	return askUnstyled(text).markdown()
}

// askMarkdownBlockEscape escapes a marker at the start of a written line that
// would start a block: it takes a backslash before its last character.
func askMarkdownBlockEscape(line string) string {
	rest := strings.TrimLeft(line, " ")
	indent := len(line) - len(rest)
	// Four spaces start no block inside a paragraph.
	if indent > 3 {
		return line
	}
	marker := askMarkdownBlockMarker(rest)
	if marker == 0 {
		return line
	}
	end := indent + marker - 1
	return line[:end] + `\` + line[end:]
}

// askMarkdownBlockMarker is the length of a marker at the start of rest that
// would start a block, or 0: an ATX heading, a bullet, a setext underline or
// a thematic break, or the number of an ordered list item.
func askMarkdownBlockMarker(rest string) int {
	if hashes := len(rest) - len(strings.TrimLeft(rest, "#")); hashes >= 1 && hashes <= 6 && askMarkdownSpaceOrEnd(rest[hashes:]) {
		return hashes
	}
	if rest != "" && strings.IndexByte("-+=", rest[0]) >= 0 && askMarkdownSpaceOrEnd(rest[1:]) {
		return 1
	}
	for _, underline := range []string{"-", "="} {
		if run := len(rest) - len(strings.TrimLeft(rest, underline)); run >= 2 && strings.Trim(rest[run:], " \t") == "" {
			return run
		}
	}
	digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
	if digits >= 1 && digits <= 9 && digits < len(rest) && (rest[digits] == '.' || rest[digits] == ')') && askMarkdownSpaceOrEnd(rest[digits+1:]) {
		return digits + 1
	}
	return 0
}

// askMarkdownSpaceOrEnd reports whether text is empty or starts with white
// space, which ends a block marker.
func askMarkdownSpaceOrEnd(text string) bool {
	if text == "" {
		return true
	}
	first, _ := utf8.DecodeRuneInString(text)
	return unicode.IsSpace(first)
}

// askMarkdownList is a Markdown list of the items: a bullet list, or an
// ordered one. A line break of an item is a hard break that the item's
// indent continues.
func askMarkdownList(items []askStyledText, ordered bool) string {
	lines := make([]string, len(items))
	for index, item := range items {
		marker := "- "
		if ordered {
			marker = strconv.Itoa(index+1) + ". "
		}
		lines[index] = marker + item.markdownLines(strings.Repeat(" ", len(marker)))
	}
	return strings.Join(lines, "\n")
}

// askMarkdownTable is a GFM table of the rows. Its header is the first row
// when the table states header rows, else a row of empty cells, since a GFM
// table needs a header; a later header row shows in the body. Each row has as
// many cells as the widest row, and a cell shows its text on one line. A row
// of no cell adds nothing, and a table of no cell is "".
func askMarkdownTable(rows [][]askStyledText, headerRows int) string {
	width := 0
	for _, row := range rows {
		width = max(width, len(row))
	}
	if width == 0 {
		return ""
	}
	line := func(cells []askStyledText) string {
		var text strings.Builder
		text.WriteString("|")
		for column := range width {
			cell := ""
			if column < len(cells) {
				oneLine := slices.Clone(cells[column])
				for index := range oneLine {
					if oneLine[index].character == '\n' {
						oneLine[index].character = ' '
					}
				}
				cell = oneLine.markdownLine(true)
			}
			text.WriteString(" " + cell + " |")
		}
		return text.String()
	}
	header, body := make([]askStyledText, width), rows
	if headerRows > 0 {
		header, body = rows[0], rows[1:]
	}
	lines := []string{line(header), "|" + strings.Repeat(" --- |", width)}
	for _, row := range body {
		if len(row) > 0 {
			lines = append(lines, line(row))
		}
	}
	return strings.Join(lines, "\n")
}

// askCodeBlock is a Markdown code block of source in the language, or of
// plain text when the language is "". Its fence is longer than any run of
// backticks in the source, so no line of the source ends the block.
func askCodeBlock(language, source string) string {
	fence := markdownfence.For(source)
	return fence + language + "\n" + source + "\n" + fence
}
