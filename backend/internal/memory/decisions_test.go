package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// ask lets the agent ask about changes of one entry, and returns the question.
func (s *store) ask(reason string, changes ...*leapmuxv1.MemoryEntryChange) string {
	s.t.Helper()
	applied, err := s.apply(codexAgent, reason, changes...)
	want{outcome: waiting}.check(s.t, applied, err)
	return applied.Results[0].RequestID
}

func (s *store) decide(id string, answer Answer) error {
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

func TestDecide(t *testing.T) {
	t.Parallel()
	text := "The user's own words."
	t.Run("allow a new entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		id := s.ask("The user said so.", add("e", userLevel, "Language", "Answer in English."))
		assert.Nil(t, s.get("e").Object, "nothing exists before the decision")
		request := s.request(id)
		assert.Equal(t, "The user said so.", request.GetReason())
		assert.Equal(t, "agent-1", request.GetAskedBy().GetAgent().GetAgentId())
		assert.Nil(t, request.GetSeen())
		require.NoError(t, s.decide(id, Answer{Allow: true}))
		entry := s.get("e").Entry()
		assert.True(t, entry.GetConfirmed())
		assert.Equal(t, "agent-1", entry.GetCreatedBy().GetAgent().GetAgentId())
		assert.Equal(t, "agent-1", s.get("e").Object.GetChangedBy().GetAgent().GetAgentId())
		assert.Equal(t, s.changeID("e"), s.changeID(id), "the entry and the question are one change")
		assert.True(t, s.get(id).Object.GetDeleted(), "a decided question is a deleted object")
		assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED, s.request(id).GetState())
		assert.Empty(t, s.model().Requests())
		assert.Equal(t, codes.Aborted, codeOf(s.decide(id, Answer{})), "a second answer")
	})
	t.Run("allow with another text and another level", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		id := s.ask("", add("e", userLevel, "Language", "Answer in English."))
		require.NoError(t, s.decide(id, Answer{Allow: true, Text: &text, Level: repoLevel.Proto()}))
		assert.Equal(t, text, s.get("e").Entry().GetText())
		assert.Equal(t, repoLevel.ID, s.get("e").Entry().GetLevel().GetRepositoryKey())
		assert.NotNil(t, s.get("e").Object.GetChangedBy().GetUser(), "the user wrote this text")
	})
	t.Run("allow an edit, a move, and a deletion", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		for _, id := range []string{"edit", "move", "delete", "undo"} {
			s.entry(id, workLevel, true)
		}
		s.must(theUser, appendText("undo", "More."))
		for id, change := range map[string]*leapmuxv1.MemoryEntryChange{
			"edit": replace("edit", "Text", "Words"), "move": move("move", repoLevel), "delete": remove("delete"), "undo": undo("undo"),
		} {
			require.NoError(t, s.decide(s.ask("", change), Answer{Allow: true}), id)
		}
		assert.Equal(t, "Words of edit", s.get("edit").Entry().GetText())
		assert.Equal(t, repoLevel.ID, s.get("move").Entry().GetLevel().GetRepositoryKey())
		assert.True(t, s.get("delete").Object.GetDeleted())
		assert.Equal(t, "Text of undo", s.get("undo").Entry().GetText())
		assert.True(t, s.get("edit").Entry().GetConfirmed())
	})
	t.Run("allow several changes of one entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", workLevel, true)
		id := s.ask("", appendText("e", "More."), move("e", repoLevel))
		assert.False(t, s.model().Outdated(s.request(id)))
		require.NoError(t, s.decide(id, Answer{Allow: true}))
		assert.Equal(t, "Text of e\nMore.", s.get("e").Entry().GetText())
		assert.Equal(t, repoLevel.ID, s.get("e").Entry().GetLevel().GetRepositoryKey())
	})
	t.Run("a question about an undo keeps its version", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", workLevel, true)
		s.must(theUser, appendText("e", "Two."))
		id := s.ask("", undo("e"))
		// The user moves the entry and back. A plain undo would now mean another version.
		s.must(theUser, move("e", repoLevel))
		s.must(theUser, move("e", workLevel))
		require.NoError(t, s.decide(id, Answer{Allow: true}))
		assert.Equal(t, "Text of e", s.get("e").Entry().GetText())
	})
	t.Run("deny", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		before := s.changeID("e")
		id := s.ask("", remove("e"))
		require.NoError(t, s.decide(id, Answer{Note: "We still need it."}))
		assert.Equal(t, before, s.changeID("e"))
		assert.Equal(t, "We still need it.", s.request(id).GetDecisionNote())
		assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED, s.request(id).GetState())
	})
	t.Run("refused answers", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		id := s.ask("", remove("e"))
		empty, secret := "", "ghp_"+strings.Repeat("a1B", 12)
		assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, Answer{Text: &text})), "a denial has no text")
		assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, Answer{Allow: true, Text: &text})), "a deletion has no text")
		assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, Answer{Note: secret})))
		assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, Answer{Note: strings.Repeat("x", 501)})))
		assert.Equal(t, codes.NotFound, codeOf(s.decide("nothing", Answer{})))
		assert.Equal(t, codes.NotFound, codeOf(s.decide("e", Answer{})), "an entry is no question")
		id = s.ask("", add("n", userLevel, "T", "x"))
		assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, Answer{Allow: true, Text: &empty})))
		assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, Answer{Allow: true, Text: &secret})))
		assert.Equal(t, codes.NotFound, codeOf(s.decide(id, Answer{Allow: true, Level: Level{Kind: LevelRole, ID: "gone"}.Proto()})))
		assert.Len(t, s.model().Requests(), 2, "every question still waits")
	})
}

