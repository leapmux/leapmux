package automation

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
)

// Difference is one thing that differs between two versions of an Automation.
//
// The user or an agent wrote the values, and they stand here as they are. So the reader of a Difference must show each
// hidden character as a sign (package hiddenchars), in Label also.
type Difference struct {
	// Label says what differs, such as "Check: The disk is more than 90 % full".
	Label string
	// Old and New are the complete values. An empty one means that this version has no such value.
	Old, New string
	// IsCode is true for a command, a path, and a branch. A space of another kind needs a sign there also
	// (hiddenchars.IsWordSpace).
	IsCode bool
}

// State says whether an Automation starts its runs. It is also what a person reads about it.
type State string

const (
	StateActive  State = "Active"
	StatePaused  State = "Paused"
	StateDeleted State = "Deleted"
)

// Version is everything of an Automation that somebody can change and get back.
type Version struct {
	Spec  *leapmuxv1.AutomationSpec
	State State
}

// Programs knows the options and the presets of each program. agent.Registry is one.
type Programs interface {
	StaticOptionGroups(provider leapmuxv1.AgentProvider) []*leapmuxv1.AvailableOptionGroup
	PermissionPresets(provider leapmuxv1.AgentProvider) []*leapmuxv1.PermissionPreset
}

// Differences says how one version of an Automation differs from another one. The commands come first, then the permissions,
// the agent, the instruction, the events, the state, and the rest. roleName returns the name of a role, or "" for a role
// that does not exist any more.
//
// The user decides with the result what to give back, so it has each value that differs. It is empty when both versions do
// the same. They can still differ in the order of their events, which means nothing, or in an empty value that stands for
// an absent one.
func Differences(before, after Version, programs Programs, roleName func(id string) string) []Difference {
	c := &comparison{
		before: before.Spec, after: after.Spec, programs: programs, roleName: roleName,
		events: pairEvents(before.Spec.GetEvents(), after.Spec.GetEvents()),
	}
	c.compareTidiesMemory()
	c.compareCommands()
	if before.Spec.GetTerminal() != nil || after.Spec.GetTerminal() != nil {
		kind := func(spec *leapmuxv1.AutomationSpec) value {
			if spec.GetTerminal() != nil {
				return plain("Terminal")
			}
			return plain("Agent")
		}
		c.compare("Each run starts", kind(before.Spec), kind(after.Spec))
		c.compareCommand(place{kind: "Terminal"}, before.Spec.GetTerminal(), after.Spec.GetTerminal())
	}
	c.comparePermissions()
	c.compareAgent()
	c.compare("Instruction", plain(before.Spec.GetInstruction()), plain(after.Spec.GetInstruction()))
	c.compareEvents()
	c.compare("State", plain(string(before.State)), plain(string(after.State)))
	c.compareRest()
	return c.found
}

type comparison struct {
	before, after *leapmuxv1.AutomationSpec
	programs      Programs
	roleName      func(id string) string
	events        []eventPair
	found         []Difference
}

// value is one value of a version.
type value struct {
	// stored is what the spec holds. Two values differ when their stored ones do.
	stored string
	// text is what a person reads. It is empty for an absent value.
	text string
}

func plain(text string) value { return value{stored: text, text: text} }

// compare says a difference. It says nothing about equal values.
func (c *comparison) compare(label string, old, next value) { c.add(label, false, old, next) }

// compareCode is compare for a command, a path, or a branch.
func (c *comparison) compareCode(label string, old, next value) { c.add(label, true, old, next) }

func (c *comparison) add(label string, isCode bool, old, next value) {
	if old.stored == next.stored {
		return
	}
	d := Difference{Label: label, Old: old.text, New: next.text, IsCode: isCode}
	if d.Old == d.New {
		// The texts hide what differs, such as another spelling of the same schedule. The dialog shows the two values beside
		// each other, so they must look different.
		d.Old, d.New = old.stored, next.stored
	}
	c.found = append(c.found, d)
}

// ---- Shared memory tidying ----

func (c *comparison) compareTidiesMemory() {
	rights := func(tidies bool) value {
		if !tidies {
			return value{}
		}
		text := memory.TidyRightsSentence1 + " " + memory.TidyRightsSentence2
		return value{stored: "true", text: text}
	}
	c.compare("Shared memory", rights(c.before.GetTidiesMemory()), rights(c.after.GetTidiesMemory()))
}

// ---- The commands ----

