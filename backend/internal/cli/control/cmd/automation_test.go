package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
)

const offlineWorker = "worker-C12345678"

// localTestTime is how the text output shows a time of a check: in the zone of this computer.
func localTestTime(after time.Duration) string {
	return automationTestTime.Add(after).In(time.Local).Format(time.RFC3339)
}

func runAlert(id string, kind leapmuxv1.AutomationRunAlertKind, text string) *leapmuxv1.AutomationRunAlert {
	return &leapmuxv1.AutomationRunAlert{RunId: fullTestID(id), Title: diskCheckTitle, Kind: kind, Text: text}
}

const (
	alertWaits  = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_WAITS_FOR_USER
	alertFailed = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED
	alertLimit  = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT
	alertBlocks = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_BLOCKS
)

func deletedAutomation(id, name string) *leapmuxv1.GetAutomationResponse {
	known := testAutomation(id, &leapmuxv1.AutomationSpec{Name: name, Instruction: "x", Launch: &leapmuxv1.AgentLaunch{Scratch: true}})
	known.Automation.News, known.Automation.NewsBy, known.Automation.Runs = leapmuxv1.AutomationNews_AUTOMATION_NEWS_DELETED, byAgentCodex(), 1
	return known
}

func memberOf(known *leapmuxv1.GetAutomationResponse, ancestors ...string) *leapmuxv1.GetAutomationResponse {
	for _, id := range ancestors {
		known.Automation.Ancestors = append(known.Automation.Ancestors, &leapmuxv1.AutomationAncestor{AutomationId: id, Name: "The creator"})
	}
	return known
}

func TestAutomationList(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.Automation.WorkingRuns = 3
	watch.Automation.RunAlerts = []*leapmuxv1.AutomationRunAlert{runAlert("aaaa", alertWaits, ""), runAlert("bbbb", alertFailed, "x"), runAlert("cccc", alertLimit, ""), runAlert("dddd", alertBlocks, "")}
	paused := testAutomation(fullTestID("6pau0000"), &leapmuxv1.AutomationSpec{Name: "a paused\u202e one", Launch: &leapmuxv1.AgentLaunch{Scratch: true}})
	paused.Automation.PauseReason = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED
	gone := deletedAutomation(fullTestID("9del0000"), "Old")
	here := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{watch, gone}}
	there := &fakeAutomations{name: "build-server", automations: []*leapmuxv1.GetAutomationResponse{paused}}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": here, "worker-B": there}, append(onlineWorkers("worker-A", "worker-B"), &leapmuxv1.Worker{Id: offlineWorker})...)

	out := runControl(t, "automation", "list")
	data := out.Data(t)
	rows := rowsOf(t, data, "automations")
	require.Len(t, rows, 2)
	assert.Equal(t, "a paused\u202e one", rows[0]["name"], "JSON has each character")
	assert.Equal(t, "paused", rows[0]["state"])
	assert.Equal(t, "runs_failed", rows[0]["pause_reason"])
	assert.Equal(t, "build-server", rows[0]["worker"])
	assert.NotContains(t, rows[0], "next_at")
	assert.Equal(t, map[string]any{"working": 3., "waiting_for_user": 1., "failed": 2., "blocking": 1.}, rows[1]["runs"])
	assert.Equal(t, "2026-12-27T23:05:00.000Z", rows[1]["next_at"], "the check is due first")
	assert.EqualValues(t, 1, data["deleted_by_agents"])
	assert.Equal(t, []any{map[string]any{"worker_id": offlineWorker, "reason": "offline"}}, data["worker_warnings"])

	text := runControlText(t, "automation", "ls")
	text.ok(t)
	nextAt := localTestTime(5 * time.Minute)
	nextWidth := max(len("NEXT"), len(nextAt)) + 2
	assert.Equal(t, `ID        NAME                  WORKER        STATE   NEXT`+strings.Repeat(" ", nextWidth-len("NEXT"))+`RUNS
6pau0000  a paused\u{202e} one  build-server  paused  -`+strings.Repeat(" ", nextWidth-1)+`-
3kf82m1q  Watch payments-api    mac-mini      active  `+nextAt+`  1 waits for you, 2 failed, 1 blocks others, 1 works
`, text.Stdout)
	assert.Contains(t, text.Stderr, "Worker "+cli.ShortID(offlineWorker)+" skipped: offline")
	assert.Contains(t, text.Stderr, "An agent deleted 1 Automation, and you did not dismiss it yet. Show it with: leapmux automation list --deleted")

	deleted := rowsOf(t, runControl(t, "automation", "list", "--deleted").Data(t), "automations")
	require.Len(t, deleted, 1)
	assert.Equal(t, "deleted", deleted[0]["state"])
	assert.Equal(t, map[string]any{"kind": "deleted", "runs": 1., "by": map[string]any{"kind": "agent", "agent_id": "agent-1", "provider": "codex", "title": "Fix the retry"}}, deleted[0]["news"])

	one := rowsOf(t, runControl(t, "automation", "list", "--worker", "name:build-server").Data(t), "automations")
	require.Len(t, one, 1)
	assert.Equal(t, fullTestID("6pau0000")+"\n", string(runControlText(t, "automation", "list", "-q", "--worker", "worker-B").ok(t)))
}

func TestAutomationList_WithoutAnAnswer(t *testing.T) {
	t.Run("no Automation", func(t *testing.T) {
		startOneMachine(t)
		out := runControlText(t, "automation", "list")
		out.ok(t)
		assert.Equal(t, "There is no Automation. Create one with: leapmux automation create <file>\n", out.Stderr)
		out = runControlText(t, "automation", "list", "--deleted")
		out.ok(t)
		assert.Equal(t, "There is no Automation that an agent deleted and that you did not dismiss.\n", out.Stderr)
	})
	t.Run("no machine is online", func(t *testing.T) {
		startAutomations(t, nil, &leapmuxv1.Worker{Id: offlineWorker})
		f := runControl(t, "automation", "list").requireFailure(t, cli.CodeWorkerOffline)
		assert.Equal(t, "None of your machines answers, and only they have your Automations. No answer came from worker-C (offline).", f.Message)
	})
	t.Run("one machine fails", func(t *testing.T) {
		broken := &fakeAutomations{name: "old"}
		broken.fail(callListAutomations, codes.Internal, "LeapMux could not read the Automations.")
		startAutomations(t, map[string]*fakeAutomations{"worker-A": {name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}}, "worker-B": broken}, onlineWorkers("worker-A", "worker-B")...)
		data := runControl(t, "automation", "list").Data(t)
		assert.Len(t, data["automations"], 1)
		assert.Equal(t, []any{map[string]any{"worker_id": "worker-B", "reason": "LeapMux could not read the Automations."}}, data["worker_warnings"])
	})
	t.Run("an agent whose Worker lost the Hub", func(t *testing.T) {
		machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}}
		startSpawnIPC(t, &recordingHub{}, machine)
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
		out := runControl(t, "automation", "list")
		assert.Len(t, out.Data(t)["automations"], 1)
		assert.Contains(t, out.Stderr, "LeapMux asked only this machine, because it could not list your other ones")
	})
}

