package notefiles

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestNoteOfFile(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		content string
		title   string
		text    string
		ofUser  bool
	}{
		"a description wins":                 {"---\nname: port\ndescription: The port\n---\n# Heading\n\nText", "The port", "# Heading\n\nText", false},
		"the name without a description":     {"---\nname: port\n---\nText", "port", "Text", false},
		"the heading without a front matter": {"# Test database\nHow the tests reach it.\n\n## Port\n- 5433\n", "Test database", "How the tests reach it.\n\n## Port\n- 5433", false},
		"only a heading":                     {"---\nschema_version: 2\ntype: user\n---\n\n# The user prefers small commits.\n", "The user prefers small commits.", "The user prefers small commits.", true},
		"text above the heading stays":       {"Intro\n\n# Heading\nText", "Heading", "Intro\n\n# Heading\nText", false},
		"the name of the file":               {"Just text", "my-note", "Just text", false},
		"the type in the metadata":           {"---\ndescription: d\nmetadata:\n  node_type: memory\n  type: user\n---\nText", "d", "Text", true},
		"another type":                       {"---\ndescription: d\ntype: feedback\n---\nText", "d", "Text", false},
		"a description of two lines":         {"---\ndescription: |\n  The port\n  of the database\n---\nText", "The port of the database", "Text", false},
		"nothing below the front matter":     {"---\ndescription: The port is 5433\n---\n", "The port is 5433", "The port is 5433", false},
		"no line end after the front matter": {"---\ndescription: The port is 5433\n---", "The port is 5433", "The port is 5433", false},
		"a rule and no front matter":         {"---\nText below a line", "my-note", "---\nText below a line", false},
		"an empty front matter":              {"---\n---\nText", "my-note", "Text", false},
		"a line inside the text":             {"---\ndescription: d\n---\nOne\n\n---\n\nTwo", "d", "One\n\n---\n\nTwo", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			note, err := noteOfFile("my-note.md", tc.content, 2)
			require.NoError(t, err)
			assert.Equal(t, tc.title, note.Title)
			assert.Equal(t, tc.text, note.Text)
			assert.Equal(t, tc.ofUser, note.OfUser)
		})
	}

	long, err := noteOfFile("n.md", "---\ndescription: "+strings.Repeat("a", 300)+"\n---\nText", 0)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("a", contracts.MemoryLimitsEntryTitleMaxBytes-len("…"))+"…", long.Title)

	// A heading that does not fit into a title stays in the text, or the rest of it would be gone.
	heading := strings.Repeat("a", 300)
	cutHeading, err := noteOfFile("n.md", "# "+heading+"\n\nBody", 0)
	require.NoError(t, err)
	assert.Contains(t, cutHeading.Text, heading)
}

func TestAddFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"MEMORY.md": "- [Port](port.md)", "port.md": "# Port\n5433", "UPPER.MD": "# Upper\ntext", "notes.txt": "no", "damaged.md": "---\na: [\n---\nText", "empty.md": "",
		"deeper/note.md": "# Deeper\ntext",
	} {
		write(t, filepath.Join(dir, filepath.FromSlash(name)), content)
	}
	r := NewReader(dir)
	require.NoError(t, r.AddFiles(Folder{Root: dir}, 0))
	notes, err := r.Notes()
	require.NoError(t, err)
	assert.Equal(t, []string{"Upper", "damaged.md", "Port"}, titles(notes))
	assert.NotEmpty(t, notes[1].Problem)
}

func TestAddFiles_AnotherSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.md"), "---\nschema_version: 3\n---\n# A fact")
	require.ErrorIs(t, NewReader(dir).AddFiles(Folder{Root: dir}, 2), agent.ErrUnknownNotes)
	require.NoError(t, NewReader(dir).AddFiles(Folder{Root: dir}, 0), "this program states no version")
}

func TestAddBlocks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	project := filepath.Join(dir, "work", "payments-api")
	home := filepath.Join(dir, "home", "u")
	write(t, filepath.Join(dir, "MEMORY.md"), `# Task Group: payments-api tests

scope: the tests
applies_to: cwd=`+project+`; reuse_rule=safe

## Task 1: Find the port

### rollout_summary_files

- rollout_summaries/a.md

### keywords

- port

## User preferences

- small commits [Task 1]

## Task 2: Another one

### keywords

- x

## Reusable knowledge

- The port is 5433 [Task 1]

# Task Group: a workflow

applies_to: cwd=several folders; reuse_rule=none

# Task Group: below the home folder
applies_to: cwd=~/work/x
`)
	r := NewReader(home)
	found, err := r.AddBlocks(Folder{Root: dir}, "MEMORY.md")
	require.NoError(t, err)
	assert.Equal(t, 3, found)
	notes, err := r.Notes()
	require.NoError(t, err)
	require.Len(t, notes, 3)
	assert.Equal(t, "payments-api tests", notes[0].Title)
	assert.Equal(t, `scope: the tests
applies_to: cwd=`+project+`; reuse_rule=safe

## User preferences

- small commits [Task 1]

## Reusable knowledge

- The port is 5433 [Task 1]`, notes[0].Text)
	assert.Equal(t, project, notes[0].Folder)
	assert.Empty(t, notes[1].Folder, "this is no path")
	assert.Equal(t, filepath.Join(home, "work", "x"), notes[2].Folder)

	found, err = r.AddBlocks(Folder{Root: dir}, "none.md")
	require.NoError(t, err)
	assert.Zero(t, found)
}

func TestAddRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "taste.md"), `- Write the reason, not the history. Use few words. Confidence: 0.85
- No emoji. Confidence: 1

# Testing
- Use a fake clock in every retry test. Confidence: 0.90
- Name the case
  in the test. Confidence: .5

# cli
See [cli/taste.md](cli/taste.md)

# Empty
`)
	r := NewReader(dir)
	require.NoError(t, r.AddRules(Folder{Root: dir}, "taste.md"))
	notes, err := r.Notes()
	require.NoError(t, err)
	assert.Equal(t, []string{"Write the reason, not the history.", "No emoji.", "Testing"}, titles(notes))
	assert.Equal(t, "Write the reason, not the history. Use few words.", notes[0].Text)
	assert.Equal(t, "- Use a fake clock in every retry test.\n- Name the case\n  in the test.", notes[2].Text)

	write(t, filepath.Join(dir, "links.md"), "# cli\nSee [cli/taste.md](cli/taste.md)\n")
	r = NewReader(dir)
	require.NoError(t, r.AddRules(Folder{Root: dir}, "links.md"), "a file that only points at others has a known form")
}

func TestAddSections(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "MEMORY.md"), "Run the tests before each push.\n§\nThe build of payments-api:\n\n- needs port 5433\n- § is a sign in the text\n§\n§\n")
	r := NewReader(dir)
	require.NoError(t, r.AddSections(Folder{Root: dir}, "MEMORY.md"))
	notes, err := r.Notes()
	require.NoError(t, err)
	assert.Equal(t, []string{"Run the tests before each push.", "The build of payments-api:"}, titles(notes))
	assert.Equal(t, "The build of payments-api:\n\n- needs port 5433\n- § is a sign in the text", notes[1].Text)
}

func TestNames(t *testing.T) {
	t.Parallel()
	dashes := func(folder string) string { return strings.ReplaceAll(filepath.ToSlash(folder), "/", "-") }
	folders := []string{"/work/a", "/work/a/", "/work/b/c", "/work/b-c", "", "/work/b-c"}
	names := NewNames(folders, dashes, nil)
	assert.Equal(t, filepath.FromSlash("/work/a"), names.Folder("-work-a"), "one folder in two spellings is one folder")
	assert.Empty(t, names.Folder("-work-b-c"), "two folders have this name")
	assert.Empty(t, names.Folder("-work-d"))

	cut := func(name string) string { return name[:min(len(name), 6)] }
	names = NewNames([]string{"/work/a"}, dashes, cut)
	assert.Equal(t, filepath.FromSlash("/work/a"), names.Folder("-work-a-with-a-hash"))
}

func TestFolderNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "b", "x"), "")
	write(t, filepath.Join(dir, "a", "x"), "")
	write(t, filepath.Join(dir, "file"), "")
	names, err := FolderNames(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, names)
	names, err = FolderNames(filepath.Join(dir, "none"))
	require.NoError(t, err)
	assert.Empty(t, names)
}

// Each worktree has a copy of the notes that stand in the repository.
func TestAddCheckouts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"main/n/a.md": "# A\nOne", "main/n/b.md": "# B\nTwo",
		"tree/n/a.md": "# A\nOne", "tree/n/b.md": "# B\nThree", "tree/n/c.md": "# C\nFour",
	} {
		write(t, filepath.Join(dir, filepath.FromSlash(name)), content)
	}
	r := NewReader(dir)
	require.NoError(t, r.AddCheckouts([]string{filepath.Join(dir, "main"), filepath.Join(dir, "tree"), filepath.Join(dir, "gone")}, func(checkout string) error {
		return r.AddFiles(Folder{Root: checkout, Below: "n", Of: checkout}, 0)
	}))
	notes, err := r.Notes()
	require.NoError(t, err)
	var ids []string
	for _, note := range notes {
		ids = append(ids, note.ID)
	}
	assert.Equal(t, []string{"main/n/a.md", "main/n/b.md", "tree/n/b.md", "tree/n/c.md"}, ids)
}
