package automationfile

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/util/validate"
)

// faultsOf returns the text of each fault of a file.
func faultsOf(t *testing.T, file string) []string {
	t.Helper()
	read, err := Read([]byte(file))
	require.Error(t, err, file)
	assert.Nil(t, read)
	faults, ok := errors.AsType[Faults](err)
	require.True(t, ok, "%T", err)
	texts := make([]string, len(faults))
	for i, fault := range faults {
		texts[i] = fault.Error()
	}
	assert.Equal(t, strings.Join(texts, "\n"), err.Error())
	return texts
}

// The name of an Automation is the title of its workspace, and SetWorkspaceTitle has this limit.
func TestCheck_ANameFitsAsATitle(t *testing.T) {
	t.Parallel()
	assert.Equal(t, validate.NameByteLimit, contracts.AutomationNameMaxBytes)
}

// The person who wrote the file sees which key or which line is wrong, before anything else happens.
func TestRead_AFileWithAnotherForm(t *testing.T) {
	t.Parallel()
	const start, end = "name: x\ninstruction: x\n", "events:\n  - time: daily 09:00\n"
	for name, tc := range map[string]struct{ file, want string }{
		"nothing":                       {"", "the file is empty"},
		"only comments":                 {"# later\n", "the file is empty"},
		"a second document":             {start + end + "---\nname: y\n", "line 5: the file has a second document. Put everything into one document"},
		"a value twice":                 {start + end + "name: y\n", `line 5: mapping key "name" already defined at line 1`},
		"an unknown key":                {start + end + "title: y\n", `line 5: the file has no key "title"`},
		"text from strangers":           {start + end + "strangers: no\n", `line 5: the file has no key "strangers"`},
		"the limits of before":          {start + end + "limits: {per-hour: 3}\n", `line 5: the file has no key "limits"`},
		"other programs":                {start + "events:\n  - programs: [x]\n", `line 4: events[0] has no key "programs"`},
		"the result of a check":         {start + "events:\n  - check: x\n    title: x\n    result: exit-code\n", `line 6: a check has no key "result"`},
		"the key of a check":            {start + "events:\n  - check: x\n    title: x\n    key: x\n", `line 6: a check has no key "key"`},
		"an interval of a time":         {start + end + "    every: 5m\n", `line 5: a time has no key "every"`},
		"a zone of a check":             {start + "events:\n  - check: x\n    title: x\n    zone: UTC\n", `line 6: a check has no key "zone"`},
		"a pin":                         {start + "agent:\n  pinned: true\n" + end, `line 4: agent has no key "pinned"`},
		"a key of a tab":                {start + "agent:\n  title: x\n" + end, `line 4: agent has no key "title"`},
		"an agent that is a text":       {start + "agent: claude\n" + end, "line 3: agent must be an object with keys"},
		"an event that is a text":       {start + "events:\n  - daily 09:00\n", "line 4: events[0] must be an object with keys"},
		"events that are no list":       {start + "events:\n  time: daily 09:00\n", "line 4: events must be a list"},
		"a name without a value":        {"name:\n" + end, "line 1: name must be a text"},
		"a condition that is a list":    {start + "only_if: [x]\n" + end, "line 3: only_if must be a text"},
		"a switch that is a text":       {start + "notify_when_done: maybe\n" + end, "line 3: notify_when_done must be true or false"},
		"a folder that YAML reads as ~": {start + "agent:\n  working_dir: ~\n" + end, "line 4: working_dir must be a path. Put a path such as ~ or 42 in quotes"},
		"a schedule without quotes":     {start + "events:\n  - time: */5 * * * *\n", "line 4: a text that starts with * or & needs quotes, such as '*/5 * * * *'"},
		"a command that YAML turns around": {start + "events:\n  - check: ! pgrep nginx\n    title: x\n",
			"line 4: a text that starts with ! needs quotes"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{tc.want}, faultsOf(t, tc.file))
		})
	}
	_, err := Read(nil)
	assert.ErrorIs(t, err, yamlfile.ErrEmpty)
}

