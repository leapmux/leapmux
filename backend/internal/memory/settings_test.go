package memory

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestSetSettings(t *testing.T) {
	t.Parallel()
	s := &store{t: t, present: map[string]Version{}, history: map[string][]Version{}}
	assert.False(t, s.model().Enabled(), "absent means off")
	assert.Equal(t, smart, s.model().Mode())
	on, wrong := true, leapmuxv1.MemoryMode_MEMORY_MODE_UNSPECIFIED
	s.write(SetSettings(s.model(), &on, nil))
	assert.True(t, s.model().Enabled())
	b := bypass
	s.write(SetSettings(s.model(), nil, &b))
	assert.True(t, s.model().Enabled(), "the switch stays")
	assert.Equal(t, bypass, s.model().Mode())
	objects, err := SetSettings(s.model(), &on, &b)
	require.NoError(t, err)
	assert.Empty(t, objects)
	_, err = SetSettings(s.model(), nil, &wrong)
	assert.Equal(t, codes.InvalidArgument, codeOf(err))
}

func TestSetInstructions(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	set := func(level Level, expected, text string) error {
		objects, err := SetInstructions(s.model(), level.Proto(), expected, text)
		if err == nil {
			s.commit(objects)
		}
		return err
	}
	read := func(level Level) Instructions { return s.model().InstructionsOf(level) }

	require.NoError(t, set(repoLevel, "", "Never push to main.\r\n"))
	first := read(repoLevel)
	assert.Equal(t, "Never push to main.", first.Text)
	assert.Empty(t, read(otherRepo).Text)
	assert.Equal(t, codes.Aborted, codeOf(set(repoLevel, "", "Mine")), "somebody wrote them meanwhile")
	require.NoError(t, set(repoLevel, first.ChangeID, "Never push."))
	assert.Equal(t, codes.Aborted, codeOf(set(repoLevel, first.ChangeID, "Mine")))
	require.NoError(t, set(repoLevel, read(repoLevel).ChangeID, " "))
	assert.Empty(t, read(repoLevel).Objects, "an empty text removes them")

	s.archived[workLevel.ID] = WorkspaceArchived
	assert.Equal(t, codes.FailedPrecondition, codeOf(set(workLevel, "", "x")))
	assert.Equal(t, codes.InvalidArgument, codeOf(set(roleLevel, "", "x")))
	assert.Equal(t, codes.InvalidArgument, codeOf(set(Level{}, "", "x")))
	assert.Equal(t, codes.InvalidArgument, codeOf(set(userLevel, "", "AKIAIOSFODNN7EXAMPLE")))
	assert.Equal(t, codes.InvalidArgument, codeOf(set(userLevel, "", strings.Repeat("x", contracts.MemoryLimitsInstructionsMaxBytes+1))))
}

// Two machines create the instructions of one level at the same moment.
func TestSetInstructions_TwoObjects(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	one, err := SetInstructions(s.model(), userLevel.Proto(), "", "One.")
	require.NoError(t, err)
	two, err := SetInstructions(s.model(), userLevel.Proto(), "", "Two.")
	require.NoError(t, err)
	s.commit(one)
	afterOne := s.model().InstructionsOf(userLevel).ChangeID
	s.commit(two)
	both := s.model().InstructionsOf(userLevel)
	assert.Equal(t, "One.\n\nTwo.", both.Text)
	_, err = SetInstructions(s.model(), userLevel.Proto(), afterOne, "Mine")
	assert.Equal(t, codes.Aborted, codeOf(err), "the second object has a later change")

	s.write(SetInstructions(s.model(), userLevel.Proto(), both.ChangeID, "One, two, three."))
	joined := s.model().InstructionsOf(userLevel)
	assert.Equal(t, "One, two, three.", joined.Text)
	require.Len(t, joined.Objects, 1)
	assert.Equal(t, both.Objects[0].ID(), joined.Objects[0].ID(), "the older object stays")
}

