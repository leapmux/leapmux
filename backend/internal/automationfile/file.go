// Package automationfile holds what a person writes for an Automation. It reads and writes the file of `leapmux automation
// apply`, it checks the values, and it finds the events of the present version again.
//
// The command line and the Worker both import it, as they do with launchspec. The command line reads the file. The Worker
// writes it for each client, and it checks a save with the same function as the reader. So the form, a file, and a call
// have one set of rules.
package automationfile

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/internal/worker/automation"
)

type text = yamlfile.Value[string]

// document is the file. The tags are its keys, and their order is the one of a written file.
type document struct {
	Name           text                 `yaml:"name,omitempty"`
	Machine        text                 `yaml:"machine,omitempty"`
	Agent          launchspec.Spec      `yaml:"agent,omitempty"`
	Terminal       *Terminal            `yaml:"terminal,omitempty"`
	Events         []event              `yaml:"events,omitempty"`
	OnlyIf         text                 `yaml:"only_if,omitempty"`
	OnlyIfShell    text                 `yaml:"only_if_shell,omitempty"`
	Instruction    text                 `yaml:"instruction,omitempty"`
	StopAfter      text                 `yaml:"stop_after,omitempty"`
	NotifyWhenDone yamlfile.Value[bool] `yaml:"notify_when_done,omitempty"`
	TidiesMemory   yamlfile.Value[bool] `yaml:"tidies_memory,omitempty"`

	agentLine, terminalLine, eventsLine int
}

// Terminal is the command and location of a terminal run in a file.
type Terminal struct {
	WorkingDir     text                 `json:"working_dir,omitzero" yaml:"working_dir,omitempty"`
	Scratch        yamlfile.Value[bool] `json:"scratch,omitzero" yaml:"scratch,omitempty"`
	launchspec.Git `yaml:",inline"`
	Shell          text `json:"shell,omitzero" yaml:"shell,omitempty"`
	Command        text `json:"command" yaml:"command"`
}

func (d *document) location() launchspec.Spec {
	if term := d.Terminal; term != nil {
		return launchspec.Spec{WorkingDir: term.WorkingDir, Scratch: term.Scratch, Git: term.Git}
	}
	return d.Agent
}

// TerminalOf gives the terminal settings of a saved spec, or nil for agent runs.
func TerminalOf(spec *leapmuxv1.AutomationSpec) *Terminal {
	term := spec.GetTerminal()
	if term == nil {
		return nil
	}
	location := launchspec.FromLaunch(spec.GetLaunch(), nil)
	return &Terminal{WorkingDir: location.WorkingDir, Scratch: location.Scratch, Git: location.Git,
		Shell: stated(term.GetShell()), Command: yamlfile.Of(term.GetCommand())}
}

// event is a time, a check, or a webhook. Only the first four values belong to a time, only the next three belong to a check, and only webhook belongs to a webhook.
type event struct {
	Time        text          `yaml:"time,omitempty"`
	Zone        text          `yaml:"zone,omitempty"`
	Missed      text          `yaml:"missed,omitempty"`
	RandomDelay text          `yaml:"random_delay,omitempty"`
	Check       text          `yaml:"check,omitempty"`
	Shell       text          `yaml:"shell,omitempty"`
	Every       text          `yaml:"every,omitempty"`
	Title       text          `yaml:"title,omitempty"`
	Webhook     *webhookEvent `yaml:"webhook,omitempty"`

	line int
}

type webhookEvent struct {
	Mode               text                   `yaml:"mode,omitempty"`
	SignatureHeader    text                   `yaml:"signature_header,omitempty"`
	MaxRunsPerHour     yamlfile.Value[uint32] `yaml:"max_runs_per_hour,omitempty"`
	DedupWindowSeconds yamlfile.Value[uint32] `yaml:"dedup_window_seconds,omitempty"`
	line               int
}

// The values of `missed`. The first one is the default.
const (
	missedRunOnce = "run-once"
	missedSkip    = "skip"
)

