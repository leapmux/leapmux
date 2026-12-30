package commandcode

import (
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const taste = "# Testing\n- Use a fake clock in every retry test. Confidence: 0.90\n"
	rule := func(id, folder string, ofUser bool) agent.Note {
		return agent.Note{ID: id + "#Testing", Title: "Testing", Text: "- Use a fake clock in every retry test.", Folder: folder, OfUser: ofUser}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"for every project, and in a repository": func(home string) agenttest.NoteCase {
			repository, tree := filepath.Join(home, "a"), filepath.Join(home, "tree")
			return agenttest.NoteCase{
				Files: map[string]string{
					".commandcode/taste/taste.md": taste,
					// Two rules of a real file stood without a heading.
					"a/.commandcode/taste/taste.md":        "- Write short names. Confidence: 0.85\n\n# cli\nSee [cli/taste.md](cli/taste.md)\n",
					"a/.commandcode/taste/cli/taste.md":    "# cli\n- Print no color. Confidence: 0.70\n",
					"tree/.commandcode/taste/taste.md":     "- Write short names. Confidence: 0.85\n\n# cli\nSee [cli/taste.md](cli/taste.md)\n",
					"tree/.commandcode/taste/cli/taste.md": "# cli\n- Print no color. Confidence: 0.75\n",
				},
				Checkouts: [][]string{{home}, {repository, tree}},
				Want: []agent.Note{
					rule(".commandcode/taste/taste.md", "", true),
					{ID: "a/.commandcode/taste/taste.md#Write short names.", Title: "Write short names.", Text: "Write short names.", Folder: repository},
					{ID: "a/.commandcode/taste/cli/taste.md#cli", Title: "cli", Text: "- Print no color.", Folder: repository},
				},
			}
		},
		"another form": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{".commandcode/taste/taste.md": "Text"}, Unknown: true}
		},
	})
}
