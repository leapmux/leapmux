package claude

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

const portNote = "---\ntype: project\ndescription: The port of the test database\n---\n\nThe test database of payments-api needs port 5433.\n"

func TestReadNotes(t *testing.T) {
	t.Parallel()
	port := func(id, folder string) agent.Note {
		return agent.Note{ID: id, Title: "The port of the test database", Text: "The test database of payments-api needs port 5433.", Folder: folder}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"a folder that LeapMux knows": func(home string) agenttest.NoteCase {
			folder := filepath.Join(home, "work", "a.b")
			dir := ".claude/projects/" + mangleClaudePath(folder) + "/memory/"
			return agenttest.NoteCase{
				Files: map[string]string{
					dir + "MEMORY.md": "- [Port](port.md)", dir + "port.md": portNote,
					dir + "commits.md": "---\nname: commits\ndescription: Small commits\nmetadata:\n  node_type: memory\n  type: user\n---\nThe user prefers small commits. See [[port]].\n",
				},
				Folders: []string{folder, filepath.Join(home, "other")},
				Want: []agent.Note{
					port(dir+"port.md", folder),
					{ID: dir + "commits.md", Title: "Small commits", Text: "The user prefers small commits. See [[port]].", Folder: folder, OfUser: true},
				},
			}
		},
		"a folder that only the sessions beside the notes state": func(home string) agenttest.NoteCase {
			folder := filepath.Join(home, "work", "x")
			project := ".claude/projects/" + mangleClaudePath(folder)
			return agenttest.NoteCase{
				Files: map[string]string{
					project + "/memory/port.md": portNote,
					project + "/s1.jsonl":       fmt.Sprintf("{\"type\":\"summary\"}\n{\"cwd\":%q}\n", folder),
				},
				Want: []agent.Note{port(project+"/memory/port.md", folder)},
			}
		},
		"two folders with one name": func(home string) agenttest.NoteCase {
			folder := filepath.Join(home, "a.b")
			path := ".claude/projects/" + mangleClaudePath(folder) + "/memory/port.md"
			return agenttest.NoteCase{
				Files: map[string]string{path: portNote}, Folders: []string{folder, filepath.Join(home, "a-b")},
				Want: []agent.Note{port(path, "")},
			}
		},
		"a long name with a hash": func(home string) agenttest.NoteCase {
			folder := filepath.Join(home, strings.Repeat("long", 40), strings.Repeat("name", 20))
			path := ".claude/projects/" + mangleClaudePath(folder)[:claudeMangleMaxLength] + "-1x2y3z/memory/port.md"
			return agenttest.NoteCase{
				Files: map[string]string{path: portNote}, Folders: []string{folder},
				Want: []agent.Note{port(path, folder)},
			}
		},
		"another configuration folder, and one folder for all notes": func(home string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{
					"config/projects/-x/memory/port.md": portNote, "config/settings.json": `{"autoMemoryDirectory": "~/notes"}`,
					"notes/port.md": portNote, "notes/MEMORY.md": "index", ".claude/projects/-y/memory/port.md": portNote,
				},
				Env:  []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(home, "config")},
				Want: []agent.Note{port("config/projects/-x/memory/port.md", ""), port("notes/port.md", "")},
			}
		},
		"the setting gives a folder that LeapMux reads already": func(home string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{
					".claude/projects/-x/memory/port.md": portNote, ".claude/settings.json": `{"autoMemoryDirectory": "~/.claude/projects/-x/memory/"}`,
				},
				Want: []agent.Note{port(".claude/projects/-x/memory/port.md", "")},
			}
		},
	})
}
