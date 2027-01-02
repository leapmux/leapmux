package automationfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
)

const maintainerID = "role0000000000000maintainer"

var errNoRole = errors.New("there is no such role")

// findRole stands for the search of the command line and of the Worker.
func findRole(handle string) (string, error) {
	if handle == "maintainer" || handle == "id:"+maintainerID {
		return maintainerID, nil
	}
	return "", errNoRole
}

func nameOfRole(id string) string {
	if id == maintainerID {
		return "maintainer"
	}
	return ""
}

func readSpec(t *testing.T, file string) *leapmuxv1.AutomationSpec {
	t.Helper()
	read, err := Read([]byte(file))
	require.NoError(t, err, file)
	spec, err := read.Spec(findRole)
	require.NoError(t, err, file)
	return spec
}

func write(t *testing.T, spec *leapmuxv1.AutomationSpec) string {
	t.Helper()
	file, err := Write(spec, "", nameOfRole)
	require.NoError(t, err)
	return file
}

func requireSame(t *testing.T, want, got *leapmuxv1.AutomationSpec, file string) {
	t.Helper()
	require.True(t, proto.Equal(want, got), "want %v\n got %v\nfile:\n%s", want, got, file)
}

// roundTrip writes a spec, reads the file, and writes it again. It does the same with the file as JSON.
func roundTrip(t *testing.T, spec *leapmuxv1.AutomationSpec) string {
	t.Helper()
	file := write(t, spec)
	again := readSpec(t, file)
	requireSame(t, spec, again, file)
	require.Equal(t, file, write(t, again))

	var values any
	require.NoError(t, yaml.Load([]byte(file), &values, yaml.WithV3Defaults()))
	asJSON, err := json.MarshalIndent(values, "", "\t")
	require.NoError(t, err)
	requireSame(t, spec, readSpec(t, onlyASCII(string(asJSON))), string(asJSON))
	return file
}

// onlyASCII writes each other character of a JSON text as an escape, as the json.dumps of Python does.
func onlyASCII(text string) string {
	var out strings.Builder
	for _, char := range text {
		if char < 0x80 {
			out.WriteRune(char)
			continue
		}
		for _, unit := range utf16.Encode([]rune{char}) {
			fmt.Fprintf(&out, `\u%04x`, unit)
		}
	}
	return out.String()
}

func timeEvent(schedule *leapmuxv1.AutomationSchedule, title string) *leapmuxv1.AutomationEvent {
	return &leapmuxv1.AutomationEvent{Title: title, Kind: &leapmuxv1.AutomationEvent_Time{Time: schedule}}
}

func checkEvent(check *leapmuxv1.AutomationCheck, title string) *leapmuxv1.AutomationEvent {
	return &leapmuxv1.AutomationEvent{Title: title, Kind: &leapmuxv1.AutomationEvent_Check{Check: check}}
}

func worktree(prefix, base string) *leapmuxv1.GitSetup {
	return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: prefix, BaseBranch: base}}}
}

func newBranch(prefix, base string) *leapmuxv1.GitSetup {
	return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateBranch{CreateBranch: &leapmuxv1.GitCreateBranch{Name: prefix, BaseBranch: base}}}
}

// small is a spec with every value that is necessary, and no other one.
func small() *leapmuxv1.AutomationSpec {
	return &leapmuxv1.AutomationSpec{
		Name: "Disk", Launch: &leapmuxv1.AgentLaunch{Scratch: true}, Instruction: "Free some space.",
		RunLimitMs: contracts.AutomationRunDefaultMs,
		Events: []*leapmuxv1.AutomationEvent{
			checkEvent(&leapmuxv1.AutomationCheck{Command: "df -h", IntervalSeconds: contracts.AutomationCheckDefaultIntervalSeconds}, "The disk is full"),
		},
	}
}

