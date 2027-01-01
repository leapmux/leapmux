// Package stored holds the Go types of the JSON columns of the Automations in the database of the Worker. The
// generated queries read and write these types (see the overrides in sqlc.yaml).
//
// It is a package of its own, because the generated queries import it, and the tests of a package that automation
// uses import the generated queries.
package stored

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"slices"
)

// Folder is a folder that an agent or a terminal of a run created at its start: a new worktree or a scratch folder. It
// is one element of automation_runs.folders. The cleanup of old runs deletes these folders, and no other one.
//
// The start of the tab stores the element before the folder exists. So a start that ended early leaves an element whose
// folder is not there.
type Folder struct {
	// TabID is the agent or the terminal that created the folder. A tab creates at most one, so this is the key of the
	// element. A file in the Git directory of a worktree has the same ID.
	TabID string `json:"tab"`
	// Title is the title of this tab at its close. The cleanup writes it. It is empty for the own agent of the run.
	Title string `json:"title,omitempty"`
	// IsOwn says that this tab was the own agent of the run, and that the user reopened it since. The run has another own
	// agent then.
	IsOwn bool `json:"own,omitempty"`
	// Worktree is the canonical path of a new worktree. Empty for a scratch folder.
	Worktree string `json:"worktree,omitempty"`
	// Repository is the common Git directory of the repository of the worktree, and Branch is the branch that LeapMux
	// created with it.
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch,omitempty"`
	// ScratchID is scratch_folders.scratch_id. Empty for a worktree.
	ScratchID string `json:"scratch,omitempty"`
	// Kept is the reason why the last cleanup left the folder. Empty means that no cleanup looked at it yet. The next
	// cleanup tries again, because the reason can pass, unless StaysForGood is set.
	Kept           string `json:"kept,omitempty"`
	StaysForGood   bool   `json:"stays_for_good,omitempty"`
	DeletionFailed bool   `json:"deletion_failed,omitempty"`
}

// Ancestor is an Automation whose run created another one. It is one element of automations.ancestors, where the
// nearest one is the last one.
type Ancestor struct {
	ID string `json:"id"`
	// Name is the name at the moment of the creation.
	Name string `json:"name"`
}

// The types of the columns.
type (
	Folders   = list[Folder]
	Ancestors = list[Ancestor]
	// IDs are the IDs of agents or of Automations.
	IDs = list[string]
)

// list is a column with a JSON array. An empty list is "[]", because the columns take no NULL.
type list[T any] []T

// Value renders the list.
func (l list[T]) Value() (driver.Value, error) {
	if len(l) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal([]T(l))
	return string(raw), err
}

// Scan reads the list.
func (l *list[T]) Scan(column any) error {
	text, ok := column.(string)
	if !ok {
		return fmt.Errorf("read a list of an Automation: the column holds a %T", column)
	}
	if err := json.Unmarshal([]byte(text), (*[]T)(l)); err != nil {
		return fmt.Errorf("read a list of an Automation: %w", err)
	}
	return nil
}

// WithFolder returns the folders with folder, in the place of an earlier element of the same tab.
func WithFolder(folders Folders, folder Folder) Folders {
	if i := FolderOfTab(folders, folder.TabID); i >= 0 {
		folders[i] = folder
		return folders
	}
	return append(folders, folder)
}

// FolderOfTab returns the index of the folder that a tab created, or -1.
func FolderOfTab(folders Folders, tabID string) int {
	return slices.IndexFunc(folders, func(folder Folder) bool { return folder.TabID == tabID })
}