func readDocument(o *yamlfile.Object) document {
	d := document{
		Name:           yamlfile.Take[string](o, "name"),
		Machine:        yamlfile.Take[string](o, "machine"),
		OnlyIf:         yamlfile.Take[string](o, "only_if"),
		OnlyIfShell:    yamlfile.Take[string](o, "only_if_shell"),
		Instruction:    yamlfile.Take[string](o, "instruction"),
		StopAfter:      yamlfile.Take[string](o, "stop_after"),
		NotifyWhenDone: yamlfile.Take[bool](o, "notify_when_done"),
		TidiesMemory:   yamlfile.Take[bool](o, "tidies_memory"),
		agentLine:      o.LineOf("agent"),
		eventsLine:     o.LineOf("events"),
	}
	if agent := o.Object("agent"); agent != nil {
		d.Agent = launchspec.Read(agent)
	}
	if term := o.Object("terminal"); term != nil {
		d.Terminal = &Terminal{Command: yamlfile.Take[string](term, "command"), Shell: yamlfile.Take[string](term, "shell"),
			WorkingDir: yamlfile.TakePath(term, "working_dir"), Scratch: yamlfile.Take[bool](term, "scratch"), Git: launchspec.ReadGit(term)}
		d.terminalLine = term.Line
	}
	for _, item := range o.Objects("events") {
		d.Events = append(d.Events, readEvent(item))
	}
	return d
}

func readEvent(o *yamlfile.Object) event {
	e := event{
		line:  o.Line,
		Time:  yamlfile.Take[string](o, "time"),
		Check: yamlfile.Take[string](o, "check"),
		Title: yamlfile.Take[string](o, "title"),
	}
	if webhook := o.Object("webhook"); webhook != nil {
		e.Webhook = &webhookEvent{
			Mode:               yamlfile.Take[string](webhook, "mode"),
			SignatureHeader:    yamlfile.Take[string](webhook, "signature_header"),
			MaxRunsPerHour:     yamlfile.Take[uint32](webhook, "max_runs_per_hour"),
			DedupWindowSeconds: yamlfile.Take[uint32](webhook, "dedup_window_seconds"),
			line:               webhook.Line,
		}
	}
	// A key of the other kind stays in the object, so the reader refuses it as an unknown one.
	switch {
	case e.Time.Set && !e.Check.Set && e.Webhook == nil:
		o.Is("a time")
	case e.Check.Set && !e.Time.Set && e.Webhook == nil:
		o.Is("a check")
	case e.Webhook != nil && !e.Time.Set && !e.Check.Set:
		o.Is("a webhook")
	}
	if e.Time.Set || (!e.Check.Set && e.Webhook == nil) {
		e.Zone = yamlfile.Take[string](o, "zone")
		e.Missed = yamlfile.Take[string](o, "missed")
		e.RandomDelay = yamlfile.Take[string](o, "random_delay")
	}
	if e.Check.Set || (!e.Time.Set && e.Webhook == nil) {
		e.Shell = yamlfile.Take[string](o, "shell")
		e.Every = yamlfile.Take[string](o, "every")
	}
	return e
}

// lines returns the line of each value that somebody wrote, by its place, such as "events[0].every".
func (d *document) lines() map[string]int {
	lines := map[string]int{"agent": d.agentLine, "events": d.eventsLine}
	addLines(lines, "", reflect.ValueOf(d).Elem())
	addLines(lines, "agent.", reflect.ValueOf(d.Agent))
	if d.Terminal != nil {
		lines["terminal"] = d.terminalLine
		addLines(lines, "terminal.", reflect.ValueOf(*d.Terminal))
	}
	// Two values contradict each other here, and the later one is what the person looks at.
	lines["agent.permission_mode"] = max(d.Agent.Permissions.Line, d.Agent.PermissionMode.Line)
	for i, e := range d.Events {
		field := eventField(i)
		lines[field] = e.line
		addLines(lines, field+".", reflect.ValueOf(e))
		if e.Webhook != nil {
			lines[field+".webhook"] = e.Webhook.line
			addLines(lines, field+".webhook.", reflect.ValueOf(*e.Webhook))
		}
	}
	return lines
}

// addLines adds the line of each value of a struct, by the key of its tag. A list has the line of its first item.
func addLines(lines map[string]int, parent string, values reflect.Value) {
	for _, field := range reflect.VisibleFields(values.Type()) {
		value := values.FieldByIndex(field.Index)
		if value.Kind() == reflect.Slice && value.Len() > 0 {
			value = value.Index(0)
		}
		key := keyOf(field)
		if key == "" || value.Kind() != reflect.Struct {
			continue
		}
		if line := value.FieldByName("Line"); line.IsValid() {
			lines[parent+key] = int(line.Int())
		}
	}
}

