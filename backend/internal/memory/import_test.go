package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	stateNew         = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_NEW
	stateSaved       = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
	stateChanged     = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_CHANGED
	stateBothChanged = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_BOTH_CHANGED
	stateDeleted     = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED
	stateSecret      = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET
	stateTooLong     = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_TOO_LONG
	stateIncomplete  = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_INCOMPLETE
)

func note(id, text string) Note {
	return Note{Program: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkerID: "w1", ItemID: id, Title: "Title of " + id, Text: text}
}

func modified(n Note, at time.Time) Note {
	n.ModifiedAt = at
	return n
}

// longNote has parts of 3,000 bytes, so each one becomes an entry.
func longNote(id string, words ...string) Note {
	parts := make([]string, len(words))
	for i, word := range words {
		parts[i] = strings.TrimSpace(strings.Repeat(word+" ", 3000/(len(word)+1)))
	}
	return note(id, strings.Join(parts, "\n\n"))
}

func (s *store) noteState(n Note) ImportState {
	s.t.Helper()
	state, err := s.model().Imports().NoteState(n)
	require.NoError(s.t, err)
	return state
}

func on(level Level, notes ...Note) []SelectedNote {
	selected := make([]SelectedNote, len(notes))
	for i, n := range notes {
		selected[i] = SelectedNote{Note: n, Level: level.Proto()}
	}
	return selected
}

// importNotes makes changes until nothing is left, as the account store does. It returns their sizes.
func (s *store) importNotes(selected []SelectedNote) []int {
	s.t.Helper()
	var sizes []int
	for range 100 {
		objects, err := ImportNotes(s.model(), selected)
		require.NoError(s.t, err)
		if len(objects) == 0 {
			return sizes
		}
		s.commit(objects)
		sizes = append(sizes, len(objects))
	}
	require.Fail(s.t, "the import never ends")
	return nil
}

func (s *store) entriesOf(n Note) map[int]Version {
	parts := map[int]Version{}
	for _, v := range s.model().Entries() {
		if from := v.Entry().GetImportedFrom(); from.GetItemId() == n.ItemID {
			parts[int(from.GetPart())] = v
		}
	}
	return parts
}

func TestImport_ANewNote(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	n := note("n1", "  The port is 5433.\r\n")
	assert.Equal(t, ImportState{State: stateNew, Parts: 1}, s.noteState(n))
	assert.Equal(t, []int{1}, s.importNotes(on(repoLevel, n)))
	v := s.entriesOf(n)[1]
	assert.Equal(t, "Title of n1", v.Entry().GetTitle())
	assert.Equal(t, "The port is 5433.", strings.TrimSpace(v.Entry().GetText()))
	assert.False(t, v.Entry().GetConfirmed(), "an agent wrote it")
	assert.NotNil(t, v.Entry().GetCreatedBy().GetUser())
	assert.Equal(t, uint32(1), v.Entry().GetImportedFrom().GetParts())
	assert.Equal(t, ImportState{State: stateSaved, Parts: 1, EntryIDs: []string{v.ID()}}, s.noteState(n))

	s.must(theUser, move(v.ID(), userLevel))
	assert.Equal(t, stateSaved, s.noteState(n).State, "also after a move")
	assert.Empty(t, s.importNotes(on(repoLevel, n)), "a second import changes nothing")
	level, _ := LevelOf(s.get(v.ID()).Entry().GetLevel())
	assert.Equal(t, userLevel, level)
}

func TestImport_AnEditInTheDialogConfirms(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*SelectedNote){
		"the text":  func(n *SelectedNote) { n.NewText = new("The port is 5434.") },
		"the title": func(n *SelectedNote) { n.NewTitle = new("Another title") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			n := note("n1", "The port is 5433.")
			selected := on(repoLevel, n)
			change(&selected[0])
			s.importNotes(selected)
			assert.True(t, s.entriesOf(n)[1].Entry().GetConfirmed())
			assert.Equal(t, stateSaved, s.noteState(n).State)
			assert.Equal(t, stateBothChanged, s.noteState(note("n1", "The port is 5435.")).State, "the import would replace the words of the user")
		})
	}
	s := newStore(t)
	n := note("n1", "The port is 5433.")
	selected := on(repoLevel, n)
	selected[0].NewTitle, selected[0].NewText = &n.Title, &n.Text
	s.importNotes(selected)
	assert.False(t, s.entriesOf(n)[1].Entry().GetConfirmed(), "the same text is no edit")
}