// The user allows a change only for one workspace. The other agents keep the entry that they have.
func TestDecide_AChangeOnAnotherLevelKeepsTheEntry(t *testing.T) {
	t.Parallel()
	text := "The user's own words."
	here := func(newID string) Answer {
		return Answer{Allow: true, Level: workLevel.Proto(), NewEntryID: newID}
	}
	unchanged := func(t *testing.T, s *store, before Version, history int) {
		t.Helper()
		after := s.get("e")
		assert.Equal(t, before.ChangeID, after.ChangeID)
		assert.True(t, proto.Equal(before.Object, after.Object), "the entry differs: %v", after.Object)
		assert.Len(t, s.history[seal.MemoryObjectPrefix+"e"], history)
	}
	for _, from := range []Level{userLevel, repoLevel, roleLevel} {
		t.Run(fmt.Sprintf("an entry of the level %d", from.Kind), func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.entry("e", from, true)
			before := s.get("e")
			id := s.ask("", replace("e", "Text", "Words"))
			require.NoError(t, s.decide(id, here("n")))
			unchanged(t, s, before, 0)
			entry := s.get("n").Entry()
			assert.Equal(t, "Title of e", entry.GetTitle())
			assert.Equal(t, "Words of e", entry.GetText())
			assert.Equal(t, workLevel.ID, entry.GetLevel().GetWorkspaceId())
			assert.True(t, entry.GetConfirmed())
			assert.Equal(t, "agent-1", entry.GetCreatedBy().GetAgent().GetAgentId())
			assert.Equal(t, "agent-1", s.get("n").Object.GetChangedBy().GetAgent().GetAgentId())
			assert.Equal(t, s.changeID("n"), s.changeID(id), "the entry and the answer are one change")
			assert.Equal(t, "n", s.request(id).GetSavedEntryId())
			assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED, s.request(id).GetState())

			s.must(theUser, undo("n"))
			assert.True(t, s.get("n").Object.GetDeleted(), "an undo removes the new entry")
			unchanged(t, s, before, 0)
		})
	}
	t.Run("with a text of the user and a new title", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		before := s.get("e")
		answer := here("n")
		answer.Text = &text
		require.NoError(t, s.decide(s.ask("", newTitle("e", "Mine")), answer))
		unchanged(t, s, before, 0)
		assert.Equal(t, "Mine", s.get("n").Entry().GetTitle())
		assert.Equal(t, text, s.get("n").Entry().GetText())
		assert.NotNil(t, s.get("n").Object.GetChangedBy().GetUser(), "the user wrote this text")
	})
	t.Run("two workspaces for one entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		before := s.get("e")
		first, second := s.ask("", replace("e", "Text", "Words")), s.ask("", newTitle("e", "Mine"))
		require.NoError(t, s.decide(first, here("n1")))
		require.NoError(t, s.decide(second, Answer{Allow: true, Level: otherWork.Proto(), NewEntryID: "n2"}))
		unchanged(t, s, before, 0)
		assert.Equal(t, workLevel.ID, s.get("n1").Entry().GetLevel().GetWorkspaceId())
		assert.Equal(t, otherWork.ID, s.get("n2").Entry().GetLevel().GetWorkspaceId())
	})
	t.Run("an entry that another device changed or deleted meanwhile", func(t *testing.T) {
		t.Parallel()
		for name, meanwhile := range map[string]*leapmuxv1.MemoryEntryChange{"changed": appendText("e", "More."), "deleted": remove("e")} {
			s := newStore(t)
			s.entry("e", repoLevel, true)
			id := s.ask("", replace("e", "Text", "Words"))
			s.must(theUser, meanwhile)
			before := s.get("e")
			assert.Equal(t, codes.Aborted, codeOf(s.decide(id, here("n"))), name)
			assert.Nil(t, s.get("n").Object, "a refused answer changes nothing")
			assert.Len(t, s.model().Requests(), 1, "the question still waits")
			answer := here("n")
			answer.Text = &text
			require.NoError(t, s.decide(id, answer), name)
			unchanged(t, s, before, 1)
			assert.Equal(t, text, s.get("n").Entry().GetText())
		}
	})
	t.Run("a second question about the entry changes the one that the workspace got", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		first, second, third := s.ask("", replace("e", "Text", "Words")), s.ask("", replace("e", "Text", "Prose")), s.ask("", replace("e", "Text", "Words"), newTitle("e", "Mine"))
		before := s.get("e")
		require.NoError(t, s.decide(first, here("n1")))
		saved := s.changeID("n1")
		assert.Equal(t, codes.Aborted, codeOf(s.decide(second, here("n2"))), "the user did not see the entry of the workspace")
		assert.Equal(t, saved, s.changeID("n1"))
		assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING, s.request(second).GetState())
		answer := here("n2")
		answer.Text = &text
		require.NoError(t, s.decide(second, answer))
		assert.Nil(t, s.get("n2").Object, "two entries of one level would contradict each other")
		assert.Equal(t, "n1", s.request(second).GetSavedEntryId())
		assert.Equal(t, text, s.get("n1").Entry().GetText())
		assert.Equal(t, "Title of e", s.get("n1").Entry().GetTitle())
		s.must(theUser, undo("n1"))
		assert.Equal(t, "Words of e", s.get("n1").Entry().GetText(), "the first answer holds again")

		// The same proposal changes nothing, and a new title goes to the entry of the workspace.
		require.Equal(t, codes.Aborted, codeOf(s.decide(third, here("n3"))))
		answer.Text = new("Words of e")
		require.NoError(t, s.decide(third, answer))
		assert.Equal(t, "Mine", s.get("n1").Entry().GetTitle())
		unchanged(t, s, before, 0)

		// The entry of the workspace is gone, so a later question starts a new one.
		s.must(theUser, remove("n1"))
		require.NoError(t, s.decide(s.ask("", replace("e", "Text", "Prose")), here("n4")))
		assert.Equal(t, "Prose of e", s.get("n4").Entry().GetText())
	})
	t.Run("a second question with the same text", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		first, second := s.ask("", replace("e", "Text", "Words")), s.ask("", replace("e", "Text of e", "Words of e"))
		require.NoError(t, s.decide(first, here("n1")))
		saved := s.changeID("n1")
		require.NoError(t, s.decide(second, here("n2")))
		assert.Equal(t, saved, s.changeID("n1"))
		assert.Nil(t, s.get("n2").Object)
		assert.Equal(t, "n1", s.request(second).GetSavedEntryId())
	})
	t.Run("a linked repository is the level of the entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.write(Link(s.model(), []string{repoLevel.ID, otherRepo.ID}))
		s.entry("e", repoLevel, true)
		require.NoError(t, s.decide(s.ask("", replace("e", "Text", "Words")), Answer{Allow: true, Level: otherRepo.Proto(), NewEntryID: "n"}))
		assert.Nil(t, s.get("n").Object, "the agents of both repositories would get two entries of one level")
		assert.Equal(t, "Words of e", s.get("e").Entry().GetText())
		assert.Equal(t, repoLevel.ID, s.get("e").Entry().GetLevel().GetRepositoryKey())
	})
	t.Run("a version of another level comes back on the level of the entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		first := s.changeID("e")
		s.must(theUser, appendText("e", "More."))
		s.must(theUser, move("e", workLevel))
		require.NoError(t, s.decide(s.ask("", restore("e", first)), here("n")))
		assert.Nil(t, s.get("n").Object)
		assert.Equal(t, "Text of e", s.get("e").Entry().GetText())
		assert.Equal(t, workLevel.ID, s.get("e").Entry().GetLevel().GetWorkspaceId())
	})
	t.Run("a full workspace refuses the entry and the answer", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		id := s.ask("", replace("e", "Text", "Words"))
		for i := range contracts.MemoryLimitsEntriesPerLevel {
			s.entry(fmt.Sprintf("full%d", i), workLevel, true)
		}
		before := s.get("e")
		require.Error(t, s.decide(id, here("n")))
		unchanged(t, s, before, 0)
		assert.Nil(t, s.get("n").Object)
		assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING, s.request(id).GetState())
	})
	t.Run("the level of the entry changes it in place, and a move goes to the other level", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		require.NoError(t, s.decide(s.ask("", replace("e", "Text", "Words")), Answer{Allow: true, Level: repoLevel.Proto(), NewEntryID: "n"}))
		assert.Equal(t, "Words of e", s.get("e").Entry().GetText())
		require.NoError(t, s.decide(s.ask("", move("e", userLevel)), here("n")))
		assert.Equal(t, workLevel.ID, s.get("e").Entry().GetLevel().GetWorkspaceId())
		assert.Nil(t, s.get("n").Object)
	})
}

