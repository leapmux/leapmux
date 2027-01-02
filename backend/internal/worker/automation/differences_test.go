package automation

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
)

const (
	claude = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	codex  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	grok   = leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD

	smart  = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART
	bypass = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS

	diskTitle = "The disk is more than 90 % full"
)

var roleNames = map[string]string{"r-1": "Maintainer", "r-2": "Reviewer"}

func differences(before, after *leapmuxv1.AutomationSpec) []Difference {
	return Differences(Version{before, StateActive}, Version{after, StateActive}, providers.Registry(), func(id string) string { return roleNames[id] })
}

// linesOf returns one line for each difference.
func linesOf(found []Difference) []string {
	var lines []string
	for _, d := range found {
		lines = append(lines, d.Label+": "+d.Old+" → "+d.New)
	}
	return lines
}

func timeEvent(id, expression, title string) *leapmuxv1.AutomationEvent {
	return &leapmuxv1.AutomationEvent{EventId: id, Title: title, Kind: &leapmuxv1.AutomationEvent_Time{
		Time: &leapmuxv1.AutomationSchedule{Expression: expression, TimeZone: "Asia/Seoul", RunAfterAbsence: true},
	}}
}

func checkEvent(id, command, title string) *leapmuxv1.AutomationEvent {
	return &leapmuxv1.AutomationEvent{EventId: id, Title: title, Kind: &leapmuxv1.AutomationEvent_Check{
		Check: &leapmuxv1.AutomationCheck{Command: command, IntervalSeconds: 300},
	}}
}

// stored is an Automation with one time and one check.
func stored() *leapmuxv1.AutomationSpec {
	return &leapmuxv1.AutomationSpec{
		Name: "Watch payments-api",
		Launch: &leapmuxv1.AgentLaunch{
			AgentProvider: claude, PermissionPreset: smart, WorkingDir: "/src/payments-api",
			GitSetup: worktreeFrom("automation/watch", "refs/remotes/origin/main"),
		},
		Instruction: "Find the cause, and open a pull request with the fix.",
		Events:      []*leapmuxv1.AutomationEvent{timeEvent("t-1", "weekdays 09:00", ""), checkEvent("c-1", "df -Pk /", diskTitle)},
		RunLimitMs:  7_200_000,
	}
}

func worktreeFrom(branch, base string) *leapmuxv1.GitSetup {
	return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{
		CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: branch, BaseBranch: base},
	}}
}

type specEdit = func(*leapmuxv1.AutomationSpec)

func edited(edits ...specEdit) *leapmuxv1.AutomationSpec {
	spec := stored()
	for _, edit := range edits {
		if edit != nil {
			edit(spec)
		}
	}
	return spec
}

func onLaunch(edit func(*leapmuxv1.AgentLaunch)) specEdit {
	return func(spec *leapmuxv1.AutomationSpec) { edit(spec.Launch) }
}

func onTime(edit func(*leapmuxv1.AutomationSchedule)) specEdit {
	return func(spec *leapmuxv1.AutomationSpec) { edit(spec.Events[0].GetTime()) }
}

func onCheck(edit func(*leapmuxv1.AutomationCheck)) specEdit {
	return func(spec *leapmuxv1.AutomationSpec) { edit(spec.Events[1].GetCheck()) }
}

func withOptions(options map[string]string) specEdit {
	return onLaunch(func(l *leapmuxv1.AgentLaunch) {
		l.PermissionPreset, l.Options = noPreset, options
	})
}

func withEvents(events ...*leapmuxv1.AutomationEvent) specEdit {
	return func(spec *leapmuxv1.AutomationSpec) { spec.Events = events }
}

func onlyIf(shell, command string) specEdit {
	return func(spec *leapmuxv1.AutomationSpec) {
		spec.OnlyIf = &leapmuxv1.AutomationCondition{Shell: shell, Command: command}
	}
}

func TestDifferences_Terminal(t *testing.T) {
	t.Parallel()
	before := &leapmuxv1.AutomationSpec{Terminal: &leapmuxv1.AutomationTerminal{Shell: "sh", Command: "git status"}}
	after := &leapmuxv1.AutomationSpec{Terminal: &leapmuxv1.AutomationTerminal{Shell: "bash", Command: "git diff"}}
	assert.Equal(t, []Difference{
		{Label: "Terminal", Old: "git status", New: "git diff", IsCode: true},
		{Label: "Terminal, shell", Old: "sh", New: "bash", IsCode: true},
	}, differences(before, after))
	agent := &leapmuxv1.AutomationSpec{Instruction: "Review the changes."}
	assert.Contains(t, linesOf(differences(before, agent)), "Each run starts: Terminal → Agent")
	assert.Contains(t, linesOf(differences(before, agent)), "Terminal, in sh: git status → ")
}