func TestRead_SaysTheLineOfEachWrongValue(t *testing.T) {
	t.Parallel()
	const (
		valid = "name: x\ninstruction: x\nevents:\n  - time: daily 09:00\n"
		check = "name: x\ninstruction: x\nevents:\n  - check: x\n    title: Disk\n"
		agent = valid + "agent:\n"
	)
	for name, tc := range map[string]struct {
		file string
		want []string
	}{
		"an empty object": {"{}", []string{
			"An Automation needs a name.", "An Automation needs at least one event.", "An Automation needs an instruction.",
		}},
		"an empty name":                {"name: ' '\ninstruction: x\nevents: [{time: daily 09:00}]\n", []string{"line 1: An Automation needs a name."}},
		"a name with two lines":        {"name: |\n  x\ninstruction: x\nevents: [{time: daily 09:00}]\n", []string{"line 1: The name must not have a line break, a control character, or a space at its start or its end."}},
		"a name with a space":          {"name: ' x'\ninstruction: x\nevents: [{time: daily 09:00}]\n", []string{"line 1: The name must not have a line break, a control character, or a space at its start or its end."}},
		"an empty instruction":         {"name: x\nevents: [{time: daily 09:00}]\ninstruction: ''\n", []string{"line 3: An Automation needs an instruction."}},
		"an empty list of events":      {"name: x\ninstruction: x\nevents: []\n", []string{"line 3: An Automation needs at least one event."}},
		"events without a value":       {"name: x\ninstruction: x\nevents:\n", []string{"line 3: An Automation needs at least one event."}},
		"21 events":                    {"name: x\ninstruction: x\nevents:\n" + strings.Repeat("  - {time: daily 09:00, title: x}\n", 20) + "  - time: daily 09:00\n", manyTitles()},
		"an event of no kind":          {"name: x\ninstruction: x\nevents:\n  - title: x\n", []string{"line 4: An event needs a time, a check, or a webhook."}},
		"an event of two kinds":        {valid + "    check: x\n", []string{"line 5: An event has a time or a check, and not both. Write two events."}},
		"an empty time":                {"name: x\ninstruction: x\nevents:\n  - time: ''\n", []string{`line 4: a schedule has the days and a time, such as "weekdays 09:00", or the five fields of cron`}},
		"a wrong time":                 {"name: x\ninstruction: x\nevents:\n  - time: monday 09:00\n", []string{`line 4: "monday" is not a day: use daily, weekdays, or a list such as mon,thu`}},
		"a wrong zone":                 {valid + "    zone: Seoul\n", []string{`line 5: "Seoul" is not a time zone: use a name such as Asia/Seoul`}},
		"an empty zone":                {valid + "    zone: ''\n", []string{"line 5: zone is empty"}},
		"a wrong word for missed":      {valid + "    missed: never\n", []string{`line 5: missed is "never". Use run-once or skip.`}},
		"missed without a word":        {valid + "    missed: ' '\n", []string{"line 5: missed is empty"}},
		"a random delay with seconds":  {valid + "    random_delay: 90s\n", []string{"line 5: The random delay is 1 minute 30 seconds. Use whole minutes."}},
		"a random delay without unit":  {valid + "    random_delay: 15\n", []string{"line 5: The random delay is 15 seconds. Use whole minutes."}},
		"a long random delay":          {valid + "    random_delay: 61m\n", []string{"line 5: The random delay is 1 hour 1 minute. Use 0 minutes to 1 hour."}},
		"a random delay below 0":       {valid + "    random_delay: -5m\n", []string{"line 5: The random delay is -5 minutes. Use 0 minutes to 1 hour."}},
		"a random delay of a word":     {valid + "    random_delay: some\n", []string{`line 5: "some" is not a duration. Use a number with a unit, such as 5m or 2h.`}},
		"an empty check":               {"name: x\ninstruction: x\nevents:\n  - check: ' '\n    title: x\n", []string{"line 4: The check has no command."}},
		"a check without a title":      {"name: x\ninstruction: x\nevents:\n  - {time: daily 09:00}\n  - check: x\n", []string{"line 5: A check needs a title that says what the problem is."}},
		"an empty title of a check":    {"name: x\ninstruction: x\nevents:\n  - check: x\n    title: ''\n", []string{"line 5: title is empty"}},
		"a title with a tab":           {"name: x\ninstruction: x\nevents:\n  - check: x\n    title: \"a\\tb\"\n", []string{"line 5: The title must not have a line break, a control character, or a space at its start or its end."}},
		"an empty shell":               {check + "    shell: ''\n", []string{"line 6: shell is empty"}},
		"a short interval":             {check + "    every: 59s\n", []string{"line 6: The interval is 59 seconds. Use 1 minute to 24 hours."}},
		"a long interval":              {check + "    every: 2d\n", []string{"line 6: The interval is 48 hours. Use 1 minute to 24 hours."}},
		"no interval":                  {check + "    every: 0\n", []string{"line 6: The interval is 0 minutes. Use 1 minute to 24 hours."}},
		"an interval below 0":          {check + "    every: -1h\n", []string{"line 6: The interval is -1 hours. Use 1 minute to 24 hours."}},
		"an interval with a fraction":  {check + "    every: 60.5s\n", []string{"line 6: The interval is 1 minute 500 milliseconds. Use whole seconds."}},
		"an interval that is no value": {check + "    every: 5 minutes\n", []string{`line 6: "5 minutes" is not a duration. Use a number with a unit, such as 5m or 2h.`}},
		"an interval above each limit": {check + "    every: 99999999999d\n", []string{`line 6: "99999999999d" is not a duration. Use a number with a unit, such as 5m or 2h.`}},
		"a short time limit":           {valid + "stop_after: 4m\n", []string{"line 5: The time limit is 4 minutes. Use 5 minutes to 24 hours."}},
		"a long time limit":            {valid + "stop_after: 1441m\n", []string{"line 5: The time limit is 24 hours 1 minute. Use 5 minutes to 24 hours."}},
		"a time limit of a word":       {valid + "stop_after: never\n", []string{`line 5: "never" is not a duration. Use a number with a unit, such as 5m or 2h.`}},
		"a shell without a condition":  {valid + "only_if_shell: bash\n", []string{"line 5: The condition has a shell and no command."}},
		"an empty condition":           {valid + "only_if: ''\n", []string{"line 5: The condition has no command."}},
		"an empty shell and no more":   {valid + "only_if: x\nonly_if_shell: ''\n", []string{"line 6: only_if_shell is empty"}},
		"an empty machine":             {valid + "machine: ''\n", []string{"line 5: machine is empty"}},
		"permissions and a mode":       {agent + "  permissions: smart\n  permission_mode: plan\n", []string{"line 7: Choose permissions or a permission mode, and not both."}},
		"permissions and an option":    {agent + "  options: {permissionMode: plan}\n  permissions: smart\n", []string{"line 7: Choose permissions or a permission mode, and not both."}},
		"a prefix without a name":      {agent + "  working_dir: /a\n  worktree: ''\n", []string{"line 7: worktree is empty"}},
		"a prefix with a wrong text":   {agent + "  working_dir: /a\n  worktree: automation/watch..ci\n", []string{"line 7: This gives no valid branch name: it must not contain '..'."}},
		"a prefix of a new branch":     {agent + "  working_dir: /a\n  new_branch: -x\n", []string{"line 7: This gives no valid branch name: it must not start with '-'."}},
		"scratch with a folder":        {agent + "  working_dir: /a\n  scratch: true\n", []string{"line 7: scratch cannot be combined with working_dir"}},
		"a base without a branch":      {agent + "  working_dir: /a\n  base_branch: main\n", []string{"line 7: base_branch needs worktree or new_branch"}},
		"an unknown program":           {agent + "  provider: clippy\n", []string{`line 6: unknown provider "clippy"`}},
		"two checks with one title": {check + "  - {time: daily 09:00, title: Disk}\n  - check: y\n    title: Disk\n",
			[]string{`line 8: Two checks have the title "Disk". Give each one its own title. The other one is at line 5.`}},
		"two times without a title": {valid + "    zone: UTC\n  - time: mon,tue,wed,thu,fri,sat,sun 09:00\n    zone: Asia/Seoul\n",
			[]string{`line 6: Two times have the title "Daily at 09:00". Give each one its own title. The other one is at line 4.`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, faultsOf(t, tc.file), tc.file)
		})
	}
}