// The comments say what each key means, and a person can copy the whole text.
const documentedFile = `name: Watch payments-api            # Required. Also the title of the workspace.
machine: mac-mini                   # A Worker. Without it, the one of --worker, of the tab, or the only one.
agent:                              # The same keys as an agent tab of ` + "`workspace apply`" + `.
  role: maintainer
  provider: claude
  model: opus
  effort: high
  permissions: smart                # Or permission_mode. Without both: the present mode of the role, else
                                    # your preference for new Automations. LeapMux stores it, and export prints it.
  working_dir: ~/src/payments-api   # Or scratch: true
  additional_dirs: []
  worktree: automation/watch        # The branch prefix. Each run adds the date and the time. Also for
                                    # new_branch. Or checkout, or use_worktree.
  base_branch: origin/main
events:                             # At least one, at most 20. Each one starts its own run.
  - time: weekdays 09:00
    zone: Asia/Seoul                # Without it: the zone of the machine.
    missed: run-once                # Or skip.
    random_delay: 15m               # Each run starts up to this much later. 0 to 60 minutes.
  - check: |                        # 0: no problem. 1 to 125: a problem. 126 or more: it could not look.
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    shell: zsh                      # Without it: the default shell of the machine.
    every: 5m
    title: The disk is more than 90 % full
only_if: |                          # Runs before each run. 0: the run starts. 1: no run.
  git diff --quiet origin/main -- infra
only_if_shell: bash                 # Without it: the default shell of the machine.
instruction: |
  Find the cause, and open a pull request with the fix.
stop_after: 2h                      # The time limit of a run.
notify_when_done: false             # true: a finished run tells you, as each other agent does.
`

func documentedSpec() *leapmuxv1.AutomationSpec {
	return &leapmuxv1.AutomationSpec{
		Name: "Watch payments-api",
		Launch: &leapmuxv1.AgentLaunch{
			RoleId:           new(maintainerID),
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:          map[string]string{"model": "opus", "effort": "high"},
			PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART,
			WorkingDir:       "~/src/payments-api",
			GitSetup:         worktree("automation/watch", "origin/main"),
		},
		Events: []*leapmuxv1.AutomationEvent{
			timeEvent(&leapmuxv1.AutomationSchedule{Expression: "weekdays 09:00", TimeZone: "Asia/Seoul", RunAfterAbsence: true, RandomDelaySeconds: 900}, ""),
			checkEvent(&leapmuxv1.AutomationCheck{
				Shell: "zsh", IntervalSeconds: 300,
				Command: `df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'` + "\n",
			}, "The disk is more than 90 % full"),
		},
		OnlyIf:      &leapmuxv1.AutomationCondition{Shell: "bash", Command: "git diff --quiet origin/main -- infra\n"},
		Instruction: "Find the cause, and open a pull request with the fix.\n",
		RunLimitMs:  7200000,
	}
}

func TestRead_TheDocumentedFile(t *testing.T) {
	t.Parallel()
	read, err := Read([]byte(documentedFile))
	require.NoError(t, err)
	assert.Equal(t, yamlfile.Value[string]{V: "mac-mini", Set: true, Line: 2}, read.Machine)
	requireSame(t, documentedSpec(), readSpec(t, documentedFile), documentedFile)
}

// The file has no default, except for the zone.
func TestWrite_TheDocumentedFile(t *testing.T) {
	t.Parallel()
	file, err := Write(documentedSpec(), "mac-mini", nameOfRole)
	require.NoError(t, err)
	assert.Equal(t, `name: Watch payments-api
machine: mac-mini
agent:
  role: maintainer
  provider: claude-code
  model: opus
  effort: high
  permissions: smart
  working_dir: ~/src/payments-api
  worktree: automation/watch
  base_branch: origin/main
events:
  - time: weekdays 09:00
    zone: Asia/Seoul
    random_delay: 15m
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    shell: zsh
    title: The disk is more than 90 % full
only_if: |
  git diff --quiet origin/main -- infra
only_if_shell: bash
instruction: |
  Find the cause, and open a pull request with the fix.
`, file)
	roundTrip(t, documentedSpec())
}

