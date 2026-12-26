package memory

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// Refusal is a change that the rules do not allow. Text tells the user or the agent why.
type Refusal struct {
	Code codes.Code
	Text string
}

func (r *Refusal) Error() string { return r.Text }

func refuse(code codes.Code, format string, args ...any) error {
	return &Refusal{Code: code, Text: fmt.Sprintf(format, args...)}
}

// The refusals that a caller compares or that several rules use.
var (
	ErrOff      = &Refusal{Code: codes.FailedPrecondition, Text: "The shared memory is off. The user can turn it on in Preferences."}
	ErrOnlyUser = &Refusal{Code: codes.PermissionDenied, Text: "Only the user can change this. Tell the user what you suggest."}

	errOtherLevel = &Refusal{Code: codes.PermissionDenied, Text: "This entry stands on a level that you do not get."}
	errFullLevel  = refuse(codes.FailedPrecondition, "This level holds %d entries, the most that it can hold.", contracts.MemoryLimitsEntriesPerLevel)
)

// errChangeConflict: one change of the batch does not fit the present entry.
var errChangeConflict = errors.New("the entry changed since the caller read it")

// Actor is who changes the memory.
type Actor struct {
	// Agent is nil for the user.
	Agent *leapmuxv1.AgentActor
	// Levels are the levels that the agent gets.
	Levels AgentLevels
}

// Proto returns the actor for a stored object.
func (a Actor) Proto() *leapmuxv1.ChangeActor {
	if a.Agent == nil {
		return &leapmuxv1.ChangeActor{Actor: &leapmuxv1.ChangeActor_User{User: &emptypb.Empty{}}}
	}
	return &leapmuxv1.ChangeActor{Actor: &leapmuxv1.ChangeActor_Agent{Agent: a.Agent}}
}

// ChangeResult is what became of one change.
type ChangeResult struct {
	Outcome leapmuxv1.MemoryChangeOutcome
	// RequestID is the question that waits for the user.
	RequestID string
}

// Applied is the answer to a batch: the objects to write, and one result for each change. With a
// conflict, it has no object.
type Applied struct {
	Objects []*leapmuxv1.StoredObject
	Results []ChangeResult
}

// Apply decides about the changes of one call. An error is always a *Refusal, except when the
// earlier versions of an object cannot be read. askReason lets the user decide about a change
// that the agent could save itself.
func Apply(m *Model, actor Actor, changes []*leapmuxv1.MemoryEntryChange, askReason string) (Applied, error) {
	if actor.Agent != nil && !m.Enabled() {
		return Applied{}, ErrOff
	}
	if n := len(changes); n == 0 || n > contracts.MemoryLimitsChangesPerBatch {
		return Applied{}, refuse(codes.InvalidArgument, "One call has 1 to %d changes.", contracts.MemoryLimitsChangesPerBatch)
	}
	if actor.Agent == nil && askReason != "" {
		return Applied{}, refuse(codes.InvalidArgument, "Only an agent can ask the user.")
	}
	if err := checkFreeText("The reason", askReason, contracts.MemoryLimitsReasonMaxBytes); err != nil {
		return Applied{}, err
	}

	applied := Applied{Results: make([]ChangeResult, len(changes))}
	drafts := map[string]*draft{}
	var order []*draft
	conflict := false
	for i, change := range changes {
		d, ok := drafts[change.GetEntryId()]
		if !ok {
			var err error
			if d, err = m.draftOf(change); err != nil {
				return Applied{}, err
			}
			drafts[change.GetEntryId()] = d
			order = append(order, d)
		}
		switch err := m.change(d, actor, change); {
		case errors.Is(err, errChangeConflict):
			applied.Results[i].Outcome, conflict = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT, true
		case err != nil:
			return Applied{}, err
		}
		d.changes, d.results = append(d.changes, change), append(d.results, i)
	}
	if conflict {
		return applied, nil
	}
	for _, d := range order {
		if err := m.checkDraft(d, actor); err != nil {
			return Applied{}, err
		}
	}
	if err := m.checkRoom(order); err != nil {
		return Applied{}, err
	}
	for _, d := range order {
		outcome, requestID := leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED, ""
		switch {
		case !d.differs():
		case m.asks(d, actor, askReason):
			request := m.question(d, actor, askReason)
			outcome, requestID = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_WAITING, strings.TrimPrefix(request.GetObjectId(), seal.MemoryObjectPrefix)
			applied.Objects = append(applied.Objects, request)
		default:
			applied.Objects = append(applied.Objects, d.object(actor.Proto()))
		}
		for _, i := range d.results {
			applied.Results[i] = ChangeResult{Outcome: outcome, RequestID: requestID}
		}
	}
	return applied, nil
}

