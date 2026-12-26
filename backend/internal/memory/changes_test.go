package memory

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// want is what the rules answer: an outcome, or the code of a refusal.
type want struct {
	outcome leapmuxv1.MemoryChangeOutcome
	code    codes.Code
}

func (w want) check(t *testing.T, applied Applied, err error) {
	t.Helper()
	if w.code != codes.OK {
		var refusal *Refusal
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, w.code, refusal.Code, refusal.Text)
		return
	}
	require.NoError(t, err)
	for _, r := range applied.Results {
		assert.Equal(t, w.outcome, r.Outcome)
		assert.Equal(t, w.outcome == waiting, r.RequestID != "")
	}
}

// Each row of the table "What a caller may do" of the plan.
func TestApply(t *testing.T) {
	t.Parallel()
	yes, asks, denied, invalid := want{outcome: saved}, want{outcome: waiting}, want{code: codes.PermissionDenied}, want{code: codes.InvalidArgument}
	const secret = "The key is AKIAIOSFODNN7EXAMPLE."
	// The first version is confirmed, and the present one is not.
	confirmedBefore := func(s *store) {
		s.entry("e", workLevel, true)
		s.set(bypass)
		s.must(codexAgent, appendText("e", "More."))
	}
	for _, c := range []struct {
		name    string
		prepare func(s *store)
		reason  string
		change  func(s *store) *leapmuxv1.MemoryEntryChange
		// batch replaces change, for several changes of one call.
		batch func(s *store) []*leapmuxv1.MemoryEntryChange
		// The user, an agent with Smart, and an agent with Bypass. reason is only for agents.
		user, smart, bypass want
	}{
		{name: "a new entry of the repository", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") }, user: yes, smart: yes, bypass: yes},
		{name: "a new entry of the workspace", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", workLevel, "T", "x") }, user: yes, smart: yes, bypass: yes},
		{name: "a new entry of the user", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", userLevel, "T", "x") }, user: yes, smart: asks, bypass: yes},
		{name: "a new entry of the role", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", roleLevel, "T", "x") }, user: yes, smart: asks, bypass: yes},
		{name: "a secret", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", secret) }, user: invalid, smart: invalid, bypass: invalid},
		{name: "a secret in a title", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, secret, "x") }, user: invalid, smart: invalid, bypass: invalid},
		{
			name: "a secret that only the complete text holds", prepare: func(s *store) { s.must(theUser, add("e", repoLevel, "T", "The key is AKIAIOSF")) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return replace("e", "AKIAIOSF", "AKIAIOSFODNN7EXAMPLE") }, user: invalid, smart: invalid, bypass: invalid,
		},
		{name: "a new entry of another workspace", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", otherWork, "T", "x") }, user: yes, smart: denied, bypass: denied},
		{name: "a new entry of another repository", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", otherRepo, "T", "x") }, user: yes, smart: denied, bypass: denied},
		{
			name: "an entry of another repository", prepare: func(s *store) { s.entry("e", otherRepo, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("e") }, user: yes, smart: denied, bypass: denied,
		},
		{
			name: "an entry of another repository moves here", prepare: func(s *store) { s.entry("e", otherRepo, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, smart: denied, bypass: denied,
		},
		{
			name: "an entry moves to another repository", prepare: func(s *store) { s.entry("e", repoLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", otherRepo) }, user: yes, smart: denied, bypass: denied,
		},

		{
			name: "an edit", prepare: func(s *store) { s.entry("e", repoLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return appendText("e", "More.") }, user: yes, smart: yes, bypass: yes,
		},
		{
			name: "an edit of the user's own level", prepare: func(s *store) { s.entry("e", userLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return appendText("e", "More.") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a new title in a role", prepare: func(s *store) { s.entry("e", roleLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return newTitle("e", "Another") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a deletion on the level of the user", prepare: func(s *store) { s.entry("e", userLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("e") }, user: yes, smart: yes, bypass: yes,
		},
		{
			name: "a move from the workspace to the repository", prepare: func(s *store) { s.entry("e", workLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, smart: yes, bypass: yes,
		},
		{
			name: "a move to the user", prepare: func(s *store) { s.entry("e", workLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", userLevel) }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a move away from the user", prepare: func(s *store) { s.entry("e", userLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, smart: yes, bypass: yes,
		},
		{
			name: "an undo on the level of the user", prepare: func(s *store) {
				s.entry("e", userLevel, false)
				s.set(bypass)
				s.must(codexAgent, appendText("e", "More."))
				s.set(smart)
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return undo("e") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a restore in a role", prepare: func(s *store) {
				s.entry("e", roleLevel, false)
				s.must(codexAgent, remove("e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return restore("e", "") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a restore in the repository", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(codexAgent, remove("e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return restore("e", "") }, user: yes, smart: yes, bypass: yes,
		},

		{
			name: "an edit of a confirmed entry", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return appendText("e", "More.") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a move of a confirmed entry", prepare: func(s *store) { s.entry("e", workLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a deletion of a confirmed entry", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("e") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "an undo of a confirmed entry", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(theUser, appendText("e", "More."))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return undo("e") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a restore of a confirmed entry", prepare: func(s *store) {
				s.entry("e", repoLevel, true)
				s.must(theUser, remove("e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return restore("e", "") }, user: yes, smart: asks, bypass: yes,
		},
		{
			// The text is the same after the call, and the mark "confirmed" is not.
			name: "an edit of a confirmed entry, there and back", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			batch: func(*store) []*leapmuxv1.MemoryEntryChange {
				return []*leapmuxv1.MemoryEntryChange{replace("e", "Text", "Words"), replace("e", "Words", "Text")}
			}, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "an edit of a confirmed entry of the user, there and back", prepare: func(s *store) { s.entry("e", userLevel, true) },
			batch: func(*store) []*leapmuxv1.MemoryEntryChange {
				return []*leapmuxv1.MemoryEntryChange{replace("e", "Text", "Words"), replace("e", "Words", "Text")}
			}, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "an undo of a confirmation", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(theUser, newTitle("e", "Title of e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return undo("e") }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a restore of the same text before its confirmation", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(theUser, replace("e", "Text", "Words"))
				s.must(theUser, replace("e", "Words", "Text"))
			},
			change: func(s *store) *leapmuxv1.MemoryEntryChange { return restore("e", s.firstChangeID("e")) }, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "a restore of a confirmed version of an entry", prepare: confirmedBefore,
			change: func(s *store) *leapmuxv1.MemoryEntryChange { return restore("e", s.firstChangeID("e")) }, user: yes, smart: yes, bypass: yes,
		},
		{
			// The user approved the text for the workspace only.
			name: "a restore of a confirmed version, with a move", prepare: confirmedBefore,
			batch: func(s *store) []*leapmuxv1.MemoryEntryChange {
				return []*leapmuxv1.MemoryEntryChange{restore("e", s.firstChangeID("e")), move("e", repoLevel)}
			}, user: yes, smart: asks, bypass: yes,
		},
		{
			name: "an edit of a confirmed entry that changes nothing", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return newTitle("e", "Title of e ") }, user: yes, smart: yes, bypass: yes,
		},
		{
			name: "a passage of a confirmed entry", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return passage("e", "", nil) }, user: yes, smart: yes, bypass: yes,
		},
		{name: "a question of the agent", reason: "It contradicts AGENTS.md.", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") }, user: invalid, smart: asks, bypass: yes},
		{name: "a secret in the reason", reason: secret, change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "a long reason", reason: strings.Repeat("x", 501), change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") }, user: invalid, smart: invalid, bypass: invalid},

		{name: "a title with a line break", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "a\nb", "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "no title", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "  ", "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "a long title", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, strings.Repeat("x", 201), "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "no text", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", " \n") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "a long text", change: func(*store) *leapmuxv1.MemoryEntryChange {
			return add("x", repoLevel, "T", strings.Repeat("x", textLimit+1))
		}, user: invalid, smart: invalid, bypass: invalid},
		{name: "no level", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", Level{}, "T", "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "no change", change: func(*store) *leapmuxv1.MemoryEntryChange { return &leapmuxv1.MemoryEntryChange{EntryId: "x"} }, user: want{code: codes.NotFound}, smart: want{code: codes.NotFound}, bypass: want{code: codes.NotFound}},
		{name: "a path as an ID", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("../x", repoLevel, "T", "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "the ID of the settings", change: func(*store) *leapmuxv1.MemoryEntryChange { return add(SettingsID, repoLevel, "T", "x") }, user: invalid, smart: invalid, bypass: invalid},
		{name: "the ID of a role", change: func(*store) *leapmuxv1.MemoryEntryChange { return remove(roleLevel.ID) }, user: want{code: codes.NotFound}, smart: want{code: codes.NotFound}, bypass: want{code: codes.NotFound}},
		{name: "an entry that nobody has", change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("nothing") }, user: want{code: codes.NotFound}, smart: want{code: codes.NotFound}, bypass: want{code: codes.NotFound}},
		{
			name: "an archived workspace", prepare: func(s *store) { s.archived[workLevel.ID] = WorkspaceArchived },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", workLevel, "T", "x") },
			user:   want{code: codes.FailedPrecondition}, smart: want{code: codes.FailedPrecondition}, bypass: want{code: codes.FailedPrecondition},
		},
		{
			name: "a deleted workspace", prepare: func(s *store) { s.archived[workLevel.ID] = WorkspaceDeleted },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", workLevel, "T", "x") },
			user:   want{code: codes.NotFound}, smart: want{code: codes.NotFound}, bypass: want{code: codes.NotFound},
		},
		{
			name: "a deleted role", prepare: func(s *store) { s.write(DeleteRole(s.model(), roleLevel.ID, "")) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", roleLevel, "T", "x") },
			user:   want{code: codes.NotFound}, smart: want{code: codes.NotFound}, bypass: want{code: codes.NotFound},
		},
		{
			name: "while the memory is off", prepare: func(s *store) {
				off := false
				s.write(SetSettings(s.model(), &off, nil))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") },
			user:   yes, smart: want{code: codes.FailedPrecondition}, bypass: want{code: codes.FailedPrecondition},
		},
	} {
		for _, caller := range []struct {
			name  string
			actor Actor
			mode  leapmuxv1.MemoryMode
			want  want
		}{{"the user", theUser, smart, c.user}, {"Smart", codexAgent, smart, c.smart}, {"Bypass", codexAgent, bypass, c.bypass}} {
			t.Run(c.name+"/"+caller.name, func(t *testing.T) {
				t.Parallel()
				s := newStore(t)
				if caller.mode == bypass {
					s.set(bypass)
				}
				if c.prepare != nil {
					c.prepare(s)
				}
				if s.model().Enabled() {
					s.set(caller.mode)
				}
				var changes []*leapmuxv1.MemoryEntryChange
				if c.batch != nil {
					changes = c.batch(s)
				} else {
					changes = append(changes, c.change(s))
				}
				applied, err := s.apply(caller.actor, c.reason, changes...)
				caller.want.check(t, applied, err)
			})
		}
	}
}

// Each row of the conflicts. e starts with the text "Text of e" and the version first.
func TestApply_Conflicts(t *testing.T) {
	t.Parallel()
	textChanges := func(s *store) { s.must(theUser, appendText("e", "More.")) }
	levelChanges := func(s *store) { s.must(theUser, move("e", workLevel)) }
	deleted := func(s *store) { s.must(theUser, remove("e")) }
	for _, c := range []struct {
		name      string
		meanwhile func(s *store)
		change    *leapmuxv1.MemoryEntryChange
		// noVersion: the caller states none.
		noVersion bool
		want      leapmuxv1.MemoryChangeOutcome
	}{
		{name: "a whole new text", change: newText("e", "New"), want: saved},
		{name: "a whole new text after another text", meanwhile: textChanges, change: newText("e", "New"), want: conflict},
		{name: "a whole new text after a move", meanwhile: levelChanges, change: newText("e", "New"), want: saved},
		{name: "a new title after another text", meanwhile: textChanges, change: newTitle("e", "New"), want: conflict},
		{name: "a new title without a version", meanwhile: textChanges, change: newTitle("e", "New"), noVersion: true, want: saved},
		{name: "a replacement after another text", meanwhile: textChanges, change: replace("e", "Text of e", "New"), want: saved},
		{name: "a replacement of a text that is gone", meanwhile: func(s *store) { s.must(theUser, replace("e", "Text", "Words")) }, change: replace("e", "Text of e", "New"), want: conflict},
		{name: "a replacement of a text that occurs twice", meanwhile: func(s *store) { s.must(theUser, appendText("e", "Text of e")) }, change: replace("e", "Text of e", "New"), want: conflict},
		{name: "an appended text after another text", meanwhile: textChanges, change: appendText("e", "New"), want: saved},
		{name: "a move after another move", meanwhile: levelChanges, change: move("e", userLevel), want: conflict},
		{name: "a move after another text", meanwhile: textChanges, change: move("e", userLevel), want: saved},
		{name: "a move after another move, without a version", meanwhile: levelChanges, change: move("e", userLevel), noVersion: true, want: saved},
		{name: "a deletion after another text", meanwhile: textChanges, change: remove("e"), want: conflict},
		{name: "a deletion after a move", meanwhile: levelChanges, change: remove("e"), want: saved},
		{name: "a deletion after another text, without a version", meanwhile: textChanges, change: remove("e"), noVersion: true, want: saved},
		{name: "a deletion after a deletion", meanwhile: deleted, change: remove("e"), want: saved},
		{name: "an undo after another text", meanwhile: textChanges, change: undo("e"), want: conflict},
		{name: "an undo without a version", meanwhile: textChanges, change: undo("e"), noVersion: true, want: saved},
		{name: "an undo without the version before", meanwhile: func(s *store) {
			textChanges(s)
			s.history = map[string][]Version{}
		}, change: undo("e"), noVersion: true, want: conflict},
		{name: "a version that nobody knows here", change: seen(appendText("e", "New"), "elsewhere"), want: conflict},
		{name: "an edit after a deletion", meanwhile: deleted, change: appendText("e", "New"), want: conflict},
		{name: "a move after a deletion", meanwhile: deleted, change: move("e", userLevel), noVersion: true, want: conflict},
		{name: "a passage after a deletion", meanwhile: deleted, change: passage("e", "", nil), noVersion: true, want: conflict},
		{name: "a new entry with a used ID", change: add("e", repoLevel, "T", "x"), noVersion: true, want: conflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.entry("e", repoLevel, true)
			first := s.changeID("e")
			if c.meanwhile != nil {
				c.meanwhile(s)
			}
			if !c.noVersion && c.change.GetExpectedChangeId() == "" {
				seen(c.change, first)
			}
			applied, err := s.apply(theUser, "", c.change)
			require.NoError(t, err)
			assert.Equal(t, c.want, applied.Results[0].Outcome)
		})
	}
}

// A change that lacks a part is refused, and it never saves half of what the caller meant.
func TestApply_AnIncompleteChange(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]*leapmuxv1.MemoryEntryChange{
		"no change":                       {EntryId: "e"},
		"an edit of nothing":              edit("e", &leapmuxv1.MemoryTextEdit{}),
		"a whole new text and no version": newText("e", "New"),
		"a replacement of nothing":        replace("e", "", "New"),
		"a move without a level":          {EntryId: "e", Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: &leapmuxv1.MemoryLevel{}}},
		"a new entry without a level":     {EntryId: "x", Change: &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: "T", Text: "x"}}},
		"a new entry without a text":      add("x", repoLevel, "T", " \n"),
	} {
		for caller, actor := range map[string]Actor{"the user": theUser, "an agent": codexAgent} {
			t.Run(name+"/"+caller, func(t *testing.T) {
				t.Parallel()
				s := newStore(t)
				s.entry("e", repoLevel, true)
				before := s.changeID("e")
				applied, err := s.apply(actor, "", proto.CloneOf(change))
				want{code: codes.InvalidArgument}.check(t, applied, err)
				assert.Equal(t, before, s.changeID("e"))
			})
		}
	}
}

func TestApply_ALongRepositoryKey(t *testing.T) {
	t.Parallel()
	for size, code := range map[int]codes.Code{contracts.MemoryLimitsRepositoryKeyMaxBytes: codes.OK, contracts.MemoryLimitsRepositoryKeyMaxBytes + 1: codes.InvalidArgument} {
		level := Level{Kind: LevelRepository, ID: strings.Repeat("k", size)}
		_, err := newStore(t).apply(theUser, "", add("x", level, "T", "x"))
		assert.Equal(t, code, codeOf(err), "%d bytes", size)
	}
}

// An undo or a restore cannot make an entry that nobody ever saved.
func TestApply_ReturnOfAnUnknownEntry(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]*leapmuxv1.MemoryEntryChange{"undo": undo("x"), "restore": restore("x", ""), "a version": restore("x", "c1")} {
		s := newStore(t)
		_, err := s.apply(theUser, "", change)
		assert.Equal(t, codes.NotFound, codeOf(err), name)
		assert.Nil(t, s.get("x").Object, name)
	}
}

func TestApply_ContentOfAnEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.must(codexAgent, add("e", repoLevel, " Retry tests ", "\r\nNever sleep.\r\nUse quartz.\n\n"))
	entry := s.get("e").Entry()
	assert.Equal(t, "Retry tests", entry.GetTitle())
	assert.Equal(t, "Never sleep.\nUse quartz.", entry.GetText())
	assert.Equal(t, "agent-1", entry.GetCreatedBy().GetAgent().GetAgentId())
	assert.False(t, entry.GetConfirmed(), "the user did not see it")
	assert.Equal(t, "agent-1", s.get("e").Object.GetChangedBy().GetAgent().GetAgentId())

	s.must(codexAgent, replace("e", "Never sleep.", "Do not sleep."))
	s.must(codexAgent, appendText("e", "And Advance."))
	assert.Equal(t, "Do not sleep.\nUse quartz.\nAnd Advance.", s.get("e").Entry().GetText())

	s.must(theUser, newTitle("e", "Fake clocks"))
	assert.True(t, s.get("e").Entry().GetConfirmed(), "the user saved the text")
	s.set(bypass)
	s.must(codexAgent, move("e", workLevel))
	assert.True(t, s.get("e").Entry().GetConfirmed(), "a move keeps the mark")
	s.must(codexAgent, newTitle("e", "Fake clocks!"))
	assert.False(t, s.get("e").Entry().GetConfirmed(), "an edit of an agent ends it")
	s.must(codexAgent, undo("e"))
	assert.True(t, s.get("e").Entry().GetConfirmed(), "the user approved this text")
	assert.Equal(t, "Fake clocks", s.get("e").Entry().GetTitle())
}

// The entry returns to what it was, whatever happened to it.
func TestApply_UndoAndRestore(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.must(codexAgent, add("e", repoLevel, "T", "one"))
	s.must(codexAgent, replace("e", "one", "two"))
	second := s.changeID("e")
	s.must(codexAgent, replace("e", "two", "three"))
	s.must(codexAgent, undo("e"))
	assert.Equal(t, "two", s.get("e").Entry().GetText())
	s.must(codexAgent, undo("e"))
	assert.Equal(t, "three", s.get("e").Entry().GetText(), "an undo of an undo")

	s.must(codexAgent, remove("e"))
	s.must(theUser, undo("e"))
	assert.False(t, s.get("e").Object.GetDeleted())
	assert.Equal(t, "three", s.get("e").Entry().GetText())
	assert.False(t, s.get("e").Entry().GetConfirmed(), "the user brought it back, and approved no text")
	s.must(theUser, undo("e"))
	assert.True(t, s.get("e").Object.GetDeleted(), "an undo of a return deletes it again")

	s.must(codexAgent, restore("e", second))
	assert.False(t, s.get("e").Object.GetDeleted())
	assert.Equal(t, "two", s.get("e").Entry().GetText())
	_, err := s.apply(codexAgent, "", restore("e", "gone"))
	want{code: codes.NotFound}.check(t, Applied{}, err)

	s.must(codexAgent, add("new", repoLevel, "T", "x"))
	s.must(theUser, undo("new"))
	assert.True(t, s.get("new").Object.GetDeleted(), "the undo of a new entry deletes it")
}

func TestApply_SeveralChanges(t *testing.T) {
	t.Parallel()
	t.Run("of one entry become one write", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, false)
		applied, err := s.apply(codexAgent, "", appendText("e", "More."), move("e", workLevel), newTitle("e", "New"))
		want{outcome: saved}.check(t, applied, err)
		require.Len(t, applied.Objects, 1)
		assert.Equal(t, "Text of e\nMore.", s.get("e").Entry().GetText())
		assert.Equal(t, workLevel.ID, s.get("e").Entry().GetLevel().GetWorkspaceId())
		assert.EqualValues(t, 2, s.get("e").Object.GetRevision())
	})
	t.Run("a restore whose level is gone, with a move", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", workLevel, false)
		s.must(theUser, remove("e"))
		s.archived[workLevel.ID] = WorkspaceDeleted
		_, err := s.apply(theUser, "", restore("e", ""))
		want{code: codes.NotFound}.check(t, Applied{}, err)
		applied, err := s.apply(theUser, "", restore("e", ""), move("e", repoLevel))
		want{outcome: saved}.check(t, applied, err)
		assert.Equal(t, repoLevel.ID, s.get("e").Entry().GetLevel().GetRepositoryKey())
	})
	t.Run("100 entries move, and one of them is gone", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		var changes []*leapmuxv1.MemoryEntryChange
		for i := range contracts.MemoryLimitsChangesPerBatch {
			id := fmt.Sprintf("e%d", i)
			s.must(codexAgent, add(id, workLevel, "T", "x"))
			changes = append(changes, move(id, repoLevel))
		}
		s.must(theUser, remove("e7"))
		applied, err := s.apply(theUser, "", changes...)
		require.NoError(t, err)
		assert.Empty(t, applied.Objects)
		for i, r := range applied.Results {
			assert.Equal(t, i == 7, r.Outcome == conflict, i)
		}
		applied, err = s.apply(theUser, "", append(changes[:7:7], changes[8:]...)...)
		want{outcome: saved}.check(t, applied, err)
		assert.Len(t, applied.Objects, 99)
		_, err = s.apply(theUser, "", append(changes, changes[0])...)
		want{code: codes.InvalidArgument}.check(t, Applied{}, err)
		_, err = s.apply(theUser, "")
		want{code: codes.InvalidArgument}.check(t, Applied{}, err)
	})
	t.Run("an agent saves one entry and asks about the other", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("free", repoLevel, false)
		s.entry("confirmed", repoLevel, true)
		applied, err := s.apply(codexAgent, "", remove("free"), remove("confirmed"))
		require.NoError(t, err)
		assert.Equal(t, saved, applied.Results[0].Outcome)
		assert.Equal(t, waiting, applied.Results[1].Outcome)
		assert.True(t, s.get("free").Object.GetDeleted())
		assert.False(t, s.get("confirmed").Object.GetDeleted())
	})
}

// randomChange returns a change of an entry, also one that the rules refuse.
func (s *store) randomChange(random *rand.Rand, id string) *leapmuxv1.MemoryEntryChange {
	pick := func(texts ...string) string { return texts[random.IntN(len(texts))] }
	switch random.IntN(9) {
	case 0:
		return newTitle(id, pick("A", "B"))
	case 1, 2:
		return replace(id, pick("one", "two"), pick("one", "two"))
	case 3:
		return appendText(id, pick("one", "two"))
	case 4:
		return move(id, []Level{userLevel, repoLevel, workLevel, roleLevel}[random.IntN(4)])
	case 5:
		return remove(id)
	case 6:
		return undo(id)
	case 7:
		return passage(id, "", nil)
	default:
		versions := s.versions(id)
		return restore(id, pick("", versions[random.IntN(len(versions))].ChangeID))
	}
}

// Whatever an agent combines, the user decides about each change of a confirmed entry, and about
// each text on the level of the user or of a role.
func TestApply_SmartStopsEachWayAroundTheUser(t *testing.T) {
	t.Parallel()
	confirmed := func(v Version) *leapmuxv1.MemoryEntry {
		if v.Object.GetDeleted() || !v.Entry().GetConfirmed() {
			return nil
		}
		return v.Entry()
	}
	reads := func(v Version, entry *leapmuxv1.MemoryEntry) bool {
		return !v.Object.GetDeleted() && sameText(v.Entry(), entry) && sameLevel(v.Entry(), entry)
	}
	ids := []string{"a", "b", "c", "d"}
	for seed := range uint64(200) {
		random := rand.New(rand.NewPCG(seed, 0))
		s := newStore(t)
		for i, id := range ids {
			s.must(theUser, add(id, []Level{userLevel, repoLevel, workLevel, roleLevel}[i], "A", "one"))
		}
		for range 40 {
			id := ids[random.IntN(len(ids))]
			if random.IntN(4) == 0 {
				_, _ = s.apply(theUser, "", s.randomChange(random, id)) // It can be a refusal.
				continue
			}
			before, versions := s.get(id), s.versions(id)
			var changes []*leapmuxv1.MemoryEntryChange
			for range 1 + random.IntN(4) {
				changes = append(changes, s.randomChange(random, id))
			}
			_, _ = s.apply(codexAgent, "", changes...)
			after := s.get(id)
			if after.ChangeID == before.ChangeID {
				continue
			}
			if approved := confirmed(before); approved != nil {
				require.True(t, reads(after, approved) && after.Entry().GetConfirmed(), "seed %d: a confirmed entry changed: %v", seed, changes)
			}
			if level, _ := LevelOf(after.Entry().GetLevel()); !after.Object.GetDeleted() && (level.Kind == LevelUser || level.Kind == LevelRole) {
				require.True(t, reads(before, after.Entry()), "seed %d: a new text for the user or a role: %v", seed, changes)
			}
			if approved := confirmed(after); approved != nil {
				require.True(t, slices.ContainsFunc(versions, func(v Version) bool {
					return v.Entry().GetConfirmed() && sameText(v.Entry(), approved) && sameLevel(v.Entry(), approved)
				}), "seed %d: the user never approved this: %v", seed, changes)
			}
		}
	}
}

func TestApply_AFullLevel(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	for i := range contracts.MemoryLimitsEntriesPerLevel {
		s.must(theUser, add(fmt.Sprintf("e%d", i), repoLevel, "T", "x"))
	}
	full := want{code: codes.FailedPrecondition}
	_, err := s.apply(codexAgent, "", add("x", repoLevel, "T", "x"))
	full.check(t, Applied{}, err)
	s.must(theUser, add("w", workLevel, "T", "x"))
	_, err = s.apply(theUser, "", move("w", repoLevel))
	full.check(t, Applied{}, err)
	s.must(theUser, appendText("e1", "An edit needs no room."))
	applied, err := s.apply(theUser, "", remove("e0"), move("w", repoLevel))
	want{outcome: saved}.check(t, applied, err)
	_, err = s.apply(theUser, "", undo("e0"))
	full.check(t, Applied{}, err)
}

func TestApply_Passage(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) *store {
		s := newStore(t)
		s.must(theUser, add("e", repoLevel, "Retry tests", "Retry tests use a fake clock. Never sleep in internal/retry."))
		return s
	}
	for name, change := range map[string]func(*leapmuxv1.MemoryFilePassage){
		"another file":                 func(p *leapmuxv1.MemoryFilePassage) { p.Path = "README.md" },
		"a file outside":               func(p *leapmuxv1.MemoryFilePassage) { p.Path = "docs/../../AGENTS.md" },
		"an absolute path":             func(p *leapmuxv1.MemoryFilePassage) { p.Path = "/src/api/AGENTS.md" },
		"an absolute path of Windows":  func(p *leapmuxv1.MemoryFilePassage) { p.Path = `C:\src\api\AGENTS.md` },
		"another repository":           func(p *leapmuxv1.MemoryFilePassage) { p.RepositoryKey = otherRepo.ID },
		"39 characters":                func(p *leapmuxv1.MemoryFilePassage) { p.Passage = strings.Repeat("x ", 39) },
		"no branch":                    func(p *leapmuxv1.MemoryFilePassage) { p.Branch = "" },
		"a long passage":               func(p *leapmuxv1.MemoryFilePassage) { p.Passage = strings.Repeat("x", 1025) },
		"a secret":                     func(p *leapmuxv1.MemoryFilePassage) { p.Passage = longPassage + " AKIAIOSFODNN7EXAMPLE" },
		"a file whose name only looks": func(p *leapmuxv1.MemoryFilePassage) { p.Path = "MY-AGENTS.md" },
		"a long path": func(p *leapmuxv1.MemoryFilePassage) {
			p.Path = strings.Repeat("d", contracts.MemoryLimitsPathMaxBytes) + "/AGENTS.md"
		},
	} {
		_, err := setup(t).apply(theUser, "", passage("e", "", change))
		var refusal *Refusal
		require.ErrorAs(t, err, &refusal, name)
		assert.Equal(t, codes.InvalidArgument, refusal.Code, name)
	}

	s := setup(t)
	s.tasks["task"] = "e"
	s.must(codexAgent, passage("e", "task", func(p *leapmuxv1.MemoryFilePassage) {
		p.Path, p.Passage, p.StartedByUser = `docs\CLAUDE.md`, strings.Repeat("x ", 40), false
	}))
	p := s.get("e").Entry().GetPassage()
	assert.Equal(t, "docs/CLAUDE.md", p.GetPath())
	assert.True(t, p.GetStartedByUser())
	assert.True(t, s.get("e").Entry().GetConfirmed())
	s.must(theUser, passage("e", "another", func(p *leapmuxv1.MemoryFilePassage) { p.StartedByUser = true }))
	assert.False(t, s.get("e").Entry().GetPassage().GetStartedByUser(), "no caller sets it")
	s.must(theUser, appendText("e", "More."))
	assert.Nil(t, s.get("e").Entry().GetPassage(), "the file has another fact now")
	s.must(theUser, undo("e"))
	assert.Nil(t, s.get("e").Entry().GetPassage(), "a return must not delete the entry again")

	s.must(theUser, passage("e", "", nil))
	s.must(theUser, move("e", workLevel))
	assert.Nil(t, s.get("e").Entry().GetPassage())
	_, err := s.apply(theUser, "", passage("e", "", nil))
	want{code: codes.InvalidArgument}.check(t, Applied{}, err)

	s.must(theUser, add("short", repoLevel, "Docker", "Tests need Docker."))
	s.must(codexAgent, passage("short", "", func(p *leapmuxv1.MemoryFilePassage) { p.Passage = "Tests need Docker." }))
	_, err = s.apply(codexAgent, "", passage("short", "", func(p *leapmuxv1.MemoryFilePassage) { p.Passage = "need Docker." }))
	want{code: codes.InvalidArgument}.check(t, Applied{}, err)

	s.write(Link(s.model(), []string{repoLevel.ID, otherRepo.ID}))
	s.must(theUser, passage("short", "", func(p *leapmuxv1.MemoryFilePassage) { p.RepositoryKey = otherRepo.ID }))
}
