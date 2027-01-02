package automationfile

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// Fault is one value of an Automation that nobody can save.
type Fault struct {
	// Field is the place of the value as the file writes it, such as "events[0].every". A value that is missing has the
	// place where it belongs.
	Field string
	// Text says what is wrong. It is complete without the field, because the form shows it below the field, and the file
	// shows it with the line.
	Text string
	// Other is the field of the second value when two values do not fit together. It is empty otherwise.
	Other string
}

// longestAddition is what a run adds to the branch prefix: the date, the time, and the first 4 characters of its ID.
const longestAddition = "-20261228-0900-4f2a"

// Check returns every fault of a spec that shows without the machine. The reader of a file calls it, and so does a save,
// so a value has one rule and one text in the form, in a file, and in a call.
//
// It says nothing about the role, the folder, and the shells, because only the machine knows them. It also accepts a time
// without a zone, which means the zone of the machine. The save must fill it in, because automation.ParseSchedule needs one.
func Check(spec *leapmuxv1.AutomationSpec) []Fault {
	var c checker
	switch name := spec.GetName(); {
	case isBlank(name):
		c.add("name", "An Automation needs a name.")
	case len(name) > contracts.AutomationNameMaxBytes:
		c.add("name", "The name has %d bytes. Use at most %d.", len(name), contracts.AutomationNameMaxBytes)
	case !fitsOneLine(name):
		c.add("name", "The name must not have %s.", outsideOneLine)
	}
	c.launch(spec.GetLaunch(), LaunchKey(spec))
	c.events(spec.GetEvents())
	c.condition(spec.GetOnlyIf())
	switch instruction, term := spec.GetInstruction(), spec.GetTerminal(); {
	case term != nil:
		c.command("terminal.command", "The terminal", term.GetCommand())
		if strings.ContainsRune(term.GetCommand(), 0) {
			c.add("terminal.command", "The command cannot contain a null byte.")
		}
		launch := spec.GetLaunch()
		location := &leapmuxv1.AgentLaunch{WorkingDir: launch.GetWorkingDir(), Scratch: launch.GetScratch(), GitSetup: launch.GetGitSetup()}
		if instruction != "" || spec.GetTidiesMemory() || (launch != nil && !proto.Equal(launch, location)) {
			c.add("terminal", "A terminal run cannot use agent settings or instructions.")
		}
	case isBlank(instruction):
		c.add("instruction", "An Automation needs an instruction.")
	case len(instruction) > contracts.AutomationInstructionMaxBytes:
		c.add("instruction", "The instruction has %d bytes. Use at most %d.", len(instruction), contracts.AutomationInstructionMaxBytes)
	}
	c.duration("stop_after", runLimit, runLimit.of(spec.GetRunLimitMs()))
	return c.faults
}

// CheckTime returns every fault of the schedule of one time. The fields are the keys of a time, such as "zone".
func CheckTime(schedule *leapmuxv1.AutomationSchedule) []Fault {
	var c checker
	c.time("", schedule)
	return c.faults
}

type checker struct{ faults []Fault }

func (c *checker) add(field, format string, args ...any) {
	c.faults = append(c.faults, Fault{Field: field, Text: fmt.Sprintf(format, args...)})
}

func (c *checker) duration(field string, limits span, d time.Duration) {
	if text := limits.fault(d); text != "" {
		c.add(field, "%s", text)
	}
}

func (c *checker) command(field, what, command string) {
	switch {
	case isBlank(command):
		c.add(field, "%s has no command.", what)
	case len(command) > contracts.AutomationCheckCommandMaxBytes:
		c.add(field, "The command has %d bytes. Use at most %d.", len(command), contracts.AutomationCheckCommandMaxBytes)
	}
}

// LaunchKey returns the section of an Automation file that holds the folder and Git settings.
func LaunchKey(spec *leapmuxv1.AutomationSpec) string {
	if spec.GetTerminal() != nil {
		return "terminal"
	}
	return "agent"
}

func (c *checker) launch(launch *leapmuxv1.AgentLaunch, block string) {
	// launchspec has the rules of a launch. It reads the same words from a file.
	written := launchspec.FromLaunch(launch, nil)
	if _, err := written.BuildWithoutRole(nil); err != nil {
		c.add(block, "%s", err)
	}
	if launch.GetPermissionPreset() != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED &&
		launch.GetAgentProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS &&
		launch.GetOptions()[optionids.PermissionMode] != "" {
		c.add("agent.permission_mode", "Choose permissions or a permission mode, and not both.")
	}
	field, prefix := block+".worktree", launch.GetGitSetup().GetCreateWorktree().GetBranch()
	if prefix == "" {
		field, prefix = block+".new_branch", launch.GetGitSetup().GetCreateBranch().GetName()
	}
	if prefix == "" {
		return
	}
	if len(prefix) > contracts.AutomationBranchPrefixMaxBytes {
		c.add(field, "The branch prefix has %d bytes. Use at most %d.", len(prefix), contracts.AutomationBranchPrefixMaxBytes)
	} else if invalid, ok := errors.AsType[*gitutil.BranchNameError](gitutil.ValidateBranchName(prefix + longestAddition)); ok {
		c.add(field, "This gives no valid branch name: it %s.", invalid.Reason)
	}
}