// draft is an entry while the changes of one call work on it.
type draft struct {
	id string
	// present is the stored version. It is the zero value for a new entry.
	present Version
	next    *leapmuxv1.MemoryEntry
	level   Level
	deleted bool
	// touchesConfirmed: a change other than set_passage worked on a confirmed text. The result can
	// look the same, and the mark "confirmed" is then gone.
	touchesConfirmed bool

	changes []*leapmuxv1.MemoryEntryChange
	results []int
}

// draftOf starts the work on the entry of a change.
func (m *Model) draftOf(change *leapmuxv1.MemoryEntryChange) (*draft, error) {
	id := change.GetEntryId()
	if err := checkObjectID(id); err != nil {
		return nil, err
	}
	v, ok := m.objects[id]
	if !ok {
		if change.GetAdd() == nil {
			return nil, refuse(codes.NotFound, "This entry does not exist.")
		}
		return &draft{id: id, next: &leapmuxv1.MemoryEntry{}, deleted: true}, nil
	}
	if v.Entry() == nil {
		return nil, refuse(codes.NotFound, "This entry does not exist.")
	}
	level, _ := LevelOf(v.Entry().GetLevel())
	return &draft{id: id, present: v, next: proto.CloneOf(v.Entry()), level: level, deleted: v.Object.GetDeleted()}, nil
}

func checkObjectID(id string) error {
	if id == SettingsID || id == ReadStateID || seal.ValidateObjectID(seal.MemoryObjectPrefix+id) != nil {
		return refuse(codes.InvalidArgument, "This is no ID of an entry.")
	}
	return nil
}

func (d *draft) isNew() bool { return d.present.Object == nil }

// change applies one change to a draft. It returns errChangeConflict or a *Refusal.
func (m *Model) change(d *draft, actor Actor, change *leapmuxv1.MemoryEntryChange) error {
	if actor.Agent != nil && !d.isNew() && !m.Gets(actor.Levels, d.level) {
		return errOtherLevel
	}
	// Each change of a batch states what the caller saw, and not what the change before it made.
	expected, err := m.expected(d, change)
	if err != nil {
		return err
	}
	if d.next.GetConfirmed() && change.GetSetPassage() == nil {
		d.touchesConfirmed = true
	}
	switch c := change.GetChange().(type) {
	case *leapmuxv1.MemoryEntryChange_Add:
		if !d.isNew() || !d.deleted {
			return errChangeConflict
		}
		err = d.add(c.Add, actor, m.opts.Now)
	case *leapmuxv1.MemoryEntryChange_Edit:
		err = d.edit(c.Edit, actor, expected)
	case *leapmuxv1.MemoryEntryChange_MoveTo:
		if d.deleted || (expected != nil && !sameLevel(expected, d.present.Entry())) {
			return errChangeConflict
		}
		err = d.moveTo(c.MoveTo)
	case *leapmuxv1.MemoryEntryChange_Delete:
		if expected != nil && !sameText(expected, d.present.Entry()) {
			return errChangeConflict
		}
		d.deleted = true
	case *leapmuxv1.MemoryEntryChange_Undo:
		if expected != nil && change.GetExpectedChangeId() != d.present.ChangeID {
			return errChangeConflict
		}
		err = m.undo(d)
	case *leapmuxv1.MemoryEntryChange_RestoreChangeId:
		err = m.restore(d, c.RestoreChangeId)
	case *leapmuxv1.MemoryEntryChange_SetPassage:
		if d.deleted {
			return errChangeConflict
		}
		err = m.setPassage(d, c.SetPassage)
	default:
		err = refuse(codes.InvalidArgument, "This change says nothing about the entry.")
	}
	return err
}