// File is a file that somebody wrote, without a fault that shows without the machine.
type File struct {
	// Machine is what the file says about the Worker, such as its name. It is not set when the file says nothing.
	Machine yamlfile.Value[string]

	agent launchspec.Spec
	spec  *leapmuxv1.AutomationSpec
	lines map[string]int
}

// LineOf returns the line of a value, such as "events[0].every". For a value that nobody wrote, it is the line of the
// object where the value belongs, or 0 at the top level. A save finds more faults than Read, and it knows only the places.
func (f *File) LineOf(field string) int { return lineOf(f.lines, field) }

// FileFault is one fault of a file.
type FileFault struct {
	// Field is the place of the value, as Fault.Field. It is empty for a file whose form is wrong.
	Field string
	// Err has the line and the text, which is complete without the field.
	Err *yamlfile.Error
}

func (f FileFault) Error() string { return f.Err.Error() }

func (f FileFault) Unwrap() error { return f.Err }

// Faults is the error of Read. It has every fault, in the order of the lines. A fault without a line, such as a missing
// name, comes first.
type Faults []FileFault

func (f Faults) Error() string {
	texts := make([]string, len(f))
	for i, fault := range f {
		texts[i] = fault.Error()
	}
	return strings.Join(texts, "\n")
}

func (f Faults) Unwrap() []error {
	faults := make([]error, len(f))
	for i, fault := range f {
		faults[i] = fault
	}
	return faults
}

// Read reads a file in YAML or JSON. Its error is always a Faults. A file whose form is wrong has one fault, such as one
// with an unknown key, because the reader cannot know what else the person meant. Otherwise, Faults has every wrong value,
// and at most one of the agent.
func Read(data []byte) (*File, error) {
	var d document
	if err := yamlfile.Read(data, func(o *yamlfile.Object) { d = readDocument(o) }); err != nil {
		return nil, Faults{{Err: faultOf(err)}}
	}
	r := reader{lines: d.lines(), refused: map[string]bool{}}
	file := &File{Machine: d.Machine, agent: d.location(), spec: r.spec(&d), lines: r.lines}
	for _, fault := range Check(file.spec) {
		// The reader left this value out, so Check misses it only for this reason.
		if !r.refused[fault.Field] {
			message := fault.Text
			if fault.Other != "" {
				message += fmt.Sprintf(" The other one is at line %d.", file.LineOf(fault.Other))
			}
			r.fail(fault.Field, yamlfile.Errorf(file.LineOf(fault.Field), "%s", message))
		}
	}
	if len(r.faults) > 0 {
		slices.SortStableFunc(r.faults, func(a, b FileFault) int { return a.Err.Line - b.Err.Line })
		return nil, r.faults
	}
	return file, nil
}

func faultOf(err error) *yamlfile.Error {
	if fault, ok := errors.AsType[*yamlfile.Error](err); ok {
		return fault
	}
	return &yamlfile.Error{Err: err}
}

// RoleDirectory returns the working directory whose repository supplies roles for the agent of the
// file, or "" for Scratch or when the file states no folder.
func (f *File) RoleDirectory() string {
	if f == nil || f.agent.Scratch.V {
		return ""
	}
	if dir := strings.TrimSpace(f.agent.WorkingDir.V); dir != "" {
		return dir
	}
	if launch, err := f.agent.BuildWithoutRole(nil); err == nil {
		return strings.TrimSpace(launch.GetGitSetup().GetUseWorktree().GetPath())
	}
	return ""
}

// Spec returns the Automation of a file. It finds the role of the agent with roles, which launchspec describes. A role that
// does not exist is an *yamlfile.Error with its line.
//
// Three values stay open, because only the machine knows them: the zone of a time without one, a shell that the file does
// not state, and the permission mode of the role or of the user.
func (f *File) Spec(roles launchspec.RoleResolver) (*leapmuxv1.AutomationSpec, error) {
	launch, err := f.agent.Build(nil, roles)
	if err != nil {
		return nil, err
	}
	spec := proto.CloneOf(f.spec)
	spec.Launch = launch
	return spec, nil
}

// reader turns the texts of a file into the values of a spec, and collects the faults.
type reader struct {
	lines map[string]int
	// refused has each field with a fault.
	refused map[string]bool
	faults  Faults
}

func (r *reader) fail(field string, fault *yamlfile.Error) {
	r.refused[field] = true
	r.faults = append(r.faults, FileFault{Field: field, Err: fault})
}

