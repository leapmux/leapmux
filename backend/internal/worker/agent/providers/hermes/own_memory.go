package hermes

import (
	"context"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

// readNotes reads the notes that Hermes wrote about the user, and its other ones. It keeps one
// memory for all projects, so a note states no folder.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	home := profileHome(q.StoredSessionQuery)
	if home == "" {
		return nil, nil
	}
	r := notefiles.NewReader(q.Home())
	memories := filepath.Join(home, "memories")
	if err := r.AddSections(notefiles.Folder{Root: memories, OfUser: true}, "USER.md"); err != nil {
		return nil, err
	}
	if err := r.AddSections(notefiles.Folder{Root: memories}, "MEMORY.md"); err != nil {
		return nil, err
	}
	return r.Notes()
}