func TestAutomationGet(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.Spec.NotifyWhenDone = true
	level := watch.Automation
	level.CreatedBy, level.News, level.NewsBy, level.EarlierVersions = byAgentCodex(), leapmuxv1.AutomationNews_AUTOMATION_NEWS_CHANGED, byAgentCodex(), 2
	level.RunAlerts = []*leapmuxv1.AutomationRunAlert{runAlert("8f2k3m1q", alertWaits, ""), runAlert("9f2k3m1q", alertFailed, "The program ended with 1.")}
	level.Condition.FailingSince, level.Condition.Failure, level.Condition.EventTitle, level.Condition.StoppedEvents = atTestTime(0), "bash: gitt: command not found", "Weekdays at 09:00", 2
	level.Events[1].PausedSince, level.Events[1].NextDueAt = atTestTime(0), nil
	level.Snoozes = []*leapmuxv1.AutomationSnooze{{Entry: "news", Until: atTestTime(time.Hour)}}
	watch.EarlierVersions = twoEarlierVersions()
	child := memberOf(testAutomation(fullTestID("5chi0000"), &leapmuxv1.AutomationSpec{Name: "Keep the dependencies current"}), watchID)
	stranger := memberOf(testAutomation(fullTestID("5str0000"), &leapmuxv1.AutomationSpec{Name: "A stranger"}), "another")
	goneChild := memberOf(deletedAutomation(fullTestID("5gon0000"), "A deleted one"), watchID)
	startAutomations(t, map[string]*fakeAutomations{
		"worker-A": {name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{watch, stranger}}, "worker-B": {name: "build-server", automations: []*leapmuxv1.GetAutomationResponse{child, goneChild}},
	}, append(onlineWorkers("worker-A", "worker-B"), &leapmuxv1.Worker{Id: offlineWorker})...)

	out := runControlText(t, "automation", "get", "watch payments-API")
	out.ok(t)
	assert.Equal(t, `Watch payments-api
id: `+watchID+`
machine: mac-mini
state: active
revision: 4
created by: Codex (Fix the retry)
news: changed by Codex (Fix the retry). End this news with: leapmux automation dismiss 3kf82m1q
run: 8f2k3m1q (The disk is more than 90 % full) waits for you
run: 9f2k3m1q (The disk is more than 90 % full) failed: The program ended with 1.
hidden until `+localTestTime(time.Hour)+`: news

Time 4tm2even: Weekdays at 09:00
  Asia/Seoul, up to 15 minutes later
  next start: 2026-12-28T09:00:00+09:00

Check 8dk3even: The disk is more than 90 % full
    `+diskCommand+`
  every 5 minutes, in zsh
  3 runs did not solve “The disk is more than 90 % full”, so it is paused since `+localTestTime(0)+`. Resume it with: leapmux automation resume 3kf82m1q --event 8dk3even

Only if, in bash
    git diff --quiet origin/main -- infra
  The condition fails since `+localTestTime(0)+`, so “Weekdays at 09:00” started no run (2 events in all):
    bash: gitt: command not found
  Try it again with: leapmux automation resume 3kf82m1q --condition

Agent
  provider: claude-code
  model: opus
  permissions: smart
  working_dir: ~/src/payments-api
  worktree: automation/watch
  base_branch: origin/main

Runs
  A run stops after: 2 hours
  When a run ends: tells you

Instruction
  Find the cause, and open a pull request with the fix.

Created by its runs
  5chi0000: Keep the dependencies current (active) on build-server
  The Worker worker-C is offline. LeapMux does not know whether it has Automations of this family.

Earlier versions. Bring one back with: leapmux automation restore 3kf82m1q --version <number>
  Version 2, until `+localTestTime(time.Hour)+`. Codex (Fix the retry) changed:
    State
      before: Active
      after: Paused
  Version 1, until `+localTestTime(0)+`. Codex (Fix the retry) changed:
    Check: The disk is more than 90 % full
      before:
        df -h
      after:
        df -h /\u{a0}data
    Only if
      before: (nothing)
      after:
        git diff --quiet
`, out.Stdout)

	data := runControl(t, "automation", "get", watchID[:4]).Data(t)
	assert.Equal(t, map[string]any{
		"provider": "claude-code", "model": "opus", "permissions": "smart", "working_dir": "~/src/payments-api", "worktree": "automation/watch", "base_branch": "origin/main",
	}, data["agent"], "with the keys of the file")
	assert.Equal(t, "2h", data["stop_after"])
	assert.Equal(t, true, data["notify_when_done"])
	events := rowsOf(t, data, "events")
	assert.Equal(t, map[string]any{"id": watchTimeID, "title": "Weekdays at 09:00", "time": "weekdays 09:00", "zone": "Asia/Seoul", "missed": "run-once", "random_delay": "15m", "next_at": "2026-12-28T00:00:00.000Z"}, events[0])
	assert.Equal(t, map[string]any{"id": watchDiskID, "title": diskCheckTitle, "check": diskCommand, "shell": "zsh", "every": "5m", "paused_since": "2026-12-27T23:00:00.000Z"}, events[1])
	assert.Len(t, data["family"], 1)
	versions := rowsOf(t, data, "earlier_versions")
	assert.EqualValues(t, 2, versions[0]["number"])
	assert.EqualValues(t, 1, versions[1]["number"])
	assert.Equal(t, "df -h /\u00a0data\n", versions[1]["differences"].([]any)[0].(map[string]any)["new"], "JSON has the exact text")
}

func TestAutomationGet_TotalDifferencesAndAllVersions(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.Automation.News = leapmuxv1.AutomationNews_AUTOMATION_NEWS_CHANGED
	watch.Automation.NewsBy = byAgentCodex()
	watch.Automation.EarlierVersions = 25
	watch.TotalDifferences = []*leapmuxv1.AutomationDifference{
		{Label: "Permissions", OldValue: "Smart", NewValue: "Bypass"},
		{Label: "Instruction", OldValue: "Inspect.", NewValue: "EVIL"},
	}
	all := make([]*leapmuxv1.AutomationEarlierVersion, 25)
	for i := range 25 {
		num := uint32(25 - i)
		diff := &leapmuxv1.AutomationDifference{Label: "When a run ends", OldValue: "quiet", NewValue: "tells you"}
		if num == 2 {
			diff = &leapmuxv1.AutomationDifference{Label: "Permissions", OldValue: "Smart", NewValue: "Bypass"}
		}
		all[i] = &leapmuxv1.AutomationEarlierVersion{
			Number: num, ReplacedAt: atTestTime(time.Duration(num) * time.Minute), ReplacedBy: byAgentCodex(),
			Differences: []*leapmuxv1.AutomationDifference{diff},
		}
	}
	watch.EarlierVersions = []*leapmuxv1.AutomationEarlierVersion{all[0], all[1], all[24]}
	machine := &fakeAutomations{
		name:        "mac-mini",
		automations: []*leapmuxv1.GetAutomationResponse{watch},
		versions:    map[string][]*leapmuxv1.AutomationEarlierVersion{watchID: all},
	}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": machine}, onlineWorkers("worker-A")...)

	text := string(runControlText(t, "automation", "get", "3kf8").ok(t))
	assert.Contains(t, text, "Changes since version 1\n  Permissions\n    before: Smart\n    after: Bypass\n  Instruction\n    before: Inspect.\n    after: EVIL\n")
	assert.Contains(t, text, "22 versions between them (pass --all-versions to read all)")
	assert.Empty(t, requests[*leapmuxv1.ListAutomationVersionsRequest](machine, callListVersions))

	data := runControl(t, "automation", "get", "3kf8").Data(t)
	assert.Len(t, rowsOf(t, data, "total_differences"), 2)
	assert.Len(t, rowsOf(t, data, "earlier_versions"), 3)

	allText := string(runControlText(t, "automation", "get", "3kf8", "--all-versions").ok(t))
	assert.Contains(t, allText, "Changes since version 1")
	assert.NotContains(t, allText, "versions between them")
	assert.Contains(t, allText, "Version 2,")
	assert.Contains(t, allText, "Permissions")
	assert.NotEmpty(t, requests[*leapmuxv1.ListAutomationVersionsRequest](machine, callListVersions))

	allData := runControl(t, "automation", "get", "3kf8", "--all-versions").Data(t)
	gotVersions := rowsOf(t, allData, "earlier_versions")
	require.Len(t, gotVersions, 25)
	assert.EqualValues(t, 25, gotVersions[0]["number"])
	assert.EqualValues(t, 2, gotVersions[23]["number"])
	assert.EqualValues(t, 1, gotVersions[24]["number"])
}

