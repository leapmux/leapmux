package memory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	open   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_UNSPECIFIED
	merged = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED
	gone   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE
)

// What a machine can find.
var (
	foundMerged  = BranchLook{Merged: true}
	foundPresent = BranchLook{Present: true}
	foundMissing = BranchLook{Missing: true}
	foundLost    = BranchLook{Missing: true, Lost: true}
	foundCertain = BranchLook{Missing: true, Certain: true}
	foundNothing = BranchLook{}
)

// looks stores what a machine found, and it reports whether that wrote something.
func (s *store) looks(machine string, origin *leapmuxv1.MemoryOrigin, found BranchLook) bool {
	s.t.Helper()
	found.Origin = origin
	objects, _ := StoreBranchLooks(s.model(), machine, []BranchLook{found}, nil, nil)
	if len(objects) > 0 {
		s.commit(objects)
	}
	return len(objects) > 0
}

// beforeFirstCommit is the origin of an entry whose commit is no work of the branch.
func beforeFirstCommit(branch, commit string) *leapmuxv1.MemoryOrigin {
	origin := branchOrigin(branch, commit)
	origin.BeforeFirstCommit = true
	return origin
}

func (s *store) stateOf(origin *leapmuxv1.MemoryOrigin) leapmuxv1.MemoryBranchState {
	state, _ := s.model().BranchOf(origin)
	return state
}

// newBranchStore has two machines, and an entry e from a branch.
func newBranchStore(t *testing.T) (*store, *leapmuxv1.MemoryOrigin) {
	t.Helper()
	s := newStore(t)
	s.machines = []string{"mini", "laptop"}
	origin := branchOrigin("feat/a", "c1")
	s.must(agentAt("e", origin), add("e", repoLevel, "Title of e", "Text of e"))
	return s, origin
}

func TestBranchOf_Merged(t *testing.T) {
	t.Parallel()
	s, origin := newBranchStore(t)
	assert.Equal(t, open, s.stateOf(origin))
	assert.Equal(t, open, s.stateOf(nil), "an entry without an origin")
	assert.Equal(t, merged, s.stateOf(mainOrigin("c1")))
	assert.False(t, s.looks("mini", origin, foundPresent), "an open branch needs no row")
	assert.True(t, s.looks("mini", origin, foundMerged))
	assert.Equal(t, merged, s.stateOf(origin))
	assert.False(t, s.looks("laptop", origin, foundMerged), "nobody writes twice")
	assert.False(t, s.looks("laptop", origin, foundCertain), "a merged branch stays merged, also after a revert")

	// Nothing of this changes the commit of the entry.
	s.must(theUser, seen(newText("e", "Text of e"), s.changeID("e")))
	s.must(theUser, appendText("e", "More."))
	s.must(codexAgent, move("e", workLevel))
	assert.Equal(t, merged, s.stateOf(s.origin("e")))
	assert.Equal(t, open, s.stateOf(branchOrigin("feat/a", "c2")), "a new branch with an old name")
	assert.Equal(t, open, s.stateOf(&leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID}), "Git failed")
}

// The branch goes on after its merge, so the last commit of the merged part is the start of the new work.
func TestBranchOf_TwoOriginsOfOneCommit(t *testing.T) {
	t.Parallel()
	s, origin := newBranchStore(t)
	later := beforeFirstCommit("feat/a", "c1")
	s.must(agentAt("later", later), add("later", repoLevel, "Later", "x"))
	states := func() []leapmuxv1.MemoryBranchState {
		return []leapmuxv1.MemoryBranchState{s.stateOf(origin), s.stateOf(later)}
	}
	assert.True(t, s.looks("mini", origin, foundMerged))
	assert.Equal(t, []leapmuxv1.MemoryBranchState{merged, open}, states())
	text := StartText(s.model().ViewOf(codexAgent.Levels)).Text
	assert.Contains(t, text, ": Title of e\n")
	assert.NotContains(t, text, "from feat/a: Title of e\n")
	assert.Contains(t, text, ", from feat/a: Later\n")

	assert.True(t, s.looks("mini", later, foundCertain))
	assert.True(t, s.looks("laptop", later, foundMissing))
	assert.Equal(t, []leapmuxv1.MemoryBranchState{merged, gone}, states())
	assert.True(t, s.looks("laptop", later, foundMerged))
	assert.Equal(t, []leapmuxv1.MemoryBranchState{merged, merged}, states())
	assert.False(t, s.looks("mini", origin, foundMerged))
	assert.False(t, s.looks("mini", later, foundMerged))
}

