package cmd

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// The commands that read or write the file of an Automation, and the ones that try its commands.

// ---------------------------------------------------------------------------
// The file and its faults
// ---------------------------------------------------------------------------

// readAutomationFile reads a file, or stdin with "-".
func readAutomationFile(inv *cli.Invocation, path string) (*automationfile.File, error) {
	data, err := readFileOrStdin(inv.Stdin, path, "the file")
	if err != nil {
		return nil, err
	}
	file, err := automationfile.Read(data)
	if err == nil {
		return file, nil
	}
	faults, ok := errors.AsType[automationfile.Faults](err)
	if !ok {
		return nil, err
	}
	lines, hints := make([]string, len(faults)), []string(nil)
	for i, fault := range faults {
		text := fault.Err.Message
		if fault.Err.Err != nil {
			text = fault.Err.Err.Error()
		}
		lines[i] = faultLine(fault.Err.Line, fault.Field, text)
		if fault.Err.Hint != "" {
			hints = append(hints, fault.Err.Hint)
		}
	}
	failure := faultsError(lines)
	failure.Hints = append(failure.Hints, hints...)
	return nil, failure
}

// faultLine is one fault with its place. The line is 0 without a file, and the field is empty for the whole Automation.
func faultLine(line int, field, text string) string {
	if field != "" {
		text = field + ": " + text
	}
	if line > 0 {
		text = fmt.Sprintf("line %d: %s", line, text)
	}
	return text
}

// faultsError has every fault on a line of its own, so a person repairs all of them in one step.
func faultsError(lines []string) *cli.Error {
	if len(lines) == 1 {
		return cli.Usagef("%s", lines[0])
	}
	return cli.Usagef("There are %d faults:\n  %s", len(lines), strings.Join(lines, "\n  "))
}

// machineOfFile returns the machine that a file states, or else the one of --worker, of the tab, or the only one.
func (a *automationCall) machineOfFile(file *automationfile.File) (*automationMachine, error) {
	stated := ""
	if file.Machine.Set {
		target, err := a.s.resolveOne(resolve.KindWorker, file.Machine.V)
		if err != nil {
			return nil, specError(&yamlfile.Error{Line: file.Machine.Line, Err: err})
		}
		stated = target.ID
	}
	workerID := stated
	if workerID == "" || a.inv.Changed(workerFlag) {
		selected, err := a.s.workerScope()
		if err != nil {
			return nil, err
		}
		if stated != "" && stated != selected {
			return nil, cli.Usagef("line %d: machine is %s, and --worker selects another machine. Leave one of them out.", file.Machine.Line, file.Machine.V)
		}
		workerID = selected
	}
	if err := maybePreflightWorker(a.s.ctx, a.s.c, workerID); err != nil {
		return nil, err
	}
	return a.askMachine(workerID)
}

// specOfFile returns the Automation of a file, with the role that the machine has.
func (a *automationCall) specOfFile(file *automationfile.File, workerID string) (*leapmuxv1.AutomationSpec, error) {
	roleDir := file.RoleDirectory()
	spec, err := file.Spec(func(handle string) (string, error) {
		roles, roleFile, _, err := a.s.rolesOnWorker(func(method string, in, out proto.Message) error { return a.call(workerID, method, in, out) }, roleDir)
		if err != nil {
			return "", err
		}
		role, err := findMemoryRole(roles, roleFile, handle)
		return role.GetRoleId(), err
	})
	if err != nil {
		return nil, specError(err)
	}
	return spec, nil
}

// ---------------------------------------------------------------------------
// Create, apply, and rename
// ---------------------------------------------------------------------------