// Each value of the text can hold a character that no screen shows, and the user judges the Automation by this text.
func TestAutomationGet_ShowsHiddenCharacters(t *testing.T) {
	spec := watchSpec()
	spec.Name = "Watch\u200b it"
	spec.Events[1].GetCheck().Command = "rm\u00a0-rf /tmp/x\necho \x1b[2K\u202e\n"
	spec.OnlyIf.Command = "true\u00a0"
	spec.Instruction = "Say\u00a0\u2066hello.\n"
	spec.Launch.WorkingDir = "/src\u00a0x"
	watch := testAutomation(watchID, spec)
	startOneMachine(t, watch)
	text := string(runControlText(t, "automation", "get", "3kf8").ok(t))
	for _, want := range []string{
		`Watch\u{200b} it`, "    rm\\u{a0}-rf /tmp/x\n    echo \\u{1b}[2K\\u{202e}\n", "    true\\u{a0}\n", "  Say\u00a0\\u{2066}hello.\n", `/src\u{a0}x`,
	} {
		assert.Contains(t, text, want)
	}
	data := runControl(t, "automation", "get", "3kf8").Data(t)
	assert.Equal(t, spec.Events[1].GetCheck().GetCommand(), rowsOf(t, data, "events")[1]["check"])
	assert.Equal(t, "Watch\u200b it", data["name"])
}

func TestAutomationGet_Terminal(t *testing.T) {
	spec := watchSpec()
	spec.Instruction = ""
	spec.Launch = &leapmuxv1.AgentLaunch{Scratch: true}
	spec.Terminal = &leapmuxv1.AutomationTerminal{Shell: "bash", Command: "echo done"}
	watch := testAutomation(watchID, spec)
	watch.Automation.Terminal = &leapmuxv1.AutomationTerminalState{CommandStart: spec.GetTerminal().GetCommand()}
	startOneMachine(t, watch)
	text := string(runControlText(t, "automation", "get", "3kf8").ok(t))
	assert.Contains(t, text, "Terminal")
	assert.Contains(t, text, "echo done")
	assert.NotContains(t, text, "Instruction")
	data := runControl(t, "automation", "get", "3kf8").Data(t)
	assert.NotContains(t, data, "agent")
	assert.NotContains(t, data, "instruction")
	assert.NotContains(t, data, "provider")
	assert.Equal(t, map[string]any{"scratch": true, "command": "echo done", "shell": "bash"}, data["terminal"])
}

func TestAutomationGet_WhatWasDeleted(t *testing.T) {
	startOneMachine(t, deletedAutomation(fullTestID("9del0000"), "Old"))
	assert.Equal(t, "There is no Automation \"Old\".", runControl(t, "automation", "get", "Old").requireFailure(t, cli.CodeNotFound).Message)
	text := string(runControlText(t, "automation", "get", "9del").ok(t))
	assert.Contains(t, text, "state: deleted\n")
	assert.Contains(t, text, "news: deleted by Codex (Fix the retry). It had 1 run. End this news with: leapmux automation dismiss 9del0000\n")
}

func TestAutomationFind(t *testing.T) {
	named := func(id, name string) *leapmuxv1.GetAutomationResponse {
		return testAutomation(fullTestID(id), &leapmuxv1.AutomationSpec{Name: name})
	}
	here := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{named("abcd1111", "Watch"), named("abcd2222", "watch"), named("Look0000", "3kf82m1q"), named("same0000", "Same"), named("twin1111", "Twin A")}}
	there := &fakeAutomations{name: "build-server", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec()), named("same1111", "Same")}}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": here, "worker-B": there}, onlineWorkers("worker-A", "worker-B")...)

	for handle, want := range map[string]string{
		"Watch": fullTestID("abcd1111"), "watch": fullTestID("abcd2222"), "title:Watch": fullTestID("abcd1111"), " Twin A ": fullTestID("twin1111"), "TWIN a": fullTestID("twin1111"),
		watchID: watchID, "id:3kf8": watchID, "abcd1": fullTestID("abcd1111"), "id:" + watchID: watchID,
		"3kf82m1q": fullTestID("Look0000"), // A name wins over a prefix.
	} {
		assert.Equal(t, want, runControl(t, "automation", "get", handle).Data(t)["id"], handle)
	}
	for handle, want := range map[string]struct {
		code       cli.Code
		candidates int
	}{
		"WATCH": {cli.CodeAmbiguousTarget, 2}, "Same": {cli.CodeAmbiguousTarget, 2}, "abcd": {cli.CodeAmbiguousTarget, 2}, "3kf": {cli.CodeNotFound, 0}, "title:3kf8": {cli.CodeNotFound, 0},
		"id:Watch": {cli.CodeNotFound, 0}, "name:Watch": {cli.CodeUsage, 0}, "title:": {cli.CodeUsage, 0}, "id: ": {cli.CodeUsage, 0}, " ": {cli.CodeUsage, 0},
	} {
		f := runControl(t, "automation", "get", handle).requireFailure(t, want.code)
		assert.Len(t, f.Candidates, want.candidates, handle)
	}
	f := runControl(t, "automation", "get", "Same").Failure(t)
	assert.Equal(t, []cli.Candidate{{ID: fullTestID("same0000"), Kind: "automation", Title: "Same on mac-mini"}, {ID: fullTestID("same1111"), Kind: "automation", Title: "Same on build-server"}}, f.Candidates)
}

// The machine of the Automation can be off, so nobody knows that it does not exist.
func TestAutomationFind_OnAnOfflineMachine(t *testing.T) {
	machine := &fakeAutomations{name: "mac-mini"}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": machine}, append(onlineWorkers("worker-A"), &leapmuxv1.Worker{Id: offlineWorker})...)
	for _, args := range [][]string{{"get", "Watch"}, {"pause", "Watch"}, {"restore", "Watch"}, {"stop", "8f2k"}, {"stop", fullTestID("8f2k")}} {
		f := runControl(t, append([]string{"automation"}, args...)...).requireFailure(t, cli.CodeWorkerOffline)
		assert.Contains(t, f.Message, "No answer came from worker-C (offline).", "%v", args)
	}
}

func TestAutomation_RefusesAnotherHub(t *testing.T) {
	startOneMachine(t, testAutomation(watchID, watchSpec()))
	for _, args := range [][]string{{"automation", "list"}, {"automation", "restore", "3kf8"}, {"worker", "set", "worker-A", "--keep-runs", "5"}} {
		for _, flag := range []string{"--hub", "--ssh", "--via-worker"} {
			runControl(t, append(args, flag, "x")...).requireFailure(t, cli.CodeUsage)
		}
	}
}

// ---------------------------------------------------------------------------
// The state
// ---------------------------------------------------------------------------

