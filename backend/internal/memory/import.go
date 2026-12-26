package memory

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// The rules of the import of notes that a program wrote. A note becomes one entry, or several ones
// when it is too long for one. Each entry keeps its MemoryImportSource, so a second import finds it
// again. The file import_file.go has the rules for a file of Export.

// Note is a note of a program.
type Note struct {
	Program  leapmuxv1.AgentProvider
	WorkerID string
	// ItemID identifies the note among the ones of the program on this Worker.
	ItemID      string
	Title, Text string
}

// Sum identifies the text of a note.
func (n Note) Sum() []byte {
	sum := sha256.Sum256([]byte(n.Text))
	return sum[:]
}

func (n Note) source(part, parts int) *leapmuxv1.MemoryImportSource {
	return &leapmuxv1.MemoryImportSource{
		Program: n.Program, WorkerId: n.WorkerID, ItemId: n.ItemID, ItemSha256: n.Sum(), Part: uint32(part), Parts: uint32(parts),
	}
}

// ImportState says what the account has of an item.
type ImportState struct {
	State leapmuxv1.MemoryImportState
	// Parts is how many entries the item makes.
	Parts int
	// EntryIDs are the entries that the item has now. For an import that stopped, they are the
	// parts that it made, also the ones that the user deleted since.
	EntryIDs []string
	// SavedText is what LeapMux has, for an item that differs from it.
	SavedText string
	// SecretName is the kind of the secret in the text.
	SecretName string
}

// Imports finds the entries of an item. It holds for one Model.
type Imports struct {
	m *Model
	// bySource has the entries of each note, also the deleted ones, by their part.
	bySource map[noteKey][]Version
	// byText has one entry for each text that is not deleted.
	byText map[string]string
}

type noteKey struct {
	program  leapmuxv1.AgentProvider
	workerID string
	itemID   string
}

// Imports builds the index for a list of items.
func (m *Model) Imports() *Imports {
	in := &Imports{m: m, bySource: map[noteKey][]Version{}, byText: map[string]string{}}
	for _, v := range m.entries {
		if _, ok := in.byText[v.Entry().GetText()]; !ok {
			in.byText[v.Entry().GetText()] = v.ID()
		}
	}
	for _, v := range slices.Concat(m.entries, m.deleted) {
		if from := v.Entry().GetImportedFrom(); from != nil {
			key := noteKey{from.GetProgram(), from.GetWorkerId(), from.GetItemId()}
			in.bySource[key] = append(in.bySource[key], v)
		}
	}
	return in
}

// savedNote is what the account has of one note.
type savedNote struct {
	// current are the entries with the present text of the note, and older the ones with another
	// text. Both also have deleted entries.
	current, older []Version
}

func (in *Imports) saved(n Note) savedNote {
	var s savedNote
	sum := n.Sum()
	for _, v := range in.bySource[noteKey{n.Program, n.WorkerID, n.ItemID}] {
		if bytes.Equal(v.Entry().GetImportedFrom().GetItemSha256(), sum) {
			s.current = append(s.current, v)
		} else {
			s.older = append(s.older, v)
		}
	}
	return s
}

// missing returns the parts of the present text that have no entry, and how many parts there are.
// A part that the user deleted is not missing.
func (s savedNote) missing() (missing []int, parts int) {
	parts = int(s.current[0].Entry().GetImportedFrom().GetParts())
	for part := 1; part <= parts; part++ {
		if !slices.ContainsFunc(s.current, func(v Version) bool { return partOf(v) == part }) {
			missing = append(missing, part)
		}
	}
	return missing, parts
}

func partOf(v Version) int { return int(v.Entry().GetImportedFrom().GetPart()) }

func present(versions []Version) []Version {
	return slices.DeleteFunc(slices.Clone(versions), func(v Version) bool { return v.Object.GetDeleted() })
}

func idsOf(versions []Version) []string {
	ids := make([]string, len(versions))
	for i, v := range versions {
		ids[i] = v.ID()
	}
	return ids
}

func joinParts(versions []Version) string {
	versions = slices.SortedStableFunc(slices.Values(versions), func(a, b Version) int { return partOf(a) - partOf(b) })
	texts := make([]string, len(versions))
	for i, v := range versions {
		texts[i] = v.Entry().GetText()
	}
	return strings.Join(texts, "\n\n")
}

