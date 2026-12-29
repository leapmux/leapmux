package zcode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// readNotes reads the notes that ZCode wrote for each project.
func readNotes(ctx context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	home := q.Home()
	if home == "" {
		return nil, nil
	}
	cli := filepath.Join(home, ".zcode", "cli")
	projects := filepath.Join(cli, "memories", "projects")
	names, err := notefiles.FolderNames(projects)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	folders := append(slices.Clone(q.Folders), sessionFolders(ctx, filepath.Join(cli, "db", "db.sqlite"))...)
	byName := notefiles.NewNames(folders, projectFolderName, nil)
	r := notefiles.NewReader(home)
	for _, name := range names {
		if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(projects, name, "memory"), Of: byName.Folder(name)}, 0); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}

// projectFolderName is how ZCode turns the path of a project into the name of a folder.
func projectFolderName(path string) string {
	sum := sha256.Sum256([]byte(path))
	return filepath.Base(path) + "-" + hex.EncodeToString(sum[:])[:16]
}

// sessionFolders returns the folders of the sessions of ZCode. A failure costs only the suggestion
// of a repository.
func sessionFolders(ctx context.Context, path string) []string {
	db, err := sessionstore.OpenImmutable(ctx, path)
	if err != nil {
		return nil
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, "SELECT directory FROM session UNION SELECT owner_project_path FROM session WHERE owner_project_path IS NOT NULL")
	if err != nil {
		slog.Debug("cannot read the folders of the ZCode sessions", "error", err)
		return nil
	}
	defer func() { _ = rows.Close() }()
	var folders []string
	for rows.Next() {
		var folder string
		if rows.Scan(&folder) == nil {
			folders = append(folders, folder)
		}
	}
	if err := rows.Err(); err != nil {
		slog.Debug("cannot read every folder of the ZCode sessions", "error", err)
	}
	return folders
}
