package agent

import (
	"context"
	"errors"
	"time"
)

// ErrUnknownNotes: the program stores its notes in a form that this version of LeapMux does not
// know. The import then takes nothing from the program.
var ErrUnknownNotes = errors.New("the notes of the program have an unknown form")

// ErrTooManyNotes: the program has more notes than the import can show. A shortened list would
// look like the whole one, so there is none.
var ErrTooManyNotes = errors.New("the program has too many notes")

// OwnMemory is what LeapMux knows about the memory that a program has of its own.
type OwnMemory struct {
	// StartsWithout says that the provider starts the program without its own memory while
	// Options.SharedMemory is set.
	StartsWithout bool
	// Notes reads what the agents of the program wrote. nil when the program keeps no notes on
	// the disk.
	Notes NoteReader
}

// NoteReader reads the notes that an agent wrote with the own memory of its program. It never
// changes, creates, or locks a file of the program.
type NoteReader interface {
	// ReadNotes returns every note. No notes is an empty list. The error is ErrUnknownNotes when
	// the program stores them in a form that this version of LeapMux does not know.
	ReadNotes(ctx context.Context, q NoteQuery) ([]Note, error)
}

// NoteReaderFunc is a function that is a NoteReader.
type NoteReaderFunc func(ctx context.Context, q NoteQuery) ([]Note, error)

// ReadNotes calls the function.
func (f NoteReaderFunc) ReadNotes(ctx context.Context, q NoteQuery) ([]Note, error) {
	return f(ctx, q)
}

// NoteQuery is where a reader looks.
type NoteQuery struct {
	// The home folder and the variables of the program.
	StoredSessionQuery
	// Folders are the working folders that LeapMux knows on this machine. Most programs turn the
	// path of a folder into a name that nobody can turn back, so a reader compares the names.
	Folders []string
	// Checkouts are the checkouts of each repository that LeapMux knows, the main one first. A
	// program can keep notes in a repository, and then each checkout has a copy of them.
	Checkouts [][]string
	// RepositoryKey returns the key of the repository that holds a folder, or an empty string.
	// It can run Git, so a reader calls it only when the program states a repository and no folder.
	RepositoryKey func(ctx context.Context, folder string) string
}

// Note is one text that an agent wrote.
type Note struct {
	// ID stays the same between two reads. It is the path of the file below the home folder. A
	// part of a file adds its title, and a number when two parts have one title.
	ID    string
	Title string
	Text  string
	// Folder is the working folder that the note belongs to. Empty when it is not known.
	Folder string
	// OfUser suggests the level of the user.
	OfUser bool
	// Problem says why nobody can read this one note. Then it has no text.
	Problem    string
	ModifiedAt time.Time
}
