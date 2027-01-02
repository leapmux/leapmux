package cmd

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/internal/worker/automation"
)

// One Automation with everything that belongs to it.

// automationDetail is the result of `automation get`. Its keys agent, instruction, stop_after, notify_when_done,
// tidies_memory, and the ones of an event are the keys of the file of `automation apply`.
type automationDetail struct {
	automationRow
	Agent    *launchspec.Spec         `json:"agent,omitempty"`
	Terminal *automationfile.Terminal `json:"terminal,omitempty"`
	Events   []automationEvent        `json:"events"`
	OnlyIf   *automationOnlyIf        `json:"only_if,omitempty"`
	// Instruction is the task of each run.
	Instruction    string               `json:"instruction,omitempty"`
	StopAfter      string               `json:"stop_after"`
	NotifyWhenDone bool                 `json:"notify_when_done"`
	TidiesMemory   bool                 `json:"tidies_memory,omitempty"`
	RunAlerts      []automationRunAlert `json:"run_alerts,omitempty"`
	// TotalDifferences has the cumulative differences from version 1 to the present version (or to the last version
	// before deletion) when more than one earlier version exists.
	TotalDifferences []automationDifference `json:"total_differences,omitempty"`
	// EarlierVersions has what agents replaced since the user last dismissed the news: the newest ones first, and then the
	// oldest one.
	EarlierVersions []automationVersion `json:"earlier_versions,omitempty"`
	Snoozed         []automationSnooze  `json:"snoozed,omitempty"`
	// ScratchFolders counts the scratch folders of the runs, which `automation delete --delete-scratch` also deletes.
	ScratchFolders uint32 `json:"scratch_folders,omitempty"`
	// Family has the Automations that the runs of this one created, also through others, on each machine that answered.
	Family         []automationMember `json:"family,omitempty"`
	WorkerWarnings []workerWarning    `json:"worker_warnings,omitempty"`

	stateText string
}

// automationEvent is one event with its present state.
type automationEvent struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Time is the schedule of a time. Only Zone, Missed, and RandomDelay belong to it also.
	Time        string `json:"time,omitempty"`
	Zone        string `json:"zone,omitempty"`
	Missed      string `json:"missed,omitempty"`
	RandomDelay string `json:"random_delay,omitempty"`
	// Check is the command of a check. Only Shell and Every belong to it also.
	Check           string `json:"check,omitempty"`
	Shell           string `json:"shell,omitempty"`
	Every           string `json:"every,omitempty"`
	Webhook         string `json:"webhook,omitempty"`
	SignatureHeader string `json:"signature_header,omitempty"`
	HasSecret       *bool  `json:"has_secret,omitempty"`
	// NextAt is the next start of a time, with its random delay, or the next look of a check.
	NextAt      automationMoment `json:"next_at,omitzero"`
	PausedSince automationMoment `json:"paused_since,omitzero"`
	// FailingSince says that the check itself failed several times in a row, and Failure says why.
	FailingSince automationMoment `json:"failing_since,omitzero"`
	Failure      string           `json:"failure,omitempty"`

	schedule string
	interval time.Duration
	delay    time.Duration
}

// automationOnlyIf is the condition before each run.
type automationOnlyIf struct {
	Command      string           `json:"command"`
	Shell        string           `json:"shell,omitempty"`
	FailingSince automationMoment `json:"failing_since,omitzero"`
	Failure      string           `json:"failure,omitempty"`
	// EventTitle is the newest event whose run the condition stopped, and StoppedEvents counts all of them.
	EventTitle    string `json:"event_title,omitempty"`
	StoppedEvents uint32 `json:"stopped_events,omitempty"`
}

// automationRunAlert is a run that the user should look at.
type automationRunAlert struct {
	RunID string `json:"run_id"`
	Title string `json:"title"`
	// Kind is "waits_for_user", "failed", "time_limit", or "blocks".
	Kind       string           `json:"kind"`
	TerminalID string           `json:"terminal_id,omitempty"`
	AgentIDs   []string         `json:"agent_ids,omitempty"`
	Since      automationMoment `json:"since,omitzero"`
	Text       string           `json:"text,omitempty"`
}

func (r automationRunAlert) sentence() string {
	switch r.Kind {
	case enumToken(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_WAITS_FOR_USER):
		return "waits for you"
	case enumToken(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_BLOCKS):
		return "holds back other runs, because you continued it"
	case enumToken(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT):
		return "reached its time limit"
	default:
		return "failed"
	}
}