func lineOf(lines map[string]int, field string) int {
	if line := lines[field]; line != 0 {
		return line
	}
	if end := strings.LastIndexByte(field, '.'); end > 0 {
		return lines[field[:end]]
	}
	return 0
}

// optional returns a text that a person can leave out, or "". It refuses an empty one, as launchspec does.
func (r *reader) optional(value text, field string) string {
	if value.Set && isBlank(value.V) {
		r.fail(field, yamlfile.Errorf(value.Line, "%s is empty", field[strings.LastIndexByte(field, '.')+1:]))
		return ""
	}
	return value.V
}

// duration returns a duration in the unit of the spec, or otherwise when nobody wrote one.
func (r *reader) duration(value text, field string, limits span, otherwise uint64) uint64 {
	if !value.Set {
		return otherwise
	}
	d, err := config.ParseDuration(value.V)
	fault := limits.fault(d)
	if err != nil {
		fault = fmt.Sprintf("%q is not a duration. Use a number with a unit, such as 5m or 2h.", value.V)
	}
	if fault != "" {
		r.fail(field, yamlfile.Errorf(value.Line, "%s", fault))
		return 0
	}
	return uint64(d / limits.unit)
}

func (r *reader) spec(d *document) *leapmuxv1.AutomationSpec {
	r.optional(d.Machine, "machine")
	spec := &leapmuxv1.AutomationSpec{
		Name: d.Name.V, Instruction: d.Instruction.V, NotifyWhenDone: d.NotifyWhenDone.V, TidiesMemory: d.TidiesMemory.V,
		RunLimitMs: r.duration(d.StopAfter, "stop_after", runLimit, contracts.AutomationRunDefaultMs),
	}
	block := "agent"
	if term := d.Terminal; term != nil {
		block = "terminal"
		if d.agentLine != 0 || d.Instruction.Set {
			r.fail(block, yamlfile.Errorf(d.terminalLine, "Choose terminal or agent with instruction."))
		}
		spec.Terminal = &leapmuxv1.AutomationTerminal{Command: term.Command.V, Shell: r.optional(term.Shell, "terminal.shell")}
	}
	location := d.location()
	launch, err := location.BuildWithoutRole(nil)
	if err != nil {
		r.fail(block, faultOf(err))
	}
	spec.Launch = launch
	if d.OnlyIf.Set || d.OnlyIfShell.Set {
		spec.OnlyIf = &leapmuxv1.AutomationCondition{Command: d.OnlyIf.V, Shell: r.optional(d.OnlyIfShell, "only_if_shell")}
	}
	for i, e := range d.Events {
		spec.Events = append(spec.Events, r.event(eventField(i), e))
	}
	return spec
}

func (r *reader) event(field string, e event) *leapmuxv1.AutomationEvent {
	built := &leapmuxv1.AutomationEvent{Title: r.optional(e.Title, field+".title")}
	switch {
	case e.Webhook != nil && (e.Time.Set || e.Check.Set):
		r.fail(field, yamlfile.Errorf(max(e.Webhook.line, e.Time.Line, e.Check.Line), "A webhook must be a separate event."))
	case e.Webhook != nil:
		var mode leapmuxv1.AutomationWebhookMode
		switch e.Webhook.Mode.V {
		case "doorbell":
			mode = leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL
		case "mailbox":
			mode = leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX
		}
		built.Kind = &leapmuxv1.AutomationEvent_Webhook{Webhook: &leapmuxv1.AutomationWebhook{
			Mode: mode, SignatureHeader: r.optional(e.Webhook.SignatureHeader, field+".webhook.signature_header"),
			MaxRunsPerHour: e.Webhook.MaxRunsPerHour.V, DedupWindowSeconds: e.Webhook.DedupWindowSeconds.V,
		}}
	case e.Time.Set && e.Check.Set:
		r.fail(field, yamlfile.Errorf(max(e.Time.Line, e.Check.Line), "An event has a time or a check, and not both. Write two events."))
	case e.Time.Set:
		schedule := &leapmuxv1.AutomationSchedule{
			Expression: e.Time.V, TimeZone: r.optional(e.Zone, field+".zone"),
			RandomDelaySeconds: uint32(r.duration(e.RandomDelay, field+".random_delay", randomDelay, 0)),
		}
		switch missed := r.optional(e.Missed, field+".missed"); missed {
		case "", missedRunOnce:
			schedule.RunAfterAbsence = true
		case missedSkip:
		default:
			r.fail(field+".missed", yamlfile.Errorf(e.Missed.Line, "missed is %q. Use %s or %s.", missed, missedRunOnce, missedSkip))
		}
		built.Kind = &leapmuxv1.AutomationEvent_Time{Time: schedule}
	case e.Check.Set:
		built.Kind = &leapmuxv1.AutomationEvent_Check{Check: &leapmuxv1.AutomationCheck{
			Shell: r.optional(e.Shell, field+".shell"), Command: e.Check.V,
			IntervalSeconds: uint32(r.duration(e.Every, field+".every", interval, contracts.AutomationCheckDefaultIntervalSeconds)),
		}}
	}
	return built
}