func TestImport_ALongNote(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	n := longNote("n1", "one", "two", "three")
	assert.Equal(t, ImportState{State: stateNew, Parts: 3}, s.noteState(n))
	assert.Equal(t, []int{3}, s.importNotes(on(repoLevel, n)))
	parts := s.entriesOf(n)
	require.Len(t, parts, 3)
	assert.Equal(t, "Title of n1 (2 of 3)", parts[2].Entry().GetTitle())
	assert.Equal(t, stateSaved, s.noteState(n).State)

	// The user does not want one part.
	s.must(theUser, remove(parts[2].ID()))
	assert.Equal(t, ImportState{State: stateSaved, Parts: 3, EntryIDs: s.noteState(n).EntryIDs}, s.noteState(n))
	assert.Len(t, s.noteState(n).EntryIDs, 2)
	assert.Empty(t, s.importNotes(on(repoLevel, n)))
}

func TestImport_ThatStopped(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	n := longNote("n1", "one", "two", "three", "four", "five")
	objects, err := ImportNotes(s.model(), on(repoLevel, n))
	require.NoError(t, err)
	require.Len(t, objects, 5)
	s.commit([]*leapmuxv1.StoredObject{objects[0], objects[2]})
	state := s.noteState(n)
	assert.Equal(t, stateIncomplete, state.State)
	assert.Equal(t, 5, state.Parts)
	assert.Len(t, state.EntryIDs, 2)

	// The user edited one part and moved the other one meanwhile. The rest goes beside them.
	first := s.entriesOf(n)[1]
	s.must(theUser, seen(newText(first.ID(), "Edited."), first.ChangeID))
	s.must(theUser, move(first.ID(), userLevel))
	assert.Equal(t, []int{3}, s.importNotes(on(repoLevel, n)))
	assert.Equal(t, stateSaved, s.noteState(n).State)
	assert.Equal(t, "Edited.", s.get(first.ID()).Entry().GetText())
	assert.Len(t, s.entriesOf(n), 5)
}

func TestImport_AChangedNote(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	before := longNote("n1", "one", "two", "three")
	s.importNotes(on(repoLevel, before))
	old := s.entriesOf(before)
	s.must(theUser, move(old[1].ID(), userLevel))

	after := longNote("n1", "uno", "dos")
	assert.Equal(t, ImportState{State: stateChanged, Parts: 2, EntryIDs: s.noteState(after).EntryIDs}, s.noteState(after))
	s.importNotes(on(otherRepo, after))
	now := s.entriesOf(after)
	require.Len(t, now, 2, "the third part is gone")
	assert.True(t, s.get(old[3].ID()).Object.GetDeleted())
	for part, level := range map[int]Level{1: userLevel, 2: repoLevel} {
		assert.Equal(t, old[part].ID(), now[part].ID(), "the entry keeps its ID and its history")
		got, _ := LevelOf(now[part].Entry().GetLevel())
		assert.Equal(t, level, got, "the entry stays where it is")
	}
	assert.Contains(t, now[1].Entry().GetText(), "uno")
	assert.Equal(t, "Title of n1 (1 of 2)", now[1].Entry().GetTitle())
	assert.Equal(t, stateSaved, s.noteState(after).State)

	more := longNote("n1", "eins", "zwei", "drei", "vier")
	s.importNotes(on(repoLevel, more))
	assert.Len(t, s.entriesOf(more), 4)
	assert.Equal(t, old[3].ID(), s.entriesOf(more)[3].ID(), "a deleted part comes back under its ID")
}