// automationDifference is one value that differs between two versions.
type automationDifference struct {
	Label string `json:"label"`
	Old   string `json:"old"`
	New   string `json:"new"`
	// IsCode says that the values are commands, paths, or branches.
	IsCode bool `json:"is_code,omitempty"`
}

func automationDifferencesOf(differences []*leapmuxv1.AutomationDifference) []automationDifference {
	out := make([]automationDifference, len(differences))
	for i, d := range differences {
		out[i] = automationDifference{Label: d.GetLabel(), Old: d.GetOldValue(), New: d.GetNewValue(), IsCode: d.GetIsCode()}
	}
	return out
}

// automationVersion is a version that a change by an agent replaced.
type automationVersion struct {
	// Number selects the version for `automation restore`. The oldest one has the number 1.
	Number      uint32                 `json:"number"`
	ReplacedAt  automationMoment       `json:"replaced_at,omitzero"`
	ReplacedBy  *changeActor           `json:"replaced_by,omitempty"`
	Differences []automationDifference `json:"differences"`
}

func automationVersionsOf(versions []*leapmuxv1.AutomationEarlierVersion) []automationVersion {
	out := make([]automationVersion, len(versions))
	for i, version := range versions {
		out[i] = automationVersion{
			Number: version.GetNumber(), ReplacedAt: momentOf(version.GetReplacedAt(), ""), ReplacedBy: agentActorOf(version.GetReplacedBy()),
			Differences: automationDifferencesOf(version.GetDifferences()),
		}
	}
	return out
}

// automationSnooze is an entry of Needs Attention that the user hides for some time.
type automationSnooze struct {
	Entry string           `json:"entry"`
	Until automationMoment `json:"until"`
}

// automationMember is an Automation that the runs of another one created.
type automationMember struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	WorkerID string `json:"worker_id"`
	Worker   string `json:"worker,omitempty"`
	State    string `json:"state"`

	machine string
}

// family returns the members on each machine that answered.
func (f *foundAutomation) family() []automationMember {
	var members []automationMember
	for _, machine := range f.all.online {
		for _, automation := range machine.automations {
			isMember := slices.ContainsFunc(automation.GetAncestors(), func(ancestor *leapmuxv1.AutomationAncestor) bool {
				return ancestor.GetAutomationId() == f.GetAutomationId()
			})
			if isMember && !isDeletedAutomation(automation) {
				members = append(members, automationMember{
					ID: automation.GetAutomationId(), Name: automation.GetName(), WorkerID: machine.id, Worker: machine.name, State: automationState(automation),
					machine: machine.label(),
				})
			}
		}
	}
	return members
}

// read returns everything that the machine of an Automation knows about it.
func (a *automationCall) read(f *foundAutomation) (*leapmuxv1.GetAutomationResponse, error) {
	resp := &leapmuxv1.GetAutomationResponse{}
	err := a.call(f.machine.id, leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, &leapmuxv1.GetAutomationRequest{AutomationId: f.GetAutomationId()}, resp)
	return resp, err
}

// roleName returns the name of a role, or "" for one that the machine does not know.
func (a *automationCall) roleName(workerID string) func(roleID string) string {
	return func(roleID string) string {
		if name := memory.RepositoryRoleName(roleID); name != "" {
			return name
		}
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		// Without an answer, the ID of the role is in the output.
		_ = a.call(workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp)
		for _, role := range resp.GetRoles() {
			if role.GetRoleId() == roleID {
				return role.GetRole().GetName()
			}
		}
		return ""
	}
}

// readAllVersions paginates ListAutomationVersions to retrieve every earlier version in descending order.
func (a *automationCall) readAllVersions(f *foundAutomation) ([]*leapmuxv1.AutomationEarlierVersion, error) {
	var all []*leapmuxv1.AutomationEarlierVersion
	var before uint32
	for {
		resp := &leapmuxv1.ListAutomationVersionsResponse{}
		err := a.call(f.machine.id, leapmuxv1connect.WorkerAutomationServiceListAutomationVersionsProcedure, &leapmuxv1.ListAutomationVersionsRequest{
			AutomationId: f.GetAutomationId(), BeforeVersion: before, PageSize: 100,
		}, resp)
		if err != nil {
			return nil, err
		}
		page := resp.GetVersions()
		all = append(all, page...)
		if !resp.GetHasMore() || len(page) == 0 {
			return all, nil
		}
		next := page[len(page)-1].GetNumber()
		if before != 0 && next >= before {
			return all, nil
		}
		before = next
	}
}