// shellCommand is a check, a condition, or a terminal command.
type shellCommand interface {
	GetShell() string
	GetCommand() string
}

func (c *comparison) compareCommands() {
	for _, pair := range c.events {
		if !pair.isCheck() {
			continue
		}
		// A check that comes or goes has every value except the command in its label.
		about := func(kind string, event *leapmuxv1.AutomationEvent) string {
			check := event.GetCheck()
			return place{kind: kind, title: event.GetTitle()}.label(", " + everyText(check.GetIntervalSeconds()) + inShell(check))
		}
		switch old, next := pair.old, pair.next; {
		case old == nil:
			c.compareCode(about("New check", next), value{}, plain(next.GetCheck().GetCommand()))
		case next == nil:
			c.compareCode(about("Removed check", old), plain(old.GetCheck().GetCommand()), value{})
		default:
			c.compareCommand(c.placeOf(pair), old.GetCheck(), next.GetCheck())
		}
	}
	c.compareCommand(place{kind: "Only if"}, c.before.GetOnlyIf(), c.after.GetOnlyIf())
}

func (c *comparison) compareCommand(p place, old, next shellCommand) {
	before, after := plain(old.GetCommand()), plain(next.GetCommand())
	if before.text != "" && after.text == "" {
		// A removed condition or terminal command takes its shell with it.
		c.compareCode(p.label(inShell(old)), before, after)
		return
	}
	c.compareCode(p.label(""), before, after)
	c.compareCode(p.label(", shell"), plain(old.GetShell()), plain(next.GetShell()))
}

// inShell is the part of a label that says in which shell a command runs. It is empty for the default shell.
func inShell(command shellCommand) string {
	if command.GetShell() == "" {
		return ""
	}
	return ", in " + command.GetShell()
}

// ---- The agent ----

func (c *comparison) comparePermissions() {
	c.compare("Permissions", c.permissions(c.before.GetLaunch()), c.permissions(c.after.GetLaunch()))
}

// isPermission reports whether an option decides what the agent may do without a question. Codex, Grok Build, OpenCode,
// and DeepSeek Harness have such an option beside the permission mode, or in its place, and their presets set it. The
// programs of both versions count, because the program can be what differs.
func (c *comparison) isPermission(id string) bool {
	isInPreset := func(spec *leapmuxv1.AutomationSpec) bool {
		presets := c.programs.PermissionPresets(spec.GetLaunch().GetAgentProvider())
		return slices.ContainsFunc(presets, func(preset *leapmuxv1.PermissionPreset) bool { return preset.GetOptions()[id] != "" })
	}
	return id == optionids.PermissionMode || isInPreset(c.before) || isInPreset(c.after)
}

const noPreset = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED

// permissions returns the preset and each option that the preset does not give. Options that hold a whole preset are the
// preset for the user, also when the agent wrote them one by one.
func (c *comparison) permissions(launch *leapmuxv1.AgentLaunch) value {
	var stored, words []string
	kind := launch.GetPermissionPreset()
	if kind != noPreset {
		stored = append(stored, optionids.PermissionPresetName(kind))
	}
	options := maps.Clone(launch.GetOptions())
	maps.DeleteFunc(options, func(id, set string) bool { return set == "" || !c.isPermission(id) })
	for _, id := range slices.Sorted(maps.Keys(options)) {
		stored = append(stored, id+": "+options[id])
	}
	for _, preset := range c.programs.PermissionPresets(launch.GetAgentProvider()) {
		if kind == noPreset && holds(options, preset.GetOptions()) {
			kind = preset.GetKind()
		}
		if kind == preset.GetKind() {
			maps.DeleteFunc(options, func(id, set string) bool { return preset.GetOptions()[id] == set })
		}
	}
	if kind != noPreset {
		words = append(words, optionids.PermissionPresetTitle(kind))
	}
	for _, id := range slices.Sorted(maps.Keys(options)) {
		words = append(words, nameOf(c.optionGroup(launch, id), options[id]))
	}
	if launch.GetDefaultPermissions() {
		stored = append(stored, "default")
		words = append(words, "Agent's Default")
	}
	return value{stored: strings.Join(stored, ", "), text: strings.Join(words, ", ")}
}

// holds reports whether options has every value of all.
func holds(options, all map[string]string) bool {
	for id, set := range all {
		if options[id] != set {
			return false
		}
	}
	return true
}

