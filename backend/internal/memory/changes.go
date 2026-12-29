package memory

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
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

// NoRepositoryText is the refusal for a folder outside of every repository. The command line knows it by this
// text, and gives an agent the level that fits.
const NoRepositoryText = "This is no repository."

func refuse(code codes.Code, format string, args ...any) error {
	return &Refusal{Code: code, Text: fmt.Sprintf(format, args...)}
}

// The refusals that a caller compares or that several rules use.
var (
	ErrOff                    = &Refusal{Code: codes.FailedPrecondition, Text: "The shared memory is off. The user can turn it on in Preferences."}
	ErrOnlyUser               = &Refusal{Code: codes.PermissionDenied, Text: "Only the user can change this. Tell the user what you suggest."}
	ErrRepositoryRoleNoMemory = &Refusal{Code: codes.InvalidArgument, Text: "This role comes from the repository and has no memory. Use --level repository."}

	errOtherLevel = &Refusal{Code: codes.PermissionDenied, Text: "This entry stands on a level that you do not get."}
	errNoVersion  = &Refusal{Code: codes.NotFound, Text: "This version of the entry does not exist any more."}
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
	// Origins has the checkout in which the caller states a new title or a new text, by the ID of the
	// changed entry. Without one, a new entry gets none, and an edit keeps the one of the entry.
	Origins map[string]*leapmuxv1.MemoryOrigin
	// Tidies has the IDs of entries printed by an active tidying run. Non-nil only for the own agent
	// of a tidying run while the run works for the first time (Section 3.38).
	Tidies map[string]bool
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
	EntryID string
	Outcome leapmuxv1.MemoryChangeOutcome
}

// Applied is the answer to a batch: the objects to write, and one result for each change. With a
// conflict, it has no object.
type Applied struct {
	Objects []*leapmuxv1.StoredObject
	Results []ChangeResult
}