// expected returns the entry that the caller saw. It is nil when the change states no version.
func (m *Model) expected(d *draft, change *leapmuxv1.MemoryEntryChange) (*leapmuxv1.MemoryEntry, error) {
	id := change.GetExpectedChangeId()
	if id == "" {
		return nil, nil
	}
	v, ok, err := m.version(seal.MemoryObjectPrefix+d.id, id)
	if err != nil {
		return nil, err
	}
	if !ok || v.Entry() == nil {
		return nil, errChangeConflict
	}
	return v.Entry(), nil
}

func sameText(a, b *leapmuxv1.MemoryEntry) bool {
	return a.GetTitle() == b.GetTitle() && a.GetText() == b.GetText()
}

func sameLevel(a, b *leapmuxv1.MemoryEntry) bool {
	la, _ := LevelOf(a.GetLevel())
	lb, _ := LevelOf(b.GetLevel())
	return la == lb
}

func (d *draft) add(add *leapmuxv1.MemoryEntryDraft, actor Actor, now time.Time) error {
	level, ok := LevelOf(add.GetLevel())
	if !ok {
		return refuse(codes.InvalidArgument, "A new entry needs a level.")
	}
	d.level, d.deleted = level, false
	d.next = &leapmuxv1.MemoryEntry{
		Title: cleanTitle(add.GetTitle()), Text: cleanText(add.GetText()), Level: level.Proto(),
		CreatedBy: actor.Proto(), CreatedAt: timestamppb.New(now), Confirmed: actor.Agent == nil,
	}
	return nil
}

func (d *draft) edit(edit *leapmuxv1.MemoryTextEdit, actor Actor, expected *leapmuxv1.MemoryEntry) error {
	if d.deleted {
		return errChangeConflict
	}
	title, text := d.next.GetTitle(), d.next.GetText()
	whole := edit.Title != nil
	switch t := edit.GetText().(type) {
	case *leapmuxv1.MemoryTextEdit_FullText:
		if expected == nil {
			return refuse(codes.InvalidArgument, "Give the version that you read, or change a part of the text.")
		}
		text, whole = cleanText(t.FullText), true
	case *leapmuxv1.MemoryTextEdit_Replacement:
		if t.Replacement.GetOldText() == "" {
			return refuse(codes.InvalidArgument, "Give the text to replace.")
		}
		if strings.Count(text, t.Replacement.GetOldText()) != 1 {
			return errChangeConflict
		}
		text = cleanText(strings.Replace(text, t.Replacement.GetOldText(), t.Replacement.GetNewText(), 1))
	case *leapmuxv1.MemoryTextEdit_Append:
		text = cleanText(text + "\n" + t.Append)
	default:
		if edit.Title == nil {
			return refuse(codes.InvalidArgument, "This change says nothing about the entry.")
		}
	}
	if whole && expected != nil && !sameText(expected, d.present.Entry()) {
		return errChangeConflict
	}
	if edit.Title != nil {
		title = cleanTitle(edit.GetTitle())
	}
	changed := title != d.next.GetTitle() || text != d.next.GetText()
	switch {
	case actor.Agent == nil:
		d.next.Confirmed = true
	case changed:
		d.next.Confirmed = false
	}
	if changed {
		// The file holds another fact now.
		d.next.Title, d.next.Text, d.next.Passage = title, text, nil
	}
	return nil
}

func (d *draft) moveTo(to *leapmuxv1.MemoryLevel) error {
	level, ok := LevelOf(to)
	if !ok {
		return refuse(codes.InvalidArgument, "Give the level that the entry moves to.")
	}
	if level != d.level {
		// The passage stands in a file of the repository that the entry leaves.
		d.level, d.next.Level, d.next.Passage = level, level.Proto(), nil
	}
	return nil
}

