package memory

import (
	"errors"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// question returns the request that lets the user decide about a draft. A second identical
// question of the same agent replaces the first one, and it stays hidden when the user hid it.
func (m *Model) question(d *draft, actor Actor, reason string) *leapmuxv1.StoredObject {
	request := &leapmuxv1.MemoryRequest{
		Question: &leapmuxv1.MemoryRequest_Change{Change: d.proposal()},
		Reason:   reason,
		AskedBy:  actor.Proto(),
		AskedAt:  timestamppb.New(m.opts.Now),
		State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
	}
	if !d.isNew() {
		request.Seen = entryDraft(d.present.Entry())
	}
	id := ""
	for _, v := range m.requests {
		asked := v.Object.GetMemoryRequest()
		if asked.GetAskedBy().GetAgent().GetAgentId() == actor.Agent.GetAgentId() && proto.Equal(asked.GetChange(), request.GetChange()) {
			id, request.SnoozedUntil = v.ID(), asked.GetSnoozedUntil()
		}
	}
	if id == "" {
		id = m.opts.NewID()
	}
	return requestObject(id, actor.Proto(), request)
}

func requestObject(id string, by *leapmuxv1.ChangeActor, request *leapmuxv1.MemoryRequest) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{ObjectId: seal.MemoryObjectPrefix + id, ChangedBy: by, Body: &leapmuxv1.StoredObject_MemoryRequest{MemoryRequest: request}}
}

func entryDraft(entry *leapmuxv1.MemoryEntry) *leapmuxv1.MemoryEntryDraft {
	return &leapmuxv1.MemoryEntryDraft{Title: entry.GetTitle(), Text: entry.GetText(), Level: proto.CloneOf(entry.GetLevel())}
}

// proposal returns the change of a draft in a form that means the same later. The changes of one
// call that belong to one entry become the complete new entry.
func (d *draft) proposal() *leapmuxv1.MemoryEntryChange {
	proposal := &leapmuxv1.MemoryEntryChange{EntryId: d.id}
	switch {
	case d.deleted:
		proposal.Change = &leapmuxv1.MemoryEntryChange_Delete{Delete: &emptypb.Empty{}}
	case len(d.changes) > 1:
		proposal.Change = &leapmuxv1.MemoryEntryChange_Add{Add: entryDraft(d.next)}
	case d.changes[0].GetUndo() != nil:
		proposal.Change = &leapmuxv1.MemoryEntryChange_RestoreChangeId{RestoreChangeId: d.present.Object.GetReplacesChangeId()}
	default:
		proposal.Change = proto.CloneOf(d.changes[0]).GetChange()
	}
	return proposal
}

// Outdated reports whether the entry differs from the one that the agent saw, in something that
// the proposed change touches. The user must then look at the entry again.
func (m *Model) Outdated(request *leapmuxv1.MemoryRequest) bool {
	if match := request.GetFileMatch(); match != nil {
		v, ok := m.objects[match.GetEntryId()]
		return !ok || v.Object.GetDeleted() || v.Entry().GetPassage().GetFileChanged() || !sameReport(v.Entry().GetPassage(), match.GetPassage())
	}
	change := request.GetChange()
	if change == nil {
		return false
	}
	v, ok := m.objects[change.GetEntryId()]
	seen := request.GetSeen()
	if seen == nil {
		return ok // Somebody created the entry meanwhile.
	}
	if !ok {
		return true
	}
	restores := false
	title, text, level := false, false, false
	switch c := change.GetChange().(type) {
	case *leapmuxv1.MemoryEntryChange_Edit:
		title, text = c.Edit.Title != nil, c.Edit.GetText() != nil
	case *leapmuxv1.MemoryEntryChange_MoveTo:
		level = true
	case *leapmuxv1.MemoryEntryChange_Delete, *leapmuxv1.MemoryEntryChange_SetPassage:
		title, text = true, true
	case *leapmuxv1.MemoryEntryChange_RestoreChangeId, *leapmuxv1.MemoryEntryChange_Add:
		title, text, level, restores = true, true, true, true
	}
	present := entryDraft(v.Entry())
	return (v.Object.GetDeleted() && !restores) ||
		(title && present.GetTitle() != seen.GetTitle()) ||
		(text && present.GetText() != seen.GetText()) ||
		(level && !proto.Equal(present.GetLevel(), seen.GetLevel()))
}