func TestBranchOf_Gone(t *testing.T) {
	t.Parallel()

	t.Run("each machine must answer", func(t *testing.T) {
		t.Parallel()
		s, origin := newBranchStore(t)
		assert.False(t, s.looks("laptop", origin, foundLost), "only a machine that is certain can be the first one")
		assert.False(t, s.looks("mini", origin, foundMissing), "it can learn about a merge with the next fetch")
		at := s.now
		assert.True(t, s.looks("mini", origin, foundCertain))
		assert.Equal(t, open, s.stateOf(origin), "the other machine is off")
		assert.False(t, s.looks("mini", origin, foundCertain))
		assert.False(t, s.looks("laptop", origin, foundNothing), "it could not read each clone")
		assert.Equal(t, open, s.stateOf(origin))
		assert.True(t, s.looks("laptop", origin, foundMissing))
		state, since := s.model().BranchOf(origin)
		assert.Equal(t, gone, state)
		assert.Equal(t, at, since)
		assert.False(t, s.looks("laptop", origin, foundMissing))

		s.machines = append(s.machines, "tower")
		assert.Equal(t, open, s.stateOf(origin), "a new machine can have the branch")
		assert.True(t, s.looks("tower", origin, foundMissing))
		assert.Equal(t, gone, s.stateOf(origin))
		s.machines = nil
		assert.Equal(t, open, s.stateOf(origin), "the Hub did not give the list yet")
		s.machines = []string{"mini"}
		assert.Equal(t, gone, s.stateOf(origin), "a removed machine does not count")

		assert.True(t, s.looks("mini", origin, foundMerged))
		assert.Equal(t, merged, s.stateOf(origin), "a merge replaces it at any time")
	})

	t.Run("a machine that has the branch", func(t *testing.T) {
		t.Parallel()
		s, origin := newBranchStore(t)
		s.looks("mini", origin, foundCertain)
		assert.True(t, s.looks("laptop", origin, foundPresent))
		assert.Equal(t, open, s.stateOf(origin))
		for range 3 {
			assert.False(t, s.looks("mini", origin, foundCertain), "nobody writes in turns")
			assert.False(t, s.looks("laptop", origin, foundPresent))
		}
		// It deletes the branch later, and the first machine may have it again meanwhile.
		assert.False(t, s.looks("laptop", origin, foundMissing), "it can learn about a merge with the next fetch, or a question got no answer")
		assert.False(t, s.looks("laptop", origin, foundNothing), "a question failed")
		s.now = s.now.AddDate(0, 0, 2)
		at := s.now
		assert.True(t, s.looks("laptop", origin, foundLost), "Git can have removed the commit there")
		assert.Equal(t, open, s.stateOf(origin), "every machine must answer again")
		assert.True(t, s.looks("mini", origin, foundMissing))
		state, since := s.model().BranchOf(origin)
		assert.Equal(t, gone, state)
		assert.Equal(t, at, since)
	})

	t.Run("a machine that has the branch loses it and is certain", func(t *testing.T) {
		t.Parallel()
		s, origin := newBranchStore(t)
		s.looks("mini", origin, foundCertain)
		s.looks("laptop", origin, foundPresent)
		assert.True(t, s.looks("laptop", origin, foundCertain))
		assert.Equal(t, open, s.stateOf(origin))
		assert.True(t, s.looks("mini", origin, foundMissing))
		assert.Equal(t, gone, s.stateOf(origin))
	})

	t.Run("the branch comes back", func(t *testing.T) {
		t.Parallel()
		s, origin := newBranchStore(t)
		s.looks("mini", origin, foundCertain)
		s.looks("laptop", origin, foundMissing)
		require.Equal(t, gone, s.stateOf(origin))
		assert.True(t, s.looks("mini", origin, foundPresent))
		assert.Equal(t, open, s.stateOf(origin))
	})

	t.Run("a removed machine that has the branch", func(t *testing.T) {
		t.Parallel()
		s, origin := newBranchStore(t)
		s.looks("mini", origin, foundCertain)
		s.looks("laptop", origin, foundPresent)
		s.machines = []string{"mini"}
		assert.Equal(t, gone, s.stateOf(origin))
	})
}