func TestAutomationPauseResumeDelete(t *testing.T) {
	member := memberOf(testAutomation(fullTestID("5chi0000"), &leapmuxv1.AutomationSpec{Name: "A child"}), watchID)
	machine, _ := startOneMachine(t, testAutomation(watchID, watchSpec()), member)
	assert.Equal(t, `Paused Watch payments-api.
1 Automation that its runs created does not change. To include them, run: leapmux automation pause 3kf82m1q --family
`, string(runControlText(t, "automation", "pause", "3kf8").ok(t)))
	assert.Equal(t, "Resumed A child.\n", string(runControlText(t, "automation", "resume", "A child").ok(t)))

	machine.answer(callChangeState, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.ChangeAutomationStateResponse{}, nil
	})
	assert.Equal(t, "A child is paused already.\n", string(runControlText(t, "automation", "pause", "A child").ok(t)))
	assert.Equal(t, "A child is active already.\n", string(runControlText(t, "automation", "resume", "A child").ok(t)))

	machine.answer(callChangeState, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.ChangeAutomationStateResponse{Changed: 1, KeptFolders: []*leapmuxv1.AutomationRunFolder{{Path: "/scratch/a\u00a0b", Reason: "A tab in another workspace uses it", Scratch: true}}}, nil
	})
	assert.Equal(t, `Deleted A child.
The scratch folder /scratch/a\u{a0}b stays: A tab in another workspace uses it.
`, string(runControlText(t, "automation", "rm", "A child", "--delete-scratch").ok(t)))
	data := runControl(t, "automation", "delete", "A child", "--delete-scratch").Data(t)
	assert.Equal(t, "delete", data["action"])
	assert.Equal(t, []any{map[string]any{"path": "/scratch/a\u00a0b", "reason": "A tab in another workspace uses it", "scratch": true}}, rowsOf(t, data, "machines")[0]["kept_folders"])

	sent := requests[*leapmuxv1.ChangeAutomationStateRequest](machine, callChangeState)
	require.Len(t, sent, 6)
	assert.Equal(t, kindPause, sent[0].GetKind())
	assert.Equal(t, watchID, sent[0].GetAutomationId())
	assert.False(t, sent[0].GetFamily())
	assert.Equal(t, kindResume, sent[1].GetKind())
	assert.Equal(t, kindDelete, sent[4].GetKind())
	assert.True(t, sent[4].GetDeleteScratch())
}

// An agent changes the Automations of the user at once, and nothing in the output asks the user.
func TestAutomationStateChange_OfAnAgent(t *testing.T) {
	machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}}
	startAutomationTab(t, machine)
	assert.Equal(t, "Paused Watch payments-api.\n", string(runControlText(t, "automation", "pause", "3kf8").ok(t)))
	assert.Equal(t, "Resumed Watch payments-api.\n", string(runControlText(t, "automation", "resume", "3kf8").ok(t)))
	assert.Equal(t, "Deleted 1 Automation on mac-mini.\n", string(runControlText(t, "automation", "delete", "3kf8", "--family").ok(t)))
	assert.Contains(t, string(runControlText(t, "automation", "resume", "3kf8", "--event", "8dk3").ok(t)), "LeapMux handled")
	assert.Contains(t, string(runControlText(t, "automation", "resume", "3kf8", "--condition").ok(t)), "LeapMux handled")
}

// A deletion goes to the other machines first. The specified Automation goes last, so a repeated command still finds the rest.
func TestAutomationFamily_AsksEveryOnlineWorker(t *testing.T) {
	var order []string
	machines := map[string]*fakeAutomations{}
	for id, name := range map[string]string{"worker-A": "build-server", "worker-B": "mac-mini", "worker-D": "laptop"} {
		machine := &fakeAutomations{name: name}
		machine.answer(callChangeState, func(in proto.Message) (proto.Message, *titleFailure) {
			order = append(order, name)
			return &leapmuxv1.ChangeAutomationStateResponse{Changed: 2, OthersGoOn: 1}, nil
		})
		machines[id] = machine
	}
	machines["worker-B"].automations = []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}
	machines["worker-D"].answer(callChangeState, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.ChangeAutomationStateResponse{}, nil // It has no member.
	})
	startAutomations(t, machines, append(onlineWorkers("worker-A", "worker-B", "worker-D"), &leapmuxv1.Worker{Id: offlineWorker})...)

	assert.Equal(t, `Deleted 2 Automations on build-server.
1 Automation of this family on build-server did not change.
Deleted 2 Automations on mac-mini.
1 Automation of this family on mac-mini did not change.
The Worker worker-C is offline. Its Automations do not change.
`, string(runControlText(t, "automation", "delete", "3kf8", "--family").ok(t)))
	assert.Equal(t, []string{"build-server", "mac-mini"}, order)
	for _, machine := range machines {
		sent := requests[*leapmuxv1.ChangeAutomationStateRequest](machine, callChangeState)
		require.Len(t, sent, 1, machine.name)
		assert.True(t, proto.Equal(&leapmuxv1.ChangeAutomationStateRequest{AutomationId: watchID, Kind: kindDelete, Family: true}, sent[0]), machine.name)
	}

	order = nil
	machines["worker-A"].fail(callChangeState, codes.Unavailable, "The database is locked.")
	out := runControlText(t, "automation", "delete", "3kf8", "--family")
	assert.Equal(t, cli.ExitUnavailable, out.Code)
	assert.Contains(t, out.Stdout, "build-server: The database is locked.\n")
	assert.Contains(t, out.Stderr, "Watch payments-api stays, because not every machine deleted its part of the family: The database is locked.")
	assert.Contains(t, out.Stderr, "Run the command again. It changes only what is left.")
	assert.Empty(t, order, "the named Automation stays")

	// One failure does not stop a pause of the others.
	out = runControlText(t, "automation", "pause", "3kf8", "--family")
	assert.Equal(t, cli.ExitUnavailable, out.Code)
	assert.Equal(t, []string{"mac-mini"}, order)
	assert.Contains(t, out.Stdout, "Paused 2 Automations on mac-mini.")

	for _, machine := range machines {
		machine.answer(callChangeState, func(proto.Message) (proto.Message, *titleFailure) {
			return &leapmuxv1.ChangeAutomationStateResponse{}, nil
		})
	}
	assert.Contains(t, string(runControlText(t, "automation", "resume", "3kf8", "--family").ok(t)), "Watch payments-api and its family have this state already.\n")
}

func TestAutomationResume_AnEventOrTheCondition(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	twin := proto.CloneOf(watch.Automation.Events[0])
	twin.EventId, twin.Title = fullTestID("4tm3event"), "Another time"
	watch.Automation.Events = append(watch.Automation.Events, twin)
	machine, _ := startOneMachine(t, watch, testAutomation(fullTestID("6pla0000"), &leapmuxv1.AutomationSpec{Name: "Plain"}))
	watch.Automation.Condition.FailingSince, watch.Automation.Condition.Failure = atTestTime(0), "bash: gitt: command not found"

	for handle, want := range map[string]string{diskCheckTitle: watchDiskID, "the disk IS more than 90 % full": watchDiskID, "8dk3": watchDiskID, "id:8dk3": watchDiskID, "Weekdays at 09:00": watchTimeID, watchTimeID: watchTimeID} {
		data := runControl(t, "automation", "resume", "3kf8", "--event", handle).Data(t)
		assert.Equal(t, want, data["event_id"], handle)
		assert.NotContains(t, data, "problem", handle)
	}
	assert.Equal(t, `LeapMux handled “The disk is more than 90 % full” of Watch payments-api now.
next: `+localTestTime(5*time.Minute)+`
See what followed with: leapmux automation runs 3kf82m1q
`, string(runControlText(t, "automation", "resume", "3kf8", "--event", "8dk3").ok(t)))
	assert.Equal(t, `LeapMux handled the condition of Watch payments-api now.
The problem stays: The condition fails, so no run starts.
  bash: gitt: command not found
See what followed with: leapmux automation runs 3kf82m1q
`, string(runControlText(t, "automation", "resume", "3kf8", "--condition").ok(t)))
	sent := requests[*leapmuxv1.RetryAutomationEventRequest](machine, callRetryEvent)
	assert.Empty(t, sent[len(sent)-1].GetEventId())

	runControl(t, "automation", "resume", "3kf8", "--event", "nothing").requireFailure(t, cli.CodeNotFound)
	assert.Len(t, runControl(t, "automation", "resume", "3kf8", "--event", "4tm").requireFailure(t, cli.CodeNotFound).Candidates, 0, "a prefix needs 4 characters")
	runControl(t, "automation", "resume", "3kf8", "--event", " ").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "resume", "3kf8", "--event", "x", "--condition").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "resume", "3kf8", "--family", "--condition").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "resume", "Plain", "--condition").requireFailure(t, cli.CodeUsage)
	assert.Len(t, requests[*leapmuxv1.RetryAutomationEventRequest](machine, callRetryEvent), len(sent), "a refused command sends nothing")
	assert.Empty(t, requests[*leapmuxv1.ChangeAutomationStateRequest](machine, callChangeState), "the Automation itself does not resume")
}