// The agent must know where its change holds, and that the entry itself did not change.
func TestDecided_SaysWhereTheChangeHolds(t *testing.T) {
	t.Parallel()
	const entry = "aaaaaaaa1"
	ask := func(t *testing.T) (*store, string) {
		s := newStore(t)
		s.entry(entry, repoLevel, true)
		return s, s.ask("", replace(entry, "Text", "Words"))
	}
	at := func(s *store, id string, levels AgentLevels) string {
		return s.model().Decided(s.get(id)).text(s.model().ViewOf(levels))
	}
	text := func(s *store, id string) string { return at(s, id, codexAgent.Levels) }
	allow := func(level Level) Answer { return Answer{Allow: true, Level: level.Proto(), NewEntryID: "bbbbbbbb1"} }

	s, id := ask(t)
	require.NoError(t, s.decide(id, allow(workLevel)))
	assert.Equal(t, `Your question about "Title of aaaaaaaa1": allowed only for this workspace. The new entry [bbbbbbbb] holds your change. `+
		"It counts for you. The entry [aaaaaaaa] stays as it was, and it still holds elsewhere.\n", text(s, id))

	// The tab of the agent moved to another workspace, or the agent gets no memory of its workspace.
	moved := codexAgent.Levels
	moved.WorkspaceID = otherWork.ID
	alone := codexAgent.Levels
	alone.WorkspaceID = ""
	for _, levels := range []AgentLevels{moved, alone} {
		assert.Equal(t, `Your question about "Title of aaaaaaaa1": allowed only for one workspace. The new entry [bbbbbbbb] holds your change. `+
			"The entry [aaaaaaaa] stays as it was, and it still holds for you.\n", at(s, id, levels))
	}
	elsewhere := moved
	elsewhere.Repositories = nil
	assert.Contains(t, at(s, id, elsewhere), "allowed only for one workspace. The new entry [bbbbbbbb] holds your change. The entry [aaaaaaaa] stays as it was.\n")

	s.must(theUser, undo("bbbbbbbb1"))
	assert.Equal(t, `Your question about "Title of aaaaaaaa1": allowed only for one workspace, and then removed again. `+
		"The entry [aaaaaaaa] stays as it was, and it still holds for you.\n", text(s, id))
	s.must(theUser, remove(entry))
	assert.Equal(t, `Your question about "Title of aaaaaaaa1": allowed only for one workspace, and then removed again.`+"\n", text(s, id))

	for level, want := range map[Level]string{
		otherWork: "allowed only for one workspace. The new entry [bbbbbbbb] holds your change. The entry [aaaaaaaa] stays as it was, and it still holds for you.",
		roleLevel: "allowed only for one role. The new entry [bbbbbbbb] holds your change. It counts for you. The entry [aaaaaaaa] stays as it was, and it still holds elsewhere.",
		userLevel: "allowed for every agent. The new entry [bbbbbbbb] holds your change. The entry [aaaaaaaa] stays as it was, and it counts more for you.",
	} {
		s, id := ask(t)
		require.NoError(t, s.decide(id, allow(level)))
		assert.Contains(t, text(s, id), want)
	}

	// The block of a session in this workspace has both facts, and it says which one counts.
	s, id = ask(t)
	known := SessionKnowledge{General: GeneralOn, Objects: map[string]Known{entry: {ChangeID: s.changeID(entry)}}}
	require.NoError(t, s.decide(id, allow(workLevel)))
	block := Block(known, s.model().ViewOf(codexAgent.Levels), []DecidedQuestion{s.model().Decided(s.get(id))}).Text
	const order = "When two entries contradict each other, the more specific one counts: first the workspace, then the role, the repository, and the user.\n\n"
	assert.Contains(t, block, order+"New:\n- [bbbbbbbb] workspace, confirmed: Title of aaaaaaaa1\n  Words of aaaaaaaa1\n")
	assert.Contains(t, block, "allowed only for this workspace.")
	assert.NotContains(t, block, "No longer holds")

	// The undo says which of two entries with one title is gone.
	known.Objects["bbbbbbbb1"] = Known{ChangeID: s.changeID("bbbbbbbb1"), Was: s.get("bbbbbbbb1")}
	s.must(theUser, undo("bbbbbbbb1"))
	assert.Contains(t, Block(known, s.model().ViewOf(codexAgent.Levels), nil).Text, "No longer holds:\n- [bbbbbbbb] Title of aaaaaaaa1\nInstructions")
	known.Objects[entry] = Known{ChangeID: s.changeID(entry), Was: s.get(entry)}
	s.must(theUser, remove(entry))
	assert.Contains(t, Block(known, s.model().ViewOf(codexAgent.Levels), nil).Text, "No longer holds:\n- [aaaaaaaa] Title of aaaaaaaa1\n- [bbbbbbbb] Title of aaaaaaaa1\n")

	// The entry of a role stays, so each agent of the workspace with this role has both.
	s = newStore(t)
	s.entry(entry, roleLevel, true)
	id = s.ask("", replace(entry, "Text", "Words"))
	known = SessionKnowledge{General: GeneralOn, Objects: map[string]Known{entry: {ChangeID: s.changeID(entry)}}}
	require.NoError(t, s.decide(id, allow(workLevel)))
	assert.Contains(t, Block(known, s.model().ViewOf(codexAgent.Levels), nil).Text, order+"New:\n- [bbbbbbbb] workspace, confirmed:")
	// Nothing less specific is there, so no rule is necessary.
	delete(known.Objects, "bbbbbbbb1")
	s.must(theUser, remove(entry))
	assert.NotContains(t, Block(known, s.model().ViewOf(codexAgent.Levels), nil).Text, "contradict")

	s, id = ask(t)
	require.NoError(t, s.decide(id, Answer{Allow: true}))
	assert.Equal(t, `Your question about "Title of aaaaaaaa1": allowed.`+"\n", text(s, id))
	s, id = ask(t)
	require.NoError(t, s.decide(id, Answer{Note: "No."}))
	assert.Equal(t, `Your question about "Title of aaaaaaaa1": denied. The user says: "No."`+"\n", text(s, id))
}

