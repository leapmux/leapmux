package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// The pause, the resume, and the deletion of an Automation and of its family, and its entries in Needs Attention.

const (
	kindPause  = leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_PAUSE
	kindResume = leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_RESUME
	kindDelete = leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_DELETE
)

// automationStateChanged is the result of a pause, a resume, or a deletion.
type automationStateChanged struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Action is "pause", "resume", or "delete".
	Action string `json:"action"`
	// Machines has what each machine did, the one of the Automation last. Without --family, it has only this one.
	Machines []automationMachineChange `json:"machines"`
	// WorkerWarnings has the machines that did not answer to --family. Their Automations do not change.
	WorkerWarnings []workerWarning `json:"worker_warnings,omitempty"`

	kind   leapmuxv1.AutomationChangeKind
	family bool
	// membersGoOn counts the Automations that the runs of this one created, for a change without them.
	membersGoOn int
}

// automationMachineChange is what one machine did.
type automationMachineChange struct {
	WorkerID string `json:"worker_id"`
	Worker   string `json:"worker,omitempty"`
	// Changed counts the Automations that changed.
	Changed uint32 `json:"changed"`
	// OthersGoOn counts the members of the family that did not change.
	OthersGoOn uint32 `json:"others_go_on,omitempty"`
	// KeptFolders are the scratch folders that --delete-scratch did not delete.
	KeptFolders []automationKeptFolder `json:"kept_folders,omitempty"`
	Error       string                 `json:"error,omitempty"`

	machine string
}

func (c automationStateChanged) QuietLines() []string { return []string{c.ID} }

func (c automationStateChanged) RenderText(w io.Writer) error {
	p := &textPage{}
	ref := cli.ShortID(c.ID)
	done, already := "Paused", "is paused already"
	switch c.kind {
	case kindResume:
		done, already = "Resumed", "is active already"
	case kindDelete:
		done = "Deleted"
	default:
	}
	for _, machine := range c.Machines {
		switch {
		case machine.Error != "":
			p.line(0, "%s: %s", machine.machine, machine.Error)
			continue
		case !c.family && machine.Changed == 0:
			p.line(0, "%s %s.", c.Name, already)
		case !c.family:
			p.line(0, "%s %s.", done, c.Name)
		default:
			if machine.Changed > 0 {
				p.line(0, "%s %s on %s.", done, pluralize(int(machine.Changed), "Automation"), machine.machine)
			}
			if machine.OthersGoOn > 0 {
				p.line(0, "%s of this family on %s did not change.", pluralize(int(machine.OthersGoOn), "Automation"), machine.machine)
			}
		}
		for _, folder := range machine.KeptFolders {
			p.line(0, "%s", folder.sentence())
		}
	}
	if c.family && !slices.ContainsFunc(c.Machines, func(m automationMachineChange) bool { return m.Changed > 0 || m.Error != "" }) {
		p.line(0, "%s and its family have this state already.", c.Name)
	}
	for _, machine := range c.WorkerWarnings {
		p.line(0, "%s. Its Automations do not change.", missingMachine(machine))
	}
	if c.membersGoOn > 0 {
		text := pluralize(c.membersGoOn, "Automation that its runs created does", "Automations that its runs created do") + " not change."
		if c.kind != kindDelete {
			text += fmt.Sprintf(" To include them, run: leapmux automation %s %s --family", c.Action, ref)
		}
		p.line(0, "%s", text)
	}
	return p.writeTo(w)
}

// changeState asks one machine for a pause, a resume, or a deletion.
func (a *automationCall) changeState(machine *automationMachine, request *leapmuxv1.ChangeAutomationStateRequest) (automationMachineChange, error) {
	resp := &leapmuxv1.ChangeAutomationStateResponse{}
	err := a.callSlow(machine.id, leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, request, resp)
	change := automationMachineChange{
		WorkerID: machine.id, Worker: machine.name, Changed: resp.GetChanged(), OthersGoOn: resp.GetOthersGoOn(),
		KeptFolders: keptFoldersOf(resp.GetKeptFolders()), machine: machine.label(),
	}
	if err != nil {
		change.Error = cli.FromError(err).Message
	}
	return change, err
}