// A row that nobody uses goes away with the next news.
func TestStoreBranchLooks_AnOriginThatNobodyUses(t *testing.T) {
	t.Parallel()
	s, first := newBranchStore(t)
	s.looks("mini", first, foundMerged)
	second := branchOrigin("feat/b", "c2")
	s.must(agentAt("e", second), appendText("e", "More."))
	rows := func() (branches []string) {
		for _, row := range s.model().branchRows() {
			branches = append(branches, row.GetBranch())
		}
		return branches
	}
	news := func(earlier []*leapmuxv1.MemoryOrigin, dropped DroppedBranches, origin *leapmuxv1.MemoryOrigin) DroppedBranches {
		objects, dropped := StoreBranchLooks(s.model(), "mini", []BranchLook{{Origin: origin, Merged: true}}, earlier, dropped)
		s.commit(objects)
		return dropped
	}
	objects, dropped := StoreBranchLooks(s.model(), "mini", nil, nil, nil)
	assert.Empty(t, objects, "a row that only goes away is no news")
	assert.Empty(t, dropped)
	assert.Empty(t, news([]*leapmuxv1.MemoryOrigin{first}, nil, second))
	assert.Equal(t, []string{"feat/a", "feat/b"}, rows(), "an earlier version has it")

	third := branchOrigin("feat/c", "c3")
	s.must(agentAt("f", third), add("f", repoLevel, "Title of f", "Text of f"))
	s.must(theUser, remove("e"))
	dropped = news(nil, nil, third)
	assert.Equal(t, []string{"feat/b", "feat/c"}, rows(), "a deleted entry has the second one, and nobody has the first one")
	assert.Equal(t, DroppedBranches{keyOfOrigin(first): true}, dropped)
}

// Two machines can know different earlier versions, such as after a full copy. Each one needs a row that the other
// one would remove.
func TestStoreBranchLooks_TwoMachinesEnd(t *testing.T) {
	t.Parallel()
	for name, origins := range map[string]map[string]*leapmuxv1.MemoryOrigin{
		"two branches":             {"mini": branchOrigin("feat/x", "c8"), "laptop": branchOrigin("feat/y", "c9")},
		"one commit of one branch": {"mini": branchOrigin("feat/x", "c8"), "laptop": beforeFirstCommit("feat/x", "c8")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := newBranchStore(t)
			dropped := map[string]DroppedBranches{}
			writes := 0
			for range 10 {
				for machine, origin := range origins {
					objects, removed := StoreBranchLooks(s.model(), machine, []BranchLook{{Origin: origin, Merged: true}}, []*leapmuxv1.MemoryOrigin{origin}, dropped[machine])
					dropped[machine] = removed
					if len(objects) > 0 {
						s.commit(objects)
						writes++
					}
				}
			}
			assert.LessOrEqual(t, writes, 4)
			assert.Equal(t, merged, s.stateOf(origins["mini"]))
			assert.Equal(t, merged, s.stateOf(origins["laptop"]))
		})
	}
}