func TestDecide_AnOutdatedQuestion(t *testing.T) {
	t.Parallel()
	text := "The user's own words."
	for _, c := range []struct {
		name      string
		change    *leapmuxv1.MemoryEntryChange
		meanwhile *leapmuxv1.MemoryEntryChange
		outdated  bool
	}{
		{"a text, and another text", replace("e", "Text", "Words"), appendText("e", "More."), true},
		{"a text, and a new title", replace("e", "Text", "Words"), newTitle("e", "New"), false},
		{"a text, and a move", replace("e", "Text", "Words"), move("e", workLevel), false},
		{"a title, and another text", newTitle("e", "Mine"), appendText("e", "More."), false},
		{"a title, and another title", newTitle("e", "Mine"), newTitle("e", "Yours"), true},
		{"a move, and another move", move("e", userLevel), move("e", workLevel), true},
		{"a move, and another text", move("e", userLevel), appendText("e", "More."), false},
		{"a deletion, and another text", remove("e"), appendText("e", "More."), true},
		{"a deletion, and a move", remove("e"), move("e", workLevel), false},
		{"a text, and a deletion", replace("e", "Text", "Words"), remove("e"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.entry("e", repoLevel, true)
			id := s.ask("", c.change)
			s.must(theUser, c.meanwhile)
			assert.Equal(t, c.outdated, s.model().Outdated(s.request(id)))
			before, proposed := s.changeID("e"), s.model().Proposed(s.request(id))
			err := s.decide(id, Answer{Allow: true})
			if !c.outdated {
				require.NoError(t, err)
				if c.change.GetDelete() == nil {
					sameProposal(t, entryDraft(s.get("e").Entry()), proposed)
				}
				return
			}
			assert.Equal(t, codes.Aborted, codeOf(err))
			assert.Equal(t, before, s.changeID("e"))
			if c.change.GetDelete() != nil {
				require.NoError(t, s.decide(id, Answer{}), "a denial always works")
				return
			}
			require.NoError(t, s.decide(id, Answer{Allow: true, Text: &text}), "a text of the user replaces both")
			assert.Equal(t, text, s.get("e").Entry().GetText())
			assert.False(t, s.get("e").Object.GetDeleted())
			assert.True(t, s.get("e").Entry().GetConfirmed())
		})
	}
	t.Run("a new entry whose ID somebody used meanwhile", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		id := s.ask("", add("e", userLevel, "T", "x"))
		s.must(theUser, add("e", repoLevel, "Other", "y"))
		assert.Equal(t, codes.Aborted, codeOf(s.decide(id, Answer{Allow: true})))
		assert.Equal(t, "Other", s.get("e").Entry().GetTitle())
	})
	t.Run("an entry whose content is gone", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		id := s.ask("", remove("e"))
		delete(s.present, seal.MemoryObjectPrefix+"e")
		assert.True(t, s.model().Outdated(s.request(id)))
		assert.Equal(t, codes.NotFound, codeOf(s.decide(id, Answer{Allow: true})))
		require.NoError(t, s.decide(id, Answer{}))
	})
}