// changeFamily asks each machine for the change of its part of a family. A deletion goes to the other machines first. The
// Automation that identifies the family goes only after each of them answered, so a repeated command still finds the rest.
func (a *automationCall) changeFamily(f *foundAutomation, request *leapmuxv1.ChangeAutomationStateRequest) (changes []automationMachineChange, failures []error) {
	ask := func(machines []*automationMachine) {
		workerIDs := make([]string, len(machines))
		for i, machine := range machines {
			workerIDs[i] = machine.id
		}
		for _, answer := range askMachines(workerIDs, func(workerID string) (automationMachineChange, error) {
			return a.changeState(f.all.machine(workerID), request)
		}) {
			changes = append(changes, answer.value)
			if answer.err != nil {
				failures = append(failures, answer.err)
			}
		}
	}
	others := slices.DeleteFunc(slices.Clone(f.all.online), func(machine *automationMachine) bool { return machine == f.machine })
	if request.GetKind() != kindDelete {
		ask(append(others, f.machine))
		return changes, failures
	}
	if ask(others); len(failures) == 0 {
		ask([]*automationMachine{f.machine})
	}
	return changes, failures
}

func runAutomationStateChange(inv *cli.Invocation, kind leapmuxv1.AutomationChangeKind) (any, error) {
	family := boolFlag(inv, "family")
	var result any
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		change := automationStateChanged{ID: found.GetAutomationId(), Name: found.GetName(), Action: enumToken(kind), kind: kind, family: family}
		request := &leapmuxv1.ChangeAutomationStateRequest{
			AutomationId: found.GetAutomationId(), Kind: kind, Family: family, DeleteScratch: kind == kindDelete && boolFlag(inv, "delete-scratch"),
		}
		if !family {
			one, err := a.changeState(found.machine, request)
			change.Machines, change.membersGoOn = []automationMachineChange{one}, len(found.family())
			result = change
			return err
		}
		var failures []error
		change.WorkerWarnings = found.all.missing
		change.Machines, failures = a.changeFamily(found, request)
		if len(failures) == 0 {
			result = change
			return nil
		}
		failure := *cli.FromError(failures[0])
		failure.Hints = slices.Clone(failure.Hints)
		if kind == kindDelete && !slices.ContainsFunc(change.Machines, func(m automationMachineChange) bool { return m.WorkerID == found.machine.id }) {
			failure.Message = fmt.Sprintf("%s stays, because not every machine deleted its part of the family: %s", found.GetName(), failure.Message)
		}
		return inv.Printer.PartialResult(change, failure.WithHint("Run the command again. It changes only what is left."))
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runAutomationPause(inv *cli.Invocation) (any, error) {
	return runAutomationStateChange(inv, kindPause)
}

func runAutomationDelete(inv *cli.Invocation) (any, error) {
	return runAutomationStateChange(inv, kindDelete)
}

func runAutomationResume(inv *cli.Invocation) (any, error) {
	var ways []string
	for _, way := range []string{"family", "event", "condition"} {
		if inv.Changed(way) {
			ways = append(ways, "--"+way)
		}
	}
	if len(ways) > 1 {
		return nil, cli.Usagef("give only one of %s", strings.Join(ways, " and "))
	}
	if !inv.Changed("event") && !boolFlag(inv, "condition") {
		return runAutomationStateChange(inv, kindResume)
	}
	var result automationRetried
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		request := &leapmuxv1.RetryAutomationEventRequest{AutomationId: found.GetAutomationId()}
		if inv.Changed("event") {
			event, err := found.findEvent(stringFlag(inv, "event"))
			if err != nil {
				return err
			}
			request.EventId = event.GetEventId()
		} else if found.GetCondition() == nil {
			return cli.Usagef("%s has no condition.", found.GetName())
		}
		if err := a.callSlow(found.machine.id, leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, request, &leapmuxv1.RetryAutomationEventResponse{}); err != nil {
			return err
		}
		resp, err := a.read(found)
		result = automationRetriedOf(resp.GetAutomation(), request.GetEventId())
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// automationRetried is the result of `automation resume` for an event or for the condition. The machine handled it at once.
type automationRetried struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// EventID and EventTitle are absent for the condition.
	EventID    string `json:"event_id,omitempty"`
	EventTitle string `json:"event_title,omitempty"`
	// Problem is what still keeps the event, or the condition, from a run.
	Problem *automationProblem `json:"problem,omitempty"`
	// NextAt is the next start or look of the event. It is absent while a run holds the event back.
	NextAt automationMoment `json:"next_at,omitzero"`
}

func automationRetriedOf(automation *leapmuxv1.Automation, eventID string) automationRetried {
	result := automationRetried{ID: automation.GetAutomationId(), Name: automation.GetName(), EventID: eventID}
	for _, event := range automation.GetEvents() {
		if event.GetEventId() == eventID {
			result.EventTitle, result.NextAt = event.GetTitle(), momentOf(event.GetNextDueAt(), event.GetTime().GetTimeZone())
		}
	}
	for _, problem := range automationProblemsOf(automation) {
		if problem.EventID == eventID {
			result.Problem = &problem
			break
		}
	}
	return result
}

func (r automationRetried) QuietLines() []string { return []string{r.ID} }

func (r automationRetried) RenderText(w io.Writer) error {
	p := &textPage{}
	what := "the condition"
	if r.EventID != "" {
		what = "“" + r.EventTitle + "”"
	}
	p.line(0, "LeapMux handled %s of %s now.", what, r.Name)
	if r.Problem != nil {
		p.line(0, "The problem stays: %s.", r.Problem.sentence())
		if r.Problem.Text != "" {
			p.block(2, r.Problem.Text, false)
		}
	}
	p.key(0, "next", r.NextAt.TextValue())
	p.line(0, "See what followed with: leapmux automation runs %s", cli.ShortID(r.ID))
	return p.writeTo(w)
}

// ---------------------------------------------------------------------------
// The entries of Needs Attention
// ---------------------------------------------------------------------------

// The entries of an Automation in Needs Attention, as the machine writes them.
const (
	entryNews       = "news"
	entryCondition  = "condition"
	entryPaused     = "paused"
	entryCheck      = "check/"
	entryEvent      = "problem/"
	entryRun        = "run/"
	entryRunsBefore = "runs/"
)

// longestAutomationSnooze is the longest time that a machine accepts.
const longestAutomationSnooze = 7 * 24 * time.Hour

// presentEntries returns each entry that the user can hide now.
func (f *foundAutomation) presentEntries() []string {
	var entries []string
	for _, alert := range f.GetRunAlerts() {
		entries = append(entries, entryRun+alert.GetRunId())
	}
	if f.GetCondition().GetFailingSince() != nil {
		entries = append(entries, entryCondition)
	}
	for _, event := range f.GetEvents() {
		if event.GetFailingSince() != nil {
			entries = append(entries, entryCheck+event.GetEventId())
		}
		if event.GetPausedSince() != nil {
			entries = append(entries, entryEvent+event.GetEventId())
		}
	}
	switch f.GetPauseReason() {
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_UNSPECIFIED, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER:
		// The user knows of a pause that the user made, so it is no entry.
	default:
		entries = append(entries, entryPaused)
	}
	if f.GetNews() != leapmuxv1.AutomationNews_AUTOMATION_NEWS_UNSPECIFIED {
		entries = append(entries, entryNews)
	}
	return entries
}

// notice dismisses or hides an entry.
func (a *automationCall) notice(f *foundAutomation, request *leapmuxv1.SetAutomationNoticeRequest) error {
	request.AutomationId, request.ExpectedRevision = f.GetAutomationId(), f.GetRevision()
	return a.call(f.machine.id, leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, request, &leapmuxv1.SetAutomationNoticeResponse{})
}

// automationDismissed is the result of `automation dismiss`.
type automationDismissed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Dismissed is "news", "condition", or "runs/<run>" for a run and the ones that ended before it.
	Dismissed string `json:"dismissed"`

	runID     string
	isDeleted bool
}