// detail reads an Automation with its family.
func (a *automationCall) detail(f *foundAutomation, allVersions bool) (automationDetail, error) {
	resp, err := a.read(f)
	if err != nil {
		return automationDetail{}, err
	}
	automation, spec := resp.GetAutomation(), resp.GetSpec()
	earlier := resp.GetEarlierVersions()
	if allVersions && len(earlier) < int(automation.GetEarlierVersions()) {
		if earlier, err = a.readAllVersions(f); err != nil {
			return automationDetail{}, err
		}
	}
	d := automationDetail{
		automationRow: automationRowOf(automation, f.machine),
		Terminal:      automationfile.TerminalOf(spec),
		Events:        automationEventsOf(automation, spec),
		Instruction:   spec.GetInstruction(), StopAfter: config.FormatDuration(time.Duration(spec.GetRunLimitMs()) * time.Millisecond),
		NotifyWhenDone: spec.GetNotifyWhenDone(), TidiesMemory: spec.GetTidiesMemory(),
		TotalDifferences: automationDifferencesOf(resp.GetTotalDifferences()),
		EarlierVersions:  automationVersionsOf(earlier), ScratchFolders: resp.GetScratchFolders(),
		Family: f.family(), WorkerWarnings: f.all.missing, stateText: automationStateText(automation),
	}
	if d.Terminal == nil {
		d.Agent = new(launchspec.FromLaunch(spec.GetLaunch(), a.roleName(f.machine.id)))
	}
	if condition := spec.GetOnlyIf(); condition != nil {
		state := automation.GetCondition()
		d.OnlyIf = &automationOnlyIf{
			Command: condition.GetCommand(), Shell: condition.GetShell(), FailingSince: momentOf(state.GetFailingSince(), ""), Failure: state.GetFailure(),
			EventTitle: state.GetEventTitle(), StoppedEvents: state.GetStoppedEvents(),
		}
	}
	for _, alert := range automation.GetRunAlerts() {
		d.RunAlerts = append(d.RunAlerts, automationRunAlert{
			RunID: alert.GetRunId(), Title: alert.GetTitle(), Kind: enumToken(alert.GetKind()), AgentIDs: alert.GetAgentIds(), TerminalID: alert.GetTerminalId(), Since: momentOf(alert.GetSince(), ""), Text: alert.GetText(),
		})
	}
	for _, snooze := range automation.GetSnoozes() {
		d.Snoozed = append(d.Snoozed, automationSnooze{Entry: snooze.GetEntry(), Until: momentOf(snooze.GetUntil(), "")})
	}
	return d, nil
}

func automationEventsOf(level *leapmuxv1.Automation, spec *leapmuxv1.AutomationSpec) []automationEvent {
	events := make([]automationEvent, len(spec.GetEvents()))
	for i, event := range spec.GetEvents() {
		out := &events[i]
		*out = automationEvent{ID: event.GetEventId(), Title: automation.EventTitle(event)}
		if schedule := event.GetTime(); schedule != nil {
			out.Time, out.Zone, out.Missed = schedule.GetExpression(), schedule.GetTimeZone(), "skip"
			if schedule.GetRunAfterAbsence() {
				out.Missed = "run-once"
			}
			if out.delay = time.Duration(schedule.GetRandomDelaySeconds()) * time.Second; out.delay > 0 {
				out.RandomDelay = config.FormatDuration(out.delay)
			}
			out.schedule = automation.ScheduleText(schedule.GetExpression())
		} else if webhook := event.GetWebhook(); webhook != nil {
			out.Webhook = automation.WebhookModeText(webhook.GetMode())
			out.SignatureHeader = webhook.GetSignatureHeader()
		} else {
			check := event.GetCheck()
			out.Check, out.Shell, out.interval = check.GetCommand(), check.GetShell(), time.Duration(check.GetIntervalSeconds())*time.Second
			out.Every = config.FormatDuration(out.interval)
		}
		at := slices.IndexFunc(level.GetEvents(), func(state *leapmuxv1.AutomationEventState) bool { return state.GetEventId() == event.GetEventId() })
		if at < 0 {
			continue
		}
		state := level.GetEvents()[at]
		if event.GetWebhook() != nil {
			hasSecret := state.GetWebhook().GetHasSecret()
			out.HasSecret = &hasSecret
		}
		out.NextAt, out.PausedSince = momentOf(state.GetNextDueAt(), out.Zone), momentOf(state.GetPausedSince(), "")
		out.FailingSince, out.Failure = momentOf(state.GetFailingSince(), ""), state.GetFailure()
	}
	return events
}

