package qoder

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

// ownMemoryDirName is the folder of the notes, for every project and in the folder of one.
const ownMemoryDirName = "memory"

// readNotes reads the notes that Qoder wrote for every project and for one project.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	config := qoderConfigDir(q.StoredSessionQuery)
	if config == "" {
		return nil, nil
	}
	projects := filepath.Join(config, qoderProjectsDirName)
	names, err := notefiles.FolderNames(projects)
	if err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, func(name string) bool {
		_, err := os.Stat(filepath.Join(projects, name, ownMemoryDirName))
		return err != nil
	})
	folders := slices.Clone(q.Folders)
	for _, name := range names {
		folders = append(folders, notefiles.SessionFolders(filepath.Join(projects, name))...)
	}
	byName := notefiles.NewNames(folders, qoderProjectSlug, nil)
	r := notefiles.NewReader(q.Home())
	if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(config, ownMemoryDirName), OfUser: true}, 0); err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(projects, name, ownMemoryDirName), Of: byName.Folder(name)}, 0); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}
