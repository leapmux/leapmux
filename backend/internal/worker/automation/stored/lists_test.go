package stored

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The columns hold the JSON forms that the comments of 00001_initial.sql give.
func TestLists_TheFormOfEachColumn(t *testing.T) {
	t.Parallel()
	folders := Folders{
		{TabID: "own", Worktree: "/w/a", Repository: "/r/.git", Branch: "automation/a", Kept: "2 changed files", StaysForGood: true},
		{TabID: "helper", Title: "Helper", ScratchID: "s-1", Kept: "a tab uses it"},
	}
	text, err := folders.Value()
	require.NoError(t, err)
	assert.Equal(t, `[{"tab":"own","worktree":"/w/a","repository":"/r/.git","branch":"automation/a","kept":"2 changed files","stays_for_good":true},`+
		`{"tab":"helper","title":"Helper","scratch":"s-1","kept":"a tab uses it"}]`, text)
	var readFolders Folders
	require.NoError(t, readFolders.Scan(text))
	assert.Equal(t, folders, readFolders)

	text, err = Ancestors{{ID: "far", Name: "One"}, {ID: "near", Name: "Two"}}.Value()
	require.NoError(t, err)
	assert.Equal(t, `[{"id":"far","name":"One"},{"id":"near","name":"Two"}]`, text)

	text, err = IDs{"a", "b"}.Value()
	require.NoError(t, err)
	assert.Equal(t, `["a","b"]`, text)
}

func TestLists_AnEmptyListAndAWrongColumn(t *testing.T) {
	t.Parallel()
	for _, empty := range []IDs{nil, {}} {
		text, err := empty.Value()
		require.NoError(t, err)
		assert.Equal(t, "[]", text)
	}
	var ids IDs
	require.NoError(t, ids.Scan("[]"))
	assert.Empty(t, ids)
	for _, wrong := range []any{nil, 7, []byte("[]"), "", "{", `{"id":"a"}`, `[1]`} {
		assert.Error(t, ids.Scan(wrong), "%v", wrong)
	}
}

// Two tabs can plan the same path at the same moment, and only one of them creates the worktree. So each of them keeps an
// element of its own.
func TestWithFolder(t *testing.T) {
	t.Parallel()
	folders := WithFolder(nil, Folder{TabID: "own", Worktree: "/w/a"})
	folders = WithFolder(folders, Folder{TabID: "helper", Worktree: "/w/a"})
	folders = WithFolder(folders, Folder{TabID: "terminal", ScratchID: "s-1"})
	assert.Equal(t, Folders{{TabID: "own", Worktree: "/w/a"}, {TabID: "helper", Worktree: "/w/a"}, {TabID: "terminal", ScratchID: "s-1"}}, folders)
	folders = WithFolder(folders, Folder{TabID: "helper", Worktree: "/w/b"})
	assert.Equal(t, Folders{{TabID: "own", Worktree: "/w/a"}, {TabID: "helper", Worktree: "/w/b"}, {TabID: "terminal", ScratchID: "s-1"}}, folders)

	assert.Equal(t, 1, FolderOfTab(folders, "helper"))
	assert.Equal(t, -1, FolderOfTab(folders, "another"))
}