func TestImport_BothChanged(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(s *store, id string){
		"the user edited it":  func(s *store, id string) { s.must(theUser, seen(newText(id, "Mine."), s.changeID(id))) },
		"the user allowed it": func(s *store, id string) { s.must(theUser, seen(newTitle(id, "Title of n1"), s.changeID(id))) },
		"an agent edited it": func(s *store, id string) {
			s.must(codexAgent, seen(newText(id, "Of an agent."), s.changeID(id)))
		},
		"nobody knows what the import wrote": func(s *store, id string) {
			s.must(codexAgent, seen(newText(id, "Of an agent."), s.changeID(id)))
			s.history["memory/"+id] = nil // The account store keeps an earlier version for 30 days.
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			n := note("n1", "First.")
			s.importNotes(on(repoLevel, n))
			id := s.entriesOf(n)[1].ID()
			change(s, id)
			assert.Equal(t, stateSaved, s.noteState(n).State, "the note itself did not change")
			assert.Empty(t, s.importNotes(on(repoLevel, n)), "so an import does not replace the text of LeapMux")

			second := note("n1", "Second.")
			state := s.noteState(second)
			assert.Equal(t, stateBothChanged, state.State)
			assert.Equal(t, s.get(id).Entry().GetText(), state.SavedText)
			assert.Equal(t, []string{id}, state.EntryIDs)

			// The user keeps the text of LeapMux.
			mine := on(repoLevel, second)
			mine[0].NewText = &state.SavedText
			s.importNotes(mine)
			assert.Equal(t, state.SavedText, s.get(id).Entry().GetText())
			assert.Equal(t, stateSaved, s.noteState(second).State, "LeapMux does not ask again")

			s.importNotes(on(repoLevel, note("n1", "Third.")))
			assert.Equal(t, "Third.", s.get(id).Entry().GetText())
			assert.False(t, s.get(id).Entry().GetConfirmed())
		})
	}
	// A note that was only imported again and again belongs to the program.
	s := newStore(t)
	for i := range 4 {
		n := note("n1", fmt.Sprintf("Version %d.", i))
		assert.Equal(t, i > 0, s.noteState(n).State == stateChanged)
		s.importNotes(on(repoLevel, n))
	}
}

func TestImport_ADeletedEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	n := note("n1", "First.")
	s.importNotes(on(repoLevel, n))
	id := s.entriesOf(n)[1].ID()
	s.must(theUser, remove(id))
	assert.Equal(t, ImportState{State: stateDeleted, Parts: 1, EntryIDs: []string{}}, s.noteState(n))
	assert.Equal(t, stateDeleted, s.noteState(note("n1", "Second.")).State, "also after a change of the program")
	s.importNotes(on(userLevel, n))
	level, _ := LevelOf(s.get(id).Entry().GetLevel())
	assert.False(t, s.get(id).Object.GetDeleted())
	assert.Equal(t, userLevel, level, "the user chose the level again")
	assert.Equal(t, stateSaved, s.noteState(n).State)
}

func TestImport_TheTextOfAnotherOrigin(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.must(theUser, add("mine", userLevel, "Port", "The port is 5433."))
	other := note("n1", "The port is 5433.\n")
	other.Program = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	assert.Equal(t, ImportState{State: stateSaved, Parts: 1, EntryIDs: []string{"mine"}}, s.noteState(other))
	assert.Empty(t, s.importNotes(on(repoLevel, other)))

	// The same note on another machine is another note.
	s.importNotes(on(repoLevel, note("n2", "Two.")))
	there := note("n2", "Other text.")
	there.WorkerID = "w2"
	assert.Equal(t, stateNew, s.noteState(there).State)

	// Two checkouts can have one text. The user can also want it on two levels.
	a, b, c := note("a", "Same."), note("b", "Same."), note("c", "Same.")
	assert.Equal(t, []int{2}, s.importNotes([]SelectedNote{on(repoLevel, a)[0], on(repoLevel, b)[0], on(userLevel, c)[0]}))
}

func TestImport_WhatNobodyCanSave(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	secret := note("n1", "The token is ghp_"+strings.Repeat("a", 36)+".")
	assert.Equal(t, ImportState{State: stateSecret, Parts: 1, SecretName: "GitHub token"}, s.noteState(secret))
	long := note("n2", strings.Repeat("a", contracts.MemoryLimitsEntryTextMaxBytes+1))
	assert.Equal(t, ImportState{State: stateTooLong, Parts: 1}, s.noteState(long))
	good := note("n3", "Good.")

	archived := on(workLevel, good)
	for name, tc := range map[string]struct {
		selected []SelectedNote
		text     string
	}{
		"a secret":              {on(repoLevel, good, secret), "“Title of n1”: This text contains a GitHub token. LeapMux does not save secrets in the memory. Remove it, and save again."},
		"a long paragraph":      {on(repoLevel, good, long), "“Title of n2”: One paragraph is longer than 4096 bytes. Edit it, or leave the note out."},
		"no level":              {[]SelectedNote{{Note: good}}, "“Title of n3”: Choose a level."},
		"a role that is gone":   {on(Level{Kind: LevelRole, ID: "gone"}, good), "“Title of n3”: This role does not exist."},
		"an archived workspace": {archived, "“Title of n3”: This workspace is archived."},
	} {
		s.archived[workLevel.ID] = WorkspaceArchived
		objects, err := ImportNotes(s.model(), tc.selected)
		assert.EqualError(t, err, tc.text, name)
		assert.Empty(t, objects, "nothing is saved: "+name)
	}

	edited := on(repoLevel, long)
	edited[0].NewText = new("Short.")
	s.importNotes(edited)
	assert.Equal(t, stateSaved, s.noteState(long).State, "an edit makes it possible")
}