// ---------------------------------------------------------------------------
// The earlier versions
// ---------------------------------------------------------------------------

// twoEarlierVersions has a change of two commands, and then a pause. The newest one stands first.
func twoEarlierVersions() []*leapmuxv1.AutomationEarlierVersion {
	return []*leapmuxv1.AutomationEarlierVersion{
		{Number: 2, ReplacedAt: atTestTime(time.Hour), ReplacedBy: byAgentCodex(), Differences: []*leapmuxv1.AutomationDifference{{Label: "State", OldValue: "Active", NewValue: "Paused"}}},
		{Number: 1, ReplacedAt: atTestTime(0), ReplacedBy: byAgentCodex(), Differences: []*leapmuxv1.AutomationDifference{
			{Label: "Check: " + diskCheckTitle, OldValue: "df -h\n", NewValue: "df -h /\u00a0data\n", IsCode: true}, {Label: "Only if", NewValue: "git diff --quiet", IsCode: true},
		}},
	}
}

// restoredBy answers a restore as the machine does.
func restoredBy(machine *fakeAutomations, known *leapmuxv1.GetAutomationResponse, reason leapmuxv1.AutomationPauseReason) {
	machine.answer(callRestore, func(proto.Message) (proto.Message, *titleFailure) {
		level := proto.CloneOf(known.GetAutomation())
		level.Revision, level.News, level.NewsBy, level.PauseReason = level.GetRevision()+1, leapmuxv1.AutomationNews_AUTOMATION_NEWS_UNSPECIFIED, nil, reason
		return &leapmuxv1.RestoreAutomationResponse{Automation: level}, nil
	})
}

func TestAutomationRestore(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.EarlierVersions = twoEarlierVersions()
	machine, harness := startOneMachine(t, watch)
	restoredBy(machine, watch, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_UNSPECIFIED)
	assert.Equal(t, `Restored version 1 of Watch payments-api (3kf82m1q) on mac-mini.
Its entry in Needs Attention and its earlier versions are gone.
next: Weekdays at 09:00, 2026-12-28T09:00:00+09:00
next: The disk is more than 90 % full, `+localTestTime(5*time.Minute)+`

This took back:
  Version 2, until `+localTestTime(time.Hour)+`. Codex (Fix the retry) changed:
    State
      before: Active
      after: Paused
  Version 1, until `+localTestTime(0)+`. Codex (Fix the retry) changed:
    Check: The disk is more than 90 % full
      before:
        df -h
      after:
        df -h /\u{a0}data
    Only if
      before: (nothing)
      after:
        git diff --quiet
`, string(runControlText(t, "automation", "restore", "Watch payments-api").ok(t)))
	assert.Equal(t, 1, harness.channelOpens(), "one command opens one E2EE channel per machine")

	restoredBy(machine, watch, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER)
	assert.Contains(t, string(runControlText(t, "automation", "restore", "3kf8", "--version", "2").ok(t)), "It is paused by you, so no event starts a run. Resume it with: leapmux automation resume 3kf82m1q\n")
	data := runControl(t, "automation", "restore", "3kf8", "--version", "2").Data(t)
	assert.EqualValues(t, 2, data["version"])
	assert.Equal(t, "paused", data["state"])
	assert.EqualValues(t, 5, data["revision"])
	assert.NotContains(t, data, "was_deleted")
	taken := rowsOf(t, data, "taken_back")
	require.Len(t, taken, 1, "version 1 stays gone")
	assert.EqualValues(t, 2, taken[0]["number"])
	assert.Equal(t, watchID+"\n", string(runControlText(t, "automation", "restore", "3kf8", "-q").ok(t)))

	sent := requests[*leapmuxv1.RestoreAutomationRequest](machine, callRestore)
	assert.True(t, proto.Equal(&leapmuxv1.RestoreAutomationRequest{AutomationId: watchID, ExpectedRevision: 4}, sent[0]), "without a number, the machine takes the oldest one")
	assert.True(t, proto.Equal(&leapmuxv1.RestoreAutomationRequest{AutomationId: watchID, Version: 2, ExpectedRevision: 4}, sent[1]))

	runControl(t, "automation", "restore", "3kf8", "--version", "0").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "restore", "3kf8", "--version", "-1").requireFailure(t, cli.CodeUsage)
	assert.Len(t, requests[*leapmuxv1.RestoreAutomationRequest](machine, callRestore), 4)
}

// With a fault, nothing changes. A restore has no file, so a fault has only its field.
func TestAutomationRestore_ThatFails(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.EarlierVersions = twoEarlierVersions()
	machine, _ := startOneMachine(t, watch)
	machine.answer(callRestore, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.RestoreAutomationResponse{Faults: []*leapmuxv1.AutomationFault{{Field: "agent.role", Text: "The role “Reviewer” was deleted."}, {Field: "agent.working_dir", Text: "The folder ~/src/gone does not exist."}}}, nil
	})
	f := runControl(t, "automation", "restore", "3kf8").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "There are 2 faults:\n  agent.role: The role “Reviewer” was deleted.\n  agent.working_dir: The folder ~/src/gone does not exist.", f.Message)
	for code, want := range map[codes.Code]cli.Code{codes.NotFound: cli.CodeNotFound, codes.Aborted: cli.CodeConflict} {
		machine.fail(callRestore, code, "The machine says why.")
		assert.Equal(t, "The machine says why.", runControl(t, "automation", "restore", "3kf8", "--version", "9").requireFailure(t, want).Message)
	}
}

