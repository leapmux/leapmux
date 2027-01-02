package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

const morningFile = `name: Morning
machine: mac-mini
agent:
  working_dir: /src
  worktree: automation/morning
events:
  - time: weekdays 09:00
    random_delay: 15m
  - check: |
      ! grep -q x y # z
    title: Disk
    shell: bash
only_if: |
  test -f /tmp/go
only_if_shell: zsh
instruction: Look.
notify_when_done: true
`

func writeAutomationFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "automation.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestAutomationCreate(t *testing.T) {
	machine, _ := startOneMachine(t)
	path := writeAutomationFile(t, morningFile)
	data := runControl(t, "automation", "new", path).Data(t)
	assert.Equal(t, "created", data["state"])
	assert.Equal(t, "Morning", data["name"])
	assert.Equal(t, []any{
		map[string]any{"title": "Weekdays at 09:00", "at": "2026-12-28T00:00:00.000Z"}, map[string]any{"title": "Disk", "at": "2026-12-27T23:05:00.000Z"},
	}, data["next"])
	assert.NotContains(t, data, "commands", "only an agent prints them")

	sent := requests[*leapmuxv1.SaveAutomationRequest](machine, callSaveAutomation)
	require.Len(t, sent, 1)
	assert.Equal(t, data["id"], sent[0].GetAutomationId())
	assert.Zero(t, sent[0].GetExpectedRevision())
	spec := sent[0].GetSpec()
	assert.Equal(t, "! grep -q x y # z\n", spec.GetEvents()[1].GetCheck().GetCommand())
	assert.Equal(t, "test -f /tmp/go\n", spec.GetOnlyIf().GetCommand())
	assert.EqualValues(t, 900, spec.GetEvents()[0].GetTime().GetRandomDelaySeconds())
	assert.True(t, spec.GetNotifyWhenDone())

	f := runControl(t, "automation", "create", path).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, `mac-mini already has an Automation with the name "Morning"`)
	assert.Contains(t, f.Hints[0], "leapmux automation apply ")
	assert.Len(t, requests[*leapmuxv1.SaveAutomationRequest](machine, callSaveAutomation), 1)

	out := runControlIn(t, strings.Replace(morningFile, "Morning", "Evening", 1), "automation", "create", "-")
	out.ok(t)
	assert.Regexp(t, `^Created Evening \([\w-]{8}\) on mac-mini\.\nnext: Weekdays at 09:00, 2026-12-28T09:00:00\+09:00\nnext: Disk, `, out.Stdout)
}

// An Automation that an agent deleted does not count, because nothing of it works any more.
func TestAutomationCreate_AfterADeletionByAnAgent(t *testing.T) {
	startOneMachine(t, deletedAutomation(fullTestID("9del0000"), "Morning"))
	assert.Equal(t, "created", runControl(t, "automation", "create", writeAutomationFile(t, morningFile)).Data(t)["state"])
}

// The user sees the commands in the chat.
func TestAutomationCreate_OfAnAgent(t *testing.T) {
	machine := &fakeAutomations{name: "mac-mini"}
	startAutomationTab(t, machine)
	path := writeAutomationFile(t, strings.Replace(strings.Replace(morningFile, "machine: mac-mini\n", "", 1), "/tmp/go", "/tmp/\u00a0go", 1))
	out := string(runControlText(t, "automation", "create", path).ok(t))
	assert.Contains(t, out, `Commands that run on mac-mini
  Check “Disk”, in bash
    ! grep -q x y # z
  Only if, in zsh
    test -f /tmp/\u{a0}go
`)
	data := runControl(t, "automation", "apply", path).Data(t)
	assert.Equal(t, "unchanged", data["state"])
	assert.Equal(t, []any{
		map[string]any{"kind": "check", "title": "Disk", "shell": "bash", "command": "! grep -q x y # z\n"},
		map[string]any{"kind": "only_if", "shell": "zsh", "command": "test -f /tmp/\u00a0go\n"},
	}, data["commands"], "JSON has the exact text")
}