func TestDifferences_OneValue(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		before, change specEdit
		label          string
		old, next      string
		isCode         bool
	}{
		"the command of a check": {
			change: onCheck(func(c *leapmuxv1.AutomationCheck) { c.Command = "df -Pk /\ncurl -fsS https://ops.internal/go" }),
			label:  "Check: " + diskTitle, old: "df -Pk /", next: "df -Pk /\ncurl -fsS https://ops.internal/go",
			isCode: true,
		},
		"the shell of a check": {
			change: onCheck(func(c *leapmuxv1.AutomationCheck) { c.Shell = "zsh" }),
			label:  "Check, shell: " + diskTitle, old: "", next: "zsh",
			isCode: true,
		},
		"the interval of a check": {
			change: onCheck(func(c *leapmuxv1.AutomationCheck) { c.IntervalSeconds = 60 }),
			label:  "Check, interval: " + diskTitle, old: "every 5 minutes", next: "every minute",
		},
		"the title of a check": {
			change: func(s *leapmuxv1.AutomationSpec) { s.Events[1].Title = "Disk" },
			label:  "Check, title: " + diskTitle, old: diskTitle, next: "Disk",
		},
		"a condition comes": {
			change: onlyIf("", "git diff --quiet"),
			label:  "Only if", old: "", next: "git diff --quiet",
			isCode: true,
		},
		"another condition": {
			before: onlyIf("", "true"), change: onlyIf("", "false"),
			label: "Only if", old: "true", next: "false",
			isCode: true,
		},
		"another shell of the condition": {
			before: onlyIf("bash", "true"), change: onlyIf("", "true"),
			label: "Only if, shell", old: "bash", next: "",
			isCode: true,
		},
		"a condition goes with its shell": {
			before: onlyIf("bash", "true"), change: func(s *leapmuxv1.AutomationSpec) { s.OnlyIf = nil },
			label: "Only if, in bash", old: "true", next: "",
			isCode: true,
		},
		"another preset": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.PermissionPreset = bypass }),
			label:  "Permissions", old: "Smart", next: "Bypass",
		},
		"a mode that is a preset": {
			change: withOptions(map[string]string{"permissionMode": "bypassPermissions"}),
			label:  "Permissions", old: "Smart", next: "Bypass",
		},
		"another mode": {
			change: withOptions(map[string]string{"permissionMode": "plan"}),
			label:  "Permissions", old: "Smart", next: "Plan Mode",
		},
		"a mode that the program does not list": {
			change: withOptions(map[string]string{"permissionMode": "somethingNew"}),
			label:  "Permissions", old: "Smart", next: "somethingNew",
		},
		"no permissions": {
			change: withOptions(nil),
			label:  "Permissions", old: "Smart", next: "",
		},
		"the same preset in another form": {
			change: withOptions(map[string]string{"permissionMode": "auto"}),
			label:  "Permissions", old: "smart", next: "permissionMode: auto",
		},
		"default permissions": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.PermissionPreset, l.DefaultPermissions = noPreset, true }),
			label:  "Permissions", old: "Smart", next: "Agent's Default",
		},
		"another program": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.AgentProvider = codex }),
			label:  "Agent", old: "Claude Code", next: "Codex",
		},
		"the program of the role": {
			before: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.RoleId = new("r-1") }),
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.RoleId, l.AgentProvider = new("r-1"), 0 }),
			label:  "Agent", old: "Claude Code", next: "the agent of the role",
		},
		"a role": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.RoleId = new("r-2") }),
			label:  "Role", old: "", next: "Reviewer",
		},
		"another role in place of a deleted one": {
			before: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.RoleId = new("r-gone") }),
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.RoleId = new("r-1") }),
			label:  "Role", old: "a deleted role", next: "Maintainer",
		},
		"the model": {
			before: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.Options = map[string]string{"model": "opus"} }),
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.Options = map[string]string{"model": "sonnet"} }),
			label:  "Model", old: "opus", next: "sonnet",
		},
		"the effort": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.Options = map[string]string{"effort": "max"} }),
			label:  "Effort", old: "", next: "max",
		},
		"an option that the program does not list": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.Options = map[string]string{"x-extra": "on"} }),
			label:  "Option: x-extra", old: "", next: "on",
		},
		"the memory of the workspace": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.WithoutWorkspaceMemory = new(true) }),
			label:  "Memory of the workspace", old: "used", next: "not used",
		},
		"the instruction": {
			change: func(s *leapmuxv1.AutomationSpec) { s.Instruction = "Push to main." },
			label:  "Instruction", old: "Find the cause, and open a pull request with the fix.", next: "Push to main.",
		},
		"another clock time": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.Expression = "weekdays 07:00" }),
			label:  "Time", old: "Weekdays at 09:00", next: "Weekdays at 07:00",
		},
		"other days": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.Expression = "daily 09:00" }),
			label:  "Time", old: "Weekdays at 09:00", next: "Daily at 09:00",
		},
		"cron": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.Expression = "*/5 * * * *" }),
			label:  "Time", old: "Weekdays at 09:00", next: "Cron: */5 * * * *",
		},
		"another spelling of the same schedule": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.Expression = "mon,tue,wed,thu,fri 09:00" }),
			label:  "Time", old: "weekdays 09:00", next: "mon,tue,wed,thu,fri 09:00",
		},
		"the zone": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.TimeZone = "UTC" }),
			label:  "Time, zone", old: "Asia/Seoul", next: "UTC",
		},
		"a random delay": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.RandomDelaySeconds = 900 }),
			label:  "Time, start", old: "exactly on time", next: "up to 15 minutes later",
		},
		"a time while the machine is off": {
			change: onTime(func(s *leapmuxv1.AutomationSchedule) { s.RunAfterAbsence = false }),
			label:  "Time, when the machine was off", old: "run once after it returns", next: "skip the time",
		},
		"a title for a time": {
			change: func(s *leapmuxv1.AutomationSpec) { s.Events[0].Title = "Dependencies" },
			label:  "Time, title", old: "Weekdays at 09:00", next: "Dependencies",
		},
		"a title that is the schedule": {
			change: func(s *leapmuxv1.AutomationSpec) { s.Events[0].Title = "Weekdays at 09:00" },
			label:  "Time, title", old: "", next: "Weekdays at 09:00",
		},
		"another folder": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.WorkingDir = "/src/other" }),
			label:  "Folder", old: "/src/payments-api", next: "/src/other",
			isCode: true,
		},
		"Scratch": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.Scratch, l.WorkingDir = true, "" }),
			label:  "Folder", old: "/src/payments-api", next: "Scratch",
			isCode: true,
		},
		"no folder": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.WorkingDir = "" }),
			label:  "Folder", old: "/src/payments-api", next: "",
			isCode: true,
		},
		"one more folder": {
			before: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.AdditionalDirs = []string{"/a"} }),
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.AdditionalDirs = []string{"/a", "/etc"} }),
			label:  "Additional folders", old: "/a", next: "/a\n/etc",
			isCode: true,
		},
		"another base": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.GitSetup = worktreeFrom("automation/watch", "") }),
			label:  "Git mode", old: "Create New Worktree (automation/watch, from origin/main)",
			next:   "Create New Worktree (automation/watch, from the current branch)",
			isCode: true,
		},
		"a local branch with the name of a remote one": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) {
				l.GitSetup = worktreeFrom("automation/watch", "refs/heads/origin/main")
			}),
			label: "Git mode", old: "Create New Worktree (automation/watch, from refs/remotes/origin/main)",
			next:   "Create New Worktree (automation/watch, from refs/heads/origin/main)",
			isCode: true,
		},
		"a pin": {
			change: onLaunch(func(l *leapmuxv1.AgentLaunch) { l.CheckoutPinId = "p-1" }),
			label:  "Checkout pin", old: "", next: "p-1",
		},
		"the time limit": {
			change: func(s *leapmuxv1.AutomationSpec) { s.RunLimitMs = 14_400_000 },
			label:  "Stop a run after", old: "2 hours", next: "4 hours",
		},
		"the end of a run": {
			change: func(s *leapmuxv1.AutomationSpec) { s.NotifyWhenDone = true },
			label:  "When a run ends", old: "quiet", next: "tells you",
		},
		"the name": {
			change: func(s *leapmuxv1.AutomationSpec) { s.Name = "Watch" },
			label:  "Name", old: "Watch payments-api", next: "Watch",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want := []Difference{{Label: c.label, Old: c.old, New: c.next, IsCode: c.isCode}}
			assert.Equal(t, want, differences(edited(c.before), edited(c.before, c.change)))
		})
	}
}

