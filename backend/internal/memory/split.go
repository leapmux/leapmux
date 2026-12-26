package memory

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
)

// ErrParagraphTooLong: one paragraph alone is longer than an entry can be.
var ErrParagraphTooLong = errors.New("one paragraph is longer than an entry can be")

// NotePart is one entry that comes from a note.
type NotePart struct {
	Title string
	Text  string
}

var (
	headingLine = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s|$)`)
	fenceLine   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
)

// SplitNote divides a note into texts that fit into an entry, and it numbers their titles. It
// cuts before a heading, and inside a section that is still too long, at an empty line. It never
// cuts a code block or a paragraph.
func SplitNote(title, text string) ([]NotePart, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if len(text) <= contracts.MemoryLimitsEntryTextMaxBytes {
		return []NotePart{{Title: title, Text: text}}, nil
	}
	var texts []string
	// add appends a block to the last text when both fit into one entry.
	add := func(block string, newText bool) {
		if last := len(texts) - 1; !newText && last >= 0 && len(texts[last])+len("\n\n")+len(block) <= contracts.MemoryLimitsEntryTextMaxBytes {
			texts[last] += "\n\n" + block
			return
		}
		texts = append(texts, block)
	}
	for _, section := range noteSections(text) {
		if whole := strings.Join(section, "\n\n"); len(whole) <= contracts.MemoryLimitsEntryTextMaxBytes {
			add(whole, false)
			continue
		}
		for i, paragraph := range section {
			if len(paragraph) > contracts.MemoryLimitsEntryTextMaxBytes {
				return nil, ErrParagraphTooLong
			}
			add(paragraph, i == 0)
		}
	}
	if len(texts) == 1 {
		return []NotePart{{Title: title, Text: texts[0]}}, nil
	}
	parts := make([]NotePart, len(texts))
	for i, text := range texts {
		number := fmt.Sprintf(" (%d of %d)", i+1, len(texts))
		parts[i] = NotePart{Title: cutText(title, contracts.MemoryLimitsEntryTitleMaxBytes-len(number)) + number, Text: text}
	}
	return parts, nil
}

// noteSections returns the paragraphs of each section. A section starts at a heading. A code
// block belongs to one paragraph, also with an empty line in it.
func noteSections(text string) [][]string {
	var (
		sections  [][]string
		paragraph []string
		fence     string
	)
	endParagraph := func() {
		if len(paragraph) > 0 {
			sections[len(sections)-1] = append(sections[len(sections)-1], strings.Join(paragraph, "\n"))
			paragraph = nil
		}
	}
	sections = append(sections, nil)
	for line := range strings.SplitSeq(text, "\n") {
		if mark := fenceLine.FindStringSubmatch(line); mark != nil {
			switch {
			case fence == "":
				fence = mark[1]
			case mark[1][0] == fence[0] && len(mark[1]) >= len(fence) && strings.TrimSpace(line) == mark[1]:
				fence = ""
			}
		} else if fence == "" && headingLine.MatchString(line) {
			endParagraph()
			if len(sections[len(sections)-1]) > 0 {
				sections = append(sections, nil)
			}
		} else if fence == "" && strings.TrimSpace(line) == "" {
			endParagraph()
			continue
		}
		paragraph = append(paragraph, line)
	}
	endParagraph()
	return sections
}

// cutText shortens a text to at most limit bytes. It cuts no character, and it shows the cut.
func cutText(text string, limit int) string {
	const more = "…"
	if len(text) <= limit {
		return text
	}
	end := limit - len(more)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.TrimRight(text[:end], " ") + more
}