func TestAutomationCreate_Terminal(t *testing.T) {
	machine := &fakeAutomations{name: "mac-mini"}
	startAutomationTab(t, machine)
	path := writeAutomationFile(t, `name: Report
terminal:
  scratch: true
  shell: bash
  command: |
    echo report
events:
  - time: daily 09:00
`)
	data := runControl(t, "automation", "create", path).Data(t)
	assert.Equal(t, []any{map[string]any{"kind": "terminal", "shell": "bash", "command": "echo report\n"}}, data["commands"])
	runControl(t, "automation", "test", "--file", path).requireFailure(t, cli.CodeUsage)
}

func TestAutomationCreate_SaysEveryFault(t *testing.T) {
	machine, _ := startOneMachine(t)
	path := writeAutomationFile(t, "name: x\nagent:\n  provider: clippy\nevents:\n  - time: weekdays 9\n  - check: ls\n    every: 10s\nonly_if_shell: bash\n")
	f := runControl(t, "automation", "create", path).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, `There are 6 faults:
  instruction: An Automation needs an instruction.
  line 3: agent: unknown provider "clippy"
  line 5: events[0].time: "9" is not a time: use two digits for the hour and for the minute, such as 09:00
  line 6: events[1].title: A check needs a title that says what the problem is.
  line 7: events[1].every: The interval is 10 seconds. Use 1 minute to 24 hours.
  line 8: only_if_shell: The condition has a shell and no command.`, f.Message)
	require.Len(t, f.Hints, 1)
	assert.Contains(t, f.Hints[0], "accepted values: ")
	assert.Empty(t, machine.calls, "the command finds these faults without a machine")

	for name, tc := range map[string]struct{ file, want string }{
		"an unknown key":  {"name: x\nstrangers: no\n", `line 2: the file has no key "strangers"`},
		"a pin":           {"name: x\nagent:\n  pinned: true\n", `line 3: agent has no key "pinned"`},
		"a command":       {"name: x\nevents:\n  - check: ! pgrep nginx\n", "line 3: a text that starts with ! needs quotes"},
		"an unknown role": {strings.Replace(morningFile, "  working_dir", "  role: Nobody\n  working_dir", 1), `line 4: there is no role "Nobody"`},
	} {
		t.Run(name, func(t *testing.T) {
			o := runControl(t, "automation", "create", writeAutomationFile(t, tc.file))
			assert.Equal(t, tc.want, o.Failure(t).Message)
		})
	}
	assert.Contains(t, runControl(t, "automation", "create", "/nonexistent/x.yaml").requireFailure(t, cli.CodeUsage).Message, "read the file: ")

	// The machine finds more of them, and it knows only their places.
	machine.answer(callSaveAutomation, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.SaveAutomationResponse{Faults: []*leapmuxv1.AutomationFault{
			{Field: "agent.working_dir", Text: "The folder /src does not exist."}, {Field: "events[1].shell", Text: "This machine has no fish."}, {Text: "The Automation is too large."},
		}}, nil
	})
	f = runControl(t, "automation", "create", writeAutomationFile(t, morningFile)).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, `There are 3 faults:
  line 4: agent.working_dir: The folder /src does not exist.
  line 12: events[1].shell: This machine has no fish.
  The Automation is too large.`, f.Message)
}

// After a lost connection to the Hub, the machine finishes the creation itself, and a second one would make two of them.
func TestAutomationCreate_ThatGoesOnByItself(t *testing.T) {
	machine, _ := startOneMachine(t)
	isStored := true
	machine.answer(callSaveAutomation, func(in proto.Message) (proto.Message, *titleFailure) {
		if isStored {
			machine.save(in.(*leapmuxv1.SaveAutomationRequest))
			return nil, &titleFailure{codes.Unavailable, "LeapMux saved this Automation, but the Hub did not answer. LeapMux finishes the creation at the next connection."}
		}
		return nil, &titleFailure{codes.Unavailable, "This machine has no connection to the Hub, so it cannot create the workspace of an Automation. Try again when it is online."}
	})
	f := runControl(t, "automation", "create", writeAutomationFile(t, morningFile)).requireFailure(t, cli.CodeUnavailable)
	require.Len(t, f.Hints, 1)
	assert.Contains(t, f.Hints[0], "Do not create it again. See it with: leapmux automation get ")
	isStored = false
	f = runControl(t, "automation", "create", writeAutomationFile(t, strings.Replace(morningFile, "Morning", "Evening", 1))).requireFailure(t, cli.CodeUnavailable)
	assert.Empty(t, f.Hints)
}

