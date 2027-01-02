package cmd

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

const (
	runStarting   = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING
	runWorking    = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING
	runFinished   = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FINISHED
	runStopped    = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STOPPED
	runFailed     = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FAILED
	runSkipped    = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED
	runMissed     = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_MISSED
	runNotMet     = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_CONDITION_NOT_MET
	runCondFailed = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_CONDITION_FAILED
)

func testRun(id string, status leapmuxv1.AutomationRunStatus, change func(run *leapmuxv1.AutomationRun)) *leapmuxv1.AutomationRun {
	run := &leapmuxv1.AutomationRun{RunId: fullTestID(id), AutomationId: watchID, EventId: watchTimeID, Title: "Weekdays at 09:00", Status: status, StartedAt: atTestTime(0)}
	if change != nil {
		change(run)
	}
	return run
}

func startRuns(t *testing.T, runs ...*leapmuxv1.AutomationRun) (*fakeAutomations, *hubChannelHarness) {
	t.Helper()
	machine, harness := startOneMachine(t, testAutomation(watchID, watchSpec()))
	machine.runs[watchID] = runs
	return machine, harness
}

func TestAutomationRuns_EachKindOfLine(t *testing.T) {
	startRuns(t,
		testRun("aaaa", runStarting, func(run *leapmuxv1.AutomationRun) {
			run.EventId, run.Title, run.Text = "", "Run Now", "Look at\u202e this."
		}),
		testRun("bbbb", runWorking, func(run *leapmuxv1.AutomationRun) {
			run.PlannedAt, run.AgentId, run.Branch, run.Deadline = atTestTime(0), fullTestID("87a19d5f"), "automation/watch-20261228-0800-bbbb", atTestTime(2*time.Hour)
		}),
		testRun("cccc", runWorking, func(run *leapmuxv1.AutomationRun) { run.WaitsForUser, run.UserWrote = true, true }),
		testRun("dddd", runFinished, func(run *leapmuxv1.AutomationRun) {
			run.EndedAt, run.ProgramOpen, run.Deadline, run.AddedLines, run.DeletedLines, run.LastReply = atTestTime(4*time.Minute), true, atTestTime(2*time.Hour), 12, 3, "Fine."
			run.Notice = "It worked without the MCP servers of the project, because GitHub Copilot does not trust ~/src/payments-api."
			run.KeptFolders = []*leapmuxv1.AutomationRunFolder{
				{Path: "/w/a", Reason: "2 changed files"},
				{Path: "/s/b", Reason: "1 commit that no branch has.", Scratch: true, AgentTitle: "Load test"},
				{Path: "/w/c", Reason: "LeapMux could not delete its branch: ref locked", DeletionFailed: true},
			}
		}),
		testRun("eeee", runStopped, func(run *leapmuxv1.AutomationRun) {
			run.EndedAt, run.Failure = atTestTime(2*time.Hour), "Stopped after 2 hours."
		}),
		testRun("ffff", runSkipped, func(run *leapmuxv1.AutomationRun) {
			run.PlannedAt, run.EndedAt, run.Notice = atTestTime(0), atTestTime(0), "Another run works in this folder."
		}),
		testRun("gggg", runMissed, func(run *leapmuxv1.AutomationRun) { run.PlannedAt, run.EndedAt = atTestTime(-time.Hour), atTestTime(0) }),
		testRun("hhhh", runNotMet, func(run *leapmuxv1.AutomationRun) {
			run.EventId, run.Title, run.ExitCode, run.Text, run.EndedAt = watchDiskID, diskCheckTitle, new(int32(1)), "/ is 93% full", atTestTime(80*time.Minute)
		}),
		testRun("iiii", runCondFailed, func(run *leapmuxv1.AutomationRun) {
			run.EndedAt, run.Failure = atTestTime(0), "bash: gitt: command not found\nand more"
		}),
	)
	out := runControlText(t, "automation", "runs", "3kf8")
	out.ok(t)
	at, day := localTestTime, localTestTime(0)
	assert.Equal(t, `aaaa0000: Starts, `+day+`
  event: Run Now
    Look at\u{202e} this.

bbbb0000: Working, `+day+`
  event: Weekdays at 09:00, planned for `+day+`
  agent: 87a19d5f
  branch: automation/watch-20261228-0800-bbbb
  LeapMux stops it at `+at(2*time.Hour)+`.

cccc0000: Waits for you, `+day+`
  event: Weekdays at 09:00
  No time limit stops it, because you wrote to its agent.

dddd0000: Finished, `+day+` to `+at(4*time.Minute)+`
  event: Weekdays at 09:00
  Its tab is closed.
  changed lines: +12 -3
  Its program closes at `+at(2*time.Hour)+`.
  last reply:
    Fine.
  It worked without the MCP servers of the project, because GitHub Copilot does not trust ~/src/payments-api.
  The worktree /w/a stays: 2 changed files.
  The scratch folder of “Load test” /s/b stays: 1 commit that no branch has.
  LeapMux could not delete its branch: ref locked.

eeee0000: Stopped, `+day+` to `+at(2*time.Hour)+`
  event: Weekdays at 09:00
  Its tab is closed.
  reason:
    Stopped after 2 hours.

ffff0000: Skipped, `+day+`
  event: Weekdays at 09:00, planned for `+day+`
  Another run works in this folder.

gggg0000: Missed, `+day+`
  event: Weekdays at 09:00, planned for `+at(-time.Hour)+`

hhhh0000: Condition not met, `+at(80*time.Minute)+`. The problem is there since `+day+`
  event: The disk is more than 90 % full, exit code 1
    / is 93% full

iiii0000: Condition failed, `+day+`
  event: Weekdays at 09:00
  reason:
    bash: gitt: command not found
    and more
`, out.Stdout)
	assert.Empty(t, out.Stderr)

	rows := rowsOf(t, runControl(t, "automation", "runs", "3kf8").Data(t), "runs")
	assert.Equal(t, "Look at\u202e this.", rows[0]["text"], "JSON has the exact text")
	assert.Equal(t, "condition_not_met", rows[7]["status"])
	assert.Equal(t, true, rows[3]["program_open"])
	assert.Len(t, rows[3]["kept_folders"], 3)
}