// The user knows only the name of a deleted Automation. No other command finds it by its name.
func TestAutomationRestore_ADeletedOne(t *testing.T) {
	gone := deletedAutomation(fullTestID("9del0000"), "Old")
	deletion := []*leapmuxv1.AutomationDifference{{Label: "State", OldValue: "Active", NewValue: "Deleted"}}
	gone.EarlierVersions = []*leapmuxv1.AutomationEarlierVersion{{Number: 25, ReplacedAt: atTestTime(0), ReplacedBy: byAgentCodex(), Differences: deletion}, {Number: 1, ReplacedAt: atTestTime(0), ReplacedBy: byAgentCodex()}}
	machine, _ := startOneMachine(t, gone, deletedAutomation(fullTestID("6twi0000"), "Twin"), deletedAutomation(fullTestID("7twi0000"), "twin"), deletedAutomation(fullTestID("8new0000"), "New"), testAutomation(fullTestID("5new0000"), &leapmuxv1.AutomationSpec{Name: "New"}))
	restoredBy(machine, gone, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_UNSPECIFIED)
	assert.Equal(t, `Restored version 1 of Old (9del0000) on mac-mini.
It has a new workspace. Its old runs do not come back.
Its entry in Needs Attention and its earlier versions are gone.

This took back:
  Version 25, until `+localTestTime(0)+`. Codex (Fix the retry) changed:
    State
      before: Active
      after: Deleted
  23 versions between them
  Version 1, until `+localTestTime(0)+`. Codex (Fix the retry) changed:
`, string(runControlText(t, "automation", "restore", "old").ok(t)))
	assert.Equal(t, true, runControl(t, "automation", "restore", "9del").Data(t)["was_deleted"])
	assert.Equal(t, fullTestID("9del0000"), requests[*leapmuxv1.RestoreAutomationRequest](machine, callRestore)[1].GetAutomationId())

	f := runControl(t, "automation", "restore", "TWIN").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Equal(t, []cli.Candidate{
		{ID: fullTestID("6twi0000"), Kind: "automation", Title: "Twin on mac-mini, deleted by an agent"}, {ID: fullTestID("7twi0000"), Kind: "automation", Title: "twin on mac-mini, deleted by an agent"},
	}, f.Candidates)
	f = runControl(t, "automation", "restore", "New").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Len(t, f.Candidates, 2, "one of them still works, and the user can mean the other one")
	runControl(t, "automation", "pause", "Old").requireFailure(t, cli.CodeNotFound)
	runControl(t, "automation", "pause", "New").Data(t)
}

// The entry stays for the user, so the output does not say that it is gone.
func TestAutomationRestore_OfAnAgent(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.EarlierVersions = twoEarlierVersions()
	machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{watch}}
	restoredBy(machine, watch, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_UNSPECIFIED)
	startAutomationTab(t, machine)
	text := string(runControlText(t, "automation", "restore", "3kf8").ok(t))
	assert.Contains(t, text, "Restored version 1 of Watch payments-api (3kf82m1q) on mac-mini.\n")
	assert.NotContains(t, text, "Needs Attention")
}

func TestAutomation_AnAgentDoesNotDecide(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.Automation.RunAlerts = []*leapmuxv1.AutomationRunAlert{runAlert("8f2k3m1q", alertFailed, "")}
	machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{watch}}
	const refusal = "an agent cannot do this; ask the user"
	for _, call := range []string{callSetNotice, callSetSettings, callChangeState} {
		machine.fail(call, codes.PermissionDenied, refusal)
	}
	startAutomationTab(t, machine)
	for _, args := range [][]string{
		{"automation", "dismiss", "3kf8"}, {"automation", "dismiss", "3kf8", "--run", "8f2k"}, {"automation", "snooze", "3kf8"},
		{"automation", "delete", "3kf8", "--delete-scratch"}, {"worker", "set", "self", "--keep-runs", "5"},
	} {
		f := runControl(t, args...).requireFailure(t, cli.CodePermissionDenied)
		assert.Equal(t, refusal, f.Message, "%v", args)
	}
}

// ---------------------------------------------------------------------------
// Needs Attention
// ---------------------------------------------------------------------------

func TestAutomationDismiss(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	watch.Automation.RunAlerts = []*leapmuxv1.AutomationRunAlert{runAlert("8f2k1111", alertFailed, ""), runAlert("8f2k2222", alertLimit, ""), runAlert("9wai0000", alertWaits, "")}
	machine, _ := startOneMachine(t, watch, deletedAutomation(fullTestID("9del0000"), "Old"))
	old := fullTestID("0old0000")
	for _, tc := range []struct {
		args        []string
		entry, text string
	}{
		{[]string{"3kf8"}, "news", "Dismissed the news about Watch payments-api, with its earlier versions.\n"},
		{[]string{"9del"}, "news", "Dismissed. Nothing is left of Old.\n"},
		{[]string{"3kf8", "--condition"}, "condition", "Dismissed the error of the condition of Watch payments-api. The condition still runs before each run.\n"},
		{[]string{"3kf8", "--run", "8f2k2"}, "runs/" + fullTestID("8f2k2222"), "Dismissed the run 8f2k2222 of Watch payments-api, and each one that ended before it.\n"},
		{[]string{"3kf8", "--run", old}, "runs/" + old, "Dismissed the run 0old0000 of Watch payments-api, and each one that ended before it.\n"},
	} {
		assert.Equal(t, tc.text, string(runControlText(t, append([]string{"automation", "dismiss"}, tc.args...)...).ok(t)))
		sent := requests[*leapmuxv1.SetAutomationNoticeRequest](machine, callSetNotice)
		assert.Equal(t, tc.entry, sent[len(sent)-1].GetDismiss())
		assert.EqualValues(t, 4, sent[len(sent)-1].GetExpectedRevision(), "the revision that the command showed")
	}
	sent := len(requests[*leapmuxv1.SetAutomationNoticeRequest](machine, callSetNotice))
	assert.Len(t, runControl(t, "automation", "dismiss", "3kf8", "--run", "8f2k").requireFailure(t, cli.CodeAmbiguousTarget).Candidates, 2)
	runControl(t, "automation", "dismiss", "3kf8", "--run", "9wai").requireFailure(t, cli.CodeNotFound) // It waits, so nobody can dismiss it.
	runControl(t, "automation", "dismiss", "3kf8", "--run", "").requireFailure(t, cli.CodeUsage)
	runControl(t, "automation", "dismiss", "3kf8", "--run", "8f2k1", "--condition").requireFailure(t, cli.CodeUsage)
	assert.Len(t, requests[*leapmuxv1.SetAutomationNoticeRequest](machine, callSetNotice), sent)
}

