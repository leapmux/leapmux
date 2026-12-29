package notefiles

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// indexName is the list of the other files. A program makes it, so it is no note.
const indexName = "MEMORY.md"

// frontMatter has the members that a program writes above a note.
type frontMatter struct {
	SchemaVersion *int   `yaml:"schema_version"`
	Name          string `yaml:"name"`
	Description   string `yaml:"description"`
	Type          string `yaml:"type"`
	Metadata      struct {
		Type string `yaml:"type"`
	} `yaml:"metadata"`
}

// AddFiles adds one note for each Markdown file of a folder. schema is the only value of
// "schema_version" that the program is known to write, or 0 when it writes none.
func (r *Reader) AddFiles(folder Folder, schema int) error {
	return r.use(folder, func(open openFolder) error {
		entries, err := fs.ReadDir(open.FS(), ".")
		if err != nil {
			r.addUnreadable(file{path: open.path, problem: err.Error()}, folder)
			return nil
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || name == indexName || !strings.EqualFold(filepath.Ext(name), ".md") {
				continue
			}
			read, ok := open.read(name)
			if !ok {
				continue
			}
			if read.problem == "" {
				var note agent.Note
				note, err = noteOfFile(name, read.text, schema)
				if errors.Is(err, agent.ErrUnknownNotes) {
					return err
				}
				if err == nil {
					if note.Text != "" {
						r.add(read, folder, "", note)
					}
					continue
				}
				read.problem = err.Error()
			}
			r.addUnreadable(read, folder)
		}
		return nil
	})
}

var firstHeading = regexp.MustCompile(`(?m)^#{1,6}[ \t]+(.+?)[ \t]*$`)

// noteOfFile reads the title, the text, and the level of a note. An empty file has no text.
func noteOfFile(name, content string, schema int) (agent.Note, error) {
	matter, text, err := splitFrontMatter(content)
	if err != nil {
		return agent.Note{}, err
	}
	if schema != 0 && matter.SchemaVersion != nil && *matter.SchemaVersion != schema {
		return agent.Note{}, agent.ErrUnknownNotes
	}
	text = strings.TrimSpace(text)
	note := agent.Note{Title: oneLine(matter.Description), OfUser: matter.Type == "user" || matter.Metadata.Type == "user"}
	if note.Title == "" {
		note.Title = oneLine(matter.Name)
	}
	if heading := firstHeading.FindStringSubmatchIndex(text); note.Title == "" && heading != nil {
		whole := strings.Join(strings.Fields(text[heading[2]:heading[3]]), " ")
		note.Title = oneLine(whole)
		if heading[0] == 0 && note.Title == whole {
			// The title says the same, unless nothing else stands in the file.
			if rest := strings.TrimSpace(text[heading[1]:]); rest != "" {
				text = rest
			} else {
				text = whole
			}
		}
	}
	if text == "" {
		text = strings.TrimSpace(matter.Description) // The whole fact can stand there.
	}
	if note.Title == "" {
		note.Title = oneLine(strings.TrimSuffix(name, filepath.Ext(name)))
	}
	note.Text = text
	return note, nil
}

// splitFrontMatter separates the YAML between two lines "---" at the start of a file.
func splitFrontMatter(content string) (frontMatter, string, error) {
	var matter frontMatter
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return matter, content, nil
	}
	raw, text, ok := strings.Cut("\n"+rest, "\n---\n")
	if !ok {
		if raw, ok = strings.CutSuffix("\n"+strings.TrimRight(rest, " \t\n"), "\n---"); !ok {
			return matter, content, nil // The file starts with a line, and not with a front matter.
		}
		text = ""
	}
	if err := yaml.Unmarshal([]byte(raw), &matter); err != nil {
		return matter, "", errors.New("the part above the text is no YAML")
	}
	return matter, text, nil
}
