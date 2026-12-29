package notefiles

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// bullet is a list item with the lines that continue it.
type bullet struct {
	heading string // The heading above it, or empty.
	text    string // Without the mark.
}

var (
	bulletLine  = regexp.MustCompile(`^[-*][ \t]+(.*)$`)
	headingLine = regexp.MustCompile(`^#{1,6}[ \t]+(.+?)[ \t]*$`)
	// lessonContext is what Oh My Pi writes behind a lesson: why the agent learned it.
	lessonContext = regexp.MustCompile(`[ \t]*_\(context: .*\)_$`)
	// confidence is the number that Command Code writes behind a rule.
	confidence = regexp.MustCompile(`[ \t]*\bConfidence:[ \t]*\d*\.?\d+[ \t]*$`)
	// categoryLink is the line of Command Code that points at the file of a category.
	categoryLink = regexp.MustCompile(`^See \[[^\]]*\]\([^)]*taste\.md\)$`)
)

// bullets returns the list items of a text, and whether a link to another file stands there.
func bullets(text string) (items []bullet, links bool) {
	heading, open := "", false
	for line := range strings.SplitSeq(text, "\n") {
		if m := headingLine.FindStringSubmatch(line); m != nil {
			heading, open = m[1], false
			continue
		}
		if m := bulletLine.FindStringSubmatch(line); m != nil {
			items, open = append(items, bullet{heading: heading, text: strings.TrimSpace(m[1])}), true
			continue
		}
		switch trimmed := strings.TrimSpace(line); {
		case trimmed == "":
			open = false
		case categoryLink.MatchString(trimmed):
			links = true
		case open && unicode.IsSpace(rune(line[0])):
			items[len(items)-1].text += "\n" + strings.TrimRight(line, " \t")
		}
	}
	return items, links
}

// AddLessons adds one note for each bullet of a file: the form of Oh My Pi.
func (r *Reader) AddLessons(folder Folder, name string) error {
	return r.addParts(folder, name, func(read file) (int, error) {
		items, _ := bullets(read.text)
		for _, item := range items {
			title := partTitle(firstSentence(lessonContext.ReplaceAllString(item.text, "")))
			r.add(read, folder, title, agent.Note{Title: title, Text: item.text})
		}
		return len(items), nil
	})
}

// AddRules adds one note for each heading of a file with its bullets: the form of Command Code. A
// rule without a heading is a note of its own.
func (r *Reader) AddRules(folder Folder, name string) error {
	return r.addParts(folder, name, func(read file) (int, error) {
		items, links := bullets(read.text)
		byHeading := map[string][]string{}
		var headings []string
		for _, item := range items {
			rule := strings.TrimSpace(confidence.ReplaceAllString(item.text, ""))
			if item.heading == "" {
				title := partTitle(firstSentence(rule))
				r.add(read, folder, title, agent.Note{Title: title, Text: rule})
				continue
			}
			if _, ok := byHeading[item.heading]; !ok {
				headings = append(headings, item.heading)
			}
			byHeading[item.heading] = append(byHeading[item.heading], "- "+rule)
		}
		for _, heading := range headings {
			title := oneLine(heading)
			r.add(read, folder, title, agent.Note{Title: title, Text: strings.Join(byHeading[heading], "\n")})
		}
		if links {
			return max(len(items), 1), nil // The file only points at the ones of the categories.
		}
		return len(items), nil
	})
}

// firstSentence returns a text up to the first period that ends a sentence.
func firstSentence(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	for i, r := range text {
		if (r == '.' || r == '!' || r == '?') && strings.HasPrefix(text[i+1:], " ") {
			return text[:i+1]
		}
	}
	return text
}