// optionGroup returns the option of the program of a launch, or nil when the program does not list it.
func (c *comparison) optionGroup(launch *leapmuxv1.AgentLaunch, id string) *leapmuxv1.AvailableOptionGroup {
	return optionids.GroupByID(c.programs.StaticOptionGroups(launch.GetAgentProvider()), id)
}

// nameOf returns the name of an option as the app shows it, or its value when the program does not list it.
func nameOf(group *leapmuxv1.AvailableOptionGroup, set string) string {
	for _, option := range group.GetOptions() {
		if option.GetId() == set {
			return option.GetName()
		}
	}
	return set
}

func (c *comparison) compareAgent() {
	old, next := c.before.GetLaunch(), c.after.GetLaunch()
	c.compare("Agent", program(old), program(next))
	c.compare("Role", c.role(old.GetRoleId()), c.role(next.GetRoleId()))
	before, after := old.GetOptions(), next.GetOptions()
	c.compare("Model", plain(before[optionids.Model]), plain(after[optionids.Model]))
	c.compare("Effort", plain(before[optionids.Effort]), plain(after[optionids.Effort]))
	ids := slices.AppendSeq(slices.Collect(maps.Keys(before)), maps.Keys(after))
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if id == optionids.Model || id == optionids.Effort || c.isPermission(id) {
			continue
		}
		oldGroup, group := c.optionGroup(old, id), c.optionGroup(next, id)
		c.compare("Option: "+cmp.Or(group.GetLabel(), oldGroup.GetLabel(), id),
			value{stored: before[id], text: nameOf(oldGroup, before[id])}, value{stored: after[id], text: nameOf(group, after[id])})
	}
	memory := func(launch *leapmuxv1.AgentLaunch) value {
		if launch.GetWithoutWorkspaceMemory() {
			return plain("not used")
		}
		return plain("used")
	}
	c.compare("Memory of the workspace", memory(old), memory(next))
}

func program(launch *leapmuxv1.AgentLaunch) value {
	provider := launch.GetAgentProvider()
	v := value{stored: provider.String(), text: agentlabels.DisplayName(provider)}
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		if launch.GetRoleId() != "" {
			v.text = "the agent of the role"
		} else {
			v.text = ""
		}
	}
	return v
}

func (c *comparison) role(id string) value {
	if id == "" {
		return value{}
	}
	return value{stored: id, text: cmp.Or(c.roleName(id), "a deleted role")}
}

// ---- The events ----

// eventPair has the two versions of one event. An added event has no old one, and a removed event has no next one.
type eventPair struct{ old, next *leapmuxv1.AutomationEvent }

func isCheck(event *leapmuxv1.AutomationEvent) bool { return event.GetCheck() != nil }

func (p eventPair) isCheck() bool { return isCheck(cmp.Or(p.next, p.old)) }

func eventKind(event *leapmuxv1.AutomationEvent) string {
	switch {
	case isCheck(event):
		return "Check"
	case event.GetWebhook() != nil:
		return "Webhook"
	default:
		return "Time"
	}
}

// pairEvents finds the two versions of each event by its ID.
//
// A file has no IDs, so a time without a title gets a new ID with another schedule, and a check with another title. When
// one time goes and one comes, they are two versions of one time for the user. The same holds for a check.
func pairEvents(before, after []*leapmuxv1.AutomationEvent) []eventPair {
	gone := slices.Clone(before)
	var pairs []eventPair
	for _, next := range after {
		pair := eventPair{next: next}
		if i := slices.IndexFunc(gone, func(old *leapmuxv1.AutomationEvent) bool {
			return old.GetEventId() == next.GetEventId() && eventKind(old) == eventKind(next)
		}); i >= 0 {
			pair.old = gone[i]
			gone = slices.Delete(gone, i, i+1)
		}
		pairs = append(pairs, pair)
	}
	for _, kind := range []string{"Check", "Time", "Webhook"} {
		from := indexes(gone, func(old *leapmuxv1.AutomationEvent) bool { return eventKind(old) == kind })
		to := indexes(pairs, func(pair eventPair) bool { return pair.old == nil && eventKind(pair.next) == kind })
		if len(from) == 1 && len(to) == 1 {
			pairs[to[0]].old = gone[from[0]]
			gone = slices.Delete(gone, from[0], from[0]+1)
		}
	}
	for _, old := range gone {
		pairs = append(pairs, eventPair{old: old})
	}
	return pairs
}

