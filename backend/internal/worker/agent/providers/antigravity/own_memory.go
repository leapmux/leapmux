package antigravity

import (
	"context"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

// readNotes reads the notes that Antigravity wrote for every project and for one scope. The name of
// a scope is no path, so its notes state no folder.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	home := q.Home()
	if home == "" {
		return nil, nil
	}
	const topics = "topics"
	r := notefiles.NewReader(home)
	memory := filepath.Join(home, ".gemini", "antigravity", "memory")
	if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(memory, "global", topics), OfUser: true}, 0); err != nil {
		return nil, err
	}
	scopes := filepath.Join(memory, "scopes")
	names, err := notefiles.FolderNames(scopes)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(scopes, name, topics)}, 0); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}
