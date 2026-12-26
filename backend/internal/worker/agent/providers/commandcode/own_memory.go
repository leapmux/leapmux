package commandcode

import (
	"context"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

const tasteFileName = "taste.md"

// readNotes reads what Command Code learned for every project and for one repository.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	home := userHome(q.StoredSessionQuery)
	if home == "" {
		return nil, nil
	}
	r := notefiles.NewReader(home)
	taste := filepath.Join(".commandcode", "taste")
	if err := addTaste(r, notefiles.Folder{Root: filepath.Join(home, taste), OfUser: true}); err != nil {
		return nil, err
	}
	for _, checkouts := range q.Checkouts {
		if err := r.AddCheckouts(checkouts, func(checkout string) error {
			if checkout == home {
				return nil // The folder of every project.
			}
			return addTaste(r, notefiles.Folder{Root: checkout, Below: taste, Of: checkout})
		}); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}

// addTaste adds the file of a folder and the one of each category.
func addTaste(r *notefiles.Reader, folder notefiles.Folder) error {
	if err := r.AddRules(folder, tasteFileName); err != nil {
		return err
	}
	categories, err := notefiles.FolderNames(filepath.Join(folder.Root, folder.Below))
	if err != nil {
		return err
	}
	for _, category := range categories {
		of := folder
		of.Below = filepath.Join(folder.Below, category)
		if err := r.AddRules(of, tasteFileName); err != nil {
			return err
		}
	}
	return nil
}
