package memory

import (
	"fmt"
	"math/rand/v2"
	"slices"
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
	}
}

// Each row of the permissions & post-change notice table.
func TestApply(t *testing.T) {
	t.Parallel()
	yes, denied, invalid := want{outcome: saved}, want{code: codes.PermissionDenied}, want{code: codes.InvalidArgument}
	const secret = "The key is AKIAIOSFODNN7EXAMPLE."
	// The first version is confirmed, and the present one is not (with an active notice).
	confirmedBefore := func(s *store) {
		s.entry("e", workLevel, true)
		s.must(codexAgent, appendText("e", "More."))
	}
	for _, c := range []struct {
		name    string
		prepare func(s *store)
		change  func(s *store) *leapmuxv1.MemoryEntryChange
		// batch replaces change, for several changes of one call.
		batch func(s *store) []*leapmuxv1.MemoryEntryChange
		// user and agent outcomes, plus whether an agent change creates/updates a MemoryNotice.
		user, agent want
		notice      bool
		entryID     string // Defaults to "e" or "x".
	}{
		{name: "a new entry of the repository", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") }, user: yes, agent: yes, entryID: "x"},
		{name: "a new entry of the workspace", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", workLevel, "T", "x") }, user: yes, agent: yes, entryID: "x"},
		{name: "a new entry of the user", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", userLevel, "T", "x") }, user: yes, agent: yes, notice: true, entryID: "x"},
		{name: "a new entry of the role", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", roleLevel, "T", "x") }, user: yes, agent: yes, notice: true, entryID: "x"},
		{name: "a secret", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", secret) }, user: invalid, agent: invalid},
		{name: "a secret in a title", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, secret, "x") }, user: invalid, agent: invalid},
		{
			name: "a secret that only the complete text holds", prepare: func(s *store) { s.must(theUser, add("e", repoLevel, "T", "The key is AKIAIOSF")) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return replace("e", "AKIAIOSF", "AKIAIOSFODNN7EXAMPLE") }, user: invalid, agent: invalid,
		},
		{name: "a new entry of another workspace", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", otherWork, "T", "x") }, user: yes, agent: denied},
		{name: "a new entry of another repository", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", otherRepo, "T", "x") }, user: yes, agent: denied},
		{
			name: "an entry of another repository", prepare: func(s *store) { s.entry("e", otherRepo, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("e") }, user: yes, agent: denied,
		},
		{
			name: "an entry of another repository moves here", prepare: func(s *store) { s.entry("e", otherRepo, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, agent: denied,
		},
		{
			name: "an entry moves to another repository", prepare: func(s *store) { s.entry("e", repoLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", otherRepo) }, user: yes, agent: denied,
		},

		{
			name: "an edit", prepare: func(s *store) { s.entry("e", repoLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return appendText("e", "More.") }, user: yes, agent: yes,
		},
		{
			name: "an edit of the user's own level", prepare: func(s *store) { s.entry("e", userLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return appendText("e", "More.") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a new title in a role", prepare: func(s *store) { s.entry("e", roleLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return newTitle("e", "Another") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a deletion on the level of the user", prepare: func(s *store) { s.entry("e", userLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("e") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a move from the workspace to the repository", prepare: func(s *store) { s.entry("e", workLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, agent: yes,
		},
		{
			name: "a move to the user", prepare: func(s *store) { s.entry("e", workLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", userLevel) }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a move away from the user", prepare: func(s *store) { s.entry("e", userLevel, false) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, agent: yes, notice: true,
		},
		{
			name: "an undo on the level of the user", prepare: func(s *store) {
				s.entry("e", userLevel, false)
				s.must(codexAgent, appendText("e", "More."))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return undo("e") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a restore in a role", prepare: func(s *store) {
				s.entry("e", roleLevel, false)
				s.must(codexAgent, remove("e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return restore("e", "") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a restore in the repository", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(codexAgent, remove("e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return restore("e", "") }, user: yes, agent: yes,
		},

		{
			name: "an edit of a confirmed entry", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return appendText("e", "More.") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a move of a confirmed entry", prepare: func(s *store) { s.entry("e", workLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return move("e", repoLevel) }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a deletion of a confirmed entry", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("e") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "an undo of a confirmed entry", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(theUser, appendText("e", "More."))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return undo("e") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a restore of a confirmed entry", prepare: func(s *store) {
				s.entry("e", repoLevel, true)
				s.must(theUser, remove("e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return restore("e", "") }, user: yes, agent: yes, notice: true,
		},
		{
			// The text is the same after the call, and the mark "confirmed" is not.
			name: "an edit of a confirmed entry, there and back", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			batch: func(*store) []*leapmuxv1.MemoryEntryChange {
				return []*leapmuxv1.MemoryEntryChange{replace("e", "Text", "Words"), replace("e", "Words", "Text")}
			}, user: yes, agent: yes, notice: true,
		},
		{
			name: "an edit of a confirmed entry of the user, there and back", prepare: func(s *store) { s.entry("e", userLevel, true) },
			batch: func(*store) []*leapmuxv1.MemoryEntryChange {
				return []*leapmuxv1.MemoryEntryChange{replace("e", "Text", "Words"), replace("e", "Words", "Text")}
			}, user: yes, agent: yes, notice: true,
		},
		{
			name: "an undo of a confirmation", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(theUser, newTitle("e", "Title of e"))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return undo("e") }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a restore of the same text before its confirmation", prepare: func(s *store) {
				s.entry("e", repoLevel, false)
				s.must(theUser, replace("e", "Text", "Words"))
				s.must(theUser, replace("e", "Words", "Text"))
			},
			change: func(s *store) *leapmuxv1.MemoryEntryChange { return restore("e", s.firstChangeID("e")) }, user: yes, agent: yes, notice: true,
		},
		{
			// Entry already has an active notice from confirmedBefore; follow-up restore updates the notice.
			name: "a restore of a confirmed version of an entry", prepare: confirmedBefore,
			change: func(s *store) *leapmuxv1.MemoryEntryChange { return restore("e", s.firstChangeID("e")) }, user: yes, agent: yes, notice: true,
		},
		{
			name: "a restore of a confirmed version, with a move", prepare: confirmedBefore,
			batch: func(s *store) []*leapmuxv1.MemoryEntryChange {
				return []*leapmuxv1.MemoryEntryChange{restore("e", s.firstChangeID("e")), move("e", repoLevel)}
			}, user: yes, agent: yes, notice: true,
		},
		{
			name: "an edit of a confirmed entry that changes nothing", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return newTitle("e", "Title of e ") }, user: yes, agent: yes,
		},
		{
			name: "a passage of a confirmed entry", prepare: func(s *store) { s.entry("e", repoLevel, true) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return passage("e", "", nil) }, user: yes, agent: yes,
		},

		{name: "a title with a line break", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "a\nb", "x") }, user: invalid, agent: invalid},
		{name: "no title", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "  ", "x") }, user: invalid, agent: invalid},
		{name: "a long title", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, strings.Repeat("x", 201), "x") }, user: invalid, agent: invalid},
		{name: "no text", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", " \n") }, user: invalid, agent: invalid},
		{name: "a long text", change: func(*store) *leapmuxv1.MemoryEntryChange {
			return add("x", repoLevel, "T", strings.Repeat("x", textLimit+1))
		}, user: invalid, agent: invalid},
		{name: "no level", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", Level{}, "T", "x") }, user: invalid, agent: invalid},
		{name: "no change", change: func(*store) *leapmuxv1.MemoryEntryChange { return &leapmuxv1.MemoryEntryChange{EntryId: "x"} }, user: want{code: codes.NotFound}, agent: want{code: codes.NotFound}},
		{name: "a path as an ID", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("../x", repoLevel, "T", "x") }, user: invalid, agent: invalid},
		{name: "the ID of the settings", change: func(*store) *leapmuxv1.MemoryEntryChange { return add(SettingsID, repoLevel, "T", "x") }, user: invalid, agent: invalid},
		{name: "the ID of a notice", change: func(*store) *leapmuxv1.MemoryEntryChange { return add("notice-foo", repoLevel, "T", "x") }, user: invalid, agent: invalid},
		{name: "the ID of a role", change: func(*store) *leapmuxv1.MemoryEntryChange { return remove(roleLevel.ID) }, user: want{code: codes.NotFound}, agent: want{code: codes.NotFound}},
		{name: "an entry that nobody has", change: func(*store) *leapmuxv1.MemoryEntryChange { return remove("nothing") }, user: want{code: codes.NotFound}, agent: want{code: codes.NotFound}},
		{
			name: "an archived workspace", prepare: func(s *store) { s.archived[workLevel.ID] = WorkspaceArchived },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", workLevel, "T", "x") },
			user:   want{code: codes.FailedPrecondition}, agent: want{code: codes.FailedPrecondition},
		},
		{
			name: "a deleted workspace", prepare: func(s *store) { s.archived[workLevel.ID] = WorkspaceDeleted },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", workLevel, "T", "x") },
			user:   want{code: codes.NotFound}, agent: want{code: codes.NotFound},
		},
		{
			name: "a deleted role", prepare: func(s *store) { s.write(DeleteRole(s.model(), theUser, roleLevel.ID, "")) },
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", roleLevel, "T", "x") },
			user:   want{code: codes.NotFound}, agent: want{code: codes.NotFound},
		},
		{
			name: "while the memory is off", prepare: func(s *store) {
				off := false
				s.write(SetSettings(s.model(), theUser, &off))
			},
			change: func(*store) *leapmuxv1.MemoryEntryChange { return add("x", repoLevel, "T", "x") },
			user:   yes, agent: want{code: codes.FailedPrecondition},
		},
	} {
		for _, caller := range []struct {
			name  string
			actor Actor
			want  want
		}{{"the user", theUser, c.user}, {"an agent", codexAgent, c.agent}} {
			t.Run(c.name+"/"+caller.name, func(t *testing.T) {
				t.Parallel()
				s := newStore(t)
				if c.prepare != nil {
					c.prepare(s)
				}
				var changes []*leapmuxv1.MemoryEntryChange
				if c.batch != nil {
					changes = c.batch(s)
				} else {
					changes = append(changes, c.change(s))
				}
				applied, err := s.apply(caller.actor, changes...)
				caller.want.check(t, applied, err)
				if caller.want.code == codes.OK && caller.want.outcome == saved {
					entryID := c.entryID
					if entryID == "" {
						entryID = "e"
					}
					if caller.actor.Agent != nil {
						_, hasNotice := s.model().NoticeFor(EntryNoticeTarget(entryID))
						assert.Equal(t, c.notice, hasNotice, "notice presence mismatch")
					} else {
						_, hasNotice := s.model().NoticeFor(EntryNoticeTarget(entryID))
						assert.False(t, hasNotice, "user change must never leave an active notice")
					}
				}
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
			applied, err := s.apply(theUser, c.change)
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
				applied, err := s.apply(actor, proto.CloneOf(change))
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
		_, err := newStore(t).apply(theUser, add("x", level, "T", "x"))
		assert.Equal(t, code, codeOf(err), "%d bytes", size)
	}
}

// An undo or a restore cannot make an entry that nobody ever saved.
func TestApply_ReturnOfAnUnknownEntry(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]*leapmuxv1.MemoryEntryChange{"undo": undo("x"), "restore": restore("x", ""), "a version": restore("x", "c1")} {
		s := newStore(t)
		_, err := s.apply(theUser, change)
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
	_, err := s.apply(codexAgent, restore("e", "gone"))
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
		applied, err := s.apply(codexAgent, appendText("e", "More."), move("e", workLevel), newTitle("e", "New"))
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
		_, err := s.apply(theUser, restore("e", ""))
		want{code: codes.NotFound}.check(t, Applied{}, err)
		applied, err := s.apply(theUser, restore("e", ""), move("e", repoLevel))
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
		applied, err := s.apply(theUser, changes...)
		require.NoError(t, err)
		assert.Empty(t, applied.Objects)
		for i, r := range applied.Results {
			assert.Equal(t, i == 7, r.Outcome == conflict, i)
		}
		applied, err = s.apply(theUser, append(changes[:7:7], changes[8:]...)...)
		want{outcome: saved}.check(t, applied, err)
		assert.Len(t, applied.Objects, 99)
		_, err = s.apply(theUser, append(changes, changes[0])...)
		want{code: codes.InvalidArgument}.check(t, Applied{}, err)
		_, err = s.apply(theUser)
		want{code: codes.InvalidArgument}.check(t, Applied{}, err)
	})
	t.Run("an agent saves routine and confirmed entries together, noticing only the confirmed one", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("free", repoLevel, false)
		s.entry("confirmed", repoLevel, true)
		applied, err := s.apply(codexAgent, remove("free"), remove("confirmed"))
		require.NoError(t, err)
		assert.Equal(t, saved, applied.Results[0].Outcome)
		assert.Equal(t, saved, applied.Results[1].Outcome)
		assert.True(t, s.get("free").Object.GetDeleted())
		assert.True(t, s.get("confirmed").Object.GetDeleted())
		_, freeNotice := s.model().NoticeFor(EntryNoticeTarget("free"))
		assert.False(t, freeNotice)
		notice, ok := s.model().NoticeFor(EntryNoticeTarget("confirmed"))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, notice.Object.GetMemoryNotice().GetKind())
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

// Whatever an agent combines, high-impact changes always leave an active notice,
// and an agent can never forge the Confirmed mark without an already-confirmed version.
func TestApply_HighImpactChangesAlwaysNoticeAndNeverForgeConfirmed(t *testing.T) {
	t.Parallel()
	confirmed := func(v Version) *leapmuxv1.MemoryEntry {
		if v.Object.GetDeleted() || !v.Entry().GetConfirmed() {
			return nil
		}
		return v.Entry()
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
				before := s.get(id)
				_, _ = s.apply(theUser, s.randomChange(random, id)) // It can be a refusal.
				if s.get(id).ChangeID != before.ChangeID {
					_, hasNotice := s.model().NoticeFor(EntryNoticeTarget(id))
					require.False(t, hasNotice, "seed %d: user change must clear active notice", seed)
				}
				continue
			}
			before, versions := s.get(id), s.versions(id)
			var changes []*leapmuxv1.MemoryEntryChange
			for range 1 + random.IntN(4) {
				changes = append(changes, s.randomChange(random, id))
			}
			_, _ = s.apply(codexAgent, changes...)
			after := s.get(id)
			if after.ChangeID == before.ChangeID {
				continue
			}
			if approved := confirmed(after); approved != nil {
				require.True(t, slices.ContainsFunc(versions, func(v Version) bool {
					return v.Entry().GetConfirmed() && sameText(v.Entry(), approved)
				}), "seed %d: the user never approved this: %v", seed, changes)
			}
			// If a confirmed entry changed in text/level/deleted, or if a You/Role entry changed (other than passage-only), a notice must exist.
			beforeLevel, _ := LevelOf(before.Entry().GetLevel())
			afterLevel, _ := LevelOf(after.Entry().GetLevel())
			passageOnly := !before.Object.GetDeleted() && !after.Object.GetDeleted() &&
				sameText(before.Entry(), after.Entry()) && sameLevel(before.Entry(), after.Entry()) &&
				before.Entry().GetConfirmed() == after.Entry().GetConfirmed()
			highImpact := !passageOnly && (confirmed(before) != nil ||
				beforeLevel.Kind == LevelUser || beforeLevel.Kind == LevelRole ||
				afterLevel.Kind == LevelUser || afterLevel.Kind == LevelRole)
			if highImpact {
				_, hasNotice := s.model().NoticeFor(EntryNoticeTarget(id))
				require.True(t, hasNotice, "seed %d: high-impact change without notice: %v", seed, changes)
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
	_, err := s.apply(codexAgent, add("x", repoLevel, "T", "x"))
	full.check(t, Applied{}, err)
	s.must(theUser, add("w", workLevel, "T", "x"))
	_, err = s.apply(theUser, move("w", repoLevel))
	full.check(t, Applied{}, err)
	s.must(theUser, appendText("e1", "An edit needs no room."))
	applied, err := s.apply(theUser, remove("e0"), move("w", repoLevel))
	want{outcome: saved}.check(t, applied, err)
	_, err = s.apply(theUser, undo("e0"))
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
		_, err := setup(t).apply(theUser, passage("e", "", change))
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
	_, err := s.apply(theUser, passage("e", "", nil))
	want{code: codes.InvalidArgument}.check(t, Applied{}, err)

	s.must(theUser, add("short", repoLevel, "Docker", "Tests need Docker."))
	s.must(codexAgent, passage("short", "", func(p *leapmuxv1.MemoryFilePassage) { p.Passage = "Tests need Docker." }))
	_, err = s.apply(codexAgent, passage("short", "", func(p *leapmuxv1.MemoryFilePassage) { p.Passage = "need Docker." }))
	want{code: codes.InvalidArgument}.check(t, Applied{}, err)

	s.write(Link(s.model(), []string{repoLevel.ID, otherRepo.ID}))
	s.must(theUser, passage("short", "", func(p *leapmuxv1.MemoryFilePassage) { p.RepositoryKey = otherRepo.ID }))
}

// Each row of the first table about the date in the plan.
func TestApply_StatedAt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(s *store)
		want   string
	}{
		"a new title":                {want: "now", change: func(s *store) { s.must(codexAgent, newTitle("e", "New")) }},
		"a new text":                 {want: "now", change: func(s *store) { s.must(codexAgent, appendText("e", "New")) }},
		"the user confirms the text": {want: "now", change: func(s *store) { s.must(theUser, seen(newText("e", "Text of e\nMore."), s.changeID("e"))) }},
		"a move":                     {want: "second", change: func(s *store) { s.must(codexAgent, move("e", workLevel)) }},
		"a report of a passage":      {want: "second", change: func(s *store) { s.must(codexAgent, passage("e", "", nil)) }},
		"an undo":                    {want: "first", change: func(s *store) { s.must(codexAgent, undo("e")) }},
		"a deletion and a restore":   {want: "second", change: func(s *store) { s.must(codexAgent, remove("e")); s.must(codexAgent, restore("e", "")) }},
		"an earlier version":         {want: "first", change: func(s *store) { s.must(codexAgent, restore("e", s.history["memory/e"][0].ChangeID)) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.entry("e", repoLevel, false)
			first := s.statedAt("e")
			s.must(codexAgent, appendText("e", "More."))
			second := s.statedAt("e")
			require.NotEqual(t, first, second)
			s.now = s.now.AddDate(0, 0, 3)
			tc.change(s)
			// The store moves its clock after the rules used it.
			now := s.now.Add(-time.Minute)
			assert.Equal(t, map[string]time.Time{"now": now, "first": first, "second": second}[tc.want], s.statedAt("e"))
		})
	}

	t.Run("a new entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		now := s.now
		s.must(codexAgent, add("e", repoLevel, "T", "x"))
		assert.Equal(t, now, s.statedAt("e"))
	})
	t.Run("a second save of a confirmed text", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("e", repoLevel, true)
		before := s.changeID("e")
		s.now = s.now.AddDate(0, 0, 3)
		s.must(theUser, seen(newText("e", "Text of e"), before))
		assert.Equal(t, before, s.changeID("e"))
	})
}

// Each row of the second table: from which checkout a text comes.
func TestApply_Origin(t *testing.T) {
	t.Parallel()
	first, second := branchOrigin("feat/a", "c1"), branchOrigin("feat/b", "c2")
	foreign := &leapmuxv1.MemoryOrigin{RepositoryKey: otherRepo.ID, Branch: "feat/c", Commit: "c3"}
	unknown := &leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID}
	here := agentAt("e", second)
	for name, tc := range map[string]struct {
		change func(s *store)
		want   *leapmuxv1.MemoryOrigin
	}{
		"a new text":                     {want: second, change: func(s *store) { s.must(here, appendText("e", "New")) }},
		"a new title":                    {want: second, change: func(s *store) { s.must(here, newTitle("e", "New")) }},
		"a new text after Git failed":    {want: unknown, change: func(s *store) { s.must(agentAt("e", unknown), appendText("e", "New")) }},
		"a new text without a folder":    {want: first, change: func(s *store) { s.must(codexAgent, appendText("e", "New")) }},
		"a new text in the app":          {want: first, change: func(s *store) { s.must(theUser, appendText("e", "New")) }},
		"the user confirms the text":     {want: first, change: func(s *store) { s.must(Actor{Origins: here.Origins}, seen(newText("e", "Text of e"), s.changeID("e"))) }},
		"a report of a passage":          {want: first, change: func(s *store) { s.must(here, passage("e", "", nil)) }},
		"a move to a workspace":          {want: first, change: func(s *store) { s.must(here, move("e", workLevel)) }},
		"a move to a workspace and back": {want: first, change: func(s *store) { s.must(here, move("e", workLevel)); s.must(here, move("e", repoLevel)) }},
		"a move to the user":             {change: func(s *store) { s.must(theUser, move("e", userLevel)) }},
		"a move to a role":               {change: func(s *store) { s.must(theUser, move("e", roleLevel)) }},
		"a move to another repository":   {change: func(s *store) { s.must(theUser, move("e", otherRepo)) }},
		"a move to a linked repository": {want: first, change: func(s *store) {
			s.write(Link(s.model(), []string{repoLevel.ID, otherRepo.ID}))
			s.must(theUser, move("e", otherRepo))
		}},
		"an undo": {want: first, change: func(s *store) { s.must(here, appendText("e", "New")); s.must(here, undo("e")) }},
		"a restore after a move to the user": {want: first, change: func(s *store) {
			v := s.changeID("e")
			s.must(theUser, move("e", userLevel))
			s.must(theUser, restore("e", v))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.must(agentAt("e", first), add("e", repoLevel, "Title of e", "Text of e"))
			tc.change(s)
			assert.True(t, proto.Equal(tc.want, s.origin("e")), "%v", s.origin("e"))
		})
	}

	t.Run("a new entry", func(t *testing.T) {
		t.Parallel()
		for level, want := range map[Level]*leapmuxv1.MemoryOrigin{repoLevel: first, workLevel: first, userLevel: nil, roleLevel: nil} {
			s := newStore(t)
			s.must(agentAt("e", first), add("e", level, "T", "x"))
			assert.True(t, proto.Equal(want, s.origin("e")), "%v: %v", level, s.origin("e"))
		}
		s := newStore(t)
		s.must(agentAt("e", foreign), add("e", workLevel, "T", "x"))
		assert.True(t, proto.Equal(foreign, s.origin("e")), "a workspace can have several repositories")
		s.must(agentAt("f", foreign), add("f", repoLevel, "T", "x"))
		assert.Nil(t, s.origin("f"))
	})
}

// Reserved object IDs cannot be used as entry IDs.
func TestApply_TheIDOfTheBranches(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	for name, actor := range map[string]Actor{"the user": theUser, "an agent": codexAgent} {
		_, err := s.apply(actor, add(BranchesID, repoLevel, "T", "x"))
		assert.Equal(t, codes.InvalidArgument, codeOf(err), name)
		_, err = s.apply(actor, add(TidyStateID, repoLevel, "T", "x"))
		assert.Equal(t, codes.InvalidArgument, codeOf(err), name+" tidy-state")
		_, err = s.apply(actor, add(NoticePrefix+"anything", repoLevel, "T", "x"))
		assert.Equal(t, codes.InvalidArgument, codeOf(err), name+" notice-")
	}
}

func TestApply_Tidies(t *testing.T) {
	t.Parallel()
	foreignRepo := Level{Kind: LevelRepository, ID: "github.com/acme/foreign"}
	otherForeignRepo := Level{Kind: LevelRepository, ID: "github.com/acme/foreign-2"}
	foreignRole := Level{Kind: LevelRole, ID: "foreign-role"}
	foreignWS := Level{Kind: LevelWorkspace, ID: "ws-foreign"}
	goneOrigin := &leapmuxv1.MemoryOrigin{RepositoryKey: foreignRepo.ID, Branch: "feat/gone", Commit: "a81f33c"}
	ownGoneOrigin := &leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID, Branch: "feat/own-gone", Commit: "b92e44d"}

	setup := func(t *testing.T) (*store, Actor) {
		t.Helper()
		s := newStore(t)
		s.machines = []string{"w-1"}
		s.commit([]*leapmuxv1.StoredObject{
			userObject(foreignRole.ID, &leapmuxv1.StoredObject{
				Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{Name: "Foreign Role"}},
			}),
			userObject(BranchesID, &leapmuxv1.StoredObject{
				Body: &leapmuxv1.StoredObject_MemoryBranches{MemoryBranches: &leapmuxv1.MemoryBranches{Branches: []*leapmuxv1.MemoryBranch{
					{RepositoryKey: foreignRepo.ID, Branch: "feat/gone", Commit: "a81f33c", MissingSince: timestamppb.New(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)), MissingOn: []string{"w-1"}},
					{RepositoryKey: repoLevel.ID, Branch: "feat/own-gone", Commit: "b92e44d", MissingSince: timestamppb.New(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)), MissingOn: []string{"w-1"}},
				}}},
			}),
		})
		s.entry("e-unconf", foreignRepo, false)
		s.entry("e-conf", foreignRepo, true)
		s.entry("e-unprinted", foreignRepo, false)
		s.entry("e-ws-moved", foreignRepo, false)
		s.must(theUser, move("e-ws-moved", foreignWS))
		s.entry("e-del", foreignRepo, false)
		s.must(theUser, remove("e-del"))
		s.must(theUser, &leapmuxv1.MemoryEntryChange{
			EntryId: "e-gone",
			Change:  &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: "Gone", Text: "Old flag.", Level: foreignRepo.Proto()}},
		})
		goneObj := s.get("e-gone").Object
		goneObj.GetMemoryEntry().Origin = goneOrigin
		goneObj.GetMemoryEntry().Confirmed = false
		s.commit([]*leapmuxv1.StoredObject{goneObj})

		s.must(theUser, &leapmuxv1.MemoryEntryChange{
			EntryId: "e-own-gone",
			Change:  &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: "Own gone", Text: "Old flag.", Level: repoLevel.Proto()}},
		})
		ownGoneObj := s.get("e-own-gone").Object
		ownGoneObj.GetMemoryEntry().Origin = ownGoneOrigin
		ownGoneObj.GetMemoryEntry().Confirmed = false
		s.commit([]*leapmuxv1.StoredObject{ownGoneObj})

		actor := codexAgent
		actor.Tidies = map[string]bool{
			"e-unconf": true, "e-conf": true, "e-ws-moved": true, "e-del": true, "e-gone": true, "e-own-gone": true,
		}
		return s, actor
	}

	// 1. Edit and deletion of a printed foreign unconfirmed entry -> Saved without notice.
	{
		s, actor := setup(t)
		res, err := s.apply(actor, appendText("e-unconf", "Extra."))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e-unconf"))
		assert.False(t, ok)
		res, err = s.apply(actor, remove("e-unconf"))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		_, ok = s.model().NoticeFor(EntryNoticeTarget("e-unconf"))
		assert.False(t, ok)
	}

	// 2. Edit and deletion of a printed foreign confirmed entry -> Saved immediately with notice.
	{
		s, actor := setup(t)
		res, err := s.apply(actor, appendText("e-conf", "Extra."))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e-conf"))
		assert.True(t, ok)
	}
	{
		s, actor := setup(t)
		res, err := s.apply(actor, remove("e-conf"))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		notice, ok := s.model().NoticeFor(EntryNoticeTarget("e-conf"))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, notice.Object.GetMemoryNotice().GetKind())
	}

	// 3. Foreign entry not printed -> Refused.
	{
		s, actor := setup(t)
		_, err := s.apply(actor, remove("e-unprinted"))
		assert.Equal(t, codes.PermissionDenied, codeOf(err))
	}

	// 4. New entry on foreign level, undo, restore, and passage report on foreign entry -> Refused.
	{
		s, actor := setup(t)
		_, err := s.apply(actor, add("e-new-foreign", foreignRepo, "T", "x"))
		assert.Equal(t, codes.PermissionDenied, codeOf(err), "new entry on foreign level")

		s.must(theUser, appendText("e-unconf", "User edit."))
		_, err = s.apply(actor, undo("e-unconf"))
		assert.Equal(t, codes.PermissionDenied, codeOf(err), "undo on foreign entry")

		_, err = s.apply(actor, restore("e-del", s.firstChangeID("e-del")))
		assert.Equal(t, codes.PermissionDenied, codeOf(err), "restore on foreign entry")

		_, err = s.apply(actor, passage("e-unconf", "", nil))
		assert.Equal(t, codes.PermissionDenied, codeOf(err), "passage on foreign entry")
	}

	// 5. Move of a printed entry to user -> Saved immediately with notice.
	{
		s, actor := setup(t)
		res, err := s.apply(actor, move("e-unconf", userLevel))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e-unconf"))
		assert.True(t, ok)
	}

	// 6. Move of a printed entry to another foreign repo, foreign role, or foreign workspace -> Refused.
	{
		s, actor := setup(t)
		for name, dest := range map[string]Level{
			"other foreign repo": otherForeignRepo,
			"foreign role":       foreignRole,
			"foreign workspace":  foreignWS,
		} {
			_, err := s.apply(actor, move("e-unconf", dest))
			assert.Equal(t, codes.PermissionDenied, codeOf(err), name)
		}
	}

	// 7. Printed entry moved to a workspace meanwhile -> Refused.
	{
		s, actor := setup(t)
		_, err := s.apply(actor, remove("e-ws-moved"))
		assert.Equal(t, codes.PermissionDenied, codeOf(err))
	}

	// 8. Deletion of gone-branch entry during tidy -> Saved immediately with DELETED notice.
	{
		s, actor := setup(t)
		res, err := s.apply(actor, remove("e-gone"))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		assert.True(t, s.get("e-gone").Object.GetDeleted())
		notice, ok := s.model().NoticeFor(EntryNoticeTarget("e-gone"))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, notice.Object.GetMemoryNotice().GetKind())
	}

	// 9. Edit of gone-branch entry keeps its old origin without notice; then deletion creates DELETED notice.
	{
		s, actor := setup(t)
		actor.Origins = map[string]*leapmuxv1.MemoryOrigin{"e-gone": {RepositoryKey: foreignRepo.ID, Branch: "main", DefaultBranch: true}}
		res, err := s.apply(actor, appendText("e-gone", "More."))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		assert.Equal(t, "feat/gone", s.origin("e-gone").GetBranch())
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e-gone"))
		assert.False(t, ok, "in-place edit of unconfirmed gone-branch entry does not post a notice")

		delRes, err := s.apply(actor, remove("e-gone"))
		require.NoError(t, err)
		assert.Equal(t, saved, delRes.Results[0].Outcome)
		n2, ok := s.model().NoticeFor(EntryNoticeTarget("e-gone"))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, n2.Object.GetMemoryNotice().GetKind())
	}

	// 10. Move of gone-branch entry to own workspace and to user -> Saved immediately with notice.
	for name, dest := range map[string]Level{"own workspace": workLevel, "user": userLevel} {
		s, actor := setup(t)
		res, err := s.apply(actor, move("e-gone", dest))
		require.NoError(t, err, name)
		assert.Equal(t, saved, res.Results[0].Outcome, name)
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e-gone"))
		assert.True(t, ok, name)
	}

	// 11. Same gone-branch entry on own repo WITHOUT Tidies -> routine delete, no notice.
	{
		s, _ := setup(t)
		res, err := s.apply(codexAgent, remove("e-own-gone"))
		require.NoError(t, err)
		assert.Equal(t, saved, res.Results[0].Outcome)
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e-own-gone"))
		assert.False(t, ok)
	}

	// 12. Without Tidies, foreign entries remain refused.
	{
		s, _ := setup(t)
		_, err := s.apply(codexAgent, appendText("e-unconf", "No rights."))
		assert.Equal(t, codes.PermissionDenied, codeOf(err))
	}
}

func TestApply_SameBatchEditMoveAndDeleteRecordsOriginalTargetMetadata(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.must(theUser, add("e1", repoLevel, "Original title", "Confirmed body."))

	applied, err := s.apply(codexAgent,
		newTitle("e1", "Transient title"),
		move("e1", userLevel),
		remove("e1"),
	)
	require.NoError(t, err)
	require.Len(t, applied.Results, 3)
	assert.True(t, s.get("e1").Object.GetDeleted())

	notice, ok := s.model().NoticeFor(EntryNoticeTarget("e1"))
	require.True(t, ok)
	mn := notice.Object.GetMemoryNotice()
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, mn.GetKind())
	assert.Equal(t, "Original title", mn.GetTargetLabel())
	lvl, ok := LevelOf(mn.GetEntryLevel())
	require.True(t, ok)
	assert.Equal(t, repoLevel, lvl)
}