// indexes returns the place of each item that fits.
func indexes[T any](items []T, fits func(T) bool) []int {
	var found []int
	for i, item := range items {
		if fits(item) {
			found = append(found, i)
		}
	}
	return found
}

// place identifies an event, or the condition.
type place struct{ kind, title string }

// label is about the event itself with an empty part, or about a part of it, such as ", shell".
func (p place) label(part string) string {
	if p.title == "" {
		return p.kind + part
	}
	return p.kind + part + ": " + p.title
}

// placeOf identifies an event that both versions have. A time without a title needs its schedule only beside another time.
func (c *comparison) placeOf(pair eventPair) place {
	p := place{kind: eventKind(pair.old), title: pair.old.GetTitle()}
	if len(indexes(c.events, func(other eventPair) bool { return eventKind(cmp.Or(other.old, other.next)) == p.kind })) > 1 {
		p.title = EventTitle(pair.old)
	}
	return p
}

// compareEvents says everything about the events that compareCommands did not say.
func (c *comparison) compareEvents() {
	for _, pair := range c.events {
		old, next := pair.old, pair.next
		if eventKind(cmp.Or(old, next)) == "Webhook" {
			c.compareWebhook(pair)
			continue
		}
		switch {
		case pair.isCheck() && (old == nil || next == nil):
			continue // compareCommands said everything.
		case old == nil:
			c.compare(place{kind: "New time", title: next.GetTitle()}.label(""), value{}, plain(describeTime(next.GetTime())))
			continue
		case next == nil:
			c.compare(place{kind: "Removed time", title: old.GetTitle()}.label(""), plain(describeTime(old.GetTime())), value{})
			continue
		}
		p := c.placeOf(pair)
		if pair.isCheck() {
			before, after := old.GetCheck().GetIntervalSeconds(), next.GetCheck().GetIntervalSeconds()
			c.compare(p.label(", interval"), plain(everyText(before)), plain(everyText(after)))
		} else {
			c.compareTime(p, old.GetTime(), next.GetTime())
		}
		c.compare(p.label(", title"),
			value{stored: old.GetTitle(), text: EventTitle(old)}, value{stored: next.GetTitle(), text: EventTitle(next)})
	}
}

func (c *comparison) compareWebhook(pair eventPair) {
	old, next := pair.old, pair.next
	if old == nil {
		c.compare(place{kind: "New webhook", title: next.GetTitle()}.label(""), value{}, plain(WebhookModeText(next.GetWebhook().GetMode())))
		return
	}
	if next == nil {
		c.compare(place{kind: "Removed webhook", title: old.GetTitle()}.label(""), plain(WebhookModeText(old.GetWebhook().GetMode())), value{})
		return
	}
	p := c.placeOf(pair)
	before, after := old.GetWebhook(), next.GetWebhook()
	c.compare(p.label(", title"), plain(old.GetTitle()), plain(next.GetTitle()))
	c.compare(p.label(", mode"), plain(WebhookModeText(before.GetMode())), plain(WebhookModeText(after.GetMode())))
	c.compare(p.label(", signature header"), plain(before.GetSignatureHeader()), plain(after.GetSignatureHeader()))
	c.compare(p.label(", runs per hour"), plain(strconv.FormatUint(uint64(before.GetMaxRunsPerHour()), 10)), plain(strconv.FormatUint(uint64(after.GetMaxRunsPerHour()), 10)))
	c.compare(p.label(", deduplication window in seconds"), plain(strconv.FormatUint(uint64(before.GetDedupWindowSeconds()), 10)), plain(strconv.FormatUint(uint64(after.GetDedupWindowSeconds()), 10)))
}

func (c *comparison) compareTime(p place, old, next *leapmuxv1.AutomationSchedule) {
	c.compare(p.label(""), value{stored: old.GetExpression(), text: ScheduleText(old.GetExpression())},
		value{stored: next.GetExpression(), text: ScheduleText(next.GetExpression())})
	c.compare(p.label(", zone"), plain(old.GetTimeZone()), plain(next.GetTimeZone()))
	c.compare(p.label(", start"), plain(startText(old.GetRandomDelaySeconds())), plain(startText(next.GetRandomDelaySeconds())))
	c.compare(p.label(", when the machine was off"), plain(absenceText(old.GetRunAfterAbsence())), plain(absenceText(next.GetRunAfterAbsence())))
}