func TestImport_AFullLevel(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	var notes []Note
	for i := range contracts.MemoryLimitsEntriesPerLevel + 1 {
		notes = append(notes, note(fmt.Sprintf("n%d", i), fmt.Sprintf("Text %d.", i)))
	}
	_, err := ImportNotes(s.model(), on(repoLevel, notes...))
	require.ErrorIs(t, err, errFullLevel, "before the first change")
	sizes := s.importNotes(on(repoLevel, notes[1:]...))
	const most = contracts.MemoryLimitsObjectsPerChange
	assert.Equal(t, []int{most, most, contracts.MemoryLimitsEntriesPerLevel - 2*most}, sizes)
}

// The parts of a note arrive together when they fit into one change.
func TestImport_AChangeHasWholeNotes(t *testing.T) {
	t.Parallel()
	const most = contracts.MemoryLimitsObjectsPerChange
	s := newStore(t)
	var notes []Note
	for i := range most/3 + 7 {
		notes = append(notes, longNote(fmt.Sprintf("n%d", i), fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i), fmt.Sprintf("c%d", i)))
	}
	assert.Equal(t, []int{most / 3 * 3, 21}, s.importNotes(on(repoLevel, notes...)))

	words := make([]string, most+20)
	for i := range words {
		words[i] = fmt.Sprintf("word%d", i)
	}
	huge := longNote("huge", words...)
	objects, err := ImportNotes(s.model(), on(repoLevel, huge, note("after", "x")))
	require.NoError(t, err)
	assert.Len(t, objects, len(words), "the account store cuts it")
	s.commit(objects[:most])
	assert.Equal(t, stateIncomplete, s.noteState(huge).State)
	assert.Equal(t, []int{21}, s.importNotes(on(repoLevel, huge, note("after", "x"))))
}

// The date is the one of the program, because the user only copies the note.
func TestImport_TheDateAndTheOrigin(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	march := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC)
	dated, undated := modified(note("dated", "The port is 7070."), march), note("undated", "No time.")
	edited := SelectedNote{Note: modified(note("edited", "Old words."), march), Level: repoLevel.Proto(), NewText: new("New words.")}
	s.importNotes(append(on(repoLevel, dated, undated), edited))
	entryOf := func(n Note) *leapmuxv1.MemoryEntry { return s.entriesOf(n)[1].Entry() }
	now := s.now.Add(-time.Minute)
	assert.Equal(t, march, entryOf(dated).GetStatedAt().AsTime())
	assert.Equal(t, now, entryOf(undated).GetStatedAt().AsTime())
	assert.Equal(t, now, entryOf(edited.Note).GetStatedAt().AsTime(), "the user stated this text")
	assert.Nil(t, entryOf(dated).GetOrigin())

	// An agent corrects the entry on a branch, and then the program changes its note.
	entry := s.entriesOf(dated)[1]
	s.must(agentAt(entry.ID(), branchOrigin("feat/port", "c1")), replace(entry.ID(), "7070", "7081"))
	require.NotNil(t, s.get(entry.ID()).Entry().GetOrigin())
	april := march.AddDate(0, 1, 0)
	s.importNotes(on(repoLevel, modified(note("dated", "The port is 7090."), april)))
	assert.Equal(t, "The port is 7090.", s.get(entry.ID()).Entry().GetText())
	assert.Equal(t, april, s.get(entry.ID()).Entry().GetStatedAt().AsTime())
	assert.Nil(t, s.get(entry.ID()).Entry().GetOrigin(), "nobody knows from which branch the program wrote it")
}