func TestAutomationCreate_TheMachine(t *testing.T) {
	here, there := &fakeAutomations{name: "mac-mini"}, &fakeAutomations{name: "build-server"}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": here, "worker-B": there}, append(onlineWorkers("worker-A", "worker-B"), &leapmuxv1.Worker{Id: offlineWorker})...)
	file := func(machine string) string {
		return writeAutomationFile(t, strings.Replace(morningFile, "machine: mac-mini\n", machine, 1))
	}
	for name, tc := range map[string]struct {
		machine string
		flags   []string
		want    string
	}{
		"the name in the file":        {"machine: build-server\n", nil, "worker-B"},
		"another form in the file":    {"machine: name:mac-mini\n", nil, "worker-A"},
		"the ID in the file":          {"machine: worker-B\n", nil, "worker-B"},
		"the flag":                    {"", []string{"--worker", "name:build-server"}, "worker-B"},
		"the same one in both places": {"machine: mac-mini\n", []string{"--worker", "worker-A"}, "worker-A"},
	} {
		assert.Equal(t, tc.want, runControl(t, append([]string{"automation", "apply", file(tc.machine)}, tc.flags...)...).Data(t)["worker_id"], name)
	}
	f := runControl(t, "automation", "apply", file("machine: mac-mini\n"), "--worker", "worker-B").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "line 2: machine is mac-mini, and --worker selects another machine. Leave one of them out.", f.Message)
	f = runControl(t, "automation", "apply", file("")).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "no Worker selected")
	f = runControl(t, "automation", "apply", file("machine: laptop\n")).requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Message, "line 2: ")

	runControl(t, "context", "use", "--worker", "worker-B").Data(t)
	assert.Equal(t, "worker-B", runControl(t, "automation", "apply", file("")).Data(t)["worker_id"], "the saved machine")
	assert.Equal(t, "worker-A", runControl(t, "automation", "apply", file("machine: mac-mini\n")).Data(t)["worker_id"], "the file wins")
}

func TestAutomationCreate_DryRun(t *testing.T) {
	machine, _ := startOneMachine(t, testAutomation(watchID, watchSpec()))
	path := writeAutomationFile(t, strings.Replace(morningFile, "    random_delay: 15m\n", "    zone: Asia/Seoul\n    random_delay: 15m\n  - time: daily 07:00\n    zone: Asia/Seoul\n", 1))
	assert.Equal(t, `This would create Morning on mac-mini. Nothing is saved.
next: Weekdays at 09:00, between 2026-12-28T09:00:00+09:00 and 2026-12-28T09:15:00+09:00
next: Daily at 07:00, 2026-12-28T09:00:00+09:00
`, string(runControlText(t, "automation", "create", path, "--dry-run").ok(t)))
	data := runControl(t, "automation", "apply", path, "--dry-run").Data(t)
	assert.Equal(t, true, data["dry_run"])
	assert.NotContains(t, data, "id")
	assert.Equal(t, map[string]any{"title": "Weekdays at 09:00", "at": "2026-12-28T00:00:00.000Z", "latest_at": "2026-12-28T00:15:00.000Z"}, rowsOf(t, data, "next")[0])

	watch := writeAutomationFile(t, strings.Replace(morningFile, "name: Morning", "name: Watch payments-api", 1))
	assert.Contains(t, string(runControlText(t, "automation", "apply", watch, "--dry-run").ok(t)), "This would change Watch payments-api (3kf82m1q) on mac-mini. Nothing is saved.\n")
	runControl(t, "automation", "create", watch, "--dry-run").requireFailure(t, cli.CodeConflict)

	machine.answer(callPreviewTime, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.PreviewAutomationTimeResponse{Fault: "This schedule has no time in the next years."}, nil
	})
	f := runControl(t, "automation", "create", path, "--dry-run").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "There are 2 faults:\n  line 7: events[0].time: This schedule has no time in the next years.\n  line 10: events[1].time: This schedule has no time in the next years.", f.Message)
	assert.Empty(t, requests[*leapmuxv1.SaveAutomationRequest](machine, callSaveAutomation))
}