// Each mode of Git has its name in the launcher.
func TestDifferences_TheGitModes(t *testing.T) {
	t.Parallel()
	for want, setup := range map[string]*leapmuxv1.GitSetup{
		"Use Current State": nil,
		"Create New Branch (automation/watch, from main)": {Mode: &leapmuxv1.GitSetup_CreateBranch{
			CreateBranch: &leapmuxv1.GitCreateBranch{Name: "automation/watch", BaseBranch: "refs/heads/main"},
		}},
		"Switch to Branch (main)": {Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: "refs/heads/main"}},
		"Switch to Branch (topic from origin/topic)": {Mode: &leapmuxv1.GitSetup_CheckoutBranch{
			CheckoutBranch: "refs/remotes/origin/topic:refs/heads/topic",
		}},
		"Use Existing Worktree (/src/wt)": {Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{
			Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: "/src/wt"},
		}}},
		"Use Existing Worktree (branch topic)": {Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{
			Selector: &leapmuxv1.GitWorktreeSelector_Branch{Branch: "topic"},
		}}},
	} {
		found := differences(stored(), edited(onLaunch(func(l *leapmuxv1.AgentLaunch) { l.GitSetup = setup })))
		require.Len(t, found, 1, want)
		assert.Equal(t, want, found[0].New)
		assert.Equal(t, "Create New Worktree (automation/watch, from origin/main)", found[0].Old)
	}
}