// Proposed returns the entry as the agent wants it. The change applies to the present entry, or to
// the one that the agent saw when the question is outdated. It is nil for a deletion, for a question
// of LeapMux itself, and for a version that nobody has any more.
func (m *Model) Proposed(request *leapmuxv1.MemoryRequest) *leapmuxv1.MemoryEntryDraft {
	change := request.GetChange()
	if add := change.GetAdd(); add != nil {
		return proto.CloneOf(add)
	}
	if change == nil {
		return nil
	}
	d, err := m.draftOf(change)
	if err != nil {
		return nil
	}
	if seen := request.GetSeen(); seen != nil && m.Outdated(request) {
		d.level, _ = LevelOf(seen.GetLevel())
		d.next.Title, d.next.Text, d.next.Level, d.deleted = seen.GetTitle(), seen.GetText(), proto.CloneOf(seen.GetLevel()), false
	}
	var user Actor
	switch c := change.GetChange().(type) {
	case *leapmuxv1.MemoryEntryChange_Edit:
		err = d.edit(c.Edit, user, d.present.Entry())
	case *leapmuxv1.MemoryEntryChange_MoveTo:
		err = d.moveTo(c.MoveTo)
	case *leapmuxv1.MemoryEntryChange_RestoreChangeId:
		err = m.restore(d, c.RestoreChangeId)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	return entryDraft(d.next)
}

// Answer is what the user decides about a question.
type Answer struct {
	// ExpectedChangeID is the version of the question that the user saw. Empty: the present one.
	ExpectedChangeID string

	Allow bool
	Note  string
	// Text and Level replace the proposed ones. They need Allow.
	Text  *string
	Level *leapmuxv1.MemoryLevel
	// NewEntryID is the ID of the entry that Level can need: see allowElsewhere.
	NewEntryID string
}

// Decide returns the objects of a decision: the question, which is over now, and what the
// decision changes. An error is always a *Refusal, except when the earlier versions of an object
// cannot be read.
func Decide(m *Model, requestID string, answer Answer) ([]*leapmuxv1.StoredObject, error) {
	v, ok := m.objects[requestID]
	if !ok || v.Object.GetMemoryRequest() == nil {
		return nil, refuse(codes.NotFound, "This question does not exist.")
	}
	if v.Object.GetDeleted() {
		return nil, refuse(codes.Aborted, "Somebody already decided this question.")
	}
	if answer.ExpectedChangeID != "" && answer.ExpectedChangeID != v.ChangeID {
		return nil, ErrChanged
	}
	if err := checkFreeText("The note", answer.Note, contracts.MemoryLimitsReasonMaxBytes); err != nil {
		return nil, err
	}
	if !answer.Allow && (answer.Text != nil || answer.Level != nil) {
		return nil, refuse(codes.InvalidArgument, "Only an allowed change can get another text or another level.")
	}
	request := proto.CloneOf(v.Object.GetMemoryRequest())
	changed, err := m.consequence(request, answer)
	if err != nil {
		return nil, err
	}
	request.State = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED
	if answer.Allow {
		request.State = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED
	}
	request.DecisionNote, request.DecidedAt, request.SnoozedUntil = answer.Note, timestamppb.New(m.opts.Now), nil
	decided := requestObject(requestID, Actor{}.Proto(), request)
	decided.Deleted = true
	return append(changed, decided), nil
}

// consequence returns what a decision changes besides the question.
func (m *Model) consequence(request *leapmuxv1.MemoryRequest, answer Answer) ([]*leapmuxv1.StoredObject, error) {
	switch q := request.GetQuestion().(type) {
	case *leapmuxv1.MemoryRequest_Change:
		if answer.Allow {
			return m.allowChange(request, answer)
		}
	case *leapmuxv1.MemoryRequest_FileMatch:
		if answer.Text != nil || answer.Level != nil {
			return nil, refuse(codes.InvalidArgument, "This question has no text and no level.")
		}
		v := m.objects[q.FileMatch.GetEntryId()]
		switch outdated := m.Outdated(request); {
		case answer.Allow && outdated:
			return nil, errOutdated
		case answer.Allow:
			return []*leapmuxv1.StoredObject{deletion(v.ID(), request.GetAskedBy())}, nil
		case !outdated:
			d := &draft{id: v.ID(), next: proto.CloneOf(v.Entry())}
			d.next.Passage = nil
			return []*leapmuxv1.StoredObject{d.object(Actor{}.Proto())}, nil
		}
	case *leapmuxv1.MemoryRequest_RemoteChange:
		if answer.Text != nil || answer.Level != nil {
			return nil, refuse(codes.InvalidArgument, "This question has no text and no level.")
		}
		if answer.Allow {
			return Link(m, []string{q.RemoteChange.GetPreviousKey(), q.RemoteChange.GetPresentKey()})
		}
	}
	return nil, nil
}

var errOutdated = &Refusal{Code: codes.Aborted, Text: "The entry changed since the agent asked. Edit the text, or deny."}

func (m *Model) allowChange(request *leapmuxv1.MemoryRequest, answer Answer) ([]*leapmuxv1.StoredObject, error) {
	change := proto.CloneOf(request.GetChange())
	if change.GetDelete() != nil && (answer.Text != nil || answer.Level != nil) {
		return nil, refuse(codes.InvalidArgument, "This question is about a deletion, so it has no new text and no new level.")
	}
	d, err := m.draftOf(change)
	if err != nil {
		return nil, err
	}
	// The user acts here, so the rules for an agent do not apply.
	var user Actor
	switch outdated := m.Outdated(request); {
	case outdated && answer.Text == nil:
		return nil, errOutdated
	case outdated || (change.GetAdd() != nil && !d.isNew()):
		// The parts of the proposal that are still certain. The user wrote the text.
		if d.isNew() {
			return nil, errOutdated
		}
		d.deleted = false
		if draft := change.GetAdd(); draft != nil {
			d.next.Title, d.next.Text = draft.GetTitle(), draft.GetText()
			err = d.moveTo(draft.GetLevel())
		} else if edit := change.GetEdit(); edit != nil && edit.Title != nil {
			d.next.Title = cleanTitle(edit.GetTitle())
		} else if to := change.GetMoveTo(); to != nil {
			err = d.moveTo(to)
		} else if proposed := m.Proposed(request); change.GetRestoreChangeId() != "" && proposed != nil {
			d.next.Title = proposed.GetTitle()
		}
		if err != nil {
			return nil, err
		}
	default:
		// The question holds only while the entry is the one that the agent saw.
		change.ExpectedChangeId = d.present.ChangeID
		if err := m.change(d, user, change); errors.Is(err, errChangeConflict) {
			return nil, errOutdated
		} else if err != nil {
			return nil, err
		}
	}
	by := request.GetAskedBy()
	if answer.Text != nil {
		d.next.Text, by = cleanText(*answer.Text), user.Proto()
	}
	if answer.Level != nil {
		if d, err = m.allowElsewhere(d, change, answer); err != nil {
			return nil, err
		}
		if d.id != change.GetEntryId() {
			request.SavedEntryId = d.id
		}
	}
	if !d.deleted {
		d.next.Confirmed = true
		if d.isNew() {
			d.next.CreatedBy = request.GetAskedBy()
		}
		if !d.isNew() && !sameText(d.next, d.present.Entry()) {
			d.next.Passage = nil
		}
	}
	if err := m.checkDraft(d, user); err != nil {
		return nil, err
	}
	if err := m.checkRoom([]*draft{d}); err != nil {
		return nil, err
	}
	if !d.differs() {
		return nil, nil
	}
	return []*leapmuxv1.StoredObject{d.object(by)}, nil
}

var errSavedBefore = &Refusal{Code: codes.Aborted, Text: "An earlier answer already saved a changed copy of this entry there. Edit the text, or deny."}

// allowElsewhere returns the work on the entry that gets an allowed change on the level of the answer.
// A new entry starts there, and a move goes there. The change of an entry of another level leaves this
// entry as it is, because the agents of its level still need it. A new entry then holds the change.
func (m *Model) allowElsewhere(d *draft, change *leapmuxv1.MemoryEntryChange, answer Answer) (*draft, error) {
	if d.isNew() || change.GetMoveTo() != nil {
		return d, d.moveTo(answer.Level)
	}
	level, _ := LevelOf(answer.Level)
	present, _ := LevelOf(d.present.Entry().GetLevel())
	linked := present.Kind == LevelRepository && level.Kind == LevelRepository && slices.Contains(m.LinkedRepositories(present.ID), level.ID)
	if level == present || linked {
		return d, d.moveTo(present.Proto())
	}
	if saved, ok := m.savedElsewhere(d.id, level); ok {
		return m.changeSaved(saved, d, answer)
	}
	add := &leapmuxv1.MemoryEntryChange{EntryId: answer.NewEntryID, Change: &leapmuxv1.MemoryEntryChange_Add{
		Add: &leapmuxv1.MemoryEntryDraft{Title: d.next.GetTitle(), Text: d.next.GetText(), Level: answer.Level},
	}}
	own, err := m.draftOf(add)
	if err != nil {
		return nil, err
	}
	return own, m.change(own, Actor{}, add)
}

// savedElsewhere returns the entry that an earlier answer saved on a level instead of a change of an entry.
func (m *Model) savedElsewhere(entryID string, level Level) (Version, bool) {
	for _, decided := range m.deleted {
		request := decided.Object.GetMemoryRequest()
		if request.GetSavedEntryId() == "" || request.GetChange().GetEntryId() != entryID {
			continue
		}
		saved := m.objects[request.GetSavedEntryId()]
		if on, ok := LevelOf(saved.Entry().GetLevel()); ok && on == level && !saved.Object.GetDeleted() {
			return saved, true
		}
	}
	return Version{}, false
}

// changeSaved puts an allowed change into the entry that an earlier answer saved. A second entry of this
// level would contradict it. The question does not show this entry, so the user must state the text.
func (m *Model) changeSaved(saved Version, d *draft, answer Answer) (*draft, error) {
	own, err := m.draftOf(&leapmuxv1.MemoryEntryChange{EntryId: saved.ID()})
	if err != nil {
		return nil, err
	}
	if title := d.next.GetTitle(); title != d.present.Entry().GetTitle() {
		own.next.Title = title
	}
	own.next.Text = d.next.GetText()
	if answer.Text == nil && !sameText(own.next, saved.Entry()) {
		return nil, errSavedBefore
	}
	return own, nil
}

// Snooze hides a question until a time. The zero time shows it again.
func Snooze(m *Model, requestID string, until time.Time) ([]*leapmuxv1.StoredObject, error) {
	v, ok := m.objects[requestID]
	if !ok || v.Object.GetMemoryRequest() == nil || v.Object.GetDeleted() {
		return nil, refuse(codes.NotFound, "This question does not wait any more.")
	}
	request := proto.CloneOf(v.Object.GetMemoryRequest())
	request.SnoozedUntil = nil
	if !until.IsZero() {
		request.SnoozedUntil = timestamppb.New(until)
	}
	if proto.Equal(request, v.Object.GetMemoryRequest()) {
		return nil, nil
	}
	return []*leapmuxv1.StoredObject{requestObject(requestID, Actor{}.Proto(), request)}, nil
}
