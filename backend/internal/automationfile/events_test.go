package automationfile

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func at(id, expression, title string) *leapmuxv1.AutomationEvent {
	event := timeEvent(&leapmuxv1.AutomationSchedule{Expression: expression}, title)
	event.EventId = id
	return event
}

func looks(id, command, title string) *leapmuxv1.AutomationEvent {
	event := checkEvent(&leapmuxv1.AutomationCheck{Command: command}, title)
	event.EventId = id
	return event
}

func TestKeepEventIDs(t *testing.T) {
	t.Parallel()
	present := []*leapmuxv1.AutomationEvent{at("morning", "weekdays 09:00", ""), looks("disk", "df", "Disk"), looks("ci", "gh", "CI")}
	for name, tc := range map[string]struct {
		next []*leapmuxv1.AutomationEvent
		want []string
	}{
		"the same file in another order":        {[]*leapmuxv1.AutomationEvent{looks("", "gh", "CI"), at("", "weekdays 09:00", ""), looks("", "df", "Disk")}, []string{"ci", "morning", "disk"}},
		"another command":                       {[]*leapmuxv1.AutomationEvent{looks("", "df -h", "Disk")}, []string{"disk"}},
		"the same time in other words":          {[]*leapmuxv1.AutomationEvent{at("", "mon,tue,wed,thu,fri 09:00", "Weekdays at 09:00")}, []string{"morning"}},
		"another time without a title":          {[]*leapmuxv1.AutomationEvent{at("", "weekdays 10:00", "")}, []string{""}},
		"another title in a file":               {[]*leapmuxv1.AutomationEvent{looks("", "df", "The disk")}, []string{""}},
		"another title in the form":             {[]*leapmuxv1.AutomationEvent{looks("disk", "df", "The disk"), at("morning", "daily 07:00", "")}, []string{"disk", "morning"}},
		"a time with the title of a check":      {[]*leapmuxv1.AutomationEvent{at("", "daily 09:00", "Disk")}, []string{""}},
		"two titles that change places":         {[]*leapmuxv1.AutomationEvent{looks("disk", "df", "CI"), looks("ci", "gh", "Disk")}, []string{"disk", "ci"}},
		"a new event with a title of before":    {[]*leapmuxv1.AutomationEvent{looks("disk", "df", "Space"), looks("", "x", "Disk")}, []string{"disk", ""}},
		"the title of an event that is gone":    {[]*leapmuxv1.AutomationEvent{looks("disk", "df", "CI")}, []string{"disk"}},
		"two events with one title":             {[]*leapmuxv1.AutomationEvent{looks("", "df", "Disk"), looks("", "x", "Disk")}, []string{"disk", ""}},
		"an event of an older version":          {[]*leapmuxv1.AutomationEvent{looks("gone", "x", "Memory"), looks("gone", "df", "Disk")}, []string{"", "disk"}},
		"one ID for two events":                 {[]*leapmuxv1.AutomationEvent{looks("disk", "df", "Disk"), looks("disk", "x", "Copy")}, []string{"disk", ""}},
		"the ID of an event with another kind":  {[]*leapmuxv1.AutomationEvent{at("disk", "daily 09:00", "")}, []string{""}},
		"an event that the form made once more": {[]*leapmuxv1.AutomationEvent{looks("", "df", "Disk"), looks("ci", "gh", "CI")}, []string{"disk", "ci"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			before, next := &leapmuxv1.AutomationSpec{Events: present}, &leapmuxv1.AutomationSpec{Events: tc.next}
			KeepEventIDs(next, before)
			var got []string
			for _, event := range next.Events {
				got = append(got, event.GetEventId())
			}
			assert.Equal(t, tc.want, got)
			again := proto.CloneOf(next)
			KeepEventIDs(again, before)
			assert.True(t, proto.Equal(next, again), "a second call changes nothing")
		})
	}

	// A new Automation has no present version, so nobody chooses an ID for its events.
	created := &leapmuxv1.AutomationSpec{Events: []*leapmuxv1.AutomationEvent{looks("mine", "df", "Disk")}}
	KeepEventIDs(created, nil)
	assert.Empty(t, created.Events[0].EventId)
}

// The fetch before a run moves origin/main, and never main.
func TestUseTrackedBase(t *testing.T) {
	t.Parallel()
	tracked := func(branch string) (string, error) {
		require.NotEmpty(t, branch, "an empty base means the branch of the folder")
		return map[string]string{"main": "origin/main"}[branch], nil
	}
	for name, tc := range map[string]struct {
		setup, want *leapmuxv1.GitSetup
		replaced    string
	}{
		"a new worktree":              {worktree("a", "main"), worktree("a", "origin/main"), "main"},
		"a new branch":                {newBranch("a", "main"), newBranch("a", "origin/main"), "main"},
		"a tracking branch":           {worktree("a", "origin/main"), worktree("a", "origin/main"), ""},
		"a branch that tracks none":   {worktree("a", "local"), worktree("a", "local"), ""},
		"the branch of the folder":    {worktree("a", ""), worktree("a", ""), ""},
		"a mode without a new branch": {&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: "main"}}, &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: "main"}}, ""},
		"no Git mode":                 {nil, nil, ""},
	} {
		launch := &leapmuxv1.AgentLaunch{GitSetup: tc.setup}
		replaced, err := UseTrackedBase(launch, tracked)
		require.NoError(t, err)
		assert.Equal(t, tc.replaced, replaced, name)
		assert.True(t, proto.Equal(&leapmuxv1.AgentLaunch{GitSetup: tc.want}, launch), name)
	}

	launch := &leapmuxv1.AgentLaunch{GitSetup: worktree("a", "main")}
	broken := errors.New("no repository")
	_, err := UseTrackedBase(launch, func(string) (string, error) { return "", broken })
	require.ErrorIs(t, err, broken)
	assert.Equal(t, "main", launch.GetGitSetup().GetCreateWorktree().GetBaseBranch())

	// The file keeps the name that the person wrote, because only the machine has the repository.
	spec := readSpec(t, "name: x\nagent: {working_dir: /src, worktree: a, base_branch: main}\nevents: [{time: daily 09:00}]\ninstruction: x\n")
	assert.Equal(t, "main", spec.Launch.GetGitSetup().GetCreateWorktree().GetBaseBranch())
}