// manyTitles are the faults of 21 events, where the first 20 have one title.
func manyTitles() []string {
	want := make([]string, 0, 20)
	for line := 5; line < 24; line++ {
		want = append(want, fmt.Sprintf(`line %d: Two times have the title "x". Give each one its own title. The other one is at line 4.`, line))
	}
	return append(want, "line 24: An Automation has at most 20 events.")
}

// A person repairs a file in one step, so the reader does not stop at the first wrong value.
func TestRead_HasEveryFaultInTheOrderOfTheLines(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{
		"An Automation needs a name.",
		"line 1: The time limit is 1 minute. Use 5 minutes to 24 hours.",
		"line 3: worktree and new_branch exclude each other",
		`line 5: "daily" is not a day: use daily, weekdays, or a list such as mon,thu`,
		`line 6: "Berlin" is not a time zone: use a name such as Asia/Seoul`,
		"line 7: The random delay is 30 seconds. Use whole minutes.",
		"line 8: The check has no command.",
		"line 8: A check needs a title that says what the problem is.",
		"line 9: The interval is 1 second. Use 1 minute to 24 hours.",
		"line 10: The condition has a shell and no command.",
		"line 11: An Automation needs an instruction.",
	}, faultsOf(t, `stop_after: 1m
agent:
  {worktree: a, new_branch: b, permissions: smart, permission_mode: plan}
events:
  - time: daily,mon 09:00
    zone: Berlin
    random_delay: 30s
  - check: ''
    every: 1s
only_if_shell: bash
instruction: ""
`))
}

