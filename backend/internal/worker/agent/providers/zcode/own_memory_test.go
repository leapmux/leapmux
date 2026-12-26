package zcode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const note = "---\ndescription: The port of the test database\ntype: reference\n---\nIt is 5433.\n"
	const projects = ".zcode/cli/memories/projects/"
	read := func(folder, stated string) agent.Note {
		return agent.Note{ID: projects + folder + "/memory/port.md", Title: "The port of the test database", Text: "It is 5433.", Folder: stated}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"a folder that LeapMux knows, one of a session, and one of nobody": func(home string) agenttest.NoteCase {
			known, session, owner := filepath.Join(home, "a"), filepath.Join(home, "b"), filepath.Join(home, "c")
			files := map[string]string{projects + "gone-0123456789abcdef/memory/port.md": note, projects + "gone-0123456789abcdef/memory/MEMORY.md": "index"}
			want := []agent.Note{read("gone-0123456789abcdef", "")}
			for _, folder := range []string{known, session, owner} {
				files[projects+projectFolderName(folder)+"/memory/port.md"] = note
				want = append(want, read(projectFolderName(folder), folder))
			}
			return agenttest.NoteCase{Files: files, Folders: []string{known}, Want: want, Prepare: func(t *testing.T) {
				dir := filepath.Join(home, ".zcode", "cli", "db")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				db, err := sqlitedb.Open(filepath.Join(dir, "db.sqlite"), sqlitedb.Config{})
				require.NoError(t, err)
				_, err = db.Exec("CREATE TABLE session (id text, directory text not null, owner_project_path text)")
				require.NoError(t, err)
				_, err = db.Exec("INSERT INTO session VALUES ('1', ?, NULL), ('2', ?, ?)", session, session, owner)
				require.NoError(t, err)
				require.NoError(t, db.Close())
			}}
		},
		"a database of another form": func(home string) agenttest.NoteCase {
			folder := filepath.Join(home, "a")
			return agenttest.NoteCase{
				Files:   map[string]string{projects + projectFolderName(folder) + "/memory/port.md": note, ".zcode/cli/db/db.sqlite": "no database"},
				Folders: []string{folder}, Want: []agent.Note{read(projectFolderName(folder), folder)},
			}
		},
	})
}

// The names of real folders of the program follow this rule.
func TestProjectFolderName(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "app-70467eff2e0a2364", projectFolderName("/work/app"))
}
