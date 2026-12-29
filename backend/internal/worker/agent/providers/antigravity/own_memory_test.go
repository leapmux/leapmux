package antigravity

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	// The language server of the program wrote this form.
	note := func(kind string) string {
		return "---\ndescription: The port of the test database\ntype: " + kind + "\nupdated: \"2026-12-26\"\n---\n\n# Test database\n\nIt is 5433.\n"
	}
	const memory = ".gemini/antigravity/memory/"
	read := func(id string, ofUser bool) agent.Note {
		return agent.Note{ID: id, Title: "The port of the test database", Text: "# Test database\n\nIt is 5433.", OfUser: ofUser}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"for every project, and for one": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{
					memory + "global/topics/port.md": note("preference"), memory + "global/.lock": "",
					memory + "scopes/p1/topics/port.md": note("project"), memory + "scopes/p1/.lock": "",
				},
				Want: []agent.Note{read(memory+"global/topics/port.md", true), read(memory+"scopes/p1/topics/port.md", false)},
			}
		},
	})
}