// The command line prints the place of each fault beside its line.
func TestRead_EachFaultHasItsField(t *testing.T) {
	t.Parallel()
	fieldsOfFile := func(file string) []string {
		_, err := Read([]byte(file))
		faults, ok := errors.AsType[Faults](err)
		require.True(t, ok, file)
		fields := make([]string, len(faults))
		for i, fault := range faults {
			fields[i] = fault.Field
		}
		return fields
	}
	assert.Equal(t, []string{"name", "agent", "events[0].time", "events[0].random_delay", "events[1].check", "events[1].title", "events[1].every", "only_if_shell", "instruction"},
		fieldsOfFile("agent: {worktree: a, new_branch: b}\nevents:\n  - time: daily,mon 09:00\n    random_delay: 30s\n  - check: ''\n    every: 1s\nonly_if_shell: bash\ninstruction: ''\n"))
	assert.Equal(t, []string{""}, fieldsOfFile("name: x\nstrangers: no\n"), "nobody knows what this key means")
}

// The error of a program that the reader does not know has a hint, as with a flag.
func TestRead_KeepsTheHintOfAFault(t *testing.T) {
	t.Parallel()
	_, err := Read([]byte("name: x\ninstruction: x\nevents: [{time: daily 09:00}]\nagent: {provider: clippy}\n"))
	fault, ok := errors.AsType[*yamlfile.Error](err)
	require.True(t, ok)
	assert.Contains(t, fault.Hint, "accepted values: ")
}

func fieldsOf(faults []Fault) map[string]string {
	texts := map[string]string{}
	for _, fault := range faults {
		texts[fault.Field] = fault.Text
	}
	return texts
}