func TestAutomationRuns_Terminal(t *testing.T) {
	startRuns(t, testRun("aaaa", runFinished, func(run *leapmuxv1.AutomationRun) {
		run.TerminalId = fullTestID("abcde123")
		run.Terminal = &leapmuxv1.AutomationTerminal{Shell: "bash", Command: "echo done"}
		run.ExitCode, run.CommandExitCode, run.EndedAt = new(int32(3)), new(int32(0)), atTestTime(time.Minute)
	}))
	text := string(runControlText(t, "automation", "runs", "3kf8", "--run", "aaaa").ok(t))
	assert.Contains(t, text, "terminal: abcde123")
	assert.Contains(t, text, "echo done")
	assert.Contains(t, text, "command exit code: 0")
	row := rowsOf(t, runControl(t, "automation", "runs", "3kf8").Data(t), "runs")[0]
	assert.Equal(t, fullTestID("abcde123"), row["terminal_id"])
	assert.NotContains(t, row, "agent_id")
	assert.EqualValues(t, 3, row["exit_code"])
	assert.EqualValues(t, 0, row["command_exit_code"])
}

func TestAutomationRuns_OneRunWithItsCompleteOutput(t *testing.T) {
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	lines[39] = "the\u200b last one"
	startRuns(t, testRun("aaaa", runFailed, func(run *leapmuxv1.AutomationRun) {
		run.Text, run.EndedAt = strings.Join(lines, "\n")+"\n", atTestTime(0)
	}), testRun("aabb", runFinished, nil))
	list := string(runControlText(t, "automation", "runs", "3kf8", "--limit", "1").ok(t))
	assert.Contains(t, list, "    line 1\n    line 2\n    line 3\n    … 37 more lines. Show everything with: leapmux automation runs 3kf82m1q --run aaaa0000\n")
	assert.NotContains(t, list, "line 4")
	one := string(runControlText(t, "automation", "runs", "3kf8", "--run", "aaaa").ok(t))
	assert.Contains(t, one, "    line 39\n    the\\u{200b} last one\n")
	assert.NotContains(t, one, "more lines")
	data := runControl(t, "automation", "runs", "3kf8", "--run", fullTestID("aaaa")).Data(t)
	assert.Equal(t, strings.Join(lines, "\n")+"\n", data["text"])
	assert.Equal(t, "failed", data["status"])
}

