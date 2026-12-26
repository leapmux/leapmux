package notefiles

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func write(t *testing.T, path, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// form reads one file with the reader of a form. The file has the name note.md.
type form struct {
	add     func(*Reader, Folder) error
	example string
	// notes are the titles of the example.
	notes []string
	// unknown says that text without a note has a form that nobody knows.
	unknown bool
}

var forms = map[string]form{
	"files": {
		add:     func(r *Reader, f Folder) error { return r.AddFiles(f, 2) },
		example: "---\ntype: project\ndescription: The port of the test database\n---\n\nThe test database of payments-api needs port 5433.\n",
		notes:   []string{"The port of the test database"},
	},
	"blocks": {
		add: func(r *Reader, f Folder) error {
			_, err := r.AddBlocks(f, "note.md")
			return err
		},
		example: "# Task Group: payments-api tests\n\nscope: the tests\napplies_to: cwd=/work/payments; reuse_rule=safe\n\n## Task 1: x\n\n### keywords\n- a\n\n## Reusable knowledge\n- Port 5433\n\n# Task Group: other\n\nscope: b\n",
		notes:   []string{"payments-api tests", "other"},
		unknown: true,
	},
	"lessons": {
		add:     func(r *Reader, f Folder) error { return r.AddLessons(f, "note.md") },
		example: "- The test database of payments-api needs port 5433. _(context: found while the integration tests failed)_\n- Commit often\n",
		notes:   []string{"The test database of payments-api needs port 5433.", "Commit often"},
		unknown: true,
	},
	"rules": {
		add:     func(r *Reader, f Folder) error { return r.AddRules(f, "note.md") },
		example: "# Testing\n- Use a fake clock in every retry test. Confidence: 0.90\n",
		notes:   []string{"Testing"},
		unknown: true,
	},
	"sections": {
		add:     func(r *Reader, f Folder) error { return r.AddSections(f, "note.md") },
		example: "The user prefers small commits.\n§\nRun the tests before each push.",
		notes:   []string{"The user prefers small commits.", "Run the tests before each push."},
	},
}

func read(t *testing.T, f form, folder Folder) ([]agent.Note, error) {
	t.Helper()
	r := NewReader(folder.Root)
	if err := f.add(r, folder); err != nil {
		return nil, err
	}
	return r.Notes()
}

func titles(notes []agent.Note) []string {
	out := make([]string, len(notes))
	for i, note := range notes {
		out[i] = note.Title
	}
	return out
}

func forEachForm(t *testing.T, run func(t *testing.T, f form)) {
	t.Helper()
	for name, f := range forms {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, f)
		})
	}
}

func TestEveryForm_ReadsItsExample(t *testing.T) {
	t.Parallel()
	forEachForm(t, func(t *testing.T, f form) {
		for name, content := range map[string]string{
			"as written": f.example, "with the line ends of Windows": strings.ReplaceAll(f.example, "\n", "\r\n"), "with a byte order mark": "\ufeff" + f.example,
		} {
			dir := t.TempDir()
			path := write(t, filepath.Join(dir, "note.md"), content)
			notes, err := read(t, f, Folder{Root: dir, Of: "/work/x", OfUser: true})
			require.NoError(t, err, name)
			assert.Equal(t, f.notes, titles(notes), name)
			info, err := os.Stat(path)
			require.NoError(t, err)
			for _, note := range notes {
				assert.NotEmpty(t, note.Text)
				assert.NotContains(t, note.Text, "\r")
				assert.Empty(t, note.Problem)
				assert.NotEmpty(t, note.Folder)
				assert.True(t, note.OfUser)
				assert.True(t, info.ModTime().Equal(note.ModifiedAt))
				assert.True(t, strings.HasPrefix(note.ID, "note.md"), note.ID)
			}
		}
	})
}

func TestEveryForm_AFolderOrAFileThatDoesNotExistHasNoNote(t *testing.T) {
	t.Parallel()
	forEachForm(t, func(t *testing.T, f form) {
		dir := t.TempDir()
		for _, folder := range []Folder{{Root: filepath.Join(dir, "none")}, {Root: dir}, {Root: dir, Below: "none/none"}} {
			notes, err := read(t, f, folder)
			require.NoError(t, err)
			assert.Empty(t, notes)
		}
	})
}

func TestEveryForm_AnEmptyFileHasNoNote(t *testing.T) {
	t.Parallel()
	forEachForm(t, func(t *testing.T, f form) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "note.md"), " \n\n")
		notes, err := read(t, f, Folder{Root: dir})
		require.NoError(t, err)
		assert.Empty(t, notes)
	})
}

// A file that has text and no note was written by a newer version of the program.
func TestEveryForm_AnUnknownForm(t *testing.T) {
	t.Parallel()
	forEachForm(t, func(t *testing.T, f form) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "note.md"), "Text without a mark.\n")
		notes, err := read(t, f, Folder{Root: dir})
		if f.unknown {
			assert.ErrorIs(t, err, agent.ErrUnknownNotes)
		} else {
			require.NoError(t, err)
			assert.Len(t, notes, 1)
		}
	})
}

