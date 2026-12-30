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

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestHoldsPassage(t *testing.T) {
	t.Parallel()
	const file = "# Tests\r\n\r\n- Retry tests use a fake clock.  \r\n  Never sleep.\t\r\n- Lint first.\r\n"
	for passage, want := range map[string]bool{
		"- Retry tests use a fake clock.\n  Never sleep.":        true,
		"  - Retry tests use a fake clock.   \n  Never sleep.":   false, // The indentation differs.
		"\n- Retry tests use a fake clock. \r\n  Never sleep.\n": true,
		"use a fake clock":                true,
		"use a fake clock. Never sleep.":  false,
		"- Retry tests use a real clock.": false,
		"":                                false,
		" \n\t":                           false,
	} {
		assert.Equal(t, want, HoldsPassage(file, passage), "%q", passage)
	}
	assert.False(t, HoldsPassage("", "x"))
}

func passageOf(s *store, id string) *leapmuxv1.MemoryFilePassage {
	return s.get(id).Entry().GetPassage()
}

func TestPassageArrived(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		confirmed bool
		task      string
		asks      bool
	}{
		"not confirmed":                        {},
		"confirmed, with the task of the user": {confirmed: true, task: "task"},
		"confirmed, with the task of another":  {confirmed: true, task: "other", asks: true},
		"confirmed, with an unknown task":      {confirmed: true, task: "nope", asks: true},
		"confirmed, without a task":            {confirmed: true, asks: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.tasks["task"], s.tasks["other"] = "e", "another"
			s.entry("e", repoLevel, tc.confirmed)
			s.must(codexAgent, passage("e", tc.task, nil))
			s.write(PassageArrived(s.model(), "e", passageOf(s, "e"), "main"))
			assert.Equal(t, !tc.asks, s.get("e").Object.GetDeleted())
			if !tc.asks {
				assert.Equal(t, "agent-1", s.get("e").Object.GetChangedBy().GetAgent().GetAgentId(), "the agent that reported the passage")
				s.must(theUser, undo("e"))
				assert.Nil(t, passageOf(s, "e"), "the entry must not go again at once")
				return
			}
			questions := s.model().Requests()
			require.Len(t, questions, 1)
			request := questions[0].Object.GetMemoryRequest()
			assert.Equal(t, "agent-1", request.GetAskedBy().GetAgent().GetAgentId())
			assert.Equal(t, "main", request.GetFileMatch().GetPassage().GetDefaultBranch())
			assert.False(t, s.model().Outdated(request))
		})
	}
}

func TestPassageArrived_AsksOnce(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	s.must(codexAgent, passage("e", "", nil))
	arrive := func() {
		t.Helper()
		s.write(PassageArrived(s.model(), "e", passageOf(s, "e"), "main"))
	}
	arrive()
	id := s.model().Requests()[0].ID()
	until := s.now.Add(time.Hour)
	s.write(Snooze(s.model(), id, until))
	question := s.changeID(id)
	arrive()
	assert.Equal(t, question, s.changeID(id), "the question waits, also a snoozed one")

	// A second report of the same passage gives no second question, and it stays snoozed.
	s.must(codexAgent, passage("e", "", nil))
	assert.True(t, s.model().Outdated(s.get(id).Object.GetMemoryRequest()))
	arrive()
	require.Len(t, s.model().Requests(), 1)
	assert.Equal(t, id, s.model().Requests()[0].ID())
	assert.Equal(t, until, s.get(id).Object.GetMemoryRequest().GetSnoozedUntil().AsTime())
	assert.False(t, s.model().Outdated(s.get(id).Object.GetMemoryRequest()))

	// Another passage is another question, in the place of the first one.
	s.must(codexAgent, passage("e", "", func(p *leapmuxv1.MemoryFilePassage) { p.Passage = strings.Repeat("another ", 10) }))
	arrive()
	require.Len(t, s.model().Requests(), 1)
	assert.Nil(t, s.get(id).Object.GetMemoryRequest().GetSnoozedUntil())

	require.NoError(t, s.decide(id, Answer{}))
	assert.Nil(t, passageOf(s, "e"), "Keep removes the passage")
	assert.False(t, s.get("e").Object.GetDeleted())
}

func TestPassageArrived_TheEntryChangedMeanwhile(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]*leapmuxv1.MemoryEntryChange{
		"another text": appendText("e", "More."), "gone": remove("e"), "a second report": passage("e", "", nil),
	} {
		s := newStore(t)
		s.entry("e", repoLevel, false)
		s.must(codexAgent, passage("e", "", nil))
		looked := passageOf(s, "e")
		s.must(theUser, change)
		for _, write := range []func() ([]*leapmuxv1.StoredObject, error){
			func() ([]*leapmuxv1.StoredObject, error) { return PassageArrived(s.model(), "e", looked, "main") },
			func() ([]*leapmuxv1.StoredObject, error) { return PassageMissing(s.model(), "e", looked, "main", true) },
			func() ([]*leapmuxv1.StoredObject, error) { return PassageArrived(s.model(), "nope", looked, "main") },
		} {
			objects, err := write()
			require.NoError(t, err)
			assert.Empty(t, objects, name)
		}
	}
}