// undo puts back the version before the present one. The first version has none, so its undo
// deletes the entry.
func (m *Model) undo(d *draft) error {
	if d.isNew() {
		return errChangeConflict
	}
	before := d.present.Object.GetReplacesChangeId()
	if before == "" {
		if d.present.Object.GetRevision() > 1 {
			return errChangeConflict
		}
		d.deleted = true
		return nil
	}
	v, ok, err := m.version(d.present.Object.GetObjectId(), before)
	if err != nil {
		return err
	}
	if !ok || v.Entry() == nil {
		return errChangeConflict
	}
	d.putBack(v, v.Object.GetDeleted())
	return nil
}

// restore puts back a version. Without its change, it brings back a deleted entry as it was.
func (m *Model) restore(d *draft, changeID string) error {
	switch {
	case d.isNew():
		return errChangeConflict
	case changeID == "":
		if d.deleted {
			d.putBack(d.present, false)
		}
		return nil
	}
	v, ok, err := m.version(d.present.Object.GetObjectId(), changeID)
	if err != nil {
		return err
	}
	if !ok || v.Entry() == nil {
		return refuse(codes.NotFound, "This version of the entry does not exist any more.")
	}
	d.putBack(v, false)
	return nil
}

// putBack makes a stored version the next one. It keeps the mark "confirmed" of that version,
// because the mark belongs to the text.
func (d *draft) putBack(v Version, deleted bool) {
	d.deleted, d.next = deleted, proto.CloneOf(v.Entry())
	d.level, _ = LevelOf(d.next.GetLevel())
	// A passage in the default branch would delete the entry again at once.
	d.next.Passage = nil
}