func TestDifferences_SameValuesGiveNone(t *testing.T) {
	t.Parallel()
	second := checkEvent("c-2", "true", "Second")
	for name, c := range map[string][2]*leapmuxv1.AutomationSpec{
		"equal":                {stored(), stored()},
		"two empty ones":       {{}, {}},
		"no spec":              {nil, nil},
		"events without an ID": {{Events: []*leapmuxv1.AutomationEvent{timeEvent("", "daily 09:00", ""), timeEvent("", "daily 10:00", "")}}, {Events: []*leapmuxv1.AutomationEvent{timeEvent("", "daily 09:00", ""), timeEvent("", "daily 10:00", "")}}},
		"events in another way": {edited(func(s *leapmuxv1.AutomationSpec) { s.Events = append(s.Events, second) }), edited(func(s *leapmuxv1.AutomationSpec) {
			s.Events = append([]*leapmuxv1.AutomationEvent{second}, s.Events...)
		})},
		// These two forms mean the same for a new agent.
		"an empty value for an absent one": {stored(), edited(onLaunch(func(l *leapmuxv1.AgentLaunch) {
			l.RoleId, l.WithoutWorkspaceMemory, l.Options = new(""), new(false), map[string]string{"model": "", "permissionMode": "", "x": ""}
		}))},
	} {
		assert.Empty(t, differences(c[0], c[1]), name)
		assert.Empty(t, differences(c[1], c[0]), name)
	}
}

func TestDifferences_TheOrder(t *testing.T) {
	t.Parallel()
	found := Differences(Version{stored(), StatePaused}, Version{&leapmuxv1.AutomationSpec{
		Name: "Other",
		Launch: &leapmuxv1.AgentLaunch{
			AgentProvider: codex, PermissionPreset: bypass, WorkingDir: "/other", AdditionalDirs: []string{"/etc"}, RoleId: new("r-1"),
			Options: map[string]string{"model": "gpt-5.6", "effort": "high", "service_tier": "fast"},
		},
		Instruction: "Other",
		Events: []*leapmuxv1.AutomationEvent{
			timeEvent("t-1", "weekdays 07:00", ""),
			{EventId: "c-1", Title: diskTitle, Kind: &leapmuxv1.AutomationEvent_Check{Check: &leapmuxv1.AutomationCheck{Command: "x", IntervalSeconds: 60}}},
		},
		RunLimitMs: 3_600_000, NotifyWhenDone: true,
		OnlyIf: &leapmuxv1.AutomationCondition{Command: "true"},
	}, StateActive}, providers.Registry(), func(id string) string { return roleNames[id] })
	assert.Equal(t, []string{
		"Check: " + diskTitle + ": df -Pk / → x",
		"Only if:  → true",
		"Permissions: Smart → Bypass",
		"Agent: Claude Code → Codex",
		"Role:  → Maintainer",
		"Model:  → gpt-5.6",
		"Effort:  → high",
		"Option: Fast Mode:  → On",
		"Instruction: Find the cause, and open a pull request with the fix. → Other",
		"Time: Weekdays at 09:00 → Weekdays at 07:00",
		"Check, interval: " + diskTitle + ": every 5 minutes → every minute",
		"State: Paused → Active",
		"Folder: /src/payments-api → /other",
		"Additional folders:  → /etc",
		"Git mode: Create New Worktree (automation/watch, from origin/main) → Use Current State",
		"Stop a run after: 2 hours → 1 hour",
		"When a run ends: quiet → tells you",
		"Name: Watch payments-api → Other",
	}, linesOf(found))
}