func (d automationDismissed) QuietLines() []string { return []string{d.ID} }

func (d automationDismissed) RenderText(w io.Writer) error {
	p := &textPage{}
	switch {
	case d.runID != "":
		p.line(0, "Dismissed the run %s of %s, and each one that ended before it.", cli.ShortID(d.runID), d.Name)
	case d.Dismissed == entryCondition:
		p.line(0, "Dismissed the error of the condition of %s. The condition still runs before each run.", d.Name)
	case d.isDeleted:
		p.line(0, "Dismissed. Nothing is left of %s.", d.Name)
	default:
		p.line(0, "Dismissed the news about %s, with its earlier versions.", d.Name)
	}
	return p.writeTo(w)
}

func runAutomationDismiss(inv *cli.Invocation) (any, error) {
	isCondition := boolFlag(inv, "condition")
	if isCondition && inv.Changed("run") {
		return nil, cli.Usagef("give --run or --condition, not both")
	}
	var result automationDismissed
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		result = automationDismissed{ID: found.GetAutomationId(), Name: found.GetName(), Dismissed: entryNews, isDeleted: found.isDeleted()}
		switch {
		case isCondition:
			result.Dismissed = entryCondition
		case inv.Changed("run"):
			if result.runID, err = found.findFailedRun(stringFlag(inv, "run")); err != nil {
				return err
			}
			result.Dismissed = entryRunsBefore + result.runID
		}
		return a.notice(found, &leapmuxv1.SetAutomationNoticeRequest{Change: &leapmuxv1.SetAutomationNoticeRequest_Dismiss{Dismiss: result.Dismissed}})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// findFailedRun finds a run whose failure or time limit the user did not dismiss. The Automation has the newest 50 of them, so
// the machine looks for a whole ID that is not there.
func (f *foundAutomation) findFailedRun(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", cli.Usagef("--run is empty")
	}
	handle, err := normalizeIDHandle(raw, "run id")
	if err != nil || resolve.IsGeneratedID(handle) {
		return handle, err
	}
	failed := slices.DeleteFunc(slices.Clone(f.GetRunAlerts()), func(alert *leapmuxv1.AutomationRunAlert) bool {
		return alert.GetKind() != leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED &&
			alert.GetKind() != leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT
	})
	alert, matches, ok := lookupByIDPrefixMin(failed, handle, resolve.MinPrefixLength, (*leapmuxv1.AutomationRunAlert).GetRunId)
	if ok {
		return alert.GetRunId(), nil
	}
	if len(matches) == 0 {
		return "", cli.Newf(cli.CodeNotFound, "%s has no failed run %s that you did not dismiss.", f.GetName(), handle).WithHint("list them with: leapmux automation get %s", f.ref())
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d runs", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRunId(), Kind: "run", Title: match.GetTitle()})
	}
	return "", e
}