func TestAutomationApply(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	machine, _ := startOneMachine(t, watch)
	exported := string(runControlText(t, "automation", "export", "3kf8").ok(t))
	path := writeAutomationFile(t, exported)
	assert.Equal(t, "Watch payments-api (3kf82m1q) on mac-mini has these values already, so nothing changed.\n", strings.SplitAfter(string(runControlText(t, "automation", "apply", path).ok(t)), "\n")[0])

	changed := writeAutomationFile(t, strings.Replace(exported, "permissions: smart", "permissions: bypass", 1))
	watch.Automation.PauseReason = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER
	machine.answer(callSaveAutomation, func(in proto.Message) (proto.Message, *titleFailure) {
		resp := machine.save(in.(*leapmuxv1.SaveAutomationRequest))
		resp.Automation.PauseReason = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER
		return resp, nil
	})
	assert.Contains(t, string(runControlText(t, "automation", "apply", changed).ok(t)), "Changed Watch payments-api (3kf82m1q) on mac-mini.\npermissions: bypass\n")
	sent := requests[*leapmuxv1.SaveAutomationRequest](machine, callSaveAutomation)
	require.Len(t, sent, 2)
	assert.Equal(t, watchID, sent[1].GetAutomationId())
	assert.EqualValues(t, 4, sent[1].GetExpectedRevision())
	assert.Contains(t, string(runControlText(t, "automation", "apply", changed).ok(t)), "It is paused by you, so no event starts a run. Resume it with: leapmux automation resume 3kf82m1q\n")

	machine.answer(callSaveAutomation, func(proto.Message) (proto.Message, *titleFailure) {
		return nil, &titleFailure{codes.Aborted, "This Automation changed after you looked at it, so nothing was saved. Look at it again."}
	})
	f := runControl(t, "automation", "apply", path).requireFailure(t, cli.CodeConflict)
	assert.Equal(t, "Somebody else changed Watch payments-api at the same moment, so nothing was saved.", f.Message)
	assert.Equal(t, []string{"See the present version with: leapmux automation get 3kf82m1q", "To save your file in its place, run the command again."}, f.Hints)

	machine.automations = append(machine.automations, testAutomation(fullTestID("5twi0000"), watchSpec()))
	f = runControl(t, "automation", "apply", path).requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Len(t, f.Candidates, 2)
}

// An agent changes an Automation of the user at once, and the chat shows the commands.
func TestAutomationApply_OfAnAgent(t *testing.T) {
	machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}}
	startAutomationTab(t, machine)
	path := writeAutomationFile(t, strings.Replace(morningFile, "name: Morning", "name: Watch payments-api", 1))
	out := string(runControlText(t, "automation", "apply", path).ok(t))
	assert.True(t, strings.HasPrefix(out, "Changed Watch payments-api (3kf82m1q) on mac-mini.\n"), out)
	assert.Contains(t, out, "\nCommands that run on mac-mini\n  Check “Disk”, in bash\n")
	assert.Equal(t, "Renamed Watch payments-api to Another (3kf82m1q) on mac-mini.\n", string(runControlText(t, "automation", "rename", "3kf8", "Another").ok(t)))
}

// Only the machine knows which remote branch the local one tracks.
func TestAutomationCreate_ALocalBaseBranch(t *testing.T) {
	machine, _ := startOneMachine(t)
	machine.answer(callSaveAutomation, func(in proto.Message) (proto.Message, *titleFailure) {
		r := proto.CloneOf(in.(*leapmuxv1.SaveAutomationRequest))
		r.GetSpec().GetLaunch().GetGitSetup().GetCreateWorktree().BaseBranch = "origin/main"
		return machine.save(r), nil
	})
	path := writeAutomationFile(t, strings.Replace(morningFile, "events:", "  base_branch: main\nevents:", 1))
	assert.Contains(t, string(runControlText(t, "automation", "create", path).ok(t)), "The base branch main is origin/main now, because LeapMux fetches the remote branch before each run.\n")
	assert.Equal(t, map[string]any{"from": "main", "to": "origin/main"}, runControl(t, "automation", "apply", path).Data(t)["base_branch"])
	same := writeAutomationFile(t, strings.Replace(morningFile, "events:", "  base_branch: origin/main\nevents:", 1))
	assert.NotContains(t, runControl(t, "automation", "apply", same).Data(t), "base_branch")
}

