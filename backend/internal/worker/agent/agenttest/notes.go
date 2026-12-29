package agenttest

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// NoteCase is a machine with the notes of one program.
type NoteCase struct {
	// Files are the contents by the path below the home folder.
	Files map[string]string
	// Prepare makes what a file with a text cannot be, such as a database.
	Prepare func(t *testing.T)
	Env     []string
	// Folders, Checkouts, and RepositoryKeys are the paths that LeapMux knows (see NoteQuery).
	Folders        []string
	Checkouts      [][]string
	RepositoryKeys map[string]string
	// Want are the notes, in any order. The time of a note is not compared.
	Want []agent.Note
	// Unknown says that the program stores its notes in a form that LeapMux does not know.
	Unknown bool
}

// RunNoteReader pins what a provider reads from the own memory of its program. Each case gets the
// path of its home folder. The read leaves every file and folder as it was, and a machine without
// the program has no note.
func RunNoteReader(t *testing.T, registration agent.Registration, cases map[string]func(home string) NoteCase) {
	t.Helper()
	require.NotNil(t, registration.OwnMemory.Notes)
	cases["a machine without the program"] = func(string) NoteCase { return NoteCase{} }
	for name, machine := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			tc := machine(home)
			for path, content := range tc.Files {
				full := filepath.Join(home, filepath.FromSlash(path))
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
				require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
			}
			if tc.Prepare != nil {
				tc.Prepare(t)
			}
			q := agent.NoteQuery{
				HomeDir: home, EnvEntries: append([]string{}, tc.Env...),
				Folders: tc.Folders, Checkouts: tc.Checkouts,
				RepositoryKey: func(_ context.Context, folder string) string { return tc.RepositoryKeys[folder] },
			}
			before := treeOf(t, home)
			notes, err := registration.OwnMemory.Notes.ReadNotes(t.Context(), q)
			assert.Equal(t, before, treeOf(t, home), "a reader changes nothing")
			if tc.Unknown {
				require.ErrorIs(t, err, agent.ErrUnknownNotes)
				assert.Empty(t, notes)
				return
			}
			require.NoError(t, err)
			for i := range notes {
				assert.False(t, notes[i].ModifiedAt.IsZero(), notes[i].ID)
				notes[i].ModifiedAt = time.Time{}
			}
			assert.ElementsMatch(t, tc.Want, notes)
		})
	}
}

// treeOf returns the mode of each folder and the mode, time, and size of each file below a path.
// Directory ModTime is omitted because NTFS flushes parent directory timestamps lazily when a
// directory is later enumerated, even by a read-only walk.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			tree[path] = info.Mode().String()
			return nil
		}
		tree[path] = info.Mode().String() + info.ModTime().String() + time.Duration(info.Size()).String()
		return nil
	}))
	return tree
}
