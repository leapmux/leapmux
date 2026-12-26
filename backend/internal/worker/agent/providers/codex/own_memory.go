package codex

import (
	"context"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

// readNotes reads the notes that Codex made of its sessions. They stand in one file.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	home := codexHome(q.StoredSessionQuery)
	if home == "" {
		return nil, nil
	}
	r := notefiles.NewReader(q.Home())
	found, err := r.AddBlocks(notefiles.Folder{Root: filepath.Join(home, "memories")}, "MEMORY.md")
	if err != nil {
		return nil, err
	}
	if found == 0 {
		// A newer Codex can store its notes there.
		if _, err := os.Stat(filepath.Join(home, "memories_v2")); err == nil {
			return nil, agent.ErrUnknownNotes
		}
	}
	return r.Notes()
}