// Each value of an Automation survives the way through the file.
func TestAutomationExport(t *testing.T) {
	spec := watchSpec()
	spec.NotifyWhenDone = true
	spec.Events[1].GetCheck().Command = "! echo a\u00a0b # c\n\u202e\n"
	startOneMachine(t, testAutomation(watchID, spec))
	file := string(runControlText(t, "automation", "export", "3kf8").ok(t))
	for _, want := range []string{"random_delay: 15m\n", "only_if: |-\n  git diff --quiet origin/main -- infra\nonly_if_shell: bash\n", "notify_when_done: true\n"} {
		assert.Contains(t, file, want)
	}
	assert.Equal(t, file, runControl(t, "automation", "export", "3kf8").Data(t)["yaml"])
	assert.NotContains(t, file, `\u{`, "a sign would change the command")

	output := filepath.Join(t.TempDir(), "watch.yaml")
	assert.Equal(t, "Saved "+output+"\n", string(runControlText(t, "automation", "export", "3kf8", "--output", output).ok(t)))
	saved, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, file, string(saved))
	assert.Equal(t, "unchanged", runControl(t, "automation", "apply", output).Data(t)["state"], "the file gives the same Automation")
	runControl(t, "automation", "export", "3kf8", "--output", " ").requireFailure(t, cli.CodeUsage)
}

func TestAutomationRename(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	machine, _ := startOneMachine(t, watch)
	conflicts := 1
	machine.answer(callSaveAutomation, func(in proto.Message) (proto.Message, *titleFailure) {
		if conflicts > 0 {
			conflicts--
			watch.Automation.Revision++
			return nil, &titleFailure{codes.Aborted, "This Automation changed after you looked at it, so nothing was saved. Look at it again."}
		}
		return machine.save(in.(*leapmuxv1.SaveAutomationRequest)), nil
	})
	assert.Equal(t, "Renamed Watch payments-api to Payments (3kf82m1q) on mac-mini.\n", string(runControlText(t, "automation", "rename", "3kf8", " Payments ").ok(t)))
	sent := requests[*leapmuxv1.SaveAutomationRequest](machine, callSaveAutomation)
	require.Len(t, sent, 2, "a conflict gives one more try")
	assert.EqualValues(t, 5, sent[1].GetExpectedRevision())
	want := watchSpec()
	want.Name = "Payments"
	assert.True(t, proto.Equal(want, sent[1].GetSpec()), "only the name is another one")

	conflicts = 2
	runControl(t, "automation", "rename", "Payments", "x").requireFailure(t, cli.CodeConflict)
	runControl(t, "automation", "rename", "Payments", " ").requireFailure(t, cli.CodeUsage)
	machine.answer(callSaveAutomation, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.SaveAutomationResponse{Faults: []*leapmuxv1.AutomationFault{{Field: "name", Text: "The name has 129 bytes. Use at most 128."}}}, nil
	})
	assert.Equal(t, "name: The name has 129 bytes. Use at most 128.", runControl(t, "automation", "rename", "Payments", "x").requireFailure(t, cli.CodeUsage).Message)
}

