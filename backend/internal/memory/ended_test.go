package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

const (
	stateWaiting   = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING
	stateWithdrawn = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN
)

// together commits a change with the questions that it makes hopeless, as the Worker does.
func (s *store) together(objects []*leapmuxv1.StoredObject, err error) {
	s.t.Helper()
	require.NoError(s.t, err)
	s.commit(WithEnded(s.model(), objects))
}

func (s *store) userDoes(change *leapmuxv1.MemoryEntryChange) {
	s.t.Helper()
	applied, err := Apply(s.model(), theUser, []*leapmuxv1.MemoryEntryChange{change})
	s.together(applied.Objects, err)
}

func (s *store) askFileMatch(entryID string) string {
	s.t.Helper()
	s.must(codexAgent, passage(entryID, "", nil))
	s.write(PassageArrived(s.model(), entryID, s.get(entryID).Entry().GetPassage(), "main"))
	reqs := s.model().Requests()
	require.NotEmpty(s.t, reqs)
	return reqs[len(reqs)-1].ID()
}

// A FileMatch question ends in the change that deletes its entry. Every other question waits on.
func TestWithEnded(t *testing.T) {
	t.Parallel()
	deleteEntry := func(s *store) { s.userDoes(remove("e")) }
	const entryGone = "The entry was deleted."

	for name, tc := range map[string]struct {
		ask     func(s *store) string
		change  func(s *store)
		reason  string
		changed string // An object of the same change.
	}{
		"a passage of a deleted entry": {
			ask: func(s *store) string { return s.askFileMatch("e") }, change: deleteEntry, reason: entryGone, changed: "e",
		},
		"a passage of another entry stays waiting": {
			ask: func(s *store) string { return s.askFileMatch("f") }, change: deleteEntry,
		},
		"a passage after a text edit stays waiting": {
			ask: func(s *store) string { return s.askFileMatch("e") }, change: func(s *store) { s.userDoes(appendText("e", "More.")) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.entry("e", repoLevel, true)
			s.entry("f", repoLevel, true)
			id := tc.ask(s)
			s.write(Snooze(s.model(), id, s.now.Add(time.Hour)))
			before := s.changeID(id)
			require.Empty(t, EndHopeless(s.model(), nil))
			tc.change(s)
			if tc.reason == "" {
				assert.Equal(t, stateWaiting, s.request(id).GetState())
				assert.Equal(t, before, s.changeID(id))
				assert.Empty(t, EndHopeless(s.model(), nil))
				return
			}
			ended := s.request(id)
			assert.Equal(t, stateWithdrawn, ended.GetState())
			assert.Equal(t, tc.reason, ended.GetEndedReason())
			assert.True(t, s.get(id).Object.GetDeleted())
			assert.Equal(t, s.changeID(tc.changed), s.changeID(id), "both change together")
			assert.Nil(t, ended.GetSnoozedUntil())
			assert.NotNil(t, ended.GetDecidedAt())
			for _, answer := range []Answer{{Allow: true}, {Allow: false}} {
				assert.Equal(t, noAnswer(tc.reason), s.decide(id, answer))
			}
			assert.Equal(t, "This question does not wait any more. "+tc.reason, s.model().RefusalOf(ended))

			// The user restores the deletion. The question stays ended.
			if tc.changed == "e" {
				s.userDoes(undo("e"))
				assert.False(t, s.get("e").Object.GetDeleted())
				assert.Equal(t, stateWithdrawn, s.request(id).GetState())
				assert.Empty(t, s.model().Requests())
			}
		})
	}
}

// A machine that ends nothing deleted the entry. The next one that sees it ends the question.
func TestEndHopeless_AfterAnotherMachine(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	id := s.askFileMatch("e")
	s.must(theUser, remove("e"))
	require.Equal(t, stateWaiting, s.request(id).GetState())
	gone := noAnswer("The entry was deleted.")
	assert.Equal(t, gone, s.decide(id, Answer{Allow: true}))
	// Two machines see it. The second change finds nothing to do.
	first, second := EndHopeless(s.model(), nil), EndHopeless(s.model(), nil)
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	s.commit(first)
	assert.Empty(t, EndHopeless(s.model(), nil))
	assert.Equal(t, gone, s.decide(id, Answer{}))
}

func TestRefusal(t *testing.T) {
	t.Parallel()
	t.Run("a question that somebody decided", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		id := s.askFileMatch("e")
		require.NoError(t, s.decide(id, Answer{}))
		assert.Equal(t, "Somebody already decided this question.", s.model().RefusalOf(s.request(id)))
	})
	t.Run("a question of LeapMux", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		remote := func(previous, present string) *leapmuxv1.MemoryRequest {
			return &leapmuxv1.MemoryRequest{State: stateWaiting, Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{PreviousKey: previous, PresentKey: present}}}
		}
		assert.Empty(t, s.model().RefusalOf(remote("github.com/a/x", "github.com/b/x")))
		assert.Equal(t, "Give two different repositories.", s.model().RefusalOf(remote("github.com/a/x", "github.com/a/x")))
	})
}

// A change of the account store has a limit for its objects and for its bytes.
func TestWithEnded_InOneChange(t *testing.T) {
	t.Parallel()
	long := func(i int) string {
		return strings.Repeat("x", contracts.MemoryLimitsEntryTextMaxBytes-10) + fmt.Sprint(i)
	}
	for name, tc := range map[string]struct {
		entries int
		text    func(i int) string
	}{
		"many objects": {contracts.MemoryLimitsObjectsPerChange + 20, func(i int) string { return fmt.Sprint("Text ", i) }},
		"many bytes":   {contracts.MemoryLimitsObjectsPerChange + 20, long},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			var deletes []*leapmuxv1.MemoryEntryChange
			for i := range tc.entries {
				id := fmt.Sprintf("n%03d", i)
				s.must(theUser, add(id, repoLevel, "T", tc.text(i)))
				s.askFileMatch(id)
				deletes = append(deletes, remove(id))
			}
			// Delete all entries in a single batch and end every FileMatch question within change limits.
			// Commit the raw entry deletions first (simulating a machine that didn't end questions),
			// then drain via WithEnded / EndHopeless within object and byte limits.
			applied, err := Apply(s.model(), theUser, deletes[:100])
			require.NoError(t, err)
			change := WithEnded(s.model(), applied.Objects)
			assert.LessOrEqual(t, len(change), contracts.MemoryLimitsObjectsPerChange)
			s.commit(change)

			// Commit the remaining entry deletions directly in chunks of 100, then drain all hopeless FileMatch questions.
			for start := 100; start < len(deletes); start += 100 {
				end := min(start+100, len(deletes))
				rem, err := Apply(s.model(), theUser, deletes[start:end])
				require.NoError(t, err)
				s.commit(rem.Objects)
			}
			for round := 0; ; round++ {
				require.Less(t, round, 10)
				change = EndHopeless(s.model(), nil)
				if len(change) == 0 {
					break
				}
				size := 0
				for _, o := range change {
					size += proto.Size(o)
				}
				assert.LessOrEqual(t, len(change), contracts.MemoryLimitsObjectsPerChange)
				assert.LessOrEqual(t, size, seal.MaxChangeMessageSize)
				s.commit(change)
			}
			assert.Empty(t, s.model().Requests())
		})
	}
}