func TestWrite_EachValueThatIsNoDefault(t *testing.T) {
	t.Parallel()
	spec := small()
	spec.RunLimitMs, spec.NotifyWhenDone = 5400000, true
	spec.Events[0].GetCheck().IntervalSeconds = 86400
	spec.Events = append(spec.Events, timeEvent(&leapmuxv1.AutomationSchedule{Expression: "*/30 * * * *", TimeZone: "UTC"}, "Often"))
	assert.Equal(t, `name: Disk
agent:
  scratch: true
events:
  - check: |-
      df -h
    every: 1d
    title: The disk is full
  - time: '*/30 * * * *'
    zone: UTC
    missed: skip
    title: Often
instruction: Free some space.
stop_after: 90m
notify_when_done: true
`, roundTrip(t, spec))
}

// Without an agent, a run starts as `leapmux agent open` does without a flag.
func TestRead_TheSmallestFile(t *testing.T) {
	t.Parallel()
	const file = "name: Dependencies\nevents:\n  - time: mon 09:00\ninstruction: Update them.\n"
	want := &leapmuxv1.AutomationSpec{
		Name: "Dependencies", Launch: &leapmuxv1.AgentLaunch{}, Instruction: "Update them.", RunLimitMs: 7200000,
		Events: []*leapmuxv1.AutomationEvent{timeEvent(&leapmuxv1.AutomationSchedule{Expression: "mon 09:00", RunAfterAbsence: true}, "")},
	}
	requireSame(t, want, readSpec(t, file), file)
	assert.Equal(t, file, roundTrip(t, want))
	requireSame(t, want, readSpec(t, "agent:\n"+file), file)
}

// The block of the agent has the rules of launchspec, so each choice means the same as in a workspace file.
func TestRead_TheAgentIsTheOneOfLaunchspec(t *testing.T) {
	t.Parallel()
	for _, keys := range []string{
		"role: maintainer, provider: codex, model: gpt-6, effort: high, permission_mode: plan, options: {fastMode: true}, working_dir: /src",
		"role: none, permissions: bypass, working_dir: /src, additional_dirs: [/a, '/b,c '], new_branch: automation/x, base_branch: main",
		"scratch: true, workspace_memory: false",
		"working_dir: /src, checkout: main",
		"working_dir: /src, use_worktree: 'branch:topic'",
		"working_dir: /src, use_worktree: /src/wt",
	} {
		var written launchspec.Spec
		require.NoError(t, yamlfile.Read([]byte("{"+keys+"}"), func(o *yamlfile.Object) { written = launchspec.Read(o) }))
		want, err := written.Build(nil, findRole)
		require.NoError(t, err)
		spec := small()
		spec.Launch = want
		file := "name: Disk\nagent: {" + keys + "}\ninstruction: Free some space.\nevents: [{check: df -h, title: The disk is full}]\n"
		requireSame(t, spec, readSpec(t, file), file)
		roundTrip(t, spec)
	}
}

// A person edits the command in the file, so each of its lines must stand on a line of its own.
func TestWrite_ACommandKeepsItsLines(t *testing.T) {
	t.Parallel()
	const ci = `run=$(gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126

case $run in
  failure*|timed_out*) ;;
  *) exit 0 ;;
esac
echo "CI failed on main: ${run#* }" # The link.
exit 1
`
	const fish = `set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
`
	const powershell = `$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
`
	for name, command := range map[string]string{
		"a script":                    ci,
		"a script of fish":            fish,
		"a script of PowerShell":      powershell,
		"a trailing space":            "echo a \necho b\n",
		"tabs":                        "if true; then\n\techo\ta\t\nfi\n",
		"a comment":                   "# No answer is no problem.\necho a # b\n",
		"a colon":                     "echo key: value\necho a:\n",
		"quotes":                      "echo \"a\"\necho 'b'\n",
		"a line with only spaces":     "echo a\n  \necho b\n",
		"empty lines":                 "\n\necho a\n\n\necho b\n",
		"a space at the start":        "  echo a\necho b\n",
		"no line break at the end":    "echo a\necho b",
		"one line":                    "pgrep nginx",
		"one line with marks of YAML": "! grep -q 'a # b' notes: *",
		"the marks of YAML":           "---\n...\n- a\n? b\n!c\n*d\n&e\n%f\n@g\n",
		"characters outside of ASCII": "echo 'é 한글 日本語 “x”'\necho '✅'\n",
		"an emoji":                    "echo '🚀 fertig 👩‍👩‍👧'\necho b\n",
		"an emoji and an icon":        "echo '🚀 \ue000 \ue001'\necho b\n",
		"a no-break space":            "echo a\u00a0b\necho b\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := small()
			spec.Events[0].GetCheck().Command = command
			spec.OnlyIf = &leapmuxv1.AutomationCondition{Command: command}
			spec.Instruction = command
			file := roundTrip(t, spec)
			for indent, key := range map[string]string{"      ": "  - check: |", "  ": "only_if: |"} {
				_, after, found := strings.Cut(file, "\n"+key)
				require.True(t, found, file)
				_, after, _ = strings.Cut(after, "\n") // The rest of the first line, such as "-" and "2".
				for line := range strings.SplitSeq(strings.TrimSuffix(command, "\n"), "\n") {
					var got string
					got, after, _ = strings.Cut(after, "\n")
					if line != "" {
						line = indent + line
					}
					require.Equal(t, line, got, file)
				}
			}
		})
	}
}