// NoteState compares a note with the account.
func (in *Imports) NoteState(n Note) (ImportState, error) {
	if name := FindSecret(n.Title + "\n" + n.Text); name != "" {
		return ImportState{State: leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET, Parts: 1, SecretName: name}, nil
	}
	saved := in.saved(n)
	if len(saved.current) > 0 && len(present(saved.older)) == 0 {
		missing, parts := saved.missing()
		state := ImportState{State: leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED, Parts: parts, EntryIDs: idsOf(present(saved.current))}
		switch {
		case len(missing) > 0:
			state.State, state.EntryIDs = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_INCOMPLETE, idsOf(saved.current)
		case len(state.EntryIDs) == 0:
			state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED
		}
		return state, nil
	}
	parts, err := SplitNote(n.Title, n.Text)
	if err != nil {
		return ImportState{State: leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_TOO_LONG, Parts: 1}, nil
	}
	known := present(slices.Concat(saved.current, saved.older))
	state := ImportState{Parts: len(parts), EntryIDs: idsOf(known)}
	switch {
	case len(known) > 0:
		edited, err := in.edited(present(saved.older))
		if err != nil {
			return ImportState{}, err
		}
		state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_CHANGED
		if edited {
			state.State, state.SavedText = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_BOTH_CHANGED, joinParts(known)
		}
	case len(saved.older) > 0:
		state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED
	default:
		if state.EntryIDs = in.sameTexts(parts); len(state.EntryIDs) == len(parts) {
			state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
		} else {
			state.State, state.EntryIDs = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_NEW, nil
		}
	}
	return state, nil
}