// Apply decides about the changes of one call. An error is always a *Refusal, except when the
// earlier versions of an object cannot be read.
func Apply(m *Model, actor Actor, changes []*leapmuxv1.MemoryEntryChange) (Applied, error) {
	if actor.Agent != nil && !m.Enabled() {
		return Applied{}, ErrOff
	}
	if n := len(changes); n == 0 || n > contracts.MemoryLimitsChangesPerBatch {
		return Applied{}, refuse(codes.InvalidArgument, "One call has 1 to %d changes.", contracts.MemoryLimitsChangesPerBatch)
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
		result := ChangeResult{EntryID: d.id, Outcome: leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED}
		target := EntryNoticeTarget(d.id)
		if d.differs() {
			applied.Objects = append(applied.Objects, d.object(actor.Proto()))
			if actor.Agent == nil {
				if clr := ClearNotice(m, target); clr != nil {
					applied.Objects = append(applied.Objects, clr)
				}
			} else if needsEntryNotice(m, d, actor) {
				kind := leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED
				baseline := d.present.ChangeID
				switch {
				case d.deleted:
					kind = leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED
				case d.isNew():
					kind = leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED
					baseline = ""
				}
				var (
					title      string
					entryLevel *leapmuxv1.MemoryLevel
				)
				if d.deleted {
					title = d.present.Entry().GetTitle()
					entryLevel = d.present.Entry().GetLevel()
				} else {
					title = d.next.GetTitle()
					entryLevel = d.level.Proto()
				}
				applied.Objects = append(applied.Objects, UpsertNotice(m, target, actor, kind, baseline, NoticeUpdateOptions{
					TargetLabel: title,
					EntryLevel:  entryLevel,
				}))
			}
		} else if actor.Agent == nil {
			if clr := ClearNotice(m, target); clr != nil {
				applied.Objects = append(applied.Objects, clr)
			}
		}
		for _, i := range d.results {
			applied.Results[i] = result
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
	// origin is where the text comes from. next has it only when its level keeps one: see originOn.
	// Keeping it on draft lets a move within the same batch restore the origin when moving back to a tracked level.
	origin *leapmuxv1.MemoryOrigin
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
	return &draft{id: id, present: v, next: proto.CloneOf(v.Entry()), level: level, deleted: v.Object.GetDeleted(), origin: v.Entry().GetOrigin()}, nil
}

func checkObjectID(id string) error {
	if id == SettingsID || id == ReadStateID || id == BranchesID || id == TidyStateID ||
		strings.HasPrefix(id, NoticePrefix) ||
		seal.ValidateObjectID(seal.MemoryObjectPrefix+id) != nil {
		return refuse(codes.InvalidArgument, "This is no ID of an entry.")
	}
	return nil
}

func (d *draft) isNew() bool { return d.present.Object == nil }

// change applies one change to a draft. It returns errChangeConflict or a *Refusal.
func (m *Model) change(d *draft, actor Actor, change *leapmuxv1.MemoryEntryChange) error {
	if actor.Agent != nil && !d.isNew() {
		presentLevel, _ := LevelOf(d.present.Entry().GetLevel())
		if !m.Gets(actor.Levels, d.level) || !m.Gets(actor.Levels, presentLevel) {
			if !actor.canTidy(d, change) {
				return errOtherLevel
			}
		}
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
		err = m.add(d, c.Add, actor)
	case *leapmuxv1.MemoryEntryChange_Edit:
		err = m.edit(d, c.Edit, actor, expected)
	case *leapmuxv1.MemoryEntryChange_MoveTo:
		if d.deleted || (expected != nil && !sameLevel(expected, d.present.Entry())) {
			return errChangeConflict
		}
		err = m.moveTo(d, c.MoveTo)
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

func (m *Model) add(d *draft, add *leapmuxv1.MemoryEntryDraft, actor Actor) error {
	level, ok := LevelOf(add.GetLevel())
	if !ok {
		return refuse(codes.InvalidArgument, "A new entry needs a level.")
	}
	if level.Kind == LevelRole && RepositoryRoleName(level.ID) != "" {
		return ErrRepositoryRoleNoMemory
	}
	d.level, d.deleted = level, false
	d.next = &leapmuxv1.MemoryEntry{
		Title: cleanTitle(add.GetTitle()), Text: cleanText(add.GetText()), Level: level.Proto(),
		CreatedBy: actor.Proto(), CreatedAt: timestamppb.New(m.opts.Now), Confirmed: actor.Agent == nil,
	}
	m.state(d, actor.Origins[d.id])
	return nil
}

// state records that somebody states the title and the text of a draft now, and in which checkout. Without
// an origin, the entry keeps its own.
func (m *Model) state(d *draft, origin *leapmuxv1.MemoryOrigin) {
	d.next.StatedAt = timestamppb.New(m.opts.Now)
	if origin == nil {
		origin = d.origin
	}
	m.comesFrom(d, origin)
}

// comesFrom records from which checkout the text of a draft comes.
func (m *Model) comesFrom(d *draft, origin *leapmuxv1.MemoryOrigin) {
	d.origin, d.next.Origin = origin, proto.CloneOf(m.originOn(d.level, origin))
}

func (m *Model) edit(d *draft, edit *leapmuxv1.MemoryTextEdit, actor Actor, expected *leapmuxv1.MemoryEntry) error {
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
	case changed:
		// The file holds another fact now.
		d.next.Title, d.next.Text, d.next.Passage = title, text, nil
		d.next.Confirmed = actor.Agent == nil
		origin := actor.Origins[d.id]
		if actor.Agent != nil && actor.Tidies != nil && !d.isNew() && m.isGoneBranch(d.present.Entry()) {
			origin = d.present.Entry().GetOrigin()
		}
		m.state(d, origin)
	case actor.Agent == nil && !d.next.GetConfirmed():
		// The user says that the text is true, and changes nothing about the checkout that it came from.
		d.next.Confirmed = true
		m.state(d, nil)
	}
	return nil
}

func (m *Model) moveTo(d *draft, to *leapmuxv1.MemoryLevel) error {
	level, ok := LevelOf(to)
	if !ok {
		return refuse(codes.InvalidArgument, "Give the level that the entry moves to.")
	}
	if level.Kind == LevelRole && RepositoryRoleName(level.ID) != "" {
		return ErrRepositoryRoleNoMemory
	}
	if level != d.level {
		// The passage stands in a file of the repository that the entry leaves.
		d.level, d.next.Level, d.next.Passage = level, level.Proto(), nil
		m.comesFrom(d, d.origin)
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
		return errNoVersion
	}
	d.putBack(v, false)
	return nil
}

// putBack makes a stored version the next one. It keeps the mark "confirmed" of that version,
// because the mark belongs to the text.
func (d *draft) putBack(v Version, deleted bool) {
	d.deleted, d.next, d.origin = deleted, proto.CloneOf(v.Entry()), v.Entry().GetOrigin()
	d.level, _ = LevelOf(d.next.GetLevel())
	// A passage in the default branch would delete the entry again at once.
	d.next.Passage = nil
}

func (m *Model) setPassage(d *draft, report *leapmuxv1.MemoryPassageReport) error {
	p := report.GetPassage()
	// The passage must stay as the file has it, also with its hidden characters. Otherwise nobody finds it there.
	text := strings.TrimSpace(lineEnds.Replace(p.GetPassage()))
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
		if !actor.Tidies[d.id] || d.isNew() || d.arrives() || d.level.Kind == LevelWorkspace {
			return errOtherLevel
		}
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
		if RepositoryRoleName(level.ID) != "" {
			return ErrRepositoryRoleNoMemory
		}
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

// needsEntryNotice reports whether an agent's entry change warrants a Needs Attention MemoryNotice.
func needsEntryNotice(m *Model, d *draft, actor Actor) bool {
	if actor.Agent == nil {
		return false
	}
	// Passage-only updates do not change the entry content, level, confirmation, or deleted state.
	if !d.isNew() && d.deleted == d.present.Object.GetDeleted() && sameContent(d.next, d.present.Entry()) && d.next.GetConfirmed() == d.present.Entry().GetConfirmed() {
		return false
	}
	if d.touchesConfirmed {
		return true
	}
	if d.level.Kind == LevelUser || d.level.Kind == LevelRole {
		return true
	}
	if !d.isNew() {
		if prevLevel, ok := LevelOf(d.present.Entry().GetLevel()); ok && (prevLevel.Kind == LevelUser || prevLevel.Kind == LevelRole) {
			return true
		}
	}
	if actor.Tidies != nil && !d.isNew() && m.isGoneBranch(d.present.Entry()) && (d.deleted || d.arrives()) {
		return true
	}
	_, hasLiveNotice := m.NoticeFor(EntryNoticeTarget(d.id))
	return hasLiveNotice
}

// sameContent compares what the user reads of an entry.
func sameContent(a, b *leapmuxv1.MemoryEntry) bool { return sameText(a, b) && sameLevel(a, b) }

func (a Actor) canTidy(d *draft, change *leapmuxv1.MemoryEntryChange) bool {
	if !a.Tidies[d.id] || d.level.Kind == LevelWorkspace {
		return false
	}
	if !d.isNew() {
		if presentLevel, ok := LevelOf(d.present.Entry().GetLevel()); ok && presentLevel.Kind == LevelWorkspace {
			return false
		}
	}
	switch change.GetChange().(type) {
	case *leapmuxv1.MemoryEntryChange_Edit, *leapmuxv1.MemoryEntryChange_MoveTo, *leapmuxv1.MemoryEntryChange_Delete:
		return true
	default:
		return false
	}
}

func (m *Model) isGoneBranch(entry *leapmuxv1.MemoryEntry) bool {
	state, _ := m.BranchOf(entry.GetOrigin())
	return state == leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE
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