// The save finds faults that the reader cannot know, such as a shell that the machine lacks, and it has only their places.
func TestFile_LineOf(t *testing.T) {
	t.Parallel()
	file, err := Read([]byte(documentedFile))
	require.NoError(t, err)
	lines := strings.Split(documentedFile, "\n")
	for field, key := range map[string]string{
		"name": "name:", "machine": "machine:", "agent": "  role:", "agent.role": "  role:", "agent.working_dir": "  working_dir:", "agent.base_branch": "  base_branch:",
		"agent.permissions": "  permissions:", "events": "  - time:", "events[0]": "  - time:", "events[0].zone": "    zone:", "events[1].shell": "    shell:",
		"only_if_shell": "only_if_shell:", "instruction": "instruction:",
		// Nobody wrote these, so the line is the one of their object.
		"agent.checkout": "  role:", "events[0].title": "  - time:",
	} {
		line := file.LineOf(field)
		require.Positive(t, line, field)
		assert.True(t, strings.HasPrefix(lines[line-1], key), "%s is at line %d: %q", field, line, lines[line-1])
	}
	small, err := Read([]byte("instruction: x\nname: x\nevents: [{time: daily 09:00}]\n"))
	require.NoError(t, err)
	assert.Zero(t, small.LineOf("only_if_shell"), "the top level has no line")
	assert.Zero(t, small.LineOf(""))
	assert.Zero(t, small.LineOf("agent.role"))
}

// YAML has no line for these characters, so the text stands in quotes. It still comes back the same.
func TestWrite_ATextThatNeedsEscapes(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"echo a\r\necho b\r\n", "echo a\rb\n", "echo \x1b[1m\necho b\n", "echo a\u0085b\n", "\ufeffecho a\n", "echo \x7f\n", "echo \x00\n"} {
		spec := small()
		spec.Events[0].GetCheck().Command = command
		assert.Contains(t, roundTrip(t, spec), "check: \"", "%q", command)
	}
}

// pieces make texts that a careless writer of YAML breaks.
var pieces = []string{
	"a", "echo", " ", "  ", "#", " # ", ":", ": ", "'", `"`, `\`, `\n`, "|", ">", "-", "- ", "?", "!", "! ", "*", "&", "%", "@", "`", "{", "}", "[", "]",
	",", "---", "...", "~", "null", "true", "2026", "0x1f", "1e3", "=", "<<", "é", "한글", "“", "✅", "🚀", "👩‍👧", "\U0010ffff", "\ue000", "\ue0a0", "\uf8ff", "\ufffd",
	"\u00a0", "\u200b", "\u2028", "\u2029", "\ufeff", "$(x)", "{{x}}",
}

// onlyInCommands has the pieces that a title cannot have.
var onlyInCommands = []string{"\t", "\n", "\n\n", "\n ", " \n", "\r\n", "\r", "\u0085", "\x01", "\x1b", "\x7f", "\x00"}