func TestAutomationRuns_ThePages(t *testing.T) {
	runs := make([]*leapmuxv1.AutomationRun, 450)
	for i := range runs {
		runs[i] = testRun(fmt.Sprintf("r%03d", i), runFinished, nil)
	}
	machine, _ := startRuns(t, runs...)
	out := runControl(t, "automation", "runs", "3kf8")
	data := out.Data(t)
	assert.Len(t, data["runs"], 20)
	assert.Equal(t, true, data["has_more"])
	assert.Contains(t, runControlText(t, "automation", "runs", "3kf8", "--limit", "2").Stderr, "There are earlier runs. List them with: leapmux automation runs 3kf82m1q --before r0010000\n")
	assert.Equal(t, fullTestID("r002")+"\n"+fullTestID("r003")+"\n", string(runControlText(t, "automation", "runs", "3kf8", "--before", "r001", "--limit", "2", "-q").ok(t)))

	// The machine has no call for one run, so a prefix needs the whole list.
	assert.Equal(t, fullTestID("r449"), runControl(t, "automation", "runs", "3kf8", "--run", "r449").Data(t)["id"])
	pages := requests[*leapmuxv1.ListAutomationRunsRequest](machine, callListRuns)
	assert.Equal(t, fullTestID("r399"), pages[len(pages)-1].GetBeforeRunId())
	before := len(pages)
	assert.Equal(t, fullTestID("r001"), runControl(t, "automation", "runs", "3kf8", "--run", fullTestID("r001")).Data(t)["id"])
	assert.Len(t, requests[*leapmuxv1.ListAutomationRunsRequest](machine, callListRuns), before+1, "a whole ID stops at its page")

	runControl(t, "automation", "runs", "3kf8", "--run", "none").requireFailure(t, cli.CodeNotFound)
	runControl(t, "automation", "runs", "3kf8", "--run", "r00").requireFailure(t, cli.CodeNotFound)
	for _, flags := range [][]string{{"--limit", "0"}, {"--limit", "201"}, {"--run", ""}, {"--before", " "}, {"--run", "r001", "--limit", "5"}, {"--run", "r001", "--before", "r002"}} {
		runControl(t, append([]string{"automation", "runs", "3kf8"}, flags...)...).requireFailure(t, cli.CodeUsage)
	}
}

// "Why did my Automation not run?" The list alone does not say that nothing starts now.
func TestAutomationRuns_SaysWhyNothingStarts(t *testing.T) {
	machine, _ := startRuns(t)
	level := machine.automations[0].Automation
	level.PauseReason = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED
	level.Condition.FailingSince, level.Events[1].PausedSince = atTestTime(0), atTestTime(0)
	out := runControlText(t, "automation", "runs", "3kf8")
	out.ok(t)
	assert.Equal(t, `Watch payments-api is paused, because 3 runs failed in a row.
The condition fails, so no run starts. See it with: leapmux automation get 3kf82m1q
3 runs did not solve “The disk is more than 90 % full”, so it is paused. See it with: leapmux automation get 3kf82m1q
Watch payments-api has no run yet.
`, out.Stderr)
}