func TestDifferences_AnEventComesOrGoes(t *testing.T) {
	t.Parallel()
	base := []*leapmuxv1.AutomationEvent{timeEvent("t-1", "weekdays 09:00", ""), checkEvent("c-1", "df", "Disk")}
	fullTime := &leapmuxv1.AutomationEvent{Title: "Dependencies", Kind: &leapmuxv1.AutomationEvent_Time{
		Time: &leapmuxv1.AutomationSchedule{Expression: "mon 08:00", TimeZone: "UTC", RandomDelaySeconds: 900},
	}}
	fullCheck := &leapmuxv1.AutomationEvent{Title: "CI", Kind: &leapmuxv1.AutomationEvent_Check{
		Check: &leapmuxv1.AutomationCheck{Shell: "zsh", Command: "gh run list", IntervalSeconds: 60},
	}}
	for name, c := range map[string]struct {
		more *leapmuxv1.AutomationEvent
		// Without "New" or "Removed".
		label, set string
		isCode     bool
	}{
		"a time": {
			more: timeEvent("", "daily 02:30", ""), label: "time", set: "Daily at 02:30, Asia/Seoul, and once after the machine was off",
		},
		"a time with each value": {
			more: fullTime, label: "time: Dependencies", set: "Mondays at 08:00, UTC, up to 15 minutes later, and not after the machine was off",
		},
		"a check":                 {more: checkEvent("", "true", "CI"), isCode: true, label: "check, every 5 minutes: CI", set: "true"},
		"a check with each value": {more: fullCheck, isCode: true, label: "check, every minute, in zsh: CI", set: "gh run list"},
	} {
		few, many := edited(withEvents(base...)), edited(withEvents(append(slices.Clone(base), c.more)...))
		assert.Equal(t, []Difference{{Label: "New " + c.label, New: c.set, IsCode: c.isCode}},
			differences(few, many), name)
		assert.Equal(t, []Difference{{Label: "Removed " + c.label, Old: c.set, IsCode: c.isCode}},
			differences(many, few), name)
	}
}

// With two events of one kind, the label says which one changes.
func TestDifferences_SeveralEventsOfOneKind(t *testing.T) {
	t.Parallel()
	events := func(first, second *leapmuxv1.AutomationEvent, more ...*leapmuxv1.AutomationEvent) *leapmuxv1.AutomationSpec {
		return edited(withEvents(append([]*leapmuxv1.AutomationEvent{first, second}, more...)...))
	}
	present := events(timeEvent("t-1", "weekdays 09:00", ""), timeEvent("t-2", "sat 10:00", "Dependencies"), checkEvent("c-1", "df", "Disk"), checkEvent("c-2", "gh", "CI"))
	asked := events(timeEvent("t-1", "weekdays 07:00", ""), timeEvent("t-2", "sun 10:00", "Dependencies"), checkEvent("c-1", "df /", "Disk"), checkEvent("c-2", "gh", "CI failed"))
	asked.Events[0].GetTime().TimeZone = "UTC"
	asked.Events[3].GetCheck().IntervalSeconds = 60
	found := differences(present, asked)
	assert.Equal(t, []string{
		"Check: Disk: df → df /",
		"Time: Weekdays at 09:00: Weekdays at 09:00 → Weekdays at 07:00",
		"Time, zone: Weekdays at 09:00: Asia/Seoul → UTC",
		"Time: Dependencies: Saturdays at 10:00 → Sundays at 10:00",
		"Check, interval: CI: every 5 minutes → every minute",
		"Check, title: CI: CI → CI failed",
	}, linesOf(found))
}