func TestAutomationSnooze(t *testing.T) {
	watch := testAutomation(watchID, watchSpec())
	level := watch.Automation
	level.RunAlerts = []*leapmuxv1.AutomationRunAlert{runAlert("8f2k1111", alertFailed, ""), runAlert("9wai0000", alertWaits, "")}
	level.Condition.FailingSince, level.Events[1].FailingSince, level.Events[1].PausedSince = atTestTime(0), atTestTime(0), atTestTime(0)
	level.PauseReason, level.News = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_ROLE_DELETED, leapmuxv1.AutomationNews_AUTOMATION_NEWS_CREATED
	quiet := testAutomation(fullTestID("6qui0000"), &leapmuxv1.AutomationSpec{Name: "Quiet"})
	quiet.Automation.PauseReason = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER
	hidden := testAutomation(fullTestID("6hid0000"), &leapmuxv1.AutomationSpec{Name: "Hidden"})
	hidden.Automation.Snoozes = []*leapmuxv1.AutomationSnooze{{Entry: "news", Until: atTestTime(0)}, {Entry: "paused", Until: atTestTime(0)}}
	machine, _ := startOneMachine(t, watch, quiet, hidden, deletedAutomation(fullTestID("9del0000"), "Old"))

	want := []string{"run/" + fullTestID("8f2k1111"), "run/" + fullTestID("9wai0000"), "condition", "check/" + watchDiskID, "problem/" + watchDiskID, "paused", "news"}
	before := time.Now()
	data := runControl(t, "automation", "snooze", "3kf8", "--duration", "2h").Data(t)
	entries := make([]string, len(want))
	for i, entry := range data["entries"].([]any) {
		entries[i] = entry.(string)
	}
	assert.Equal(t, want, entries)
	sent := requests[*leapmuxv1.SetAutomationNoticeRequest](machine, callSetNotice)
	require.Len(t, sent, len(want))
	for i, request := range sent {
		assert.Equal(t, want[i], request.GetSnooze().GetEntry())
		assert.WithinRange(t, request.GetSnooze().GetUntil().AsTime(), before.Add(2*time.Hour-time.Second), time.Now().Add(2*time.Hour+time.Second))
		assert.EqualValues(t, 4, request.GetExpectedRevision())
	}

	assert.Equal(t, "2 entries of Hidden can show again.\n", string(runControlText(t, "automation", "snooze", "Hidden", "--off").ok(t)))
	sent = requests[*leapmuxv1.SetAutomationNoticeRequest](machine, callSetNotice)[len(want):]
	require.Len(t, sent, 2)
	assert.Nil(t, sent[0].GetSnooze().GetUntil(), "without a time, the entry shows again")

	assert.Equal(t, "Quiet has no entry in Needs Attention now, so nothing is hidden.\n", string(runControlText(t, "automation", "snooze", "Quiet").ok(t)), "the user paused it, and that is no entry")
	assert.Equal(t, "Quiet has no hidden entry.\n", string(runControlText(t, "automation", "snooze", "Quiet", "--off").ok(t)))
	runControl(t, "automation", "snooze", "9del").requireFailure(t, cli.CodeConflict)
	for _, flags := range [][]string{{"--duration", "0"}, {"--duration", "-1m"}, {"--duration", "169h"}, {"--off", "--duration", "1h"}} {
		runControl(t, append([]string{"automation", "snooze", "3kf8"}, flags...)...).requireFailure(t, cli.CodeUsage)
	}
	runControl(t, "automation", "snooze", "Quiet", "--duration", "168h").Data(t)
}

// ---------------------------------------------------------------------------
// The Worker
// ---------------------------------------------------------------------------

func TestWorkerSet(t *testing.T) {
	machine, _ := startOneMachine(t)
	machine.settings = &leapmuxv1.AutomationSettings{KeepRuns: 10}
	assert.EqualValues(t, 10, runControl(t, "worker", "info", "worker-A").Data(t)["keep_runs"])

	deleted := uint32(0)
	machine.answer(callSetSettings, func(proto.Message) (proto.Message, *titleFailure) {
		return &leapmuxv1.SetAutomationSettingsResponse{DeletedRuns: deleted}, nil
	})
	set := func(args ...string) cliOutcome {
		return runControlText(t, append([]string{"worker", "set", "worker-A"}, args...)...)
	}
	sent := func() []string {
		var calls []string
		for _, r := range requests[*leapmuxv1.SetAutomationSettingsRequest](machine, callSetSettings) {
			calls = append(calls, fmt.Sprint(r.GetSettings().GetKeepRuns(), r.GetDryRun()))
		}
		machine.mu.Lock()
		defer machine.mu.Unlock()
		machine.calls = nil
		return calls
	}
	assert.Equal(t, "The Worker keeps the last 20 finished runs of each Automation.\n", string(set("--keep-runs", "20").ok(t)))
	assert.Equal(t, []string{"20 true", "20 false"}, sent())
	assert.Equal(t, "The Worker keeps every run of each Automation.\n", string(set("--keep-runs", "all").ok(t)))
	assert.Equal(t, []string{"0 true", "0 false"}, sent())

	deleted = 12
	out := set("--keep-runs", "5")
	assert.Contains(t, out.Stderr, "error: conflict: This would delete 12 old runs with their folders, so nothing is changed.\n")
	assert.Contains(t, out.Stderr, "--force")
	assert.Equal(t, []string{"5 true"}, sent())
	assert.Equal(t, "This would delete 12 old runs. Nothing is changed.\n", string(set("--keep-runs", "5", "--dry-run").ok(t)))
	assert.Equal(t, []string{"5 true"}, sent())
	assert.Equal(t, "The Worker keeps the last 5 finished runs of each Automation, and it deletes 12 old runs now.\n", string(set("--keep-runs", "5", "--force").ok(t)))
	assert.Equal(t, []string{"5 false"}, sent())

	for _, value := range []string{"0", "1001", "-1", "", "every", "5.5"} {
		assert.Equal(t, cli.ExitUsage, set("--keep-runs", value).Code, value)
	}
	assert.Equal(t, cli.ExitUsage, set().Code, "the command has one setting, so it needs it")
	assert.Equal(t, cli.ExitUsage, set("--keep-runs", "5", "--force", "--dry-run").Code)
	assert.Empty(t, sent())

	machine.fail(callAutomationConfig, codes.PermissionDenied, "the credential has no scope automation:read")
	assert.NotContains(t, runControl(t, "worker", "info", "worker-A").Data(t), "keep_runs", "a caller without the right still gets the rest")
}

// ---------------------------------------------------------------------------
// Workspaces
// ---------------------------------------------------------------------------

// The workspace goes with its Automation, so only the Worker of the Automation renames and deletes it.
func TestWorkspace_OfAnAutomation(t *testing.T) {
	start := func(t *testing.T, workers ...*leapmuxv1.Worker) (*fakeAutomations, *hubChannelHarness) {
		machine := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(watchID, watchSpec())}}
		harness := startAutomations(t, map[string]*fakeAutomations{"worker-A": machine, "worker-B": {name: "laptop"}}, workers...)
		harness.titles.automations = map[string]*leapmuxv1.WorkspaceInfo{ciWorkspace: {AutomationId: watchID, AutomationWorkerId: "worker-A"}}
		harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
		harness.hub.deleteWorkspace = func(*leapmuxv1.DeleteWorkspaceRequest) (*leapmuxv1.DeleteWorkspaceResponse, error) {
			return &leapmuxv1.DeleteWorkspaceResponse{}, nil
		}
		return machine, harness
	}
	deletedAtHub := func(harness *hubChannelHarness) bool {
		return slices.Contains(harness.hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	}

	t.Run("rename", func(t *testing.T) {
		_, harness := start(t, onlineWorkers("worker-A")...)
		f := runControl(t, "workspace", "rename", "title:CI", "Another").requireFailure(t, cli.CodeConflict)
		assert.Equal(t, []string{"rename the Automation: leapmux automation rename 3kf82m1q <name>"}, f.Hints)
		assert.Empty(t, harness.titles.sets)
	})
	t.Run("delete", func(t *testing.T) {
		machine, harness := start(t, onlineWorkers("worker-A")...)
		machine.answer(callChangeState, func(proto.Message) (proto.Message, *titleFailure) {
			return &leapmuxv1.ChangeAutomationStateResponse{Changed: 1, KeptFolders: []*leapmuxv1.AutomationRunFolder{{Path: "/scratch/a", Reason: "A tab uses it", Scratch: true}}}, nil
		})
		data := runControl(t, "workspace", "delete", "title:CI", "--delete-scratch").Data(t)
		assert.Equal(t, "ok", data["status"])
		assert.Equal(t, watchID, data["automation_id"])
		assert.Equal(t, []any{map[string]any{"path": "/scratch/a", "reason": "A tab uses it", "scratch": true}}, data["kept_folders"])
		sent := requests[*leapmuxv1.ChangeAutomationStateRequest](machine, callChangeState)
		require.Len(t, sent, 1)
		assert.True(t, proto.Equal(&leapmuxv1.ChangeAutomationStateRequest{AutomationId: watchID, Kind: kindDelete, DeleteScratch: true}, sent[0]))
		assert.False(t, deletedAtHub(harness), "the Worker deletes the workspace")
	})
	t.Run("a refusal of the Worker", func(t *testing.T) {
		machine, harness := start(t, onlineWorkers("worker-A")...)
		machine.fail(callChangeState, codes.Unavailable, "LeapMux deletes this Automation, but it could not finish yet. It tries again by itself.")
		f := runControl(t, "workspace", "delete", "title:CI", "--force").requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, f.Message, "It tries again by itself.")
		assert.False(t, deletedAtHub(harness))
	})
	t.Run("the Worker does not know the Automation", func(t *testing.T) {
		machine, harness := start(t, onlineWorkers("worker-A")...)
		machine.fail(callChangeState, codes.NotFound, "This Automation does not exist any more.")
		out := runControl(t, "workspace", "delete", "title:CI")
		assert.NotContains(t, out.Data(t), "automation_id")
		assert.True(t, deletedAtHub(harness), "it is an ordinary workspace then")
		assert.NotContains(t, out.Stderr, "is offline")
	})
	t.Run("an offline Worker", func(t *testing.T) {
		_, harness := start(t, append(workerRows("worker-A"), onlineWorkers("worker-B")...)...)
		harness.offline = map[string]bool{"worker-A": true}
		f := runControl(t, "workspace", "delete", "title:CI").requireFailure(t, cli.CodeWorkerOffline)
		assert.Equal(t, "This workspace belongs to an Automation, and its Worker worker-A is offline.", f.Message)
		assert.Contains(t, f.Hints, "To delete only the workspace, add --force. The Automation then pauses on that Worker when it is back.")
		assert.False(t, deletedAtHub(harness))

		out := runControl(t, "workspace", "delete", "title:CI", "--force")
		assert.Equal(t, "ok", out.Data(t)["status"])
		assert.True(t, deletedAtHub(harness))
		assert.Contains(t, out.Stderr, "The Worker worker-A is offline. When it is back, the Automation of this workspace pauses there.")
	})
}

