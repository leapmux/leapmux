package cmd

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
)

func TestMemoryTidy_CreateDryRunAndMemoryOff(t *testing.T) {
	machine := newFakeMemory()
	machine.tidyStatus = &leapmuxv1.GetMemoryTidyStatusResponse{
		ChangedEntries:         23,
		ChangedLevels:          6,
		Runs:                   1,
		Repositories:           7,
		RepositoriesWithFolder: 5,
		MinChanges:             10,
		Spec: &leapmuxv1.AutomationSpec{
			Name:         "Tidy up the memory",
			TidiesMemory: true,
			Instruction:  "Tidy up.",
			Launch:       &leapmuxv1.AgentLaunch{Scratch: true, PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART},
			Events:       []*leapmuxv1.AutomationEvent{{Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{Expression: "mon 09:00", TimeZone: "UTC", RunAfterAbsence: true}}}},
		},
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	// Dry run creates nothing and prints YAML with tidies_memory: true.
	dry := runControl(t, "memory", "tidy", "--dry-run", "--time", "sun 08:00", "--provider", "claude").Data(t)
	assert.Equal(t, true, dry["dry_run"])
	assert.Contains(t, dry["file"], "tidies_memory: true")
	assert.Contains(t, dry["file"], "sun 08:00")
	assert.Empty(t, called[*leapmuxv1.SaveAutomationRequest](machine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure))

	// Real run saves Automation and prints the two rights sentences.
	textRes := runControlText(t, "memory", "tidy", "--time", "fri 10:00")
	require.Zero(t, textRes.Code, textRes.Stderr)
	assert.Contains(t, textRes.Stdout, memory.TidyRightsSentence1)
	assert.Contains(t, textRes.Stdout, memory.TidyRightsSentence2)
	assert.Contains(t, textRes.Stdout, "leapmux automation delete")
	saves := called[*leapmuxv1.SaveAutomationRequest](machine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure)
	require.Len(t, saves, 1)
	assert.True(t, saves[0].GetSpec().GetTidiesMemory())
	assert.Equal(t, "fri 10:00", saves[0].GetSpec().GetEvents()[0].GetTime().GetExpression())

	// Memory off fails cleanly.
	machine.set(func() { machine.state.Enabled = false })
	runControl(t, "memory", "tidy").requireFailure(t, cli.CodeConflict)
}

func TestMemoryTidyNextAndCheck(t *testing.T) {
	machine := newFakeMemory()
	machine.tidyNext = &leapmuxv1.NextMemoryTidyPageResponse{
		Text:        "Level: user.\nPage 1 of at most 10 in this run.\n",
		Finished:    false,
		ChangesLeft: 4,
	}
	machine.tidyCheck = &leapmuxv1.CheckMemoryEntryResponse{
		Branch: "main",
		Text:   "This file is data.\n> port=4327\n",
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	nextRes := runControlText(t, "memory", "tidy-next", "--done", "1")
	require.Zero(t, nextRes.Code, nextRes.Stderr)
	assert.Contains(t, nextRes.Stdout, "Page 1 of at most 10")
	reqs := called[*leapmuxv1.NextMemoryTidyPageRequest](machine, leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure)
	require.Len(t, reqs, 1)
	assert.Equal(t, uint32(1), reqs[0].GetDonePage())

	chk := runControlText(t, "memory", "check", "e-1234", "--path", "app.conf")
	require.Zero(t, chk.Code, chk.Stderr)
	assert.Contains(t, chk.Stdout, "Branch: main")
	assert.Contains(t, chk.Stdout, "> port=4327")

	chkSearch := runControlText(t, "memory", "check", "e-1234", "--search", "port")
	require.Zero(t, chkSearch.Code, chkSearch.Stderr)
	checks := called[*leapmuxv1.CheckMemoryEntryRequest](machine, leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure)
	require.Len(t, checks, 2)
	assert.Equal(t, "app.conf", checks[0].GetPath())
	assert.Equal(t, "port", checks[1].GetSearch())

	// Mutual exclusion and missing flags fail with usage error.
	runControl(t, "memory", "check", "e-1234").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "check", "e-1234", "--path", "a", "--search", "b").requireFailure(t, cli.CodeUsage)
}