func sameProposal(t *testing.T, want, got *leapmuxv1.MemoryEntryDraft) {
	t.Helper()
	assert.True(t, proto.Equal(want, got), "want %v, got %v", want, got)
}

// The user writes the text, and the title of the version that the agent wants back is still certain.
func TestDecide_AnOutdatedRestoreKeepsItsTitle(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	first := s.changeID("e")
	s.must(theUser, newTitle("e", "Second"))
	id := s.ask("", restore("e", first))
	s.must(theUser, appendText("e", "More."))
	require.True(t, s.model().Outdated(s.request(id)))
	text := "The user's own words."
	require.NoError(t, s.decide(id, Answer{Allow: true, Text: &text}))
	assert.Equal(t, "Title of e", s.get("e").Entry().GetTitle())
	assert.Equal(t, text, s.get("e").Entry().GetText())
}

func TestProposed(t *testing.T) {
	t.Parallel()
	draft := func(title, text string, level Level) *leapmuxv1.MemoryEntryDraft {
		return &leapmuxv1.MemoryEntryDraft{Title: title, Text: text, Level: level.Proto()}
	}
	for _, c := range []struct {
		name      string
		change    *leapmuxv1.MemoryEntryChange
		meanwhile *leapmuxv1.MemoryEntryChange
		want      *leapmuxv1.MemoryEntryDraft
	}{
		{"a new entry", add("new", userLevel, "Language", "Answer in English."), nil, draft("Language", "Answer in English.", userLevel)},
		{"a part of the text", replace("e", "Text", "Words"), nil, draft("Title of e", "Words of e", repoLevel)},
		{"more text", appendText("e", "More.\n"), nil, draft("Title of e", "Text of e\nMore.", repoLevel)},
		{"a title", newTitle("e", "Mine"), nil, draft("Mine", "Text of e", repoLevel)},
		{"another level", move("e", userLevel), nil, draft("Title of e", "Text of e", userLevel)},
		{"a deletion", remove("e"), nil, nil},
		{"a text that the user changed also", replace("e", "Text", "Words"), appendText("e", "Mine."), draft("Title of e", "Words of e", repoLevel)},
		{"a text that the user removed", replace("e", "Text", "Words"), replace("e", "Text", "Other"), draft("Title of e", "Words of e", repoLevel)},
		{"a title of a deleted entry", newTitle("e", "Mine"), remove("e"), draft("Mine", "Text of e", repoLevel)},
		{"a level that the user changed also", move("e", userLevel), move("e", workLevel), draft("Title of e", "Text of e", userLevel)},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.entry("e", repoLevel, true)
			id := s.ask("", c.change)
			if c.meanwhile != nil {
				s.must(theUser, c.meanwhile)
			}
			sameProposal(t, c.want, s.model().Proposed(s.request(id)))
		})
	}
	t.Run("an undo", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", workLevel, true)
		s.must(theUser, appendText("e", "Two."))
		id := s.ask("", undo("e"))
		sameProposal(t, draft("Title of e", "Text of e", workLevel), s.model().Proposed(s.request(id)))
	})
	t.Run("an entry whose content is gone", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		id := s.ask("", replace("e", "Text", "Words"))
		delete(s.present, seal.MemoryObjectPrefix+"e")
		assert.Nil(t, s.model().Proposed(s.request(id)))
	})
	t.Run("a question of LeapMux itself", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		assert.Nil(t, s.model().Proposed(&leapmuxv1.MemoryRequest{Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{}}}))
	})
}

