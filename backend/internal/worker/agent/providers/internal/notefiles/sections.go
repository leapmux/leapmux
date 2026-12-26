package notefiles

import (
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// sectionMark stands alone on the line between two notes of Hermes. The program refuses a note
// that has such a line.
const sectionMark = "§"

// AddSections adds the notes of a file that a line with sectionMark separates.
func (r *Reader) AddSections(folder Folder, name string) error {
	return r.addParts(folder, name, func(read file) (int, error) {
		var lines []string
		add := func() {
			if text := strings.TrimSpace(strings.Join(lines, "\n")); text != "" {
				first, _, _ := strings.Cut(text, "\n")
				title := partTitle(first)
				r.add(read, folder, title, agent.Note{Title: title, Text: text})
			}
			lines = nil
		}
		for line := range strings.SplitSeq(read.text, "\n") {
			if line == sectionMark {
				add()
			} else {
				lines = append(lines, line)
			}
		}
		add()
		return 1, nil // Text without a mark is one note, so no text is unknown here.
	})
}