func pick[T any](r *rand.Rand, from ...T) T { return from[r.IntN(len(from))] }

func randomText(r *rand.Rand, from []string) string {
	var text strings.Builder
	for range 1 + r.IntN(12) {
		text.WriteString(pick(r, from...))
	}
	return text.String()
}

func randomLines(r *rand.Rand) string {
	from := pieces
	for range r.IntN(3) { // Most texts have line breaks, and some have none.
		from = append(append([]string{}, from...), onlyInCommands...)
	}
	return randomText(r, from) + "x" + randomText(r, from)
}

func randomTitle(r *rand.Rand) string { return "x" + randomText(r, pieces) + "x" }

func randomLaunch(r *rand.Rand) *leapmuxv1.AgentLaunch {
	launch := &leapmuxv1.AgentLaunch{
		AgentProvider: pick(r, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX),
		RoleId:        pick(r, nil, new(""), new(maintainerID)),
	}
	if r.IntN(3) == 0 {
		launch.WithoutWorkspaceMemory = new(r.IntN(2) == 0)
	}
	for _, id := range []string{"model", "effort", "sandbox"} {
		if r.IntN(2) == 0 {
			if launch.Options == nil {
				launch.Options = map[string]string{}
			}
			launch.Options[id] = randomTitle(r)
		}
	}
	switch r.IntN(3) {
	case 0:
		launch.PermissionPreset = pick(r, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS)
	case 1:
		launch.Options = map[string]string{"permissionMode": "plan"}
	}
	if r.IntN(4) == 0 {
		launch.Scratch = true
		return launch
	}
	launch.WorkingDir = "/" + randomTitle(r)
	for i := range r.IntN(3) {
		launch.AdditionalDirs = append(launch.AdditionalDirs, fmt.Sprintf("%s/%d", randomTitle(r), i))
	}
	base := pick(r, "", "main", "origin/main")
	prefix := pick(r, "automation/x", "2026", "true", "한글", "a.lock", "x/")
	launch.GitSetup = pick(r, nil, worktree(prefix, base), newBranch(prefix, base),
		&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: prefix}},
		&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: "branch:" + prefix}}}},
	)
	return launch
}

func randomSpec(r *rand.Rand) *leapmuxv1.AutomationSpec {
	spec := &leapmuxv1.AutomationSpec{
		Name: randomTitle(r), Launch: randomLaunch(r), Instruction: randomLines(r), NotifyWhenDone: r.IntN(2) == 0,
		RunLimitMs: pick(r, contracts.AutomationRunDefaultMs, contracts.AutomationRunMinMs, contracts.AutomationRunMaxMs, 5400000, contracts.AutomationRunMinMs+r.Uint64N(contracts.AutomationRunMaxMs-contracts.AutomationRunMinMs)),
	}
	if r.IntN(2) == 0 {
		spec.OnlyIf = &leapmuxv1.AutomationCondition{Command: randomLines(r), Shell: pick(r, "", "bash", randomTitle(r))}
	}
	for i := range 1 + r.IntN(4) {
		title := fmt.Sprint(i, randomTitle(r)) // The number makes each title a different one.
		if r.IntN(2) == 0 {
			if r.IntN(3) == 0 && i == 0 {
				title = ""
			}
			spec.Events = append(spec.Events, timeEvent(&leapmuxv1.AutomationSchedule{
				Expression: pick(r, "weekdays 09:00", "mon,thu 14:00", "0 9 * * 1-5", "*/5 * * * *", " DAILY  02:30 "), TimeZone: pick(r, "", "UTC", "Asia/Seoul"),
				RunAfterAbsence: r.IntN(2) == 0, RandomDelaySeconds: 60 * r.Uint32N(61),
			}, title))
			continue
		}
		spec.Events = append(spec.Events, checkEvent(&leapmuxv1.AutomationCheck{
			Command: randomLines(r), Shell: pick(r, "", "zsh", randomTitle(r)),
			IntervalSeconds: pick(r, contracts.AutomationCheckDefaultIntervalSeconds, 60+r.Uint32N(86341)),
		}, title))
	}
	return spec
}