// Each limit of contracts/automations.json, at the last value that is allowed and at the first one that is not.
func TestCheck_TheLimits(t *testing.T) {
	t.Parallel()
	event := func(s *leapmuxv1.AutomationSpec) *leapmuxv1.AutomationEvent { return s.Events[0] }
	at := func(s *leapmuxv1.AutomationSpec) *leapmuxv1.AutomationSchedule {
		s.Events[0] = timeEvent(&leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "UTC"}, "")
		return s.Events[0].GetTime()
	}
	folder := func(s *leapmuxv1.AutomationSpec, setup *leapmuxv1.GitSetup) {
		s.Launch = &leapmuxv1.AgentLaunch{WorkingDir: "/src", GitSetup: setup}
	}
	for name, tc := range map[string]struct {
		// set gives the spec a value that is n over the limit.
		set         func(s *leapmuxv1.AutomationSpec, n int)
		field, text string
	}{
		"the name": {func(s *leapmuxv1.AutomationSpec, n int) { s.Name = strings.Repeat("é", 64) + strings.Repeat("x", n) },
			"name", "The name has 129 bytes. Use at most 128."},
		"the instruction": {func(s *leapmuxv1.AutomationSpec, n int) { s.Instruction = strings.Repeat("x", 65536+n) },
			"instruction", "The instruction has 65537 bytes. Use at most 65536."},
		"the command": {func(s *leapmuxv1.AutomationSpec, n int) { event(s).GetCheck().Command = strings.Repeat("x", 16384+n) },
			"events[0].check", "The command has 16385 bytes. Use at most 16384."},
		"the condition": {func(s *leapmuxv1.AutomationSpec, n int) {
			s.OnlyIf = &leapmuxv1.AutomationCondition{Command: strings.Repeat("x", 16384+n)}
		}, "only_if", "The command has 16385 bytes. Use at most 16384."},
		"the title": {func(s *leapmuxv1.AutomationSpec, n int) { event(s).Title = strings.Repeat("한", 200+n) },
			"events[0].title", "The title has 201 characters. Use at most 200."},
		"the shortest interval": {func(s *leapmuxv1.AutomationSpec, n int) { event(s).GetCheck().IntervalSeconds = uint32(60 - n) },
			"events[0].every", "The interval is 59 seconds. Use 1 minute to 24 hours."},
		"the longest interval": {func(s *leapmuxv1.AutomationSpec, n int) { event(s).GetCheck().IntervalSeconds = uint32(86400 + n) },
			"events[0].every", "The interval is 24 hours 1 second. Use 1 minute to 24 hours."},
		"the longest random delay": {func(s *leapmuxv1.AutomationSpec, n int) { at(s).RandomDelaySeconds = uint32(3600 + 60*n) },
			"events[0].random_delay", "The random delay is 1 hour 1 minute. Use 0 minutes to 1 hour."},
		"a random delay of whole minutes": {func(s *leapmuxv1.AutomationSpec, n int) { at(s).RandomDelaySeconds = uint32(60 + n) },
			"events[0].random_delay", "The random delay is 1 minute 1 second. Use whole minutes."},
		"the shortest time limit": {func(s *leapmuxv1.AutomationSpec, n int) { s.RunLimitMs = uint64(300000 - n) },
			"stop_after", "The time limit is 4 minutes 59 seconds 999 milliseconds. Use 5 minutes to 24 hours."},
		"the longest time limit": {func(s *leapmuxv1.AutomationSpec, n int) { s.RunLimitMs = uint64(86400000 + 60000*n) },
			"stop_after", "The time limit is 24 hours 1 minute. Use 5 minutes to 24 hours."},
		"the branch prefix of a worktree": {func(s *leapmuxv1.AutomationSpec, n int) { folder(s, worktree(strings.Repeat("x", 200+n), "")) },
			"agent.worktree", "The branch prefix has 201 bytes. Use at most 200."},
		"the branch prefix of a branch": {func(s *leapmuxv1.AutomationSpec, n int) { folder(s, newBranch(strings.Repeat("x", 200+n), "")) },
			"agent.new_branch", "The branch prefix has 201 bytes. Use at most 200."},
		"the number of the events": {func(s *leapmuxv1.AutomationSpec, n int) {
			for i := range 19 + n {
				s.Events = append(s.Events, checkEvent(event(s).GetCheck(), strings.Repeat("x", i+1)))
			}
		}, "events[20]", "An Automation has at most 20 events."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			allowed, refused := small(), small()
			tc.set(allowed, 0)
			tc.set(refused, 1)
			assert.Empty(t, Check(allowed))
			assert.Equal(t, map[string]string{tc.field: tc.text}, fieldsOf(Check(refused)))

			// The file says the same, with a line before it.
			assert.Empty(t, Check(readSpec(t, write(t, allowed))))
			texts := faultsOf(t, write(t, refused))
			require.Len(t, texts, 1)
			_, text, found := strings.Cut(texts[0], ": ")
			assert.True(t, found && strings.HasPrefix(texts[0], "line "), texts[0])
			assert.Equal(t, tc.text, text)
		})
	}
}

// A call can state what no file and no form states.
func TestCheck_ASpecFromACall(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]string{
		"name": "An Automation needs a name.", "events": "An Automation needs at least one event.", "instruction": "An Automation needs an instruction.",
		"stop_after": "The time limit is 0 minutes. Use 5 minutes to 24 hours.",
	}, fieldsOf(Check(nil)))

	spec := small()
	spec.RunLimitMs = math.MaxUint64
	spec.OnlyIf = &leapmuxv1.AutomationCondition{}
	spec.Launch = &leapmuxv1.AgentLaunch{Scratch: true, WorkingDir: "/src", GitSetup: worktree("a b", "")}
	spec.Events = []*leapmuxv1.AutomationEvent{{Title: "x"}, timeEvent(nil, ""), checkEvent(nil, "")}
	faults := fieldsOf(Check(spec))
	assert.Equal(t, "The condition has no command.", faults["only_if"])
	assert.Equal(t, "scratch cannot be combined with working_dir", faults["agent"])
	assert.Equal(t, "This gives no valid branch name: it must not contain ' '.", faults["agent.worktree"])
	assert.Equal(t, "An event needs a time, a check, or a webhook.", faults["events[0]"])
	assert.Contains(t, faults["events[1].time"], "a schedule has the days and a time")
	assert.Equal(t, "The check has no command.", faults["events[2].check"])
	assert.Equal(t, "The interval is 0 minutes. Use 1 minute to 24 hours.", faults["events[2].every"])
	assert.Contains(t, faults["stop_after"], "The time limit is ")

	// In nanoseconds, this number is 2 hours above a multiple of 2^64.
	spec.RunLimitMs = 1<<58 + 7200000
	assert.Contains(t, fieldsOf(Check(spec)), "stop_after")
}