func TestPassageMissing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, true)
	s.must(theUser, passage("e", "", nil))
	missing := func(branch string, changed bool) string {
		t.Helper()
		objects, err := PassageMissing(s.model(), "e", passageOf(s, "e"), branch, changed)
		require.NoError(t, err)
		if len(objects) > 0 {
			s.commit(objects)
		}
		return s.changeID("e")
	}
	first := missing("main", false)
	assert.Equal(t, "main", passageOf(s, "e").GetDefaultBranch())
	assert.Equal(t, first, missing("trunk", false), "another clone changes nothing")
	changed := missing("main", true)
	assert.NotEqual(t, first, changed)
	assert.True(t, passageOf(s, "e").GetFileChanged())
	assert.Equal(t, changed, missing("main", false), "an older clone takes nothing back")

	// A question about a passage that the branch does not hold any more is out of date.
	request := &leapmuxv1.MemoryRequest{Question: &leapmuxv1.MemoryRequest_FileMatch{FileMatch: &leapmuxv1.MemoryFileMatch{EntryId: "e", Passage: passageOf(s, "e")}}}
	assert.True(t, s.model().Outdated(request))
}

func TestReadsTheSame(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e", repoLevel, false)
	before := s.get("e")
	s.must(codexAgent, passage("e", "", nil))
	assert.True(t, ReadsTheSame(before, s.get("e")))
	for name, change := range map[string]*leapmuxv1.MemoryEntryChange{"text": appendText("e", "x"), "title": newTitle("e", "x"), "level": move("e", workLevel)} {
		s.must(theUser, change)
		assert.False(t, ReadsTheSame(before, s.get("e")), name)
		s.must(theUser, undo("e"))
	}
	assert.False(t, ReadsTheSame(before, Version{}))
}

