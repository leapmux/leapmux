package notefiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// Names finds the folder that a program turned into a name. Most of the names lose something, so
// nobody can turn one back. It applies the rule of the program to each folder that LeapMux knows.
type Names struct {
	folders map[string]string // Empty when two folders have the name.
	key     func(string) string
}

// NewNames applies the rule of a program to each folder. key makes two names comparable, such as
// for a name that the program cut. nil compares the whole names.
func NewNames(folders []string, nameOf func(folder string) string, key func(name string) string) Names {
	if key == nil {
		key = func(name string) string { return name }
	}
	names := Names{folders: map[string]string{}, key: key}
	for _, folder := range folders {
		if strings.TrimSpace(folder) == "" {
			continue
		}
		folder = filepath.Clean(folder)
		name := key(nameOf(folder))
		if known, ok := names.folders[name]; ok && known != folder {
			names.folders[name] = ""
		} else {
			names.folders[name] = folder
		}
	}
	return names
}

// Folder returns the folder with a name. It is empty when no folder has the name, and when two
// have it.
func (n Names) Folder(name string) string { return n.folders[n.key(name)] }

// sessionsPerFolder is how many sessions SessionFolders reads. One is enough, unless two working
// folders share the name of the folder.
const sessionsPerFolder = 5

// SessionFolders returns the working folders that the newest sessions in a folder state. Each
// session is a file of JSON lines, and one of its first records has the member "cwd".
func SessionFolders(dir string) []string {
	entries, err := sessionstore.NewestEntries(dir, sessionsPerFolder, sessionstore.EntryItself(func(entry os.DirEntry) bool {
		return !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jsonl")
	}))
	if err != nil {
		return nil // Only the suggestion of a repository gets lost.
	}
	var folders []string
	for _, entry := range entries {
		lines, _, err := sessionstore.JSONLHead(entry.Path, sessionstore.JSONLProbeBytes)
		if err != nil {
			continue
		}
		for _, line := range lines {
			var record struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(line, &record) == nil && record.Cwd != "" {
				if !slices.Contains(folders, record.Cwd) {
					folders = append(folders, record.Cwd)
				}
				break
			}
		}
	}
	return folders
}
