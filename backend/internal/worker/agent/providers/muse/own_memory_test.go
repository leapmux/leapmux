package muse

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const note = "# The port\n\nIt is 5433.\n"
	read := func(id, folder string, ofUser bool) agent.Note {
		return agent.Note{ID: id, Title: "The port", Text: "It is 5433.", Folder: folder, OfUser: ofUser}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"for every project, for one, and in a repository": func(home string) agenttest.NoteCase {
			folder, tree := filepath.Join(home, "work", "a"), filepath.Join(home, "trees", "a")
			memory := ".local/share/muse/memory/"
			return agenttest.NoteCase{
				Files: map[string]string{
					memory + "personal/port.md": note, memory + "personal/MEMORY.md": "index",
					memory + "projects/" + projectFolderName(folder) + "/port.md": note,
					"work/a/.agents/memory/port.md":                               note, "trees/a/.agents/memory/port.md": note,
				},
				Folders: []string{folder, tree}, Checkouts: [][]string{{folder, tree}},
				Want: []agent.Note{
					read(memory+"personal/port.md", "", true), read(memory+"projects/"+projectFolderName(folder)+"/port.md", folder, false),
					read("work/a/.agents/memory/port.md", folder, false),
				},
			}
		},
		"another data folder": func(home string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{"data/muse/memory/personal/port.md": note}, Env: []string{"XDG_DATA_HOME=" + filepath.Join(home, "data")},
				Want: []agent.Note{read("data/muse/memory/personal/port.md", "", true)},
			}
		},
	})
}

func TestProjectFolderName(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "work-my-app-2a87ea70f687cfe3", projectFolderName("/work/my.app"))
	long := projectFolderName("/" + strings.Repeat("a", 200))
	assert.Len(t, long, projectNameLength+1+16)
}