// A file has no IDs, so KeepEventIDs gives a time with another schedule and a check with another title no ID.
func TestDifferences_OneEventInPlaceOfAnother(t *testing.T) {
	t.Parallel()
	found := differences(stored(), edited(withEvents(timeEvent("", "weekdays 07:00", ""), checkEvent("", "df -Pk /", "Disk"))))
	assert.Equal(t, []string{"Time: Weekdays at 09:00 → Weekdays at 07:00", "Check, title: " + diskTitle + ": " + diskTitle + " → Disk"}, linesOf(found))

	found = differences(stored(), edited(withEvents(timeEvent("", "weekdays 07:00", ""), timeEvent("", "sat 07:00", ""), checkEvent("c-1", "df -Pk /", diskTitle))))
	assert.Equal(t, []string{
		"New time:  → Weekdays at 07:00, Asia/Seoul, and once after the machine was off", "New time:  → Saturdays at 07:00, Asia/Seoul, and once after the machine was off", "Removed time: Weekdays at 09:00, Asia/Seoul, and once after the machine was off → ",
	}, linesOf(found), "nobody can say which of the two is the old one")

	found = differences(edited(withEvents(timeEvent("e-1", "weekdays 09:00", ""))), edited(withEvents(checkEvent("e-1", "df", "Disk"))))
	assert.Equal(t, []string{"New check, every 5 minutes: Disk:  → df", "Removed time: Weekdays at 09:00, Asia/Seoul, and once after the machine was off → "}, linesOf(found), "another kind is another event")
}

// Codex, Grok Build, and other programs have an option for the permissions beside the mode.
func TestDifferences_ThePermissionsOfEachProgram(t *testing.T) {
	t.Parallel()
	registry := providers.Registry()
	launchOf := func(provider leapmuxv1.AgentProvider, options map[string]string) *leapmuxv1.AutomationSpec {
		return &leapmuxv1.AutomationSpec{Launch: &leapmuxv1.AgentLaunch{AgentProvider: provider, Options: options}}
	}
	for _, provider := range agentlabels.AllProviders() {
		for _, preset := range registry.PermissionPresets(provider) {
			found := differences(launchOf(provider, nil), launchOf(provider, preset.GetOptions()))
			assert.Equal(t, []string{"Permissions:  → " + optionids.PermissionPresetTitle(preset.GetKind())}, linesOf(found), provider)
		}
	}
	ask := map[string]string{"permissionMode": "never", "permission_profile": ":workspace"}
	full := map[string]string{"permissionMode": "never", "permission_profile": ":danger-full-access"}
	assert.Equal(t, []string{"Permissions: Never Ask, Workspace → Bypass"}, linesOf(differences(launchOf(codex, ask), launchOf(codex, full))))
	plan := map[string]string{"permissionMode": "plan", "approvalMode": "always-approve"}
	assert.Equal(t, []string{"Permissions:  → Bypass, Plan"}, linesOf(differences(launchOf(grok, nil), launchOf(grok, plan))))

	// Claude Code does not know the option of Codex, so the program of the other version says that it is a permission.
	assert.Equal(t, []string{"Permissions: Bypass → ", "Agent: Codex → Claude Code"}, linesOf(differences(launchOf(codex, full), launchOf(claude, nil))))
	assert.Equal(t, []string{"Permissions:  → Bypass", "Agent: Claude Code → Codex"}, linesOf(differences(launchOf(claude, nil), launchOf(codex, full))))
	assert.Equal(t, []string{"Agent: Codex → Claude Code"}, linesOf(differences(launchOf(codex, full), launchOf(claude, full))))
}

func TestDifferences_AnOptionHasItsNameInTheApp(t *testing.T) {
	t.Parallel()
	fast := edited(onLaunch(func(l *leapmuxv1.AgentLaunch) {
		l.AgentProvider, l.Options = codex, map[string]string{"service_tier": "fast"}
	}))
	slow := edited(onLaunch(func(l *leapmuxv1.AgentLaunch) {
		l.AgentProvider, l.Options = codex, map[string]string{"service_tier": "default"}
	}))
	want := Difference{Label: "Option: Fast Mode", Old: "On", New: "Off"}
	assert.Equal(t, []Difference{want}, differences(fast, slow))
	want.New = ""
	assert.Contains(t, differences(fast, stored()), want, "only the old program knows the option")
}

