package memory

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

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
	// ModifiedAt is the time when the program last wrote the note. It is zero when nobody knows it.
	ModifiedAt time.Time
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
	var firstObjects []*leapmuxv1.StoredObject
	filling := true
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
		var noteObjects []*leapmuxv1.StoredObject
		for _, d := range drafts {
			noteObjects = append(noteObjects, d.object(Actor{}.Proto()))
			if clr := ClearNotice(m, EntryNoticeTarget(d.id)); clr != nil {
				noteObjects = append(noteObjects, clr)
			}
		}
		if filling && (len(firstObjects) == 0 || len(firstObjects)+len(noteObjects) <= contracts.MemoryLimitsObjectsPerChange) {
			firstObjects = append(firstObjects, noteObjects...)
		} else if len(noteObjects) > 0 {
			filling = false
		}
		all = append(all, drafts...)
	}
	if err := m.checkRoom(all); err != nil {
		return nil, err
	}
	return firstObjects, nil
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
		// Nobody knows from which branch a program wrote its note.
		d.next.StatedAt, d.next.Origin = timestamppb.New(in.m.opts.Now), nil
		if !edited && !n.ModifiedAt.IsZero() {
			d.next.StatedAt = timestamppb.New(n.ModifiedAt)
		}
		d.keepDate()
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

// keepDate keeps the date of an entry that an import leaves as it is. An import repeats until nothing is left
// to do, and the present time would make each entry differ again.
func (d *draft) keepDate() {
	if d.isNew() || d.present.Object.GetDeleted() {
		return
	}
	same := proto.CloneOf(d.next)
	same.StatedAt = d.present.Entry().GetStatedAt()
	if proto.Equal(same, d.present.Entry()) {
		d.next = same
	}
}

// clone returns a shallow copy of m whose maps and slices can be updated in place.
func (m *Model) clone() *Model {
	return &Model{
		opts:         m.opts,
		objects:      maps.Clone(m.objects),
		entries:      slices.Clone(m.entries),
		instructions: slices.Clone(m.instructions),
		roles:        slices.Clone(m.roles),
		requests:     slices.Clone(m.requests),
		groups:       slices.Clone(m.groups),
		notices:      slices.Clone(m.notices),
		deleted:      slices.Clone(m.deleted),
		ids:          slices.Clone(m.ids),
		branchByKey:  maps.Clone(m.branchByKey),
	}
}

// bucketOf returns the sorted slice in m that holds o, or nil for singleton objects that live only
// in m.objects. supported is false for objects outside the memory model.
func (m *Model) bucketOf(o *leapmuxv1.StoredObject) (bucket *[]Version, supported bool) {
	if !strings.HasPrefix(o.GetObjectId(), seal.MemoryObjectPrefix) {
		return nil, false
	}
	switch o.GetBody().(type) {
	case *leapmuxv1.StoredObject_MemoryEntry:
		bucket = &m.entries
	case *leapmuxv1.StoredObject_MemoryInstructions:
		bucket = &m.instructions
	case *leapmuxv1.StoredObject_MemoryRole:
		bucket = &m.roles
	case *leapmuxv1.StoredObject_MemoryRequest:
		bucket = &m.requests
	case *leapmuxv1.StoredObject_MemoryRepositoryGroup:
		bucket = &m.groups
	case *leapmuxv1.StoredObject_MemoryNotice:
		bucket = &m.notices
	case *leapmuxv1.StoredObject_MemorySettings, *leapmuxv1.StoredObject_MemoryReadState, *leapmuxv1.StoredObject_MemoryBranches, *leapmuxv1.StoredObject_MemoryTidyState:
	default:
		return nil, false
	}
	if o.GetDeleted() {
		bucket = &m.deleted
	}
	return bucket, true
}

// apply updates a cloned model in place with objects that were written, preserving the same
// invariants and sort order as New.
func (m *Model) apply(objects []*leapmuxv1.StoredObject) {
	for _, o := range objects {
		if !strings.HasPrefix(o.GetObjectId(), seal.MemoryObjectPrefix) {
			continue
		}
		id := o.GetObjectId()[len(seal.MemoryObjectPrefix):]
		before, existed := m.objects[id]
		if existed && o.GetDeleted() && o.GetBody() == nil {
			o = proto.CloneOf(before.Object)
			o.Deleted = true
		}
		nextBucket, supported := m.bucketOf(o)
		if !supported {
			continue
		}
		if existed {
			if prevBucket, ok := m.bucketOf(before.Object); ok && prevBucket != nil {
				if idx, found := slices.BinarySearchFunc(*prevBucket, id, func(v Version, target string) int { return cmp.Compare(v.ID(), target) }); found {
					*prevBucket = slices.Delete(*prevBucket, idx, idx+1)
				}
			}
		} else if id != BranchesID && id != TidyStateID && !strings.HasPrefix(id, NoticePrefix) {
			if idx, found := slices.BinarySearch(m.ids, id); !found {
				m.ids = slices.Insert(m.ids, idx, id)
			}
		}
		next := Version{Object: o, ChangeID: "written", ChangedAt: m.opts.Now}
		m.objects[id] = next
		if nextBucket != nil {
			idx, _ := slices.BinarySearchFunc(*nextBucket, id, func(v Version, target string) int { return cmp.Compare(v.ID(), target) })
			*nextBucket = slices.Insert(*nextBucket, idx, next)
		}
		if id == BranchesID {
			m.branchByKey = nil
			if rows := m.branchRows(); len(rows) > 0 {
				m.branchByKey = make(map[originKey]*leapmuxv1.MemoryBranch, len(rows))
				for _, row := range rows {
					k := keyOfBranch(row)
					if _, exists := m.branchByKey[k]; !exists {
						m.branchByKey[k] = row
					}
				}
			}
		}
	}
}
