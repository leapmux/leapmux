package ohmypi

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const lesson = "- The test database of payments-api needs port 5433. _(context: found while the integration tests failed)_\n"
	read := func(id, folder string) agent.Note {
		return agent.Note{
			ID: id + "#The test database of payments-api needs port 5433.", Title: "The test database of payments-api needs port 5433.",
			Text: "The test database of payments-api needs port 5433. _(context: found while the integration tests failed)_", Folder: folder,
		}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"a folder that LeapMux knows, and one of a session": func(home string) agenttest.NoteCase {
			known, session := filepath.Join(home, "a"), filepath.Join(home, "b")
			memories := ".omp/agent/memories/"
			return agenttest.NoteCase{
				Files: map[string]string{
					memories + projectFolderName(known) + "/learned.md": lesson, memories + projectFolderName(known) + "/memory_summary.md": "x",
					memories + projectFolderName(session) + "/learned.md": lesson, memories + "--gone--/learned.md": lesson,
					".omp/agent/sessions/-b/1_s.jsonl": fmt.Sprintf("{\"type\":\"title\"}\n{\"type\":\"session\",\"cwd\":%q}\n", session),
				},
				Folders: []string{known},
				Want: []agent.Note{
					read(memories+projectFolderName(known)+"/learned.md", known), read(memories+projectFolderName(session)+"/learned.md", session),
					read(memories+"--gone--/learned.md", ""),
				},
			}
		},
		"a named profile": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{".omp/profiles/work/agent/memories/--x--/learned.md": lesson}, Env: []string{"OMP_PROFILE=work"},
				Want: []agent.Note{read(".omp/profiles/work/agent/memories/--x--/learned.md", "")},
			}
		},
		"local storage": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files: map[string]string{".omp/agent/config.yml": "memory:\n  backend: local\n", ".omp/agent/memories/--x--/learned.md": lesson},
				Want:  []agent.Note{read(".omp/agent/memories/--x--/learned.md", "")},
			}
		},
		"another storage": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{
				Files:   map[string]string{".omp/agent/config.yml": "memory:\n  backend: mnemopi\n", ".omp/agent/memories/--x--/learned.md": lesson},
				Unknown: true,
			}
		},
		"another form": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{".omp/agent/memories/--x--/learned.md": "1. A lesson\n"}, Unknown: true}
		},
	})
}

// On Linux and macOS, the notes stand in the state folder once that folder exists.
func TestReadNotes_TheStateFolder(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("omp does not move its files on Windows")
	}
	home := t.TempDir()
	state := filepath.Join(home, "state", "omp", "memories", "--x--")
	require.NoError(t, os.MkdirAll(state, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(state, "learned.md"), []byte("- A lesson\n"), 0o600))
	notes, err := readNotes(t.Context(), agent.NoteQuery{
		HomeDir: home, EnvEntries: []string{"XDG_STATE_HOME=" + filepath.Join(home, "state")},
	})
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, "state/omp/memories/--x--/learned.md#A lesson", notes[0].ID)
}
