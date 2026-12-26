// Package notefiles reads the notes that agent programs keep in Markdown files.
//
// The programs use four forms, and this package has one reader for each:
//   - Files: one note in each file, with an optional front matter.
//   - Blocks: one note below each heading "# Task Group" of one file.
//   - Bullets: one note for each bullet, or for each heading with its bullets.
//   - Sections: notes that a line with only "§" separates.
//
// The package of a provider states its folders, its rule for the name of a folder, and its form.
// Nothing here changes, creates, or locks a file of a program.
package notefiles

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

const (
	// maxFileBytes is the longest file of notes. A program itself writes far smaller ones: the
	// longest that somebody saw had 629 KB.
	maxFileBytes = 1 << 20
	// maxNotes is the most notes of one program. A list beyond it helps nobody.
	maxNotes = 2000
	// maxTextBytes is the most text of one program. The list has to fit into one message.
	maxTextBytes = 8 << 20
	// partTitleRunes is the longest title that comes from the text of a note.
	partTitleRunes = 80
)

// Folder is a folder that holds notes.
type Folder struct {
	// Root is the path of a folder that the user or the program chose. It can be a symbolic link,
	// because people link their configuration folders.
	Root string
	// Below is a path under Root. It cannot leave Root, so the files of a repository cannot lead
	// the reader out of the repository.
	Below string
	// Of is the working folder that the notes belong to. Empty when it is not known.
	Of string
	// OfUser says that the notes hold for every project.
	OfUser bool
}

func (f Folder) path() string { return filepath.Join(f.Root, f.Below) }

// Reader collects the notes of one program.
type Reader struct {
	home  string
	notes []agent.Note
	ids   map[string]int
}

// NewReader returns an empty Reader. The IDs of the notes are the paths below home.
func NewReader(home string) *Reader {
	return &Reader{home: home, ids: map[string]int{}}
}

// Notes returns what the reader found.
func (r *Reader) Notes() ([]agent.Note, error) {
	size := 0
	for _, note := range r.notes {
		size += len(note.ID) + len(note.Title) + len(note.Text)
	}
	if len(r.notes) > maxNotes || size > maxTextBytes {
		return nil, agent.ErrTooManyNotes
	}
	return r.notes, nil
}

// AddCheckouts adds the notes that stand in each checkout of one repository. A note that an earlier
// checkout has at the same place with the same text counts once.
func (r *Reader) AddCheckouts(checkouts []string, add func(checkout string) error) error {
	type copied struct{ path, text, problem string }
	seen := map[copied]bool{}
	for _, checkout := range checkouts {
		before := len(r.notes)
		if err := add(checkout); err != nil {
			return err
		}
		kept := r.notes[:before]
		for _, note := range r.notes[before:] {
			path := strings.TrimPrefix(note.ID, r.id(checkout))
			if key := (copied{path, note.Text, note.Problem}); !seen[key] {
				seen[key] = true
				kept = append(kept, note)
			}
		}
		r.notes = kept
	}
	return nil
}

// id returns the path of a file below the home folder, or its whole path when it is elsewhere.
func (r *Reader) id(path string) string {
	if rel, err := filepath.Rel(r.home, path); err == nil && r.home != "" && filepath.IsLocal(rel) {
		path = rel
	}
	return filepath.ToSlash(path)
}

// file is the content of one file, or the reason why nobody can read it.
type file struct {
	path       string
	text       string
	problem    string
	modifiedAt time.Time
}

// openFolder is an open folder. Its methods never leave it.
type openFolder struct {
	*os.Root
	path string
}

// Open opens a regular file, and never waits for a writer of a FIFO.
func (f openFolder) Open(name string) (*os.File, error) {
	opened, _, err := regularfile.OpenIn(f.Root, name)
	return opened, err
}

// open opens a folder of notes. The error is fs.ErrNotExist when there is none.
func (f Folder) open() (openFolder, error) {
	root, err := os.OpenRoot(f.Root)
	if err != nil || f.Below == "" {
		return openFolder{Root: root, path: f.path()}, err
	}
	defer func() { _ = root.Close() }()
	below, err := root.OpenRoot(f.Below)
	return openFolder{Root: below, path: f.path()}, err
}

// use opens a folder for a function. A folder that nobody can open becomes one row.
func (r *Reader) use(folder Folder, read func(openFolder) error) error {
	open, err := folder.open()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		r.addUnreadable(file{path: folder.path(), problem: err.Error()}, folder)
		return nil
	}
	defer func() { _ = open.Close() }()
	return read(open)
}

// read reads one file. A file that does not exist gives ok == false.
func (f openFolder) read(name string) (read file, ok bool) {
	return readFile(f, filepath.Join(f.path, name), name)
}

func readFile(root sessionstore.RegularFileRoot, path, name string) (read file, ok bool) {
	read.path = path
	info, err := root.Lstat(name)
	var data []byte
	if err == nil {
		read.modifiedAt = info.ModTime()
		data, err = sessionstore.ReadRegularFile(root, name, maxFileBytes)
		if err != nil && info.Mode().IsRegular() && info.Size() <= maxFileBytes {
			// The program can write the file at this moment, so look once more.
			data, err = sessionstore.ReadRegularFile(root, name, maxFileBytes)
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return file{}, false
	case err != nil:
		read.problem = err.Error()
	case !utf8.Valid(data):
		read.problem = "the file is no text in UTF-8"
	default:
		read.text = strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n")
	}
	return read, true
}

// add adds a note of a file. part is the title of a part, or empty for the whole file.
func (r *Reader) add(f file, folder Folder, part string, note agent.Note) {
	id := r.id(f.path)
	if part != "" {
		id += "#" + part
	}
	r.ids[id]++
	if n := r.ids[id]; n > 1 {
		id += "#" + strconv.Itoa(n)
	}
	note.ID = id
	note.Folder = cmp.Or(note.Folder, folder.Of)
	note.OfUser = note.OfUser || folder.OfUser
	note.Problem, note.ModifiedAt = f.problem, f.modifiedAt
	r.notes = append(r.notes, note)
}

// addUnreadable adds the row of a file that nobody can read.
func (r *Reader) addUnreadable(f file, folder Folder) {
	r.add(f, folder, "", agent.Note{Title: filepath.Base(f.path)})
}

// oneLine makes a title out of a text: one line, and short enough for an entry.
func oneLine(text string) string {
	return cut(strings.Join(strings.Fields(text), " "), func(s string) bool { return len(s) <= contracts.MemoryLimitsEntryTitleMaxBytes })
}

// partTitle makes a title out of the start of a note.
func partTitle(text string) string {
	return cut(strings.Join(strings.Fields(text), " "), func(s string) bool {
		return utf8.RuneCountInString(s) <= partTitleRunes && len(s) <= contracts.MemoryLimitsEntryTitleMaxBytes
	})
}

// cut shortens a text until it fits, and it shows the cut.
func cut(text string, fits func(string) bool) string {
	if fits(text) {
		return text
	}
	const more = "…"
	for text != "" && !fits(text+more) {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	return strings.TrimRight(text, " ") + more
}

// FolderNames returns the names of the folders in a folder. A folder that does not exist has none.
func FolderNames(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}