func (c *checker) events(events []*leapmuxv1.AutomationEvent) {
	if len(events) == 0 {
		c.add("events", "An Automation needs at least one event.")
	}
	if len(events) > contracts.AutomationEventsMax {
		c.add(eventField(contracts.AutomationEventsMax), "An Automation has at most %d events.", contracts.AutomationEventsMax)
	}
	first := map[identity]int{}
	for i, event := range events {
		field := eventField(i)
		switch kind := event.GetKind().(type) {
		case *leapmuxv1.AutomationEvent_Time:
			c.time(field+".", kind.Time)
		case *leapmuxv1.AutomationEvent_Check:
			c.command(field+".check", "The check", kind.Check.GetCommand())
			c.duration(field+".every", interval, interval.of(uint64(kind.Check.GetIntervalSeconds())))
		case *leapmuxv1.AutomationEvent_Webhook:
			c.webhook(field+".webhook", kind.Webhook)
		default:
			c.add(field, "An event needs a time, a check, or a webhook.")
			continue
		}
		c.title(field+".title", event)
		self := identityOf(event)
		if isBlank(self.title) {
			continue
		}
		if other, twice := first[self]; twice {
			c.faults = append(c.faults, Fault{
				Field: field + ".title", Other: eventField(other) + ".title",
				Text: fmt.Sprintf("Two %ss have the title %q. Give each one its own title.", self.kind, self.title),
			})
			continue
		}
		first[self] = i
	}
}

func (c *checker) webhook(field string, webhook *leapmuxv1.AutomationWebhook) {
	mode := webhook.GetMode()
	if automation.WebhookModeText(mode) == "" {
		c.add(field+".mode", "Use doorbell or mailbox.")
	}
	if header := webhook.GetSignatureHeader(); header != "" {
		if mode != leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX {
			c.add(field+".signature_header", "Only a sealed mailbox can verify a signature.")
		} else if len(header) > 128 || !httpguts.ValidHeaderFieldName(header) {
			c.add(field+".signature_header", "Enter a valid HTTP header name with at most 128 characters.")
		}
	}
}

func (c *checker) title(field string, event *leapmuxv1.AutomationEvent) {
	switch title := event.GetTitle(); {
	case isBlank(title) && event.GetCheck() != nil:
		c.add(field, "A check needs a title that says what the problem is.")
	case utf8.RuneCountInString(title) > contracts.AutomationEventTitleMaxChars:
		c.add(field, "The title has %d characters. Use at most %d.", utf8.RuneCountInString(title), contracts.AutomationEventTitleMaxChars)
	case !fitsOneLine(title):
		c.add(field, "The title must not have %s.", outsideOneLine)
	}
}

// time checks a schedule. The parent is what stands before each of its keys in a field.
func (c *checker) time(parent string, schedule *leapmuxv1.AutomationSchedule) {
	if zone := schedule.GetTimeZone(); zone != "" {
		if _, err := automation.LoadZone(zone); err != nil {
			c.add(parent+"zone", "%s", err)
		}
	}
	if _, err := automation.ParseSchedule(schedule.GetExpression(), "UTC"); err != nil {
		c.add(parent+"time", "%s", err)
	}
	c.duration(parent+"random_delay", randomDelay, randomDelay.of(uint64(schedule.GetRandomDelaySeconds())))
}

func (c *checker) condition(condition *leapmuxv1.AutomationCondition) {
	switch {
	case condition == nil:
	case condition.GetCommand() == "" && condition.GetShell() != "":
		c.add("only_if_shell", "The condition has a shell and no command.")
	default:
		c.command("only_if", "The condition", condition.GetCommand())
	}
}

func eventField(i int) string { return fmt.Sprintf("events[%d]", i) }

func isBlank(text string) bool { return strings.TrimSpace(text) == "" }

// outsideOneLine says what fitsOneLine refuses.
const outsideOneLine = "a line break, a control character, or a space at its start or its end"

func fitsOneLine(text string) bool {
	return strings.TrimSpace(text) == text && !strings.ContainsFunc(text, unicode.IsControl)
}

// span says which durations a setting takes. The spec stores a duration as a number of units.
type span struct {
	what      string
	min, max  time.Duration
	unit      time.Duration
	step      time.Duration
	stepWords string
}

var (
	interval = span{
		what: "The interval", stepWords: "whole seconds", unit: time.Second, step: time.Second,
		min: contracts.AutomationCheckMinIntervalSeconds * time.Second, max: contracts.AutomationCheckMaxIntervalSeconds * time.Second,
	}
	randomDelay = span{
		what: "The random delay", stepWords: "whole minutes", unit: time.Second, step: time.Minute,
		max: contracts.AutomationRandomDelayMaxSeconds * time.Second,
	}
	runLimit = span{
		what: "The time limit", stepWords: "whole milliseconds", unit: time.Millisecond, step: time.Millisecond,
		min: contracts.AutomationRunMinMs * time.Millisecond, max: contracts.AutomationRunMaxMs * time.Millisecond,
	}
)

// of returns the duration that a spec stores. A number that no Duration can hold becomes the longest one, which is outside
// of each span.
func (s span) of(units uint64) time.Duration {
	const longest = time.Duration(1<<63 - 1)
	if units > uint64(longest/s.unit) {
		return longest
	}
	return time.Duration(units) * s.unit
}

// fault says why a setting does not take a duration, or it returns "".
func (s span) fault(d time.Duration) string {
	switch {
	case d < s.min || d > s.max:
		return fmt.Sprintf("%s is %s. Use %s to %s.", s.what, automation.DurationText(d), automation.DurationText(s.min), automation.DurationText(s.max))
	case d%s.step != 0:
		return fmt.Sprintf("%s is %s. Use %s.", s.what, automation.DurationText(d), s.stepWords)
	}
	return ""
}
