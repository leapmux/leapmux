package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
	"github.com/leapmux/leapmux/util/pathutil"
)

// ownMemoryOff starts Claude Code without its own memory, also in its subagents.
const ownMemoryOff = "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"

// ownMemoryDirName is the folder of the notes in the folder of a project.
const ownMemoryDirName = "memory"

// readNotes reads the notes that Claude Code wrote: one folder for each project, and the one that
// the setting autoMemoryDirectory gives for all of them.
func readNotes(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	config := claudeConfigDir(q.StoredSessionQuery)
	if config == "" {
		return nil, nil
	}
	projects := filepath.Join(config, claudeProjectsDirName)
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
	// A longer name ends with a hash that LeapMux does not calculate.
	byName := notefiles.NewNames(folders, mangleClaudePath, func(name string) string {
		return name[:min(len(name), claudeMangleMaxLength)]
	})
	r := notefiles.NewReader(q.Home())
	moved := movedMemoryDir(config, q.Home())
	for _, name := range names {
		dir := filepath.Join(projects, name, ownMemoryDirName)
		if dir == moved {
			moved = ""
		}
		if err := r.AddFiles(notefiles.Folder{Root: dir, Of: byName.Folder(name)}, 0); err != nil {
			return nil, err
		}
	}
	if moved != "" {
		if err := r.AddFiles(notefiles.Folder{Root: moved}, 0); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}

// movedMemoryDir returns the folder of the setting autoMemoryDirectory, or an empty string.
func movedMemoryDir(config, home string) string {
	raw, err := regularfile.Read(filepath.Join(config, "settings.json"), regularfile.ConfigLimit)
	if err != nil {
		return ""
	}
	var settings struct {
		AutoMemoryDirectory string `json:"autoMemoryDirectory"`
	}
	if json.Unmarshal(raw, &settings) != nil || settings.AutoMemoryDirectory == "" {
		return ""
	}
	dir := pathutil.ExpandHome(settings.AutoMemoryDirectory, home)
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}
