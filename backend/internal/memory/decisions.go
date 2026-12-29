package memory

import (
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// withdrawn returns a question that ended without an answer.
func (m *Model) withdrawn(v Version, reason string) *leapmuxv1.StoredObject {
	request := proto.CloneOf(v.Object.GetMemoryRequest())
	request.State = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN
	request.DecidedAt, request.SnoozedUntil, request.EndedReason = timestamppb.New(m.opts.Now), nil, reason
	object := requestObject(v.ID(), Actor{}.Proto(), request)
	object.Deleted = true
	return object
}

func requestObject(id string, by *leapmuxv1.ChangeActor, request *leapmuxv1.MemoryRequest) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{ObjectId: seal.MemoryObjectPrefix + id, ChangedBy: by, Body: &leapmuxv1.StoredObject_MemoryRequest{MemoryRequest: request}}
}

// Outdated reports whether a waiting MemoryFileMatch question no longer matches the entry or file.
func (m *Model) Outdated(request *leapmuxv1.MemoryRequest) bool {
	if fm := request.GetFileMatch(); fm != nil {
		v, ok := m.objects[fm.GetEntryId()]
		return !ok || v.Object.GetDeleted() || v.Entry().GetPassage().GetFileChanged() || !sameReport(v.Entry().GetPassage(), fm.GetPassage())
	}
	return false
}

var (
	errPassageGone = &Refusal{Code: codes.Aborted, Text: "The entry or the file changed since LeapMux asked, so you can only keep the entry."}
	errWithdrawn   = &Refusal{Code: codes.Aborted, Text: "This question does not wait any more."}
)

// Answer is what the user decides about a MemoryRemoteChange or MemoryFileMatch question.
type Answer struct {
	// ExpectedChangeID is the version of the question that the user saw. Empty: the present one.
	ExpectedChangeID string
	Allow            bool
	Note             string
}

// Decide returns the objects of a decision: the question, which is over now, and what the
// decision changes. An error is always a *Refusal.
func Decide(m *Model, requestID string, answer Answer) ([]*leapmuxv1.StoredObject, error) {
	v, ok := m.objects[requestID]
	if !ok || v.Object.GetMemoryRequest() == nil {
		return nil, refuse(codes.NotFound, "This question does not exist.")
	}
	if err := isOver(v.Object.GetMemoryRequest()); err != nil {
		return nil, err
	}
	if v.Object.GetDeleted() {
		return nil, errDecided
	}
	if answer.ExpectedChangeID != "" && answer.ExpectedChangeID != v.ChangeID {
		return nil, ErrChanged
	}
	if err := checkFreeText("The note", answer.Note, contracts.MemoryLimitsReasonMaxBytes); err != nil {
		return nil, err
	}
	request := proto.CloneOf(v.Object.GetMemoryRequest())
	if answer.Allow {
		if reason := m.endReason(request); reason != "" {
			return nil, noAnswer(reason)
		}
	}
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
	case *leapmuxv1.MemoryRequest_FileMatch:
		v := m.objects[q.FileMatch.GetEntryId()]
		switch outdated := m.Outdated(request); {
		case answer.Allow && outdated:
			return nil, errPassageGone
		case answer.Allow:
			out := []*leapmuxv1.StoredObject{deletion(v.ID(), request.GetAskedBy())}
			if clr := ClearNotice(m, EntryNoticeTarget(v.ID())); clr != nil {
				out = append(out, clr)
			}
			return out, nil
		case !outdated:
			d := &draft{id: v.ID(), next: proto.CloneOf(v.Entry())}
			d.next.Passage = nil
			return []*leapmuxv1.StoredObject{d.object(Actor{}.Proto())}, nil
		}
	case *leapmuxv1.MemoryRequest_RemoteChange:
		if answer.Allow {
			return Link(m, []string{q.RemoteChange.GetPreviousKey(), q.RemoteChange.GetPresentKey()})
		}
	}
	return nil, nil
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
