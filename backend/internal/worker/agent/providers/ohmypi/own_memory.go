package ohmypi

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v4"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
)

// readNotes reads the lessons that Oh My Pi wrote for each project. Another file beside them,
// memory_summary.md, is a summary of its sessions and no note.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	// No working directory: a relative path in a variable has no meaning here.
	agentDir, _, _ := agentDirectory(q.StoredSessionQuery, "")
	if agentDir == "" {
		return nil, nil
	}
	if !storesLessonsInFiles(agentDir) {
		return nil, agent.ErrUnknownNotes
	}
	memories := agentSubdir(q.StoredSessionQuery, "", "memories", envXDGStateHome)
	names, err := notefiles.FolderNames(memories)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	folders := slices.Clone(q.Folders)
	sessions := sessionsRoot(q.StoredSessionQuery, "")
	buckets, err := notefiles.FolderNames(sessions)
	if err != nil {
		slog.Debug("cannot read the folders of the Oh My Pi sessions", "error", err)
	}
	for _, bucket := range buckets {
		folders = append(folders, notefiles.SessionFolders(filepath.Join(sessions, bucket))...)
	}
	byName := notefiles.NewNames(folders, projectFolderName, nil)
	r := notefiles.NewReader(q.Home())
	for _, name := range names {
		if err := r.AddLessons(notefiles.Folder{Root: filepath.Join(memories, name), Of: byName.Folder(name)}, "learned.md"); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}

// projectFolderName is how omp turns the path of a project into the name of a folder of notes. Its
// folders of sessions follow another rule (see encodeSessionDirName).
func projectFolderName(path string) string {
	if path != "" && (path[0] == '/' || path[0] == '\\') {
		path = path[1:]
	}
	return "--" + replaceSeparators(path) + "--"
}

// storesLessonsInFiles reports whether omp keeps its lessons in files. The setting memory.backend
// can select a database or a service. The default is "off", and a file can still stand there from
// before.
func storesLessonsInFiles(agentDir string) bool {
	raw, err := regularfile.Read(filepath.Join(agentDir, "config.yml"), regularfile.ConfigLimit)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Debug("cannot read the settings of Oh My Pi", "error", err)
		}
		return true
	}
	var settings struct {
		Memory struct {
			Backend string `yaml:"backend"`
		} `yaml:"memory"`
	}
	if yaml.Unmarshal(raw, &settings) != nil {
		return true
	}
	return slices.Contains([]string{"", "off", "local"}, settings.Memory.Backend)
}