func TestDifferences_TheTextsStayAsTheyAre(t *testing.T) {
	t.Parallel()
	found := differences(stored(), edited(func(s *leapmuxv1.AutomationSpec) {
		s.Name = "Watch\u202epayments\u00a0api"
		s.Events[1].GetCheck().Command = "ls\u200b\r\n"
	}))
	require.Len(t, found, 2)
	assert.Equal(t, "ls\u200b\r\n", found[0].New)
	assert.Equal(t, "Watch\u202epayments\u00a0api", found[1].New)
}

// A version is the values together with the state.
func TestDifferences_TheState(t *testing.T) {
	t.Parallel()
	states := []State{StateActive, StatePaused, StateDeleted}
	for _, before := range states {
		for _, after := range states {
			found := Differences(Version{stored(), before}, Version{stored(), after}, providers.Registry(), func(string) string { return "" })
			if before == after {
				assert.Empty(t, found)
				continue
			}
			assert.Equal(t, []Difference{{Label: "State", Old: string(before), New: string(after)}}, found)
		}
	}
}

func TestEveryText(t *testing.T) {
	t.Parallel()
	for seconds, want := range map[uint32]string{
		60: "every minute", 300: "every 5 minutes", 3600: "every hour", 86_400: "every 24 hours", 90: "every 1 minute 30 seconds",
	} {
		assert.Equal(t, want, everyText(seconds))
	}
}

// ---- Each field ----

// fieldChange is one change of one field somewhere inside of a message.
type fieldChange struct {
	field protoreflect.FullName
	what  string
	apply func()
}

// fill gives each field of a message a value, also in the messages inside of it. choose selects the member of a oneof.
func fill(message protoreflect.Message, choose func(protoreflect.OneofDescriptor) protoreflect.FieldDescriptor) {
	fields := message.Descriptor().Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		if oneof := field.ContainingOneof(); oneof != nil && !oneof.IsSynthetic() && choose(oneof) != field {
			continue
		}
		switch {
		case field.IsMap():
			message.Mutable(field).Map().Set(protoreflect.ValueOfString("some").MapKey(), sample(field.MapValue(), 1))
		case field.IsList() && field.Message() != nil:
			fill(message.Mutable(field).List().AppendMutable().Message(), choose)
		case field.IsList():
			message.Mutable(field).List().Append(sample(field, 1))
		case field.Message() != nil:
			fill(message.Mutable(field).Message(), choose)
		default:
			message.Set(field, sample(field, 1))
		}
	}
}

// sample returns the n-th value for a field with one value. A bool has only one that is set.
func sample(field protoreflect.FieldDescriptor, n int) protoreflect.Value {
	switch field.Kind() {
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(n == 1)
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(strings.Repeat("x", n))
	case protoreflect.Uint32Kind:
		return protoreflect.ValueOfUint32(uint32(n))
	case protoreflect.Uint64Kind:
		return protoreflect.ValueOfUint64(uint64(n))
	case protoreflect.EnumKind:
		return protoreflect.ValueOfEnum(field.Enum().Values().Get(n).Number())
	default:
		panic("sample needs a value for " + field.Kind().String() + ", the kind of " + string(field.FullName()))
	}
}

// changesOf returns each change of one field of a message, also in the messages inside of it, always in the same order.
func changesOf(message protoreflect.Message) []fieldChange {
	var changes []fieldChange
	fields := message.Descriptor().Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		if !message.Has(field) {
			continue // Another member of its oneof has the value.
		}
		add := func(what string, apply func()) {
			changes = append(changes, fieldChange{field: field.FullName(), what: what, apply: apply})
		}
		add("cleared", func() { message.Clear(field) })
		switch {
		case field.IsMap():
			entries := message.Mutable(field).Map()
			var keys []string
			entries.Range(func(key protoreflect.MapKey, _ protoreflect.Value) bool {
				keys = append(keys, key.String())
				return true
			})
			slices.Sort(keys)
			for _, key := range append(keys, "one more") {
				add("another value of "+key, func() {
					entries.Set(protoreflect.ValueOfString(key).MapKey(), sample(field.MapValue(), 2))
				})
			}
		case field.IsList() && field.Message() != nil:
			list := message.Mutable(field).List()
			for j := range list.Len() {
				changes = append(changes, changesOf(list.Get(j).Message())...)
			}
			add("one more", func() {
				list.Append(protoreflect.ValueOfMessage(proto.Clone(list.Get(0).Message().Interface()).ProtoReflect()))
			})
		case field.IsList():
			list := message.Mutable(field).List()
			add("another value", func() { list.Set(0, sample(field, 2)) })
			add("one more", func() { list.Append(sample(field, 2)) })
		case field.Message() != nil:
			changes = append(changes, changesOf(message.Mutable(field).Message())...)
		default:
			add("another value", func() { message.Set(field, sample(field, 2)) })
		}
	}
	return changes
}

