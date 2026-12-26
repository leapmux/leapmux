package muse

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

// ownMemoryOff starts Muse Code without its own memory.
const ownMemoryOff = "MUSE_EXPERIMENTAL_MEMORY=0"

// readNotes reads the notes that Muse Code wrote for every project, for one project, and into a
// repository.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	r := notefiles.NewReader(q.Home())
	if data := q.XDGDataHome(); data != "" {
		memory := filepath.Join(data, "muse", "memory")
		if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(memory, "personal"), OfUser: true}, 0); err != nil {
			return nil, err
		}
		projects := filepath.Join(memory, "projects")
		names, err := notefiles.FolderNames(projects)
		if err != nil {
			return nil, err
		}
		byName := notefiles.NewNames(q.Folders, projectFolderName, nil)
		for _, name := range names {
			if err := r.AddFiles(notefiles.Folder{Root: filepath.Join(projects, name), Of: byName.Folder(name)}, 0); err != nil {
				return nil, err
			}
		}
	}
	for _, checkouts := range q.Checkouts {
		if err := r.AddCheckouts(checkouts, func(checkout string) error {
			return r.AddFiles(notefiles.Folder{Root: checkout, Below: filepath.Join(".agents", "memory"), Of: checkout}, 0)
		}); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}

// projectNameLength is where Muse Code cuts the readable part of a name.
const projectNameLength = 96

// projectFolderName is how Muse Code turns the path of a project into the name of a folder.
func projectFolderName(path string) string {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(path)) // It never fails.
	readable := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, strings.TrimPrefix(path, "/"))
	return fmt.Sprintf("%s-%016x", readable[:min(len(readable), projectNameLength)], hash.Sum64())
}