func TestMemoryTidy_SecondCallConflictsAndDryRunNoticeOnStderr(t *testing.T) {
	machine := newFakeMemory()
	machine.tidyStatus = &leapmuxv1.GetMemoryTidyStatusResponse{
		ChangedEntries:         23,
		ChangedLevels:          6,
		Runs:                   1,
		Repositories:           7,
		RepositoriesWithFolder: 5,
		MinChanges:             10,
		Spec: &leapmuxv1.AutomationSpec{
			Name:         "Tidy up the memory",
			TidiesMemory: true,
			RunLimitMs:   contracts.AutomationRunDefaultMs,
			Instruction:  memory.TidyInstruction,
			Launch:       &leapmuxv1.AgentLaunch{Scratch: true, PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART},
			Events:       []*leapmuxv1.AutomationEvent{{Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{Expression: "mon 09:00", TimeZone: "UTC", RunAfterAbsence: true}}}},
		},
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	// --dry-run emits the "Now: ..." notice on stderr and clean YAML on stdout that round-trips via automationfile.Read.
	dryText := runControlText(t, "memory", "tidy", "--dry-run", "--time", "sun 08:00")
	require.Zero(t, dryText.Code, dryText.Stderr)
	assert.Contains(t, dryText.Stderr, "Now: 23 changed entries in 6 levels (1 run). A run starts with 10.")
	assert.NotContains(t, dryText.Stdout, "Now:")
	parsedFile, err := automationfile.Read([]byte(dryText.Stdout))
	require.NoError(t, err, "dry-run stdout must be valid YAML:\n%s", dryText.Stdout)
	parsedSpec, err := parsedFile.Spec(nil)
	require.NoError(t, err)
	assert.Equal(t, "Tidy up the memory", parsedSpec.GetName())
	assert.True(t, parsedSpec.GetTidiesMemory())
	require.Len(t, parsedSpec.GetEvents(), 1)
	assert.Equal(t, "sun 08:00", parsedSpec.GetEvents()[0].GetTime().GetExpression())

	// First create succeeds; second call fails with conflict and does not save again.
	first := runControlText(t, "memory", "tidy")
	require.Zero(t, first.Code, first.Stderr)
	runControl(t, "memory", "tidy").requireFailure(t, cli.CodeConflict)
	saves := called[*leapmuxv1.SaveAutomationRequest](machine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure)
	assert.Len(t, saves, 1)

	// Invalid --time fails and saves nothing.
	machine.set(func() { machine.automations = nil })
	runControl(t, "memory", "tidy", "--time", "not-a-schedule").requireFailure(t, cli.CodeUsage)
	assert.Len(t, called[*leapmuxv1.SaveAutomationRequest](machine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure), 1)
}

func TestMemoryTidy_SpecEqualityAndAgentCaller(t *testing.T) {
	mkSpec := func() *leapmuxv1.AutomationSpec {
		return &leapmuxv1.AutomationSpec{
			Name:           "Tidy up the memory",
			TidiesMemory:   true,
			NotifyWhenDone: false,
			RunLimitMs:     contracts.AutomationRunDefaultMs,
			Instruction:    memory.TidyInstruction,
			Launch:         &leapmuxv1.AgentLaunch{Scratch: true, PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART},
			Events: []*leapmuxv1.AutomationEvent{{
				Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{
					Expression: "mon 09:00", TimeZone: "UTC", RunAfterAbsence: true,
				}},
			}},
		}
	}

	// Default call saves the exact spec returned by GetMemoryTidyStatus.
	machine := newFakeMemory()
	machine.tidyStatus = &leapmuxv1.GetMemoryTidyStatusResponse{
		ChangedEntries: 12, ChangedLevels: 2, Runs: 1, MinChanges: 10, Spec: mkSpec(),
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	res := runControlText(t, "memory", "tidy")
	require.Zero(t, res.Code, res.Stderr)
	saves := called[*leapmuxv1.SaveAutomationRequest](machine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure)
	require.Len(t, saves, 1)
	assert.True(t, proto.Equal(mkSpec(), saves[0].GetSpec()), "saved spec must match status spec")

	// With --provider and --time, only those two fields differ.
	machine.set(func() {
		machine.automations = nil
		machine.tidyStatus.Spec = mkSpec()
	})
	res = runControlText(t, "memory", "tidy", "--provider", "codex", "--time", "sun 08:00")
	require.Zero(t, res.Code, res.Stderr)
	saves = called[*leapmuxv1.SaveAutomationRequest](machine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure)
	require.Len(t, saves, 2)
	want := mkSpec()
	want.Launch.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	want.Events[0].GetTime().Expression = "sun 08:00"
	assert.True(t, proto.Equal(want, saves[1].GetSpec()), "only provider and schedule should differ")

	// An agent calling from its tab can create the tidying Automation and receives the two rights sentences.
	agentMachine := newFakeMemory()
	agentMachine.byAgent = true
	agentMachine.tidyStatus = &leapmuxv1.GetMemoryTidyStatusResponse{
		ChangedEntries: 12, ChangedLevels: 2, Runs: 1, MinChanges: 10, Spec: mkSpec(),
	}
	startMemoryTab(t, agentMachine)
	agentOut := runControlText(t, "memory", "tidy")
	require.Zero(t, agentOut.Code, agentOut.Stderr)
	assert.Contains(t, agentOut.Stdout, memory.TidyRightsSentence1)
	assert.Contains(t, agentOut.Stdout, memory.TidyRightsSentence2)
	assert.Len(t, called[*leapmuxv1.SaveAutomationRequest](agentMachine, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure), 1)
}