// describeTime returns every value of a time. Without a random delay, the time itself says when a run starts.
func describeTime(schedule *leapmuxv1.AutomationSchedule) string {
	text := ScheduleText(schedule.GetExpression()) + ", " + cmp.Or(schedule.GetTimeZone(), "no zone")
	if delay := schedule.GetRandomDelaySeconds(); delay != 0 {
		text += ", " + startText(delay)
	}
	if schedule.GetRunAfterAbsence() {
		return text + ", and once after the machine was off"
	}
	return text + ", and not after the machine was off"
}

func everyText(seconds uint32) string {
	text := DurationText(time.Duration(seconds) * time.Second)
	if unit, isOne := strings.CutPrefix(text, "1 "); isOne && !strings.Contains(unit, " ") {
		text = unit
	}
	return "every " + text
}

func startText(delaySeconds uint32) string {
	if delaySeconds == 0 {
		return "exactly on time"
	}
	return "up to " + DurationText(time.Duration(delaySeconds)*time.Second) + " later"
}

func absenceText(runsAfterwards bool) string {
	if runsAfterwards {
		return "run once after it returns"
	}
	return "skip the time"
}

// ---- The rest ----

func (c *comparison) compareRest() {
	old, next := c.before.GetLaunch(), c.after.GetLaunch()
	c.compareCode("Folder", folder(old), folder(next))
	c.compareCode("Additional folders",
		plain(strings.Join(old.GetAdditionalDirs(), "\n")), plain(strings.Join(next.GetAdditionalDirs(), "\n")))
	c.compareCode("Git mode", gitMode(old.GetGitSetup()), gitMode(next.GetGitSetup()))
	c.compare("Checkout pin", plain(old.GetCheckoutPinId()), plain(next.GetCheckoutPinId()))
	limit := func(ms uint64) value {
		return value{stored: strconv.FormatUint(ms, 10), text: DurationText(time.Duration(ms) * time.Millisecond)}
	}
	c.compare("Stop a run after", limit(c.before.GetRunLimitMs()), limit(c.after.GetRunLimitMs()))
	end := func(notifies bool) value {
		if notifies {
			return plain("tells you")
		}
		return plain("quiet")
	}
	c.compare("When a run ends", end(c.before.GetNotifyWhenDone()), end(c.after.GetNotifyWhenDone()))
	c.compare("Name", plain(c.before.GetName()), plain(c.after.GetName()))
}

func folder(launch *leapmuxv1.AgentLaunch) value {
	if !launch.GetScratch() {
		return plain(launch.GetWorkingDir())
	}
	return value{stored: strings.TrimSpace("Scratch " + launch.GetWorkingDir()), text: "Scratch"}
}

// gitMode returns the name of a mode in the launcher, with its branch or its path.
func gitMode(setup *leapmuxv1.GitSetup) value {
	describe := func(ref func(string) string) string {
		from := func(base string) string {
			if base == "" {
				return ", from the current branch)"
			}
			return ", from " + ref(base) + ")"
		}
		switch mode := setup.GetMode().(type) {
		case *leapmuxv1.GitSetup_CreateWorktree:
			return "Create New Worktree (" + ref(mode.CreateWorktree.GetBranch()) + from(mode.CreateWorktree.GetBaseBranch())
		case *leapmuxv1.GitSetup_CreateBranch:
			return "Create New Branch (" + ref(mode.CreateBranch.GetName()) + from(mode.CreateBranch.GetBaseBranch())
		case *leapmuxv1.GitSetup_CheckoutBranch:
			return "Switch to Branch (" + ref(mode.CheckoutBranch) + ")"
		case *leapmuxv1.GitSetup_UseWorktree:
			if branch, isBranch := mode.UseWorktree.GetSelector().(*leapmuxv1.GitWorktreeSelector_Branch); isBranch {
				return "Use Existing Worktree (branch " + ref(branch.Branch) + ")"
			}
			return "Use Existing Worktree (" + mode.UseWorktree.GetPath() + ")"
		}
		return "Use Current State"
	}
	return value{stored: describe(func(ref string) string { return ref }), text: describe(shortRef)}
}

// shortRef returns a ref as the app shows it, such as "origin/main". A ref such as "refs/remotes/origin/x:refs/heads/x"
// makes a new local branch from a remote one, and both stand in the text.
func shortRef(ref string) string {
	if source, branch, isBoth := strings.Cut(ref, ":"); isBoth {
		return shortRef(branch) + " from " + shortRef(source)
	}
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
}