// sameTexts returns the entries that have the texts of the parts already, such as the ones that
// another program wrote.
func (in *Imports) sameTexts(parts []NotePart) []string {
	var ids []string
	for _, part := range parts {
		if id, ok := in.byText[cleanText(part.Text)]; ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// edited reports whether somebody changed one of the entries in LeapMux since the import wrote it.
// The import replaces the text, so it asks when nobody knows it.
func (in *Imports) edited(versions []Version) (bool, error) {
	for _, v := range versions {
		if v.Entry().GetConfirmed() {
			return true, nil // The user wrote, edited, or allowed the text.
		}
		history, err := in.m.versions(v.Object.GetObjectId())
		if err != nil {
			return false, err
		}
		written := importVersion(v, history)
		if written == nil || !sameText(written.Entry(), v.Entry()) {
			return true, nil
		}
	}
	return false, nil
}

// importVersion returns the version that the last import wrote: the first one of this text of the
// note. It is nil when the account store has forgotten it.
func importVersion(v Version, history []Version) *Version {
	sum := v.Entry().GetImportedFrom().GetItemSha256()
	first := &v
	for _, earlier := range history { // The newest first.
		if earlier.ChangeID == v.ChangeID {
			continue
		}
		if !bytes.Equal(earlier.Entry().GetImportedFrom().GetItemSha256(), sum) {
			return first // This one has the text before the import.
		}
		first = &earlier
	}
	if first.Object.GetRevision() > 1 {
		return nil
	}
	return first
}

// SelectedNote is a note that the user imports.
type SelectedNote struct {
	Note
	// Level is the one of a new entry. An entry that exists keeps its own.
	Level *leapmuxv1.MemoryLevel
	// NewTitle and NewText are set when the user edited them.
	NewTitle, NewText *string
}

// ImportNotes returns the objects that make the entries of the notes. It returns only what is still
// to do, so a call after an interruption makes the rest.
//
// It returns the objects of whole notes, and of as many as fit into one change. The next call
// returns the ones of the next notes. It refuses everything before the first change, so nothing
// is saved when one note cannot be.
func ImportNotes(m *Model, notes []SelectedNote) ([]*leapmuxv1.StoredObject, error) {
	in := m.Imports()
	type place struct {
		level Level
		text  string
	}
	made := map[place]bool{} // Two notes of this call can have one text, such as in two checkouts.
	var all []*draft
	first := 0
	for _, n := range notes {
		drafts, err := in.draftsOf(n)
		if err != nil {
			return nil, aboutItem(n.Title, err)
		}
		drafts = slices.DeleteFunc(drafts, func(d *draft) bool {
			return !d.differs() || (d.isNew() && made[place{d.level, d.next.GetText()}])
		})
		for _, d := range drafts {
			made[place{d.level, d.next.GetText()}] = !d.deleted
			if err := m.checkDraft(d, Actor{}); err != nil {
				return nil, aboutItem(n.Title, err)
			}
		}
		if len(all) == first && (first == 0 || first+len(drafts) <= contracts.MemoryLimitsChangesPerBatch) {
			first += len(drafts)
		}
		all = append(all, drafts...)
	}
	if err := m.checkRoom(all); err != nil {
		return nil, err
	}
	objects := make([]*leapmuxv1.StoredObject, first)
	for i, d := range all[:first] {
		objects[i] = d.object(Actor{}.Proto())
	}
	return objects, nil
}

// aboutItem says which item a refusal is about.
func aboutItem(title string, err error) error {
	if refusal, ok := errors.AsType[*Refusal](err); ok {
		return &Refusal{Code: refusal.Code, Text: "“" + title + "”: " + refusal.Text}
	}
	return err
}

// draftsOf returns the entries of a note as the import leaves them.
func (in *Imports) draftsOf(n SelectedNote) ([]*draft, error) {
	state, err := in.NoteState(n.Note)
	if err != nil {
		return nil, err
	}
	title, text := n.Title, n.Text
	edited := false
	if n.NewTitle != nil && *n.NewTitle != title {
		title, edited = *n.NewTitle, true
	}
	if n.NewText != nil && *n.NewText != text {
		text, edited = *n.NewText, true
	}
	if state.State == leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED && !edited {
		return nil, nil
	}
	parts, err := SplitNote(title, text)
	if err != nil {
		return nil, refuse(codes.InvalidArgument, "One paragraph is longer than %d bytes. Edit it, or leave the note out.", contracts.MemoryLimitsEntryTextMaxBytes)
	}
	saved := in.saved(n.Note)
	known := slices.Concat(present(saved.current), present(saved.older), saved.current, saved.older)
	level := n.Level
	if len(known) > 0 && !known[0].Object.GetDeleted() {
		level = known[0].Entry().GetLevel()
	}
	// Only the missing parts of an import that stopped. Somebody can have edited the others.
	onlyMissing := state.State == leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_INCOMPLETE && !edited && state.Parts == len(parts)
	var drafts []*draft
	for i, part := range parts {
		at := slices.IndexFunc(known, func(v Version) bool { return partOf(v) == i+1 })
		if onlyMissing && at >= 0 {
			continue
		}
		var d *draft
		if at >= 0 {
			v := known[at]
			d = &draft{id: v.ID(), present: v, next: proto.CloneOf(v.Entry()), deleted: false}
			if v.Object.GetDeleted() && level != nil {
				d.next.Level = level
			}
		} else {
			d = &draft{id: in.m.opts.NewID(), next: &leapmuxv1.MemoryEntry{
				Level: level, CreatedBy: Actor{}.Proto(), CreatedAt: timestamppb.New(in.m.opts.Now),
			}}
		}
		var ok bool
		if d.level, ok = LevelOf(d.next.GetLevel()); !ok {
			return nil, refuse(codes.InvalidArgument, "Choose a level.")
		}
		d.next.Level = d.level.Proto()
		d.next.Title, d.next.Text = cleanTitle(part.Title), cleanText(part.Text)
		d.next.ImportedFrom = n.source(i+1, len(parts))
		d.next.Confirmed, d.next.Passage = edited, nil
		drafts = append(drafts, d)
	}
	if onlyMissing {
		return drafts, nil
	}
	for _, v := range present(slices.Concat(saved.current, saved.older)) {
		if !slices.ContainsFunc(drafts, func(d *draft) bool { return d.id == v.ID() }) {
			// The new text has fewer parts, or two devices imported one part at the same time.
			entryLevel, _ := LevelOf(v.Entry().GetLevel())
			drafts = append(drafts, &draft{id: v.ID(), present: v, next: proto.CloneOf(v.Entry()), level: entryLevel, deleted: true})
		}
	}
	return drafts, nil
}

// with returns the model as it is after some objects were written.
func (m *Model) with(objects []*leapmuxv1.StoredObject) *Model {
	if len(objects) == 0 {
		return m
	}
	versions := make([]Version, 0, len(m.objects)+len(objects))
	for _, v := range m.objects {
		if !slices.ContainsFunc(objects, func(o *leapmuxv1.StoredObject) bool { return o.GetObjectId() == v.Object.GetObjectId() }) {
			versions = append(versions, v)
		}
	}
	for _, o := range objects {
		id := o.GetObjectId()[len(seal.MemoryObjectPrefix):]
		if before, ok := m.objects[id]; ok && o.GetDeleted() && o.GetBody() == nil {
			o = proto.CloneOf(before.Object)
			o.Deleted = true
		}
		versions = append(versions, Version{Object: o, ChangeID: "written", ChangedAt: m.opts.Now})
	}
	return New(versions, m.opts)
}