// A blank title is no title, and each event has one fault for it.
func TestCheck_ABlankTitle(t *testing.T) {
	t.Parallel()
	check := small().Events[0].GetCheck()
	schedule := &leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "UTC"}
	spec := small()
	spec.Events = []*leapmuxv1.AutomationEvent{checkEvent(check, ""), checkEvent(check, " "), checkEvent(check, ""), timeEvent(schedule, " "), timeEvent(schedule, " ")}
	const missing = "A check needs a title that says what the problem is."
	const outside = "The title must not have a line break, a control character, or a space at its start or its end."
	assert.Equal(t, []Fault{
		{Field: "events[0].title", Text: missing}, {Field: "events[1].title", Text: missing}, {Field: "events[2].title", Text: missing},
		{Field: "events[3].title", Text: outside}, {Field: "events[4].title", Text: outside},
	}, Check(spec))
}

// A prefix is no whole name, so some of them are fine although Git refuses them as a branch.
func TestCheck_TheBranchPrefixNeedsOnlyTheWholeName(t *testing.T) {
	t.Parallel()
	for prefix, reason := range map[string]string{
		"automation/": "", "a.": "", "a.lock": "", "@": "", "한글": "",
		"/a": "it must not start with '/'", "a//b": "it must not contain '//'", "a@{b": "it must not contain '@{'",
		"a b": "it must not contain ' '", "a.lock/b": "it must not have a path component that ends with .lock",
	} {
		spec := small()
		spec.Launch = &leapmuxv1.AgentLaunch{WorkingDir: "/src", GitSetup: worktree(prefix, "")}
		want := map[string]string{}
		if reason != "" {
			want["agent.worktree"] = "This gives no valid branch name: " + reason + "."
		}
		assert.Equal(t, want, fieldsOf(Check(spec)), prefix)
	}
	// A present branch is no prefix. Git says what is wrong with it.
	spec := small()
	spec.Launch = &leapmuxv1.AgentLaunch{WorkingDir: "/src", GitSetup: &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: strings.Repeat("x", 220)}}}
	assert.Empty(t, Check(spec))
	assert.LessOrEqual(t, contracts.AutomationBranchPrefixMaxBytes+len(longestAddition), contracts.BranchByteLimit)
}

func TestCheck_TwoEventsWithOneIdentity(t *testing.T) {
	t.Parallel()
	daily := func(title string) *leapmuxv1.AutomationEvent {
		return timeEvent(&leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "UTC"}, title)
	}
	disk := func(title string) *leapmuxv1.AutomationEvent {
		return checkEvent(&leapmuxv1.AutomationCheck{Command: "df", IntervalSeconds: 300}, title)
	}
	spec := small()
	spec.Events = []*leapmuxv1.AutomationEvent{disk("Disk"), daily("Disk"), daily(""), disk("disk"), daily("Morning")}
	assert.Empty(t, Check(spec), "another kind, another title, and another case")

	spec.Events = append(spec.Events, disk("Disk"), daily("Daily at 09:00"), daily("Daily at 09:00"))
	const again = ". Give each one its own title."
	assert.Equal(t, []Fault{
		{Field: "events[5].title", Other: "events[0].title", Text: `Two checks have the title "Disk"` + again},
		{Field: "events[6].title", Other: "events[2].title", Text: `Two times have the title "Daily at 09:00"` + again},
		{Field: "events[7].title", Other: "events[2].title", Text: `Two times have the title "Daily at 09:00"` + again},
	}, Check(spec))
}