func TestQuestion_ASecondIdenticalOne(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	first := s.ask("Because.", remove("e"))
	s.write(Snooze(s.model(), first, s.now.Add(time.Hour)))
	assert.Equal(t, first, s.ask("Again.", remove("e")))
	assert.Equal(t, "Again.", s.request(first).GetReason())
	assert.NotNil(t, s.request(first).GetSnoozedUntil(), "it stays hidden")
	assert.NotEqual(t, first, s.ask("Another change.", move("e", workLevel)))
	other := codexAgent
	other.Agent = &leapmuxv1.AgentActor{AgentId: "agent-2"}
	applied, err := s.apply(other, "", remove("e"))
	require.NoError(t, err)
	assert.NotEqual(t, first, applied.Results[0].RequestID, "another agent asks for itself")
	require.Len(t, s.model().Requests(), 3)

	s.set(bypass)
	assert.Len(t, s.model().Requests(), 3, "a change of the mode allows nothing that waits")
}

func TestSnooze(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	id := s.ask("", remove("e"))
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

// The two questions that LeapMux asks itself.
func TestDecide_QuestionsOfLeapMux(t *testing.T) {
	t.Parallel()
	match := func(s *store) string {
		s.must(theUser, passage("e", "", nil))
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
	t.Run("the file holds the entry: allow", func(t *testing.T) {
		t.Parallel()
		s := setup(t)
		require.NoError(t, s.decide(match(s), Answer{Allow: true}))
		assert.True(t, s.get("e").Object.GetDeleted())
		assert.NotNil(t, s.get("e").Object.GetChangedBy().GetAgent())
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
			Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{PreviousKey: repoLevel.ID, PresentKey: otherRepo.ID}},
		})})
		return "q"
	}
	t.Run("an answer with a text or a level", func(t *testing.T) {
		t.Parallel()
		for name, ask := range map[string]func(*store) string{"file": match, "remote": remote} {
			for part, answer := range map[string]Answer{"text": {Allow: true, Text: new("New")}, "level": {Allow: true, Level: userLevel.Proto()}} {
				s := setup(t)
				id := ask(s)
				entry, question := s.changeID("e"), s.changeID(id)
				assert.Equal(t, codes.InvalidArgument, codeOf(s.decide(id, answer)), "%s, %s", name, part)
				assert.Equal(t, entry, s.changeID("e"), "%s, %s", name, part)
				assert.Equal(t, question, s.changeID(id), "the question still waits: %s, %s", name, part)
			}
		}
	})
	for _, allow := range []bool{true, false} {
		s := setup(t)
		remote(s)
		require.NoError(t, s.decide("q", Answer{Allow: allow}))
		assert.Equal(t, allow, len(s.model().LinkedRepositories(repoLevel.ID)) == 2, "keep links both repositories")
	}
}