// Write returns the file of an Automation as YAML. It leaves out each value that is the default. machine is the Worker, or ""
// to leave it out. roleName returns the name of a role, or "" for one that it does not know. The file then has its ID.
//
// The file always has the zone of a time, although the zone of the machine is the default: a machine can move.
func Write(spec *leapmuxv1.AutomationSpec, machine string, roleName func(id string) string) (string, error) {
	d := document{
		Name: yamlfile.Of(spec.GetName()), Machine: stated(machine), Terminal: TerminalOf(spec),
		OnlyIf: command(spec.GetOnlyIf().GetCommand()), OnlyIfShell: stated(spec.GetOnlyIf().GetShell()),

		StopAfter: runLimit.stated(spec.GetRunLimitMs(), contracts.AutomationRunDefaultMs),
	}
	if d.Terminal == nil {
		d.Agent = launchspec.FromLaunch(spec.GetLaunch(), roleName)
		d.Instruction = yamlfile.Of(spec.GetInstruction())
	}
	if spec.GetNotifyWhenDone() {
		d.NotifyWhenDone = yamlfile.Of(true)
	}
	if spec.GetTidiesMemory() {
		d.TidiesMemory = yamlfile.Of(true)
	}
	for _, e := range spec.GetEvents() {
		written := event{Title: stated(e.GetTitle())}
		switch kind := e.GetKind().(type) {
		case *leapmuxv1.AutomationEvent_Time:
			written.Time = yamlfile.Of(kind.Time.GetExpression())
			written.Zone = stated(kind.Time.GetTimeZone())
			if !kind.Time.GetRunAfterAbsence() {
				written.Missed = yamlfile.Of(missedSkip)
			}
			written.RandomDelay = randomDelay.stated(uint64(kind.Time.GetRandomDelaySeconds()), 0)
		case *leapmuxv1.AutomationEvent_Check:
			written.Check = command(kind.Check.GetCommand())
			written.Shell = stated(kind.Check.GetShell())
			written.Every = interval.stated(uint64(kind.Check.GetIntervalSeconds()), contracts.AutomationCheckDefaultIntervalSeconds)
		case *leapmuxv1.AutomationEvent_Webhook:
			webhook := kind.Webhook
			written.Webhook = &webhookEvent{
				Mode:            yamlfile.Of(automation.WebhookModeText(webhook.GetMode())),
				SignatureHeader: stated(webhook.GetSignatureHeader()),
			}
			if webhook.GetMaxRunsPerHour() != 0 {
				written.Webhook.MaxRunsPerHour = yamlfile.Of(webhook.GetMaxRunsPerHour())
			}
			if webhook.GetDedupWindowSeconds() != 0 {
				written.Webhook.DedupWindowSeconds = yamlfile.Of(webhook.GetDedupWindowSeconds())
			}
		}
		d.Events = append(d.Events, written)
	}
	data, err := yamlfile.Write(d)
	return string(data), err
}

// stated returns a value for the file. An empty text states nothing.
func stated(value string) text {
	if value == "" {
		return text{}
	}
	return yamlfile.Of(value)
}

// command returns a command for the file. It stands behind "check: |" or "only_if: |", as the documentation shows it.
func command(value string) text {
	if value == "" {
		return text{}
	}
	return yamlfile.BlockOf(value)
}

// stated returns a duration for the file, except for the default.
func (s span) stated(units, otherwise uint64) text {
	if units == otherwise {
		return text{}
	}
	return yamlfile.Of(config.FormatDuration(time.Duration(units) * s.unit))
}