func TestRoles(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	save := func(id, expected string, role *leapmuxv1.MemoryRole) error {
		objects, err := SaveRole(s.model(), id, expected, role)
		if err == nil {
			s.commit(objects)
		}
		return err
	}
	assert.Equal(t, codes.Aborted, codeOf(save(roleLevel.ID, "", &leapmuxv1.MemoryRole{Name: "Mine"})), "the role exists")
	require.NoError(t, save(roleLevel.ID, s.changeID(roleLevel.ID), &leapmuxv1.MemoryRole{Name: " Duty ", Instructions: "x\r\ny"}))
	assert.Equal(t, "Duty", s.get(roleLevel.ID).Object.GetMemoryRole().GetName())
	assert.Equal(t, "x\ny", s.get(roleLevel.ID).Object.GetMemoryRole().GetInstructions())
	require.NoError(t, save("reviewer", "", &leapmuxv1.MemoryRole{Name: "Reviewer"}))
	for name, role := range map[string]*leapmuxv1.MemoryRole{
		"no name":                          {},
		"a name with a line break":         {Name: "a\nb"},
		"a long name":                      {Name: strings.Repeat("x", 61)},
		"a secret in the name":             {Name: "AKIAIOSFODNN7EXAMPLE"},
		"a secret in the instructions":     {Name: "New", Instructions: "AKIAIOSFODNN7EXAMPLE"},
		"long instructions":                {Name: "New", Instructions: strings.Repeat("x", 4097)},
		"a permission mode and no program": {Name: "New", Permissions: &leapmuxv1.MemoryRole_PermissionMode{PermissionMode: "plan"}},
	} {
		assert.Equal(t, codes.InvalidArgument, codeOf(save("new", "", role)), name)
	}
	assert.Equal(t, codes.AlreadyExists, codeOf(save("new", "", &leapmuxv1.MemoryRole{Name: "reviewer"})))
	unchanged, err := SaveRole(s.model(), "reviewer", s.changeID("reviewer"), &leapmuxv1.MemoryRole{Name: " Reviewer "})
	require.NoError(t, err)
	assert.Empty(t, unchanged, "a save without a change writes nothing, so it makes no version")
	assert.Equal(t, codes.InvalidArgument, codeOf(save(SettingsID, "", &leapmuxv1.MemoryRole{Name: "New"})))

	s.entry("e", roleLevel, true)
	s.entry("other", repoLevel, true)
	assert.Equal(t, codes.InvalidArgument, codeOf(save("other", s.changeID("other"), &leapmuxv1.MemoryRole{Name: "New"})), "a role must not replace an entry")
	_, err = DeleteRole(s.model(), roleLevel.ID, "old")
	assert.Equal(t, codes.Aborted, codeOf(err))
	objects, err := DeleteRole(s.model(), roleLevel.ID, s.changeID(roleLevel.ID))
	require.NoError(t, err)
	require.Len(t, objects, 2)
	assert.Equal(t, "memory/oncall", objects[1].GetObjectId(), "the role is the last one")
	s.commit(objects)
	assert.True(t, s.get("e").Object.GetDeleted())
	assert.False(t, s.get("other").Object.GetDeleted())
	_, err = DeleteRole(s.model(), roleLevel.ID, "")
	assert.Equal(t, codes.NotFound, codeOf(err))
	assert.Equal(t, codes.NotFound, codeOf(save(roleLevel.ID, s.changeID(roleLevel.ID), &leapmuxv1.MemoryRole{Name: "Back"})))
}

