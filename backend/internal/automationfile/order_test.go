package automationfile

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestSortFaults(t *testing.T) {
	t.Parallel()
	want := []string{
		"", "name", "agent", "agent.role", "agent.provider", "agent.permissions", "agent.working_dir", "agent.additional_dirs",
		"agent.worktree", "agent.new_branch", "agent.base_branch", "events", "events[0]", "events[0].time", "events[0].zone", "events[0].title",
		"events[2].check", "events[2].shell", "events[2].every", "events[10].random_delay", "only_if", "only_if_shell", "instruction", "stop_after",
	}
	faults := make([]Fault, len(want))
	for i, field := range want {
		faults[i] = Fault{Field: field}
	}
	random := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		random.Shuffle(len(faults), func(i, j int) { faults[i], faults[j] = faults[j], faults[i] })
		SortFaults(faults)
		got := make([]string, len(faults))
		for i := range faults {
			got[i] = faults[i].Field
		}
		require.Equal(t, want, got)
	}
}

// Two faults of one field keep their order.
func TestSortFaults_IsStable(t *testing.T) {
	t.Parallel()
	faults := []Fault{{Field: "name", Text: "b"}, {Field: "name", Text: "a"}, {Field: "", Text: "first"}}
	SortFaults(faults)
	assert.Equal(t, []Fault{{Field: "", Text: "first"}, {Field: "name", Text: "b"}, {Field: "name", Text: "a"}}, faults)
}

// Each field that Check can give is a key of the file, so it has a place in the order.
func TestSortFaults_KnowsEachFieldOfCheck(t *testing.T) {
	t.Parallel()
	faults := Check(&leapmuxv1.AutomationSpec{
		Name: " ", RunLimitMs: 1, OnlyIf: &leapmuxv1.AutomationCondition{Shell: "sh"},
		Launch: &leapmuxv1.AgentLaunch{
			GitSetup:         &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: "a..b"}}},
			PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, Options: map[string]string{"permissionMode": "plan"},
		},
		Events: []*leapmuxv1.AutomationEvent{
			{Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{Expression: "x", TimeZone: "x", RandomDelaySeconds: 1}}},
			{Kind: &leapmuxv1.AutomationEvent_Check{Check: &leapmuxv1.AutomationCheck{}}}, {},
		},
	})
	require.Len(t, faults, 13)
	for _, fault := range faults {
		assert.False(t, slices.Contains(placeOf(fault.Field), -1), fault.Field)
	}
	assert.False(t, slices.Contains(placeOf("agent.role"), -1))
}

func TestCheckTime(t *testing.T) {
	t.Parallel()
	assert.Empty(t, CheckTime(&leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "Asia/Seoul", RandomDelaySeconds: 60}))
	assert.Empty(t, CheckTime(&leapmuxv1.AutomationSchedule{Expression: "daily 09:00"}), "the zone of the machine")
	faults := CheckTime(&leapmuxv1.AutomationSchedule{Expression: "sometimes", TimeZone: "Mars/Base", RandomDelaySeconds: 61})
	fields := []string{}
	for _, fault := range faults {
		fields = append(fields, fault.Field)
		assert.NotEmpty(t, fault.Text)
	}
	assert.Equal(t, []string{"zone", "time", "random_delay"}, fields)
}