func (d automationDetail) QuietLines() []string { return []string{d.ID} }

func (d automationDetail) RenderText(w io.Writer) error {
	p := &textPage{}
	d.addTo(p)
	return p.writeTo(w)
}

// addTo writes the Automation: its state, and then everything that somebody wrote.
func (d *automationDetail) addTo(p *textPage) {
	d.addState(p)
	d.addContent(p)
	d.addFamily(p)
	d.addEarlierVersions(p)
}

func (d *automationDetail) addState(p *textPage) {
	p.line(0, "%s", d.Name)
	p.key(0, "id", d.ID)
	p.key(0, "machine", cmp.Or(d.Worker, cli.ShortID(d.WorkerID)))
	p.key(0, "state", d.stateText)
	p.key(0, "revision", fmt.Sprint(d.Revision))
	if d.CreatedBy != nil {
		p.key(0, "created by", d.CreatedBy.name)
	}
	if n := len(d.CreatedByRunsOf); n > 0 {
		p.key(0, "created by a run of", d.CreatedByRunsOf[n-1].Name)
	}
	if d.News != nil {
		text := d.News.TextValue() + "."
		if d.News.Runs > 0 {
			text += " It had " + pluralize(int(d.News.Runs), "run") + "."
		}
		p.key(0, "news", fmt.Sprintf("%s End this news with: leapmux automation dismiss %s", text, cli.ShortID(d.ID)))
	}
	for _, alert := range d.RunAlerts {
		text := fmt.Sprintf("%s (%s) %s", cli.ShortID(alert.RunID), alert.Title, alert.sentence())
		if alert.Text != "" {
			text += ": " + alert.Text
		}
		p.key(0, "run", text)
	}
	for _, snooze := range d.Snoozed {
		p.key(0, "hidden until "+snooze.Until.TextValue(), snooze.Entry)
	}
}

// addContent writes what somebody wrote, in the order of the file.
func (d *automationDetail) addContent(p *textPage) {
	for _, event := range d.Events {
		event.addTo(p, cli.ShortID(d.ID))
	}
	if d.OnlyIf != nil {
		d.OnlyIf.addTo(p, cli.ShortID(d.ID))
	}
	if d.Terminal != nil {
		p.heading("Terminal")
		if terminal, err := yamlfile.Write(*d.Terminal); err == nil {
			p.block(2, string(terminal), true)
		}
	} else if d.Agent != nil {
		p.heading("Agent")
		if agent, err := yamlfile.Write(*d.Agent); err == nil {
			p.block(2, string(agent), true)
		}
	}
	p.heading("Runs")
	limit, _ := config.ParseDuration(d.StopAfter)
	p.key(2, "A run stops after", automation.DurationText(limit))
	end := "quiet"
	if d.NotifyWhenDone {
		end = "tells you"
	}
	p.key(2, "When a run ends", end)
	if d.TidiesMemory {
		p.heading("Shared memory")
		p.line(2, "%s", memory.TidyRightsSentence1)
		p.line(2, "%s", memory.TidyRightsSentence2)
	}
	if d.Terminal == nil {
		p.heading("Instruction")
		p.block(2, d.Instruction, false)
	}
}

func (e *automationEvent) addTo(p *textPage, ref string) {
	if e.Webhook != "" {
		p.heading("Webhook %s: %s", e.ID, e.Title)
		p.key(2, "mode", e.Webhook)
		p.key(2, "signature header", e.SignatureHeader)
		if e.HasSecret != nil && *e.HasSecret {
			p.line(2, "A signing secret is configured.")
		}
		return
	}
	kind := "Check"
	if e.Check == "" {
		kind = "Time"
	}
	p.heading("%s %s: %s", kind, cli.ShortID(e.ID), e.Title)
	if e.Check == "" {
		text := e.Zone
		if e.schedule != e.Title {
			text = e.schedule + ", " + e.Zone
		}
		if e.delay > 0 {
			text += ", up to " + automation.DurationText(e.delay) + " later"
		}
		p.line(2, "%s", text)
		if e.Missed == "skip" {
			p.line(2, "A time while the machine is off starts no run.")
		}
		p.key(2, "next start", e.NextAt.TextValue())
		return
	}
	p.block(4, e.Check, true)
	p.line(2, "every %s%s", automation.DurationText(e.interval), inShell(e.Shell))
	p.key(2, "next look", e.NextAt.TextValue())
	if !e.PausedSince.IsZero() {
		problem := automationProblem{Kind: problemEventPaused, EventTitle: e.Title}
		p.line(2, "%s since %s. Resume it with: leapmux automation resume %s --event %s", problem.sentence(), e.PausedSince.TextValue(), ref, cli.ShortID(e.ID))
	}
	if !e.FailingSince.IsZero() {
		p.line(2, "The check cannot look since %s:", e.FailingSince.TextValue())
		p.block(4, e.Failure, false)
		p.line(2, "Try it again with: leapmux automation resume %s --event %s", ref, cli.ShortID(e.ID))
	}
}