// The agents of a run can open others, also on other machines. The Hub has the pins and the places of their tabs.
func TestAutomationRuns_OpenedAgentsAndPins(t *testing.T) {
	agent := func(id string) string { return fullTestID("ag" + id) }
	ended := func(id, agentID string) *leapmuxv1.AutomationRun {
		return testRun(id, runFinished, func(run *leapmuxv1.AutomationRun) { run.AgentId, run.EndedAt = agentID, atTestTime(time.Minute) })
	}
	here := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}, pins: map[string]string{"pin-1": "/w/three/sub", "pin-2": "/elsewhere"}, runs: map[string][]*leapmuxv1.AutomationRun{watchID: {
		ended("aaaa", agent("1")), ended("bbbb", agent("2")), ended("cccc", agent("3")), ended("dddd", agent("4")), ended("eeee", ""),
		testRun("ffff", runWorking, func(run *leapmuxv1.AutomationRun) { run.AgentId, run.UserWrote = agent("5"), true }),
	}}}
	here.runs[watchID][3].UserWrote = true
	git := func(toplevel string) *leapmuxv1.GitRepoStatus { return &leapmuxv1.GitRepoStatus{Toplevel: toplevel} }
	here.agents = []*leapmuxv1.AgentInfo{
		{Id: agent("1"), GitStatus: git("/w/one")}, {Id: agent("2"), GitStatus: git("/w/two")}, {Id: agent("3"), GitStatus: git("/w/three")}, {Id: agent("4"), GitStatus: git("/w/four")},
		{Id: agent("1a"), Title: "Helper", SpawnedByAgentId: agent("1"), ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
	}
	there := &fakeAutomations{name: "build-server", agents: []*leapmuxv1.AgentInfo{{Id: agent("1b"), Title: "Load\u202e test", SpawnedByAgentId: agent("1a"), ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING}}}
	harness := startAutomations(t, map[string]*fakeAutomations{"worker-A": here, "worker-B": there}, onlineWorkers("worker-A", "worker-B")...)
	workspace := here.automations[0].GetAutomation().GetWorkspaceId()
	tab := func(id, workspaceID string, pinned bool) *leapmuxv1.LayoutTabRecord {
		return &leapmuxv1.LayoutTabRecord{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agent(id)}, WorkspaceId: workspaceID, Pinned: pinned}
	}
	harness.hub.layout = &leapmuxv1.LayoutStateSnapshot{
		Workspaces: []*leapmuxv1.WorkspaceLayoutSummary{{WorkspaceId: ciWorkspace, Pins: []*leapmuxv1.CheckoutPinRecord{{PinId: "pin-1", WorkerId: "worker-A"}, {PinId: "pin-2", WorkerId: "worker-A"}, {PinId: "pin-3", WorkerId: "worker-B"}}}},
		Tabs:       []*leapmuxv1.LayoutTabRecord{tab("1", workspace, false), tab("1a", workspace, true), tab("1b", workspace, false), tab("2", ciWorkspace, false), tab("3", workspace, false), tab("4", workspace, true), tab("5", workspace, true)},
	}

	rows := rowsOf(t, runControl(t, "automation", "runs", "3kf8").Data(t), "runs")
	assert.Equal(t, []any{"pinned"}, rows[0]["kept"], "the pin of an agent that the run opened")
	assert.Equal(t, []any{"other_workspace"}, rows[1]["kept"])
	assert.Equal(t, []any{"folder_pinned"}, rows[2]["kept"])
	assert.Equal(t, []any{"pinned", "user_wrote"}, rows[3]["kept"])
	assert.NotContains(t, rows[4], "kept")
	assert.NotContains(t, rows[5], "kept", "the cleanup looks only at ended runs")
	assert.Equal(t, []any{
		map[string]any{"id": agent("1a"), "title": "Helper", "state": "idle", "worker_id": "worker-A", "worker": "mac-mini"},
		map[string]any{"id": agent("1b"), "title": "Load\u202e test", "state": "working", "worker_id": "worker-B", "worker": "build-server", "other_machine": true},
	}, rows[0]["opened"])

	text := string(runControlText(t, "automation", "runs", "3kf8").ok(t))
	assert.Contains(t, text, "  Stays: its tab is pinned, you wrote to its agent.\n")
	assert.Contains(t, text, "  Stays: its folder is pinned.\n")
	assert.Contains(t, text, "  opened: ag1a0000 “Helper” (idle)\n  opened: ag1b0000 “Load\\u{202e} test” (working) on build-server. It goes on by itself.\n")

	// A caller without the right to read the layout still gets the list.
	harness.hub.layout, harness.hub.layoutOf = nil, func([]string) (*leapmuxv1.LayoutStateSnapshot, error) {
		return nil, connect.NewError(connect.CodePermissionDenied, "no scope")
	}
	there.fail(leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, codes.PermissionDenied, "no scope")
	out := runControl(t, "automation", "runs", "3kf8")
	rows = rowsOf(t, out.Data(t), "runs")
	assert.NotContains(t, rows[0], "kept")
	assert.Equal(t, []any{"user_wrote"}, rows[3]["kept"])
	assert.Contains(t, out.Stderr, "LeapMux could not read the pins")
	assert.Contains(t, out.Stderr, "Not every machine answered")
}