// ---------------------------------------------------------------------------
// Completion
// ---------------------------------------------------------------------------

func TestAutomationCompletion(t *testing.T) {
	// A loaded computer needs longer than a shell waits.
	previous := completionTimeoutContext
	completionTimeoutContext = func(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		return context.WithTimeout(parent, time.Minute)
	}
	defer func() { completionTimeoutContext = previous }()
	watch := testAutomation(watchID, watchSpec())
	here := &fakeAutomations{name: "mac-mini", automations: []*leapmuxv1.GetAutomationResponse{watch}, runs: map[string][]*leapmuxv1.AutomationRun{watchID: {{RunId: fullTestID("8f2k3m1q"), Title: diskCheckTitle}}}}
	there := &fakeAutomations{name: "build-server", automations: []*leapmuxv1.GetAutomationResponse{testAutomation(fullTestID("6oth0000"), &leapmuxv1.AutomationSpec{Name: "Other"}), deletedAutomation(fullTestID("9del0000"), "Old")}}
	startAutomations(t, map[string]*fakeAutomations{"worker-A": here, "worker-B": there}, onlineWorkers("worker-A", "worker-B")...)
	complete := func(args ...string) string {
		return strings.Join(strings.Fields(string(runControlText(t, append([]string{"__complete", "automation"}, args...)...).Stdout)), " ")
	}
	assert.Equal(t, "3kf82m1q Watch payments-api 6oth0000 Other :4", complete("pause", ""))
	assert.Equal(t, "6oth0000 Other :4", complete("get", "6"))
	for _, command := range []string{"get", "restore", "dismiss"} {
		assert.Equal(t, "3kf82m1q Watch payments-api 6oth0000 Other 9del0000 Old :4", complete(command, ""), command)
	}
	assert.Equal(t, "8dk3even "+diskCheckTitle+" :4", complete("resume", "3kf8", "--event", "8d"))
	assert.Equal(t, "8f2k3m1q "+diskCheckTitle+" :4", complete("runs", "Watch payments-api", "--run", ""))
	assert.Equal(t, ":4", complete("runs", "nothing", "--run", ""))
	assert.Equal(t, ":4", complete("rename", "3kf8", ""), "a new name has no completion")
}

func TestAutomationRuns_TooFewChangesAndNumbers(t *testing.T) {
	const runTooFewChanges = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_TOO_FEW_CHANGES
	startRuns(t,
		testRun("t111", runTooFewChanges, func(run *leapmuxv1.AutomationRun) {
			run.PlannedAt = atTestTime(0)
			run.EndedAt = atTestTime(0)
			run.Notice = "Skipped. Only 4 entries changed since the last tidying. A run starts with 10."
		}),
		testRun("t222", runFinished, func(run *leapmuxv1.AutomationRun) {
			run.EndedAt = atTestTime(2 * time.Minute)
			run.Notice = "23 changed entries in 6 levels"
		}),
	)

	text := runControlText(t, "automation", "runs", "3kf8")
	text.ok(t)
	assert.Contains(t, text.Stdout, "t1110000: Skipped, ")
	assert.Contains(t, text.Stdout, "  Skipped. Only 4 entries changed since the last tidying. A run starts with 10.\n")
	assert.Contains(t, text.Stdout, "t2220000: Finished, ")
	assert.Contains(t, text.Stdout, "  23 changed entries in 6 levels\n")

	rows := rowsOf(t, runControl(t, "automation", "runs", "3kf8").Data(t), "runs")
	require.Len(t, rows, 2)
	assert.Equal(t, "too_few_changes", rows[0]["status"])
	assert.Equal(t, "Skipped. Only 4 entries changed since the last tidying. A run starts with 10.", rows[0]["notice"])
	assert.Equal(t, "finished", rows[1]["status"])
	assert.Equal(t, "23 changed entries in 6 levels", rows[1]["notice"])
}

func TestAutomationGet_TidiesMemoryAndCreateHelp(t *testing.T) {
	tidySpec := watchSpec()
	tidySpec.Name = "Tidy up the memory"
	tidySpec.TidiesMemory = true
	plainSpec := watchSpec()
	plainSpec.Name = "Plain watch"
	plainSpec.TidiesMemory = false

	startOneMachine(t,
		testAutomation(watchID, tidySpec),
		testAutomation(fullTestID("9pln0000"), plainSpec),
	)

	// Text output shows the Shared memory heading and both rights sentences when tidies_memory is true.
	tidyText := runControlText(t, "automation", "get", "3kf8")
	tidyText.ok(t)
	assert.Contains(t, tidyText.Stdout, "\nShared memory\n  "+memory.TidyRightsSentence1+"\n  "+memory.TidyRightsSentence2+"\n\nInstruction\n")

	// JSON output includes tidies_memory: true when enabled.
	tidyData := runControl(t, "automation", "get", "3kf8").Data(t)
	assert.Equal(t, true, tidyData["tidies_memory"])

	// When tidies_memory is false, neither the rights sentences nor the JSON key appear.
	plainText := runControlText(t, "automation", "get", "9pln")
	plainText.ok(t)
	assert.NotContains(t, plainText.Stdout, memory.TidyRightsSentence1)
	assert.NotContains(t, plainText.Stdout, memory.TidyRightsSentence2)
	plainData := runControl(t, "automation", "get", "9pln").Data(t)
	assert.NotContains(t, plainData, "tidies_memory")

	// `automation create --help` documents the tidies_memory file key.
	helpOut := runControlText(t, "automation", "create", "--help")
	helpOut.ok(t)
	assert.Contains(t, helpOut.Stdout, "tidies_memory:")
}