// One damaged file is a row that nobody can select, and its name identifies it.
func TestEveryForm_AFileThatNobodyCanRead(t *testing.T) {
	t.Parallel()
	forEachForm(t, func(t *testing.T, f form) {
		for name, prepare := range map[string]func(t *testing.T, path string){
			"no UTF-8": func(t *testing.T, path string) { write(t, path, f.example+"\xff\xfe") },
			"2 MB":     func(t *testing.T, path string) { write(t, path, strings.Repeat("a", 2<<20)) },
			"a symbolic link": func(t *testing.T, path string) {
				if runtime.GOOS == "windows" {
					t.Skip("a symbolic link needs a right on Windows")
				}
				require.NoError(t, os.Symlink(write(t, filepath.Join(t.TempDir(), "other.md"), f.example), path))
			},
			"a directory": func(t *testing.T, path string) {
				if strings.HasPrefix(f.example, "---") {
					t.Skip("a folder of files leaves the folders in it out")
				}
				require.NoError(t, os.Mkdir(path, 0o755))
			},
		} {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				prepare(t, filepath.Join(dir, "note.md"))
				notes, err := read(t, f, Folder{Root: dir})
				require.NoError(t, err)
				require.Len(t, notes, 1)
				assert.Equal(t, "note.md", notes[0].Title)
				assert.NotEmpty(t, notes[0].Problem)
				assert.Empty(t, notes[0].Text)
			})
		}
	})
}

// A repository can hold a link that leads out of it.
func TestAFolderOfARepositoryStaysInsideIt(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a right on Windows")
	}
	outside, repository := t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "note.md"), "Private")
	require.NoError(t, os.Mkdir(filepath.Join(repository, ".agents"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(repository, ".agents", "memory")))

	r := NewReader(t.TempDir())
	require.NoError(t, r.AddFiles(Folder{Root: repository, Below: ".agents/memory", Of: repository}, 0))
	notes, err := r.Notes()
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.NotEmpty(t, notes[0].Problem)
	assert.Empty(t, notes[0].Text)

	// The user can link the folder of a program itself.
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(outside, link))
	r = NewReader(t.TempDir())
	require.NoError(t, r.AddFiles(Folder{Root: link}, 0))
	notes, err = r.Notes()
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, "Private", notes[0].Text)
}

// changing writes the file again while somebody reads it, times times.
type changing struct {
	openFolder
	times int
}

func (c *changing) Open(name string) (*os.File, error) {
	if c.times > 0 {
		c.times--
		if err := os.WriteFile(filepath.Join(c.path, name), fmt.Appendf(nil, "Version %d, longer by %s", c.times, strings.Repeat("x", c.times+1)), 0o600); err != nil {
			return nil, err
		}
	}
	return c.openFolder.Open(name)
}

func TestReadFile_WhileTheProgramWrites(t *testing.T) {
	t.Parallel()
	for times, readable := range map[int]bool{1: true, 2: false} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "note.md"), "First")
		open, err := (Folder{Root: dir}).open()
		require.NoError(t, err)
		read, ok := readFile(&changing{openFolder: open, times: times}, "note.md", "note.md")
		require.NoError(t, open.Close())
		require.True(t, ok)
		assert.Equal(t, readable, read.problem == "", read.problem)
		assert.Equal(t, readable, strings.HasPrefix(read.text, "Version 0"), read.text)
	}
}

func TestNotes_TooMany(t *testing.T) {
	t.Parallel()
	for n, tooMany := range map[int]bool{maxNotes: false, maxNotes + 1: true} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "note.md"), strings.Repeat("- Lesson\n", n))
		r := NewReader(dir)
		require.NoError(t, r.AddLessons(Folder{Root: dir}, "note.md"))
		notes, err := r.Notes()
		if tooMany {
			require.ErrorIs(t, err, agent.ErrTooManyNotes)
			assert.Empty(t, notes)
			continue
		}
		require.NoError(t, err)
		assert.Len(t, notes, n)
	}
}

func TestNotes_TooMuchText(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range 9 {
		write(t, filepath.Join(dir, fmt.Sprintf("n%d.md", i)), strings.Repeat("a", maxFileBytes))
	}
	r := NewReader(dir)
	require.NoError(t, r.AddFiles(Folder{Root: dir}, 0))
	_, err := r.Notes()
	require.ErrorIs(t, err, agent.ErrTooManyNotes)
}

func TestID(t *testing.T) {
	t.Parallel()
	home, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, "a", "note.md"), "- Same\n- Same\n- Other\n")
	path := write(t, filepath.Join(outside, "note.md"), "- Same\n")
	r := NewReader(home)
	require.NoError(t, r.AddLessons(Folder{Root: filepath.Join(home, "a")}, "note.md"))
	require.NoError(t, r.AddLessons(Folder{Root: outside}, "note.md"))
	notes, err := r.Notes()
	require.NoError(t, err)
	ids := make([]string, len(notes))
	for i, note := range notes {
		ids[i] = note.ID
	}
	assert.Equal(t, []string{"a/note.md#Same", "a/note.md#Same#2", "a/note.md#Other", filepath.ToSlash(path) + "#Same"}, ids)
}

func TestTitles(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "One line of a title", oneLine("One line\n  of a\ttitle\n"))
	long := oneLine(strings.Repeat("ä", contracts.MemoryLimitsEntryTitleMaxBytes))
	assert.LessOrEqual(t, len(long), contracts.MemoryLimitsEntryTitleMaxBytes)
	assert.True(t, strings.HasSuffix(long, "ä…"), long)

	assert.Equal(t, strings.Repeat("a", 80), partTitle(strings.Repeat("a", 80)))
	assert.Equal(t, strings.Repeat("a", 79)+"…", partTitle(strings.Repeat("a", 81)))
	assert.LessOrEqual(t, len(partTitle(strings.Repeat("漢", 80))), contracts.MemoryLimitsEntryTitleMaxBytes)
}