func TestLink(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	link := func(keys ...string) error {
		objects, err := Link(s.model(), keys)
		if err == nil {
			s.commit(objects)
		}
		return err
	}
	require.NoError(t, link("b", "a"))
	require.NoError(t, link("c", "d"))
	assert.Equal(t, []string{"b", "a"}, s.model().LinkedRepositories("b"))
	require.NoError(t, link("a", "d"), "two groups become one")
	assert.ElementsMatch(t, []string{"a", "b", "c", "d"}, s.model().LinkedRepositories("c"))
	require.Len(t, s.model().groups, 1)
	assert.Empty(t, func() []*leapmuxv1.StoredObject { o, _ := Link(s.model(), []string{"a", "c"}); return o }())

	s.write(Unlink(s.model(), "a"))
	assert.Equal(t, []string{"a"}, s.model().LinkedRepositories("a"))
	assert.ElementsMatch(t, []string{"b", "c", "d"}, s.model().LinkedRepositories("d"))
	s.write(Unlink(s.model(), "b"))
	s.write(Unlink(s.model(), "c"))
	assert.Empty(t, s.model().groups, "one repository alone is no group")

	assert.Equal(t, codes.InvalidArgument, codeOf(link("a", "a")))
	assert.Equal(t, codes.InvalidArgument, codeOf(link("a", "")))
	_, err := Unlink(s.model(), "a")
	assert.Equal(t, codes.NotFound, codeOf(err))
	var many []string
	for i := range contracts.MemoryLimitsRepositoriesPerGroup + 1 {
		many = append(many, strings.Repeat("k", i+1))
	}
	assert.Equal(t, codes.FailedPrecondition, codeOf(link(many...)))
	require.NoError(t, link(many[1:]...))
}

func TestMarkSeen(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	assert.True(t, s.model().SeenUntil().IsZero())
	s.commit(MarkSeen(s.model(), s.now))
	seen := s.model().SeenUntil()
	assert.False(t, seen.IsZero())
	assert.Empty(t, MarkSeen(s.model(), seen))
	assert.Empty(t, MarkSeen(s.model(), seen.Add(-time.Hour)), "an older view changes nothing")
}

func TestModel_UnknownObjects(t *testing.T) {
	t.Parallel()
	m := New([]Version{
		{Object: nil},
		{Object: &leapmuxv1.StoredObject{ObjectId: "memory/newer"}},
		{Object: &leapmuxv1.StoredObject{ObjectId: "workspace/w1", Body: &leapmuxv1.StoredObject_Workspace{}}},
		{Object: &leapmuxv1.StoredObject{ObjectId: "memory/nil", Body: &leapmuxv1.StoredObject_MemoryEntry{}}},
		{Object: &leapmuxv1.StoredObject{ObjectId: "memory/level", Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{Level: &leapmuxv1.MemoryLevel{}}}}},
		{Object: &leapmuxv1.StoredObject{ObjectId: "memory/" + SettingsID, Body: &leapmuxv1.StoredObject_MemoryRole{}}},
	}, Options{})
	assert.False(t, m.Enabled())
	assert.Empty(t, m.ViewOf(codexAgent.Levels).Entries)
	_, err := Apply(m, theUser, []*leapmuxv1.MemoryEntryChange{appendText("level", "x"), appendText("nil", "x")}, "")
	assert.NotEqual(t, codes.OK, codeOf(err))
}

func TestShortID(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	for _, id := range []string{"8f2k3m1q0c7d", "8f2k3m1q0c9z", "q7r2x9vbaaaa", "short"} {
		s.entry(id, repoLevel, false)
	}
	m := s.model()
	assert.Equal(t, "8f2k3m1q0c7", m.ShortID("8f2k3m1q0c7d"))
	assert.Equal(t, "8f2k3m1q0c9", m.ShortID("8f2k3m1q0c9z"))
	assert.Equal(t, "q7r2x9vb", m.ShortID("q7r2x9vbaaaa"))
	assert.Equal(t, "short", m.ShortID("short"))
}

func TestRepositoryGroups(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	assert.Empty(t, s.model().RepositoryGroups())
	s.write(Link(s.model(), []string{"b.example/x", "a.example/x"}))
	s.write(Link(s.model(), []string{"c.example/y", "d.example/y"}))
	groups := func() (out [][]string) {
		for _, group := range s.model().RepositoryGroups() {
			out = append(out, group.GetRepositoryKeys())
		}
		return out
	}
	assert.ElementsMatch(t, [][]string{{"a.example/x", "b.example/x"}, {"c.example/y", "d.example/y"}}, groups())
	s.write(Link(s.model(), []string{"a.example/x", "c.example/y"}))
	assert.Equal(t, [][]string{{"a.example/x", "b.example/x", "c.example/y", "d.example/y"}}, groups())
	s.write(Unlink(s.model(), "a.example/x"))
	assert.Equal(t, [][]string{{"b.example/x", "c.example/y", "d.example/y"}}, groups())
}