func TestAutomationTest(t *testing.T) {
	machine, _ := startOneMachine(t, testAutomation(watchID, watchSpec()), testAutomation(fullTestID("6pla0000"), &leapmuxv1.AutomationSpec{Name: "Plain"}))
	outcomes := map[string]*leapmuxv1.AutomationCommandOutcome{}
	machine.answer(callTestCommand, func(in proto.Message) (proto.Message, *titleFailure) {
		r := in.(*leapmuxv1.TestAutomationCommandRequest)
		assert.Equal(t, "~/src/payments-api", r.GetLaunch().GetWorkingDir())
		if r.GetCheck() != nil {
			assert.Equal(t, "zsh", r.GetCheck().GetShell())
			return &leapmuxv1.TestAutomationCommandResponse{Outcome: outcomes["check"]}, nil
		}
		assert.Equal(t, "bash", r.GetOnlyIf().GetShell())
		return &leapmuxv1.TestAutomationCommandResponse{Outcome: outcomes["only_if"]}, nil
	})
	const run, noRun = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_RUN, leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_NO_RUN
	for name, tc := range map[string]struct {
		check, onlyIf *leapmuxv1.AutomationCommandOutcome
		want          string
	}{
		"both start a run": {
			&leapmuxv1.AutomationCommandOutcome{Answer: run, ExitCode: new(int32(1)), Output: "/ is 93%\u202e full\n", DurationMs: 312}, &leapmuxv1.AutomationCommandOutcome{Answer: run, ExitCode: new(int32(0)), DurationMs: 1020},
			`Check “The disk is more than 90 % full”: A run would start. (exit code 1, 312 milliseconds)
  The agent would get this output:
    / is 93%\u{202e} full

Only if: A run would start. (exit code 0, 1 second 20 milliseconds)
  The command printed nothing.
`,
		},
		"none starts a run": {
			&leapmuxv1.AutomationCommandOutcome{Answer: noRun, ExitCode: new(int32(0)), Output: "fine\n"}, &leapmuxv1.AutomationCommandOutcome{Answer: noRun, ExitCode: new(int32(1)), Output: "a\nb\n"},
			`Check “The disk is more than 90 % full”: No run would start. (exit code 0, 0 minutes)
  The output:
    fine

Only if: No run would start. (exit code 1, 0 minutes)
  The output:
    a
    b
`,
		},
		"both fail": {
			&leapmuxv1.AutomationCommandOutcome{ExitCode: new(int32(127)), Failure: "The program was not found.", Output: "zsh: command not found: df\n"}, &leapmuxv1.AutomationCommandOutcome{TimedOut: true, Failure: "The command did not end after 1 minute.", DurationMs: 60000},
			`Check “The disk is more than 90 % full”: The check could not look, so no run would start. (exit code 127, 0 minutes)
  Reason: The program was not found.
  The output:
    zsh: command not found: df

Only if: The condition failed, so no run would start. (1 minute)
  Reason: The command did not end after 1 minute.
  The command printed nothing.
`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			outcomes["check"], outcomes["only_if"] = tc.check, tc.onlyIf
			assert.Equal(t, tc.want, string(runControlText(t, "automation", "test", "3kf8").ok(t)))
		})
	}
	outcomes["check"], outcomes["only_if"] = &leapmuxv1.AutomationCommandOutcome{Answer: run, ExitCode: new(int32(3)), Output: "a\u202e\n"}, &leapmuxv1.AutomationCommandOutcome{}
	tests := rowsOf(t, runControl(t, "automation", "test", "3kf8").Data(t), "tests")
	assert.Equal(t, map[string]any{"kind": "check", "title": diskCheckTitle, "shell": "zsh", "command": diskCommand, "answer": "run", "exit_code": 3., "output": "a\u202e\n", "duration_ms": 0.}, tests[0])
	assert.Equal(t, "failed", tests[1]["answer"])

	path := writeAutomationFile(t, string(runControlText(t, "automation", "export", "3kf8").ok(t)))
	assert.Len(t, runControl(t, "automation", "test", "--file", path).Data(t)["tests"], 2)
	assert.Empty(t, requests[*leapmuxv1.SaveAutomationRequest](machine, callSaveAutomation), "a test stores nothing")

	runControl(t, "automation", "test", "Plain").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "test").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "test", "3kf8", "--file", path).requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "test", "--file", "").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "test", "3kf8", "--worker", "worker-A").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, runControl(t, "automation", "test", "--file", writeAutomationFile(t, "name: x\nevents: []\n")).requireFailure(t, cli.CodeUsage).Message, "line 2: events: An Automation needs at least one event.")
}