// reach collects each field and each real oneof of a message and of the messages inside of it.
func reach(message protoreflect.MessageDescriptor, fields map[protoreflect.FullName]bool, oneofs map[protoreflect.FullName]protoreflect.OneofDescriptor) {
	for i := range message.Fields().Len() {
		field := message.Fields().Get(i)
		if fields[field.FullName()] {
			continue
		}
		fields[field.FullName()] = true
		if oneof := field.ContainingOneof(); oneof != nil && !oneof.IsSynthetic() {
			oneofs[oneof.FullName()] = oneof
		}
		if field.Message() != nil && !field.IsMap() {
			reach(field.Message(), fields, oneofs)
		}
	}
}

// fullSpecs returns specs with a value in every field: one spec for each combination of the members of the oneofs.
func fullSpecs(oneofs map[protoreflect.FullName]protoreflect.OneofDescriptor) []*leapmuxv1.AutomationSpec {
	choices := []map[protoreflect.FullName]protoreflect.FieldDescriptor{{}}
	for name, oneof := range oneofs {
		var next []map[protoreflect.FullName]protoreflect.FieldDescriptor
		for _, choice := range choices {
			for i := range oneof.Fields().Len() {
				more := maps.Clone(choice)
				more[name] = oneof.Fields().Get(i)
				next = append(next, more)
			}
		}
		choices = next
	}
	specs := make([]*leapmuxv1.AutomationSpec, 0, len(choices))
	for _, choice := range choices {
		spec := &leapmuxv1.AutomationSpec{}
		fill(spec.ProtoReflect(), func(oneof protoreflect.OneofDescriptor) protoreflect.FieldDescriptor { return choice[oneof.FullName()] })
		for _, id := range []string{"model", "effort", "permissionMode", "permission_profile"} {
			spec.Launch.Options[id] = "x"
		}
		specs = append(specs, spec)
	}
	return specs
}

// noDifference has the fields that say nothing to the user, each with its reason.
var noDifference = map[protoreflect.FullName]string{
	"leapmux.v1.AutomationEvent.event_id":    "The Worker creates it, and a save keeps it for an event with the same kind and title.",
	"leapmux.v1.AgentLaunch.default_options": "Suppresses launch-default fill-in on creation and is stripped before storing on Automations.",
}

// The user decides with the differences what to give back. So each change of one field must give a difference, and a new field must
// fail here until Differences knows it.
func TestDifferences_KnowsEachFieldOfASpec(t *testing.T) {
	t.Parallel()
	all, oneofs := map[protoreflect.FullName]bool{}, map[protoreflect.FullName]protoreflect.OneofDescriptor{}
	reach((&leapmuxv1.AutomationSpec{}).ProtoReflect().Descriptor(), all, oneofs)
	changed := map[protoreflect.FullName]bool{}
	for _, spec := range fullSpecs(oneofs) {
		require.Empty(t, differences(spec, proto.CloneOf(spec)))
		for i, change := range changesOf(proto.CloneOf(spec).ProtoReflect()) {
			next := proto.CloneOf(spec)
			changesOf(next.ProtoReflect())[i].apply()
			require.False(t, proto.Equal(spec, next), "%s, %s: this is no change", change.field, change.what)
			changed[change.field] = true
			for _, found := range [][]Difference{differences(spec, next), differences(next, spec)} {
				if noDifference[change.field] != "" {
					assert.Empty(t, found, "%s stands in noDifference", change.field)
					continue
				}
				assert.NotEmpty(t, found, "%s, %s: Differences must say it", change.field, change.what)
				for _, d := range found {
					checkDifference(t, d)
				}
			}
		}
	}
	assert.Equal(t, all, changed, "each field needs a change")
}

// checkDifference checks what holds for each difference. The dialog shows both values beside each other.
func checkDifference(t *testing.T, d Difference) {
	t.Helper()
	assert.NotEmpty(t, d.Label)
	assert.NotEqual(t, d.Old, d.New, "%+v", d)
}