func TestAutomationRun(t *testing.T) {
	machine, _ := startOneMachine(t, testAutomation(watchID, watchSpec()))
	sent := func() *leapmuxv1.RunAutomationRequest {
		all := requests[*leapmuxv1.RunAutomationRequest](machine, callRunAutomation)
		return all[len(all)-1]
	}
	out := string(runControlText(t, "automation", "run", "3kf8").ok(t))
	assert.Equal(t, "Started the run "+cli.ShortID(sent().GetRequestId())+" of Watch payments-api.\n", out)
	assert.Empty(t, sent().GetText())
	data := runControl(t, "automation", "run", "3kf8", "--text", "Look at this.").Data(t)
	assert.Equal(t, map[string]any{"run_id": sent().GetRequestId(), "automation_id": watchID, "name": "Watch payments-api", "started": true, "status": "starting"}, data)
	assert.Equal(t, "Look at this.", sent().GetText())
	runControlIn(t, "From stdin.\n", "automation", "run", "3kf8", "--file", "-").ok(t)
	assert.Equal(t, "From stdin.\n", sent().GetText())
	runControl(t, "automation", "run", "3kf8", "--file", writeAutomationFile(t, "From a file.")).ok(t)
	assert.Equal(t, "From a file.", sent().GetText())
	quiet := string(runControlText(t, "automation", "run", "3kf8", "-q").ok(t))
	assert.Equal(t, sent().GetRequestId()+"\n", quiet)

	count := len(requests[*leapmuxv1.RunAutomationRequest](machine, callRunAutomation))
	for _, flags := range [][]string{{"--text", "a", "--file", "-"}, {"--text", " "}, {"--file", "/nonexistent/x"}, {"--text", strings.Repeat("é", 8193)}} {
		runControl(t, append([]string{"automation", "run", "3kf8"}, flags...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, requests[*leapmuxv1.RunAutomationRequest](machine, callRunAutomation), count)
	runControl(t, "automation", "run", "3kf8", "--text", strings.Repeat("é", 8192)).ok(t)

	machine.answer(callRunAutomation, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.RunAutomationResponse{Run: testRun("aaaa", runWorking, nil)}, nil
	})
	assert.Equal(t, "The run aaaa0000 of Watch payments-api works already, so its agent got the text as your message. No time limit stops this run any more.\n", string(runControlText(t, "automation", "run", "3kf8", "--text", "x").ok(t)))
	assert.Equal(t, false, runControl(t, "automation", "run", "3kf8", "--text", "x").Data(t)["started"])
	machine.fail(callRunAutomation, codes.FailedPrecondition, "A run that you started still works.")
	assert.Equal(t, "A run that you started still works.", runControl(t, "automation", "run", "3kf8").requireFailure(t, cli.CodeConflict).Message)
}

func TestAutomationRun_OfAnAgent(t *testing.T) {
	machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}}
	machine.answer(callRunAutomation, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.RunAutomationResponse{Run: testRun("aaaa", runWorking, nil)}, nil
	})
	startAutomationTab(t, machine)
	assert.Equal(t, "The run aaaa0000 of Watch payments-api works already, so its agent got the text as a message from you.\n", string(runControlText(t, "automation", "run", "3kf8", "--text", "x").ok(t)), "only a message of the user ends the time limit")
}

func TestAutomationStop(t *testing.T) {
	here := &fakeAutomations{name: "mac-mini"}
	there := &fakeAutomations{name: "build-server", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec()), deletedAutomation(fullTestID("9del0000"), "Old")}, runs: map[string][]*leapmuxv1.AutomationRun{watchID: {
		testRun("aaaa1111", runWorking, nil), testRun("aaaa2222", runFinished, func(run *leapmuxv1.AutomationRun) { run.EndedAt, run.ProgramOpen = atTestTime(0), true }),
	}}}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": here, "worker-B": there}, onlineWorkers("worker-A", "worker-B")...)
	const stopped = "The run aaaa1111 of Watch payments-api is stopped. Its tabs and its files stay.\n"
	assert.Equal(t, stopped, string(runControlText(t, "automation", "stop", "aaaa1").ok(t)))
	assert.Empty(t, requests[*leapmuxv1.StopAutomationRunRequest](here, callStopRun), "the prefix says which machine has the run")
	assert.Equal(t, stopped, string(runControlText(t, "automation", "stop", fullTestID("aaaa1111")).ok(t)))
	assert.Len(t, requests[*leapmuxv1.StopAutomationRunRequest](here, callStopRun), 1, "a whole ID says nothing about the machine")
	assert.Equal(t, "The run aaaa2222 of Watch payments-api ended before (finished). Its program is closed.\n", string(runControlText(t, "automation", "stop", "aaaa2").ok(t)))

	assert.Len(t, runControl(t, "automation", "stop", "aaaa").requireFailure(t, cli.CodeAmbiguousTarget).Candidates, 2)
	runControl(t, "automation", "stop", "bbbb").requireFailure(t, cli.CodeNotFound)
	runControl(t, "automation", "stop", fullTestID("bbbb")).requireFailure(t, cli.CodeNotFound)
	runControl(t, "automation", "stop", " ").requireFailure(t, cli.CodeUsage)
	there.fail(callStopRun, codes.Internal, "LeapMux could not stop the run.")
	runControl(t, "automation", "stop", "aaaa1").requireFailure(t, cli.CodeInternal)
}