func (m *Model) setPassage(d *draft, report *leapmuxv1.MemoryPassageReport) error {
	p := report.GetPassage()
	text := strings.TrimSpace(cleanText(p.GetPassage()))
	file := path.Clean(strings.ReplaceAll(p.GetPath(), `\`, "/"))
	switch {
	case d.level.Kind != LevelRepository:
		return refuse(codes.InvalidArgument, "Only an entry of a repository can stand in AGENTS.md. Move the entry to its repository first.")
	case !slices.Contains(m.LinkedRepositories(d.level.ID), p.GetRepositoryKey()):
		return refuse(codes.InvalidArgument, "The file belongs to another repository than the entry.")
	case !slices.Contains([]string{"AGENTS.md", "CLAUDE.md"}, path.Base(file)) || path.IsAbs(file) || strings.HasPrefix(file, "../") || (len(file) > 1 && file[1] == ':'):
		return refuse(codes.InvalidArgument, "Give the path of an AGENTS.md or a CLAUDE.md inside the repository.")
	case len(file) > contracts.MemoryLimitsPathMaxBytes:
		return refuse(codes.InvalidArgument, "The path is longer than %d bytes.", contracts.MemoryLimitsPathMaxBytes)
	case visibleRunes(text) < min(contracts.MemoryLimitsPassageMinChars, visibleRunes(d.next.GetText())):
		return refuse(codes.InvalidArgument, "The passage is too short to find it again. Give the whole sentence or list item, with at least %d characters without white space.", contracts.MemoryLimitsPassageMinChars)
	case p.GetBranch() == "":
		return refuse(codes.InvalidArgument, "Give the branch that holds the passage.")
	}
	if err := checkFreeText("The passage", text, contracts.MemoryLimitsPassageMaxBytes); err != nil {
		return err
	}
	if err := checkFreeText("The branch", p.GetBranch(), contracts.MemoryLimitsPathMaxBytes); err != nil {
		return err
	}
	d.next.Passage = &leapmuxv1.MemoryFilePassage{
		RepositoryKey: p.GetRepositoryKey(), Path: file, Passage: text, Branch: p.GetBranch(), ReportedAt: timestamppb.New(m.opts.Now),
		DefaultBranch: p.GetDefaultBranch(),
		StartedByUser: report.GetTaskId() != "" && m.opts.StartedByUser != nil && m.opts.StartedByUser(report.GetTaskId(), d.id),
	}
	return nil
}

func visibleRunes(text string) int {
	n := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// checkDraft refuses an entry that nobody may store. It looks at the result of all changes of the
// call, because a restore can bring back a level that is gone, and a move then follows.
func (m *Model) checkDraft(d *draft, actor Actor) error {
	if d.deleted || !d.differs() {
		return nil
	}
	if actor.Agent != nil && !m.Gets(actor.Levels, d.level) {
		return errOtherLevel
	}
	if err := checkTitle(d.next.GetTitle()); err != nil {
		return err
	}
	if d.next.GetText() == "" {
		return refuse(codes.InvalidArgument, "An entry needs a text.")
	}
	if err := checkFreeText("The text", d.next.GetText(), contracts.MemoryLimitsEntryTextMaxBytes); err != nil {
		return err
	}
	if !d.arrives() {
		return nil
	}
	return m.checkTarget(d.level)
}

// arrives reports whether the entry is new on its level.
func (d *draft) arrives() bool {
	if d.deleted {
		return false
	}
	if d.isNew() || d.present.Object.GetDeleted() {
		return true
	}
	before, _ := LevelOf(d.present.Entry().GetLevel())
	return before != d.level
}

// checkTarget refuses a level that takes no entry and no instructions.
func (m *Model) checkTarget(level Level) error {
	switch level.Kind {
	case LevelUser:
	case LevelRole:
		if _, ok := m.role(level.ID); !ok {
			return refuse(codes.NotFound, "This role does not exist.")
		}
	case LevelRepository:
		if len(level.ID) > contracts.MemoryLimitsRepositoryKeyMaxBytes {
			return refuse(codes.InvalidArgument, "The key of the repository is longer than %d bytes.", contracts.MemoryLimitsRepositoryKeyMaxBytes)
		}
	case LevelWorkspace:
		if m.opts.Workspace == nil {
			return nil
		}
		switch m.opts.Workspace(level.ID) {
		case WorkspacePresent:
		case WorkspaceArchived:
			return refuse(codes.FailedPrecondition, "This workspace is archived.")
		case WorkspaceDeleted:
			return refuse(codes.NotFound, "This workspace does not exist any more.")
		}
	}
	return nil
}

// checkRoom refuses a batch that fills a level above its limit.
func (m *Model) checkRoom(drafts []*draft) error {
	counts := map[Level]int{}
	for _, v := range m.entries {
		if level, ok := LevelOf(v.Entry().GetLevel()); ok {
			counts[level]++
		}
	}
	grows := map[Level]bool{}
	for _, d := range drafts {
		if !d.isNew() && !d.present.Object.GetDeleted() {
			before, _ := LevelOf(d.present.Entry().GetLevel())
			counts[before]--
		}
		if !d.deleted {
			counts[d.level]++
			grows[d.level] = grows[d.level] || d.arrives()
		}
	}
	for level := range grows {
		if grows[level] && counts[level] > contracts.MemoryLimitsEntriesPerLevel {
			return errFullLevel
		}
	}
	return nil
}

// differs reports whether the draft changes anything.
func (d *draft) differs() bool {
	if d.isNew() {
		return !d.deleted
	}
	return d.deleted != d.present.Object.GetDeleted() || (!d.deleted && !proto.Equal(d.next, d.present.Entry()))
}

// asks reports whether the user must decide.
func (m *Model) asks(d *draft, actor Actor, reason string) bool {
	if actor.Agent == nil || m.Mode() == leapmuxv1.MemoryMode_MEMORY_MODE_BYPASS {
		return false
	}
	// The user has a say in what the user approved, and in what every agent reads.
	if reason != "" || d.touchesConfirmed {
		return true
	}
	content := !d.deleted && (d.arrives() || !sameText(d.next, d.present.Entry()))
	return content && (d.level.Kind == LevelUser || d.level.Kind == LevelRole)
}

// object returns the entry as it goes into the account store.
func (d *draft) object(by *leapmuxv1.ChangeActor) *leapmuxv1.StoredObject {
	if d.deleted {
		return deletion(d.id, by)
	}
	return &leapmuxv1.StoredObject{ObjectId: seal.MemoryObjectPrefix + d.id, ChangedBy: by, Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: d.next}}
}

// deletion returns a deleted object. The account store keeps the last content, because the user
// can restore it for some time.
func deletion(id string, by *leapmuxv1.ChangeActor) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{ObjectId: seal.MemoryObjectPrefix + id, ChangedBy: by, Deleted: true}
}
