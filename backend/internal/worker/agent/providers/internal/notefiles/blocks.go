package notefiles

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

var (
	blockStart = regexp.MustCompile(`(?m)^# Task Group\b:?[ \t]*(.*)$`)
	// taskPart starts the part of a block that only points at the sessions of one task.
	taskPart    = regexp.MustCompile(`^## Task \d+\b`)
	blockFolder = regexp.MustCompile(`(?m)^applies_to:[ \t]*cwd=([^;\n]*)`)
)

// AddBlocks adds one note for each heading "# Task Group" of a file. A file
// that has text and no such heading gives ErrUnknownNotes. It returns how many headings the file has.
func (r *Reader) AddBlocks(folder Folder, name string) (found int, err error) {
	err = r.addParts(folder, name, func(read file) (int, error) {
		starts := blockStart.FindAllStringSubmatchIndex(read.text, -1)
		for i, at := range starts {
			end := len(read.text)
			if i+1 < len(starts) {
				end = starts[i+1][0]
			}
			title := oneLine(read.text[at[2]:at[3]])
			body := withoutTasks(read.text[at[1]:end])
			note := agent.Note{Title: title, Text: body}
			if cwd := blockFolder.FindStringSubmatch(body); cwd != nil {
				note.Folder = r.absolute(strings.TrimSpace(cwd[1]))
			}
			if title == "" {
				note.Title = partTitle(body)
			}
			if body != "" {
				r.add(read, folder, note.Title, note)
			}
		}
		found = len(starts)
		return found, nil
	})
	return found, err
}

// absolute returns the path that a program wrote, or an empty string for something else, such as
// the name of a workflow.
func (r *Reader) absolute(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(r.home, rest)
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}

func withoutTasks(block string) string {
	var kept []string
	skip := false
	for line := range strings.SplitSeq(block, "\n") {
		if strings.HasPrefix(line, "## ") {
			skip = taskPart.MatchString(line)
		}
		if !skip {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// addParts reads a file that holds several notes. add returns how many it found. A file with text
// and without a note has a form that nobody here knows.
func (r *Reader) addParts(folder Folder, name string, add func(file) (int, error)) error {
	return r.use(folder, func(open openFolder) error {
		read, ok := open.read(name)
		switch {
		case !ok:
			return nil
		case read.problem != "":
			r.addUnreadable(read, folder)
			return nil
		case strings.TrimSpace(read.text) == "":
			_, err := add(read)
			return err
		}
		found, err := add(read)
		if err == nil && found == 0 {
			err = agent.ErrUnknownNotes
		}
		return err
	})
}