// Every command of the tidying instruction and of a tidy-next page must be plain and parse with known flags.
func TestTidyMemory_CommandsParse(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	m := memory.New([]memory.Version{{
		Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + "e1aa0001", Revision: 1,
			Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{
				Title: "Port 7070", Text: "app.conf sets port 7070.", Level: userLevel(), StatedAt: timestamppb.New(now),
			}},
		},
		ChangeID: "ch-1", ChangedAt: now,
	}}, memory.Options{Now: now})
	pageText, _ := memory.TidyPage(m, memory.NewTidyRun("run-parse", "ag-1"), nil)
	require.NotEmpty(t, pageText)

	// Match each "leapmux memory ..." command up to a sentence boundary or end of line.
	// Commands in tidy_instruction.txt stand after ": ", after "with ", or alone on a line.
	cmdRe := regexp.MustCompile(`(?m)(?:^|(?:: |with |which ))(leapmux memory [a-z][a-z-]*(?:[ \t]+(?:"[^"]*"|[^\s.,;]+))*)`)
	wordRe := regexp.MustCompile(`"[^"]*"|\S+`)
	placeholders := strings.NewReplacer(
		"<id>", "8f2k",
		"<version>", "1",
		"<word>", "port",
		"<words>", "fast",
		"<branch>", "feat/fast",
		"<default branch>", "main",
		"<date>", "2026-11-02",
		"<what it lacks>", "extra detail",
		"<reason>", "not found on main",
		"<path>", "app.conf",
		"<title>", "New title",
		"<old words of the text>", "old words",
		"<new words>", "new words",
	)

	seenVerbs := map[string]bool{}
	seenException := false
	for source, text := range map[string]string{
		"tidy_instruction.txt": memory.TidyInstruction,
		"tidy-next page":       pageText,
	} {
		matches := cmdRe.FindAllStringSubmatch(text, -1)
		require.NotEmpty(t, matches, "no commands found in %s", source)
		for _, match := range matches {
			full := match[0]
			raw := strings.TrimRight(match[1], " .,;")
			if strings.HasPrefix(full, "which ") && raw == "leapmux memory check shows" {
				seenException = true
				continue
			}
			line := placeholders.Replace(raw)
			assert.NotContains(t, line, "<", "%s has unknown placeholder in %q", source, raw)

			words := wordRe.FindAllString(line, -1)
			for i := range words {
				words[i] = strings.Trim(words[i], `"`)
			}
			require.GreaterOrEqual(t, len(words), 3, "%s: %s", source, line)
			leaf, rest, err := newMemoryCommand().Find(words[2:])
			require.NoError(t, err, "%s: %s", source, line)
			require.True(t, leaf.Runnable(), "%s: %s", source, line)
			require.NoError(t, leaf.ParseFlags(rest), "%s: %s", source, line)
			require.NoError(t, leaf.ValidateArgs(leaf.Flags().Args()), "%s: %s", source, line)
			assert.True(t, memory.PlainCommand(line), "%s: command must be plain: %s", source, line)
			seenVerbs[leaf.Name()] = true
		}
	}
	assert.True(t, seenException, `expected listed exception "which leapmux memory check shows"`)
	for _, verb := range []string{"tidy-next", "check", "edit", "delete", "move"} {
		assert.True(t, seenVerbs[verb], "expected verb %q in tidying commands", verb)
	}
}
