package memory

import (
	"cmp"
	"crypto/sha256"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// The rules of the import of a file of Export. An object keeps its ID, so a second import
// recognizes it.

// Sum identifies the content of an item.
func (item ExportItem) Sum() []byte {
	hash := sha256.New()
	for _, message := range []proto.Message{item.Entry, item.Instructions, item.Role, item.Group} {
		_, _ = hash.Write(compactJSON(message)) // It never fails.
		_, _ = hash.Write([]byte{0})
	}
	return hash.Sum(nil)
}

// FileImport compares the items of one file with the account.
type FileImport struct {
	m       *Model
	items   []ExportItem
	roleIDs map[string]string
}

// FileImport starts the comparison of a file.
func (m *Model) FileImport(items []ExportItem) *FileImport { return &FileImport{m: m, items: items} }

// State compares one item with the account.
func (f *FileImport) State(item ExportItem) ImportState {
	state := ImportState{State: leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_NEW, Parts: 1}
	if name := FindSecret(strings.Join(item.texts(), "\n")); name != "" {
		state.State, state.SecretName = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET, name
		return state
	}
	compare := func(same bool, saved string) {
		state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
		if !same {
			state.State, state.SavedText = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_BOTH_CHANGED, saved
		}
	}
	switch {
	case item.Entry != nil:
		v, ok := f.entry(item)
		switch {
		case !ok:
		case v.Object.GetDeleted():
			state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED
		default:
			state.EntryIDs = []string{v.ID()}
			compare(sameText(v.Entry(), cleanEntry(item.Entry)), v.Entry().GetText())
		}
	case item.Instructions != nil:
		if level, ok := LevelOf(item.Instructions.GetLevel()); ok {
			if present := f.m.InstructionsOf(level); present.Text != "" {
				compare(present.Text == cleanText(item.Instructions.GetText()), present.Text)
			}
		}
	case item.Role != nil:
		if v, ok := f.role(item.ID, item.Role.GetName()); ok {
			if v.Object.GetDeleted() {
				state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED
			} else {
				compare(proto.Equal(CleanRole(item.Role), v.Object.GetMemoryRole()), v.Object.GetMemoryRole().GetInstructions())
			}
		}
	case item.Group != nil:
		if f.linked(item.Group) {
			state.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
		}
	}
	return state
}

// texts returns what a person wrote in an item.
func (item ExportItem) texts() []string {
	out := []string{
		item.Entry.GetTitle(), item.Entry.GetText(), item.Entry.GetPassage().GetPassage(), item.Instructions.GetText(),
		item.Role.GetName(), item.Role.GetInstructions(), item.Role.GetWhenToUse(),
	}
	for _, a := range item.Role.GetAgents() {
		out = append(out, a.GetModel(), a.GetEffort(), a.GetPermissionMode())
		out = append(out, a.GetWorkers()...)
		for k, v := range a.GetOptions() {
			out = append(out, k, v)
		}
	}
	return out
}

func cleanEntry(entry *leapmuxv1.MemoryEntry) *leapmuxv1.MemoryEntry {
	out := proto.CloneOf(entry)
	out.Title, out.Text = cleanTitle(entry.GetTitle()), cleanText(entry.GetText())
	return out
}

// entry returns what the account has of an entry of the file. Somebody can add one without an ID.
// Then the title, the text, and the level identify it, or each import would add it again.
func (f *FileImport) entry(item ExportItem) (Version, bool) {
	if item.ID != "" {
		v, ok := f.m.objects[item.ID]
		return v, ok && v.Entry() != nil
	}
	want := cleanEntry(item.Entry)
	level, hasLevel := LevelOf(want.GetLevel())
	i := slices.IndexFunc(f.m.entries, func(v Version) bool {
		present, _ := LevelOf(v.Entry().GetLevel())
		return sameText(v.Entry(), want) && (!hasLevel || present == level)
	})
	if i < 0 {
		return Version{}, false
	}
	return f.m.entries[i], true
}

// role returns the role that a role of the file means: the one with its ID, or the one with its
// name. Another machine can have made a role with this name.
func (f *FileImport) role(id, name string) (Version, bool) {
	if v, ok := f.m.role(id); ok {
		return v, true
	}
	i := slices.IndexFunc(f.m.roles, func(v Version) bool {
		return strings.EqualFold(v.Object.GetMemoryRole().GetName(), cleanTitle(name))
	})
	if i >= 0 {
		return f.m.roles[i], true
	}
	v, ok := f.m.objects[id]
	return v, ok && v.Object.GetMemoryRole() != nil
}

// linked reports whether the repositories of a group are linked already.
func (f *FileImport) linked(group *leapmuxv1.MemoryRepositoryGroup) bool {
	keys := group.GetRepositoryKeys()
	if len(keys) == 0 {
		return true
	}
	present := f.m.LinkedRepositories(keys[0])
	return !slices.ContainsFunc(keys, func(key string) bool { return !slices.Contains(present, key) })
}

// Level returns the level that an item of the file goes to. It is nil when the user must choose
// one: the workspace or the role of the item does not exist any more.
func (f *FileImport) Level(item ExportItem) *leapmuxv1.MemoryLevel {
	level, ok := LevelOf(item.level())
	if !ok {
		return nil
	}
	switch level.Kind {
	case LevelWorkspace:
		if f.m.opts.WorkspaceTitle == nil || f.m.opts.WorkspaceTitle(level.ID) == "" || f.m.checkTarget(level) != nil {
			return nil
		}
	case LevelRole:
		if mapped := f.roleIDs[level.ID]; mapped != "" {
			level.ID = mapped
			break
		}
		name, inFile := "", false
		for _, other := range f.items {
			if other.Role != nil && other.ID == level.ID {
				name, inFile = other.Role.GetName(), true
			}
		}
		if v, ok := f.role(level.ID, name); ok && !v.Object.GetDeleted() {
			level.ID = v.ID()
		} else if !inFile {
			return nil
		}
	case LevelUser, LevelRepository:
	}
	return level.Proto()
}

// GoneLevel returns the workspace or the role of an item that Level has no answer for. It is nil for
// each other item.
func (f *FileImport) GoneLevel(item ExportItem) *leapmuxv1.MemoryGoneLevel {
	if item.level() == nil || f.Level(item) != nil {
		return nil
	}
	return &leapmuxv1.MemoryGoneLevel{Level: item.level(), Name: item.Section}
}

// level returns the level of an entry or of instructions, as the file states it.
func (item ExportItem) level() *leapmuxv1.MemoryLevel {
	if item.Instructions != nil {
		return item.Instructions.GetLevel()
	}
	return item.Entry.GetLevel()
}

// SelectedItem is an item of a file that the user imports.
type SelectedItem struct {
	ExportItem
	// Level replaces the one of the file.
	Level *leapmuxv1.MemoryLevel
	// NewTitle and NewText are set when the user edited them.
	NewTitle, NewText *string
	// NewID is the ID of the object that an item without an ID makes. Each call of ImportFile for one
	// import must state the same one. Otherwise the next call does not recognize what the first one
	// wrote, because the user can change the title, the text, and the level of the item.
	NewID string
}

// id returns the ID of the object that the item makes.
func (item SelectedItem) id() string { return cmp.Or(item.ID, item.NewID) }

// ImportFile returns the objects of the selected items, in the order in which an interruption does
// the least harm: the roles, the links, the instructions, and then the entries. It returns only
// what is still to do (capped to one 200-object batch without splitting any target and its ClearNotice),
// and it refuses everything before the first change.
func ImportFile(m *Model, items []ExportItem, selected []SelectedItem) ([]*leapmuxv1.StoredObject, error) {
	var groups [][]*leapmuxv1.StoredObject
	// Each step sees what the ones before it make, such as the role of an entry.
	roleIDs := map[string]string{}
	work := m.clone()
	f := work.FileImport(items)
	f.roleIDs = roleIDs
	write := func(written []*leapmuxv1.StoredObject) {
		if len(written) == 0 {
			return
		}
		groups = append(groups, written)
		work.apply(written)
	}
	for _, step := range []func(*FileImport, SelectedItem) ([]*leapmuxv1.StoredObject, error){
		(*FileImport).importRole, (*FileImport).importGroup, (*FileImport).importInstructions,
	} {
		for _, item := range selected {
			written, err := step(f, item)
			if err != nil {
				return nil, aboutItem(item.Heading, err)
			}
			if item.Role != nil && item.ID != "" && len(written) > 0 {
				roleIDs[item.ID] = strings.TrimPrefix(written[0].GetObjectId(), seal.MemoryObjectPrefix)
			}
			write(written)
		}
	}
	var drafts []*draft
	for _, item := range selected {
		if item.Entry == nil {
			continue
		}
		d, err := f.draftOf(item)
		if err == nil && d != nil {
			err = f.m.checkDraft(d, Actor{})
		}
		if err != nil {
			return nil, aboutItem(item.Heading, err)
		}
		if d != nil && d.differs() {
			drafts = append(drafts, d)
		}
	}
	if err := f.m.checkRoom(drafts); err != nil {
		return nil, err
	}
	for _, d := range drafts {
		pair := []*leapmuxv1.StoredObject{d.object(Actor{}.Proto())}
		if clr := ClearNotice(f.m, EntryNoticeTarget(d.id)); clr != nil {
			pair = append(pair, clr)
		}
		groups = append(groups, pair)
	}
	// Flatten groups into one batch of at most MemoryLimitsObjectsPerChange without splitting any group.
	var objects []*leapmuxv1.StoredObject
	for _, grp := range groups {
		var next []*leapmuxv1.StoredObject
		next = append(next, objects...)
		for _, o := range grp {
			next = append(slices.DeleteFunc(next, func(before *leapmuxv1.StoredObject) bool { return before.GetObjectId() == o.GetObjectId() }), o)
		}
		if len(objects) > 0 && len(next) > contracts.MemoryLimitsObjectsPerChange {
			break
		}
		objects = next
	}
	return objects, nil
}

// saves reports whether an item changes something: it is no copy of what the account has, or the
// user edited it.
func (f *FileImport) saves(item SelectedItem) bool {
	return item.NewTitle != nil || item.NewText != nil || f.State(item.ExportItem).State != leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
}

func (f *FileImport) importRole(item SelectedItem) ([]*leapmuxv1.StoredObject, error) {
	if item.Role == nil || !f.saves(item) {
		return nil, nil
	}
	role := proto.CloneOf(item.Role)
	if item.NewTitle != nil {
		role.Name = *item.NewTitle
	}
	if item.NewText != nil {
		role.Instructions = *item.NewText
	}
	// An earlier call for this import can have renamed a role that it found by the name in the file.
	// That name does not find the role again.
	if slices.ContainsFunc(f.m.roles, func(v Version) bool { return proto.Equal(v.Object.GetMemoryRole(), CleanRole(role)) }) {
		return nil, nil
	}
	id, expected := item.id(), ""
	v, ok := f.role(id, item.Role.GetName())
	switch {
	case ok && v.Object.GetDeleted():
		return restoreRole(f.m, v, role)
	case ok:
		id, expected = v.ID(), v.ChangeID
	}
	return SaveRole(f.m, Actor{}, id, expected, role)
}

func (f *FileImport) importGroup(item SelectedItem) ([]*leapmuxv1.StoredObject, error) {
	if item.Group == nil || f.linked(item.Group) {
		return nil, nil
	}
	return Link(f.m, item.Group.GetRepositoryKeys())
}

func (f *FileImport) importInstructions(item SelectedItem) ([]*leapmuxv1.StoredObject, error) {
	if item.Instructions == nil || !f.saves(item) {
		return nil, nil
	}
	target, text := item.Level, item.Instructions.GetText()
	if target == nil {
		target = f.Level(item.ExportItem)
	}
	if item.NewText != nil {
		text = *item.NewText
	}
	level, ok := LevelOf(target)
	if !ok {
		return nil, refuse(codes.InvalidArgument, "Choose a level.")
	}
	return SetInstructions(f.m, Actor{}, target, f.m.InstructionsOf(level).ChangeID, text)
}

// draftOf returns an entry of the file as the import leaves it. It is nil when nothing changes.
func (f *FileImport) draftOf(item SelectedItem) (*draft, error) {
	if !f.saves(item) {
		return nil, nil
	}
	d := &draft{id: item.id()}
	if err := checkObjectID(d.id); err != nil {
		return nil, err
	}
	if v, ok := f.m.objects[d.id]; ok && v.Entry() == nil {
		return nil, refuse(codes.InvalidArgument, "Its ID belongs to something else.")
	} else if ok {
		d.present = v
	}
	d.next = cleanEntry(item.Entry)
	if !d.isNew() && d.present.Object.GetDeleted() {
		d.next.Passage = nil // Its passage would delete a restored entry again at once.
	}
	target := item.Level
	if target == nil {
		target = f.Level(item.ExportItem)
	}
	level, ok := LevelOf(target)
	if !ok {
		return nil, refuse(codes.InvalidArgument, "Choose a level.")
	}
	if stated, _ := LevelOf(item.Entry.GetLevel()); stated != level {
		d.next.Passage = nil // It stands in a file of the repository that the entry leaves.
	}
	d.level, d.next.Level = level, level.Proto()
	edited := (item.NewTitle != nil && *item.NewTitle != d.next.GetTitle()) || (item.NewText != nil && *item.NewText != d.next.GetText())
	if item.NewTitle != nil {
		d.next.Title = cleanTitle(*item.NewTitle)
	}
	if item.NewText != nil {
		d.next.Text = cleanText(*item.NewText)
	}
	if edited {
		d.next.Confirmed, d.next.Passage = true, nil
	} else if item.EditedByHand {
		d.next.Passage = nil
	}
	if edited || item.EditedByHand || d.next.GetStatedAt() == nil {
		d.next.StatedAt = timestamppb.New(f.m.opts.Now)
	}
	d.next.Origin = f.m.originOn(level, d.next.GetOrigin())
	if !validPassage(d.next.GetPassage()) {
		d.next.Passage = nil // Somebody edited the comment of the file.
	}
	if err := checkFreeText("The passage", d.next.GetPassage().GetPassage(), contracts.MemoryLimitsPassageMaxBytes); err != nil {
		return nil, err
	}
	// The file does not say who made an entry that somebody added by hand, or when. The entry can
	// exist already, because the call before wrote it.
	if d.next.GetCreatedBy() == nil {
		d.next.CreatedBy = cmp.Or(proto.CloneOf(d.present.Entry().GetCreatedBy()), Actor{}.Proto())
	}
	if d.next.GetCreatedAt() == nil {
		d.next.CreatedAt = cmp.Or(proto.CloneOf(d.present.Entry().GetCreatedAt()), timestamppb.New(f.m.opts.Now))
	}
	d.keepDate()
	return d, nil
}

func validPassage(p *leapmuxv1.MemoryFilePassage) bool {
	return len(p.GetPassage()) <= contracts.MemoryLimitsPassageMaxBytes && len(p.GetPath()) <= contracts.MemoryLimitsPathMaxBytes &&
		len(p.GetBranch()) <= contracts.MemoryLimitsPathMaxBytes && len(p.GetRepositoryKey()) <= contracts.MemoryLimitsRepositoryKeyMaxBytes
}

// restoreRole writes a deleted role again under its ID, so the entries of the file find it.
// written[0] stays the role object so ImportFile records the role ID mapping.
func restoreRole(m *Model, deleted Version, role *leapmuxv1.MemoryRole) ([]*leapmuxv1.StoredObject, error) {
	next, err := m.checkRole(deleted.ID(), role)
	if err != nil {
		return nil, err
	}
	out := []*leapmuxv1.StoredObject{roleObjectBy(Actor{}, deleted.ID(), next)}
	if clr := ClearNotice(m, RoleNoticeTarget(deleted.ID())); clr != nil {
		out = append(out, clr)
	}
	return out, nil
}
