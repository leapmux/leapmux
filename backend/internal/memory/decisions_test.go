package memory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// decide answers a FileMatch or RemoteChange question.
func (s *store) decide(id string, answer Answer) error {
	s.t.Helper()
	return s.answer(id, answer)
}

// answer sends an answer exactly as it is.
func (s *store) answer(id string, answer Answer) error {
	s.t.Helper()
	objects, err := Decide(s.model(), id, answer)
	if err == nil {
		s.commit(objects)
	}
	return err
}

func (s *store) request(id string) *leapmuxv1.MemoryRequest {
	return s.get(id).Object.GetMemoryRequest()
}

func codeOf(err error) codes.Code {
	if err == nil {
		return codes.OK
	}
	if refusal, ok := err.(*Refusal); ok { //nolint:errorlint // The rules return it without a wrapper.
		return refusal.Code
	}
	return codes.Unknown
}

func TestSnooze(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	id := s.askFileMatch("e")
	until := s.now.Add(time.Hour)
	s.write(Snooze(s.model(), id, until))
	assert.True(t, s.request(id).GetSnoozedUntil().AsTime().Equal(until))
	objects, err := Snooze(s.model(), id, until)
	require.NoError(t, err)
	assert.Empty(t, objects)
	s.write(Snooze(s.model(), id, time.Time{}))
	assert.Nil(t, s.request(id).GetSnoozedUntil())
	require.NoError(t, s.decide(id, Answer{}))
	_, err = Snooze(s.model(), id, until)
	assert.Equal(t, codes.NotFound, codeOf(err))
}

// The two questions that LeapMux asks itself: FileMatch and RemoteChange.
func TestDecide_QuestionsOfLeapMux(t *testing.T) {
	t.Parallel()
	match := func(s *store) string {
		s.must(codexAgent, passage("e", "", nil))
		s.commit([]*leapmuxv1.StoredObject{requestObject("q", codexAgent.Proto(), &leapmuxv1.MemoryRequest{
			Question: &leapmuxv1.MemoryRequest_FileMatch{FileMatch: &leapmuxv1.MemoryFileMatch{EntryId: "e", Passage: s.get("e").Entry().GetPassage()}},
			AskedBy:  codexAgent.Proto(), AskedAt: timestamppb.New(s.now), State: leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
		})})
		return "q"
	}
	setup := func(t *testing.T) *store {
		s := newStore(t)
		s.must(theUser, add("e", repoLevel, "Retry tests", "Retry tests use a fake clock. Never sleep in internal/retry."))
		return s
	}
	t.Run("the file holds the entry: allow deletes entry and clears active notice", func(t *testing.T) {
		t.Parallel()
		s := setup(t)
		// Agent edits confirmed entry -> creates an active notice.
		s.must(codexAgent, appendText("e", "More."))
		reqID := match(s)
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e"))
		require.True(t, ok, "notice must still be active before Decide runs")
		require.NoError(t, s.decide(reqID, Answer{Allow: true}))
		assert.True(t, s.get("e").Object.GetDeleted())
		assert.NotNil(t, s.get("e").Object.GetChangedBy().GetAgent())
		_, ok = s.model().NoticeFor(EntryNoticeTarget("e"))
		assert.False(t, ok, "user allowing FileMatch delete clears active notice")
	})
	t.Run("the file holds the entry: deny", func(t *testing.T) {
		t.Parallel()
		s := setup(t)
		require.NoError(t, s.decide(match(s), Answer{}))
		assert.False(t, s.get("e").Object.GetDeleted())
		assert.Nil(t, s.get("e").Entry().GetPassage())
	})
	t.Run("the file holds the entry, and the entry changed", func(t *testing.T) {
		t.Parallel()
		s := setup(t)
		id := match(s)
		s.must(theUser, appendText("e", "More."))
		assert.Equal(t, codes.Aborted, codeOf(s.decide(id, Answer{Allow: true})))
		before := s.changeID("e")
		require.NoError(t, s.decide(id, Answer{}))
		assert.Equal(t, before, s.changeID("e"))
	})
	remote := func(s *store) string {
		s.commit([]*leapmuxv1.StoredObject{requestObject("q", theUser.Proto(), &leapmuxv1.MemoryRequest{
			State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
			Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{PreviousKey: repoLevel.ID, PresentKey: otherRepo.ID}},
		})})
		return "q"
	}
	for _, allow := range []bool{true, false} {
		s := setup(t)
		remote(s)
		require.NoError(t, s.decide("q", Answer{Allow: allow}))
		assert.Equal(t, allow, len(s.model().LinkedRepositories(repoLevel.ID)) == 2, "keep links both repositories")
	}

	t.Run("stale ExpectedChangeID is rejected on both Allow and Deny", func(t *testing.T) {
		t.Parallel()
		for _, allow := range []bool{true, false} {
			s := setup(t)
			id := match(s)
			assert.Equal(t, codes.Aborted, codeOf(s.decide(id, Answer{Allow: allow, ExpectedChangeID: "stale-change"})))
			assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING, s.request(id).GetState())
			require.NoError(t, s.decide(id, Answer{Allow: allow, ExpectedChangeID: s.changeID(id)}))
			assert.NotEqual(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING, s.request(id).GetState())
		}
		for _, allow := range []bool{true, false} {
			s := setup(t)
			id := remote(s)
			assert.Equal(t, codes.Aborted, codeOf(s.decide(id, Answer{Allow: allow, ExpectedChangeID: "stale-change"})))
			assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING, s.request(id).GetState())
			require.NoError(t, s.decide(id, Answer{Allow: allow, ExpectedChangeID: s.changeID(id)}))
		}
	})
}
