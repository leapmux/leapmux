package memory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestRemoteChange(t *testing.T) {
	t.Parallel()
	before, now := repoLevel.ID, "gitlab.com/acme/payments-api"
	change := &leapmuxv1.MemoryRemoteChange{WorkerId: "w1", Folder: "/src/payments", PreviousKey: before, PresentKey: now}
	ask := func(s *store) string {
		t.Helper()
		objects := AskAboutRemote(s.model(), change)
		require.Len(t, objects, 1)
		s.commit(objects)
		requests := s.model().Requests()
		require.Len(t, requests, 1)
		request := requests[0].Object.GetMemoryRequest()
		assert.Nil(t, request.GetAskedBy(), "no agent asks")
		assert.False(t, s.model().Outdated(request))
		assert.Equal(t, RemoteWaits, s.model().RemoteStateOf(before, now))
		assert.Empty(t, AskAboutRemote(s.model(), change), "a second clone with the same change shares the question")
		return requests[0].ID()
	}
	decide := func(s *store, id string, allow bool) {
		t.Helper()
		s.write(Decide(s.model(), id, Answer{Allow: allow}))
	}

	t.Run("nothing stays behind", func(t *testing.T) {
		s := newStore(t)
		s.entry("other", otherRepo, false)
		assert.Equal(t, RemoteSettled, s.model().RemoteStateOf(before, now))
		assert.Empty(t, AskAboutRemote(s.model(), change))
	})
	t.Run("keep", func(t *testing.T) {
		s := newStore(t)
		s.entry("e", repoLevel, false)
		decide(s, ask(s), true)
		assert.Equal(t, RemoteSettled, s.model().RemoteStateOf(before, now))
		assert.ElementsMatch(t, []string{before, now}, s.model().LinkedRepositories(now))
		s.write(Unlink(s.model(), now))
		assert.Equal(t, RemoteSettled, s.model().RemoteStateOf(before, now), "the user separated them, so there is no second question")
	})
	t.Run("start empty", func(t *testing.T) {
		s := newStore(t)
		s.write(SetInstructions(s.model(), repoLevel.Proto(), "", "Run the linter."))
		decide(s, ask(s), false)
		assert.Equal(t, RemoteStartsEmpty, s.model().RemoteStateOf(before, now))
		assert.Equal(t, []string{now}, s.model().LinkedRepositories(now))
		assert.Equal(t, RemoteOpen, s.model().RemoteStateOf(before, "github.com/acme/new"), "another remote is another question")
	})
	t.Run("a linked repository has the entries", func(t *testing.T) {
		s := newStore(t)
		s.entry("e", otherRepo, false)
		s.write(Link(s.model(), []string{before, otherRepo.ID}))
		assert.Equal(t, RemoteOpen, s.model().RemoteStateOf(before, now), "the agents would lose them")
	})
}

func TestDecide_AnotherVersionOfTheQuestion(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	applied, err := s.apply(codexAgent, "", add("e", userLevel, "Title", "Text"))
	require.NoError(t, err)
	id := applied.Results[0].RequestID
	seen := s.changeID(id)
	applied, err = s.apply(codexAgent, "a better reason", add("e", userLevel, "Title", "Text"))
	require.NoError(t, err)
	require.Equal(t, id, applied.Results[0].RequestID, "the second question replaces the first one")
	_, err = Decide(s.model(), id, Answer{Allow: true, ExpectedChangeID: seen})
	assert.Equal(t, ErrChanged, err)
	s.write(Decide(s.model(), id, Answer{Allow: true, ExpectedChangeID: s.changeID(id)}))
	_, err = Decide(s.model(), id, Answer{Allow: true, ExpectedChangeID: seen})
	assert.ErrorContains(t, err, "already decided", "the user reads what happened, and not that something changed")
}

func TestModel_Lists(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("a", workLevel, false)
	s.entry("b", otherWork, false)
	s.entry("c", workLevel, false)
	s.entry("d", userLevel, true)
	s.write(SetInstructions(s.model(), workLevel.Proto(), "", "Ship on Friday."))
	s.write(SetInstructions(s.model(), userLevel.Proto(), "", "Answer in English."))
	s.must(theUser, remove("c"))
	m := s.model()
	assert.ElementsMatch(t, []Level{workLevel, userLevel}, m.LevelsWithInstructions())
	on := m.OnWorkspaces()
	require.Len(t, on, 2)
	assert.Equal(t, []string{"b"}, on[otherWork.ID])
	assert.ElementsMatch(t, []string{"a", m.InstructionsOf(workLevel).Objects[0].ID()}, on[workLevel.ID], "a deleted entry is not there")
	require.Len(t, m.Deleted(), 1)
	assert.Equal(t, "c", m.Deleted()[0].ID())
}