// automationSnoozed is the result of `automation snooze`.
type automationSnoozed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Entries are the entries that are hidden, or that show again with --off.
	Entries      []string `json:"entries"`
	SnoozedUntil string   `json:"snoozed_until,omitempty"`

	until automationMoment
}

func (s automationSnoozed) QuietLines() []string { return []string{s.ID} }

func (s automationSnoozed) RenderText(w io.Writer) error {
	p := &textPage{}
	entries := pluralize(len(s.Entries), "entry", "entries")
	switch {
	case len(s.Entries) == 0 && s.SnoozedUntil == "":
		p.line(0, "%s has no hidden entry.", s.Name)
	case len(s.Entries) == 0:
		p.line(0, "%s has no entry in Needs Attention now, so nothing is hidden.", s.Name)
	case s.SnoozedUntil == "":
		p.line(0, "%s of %s can show again.", entries, s.Name)
	default:
		p.line(0, "Hidden until %s: %s of %s. A new one shows.", s.until.TextValue(), entries, s.Name)
	}
	return p.writeTo(w)
}

func runAutomationSnooze(inv *cli.Invocation) (any, error) {
	duration, err := inv.Command.Flags().GetDuration("duration")
	if err != nil {
		return nil, err
	}
	off := boolFlag(inv, "off")
	switch {
	case off && inv.Changed("duration"):
		return nil, cli.Usagef("give --duration or --off, not both")
	case duration <= 0 || duration > longestAutomationSnooze:
		return nil, cli.Usagef("--duration must be more than 0, and at most 7 days (168h)")
	}
	var result automationSnoozed
	err = withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		result = automationSnoozed{ID: found.GetAutomationId(), Name: found.GetName(), Entries: []string{}}
		if found.isDeleted() {
			return cli.Newf(cli.CodeConflict, "An agent deleted %s, so you can only dismiss it.", found.GetName()).WithHint("run: leapmux automation dismiss %s", found.ref())
		}
		var until *timestamppb.Timestamp
		entries := found.presentEntries()
		if off {
			entries = nil
			for _, snooze := range found.GetSnoozes() {
				entries = append(entries, snooze.GetEntry())
			}
		} else {
			until = timestamppb.New(time.Now().Add(duration))
			result.SnoozedUntil, result.until = formatTime(until), momentOf(until, "")
		}
		for _, entry := range entries {
			if err := a.notice(found, &leapmuxv1.SetAutomationNoticeRequest{Change: &leapmuxv1.SetAutomationNoticeRequest_Snooze{Snooze: &leapmuxv1.AutomationSnooze{Entry: entry, Until: until}}}); err != nil {
				return err
			}
			result.Entries = append(result.Entries, entry)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