func TestFile_RandomSpecsComeBackTheSame(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(20261227, 33))
	for range 1000 {
		spec := randomSpec(r)
		require.Empty(t, Check(spec), "%v", spec)
		roundTrip(t, spec)
	}
}

// noFile has each field that belongs to no file, with its reason.
var noFile = map[protoreflect.FullName]string{
	"leapmux.v1.AutomationEvent.event_id": "The Worker creates it, and KeepEventIDs finds it again.",
}

// fullSpec has a value in every field of an agent run that belongs to the file.
func fullSpec() *leapmuxv1.AutomationSpec {
	spec := documentedSpec()
	spec.NotifyWhenDone = true
	spec.TidiesMemory = true
	spec.Events[0].Title = "Every morning"
	spec.Events = append(spec.Events, &leapmuxv1.AutomationEvent{
		Title: "Deploy",
		Kind: &leapmuxv1.AutomationEvent_Webhook{Webhook: &leapmuxv1.AutomationWebhook{
			Mode:            leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX,
			SignatureHeader: "X-Signature", MaxRunsPerHour: 5, DedupWindowSeconds: 900,
		}},
	})
	return spec
}

// Without this test, a new setting of an Automation gets lost in each export, and nobody sees it.
func TestFile_KnowsEachFieldOfASpec(t *testing.T) {
	t.Parallel()
	terminal := fullSpec()
	terminal.Terminal = &leapmuxv1.AutomationTerminal{Shell: "bash", Command: "git status"}
	terminal.Instruction, terminal.TidiesMemory = "", false
	terminal.Launch = &leapmuxv1.AgentLaunch{WorkingDir: "~/src/payments-api", GitSetup: worktree("automation/watch", "origin/main")}
	roundTrip(t, terminal)
	messages := map[string]func(*leapmuxv1.AutomationSpec) proto.Message{
		"the Automation": func(s *leapmuxv1.AutomationSpec) proto.Message { return s },
		"a time":         func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Events[0] },
		"its schedule":   func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Events[0].GetTime() },
		"a check":        func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Events[1] },
		"its command":    func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Events[1].GetCheck() },
		"a webhook":      func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Events[2] },
		"its settings":   func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Events[2].GetWebhook() },
		"the condition":  func(s *leapmuxv1.AutomationSpec) proto.Message { return s.OnlyIf },
		"the terminal":   func(s *leapmuxv1.AutomationSpec) proto.Message { return s.Terminal },
	}
	for name, message := range messages {
		fields := message(terminal).ProtoReflect().Descriptor().Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			spec := fullSpec()
			if field.FullName() == "leapmux.v1.AutomationSpec.terminal" || field.ContainingMessage() == terminal.Terminal.ProtoReflect().Descriptor() {
				spec = proto.CloneOf(terminal)
			}
			if noFile[field.FullName()] != "" {
				continue
			}
			reflected := message(spec).ProtoReflect()
			if field.ContainingOneof() != nil && !reflected.Has(field) {
				continue // The other kind of event.
			}
			require.True(t, reflected.Has(field), "%s: %s needs a key in the file and a value in fullSpec, or a reason in noFile", name, field.FullName())
			complete := write(t, spec)
			reflected.Clear(field)
			assert.NotEqual(t, complete, write(t, spec), "%s: the file must show %s", name, field.FullName())
		}
	}
	roundTrip(t, fullSpec())
	kinds := (&leapmuxv1.AutomationEvent{}).ProtoReflect().Descriptor().Oneofs().ByName("kind").Fields()
	assert.Equal(t, 3, kinds.Len(), "a new kind of event needs keys in the file")
}

