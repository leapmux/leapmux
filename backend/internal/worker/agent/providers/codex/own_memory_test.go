package codex

import (
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const block = `# Task Group: payments-api tests

scope: the tests
applies_to: cwd=/work/payments-api; reuse_rule=safe

## Task 1: Find the port

### keywords

- port

## Reusable knowledge

- The port is 5433 [Task 1]
`
	note := agent.Note{
		ID: ".codex/memories/MEMORY.md#payments-api tests", Title: "payments-api tests", Folder: filepath.FromSlash("/work/payments-api"),
		Text: "scope: the tests\napplies_to: cwd=/work/payments-api; reuse_rule=safe\n\n## Reusable knowledge\n\n- The port is 5433 [Task 1]",
	}
	if !filepath.IsAbs(note.Folder) {
		note.Folder = "" // On Windows, this is no path.
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"the blocks, and no summary of a session": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{
					".codex/memories/MEMORY.md": block, ".codex/memories/memory_summary.md": "x", ".codex/memories/rollout_summaries/a.md": "x",
				},
				Want: []agent.Note{note},
			}
		},
		"another home folder": func(home string) agenttest.NoteCase {
			moved := note
			moved.ID = "codex/memories/MEMORY.md#payments-api tests"
			return agenttest.NoteCase{
				Files: map[string]string{"codex/memories/MEMORY.md": block}, Env: []string{"CODEX_HOME=" + filepath.Join(home, "codex")},
				Want: []agent.Note{moved},
			}
		},
		"a newer folder beside the known one": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{".codex/memories/MEMORY.md": block, ".codex/memories_v2/x.md": "x"}, Want: []agent.Note{note}}
		},
		"only a newer folder": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{".codex/memories_v2/x.md": "x"}, Unknown: true}
		},
		"an empty file and a newer folder": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{".codex/memories/MEMORY.md": "", ".codex/memories_v2/x.md": "x"}, Unknown: true}
		},
		"other headings": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{".codex/memories/MEMORY.md": "# Notes\n- x"}, Unknown: true}
		},
	})
}
