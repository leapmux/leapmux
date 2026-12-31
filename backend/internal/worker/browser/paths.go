package browser

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/tabcreation"
)

// TabDirKind is a kind of per-tab directory under <DataDir>/browser/.
type TabDirKind string

const (
	// TabDirRecordings holds a tab's recordings.
	TabDirRecordings TabDirKind = "recordings"
	// TabDirDownloads holds the files that a tab's pages downloaded.
	TabDirDownloads TabDirKind = "downloads"
	// TabDirUploads holds the Worker's copies of the files that a tab's pages
	// received.
	TabDirUploads TabDirKind = "uploads"
	// TabDirDocuments holds staged offline HTML/SVG artifact documents for an
	// offline browser tab.
	TabDirDocuments TabDirKind = "documents"
)

// TabDirKinds are every kind of per-tab directory, for a close and for the
// manager's start sweep, which remove them all.
var TabDirKinds = []TabDirKind{TabDirRecordings, TabDirDownloads, TabDirUploads, TabDirDocuments}

// ProfileDir gives a persistent profile its own directory outside the tab sweeper.
func ProfileDir(dataDir, profileID string) (string, error) {
	if dataDir == "" {
		return "", errors.New("the Worker has no data directory for browser profiles")
	}
	return ChildDir(filepath.Join(dataDir, "browser", "profiles"), profileID)
}

// TabDir is the one helper that builds a per-tab path:
// <DataDir>/browser/<kind>/<tab_id>. It refuses a tab id that
// tabcreation.ValidTabID refuses before it joins anything, so no id reaches a
// path outside its directory.
func TabDir(dataDir string, kind TabDirKind, tabID string) (string, error) {
	switch kind {
	case TabDirRecordings, TabDirDownloads, TabDirUploads, TabDirDocuments:
	default:
		return "", fmt.Errorf("%q is not a kind of browser tab directory", kind)
	}
	if !tabcreation.ValidTabID(tabID) {
		return "", fmt.Errorf("%q is not a tab id", tabID)
	}
	return filepath.Join(dataDir, "browser", string(kind), tabID), nil
}

// ChildDir joins an id that the Worker generated (a recording, a download, a
// file chooser, an upload) under parent, with TabDir's rule.
func ChildDir(parent, id string) (string, error) {
	if !tabcreation.ValidTabID(id) {
		return "", fmt.Errorf("%q is not a valid directory id", id)
	}
	return filepath.Join(parent, id), nil
}

// removeDeadTabDirs removes, for every kind, the directory of each tab that
// live does not hold. A name that is not a tab id was not made by TabDir, so
// it stays.
func removeDeadTabDirs(dataDir string, live map[string]struct{}) {
	for _, kind := range TabDirKinds {
		root := filepath.Join(dataDir, "browser", string(kind))
		entries, err := os.ReadDir(root)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("browser: list the tab directories", "dir", root, "error", err)
			}
			continue
		}
		for _, entry := range entries {
			tabID := entry.Name()
			if _, ok := live[tabID]; ok {
				continue
			}
			dir, err := TabDir(dataDir, kind, tabID)
			if err != nil {
				continue
			}
			if err := os.RemoveAll(dir); err != nil {
				slog.Warn("browser: remove the directory of a closed tab", "dir", dir, "error", err)
			}
		}
	}
}