func inShell(shell string) string {
	if shell == "" {
		return ""
	}
	return ", in " + shell
}

func (o *automationOnlyIf) addTo(p *textPage, ref string) {
	p.heading("Only if%s", inShell(o.Shell))
	p.block(4, o.Command, true)
	if o.FailingSince.IsZero() {
		return
	}
	text := fmt.Sprintf("The condition fails since %s", o.FailingSince.TextValue())
	if o.EventTitle != "" {
		text += fmt.Sprintf(", so “%s” started no run", o.EventTitle)
	}
	if o.StoppedEvents > 1 {
		text += fmt.Sprintf(" (%d events in all)", o.StoppedEvents)
	}
	p.line(2, "%s:", text)
	p.block(4, o.Failure, false)
	p.line(2, "Try it again with: leapmux automation resume %s --condition", ref)
}

// addDifferences writes each difference with its complete values.
func addDifferences(p *textPage, indent int, differences []automationDifference) {
	value := func(key, text string, isCode bool) {
		switch {
		case text == "":
			p.line(indent+2, "%s: (nothing)", key)
		case strings.Contains(text, "\n") || isCode:
			p.line(indent+2, "%s:", key)
			p.block(indent+4, text, isCode)
		default:
			p.line(indent+2, "%s: %s", key, text)
		}
	}
	for _, d := range differences {
		p.line(indent, "%s", d.Label)
		value("before", d.Old, d.IsCode)
		value("after", d.New, d.IsCode)
	}
}

func (d *automationDetail) addFamily(p *textPage) {
	if len(d.Family) == 0 && len(d.WorkerWarnings) == 0 {
		return
	}
	p.heading("Created by its runs")
	for _, member := range d.Family {
		p.line(2, "%s: %s (%s) on %s", cli.ShortID(member.ID), member.Name, member.State, member.machine)
	}
	if len(d.Family) == 0 {
		p.line(2, "No machine that answered has one.")
	}
	for _, machine := range d.WorkerWarnings {
		p.line(2, "%s. LeapMux does not know whether it has Automations of this family.", missingMachine(machine))
	}
}

// missingMachine says why a machine gave no answer. Only the machine itself knows its name.
func missingMachine(machine workerWarning) string {
	if machine.Reason == "offline" {
		return "The Worker " + cli.ShortID(machine.WorkerID) + " is offline"
	}
	return "The Worker " + cli.ShortID(machine.WorkerID) + " gave no answer (" + strings.TrimSuffix(machine.Reason, ".") + ")"
}

func (d *automationDetail) addEarlierVersions(p *textPage) {
	if len(d.TotalDifferences) > 0 {
		p.heading("Changes since version 1")
		addDifferences(p, 2, d.TotalDifferences)
	}
	if len(d.EarlierVersions) == 0 {
		return
	}
	p.heading("Earlier versions. Bring one back with: leapmux automation restore %s --version <number>", cli.ShortID(d.ID))
	addVersions(p, d.EarlierVersions, " (pass --all-versions to read all)")
}

// addVersions writes each version with the change that replaced it. Of many versions, the machine gives only the oldest one and
// the newest ones unless --all-versions was passed.
func addVersions(p *textPage, versions []automationVersion, gapHint string) {
	for i, version := range versions {
		if i > 0 && versions[i-1].Number > version.Number+1 {
			p.line(2, "%s between them%s", pluralize(int(versions[i-1].Number-version.Number-1), "version"), gapHint)
		}
		p.line(2, "Version %d, until %s. %s changed:", version.Number, version.ReplacedAt.TextValue(), version.ReplacedBy.name)
		addDifferences(p, 4, version.Differences)
	}
}

func runAutomationGet(inv *cli.Invocation) (any, error) {
	allVersions := boolFlag(inv, "all-versions")
	var result automationDetail
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		result, err = a.detail(found, allVersions)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
