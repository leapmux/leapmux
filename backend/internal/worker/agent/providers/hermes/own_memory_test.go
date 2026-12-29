package hermes

import (
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	// The memory tool of the program wrote this form.
	const memory = "Run the tests before each push.\n§\nThe build of payments-api:\n\n- needs port 5433\n- § is a sign in the text"
	want := func(dir string) []agent.Note {
		return []agent.Note{
			{ID: dir + "/USER.md#The user prefers small commits.", Title: "The user prefers small commits.", Text: "The user prefers small commits.", OfUser: true},
			{ID: dir + "/MEMORY.md#Run the tests before each push.", Title: "Run the tests before each push.", Text: "Run the tests before each push."},
			{ID: dir + "/MEMORY.md#The build of payments-api:", Title: "The build of payments-api:", Text: "The build of payments-api:\n\n- needs port 5433\n- § is a sign in the text"},
		}
	}
	files := func(dir string) map[string]string {
		return map[string]string{dir + "/USER.md": "The user prefers small commits.", dir + "/MEMORY.md": memory, dir + "/MEMORY.md.lock": ""}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"both files": func(home string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: files(".hermes/memories"), Env: []string{"HERMES_HOME=" + filepath.Join(home, ".hermes")}, Want: want(".hermes/memories")}
		},
		"the active profile": func(home string) agenttest.NoteCase {
			f := files("h/profiles/work/memories")
			f["h/active_profile"], f["h/memories/USER.md"] = "work\n", "Another profile."
			return agenttest.NoteCase{Files: f, Env: []string{"HERMES_HOME=" + filepath.Join(home, "h")}, Want: want("h/profiles/work/memories")}
		},
	})
}
