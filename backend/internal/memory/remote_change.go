package memory

import (
	"slices"

	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// RemoteState says what a changed remote means for the memory of a clone.
type RemoteState int

const (
	// RemoteSettled: nothing stays behind under the key before, or the user linked both keys.
	RemoteSettled RemoteState = iota
	// RemoteStartsEmpty: the user decided against the memory under the key before.
	RemoteStartsEmpty
	// RemoteWaits: the user must decide, and the question waits already.
	RemoteWaits
	// RemoteOpen: nobody asked the user yet.
	RemoteOpen
)

// RemoteStateOf returns what is known about a clone whose main key changed. Every clone with the
// same two keys shares one question.
func (m *Model) RemoteStateOf(previous, present string) RemoteState {
	linked := m.LinkedRepositories(previous)
	if slices.Contains(linked, present) {
		return RemoteSettled
	}
	same := func(v Version) bool {
		change := v.Object.GetMemoryRequest().GetRemoteChange()
		return change != nil && change.GetPreviousKey() == previous && change.GetPresentKey() == present
	}
	if slices.ContainsFunc(m.requests, same) {
		return RemoteWaits
	}
	if i := slices.IndexFunc(m.deleted, same); i >= 0 {
		if m.deleted[i].Object.GetMemoryRequest().GetState() == leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED {
			return RemoteStartsEmpty
		}
		return RemoteSettled // The user separated the two again.
	}
	for _, key := range linked {
		if m.holdsAnything(Level{Kind: LevelRepository, ID: key}) {
			return RemoteOpen
		}
	}
	return RemoteSettled
}

func (m *Model) holdsAnything(level Level) bool {
	return len(m.InstructionsOf(level).Objects) > 0 || slices.ContainsFunc(m.entries, func(v Version) bool {
		l, ok := LevelOf(v.Entry().GetLevel())
		return ok && l == level
	})
}

// AskAboutRemote returns the question whether the memory of a clone stays after its remote changed.
// It returns nothing when there is nothing to ask.
func AskAboutRemote(m *Model, change *leapmuxv1.MemoryRemoteChange) []*leapmuxv1.StoredObject {
	if m.RemoteStateOf(change.GetPreviousKey(), change.GetPresentKey()) != RemoteOpen {
		return nil
	}
	return []*leapmuxv1.StoredObject{requestObject(m.opts.NewID(), Actor{}.Proto(), &leapmuxv1.MemoryRequest{
		Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: change},
		AskedAt:  timestamppb.New(m.opts.Now),
		State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
	})}
}