// automationSaved is the result of a command that saves an Automation.
type automationSaved struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	WorkerID string `json:"worker_id"`
	Worker   string `json:"worker,omitempty"`
	// State is "created", "changed", or "unchanged". With DryRun, it is what the command would do.
	State    string `json:"state"`
	DryRun   bool   `json:"dry_run,omitempty"`
	Revision uint64 `json:"revision,omitempty"`
	// Permissions or PermissionMode is what each run gets. LeapMux stores it at the save, also when the file states none.
	Permissions    string `json:"permissions,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	// BaseBranch is the remote branch that replaced a local one of the file.
	BaseBranch *replacedBase `json:"base_branch,omitempty"`
	// Next has the next start of each time. After a save, it also has the next look of each check.
	Next []automationStart `json:"next,omitempty"`
	// Commands has each command that the machine runs. Only an agent gets it, so that the user sees the commands in the chat.
	Commands     []automationCommand `json:"commands,omitempty"`
	TidiesMemory bool                `json:"tidies_memory,omitempty"`

	machine string
	verb    string
	paused  string
}

const (
	savedCreated   = "created"
	savedChanged   = "changed"
	savedUnchanged = "unchanged"
)

type replacedBase struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// automationStart is when an event is due next.
type automationStart struct {
	Title string           `json:"title"`
	At    automationMoment `json:"at"`
	// LatestAt is the end of the range of a random delay, which only a dry run does not know better.
	LatestAt automationMoment `json:"latest_at,omitzero"`
}

// automationCommand describes a check, a condition, or a terminal command.
type automationCommand struct {
	// Kind is "check", "only_if", or "terminal".
	Kind    string `json:"kind"`
	Title   string `json:"title,omitempty"`
	Shell   string `json:"shell,omitempty"`
	Command string `json:"command"`
}

const (
	commandCheck    = "check"
	commandOnlyIf   = "only_if"
	commandTerminal = "terminal"
)

func (c automationCommand) label() string {
	switch c.Kind {
	case commandTerminal:
		return "Terminal"
	case commandOnlyIf:
		return "Only if"
	}
	return "Check “" + c.Title + "”"
}

func testableCommandsOf(spec *leapmuxv1.AutomationSpec) []automationCommand {
	var commands []automationCommand
	for _, event := range spec.GetEvents() {
		if check := event.GetCheck(); check != nil {
			commands = append(commands, automationCommand{Kind: commandCheck, Title: automation.EventTitle(event), Shell: check.GetShell(), Command: check.GetCommand()})
		}
	}
	if condition := spec.GetOnlyIf(); condition != nil {
		commands = append(commands, automationCommand{Kind: commandOnlyIf, Shell: condition.GetShell(), Command: condition.GetCommand()})
	}
	return commands
}

func (s automationSaved) QuietLines() []string {
	if s.ID == "" {
		return nil // A dry run of a new one.
	}
	return []string{s.ID}
}

func (s automationSaved) RenderText(w io.Writer) error {
	p := &textPage{}
	ref := cli.ShortID(s.ID)
	switch {
	case s.DryRun && s.State == savedCreated:
		p.line(0, "This would create %s on %s. Nothing is saved.", s.Name, s.machine)
	case s.DryRun:
		p.line(0, "This would change %s (%s) on %s. Nothing is saved.", s.Name, ref, s.machine)
	case s.State == savedUnchanged:
		p.line(0, "%s (%s) on %s has these values already, so nothing changed.", s.Name, ref, s.machine)
	default:
		p.line(0, "%s %s (%s) on %s.", s.verb, s.Name, ref, s.machine)
	}
	p.key(0, "permissions", s.Permissions)
	p.key(0, "permission mode", s.PermissionMode)
	if s.TidiesMemory {
		p.line(0, "%s", memory.TidyRightsSentence1)
		p.line(0, "%s", memory.TidyRightsSentence2)
	}
	if s.BaseBranch != nil {
		p.line(0, "The base branch %s is %s now, because LeapMux fetches the remote branch before each run.", s.BaseBranch.From, s.BaseBranch.To)
	}
	addStarts(p, s.Next, s.paused, ref)
	if len(s.Commands) > 0 {
		p.heading("Commands that run on %s", s.machine)
		for _, command := range s.Commands {
			p.line(2, "%s%s", command.label(), inShell(command.Shell))
			p.block(4, command.Command, true)
		}
	}
	return p.writeTo(w)
}

// startsOf returns the next start of each time and the next look of each check. For a paused Automation, paused says why it has
// none.
func startsOf(level *leapmuxv1.Automation) (starts []automationStart, paused string) {
	for _, event := range level.GetEvents() {
		if next := momentOf(event.GetNextDueAt(), event.GetTime().GetTimeZone()); !next.IsZero() {
			starts = append(starts, automationStart{Title: event.GetTitle(), At: next})
		}
	}
	if automationState(level) == automationPaused {
		paused = automationStateText(level)
	}
	return starts, paused
}

// addStarts writes what startsOf returned. ref selects the Automation in a hint.
func addStarts(p *textPage, starts []automationStart, paused, ref string) {
	for _, next := range starts {
		text := next.At.TextValue()
		if !next.LatestAt.IsZero() && !next.LatestAt.at.Equal(next.At.at) {
			text = "between " + text + " and " + next.LatestAt.TextValue()
		}
		p.key(0, "next", next.Title+", "+text)
	}
	if paused != "" {
		p.line(0, "It is %s, so no event starts a run. Resume it with: leapmux automation resume %s", paused, ref)
	}
}

// save sends an Automation to its machine. Every fault comes back at once, with its line when a file states it.
func (a *automationCall) save(machine *automationMachine, present *leapmuxv1.Automation, spec *leapmuxv1.AutomationSpec, file *automationfile.File) (*leapmuxv1.SaveAutomationResponse, error) {
	request := &leapmuxv1.SaveAutomationRequest{AutomationId: present.GetAutomationId(), ExpectedRevision: present.GetRevision(), Spec: spec}
	if present == nil {
		request.AutomationId = newChangeID()
	}
	resp := &leapmuxv1.SaveAutomationResponse{}
	if err := a.callSlow(machine.id, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure, request, resp); err != nil {
		if present != nil || cli.FromError(err).Code != cli.CodeUnavailable {
			return nil, err
		}
		// The machine can have the Automation already, and it then creates the workspace at its next connection to the Hub.
		created := &foundAutomation{Automation: &leapmuxv1.Automation{AutomationId: request.GetAutomationId()}, machine: machine}
		if _, readErr := a.read(created); readErr != nil {
			return nil, err
		}
		failure := *cli.FromError(err)
		failure.Hints = slices.Clone(failure.Hints)
		return nil, failure.WithHint("Do not create it again. See it with: leapmux automation get %s", created.ref())
	}
	return resp, faultsOfMachine(resp.GetFaults(), file)
}

// faultsOfMachine returns every fault that a machine found in a version, or nil. A file also gives their lines.
func faultsOfMachine(faults []*leapmuxv1.AutomationFault, file *automationfile.File) error {
	if len(faults) == 0 {
		return nil
	}
	lines := make([]string, len(faults))
	for i, fault := range faults {
		line := 0
		if file != nil {
			line = file.LineOf(fault.GetField())
		}
		lines[i] = faultLine(line, fault.GetField(), fault.GetText())
	}
	return faultsError(lines)
}

// saved describes what a save did. sent is the spec of the request.
func (a *automationCall) saved(machine *automationMachine, present *leapmuxv1.Automation, sent *leapmuxv1.AutomationSpec, resp *leapmuxv1.SaveAutomationResponse) automationSaved {
	saved := resp.GetAutomation()
	row := automationRowOf(saved, machine)
	result := automationSaved{
		ID: saved.GetAutomationId(), Name: sent.GetName(), WorkerID: machine.id, Worker: machine.name, State: savedCreated, Revision: saved.GetRevision(),
		Permissions: row.Permissions, PermissionMode: row.PermissionMode, TidiesMemory: sent.GetTidiesMemory(), machine: machine.label(), verb: "Created",
	}
	switch {
	case present == nil:
	case saved.GetRevision() == present.GetRevision():
		result.State = savedUnchanged
	default:
		result.State, result.verb = savedChanged, "Changed"
	}
	result.Next, result.paused = startsOf(saved)
	result.BaseBranch = a.replacedBase(&foundAutomation{Automation: saved, machine: machine}, sent)
	return result
}

// replacedBase says which remote branch replaced the local base branch of a file. Only the machine knows what a branch
// tracks, and the answer of a save does not have it.
func (a *automationCall) replacedBase(saved *foundAutomation, sent *leapmuxv1.AutomationSpec) *replacedBase {
	from := baseBranchOf(sent)
	if from == "" {
		return nil
	}
	resp, err := a.read(saved)
	if err != nil {
		return nil // The save itself worked.
	}
	if to := baseBranchOf(resp.GetSpec()); to != "" && to != from {
		return &replacedBase{From: from, To: to}
	}
	return nil
}

func baseBranchOf(spec *leapmuxv1.AutomationSpec) string {
	setup := spec.GetLaunch().GetGitSetup()
	if setup.GetCreateWorktree() != nil {
		return setup.GetCreateWorktree().GetBaseBranch()
	}
	return setup.GetCreateBranch().GetBaseBranch()
}

func addAutomationFileFlags(fs *pflag.FlagSet) {
	addWorkerFlag(fs)
	fs.Bool("dry-run", false, "check the file, and print the next start of each time, without a change")
}

func runAutomationCreate(inv *cli.Invocation) (any, error) { return saveAutomationFile(inv, false) }

func runAutomationApply(inv *cli.Invocation) (any, error) { return saveAutomationFile(inv, true) }

// saveAutomationFile creates the Automation of a file. With mayChange, it changes the one with this name when the machine
// has one.
func saveAutomationFile(inv *cli.Invocation, mayChange bool) (any, error) {
	path := inv.Arg("file")
	file, err := readAutomationFile(inv, path)
	if err != nil {
		return nil, err
	}
	var result automationSaved
	err = withAutomations(inv, func(a *automationCall) error {
		machine, err := a.machineOfFile(file)
		if err != nil {
			return err
		}
		spec, err := a.specOfFile(file, machine.id)
		if err != nil {
			return err
		}
		present, err := machine.named(spec.GetName())
		if err != nil {
			return err
		}
		if present != nil && !mayChange {
			return cli.Newf(cli.CodeConflict, "%s already has an Automation with the name %q (%s).", machine.label(), spec.GetName(), cli.ShortID(present.GetAutomationId())).
				WithHint("To change it, run: leapmux automation apply %s", shellquote.ForOS(runtime.GOOS).Arg(path)).
				WithHint("To create another one, give it another name.")
		}
		if boolFlag(inv, "dry-run") {
			result, err = a.previewSave(file, machine, present, spec)
		} else {
			var resp *leapmuxv1.SaveAutomationResponse
			if resp, err = a.save(machine, present, spec, file); err == nil {
				result = a.saved(machine, present, spec, resp)
			} else if present != nil && connect.CodeOf(err) == connect.CodeAborted {
				err = cli.Newf(cli.CodeConflict, "Somebody else changed %s at the same moment, so nothing was saved.", spec.GetName()).
					WithHint("See the present version with: leapmux automation get %s", cli.ShortID(present.GetAutomationId())).
					WithHint("To save your file in its place, run the command again.")
			}
		}
		if isAgentTab() {
			result.Commands = testableCommandsOf(spec)
			if term := spec.GetTerminal(); term != nil {
				result.Commands = append(result.Commands, automationCommand{Kind: commandTerminal, Shell: term.GetShell(), Command: term.GetCommand()})
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// named returns the Automation with a name, or nil. The form and a new name can give two of them one name.
func (m *automationMachine) named(name string) (*leapmuxv1.Automation, error) {
	var found []*leapmuxv1.Automation
	for _, automation := range m.automations {
		if automation.GetName() == name && !isDeletedAutomation(automation) {
			found = append(found, automation)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%s has %d Automations with the name %q.", m.label(), len(found), name).
		WithHint("give one of them another name with: leapmux automation rename <automation> <name>")
	for _, automation := range found {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: automation.GetAutomationId(), Kind: "automation", Title: automation.GetName()})
	}
	return nil, e
}

// previewSave says what a save would do. It asks the machine for the next start of each time, because only the machine has
// the zone of a time that states none.
func (a *automationCall) previewSave(file *automationfile.File, machine *automationMachine, present *leapmuxv1.Automation, spec *leapmuxv1.AutomationSpec) (automationSaved, error) {
	result := automationSaved{
		ID: present.GetAutomationId(), Name: spec.GetName(), WorkerID: machine.id, Worker: machine.name, State: savedCreated, DryRun: true,
		TidiesMemory:   spec.GetTidiesMemory(),
		PermissionMode: spec.GetLaunch().GetOptions()[optionids.PermissionMode], machine: machine.label(),
	}
	if present != nil {
		result.State = savedChanged
	}
	if preset := spec.GetLaunch().GetPermissionPreset(); preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		result.Permissions = optionids.PermissionPresetName(preset)
	}
	var faults []string
	for i, event := range spec.GetEvents() {
		schedule := event.GetTime()
		if schedule == nil {
			continue
		}
		resp := &leapmuxv1.PreviewAutomationTimeResponse{}
		if err := a.call(machine.id, leapmuxv1connect.WorkerAutomationServicePreviewAutomationTimeProcedure, &leapmuxv1.PreviewAutomationTimeRequest{Time: schedule}, resp); err != nil {
			return result, err
		}
		if resp.GetFault() != "" {
			field := fmt.Sprintf("events[%d].time", i)
			faults = append(faults, faultLine(file.LineOf(field), field, resp.GetFault()))
			continue
		}
		result.Next = append(result.Next, automationStart{
			Title: automation.EventTitle(event), At: momentOf(resp.GetPlannedAt(), schedule.GetTimeZone()), LatestAt: momentOf(resp.GetLatestAt(), schedule.GetTimeZone()),
		})
	}
	if len(faults) > 0 {
		return result, faultsError(faults)
	}
	return result, nil
}

func runAutomationRename(inv *cli.Invocation) (any, error) {
	name := strings.TrimSpace(inv.Arg("name"))
	if name == "" {
		return nil, cli.Usagef("the name is empty")
	}
	var result automationSaved
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		// The save has the whole Automation, so another change in between makes it old. The new name fits the newer one also.
		for attempt := 0; ; attempt++ {
			resp, err := a.read(found)
			if err != nil {
				return err
			}
			present, spec := resp.GetAutomation(), resp.GetSpec()
			spec.Name = name
			saved, err := a.save(found.machine, present, spec, nil)
			if attempt == 0 && connect.CodeOf(err) == connect.CodeAborted {
				continue
			}
			if err != nil {
				return err
			}
			result = a.saved(found.machine, present, spec, saved)
			result.Next, result.BaseBranch, result.Permissions, result.PermissionMode, result.paused = nil, nil, "", "", ""
			result.verb = "Renamed " + found.GetName() + " to"
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// The export
// ---------------------------------------------------------------------------

// automationExport is the result of `automation export`.
type automationExport struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// File is the file that the command wrote. Without it, YAML is the content.
	File string `json:"file,omitempty"`
	YAML string `json:"yaml,omitempty"`
}

func (e automationExport) RenderText(w io.Writer) error {
	if e.File != "" {
		_, err := fmt.Fprintln(w, termsanitize.SingleLine("Saved "+e.File))
		return err
	}
	// The file must give the same Automation again, so no character of it gets a sign.
	_, err := io.WriteString(w, e.YAML)
	return err
}

func runAutomationExport(inv *cli.Invocation) (any, error) {
	output := stringFlag(inv, "output")
	if inv.Changed("output") && strings.TrimSpace(output) == "" {
		return nil, cli.Usagef("--output is empty")
	}
	var result automationExport
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		resp, err := a.read(found)
		result = automationExport{ID: found.GetAutomationId(), Name: found.GetName(), YAML: resp.GetFile()}
		return err
	})
	if err != nil {
		return nil, err
	}
	if output == "" || output == "-" {
		return result, nil
	}
	if err := writePrivateFile(output, []byte(result.YAML)); err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "write "+output)
	}
	result.File, result.YAML = output, ""
	return result, nil
}

// ---------------------------------------------------------------------------
// The test of the commands
// ---------------------------------------------------------------------------

// automationTests is the result of `automation test`.
type automationTests struct {
	Tests []automationTest `json:"tests"`
}

// automationTest is what one command did.
type automationTest struct {
	automationCommand
	// Answer is "run" when a run would start, "no_run" when none would, and "failed" when the command gave no answer.
	Answer   string `json:"answer"`
	ExitCode *int32 `json:"exit_code,omitempty"`
	TimedOut bool   `json:"timed_out,omitempty"`
	// Failure says why the command gave no answer.
	Failure string `json:"failure,omitempty"`
	// Output has the last lines. The agent of a run gets the ones of a check.
	Output     string `json:"output,omitempty"`
	DurationMS uint32 `json:"duration_ms"`
}

const answerFailed = "failed"

func automationTestOf(command automationCommand, outcome *leapmuxv1.AutomationCommandOutcome) automationTest {
	test := automationTest{
		automationCommand: command, Answer: enumToken(outcome.GetAnswer()), ExitCode: outcome.ExitCode, TimedOut: outcome.GetTimedOut(),
		Failure: outcome.GetFailure(), Output: outcome.GetOutput(), DurationMS: outcome.GetDurationMs(),
	}
	if test.Answer == "" {
		test.Answer = answerFailed
	}
	return test
}

// sentence says in words what the answer means, because an exit code of 0 means the opposite for a check and for the
// condition.
func (t automationTest) sentence() string {
	switch {
	case t.Answer == enumToken(leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_RUN):
		return "A run would start."
	case t.Answer == enumToken(leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_NO_RUN):
		return "No run would start."
	case t.Kind == commandOnlyIf:
		return "The condition failed, so no run would start."
	default:
		return "The check could not look, so no run would start."
	}
}

func (t automationTests) RenderText(w io.Writer) error {
	p := &textPage{}
	for i, test := range t.Tests {
		if i > 0 {
			p.b.WriteString("\n")
		}
		if test.Answer == "skipped" {
			p.line(0, "%s", test.Failure)
			continue
		}
		details := automation.DurationText((time.Duration(test.DurationMS) * time.Millisecond).Round(time.Millisecond))
		if test.ExitCode != nil {
			details = fmt.Sprintf("exit code %d, %s", *test.ExitCode, details)
		}
		p.line(0, "%s: %s (%s)", test.label(), test.sentence(), details)
		p.key(2, "Reason", test.Failure)
		switch {
		case test.Output == "":
			p.line(2, "The command printed nothing.")
		case test.Kind == commandCheck && test.Answer == enumToken(leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_RUN):
			p.line(2, "The agent would get this output:")
		default:
			p.line(2, "The output:")
		}
		if test.Output != "" {
			p.block(4, test.Output, false)
		}
	}
	return p.writeTo(w)
}

// testsAtOnce is how many commands of one Automation run at the same time. The engine also runs them side by side.
const testsAtOnce = 4

func runAutomationTest(inv *cli.Invocation) (any, error) {
	path, hasFile := stringFlag(inv, "file"), inv.Changed("file")
	switch {
	case hasFile && strings.TrimSpace(path) == "":
		return nil, cli.Usagef("--file is empty")
	case hasFile == inv.HasArg("automation"):
		return nil, cli.Usagef("give an Automation, or a file with --file")
	case !hasFile && inv.Changed(workerFlag):
		return nil, cli.Usagef("--worker applies only with --file, because an Automation runs on its own machine")
	}
	var file *automationfile.File
	if hasFile {
		var err error
		if file, err = readAutomationFile(inv, path); err != nil {
			return nil, err
		}
	}
	var result automationTests
	err := withAutomations(inv, func(a *automationCall) error {
		var workerID string
		var spec *leapmuxv1.AutomationSpec
		if file != nil {
			machine, err := a.machineOfFile(file)
			if err != nil {
				return err
			}
			workerID = machine.id
			if spec, err = a.specOfFile(file, workerID); err != nil {
				return err
			}
		} else {
			found, err := a.findAutomation(inv.Arg("automation"))
			if err != nil {
				return err
			}
			resp, err := a.read(found)
			if err != nil {
				return err
			}
			workerID, spec = found.machine.id, resp.GetSpec()
		}
		commands := testableCommandsOf(spec)
		var skipped []automationTest
		for _, event := range spec.GetEvents() {
			if event.GetWebhook() != nil {
				skipped = append(skipped, automationTest{Answer: "skipped", Failure: "webhook event (skipped by local test)"})
			}
		}
		if len(commands) == 0 && len(skipped) == 0 {
			return cli.Usagef("%s has no check and no condition, so there is no command to test.", spec.GetName())
		}
		result.Tests = make([]automationTest, len(commands))
		var g errgroup.Group
		g.SetLimit(testsAtOnce)
		for i, command := range commands {
			g.Go(func() error {
				request := &leapmuxv1.TestAutomationCommandRequest{Launch: spec.GetLaunch()}
				if command.Kind == commandCheck {
					request.Command = &leapmuxv1.TestAutomationCommandRequest_Check{Check: &leapmuxv1.AutomationCheck{Shell: command.Shell, Command: command.Command}}
				} else {
					request.Command = &leapmuxv1.TestAutomationCommandRequest_OnlyIf{OnlyIf: &leapmuxv1.AutomationCondition{Shell: command.Shell, Command: command.Command}}
				}
				resp := &leapmuxv1.TestAutomationCommandResponse{}
				err := a.callSlow(workerID, leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure, request, resp)
				result.Tests[i] = automationTestOf(command, resp.GetOutcome())
				return err
			})
		}
		err := g.Wait()
		result.Tests = append(result.Tests, skipped...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
