package qoder

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const note = "---\nname: port\ndescription: The port of the test database\ntype: project\n---\nIt is 5433.\n"
	read := func(id, folder string, ofUser bool) agent.Note {
		return agent.Note{ID: id, Title: "The port of the test database", Text: "It is 5433.", Folder: folder, OfUser: ofUser}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"for every project, and for one": func(home string) agenttest.NoteCase {
			known, stated := filepath.Join(home, "work", "a"), filepath.Join(home, "work", "b")
			projects := ".qoder/projects/"
			return agenttest.NoteCase{
				Files: map[string]string{
					".qoder/memory/port.md": note, ".qoder/memory/MEMORY.md": "index",
					projects + qoderProjectSlug(known) + "/memory/port.md":  note,
					projects + qoderProjectSlug(stated) + "/memory/port.md": note,
					projects + qoderProjectSlug(stated) + "/s.jsonl":        fmt.Sprintf("{\"cwd\":%q}\n", stated),
					projects + "no-notes/s.jsonl":                           "{}",
				},
				Folders: []string{known},
				Want: []agent.Note{
					read(".qoder/memory/port.md", "", true),
					read(projects+qoderProjectSlug(known)+"/memory/port.md", known, false),
					read(projects+qoderProjectSlug(stated)+"/memory/port.md", stated, false),
				},
			}
		},
		"another configuration folder": func(home string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{"config/memory/port.md": note, ".qoder/memory/port.md": note},
				Env:   []string{"QODER_CONFIG_DIR=" + filepath.Join(home, "config")},
				Want:  []agent.Note{read("config/memory/port.md", "", true)},
			}
		},
	})
}