func TestFile_AMachineAndARole(t *testing.T) {
	t.Parallel()
	read, err := Read([]byte("name: x\nevents: [{time: daily 09:00}]\ninstruction: x\n"))
	require.NoError(t, err)
	assert.False(t, read.Machine.Set)

	spec := small()
	spec.Launch.RoleId = new(maintainerID)
	file, err := Write(spec, "true", nil)
	require.NoError(t, err)
	assert.Contains(t, file, "machine: \"true\"\n")
	assert.Contains(t, file, "role: id:"+maintainerID+"\n", "a role without a known name has its ID")
	requireSame(t, spec, readSpec(t, file), file)
}

// The command line reads the file before it connects, and only the machine knows the roles.
func TestSpec_ARoleThatDoesNotExist(t *testing.T) {
	t.Parallel()
	read, err := Read([]byte("name: x\nagent:\n  role: tester\nevents: [{time: daily 09:00}]\ninstruction: x\n"))
	require.NoError(t, err)
	_, err = read.Spec(findRole)
	fault, ok := errors.AsType[*yamlfile.Error](err)
	require.True(t, ok, "%v", err)
	assert.EqualError(t, fault, "line 3: there is no such role")
	assert.ErrorIs(t, err, errNoRole, "the caller keeps its own error")
}

// Each call gives a spec of its own, because the caller fills in the values of the machine.
func TestSpec_GivesACopy(t *testing.T) {
	t.Parallel()
	read, err := Read([]byte(documentedFile))
	require.NoError(t, err)
	first, err := read.Spec(findRole)
	require.NoError(t, err)
	first.Events[0].GetTime().TimeZone = "UTC"
	first.Launch.WorkingDir = "/x"
	second, err := read.Spec(findRole)
	require.NoError(t, err)
	requireSame(t, documentedSpec(), second, documentedFile)
}

func TestWebhookEventYAMLRoundTrip(t *testing.T) {
	t.Parallel()
	const document = `name: Staging
instruction: Inspect the event.
events:
  - title: Deploy
    webhook:
      mode: mailbox
      signature_header: X-Hub-Signature-256
      max_runs_per_hour: 3
      dedup_window_seconds: 900
  - title: Check now
    webhook:
      mode: doorbell
`
	spec := readSpec(t, document)
	mailbox := spec.GetEvents()[0].GetWebhook()
	require.Equal(t, leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX, mailbox.GetMode())
	require.Equal(t, "X-Hub-Signature-256", mailbox.GetSignatureHeader())
	require.EqualValues(t, 3, mailbox.GetMaxRunsPerHour())
	require.EqualValues(t, 900, mailbox.GetDedupWindowSeconds())
	require.Equal(t, leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL, spec.GetEvents()[1].GetWebhook().GetMode())
	roundTrip(t, spec)

	_, err := Read([]byte(strings.Replace(document, "mode: mailbox", "mode: doorbell", 1)))
	require.ErrorContains(t, err, "Only a sealed mailbox can verify a signature")

	const mixed = `name: Mixed
instruction: Inspect the event.
events:
  - time: daily 09:00
    zone: UTC
    webhook:
      mode: doorbell
`
	_, err = Read([]byte(mixed))
	require.ErrorContains(t, err, "A webhook must be a separate event.")
	assert.NotContains(t, err.Error(), "zone")
}

func TestTerminalAutomationFile(t *testing.T) {
	t.Parallel()
	const header = "name: Payments\nevents:\n  - time: daily 09:00\n"
	const command = "terminal:\n  working_dir: /repo\n  shell: bash\n  command: |\n    echo ready\n    task test-payments\n"
	spec := readSpec(t, header+command)
	require.Equal(t, "/repo", spec.GetLaunch().GetWorkingDir())
	require.Equal(t, "echo ready\ntask test-payments\n", spec.GetTerminal().GetCommand())
	require.Equal(t, "bash", spec.GetTerminal().GetShell())
	file := roundTrip(t, spec)
	assert.NotContains(t, file, "agent:")
	assert.NotContains(t, file, "instruction:")
	for _, invalid := range []string{"terminal: {}\n", "terminal: {command: ' '}\n", command + "agent: {}\n", command + "instruction: other\n", command + "tidies_memory: true\n"} {
		_, err := Read([]byte(header + invalid))
		require.Error(t, err, invalid)
	}
}