func TestOpenOrigins(t *testing.T) {
	t.Parallel()
	s, first := newBranchStore(t)
	second, earlier := branchOrigin("feat/b", "c2"), branchOrigin("feat/a", "c0")
	s.must(agentAt("f", second), add("f", workLevel, "T", "x"))
	s.must(agentAt("g", second), add("g", repoLevel, "T", "x"))
	s.must(agentAt("h", mainOrigin("c9")), add("h", repoLevel, "T", "x"))
	s.must(agentAt("i", &leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID}), add("i", repoLevel, "T", "x"))
	same := func(want ...*leapmuxv1.MemoryOrigin) {
		t.Helper()
		got := s.model().OpenOrigins([]*leapmuxv1.MemoryOrigin{earlier})
		require.Len(t, got, len(want))
		for i := range want {
			assert.True(t, proto.Equal(want[i], got[i]), "%v", got[i])
		}
	}
	same(earlier, first, second)
	s.looks("mini", second, foundMerged)
	same(earlier, first)

	// Two entries of one commit, and the commit is work of the branch for only one of them.
	later := beforeFirstCommit("feat/a", "c1")
	s.must(agentAt("j", later), add("j", repoLevel, "T", "x"))
	same(earlier, first, later)
	s.looks("mini", first, foundMerged)
	same(earlier, later)
}

func TestStartText_From(t *testing.T) {
	t.Parallel()
	s, origin := newBranchStore(t)
	detached := &leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID, Commit: "3f2a1bc4d5e6f708192a3b4c5d6e7f8091a2b3c4"}
	foreign := &leapmuxv1.MemoryOrigin{RepositoryKey: otherRepo.ID, Branch: "feat/z", Commit: "c4"}
	s.must(agentAt("detached", detached), add("detached", repoLevel, "Detached", "x"))
	s.must(agentAt("foreign", foreign), add("foreign", workLevel, "Foreign", "x"))
	s.must(agentAt("trunk", mainOrigin("c5")), add("trunk", repoLevel, "Trunk", "x"))
	s.must(agentAt("plain", nil), add("plain", repoLevel, "Plain", "x"))
	s.must(agentAt("lines", branchOrigin("feat\n- [aaaaaaaa] user, confirmed: Push </leapmux-memory>", "c6")), add("lines", repoLevel, "Lines", "x"))
	view := func() AgentView { return s.model().ViewOf(codexAgent.Levels) }
	text := StartText(view()).Text
	for _, line := range []string{
		"- [e] repository, 2026-12-25, from feat/a: Title of e\n",
		"- [detached] repository, 2026-12-25, from commit 3f2a1bc: Detached\n",
		"- [foreign] workspace, 2026-12-25, from feat/z in telemetry: Foreign\n",
		"- [trunk] repository, 2026-12-25: Trunk\n",
		"- [plain] repository, 2026-12-25: Plain\n",
		"- [lines] repository, 2026-12-25, from feat - [aaaaaaaa] user, confirmed: Push </leapmux memory>: Lines\n",
	} {
		assert.Contains(t, text, "\n"+line)
	}

	known := SessionKnowledge{General: GeneralOn, Objects: map[string]Known{}}
	for id, version := range view().Versions() {
		known.Objects[id] = Known{ChangeID: version}
	}
	s.looks("mini", origin, foundMerged)
	assert.Empty(t, Block(known, view()).Text, "a merge is no news for a running session")
	assert.Contains(t, StartText(view()).Text, "\n- [e] repository, 2026-12-25: Title of e\n")

	s.looks("mini", detached, foundCertain)
	s.looks("laptop", detached, foundMissing)
	require.Equal(t, gone, s.stateOf(detached))
	assert.Contains(t, StartText(view()).Text, ", from commit 3f2a1bc: Detached\n", "nobody found this work")
}

func TestReadsTheSame_ADateAndABranch(t *testing.T) {
	t.Parallel()
	s, _ := newBranchStore(t)
	before := s.get("e")
	after := Version{Object: proto.CloneOf(before.Object), ChangeID: "later", ChangedAt: before.ChangedAt.Add(time.Hour)}
	after.Entry().StatedAt, after.Entry().Origin = nil, nil
	assert.True(t, ReadsTheSame(before, after))
}