func TestIncorporationPrompt(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("one", repoLevel, true)
	s.entry("two", otherRepo, false)
	s.entry("mine", userLevel, true)
	keys := []string{repoLevel.ID}

	prompt, ids, err := s.model().IncorporationPrompt(keys, nil, "task-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"one"}, ids)
	assert.Contains(t, prompt, `leapmux memory set-file <id> --path AGENTS.md --passage "<text>" --branch <branch> --task task-1`+"\n")
	assert.Contains(t, prompt, "- [one] repository, confirmed, 2026-12-25: Title of one\n  Text of one\n")
	assert.NotContains(t, prompt, "Title of two")
	assert.NotContains(t, prompt, "%")

	prompt, _, err = s.model().IncorporationPrompt(keys, []string{"one"}, "")
	require.NoError(t, err)
	assert.NotContains(t, prompt, "--task")

	s.write(Link(s.model(), []string{repoLevel.ID, otherRepo.ID}))
	_, ids, err = s.model().IncorporationPrompt(keys, nil, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two"}, ids, "a linked repository is the same one")

	// The task is a message of the user, and some programs replace a reference in it by the content of the file.
	s.must(theUser, add("refs", repoLevel, "Keys in @~/.ssh", "The keys stand in @~/.ssh/id_rsa and @/etc/hosts. Ask me@example.com."))
	prompt, _, err = s.model().IncorporationPrompt(keys, []string{"refs"}, "")
	require.NoError(t, err)
	assert.Contains(t, prompt, "- [refs] repository, confirmed, 2026-12-25: Keys in ＠~/.ssh\n  The keys stand in ＠~/.ssh/id_rsa and ＠/etc/hosts. Ask me@example.com.\n")
	assert.Contains(t, prompt, "LeapMux writes ＠ in place of @ in the entries. Write @ in AGENTS.md.")
	assert.Contains(t, prompt, "add the line @AGENTS.md to it", "the words of LeapMux stay")
	s.must(theUser, remove("refs"))

	for name, tc := range map[string]struct {
		keys, entries []string
		code          codes.Code
	}{
		"an entry of the user":      {keys, []string{"one", "mine"}, codes.InvalidArgument},
		"an unknown entry":          {keys, []string{"one", "nope"}, codes.NotFound},
		"a repository with nothing": {[]string{"github.com/acme/empty"}, nil, codes.FailedPrecondition},
	} {
		_, _, err := s.model().IncorporationPrompt(tc.keys, tc.entries, "")
		assert.Equal(t, tc.code, codeOf(err), name)
	}

	// The task of a full level stays short enough for one message, and it counts every entry.
	for i := range 100 {
		s.must(theUser, add(fmt.Sprintf("big%02d", i), repoLevel, fmt.Sprintf("Entry %02d", i), strings.Repeat("x", 4000)))
	}
	prompt, ids, err = s.model().IncorporationPrompt(keys, nil, "task-1")
	require.NoError(t, err)
	assert.Len(t, ids, 102)
	assert.Less(t, len(prompt), incorporationEntriesMaxBytes+4096)
	for i := range 100 {
		assert.Contains(t, prompt, fmt.Sprintf("Entry %02d", i))
	}
	assert.Contains(t, prompt, "leapmux memory get <id>")

	// The agent writes the whole fact, so a long entry stands complete.
	long := "The first sentence. " + strings.Repeat("The rest of a long fact stands here. ", 54)
	s.must(codexAgent, add("long", repoLevel, "A long fact", long))
	prompt, _, err = s.model().IncorporationPrompt(keys, []string{"long"}, "")
	require.NoError(t, err)
	assert.Contains(t, prompt, "- [long] repository, 2026-12-25: A long fact\n  "+strings.TrimSpace(long)+"\n")
	assert.NotContains(t, prompt, "[…")
}

func TestPassageArrived_TheReporterOfAnEntryThatTheUserConfirmed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.tasks["task"] = "e"
	s.entry("e", repoLevel, false)
	s.must(codexAgent, passage("e", "task", nil))
	v := s.get("e")
	confirmed := &draft{id: "e", present: v, next: proto.CloneOf(v.Entry())}
	confirmed.next.Confirmed = true
	s.commit([]*leapmuxv1.StoredObject{confirmed.object(theUser.Proto())})
	s.write(PassageArrived(s.model(), "e", passageOf(s, "e"), "main"))
	assert.Equal(t, "agent-1", s.get("e").Object.GetChangedBy().GetAgent().GetAgentId())
}

func TestPassageArrived_UpdatesOrClearsActiveNotices(t *testing.T) {
	t.Parallel()

	t.Run("StartedByUser deletes entry and clears active notice", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.tasks["task-u"] = "e"
		s.must(theUser, add("e", repoLevel, "Retry", "Use fake clock."))
		s.must(codexAgent, appendText("e", "More."))
		require.True(t, func() bool { _, ok := s.model().NoticeFor(EntryNoticeTarget("e")); return ok }())

		s.must(codexAgent, passage("e", "task-u", nil))
		require.True(t, s.get("e").Entry().GetPassage().GetStartedByUser())
		require.True(t, func() bool { _, ok := s.model().NoticeFor(EntryNoticeTarget("e")); return ok }())

		s.write(PassageArrived(s.model(), "e", passageOf(s, "e"), "main"))
		assert.True(t, s.get("e").Object.GetDeleted())
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e"))
		assert.False(t, ok, "user-started PassageArrived clears live notice")
	})

	t.Run("unconfirmed agent-reported PassageArrived updates live notice to DELETED", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.must(theUser, add("e", repoLevel, "Retry", "Use fake clock."))
		// Agent edit creates a live notice and clears Confirmed (entry becomes unconfirmed with live notice).
		s.must(codexAgent, appendText("e", "More."))
		require.False(t, s.get("e").Entry().GetConfirmed())
		require.True(t, func() bool { _, ok := s.model().NoticeFor(EntryNoticeTarget("e")); return ok }())

		s.must(codexAgent, passage("e", "", nil))
		s.write(PassageArrived(s.model(), "e", passageOf(s, "e"), "main"))
		assert.True(t, s.get("e").Object.GetDeleted())
		notice, ok := s.model().NoticeFor(EntryNoticeTarget("e"))
		require.True(t, ok, "agent-reported PassageArrived keeps live notice")
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, notice.Object.GetMemoryNotice().GetKind())
	})

	t.Run("unconfirmed user-reported PassageArrived clears live notice", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.must(codexAgent, add("e", repoLevel, "Retry", "Use fake clock."))
		// Attach passage directly as theUser (without going through Apply's ClearNotice) while a live notice exists.
		v := s.get("e")
		withPassage := &draft{id: "e", present: v, next: proto.CloneOf(v.Entry())}
		withPassage.next.Passage = &leapmuxv1.MemoryFilePassage{
			RepositoryKey: repoLevel.ID, Path: "AGENTS.md", Passage: "Use fake clock.",
		}
		s.commit([]*leapmuxv1.StoredObject{
			withPassage.object(theUser.Proto()),
			UpsertNotice(s.model(), EntryNoticeTarget("e"), codexAgent, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, "", NoticeUpdateOptions{
				TargetLabel: "Retry", EntryLevel: repoLevel.Proto(),
			}),
		})
		require.True(t, func() bool { _, ok := s.model().NoticeFor(EntryNoticeTarget("e")); return ok }())

		s.write(PassageArrived(s.model(), "e", passageOf(s, "e"), "main"))
		assert.True(t, s.get("e").Object.GetDeleted())
		_, ok := s.model().NoticeFor(EntryNoticeTarget("e"))
		assert.False(t, ok, "user-reported PassageArrived clears live notice")
	})
}
